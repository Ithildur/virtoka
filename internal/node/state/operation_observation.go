package state

import (
	"github.com/Ithildur/virtoka/internal/domain"
)

// RecordOperationObservationError preserves execution progress while exposing a
// failed readback. A stale observation cannot overwrite a newer Provider step.
func (store *Store) RecordOperationObservationError(observed Operation, code string) (bool, error) {
	store.mu.Lock()
	defer store.mu.Unlock()
	current, exists := store.journal[observed.ID]
	if !exists || current.State.Terminal() || current.Phase != observed.Phase || current.ProviderTaskRef != observed.ProviderTaskRef {
		return false, nil
	}
	if !safePhase(code) {
		return false, ErrConflict
	}
	state := domain.OperationStateUncertain
	if current.State == domain.OperationStateCancelRequested {
		state = current.State
	}
	if current.State == state && current.ErrorCode == code {
		return false, nil
	}
	current.State, current.ErrorCode = state, code
	current.UpdatedAt = store.now().UTC()
	if err := store.writeEnvelope(store.operationPath(current.ID), current); err != nil {
		return false, err
	}
	store.journal[current.ID] = current
	return true, nil
}
