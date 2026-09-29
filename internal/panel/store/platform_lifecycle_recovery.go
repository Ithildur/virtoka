package store

import (
	"context"
	"fmt"
	"time"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/nodeproto"
)

// AcknowledgeLifecycleFailure refreshes guest facts and releases the ended
// power operation's platform lock in the same transaction.
func (s *Platform) AcknowledgeLifecycleFailure(ctx context.Context, id domain.OperationID, status nodeproto.OperationStatus, inventory InventorySnapshot) (OperationDispatch, error) {
	if status.State != domain.OperationStateFailed {
		return OperationDispatch{}, fmt.Errorf("%w: failed execution is required", ErrConflict)
	}
	return s.acknowledgeOperationDispatch(ctx, id, status, &inventory)
}

func (tx *PlatformTx) recordLifecycleObservation(ctx context.Context, id domain.OperationID, inventory InventorySnapshot) error {
	operation, err := tx.GetOperation(ctx, id)
	if err != nil {
		return err
	}
	switch operation.Type {
	case domain.OperationTypeServerStart, domain.OperationTypeServerSuspend, domain.OperationTypeServerUnsuspend, domain.OperationTypeServerShutdown, domain.OperationTypeServerPowerOff, domain.OperationTypeServerReboot:
	default:
		return fmt.Errorf("%w: a power operation is required", ErrConflict)
	}
	dispatch, err := getOperationDispatch(ctx, tx.rw, id)
	if err != nil {
		return err
	}
	serverID, err := singleServerResource(operation.Resources)
	if err != nil {
		return err
	}
	binding, err := tx.CurrentBinding(ctx, serverID)
	if err != nil {
		return err
	}
	if binding.Generation != operation.BindingGeneration || binding.HostID != dispatch.HostID || inventory.CapturedAt.IsZero() ||
		inventory.CapturedAt.Before(tx.now.Add(-time.Minute)) || inventory.CapturedAt.After(tx.now.Add(time.Minute)) {
		return fmt.Errorf("%w: current Binding and fresh observation are required", ErrConflict)
	}
	if operation.Type == domain.OperationTypeServerSuspend || operation.Type == domain.OperationTypeServerUnsuspend {
		if err := tx.acceptSuspensionObservation(ctx, binding, inventory); err != nil {
			return err
		}
	}
	return tx.reconcileBindingInventory(ctx, binding, dispatch, inventory)
}
