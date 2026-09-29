package rpc

import (
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/node/provider"
	nodestate "github.com/Ithildur/virtoka/internal/node/state"
	"github.com/Ithildur/virtoka/internal/nodeproto"
)

func (server *Server) applyNetworkConfiguration(ctx context.Context, frame nodeproto.Frame, request nodeproto.HostNetworkApplyRequest) (any, *nodeproto.Error) {
	digest, err := nodeproto.HostNetworkApplyInputDigest(request)
	if err != nil || digest != request.Operation.InputDigest {
		return nil, invalidPayload()
	}
	if server.networkConfiguration == nil || request.InstallationID != server.state.Identity().InstallationID {
		return nil, &nodeproto.Error{Code: "capability_missing", Message: "Network configuration is unavailable"}
	}
	intent, err := json.Marshal(request)
	if err != nil {
		return nil, internalFailure()
	}
	operation, reused, err := server.state.BeginOperation(nodestate.Operation{
		ID: request.Operation.OperationID, InputDigest: digest, Method: frame.Header.Method,
		BindingGeneration: request.Operation.BindingGeneration, Intent: intent,
		Resources: []nodestate.Resource{{Kind: domain.ResourceKindHost, ID: fmt.Sprint(request.HostID)}, nodestate.HostTopologyResource(), nicPolicyResource()},
	})
	if err != nil {
		return nil, &nodeproto.Error{Code: "operation_conflict", Message: "Host network configuration is busy"}
	}
	if reused {
		return operationStatus(operation), nil
	}
	return server.queueProviderWork(operation, func(ctx context.Context, current nodestate.Operation) (any, *nodeproto.Error) {
		return server.executeNetworkConfiguration(ctx, current, request)
	})
}

func (server *Server) executeNetworkConfiguration(ctx context.Context, operation nodestate.Operation, request nodeproto.HostNetworkApplyRequest) (any, *nodeproto.Error) {
	operation, err := server.state.BeginProviderDispatch(operation.ID, "intent_durable", "configuration_dispatching", "host_network_uncertain")
	if err != nil {
		return nil, internalFailure()
	}
	configuration, applyErr := server.networkConfiguration.Apply(ctx, operation.ID, request.Operation.InputDigest, request.Configuration)
	if applyErr != nil {
		if server.logger != nil {
			server.logger.Error("apply network configuration", "operation_id", operation.ID, "error", applyErr)
		}
		state, phase, code := domain.OperationStateFailed, "configuration_rejected", hostNetworkErrorCode(applyErr)
		if errors.Is(applyErr, provider.ErrWriteUncertain) {
			state, phase, code = domain.OperationStateUncertain, "configuration_uncertain", "host_network_uncertain"
		} else if errors.Is(applyErr, provider.ErrNetworkChangeRolledBack) {
			phase, code = "configuration_rolled_back", "host_network_rolled_back"
		}
		operation, err = server.state.FinishOperation(operation.ID, state, phase, code)
	} else {
		operation, err = server.completeNetworkConfiguration(operation, request, configuration)
	}
	if err != nil {
		return nil, internalFailure()
	}
	return operationStatus(operation), nil
}

func hostNetworkErrorCode(err error) string {
	switch {
	case errors.Is(err, provider.ErrConfigChanged):
		return "config_changed"
	case errors.Is(err, provider.ErrProviderBusy):
		return "provider_busy"
	case errors.Is(err, provider.ErrInvalidTarget):
		return "provider_target_invalid"
	case errors.Is(err, provider.ErrCapabilityMissing):
		return "capability_missing"
	case errors.Is(err, provider.ErrProviderUnavailable):
		return "provider_unavailable"
	default:
		return "host_network_failed"
	}
}

func (server *Server) completeNetworkConfiguration(operation nodestate.Operation, request nodeproto.HostNetworkApplyRequest, configuration domain.NetworkConfiguration) (nodestate.Operation, error) {
	result := nodeproto.HostNetworkApplyResult{ComponentID: request.ComponentID, HostID: request.HostID, Revision: request.Operation.BindingGeneration, Configuration: configuration}
	if !result.Matches(request) {
		return operation, fmt.Errorf("network configuration readback differs")
	}
	raw, err := json.Marshal(result)
	if err != nil {
		return operation, err
	}
	operation, err = server.state.FinishOperationWithResult(operation.ID, domain.OperationStateSucceeded, "provider_succeeded", "", raw)
	if err != nil {
		return operation, err
	}
	return operation, server.networkConfiguration.Complete(operation.ID, operation.InputDigest)
}

func (server *Server) reconcileNetworkConfiguration(operation nodestate.Operation) {
	request, err := nodeproto.DecodePayload[nodeproto.HostNetworkApplyRequest](operation.Intent, 1<<20)
	if server.networkConfiguration == nil || err != nil || request.Validate() != nil {
		return
	}
	configuration, confirmed, err := server.networkConfiguration.Result(operation.ID, operation.InputDigest)
	if err != nil {
		return
	}
	if confirmed {
		_, _ = server.completeNetworkConfiguration(operation, request, configuration)
	} else {
		server.persistOperationOutcome(operation, domain.OperationStateFailed, "configuration_not_applied", "host_network_rolled_back")
	}
}

func (server *Server) recoverNetworkConfiguration() error {
	id, err := server.networkConfiguration.Pending()
	if err != nil || id == "" {
		return err
	}
	operation, exists := server.state.Operation(id)
	if !exists {
		return fmt.Errorf("network configuration operation %s is missing", id)
	}
	if operation.State == domain.OperationStateSucceeded {
		return server.networkConfiguration.Complete(id, operation.InputDigest)
	}
	request, err := nodeproto.DecodePayload[nodeproto.HostNetworkApplyRequest](operation.Intent, 1<<20)
	if err != nil || request.Validate() != nil {
		return fmt.Errorf("network configuration operation %s is invalid", id)
	}
	configuration, confirmed, err := server.networkConfiguration.Result(id, operation.InputDigest)
	if err != nil {
		return err
	}
	if !confirmed {
		return fmt.Errorf("network configuration operation %s is not confirmed", id)
	}
	_, err = server.completeNetworkConfiguration(operation, request, configuration)
	return err
}
