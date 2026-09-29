package dispatch

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/nodeproto"
	"github.com/Ithildur/virtoka/internal/panel/store"
)

type liveMigrationResults struct {
	begin   nodeproto.LiveMigrationSourceBeginResult
	prepare nodeproto.LiveMigrationDestinationPrepareResult
	perform nodeproto.LiveMigrationSourcePerformResult
	finish  nodeproto.LiveMigrationDestinationFinishResult
	confirm nodeproto.LiveMigrationSourceConfirmResult
}

func (results *liveMigrationResults) clear() {
	clear(results.begin.Cookie)
	clear(results.begin.MigrationDefinition)
	clear(results.prepare.Cookie)
	clear(results.perform.Cookie)
	clear(results.finish.Cookie)
}

const (
	liveMigrationThroughBegin = iota + 1
	liveMigrationThroughPrepare
	liveMigrationThroughPerform
	liveMigrationThroughFinish
	liveMigrationThroughConfirm
)

func (dispatcher *Dispatcher) runLiveMigration(ctx context.Context,
	operation domain.Operation, record store.LiveMigrationRecord) (domain.Operation, error) {
	if operation.State == domain.OperationStateUncertain ||
		record.Session.State == domain.LiveMigrationUncertain {
		return operation, store.ErrOperationUncertain
	}
	if !record.Session.ExpiresAt.After(time.Now().UTC()) &&
		record.Session.State != domain.LiveMigrationSourceRetained &&
		record.Session.State != domain.LiveMigrationSucceeded {
		if record.Session.State == domain.LiveMigrationReserved {
			return dispatcher.store.RejectQueuedNativeMigration(ctx, operation.ID, domain.MigrationHybrid, "migration_expired")
		}
		return dispatcher.markLiveMigrationUncertain(ctx, operation,
			domain.LiveMigrationOutcomeUncertain, "migration_expired")
	}

	switch record.Session.State {
	case domain.LiveMigrationReserved:
		digest, err := dispatcher.prepareLiveMigration(ctx, record.Plan)
		if err != nil {
			return dispatcher.migrationPreflightError(ctx, operation, domain.MigrationHybrid, err)
		}
		err = dispatcher.store.StartLiveMigration(ctx, operation.ID, digest)
		return dispatcher.liveMigrationOperation(ctx, operation.ID, err)

	case domain.LiveMigrationSourceBeginning:
		results, err := dispatcher.replayLiveMigration(ctx, record, liveMigrationThroughBegin)
		defer results.clear()
		if err != nil {
			return dispatcher.liveMigrationPhaseError(ctx, operation,
				domain.LiveMigrationOutcomeSourceCurrent, err)
		}
		_, err = dispatcher.store.AdvanceLiveMigration(ctx, operation.ID,
			domain.LiveMigrationSourceBeginning, domain.LiveMigrationSourceReady,
			domain.LiveMigrationOutcomeSourceCurrent, "")
		return dispatcher.liveMigrationOperation(ctx, operation.ID, err)

	case domain.LiveMigrationSourceReady:
		_, err := dispatcher.store.AdvanceLiveMigration(ctx, operation.ID,
			domain.LiveMigrationSourceReady, domain.LiveMigrationDestinationPreparing,
			domain.LiveMigrationOutcomeSourceCurrent, "")
		return dispatcher.liveMigrationOperation(ctx, operation.ID, err)

	case domain.LiveMigrationDestinationPreparing:
		results, err := dispatcher.replayLiveMigration(ctx, record, liveMigrationThroughPrepare)
		defer results.clear()
		if err != nil {
			return dispatcher.liveMigrationPhaseError(ctx, operation,
				domain.LiveMigrationOutcomeSourceCurrent, err)
		}
		_, err = dispatcher.store.AdvanceLiveMigration(ctx, operation.ID,
			domain.LiveMigrationDestinationPreparing, domain.LiveMigrationDestinationReady,
			domain.LiveMigrationOutcomeSourceCurrent, "")
		return dispatcher.liveMigrationOperation(ctx, operation.ID, err)

	case domain.LiveMigrationDestinationReady:
		_, err := dispatcher.store.AdvanceLiveMigration(ctx, operation.ID,
			domain.LiveMigrationDestinationReady, domain.LiveMigrationSourceMigrating,
			domain.LiveMigrationOutcomeSourceCurrent, "")
		return dispatcher.liveMigrationOperation(ctx, operation.ID, err)

	case domain.LiveMigrationSourceMigrating:
		results, err := dispatcher.replayLiveMigration(ctx, record, liveMigrationThroughPerform)
		defer results.clear()
		if err != nil {
			return dispatcher.liveMigrationPhaseError(ctx, operation,
				domain.LiveMigrationOutcomeUncertain, err)
		}
		_, err = dispatcher.store.AdvanceLiveMigration(ctx, operation.ID,
			domain.LiveMigrationSourceMigrating, domain.LiveMigrationDestinationFinishing,
			domain.LiveMigrationOutcomeUncertain, "")
		return dispatcher.liveMigrationOperation(ctx, operation.ID, err)

	case domain.LiveMigrationDestinationFinishing:
		results, err := dispatcher.replayLiveMigration(ctx, record, liveMigrationThroughFinish)
		defer results.clear()
		if err != nil {
			return dispatcher.liveMigrationPhaseError(ctx, operation,
				domain.LiveMigrationOutcomeUncertain, err)
		}
		_, err = dispatcher.store.AdvanceLiveMigration(ctx, operation.ID,
			domain.LiveMigrationDestinationFinishing, domain.LiveMigrationDestinationPaused,
			domain.LiveMigrationOutcomeDestinationPaused, "")
		return dispatcher.liveMigrationOperation(ctx, operation.ID, err)

	case domain.LiveMigrationDestinationPaused:
		_, err := dispatcher.store.AdvanceLiveMigration(ctx, operation.ID,
			domain.LiveMigrationDestinationPaused, domain.LiveMigrationSourceMeterClosing,
			domain.LiveMigrationOutcomeDestinationPaused, "")
		return dispatcher.liveMigrationOperation(ctx, operation.ID, err)

	case domain.LiveMigrationSourceMeterClosing:
		meter := lifecycleFlow{store: dispatcher.store, node: dispatcher.node}
		if err := meter.stopMeterSources(ctx, record.Session.ServerID,
			record.Session.SourceHostID, domain.CounterBoundaryMigration, ""); err != nil {
			return operation, err
		}
		_, err := dispatcher.store.AdvanceLiveMigration(ctx, operation.ID,
			domain.LiveMigrationSourceMeterClosing, domain.LiveMigrationSourceConfirming,
			domain.LiveMigrationOutcomeDestinationPaused, "")
		return dispatcher.liveMigrationOperation(ctx, operation.ID, err)

	case domain.LiveMigrationSourceConfirming:
		results, err := dispatcher.replayLiveMigration(ctx, record, liveMigrationThroughConfirm)
		defer results.clear()
		if err != nil {
			return dispatcher.liveMigrationPhaseError(ctx, operation,
				domain.LiveMigrationOutcomeDestinationPaused, err)
		}
		_, err = dispatcher.store.AdvanceLiveMigration(ctx, operation.ID,
			domain.LiveMigrationSourceConfirming, domain.LiveMigrationSourceConfirmed,
			domain.LiveMigrationOutcomeDestinationPaused, "")
		return dispatcher.liveMigrationOperation(ctx, operation.ID, err)

	case domain.LiveMigrationSourceConfirmed:
		_, err := dispatcher.store.AdvanceLiveMigration(ctx, operation.ID,
			domain.LiveMigrationSourceConfirmed, domain.LiveMigrationPolicyApplying,
			domain.LiveMigrationOutcomeDestinationPaused, "")
		return dispatcher.liveMigrationOperation(ctx, operation.ID, err)

	case domain.LiveMigrationPolicyApplying:
		complete, err := dispatcher.applyLiveMigrationPolicy(ctx, operation, record)
		if err != nil || !complete {
			return operation, err
		}
		_, err = dispatcher.store.AdvanceLiveMigration(ctx, operation.ID,
			domain.LiveMigrationPolicyApplying, domain.LiveMigrationBindingSwitching,
			domain.LiveMigrationOutcomeDestinationPaused, "")
		return dispatcher.liveMigrationOperation(ctx, operation.ID, err)

	case domain.LiveMigrationBindingSwitching:
		results, err := dispatcher.replayLiveMigration(ctx, record, liveMigrationThroughConfirm)
		defer results.clear()
		if err != nil {
			return dispatcher.liveMigrationPhaseError(ctx, operation,
				domain.LiveMigrationOutcomeDestinationPaused, err)
		}
		inventory, err := readInventory(ctx, dispatcher.store, dispatcher.node, record.Session.DestinationHostID, nodeproto.InventoryRequest{})
		if err != nil {
			return operation, err
		}
		artifacts := &nodeproto.NativeProviderArtifactSet{}
		err = dispatcher.node.Call(ctx, record.Session.DestinationHostID,
			nodeproto.ProtocolBusinessV1, nodeproto.MethodNativeProviderArtifactGet, "",
			nodeproto.NativeProviderArtifactRequest{Target: record.Plan.Target,
				BindingGeneration:           record.Session.DestinationGeneration,
				ExpectedConfigurationDigest: results.finish.ConfigurationDigest}, artifacts)
		if err != nil {
			return operation, err
		}
		defer clearNativeProviderArtifacts(artifacts)
		quota, err := dispatcher.liveMigrationQuota(ctx, record.Session)
		if err != nil {
			return operation, err
		}
		if _, err := dispatcher.store.CompleteLiveMigrationBinding(ctx, operation.ID,
			results.finish, inventory, artifacts, quota); err != nil {
			return operation, err
		}
		return dispatcher.store.GetOperation(ctx, operation.ID)

	case domain.LiveMigrationMeterStarting:
		if err := dispatcher.startLiveMigrationMeter(ctx, record.Session, true); err != nil {
			return operation, err
		}
		_, err := dispatcher.store.AdvanceLiveMigration(ctx, operation.ID,
			domain.LiveMigrationMeterStarting, domain.LiveMigrationDestinationResuming,
			domain.LiveMigrationOutcomeDestinationPaused, "")
		return dispatcher.liveMigrationOperation(ctx, operation.ID, err)

	case domain.LiveMigrationDestinationResuming:
		results, err := dispatcher.replayLiveMigration(ctx, record, liveMigrationThroughConfirm)
		defer results.clear()
		if err != nil {
			return dispatcher.liveMigrationPhaseError(ctx, operation,
				domain.LiveMigrationOutcomeDestinationPaused, err)
		}
		request := nodeproto.LiveMigrationDestinationResumeRequest{Plan: record.Plan,
			Source: results.begin, Destination: results.prepare, Perform: results.perform,
			Finish: results.finish, Confirm: results.confirm}
		var resumed nodeproto.LiveMigrationDestinationResumeResult
		resumeErr := dispatcher.node.CallLiveMigration(ctx, record.Session.DestinationHostID,
			nodeproto.MethodLiveMigrationDestinationResume,
			record.Plan.Operations.DestinationResume, record.Session.ExpiresAt,
			request, &resumed)
		code := "live_migration_destination_start_failed"
		if resumeErr == nil && resumed.Validate(record.Plan, results.finish) != nil {
			code = "live_migration_resume_result_invalid"
		}
		return dispatcher.retainLiveMigrationSource(ctx, operation, record, code)

	default:
		return operation, fmt.Errorf("stored Live migration phase is invalid")
	}
}

func (dispatcher *Dispatcher) retainLiveMigrationSource(ctx context.Context,
	operation domain.Operation, record store.LiveMigrationRecord, code string) (domain.Operation, error) {
	sourceRequest := nodeproto.LiveMigrationEndpointObserveRequest{Plan: record.Plan,
		Role: nodeproto.DataTransferSource}
	destinationRequest := nodeproto.LiveMigrationEndpointObserveRequest{Plan: record.Plan,
		Role: nodeproto.DataTransferDestination}
	var source, destination nodeproto.LiveMigrationEndpointResult
	if err := dispatcher.node.Call(ctx, record.Session.SourceHostID,
		nodeproto.ProtocolBusinessV1, nodeproto.MethodLiveMigrationEndpointObserve,
		operation.ID, sourceRequest, &source); err != nil ||
		!source.Matches(record.Plan, nodeproto.DataTransferSource) || !source.Present ||
		source.Power != domain.PowerStateStopped || source.Autostart ||
		!source.HasCompleteVolumeSet(record.Plan) ||
		source.ConfigurationDigest != record.Plan.ExpectedRevision {
		return dispatcher.markLiveMigrationUncertain(ctx, operation,
			domain.LiveMigrationOutcomeUncertain, code)
	}
	if err := dispatcher.node.Call(ctx, record.Session.DestinationHostID,
		nodeproto.ProtocolBusinessV1, nodeproto.MethodLiveMigrationEndpointObserve,
		operation.ID, destinationRequest, &destination); err != nil ||
		!destination.Matches(record.Plan, nodeproto.DataTransferDestination) ||
		!destination.Present || destination.Autostart ||
		!destination.HasCompleteVolumeSet(record.Plan) {
		return dispatcher.markLiveMigrationUncertain(ctx, operation,
			domain.LiveMigrationOutcomeUncertain, code)
	}
	if err := dispatcher.releaseLiveMigrationArtifacts(ctx, record); err != nil {
		return operation, fmt.Errorf("release Live migration Provider artifacts: %w", err)
	}
	return dispatcher.store.RetainLiveMigrationSource(ctx, operation.ID, source, destination)
}

func (dispatcher *Dispatcher) prepareLiveMigration(ctx context.Context,
	plan nodeproto.LiveMigrationPlan) (string, error) {
	if err := requireNodeWriteHealth(ctx, dispatcher.node, plan.SourceHostID); err != nil {
		return "", err
	}
	if err := requireNodeWriteHealth(ctx, dispatcher.node, plan.DestinationHostID); err != nil {
		return "", err
	}
	destinationHost, err := dispatcher.store.GetHost(ctx, plan.DestinationHostID)
	if err != nil {
		return "", err
	}
	if destinationHost.DataPlaneAddress == "" {
		return "", fmt.Errorf("%w: destination Host data-plane address is unavailable", store.ErrConflict)
	}
	artifacts, err := dispatcher.migrationSourceArtifacts(ctx, plan.SourceHostID, plan.Target,
		plan.SourceGeneration, plan.ExpectedRevision, plan.ProviderArtifactSetDigest)
	if err != nil {
		return "", err
	}
	defer clearNativeProviderArtifacts(artifacts)
	spec := nodeproto.LiveMigrationTunnelSpec{SessionID: plan.SessionID,
		OperationID: plan.OperationID, Mode: plan.Mode, SourceHostID: plan.SourceHostID,
		DestinationHostID: plan.DestinationHostID, ExpiresAt: plan.ExpiresAt}
	if seed, ok := plan.CloudInit(); ok {
		spec.CloudInitVolumeID = seed.VolumeID
	}
	var source, destination nodeproto.LiveMigrationTunnelEndpoint
	if err := dispatcher.node.Call(ctx, plan.SourceHostID, nodeproto.ProtocolBusinessV1,
		nodeproto.MethodLiveMigrationTunnelPrepare, plan.OperationID,
		nodeproto.LiveMigrationTunnelPrepareRequest{Spec: spec,
			Role: nodeproto.LiveMigrationTunnelSource}, &source); err != nil {
		return "", err
	}
	if err := dispatcher.node.Call(ctx, plan.DestinationHostID, nodeproto.ProtocolBusinessV1,
		nodeproto.MethodLiveMigrationTunnelPrepare, plan.OperationID,
		nodeproto.LiveMigrationTunnelPrepareRequest{Spec: spec,
			Role: nodeproto.LiveMigrationTunnelDestination}, &destination); err != nil {
		return "", err
	}
	digest, err := nodeproto.LiveMigrationAuthorizationDigest(spec, source, destination,
		destinationHost.DataPlaneAddress)
	if err != nil {
		return "", fmt.Errorf("%w: %v", store.ErrInvalid, err)
	}
	authorization := nodeproto.LiveMigrationTunnelAuthorization{Spec: spec, Source: source,
		Destination: destination, DestinationAddress: destinationHost.DataPlaneAddress,
		Digest: digest}
	for _, endpoint := range []struct {
		host domain.HostID
		role nodeproto.LiveMigrationTunnelRole
	}{{plan.DestinationHostID, nodeproto.LiveMigrationTunnelDestination},
		{plan.SourceHostID, nodeproto.LiveMigrationTunnelSource}} {
		var result nodeproto.LiveMigrationTunnelAuthorizeResult
		if err := dispatcher.node.Call(ctx, endpoint.host, nodeproto.ProtocolBusinessV1,
			nodeproto.MethodLiveMigrationTunnelAuthorize, plan.OperationID,
			nodeproto.LiveMigrationTunnelAuthorizeRequest{Role: endpoint.role,
				Authorization: authorization}, &result); err != nil {
			return "", err
		}
		if result.Validate(authorization) != nil {
			return "", fmt.Errorf("%w: invalid Live migration tunnel authorization", store.ErrInvalid)
		}
	}
	request := nodeproto.LiveMigrationArtifactStageRequest{Plan: plan, Artifacts: *artifacts}
	var staged nodeproto.LiveMigrationArtifactStageResult
	if err := dispatcher.node.Call(ctx, plan.DestinationHostID, nodeproto.ProtocolBusinessV1,
		nodeproto.MethodLiveMigrationArtifactStage, plan.Operations.ArtifactStage,
		request, &staged); err != nil {
		return "", err
	}
	if staged.Validate(plan) != nil {
		return "", fmt.Errorf("%w: invalid Live migration artifact proof", store.ErrInvalid)
	}
	return digest, nil
}

func (dispatcher *Dispatcher) replayLiveMigration(ctx context.Context,
	record store.LiveMigrationRecord, through int) (liveMigrationResults, error) {
	plan := record.Plan
	var results liveMigrationResults
	begin := nodeproto.LiveMigrationSourceBeginRequest{Plan: plan}
	if err := dispatcher.node.CallLiveMigration(ctx, plan.SourceHostID,
		nodeproto.MethodLiveMigrationSourceBegin, plan.Operations.SourceBegin,
		plan.ExpiresAt, begin, &results.begin); err != nil {
		return results, err
	}
	if results.begin.Validate(plan) != nil {
		return results, fmt.Errorf("Live migration source begin proof is invalid")
	}
	if through == liveMigrationThroughBegin {
		return results, nil
	}
	prepare := nodeproto.LiveMigrationDestinationPrepareRequest{Plan: plan, Source: results.begin}
	if err := dispatcher.node.CallLiveMigration(ctx, plan.DestinationHostID,
		nodeproto.MethodLiveMigrationDestinationPrepare, plan.Operations.DestinationPrepare,
		plan.ExpiresAt, prepare, &results.prepare); err != nil {
		return results, err
	}
	if results.prepare.Validate(plan, results.begin) != nil {
		return results, fmt.Errorf("Live migration destination prepare proof is invalid")
	}
	if through == liveMigrationThroughPrepare {
		return results, nil
	}
	perform := nodeproto.LiveMigrationSourcePerformRequest{Plan: plan,
		Source: results.begin, Destination: results.prepare}
	if err := dispatcher.node.CallLiveMigration(ctx, plan.SourceHostID,
		nodeproto.MethodLiveMigrationSourcePerform, plan.Operations.SourcePerform,
		plan.ExpiresAt, perform, &results.perform); err != nil {
		return results, err
	}
	if results.perform.Validate(plan, results.prepare) != nil {
		return results, fmt.Errorf("Live migration source perform proof is invalid")
	}
	if through == liveMigrationThroughPerform {
		return results, nil
	}
	finish := nodeproto.LiveMigrationDestinationFinishRequest{Plan: plan,
		Source: results.begin, Destination: results.prepare, Perform: results.perform}
	if err := dispatcher.node.CallLiveMigration(ctx, plan.DestinationHostID,
		nodeproto.MethodLiveMigrationDestinationFinish, plan.Operations.DestinationFinish,
		plan.ExpiresAt, finish, &results.finish); err != nil {
		return results, err
	}
	if results.finish.Validate(plan, results.perform) != nil {
		return results, fmt.Errorf("Live migration destination finish proof is invalid")
	}
	if through == liveMigrationThroughFinish {
		return results, nil
	}
	confirm := nodeproto.LiveMigrationSourceConfirmRequest{Plan: plan, Source: results.begin,
		Destination: results.prepare, Perform: results.perform, Finish: results.finish}
	if err := dispatcher.node.CallLiveMigration(ctx, plan.SourceHostID,
		nodeproto.MethodLiveMigrationSourceConfirm, plan.Operations.SourceConfirm,
		plan.ExpiresAt, confirm, &results.confirm); err != nil {
		return results, err
	}
	if results.confirm.Validate(plan, results.finish) != nil {
		return results, fmt.Errorf("Live migration source confirmation proof is invalid")
	}
	return results, nil
}

func (dispatcher *Dispatcher) applyLiveMigrationPolicy(ctx context.Context,
	operation domain.Operation, record store.LiveMigrationRecord) (bool, error) {
	request, err := dispatcher.store.LiveMigrationPolicyRequest(ctx, operation.ID)
	if err != nil {
		return false, err
	}
	var status nodeproto.OperationStatus
	if err := dispatcher.node.Call(ctx, record.Session.DestinationHostID,
		nodeproto.ProtocolBusinessV1, nodeproto.MethodNICPolicyApply,
		request.Operation.OperationID, request, &status); err != nil {
		return false, err
	}
	if status.OperationID != request.Operation.OperationID || status.UpdatedAt.IsZero() {
		return false, fmt.Errorf("Node returned an invalid Live migration policy Operation")
	}
	if status.State == domain.OperationStateRunning {
		return false, nil
	}
	if status.State != domain.OperationStateSucceeded {
		code := status.ErrorCode
		if code == "" {
			code = "live_migration_policy_unresolved"
		}
		_, err := dispatcher.markLiveMigrationUncertain(ctx, operation,
			domain.LiveMigrationOutcomeDestinationPaused, code)
		return false, err
	}
	var result nodeproto.NICPolicyApplyResult
	if json.Unmarshal(status.Result, &result) != nil || !result.Matches(request) {
		_, err := dispatcher.markLiveMigrationUncertain(ctx, operation,
			domain.LiveMigrationOutcomeDestinationPaused,
			"live_migration_policy_result_invalid")
		return false, err
	}
	return true, nil
}

func (dispatcher *Dispatcher) liveMigrationQuota(ctx context.Context, session domain.LiveMigrationSession) (*nodeproto.MeterQuotaState, error) {
	owner, err := dispatcher.store.LiveMigrationQuotaOwner(ctx, session)
	if err != nil || owner == nil {
		return nil, err
	}
	local, err := dispatcher.node.ListMeterSources(ctx, session.SourceHostID, owner.InstallationID)
	if err != nil {
		return nil, err
	}
	for _, quota := range local.Quotas {
		if quota.CycleID == owner.CycleID && quota.ServerID == owner.ServerID && quota.BindingGeneration == owner.BindingGeneration {
			return &quota, nil
		}
	}
	return nil, fmt.Errorf("Live migration source quota for cycle %s is unavailable", owner.CycleID)
}

func (dispatcher *Dispatcher) startLiveMigrationMeter(ctx context.Context, session domain.LiveMigrationSession, running bool) error {
	owner, err := dispatcher.store.LiveMigrationQuotaOwner(ctx, session)
	if err != nil {
		return err
	}
	if owner != nil {
		var result nodeproto.MeterQuotaRetireResponse
		if err := dispatcher.node.Call(ctx, session.SourceHostID, nodeproto.ProtocolBusinessV1,
			nodeproto.MethodMeterQuotaRetire, "", *owner, &result); err != nil {
			return err
		}
		if !result.Matches(*owner) {
			return fmt.Errorf("Live migration quota retirement response differs from its owner")
		}
	}
	if !running {
		return nil
	}
	return dispatcher.startMigrationMeter(ctx, session.ServerID, session.DestinationHostID, session.DestinationGeneration, true)
}

func (dispatcher *Dispatcher) startMigrationMeter(ctx context.Context,
	serverID domain.ServerID, hostID domain.HostID, generation uint64,
	includePaused bool) error {
	selected, err := dispatcher.store.GetServerMeterTarget(ctx, hostID, serverID)
	if err != nil {
		return err
	}
	if selected.Map.BindingGeneration != generation {
		return fmt.Errorf("migration retained Meter target is unavailable")
	}
	request := selected.Map
	request.IncludePaused = includePaused
	ensure := nodeproto.MeterSourceEnsureRequest{InstallationID: selected.InstallationID, Map: request, Quota: selected.Quota}
	var result nodeproto.MeterSourceEnsureResponse
	if err := dispatcher.node.Call(ctx, hostID, nodeproto.ProtocolBusinessV1, nodeproto.MethodMeterSourceEnsure, "", ensure, &result); err != nil {
		return err
	}
	if !result.Running || !result.Matches(request) {
		return fmt.Errorf("migration retained Meter mapping is incomplete")
	}
	return dispatcher.store.RegisterNodeMeterSources(ctx, hostID, selected.InstallationID, result.Sources...)
}

func (dispatcher *Dispatcher) releaseLiveMigrationArtifacts(ctx context.Context,
	record store.LiveMigrationRecord) error {
	var response struct{}
	return dispatcher.node.Call(ctx, record.Session.DestinationHostID,
		nodeproto.ProtocolBusinessV1, nodeproto.MethodNativeProviderArtifactRelease, "",
		nodeproto.NativeProviderArtifactReleaseRequest{
			OperationID:       record.Plan.Operations.ArtifactStage,
			ArtifactSetDigest: record.Plan.ProviderArtifactSetDigest,
		}, &response)
}

func (dispatcher *Dispatcher) liveMigrationPhaseError(ctx context.Context,
	operation domain.Operation, outcome domain.LiveMigrationOutcome,
	err error) (domain.Operation, error) {
	if code := migrationRejection(err); code != "" {
		return dispatcher.markLiveMigrationUncertain(ctx, operation, outcome, code)
	}
	return operation, err
}

func (dispatcher *Dispatcher) markLiveMigrationUncertain(ctx context.Context,
	operation domain.Operation, outcome domain.LiveMigrationOutcome,
	code string) (domain.Operation, error) {
	marked, err := dispatcher.store.MarkLiveMigrationUncertain(ctx, operation.ID, outcome, code)
	if err != nil {
		return operation, err
	}
	return marked, store.ErrOperationUncertain
}

func (dispatcher *Dispatcher) liveMigrationOperation(ctx context.Context,
	operationID domain.OperationID, err error) (domain.Operation, error) {
	current, readErr := dispatcher.store.GetOperation(ctx, operationID)
	return current, errors.Join(err, readErr)
}
