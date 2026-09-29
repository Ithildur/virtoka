package state

import (
	"encoding/json/v2"
	"fmt"
	"slices"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/nodeproto"
)

type coldMigrationSource struct {
	parent     domain.OperationID
	target     nodeproto.ServerTarget
	generation uint64
}

func migrationSource(operation Operation) (coldMigrationSource, bool, error) {
	var source coldMigrationSource
	switch operation.Method {
	case nodeproto.MethodNativeMigrationSourcePrepare:
		var request nodeproto.NativeMigrationSourceRequest
		if err := json.Unmarshal(operation.Intent, &request); err != nil {
			return source, false, err
		}
		source = coldMigrationSource{request.ParentOperationID, request.CurrentTarget, request.CurrentGeneration}
	case nodeproto.MethodCrossMigrationSourcePrepare:
		var request nodeproto.CrossMigrationSourceRequest
		if err := json.Unmarshal(operation.Intent, &request); err != nil {
			return source, false, err
		}
		source = coldMigrationSource{request.ParentOperationID, request.CurrentTarget, request.CurrentGeneration}
	default:
		return source, false, nil
	}
	if source.target.Native == nil {
		return source, false, nil
	}
	if source.parent == "" || source.target.Validate() != nil || source.generation != operation.BindingGeneration {
		return source, false, fmt.Errorf("stored migration source identity is invalid")
	}
	return source, true, nil
}

func (source coldMigrationSource) matches(request nodeproto.LifecycleRequest) bool {
	return source.parent == request.MigrationRollbackID && source.target.Equal(request.Target) &&
		source.generation == request.Operation.BindingGeneration
}

func (store *Store) sourceRolledBack(source coldMigrationSource) bool {
	for _, operation := range store.journal {
		if operation.Method != nodeproto.MethodServerStart || operation.State != domain.OperationStateSucceeded {
			continue
		}
		var request nodeproto.LifecycleRequest
		if json.Unmarshal(operation.Intent, &request) == nil && source.matches(request) {
			return true
		}
	}
	return false
}

func sourceDispatched(operation Operation) bool {
	return operation.State != domain.OperationStateQueued && operation.State != domain.OperationStateFailed &&
		operation.State != domain.OperationStateCancelled
}

// MigrationRollbackSource identifies the original call whose execution must be
// excluded while the explicitly authorized rollback runs.
func (store *Store) MigrationRollbackSource(request nodeproto.LifecycleRequest) (domain.OperationID, error) {
	store.mu.Lock()
	defer store.mu.Unlock()
	for _, operation := range store.journal {
		source, found, err := migrationSource(operation)
		if err != nil {
			return "", err
		}
		if found && source.matches(request) {
			return operation.ID, nil
		}
	}
	return "", ErrConflict
}

// checkMigrationStart shares the journal mutex with admission and dispatch.
// A completed source preparation retains its fence after its ordinary locks end.
func (store *Store) checkMigrationStart(operation Operation) error {
	_, local := store.scheduledRuns[operation.ID]
	if operation.Method != nodeproto.MethodServerStart && operation.Method != nodeproto.MethodServerReboot &&
		operation.Method != nodeproto.MethodServerUnsuspend && !local {
		return nil
	}
	var request nodeproto.LifecycleRequest
	if err := json.Unmarshal(operation.Intent, &request); err != nil {
		return err
	}
	if local {
		exclusions, err := store.localActivationExclusions()
		if err != nil {
			return err
		}
		marker := domain.OwnershipMarker{ServerID: request.Target.ServerID, IncarnationID: request.Target.IncarnationID, Generation: operation.BindingGeneration}
		if slices.Contains(exclusions, marker) {
			return ErrConflict
		}
	}
	rollbackFound := request.MigrationRollbackID == ""
	for _, existing := range store.journal {
		source, found, err := migrationSource(existing)
		if err != nil {
			return err
		}
		if !found || !source.target.Equal(request.Target) || source.generation != operation.BindingGeneration {
			continue
		}
		if operation.Method == nodeproto.MethodServerStart && source.matches(request) {
			rollbackFound = true
			continue
		}
		if sourceDispatched(existing) && !store.sourceRolledBack(source) {
			return ErrConflict
		}
	}
	if !rollbackFound {
		return ErrConflict
	}
	return nil
}

func (store *Store) migrationSourceLockReleased(existing, next Operation) (bool, error) {
	source, found, err := migrationSource(existing)
	if err != nil || !found {
		return false, err
	}
	if store.sourceRolledBack(source) {
		return true, nil
	}
	if next.Method != nodeproto.MethodServerStart {
		return false, nil
	}
	var request nodeproto.LifecycleRequest
	if err := json.Unmarshal(next.Intent, &request); err != nil {
		return false, err
	}
	return source.matches(request), nil
}
