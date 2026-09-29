package store

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/nodeproto"
)

// CrossMigrationObserveRequests builds read-only probes from the last durable
// coordinator facts. A destination probe exists only after the source result
// was committed, because no destination write can precede that fact.
func (s *Platform) CrossMigrationObserveRequests(ctx context.Context,
	operationID domain.OperationID) (nodeproto.CrossMigrationObserveRequest,
	*nodeproto.CrossMigrationObserveRequest, error) {
	plan, err := s.CrossMigrationPlan(ctx, operationID)
	if err != nil {
		return nodeproto.CrossMigrationObserveRequest{}, nil, err
	}
	if plan.DestinationTarget == nil {
		return nodeproto.CrossMigrationObserveRequest{}, nil,
			fmt.Errorf("%w: cross-Provider migration endpoint identity is unavailable", ErrConflict)
	}
	sourceRevision, err := s.crossMigrationSourceRevision(ctx, plan)
	if err != nil {
		return nodeproto.CrossMigrationObserveRequest{}, nil, err
	}
	disks := slices.Clone(plan.Disks)
	nvram := cloneCrossNVRAM(plan.NVRAM)
	if plan.SourceResult != nil {
		disks = slices.Clone(plan.SourceResult.Disks)
		nvram = cloneCrossNVRAM(plan.SourceResult.NVRAM)
	}
	source := nodeproto.CrossMigrationObserveRequest{ParentOperationID: operationID,
		Target: plan.CurrentTarget, Generation: plan.CurrentGeneration,
		Role: nodeproto.DataTransferSource, ExpectedRevision: sourceRevision,
		Disks: disks, NVRAM: nvram}
	if plan.SourceResult != nil {
		source.PVEVolumes = slices.Clone(plan.SourceResult.PVEVolumes)
	}
	if source.Validate() != nil {
		return nodeproto.CrossMigrationObserveRequest{}, nil,
			fmt.Errorf("stored cross-Provider source observation is invalid")
	}
	if plan.SourceResult == nil {
		return source, nil, nil
	}
	destination := &nodeproto.CrossMigrationObserveRequest{ParentOperationID: operationID,
		Target: *plan.DestinationTarget, Generation: plan.DestinationGeneration,
		Role: nodeproto.DataTransferDestination, ExpectedRevision: plan.DestinationRevision,
		Disks: slices.Clone(plan.SourceResult.Disks), NVRAM: cloneCrossNVRAM(plan.SourceResult.NVRAM)}
	if plan.PVEDestination != nil {
		destination.PVEStorage = plan.PVEDestination.Storage
	}
	if plan.NativeDestination != nil {
		provision, err := crossMigrationNativeProvision(plan)
		if err != nil {
			return nodeproto.CrossMigrationObserveRequest{}, nil, err
		}
		destination.NativeProvision = &provision
	}
	if destination.Validate() != nil {
		return nodeproto.CrossMigrationObserveRequest{}, nil,
			fmt.Errorf("stored cross-Provider destination observation is invalid")
	}
	return source, destination, nil
}

func (s *Platform) crossMigrationSourceRevision(ctx context.Context,
	plan CrossMigrationPlan) (string, error) {
	if plan.SourceResult != nil {
		return plan.SourceResult.SourceRevision, nil
	}
	operation, err := s.GetOperation(ctx, plan.OperationID)
	if err != nil {
		return "", err
	}
	var selected domain.MigrateServerIntent
	if json.Unmarshal(operation.Input, &selected) != nil || !validCrossMigrationRevision(selected.ExpectedRevision) {
		return "", fmt.Errorf("stored cross-Provider migration selection is invalid")
	}
	return selected.ExpectedRevision, nil
}

func crossMigrationNativeProvision(plan CrossMigrationPlan) (nodeproto.NativeProvisionRequest, error) {
	if plan.SourceResult == nil || plan.DestinationTarget == nil || plan.NativeDestination == nil {
		return nodeproto.NativeProvisionRequest{},
			fmt.Errorf("stored Native cross-Provider observation contract is unavailable")
	}
	request := nodeproto.CrossMigrationDestinationRequest{
		Operation: nodeproto.OperationMeta{OperationID: plan.DestinationActivateOperationID, BindingGeneration: plan.DestinationGeneration},
		Source:    *plan.SourceResult, Native: plan.NativeDestination,
	}
	return request.NativeProvision()
}

// CrossMigrationDestinationCleanupRequest removes only an observed stopped
// replacement and the operation-owned destination objects.
func (s *Platform) CrossMigrationDestinationCleanupRequest(ctx context.Context,
	resolutionID domain.OperationID, observed nodeproto.CrossMigrationEndpointResult) (
	nodeproto.CrossMigrationCleanupRequest, error) {
	resolution, err := s.NativeMigrationResolutionPlan(ctx, resolutionID)
	if err != nil {
		return nodeproto.CrossMigrationCleanupRequest{}, err
	}
	if resolution.Cross == nil || resolution.Intent.Decision != domain.NativeMigrationKeepSource {
		return nodeproto.CrossMigrationCleanupRequest{},
			fmt.Errorf("%w: cross-Provider destination cleanup is unavailable", ErrConflict)
	}
	plan := *resolution.Cross
	if plan.SourceResult == nil || plan.DestinationTarget == nil || observed.Validate() != nil ||
		!observed.Staged || !sameCrossMigrationTarget(observed.Target, *plan.DestinationTarget) ||
		observed.Generation != plan.DestinationGeneration {
		return nodeproto.CrossMigrationCleanupRequest{},
			fmt.Errorf("%w: cross-Provider destination is not safe to clean", ErrConflict)
	}
	revision := observed.ConfigurationDigest
	if revision == "" {
		revision = plan.SourceResult.SourceRevision
	}
	request := nodeproto.CrossMigrationCleanupRequest{Operation: nodeproto.OperationMeta{
		OperationID:       resolution.Intent.DiscardEndpointOperationID,
		BindingGeneration: plan.DestinationGeneration},
		ParentOperationID: plan.OperationID, Target: *plan.DestinationTarget,
		Generation: plan.DestinationGeneration, Role: nodeproto.DataTransferDestination,
		ExpectedRevision: revision, Disks: slices.Clone(plan.SourceResult.Disks),
		NVRAM: cloneCrossNVRAM(plan.SourceResult.NVRAM)}
	if plan.PVEDestination != nil {
		request.PVEStorage = plan.PVEDestination.Storage
	}
	if plan.NativeDestination != nil {
		request.NativeVolumes, err = crossMigrationDestinationVolumes(plan)
		if err != nil {
			return nodeproto.CrossMigrationCleanupRequest{}, err
		}
	}
	digest, err := nodeproto.CrossMigrationCleanupInputDigest(request)
	if err != nil {
		return nodeproto.CrossMigrationCleanupRequest{}, err
	}
	request.Operation.InputDigest = digest
	return request, nil
}

func crossMigrationDestinationVolumes(plan CrossMigrationPlan) ([]nodeproto.NativeManagedVolumeTarget, error) {
	if plan.NativeDestination == nil || plan.SourceResult == nil {
		return nil, fmt.Errorf("stored Native destination Volume set is unavailable")
	}
	volumes := make([]nodeproto.NativeManagedVolumeTarget, 0, len(plan.SourceResult.Disks)+1)
	for _, disk := range plan.SourceResult.Disks {
		if disk.NativeDestination == nil {
			return nil, fmt.Errorf("stored Native destination Volume is absent")
		}
		volume := *disk.NativeDestination
		volumes = append(volumes, nodeproto.NativeManagedVolumeTarget{VolumeID: volume.VolumeID,
			OwnershipToken: volume.OwnershipToken, Role: disk.Role, DeviceIndex: disk.DeviceIndex,
			Location: volume.Location, ObjectPath: volume.ObjectPath, Format: volume.Format})
	}
	cloud := plan.NativeDestination.CloudInitVolume
	volumes = append(volumes, nodeproto.NativeManagedVolumeTarget{VolumeID: cloud.VolumeID,
		OwnershipToken: cloud.OwnershipToken, Role: "cloud_init", DeviceIndex: 32,
		Location: cloud.Location, ObjectPath: cloud.ObjectPath, Format: cloud.Format})
	for _, volume := range volumes {
		if volume.Validate() != nil {
			return nil, fmt.Errorf("stored Native destination cleanup Volume is invalid")
		}
	}
	return volumes, nil
}

// AcceptResolvedCrossDestination re-enters the destination commit path after
// both endpoints and the replacement's full Provider readback are proved.
func (s *Platform) AcceptResolvedCrossDestination(ctx context.Context,
	resolutionID domain.OperationID, source,
	destination nodeproto.CrossMigrationEndpointResult) (CrossMigrationPlan, error) {
	var migration CrossMigrationPlan
	err := s.Write(ctx, func(tx *PlatformTx) error {
		resolution, err := loadNativeMigrationResolutionPlan(ctx, tx.rw, resolutionID)
		if err != nil {
			return err
		}
		if resolution.Cross == nil {
			return fmt.Errorf("%w: cross-Provider migration resolution is unavailable", ErrConflict)
		}
		plan := *resolution.Cross
		if resolution.Intent.Decision != domain.NativeMigrationKeepDestination ||
			resolution.Operation.State != domain.OperationStateRunning || plan.Phase != CrossMigrationUncertain ||
			plan.SourceResult == nil || plan.DestinationTarget == nil ||
			source.Validate() != nil || source.ParentOperationID != plan.OperationID ||
			!sameCrossMigrationTarget(source.Target, plan.CurrentTarget) ||
			source.Generation != plan.CurrentGeneration || source.Running ||
			destination.Validate() != nil || destination.ParentOperationID != plan.OperationID ||
			!sameCrossMigrationTarget(destination.Target, *plan.DestinationTarget) ||
			destination.Generation != plan.DestinationGeneration ||
			(!destination.Running && !destination.Staged) ||
			destination.ConfigurationDigest == "" ||
			plan.DestinationRevision != "" && destination.ConfigurationDigest != plan.DestinationRevision ||
			destination.Target.Native != nil && (destination.NativeProvision == nil ||
				destination.NativeProvision.Validate() != nil) ||
			destination.Target.PVE != nil && (destination.PVEProvision == nil ||
				destination.PVEProvision.Validate() != nil) {
			return fmt.Errorf("%w: endpoint facts do not permit retaining the cross-Provider destination", ErrConflict)
		}
		current, err := tx.CurrentBinding(ctx, plan.CurrentTarget.ServerID)
		if err != nil {
			return err
		}
		next := CrossMigrationDestinationReady
		currentTarget := crossMigrationServerTarget(current)
		if current.Generation == plan.DestinationGeneration &&
			sameCrossMigrationTarget(currentTarget, *plan.DestinationTarget) {
			next = CrossMigrationMeterStarting
		} else if current.Generation != plan.CurrentGeneration ||
			!sameCrossMigrationTarget(currentTarget, plan.CurrentTarget) {
			return fmt.Errorf("%w: cross-Provider Binding is neither exact endpoint", ErrConflict)
		}
		raw, err := json.Marshal(destination)
		if err != nil {
			return err
		}
		outcome := endpointOutcome(destination)
		updated, err := tx.rw.ExecContext(ctx, `UPDATE cross_provider_migrations SET
			phase = ?, outcome = ?, destination_result_json = ?,
			destination_revision = CASE WHEN destination_revision = '' THEN ? ELSE destination_revision END,
			error_code = '', updated_at = ?
			WHERE operation_id = ? AND phase = 'uncertain'`, next, outcome, string(raw),
			destination.ConfigurationDigest, databaseTime(tx.now), plan.OperationID)
		if err != nil {
			return dbError(err)
		}
		if err := requireChanged(updated); err != nil {
			return fmt.Errorf("%w: cross-Provider migration resolution raced another decision", ErrConflict)
		}
		if err := tx.RecordOperationProgress(ctx, plan.OperationID, string(next), ""); err != nil {
			return err
		}
		migration, err = loadCrossMigrationPlan(ctx, tx.rw, plan.OperationID)
		return err
	})
	return migration, err
}

// ResolveCrossMigrationKeepSource releases the replacement reservations only
// after destination removal and a fresh running proof for the original VM.
func (s *Platform) ResolveCrossMigrationKeepSource(ctx context.Context,
	resolutionID domain.OperationID, source,
	destination nodeproto.CrossMigrationEndpointResult) (domain.Operation, error) {
	var operation domain.Operation
	err := s.Write(ctx, func(tx *PlatformTx) error {
		resolution, err := loadNativeMigrationResolutionPlan(ctx, tx.rw, resolutionID)
		if err != nil {
			return err
		}
		if resolution.Cross == nil {
			return fmt.Errorf("%w: cross-Provider migration resolution is unavailable", ErrConflict)
		}
		plan := *resolution.Cross
		if resolution.Intent.Decision != domain.NativeMigrationKeepSource ||
			resolution.Operation.State != domain.OperationStateRunning || plan.Phase != CrossMigrationUncertain ||
			plan.DestinationTarget == nil || source.Validate() != nil || !source.Running ||
			source.ParentOperationID != plan.OperationID ||
			!sameCrossMigrationTarget(source.Target, plan.CurrentTarget) ||
			source.Generation != plan.CurrentGeneration || source.ConfigurationDigest == "" ||
			destination.Validate() != nil || !destination.Removed ||
			destination.ParentOperationID != plan.OperationID ||
			!sameCrossMigrationTarget(destination.Target, *plan.DestinationTarget) ||
			destination.Generation != plan.DestinationGeneration {
			return fmt.Errorf("%w: endpoint facts do not permit retaining the cross-Provider source", ErrConflict)
		}
		current, err := tx.CurrentBinding(ctx, plan.CurrentTarget.ServerID)
		if err != nil {
			return err
		}
		if current.Generation != plan.CurrentGeneration ||
			!sameCrossMigrationTarget(crossMigrationServerTarget(current), plan.CurrentTarget) {
			return fmt.Errorf("%w: cross-Provider source Binding changed", ErrConflict)
		}
		now := databaseTime(tx.now)
		if err := tx.releaseIPv4BlockReservationOperation(ctx, plan.OperationID, now); err != nil {
			return err
		}
		updates := []struct {
			query string
			args  []any
		}{
			{`UPDATE ip_assignments SET lifecycle = 'released', released_at = ?
				WHERE reservation_operation_id = ? AND lifecycle = 'reserved'`, []any{now, plan.OperationID}},
			{`UPDATE resource_reservations SET state = 'released', updated_at = ?, released_at = ?
				WHERE operation_id = ? AND host_id = ? AND state IN ('reserved', 'uncertain')`,
				[]any{now, now, plan.OperationID, plan.DestinationHostID}},
			{`UPDATE nic_placements SET state = 'released', released_at = ?
				WHERE operation_id = ? AND binding_generation = ? AND state IN ('reserved', 'uncertain')`,
				[]any{now, plan.OperationID, plan.DestinationGeneration}},
			{`UPDATE volumes SET lifecycle = 'released', binding_generation = 0,
				backend_object_id = '', deleted_at = ?, updated_at = ?
				WHERE operation_id = ? AND lifecycle IN ('reserved', 'uncertain')`,
				[]any{now, now, plan.OperationID}},
			{`UPDATE binding_intents SET state = 'released', updated_at = ?, released_at = ?
				WHERE operation_id = ? AND state IN ('reserved', 'uncertain')`,
				[]any{now, now, plan.OperationID}},
			{`UPDATE backend_allocations SET state = 'released', updated_at = ?, released_at = ?
				WHERE operation_id = ? AND state IN ('reserved', 'uncertain')`,
				[]any{now, now, plan.OperationID}},
		}
		for _, update := range updates {
			if _, err := tx.rw.ExecContext(ctx, update.query, update.args...); err != nil {
				return dbError(err)
			}
		}
		if err := tx.releasePVEAllocator(ctx, plan.OperationID); err != nil {
			return err
		}
		updated, err := tx.rw.ExecContext(ctx, `UPDATE cross_provider_migrations SET
			phase = 'resolved', outcome = 'source_current', error_code = '', updated_at = ?
			WHERE operation_id = ? AND phase = 'uncertain'`, now, plan.OperationID)
		if err != nil {
			return dbError(err)
		}
		if err := requireChanged(updated); err != nil {
			return fmt.Errorf("%w: cross-Provider migration resolution raced another decision", ErrConflict)
		}
		parent, err := tx.GetOperation(ctx, plan.OperationID)
		if err != nil {
			return err
		}
		if parent.State != domain.OperationStateUncertain {
			return fmt.Errorf("%w: cross-Provider migration parent is not uncertain", ErrConflict)
		}
		if _, err := tx.FinishOperation(ctx, parent.ID, parent.State, OperationFinish{
			State: domain.OperationStateFailed, Phase: string(CrossMigrationResolved), Reviewed: true,
			ErrorCode:    "resolved_source_current",
			ErrorMessage: "Cross-Provider migration retained the source endpoint"}); err != nil {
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
			OperationID: resolutionID, ProviderID: plan.SourceProviderID, HostID: plan.SourceHostID,
			ServerID: plan.CurrentTarget.ServerID, BindingGeneration: plan.CurrentGeneration,
			After:  json.RawMessage(`{"outcome":"source_current","migration":"cross_provider"}`),
			Result: domain.AuditResolved})
		return err
	})
	return operation, err
}
