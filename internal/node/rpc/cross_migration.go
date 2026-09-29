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

func (server *Server) prepareCrossMigrationSource(ctx context.Context,
	frame nodeproto.Frame) (any, *nodeproto.Error) {
	request, err := nodeproto.DecodePayload[nodeproto.CrossMigrationSourceRequest](frame.Payload, 4<<20)
	if err != nil || request.Validate() != nil ||
		frame.Header.OperationID != string(request.Operation.OperationID) {
		return nil, invalidPayload()
	}
	digest, err := nodeproto.CrossMigrationSourceInputDigest(request)
	if err != nil || digest != request.Operation.InputDigest {
		return nil, &nodeproto.Error{Code: "input_digest_mismatch",
			Message: "Cross-Provider migration source intent digest does not match typed input"}
	}
	driver, ok := server.driver.(crossMigrationDriver)
	if !ok || !crossMigrationTargetMatchesProfile(request.CurrentTarget, server.state.Identity().Profile) {
		return nil, &nodeproto.Error{Code: "capability_missing",
			Message: "Cross-Provider cold migration is unavailable on this source"}
	}
	operation, reused, failure := server.beginNativeMigrationOperation(frame, request.Operation,
		request.CurrentTarget, request.CurrentGeneration)
	if failure != nil {
		return nil, failure
	}
	operation, finishCall, failure := server.beginNativeMigrationDispatch(operation, reused,
		"cross_migration_source_dispatching", "cross_migration_source_uncertain")
	if failure != nil {
		return nil, failure
	}
	if finishCall == nil {
		return operationStatus(operation), nil
	}
	defer finishCall()
	result, actionErr := driver.PrepareCrossMigrationSource(ctx, request)
	return server.finishCrossMigration(operation, result, actionErr,
		"cross_migration_source_uncertain")
}

func (server *Server) prepareCrossMigrationDestination(ctx context.Context,
	frame nodeproto.Frame) (any, *nodeproto.Error) {
	return server.mutateCrossMigrationDestination(ctx, frame,
		nodeproto.MethodCrossMigrationDestinationPrepare)
}

func (server *Server) activateCrossMigrationDestination(ctx context.Context,
	frame nodeproto.Frame) (any, *nodeproto.Error) {
	return server.mutateCrossMigrationDestination(ctx, frame,
		nodeproto.MethodCrossMigrationDestinationActivate)
}

func (server *Server) mutateCrossMigrationDestination(ctx context.Context, frame nodeproto.Frame,
	method nodeproto.Method) (any, *nodeproto.Error) {
	maximum := 4 << 20
	if method == nodeproto.MethodCrossMigrationDestinationActivate {
		maximum = 12 << 20
	}
	request, err := nodeproto.DecodePayload[nodeproto.CrossMigrationDestinationRequest](frame.Payload, maximum)
	if err != nil || frame.Header.Method != method ||
		frame.Header.OperationID != string(request.Operation.OperationID) {
		return nil, invalidPayload()
	}
	digest, err := nodeproto.CrossMigrationDestinationInputDigest(method, request)
	if err != nil || digest != request.Operation.InputDigest {
		return nil, &nodeproto.Error{Code: "input_digest_mismatch",
			Message: "Cross-Provider migration destination intent digest does not match typed input"}
	}
	driver, ok := server.driver.(crossMigrationDriver)
	identity := server.state.Identity()
	if !ok || !crossMigrationTargetMatchesProfile(request.Source.ReplacementTarget, identity.Profile) {
		return nil, &nodeproto.Error{Code: "capability_missing",
			Message: "Cross-Provider cold migration is unavailable on this destination"}
	}
	_, done, working := server.beginOperationWork(request.Operation.OperationID)
	if !working {
		if operation, exists := server.state.Operation(request.Operation.OperationID); exists {
			return operationStatus(operation), nil
		}
		return nil, &nodeproto.Error{Code: "provider_busy", Message: "Migration worker is unavailable", Retryable: true}
	}
	defer done()
	if method == nodeproto.MethodCrossMigrationDestinationActivate && request.Native != nil {
		policyDriver, policyOK := server.driver.(nicPolicyDriver)
		if !policyOK || request.Native.NativePolicy == nil ||
			request.Native.NativePolicy.InstallationID != identity.InstallationID {
			return nil, &nodeproto.Error{Code: "capability_missing",
				Message: "Native migration NIC policy is unavailable"}
		}
		policies, compileErr := request.Native.NativePolicy.Compile()
		if compileErr != nil {
			return nil, invalidPayload()
		}
		operation, reused, failure := server.beginNativeMigrationOperation(frame,
			request.Operation, request.Source.ReplacementTarget,
			request.Source.CurrentGeneration+1, nicPolicyResource())
		if failure != nil {
			return nil, failure
		}
		operation, finishCall, failure := server.beginNativeMigrationDispatch(operation, reused,
			"cross_migration_destination_activate_dispatching",
			"cross_migration_destination_start_uncertain")
		if failure != nil {
			return nil, failure
		}
		if finishCall == nil {
			return operationStatus(operation), nil
		}
		defer finishCall()
		if _, err := server.applyNICPolicySnapshot(ctx, *request.Native.NativePolicy,
			policies, policyDriver); err != nil {
			state, phase, code := domain.OperationStateUncertain,
				"migration_policy_uncertain", "nic_policy_uncertain"
			if errors.Is(err, errNICPolicyStale) || errors.Is(err, errNICPolicyClock) ||
				errors.Is(err, provider.ErrInvalidTarget) || errors.Is(err, provider.ErrConfigChanged) ||
				errors.Is(err, provider.ErrOwnershipConflict) || errors.Is(err, provider.ErrCapabilityMissing) {
				state, phase, code = domain.OperationStateFailed,
					"migration_policy_rejected", "nic_policy_invalid"
				if errors.Is(err, errNICPolicyStale) {
					code = "config_changed"
				}
			}
			finished, finishErr := server.state.FinishOperation(operation.ID, state, phase, code)
			if finishErr != nil {
				return nil, internalFailure()
			}
			return operationStatus(finished), nil
		}
		result, actionErr := driver.ActivateCrossMigrationDestination(ctx, request)
		return server.finishCrossMigration(operation, result, actionErr,
			"cross_migration_destination_start_uncertain")
	}
	operation, reused, failure := server.beginNativeMigrationOperation(frame,
		request.Operation, request.Source.ReplacementTarget,
		request.Source.CurrentGeneration+1)
	if failure != nil {
		return nil, failure
	}
	operation, finishCall, failure := server.beginNativeMigrationDispatch(operation, reused,
		"cross_migration_destination_prepare_dispatching",
		"cross_migration_destination_stage_uncertain")
	if failure != nil {
		return nil, failure
	}
	if finishCall == nil {
		return operationStatus(operation), nil
	}
	defer finishCall()
	var result nodeproto.CrossMigrationEndpointResult
	var actionErr error
	if method == nodeproto.MethodCrossMigrationDestinationActivate {
		result, actionErr = driver.ActivateCrossMigrationDestination(ctx, request)
	} else {
		result, actionErr = driver.PrepareCrossMigrationDestination(ctx, request)
	}
	return server.finishCrossMigration(operation, result, actionErr,
		"cross_migration_destination_stage_uncertain")
}

func (server *Server) observeCrossMigration(ctx context.Context,
	frame nodeproto.Frame) (any, *nodeproto.Error) {
	request, err := nodeproto.DecodePayload[nodeproto.CrossMigrationObserveRequest](frame.Payload, 2<<20)
	if err != nil || request.Validate() != nil ||
		frame.Header.OperationID != string(request.ParentOperationID) {
		return nil, invalidPayload()
	}
	driver, ok := server.driver.(crossMigrationDriver)
	if !ok || !crossMigrationTargetMatchesProfile(request.Target, server.state.Identity().Profile) {
		return nil, &nodeproto.Error{Code: "capability_missing",
			Message: "Cross-Provider cold migration observation is unavailable"}
	}
	result, err := driver.ObserveCrossMigration(ctx, request)
	if err != nil || result.Validate() != nil {
		return nil, crossMigrationReadFailure(err)
	}
	return result, nil
}

func (server *Server) cleanupCrossMigration(ctx context.Context,
	frame nodeproto.Frame) (any, *nodeproto.Error) {
	request, err := nodeproto.DecodePayload[nodeproto.CrossMigrationCleanupRequest](frame.Payload, 4<<20)
	if err != nil || request.Validate() != nil ||
		frame.Header.OperationID != string(request.Operation.OperationID) {
		return nil, invalidPayload()
	}
	digest, err := nodeproto.CrossMigrationCleanupInputDigest(request)
	if err != nil || digest != request.Operation.InputDigest {
		return nil, &nodeproto.Error{Code: "input_digest_mismatch",
			Message: "Cross-Provider migration cleanup intent digest does not match typed input"}
	}
	driver, ok := server.driver.(crossMigrationDriver)
	if !ok || !crossMigrationTargetMatchesProfile(request.Target, server.state.Identity().Profile) {
		return nil, &nodeproto.Error{Code: "capability_missing",
			Message: "Cross-Provider cold migration cleanup is unavailable"}
	}
	_, done, working := server.beginOperationWork(request.Operation.OperationID)
	if !working {
		if operation, exists := server.state.Operation(request.Operation.OperationID); exists {
			return operationStatus(operation), nil
		}
		return nil, &nodeproto.Error{Code: "provider_busy", Message: "Migration worker is unavailable", Retryable: true}
	}
	defer done()
	operation, finishCall, failure := server.beginMigrationCleanup(frame, request.Operation,
		request.RetryToken, request.Target, request.Generation, "cross_migration_cleanup_dispatching", "cross_migration_cleanup_uncertain")
	if failure != nil {
		return nil, failure
	}
	if finishCall == nil {
		return operationStatus(operation), nil
	}
	defer finishCall()
	result, actionErr := driver.CleanupCrossMigration(ctx, request)
	return server.finishCrossMigration(operation, result, actionErr,
		"cross_migration_cleanup_uncertain")
}

func (server *Server) finishCrossMigration(operation nodestate.Operation, result any,
	actionErr error, uncertainCode string) (any, *nodeproto.Error) {
	if actionErr != nil {
		finished, failure := server.finishDispatchError(operation, actionErr, uncertainCode)
		if failure != nil {
			return nil, failure
		}
		return operationStatus(finished), nil
	}
	valid := false
	switch value := result.(type) {
	case nodeproto.CrossMigrationSourceResult:
		valid = operation.Method == nodeproto.MethodCrossMigrationSourcePrepare && value.Validate() == nil
	case nodeproto.CrossMigrationEndpointResult:
		valid = value.Validate() == nil
		switch operation.Method {
		case nodeproto.MethodCrossMigrationDestinationPrepare:
			valid = valid && value.Staged
		case nodeproto.MethodCrossMigrationDestinationActivate:
			valid = valid && value.Running && ((value.Target.Native != nil && value.NativeProvision != nil) ||
				(value.Target.PVE != nil && value.PVEProvision != nil))
		case nodeproto.MethodCrossMigrationCleanup:
			valid = valid && value.Removed
		default:
			valid = false
		}
	}
	if !valid {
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
	finished, err := server.state.FinishOperationWithResult(operation.ID,
		domain.OperationStateSucceeded, "provider_succeeded", "", raw)
	if err != nil {
		return nil, internalFailure()
	}
	return operationStatus(finished), nil
}

func crossMigrationTargetMatchesProfile(target nodeproto.ServerTarget, profile domain.NodeProfile) bool {
	return target.PVE != nil && profile == domain.NodeProfilePVE ||
		target.Native != nil && profile == domain.NodeProfileNativeQEMU
}

func crossMigrationReadFailure(err error) *nodeproto.Error {
	switch {
	case errors.Is(err, provider.ErrCapabilityMissing):
		return &nodeproto.Error{Code: "capability_missing",
			Message: "Cross-Provider migration requirements are unavailable"}
	case errors.Is(err, provider.ErrConfigChanged):
		return &nodeproto.Error{Code: "config_changed",
			Message: "Cross-Provider migration endpoint changed"}
	case errors.Is(err, provider.ErrOwnershipConflict):
		return &nodeproto.Error{Code: "ownership_conflict",
			Message: "Cross-Provider migration endpoint ownership conflicts"}
	case errors.Is(err, provider.ErrInvalidTarget):
		return &nodeproto.Error{Code: "not_found",
			Message: "Cross-Provider migration endpoint does not exist"}
	case errors.Is(err, provider.ErrProviderBusy):
		return &nodeproto.Error{Code: "provider_busy",
			Message: "Cross-Provider migration endpoint is busy", Retryable: true}
	default:
		return &nodeproto.Error{Code: "provider_unavailable",
			Message: "Cross-Provider migration endpoint could not be observed", Retryable: true}
	}
}

func crossMigrationMethod(method nodeproto.Method) bool {
	switch method {
	case nodeproto.MethodCrossMigrationSourcePrepare,
		nodeproto.MethodCrossMigrationDestinationPrepare,
		nodeproto.MethodCrossMigrationDestinationActivate,
		nodeproto.MethodCrossMigrationCleanup:
		return true
	default:
		return false
	}
}

func migrationJournalMethod(method nodeproto.Method) bool {
	return nativeMigrationMethod(method) || crossMigrationMethod(method)
}

// Destination preparation is an idempotent write to the same reserved objects.
// Activation is observed without replaying VM actions;
// source export and endpoint deletion require Manager-side resolution.
func (server *Server) reconcileCrossMigration(ctx context.Context, operation nodestate.Operation) {
	_, done, working := server.beginOperationWork(operation.ID)
	if !working {
		return
	}
	defer done()
	if operation.Method != nodeproto.MethodCrossMigrationDestinationPrepare &&
		operation.Method != nodeproto.MethodCrossMigrationDestinationActivate {
		return
	}
	driver, ok := server.driver.(crossMigrationDriver)
	if !ok {
		return
	}
	request, err := nodeproto.DecodePayload[nodeproto.CrossMigrationDestinationRequest](operation.Intent, 12<<20)
	digest, digestErr := nodeproto.CrossMigrationDestinationInputDigest(operation.Method, request)
	if err != nil || digestErr != nil || digest != operation.InputDigest {
		return
	}
	observe := nodeproto.CrossMigrationObserveRequest{
		ParentOperationID: request.Source.ParentOperationID,
		Target:            request.Source.ReplacementTarget,
		Generation:        request.Source.CurrentGeneration + 1,
		Role:              nodeproto.DataTransferDestination,
		Disks:             request.Source.Disks,
		NVRAM:             request.Source.NVRAM,
	}
	if request.PVE != nil {
		observe.PVEStorage = request.PVE.Storage
	}
	if request.Native != nil {
		provision, err := request.NativeProvision()
		if err != nil {
			return
		}
		observe.NativeProvision = &provision
	}
	var result nodeproto.CrossMigrationEndpointResult
	if operation.Method == nodeproto.MethodCrossMigrationDestinationPrepare {
		result, err = driver.PrepareCrossMigrationDestination(ctx, request)
	} else {
		result, err = driver.ObserveCrossMigration(ctx, observe)
	}
	if err != nil || result.Validate() != nil ||
		operation.Method == nodeproto.MethodCrossMigrationDestinationPrepare && !result.Staged ||
		operation.Method == nodeproto.MethodCrossMigrationDestinationActivate && !result.Running {
		return
	}
	if operation.Method == nodeproto.MethodCrossMigrationDestinationActivate && request.Native != nil {
		if request.Native.NativePolicy == nil {
			return
		}
		if matches, err := server.inspectNICPolicySnapshot(ctx, *request.Native.NativePolicy); err != nil || !matches {
			return
		}
	}
	raw, err := json.Marshal(result)
	if err == nil {
		server.persistReconciledResult(operation, domain.OperationStateSucceeded,
			"provider_succeeded", "", raw)
	}
}
