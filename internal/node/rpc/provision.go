package rpc

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/node/provider"
	nodestate "github.com/Ithildur/virtoka/internal/node/state"
	"github.com/Ithildur/virtoka/internal/nodeproto"
)

func (server *Server) provision(ctx context.Context, frame nodeproto.Frame) (any, *nodeproto.Error) {
	if server.state.Identity().Profile == domain.NodeProfileNativeQEMU {
		return server.provisionNative(ctx, frame)
	}
	return server.provisionPVE(ctx, frame)
}

func (server *Server) provisionPVE(ctx context.Context, frame nodeproto.Frame) (any, *nodeproto.Error) {
	defer clear(frame.Payload)
	request, err := nodeproto.DecodePayload[nodeproto.PVEProvisionRequest](frame.Payload, 1<<20)
	if err != nil || request.Validate() != nil || frame.Header.OperationID != string(request.Operation.OperationID) {
		return nil, invalidPayload()
	}
	defer clearInitialCredential(request.InitialCredential)
	digest, err := nodeproto.PVEProvisionInputDigest(request)
	if err != nil || digest != request.Operation.InputDigest {
		return nil, &nodeproto.Error{Code: "input_digest_mismatch", Message: "Operation input digest does not match typed input"}
	}
	driver, ok := server.driver.(pveProvisionDriver)
	if !ok || server.state.Identity().Profile != domain.NodeProfilePVE {
		return nil, &nodeproto.Error{Code: "capability_missing", Message: "PVE provisioning is unavailable"}
	}
	backend, err := backendResource(request.Target)
	if err != nil {
		return nil, invalidPayload()
	}
	intent, err := json.Marshal(request.DurableIntent())
	if err != nil {
		return nil, internalFailure()
	}
	operation, _, err := server.state.BeginOperationWithInput(nodestate.Operation{
		ID: request.Operation.OperationID, InputDigest: request.Operation.InputDigest,
		Method: frame.Header.Method, BindingGeneration: request.Operation.BindingGeneration,
		Intent: intent,
		Resources: []nodestate.Resource{
			{Kind: domain.ResourceKindServer, ID: string(request.Target.ServerID), Generation: request.Operation.BindingGeneration},
			backend,
		},
	}, frame.Payload)
	if err != nil {
		if errors.Is(err, nodestate.ErrConflict) {
			return nil, &nodeproto.Error{Code: "operation_conflict", Message: "Operation identity or local resource lock conflicts"}
		}
		return nil, internalFailure()
	}
	if !server.rememberInitialCredential(operation.ID, request.InitialCredential) {
		return nil, &nodeproto.Error{Code: "operation_conflict", Message: "Operation credential differs from the active intent"}
	}
	execution := request.DurableIntent()
	return server.queueProviderWork(operation, func(ctx context.Context, operation nodestate.Operation) (any, *nodeproto.Error) {
		request := execution
		if !server.restoreInitialCredential(operation.ID, request.InitialCredential) {
			return nil, internalFailure()
		}
		defer clearInitialCredential(request.InitialCredential)
		operation, err = server.state.BeginProviderDispatch(operation.ID, "intent_durable", "provider_write_started", "provider_write_uncertain")
		if err != nil {
			return nil, internalFailure()
		}
		task, dispatchErr := driver.StartProvision(ctx, request)
		if dispatchErr != nil {
			state := domain.OperationStateUncertain
			phase := "provider_acceptance_unknown"
			code := "provider_dispatch_uncertain"
			switch {
			case errors.Is(dispatchErr, provider.ErrGuestTimezoneUnsupported):
				code = "guest_timezone_unsupported"
			case errors.Is(dispatchErr, provider.ErrProviderUnavailable):
				code = "provider_unavailable"
			case errors.Is(dispatchErr, provider.ErrCapabilityMissing), errors.Is(dispatchErr, provider.ErrInvalidTarget),
				errors.Is(dispatchErr, provider.ErrOwnershipConflict):
				code = "provider_target_invalid"
			}
			if code != "provider_dispatch_uncertain" {
				state, phase = domain.OperationStateFailed, "provider_rejected"
			}
			operation, err = server.state.FinishOperation(operation.ID, state, phase, code)
			if err != nil {
				return nil, internalFailure()
			}
			if operation.State.Terminal() {
				server.forgetInitialCredential(operation.ID)
			}
			return operationStatus(operation), nil
		}
		if task.Reference == "" || len(task.Reference) > 512 || strings.ContainsAny(task.Reference, "\x00\r\n") {
			operation, err = server.state.FinishOperation(operation.ID, domain.OperationStateUncertain,
				"provider_acceptance_invalid", "provider_task_identity_invalid")
			if err != nil {
				return nil, internalFailure()
			}
			return operationStatus(operation), nil
		}
		operation, err = server.state.RecordProviderAcceptanceAfterDispatch(operation.ID, "provider_write_started", task.Reference, "provider_accepted")
		if err != nil {
			return nil, internalFailure()
		}
		if task.Complete {
			operation = server.finishProvision(ctx, operation, request, task, driver)
		}
		return operationStatus(operation), nil
	})
}

func (server *Server) provisionNative(ctx context.Context, frame nodeproto.Frame) (any, *nodeproto.Error) {
	defer clear(frame.Payload)
	request, err := nodeproto.DecodePayload[nodeproto.NativeProvisionRequest](frame.Payload, 1<<20)
	if err != nil || request.Validate() != nil || frame.Header.OperationID != string(request.Operation.OperationID) {
		return nil, invalidPayload()
	}
	defer clearInitialCredential(request.InitialCredential)
	digest, err := nodeproto.NativeProvisionInputDigest(request)
	if err != nil || digest != request.Operation.InputDigest {
		return nil, &nodeproto.Error{Code: "input_digest_mismatch", Message: "Operation input digest does not match typed input"}
	}
	driver, ok := server.driver.(nativeProvisionDriver)
	if !ok {
		return nil, &nodeproto.Error{Code: "capability_missing", Message: "Native provisioning is unavailable"}
	}
	intent, err := json.Marshal(request.DurableIntent())
	if err != nil {
		return nil, internalFailure()
	}
	durableFrame := frame
	durableFrame.Payload = intent
	operation, _, failure := server.beginProviderOperationWithInput(durableFrame, request.Operation, request.Target, nil, frame.Payload)
	if failure != nil {
		return nil, failure
	}
	if !server.rememberInitialCredential(operation.ID, request.InitialCredential) {
		return nil, &nodeproto.Error{Code: "operation_conflict", Message: "Operation credential differs from the active intent"}
	}
	execution := request.DurableIntent()
	return server.queueProviderWork(operation, func(ctx context.Context, operation nodestate.Operation) (any, *nodeproto.Error) {
		request := execution
		if !server.restoreInitialCredential(operation.ID, request.InitialCredential) {
			return nil, internalFailure()
		}
		defer clearInitialCredential(request.InitialCredential)
		operation, err = server.state.BeginProviderDispatch(operation.ID, "intent_durable", "provider_write_started", "provider_write_uncertain")
		if err != nil {
			return nil, internalFailure()
		}
		task, dispatchErr := driver.StartProvision(ctx, request)
		if dispatchErr != nil {
			operation, failure = server.finishDispatchError(operation, dispatchErr, "provider_provision_uncertain")
			if failure != nil {
				return nil, failure
			}
			if operation.State.Terminal() {
				server.forgetInitialCredential(operation.ID)
			}
			return operationStatus(operation), nil
		}
		operation, failure = server.acceptProviderTask(operation, task)
		if failure != nil {
			return nil, failure
		}
		if task.Complete {
			operation = server.finishNativeProvision(ctx, operation, request, task, driver)
		}
		return operationStatus(operation), nil
	})
}

func (server *Server) finishProvision(parent context.Context, operation nodestate.Operation, request nodeproto.PVEProvisionRequest, task nodeproto.ProviderTask, driver pveProvisionDriver) nodestate.Operation {
	if !task.Succeeded {
		finished, err := server.state.FinishOperation(operation.ID, domain.OperationStateUncertain,
			"provider_failed_with_possible_resources", "provider_provision_uncertain")
		if err == nil {
			return finished
		}
		return operation
	}
	finalizeContext, cancel := context.WithTimeout(parent, 2*time.Minute)
	defer cancel()
	result, err := driver.FinalizeProvision(finalizeContext, request)
	if err != nil {
		finished, finishErr := server.state.FinishOperation(operation.ID, domain.OperationStateUncertain,
			"provider_finalize_uncertain", "provider_provision_uncertain")
		if finishErr == nil {
			return finished
		}
		return operation
	}
	rawResult, err := json.Marshal(result)
	if err != nil {
		finished, finishErr := server.state.FinishOperation(operation.ID, domain.OperationStateUncertain,
			"provider_result_invalid", "provider_provision_uncertain")
		if finishErr == nil {
			return finished
		}
		return operation
	}
	finished, err := server.state.FinishOperationWithResult(operation.ID, domain.OperationStateSucceeded, "provider_succeeded", "", rawResult)
	if err == nil {
		return finished
	}
	return operation
}

func (server *Server) finishNativeProvision(parent context.Context, operation nodestate.Operation, request nodeproto.NativeProvisionRequest, task nodeproto.ProviderTask, driver nativeProvisionDriver) nodestate.Operation {
	if !task.Succeeded {
		finished, err := server.state.FinishOperation(operation.ID, domain.OperationStateUncertain,
			"provider_failed_with_possible_resources", "provider_provision_uncertain")
		if err == nil {
			return finished
		}
		return operation
	}
	finalizeContext, cancel := context.WithTimeout(parent, 2*time.Minute)
	defer cancel()
	result, err := driver.FinalizeProvision(finalizeContext, request)
	if err != nil || result.Validate() != nil {
		finished, finishErr := server.state.FinishOperation(operation.ID, domain.OperationStateUncertain,
			"provider_finalize_uncertain", "provider_provision_uncertain")
		if finishErr == nil {
			return finished
		}
		return operation
	}
	rawResult, err := json.Marshal(result)
	if err != nil {
		return operation
	}
	finished, err := server.state.FinishOperationWithResult(operation.ID, domain.OperationStateSucceeded,
		"provider_succeeded", "", rawResult)
	if err == nil {
		return finished
	}
	return operation
}
