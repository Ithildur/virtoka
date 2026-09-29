package state

import (
	"bytes"
	"cmp"
	"encoding/json/v2"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/Ithildur/virtoka/internal/credential"
	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/nodeproto"
)

type scheduleState struct {
	Configuration nodeproto.ScheduleSync `json:"configuration"`
	Last          map[string]time.Time   `json:"last"`
}

type scheduledRun struct {
	ID          domain.OperationID  `json:"id"`
	ScheduleID  string              `json:"schedule_id"`
	Revision    uint64              `json:"revision"`
	ScheduledAt time.Time           `json:"scheduled_at"`
	Method      nodeproto.Method    `json:"method"`
	Payload     credential.Envelope `json:"payload"`
	ErrorCode   string              `json:"error_code,omitempty"`
}

// scheduleStatus keeps old authorizations live until their receipts have been
// acknowledged. An applied replacement alone cannot release an active baseline.
func (store *Store) scheduleStatus() nodeproto.ScheduleStatus {
	active := make(map[uint64]struct{})
	for _, plan := range store.schedules.Configuration.Schedules {
		active[plan.Revision] = struct{}{}
	}
	for _, run := range store.scheduledRuns {
		active[run.Revision] = struct{}{}
	}
	status := nodeproto.ScheduleStatus{Generation: store.schedules.Configuration.Generation, ActiveRevisions: make([]uint64, 0, len(active))}
	for revision := range active {
		status.ActiveRevisions = append(status.ActiveRevisions, revision)
	}
	slices.Sort(status.ActiveRevisions)
	return status
}

func (store *Store) loadSchedules() error {
	if err := secureDirectory(filepath.Join(store.root, "execution-inputs"), 0o700); err != nil {
		return err
	}
	root := filepath.Join(store.root, "scheduled-runs")
	if err := secureDirectory(root, 0o700); err != nil {
		return err
	}
	keyPath := filepath.Join(store.root, "execution.key")
	var err error
	if _, err = os.Lstat(keyPath); errors.Is(err, os.ErrNotExist) {
		inputs, readErr := os.ReadDir(filepath.Join(store.root, "execution-inputs"))
		if readErr != nil {
			return readErr
		}
		if len(inputs) != 0 {
			return fmt.Errorf("execution encryption key is missing")
		}
		runs, readErr := os.ReadDir(root)
		if readErr != nil {
			return readErr
		}
		if len(runs) != 0 {
			return fmt.Errorf("execution encryption key is missing")
		}
		if _, stateErr := os.Lstat(filepath.Join(store.root, "schedules.json")); !errors.Is(stateErr, os.ErrNotExist) {
			return fmt.Errorf("schedule encryption key is missing")
		}
		store.executionKey, err = credential.CreateKeyring(keyPath)
	} else if err == nil {
		store.executionKey, err = credential.LoadKeyring(keyPath)
	}
	if err != nil {
		return fmt.Errorf("load schedule key: %w", err)
	}
	var envelope credential.Envelope
	if err := readEnvelope(filepath.Join(store.root, "schedules.json"), &envelope); err == nil {
		raw, err := store.executionKey.Open(envelope, "node-schedules", []string{store.identity.InstallationID})
		if err != nil {
			return err
		}
		defer clear(raw)
		if err := json.Unmarshal(raw, &store.schedules); err != nil {
			return err
		}
		if err := validateSchedules(store.schedules.Configuration, store.identity.InstallationID); err != nil {
			return err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	store.scheduledRuns = make(map[domain.OperationID]scheduledRun)
	entries, err := os.ReadDir(root)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), ".state-") {
			continue
		}
		if entry.IsDir() {
			return fmt.Errorf("scheduled run is not a regular record")
		}
		var run scheduledRun
		if err := readEnvelope(filepath.Join(root, entry.Name()), &run); err != nil {
			return err
		}
		if run.Method != nodeproto.MethodBackupCreate || !safeIdentifier(string(run.ID)) || !safeIdentifier(run.ScheduleID) || run.Revision == 0 || run.ScheduledAt.IsZero() || entry.Name() != string(run.ID)+".json" {
			return fmt.Errorf("scheduled run identity is invalid")
		}
		store.scheduledRuns[run.ID] = run
	}
	return store.cleanExecutionInputs()
}

func validateSchedules(request nodeproto.ScheduleSync, installationID string) error {
	if request.InstallationID != installationID || request.Generation == 0 || len(request.Schedules) > 10000 {
		return fmt.Errorf("schedule installation, generation or count is invalid")
	}
	seen := make(map[string]struct{}, len(request.Schedules))
	for _, plan := range request.Schedules {
		if plan.Revision > request.Generation {
			return fmt.Errorf("schedule revision exceeds snapshot generation")
		}
		if err := plan.Validate(); err != nil {
			return err
		}
		if _, duplicate := seen[plan.ID]; duplicate {
			return fmt.Errorf("duplicate schedule")
		}
		seen[plan.ID] = struct{}{}
	}
	return nil
}

func (store *Store) saveSchedules(next scheduleState) error {
	raw, err := json.Marshal(next)
	if err != nil {
		return err
	}
	defer clear(raw)
	envelope, err := store.executionKey.Seal("node-schedules", []string{store.identity.InstallationID}, raw)
	if err != nil {
		return err
	}
	if err := store.writeEnvelope(filepath.Join(store.root, "schedules.json"), envelope); err != nil {
		return err
	}
	store.schedules = next
	return nil
}

// ApplySchedules atomically replaces future local authorizations. It does not
// revoke occurrences already accepted into the local execution journal.
func (store *Store) ApplySchedules(request nodeproto.ScheduleSync) (nodeproto.ScheduleStatus, error) {
	store.scheduleMu.Lock()
	defer store.scheduleMu.Unlock()
	store.mu.Lock()
	defer store.mu.Unlock()
	status := store.scheduleStatus()
	if err := validateSchedules(request, store.identity.InstallationID); err != nil {
		return status, err
	}
	if request.Generation < status.Generation {
		return status, ErrConflict
	}
	if request.Generation == status.Generation {
		current, _ := json.Marshal(store.schedules.Configuration)
		incoming, _ := json.Marshal(request)
		defer clear(current)
		defer clear(incoming)
		if !bytes.Equal(current, incoming) {
			return status, ErrConflict
		}
		return status, nil
	}
	// Decode a private copy: the RPC owner clears its secret-bearing buffers.
	raw, err := json.Marshal(request)
	if err != nil {
		return status, err
	}
	defer clear(raw)
	var next scheduleState
	if err := json.Unmarshal(raw, &next.Configuration); err != nil {
		return status, err
	}
	next.Last = make(map[string]time.Time)
	previousPlans := make(map[string]nodeproto.Schedule, len(store.schedules.Configuration.Schedules))
	for _, previous := range store.schedules.Configuration.Schedules {
		previousPlans[previous.ID] = previous
	}
	for _, plan := range next.Configuration.Schedules {
		if previous, exists := previousPlans[plan.ID]; exists {
			if plan.Revision < previous.Revision {
				return status, ErrConflict
			}
			if plan.Revision == previous.Revision {
				a, _ := json.Marshal(plan)
				b, _ := json.Marshal(previous)
				equal := bytes.Equal(a, b)
				clear(a)
				clear(b)
				if !equal {
					return status, ErrConflict
				}
			}
			if plan.AnchorAt.Equal(previous.AnchorAt) && plan.IntervalSeconds == previous.IntervalSeconds {
				next.Last[plan.ID] = store.schedules.Last[plan.ID]
			}
		}
	}
	if err := store.saveSchedules(next); err != nil {
		return status, err
	}
	return store.scheduleStatus(), nil
}

// PrepareScheduledRuns journals due occurrences before advancing their clock.
// Missed occurrences are skipped rather than replayed as a burst after boot.
func (store *Store) PrepareScheduledRuns(now time.Time) error {
	return store.prepareScheduledRuns(now, store.writeEnvelope)
}

func (store *Store) prepareScheduledRuns(now time.Time, writeRun func(string, any) error) error {
	store.scheduleMu.Lock()
	defer store.scheduleMu.Unlock()
	store.mu.Lock()
	next := store.schedules
	installationID := store.identity.InstallationID
	store.mu.Unlock()
	var prepared []scheduledRun
	var prepareErr error
	changed := false
	for _, plan := range next.Configuration.Schedules {
		if now.Before(plan.AnchorAt) {
			continue
		}
		at := plan.AnchorAt
		if plan.IntervalSeconds != 0 {
			interval := time.Duration(plan.IntervalSeconds) * time.Second
			at = at.Add(now.Sub(at) / interval * interval)
		}
		if !at.After(next.Last[plan.ID]) {
			continue
		}
		if now.Sub(at) <= time.Minute {
			id := plan.OccurrenceID(at)
			// An acknowledged occurrence also remains in the operation journal.
			store.mu.Lock()
			_, hasReceipt := store.scheduledRuns[id]
			_, hasOperation := store.journal[id]
			store.mu.Unlock()
			if !hasReceipt && !hasOperation {
				run, err := store.writeScheduledRun(plan, at, installationID, writeRun)
				if err != nil {
					prepareErr = err
					break
				}
				prepared = append(prepared, run)
			}
		}
		// scheduleMu excludes configuration changes. Copy the clock only
		// when an occurrence actually advances it.
		if !changed {
			next.Last = maps.Clone(next.Last)
			changed = true
		}
		next.Last[plan.ID] = at
	}
	if changed {
		store.mu.Lock()
		defer store.mu.Unlock()
		// Publish only after the clock is durable. A rejected run may be ACKed
		// without a task journal entry, so its file must not disappear earlier.
		if err := store.saveSchedules(next); err != nil {
			return errors.Join(prepareErr, err)
		}
		for _, run := range prepared {
			store.scheduledRuns[run.ID] = run
		}
	}
	return prepareErr
}

func (store *Store) writeScheduledRun(plan nodeproto.Schedule, at time.Time, installationID string,
	writeRun func(string, any) error) (scheduledRun, error) {
	frame, err := plan.FrameAt(at)
	if err != nil {
		return scheduledRun{}, err
	}
	id := plan.OccurrenceID(at)
	sealed, err := store.executionKey.Seal("node-scheduled-run", []string{installationID, string(id)}, frame.Payload)
	clear(frame.Payload)
	if err != nil {
		return scheduledRun{}, err
	}
	run := scheduledRun{ID: id, ScheduleID: plan.ID, Revision: plan.Revision, ScheduledAt: at, Method: plan.Method, Payload: sealed}
	return run, writeRun(store.scheduledRunPath(id), run)
}

func (store *Store) scheduledRunPath(id domain.OperationID) string {
	return filepath.Join(store.root, "scheduled-runs", string(id)+".json")
}

// ScheduledFrames returns accepted local work, including interrupted dispatches.
// The caller owns and clears each decrypted payload.
func (store *Store) ScheduledFrames(limit int) ([]nodeproto.Frame, error) {
	store.mu.Lock()
	defer store.mu.Unlock()
	ids := make([]domain.OperationID, 0, len(store.scheduledRuns))
	for id, run := range store.scheduledRuns {
		if operation, exists := store.journal[id]; run.ErrorCode != "" || exists && operation.State.Terminal() {
			continue
		}
		ids = append(ids, id)
	}
	slices.SortFunc(ids, func(a, b domain.OperationID) int {
		if n := store.scheduledRuns[a].ScheduledAt.Compare(store.scheduledRuns[b].ScheduledAt); n != 0 {
			return n
		}
		return cmp.Compare(a, b)
	})
	start := slices.Index(ids, store.scheduledCursor) + 1
	frames := make([]nodeproto.Frame, 0, min(limit, len(ids)))
	for offset := range min(limit, len(ids)) {
		id := ids[(start+offset)%len(ids)]
		store.scheduledCursor = id
		run := store.scheduledRuns[id]
		raw, err := store.executionKey.Open(run.Payload, "node-scheduled-run", []string{store.identity.InstallationID, string(id)})
		if err != nil {
			for _, frame := range frames {
				clear(frame.Payload)
			}
			return nil, err
		}
		frames = append(frames, nodeproto.Frame{Header: nodeproto.Header{Protocol: nodeproto.ProtocolBusinessV1, Method: run.Method, OperationID: string(id)}, Payload: raw})
	}
	return frames, nil
}

// RejectScheduledRun records a definite admission rejection without retrying a
// stale power action later. Unknown execution outcomes stay in the task journal.
func (store *Store) RejectScheduledRun(id domain.OperationID, code string) error {
	store.mu.Lock()
	defer store.mu.Unlock()
	run, exists := store.scheduledRuns[id]
	if !exists {
		return ErrConflict
	}
	if _, exists := store.journal[id]; exists {
		return nil
	}
	run.ErrorCode = code
	if err := store.writeEnvelope(store.scheduledRunPath(id), run); err != nil {
		return err
	}
	store.scheduledRuns[id] = run
	return nil
}

// ScheduleReceipts returns sanitized execution facts. ACKs remove only durable
// local receipts whose terminal outcome has already been committed by Panel.
func (store *Store) ScheduleReceipts(request nodeproto.ScheduleReceipts) (nodeproto.ScheduleReceiptPage, error) {
	if request.Limit == 0 || request.Limit > 128 || len(request.Acknowledge) > 128 {
		return nodeproto.ScheduleReceiptPage{}, fmt.Errorf("invalid receipt page")
	}
	store.mu.Lock()
	defer store.mu.Unlock()
	for _, id := range request.Acknowledge {
		run, exists := store.scheduledRuns[id]
		if !exists {
			continue
		}
		operation, accepted := store.journal[id]
		if run.ErrorCode == "" && (!accepted || !operation.State.Terminal()) {
			return nodeproto.ScheduleReceiptPage{}, ErrConflict
		}
		if err := os.Remove(store.scheduledRunPath(id)); err != nil && !errors.Is(err, os.ErrNotExist) {
			return nodeproto.ScheduleReceiptPage{}, err
		}
		delete(store.scheduledRuns, id)
	}
	if len(request.Acknowledge) != 0 {
		directory, err := os.Open(filepath.Join(store.root, "scheduled-runs"))
		if err != nil {
			return nodeproto.ScheduleReceiptPage{}, err
		}
		err = directory.Sync()
		closeErr := directory.Close()
		if err != nil {
			return nodeproto.ScheduleReceiptPage{}, err
		}
		if closeErr != nil {
			return nodeproto.ScheduleReceiptPage{}, closeErr
		}
	}
	ids := make([]domain.OperationID, 0, len(store.scheduledRuns))
	for id := range store.scheduledRuns {
		if id > request.After {
			ids = append(ids, id)
		}
	}
	slices.Sort(ids)
	status := store.scheduleStatus()
	page := nodeproto.ScheduleReceiptPage{Generation: status.Generation, ActiveRevisions: status.ActiveRevisions}
	metadata, err := json.Marshal(page)
	if err != nil || len(metadata) > 1<<20 {
		return nodeproto.ScheduleReceiptPage{}, fmt.Errorf("schedule metadata exceeds protocol limit")
	}
	size := len(metadata)
	for _, id := range ids[:min(int(request.Limit), len(ids))] {
		run := store.scheduledRuns[id]
		raw, err := store.executionKey.Open(run.Payload, "node-scheduled-run", []string{store.identity.InstallationID, string(id)})
		if err != nil {
			return nodeproto.ScheduleReceiptPage{}, err
		}
		var backup nodeproto.BackupCreateRequest
		err = json.Unmarshal(raw, &backup)
		clear(raw)
		if err != nil {
			return nodeproto.ScheduleReceiptPage{}, err
		}
		backup.Repository.Secrets.Clear()
		backup.Repository.ClearSecrets()
		raw, err = json.Marshal(backup)
		if err != nil {
			return nodeproto.ScheduleReceiptPage{}, err
		}
		status := nodeproto.OperationStatus{OperationID: id, InputDigest: backup.Operation.InputDigest, State: domain.OperationStateQueued, Phase: "intent_durable", UpdatedAt: run.ScheduledAt}
		if run.ErrorCode != "" {
			status.State, status.Phase, status.ErrorCode = domain.OperationStateFailed, "admission_rejected", run.ErrorCode
		} else if op, exists := store.journal[id]; exists {
			status = nodeproto.OperationStatus{OperationID: op.ID, InputDigest: op.InputDigest, State: op.State, Phase: op.Phase, ProviderTaskRef: op.ProviderTaskRef, ErrorCode: op.ErrorCode, Result: slices.Clone(op.Result), UpdatedAt: op.UpdatedAt}
		}
		receipt := nodeproto.ScheduleRun{ScheduleID: run.ScheduleID, Revision: run.Revision, ScheduledAt: run.ScheduledAt, Method: run.Method, Operation: status, Intent: raw}
		encoded, err := json.Marshal(receipt)
		if err != nil {
			return nodeproto.ScheduleReceiptPage{}, err
		}
		if len(page.Runs) != 0 && size+len(encoded) > 12<<20 {
			break
		}
		if size+len(encoded) > 15<<20 {
			return nodeproto.ScheduleReceiptPage{}, fmt.Errorf("schedule receipt exceeds protocol limit")
		}
		size += len(encoded)
		page.Runs = append(page.Runs, receipt)
	}
	if len(page.Runs) < len(ids) && len(page.Runs) != 0 {
		page.Next = page.Runs[len(page.Runs)-1].Operation.OperationID
	}
	return page, nil
}
