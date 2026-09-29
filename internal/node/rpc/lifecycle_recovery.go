package rpc

import (
	"context"
	"fmt"

	"github.com/Ithildur/virtoka/internal/domain"
	nodestate "github.com/Ithildur/virtoka/internal/node/state"
	"github.com/Ithildur/virtoka/internal/nodeproto"
)

type lifecycleObserver interface {
	ObserveLifecycle(context.Context, nodeproto.LifecycleRequest) (nodeproto.LifecycleObservation, error)
}

type destroyRecoveryDriver interface {
	RecoverDestroy(context.Context, nodeproto.LifecycleRequest) (nodeproto.ProviderTask, error)
}

func lifecycleMethod(method nodeproto.Method) bool {
	switch method {
	case nodeproto.MethodServerStart, nodeproto.MethodServerSuspend, nodeproto.MethodServerUnsuspend, nodeproto.MethodServerShutdown, nodeproto.MethodServerPowerOff,
		nodeproto.MethodServerReboot, nodeproto.MethodServerDestroy:
		return true
	default:
		return false
	}
}

func lifecycleIntent(operation nodestate.Operation) (nodeproto.LifecycleRequest, error) {
	request, err := nodeproto.DecodePayload[nodeproto.LifecycleRequest](operation.Intent, 8<<20)
	if err != nil || !lifecycleMethod(operation.Method) {
		return request, fmt.Errorf("invalid lifecycle intent")
	}
	digest, err := nodeproto.LifecycleInputDigest(operation.Method, request)
	if err != nil || digest != operation.InputDigest || request.Operation.OperationID != operation.ID {
		return request, fmt.Errorf("lifecycle identity changed")
	}
	return request, nil
}

func (server *Server) reconcileLifecycle(ctx context.Context, operation nodestate.Operation) {
	if _, busy := server.operationCalls.LoadOrStore(operation.ID, struct{}{}); busy {
		return
	}
	defer server.operationCalls.Delete(operation.ID)
	current, exists := server.state.Operation(operation.ID)
	if !exists || current.State.Terminal() || current.ProviderTaskRef != "" {
		return
	}
	operation = current
	request, err := lifecycleIntent(operation)
	driver, ok := server.driver.(lifecycleObserver)
	if err != nil || !ok {
		return
	}
	observation, err := driver.ObserveLifecycle(ctx, request)
	if err != nil {
		server.recordReconcileError(operation, "lifecycle_observation_unavailable", err)
		return
	}
	if observation.Active || observation.Lock != "" {
		return
	}
	if operation.Method == nodeproto.MethodServerDestroy {
		if recovery, ok := server.driver.(destroyRecoveryDriver); ok && request.Target.Native != nil {
			task, err := recovery.RecoverDestroy(ctx, request)
			if err != nil {
				server.recordReconcileError(operation, "destroy_cleanup_incomplete", err)
				return
			}
			if !task.Complete || !task.Succeeded {
				return
			}
		} else {
			// PVE storage discovery can omit unavailable storage. A missing
			// configuration is not a receipt for deletion of every disk.
			return
		}
		server.persistOperationOutcome(operation, domain.OperationStateSucceeded, "provider_succeeded", "")
		return
	}
	if !observation.Exists {
		server.persistOperationOutcome(operation, domain.OperationStateFailed, "execution_stopped", "execution_result_unknown")
		return
	}
	suspendedPower := domain.PowerStatePaused
	if request.ForceStop {
		suspendedPower = domain.PowerStateStopped
	}
	reached := operation.Method == nodeproto.MethodServerStart && observation.Power == domain.PowerStateRunning ||
		operation.Method == nodeproto.MethodServerSuspend && observation.Suspended && observation.Power == suspendedPower ||
		operation.Method == nodeproto.MethodServerUnsuspend && !observation.Suspended && (observation.Power == domain.PowerStateRunning || observation.Power == domain.PowerStateStopped) ||
		(operation.Method == nodeproto.MethodServerShutdown || operation.Method == nodeproto.MethodServerPowerOff) && observation.Power == domain.PowerStateStopped
	if reached && request.NativePolicy != nil {
		matches, err := server.inspectNICPolicySnapshot(ctx, *request.NativePolicy)
		reached = err == nil && matches
	}
	if reached && !observation.Pending {
		server.persistOperationOutcome(operation, domain.OperationStateSucceeded, "target_state_observed", "")
	} else {
		server.persistOperationOutcome(operation, domain.OperationStateFailed, "execution_stopped", "execution_result_unknown")
	}
}

func (server *Server) inspectLifecycle(ctx context.Context, frame nodeproto.Frame, resolve bool) (any, *nodeproto.Error) {
	request, err := nodeproto.DecodePayload[nodeproto.OperationInspectRequest](frame.Payload, 64<<10)
	if err != nil || request.OperationID == "" || request.InputDigest == "" || frame.Header.OperationID != string(request.OperationID) {
		return nil, invalidPayload()
	}
	if operation, exists := server.state.Operation(request.OperationID); exists && operation.InputDigest == request.InputDigest && server.deletionRecovery(operation) {
		return server.inspectDeletion(operation, request, resolve)
	}
	if _, busy := server.operationCalls.LoadOrStore(request.OperationID, struct{}{}); busy {
		return nil, &nodeproto.Error{Code: "operation_conflict", Message: "Lifecycle execution is still active"}
	}
	defer server.operationCalls.Delete(request.OperationID)
	operation, exists := server.state.Operation(request.OperationID)
	if exists && operation.InputDigest == request.InputDigest && operation.Method == nodeproto.MethodServerVolumeChange {
		return server.inspectVolumeRetention(ctx, operation, request, resolve)
	}
	if !exists || operation.InputDigest != request.InputDigest || !lifecycleMethod(operation.Method) {
		return nil, &nodeproto.Error{Code: "operation_conflict", Message: "Lifecycle intent does not match"}
	}
	if resolve {
		return nil, &nodeproto.Error{Code: "capability_missing", Message: "Power operations finish automatically after execution stops"}
	}
	intent, err := lifecycleIntent(operation)
	driver, ok := server.driver.(lifecycleObserver)
	if err != nil || !ok {
		return nil, &nodeproto.Error{Code: "capability_missing", Message: "Lifecycle inspection is unavailable"}
	}
	observation, err := driver.ObserveLifecycle(ctx, intent)
	if err != nil {
		return nil, &nodeproto.Error{Code: "provider_unavailable", Message: "Lifecycle evidence is unavailable", Retryable: true}
	}
	return nodeproto.OperationInspection{Operation: operationStatus(operation), Observation: observation}, nil
}
