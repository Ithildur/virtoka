package state

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// RemovalPhase is the durable local boundary for coordinated Node removal.
type RemovalPhase string

const (
	RemovalPrepared  RemovalPhase = "prepared"
	RemovalCommitted RemovalPhase = "committed"
)

// Removal prevents a crash between preflight and cleanup from reopening the
// business RPC surface or accepting a different removal Operation.
type Removal struct {
	SchemaVersion  uint32       `json:"schema_version"`
	OperationID    string       `json:"operation_id"`
	InstallationID string       `json:"installation_id"`
	Phase          RemovalPhase `json:"phase"`
	PreparedAt     time.Time    `json:"prepared_at"`
	CommittedAt    *time.Time   `json:"committed_at,omitempty"`
}

// PrepareRemoval durably closes business admission before local work is stopped.
func (store *Store) PrepareRemoval(operationID string) (Removal, error) {
	store.mu.Lock()
	defer store.mu.Unlock()
	if !safeIdentifier(operationID) {
		return Removal{}, ErrConflict
	}
	if store.removal != nil {
		if store.removal.OperationID == operationID {
			return *store.removal, nil
		}
		return Removal{}, ErrConflict
	}
	now := store.now().UTC()
	removal := Removal{
		SchemaVersion: schemaVersion, OperationID: operationID,
		InstallationID: store.identity.InstallationID,
		Phase:          RemovalPrepared, PreparedAt: now,
	}
	if err := store.writeEnvelope(store.removalPath(), removal); err != nil {
		return Removal{}, err
	}
	store.removal = &removal
	return removal, nil
}

// CommitRemoval records the irreversible cleanup intent before the fixed
// privileged remover is invoked.
func (store *Store) CommitRemoval(operationID string) (Removal, error) {
	store.mu.Lock()
	defer store.mu.Unlock()
	if store.removal == nil || store.removal.OperationID != operationID {
		return Removal{}, ErrConflict
	}
	if store.removal.Phase == RemovalCommitted {
		return *store.removal, nil
	}
	if store.removal.Phase != RemovalPrepared {
		return Removal{}, ErrConflict
	}
	now := store.now().UTC()
	updated := *store.removal
	updated.Phase = RemovalCommitted
	updated.CommittedAt = &now
	if err := store.writeEnvelope(store.removalPath(), updated); err != nil {
		return Removal{}, err
	}
	store.removal = &updated
	return updated, nil
}

// Removal returns a detached local removal fact.
func (store *Store) Removal() (Removal, bool) {
	store.mu.Lock()
	defer store.mu.Unlock()
	if store.removal == nil {
		return Removal{}, false
	}
	return *store.removal, true
}

func (store *Store) loadRemoval() error {
	var removal Removal
	err := readEnvelope(store.removalPath(), &removal)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("read Node removal intent: %w", err)
	}
	if !validRemoval(removal, store.identity.InstallationID) {
		return fmt.Errorf("Node removal intent is invalid")
	}
	store.removal = &removal
	return nil
}

func (store *Store) removalPath() string {
	return filepath.Join(store.root, "removal.json")
}

func validRemoval(removal Removal, installationID string) bool {
	if removal.SchemaVersion != schemaVersion || !safeIdentifier(removal.OperationID) ||
		removal.InstallationID != installationID || removal.PreparedAt.IsZero() {
		return false
	}
	switch removal.Phase {
	case RemovalPrepared:
		return removal.CommittedAt == nil
	case RemovalCommitted:
		return removal.CommittedAt != nil && !removal.CommittedAt.IsZero() && !removal.CommittedAt.Before(removal.PreparedAt)
	default:
		return false
	}
}

// InspectCommittedRemoval verifies the exact durable authorization consumed by
// the fixed privileged cleanup helper without opening or mutating Node state.
func InspectCommittedRemoval(root, operationID, installationID string) error {
	if !filepath.IsAbs(root) || !safeIdentifier(operationID) || !safeIdentifier(installationID) {
		return fmt.Errorf("Node removal inspection target is invalid")
	}
	if err := inspectDirectory(root, 0o700); err != nil {
		return err
	}
	var removal Removal
	if err := readEnvelope(filepath.Join(root, "removal.json"), &removal); err != nil {
		return err
	}
	if !validRemoval(removal, installationID) || removal.OperationID != operationID || removal.Phase != RemovalCommitted {
		return fmt.Errorf("Node removal is not durably committed")
	}
	return nil
}
