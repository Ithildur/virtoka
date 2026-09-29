package store

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/nodeproto"
)

func requireLiveMigrationResolution(ctx context.Context, queryer sqlReadWriter,
	resolutionID, parentID domain.OperationID,
	decision domain.NativeMigrationResolveDecision) error {
	resolution, err := loadNativeMigrationResolutionPlan(ctx, queryer, resolutionID)
	if err != nil {
		return err
	}
	if !activeLiveMigrationResolution(resolution, parentID, decision) {
		return fmt.Errorf("%w: Live migration resolution is not active", ErrConflict)
	}
	return nil
}

func activeLiveMigrationResolution(resolution NativeMigrationResolutionPlan,
	parentID domain.OperationID, decision domain.NativeMigrationResolveDecision) bool {
	return resolution.Live != nil && resolution.Operation.State == domain.OperationStateRunning &&
		resolution.Intent.MigrationOperationID == parentID && resolution.Intent.Decision == decision &&
		resolution.Live.Session.OperationID == parentID
}

// LiveMigrationObserveRequests builds the two read-only endpoint probes used
// by an explicit human resolution.
func (s *Platform) LiveMigrationObserveRequests(ctx context.Context,
	resolutionID domain.OperationID) (nodeproto.LiveMigrationEndpointObserveRequest,
	nodeproto.LiveMigrationEndpointObserveRequest, error) {
	resolution, err := s.NativeMigrationResolutionPlan(ctx, resolutionID)
	if err != nil {
		return nodeproto.LiveMigrationEndpointObserveRequest{},
			nodeproto.LiveMigrationEndpointObserveRequest{}, err
	}
	if resolution.Live == nil || resolution.Operation.State != domain.OperationStateRunning {
		return nodeproto.LiveMigrationEndpointObserveRequest{},
			nodeproto.LiveMigrationEndpointObserveRequest{},
			fmt.Errorf("%w: Live migration resolution is unavailable", ErrConflict)
	}
	source := nodeproto.LiveMigrationEndpointObserveRequest{Plan: resolution.Live.Plan,
		Role: nodeproto.DataTransferSource}
	destination := nodeproto.LiveMigrationEndpointObserveRequest{Plan: resolution.Live.Plan,
		Role: nodeproto.DataTransferDestination}
	if source.Validate() != nil || destination.Validate() != nil {
		return nodeproto.LiveMigrationEndpointObserveRequest{},
			nodeproto.LiveMigrationEndpointObserveRequest{},
			fmt.Errorf("stored Live migration observation is invalid")
	}
	return source, destination, nil
}

// BeginLiveMigrationDestinationResolution accepts only a stopped/absent source
// and an exact paused destination, or an already-bound running destination.
func (s *Platform) BeginLiveMigrationDestinationResolution(ctx context.Context,
	resolutionID domain.OperationID, source,
	destination nodeproto.LiveMigrationEndpointResult) (LiveMigrationRecord, error) {
	var record LiveMigrationRecord
	err := s.Write(ctx, func(tx *PlatformTx) error {
		resolution, err := loadNativeMigrationResolutionPlan(ctx, tx.rw, resolutionID)
		if err != nil {
			return err
		}
		if !activeLiveMigrationResolution(resolution, resolution.Intent.MigrationOperationID,
			domain.NativeMigrationKeepDestination) {
			return fmt.Errorf("%w: Live migration destination resolution is unavailable", ErrConflict)
		}
		plan := resolution.Live.Plan
		if !source.Matches(plan, nodeproto.DataTransferSource) ||
			!destination.Matches(plan, nodeproto.DataTransferDestination) ||
			source.Autostart || destination.Autostart ||
			source.Present && source.Power != domain.PowerStateStopped ||
			!destination.Present ||
			(destination.Power != domain.PowerStatePaused && destination.Power != domain.PowerStateRunning &&
				destination.Power != domain.PowerStateStopped) ||
			destination.ConfigurationDigest == "" || !destination.HasCompleteVolumeSet(plan) {
			return fmt.Errorf("%w: endpoint facts do not permit retaining the Live migration destination", ErrConflict)
		}
		current, err := tx.CurrentBinding(ctx, plan.Target.ServerID)
		if err != nil {
			return err
		}
		if current.Native == nil || current.Native.DomainUUID != plan.Target.Native.DomainUUID ||
			current.IncarnationID != plan.Target.IncarnationID {
			return fmt.Errorf("%w: Live migration Binding is not an exact endpoint", ErrConflict)
		}
		if current.Generation == plan.SourceGeneration {
			if current.HostID != plan.SourceHostID || destination.Power != domain.PowerStatePaused ||
				source.Present && source.ConfigurationDigest != plan.ExpectedRevision {
				return fmt.Errorf("%w: running destination cannot precede the Binding switch", ErrConflict)
			}
		} else {
			if current.Generation != plan.DestinationGeneration || current.HostID != plan.DestinationHostID {
				return fmt.Errorf("%w: Live migration Binding is not an exact endpoint", ErrConflict)
			}
			state, err := tx.NativeConfigState(ctx, plan.Target.ServerID)
			if err != nil {
				return err
			}
			if state.Committed.BindingGeneration != plan.DestinationGeneration ||
				state.CommittedProviderRev != destination.ConfigurationDigest {
				return fmt.Errorf("%w: Live migration destination configuration changed", ErrConflict)
			}
		}
		result, err := tx.rw.ExecContext(ctx, `UPDATE live_migration_sessions SET
			state = 'policy_applying', outcome = ?, error_code = '', updated_at = ?
			WHERE operation_id = ? AND state = 'uncertain'`, liveMigrationOutcome(destination.Power),
			databaseTime(tx.now), plan.OperationID)
		if err != nil {
			return dbError(err)
		}
		if err := requireChanged(result); err != nil {
			return fmt.Errorf("%w: Live migration resolution raced another decision", ErrConflict)
		}
		if err := tx.AppendOperationStep(ctx, plan.OperationID, "manual_resolution_started",
			"started", json.RawMessage(`{"decision":"keep_destination"}`)); err != nil {
			return err
		}
		record, err = loadLiveMigrationSession(ctx, tx.rw, plan.OperationID)
		return err
	})
	return record, err
}

func liveMigrationOutcome(power domain.PowerState) domain.LiveMigrationOutcome {
	if power == domain.PowerStateRunning {
		return domain.LiveMigrationOutcomeDestinationActive
	}
	if power == domain.PowerStateStopped {
		return domain.LiveMigrationOutcomeDestinationStopped
	}
	return domain.LiveMigrationOutcomeDestinationPaused
}

// LiveMigrationResolutionPolicyRequest compiles the complete retained Host
// policy under a child Operation owned by this resolution attempt.
func (s *Platform) LiveMigrationResolutionPolicyRequest(ctx context.Context,
	resolutionID domain.OperationID) (nodeproto.NICPolicyApplyRequest, error) {
	var request nodeproto.NICPolicyApplyRequest
	err := s.Write(ctx, func(tx *PlatformTx) error {
		resolution, err := loadNativeMigrationResolutionPlan(ctx, tx.rw, resolutionID)
		if err != nil {
			return err
		}
		if resolution.Live == nil || resolution.Operation.State != domain.OperationStateRunning {
			return fmt.Errorf("%w: Live migration resolution is unavailable", ErrConflict)
		}
		var stored string
		if err := tx.rw.QueryRowContext(ctx, `SELECT request_json
			FROM live_migration_resolution_policies WHERE resolution_operation_id = ?`,
			resolutionID).Scan(&stored); err == nil {
			if json.Unmarshal([]byte(stored), &request) != nil || request.Validate() != nil ||
				request.Operation.OperationID != resolution.Intent.PolicyApplyOperationID {
				return fmt.Errorf("stored Live migration resolution policy is invalid")
			}
			return nil
		} else if !errorsIsNoRows(err) {
			return err
		}
		record := *resolution.Live
		hostID := record.Session.SourceHostID
		generation := record.Session.SourceGeneration
		pending := domain.OperationID("")
		if resolution.Intent.Decision == domain.NativeMigrationKeepDestination {
			if record.Session.State != domain.LiveMigrationPolicyApplying {
				return fmt.Errorf("%w: Live migration policy phase is unavailable", ErrConflict)
			}
			hostID = record.Session.DestinationHostID
			generation = record.Session.DestinationGeneration
			current, currentErr := tx.CurrentBinding(ctx, record.Session.ServerID)
			if currentErr != nil {
				return currentErr
			}
			if current.Generation == record.Session.SourceGeneration {
				pending = record.Session.OperationID
			}
		} else if resolution.Intent.Decision != domain.NativeMigrationKeepSource ||
			record.Session.State != domain.LiveMigrationUncertain {
			return fmt.Errorf("%w: Live migration source policy is unavailable", ErrConflict)
		}
		host, err := tx.GetHost(ctx, hostID)
		if err != nil {
			return err
		}
		policyGeneration, policies, err := tx.nativeNICPolicySnapshot(ctx, hostID, pending, record.Session.ServerID)
		if err != nil {
			return err
		}
		if len(policies) == 0 {
			return fmt.Errorf("%w: retained Live migration endpoint has no NIC policy", ErrConflict)
		}
		request = nodeproto.NICPolicyApplyRequest{Operation: nodeproto.OperationMeta{
			OperationID: resolution.Intent.PolicyApplyOperationID, BindingGeneration: generation},
			NICPolicySnapshot: nodeproto.NICPolicySnapshot{HostID: host.ID,
				InstallationID: host.InstallationID, Generation: policyGeneration,
				Revision: policyRevision("live-migration-resolution", resolutionID, policyGeneration),
				Policies: policies}}
		digest, err := nodeproto.NICPolicyApplyInputDigest(request)
		if err != nil {
			return err
		}
		request.Operation.InputDigest = digest
		raw, err := json.Marshal(request)
		if err != nil {
			return err
		}
		_, err = tx.rw.ExecContext(ctx, `INSERT INTO live_migration_resolution_policies (
			resolution_operation_id, parent_operation_id, request_json, created_at
		) VALUES (?, ?, ?, ?)`, resolutionID, resolution.Intent.MigrationOperationID,
			string(raw), databaseTime(tx.now))
		return dbError(err)
	})
	return request, err
}

// AdvanceLiveMigrationResolution advances the parent session while the parent
// Operation remains immutable and uncertain.
func (s *Platform) AdvanceLiveMigrationResolution(ctx context.Context,
	resolutionID domain.OperationID, from, to domain.LiveMigrationState,
	outcome domain.LiveMigrationOutcome) (LiveMigrationRecord, error) {
	var record LiveMigrationRecord
	err := s.Write(ctx, func(tx *PlatformTx) error {
		resolution, err := loadNativeMigrationResolutionPlan(ctx, tx.rw, resolutionID)
		if err != nil {
			return err
		}
		if !activeLiveMigrationResolution(resolution, resolution.Intent.MigrationOperationID,
			domain.NativeMigrationKeepDestination) {
			return fmt.Errorf("%w: Live migration destination resolution is unavailable", ErrConflict)
		}
		result, err := tx.rw.ExecContext(ctx, `UPDATE live_migration_sessions SET
			state = ?, outcome = ?, updated_at = ? WHERE operation_id = ? AND state = ?`,
			to, outcome, databaseTime(tx.now), resolution.Intent.MigrationOperationID, from)
		if err != nil {
			return dbError(err)
		}
		if err := requireChanged(result); err != nil {
			return fmt.Errorf("%w: Live migration resolution phase changed", ErrConflict)
		}
		if err := tx.RecordOperationProgress(ctx, resolution.Intent.MigrationOperationID,
			string(to), ""); err != nil {
			return err
		}
		record, err = loadLiveMigrationSession(ctx, tx.rw, resolution.Intent.MigrationOperationID)
		return err
	})
	return record, err
}

// ResolveLiveMigrationBinding switches the durable placement using a fresh
// exact paused-destination observation rather than any lost libvirt cookie.
func (s *Platform) ResolveLiveMigrationBinding(ctx context.Context,
	resolutionID domain.OperationID, destination nodeproto.LiveMigrationEndpointResult,
	inventory InventorySnapshot,
	artifacts *nodeproto.NativeProviderArtifactSet, quota *nodeproto.MeterQuotaState) (domain.ServerBinding, error) {
	resolution, err := s.NativeMigrationResolutionPlan(ctx, resolutionID)
	if err != nil {
		return domain.ServerBinding{}, err
	}
	if resolution.Live == nil ||
		!destination.Matches(resolution.Live.Plan, nodeproto.DataTransferDestination) ||
		!destination.Present || destination.Power != domain.PowerStatePaused || destination.Autostart {
		return domain.ServerBinding{}, fmt.Errorf("%w: Live migration destination proof is invalid", ErrConflict)
	}
	return s.completeLiveMigrationBinding(ctx, resolution.Live.Session.OperationID,
		resolutionID, destination.SessionID, "", destination.Target.Native.DomainUUID,
		destination.Power, destination.ConfigurationDigest, inventory, artifacts, quota)
}

// LiveMigrationEndpointRecoverRequest binds a successful policy commit to the
// one retained endpoint write.
func (s *Platform) LiveMigrationEndpointRecoverRequest(ctx context.Context,
	resolutionID domain.OperationID, observed nodeproto.LiveMigrationEndpointResult,
	policyRequest nodeproto.NICPolicyApplyRequest,
	policy nodeproto.NICPolicyApplyResult) (nodeproto.LiveMigrationEndpointRecoverRequest, error) {
	resolution, err := s.NativeMigrationResolutionPlan(ctx, resolutionID)
	if err != nil {
		return nodeproto.LiveMigrationEndpointRecoverRequest{}, err
	}
	if resolution.Live == nil || !observed.Matches(resolution.Live.Plan, observed.Role) ||
		!observed.HasCompleteVolumeSet(resolution.Live.Plan) ||
		observed.ConfigurationDigest == "" || observed.Autostart || !policy.Matches(policyRequest) ||
		policy.HostID <= 0 || policy.Revision == "" || policy.SnapshotDigest == "" {
		return nodeproto.LiveMigrationEndpointRecoverRequest{},
			fmt.Errorf("%w: Live migration endpoint recovery proof is invalid", ErrConflict)
	}
	wantedRole := nodeproto.DataTransferSource
	if resolution.Intent.Decision == domain.NativeMigrationKeepDestination {
		wantedRole = nodeproto.DataTransferDestination
	}
	if observed.Role != wantedRole {
		return nodeproto.LiveMigrationEndpointRecoverRequest{},
			fmt.Errorf("%w: Live migration retained endpoint differs", ErrConflict)
	}
	if observed.Role == nodeproto.DataTransferSource &&
		observed.ConfigurationDigest != resolution.Live.Plan.ExpectedRevision {
		return nodeproto.LiveMigrationEndpointRecoverRequest{},
			fmt.Errorf("%w: Live migration source configuration changed", ErrConflict)
	}
	request := nodeproto.LiveMigrationEndpointRecoverRequest{Operation: nodeproto.OperationMeta{
		OperationID:       resolution.Intent.EndpointRecoverOperationID,
		BindingGeneration: observed.Generation}, Plan: resolution.Live.Plan, Role: observed.Role,
		ExpectedConfigurationDigest: observed.ConfigurationDigest,
		NICPolicyGeneration:         policyRequest.Generation,
		NICPolicyDigest:             policy.SnapshotDigest}
	digest, err := nodeproto.LiveMigrationEndpointRecoverInputDigest(request)
	if err != nil {
		return nodeproto.LiveMigrationEndpointRecoverRequest{}, err
	}
	request.Operation.InputDigest = digest
	return request, nil
}

// LiveMigrationDiscardEndpointRequest authorizes deletion only after the
// discarded endpoint observation proved it was not running.
func (s *Platform) LiveMigrationDiscardEndpointRequest(ctx context.Context,
	resolutionID domain.OperationID,
	discarded nodeproto.LiveMigrationEndpointResult) (nodeproto.LiveMigrationEndpointCleanupRequest, error) {
	var request nodeproto.LiveMigrationEndpointCleanupRequest
	err := s.Write(ctx, func(tx *PlatformTx) error {
		resolution, err := loadNativeMigrationResolutionPlan(ctx, tx.rw, resolutionID)
		if err != nil {
			return err
		}
		if resolution.Live == nil || discarded.Power == domain.PowerStateRunning ||
			discarded.Autostart {
			return fmt.Errorf("%w: Live migration endpoint is not safe to clean", ErrConflict)
		}
		wantedRole := nodeproto.DataTransferDestination
		if resolution.Intent.Decision == domain.NativeMigrationKeepDestination {
			wantedRole = nodeproto.DataTransferSource
		} else if resolution.Intent.Decision != domain.NativeMigrationKeepSource {
			return fmt.Errorf("%w: Live migration decision is invalid", ErrConflict)
		}
		if !discarded.Matches(resolution.Live.Plan, wantedRole) ||
			wantedRole == nodeproto.DataTransferSource && discarded.Power == domain.PowerStatePaused {
			return fmt.Errorf("%w: Live migration endpoint is not safe to clean", ErrConflict)
		}
		var stored string
		if err := tx.rw.QueryRowContext(ctx, `SELECT request_json
			FROM live_migration_resolution_cleanups WHERE resolution_operation_id = ?`,
			resolutionID).Scan(&stored); err == nil {
			if json.Unmarshal([]byte(stored), &request) != nil || request.Validate() != nil ||
				request.Operation.OperationID != resolution.Intent.DiscardEndpointOperationID ||
				request.Role != wantedRole || request.Operation.BindingGeneration != discarded.Generation {
				return fmt.Errorf("stored Live migration resolution cleanup is invalid")
			}
			return nil
		} else if !errorsIsNoRows(err) {
			return err
		}
		request = nodeproto.LiveMigrationEndpointCleanupRequest{Operation: nodeproto.OperationMeta{
			OperationID:       resolution.Intent.DiscardEndpointOperationID,
			BindingGeneration: discarded.Generation}, Plan: resolution.Live.Plan, Role: wantedRole,
			ExpectedConfigurationDigest: discarded.ConfigurationDigest}
		digest, err := nodeproto.LiveMigrationEndpointCleanupInputDigest(request)
		if err != nil {
			return err
		}
		request.Operation.InputDigest = digest
		raw, err := json.Marshal(request)
		if err != nil {
			return err
		}
		_, err = tx.rw.ExecContext(ctx, `INSERT INTO live_migration_resolution_cleanups (
			resolution_operation_id, parent_operation_id, request_json, created_at
		) VALUES (?, ?, ?, ?)`, resolutionID, resolution.Intent.MigrationOperationID,
			string(raw), databaseTime(tx.now))
		return dbError(err)
	})
	return request, err
}

// ResolveLiveMigrationKeepSource releases only destination reservations after
// destination cleanup and a fresh exact source-running proof.
func (s *Platform) ResolveLiveMigrationKeepSource(ctx context.Context,
	resolutionID domain.OperationID, source,
	destination nodeproto.LiveMigrationEndpointResult) (domain.Operation, error) {
	var operation domain.Operation
	err := s.Write(ctx, func(tx *PlatformTx) error {
		resolution, err := loadNativeMigrationResolutionPlan(ctx, tx.rw, resolutionID)
		if err != nil {
			return err
		}
		if resolution.Live == nil || resolution.Intent.Decision != domain.NativeMigrationKeepSource ||
			resolution.Operation.State != domain.OperationStateRunning ||
			resolution.Live.Session.State != domain.LiveMigrationUncertain ||
			!source.Matches(resolution.Live.Plan, nodeproto.DataTransferSource) ||
			!source.Present || !source.HasCompleteVolumeSet(resolution.Live.Plan) ||
			source.Power != domain.PowerStateRunning || source.Autostart ||
			source.ConfigurationDigest != resolution.Live.Plan.ExpectedRevision ||
			!destination.Matches(resolution.Live.Plan, nodeproto.DataTransferDestination) ||
			!destination.Removed {
			return fmt.Errorf("%w: endpoint facts do not permit retaining the Live migration source", ErrConflict)
		}
		plan := resolution.Live
		current, err := tx.CurrentBinding(ctx, plan.Session.ServerID)
		if err != nil {
			return err
		}
		if current.HostID != plan.Session.SourceHostID ||
			current.Generation != plan.Session.SourceGeneration || current.Native == nil ||
			current.Native.DomainUUID != plan.Session.DomainUUID ||
			current.IncarnationID != plan.Session.IncarnationID {
			return fmt.Errorf("%w: Live migration source Binding changed", ErrConflict)
		}
		now := databaseTime(tx.now)
		if err := tx.releaseNativeMigrationTarget(ctx, plan.Session.OperationID); err != nil {
			return err
		}
		result, err := tx.rw.ExecContext(ctx, `UPDATE live_migration_sessions SET
			state = 'resolved', outcome = 'source_current', error_code = 'resolved_source_current',
			updated_at = ?, finished_at = ? WHERE operation_id = ? AND state = 'uncertain'`,
			now, now, plan.Session.OperationID)
		if err != nil {
			return dbError(err)
		}
		if err := requireChanged(result); err != nil {
			return fmt.Errorf("%w: Live migration resolution raced another decision", ErrConflict)
		}
		parent, err := tx.GetOperation(ctx, plan.Session.OperationID)
		if err != nil {
			return err
		}
		if parent.State != domain.OperationStateUncertain {
			return fmt.Errorf("%w: Live migration parent is not uncertain", ErrConflict)
		}
		if _, err := tx.FinishOperation(ctx, parent.ID, parent.State, OperationFinish{
			State: domain.OperationStateFailed, Phase: string(domain.LiveMigrationResolved), Reviewed: true,
			ErrorCode:    "resolved_source_current",
			ErrorMessage: "Live migration retained the source endpoint"}); err != nil {
			return err
		}
		if err := tx.AppendOperationStep(ctx, parent.ID, "manual_resolution", "resolved",
			json.RawMessage(`{"outcome":"source_current"}`)); err != nil {
			return err
		}
		operation, err = tx.FinishOperation(ctx, resolutionID, resolution.Operation.State,
			OperationFinish{State: domain.OperationStateSucceeded, Phase: "complete"})
		if err != nil {
			return err
		}
		_, err = tx.appendAudit(ctx, AuditCreate{RequestID: "operation:" + string(resolutionID),
			Actor: resolution.Operation.Actor, Action: "server.migration.resolve",
			Resource:    domain.ResourceRef{Kind: domain.ResourceKindServer, ID: string(plan.Session.ServerID)},
			OperationID: resolutionID, HostID: plan.Session.SourceHostID,
			ServerID: plan.Session.ServerID, BindingGeneration: plan.Session.SourceGeneration,
			After: json.RawMessage(`{"outcome":"source_current"}`), Result: domain.AuditResolved})
		return err
	})
	return operation, err
}

// CompleteLiveMigrationResolution closes the separate decision after the
// parent reaches the durable destination-running terminal fact.
func (s *Platform) CompleteLiveMigrationResolution(ctx context.Context,
	resolutionID domain.OperationID) (domain.Operation, error) {
	var operation domain.Operation
	err := s.Write(ctx, func(tx *PlatformTx) error {
		resolution, err := loadNativeMigrationResolutionPlan(ctx, tx.rw, resolutionID)
		if err != nil {
			return err
		}
		if resolution.Live == nil ||
			resolution.Intent.Decision != domain.NativeMigrationKeepDestination {
			return fmt.Errorf("%w: retained Live migration destination is unavailable", ErrConflict)
		}
		parent, err := tx.GetOperation(ctx, resolution.Intent.MigrationOperationID)
		if err != nil {
			return err
		}
		if parent.State != domain.OperationStateSucceeded ||
			resolution.Live.Session.State != domain.LiveMigrationSourceRetained {
			return fmt.Errorf("%w: retained Live migration destination is not complete", ErrConflict)
		}
		if resolution.Operation.State == domain.OperationStateSucceeded {
			operation = resolution.Operation
			return nil
		}
		operation, err = tx.FinishOperation(ctx, resolutionID, resolution.Operation.State,
			OperationFinish{State: domain.OperationStateSucceeded, Phase: "complete"})
		if err != nil {
			return err
		}
		if err := tx.AppendOperationStep(ctx, parent.ID, "manual_resolution", "resolved",
			json.RawMessage(`{"outcome":"source_retained"}`)); err != nil {
			return err
		}
		_, err = tx.appendAudit(ctx, AuditCreate{RequestID: "operation:" + string(resolutionID),
			Actor: resolution.Operation.Actor, Action: "server.migration.resolve",
			Resource: domain.ResourceRef{Kind: domain.ResourceKindServer,
				ID: string(resolution.Live.Session.ServerID)}, OperationID: resolutionID,
			HostID:            resolution.Live.Session.DestinationHostID,
			ServerID:          resolution.Live.Session.ServerID,
			BindingGeneration: resolution.Live.Session.DestinationGeneration,
			After:             json.RawMessage(`{"outcome":"source_retained"}`), Result: domain.AuditResolved})
		return err
	})
	return operation, err
}
