package state

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/Ithildur/virtoka/internal/credential"
	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/nodeproto"
)

const (
	liveMigrationPhaseDomain       = "node-live-migration-phase-v2"
	liveMigrationPhaseFormat       = 2
	maximumLiveMigrationPhaseBytes = 40 << 20
)

type LiveMigrationPhaseState string

const (
	LiveMigrationPhaseIntent    LiveMigrationPhaseState = "intent"
	LiveMigrationPhaseRunning   LiveMigrationPhaseState = "running"
	LiveMigrationPhaseSucceeded LiveMigrationPhaseState = "succeeded"
	LiveMigrationPhaseUncertain LiveMigrationPhaseState = "uncertain"
)

// LiveMigrationPhase is an endpoint-local fact. Result may contain libvirt
// cookies or XML and therefore exists only inside the encrypted phase file.
type LiveMigrationPhase struct {
	Marker      domain.OwnershipMarker        `json:"marker"`
	SessionID   domain.LiveMigrationSessionID `json:"session_id"`
	OperationID domain.OperationID            `json:"operation_id"`
	Method      nodeproto.Method              `json:"method"`
	InputDigest string                        `json:"input_digest"`
	State       LiveMigrationPhaseState       `json:"state"`
	ErrorCode   string                        `json:"error_code,omitempty"`
	Result      json.RawMessage               `json:"result,omitempty"`
	CreatedAt   time.Time                     `json:"created_at"`
	UpdatedAt   time.Time                     `json:"updated_at"`
}

type sealedLiveMigrationPhase struct {
	SchemaVersion uint32                        `json:"schema_version"`
	SessionID     domain.LiveMigrationSessionID `json:"session_id"`
	OperationID   domain.OperationID            `json:"operation_id"`
	Method        nodeproto.Method              `json:"method"`
	InputDigest   string                        `json:"input_digest"`
	CipherVersion uint32                        `json:"cipher_version"`
	KeyVersion    uint32                        `json:"key_version"`
	Ciphertext    []byte                        `json:"ciphertext"`
}

// BeginLiveMigrationPhase persists the immutable phase identity before any
// libvirt call. A repeated exact request returns the stored phase; a changed
// request using the same Operation ID is a conflict.
func (store *Store) BeginLiveMigrationPhase(sessionID domain.LiveMigrationSessionID,
	operationID domain.OperationID, method nodeproto.Method, inputDigest string,
	marker domain.OwnershipMarker) (LiveMigrationPhase, bool, error) {
	store.mu.Lock()
	defer store.mu.Unlock()
	if !store.validLiveMigrationPhaseIdentity(sessionID, operationID, method, inputDigest) || marker.Validate() != nil {
		return LiveMigrationPhase{}, false, ErrConflict
	}
	path := store.liveMigrationPhasePath(operationID)
	if _, err := os.Lstat(path); err == nil {
		phase, readErr := store.readLiveMigrationPhase(path)
		if readErr != nil {
			return LiveMigrationPhase{}, false, readErr
		}
		if phase.SessionID != sessionID || phase.OperationID != operationID ||
			phase.Method != method || phase.InputDigest != inputDigest || phase.Marker != marker {
			return LiveMigrationPhase{}, false, ErrConflict
		}
		return cloneLiveMigrationPhase(phase), true, nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return LiveMigrationPhase{}, false, err
	}
	if err := store.supersedeOnBoot([]Resource{{Kind: domain.ResourceKindServer, ID: string(marker.ServerID)}}); err != nil {
		return LiveMigrationPhase{}, false, err
	}
	now := store.now().UTC()
	phase := LiveMigrationPhase{SessionID: sessionID, OperationID: operationID,
		Marker: marker,
		Method: method, InputDigest: inputDigest, State: LiveMigrationPhaseIntent,
		CreatedAt: now, UpdatedAt: now}
	if err := store.writeLiveMigrationPhase(phase); err != nil {
		return LiveMigrationPhase{}, false, err
	}
	return cloneLiveMigrationPhase(phase), false, nil
}

// DispatchLiveMigrationPhase closes the replay window before invoking libvirt.
func (store *Store) DispatchLiveMigrationPhase(operationID domain.OperationID) (LiveMigrationPhase, error) {
	store.mu.Lock()
	defer store.mu.Unlock()
	phase, err := store.readLiveMigrationPhase(store.liveMigrationPhasePath(operationID))
	if err != nil {
		return LiveMigrationPhase{}, err
	}
	if phase.State != LiveMigrationPhaseIntent {
		return LiveMigrationPhase{}, ErrConflict
	}
	if err := store.allowLiveMigrationDispatch(phase); err != nil {
		return LiveMigrationPhase{}, err
	}
	phase.State, phase.UpdatedAt = LiveMigrationPhaseRunning, store.now().UTC()
	if err := store.writeLiveMigrationPhase(phase); err != nil {
		return LiveMigrationPhase{}, err
	}
	return cloneLiveMigrationPhase(phase), nil
}

// SucceedLiveMigrationPhase stores the exact response encrypted. It is
// idempotent only when the already committed bytes match.
func (store *Store) SucceedLiveMigrationPhase(operationID domain.OperationID,
	result json.RawMessage) (LiveMigrationPhase, error) {
	if len(result) == 0 || len(result) > maximumLiveMigrationPhaseBytes || !json.Valid(result) {
		return LiveMigrationPhase{}, ErrConflict
	}
	store.mu.Lock()
	defer store.mu.Unlock()
	phase, err := store.readLiveMigrationPhase(store.liveMigrationPhasePath(operationID))
	if err != nil {
		return LiveMigrationPhase{}, err
	}
	if phase.State == LiveMigrationPhaseSucceeded {
		if !bytes.Equal(phase.Result, result) {
			return LiveMigrationPhase{}, ErrConflict
		}
		return cloneLiveMigrationPhase(phase), nil
	}
	if phase.State != LiveMigrationPhaseRunning {
		return LiveMigrationPhase{}, ErrConflict
	}
	phase.State, phase.Result = LiveMigrationPhaseSucceeded, bytes.Clone(result)
	phase.UpdatedAt = store.now().UTC()
	if err := store.writeLiveMigrationPhase(phase); err != nil {
		return LiveMigrationPhase{}, err
	}
	return cloneLiveMigrationPhase(phase), nil
}

// MarkLiveMigrationPhaseUncertain records that a dispatched libvirt call has
// no trustworthy terminal observation. It never rewinds to a retryable state.
func (store *Store) MarkLiveMigrationPhaseUncertain(operationID domain.OperationID,
	errorCode string) (LiveMigrationPhase, error) {
	store.mu.Lock()
	defer store.mu.Unlock()
	phase, err := store.readLiveMigrationPhase(store.liveMigrationPhasePath(operationID))
	if err != nil {
		return LiveMigrationPhase{}, err
	}
	if errorCode == "" || len(errorCode) > 128 {
		return LiveMigrationPhase{}, ErrConflict
	}
	if phase.State == LiveMigrationPhaseUncertain {
		if phase.ErrorCode != errorCode {
			return LiveMigrationPhase{}, ErrConflict
		}
		return cloneLiveMigrationPhase(phase), nil
	}
	if phase.State != LiveMigrationPhaseRunning {
		return LiveMigrationPhase{}, ErrConflict
	}
	phase.State, phase.ErrorCode = LiveMigrationPhaseUncertain, errorCode
	phase.UpdatedAt = store.now().UTC()
	if err := store.writeLiveMigrationPhase(phase); err != nil {
		return LiveMigrationPhase{}, err
	}
	return cloneLiveMigrationPhase(phase), nil
}

func (store *Store) validLiveMigrationPhaseIdentity(sessionID domain.LiveMigrationSessionID,
	operationID domain.OperationID, method nodeproto.Method, inputDigest string) bool {
	if store.artifactKey == nil || store.liveMigrationPhases == "" ||
		!safeIdentifier(string(sessionID)) || !safeIdentifier(string(operationID)) || !validDigest(inputDigest) {
		return false
	}
	switch method {
	case nodeproto.MethodLiveMigrationSourceBegin,
		nodeproto.MethodLiveMigrationDestinationPrepare,
		nodeproto.MethodLiveMigrationSourcePerform,
		nodeproto.MethodLiveMigrationDestinationFinish,
		nodeproto.MethodLiveMigrationSourceConfirm,
		nodeproto.MethodLiveMigrationDestinationResume:
		return true
	default:
		return false
	}
}

func (store *Store) writeLiveMigrationPhase(phase LiveMigrationPhase) error {
	if !store.validLiveMigrationPhaseIdentity(phase.SessionID, phase.OperationID,
		phase.Method, phase.InputDigest) || phase.Marker.Validate() != nil || phase.CreatedAt.IsZero() ||
		phase.UpdatedAt.Before(phase.CreatedAt) {
		return ErrConflict
	}
	if phase.State != LiveMigrationPhaseIntent && phase.State != LiveMigrationPhaseRunning &&
		phase.State != LiveMigrationPhaseSucceeded && phase.State != LiveMigrationPhaseUncertain {
		return ErrConflict
	}
	if phase.State == LiveMigrationPhaseSucceeded {
		if len(phase.Result) == 0 || !json.Valid(phase.Result) || phase.ErrorCode != "" {
			return ErrConflict
		}
	} else if len(phase.Result) != 0 ||
		(phase.State == LiveMigrationPhaseUncertain) != (phase.ErrorCode != "") {
		return ErrConflict
	}
	raw, err := json.Marshal(phase)
	if err != nil || len(raw) > maximumLiveMigrationPhaseBytes {
		return ErrConflict
	}
	defer clear(raw)
	envelope, err := store.artifactKey.Seal(liveMigrationPhaseDomain,
		liveMigrationPhaseAAD(phase.SessionID, phase.OperationID, phase.Method, phase.InputDigest), raw)
	if err != nil {
		return err
	}
	sealed := sealedLiveMigrationPhase{SchemaVersion: liveMigrationPhaseFormat,
		SessionID: phase.SessionID, OperationID: phase.OperationID, Method: phase.Method,
		InputDigest: phase.InputDigest, CipherVersion: envelope.CipherVersion,
		KeyVersion: envelope.KeyVersion, Ciphertext: envelope.Ciphertext}
	if err := store.writeEnvelope(store.liveMigrationPhasePath(phase.OperationID), sealed); err != nil {
		return err
	}
	if store.liveMigrations != nil {
		store.indexLiveMigration(phase)
	}
	return nil
}

func (store *Store) readLiveMigrationPhase(path string) (LiveMigrationPhase, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return LiveMigrationPhase{}, err
	}
	if info.Size() <= 0 || info.Size() > maximumLiveMigrationPhaseBytes+1<<20 {
		return LiveMigrationPhase{}, fmt.Errorf("Node live migration phase file is oversized")
	}
	var sealed sealedLiveMigrationPhase
	if err := readEnvelope(path, &sealed); err != nil {
		return LiveMigrationPhase{}, err
	}
	if sealed.SchemaVersion != liveMigrationPhaseFormat ||
		!store.validLiveMigrationPhaseIdentity(sealed.SessionID, sealed.OperationID,
			sealed.Method, sealed.InputDigest) ||
		filepath.Base(path) != string(sealed.OperationID)+".json" {
		return LiveMigrationPhase{}, ErrConflict
	}
	raw, err := store.artifactKey.Open(credential.Envelope{CipherVersion: sealed.CipherVersion,
		KeyVersion: sealed.KeyVersion, Ciphertext: sealed.Ciphertext}, liveMigrationPhaseDomain,
		liveMigrationPhaseAAD(sealed.SessionID, sealed.OperationID, sealed.Method, sealed.InputDigest))
	if err != nil {
		return LiveMigrationPhase{}, err
	}
	defer clear(raw)
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	var phase LiveMigrationPhase
	if err := decoder.Decode(&phase); err != nil {
		return LiveMigrationPhase{}, err
	}
	if err := decoder.Decode(&struct{}{}); err != io.EOF ||
		phase.SessionID != sealed.SessionID || phase.OperationID != sealed.OperationID ||
		phase.Method != sealed.Method || phase.InputDigest != sealed.InputDigest {
		return LiveMigrationPhase{}, ErrConflict
	}
	// Validate the decrypted payload with the same invariant used by writes,
	// without rewriting it.
	if phase.Marker.Validate() != nil || phase.CreatedAt.IsZero() || phase.UpdatedAt.Before(phase.CreatedAt) ||
		phase.State != LiveMigrationPhaseIntent && phase.State != LiveMigrationPhaseRunning &&
			phase.State != LiveMigrationPhaseSucceeded && phase.State != LiveMigrationPhaseUncertain ||
		phase.State == LiveMigrationPhaseSucceeded &&
			(len(phase.Result) == 0 || !json.Valid(phase.Result) || phase.ErrorCode != "") ||
		phase.State != LiveMigrationPhaseSucceeded && len(phase.Result) != 0 ||
		(phase.State == LiveMigrationPhaseUncertain) != (phase.ErrorCode != "") {
		return LiveMigrationPhase{}, ErrConflict
	}
	return cloneLiveMigrationPhase(phase), nil
}

func (store *Store) liveMigrationPhasePath(operationID domain.OperationID) string {
	return filepath.Join(store.liveMigrationPhases, string(operationID)+".json")
}

func liveMigrationPhaseAAD(sessionID domain.LiveMigrationSessionID,
	operationID domain.OperationID, method nodeproto.Method, inputDigest string) []string {
	return []string{string(sessionID), string(operationID), string(method), inputDigest}
}

func cloneLiveMigrationPhase(phase LiveMigrationPhase) LiveMigrationPhase {
	phase.Result = bytes.Clone(phase.Result)
	return phase
}
