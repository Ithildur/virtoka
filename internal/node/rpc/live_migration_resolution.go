package rpc

import (
	"context"
	"encoding/json"

	"github.com/Ithildur/virtoka/internal/domain"
	nodestate "github.com/Ithildur/virtoka/internal/node/state"
	"github.com/Ithildur/virtoka/internal/nodeproto"
)

func (server *Server) observeLiveMigrationEndpoint(ctx context.Context,
	frame nodeproto.Frame) (any, *nodeproto.Error) {
	request, err := nodeproto.DecodePayload[nodeproto.LiveMigrationEndpointObserveRequest](frame.Payload, 8<<20)
	if err != nil || request.Validate() != nil ||
		frame.Header.OperationID != string(request.Plan.OperationID) {
		return nil, invalidPayload()
	}
	driver, ok := server.driver.(nativeLiveMigrationResolutionDriver)
	if !ok || server.state.Identity().Profile != domain.NodeProfileNativeQEMU {
		return nil, liveMigrationCapabilityFailure()
	}
	result, err := driver.ObserveLiveMigrationEndpoint(ctx, request)
	if err != nil || result.Validate() != nil || !result.Matches(request.Plan, request.Role) {
		return nil, nativeMigrationReadFailure(err)
	}
	return result, nil
}

func (server *Server) recoverLiveMigrationEndpoint(ctx context.Context,
	frame nodeproto.Frame) (any, *nodeproto.Error) {
	request, err := nodeproto.DecodePayload[nodeproto.LiveMigrationEndpointRecoverRequest](frame.Payload, 8<<20)
	if err != nil || request.Validate() != nil ||
		frame.Header.OperationID != string(request.Operation.OperationID) {
		return nil, invalidPayload()
	}
	digest, err := nodeproto.LiveMigrationEndpointRecoverInputDigest(request)
	if err != nil || digest != request.Operation.InputDigest {
		return nil, &nodeproto.Error{Code: "input_digest_mismatch",
			Message: "Operation input digest does not match typed input"}
	}
	driver, ok := server.driver.(nativeLiveMigrationResolutionDriver)
	state, stateOK := server.state.AppliedHostSummary()
	if !ok || server.state.Identity().Profile != domain.NodeProfileNativeQEMU || !stateOK ||
		state.NICPolicyGeneration != request.NICPolicyGeneration ||
		state.NICPolicyDigest != request.NICPolicyDigest {
		return nil, &nodeproto.Error{Code: "config_changed",
			Message: "Live migration recovery NIC policy changed"}
	}
	finishSession, failure := server.beginLiveMigrationCall(request.Plan.SessionID)
	if failure != nil {
		return nil, failure
	}
	defer finishSession()
	operation, reused, failure := server.beginNativeMigrationOperation(frame,
		request.Operation, request.Plan.Target, request.Operation.BindingGeneration,
		nicPolicyResource())
	if failure != nil {
		return nil, failure
	}
	operation, finishCall, failure := server.beginNativeMigrationDispatch(operation, reused,
		"live_migration_endpoint_recovering", "live_migration_recovery_uncertain")
	if failure != nil {
		return nil, failure
	}
	if finishCall == nil {
		return operationStatus(operation), nil
	}
	defer finishCall()
	policies, err := server.restoredNICPolicies(state)
	if err != nil {
		return nil, internalFailure()
	}
	result, actionErr := driver.RecoverLiveMigrationEndpoint(ctx, request, policies)
	return server.finishNativeMigration(operation, result, actionErr,
		"live_migration_recovery_uncertain")
}

func (server *Server) cleanupLiveMigrationEndpointResolution(ctx context.Context,
	frame nodeproto.Frame) (any, *nodeproto.Error) {
	request, err := nodeproto.DecodePayload[nodeproto.LiveMigrationEndpointCleanupRequest](frame.Payload, 8<<20)
	if err != nil || request.Validate() != nil ||
		frame.Header.OperationID != string(request.Operation.OperationID) {
		return nil, invalidPayload()
	}
	digest, err := nodeproto.LiveMigrationEndpointCleanupInputDigest(request)
	if err != nil || digest != request.Operation.InputDigest {
		return nil, &nodeproto.Error{Code: "input_digest_mismatch",
			Message: "Operation input digest does not match typed input"}
	}
	driver, ok := server.driver.(nativeLiveMigrationResolutionDriver)
	if !ok || server.state.Identity().Profile != domain.NodeProfileNativeQEMU {
		return nil, liveMigrationCapabilityFailure()
	}
	finishSession, failure := server.beginLiveMigrationCall(request.Plan.SessionID)
	if failure != nil {
		return nil, failure
	}
	defer finishSession()
	operation, finishCall, failure := server.beginMigrationCleanup(frame, request.Operation,
		request.RetryToken, request.Plan.Target, request.Operation.BindingGeneration,
		"live_migration_endpoint_cleaning", "live_migration_cleanup_uncertain")
	if failure != nil {
		return nil, failure
	}
	if finishCall == nil {
		return operationStatus(operation), nil
	}
	defer finishCall()
	result, actionErr := driver.CleanupLiveMigrationEndpoint(ctx, request)
	return server.finishNativeMigration(operation, result, actionErr,
		"live_migration_cleanup_uncertain")
}

// reconcileLiveMigrationResolution may replay endpoint recovery. Cleanup is
// read-back only: another delete requires another Manager confirmation.
func (server *Server) reconcileLiveMigrationResolution(ctx context.Context,
	operation nodestate.Operation) {
	driver, ok := server.driver.(nativeLiveMigrationResolutionDriver)
	if !ok {
		return
	}
	var result nodeproto.LiveMigrationEndpointResult
	var err error
	switch operation.Method {
	case nodeproto.MethodLiveMigrationEndpointRecover:
		request, decodeErr := nodeproto.DecodePayload[nodeproto.LiveMigrationEndpointRecoverRequest](
			operation.Intent, 8<<20)
		digest, digestErr := nodeproto.LiveMigrationEndpointRecoverInputDigest(request)
		state, stateOK := server.state.AppliedHostSummary()
		if decodeErr != nil || digestErr != nil || request.Validate() != nil ||
			digest != operation.InputDigest || !stateOK ||
			state.NICPolicyGeneration != request.NICPolicyGeneration ||
			state.NICPolicyDigest != request.NICPolicyDigest {
			return
		}
		finishSession, failure := server.beginLiveMigrationCall(request.Plan.SessionID)
		if failure != nil {
			return
		}
		defer finishSession()
		policies, policyErr := server.restoredNICPolicies(state)
		if policyErr != nil {
			return
		}
		result, err = driver.RecoverLiveMigrationEndpoint(ctx, request, policies)
		if err == nil && (!result.Matches(request.Plan, request.Role) ||
			result.Power != domain.PowerStateRunning || result.Autostart ||
			result.ConfigurationDigest != request.ExpectedConfigurationDigest) {
			return
		}
	case nodeproto.MethodLiveMigrationEndpointCleanup:
		request, decodeErr := nodeproto.DecodePayload[nodeproto.LiveMigrationEndpointCleanupRequest](
			operation.Intent, 8<<20)
		digest, digestErr := nodeproto.LiveMigrationEndpointCleanupInputDigest(request)
		if decodeErr != nil || digestErr != nil || request.Validate() != nil ||
			digest != operation.InputDigest {
			return
		}
		finishSession, failure := server.beginLiveMigrationCall(request.Plan.SessionID)
		if failure != nil {
			return
		}
		defer finishSession()
		result, err = driver.ObserveLiveMigrationEndpoint(ctx,
			nodeproto.LiveMigrationEndpointObserveRequest{Plan: request.Plan, Role: request.Role})
		if err == nil && (!result.Matches(request.Plan, request.Role) ||
			!result.Removed) {
			return
		}
	default:
		return
	}
	if err != nil || result.Validate() != nil {
		return
	}
	raw, err := json.Marshal(result)
	if err == nil {
		server.persistReconciledResult(operation, domain.OperationStateSucceeded,
			"provider_succeeded", "", raw)
	}
}
