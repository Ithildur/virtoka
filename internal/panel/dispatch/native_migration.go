package dispatch

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/nodeproto"
	"github.com/Ithildur/virtoka/internal/panel/nodeclient"
	"github.com/Ithildur/virtoka/internal/panel/store"
)

func (dispatcher *Dispatcher) runNativeMigration(ctx context.Context,
	operation domain.Operation, plan store.NativeMigrationPlan) (domain.Operation, error) {
	if operation.State == domain.OperationStateUncertain || plan.Phase == store.NativeMigrationUncertain {
		return operation, store.ErrOperationUncertain
	}
	switch plan.Phase {
	case store.NativeMigrationReserved, store.NativeMigrationSourcePreparing:
		request, err := dispatcher.store.NativeMigrationSourceRequest(ctx, operation.ID)
		if err != nil {
			if plan.Phase == store.NativeMigrationReserved {
				return dispatcher.migrationPreflightError(ctx, operation, domain.MigrationCold, err)
			}
			return dispatcher.migrationSourceError(ctx, operation, err)
		}
		if plan.Phase == store.NativeMigrationReserved {
			if err := dispatcher.preflightNativeMigration(ctx, request, plan); err != nil {
				return dispatcher.migrationPreflightError(ctx, operation, domain.MigrationCold, err)
			}
			if err := dispatcher.store.StartNativeMigration(ctx, operation.ID); err != nil {
				return operation, err
			}
		}
		status, err := dispatcher.callNativeMigrationChild(ctx, plan.SourceHostID,
			nodeproto.MethodNativeMigrationSourcePrepare, request.Operation.OperationID, request)
		if err != nil {
			return dispatcher.migrationSourceError(ctx, operation, err)
		}
		if status.State == domain.OperationStateRunning {
			return operation, nil
		}
		if status.State != domain.OperationStateSucceeded {
			return dispatcher.markNativeMigrationUncertain(ctx, operation, nodeproto.NativeMigrationSourceCurrent,
				cmp.Or(status.ErrorCode, "native_migration_source_unresolved"))
		}
		var source nodeproto.NativeMigrationSourceResult
		if json.Unmarshal(status.Result, &source) != nil || source.Validate() != nil {
			return dispatcher.markNativeMigrationUncertain(ctx, operation,
				nodeproto.NativeMigrationSourceCurrent, "native_migration_source_result_invalid")
		}
		if err := dispatcher.store.RecordNativeMigrationSource(ctx, operation.ID, source); err != nil {
			return operation, err
		}
		return dispatcher.store.GetOperation(ctx, operation.ID)

	case store.NativeMigrationSourceStopped:
		if err := (lifecycleFlow{store: dispatcher.store, node: dispatcher.node}).stopMeterSources(
			ctx, plan.CurrentTarget.ServerID, plan.SourceHostID, domain.CounterBoundaryMigration, ""); err != nil {
			return operation, err
		}
		if err := dispatcher.store.AdvanceNativeMigration(ctx, operation.ID,
			store.NativeMigrationSourceStopped, store.NativeMigrationDestinationPreparing,
			nodeproto.NativeMigrationSourceCurrent); err != nil {
			return operation, err
		}
		return dispatcher.store.GetOperation(ctx, operation.ID)

	case store.NativeMigrationDestinationPreparing:
		request, err := dispatcher.store.NativeMigrationDestinationRequest(ctx, operation.ID,
			nodeproto.MethodNativeMigrationDestinationPrepare)
		if err != nil {
			return operation, err
		}
		artifacts, err := dispatcher.migrationSourceArtifacts(ctx, plan.SourceHostID, request.Source.CurrentTarget,
			request.Source.CurrentGeneration, request.Source.ConfigurationDigest, request.Source.ProviderArtifactSetDigest)
		if err != nil {
			return dispatcher.migrationSourceError(ctx, operation, err)
		}
		defer clearNativeProviderArtifacts(artifacts)
		request.ProviderArtifacts = artifacts
		status, err := dispatcher.callNativeMigrationChild(ctx, plan.DestinationHostID,
			nodeproto.MethodNativeMigrationDestinationPrepare, request.Operation.OperationID, request)
		if err != nil {
			if code := migrationRejection(err); code != "" {
				return dispatcher.resolveNativeMigrationDestinationFailure(ctx, operation, plan, status, code)
			}
			return operation, err
		}
		if status.State != domain.OperationStateSucceeded {
			return dispatcher.resolveNativeMigrationDestinationFailure(ctx, operation, plan, status,
				"native_migration_destination_stage_unresolved")
		}
		var endpoint nodeproto.NativeMigrationEndpointResult
		if json.Unmarshal(status.Result, &endpoint) != nil || endpoint.Validate() != nil {
			return dispatcher.resolveNativeMigrationDestinationFailure(ctx, operation, plan, status,
				"native_migration_destination_stage_result_invalid")
		}
		if err := dispatcher.store.RecordNativeMigrationDestination(ctx, operation.ID, endpoint, false); err != nil {
			return operation, err
		}
		return dispatcher.store.GetOperation(ctx, operation.ID)

	case store.NativeMigrationDestinationStaged, store.NativeMigrationTransferring:
		transfer, sourceObject, destinationObject, complete, err :=
			dispatcher.store.CreateNativeMigrationTransfer(ctx, operation.ID)
		if err != nil {
			return operation, err
		}
		if complete {
			if err := dispatcher.store.AdvanceNativeMigration(ctx, operation.ID,
				store.NativeMigrationDestinationStaged, store.NativeMigrationDestinationActivating,
				nodeproto.NativeMigrationDestinationStaged); err != nil {
				return operation, err
			}
			return dispatcher.store.GetOperation(ctx, operation.ID)
		}
		route := migrationRoute{source: plan.SourceHostID, destination: plan.DestinationHostID,
			address: plan.DestinationDataAddress}
		if err := dispatcher.advanceMigrationTransfer(ctx, route, transfer,
			nodeproto.DataTransferObject{Native: &sourceObject}, nodeproto.DataTransferObject{Native: &destinationObject}); err != nil {
			return operation, err
		}
		return dispatcher.store.GetOperation(ctx, operation.ID)

	case store.NativeMigrationDestinationActivating:
		request, err := dispatcher.store.NativeMigrationDestinationRequest(ctx, operation.ID,
			nodeproto.MethodNativeMigrationDestinationActivate)
		if err != nil {
			return operation, err
		}
		status, err := dispatcher.callNativeMigrationChild(ctx, plan.DestinationHostID,
			nodeproto.MethodNativeMigrationDestinationActivate, request.Operation.OperationID, request)
		if err != nil {
			return dispatcher.resolveNativeMigrationAutoStart(ctx, operation, plan,
				"native_migration_destination_start_unresolved")
		}
		if status.State == domain.OperationStateRunning {
			return dispatcher.store.GetOperation(ctx, operation.ID)
		}
		if status.State != domain.OperationStateSucceeded {
			code := status.ErrorCode
			if code == "" {
				code = "native_migration_destination_start_failed"
			}
			return dispatcher.resolveNativeMigrationAutoStart(ctx, operation, plan, code)
		}
		var endpoint nodeproto.NativeMigrationEndpointResult
		if json.Unmarshal(status.Result, &endpoint) != nil || endpoint.Validate() != nil ||
			endpoint.Outcome != nodeproto.NativeMigrationDestinationRunning {
			return dispatcher.resolveNativeMigrationAutoStart(ctx, operation, plan,
				"native_migration_destination_start_result_invalid")
		}
		if err := dispatcher.store.RecordNativeMigrationDestination(ctx, operation.ID, endpoint, true); err != nil {
			return operation, err
		}
		return dispatcher.store.GetOperation(ctx, operation.ID)

	case store.NativeMigrationDestinationReady:
		observe := nodeproto.NativeMigrationObserveRequest{ParentOperationID: operation.ID,
			Role: nodeproto.DataTransferDestination, Target: plan.DestinationTarget,
			Generation: plan.DestinationGeneration, ExpectedRevision: plan.DestinationRevision,
			Volumes: plan.SourceResult.Volumes}
		var endpoint nodeproto.NativeMigrationEndpointResult
		if err := dispatcher.node.Call(ctx, plan.DestinationHostID, nodeproto.ProtocolBusinessV1,
			nodeproto.MethodNativeMigrationObserve, operation.ID, observe, &endpoint); err != nil {
			return operation, err
		}
		if !validNativeMigrationDestinationObservation(endpoint, plan) {
			return dispatcher.markNativeMigrationUncertain(ctx, operation,
				nodeproto.NativeMigrationUncertain, "native_migration_destination_observation_changed")
		}
		inventory, err := readInventory(ctx, dispatcher.store, dispatcher.node, plan.DestinationHostID, nodeproto.InventoryRequest{})
		if err != nil {
			return operation, err
		}
		artifacts, err := dispatcher.nativeMigrationDestinationArtifacts(ctx, plan, endpoint)
		if err != nil {
			return operation, err
		}
		defer clearNativeProviderArtifacts(artifacts)
		if _, err := dispatcher.store.CompleteNativeMigrationBinding(ctx, operation.ID,
			endpoint, inventory, artifacts); err != nil {
			return operation, err
		}
		return dispatcher.store.GetOperation(ctx, operation.ID)

	case store.NativeMigrationBindingSwitched:
		return dispatcher.retainNativeMigration(ctx, operation, plan)

	default:
		return operation, fmt.Errorf("stored Native migration phase is invalid")
	}
}

func (dispatcher *Dispatcher) retainNativeMigration(ctx context.Context,
	operation domain.Operation, plan store.NativeMigrationPlan) (domain.Operation, error) {
	if plan.Outcome == nodeproto.NativeMigrationDestinationRunning {
		if err := dispatcher.startMigrationMeter(ctx, plan.CurrentTarget.ServerID,
			plan.DestinationHostID, plan.DestinationGeneration, false); err != nil {
			return operation, err
		}
	}
	if err := dispatcher.releaseNativeMigrationArtifacts(ctx, plan); err != nil {
		return operation, fmt.Errorf("release Native migration Provider artifacts: %w", err)
	}
	return dispatcher.store.RetainNativeMigrationSource(ctx, plan.OperationID)
}

func migrationRejection(err error) string {
	if remote, ok := errors.AsType[*nodeclient.RemoteError](err); ok && !remote.Retryable {
		return remote.Code
	}
	if errors.Is(err, store.ErrConflict) {
		return "config_changed"
	}
	if errors.Is(err, store.ErrInvalid) {
		return "migration_preflight_invalid"
	}
	return ""
}

func (dispatcher *Dispatcher) migrationPreflightError(ctx context.Context, operation domain.Operation,
	mode domain.MigrationMode, err error) (domain.Operation, error) {
	if code := migrationRejection(err); code != "" {
		return dispatcher.store.RejectQueuedNativeMigration(ctx, operation.ID, mode, code)
	}
	return operation, err
}

// After dispatch the source may already be stopped. Keep its lock until observed.
func (dispatcher *Dispatcher) migrationSourceError(ctx context.Context, operation domain.Operation, err error) (domain.Operation, error) {
	if code := migrationRejection(err); code != "" {
		return dispatcher.markNativeMigrationUncertain(ctx, operation, nodeproto.NativeMigrationSourceCurrent, code)
	}
	return operation, err
}

func (dispatcher *Dispatcher) migrationSourceArtifacts(ctx context.Context, hostID domain.HostID,
	target nodeproto.ServerTarget, generation uint64, revision, digest string) (*nodeproto.NativeProviderArtifactSet, error) {
	var artifacts nodeproto.NativeProviderArtifactSet
	if err := dispatcher.node.Call(ctx, hostID, nodeproto.ProtocolBusinessV1,
		nodeproto.MethodNativeProviderArtifactGet, "", nodeproto.NativeProviderArtifactRequest{
			Target: target, BindingGeneration: generation, ExpectedConfigurationDigest: revision,
		}, &artifacts); err != nil {
		return nil, err
	}
	if artifacts.Validate() != nil || artifacts.Digest != digest {
		clearNativeProviderArtifacts(&artifacts)
		return nil, fmt.Errorf("%w: Native migration source artifact changed", store.ErrConflict)
	}
	return &artifacts, nil
}

func (dispatcher *Dispatcher) preflightNativeMigration(ctx context.Context,
	source nodeproto.NativeMigrationSourceRequest, plan store.NativeMigrationPlan) error {
	if err := requireNodeWriteHealth(ctx, dispatcher.node, plan.SourceHostID); err != nil {
		return err
	}
	if err := requireNodeWriteHealth(ctx, dispatcher.node, plan.DestinationHostID); err != nil {
		return err
	}
	artifacts, err := dispatcher.migrationSourceArtifacts(ctx, plan.SourceHostID, source.CurrentTarget,
		source.CurrentGeneration, source.ExpectedRevision, source.ExpectedArtifactSetDigest)
	if err != nil {
		return err
	}
	defer clearNativeProviderArtifacts(artifacts)
	request := nodeproto.NativeMigrationPreflightRequest{
		Source: source, NICs: plan.NICs, ProviderArtifacts: *artifacts,
	}
	digest, err := nodeproto.NativeMigrationPreflightDigest(request)
	if err != nil {
		return fmt.Errorf("%w: %v", store.ErrInvalid, err)
	}
	var result nodeproto.NativeMigrationPreflightResult
	if err := dispatcher.node.Call(ctx, plan.DestinationHostID, nodeproto.ProtocolBusinessV1,
		nodeproto.MethodNativeMigrationPreflight, plan.OperationID, request, &result); err != nil {
		return err
	}
	target := result.DestinationTarget
	if result.Validate() != nil || result.ParentOperationID != plan.OperationID ||
		result.DestinationGeneration != plan.DestinationGeneration || result.RequestDigest != digest ||
		result.ProviderArtifactSetDigest != artifacts.Digest ||
		target.ServerID != plan.DestinationTarget.ServerID ||
		target.IncarnationID != plan.DestinationTarget.IncarnationID || target.Native == nil ||
		plan.DestinationTarget.Native == nil ||
		target.Native.DomainUUID != plan.DestinationTarget.Native.DomainUUID {
		return fmt.Errorf("%w: invalid Native migration preflight proof", store.ErrInvalid)
	}
	return nil
}

func (dispatcher *Dispatcher) nativeMigrationDestinationArtifacts(ctx context.Context,
	plan store.NativeMigrationPlan,
	endpoint nodeproto.NativeMigrationEndpointResult) (*nodeproto.NativeProviderArtifactSet, error) {
	if plan.SourceResult == nil {
		return nil, fmt.Errorf("Native migration source result is unavailable")
	}
	artifacts := &nodeproto.NativeProviderArtifactSet{}
	if err := dispatcher.node.Call(ctx, plan.DestinationHostID, nodeproto.ProtocolBusinessV1,
		nodeproto.MethodNativeProviderArtifactGet, "", nodeproto.NativeProviderArtifactRequest{
			Target: endpoint.Target, BindingGeneration: endpoint.Generation,
			ExpectedConfigurationDigest: endpoint.ConfigurationDigest,
		}, artifacts); err != nil {
		return nil, err
	}
	if artifacts.Validate() != nil {
		clearNativeProviderArtifacts(artifacts)
		return nil, fmt.Errorf("Native migration destination Provider artifact is invalid")
	}
	return artifacts, nil
}

func (dispatcher *Dispatcher) releaseNativeMigrationArtifacts(ctx context.Context,
	plan store.NativeMigrationPlan) error {
	if plan.SourceResult == nil {
		return fmt.Errorf("Native migration Provider artifact identity is unavailable")
	}
	var response struct{}
	return dispatcher.node.Call(ctx, plan.DestinationHostID, nodeproto.ProtocolBusinessV1,
		nodeproto.MethodNativeProviderArtifactRelease, "",
		nodeproto.NativeProviderArtifactReleaseRequest{OperationID: plan.OperationID,
			ArtifactSetDigest: plan.SourceResult.ProviderArtifactSetDigest}, &response)
}

func (dispatcher *Dispatcher) callNativeMigrationChild(ctx context.Context, hostID domain.HostID,
	method nodeproto.Method, operationID domain.OperationID, request any) (nodeproto.OperationStatus, error) {
	var status nodeproto.OperationStatus
	err := dispatcher.node.Call(ctx, hostID, nodeproto.ProtocolBusinessV1, method, operationID, request, &status)
	if err != nil {
		return nodeproto.OperationStatus{}, err
	}
	if status.OperationID != operationID || status.UpdatedAt.IsZero() ||
		(status.State != domain.OperationStateRunning && status.State != domain.OperationStateUncertain &&
			!status.State.Terminal()) {
		return nodeproto.OperationStatus{}, fmt.Errorf("Node returned an invalid Native migration child Operation")
	}
	return status, nil
}

func (dispatcher *Dispatcher) resolveNativeMigrationDestinationFailure(ctx context.Context,
	operation domain.Operation, plan store.NativeMigrationPlan, status nodeproto.OperationStatus,
	code string) (domain.Operation, error) {
	if status.State == domain.OperationStateRunning {
		return operation, nil
	}
	observe := nodeproto.NativeMigrationObserveRequest{ParentOperationID: operation.ID,
		Role: nodeproto.DataTransferDestination, Target: plan.DestinationTarget,
		Generation: plan.DestinationGeneration, Volumes: plan.SourceResult.Volumes}
	var endpoint nodeproto.NativeMigrationEndpointResult
	if err := dispatcher.node.Call(ctx, plan.DestinationHostID, nodeproto.ProtocolBusinessV1,
		nodeproto.MethodNativeMigrationObserve, operation.ID, observe, &endpoint); err != nil ||
		endpoint.Validate() != nil {
		return dispatcher.markNativeMigrationUncertain(ctx, operation,
			nodeproto.NativeMigrationUncertain, code)
	}
	if endpoint.Outcome == nodeproto.NativeMigrationDestinationRunning {
		if err := dispatcher.store.RecordNativeMigrationDestination(ctx, operation.ID, endpoint, true); err == nil {
			return dispatcher.store.GetOperation(ctx, operation.ID)
		}
	}
	return dispatcher.markNativeMigrationUncertain(ctx, operation, endpoint.Outcome, code)
}

func (dispatcher *Dispatcher) resolveNativeMigrationAutoStart(ctx context.Context,
	operation domain.Operation, plan store.NativeMigrationPlan, code string) (domain.Operation, error) {
	if plan.SourceResult == nil {
		return dispatcher.markNativeMigrationUncertain(ctx, operation,
			nodeproto.NativeMigrationUncertain, code)
	}
	observe := nodeproto.NativeMigrationObserveRequest{ParentOperationID: operation.ID,
		Role: nodeproto.DataTransferDestination, Target: plan.DestinationTarget,
		Generation: plan.DestinationGeneration, ExpectedRevision: plan.DestinationRevision,
		Volumes: plan.SourceResult.Volumes}
	var endpoint nodeproto.NativeMigrationEndpointResult
	if err := dispatcher.node.Call(ctx, plan.DestinationHostID, nodeproto.ProtocolBusinessV1,
		nodeproto.MethodNativeMigrationObserve, operation.ID, observe, &endpoint); err != nil ||
		!validNativeMigrationDestinationObservation(endpoint, plan) {
		return dispatcher.markNativeMigrationUncertain(ctx, operation,
			nodeproto.NativeMigrationUncertain, code)
	}
	if err := dispatcher.store.RecordNativeMigrationDestination(ctx,
		operation.ID, endpoint, true); err != nil {
		return operation, err
	}
	return dispatcher.store.GetOperation(ctx, operation.ID)
}

func validNativeMigrationDestinationObservation(endpoint nodeproto.NativeMigrationEndpointResult,
	plan store.NativeMigrationPlan) bool {
	if endpoint.Validate() != nil || endpoint.ParentOperationID != plan.OperationID ||
		endpoint.Generation != plan.DestinationGeneration ||
		endpoint.ConfigurationDigest == "" ||
		plan.DestinationRevision != "" && endpoint.ConfigurationDigest != plan.DestinationRevision ||
		!sameDispatchNativeTarget(endpoint.Target, plan.DestinationTarget) {
		return false
	}
	return endpoint.Outcome == nodeproto.NativeMigrationDestinationRunning &&
		endpoint.Power == domain.PowerStateRunning ||
		endpoint.Outcome == nodeproto.NativeMigrationDestinationStaged &&
			endpoint.Power == domain.PowerStateStopped
}

func sameDispatchNativeTarget(left, right nodeproto.ServerTarget) bool {
	return left.ServerID == right.ServerID && left.IncarnationID == right.IncarnationID &&
		left.Native != nil && right.Native != nil && left.PVE == nil && right.PVE == nil &&
		left.Native.DomainUUID == right.Native.DomainUUID
}

func (dispatcher *Dispatcher) markNativeMigrationUncertain(ctx context.Context,
	operation domain.Operation, outcome nodeproto.NativeMigrationOutcome,
	code string) (domain.Operation, error) {
	marked, err := dispatcher.store.MarkNativeMigrationUncertain(ctx, operation.ID, outcome, code)
	if err != nil {
		return operation, err
	}
	return marked, store.ErrOperationUncertain
}
