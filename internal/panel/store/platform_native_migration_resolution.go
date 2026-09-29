package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/nodeproto"
)

// NativeMigrationResolutionPlan binds one administrator decision to the
// immutable uncertain migration it resolves.
type NativeMigrationResolutionPlan struct {
	Operation domain.Operation
	Intent    domain.NativeMigrationResolveIntent
	Migration NativeMigrationPlan
	Live      *LiveMigrationRecord
	Cross     *CrossMigrationPlan
}

// CreateNativeMigrationResolution persists a separate human decision without
// releasing the uncertain migration's Server lock.
func (s *Platform) CreateNativeMigrationResolution(ctx context.Context,
	parentID domain.OperationID, decision domain.NativeMigrationResolveDecision,
	create domain.OperationCreate) (domain.Operation, bool, error) {
	var operation domain.Operation
	var reused bool
	err := s.Write(ctx, func(tx *PlatformTx) error {
		if create.Type != domain.OperationTypeServerMigrateResolve ||
			(decision != domain.NativeMigrationKeepSource && decision != domain.NativeMigrationKeepDestination) {
			return fmt.Errorf("%w: Native migration resolution decision is invalid", ErrInvalid)
		}
		clientInput, err := json.Marshal(struct {
			Decision domain.NativeMigrationResolveDecision `json:"decision"`
		}{Decision: decision})
		if err != nil {
			return err
		}
		_, digest, err := canonicalOperationInput(clientInput)
		if err != nil {
			return err
		}
		if existingID, existingDigest, found, err := tx.idempotentOperation(ctx, create.Actor.ID, create.Idempotency); err != nil {
			return err
		} else if found {
			if existingDigest != digest {
				return fmt.Errorf("%w: idempotency key was already used with different input", ErrConflict)
			}
			operation, err = tx.GetOperation(ctx, existingID)
			reused = err == nil
			return err
		}
		parent, err := tx.GetOperation(ctx, parentID)
		if err != nil {
			return err
		}
		if parent.Type != domain.OperationTypeServerMigrate || parent.State != domain.OperationStateUncertain {
			return fmt.Errorf("%w: only an uncertain Native migration can be resolved", ErrConflict)
		}
		serverID, sourceHostID, destinationHostID, generation, err :=
			migrationResolutionParent(ctx, tx.rw, parent)
		if err != nil {
			return err
		}
		sourceHost, err := tx.GetHost(ctx, sourceHostID)
		if err != nil {
			return err
		}
		destinationHost, err := tx.GetHost(ctx, destinationHostID)
		if err != nil {
			return err
		}
		childIDs := make([]domain.OperationID, 3)
		for index := range childIDs {
			value, idErr := newID("operation")
			if idErr != nil {
				return idErr
			}
			childIDs[index] = domain.OperationID(value)
		}
		intent := domain.NativeMigrationResolveIntent{MigrationOperationID: parentID,
			Decision: decision, EndpointRecoverOperationID: childIDs[0],
			PolicyApplyOperationID: childIDs[1], DiscardEndpointOperationID: childIDs[2]}
		storedInput, err := json.Marshal(intent)
		if err != nil {
			return err
		}
		resolutionResource := domain.ResourceRef{Kind: domain.ResourceKindBackend,
			ID: "native-migration-resolution:" + string(parentID)}
		create.Input = storedInput
		create.IdempotencyInput = clientInput
		create.BindingGeneration = generation
		resources := []domain.ResourceRef{
			resolutionResource,
			{Kind: domain.ResourceKindServer, ID: string(serverID)},
			{Kind: domain.ResourceKindProvider, ID: string(sourceHost.ProviderID)},
			{Kind: domain.ResourceKindHost, ID: strconv.FormatInt(int64(sourceHostID), 10)},
			{Kind: domain.ResourceKindHost, ID: strconv.FormatInt(int64(destinationHostID), 10)},
		}
		if destinationHost.ProviderID != sourceHost.ProviderID {
			resources = append(resources,
				domain.ResourceRef{Kind: domain.ResourceKindProvider, ID: string(destinationHost.ProviderID)})
		}
		create.Resources = resources
		create.Locks = []domain.OperationLock{{Resource: resolutionResource}}
		operation, reused, err = tx.CreateOperation(ctx, create)
		if err != nil || reused {
			return err
		}
		detail, _ := json.Marshal(map[string]any{
			"resolution_operation_id": operation.ID,
			"decision":                decision,
		})
		if err := tx.AppendOperationStep(ctx, parentID, "manual_resolution_requested", "started", detail); err != nil {
			return err
		}
		_, err = tx.appendAudit(ctx, AuditCreate{RequestID: create.RequestID, Actor: create.Actor,
			Action: "server.migration.resolve.request", Resource: domain.ResourceRef{
				Kind: domain.ResourceKindServer, ID: string(serverID)},
			OperationID: operation.ID, HostID: destinationHostID, ServerID: serverID,
			BindingGeneration: generation, After: detail, Result: domain.AuditAccepted})
		return err
	})
	return operation, reused, err
}

func migrationResolutionParent(ctx context.Context, queryer sqlReadWriter,
	parent domain.Operation) (domain.ServerID, domain.HostID, domain.HostID, uint64, error) {
	serverID, err := singleServerResource(parent.Resources)
	if err != nil {
		return "", 0, 0, 0, fmt.Errorf("%w: Native migration Server identity is invalid", ErrConflict)
	}
	live, liveErr := loadLiveMigrationSession(ctx, queryer, parent.ID)
	if liveErr == nil {
		if live.Session.State != domain.LiveMigrationUncertain || live.Session.ServerID != serverID {
			return "", 0, 0, 0, fmt.Errorf("%w: Live migration is not uncertain", ErrConflict)
		}
		return serverID, live.Session.SourceHostID, live.Session.DestinationHostID,
			live.Session.DestinationGeneration, nil
	}
	if !errors.Is(liveErr, ErrNotFound) {
		return "", 0, 0, 0, liveErr
	}
	cross, crossErr := loadCrossMigrationPlan(ctx, queryer, parent.ID)
	if crossErr == nil {
		if cross.Phase != CrossMigrationUncertain || cross.CurrentTarget.ServerID != serverID {
			return "", 0, 0, 0, fmt.Errorf("%w: cross-Provider migration is not uncertain", ErrConflict)
		}
		return serverID, cross.SourceHostID, cross.DestinationHostID,
			cross.DestinationGeneration, nil
	}
	if !errors.Is(crossErr, ErrNotFound) {
		return "", 0, 0, 0, crossErr
	}
	plan, err := loadNativeMigrationPlan(ctx, queryer, parent.ID)
	if err != nil {
		return "", 0, 0, 0, err
	}
	if plan.Phase != NativeMigrationUncertain || plan.CurrentTarget.ServerID != serverID {
		return "", 0, 0, 0, fmt.Errorf("%w: Native migration is not uncertain", ErrConflict)
	}
	return serverID, plan.SourceHostID, plan.DestinationHostID, plan.DestinationGeneration, nil
}

// NativeMigrationResolutionPlan returns the durable decision and parent facts.
func (s *Platform) NativeMigrationResolutionPlan(ctx context.Context,
	resolutionID domain.OperationID) (NativeMigrationResolutionPlan, error) {
	return loadNativeMigrationResolutionPlan(ctx, s.db, resolutionID)
}

func loadNativeMigrationResolutionPlan(ctx context.Context, queryer sqlReadWriter,
	resolutionID domain.OperationID) (NativeMigrationResolutionPlan, error) {
	operation, err := getPlatformOperation(ctx, queryer, resolutionID)
	if err != nil {
		return NativeMigrationResolutionPlan{}, err
	}
	var intent domain.NativeMigrationResolveIntent
	if operation.Type != domain.OperationTypeServerMigrateResolve || json.Unmarshal(operation.Input, &intent) != nil ||
		intent.MigrationOperationID == "" || intent.EndpointRecoverOperationID == "" ||
		intent.PolicyApplyOperationID == "" || intent.DiscardEndpointOperationID == "" ||
		(intent.Decision != domain.NativeMigrationKeepSource && intent.Decision != domain.NativeMigrationKeepDestination) {
		return NativeMigrationResolutionPlan{}, fmt.Errorf("stored Native migration resolution is invalid")
	}
	live, liveErr := loadLiveMigrationSession(ctx, queryer, intent.MigrationOperationID)
	if liveErr == nil {
		return NativeMigrationResolutionPlan{Operation: operation, Intent: intent, Live: &live}, nil
	}
	if !errors.Is(liveErr, ErrNotFound) {
		return NativeMigrationResolutionPlan{}, liveErr
	}
	cross, crossErr := loadCrossMigrationPlan(ctx, queryer, intent.MigrationOperationID)
	if crossErr == nil {
		return NativeMigrationResolutionPlan{Operation: operation, Intent: intent, Cross: &cross}, nil
	}
	if !errors.Is(crossErr, ErrNotFound) {
		return NativeMigrationResolutionPlan{}, crossErr
	}
	migration, err := loadNativeMigrationPlan(ctx, queryer, intent.MigrationOperationID)
	if err != nil {
		return NativeMigrationResolutionPlan{}, err
	}
	return NativeMigrationResolutionPlan{Operation: operation, Intent: intent, Migration: migration}, nil
}

// StartNativeMigrationResolution records dispatch before the first endpoint
// observation. All subsequent Node writes are independently idempotent.
func (s *Platform) StartNativeMigrationResolution(ctx context.Context,
	resolutionID domain.OperationID) (NativeMigrationResolutionPlan, error) {
	var plan NativeMigrationResolutionPlan
	err := s.Write(ctx, func(tx *PlatformTx) error {
		current, err := loadNativeMigrationResolutionPlan(ctx, tx.rw, resolutionID)
		if err != nil {
			return err
		}
		if current.Operation.State == domain.OperationStateQueued {
			if _, err := tx.StartOperation(ctx, resolutionID, "observing_endpoints"); err != nil {
				return err
			}
		} else if current.Operation.State != domain.OperationStateRunning {
			return fmt.Errorf("%w: Native migration resolution is not active", ErrConflict)
		}
		plan, err = loadNativeMigrationResolutionPlan(ctx, tx.rw, resolutionID)
		return err
	})
	return plan, err
}

// NativeMigrationObserveRequests builds exact, read-only probes for both
// incarnations. Manifests may be absent if the source stop response was lost.
func (s *Platform) NativeMigrationObserveRequests(ctx context.Context,
	parentID domain.OperationID) (nodeproto.NativeMigrationObserveRequest,
	nodeproto.NativeMigrationObserveRequest, error) {
	plan, err := s.NativeMigrationPlan(ctx, parentID)
	if err != nil {
		return nodeproto.NativeMigrationObserveRequest{}, nodeproto.NativeMigrationObserveRequest{}, err
	}
	volumes := plan.Volumes
	sourceRevision := ""
	if plan.SourceResult != nil {
		volumes = plan.SourceResult.Volumes
		sourceRevision = plan.SourceResult.ConfigurationDigest
	} else {
		operation, err := s.GetOperation(ctx, parentID)
		if err != nil {
			return nodeproto.NativeMigrationObserveRequest{}, nodeproto.NativeMigrationObserveRequest{}, err
		}
		var selected domain.MigrateServerIntent
		if json.Unmarshal(operation.Input, &selected) != nil {
			return nodeproto.NativeMigrationObserveRequest{}, nodeproto.NativeMigrationObserveRequest{},
				fmt.Errorf("stored Native migration selection is invalid")
		}
		sourceRevision = selected.ExpectedRevision
	}
	source := nodeproto.NativeMigrationObserveRequest{ParentOperationID: parentID,
		Role: nodeproto.DataTransferSource, Target: plan.CurrentTarget,
		Generation: plan.CurrentGeneration, ExpectedRevision: sourceRevision, Volumes: volumes}
	destination := nodeproto.NativeMigrationObserveRequest{ParentOperationID: parentID,
		Role: nodeproto.DataTransferDestination, Target: plan.DestinationTarget,
		Generation: plan.DestinationGeneration, ExpectedRevision: plan.DestinationRevision, Volumes: volumes}
	if source.Validate() != nil || destination.Validate() != nil {
		return nodeproto.NativeMigrationObserveRequest{}, nodeproto.NativeMigrationObserveRequest{},
			fmt.Errorf("stored Native migration observations are invalid")
	}
	return source, destination, nil
}

// MigrationSourceStartRequest freezes one explicit source rollback, including
// its NIC policy generation, for identical delivery after interruption.
func (s *Platform) MigrationSourceStartRequest(ctx context.Context,
	resolutionID domain.OperationID) (nodeproto.LifecycleRequest, error) {
	var request nodeproto.LifecycleRequest
	err := s.Write(ctx, func(tx *PlatformTx) error {
		plan, err := loadNativeMigrationResolutionPlan(ctx, tx.rw, resolutionID)
		if err != nil {
			return err
		}
		if plan.Intent.Decision != domain.NativeMigrationKeepSource || plan.Live != nil {
			return fmt.Errorf("%w: cold migration source rollback is unavailable", ErrConflict)
		}
		target, hostID, generation := plan.Migration.CurrentTarget, plan.Migration.SourceHostID, plan.Migration.CurrentGeneration
		if plan.Cross != nil {
			target, hostID, generation = plan.Cross.CurrentTarget, plan.Cross.SourceHostID, plan.Cross.CurrentGeneration
		}
		var stored string
		err = tx.rw.QueryRowContext(ctx, `SELECT request_json FROM migration_source_recoveries WHERE resolution_operation_id = ?`, resolutionID).Scan(&stored)
		if err == nil {
			if err := json.Unmarshal([]byte(stored), &request); err != nil {
				return err
			}
			digest, err := nodeproto.LifecycleInputDigest(nodeproto.MethodServerStart, request)
			if err != nil || digest != request.Operation.InputDigest || request.Operation.OperationID != plan.Intent.EndpointRecoverOperationID ||
				!request.Target.Equal(target) || request.Operation.BindingGeneration != generation ||
				target.Native != nil && request.MigrationRollbackID != plan.Intent.MigrationOperationID {
				return fmt.Errorf("stored migration source rollback is invalid")
			}
			return nil
		}
		if !errorsIsNoRows(err) {
			return err
		}
		request = nodeproto.LifecycleRequest{Operation: nodeproto.OperationMeta{
			OperationID: plan.Intent.EndpointRecoverOperationID, BindingGeneration: generation}, Target: target}
		if target.Native != nil {
			host, err := tx.GetHost(ctx, hostID)
			if err != nil {
				return err
			}
			policyGeneration, policies, err := tx.nativeNICPolicySnapshot(ctx, hostID, "", target.ServerID)
			if err != nil {
				return err
			}
			if len(policies) == 0 {
				return fmt.Errorf("%w: source Host has no canonical NIC policy", ErrConflict)
			}
			request.MigrationRollbackID = plan.Intent.MigrationOperationID
			request.NativePolicy = &nodeproto.NICPolicySnapshot{HostID: hostID, InstallationID: host.InstallationID,
				Generation: policyGeneration, Revision: "lifecycle_" + string(plan.Intent.EndpointRecoverOperationID), Policies: policies}
		}
		digest, err := nodeproto.LifecycleInputDigest(nodeproto.MethodServerStart, request)
		if err != nil {
			return err
		}
		request.Operation.InputDigest = digest
		raw, err := json.Marshal(request)
		if err != nil {
			return err
		}
		_, err = tx.rw.ExecContext(ctx, `INSERT INTO migration_source_recoveries
   (resolution_operation_id, parent_operation_id, request_json, created_at) VALUES (?, ?, ?, ?)`,
			resolutionID, plan.Intent.MigrationOperationID, string(raw), databaseTime(tx.now))
		return dbError(err)
	})
	return request, err
}

// NativeMigrationDestinationCleanupRequest deletes only the exact staged
// destination and the object identities reserved by the parent migration.
func (s *Platform) NativeMigrationDestinationCleanupRequest(ctx context.Context,
	parentID domain.OperationID, observed nodeproto.NativeMigrationEndpointResult) (nodeproto.NativeMigrationCleanupRequest, error) {
	plan, err := s.NativeMigrationPlan(ctx, parentID)
	if err != nil {
		return nodeproto.NativeMigrationCleanupRequest{}, err
	}
	if observed.Validate() != nil || observed.ParentOperationID != parentID ||
		!sameNativeMigrationTarget(observed.Target, plan.DestinationTarget) ||
		observed.Generation != plan.DestinationGeneration || observed.Power == domain.PowerStateRunning ||
		observed.Power == domain.PowerStatePaused {
		return nodeproto.NativeMigrationCleanupRequest{}, fmt.Errorf("%w: Native destination is not safe to clean", ErrConflict)
	}
	volumes := plan.Volumes
	if plan.SourceResult != nil {
		volumes = plan.SourceResult.Volumes
	}
	revision := observed.ConfigurationDigest
	if revision == "" {
		operation, getErr := s.GetOperation(ctx, parentID)
		if getErr != nil {
			return nodeproto.NativeMigrationCleanupRequest{}, getErr
		}
		var selected domain.MigrateServerIntent
		if json.Unmarshal(operation.Input, &selected) != nil {
			return nodeproto.NativeMigrationCleanupRequest{}, fmt.Errorf("stored Native migration selection is invalid")
		}
		revision = selected.ExpectedRevision
	}
	request := nodeproto.NativeMigrationCleanupRequest{Operation: nodeproto.OperationMeta{
		OperationID: plan.DestinationCleanupOperationID, BindingGeneration: plan.DestinationGeneration},
		ParentOperationID: parentID, Role: nodeproto.DataTransferDestination,
		Target: plan.DestinationTarget, Generation: plan.DestinationGeneration,
		ExpectedRevision: revision, Volumes: volumes}
	if plan.SourceResult != nil && plan.SourceResult.NVRAM != nil {
		value := plan.SourceResult.NVRAM.Destination
		request.NVRAM = &value
	} else {
		state, err := s.NativeConfigState(ctx, plan.CurrentTarget.ServerID)
		if err != nil {
			return nodeproto.NativeMigrationCleanupRequest{}, err
		}
		if state.Committed.Config.Firmware.Type == "uefi" {
			request.NVRAM = &nodeproto.NativeDataTransferObject{Kind: nodeproto.NativeDataTransferNVRAM,
				ObjectPath: "nvram", DomainUUID: plan.DestinationTarget.Native.DomainUUID}
		}
	}
	if plan.SourceResult != nil && plan.SourceResult.TPM != nil {
		value := plan.SourceResult.TPM.Destination
		request.TPM = &value
	}
	digest, err := nodeproto.NativeMigrationCleanupInputDigest(request)
	if err != nil {
		return nodeproto.NativeMigrationCleanupRequest{}, err
	}
	request.Operation.InputDigest = digest
	return request, nil
}

// AcceptResolvedNativeDestination returns an uncertain migration to the normal
// destination commit path after both endpoint observations prove that choice is safe.
func (s *Platform) AcceptResolvedNativeDestination(ctx context.Context,
	resolutionID domain.OperationID, source, destination nodeproto.NativeMigrationEndpointResult) (NativeMigrationPlan, error) {
	var migration NativeMigrationPlan
	err := s.Write(ctx, func(tx *PlatformTx) error {
		resolution, err := loadNativeMigrationResolutionPlan(ctx, tx.rw, resolutionID)
		if err != nil {
			return err
		}
		plan := resolution.Migration
		if resolution.Intent.Decision != domain.NativeMigrationKeepDestination ||
			resolution.Operation.State != domain.OperationStateRunning || plan.SourceResult == nil ||
			destination.Validate() != nil || destination.ParentOperationID != plan.OperationID ||
			!sameNativeMigrationTarget(destination.Target, plan.DestinationTarget) ||
			destination.Generation != plan.DestinationGeneration ||
			(destination.Outcome != nodeproto.NativeMigrationDestinationRunning ||
				destination.Power != domain.PowerStateRunning) &&
				(destination.Outcome != nodeproto.NativeMigrationDestinationStaged ||
					destination.Power != domain.PowerStateStopped) ||
			destination.ConfigurationDigest == "" ||
			source.Validate() != nil || source.ParentOperationID != plan.OperationID ||
			!sameNativeMigrationTarget(source.Target, plan.CurrentTarget) ||
			source.Generation != plan.CurrentGeneration || source.Power == domain.PowerStateRunning ||
			source.Power == domain.PowerStatePaused {
			return fmt.Errorf("%w: endpoint facts do not permit retaining the Native destination", ErrConflict)
		}
		current, err := tx.CurrentBinding(ctx, plan.CurrentTarget.ServerID)
		if err != nil {
			return err
		}
		next := NativeMigrationDestinationReady
		if current.Generation == plan.DestinationGeneration && current.Native != nil &&
			current.Native.DomainUUID == plan.DestinationTarget.Native.DomainUUID &&
			current.IncarnationID == plan.DestinationTarget.IncarnationID {
			next = NativeMigrationBindingSwitched
		} else if current.Generation != plan.CurrentGeneration || current.Native == nil ||
			current.Native.DomainUUID != plan.CurrentTarget.Native.DomainUUID ||
			current.IncarnationID != plan.CurrentTarget.IncarnationID {
			return fmt.Errorf("%w: Native migration Binding is neither exact endpoint", ErrConflict)
		}
		result, err := tx.rw.ExecContext(ctx, `UPDATE native_migrations SET phase = ?,
			outcome = ?, destination_revision = ?, error_code = '', updated_at = ?
			WHERE operation_id = ? AND phase = 'uncertain'`, next, destination.Outcome, destination.ConfigurationDigest,
			databaseTime(tx.now), plan.OperationID)
		if err != nil {
			return dbError(err)
		}
		if err := requireChanged(result); err != nil {
			return fmt.Errorf("%w: Native migration resolution raced another decision", ErrConflict)
		}
		if err := tx.RecordOperationProgress(ctx, plan.OperationID, string(next), ""); err != nil {
			return err
		}
		migration, err = loadNativeMigrationPlan(ctx, tx.rw, plan.OperationID)
		return err
	})
	return migration, err
}

func (tx *PlatformTx) releaseNativeMigrationTarget(ctx context.Context, operationID domain.OperationID) error {
	if err := tx.releaseRejectedBindingIntent(ctx, operationID); err != nil {
		return err
	}
	now := databaseTime(tx.now)
	if _, err := tx.rw.ExecContext(ctx, `UPDATE volumes SET lifecycle = 'released', binding_generation = 0, backend_object_id = '',
		deleted_at = ?, updated_at = ? WHERE operation_id = ? AND lifecycle IN ('reserved', 'uncertain')`, now, now, operationID); err != nil {
		return dbError(err)
	}
	_, err := tx.rw.ExecContext(ctx, `UPDATE backend_allocations SET state = 'released', updated_at = ?, released_at = ?
		WHERE operation_id = ? AND state IN ('reserved', 'uncertain')`, now, now, operationID)
	return dbError(err)
}

// ResolveNativeMigrationKeepSource releases only the target reservations after
// the destination cleanup and a fresh source-running proof.
func (s *Platform) ResolveNativeMigrationKeepSource(ctx context.Context,
	resolutionID domain.OperationID, source,
	destinationCleanup nodeproto.NativeMigrationEndpointResult) (domain.Operation, error) {
	var operation domain.Operation
	err := s.Write(ctx, func(tx *PlatformTx) error {
		resolution, err := loadNativeMigrationResolutionPlan(ctx, tx.rw, resolutionID)
		if err != nil {
			return err
		}
		plan := resolution.Migration
		if resolution.Intent.Decision != domain.NativeMigrationKeepSource ||
			resolution.Operation.State != domain.OperationStateRunning || plan.Phase != NativeMigrationUncertain ||
			source.Validate() != nil || source.ParentOperationID != plan.OperationID ||
			!sameNativeMigrationTarget(source.Target, plan.CurrentTarget) ||
			source.Generation != plan.CurrentGeneration || source.Outcome != nodeproto.NativeMigrationSourceCurrent ||
			source.Power != domain.PowerStateRunning || source.ConfigurationDigest == "" ||
			destinationCleanup.Validate() != nil || !destinationCleanup.Removed ||
			destinationCleanup.ParentOperationID != plan.OperationID ||
			!sameNativeMigrationTarget(destinationCleanup.Target, plan.DestinationTarget) ||
			destinationCleanup.Generation != plan.DestinationGeneration {
			return fmt.Errorf("%w: endpoint facts do not permit retaining the Native source", ErrConflict)
		}
		current, err := tx.CurrentBinding(ctx, plan.CurrentTarget.ServerID)
		if err != nil {
			return err
		}
		if current.Generation != plan.CurrentGeneration || current.Native == nil ||
			current.Native.DomainUUID != plan.CurrentTarget.Native.DomainUUID ||
			current.IncarnationID != plan.CurrentTarget.IncarnationID {
			return fmt.Errorf("%w: Native source Binding changed", ErrConflict)
		}
		now := databaseTime(tx.now)
		if err := tx.releaseNativeMigrationTarget(ctx, plan.OperationID); err != nil {
			return err
		}
		result, err := tx.rw.ExecContext(ctx, `UPDATE native_migrations SET phase = 'resolved',
			outcome = 'source_current', error_code = '', updated_at = ?
			WHERE operation_id = ? AND phase = 'uncertain'`, now, plan.OperationID)
		if err != nil {
			return dbError(err)
		}
		if err := requireChanged(result); err != nil {
			return fmt.Errorf("%w: Native migration resolution raced another decision", ErrConflict)
		}
		parent, err := tx.GetOperation(ctx, plan.OperationID)
		if err != nil {
			return err
		}
		if parent.State != domain.OperationStateUncertain {
			return fmt.Errorf("%w: Native migration parent is not uncertain", ErrConflict)
		}
		if _, err := tx.FinishOperation(ctx, parent.ID, parent.State, OperationFinish{
			State: domain.OperationStateFailed, Phase: string(NativeMigrationResolved), Reviewed: true,
			ErrorCode: "resolved_source_current", ErrorMessage: "Native migration retained the source endpoint",
		}); err != nil {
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
			Resource:    domain.ResourceRef{Kind: domain.ResourceKindServer, ID: string(plan.CurrentTarget.ServerID)},
			OperationID: resolutionID, HostID: plan.SourceHostID, ServerID: plan.CurrentTarget.ServerID,
			BindingGeneration: plan.CurrentGeneration, After: json.RawMessage(`{"outcome":"source_current"}`),
			Result: domain.AuditResolved})
		return err
	})
	return operation, err
}

// CompleteNativeMigrationResolution closes the separate human decision after
// the parent destination path has reached its own durable terminal fact.
func (s *Platform) CompleteNativeMigrationResolution(ctx context.Context,
	resolutionID domain.OperationID) (domain.Operation, error) {
	var operation domain.Operation
	err := s.Write(ctx, func(tx *PlatformTx) error {
		resolution, err := loadNativeMigrationResolutionPlan(ctx, tx.rw, resolutionID)
		if err != nil {
			return err
		}
		parent, err := tx.GetOperation(ctx, resolution.Intent.MigrationOperationID)
		if err != nil {
			return err
		}
		crossComplete := resolution.Cross != nil && resolution.Cross.Phase == CrossMigrationSourceRetained
		nativeComplete := resolution.Cross == nil && resolution.Migration.Phase == NativeMigrationSourceRetained
		if resolution.Intent.Decision != domain.NativeMigrationKeepDestination ||
			parent.State != domain.OperationStateSucceeded || !crossComplete && !nativeComplete {
			return fmt.Errorf("%w: retained Native destination is not complete", ErrConflict)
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
		serverID := resolution.Migration.CurrentTarget.ServerID
		hostID := resolution.Migration.DestinationHostID
		generation := resolution.Migration.DestinationGeneration
		providerID := domain.ProviderID("")
		if resolution.Cross != nil {
			serverID = resolution.Cross.CurrentTarget.ServerID
			hostID = resolution.Cross.DestinationHostID
			generation = resolution.Cross.DestinationGeneration
			providerID = resolution.Cross.DestinationProviderID
		}
		_, err = tx.appendAudit(ctx, AuditCreate{RequestID: "operation:" + string(resolutionID),
			Actor: resolution.Operation.Actor, Action: "server.migration.resolve",
			Resource:    domain.ResourceRef{Kind: domain.ResourceKindServer, ID: string(serverID)},
			OperationID: resolutionID, ProviderID: providerID, HostID: hostID,
			ServerID: serverID, BindingGeneration: generation,
			After: json.RawMessage(`{"outcome":"source_retained"}`), Result: domain.AuditResolved})
		return err
	})
	return operation, err
}

// FailNativeMigrationResolution records a conclusive unsafe decision attempt
// while leaving the parent migration uncertain and locked.
func (s *Platform) FailNativeMigrationResolution(ctx context.Context,
	resolutionID domain.OperationID, code string) (domain.Operation, error) {
	var operation domain.Operation
	err := s.Write(ctx, func(tx *PlatformTx) error {
		resolution, err := loadNativeMigrationResolutionPlan(ctx, tx.rw, resolutionID)
		if err != nil {
			return err
		}
		if code == "" || len(code) > 128 || resolution.Operation.State != domain.OperationStateRunning {
			return fmt.Errorf("%w: Native migration resolution failure is invalid", ErrInvalid)
		}
		if resolution.Live != nil && resolution.Live.Session.State != domain.LiveMigrationUncertain &&
			!resolution.Live.Session.State.Terminal() {
			if _, err := tx.rw.ExecContext(ctx, `UPDATE live_migration_sessions SET
				state = 'uncertain', outcome = ?, error_code = ?, updated_at = ?, finished_at = NULL
				WHERE operation_id = ? AND state = ?`, resolution.Live.Session.Outcome, code,
				databaseTime(tx.now), resolution.Live.Session.OperationID,
				resolution.Live.Session.State); err != nil {
				return dbError(err)
			}
		}
		operation, err = tx.FinishOperation(ctx, resolutionID, resolution.Operation.State,
			OperationFinish{State: domain.OperationStateFailed, Phase: "inconclusive",
				ErrorCode: code, ErrorMessage: "Endpoint facts do not permit the requested migration resolution"})
		return err
	})
	return operation, err
}
