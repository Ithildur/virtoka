package state

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/node/provider"
)

// OnBootEntry is one attempt in the current kernel boot's ordered startup queue.
// Uncertain attempts are retained for inspection and never automatically replayed.
type OnBootEntry struct {
	Sequence   uint32                `json:"sequence"`
	Guest      provider.OnBootGuest  `json:"guest"`
	State      domain.OperationState `json:"state"`
	StartedAt  time.Time             `json:"started_at,omitzero"`
	FinishedAt time.Time             `json:"finished_at,omitzero"`
	Error      string                `json:"error,omitempty"`
}

// OnBootQueue returns an independent snapshot of this boot's startup attempts.
func (store *Store) OnBootQueue() ([]OnBootEntry, bool) {
	store.mu.Lock()
	defer store.mu.Unlock()
	return slices.Clone(store.host.OnBootQueue), store.host.OnBootPlanned
}

// PlanOnBoot persists a fixed ordered queue before accepting remote operations.
func (store *Store) PlanOnBoot(guests []provider.OnBootGuest) error {
	store.mu.Lock()
	defer store.mu.Unlock()
	if store.host.OnBootPlanned || store.host.OnBootCompleted {
		return nil
	}
	next := store.host
	next.OnBootPlanned = true
	for i, guest := range guests {
		entry := OnBootEntry{Sequence: uint32(i + 1), Guest: guest, State: domain.OperationStateQueued}
		if guest.ReadError != "" {
			entry.State, entry.Error = domain.OperationStateFailed, guest.ReadError
		}
		next.OnBootQueue = append(next.OnBootQueue, entry)
	}
	if err := validateOnBootQueue(next); err != nil {
		return err
	}
	next.OnBootCompleted = onBootQueueFinished(next.OnBootQueue)
	return store.saveOnBoot(next)
}

// BeginOnBoot claims an item before its first possible Provider write.
// A concurrent accepted operation takes priority over automatic startup.
func (store *Store) BeginOnBoot(sequence uint32) (OnBootEntry, bool, error) {
	store.mu.Lock()
	defer store.mu.Unlock()
	if sequence == 0 || int(sequence) > len(store.host.OnBootQueue) {
		return OnBootEntry{}, false, ErrConflict
	}
	next := store.host
	next.OnBootQueue = slices.Clone(next.OnBootQueue)
	entry := &next.OnBootQueue[sequence-1]
	if entry.State != domain.OperationStateQueued {
		return *entry, false, nil
	}
	for _, operation := range store.journal {
		if operation.State.Terminal() {
			continue
		}
		if onBootResourcesOverlap(*entry, operation.Resources) {
			entry.State, entry.Error = domain.OperationStateCancelled, "superseded by an accepted operation"
			next.OnBootCompleted = onBootQueueFinished(next.OnBootQueue)
			err := store.saveOnBoot(next)
			return *entry, false, err
		}
	}
	entry.State, entry.StartedAt = domain.OperationStateRunning, store.now().UTC()
	err := store.saveOnBoot(next)
	return *entry, err == nil, err
}

// FinishOnBoot records a single result; a failed guest does not reset its peers.
func (store *Store) FinishOnBoot(sequence uint32, outcome domain.OperationState, message string) error {
	store.mu.Lock()
	defer store.mu.Unlock()
	if sequence == 0 || int(sequence) > len(store.host.OnBootQueue) ||
		(outcome != domain.OperationStateSucceeded && outcome != domain.OperationStateFailed && outcome != domain.OperationStateUncertain && outcome != domain.OperationStateCancelled) {
		return ErrConflict
	}
	next := store.host
	next.OnBootQueue = slices.Clone(next.OnBootQueue)
	entry := &next.OnBootQueue[sequence-1]
	if entry.State != domain.OperationStateRunning {
		return ErrConflict
	}
	entry.State, entry.Error = outcome, message
	entry.FinishedAt = store.now().UTC()
	next.OnBootCompleted = onBootQueueFinished(next.OnBootQueue)
	return store.saveOnBoot(next)
}

func (store *Store) saveOnBoot(next HostState) error {
	if err := store.writeEnvelope(filepath.Join(store.root, "host.json"), next); err != nil {
		return fmt.Errorf("persist Host startup queue: %w", err)
	}
	store.host = next
	return nil
}

func onBootQueueFinished(queue []OnBootEntry) bool {
	return !slices.ContainsFunc(queue, func(entry OnBootEntry) bool {
		return entry.State == domain.OperationStateQueued || entry.State == domain.OperationStateRunning
	})
}

func validateOnBootQueue(host HostState) error {
	seen := make(map[string]bool, len(host.OnBootQueue))
	for i, entry := range host.OnBootQueue {
		if !host.OnBootPlanned || entry.Sequence != uint32(i+1) || entry.Guest.UUID == "" || seen[entry.Guest.UUID] ||
			entry.Guest.ReadError == "" && entry.Guest.Marker.Validate() != nil {
			return fmt.Errorf("Host startup queue identity is invalid")
		}
		seen[entry.Guest.UUID] = true
		switch entry.State {
		case domain.OperationStateQueued, domain.OperationStateRunning, domain.OperationStateSucceeded,
			domain.OperationStateFailed, domain.OperationStateUncertain, domain.OperationStateCancelled:
		default:
			return fmt.Errorf("Host startup queue state is invalid")
		}
	}
	return nil
}

func onBootResourcesOverlap(entry OnBootEntry, resources []Resource) bool {
	for _, resource := range resources {
		if resource.Kind == domain.ResourceKindServer && resource.ID == string(entry.Guest.Marker.ServerID) ||
			resource.Kind == domain.ResourceKindBackend && resource.ID == "native_"+strings.ReplaceAll(entry.Guest.UUID, "-", "_") {
			return true
		}
	}
	return false
}

// Called with store.mu held by both ordinary operations and live migration.
func (store *Store) supersedeOnBoot(resources []Resource) error {
	next := store.host
	next.OnBootQueue = slices.Clone(next.OnBootQueue)
	changed := false
	for i := range next.OnBootQueue {
		entry := &next.OnBootQueue[i]
		if !onBootResourcesOverlap(*entry, resources) {
			continue
		}
		if entry.State == domain.OperationStateRunning {
			return ErrConflict
		}
		if entry.State == domain.OperationStateQueued {
			entry.State, entry.Error = domain.OperationStateCancelled, "superseded by an accepted operation"
			changed = true
		}
	}
	if !changed {
		return nil
	}
	next.OnBootCompleted = onBootQueueFinished(next.OnBootQueue)
	return store.saveOnBoot(next)
}
