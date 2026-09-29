package dispatch

import (
	"context"
	"encoding/json"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/nodeproto"
	"github.com/Ithildur/virtoka/internal/panel/store"
)

func (dispatcher *Dispatcher) runCrossMigrationResolution(ctx context.Context,
	operation domain.Operation, resolution store.NativeMigrationResolutionPlan) (domain.Operation, error) {
	plan := *resolution.Cross
	if resolution.Intent.Decision == domain.NativeMigrationKeepDestination &&
		plan.Phase == store.CrossMigrationSourceRetained {
		return dispatcher.store.CompleteNativeMigrationResolution(ctx, operation.ID)
	}
	sourceRequest, destinationRequest, err := dispatcher.store.CrossMigrationObserveRequests(ctx,
		resolution.Intent.MigrationOperationID)
	if err != nil {
		return operation, err
	}
	var source nodeproto.CrossMigrationEndpointResult
	if err := dispatcher.node.Call(ctx, plan.SourceHostID, nodeproto.ProtocolBusinessV1,
		nodeproto.MethodCrossMigrationObserve, plan.OperationID, sourceRequest, &source); err != nil {
		return operation, err
	}
	if source.Validate() != nil {
		return dispatcher.failNativeMigrationResolution(ctx, operation.ID,
			"cross_migration_source_observation_invalid")
	}
	var destination nodeproto.CrossMigrationEndpointResult
	if destinationRequest != nil {
		if err := dispatcher.node.Call(ctx, plan.DestinationHostID, nodeproto.ProtocolBusinessV1,
			nodeproto.MethodCrossMigrationObserve, plan.OperationID, *destinationRequest, &destination); err != nil {
			return operation, err
		}
		if destination.Validate() != nil {
			return dispatcher.failNativeMigrationResolution(ctx, operation.ID,
				"cross_migration_destination_observation_invalid")
		}
	} else if plan.DestinationTarget != nil {
		destination = nodeproto.CrossMigrationEndpointResult{ParentOperationID: plan.OperationID,
			Target: *plan.DestinationTarget, Generation: plan.DestinationGeneration,
			Power: domain.PowerStateStopped, Removed: true}
	}
	if resolution.Intent.Decision == domain.NativeMigrationKeepSource {
		return dispatcher.keepCrossMigrationSource(ctx, operation, resolution,
			sourceRequest, source, destination)
	}
	if destinationRequest == nil {
		return dispatcher.failNativeMigrationResolution(ctx, operation.ID,
			"cross_migration_destination_was_never_created")
	}
	return dispatcher.keepCrossMigrationDestination(ctx, operation, resolution, source, destination)
}

func (dispatcher *Dispatcher) keepCrossMigrationSource(ctx context.Context,
	operation domain.Operation, resolution store.NativeMigrationResolutionPlan,
	sourceRequest nodeproto.CrossMigrationObserveRequest, source,
	destination nodeproto.CrossMigrationEndpointResult) (domain.Operation, error) {
	plan := *resolution.Cross
	if plan.DestinationTarget == nil || source.ParentOperationID != plan.OperationID ||
		!source.Target.Equal(plan.CurrentTarget) || source.Generation != plan.CurrentGeneration ||
		source.Removed || (!source.Running && !source.Staged) || source.ConfigurationDigest == "" ||
		destination.Validate() != nil || destination.ParentOperationID != plan.OperationID ||
		!destination.Target.Equal(*plan.DestinationTarget) ||
		destination.Generation != plan.DestinationGeneration || destination.Running {
		return dispatcher.failNativeMigrationResolution(ctx, operation.ID,
			"cross_migration_keep_source_unsafe")
	}
	if destination.Staged {
		cleanup, err := dispatcher.store.CrossMigrationDestinationCleanupRequest(ctx,
			operation.ID, destination)
		if err != nil {
			return dispatcher.failNativeMigrationResolution(ctx, operation.ID,
				"cross_migration_destination_cleanup_unsafe")
		}
		status, err := dispatcher.callNativeMigrationChild(ctx, plan.DestinationHostID,
			nodeproto.MethodCrossMigrationCleanup, cleanup.Operation.OperationID, cleanup)
		if err != nil {
			return operation, err
		}
		if status.State == domain.OperationStateRunning {
			return dispatcher.store.GetOperation(ctx, operation.ID)
		}
		if status.State != domain.OperationStateSucceeded ||
			json.Unmarshal(status.Result, &destination) != nil || destination.Validate() != nil ||
			!destination.Removed || !destination.Target.Equal(*plan.DestinationTarget) ||
			destination.Generation != plan.DestinationGeneration {
			return dispatcher.failNativeMigrationResolution(ctx, operation.ID,
				"cross_migration_destination_cleanup_failed")
		}
	}
	// Native also records explicit rollback when the source is already running.
	if source.Staged || plan.CurrentTarget.Native != nil {
		status, err := dispatcher.rollbackMigrationSource(ctx, resolution)
		if err != nil {
			return operation, err
		}
		if !status.State.Terminal() {
			return dispatcher.store.GetOperation(ctx, operation.ID)
		}
		if status.State != domain.OperationStateSucceeded {
			return dispatcher.failNativeMigrationResolution(ctx, operation.ID,
				"cross_migration_source_restart_failed")
		}
		if err := dispatcher.node.Call(ctx, plan.SourceHostID, nodeproto.ProtocolBusinessV1,
			nodeproto.MethodCrossMigrationObserve, plan.OperationID, sourceRequest, &source); err != nil {
			return operation, err
		}
	}
	if source.Validate() != nil || !source.Running || !source.Target.Equal(plan.CurrentTarget) ||
		source.Generation != plan.CurrentGeneration {
		return dispatcher.failNativeMigrationResolution(ctx, operation.ID,
			"cross_migration_source_restart_unproved")
	}
	if err := dispatcher.startMigrationMeter(ctx, plan.CurrentTarget.ServerID,
		plan.SourceHostID, plan.CurrentGeneration, false); err != nil {
		return operation, err
	}
	return dispatcher.store.ResolveCrossMigrationKeepSource(ctx, operation.ID, source, destination)
}

func (dispatcher *Dispatcher) keepCrossMigrationDestination(ctx context.Context,
	operation domain.Operation, resolution store.NativeMigrationResolutionPlan,
	source, destination nodeproto.CrossMigrationEndpointResult) (domain.Operation, error) {
	plan := *resolution.Cross
	if plan.SourceResult == nil || plan.DestinationTarget == nil ||
		source.ParentOperationID != plan.OperationID || !source.Target.Equal(plan.CurrentTarget) ||
		source.Generation != plan.CurrentGeneration || source.Running ||
		destination.ParentOperationID != plan.OperationID ||
		!destination.Target.Equal(*plan.DestinationTarget) ||
		destination.Generation != plan.DestinationGeneration ||
		(!destination.Running && !destination.Staged) ||
		destination.ConfigurationDigest == "" ||
		plan.DestinationRevision != "" && destination.ConfigurationDigest != plan.DestinationRevision ||
		destination.Target.Native != nil &&
			(destination.NativeProvision == nil || destination.NativeProvision.Validate() != nil) ||
		destination.Target.PVE != nil &&
			(destination.PVEProvision == nil || destination.PVEProvision.Validate() != nil) {
		return dispatcher.failNativeMigrationResolution(ctx, operation.ID,
			"cross_migration_keep_destination_unsafe")
	}
	if plan.Phase == store.CrossMigrationUncertain {
		var err error
		plan, err = dispatcher.store.AcceptResolvedCrossDestination(ctx,
			operation.ID, source, destination)
		if err != nil {
			return operation, err
		}
	}
	switch plan.Phase {
	case store.CrossMigrationDestinationReady:
		inventory, err := readInventory(ctx, dispatcher.store, dispatcher.node, plan.DestinationHostID, nodeproto.InventoryRequest{})
		if err != nil {
			return operation, err
		}
		if _, err := dispatcher.store.CompleteCrossMigrationBinding(ctx,
			plan.OperationID, destination, inventory); err != nil {
			return operation, err
		}
		return dispatcher.store.GetOperation(ctx, operation.ID)
	case store.CrossMigrationBindingSwitched:
		if err := dispatcher.store.AdvanceCrossMigration(ctx, plan.OperationID,
			store.CrossMigrationBindingSwitched, store.CrossMigrationMeterStarting,
			plan.Outcome); err != nil {
			return operation, err
		}
		return dispatcher.store.GetOperation(ctx, operation.ID)
	case store.CrossMigrationMeterStarting:
		if _, err := dispatcher.retainCrossMigration(ctx, operation, plan); err != nil {
			return operation, err
		}
		return dispatcher.store.CompleteNativeMigrationResolution(ctx, operation.ID)
	default:
		return dispatcher.failNativeMigrationResolution(ctx, operation.ID,
			"cross_migration_keep_destination_phase_invalid")
	}
}
