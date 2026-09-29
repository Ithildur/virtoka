package rpc

import (
	"context"
	"errors"
	"fmt"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/node/provider"
	nodestate "github.com/Ithildur/virtoka/internal/node/state"
	"github.com/Ithildur/virtoka/internal/nodeproto"
)

type pveGuestUnlockDriver interface {
	lifecycleObserver
	UnlockGuest(context.Context, nodeproto.PVEGuestUnlockRequest) (nodeproto.LifecycleObservation, error)
}

func (server *Server) inspectPVEGuestLock(ctx context.Context, frame nodeproto.Frame) (any, *nodeproto.Error) {
	request, err := nodeproto.DecodePayload[nodeproto.PVEGuestLockRequest](frame.Payload, 64<<10)
	if err != nil || request.Target.Validate() != nil || request.Target.PVE == nil || request.BindingGeneration == 0 {
		return nil, invalidPayload()
	}
	driver, ok := server.driver.(pveGuestUnlockDriver)
	if !ok {
		return nil, &nodeproto.Error{Code: "capability_missing", Message: "PVE guest unlock is unavailable"}
	}
	observation, err := driver.ObserveLifecycle(ctx, nodeproto.LifecycleRequest{Target: request.Target,
		Operation: nodeproto.OperationMeta{BindingGeneration: request.BindingGeneration}})
	if err != nil {
		return nil, &nodeproto.Error{Code: "provider_unavailable", Message: "PVE lock inspection failed", Retryable: true}
	}
	return observation, nil
}

func (server *Server) unlockPVEGuest(ctx context.Context, frame nodeproto.Frame) (any, *nodeproto.Error) {
	request, err := nodeproto.DecodePayload[nodeproto.PVEGuestUnlockRequest](frame.Payload, 64<<10)
	if err != nil || request.Operation.Validate() != nil || frame.Header.OperationID != string(request.Operation.OperationID) {
		return nil, invalidPayload()
	}
	digest, err := nodeproto.PVEGuestUnlockInputDigest(request)
	if err != nil || digest != request.Operation.InputDigest {
		return nil, invalidPayload()
	}
	driver, ok := server.driver.(pveGuestUnlockDriver)
	if !ok {
		return nil, &nodeproto.Error{Code: "capability_missing", Message: "PVE guest unlock is unavailable"}
	}
	// This administrative lock repair must not compete for the uncertain
	// operation's backend lock. The PVE configuration flock owns the mutation.
	operation, reused, err := server.state.BeginOperation(nodestate.Operation{ID: request.Operation.OperationID,
		Method: nodeproto.MethodPVEGuestUnlock, BindingGeneration: request.Operation.BindingGeneration,
		InputDigest: digest, Intent: frame.Payload, Resources: []nodestate.Resource{{Kind: domain.ResourceKindBackend,
			ID: fmt.Sprintf("pve_unlock_%s_%d", request.Target.PVE.GuestType, request.Target.PVE.VMID)}}})
	if err != nil {
		return nil, &nodeproto.Error{Code: "operation_conflict", Message: "PVE unlock identity conflicts"}
	}
	if _, busy := server.operationCalls.LoadOrStore(operation.ID, struct{}{}); busy {
		current, _ := server.state.Operation(operation.ID)
		return operationStatus(current), nil
	}
	defer server.operationCalls.Delete(operation.ID)
	if reused && operation.State != domain.OperationStateQueued {
		return operationStatus(operation), nil
	}
	for _, other := range server.state.ActiveOperations() {
		if other.ID == operation.ID {
			continue
		}
		for _, resource := range other.Resources {
			if resource.Kind != domain.ResourceKindServer || resource.ID != string(request.Target.ServerID) {
				continue
			}
			_, running := server.operationCalls.Load(other.ID)
			if running {
				finished, err := server.state.FinishOperation(operation.ID, domain.OperationStateFailed, "provider_rejected", "provider_busy")
				if err != nil {
					return nil, internalFailure()
				}
				return operationStatus(finished), nil
			}
		}
	}
	operation, err = server.state.BeginProviderDispatch(operation.ID, "intent_durable", "unlock_dispatching", "unlock_result_unknown")
	if err != nil {
		return nil, internalFailure()
	}
	_, unlockErr := driver.UnlockGuest(ctx, request)
	state, phase, code := domain.OperationStateSucceeded, "provider_succeeded", ""
	if unlockErr != nil {
		state, phase, code = domain.OperationStateUncertain, "unlock_dispatching", "unlock_result_unknown"
		if errors.Is(unlockErr, provider.ErrConfigChanged) || errors.Is(unlockErr, provider.ErrProviderBusy) || errors.Is(unlockErr, provider.ErrInvalidTarget) {
			state, phase, code = domain.OperationStateFailed, "provider_rejected", "config_changed"
			if errors.Is(unlockErr, provider.ErrProviderBusy) {
				code = "provider_busy"
			}
		}
	}
	finished, err := server.state.FinishOperation(operation.ID, state, phase, code)
	if err != nil {
		return nil, internalFailure()
	}
	return operationStatus(finished), nil
}

func (server *Server) reconcilePVEUnlock(ctx context.Context, operation nodestate.Operation) {
	if _, busy := server.operationCalls.LoadOrStore(operation.ID, struct{}{}); busy {
		return
	}
	defer server.operationCalls.Delete(operation.ID)
	current, exists := server.state.Operation(operation.ID)
	if !exists || current.State.Terminal() {
		return
	}
	request, err := nodeproto.DecodePayload[nodeproto.PVEGuestUnlockRequest](current.Intent, 64<<10)
	driver, ok := server.driver.(pveGuestUnlockDriver)
	if err != nil || !ok {
		return
	}
	digest, err := nodeproto.PVEGuestUnlockInputDigest(request)
	if err != nil || digest != current.InputDigest || request.Operation.OperationID != current.ID {
		return
	}
	observation, err := driver.ObserveLifecycle(ctx, nodeproto.LifecycleRequest{Target: request.Target, Operation: request.Operation})
	if err != nil || observation.Active || observation.Pending {
		return
	}
	if observation.Exists && observation.Lock == "" {
		server.persistOperationOutcome(current, domain.OperationStateSucceeded, "lock_removed", "")
	} else {
		server.persistOperationOutcome(current, domain.OperationStateFailed, "unlock_incomplete", "unlock_not_completed")
	}
}
