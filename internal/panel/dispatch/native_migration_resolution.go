package dispatch

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/nodeproto"
	"github.com/Ithildur/virtoka/internal/panel/store"
)

func (dispatcher *Dispatcher) runNativeMigrationResolution(ctx context.Context,
	operation domain.Operation) (domain.Operation, error) {
	resolution, err := dispatcher.store.NativeMigrationResolutionPlan(ctx, operation.ID)
	if err != nil {
		return operation, err
	}
	if operation.State == domain.OperationStateQueued {
		resolution, err = dispatcher.store.StartNativeMigrationResolution(ctx, operation.ID)
		if err != nil {
			return operation, err
		}
		operation = resolution.Operation
	}
	if operation.State != domain.OperationStateRunning {
		return operation, nil
	}
	if resolution.Live != nil {
		return dispatcher.runLiveMigrationResolution(ctx, operation, resolution)
	}
	if resolution.Cross != nil {
		return dispatcher.runCrossMigrationResolution(ctx, operation, resolution)
	}
	if resolution.Intent.Decision == domain.NativeMigrationKeepDestination &&
		resolution.Migration.Phase == store.NativeMigrationSourceRetained {
		return dispatcher.store.CompleteNativeMigrationResolution(ctx, operation.ID)
	}

	sourceRequest, destinationRequest, err := dispatcher.store.NativeMigrationObserveRequests(ctx,
		resolution.Intent.MigrationOperationID)
	if err != nil {
		return operation, err
	}
	var source, destination nodeproto.NativeMigrationEndpointResult
	if err := dispatcher.node.Call(ctx, resolution.Migration.SourceHostID, nodeproto.ProtocolBusinessV1,
		nodeproto.MethodNativeMigrationObserve, resolution.Intent.MigrationOperationID,
		sourceRequest, &source); err != nil {
		return operation, err
	}
	if err := dispatcher.node.Call(ctx, resolution.Migration.DestinationHostID, nodeproto.ProtocolBusinessV1,
		nodeproto.MethodNativeMigrationObserve, resolution.Intent.MigrationOperationID,
		destinationRequest, &destination); err != nil {
		return operation, err
	}
	if source.Validate() != nil || destination.Validate() != nil {
		return dispatcher.failNativeMigrationResolution(ctx, operation.ID,
			"native_migration_endpoint_observation_invalid")
	}
	if resolution.Intent.Decision == domain.NativeMigrationKeepSource {
		return dispatcher.keepNativeMigrationSource(ctx, operation, resolution, source, destination)
	}
	return dispatcher.keepNativeMigrationDestination(ctx, operation, resolution, source, destination)
}

func (dispatcher *Dispatcher) keepNativeMigrationSource(ctx context.Context, operation domain.Operation,
	resolution store.NativeMigrationResolutionPlan, source,
	destination nodeproto.NativeMigrationEndpointResult) (domain.Operation, error) {
	if source.ParentOperationID != resolution.Intent.MigrationOperationID ||
		!source.Target.Equal(resolution.Migration.CurrentTarget) ||
		source.Generation != resolution.Migration.CurrentGeneration ||
		source.Outcome != nodeproto.NativeMigrationSourceCurrent ||
		(source.Power != domain.PowerStateRunning && source.Power != domain.PowerStateStopped) ||
		destination.ParentOperationID != resolution.Intent.MigrationOperationID ||
		!destination.Target.Equal(resolution.Migration.DestinationTarget) ||
		destination.Generation != resolution.Migration.DestinationGeneration ||
		destination.Power == domain.PowerStateRunning || destination.Power == domain.PowerStatePaused ||
		destination.Outcome == nodeproto.NativeMigrationDestinationRunning {
		return dispatcher.failNativeMigrationResolution(ctx, operation.ID,
			"native_migration_keep_source_unsafe")
	}
	cleanup, err := dispatcher.store.NativeMigrationDestinationCleanupRequest(ctx,
		resolution.Intent.MigrationOperationID, destination)
	if err != nil {
		return dispatcher.failNativeMigrationResolution(ctx, operation.ID,
			"native_migration_destination_cleanup_unsafe")
	}
	status, err := dispatcher.callNativeMigrationChild(ctx, resolution.Migration.DestinationHostID,
		nodeproto.MethodNativeMigrationCleanup, cleanup.Operation.OperationID, cleanup)
	if err != nil {
		return operation, err
	}
	if status.State == domain.OperationStateRunning {
		return dispatcher.store.GetOperation(ctx, operation.ID)
	}
	if status.State != domain.OperationStateSucceeded {
		return dispatcher.failNativeMigrationResolution(ctx, operation.ID,
			"native_migration_destination_cleanup_failed")
	}
	var cleaned nodeproto.NativeMigrationEndpointResult
	if json.Unmarshal(status.Result, &cleaned) != nil || cleaned.Validate() != nil || !cleaned.Removed {
		return dispatcher.failNativeMigrationResolution(ctx, operation.ID,
			"native_migration_destination_cleanup_result_invalid")
	}
	if err := dispatcher.releaseNativeMigrationArtifacts(ctx, resolution.Migration); err != nil {
		return operation, fmt.Errorf("release Native migration Provider artifacts: %w", err)
	}
	// Even an already running source needs the durable rollback acknowledgement.
	status, err = dispatcher.rollbackMigrationSource(ctx, resolution)
	if err != nil {
		return operation, err
	}
	if !status.State.Terminal() {
		return dispatcher.store.GetOperation(ctx, operation.ID)
	}
	if status.State != domain.OperationStateSucceeded {
		return dispatcher.failNativeMigrationResolution(ctx, operation.ID,
			"native_migration_source_restart_failed")
	}
	var observed nodeproto.NativeMigrationEndpointResult
	if err := dispatcher.node.Call(ctx, resolution.Migration.SourceHostID,
		nodeproto.ProtocolBusinessV1, nodeproto.MethodNativeMigrationObserve,
		resolution.Intent.MigrationOperationID, nodeproto.NativeMigrationObserveRequest{
			ParentOperationID: resolution.Intent.MigrationOperationID,
			Role:              nodeproto.DataTransferSource,
			Target:            resolution.Migration.CurrentTarget,
			Generation:        resolution.Migration.CurrentGeneration,
			ExpectedRevision:  source.ConfigurationDigest,
			Volumes:           sourceRequestVolumes(resolution.Migration),
		}, &observed); err != nil {
		return operation, err
	}
	source = observed
	if source.Validate() != nil || source.Power != domain.PowerStateRunning ||
		source.Outcome != nodeproto.NativeMigrationSourceCurrent {
		return dispatcher.failNativeMigrationResolution(ctx, operation.ID,
			"native_migration_source_restart_unproved")
	}
	return dispatcher.store.ResolveNativeMigrationKeepSource(ctx, operation.ID, source, cleaned)
}

func (dispatcher *Dispatcher) rollbackMigrationSource(ctx context.Context, resolution store.NativeMigrationResolutionPlan) (nodeproto.OperationStatus, error) {
	hostID := resolution.Migration.SourceHostID
	if resolution.Cross != nil {
		hostID = resolution.Cross.SourceHostID
	}
	request, err := dispatcher.store.MigrationSourceStartRequest(ctx, resolution.Operation.ID)
	if err != nil {
		return nodeproto.OperationStatus{}, err
	}
	return dispatcher.callNativeMigrationChild(ctx, hostID, nodeproto.MethodServerStart, request.Operation.OperationID, request)
}

func (dispatcher *Dispatcher) keepNativeMigrationDestination(ctx context.Context,
	operation domain.Operation, resolution store.NativeMigrationResolutionPlan,
	source, destination nodeproto.NativeMigrationEndpointResult) (domain.Operation, error) {
	if destination.ParentOperationID != resolution.Intent.MigrationOperationID ||
		!destination.Target.Equal(resolution.Migration.DestinationTarget) ||
		destination.Generation != resolution.Migration.DestinationGeneration ||
		(destination.Outcome != nodeproto.NativeMigrationDestinationRunning ||
			destination.Power != domain.PowerStateRunning) &&
			(destination.Outcome != nodeproto.NativeMigrationDestinationStaged ||
				destination.Power != domain.PowerStateStopped) ||
		destination.ConfigurationDigest == "" ||
		source.ParentOperationID != resolution.Intent.MigrationOperationID ||
		!source.Target.Equal(resolution.Migration.CurrentTarget) ||
		source.Generation != resolution.Migration.CurrentGeneration ||
		source.Power == domain.PowerStateRunning || source.Power == domain.PowerStatePaused {
		return dispatcher.failNativeMigrationResolution(ctx, operation.ID,
			"native_migration_keep_destination_unsafe")
	}
	plan := resolution.Migration
	var err error
	if plan.Phase == store.NativeMigrationUncertain {
		plan, err = dispatcher.store.AcceptResolvedNativeDestination(ctx, operation.ID,
			source, destination)
		if err != nil {
			return operation, err
		}
	}
	if plan.Phase == store.NativeMigrationDestinationReady {
		inventory, err := readInventory(ctx, dispatcher.store, dispatcher.node, plan.DestinationHostID, nodeproto.InventoryRequest{})
		if err != nil {
			return operation, err
		}
		artifacts, err := dispatcher.nativeMigrationDestinationArtifacts(ctx, plan, destination)
		if err != nil {
			return operation, err
		}
		defer clearNativeProviderArtifacts(artifacts)
		if _, err := dispatcher.store.CompleteNativeMigrationBinding(ctx,
			plan.OperationID, destination, inventory, artifacts); err != nil {
			return operation, err
		}
		plan, err = dispatcher.store.NativeMigrationPlan(ctx, plan.OperationID)
		if err != nil {
			return operation, err
		}
	}
	if plan.Phase == store.NativeMigrationBindingSwitched {
		if _, err := dispatcher.retainNativeMigration(ctx, operation, plan); err != nil {
			return operation, err
		}
		return dispatcher.store.CompleteNativeMigrationResolution(ctx, operation.ID)
	}
	return dispatcher.failNativeMigrationResolution(ctx, operation.ID,
		"native_migration_keep_destination_phase_invalid")
}

func sourceRequestVolumes(plan store.NativeMigrationPlan) []nodeproto.NativeMigrationVolume {
	if plan.SourceResult != nil {
		return plan.SourceResult.Volumes
	}
	return plan.Volumes
}

func (dispatcher *Dispatcher) failNativeMigrationResolution(ctx context.Context,
	resolutionID domain.OperationID, code string) (domain.Operation, error) {
	failed, err := dispatcher.store.FailNativeMigrationResolution(ctx, resolutionID, code)
	if err != nil {
		return domain.Operation{}, fmt.Errorf("record Native migration resolution failure: %w", err)
	}
	return failed, nil
}
