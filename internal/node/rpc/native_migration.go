package rpc

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/node/provider"
	nodestate "github.com/Ithildur/virtoka/internal/node/state"
	"github.com/Ithildur/virtoka/internal/nodeproto"
)

func (server *Server) preflightNativeMigration(ctx context.Context,
	frame nodeproto.Frame) (any, *nodeproto.Error) {
	request, err := nodeproto.DecodePayload[nodeproto.NativeMigrationPreflightRequest](frame.Payload, 12<<20)
	if err != nil || request.Validate() != nil ||
		frame.Header.OperationID != string(request.Source.ParentOperationID) {
		return nil, invalidPayload()
	}
	sourceDigest, err := nodeproto.NativeMigrationSourceInputDigest(request.Source)
	if err != nil || sourceDigest != request.Source.Operation.InputDigest {
		return nil, &nodeproto.Error{Code: "input_digest_mismatch",
			Message: "Native migration source intent digest does not match typed input"}
	}
	driver, ok := server.driver.(nativeMigrationPreflightDriver)
	if !ok || server.state.Identity().Profile != domain.NodeProfileNativeQEMU {
		return nil, &nodeproto.Error{Code: "capability_missing",
			Message: "Native migration preflight is unavailable"}
	}
	defer clearNodeProviderArtifacts(request.ProviderArtifacts)
	result, err := driver.PreflightNativeMigration(ctx, request)
	if err != nil {
		return nil, nativeMigrationReadFailure(err)
	}
	if result.Validate() != nil {
		return nil, internalFailure()
	}
	return result, nil
}

func (server *Server) prepareNativeMigrationSource(ctx context.Context,
	frame nodeproto.Frame) (any, *nodeproto.Error) {
	request, err := nodeproto.DecodePayload[nodeproto.NativeMigrationSourceRequest](frame.Payload, 1<<20)
	if err != nil || request.Validate() != nil || frame.Header.OperationID != string(request.Operation.OperationID) {
		return nil, invalidPayload()
	}
	digest, err := nodeproto.NativeMigrationSourceInputDigest(request)
	if err != nil || digest != request.Operation.InputDigest {
		return nil, &nodeproto.Error{Code: "input_digest_mismatch", Message: "Operation input digest does not match typed input"}
	}
	driver, ok := server.driver.(nativeMigrationDriver)
	if !ok || server.state.Identity().Profile != domain.NodeProfileNativeQEMU {
		return nil, &nodeproto.Error{Code: "capability_missing", Message: "Native cold migration is unavailable"}
	}
	operation, reused, failure := server.beginNativeMigrationOperation(frame, request.Operation,
		request.CurrentTarget, request.CurrentGeneration)
	if failure != nil {
		return nil, failure
	}
	operation, finishCall, failure := server.beginNativeMigrationDispatch(operation, reused,
		"native_migration_source_dispatching", "native_migration_source_uncertain")
	if failure != nil {
		return nil, failure
	}
	if finishCall == nil {
		return operationStatus(operation), nil
	}
	defer finishCall()
	result, actionErr := driver.PrepareNativeMigrationSource(ctx, request)
	return server.finishNativeMigration(operation, result, actionErr, "native_migration_source_uncertain")
}

func (server *Server) prepareNativeMigrationDestination(ctx context.Context,
	frame nodeproto.Frame) (any, *nodeproto.Error) {
	request, operation, reused, driver, failure := server.nativeMigrationDestination(frame,
		nodeproto.MethodNativeMigrationDestinationPrepare)
	if request.ProviderArtifacts != nil {
		defer clearNodeProviderArtifacts(*request.ProviderArtifacts)
	}
	if failure != nil {
		return nil, failure
	}
	operation, finishCall, failure := server.beginNativeMigrationDispatch(operation, reused,
		"native_migration_destination_prepare_dispatching", "native_migration_destination_stage_uncertain")
	if failure != nil {
		return nil, failure
	}
	if finishCall == nil {
		return operationStatus(operation), nil
	}
	defer finishCall()
	result, actionErr := driver.PrepareNativeMigrationDestination(ctx, request)
	return server.finishNativeMigration(operation, result, actionErr, "native_migration_destination_stage_uncertain")
}

func (server *Server) activateNativeMigrationDestination(ctx context.Context,
	frame nodeproto.Frame) (any, *nodeproto.Error) {
	request, operation, reused, driver, failure := server.nativeMigrationDestination(frame,
		nodeproto.MethodNativeMigrationDestinationActivate)
	if request.ProviderArtifacts != nil {
		defer clearNodeProviderArtifacts(*request.ProviderArtifacts)
	}
	if failure != nil {
		return nil, failure
	}
	operation, finishCall, failure := server.beginNativeMigrationDispatch(operation, reused,
		"native_migration_destination_activate_dispatching", "native_migration_destination_start_uncertain")
	if failure != nil {
		return nil, failure
	}
	if finishCall == nil {
		return operationStatus(operation), nil
	}
	defer finishCall()
	policies, err := request.NativePolicy.Compile()
	policyDriver, ok := server.driver.(nicPolicyDriver)
	if err != nil || !ok {
		return nil, invalidPayload()
	}
	if _, err := server.applyNICPolicySnapshot(ctx, *request.NativePolicy, policies, policyDriver); err != nil {
		state, phase, code := domain.OperationStateUncertain,
			"migration_policy_uncertain", "nic_policy_uncertain"
		if errors.Is(err, errNICPolicyStale) {
			state, phase, code = domain.OperationStateFailed,
				"migration_policy_stale", "config_changed"
		} else if errors.Is(err, errNICPolicyClock) {
			state, phase, code = domain.OperationStateFailed,
				"migration_policy_rejected", "clock_unsynchronized"
		}
		finished, finishErr := server.state.FinishOperation(operation.ID, state, phase, code)
		if finishErr != nil {
			return nil, internalFailure()
		}
		return operationStatus(finished), nil
	}
	result, actionErr := driver.ActivateNativeMigrationDestination(ctx, request)
	return server.finishNativeMigration(operation, result, actionErr, "native_migration_destination_start_uncertain")
}

func (server *Server) nativeMigrationDestination(frame nodeproto.Frame, method nodeproto.Method) (
	nodeproto.NativeMigrationDestinationRequest, nodestate.Operation, bool, nativeMigrationDriver, *nodeproto.Error) {
	maximum := 8 << 20
	if method == nodeproto.MethodNativeMigrationDestinationPrepare {
		maximum = 12 << 20
	}
	request, err := nodeproto.DecodePayload[nodeproto.NativeMigrationDestinationRequest](frame.Payload, maximum)
	if err != nil || request.ValidateIntent() != nil || frame.Header.Method != method ||
		frame.Header.OperationID != string(request.Operation.OperationID) {
		return request, nodestate.Operation{}, false, nil, invalidPayload()
	}
	digest, err := nodeproto.NativeMigrationDestinationInputDigest(method, request)
	if err != nil || digest != request.Operation.InputDigest {
		return request, nodestate.Operation{}, false, nil, &nodeproto.Error{Code: "input_digest_mismatch",
			Message: "Operation input digest does not match typed input"}
	}
	driver, ok := server.driver.(nativeMigrationDriver)
	if !ok || server.state.Identity().Profile != domain.NodeProfileNativeQEMU {
		return request, nodestate.Operation{}, false, nil, &nodeproto.Error{Code: "capability_missing",
			Message: "Native cold migration is unavailable"}
	}
	if method == nodeproto.MethodNativeMigrationDestinationPrepare {
		if request.Validate() != nil {
			return request, nodestate.Operation{}, false, nil, invalidPayload()
		}
		if err := server.state.SaveProviderArtifacts(request.Source.ParentOperationID,
			*request.ProviderArtifacts); err != nil {
			return request, nodestate.Operation{}, false, nil, internalFailure()
		}
	} else {
		if request.ProviderArtifacts != nil {
			return request, nodestate.Operation{}, false, nil, invalidPayload()
		}
		artifacts, err := server.state.ProviderArtifacts(request.Source.ParentOperationID)
		if err != nil {
			return request, nodestate.Operation{}, false, nil, &nodeproto.Error{Code: "provider_artifact_unavailable",
				Message: "Native migration Provider artifact is unavailable"}
		}
		request.ProviderArtifacts = &artifacts
		if request.Validate() != nil {
			if request.ProviderArtifacts != nil {
				clearNodeProviderArtifacts(*request.ProviderArtifacts)
				request.ProviderArtifacts = nil
			}
			return request, nodestate.Operation{}, false, nil, invalidPayload()
		}
	}
	journal := request
	journal.ProviderArtifacts = nil
	journalPayload, err := json.Marshal(journal)
	if err != nil || len(journalPayload) > 8<<20 {
		return request, nodestate.Operation{}, false, nil, internalFailure()
	}
	frame.Payload = journalPayload
	var extra []nodestate.Resource
	if method == nodeproto.MethodNativeMigrationDestinationActivate {
		identity := server.state.Identity()
		_, policyOK := server.driver.(nicPolicyDriver)
		_, lifecycleOK := server.driver.(nativePolicyLifecycleDriver)
		if !policyOK || !lifecycleOK || request.NativePolicy == nil ||
			request.NativePolicy.InstallationID != identity.InstallationID {
			return request, nodestate.Operation{}, false, nil, &nodeproto.Error{Code: "capability_missing",
				Message: "Native migration NIC policy is unavailable"}
		}
		extra = []nodestate.Resource{nicPolicyResource()}
	}
	operation, reused, failure := server.beginNativeMigrationOperation(frame, request.Operation,
		request.Source.ReplacementTarget, request.Source.CurrentGeneration+1, extra...)
	return request, operation, reused, driver, failure
}

func (server *Server) observeNativeMigration(ctx context.Context,
	frame nodeproto.Frame) (any, *nodeproto.Error) {
	request, err := nodeproto.DecodePayload[nodeproto.NativeMigrationObserveRequest](frame.Payload, 1<<20)
	if err != nil || request.Validate() != nil || frame.Header.OperationID != string(request.ParentOperationID) {
		return nil, invalidPayload()
	}
	driver, ok := server.driver.(nativeMigrationDriver)
	if !ok || server.state.Identity().Profile != domain.NodeProfileNativeQEMU {
		return nil, &nodeproto.Error{Code: "capability_missing", Message: "Native cold migration is unavailable"}
	}
	result, err := driver.ObserveNativeMigration(ctx, request)
	if err != nil || result.Validate() != nil {
		return nil, nativeMigrationReadFailure(err)
	}
	return result, nil
}

func (server *Server) cleanupNativeMigration(ctx context.Context,
	frame nodeproto.Frame) (any, *nodeproto.Error) {
	request, err := nodeproto.DecodePayload[nodeproto.NativeMigrationCleanupRequest](frame.Payload, 1<<20)
	if err != nil || request.Validate() != nil || frame.Header.OperationID != string(request.Operation.OperationID) {
		return nil, invalidPayload()
	}
	digest, err := nodeproto.NativeMigrationCleanupInputDigest(request)
	if err != nil || digest != request.Operation.InputDigest {
		return nil, &nodeproto.Error{Code: "input_digest_mismatch", Message: "Operation input digest does not match typed input"}
	}
	driver, ok := server.driver.(nativeMigrationDriver)
	if !ok || server.state.Identity().Profile != domain.NodeProfileNativeQEMU {
		return nil, &nodeproto.Error{Code: "capability_missing", Message: "Native cold migration is unavailable"}
	}
	operation, finishCall, failure := server.beginMigrationCleanup(frame, request.Operation,
		request.RetryToken, request.Target, request.Generation, "native_migration_cleanup_dispatching", "native_migration_cleanup_uncertain")
	if failure != nil {
		return nil, failure
	}
	if finishCall == nil {
		return operationStatus(operation), nil
	}
	defer finishCall()
	result, actionErr := driver.CleanupNativeMigration(ctx, request)
	return server.finishNativeMigration(operation, result, actionErr, "native_migration_cleanup_uncertain")
}

// beginNativeMigrationDispatch closes the only replay window before a
// synchronous libvirt write. Once this durable boundary exists, a repeated
// Manager delivery returns the journal fact and reconciliation may only read
// the Provider; it never invokes the write a second time.
func (server *Server) beginNativeMigrationDispatch(operation nodestate.Operation, reused bool,
	phase, errorCode string) (nodestate.Operation, func(), *nodeproto.Error) {
	if reused {
		return operation, nil, nil
	}
	operation, done, claimed := server.beginOperationCall(operation.ID)
	if !claimed {
		return operation, nil, nil
	}
	dispatching, err := server.state.BeginProviderDispatch(operation.ID,
		"intent_durable", phase, errorCode)
	if err != nil {
		done()
		return operation, nil, internalFailure()
	}
	return dispatching, done, nil
}

func (server *Server) beginNativeMigrationOperation(frame nodeproto.Frame,
	meta nodeproto.OperationMeta, target nodeproto.ServerTarget, generation uint64,
	extra ...nodestate.Resource) (nodestate.Operation, bool, *nodeproto.Error) {
	backend, err := backendResource(target)
	if err != nil {
		return nodestate.Operation{}, false, invalidPayload()
	}
	resources := []nodestate.Resource{
		{Kind: domain.ResourceKindServer, ID: string(target.ServerID), Generation: generation}, backend,
	}
	resources = append(resources, extra...)
	operation, reused, err := server.state.BeginOperation(nodestate.Operation{
		ID: meta.OperationID, InputDigest: meta.InputDigest, Method: frame.Header.Method,
		BindingGeneration: meta.BindingGeneration, Intent: frame.Payload,
		Resources: resources,
	})
	if err != nil {
		if errors.Is(err, nodestate.ErrConflict) {
			return nodestate.Operation{}, false, &nodeproto.Error{Code: "operation_conflict",
				Message: "Operation identity or local resource lock conflicts"}
		}
		return nodestate.Operation{}, false, internalFailure()
	}
	return operation, reused, nil
}

func (server *Server) finishNativeMigration(operation nodestate.Operation, result any, actionErr error,
	uncertainCode string) (any, *nodeproto.Error) {
	if actionErr != nil {
		finished, failure := server.finishDispatchError(operation, actionErr, uncertainCode)
		if failure != nil {
			return nil, failure
		}
		return operationStatus(finished), nil
	}
	if !validNativeMigrationResult(result) {
		finished, err := server.state.FinishOperation(operation.ID, domain.OperationStateUncertain,
			"provider_result_invalid", uncertainCode)
		if err != nil {
			return nil, internalFailure()
		}
		return operationStatus(finished), nil
	}
	raw, err := json.Marshal(result)
	if err != nil {
		return nil, internalFailure()
	}
	finished, err := server.state.FinishOperationWithResult(operation.ID, domain.OperationStateSucceeded,
		"provider_succeeded", "", raw)
	if err != nil {
		return nil, internalFailure()
	}
	return operationStatus(finished), nil
}

func validNativeMigrationResult(result any) bool {
	switch value := result.(type) {
	case nodeproto.NativeMigrationSourceResult:
		return value.Validate() == nil
	case nodeproto.NativeMigrationEndpointResult:
		return value.Validate() == nil
	case nodeproto.LiveMigrationEndpointResult:
		return value.Validate() == nil
	default:
		return false
	}
}

func nativeMigrationReadFailure(err error) *nodeproto.Error {
	switch {
	case errors.Is(err, provider.ErrCapabilityMissing):
		return &nodeproto.Error{Code: "capability_missing", Message: "Native migration requirements are unavailable"}
	case errors.Is(err, provider.ErrConfigChanged):
		return &nodeproto.Error{Code: "config_changed", Message: "Native migration endpoint changed"}
	case errors.Is(err, provider.ErrOwnershipConflict):
		return &nodeproto.Error{Code: "ownership_conflict", Message: "Native migration endpoint ownership conflicts"}
	case errors.Is(err, provider.ErrInvalidTarget):
		return &nodeproto.Error{Code: "not_found", Message: "Native migration endpoint does not exist"}
	case errors.Is(err, provider.ErrProviderBusy):
		return &nodeproto.Error{Code: "provider_busy", Message: "Native migration endpoint is busy", Retryable: true}
	default:
		return &nodeproto.Error{Code: "provider_unavailable", Message: "Native migration endpoint could not be observed", Retryable: true}
	}
}

func nativeMigrationMethod(method nodeproto.Method) bool {
	switch method {
	case nodeproto.MethodNativeMigrationSourcePrepare,
		nodeproto.MethodNativeMigrationDestinationPrepare,
		nodeproto.MethodNativeMigrationDestinationActivate,
		nodeproto.MethodNativeMigrationCleanup,
		nodeproto.MethodLiveMigrationEndpointRecover,
		nodeproto.MethodLiveMigrationEndpointCleanup:
		return true
	default:
		return false
	}
}

// reconcileNativeMigration performs read-back only. Source preparation cannot
// reconstruct its manifest after a crash without repeating the stop/hash
// command, so it intentionally remains uncertain for Manager-side resolution.
func (server *Server) reconcileNativeMigration(ctx context.Context, operation nodestate.Operation) {
	if operation.Method == nodeproto.MethodLiveMigrationEndpointRecover ||
		operation.Method == nodeproto.MethodLiveMigrationEndpointCleanup {
		server.reconcileLiveMigrationResolution(ctx, operation)
		return
	}
	driver, ok := server.driver.(nativeMigrationDriver)
	if !ok {
		return
	}
	var observe nodeproto.NativeMigrationObserveRequest
	var preparation *nodeproto.NativeMigrationDestinationRequest
	var policy *nodeproto.NICPolicySnapshot
	var success func(nodeproto.NativeMigrationEndpointResult) bool
	switch operation.Method {
	case nodeproto.MethodNativeMigrationDestinationPrepare,
		nodeproto.MethodNativeMigrationDestinationActivate:
		request, err := nodeproto.DecodePayload[nodeproto.NativeMigrationDestinationRequest](operation.Intent, 8<<20)
		digest, digestErr := nodeproto.NativeMigrationDestinationInputDigest(operation.Method, request)
		if err != nil || digestErr != nil || request.ValidateIntent() != nil || digest != operation.InputDigest {
			return
		}
		observe = nodeproto.NativeMigrationObserveRequest{ParentOperationID: request.Source.ParentOperationID,
			Role: nodeproto.DataTransferDestination, Target: request.Source.ReplacementTarget,
			Generation: request.Source.CurrentGeneration + 1, Volumes: request.Source.Volumes}
		if operation.Method == nodeproto.MethodNativeMigrationDestinationPrepare {
			preparation = &request
			success = func(result nodeproto.NativeMigrationEndpointResult) bool {
				return result.Outcome == nodeproto.NativeMigrationDestinationStaged
			}
		} else {
			policy = request.NativePolicy
			success = func(result nodeproto.NativeMigrationEndpointResult) bool {
				return result.Outcome == nodeproto.NativeMigrationDestinationRunning
			}
		}
	case nodeproto.MethodNativeMigrationCleanup:
		request, err := nodeproto.DecodePayload[nodeproto.NativeMigrationCleanupRequest](operation.Intent, 1<<20)
		digest, digestErr := nodeproto.NativeMigrationCleanupInputDigest(request)
		if err != nil || digestErr != nil || request.Validate() != nil || digest != operation.InputDigest {
			return
		}
		observe = nodeproto.NativeMigrationObserveRequest{ParentOperationID: request.ParentOperationID,
			Role: request.Role, Target: request.Target, Generation: request.Generation,
			ExpectedRevision: request.ExpectedRevision, Volumes: request.Volumes}
		success = func(result nodeproto.NativeMigrationEndpointResult) bool { return result.Removed }
	default:
		return
	}
	var result nodeproto.NativeMigrationEndpointResult
	var err error
	if preparation != nil {
		artifacts, readErr := server.state.ProviderArtifacts(preparation.Source.ParentOperationID)
		if readErr != nil {
			return
		}
		defer clearNodeProviderArtifacts(artifacts)
		preparation.ProviderArtifacts = &artifacts
		result, err = driver.InspectNativeMigrationPreparation(ctx, *preparation)
	} else {
		result, err = driver.ObserveNativeMigration(ctx, observe)
	}
	if err != nil || result.Validate() != nil || !success(result) {
		return
	}
	if policy != nil {
		if matches, err := server.inspectNICPolicySnapshot(ctx, *policy); err != nil || !matches {
			return
		}
	}
	raw, err := json.Marshal(result)
	if err == nil {
		server.persistReconciledResult(operation, domain.OperationStateSucceeded,
			"provider_succeeded", "", raw)
	}
}
