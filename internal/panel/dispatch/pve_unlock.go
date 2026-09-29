package dispatch

import (
	"context"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/nodeproto"
	"github.com/Ithildur/virtoka/internal/panel/store"
)

type pveUnlockFlow struct{ store *store.Platform }

func (flow pveUnlockFlow) Preflight(_ context.Context, operation domain.Operation, _ domain.HostID) (domain.Operation, bool, error) {
	return operation, true, nil
}
func (flow pveUnlockFlow) Prepare(ctx context.Context, operation domain.Operation, _ domain.HostID) (store.OperationDispatch, error) {
	return flow.store.PreparePVEUnlockDispatch(ctx, operation.ID)
}
func (flow pveUnlockFlow) Complete(ctx context.Context, dispatch store.OperationDispatch) (domain.Operation, error) {
	return flow.store.CompletePVEUnlock(ctx, dispatch.OperationID)
}
func (pveUnlockFlow) Accepts(method nodeproto.Method) bool {
	return method == nodeproto.MethodPVEGuestUnlock
}
