package control

import (
	"context"
	"errors"
	"fmt"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/nodeproto"
	"github.com/Ithildur/virtoka/internal/panel/nodeclient"
	"github.com/Ithildur/virtoka/internal/panel/store"
)

// OperationNode reads and resolves only typed, existing Node operations.
type OperationNode interface {
	Call(context.Context, domain.HostID, nodeproto.Protocol, nodeproto.Method, domain.OperationID, any, any) error
}

// InspectExecution returns backend evidence only to an administrator or operator.
func (service *OperationService) InspectExecution(ctx context.Context, actor domain.AuthPrincipal, id domain.OperationID) (nodeproto.OperationInspection, error) {
	var result nodeproto.OperationInspection
	_, dispatch, err := service.recoveryAccess(ctx, actor, id)
	if err != nil {
		return result, err
	}
	err = service.node.Call(ctx, dispatch.HostID, nodeproto.ProtocolBusinessV1, nodeproto.MethodOperationInspect, id,
		nodeproto.OperationInspectRequest{OperationID: id, InputDigest: dispatch.InputDigest}, &result)
	if err != nil {
		return result, recoveryNodeError(err)
	}
	if result.Operation.OperationID != id || result.Operation.InputDigest != dispatch.InputDigest {
		return result, ErrProviderUnavailable
	}
	return result, nil
}

func (service *OperationService) recoveryAccess(ctx context.Context, actor domain.AuthPrincipal, id domain.OperationID) (domain.Operation, store.OperationDispatch, error) {
	if !actor.HasScope("operations:write") || (actor.Role != domain.RoleAdministrator && actor.Role != domain.RoleOperator) {
		return domain.Operation{}, store.OperationDispatch{}, ErrForbidden
	}
	operation, _, err := service.operationAccess(ctx, actor, id, true)
	if err != nil {
		return operation, store.OperationDispatch{}, err
	}
	if operation.Type != domain.OperationTypeBackupDelete {
		return service.lifecycleAccess(ctx, actor, id)
	}
	dispatch, err := service.store.GetOperationDispatch(ctx, id)
	if err != nil {
		return operation, dispatch, err
	}
	host, err := service.store.GetHost(ctx, dispatch.HostID)
	if err != nil {
		return operation, dispatch, err
	}
	if host.InstallationID != dispatch.InstallationID || dispatch.Method != nodeproto.MethodBackupDelete {
		return operation, dispatch, ErrOperationUncertain
	}
	return operation, dispatch, nil
}

func (service *OperationService) lifecycleAccess(ctx context.Context, actor domain.AuthPrincipal, id domain.OperationID) (domain.Operation, store.OperationDispatch, error) {
	if !actor.HasScope("operations:write") || (actor.Role != domain.RoleAdministrator && actor.Role != domain.RoleOperator) {
		return domain.Operation{}, store.OperationDispatch{}, ErrForbidden
	}
	operation, _, err := service.operationAccess(ctx, actor, id, true)
	if err != nil {
		return operation, store.OperationDispatch{}, err
	}
	switch operation.Type {
	case domain.OperationTypeServerStart, domain.OperationTypeServerShutdown, domain.OperationTypeServerPowerOff,
		domain.OperationTypeServerReboot, domain.OperationTypeServerSuspend, domain.OperationTypeServerUnsuspend, domain.OperationTypeServerDestroy, domain.OperationTypeServerVolumeChange:
	default:
		return operation, store.OperationDispatch{}, ErrOperationUncertain
	}
	dispatch, err := service.store.GetOperationDispatch(ctx, id)
	if err != nil {
		return operation, dispatch, err
	}
	serverID, err := service.store.OperationServerID(ctx, operation)
	if err != nil {
		return operation, dispatch, err
	}
	binding, err := service.store.CurrentBinding(ctx, serverID)
	if err != nil {
		return operation, dispatch, err
	}
	if binding.HostID != dispatch.HostID || binding.Generation != operation.BindingGeneration {
		return operation, dispatch, ErrOperationUncertain
	}
	host, err := service.store.GetHost(ctx, dispatch.HostID)
	if err != nil {
		return operation, dispatch, err
	}
	if host.InstallationID != dispatch.InstallationID {
		return operation, dispatch, ErrOperationUncertain
	}
	return operation, dispatch, nil
}

func recoveryNodeError(err error) error {
	if remote, ok := errors.AsType[*nodeclient.RemoteError](err); ok {
		switch remote.Code {
		case "operation_conflict", "config_changed", "ownership_conflict":
			return ErrConfigChanged
		case "capability_missing":
			return ErrCapabilityMissing
		case "provider_unavailable":
			return ErrProviderUnavailable
		}
	}
	return fmt.Errorf("%w: %v", ErrHostUnreachable, err)
}
