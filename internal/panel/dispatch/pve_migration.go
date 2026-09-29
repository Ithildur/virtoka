package dispatch

import (
	"context"
	"errors"
	"fmt"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/nodeproto"
	"github.com/Ithildur/virtoka/internal/panel/store"
)

type pveMigrationFlow struct {
	store *store.Platform
	node  NodeCaller
}

func (pveMigrationFlow) Preflight(_ context.Context, operation domain.Operation, _ domain.HostID) (domain.Operation, bool, error) {
	return operation, true, nil
}

func (flow pveMigrationFlow) Prepare(ctx context.Context, operation domain.Operation, _ domain.HostID) (store.OperationDispatch, error) {
	return flow.store.GetOperationDispatch(ctx, operation.ID)
}

func (flow pveMigrationFlow) Complete(ctx context.Context, dispatch store.OperationDispatch) (domain.Operation, error) {
	request, err := nodeproto.DecodePayload[nodeproto.PVEMigrateRequest](dispatch.Payload, 1<<20)
	if err != nil {
		return domain.Operation{}, err
	}
	if err := (lifecycleFlow{store: flow.store, node: flow.node}).stopMeterSources(ctx,
		request.CurrentTarget.ServerID, dispatch.HostID, domain.CounterBoundaryMigration, ""); err != nil {
		return domain.Operation{}, err
	}
	var changes *store.PVEMigrationNetworkReadback
	if request.ChangesAddresses {
		changes, err = flow.changeAddresses(ctx, dispatch.OperationID, *request.CurrentTarget.PVE)
		if err != nil {
			return domain.Operation{}, err
		}
		if changes == nil {
			return flow.store.GetOperation(ctx, dispatch.OperationID)
		}
	}
	completed, err := flow.store.CompletePVEMigration(ctx, dispatch.OperationID, changes)
	return completed.Operation, err
}

func (flow pveMigrationFlow) changeAddresses(ctx context.Context, operationID domain.OperationID, target domain.PVEBindingRef) (*store.PVEMigrationNetworkReadback, error) {
	hostID, requests, err := flow.store.PreparePVEMigrationNICChanges(ctx, operationID)
	if err != nil {
		return nil, err
	}
	readback := &store.PVEMigrationNetworkReadback{Statuses: make([]nodeproto.OperationStatus, 0, len(requests))}
	for _, request := range requests {
		var status nodeproto.OperationStatus
		if err := flow.node.Call(ctx, hostID, nodeproto.ProtocolBusinessV1, nodeproto.MethodServerNICChange,
			request.Operation.OperationID, request, &status); err != nil {
			return nil, err
		}
		if status.State == domain.OperationStateQueued || status.State == domain.OperationStateRunning {
			return nil, nil
		}
		if status.State != domain.OperationStateSucceeded {
			return nil, errors.Join(fmt.Errorf("%w: PVE destination NIC change %s: %s", store.ErrOperationUncertain, status.State, status.ErrorCode),
				flow.store.MarkPVEMigrationNetworkUncertain(ctx, operationID))
		}
		readback.Statuses = append(readback.Statuses, status)
	}
	if err := flow.node.Call(ctx, hostID, nodeproto.ProtocolBusinessV1, nodeproto.MethodPVEBackendInspect, "",
		nodeproto.PVEBackendLocateRequest{GuestType: target.GuestType, VMID: target.VMID}, &readback.Inspection); err != nil {
		return nil, err
	}
	return readback, nil
}

func (pveMigrationFlow) Accepts(method nodeproto.Method) bool {
	return method == nodeproto.MethodServerMigrate
}
