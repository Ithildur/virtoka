package dispatch

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/nodeproto"
	"github.com/Ithildur/virtoka/internal/panel/store"
)

func (dispatcher *Dispatcher) runCrossMigration(ctx context.Context,
	operation domain.Operation) (domain.Operation, error) {
	plan, err := dispatcher.store.CrossMigrationPlan(ctx, operation.ID)
	if err != nil {
		return operation, err
	}
	if operation.State == domain.OperationStateUncertain || plan.Phase == store.CrossMigrationUncertain {
		return operation, store.ErrOperationUncertain
	}
	switch plan.Phase {
	case store.CrossMigrationReserved:
		if err := requireNodeWriteHealth(ctx, dispatcher.node, plan.SourceHostID); err != nil {
			return operation, err
		}
		if err := requireNodeWriteHealth(ctx, dispatcher.node, plan.DestinationHostID); err != nil {
			return operation, err
		}
		if plan.PVEDestination != nil && plan.DestinationTarget == nil {
			var ready bool
			operation, ready, err = ensurePVEVMIDReservation(ctx, dispatcher.store,
				dispatcher.node, operation, plan.DestinationHostID, nodeproto.PVEVMIDPurposeServer)
			if err != nil || !ready {
				return operation, err
			}
			vmid, exists, err := dispatcher.store.ReservedPVEVMID(ctx, operation.ID)
			if err != nil || !exists {
				return operation, fmt.Errorf("cross-Provider PVE VMID reservation is unavailable")
			}
			if err := dispatcher.store.SetCrossMigrationPVETarget(ctx, operation.ID, vmid); err != nil {
				return operation, err
			}
		}
		if err := dispatcher.store.StartCrossMigration(ctx, operation.ID); err != nil {
			return operation, err
		}
		fallthrough
	case store.CrossMigrationSourcePreparing:
		request, err := dispatcher.store.CrossMigrationSourceRequest(ctx, operation.ID)
		if err != nil {
			return operation, err
		}
		status, err := dispatcher.callNativeMigrationChild(ctx, plan.SourceHostID,
			nodeproto.MethodCrossMigrationSourcePrepare, request.Operation.OperationID, request)
		if err != nil {
			return operation, err
		}
		if status.State == domain.OperationStateRunning {
			return dispatcher.store.GetOperation(ctx, operation.ID)
		}
		if status.State != domain.OperationStateSucceeded {
			return dispatcher.markCrossMigrationUncertain(ctx, operation,
				nodeproto.NativeMigrationSourceCurrent, crossMigrationCode(status,
					"cross_migration_source_unresolved"))
		}
		var source nodeproto.CrossMigrationSourceResult
		if json.Unmarshal(status.Result, &source) != nil || source.Validate() != nil {
			return dispatcher.markCrossMigrationUncertain(ctx, operation,
				nodeproto.NativeMigrationSourceCurrent, "cross_migration_source_result_invalid")
		}
		if err := dispatcher.store.RecordCrossMigrationSource(ctx, operation.ID, source); err != nil {
			return operation, err
		}
		return dispatcher.store.GetOperation(ctx, operation.ID)

	case store.CrossMigrationSourceStopped:
		if err := (lifecycleFlow{store: dispatcher.store, node: dispatcher.node}).stopMeterSources(
			ctx, plan.CurrentTarget.ServerID, plan.SourceHostID, domain.CounterBoundaryMigration, ""); err != nil {
			return operation, err
		}
		if err := dispatcher.store.AdvanceCrossMigration(ctx, operation.ID,
			store.CrossMigrationSourceStopped, store.CrossMigrationDestinationPreparing,
			nodeproto.NativeMigrationSourceCurrent); err != nil {
			return operation, err
		}
		return dispatcher.store.GetOperation(ctx, operation.ID)

	case store.CrossMigrationDestinationPreparing:
		request, err := dispatcher.store.CrossMigrationDestinationRequest(ctx, operation.ID,
			nodeproto.MethodCrossMigrationDestinationPrepare)
		if err != nil {
			return operation, err
		}
		status, err := dispatcher.callNativeMigrationChild(ctx, plan.DestinationHostID,
			nodeproto.MethodCrossMigrationDestinationPrepare, request.Operation.OperationID, request)
		if err != nil {
			return operation, err
		}
		if status.State == domain.OperationStateRunning {
			return dispatcher.store.GetOperation(ctx, operation.ID)
		}
		if status.State != domain.OperationStateSucceeded {
			return dispatcher.markCrossMigrationUncertain(ctx, operation,
				nodeproto.NativeMigrationSourceCurrent, crossMigrationCode(status,
					"cross_migration_destination_stage_unresolved"))
		}
		var endpoint nodeproto.CrossMigrationEndpointResult
		if json.Unmarshal(status.Result, &endpoint) != nil || endpoint.Validate() != nil || !endpoint.Staged {
			return dispatcher.markCrossMigrationUncertain(ctx, operation,
				nodeproto.NativeMigrationUncertain, "cross_migration_destination_stage_result_invalid")
		}
		if err := dispatcher.store.RecordCrossMigrationDestination(ctx,
			operation.ID, endpoint, false); err != nil {
			return operation, err
		}
		return dispatcher.store.GetOperation(ctx, operation.ID)

	case store.CrossMigrationDestinationStaged, store.CrossMigrationTransferring:
		transfer, source, destination, complete, err :=
			dispatcher.store.CreateCrossMigrationTransfer(ctx, operation.ID)
		if err != nil {
			return operation, err
		}
		if complete {
			if err := dispatcher.store.AdvanceCrossMigration(ctx, operation.ID,
				store.CrossMigrationDestinationStaged, store.CrossMigrationDestinationActivating,
				nodeproto.NativeMigrationDestinationStaged); err != nil {
				return operation, err
			}
			return dispatcher.store.GetOperation(ctx, operation.ID)
		}
		route := migrationRoute{source: plan.SourceHostID, destination: plan.DestinationHostID,
			address: plan.DestinationDataAddress, crossProvider: true}
		if err := dispatcher.advanceMigrationTransfer(ctx, route, transfer, source, destination); err != nil {
			return operation, err
		}
		return dispatcher.store.GetOperation(ctx, operation.ID)

	case store.CrossMigrationDestinationActivating:
		request, err := dispatcher.store.CrossMigrationDestinationRequest(ctx, operation.ID,
			nodeproto.MethodCrossMigrationDestinationActivate)
		if err != nil {
			return operation, err
		}
		status, err := dispatcher.callNativeMigrationChild(ctx, plan.DestinationHostID,
			nodeproto.MethodCrossMigrationDestinationActivate, request.Operation.OperationID, request)
		if err != nil {
			return dispatcher.resolveCrossMigrationAutoStart(ctx, operation, plan,
				"cross_migration_destination_start_unresolved")
		}
		if status.State == domain.OperationStateRunning {
			return dispatcher.store.GetOperation(ctx, operation.ID)
		}
		if status.State != domain.OperationStateSucceeded {
			return dispatcher.resolveCrossMigrationAutoStart(ctx, operation, plan,
				crossMigrationCode(status, "cross_migration_destination_start_failed"))
		}
		var endpoint nodeproto.CrossMigrationEndpointResult
		if json.Unmarshal(status.Result, &endpoint) != nil || endpoint.Validate() != nil || !endpoint.Running {
			return dispatcher.resolveCrossMigrationAutoStart(ctx, operation, plan,
				"cross_migration_destination_start_result_invalid")
		}
		if err := dispatcher.store.RecordCrossMigrationDestination(ctx,
			operation.ID, endpoint, true); err != nil {
			return operation, err
		}
		if plan.PVEDestination != nil {
			if err := dispatcher.store.ReleasePVEAllocator(ctx, operation.ID); err != nil {
				return operation, err
			}
		}
		return dispatcher.store.GetOperation(ctx, operation.ID)

	case store.CrossMigrationDestinationReady:
		if plan.DestinationTarget == nil || plan.SourceResult == nil || plan.DestinationResult == nil {
			return operation, fmt.Errorf("stored cross-Provider destination result is incomplete")
		}
		_, observe, err := dispatcher.store.CrossMigrationObserveRequests(ctx, operation.ID)
		if err != nil {
			return operation, fmt.Errorf("stored cross-Provider destination observation is unavailable: %w", err)
		}
		if observe == nil {
			return operation, fmt.Errorf("stored cross-Provider destination observation is unavailable")
		}
		var observed nodeproto.CrossMigrationEndpointResult
		if err := dispatcher.node.Call(ctx, plan.DestinationHostID, nodeproto.ProtocolBusinessV1,
			nodeproto.MethodCrossMigrationObserve, operation.ID, *observe, &observed); err != nil {
			return operation, err
		}
		if !validCrossMigrationDestinationObservation(observed, *plan.DestinationTarget,
			plan.DestinationRevision) {
			return dispatcher.markCrossMigrationUncertain(ctx, operation,
				nodeproto.NativeMigrationUncertain, "cross_migration_destination_observation_changed")
		}
		inventory, err := readInventory(ctx, dispatcher.store, dispatcher.node, plan.DestinationHostID, nodeproto.InventoryRequest{})
		if err != nil {
			return operation, err
		}
		if _, err := dispatcher.store.CompleteCrossMigrationBinding(ctx, operation.ID,
			observed, inventory); err != nil {
			return operation, err
		}
		return dispatcher.store.GetOperation(ctx, operation.ID)

	case store.CrossMigrationBindingSwitched:
		if err := dispatcher.store.AdvanceCrossMigration(ctx, operation.ID,
			store.CrossMigrationBindingSwitched, store.CrossMigrationMeterStarting,
			plan.Outcome); err != nil {
			return operation, err
		}
		return dispatcher.store.GetOperation(ctx, operation.ID)

	case store.CrossMigrationMeterStarting:
		return dispatcher.retainCrossMigration(ctx, operation, plan)

	default:
		return operation, fmt.Errorf("stored cross-Provider migration phase is invalid")
	}
}

func (dispatcher *Dispatcher) retainCrossMigration(ctx context.Context,
	operation domain.Operation, plan store.CrossMigrationPlan) (domain.Operation, error) {
	if plan.Outcome == nodeproto.NativeMigrationDestinationRunning {
		if err := dispatcher.startMigrationMeter(ctx, plan.CurrentTarget.ServerID,
			plan.DestinationHostID, plan.DestinationGeneration, false); err != nil {
			return operation, err
		}
	}
	return dispatcher.store.RetainCrossMigrationSource(ctx, plan.OperationID)
}

func validCrossMigrationDestinationObservation(observed nodeproto.CrossMigrationEndpointResult,
	target nodeproto.ServerTarget, revision string) bool {
	if observed.Validate() != nil || (!observed.Running && !observed.Staged) ||
		!sameDispatchCrossTarget(observed.Target, target) ||
		observed.ConfigurationDigest == "" ||
		revision != "" && observed.ConfigurationDigest != revision {
		return false
	}
	if target.Native != nil {
		return observed.NativeProvision != nil && observed.NativeProvision.Validate() == nil
	}
	return target.PVE != nil && observed.PVEProvision != nil && observed.PVEProvision.Validate() == nil
}

func (dispatcher *Dispatcher) resolveCrossMigrationAutoStart(ctx context.Context,
	operation domain.Operation, plan store.CrossMigrationPlan, code string) (domain.Operation, error) {
	if plan.DestinationTarget == nil || plan.SourceResult == nil {
		return dispatcher.markCrossMigrationUncertain(ctx, operation,
			nodeproto.NativeMigrationUncertain, code)
	}
	_, observe, err := dispatcher.store.CrossMigrationObserveRequests(ctx, operation.ID)
	if err != nil || observe == nil {
		return dispatcher.markCrossMigrationUncertain(ctx, operation,
			nodeproto.NativeMigrationUncertain, code)
	}
	var endpoint nodeproto.CrossMigrationEndpointResult
	if err := dispatcher.node.Call(ctx, plan.DestinationHostID, nodeproto.ProtocolBusinessV1,
		nodeproto.MethodCrossMigrationObserve, operation.ID, *observe, &endpoint); err != nil ||
		!validCrossMigrationDestinationObservation(endpoint, *plan.DestinationTarget,
			plan.DestinationRevision) {
		return dispatcher.markCrossMigrationUncertain(ctx, operation,
			nodeproto.NativeMigrationUncertain, code)
	}
	if err := dispatcher.store.RecordCrossMigrationDestination(ctx,
		operation.ID, endpoint, true); err != nil {
		return operation, err
	}
	if plan.PVEDestination != nil {
		if err := dispatcher.store.ReleasePVEAllocator(ctx, operation.ID); err != nil {
			return operation, err
		}
	}
	return dispatcher.store.GetOperation(ctx, operation.ID)
}

func crossMigrationCode(status nodeproto.OperationStatus, fallback string) string {
	if status.ErrorCode != "" {
		return status.ErrorCode
	}
	return fallback
}

func (dispatcher *Dispatcher) markCrossMigrationUncertain(ctx context.Context,
	operation domain.Operation, outcome nodeproto.NativeMigrationOutcome,
	code string) (domain.Operation, error) {
	marked, err := dispatcher.store.MarkCrossMigrationUncertain(ctx, operation.ID, outcome, code)
	if err != nil {
		return operation, err
	}
	return marked, store.ErrOperationUncertain
}

func sameDispatchCrossTarget(left, right nodeproto.ServerTarget) bool {
	return left.ServerID == right.ServerID && left.IncarnationID == right.IncarnationID &&
		(left.PVE == nil) == (right.PVE == nil) && (left.Native == nil) == (right.Native == nil) &&
		(left.PVE == nil || *left.PVE == *right.PVE) &&
		(left.Native == nil || *left.Native == *right.Native)
}
