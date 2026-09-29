package dispatch

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/nodeproto"
	"github.com/Ithildur/virtoka/internal/panel/store"
)

func (dispatcher *Dispatcher) runLiveMigrationResolution(ctx context.Context,
	operation domain.Operation,
	resolution store.NativeMigrationResolutionPlan) (domain.Operation, error) {
	if resolution.Live == nil {
		return operation, fmt.Errorf("stored Live migration resolution is invalid")
	}
	if resolution.Intent.Decision == domain.NativeMigrationKeepDestination &&
		resolution.Live.Session.State == domain.LiveMigrationSourceRetained {
		return dispatcher.store.CompleteLiveMigrationResolution(ctx, operation.ID)
	}
	sourceRequest, destinationRequest, err := dispatcher.store.LiveMigrationObserveRequests(ctx, operation.ID)
	if err != nil {
		return operation, err
	}
	var source, destination nodeproto.LiveMigrationEndpointResult
	if err := dispatcher.node.Call(ctx, resolution.Live.Session.SourceHostID,
		nodeproto.ProtocolBusinessV1, nodeproto.MethodLiveMigrationEndpointObserve,
		resolution.Intent.MigrationOperationID, sourceRequest, &source); err != nil {
		return operation, err
	}
	if err := dispatcher.node.Call(ctx, resolution.Live.Session.DestinationHostID,
		nodeproto.ProtocolBusinessV1, nodeproto.MethodLiveMigrationEndpointObserve,
		resolution.Intent.MigrationOperationID, destinationRequest, &destination); err != nil {
		return operation, err
	}
	if !source.Matches(resolution.Live.Plan, nodeproto.DataTransferSource) ||
		!destination.Matches(resolution.Live.Plan, nodeproto.DataTransferDestination) {
		return dispatcher.failNativeMigrationResolution(ctx, operation.ID,
			"live_migration_endpoint_observation_invalid")
	}
	if resolution.Intent.Decision == domain.NativeMigrationKeepSource {
		return dispatcher.keepLiveMigrationSource(ctx, operation, resolution, source, destination)
	}
	return dispatcher.keepLiveMigrationDestination(ctx, operation, resolution, source, destination)
}

func (dispatcher *Dispatcher) keepLiveMigrationSource(ctx context.Context,
	operation domain.Operation, resolution store.NativeMigrationResolutionPlan,
	source, destination nodeproto.LiveMigrationEndpointResult) (domain.Operation, error) {
	if resolution.Live.Session.State != domain.LiveMigrationUncertain || !source.Present || source.Autostart ||
		!source.HasCompleteVolumeSet(resolution.Live.Plan) ||
		source.ConfigurationDigest != resolution.Live.Plan.ExpectedRevision ||
		(source.Power != domain.PowerStateRunning && source.Power != domain.PowerStatePaused &&
			source.Power != domain.PowerStateStopped) || destination.Autostart ||
		destination.Power == domain.PowerStateRunning {
		return dispatcher.failNativeMigrationResolution(ctx, operation.ID,
			"live_migration_keep_source_unsafe")
	}
	cleanup, err := dispatcher.store.LiveMigrationDiscardEndpointRequest(ctx, operation.ID, destination)
	if err != nil {
		return dispatcher.failNativeMigrationResolution(ctx, operation.ID,
			"live_migration_destination_cleanup_unsafe")
	}
	status, err := dispatcher.callNativeMigrationChild(ctx, resolution.Live.Session.DestinationHostID,
		nodeproto.MethodLiveMigrationEndpointCleanup, cleanup.Operation.OperationID, cleanup)
	if err != nil {
		return operation, err
	}
	if waitingMigrationResolutionChild(status) {
		return dispatcher.store.GetOperation(ctx, operation.ID)
	}
	if status.State != domain.OperationStateSucceeded {
		return dispatcher.failNativeMigrationResolution(ctx, operation.ID,
			migrationResolutionCode(status, "live_migration_destination_cleanup_failed"))
	}
	var cleaned nodeproto.LiveMigrationEndpointResult
	if json.Unmarshal(status.Result, &cleaned) != nil ||
		!cleaned.Matches(resolution.Live.Plan, nodeproto.DataTransferDestination) || !cleaned.Removed {
		return dispatcher.failNativeMigrationResolution(ctx, operation.ID,
			"live_migration_destination_cleanup_result_invalid")
	}
	policyRequest, policy, ready, code, err := dispatcher.applyLiveMigrationResolutionPolicy(ctx,
		operation.ID, resolution.Live.Session.SourceHostID)
	if err != nil {
		return operation, err
	}
	if code != "" {
		return dispatcher.failNativeMigrationResolution(ctx, operation.ID, code)
	}
	if !ready {
		return dispatcher.store.GetOperation(ctx, operation.ID)
	}
	if source.Power == domain.PowerStateStopped {
		meter := lifecycleFlow{store: dispatcher.store, node: dispatcher.node}
		if err := meter.stopMeterSources(ctx, resolution.Live.Session.ServerID,
			resolution.Live.Session.SourceHostID, domain.CounterBoundaryMigration, ""); err != nil {
			return operation, err
		}
	}
	if source.Power == domain.PowerStateRunning || source.Power == domain.PowerStatePaused {
		if err := dispatcher.startMigrationMeter(ctx, resolution.Live.Session.ServerID,
			resolution.Live.Session.SourceHostID, resolution.Live.Session.SourceGeneration, true); err != nil {
			return operation, err
		}
	}
	recoverRequest, err := dispatcher.store.LiveMigrationEndpointRecoverRequest(ctx,
		operation.ID, source, policyRequest, policy)
	if err != nil {
		return operation, err
	}
	status, err = dispatcher.callNativeMigrationChild(ctx, resolution.Live.Session.SourceHostID,
		nodeproto.MethodLiveMigrationEndpointRecover,
		recoverRequest.Operation.OperationID, recoverRequest)
	if err != nil {
		return operation, err
	}
	if waitingMigrationResolutionChild(status) {
		return dispatcher.store.GetOperation(ctx, operation.ID)
	}
	if status.State != domain.OperationStateSucceeded {
		return dispatcher.failNativeMigrationResolution(ctx, operation.ID,
			migrationResolutionCode(status, "live_migration_source_recovery_failed"))
	}
	var recovered nodeproto.LiveMigrationEndpointResult
	if json.Unmarshal(status.Result, &recovered) != nil ||
		!recovered.Matches(resolution.Live.Plan, nodeproto.DataTransferSource) ||
		recovered.Power != domain.PowerStateRunning || recovered.Autostart {
		return dispatcher.failNativeMigrationResolution(ctx, operation.ID,
			"live_migration_source_recovery_result_invalid")
	}
	if source.Power == domain.PowerStateStopped {
		if err := dispatcher.startMigrationMeter(ctx, resolution.Live.Session.ServerID,
			resolution.Live.Session.SourceHostID, resolution.Live.Session.SourceGeneration, false); err != nil {
			return operation, err
		}
	}
	if err := dispatcher.releaseLiveMigrationArtifacts(ctx, *resolution.Live); err != nil {
		return operation, fmt.Errorf("release Live migration Provider artifacts: %w", err)
	}
	return dispatcher.store.ResolveLiveMigrationKeepSource(ctx, operation.ID, recovered, cleaned)
}

func (dispatcher *Dispatcher) keepLiveMigrationDestination(ctx context.Context,
	operation domain.Operation, resolution store.NativeMigrationResolutionPlan,
	source, destination nodeproto.LiveMigrationEndpointResult) (domain.Operation, error) {
	state := resolution.Live.Session.State
	if source.Autostart || !source.Present || source.Power != domain.PowerStateStopped ||
		!source.HasCompleteVolumeSet(resolution.Live.Plan) ||
		source.ConfigurationDigest != resolution.Live.Plan.ExpectedRevision ||
		destination.Autostart || !destination.Present ||
		!destination.HasCompleteVolumeSet(resolution.Live.Plan) ||
		(destination.Power != domain.PowerStatePaused && destination.Power != domain.PowerStateRunning &&
			destination.Power != domain.PowerStateStopped) {
		return dispatcher.failNativeMigrationResolution(ctx, operation.ID,
			"live_migration_keep_destination_unsafe")
	}
	if state == domain.LiveMigrationUncertain {
		binding, err := dispatcher.store.CurrentBinding(ctx, resolution.Live.Session.ServerID)
		if err != nil {
			return operation, err
		}
		if binding.Generation == resolution.Live.Session.SourceGeneration {
			meter := lifecycleFlow{store: dispatcher.store, node: dispatcher.node}
			if err := meter.stopMeterSources(ctx, resolution.Live.Session.ServerID,
				resolution.Live.Session.SourceHostID, domain.CounterBoundaryMigration, ""); err != nil {
				return operation, err
			}
		}
		if _, err := dispatcher.store.BeginLiveMigrationDestinationResolution(ctx,
			operation.ID, source, destination); err != nil {
			return dispatcher.failNativeMigrationResolution(ctx, operation.ID,
				"live_migration_keep_destination_unsafe")
		}
		return dispatcher.store.GetOperation(ctx, operation.ID)
	}

	policyRequest, policy, ready, code, err := dispatcher.applyLiveMigrationResolutionPolicy(ctx,
		operation.ID, resolution.Live.Session.DestinationHostID)
	if err != nil {
		return operation, err
	}
	if code != "" {
		return dispatcher.failNativeMigrationResolution(ctx, operation.ID, code)
	}
	if !ready {
		return dispatcher.store.GetOperation(ctx, operation.ID)
	}

	switch state {
	case domain.LiveMigrationPolicyApplying:
		binding, err := dispatcher.store.CurrentBinding(ctx, resolution.Live.Session.ServerID)
		if err != nil {
			return operation, err
		}
		if binding.Generation == resolution.Live.Session.SourceGeneration {
			if _, err := dispatcher.store.AdvanceLiveMigrationResolution(ctx, operation.ID,
				domain.LiveMigrationPolicyApplying, domain.LiveMigrationBindingSwitching,
				domain.LiveMigrationOutcomeDestinationPaused); err != nil {
				return operation, err
			}
			return dispatcher.store.GetOperation(ctx, operation.ID)
		}
		if binding.Generation != resolution.Live.Session.DestinationGeneration {
			return dispatcher.failNativeMigrationResolution(ctx, operation.ID,
				"live_migration_binding_resolution_invalid")
		}
		_, err = dispatcher.store.AdvanceLiveMigrationResolution(ctx, operation.ID,
			domain.LiveMigrationPolicyApplying, domain.LiveMigrationMeterStarting,
			liveResolutionDestinationOutcome(destination.Power))
		return dispatcher.liveMigrationOperation(ctx, operation.ID, err)

	case domain.LiveMigrationBindingSwitching:
		inventory, err := readInventory(ctx, dispatcher.store, dispatcher.node, resolution.Live.Session.DestinationHostID, nodeproto.InventoryRequest{})
		if err != nil {
			return operation, err
		}
		artifacts := &nodeproto.NativeProviderArtifactSet{}
		if err := dispatcher.node.Call(ctx, resolution.Live.Session.DestinationHostID,
			nodeproto.ProtocolBusinessV1, nodeproto.MethodNativeProviderArtifactGet, "",
			nodeproto.NativeProviderArtifactRequest{Target: resolution.Live.Plan.Target,
				BindingGeneration:           resolution.Live.Session.DestinationGeneration,
				ExpectedConfigurationDigest: destination.ConfigurationDigest}, artifacts); err != nil {
			return operation, err
		}
		defer clearNativeProviderArtifacts(artifacts)
		quota, err := dispatcher.liveMigrationQuota(ctx, resolution.Live.Session)
		if err != nil {
			return operation, err
		}
		if _, err := dispatcher.store.ResolveLiveMigrationBinding(ctx, operation.ID,
			destination, inventory, artifacts, quota); err != nil {
			return operation, err
		}
		return dispatcher.store.GetOperation(ctx, operation.ID)

	case domain.LiveMigrationMeterStarting:
		if err := dispatcher.releaseLiveMigrationArtifacts(ctx, *resolution.Live); err != nil {
			return operation, fmt.Errorf("release Live migration Provider artifacts: %w", err)
		}
		if err := dispatcher.startLiveMigrationMeter(ctx, resolution.Live.Session, destination.Power != domain.PowerStateStopped); err != nil {
			return operation, err
		}
		_, err := dispatcher.store.AdvanceLiveMigrationResolution(ctx, operation.ID,
			domain.LiveMigrationMeterStarting, domain.LiveMigrationDestinationResuming,
			liveResolutionDestinationOutcome(destination.Power))
		return dispatcher.liveMigrationOperation(ctx, operation.ID, err)

	case domain.LiveMigrationDestinationResuming:
		recoverRequest, err := dispatcher.store.LiveMigrationEndpointRecoverRequest(ctx,
			operation.ID, destination, policyRequest, policy)
		if err != nil {
			return operation, err
		}
		status, err := dispatcher.callNativeMigrationChild(ctx,
			resolution.Live.Session.DestinationHostID,
			nodeproto.MethodLiveMigrationEndpointRecover,
			recoverRequest.Operation.OperationID, recoverRequest)
		if err != nil {
			return operation, err
		}
		if status.State == domain.OperationStateRunning {
			return dispatcher.store.GetOperation(ctx, operation.ID)
		}
		var observed nodeproto.LiveMigrationEndpointResult
		if err := dispatcher.node.Call(ctx, resolution.Live.Session.DestinationHostID,
			nodeproto.ProtocolBusinessV1, nodeproto.MethodLiveMigrationEndpointObserve,
			resolution.Live.Session.OperationID, nodeproto.LiveMigrationEndpointObserveRequest{
				Plan: resolution.Live.Plan, Role: nodeproto.DataTransferDestination,
			}, &observed); err != nil ||
			!observed.Matches(resolution.Live.Plan, nodeproto.DataTransferDestination) ||
			!observed.Present || observed.Autostart ||
			!observed.HasCompleteVolumeSet(resolution.Live.Plan) ||
			(observed.Power != domain.PowerStateRunning &&
				observed.Power != domain.PowerStatePaused &&
				observed.Power != domain.PowerStateStopped) {
			return dispatcher.failNativeMigrationResolution(ctx, operation.ID,
				"live_migration_destination_observation_invalid")
		}
		if _, err := dispatcher.store.RetainLiveMigrationSource(ctx,
			resolution.Live.Session.OperationID, source, observed); err != nil {
			return operation, err
		}
		return dispatcher.store.CompleteLiveMigrationResolution(ctx, operation.ID)

	default:
		return dispatcher.failNativeMigrationResolution(ctx, operation.ID,
			"live_migration_resolution_phase_invalid")
	}
}

func (dispatcher *Dispatcher) applyLiveMigrationResolutionPolicy(ctx context.Context,
	resolutionID domain.OperationID, hostID domain.HostID) (nodeproto.NICPolicyApplyRequest,
	nodeproto.NICPolicyApplyResult, bool, string, error) {
	request, err := dispatcher.store.LiveMigrationResolutionPolicyRequest(ctx, resolutionID)
	if err != nil {
		return nodeproto.NICPolicyApplyRequest{}, nodeproto.NICPolicyApplyResult{}, false, "", err
	}
	status, err := dispatcher.callNativeMigrationChild(ctx, hostID, nodeproto.MethodNICPolicyApply,
		request.Operation.OperationID, request)
	if err != nil {
		return request, nodeproto.NICPolicyApplyResult{}, false, "", err
	}
	if waitingMigrationResolutionChild(status) {
		return request, nodeproto.NICPolicyApplyResult{}, false, "", nil
	}
	if status.State != domain.OperationStateSucceeded {
		return request, nodeproto.NICPolicyApplyResult{}, false,
			migrationResolutionCode(status, "live_migration_policy_failed"), nil
	}
	var result nodeproto.NICPolicyApplyResult
	if json.Unmarshal(status.Result, &result) != nil || !result.Matches(request) {
		return request, nodeproto.NICPolicyApplyResult{}, false,
			"live_migration_policy_result_invalid", nil
	}
	return request, result, true, "", nil
}

func waitingMigrationResolutionChild(status nodeproto.OperationStatus) bool {
	return status.State == domain.OperationStateRunning || status.State == domain.OperationStateUncertain
}

func migrationResolutionCode(status nodeproto.OperationStatus, fallback string) string {
	if status.ErrorCode != "" {
		return status.ErrorCode
	}
	return fallback
}

func liveResolutionDestinationOutcome(power domain.PowerState) domain.LiveMigrationOutcome {
	if power == domain.PowerStateRunning {
		return domain.LiveMigrationOutcomeDestinationActive
	}
	if power == domain.PowerStateStopped {
		return domain.LiveMigrationOutcomeDestinationStopped
	}
	return domain.LiveMigrationOutcomeDestinationPaused
}
