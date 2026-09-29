package rpc

import (
	"context"
	"errors"
	"fmt"

	"github.com/Ithildur/virtoka/internal/domain"
	nodestate "github.com/Ithildur/virtoka/internal/node/state"
	"github.com/Ithildur/virtoka/internal/nodeproto"
)

func (server *Server) recoverProvision(ctx context.Context, operation nodestate.Operation) {
	var task nodeproto.ProviderTask
	var err error
	switch server.state.Identity().Profile {
	case domain.NodeProfilePVE:
		request, decodeErr := nodeproto.DecodePayload[nodeproto.PVEProvisionRequest](operation.Intent, 1<<20)
		driver, ok := server.driver.(pveProvisionRecoveryDriver)
		if decodeErr != nil || request.ValidateIntent() != nil || !ok ||
			request.Operation.OperationID != operation.ID || request.Operation.InputDigest != operation.InputDigest {
			server.recordReconcileError(operation, "provision_recovery_unavailable", fmt.Errorf("PVE provision recovery requires a valid persisted intent and Driver"))
			return
		}
		task, err = driver.RecoverProvision(ctx, request)
	case domain.NodeProfileNativeQEMU:
		request, decodeErr := nodeproto.DecodePayload[nodeproto.NativeProvisionRequest](operation.Intent, 1<<20)
		driver, ok := server.driver.(nativeProvisionRecoveryDriver)
		if decodeErr != nil || request.ValidateIntent() != nil || !ok ||
			request.Operation.OperationID != operation.ID || request.Operation.InputDigest != operation.InputDigest {
			server.recordReconcileError(operation, "provision_recovery_unavailable", fmt.Errorf("Native provision recovery requires a valid persisted intent and Driver"))
			return
		}
		task, err = driver.RecoverProvision(ctx, request)
	default:
		return
	}
	if err != nil {
		server.recordReconcileError(operation, "provider_provision_uncertain", err)
		return
	}
	if !task.Complete || !task.Succeeded || task.Reference == "" {
		server.recordReconcileError(operation, "provider_provision_uncertain", fmt.Errorf("Provider creation is not confirmed complete"))
		return
	}
	accepted, err := server.state.RecordProviderAcceptanceAfterDispatch(operation.ID, operation.Phase, task.Reference, "provider_accepted")
	if err != nil {
		server.logOperationPersistenceError(operation, domain.OperationStateRunning, "provider_accepted", err)
		return
	}
	server.reconcileProvision(ctx, accepted, task)
}

func (server *Server) recordReconcileError(operation nodestate.Operation, code string, cause error) {
	if errors.Is(cause, context.Canceled) {
		return
	}
	changed, err := server.state.RecordOperationObservationError(operation, code)
	if err != nil {
		server.logOperationPersistenceError(operation, domain.OperationStateUncertain, operation.Phase, err)
		return
	}
	if changed && server.logger != nil {
		server.logger.Warn("Node operation readback is uncertain", "operation_id", operation.ID,
			"method", operation.Method, "phase", operation.Phase, "error_code", code, "error", cause)
	}
}
