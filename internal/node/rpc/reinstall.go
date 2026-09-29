package rpc

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/node/provider"
	nodestate "github.com/Ithildur/virtoka/internal/node/state"
	"github.com/Ithildur/virtoka/internal/nodeproto"
)

func (server *Server) reinstall(ctx context.Context, frame nodeproto.Frame) (any, *nodeproto.Error) {
	defer clear(frame.Payload)
	request, err := nodeproto.DecodePayload[nodeproto.ServerReinstallRequest](frame.Payload, 1<<20)
	if err != nil || request.Validate() != nil || frame.Header.OperationID != string(request.Operation.OperationID) {
		return nil, invalidPayload()
	}
	credential := reinstallInitialCredential(&request)
	defer clearInitialCredential(credential)
	digest, err := nodeproto.ServerReinstallInputDigest(request)
	if err != nil || digest != request.Operation.InputDigest {
		return nil, &nodeproto.Error{Code: "input_digest_mismatch", Message: "Operation input digest does not match typed input"}
	}
	profile := server.state.Identity().Profile
	if profile == domain.NodeProfilePVE && request.PVE == nil ||
		profile == domain.NodeProfileNativeQEMU && request.Native == nil {
		return nil, &nodeproto.Error{Code: "capability_missing", Message: "reinstall request does not match the fixed Node profile"}
	}
	currentBackend, err := backendResource(request.CurrentTarget)
	if err != nil {
		return nil, invalidPayload()
	}
	resources := []nodestate.Resource{
		{Kind: domain.ResourceKindServer, ID: string(request.CurrentTarget.ServerID), Generation: request.CurrentGeneration},
		currentBackend,
	}
	var replacement nodeproto.ServerTarget
	if request.PVE != nil {
		replacement = request.PVE.Target
	} else {
		replacement = request.Native.Target
	}
	replacementBackend, err := backendResource(replacement)
	if err != nil {
		return nil, invalidPayload()
	}
	if replacementBackend != currentBackend {
		resources = append(resources, replacementBackend)
	}
	intent, err := json.Marshal(request.DurableIntent())
	if err != nil {
		return nil, internalFailure()
	}
	operation, _, err := server.state.BeginOperationWithInput(nodestate.Operation{
		ID: request.Operation.OperationID, InputDigest: request.Operation.InputDigest,
		Method: frame.Header.Method, BindingGeneration: request.Operation.BindingGeneration,
		Intent: intent, Resources: resources,
	}, frame.Payload)
	if err != nil {
		if errors.Is(err, nodestate.ErrConflict) {
			return nil, &nodeproto.Error{Code: "operation_conflict", Message: "Operation identity or local resource lock conflicts"}
		}
		return nil, internalFailure()
	}
	if !server.rememberInitialCredential(operation.ID, credential) {
		return nil, &nodeproto.Error{Code: "operation_conflict", Message: "Operation credential differs from the active intent"}
	}
	execution := request.DurableIntent()
	return server.queueProviderWork(operation, func(ctx context.Context, operation nodestate.Operation) (any, *nodeproto.Error) {
		request := execution
		credential := reinstallInitialCredential(&request)
		if !server.restoreInitialCredential(operation.ID, credential) {
			return nil, internalFailure()
		}
		defer clearInitialCredential(credential)
		if request.PVE != nil {
			operation = server.startPVEReinstall(ctx, operation, request)
			return operationStatus(operation), nil
		}
		operation = server.startNativeReinstall(ctx, operation, request)
		return operationStatus(operation), nil
	})
}

func (server *Server) startPVEReinstall(ctx context.Context, operation nodestate.Operation,
	request nodeproto.ServerReinstallRequest) nodestate.Operation {
	driver, ok := server.driver.(pveReinstallDriver)
	if !ok {
		return server.failKnownReinstall(operation, request, provider.ErrCapabilityMissing)
	}
	needsStop, err := driver.PrepareReinstall(ctx, request)
	if err != nil {
		return server.failKnownReinstall(operation, request, err)
	}
	if !needsStop {
		return server.dispatchPVEReinstallDelete(ctx, operation, request, false)
	}
	dispatching, err := server.state.BeginProviderDispatch(operation.ID, "intent_durable",
		"reinstall_stop_dispatching", "provider_reinstall_uncertain")
	if err != nil {
		return operation
	}
	task, dispatchErr := server.driver.StartLifecycle(ctx, nodeproto.MethodServerPowerOff,
		request.CurrentTarget, request.CurrentGeneration)
	if dispatchErr != nil || !validProviderTaskReference(task.Reference) {
		return dispatching
	}
	accepted, err := server.state.RecordProviderAcceptanceAfterDispatch(operation.ID,
		"reinstall_stop_dispatching", task.Reference, "reinstall_stop_accepted")
	if err != nil {
		return dispatching
	}
	if task.Complete {
		return server.advanceReinstall(ctx, accepted, request, task)
	}
	return accepted
}

func (server *Server) dispatchPVEReinstallDelete(ctx context.Context, operation nodestate.Operation,
	request nodeproto.ServerReinstallRequest, afterStop bool) nodestate.Operation {
	driver, ok := server.driver.(pveReinstallDriver)
	if !ok {
		return server.failKnownReinstall(operation, request, provider.ErrCapabilityMissing)
	}
	dispatching := operation
	var err error
	if afterStop {
		dispatching, err = server.state.BeginProviderTaskDispatch(operation.ID, operation.ProviderTaskRef,
			"reinstall_stop_accepted", "reinstall_delete_dispatching", "provider_reinstall_uncertain")
	} else {
		dispatching, err = server.state.BeginProviderDispatch(operation.ID, "intent_durable",
			"reinstall_delete_dispatching", "provider_reinstall_uncertain")
	}
	if err != nil {
		return operation
	}
	task, dispatchErr := driver.StartReinstallDelete(ctx, request)
	if dispatchErr != nil || !validProviderTaskReference(task.Reference) {
		return dispatching
	}
	var accepted nodestate.Operation
	if afterStop {
		accepted, err = server.state.RecordProviderTaskAcceptance(operation.ID, operation.ProviderTaskRef,
			"reinstall_delete_dispatching", task.Reference, "reinstall_delete_accepted")
	} else {
		accepted, err = server.state.RecordProviderAcceptanceAfterDispatch(operation.ID,
			"reinstall_delete_dispatching", task.Reference, "reinstall_delete_accepted")
	}
	if err != nil {
		return dispatching
	}
	if task.Complete {
		return server.advanceReinstall(ctx, accepted, request, task)
	}
	return accepted
}

func (server *Server) dispatchPVEReinstall(ctx context.Context, operation nodestate.Operation,
	request nodeproto.ServerReinstallRequest) nodestate.Operation {
	driver, ok := server.driver.(pveReinstallDriver)
	if !ok {
		return server.failKnownReinstall(operation, request, provider.ErrCapabilityMissing)
	}
	dispatching, err := server.state.BeginProviderTaskDispatch(operation.ID, operation.ProviderTaskRef,
		"reinstall_delete_accepted", "reinstall_replace_dispatching", "provider_reinstall_uncertain")
	if err != nil {
		return operation
	}
	task, dispatchErr := driver.StartReinstall(ctx, request)
	if dispatchErr != nil || !validProviderTaskReference(task.Reference) {
		return dispatching
	}
	accepted, err := server.state.RecordProviderTaskAcceptance(operation.ID, operation.ProviderTaskRef,
		"reinstall_replace_dispatching", task.Reference, "reinstall_replace_accepted")
	if err != nil {
		return dispatching
	}
	if task.Complete {
		return server.advanceReinstall(ctx, accepted, request, task)
	}
	return accepted
}

func (server *Server) startNativeReinstall(ctx context.Context, operation nodestate.Operation,
	request nodeproto.ServerReinstallRequest) nodestate.Operation {
	driver, ok := server.driver.(nativeReinstallDriver)
	if !ok {
		return server.failKnownReinstall(operation, request, provider.ErrCapabilityMissing)
	}
	if err := driver.PrepareNativeReinstall(ctx, request); err != nil {
		return server.failKnownReinstall(operation, request, err)
	}
	if request.CurrentNativeConfiguration.Firmware.TPMModel != "" {
		artifacts, err := driver.ProviderArtifacts(ctx, nodeproto.NativeProviderArtifactRequest{
			Target: request.CurrentTarget, BindingGeneration: request.CurrentGeneration,
			ExpectedConfigurationDigest: request.CurrentNativeConfigurationDigest,
		})
		if err == nil {
			err = server.state.SaveProviderArtifacts(operation.ID, artifacts)
		}
		clearNodeProviderArtifacts(artifacts)
		if err != nil {
			return server.failKnownReinstall(operation, request, err)
		}
	}
	dispatching, err := server.state.BeginProviderDispatch(operation.ID, "intent_durable",
		"reinstall_destroy_dispatching", "provider_reinstall_uncertain")
	if err != nil {
		return operation
	}
	task, dispatchErr := driver.StartReinstallDestroy(ctx, request)
	if dispatchErr != nil || !validProviderTaskReference(task.Reference) {
		return dispatching
	}
	accepted, err := server.state.RecordProviderAcceptanceAfterDispatch(operation.ID,
		"reinstall_destroy_dispatching", task.Reference, "reinstall_destroy_accepted")
	if err != nil {
		return dispatching
	}
	if task.Complete {
		return server.advanceReinstall(ctx, accepted, request, task)
	}
	return accepted
}

func (server *Server) failKnownReinstall(operation nodestate.Operation,
	request nodeproto.ServerReinstallRequest, failure error) nodestate.Operation {
	finished, internal := server.finishDispatchError(operation, failure, "provider_reinstall_uncertain")
	if internal != nil {
		return operation
	}
	if finished.State == domain.OperationStateFailed {
		server.forgetInitialCredential(operation.ID)
		if driver, ok := server.driver.(pveReinstallDriver); ok && request.PVE != nil {
			_ = driver.ForgetReinstall(request)
		}
	}
	return finished
}

func (server *Server) resumeUnacceptedReinstall(ctx context.Context, operation nodestate.Operation,
	request nodeproto.ServerReinstallRequest) nodestate.Operation {
	if request.PVE != nil {
		return server.resumeUnacceptedPVEReinstall(ctx, operation, request)
	}
	if operation.Phase != "reinstall_destroy_dispatching" {
		return operation
	}
	driver, ok := server.driver.(nativeReinstallDriver)
	if !ok {
		return operation
	}
	task, err := driver.StartReinstallDestroy(ctx, request)
	if err != nil || !validProviderTaskReference(task.Reference) {
		return operation
	}
	accepted, err := server.state.RecordProviderAcceptanceAfterDispatch(operation.ID,
		"reinstall_destroy_dispatching", task.Reference, "reinstall_destroy_accepted")
	if err != nil {
		return operation
	}
	if task.Complete {
		return server.advanceReinstall(ctx, accepted, request, task)
	}
	return accepted
}

func (server *Server) resumeUnacceptedPVEReinstall(ctx context.Context, operation nodestate.Operation,
	request nodeproto.ServerReinstallRequest) nodestate.Operation {
	driver, ok := server.driver.(pveReinstallDriver)
	if !ok {
		return operation
	}
	switch operation.Phase {
	case "intent_durable":
		return server.startPVEReinstall(ctx, operation, request)
	case "reinstall_stop_dispatching":
		needsStop, err := driver.PrepareReinstall(ctx, request)
		if err != nil {
			return operation
		}
		if needsStop {
			task, dispatchErr := server.driver.StartLifecycle(ctx, nodeproto.MethodServerPowerOff,
				request.CurrentTarget, request.CurrentGeneration)
			if dispatchErr != nil || !validProviderTaskReference(task.Reference) {
				return operation
			}
			accepted, recordErr := server.state.RecordProviderAcceptanceAfterDispatch(operation.ID,
				"reinstall_stop_dispatching", task.Reference, "reinstall_stop_accepted")
			if recordErr != nil {
				return operation
			}
			if task.Complete {
				return server.advanceReinstall(ctx, accepted, request, task)
			}
			return accepted
		}
		task, err := driver.StartReinstallDelete(ctx, request)
		if err != nil || !validProviderTaskReference(task.Reference) {
			return operation
		}
		accepted, err := server.state.RecordProviderAcceptanceAfterDispatch(operation.ID,
			"reinstall_stop_dispatching", task.Reference, "reinstall_delete_accepted")
		if err != nil {
			return operation
		}
		if task.Complete {
			return server.advanceReinstall(ctx, accepted, request, task)
		}
		return accepted
	case "reinstall_delete_dispatching":
		task, err := driver.StartReinstallDelete(ctx, request)
		if err != nil || !validProviderTaskReference(task.Reference) {
			return operation
		}
		var accepted nodestate.Operation
		if operation.ProviderTaskRef == "" {
			accepted, err = server.state.RecordProviderAcceptanceAfterDispatch(operation.ID,
				"reinstall_delete_dispatching", task.Reference, "reinstall_delete_accepted")
		} else {
			accepted, err = server.state.RecordProviderTaskAcceptance(operation.ID, operation.ProviderTaskRef,
				"reinstall_delete_dispatching", task.Reference, "reinstall_delete_accepted")
		}
		if err != nil {
			return operation
		}
		if task.Complete {
			return server.advanceReinstall(ctx, accepted, request, task)
		}
		return accepted
	case "reinstall_replace_dispatching":
		result, state, err := driver.ReconcileReinstall(ctx, request)
		if err != nil || state == domain.OperationStateUncertain {
			return operation
		}
		if state == domain.OperationStateFailed {
			finished, finishErr := server.state.FinishOperation(operation.ID,
				domain.OperationStateFailed, "provider_rejected", "provider_reinstall_failed")
			if finishErr == nil {
				server.forgetInitialCredential(operation.ID)
				_ = driver.ForgetReinstall(request)
				return finished
			}
			return operation
		}
		return server.completePVEReinstall(ctx, operation, request, result)
	default:
		return operation
	}
}

func (server *Server) advanceReinstall(parent context.Context, operation nodestate.Operation, request nodeproto.ServerReinstallRequest,
	task nodeproto.ProviderTask) nodestate.Operation {
	if request.PVE != nil {
		return server.advancePVEReinstall(parent, operation, request, task)
	}
	return server.advanceNativeReinstall(parent, operation, request, task)
}

func (server *Server) advancePVEReinstall(parent context.Context, operation nodestate.Operation,
	request nodeproto.ServerReinstallRequest, task nodeproto.ProviderTask) nodestate.Operation {
	if !task.Complete {
		return operation
	}
	if !task.Succeeded {
		driver, ok := server.driver.(pveReinstallDriver)
		if !ok {
			return server.failReinstall(operation, "reinstall_provider_step_uncertain")
		}
		result, state, err := driver.ReconcileReinstall(parent, request)
		if err == nil && state == domain.OperationStateSucceeded {
			return server.completePVEReinstall(parent, operation, request, result)
		}
		if err == nil && state == domain.OperationStateFailed {
			finished, finishErr := server.state.FinishOperation(operation.ID,
				domain.OperationStateFailed, "provider_failed", "provider_task_failed")
			if finishErr == nil {
				server.forgetInitialCredential(operation.ID)
				_ = driver.ForgetReinstall(request)
				return finished
			}
		}
		return server.failReinstall(operation, "reinstall_provider_step_uncertain")
	}
	switch operation.Phase {
	case "reinstall_stop_accepted":
		return server.dispatchPVEReinstallDelete(parent, operation, request, true)
	case "reinstall_delete_accepted":
		return server.dispatchPVEReinstall(parent, operation, request)
	case "reinstall_replace_accepted", "reinstall_finalize_uncertain":
		driver, ok := server.driver.(pveReinstallDriver)
		if !ok {
			return server.failReinstall(operation, "reinstall_provider_unavailable")
		}
		ctx, cancel := context.WithTimeout(parent, 2*time.Minute)
		defer cancel()
		result, err := driver.FinalizeReinstall(ctx, request)
		if err != nil {
			return server.failReinstall(operation, "reinstall_finalize_uncertain")
		}
		return server.completePVEReinstall(parent, operation, request, result)
	default:
		return server.failReinstall(operation, "reinstall_phase_invalid")
	}
}

func (server *Server) completePVEReinstall(ctx context.Context, operation nodestate.Operation,
	request nodeproto.ServerReinstallRequest, provisioned nodeproto.PVEProvisionResult) nodestate.Operation {
	result := nodeproto.ServerReinstallResult{PVE: &provisioned}
	if !request.PVE.Start {
		return server.finishPVEReinstall(operation, request, result)
	}
	dispatching, err := server.state.BeginProviderTaskDispatch(operation.ID, operation.ProviderTaskRef,
		operation.Phase, "reinstall_start_dispatching", "provider_reinstall_uncertain")
	if err != nil {
		return operation
	}
	task, err := server.driver.StartLifecycle(ctx, nodeproto.MethodServerStart,
		request.PVE.Target, request.Operation.BindingGeneration)
	if err != nil || !validProviderTaskReference(task.Reference) {
		return dispatching
	}
	accepted, err := server.state.RecordProviderTaskAcceptance(operation.ID, operation.ProviderTaskRef,
		"reinstall_start_dispatching", task.Reference, "reinstall_start_accepted")
	if err != nil {
		return dispatching
	}
	if !task.Complete {
		return accepted
	}
	if !task.Succeeded {
		result.StartError = nodeproto.ReinstallStartFailed
	}
	return server.finishPVEReinstall(accepted, request, result)
}

func (server *Server) reconcilePVEReinstallStart(ctx context.Context, operation nodestate.Operation,
	request nodeproto.ServerReinstallRequest, task nodeproto.ProviderTask) nodestate.Operation {
	driver, ok := server.driver.(pveReinstallDriver)
	if !ok || !request.PVE.Start {
		return operation
	}
	result, state, err := driver.ReconcileReinstall(ctx, request)
	if err != nil || state != domain.OperationStateSucceeded {
		return operation
	}
	completed := nodeproto.ServerReinstallResult{PVE: &result}
	if task.Complete {
		if !task.Succeeded {
			completed.StartError = nodeproto.ReinstallStartFailed
		}
	} else {
		// The start may already have crossed the Provider boundary. Read back
		// the power state after all relevant Provider work has settled.
		observer, ok := server.driver.(lifecycleObserver)
		if !ok {
			return operation
		}
		observation, err := observer.ObserveLifecycle(ctx, nodeproto.LifecycleRequest{
			Operation: request.Operation, Target: request.PVE.Target,
		})
		if err != nil || !observation.Exists || observation.Active || observation.Lock != "" || observation.Pending {
			return operation
		}
		switch observation.Power {
		case domain.PowerStateRunning:
		case domain.PowerStateStopped, domain.PowerStatePaused:
			completed.StartError = nodeproto.ReinstallStartUnconfirmed
		default:
			return operation
		}
	}
	return server.finishPVEReinstall(operation, request, completed)
}

func (server *Server) finishPVEReinstall(operation nodestate.Operation,
	request nodeproto.ServerReinstallRequest, result nodeproto.ServerReinstallResult) nodestate.Operation {
	finished := server.finishReinstallResult(operation, result)
	if finished.State == domain.OperationStateSucceeded {
		if driver, ok := server.driver.(pveReinstallDriver); ok {
			if err := driver.ForgetReinstall(request); err != nil && server.logger != nil {
				server.logger.Error("delete completed PVE reinstall state", "operation_id", operation.ID, "error", err)
			}
		}
	}
	return finished
}

func (server *Server) advanceNativeReinstall(parent context.Context, operation nodestate.Operation,
	request nodeproto.ServerReinstallRequest, task nodeproto.ProviderTask) nodestate.Operation {
	if !task.Complete {
		return operation
	}
	if !task.Succeeded {
		return server.failReinstall(operation, "reinstall_provider_step_uncertain")
	}
	switch operation.Phase {
	case "reinstall_destroy_accepted", "reinstall_provision_dispatching":
		dispatching := operation
		if operation.Phase == "reinstall_destroy_accepted" {
			var err error
			dispatching, err = server.state.BeginProviderTaskDispatch(operation.ID, operation.ProviderTaskRef,
				"reinstall_destroy_accepted", "reinstall_provision_dispatching", "provider_reinstall_uncertain")
			if err != nil {
				if current, exists := server.state.Operation(operation.ID); exists {
					return current
				}
				return operation
			}
		}
		ctx, cancel := context.WithTimeout(parent, 2*time.Minute)
		defer cancel()
		driver, ok := server.driver.(nativeReinstallDriver)
		if !ok {
			return dispatching
		}
		var artifacts nodeproto.NativeProviderArtifactSet
		if request.CurrentNativeConfiguration.Firmware.TPMModel != "" {
			var err error
			artifacts, err = server.state.ProviderArtifacts(operation.ID)
			if err != nil {
				return server.failReinstall(dispatching, "reinstall_artifact_unavailable")
			}
			defer clearNodeProviderArtifacts(artifacts)
		}
		next, dispatchErr := driver.StartReinstallProvision(ctx, request, artifacts)
		if dispatchErr != nil || !validProviderTaskReference(next.Reference) {
			return dispatching
		}
		advanced, err := server.state.RecordProviderTaskAcceptance(operation.ID, operation.ProviderTaskRef,
			"reinstall_provision_dispatching", next.Reference, "reinstall_provision_accepted")
		if err != nil {
			if current, exists := server.state.Operation(operation.ID); exists {
				return current
			}
			return dispatching
		}
		if next.Complete {
			return server.advanceReinstall(parent, advanced, request, next)
		}
		return advanced
	case "reinstall_provision_accepted":
		ctx, cancel := context.WithTimeout(parent, 2*time.Minute)
		defer cancel()
		driver, ok := server.driver.(nativeReinstallDriver)
		if !ok {
			return server.failReinstall(operation, "reinstall_provider_unavailable")
		}
		provisioned, err := driver.FinalizeProvision(ctx, request.Native.DurableIntent())
		if err != nil {
			return server.failReinstall(operation, "reinstall_finalize_uncertain")
		}
		finished := server.finishReinstallResult(operation, nodeproto.ServerReinstallResult{Native: &provisioned})
		if finished.State == domain.OperationStateSucceeded && request.CurrentNativeConfiguration.Firmware.TPMModel != "" {
			if err := server.state.DeleteProviderArtifacts(operation.ID); err != nil && server.logger != nil {
				server.logger.Error("delete completed Native reinstall artifacts", "operation_id", operation.ID, "error", err)
			}
		}
		return finished
	default:
		return server.failReinstall(operation, "reinstall_phase_invalid")
	}
}

func (server *Server) finishReinstallResult(operation nodestate.Operation,
	result nodeproto.ServerReinstallResult) nodestate.Operation {
	if result.Validate() != nil {
		return server.failReinstall(operation, "reinstall_result_invalid")
	}
	raw, err := json.Marshal(result)
	if err != nil {
		return server.failReinstall(operation, "reinstall_result_invalid")
	}
	finished, err := server.state.FinishOperationWithResult(operation.ID,
		domain.OperationStateSucceeded, "provider_succeeded", "", raw)
	if err == nil {
		server.forgetInitialCredential(operation.ID)
		return finished
	}
	return operation
}

func (server *Server) failReinstall(operation nodestate.Operation, phase string) nodestate.Operation {
	server.forgetInitialCredential(operation.ID)
	finished, err := server.state.FinishOperation(operation.ID, domain.OperationStateUncertain,
		phase, "provider_reinstall_uncertain")
	if err == nil {
		return finished
	}
	return operation
}

func reinstallInitialCredential(request *nodeproto.ServerReinstallRequest) *nodeproto.InitialCredential {
	if request == nil {
		return nil
	}
	if request.PVE != nil {
		return request.PVE.InitialCredential
	}
	if request.Native != nil {
		return request.Native.InitialCredential
	}
	return nil
}
