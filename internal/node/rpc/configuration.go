package rpc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/node/provider"
	nodestate "github.com/Ithildur/virtoka/internal/node/state"
	"github.com/Ithildur/virtoka/internal/nodeproto"
)

func (server *Server) configure(ctx context.Context, frame nodeproto.Frame) (any, *nodeproto.Error) {
	if server.state.Identity().Profile == domain.NodeProfileNativeQEMU {
		return server.configureNative(ctx, frame)
	}
	return server.configurePVE(ctx, frame)
}

func (server *Server) configurePVE(ctx context.Context, frame nodeproto.Frame) (any, *nodeproto.Error) {
	request, err := nodeproto.DecodePayload[nodeproto.PVEConfigureRequest](frame.Payload, 1<<20)
	if err != nil || request.Validate() != nil || frame.Header.OperationID != string(request.Operation.OperationID) {
		return nil, invalidPayload()
	}
	digest, err := nodeproto.PVEConfigureInputDigest(request)
	if err != nil || digest != request.Operation.InputDigest {
		return nil, &nodeproto.Error{Code: "input_digest_mismatch", Message: "Operation input digest does not match typed input"}
	}
	driver, ok := server.driver.(pveConfigureDriver)
	if !ok || server.state.Identity().Profile != domain.NodeProfilePVE {
		return nil, &nodeproto.Error{Code: "capability_missing", Message: "PVE configuration is unavailable"}
	}
	backend, err := backendResource(request.Target)
	if err != nil {
		return nil, invalidPayload()
	}
	operation, _, err := server.state.BeginOperationWithInput(nodestate.Operation{
		ID: request.Operation.OperationID, InputDigest: request.Operation.InputDigest,
		Method: frame.Header.Method, BindingGeneration: request.Operation.BindingGeneration,
		Intent: frame.Payload,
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
	return server.queueProviderWork(operation, func(ctx context.Context, operation nodestate.Operation) (any, *nodeproto.Error) {
		operation, err = server.state.BeginProviderDispatch(operation.ID, "intent_durable", "provider_write_started", "provider_write_uncertain")
		if err != nil {
			return nil, internalFailure()
		}
		configured, configureErr := driver.Configure(ctx, request)
		if configureErr != nil {
			operation, failure := server.finishConfigureError(operation, configureErr)
			if failure != nil {
				return nil, failure
			}
			return operationStatus(operation), nil
		}
		rawResult, err := json.Marshal(configured)
		if err != nil {
			return nil, internalFailure()
		}
		operation, err = server.state.FinishOperationWithResult(operation.ID, domain.OperationStateSucceeded,
			"provider_succeeded", "", rawResult)
		if err != nil {
			return nil, internalFailure()
		}
		return operationStatus(operation), nil
	})
}

func (server *Server) configureNative(ctx context.Context, frame nodeproto.Frame) (any, *nodeproto.Error) {
	request, err := nodeproto.DecodePayload[nodeproto.NativeConfigureRequest](frame.Payload, 3<<20)
	if err != nil || request.Validate() != nil || frame.Header.OperationID != string(request.Operation.OperationID) {
		return nil, invalidPayload()
	}
	digest, err := nodeproto.NativeConfigureInputDigest(request)
	if err != nil || digest != request.Operation.InputDigest {
		return nil, &nodeproto.Error{Code: "input_digest_mismatch", Message: "Operation input digest does not match typed input"}
	}
	driver, ok := server.driver.(nativeConfigureDriver)
	if !ok {
		return nil, &nodeproto.Error{Code: "capability_missing", Message: "Native configuration is unavailable"}
	}
	operation, _, failure := server.beginProviderOperation(frame, request.Operation, request.Target)
	if failure != nil {
		return nil, failure
	}
	return server.queueProviderWork(operation, func(ctx context.Context, operation nodestate.Operation) (any, *nodeproto.Error) {
		dispatching, err := server.state.BeginProviderDispatch(operation.ID, "intent_durable",
			"provider_write_started", "provider_configuration_uncertain")
		if err != nil {
			if current, exists := server.state.Operation(operation.ID); exists {
				return operationStatus(current), nil
			}
			return nil, internalFailure()
		}
		operation = dispatching
		configured, configureErr := driver.Configure(ctx, request)
		if configureErr != nil {
			operation, failure = server.finishConfigureError(operation, configureErr)
			if failure != nil {
				return nil, failure
			}
			return operationStatus(operation), nil
		}
		if configured.Validate() != nil {
			return nil, internalFailure()
		}
		rawResult, err := json.Marshal(configured)
		if err != nil {
			return nil, internalFailure()
		}
		operation, err = server.state.FinishOperationWithResult(operation.ID, domain.OperationStateSucceeded,
			"provider_succeeded", "", rawResult)
		if err != nil {
			return nil, internalFailure()
		}
		return operationStatus(operation), nil
	})
}

func (server *Server) normalizeNative(ctx context.Context, frame nodeproto.Frame) (any, *nodeproto.Error) {
	request, err := nodeproto.DecodePayload[nodeproto.NativeNormalizationRequest](frame.Payload,
		nodeproto.MaximumServerNormalizePayload)
	if err != nil || request.Validate() != nil ||
		frame.Header.OperationID != string(request.Operation.OperationID) {
		return nil, invalidPayload()
	}
	digest, err := nodeproto.NativeNormalizationInputDigest(request)
	if err != nil || digest != request.Operation.InputDigest {
		return nil, &nodeproto.Error{Code: "input_digest_mismatch", Message: "Operation input digest does not match typed input"}
	}
	driver, ok := server.driver.(nativeNormalizationDriver)
	if !ok || server.state.Identity().Profile != domain.NodeProfileNativeQEMU {
		return nil, &nodeproto.Error{Code: "capability_missing", Message: "Native normalization is unavailable"}
	}
	var resources []nodestate.Resource
	if snapshot := request.NICPolicy; snapshot != nil {
		if _, ok := server.driver.(nicPolicyDriver); !ok || snapshot.InstallationID != server.state.Identity().InstallationID {
			return nil, &nodeproto.Error{Code: "capability_missing", Message: "Native NIC security normalization is unavailable"}
		}
		resources = []nodestate.Resource{
			{Kind: domain.ResourceKindHost, ID: fmt.Sprint(request.HostID)},
			nicPolicyResource(),
		}
	}
	operation, reused, failure := server.beginProviderOperation(
		frame, request.Operation, request.Target, resources...)
	if failure != nil {
		return nil, failure
	}
	if reused && (operation.State != domain.OperationStateQueued || operation.Phase != "intent_durable") {
		return operationStatus(operation), nil
	}
	dispatching, err := server.state.BeginProviderDispatch(operation.ID, "intent_durable",
		"provider_write_started", "provider_configuration_uncertain")
	if err != nil {
		if current, exists := server.state.Operation(operation.ID); exists {
			return operationStatus(current), nil
		}
		return nil, internalFailure()
	}
	operation = dispatching
	working, err := server.state.RecordProviderAcceptanceAfterDispatch(operation.ID,
		"provider_write_started", "native-normalize:"+string(operation.ID), "provider_working")
	if err != nil {
		if current, exists := server.state.Operation(operation.ID); exists {
			return operationStatus(current), nil
		}
		return nil, internalFailure()
	}
	if !server.startNativeNormalization(working, request, driver) {
		operation, err = server.state.FinishOperation(working.ID, domain.OperationStateUncertain,
			"provider_worker_unavailable", "provider_configuration_uncertain")
		if err == nil {
			return operationStatus(operation), nil
		}
		return nil, internalFailure()
	}
	return operationStatus(working), nil
}

func (server *Server) startNativeNormalization(operation nodestate.Operation,
	request nodeproto.NativeNormalizationRequest, driver nativeNormalizationDriver) bool {
	if server.operationRunning(operation.ID) {
		return true
	}
	runtime, done, ok := server.beginOperationWork(operation.ID)
	if !ok {
		return server.operationRunning(operation.ID)
	}
	go func() {
		defer done()
		ctx, cancel := context.WithTimeout(runtime, 24*time.Hour)
		defer cancel()
		// An online conversion must install protection before removing libvirt's filter.
		// A stopped guest keeps the old TAP until the new definition is verified.
		if request.NICPolicy != nil {
			var policyErr error
			if request.RequiredDowntime == domain.NativeNormalizationOnline {
				policyErr = server.applyNormalizationPolicy(ctx, *request.NICPolicy)
			} else if current, _ := server.state.AppliedHostSummary(); current.NICPolicyGeneration >= request.NICPolicy.Generation {
				policyErr = errNICPolicyStale
			}
			if policyErr != nil {
				if _, failure := server.finishConfigureError(operation, policyErr); failure != nil && runtime.Err() == nil {
					server.logger.Error("finish Native normalization policy failure", "operation_id", operation.ID)
				}
				return
			}
		}
		result, normalizeErr := driver.Normalize(ctx, request)
		if normalizeErr != nil {
			_, failure := server.finishConfigureError(operation, normalizeErr)
			if failure != nil && runtime.Err() == nil {
				server.logger.Error("finish Native normalization failure", "operation_id", operation.ID)
			}
			return
		}
		server.completeNativeNormalization(ctx, operation, request, result)
	}()
	return true
}

func (server *Server) applyNormalizationPolicy(ctx context.Context, snapshot nodeproto.NICPolicySnapshot) error {
	driver, ok := server.driver.(nicPolicyDriver)
	if !ok || snapshot.InstallationID != server.state.Identity().InstallationID {
		return provider.ErrCapabilityMissing
	}
	policies, err := snapshot.Compile()
	if err != nil {
		return provider.ErrInvalidTarget
	}
	_, err = server.applyNICPolicySnapshot(ctx, snapshot, policies, driver)
	return err
}

// The Provider has already committed. A policy failure must be reconciled
// against that definition, never reported as a rejected takeover.
func (server *Server) completeNativeNormalization(ctx context.Context, operation nodestate.Operation,
	request nodeproto.NativeNormalizationRequest, result nodeproto.NativeNormalizationResult) {
	if !result.Matches(request) {
		server.recordReconcileError(operation, "provider_configuration_uncertain", fmt.Errorf("Provider normalization result does not match intent"))
		return
	}
	if snapshot := request.NICPolicy; snapshot != nil && request.RequiredDowntime == domain.NativeNormalizationCleanStop {
		if err := server.applyNormalizationPolicy(ctx, *snapshot); err != nil {
			server.recordReconcileError(operation, "nic_policy_uncertain", err)
			return
		}
	}
	raw, err := json.Marshal(result)
	if err != nil {
		server.recordReconcileError(operation, "provider_configuration_uncertain", err)
		return
	}
	server.persistReconciledResult(operation, domain.OperationStateSucceeded, "provider_verified", "", raw)
}

func (server *Server) finishConfigureError(operation nodestate.Operation, configureErr error) (nodestate.Operation, *nodeproto.Error) {
	state := domain.OperationStateUncertain
	phase := "provider_write_uncertain"
	code := "provider_configuration_uncertain"
	vfCode := domain.VirtFusionImportErrorCode(configureErr)
	switch {
	case errors.Is(configureErr, provider.ErrWriteUncertain):
		// A rejected precondition cannot erase unresolved write/cleanup facts.
	case vfCode != "":
		state, phase, code = domain.OperationStateFailed, "provider_rejected", vfCode
	case errors.Is(configureErr, errNICPolicyStale):
		state, phase, code = domain.OperationStateFailed, "provider_rejected", "config_changed"
	case errors.Is(configureErr, errNICPolicyClock):
		state, phase, code = domain.OperationStateFailed, "provider_rejected", "clock_unsynchronized"
	case errors.Is(configureErr, provider.ErrConfigChanged):
		state, phase, code = domain.OperationStateFailed, "provider_rejected", "config_changed"
	case errors.Is(configureErr, provider.ErrProviderBusy):
		state, phase, code = domain.OperationStateFailed, "provider_rejected", "provider_busy"
	case errors.Is(configureErr, provider.ErrOwnershipConflict):
		state, phase, code = domain.OperationStateFailed, "provider_rejected", "ownership_conflict"
	case errors.Is(configureErr, provider.ErrInvalidTarget):
		state, phase, code = domain.OperationStateFailed, "provider_rejected", "provider_target_invalid"
	case errors.Is(configureErr, provider.ErrProviderUnavailable):
		state, phase, code = domain.OperationStateFailed, "provider_rejected", "provider_unavailable"
	case errors.Is(configureErr, provider.ErrCapabilityMissing):
		state, phase, code = domain.OperationStateFailed, "provider_rejected", "capability_missing"
	}
	finished, err := server.state.FinishOperation(operation.ID, state, phase, code)
	if err != nil {
		return operation, internalFailure()
	}
	return finished, nil
}
