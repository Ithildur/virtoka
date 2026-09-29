package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"time"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/nodeproto"
)

const liveMigrationLifetime = 6 * time.Hour

// LiveMigrationRecord combines the public coordinator fact with its immutable
// Node plan. Ephemeral libvirt protocol material is intentionally absent.
type LiveMigrationRecord struct {
	Session domain.LiveMigrationSession
	Plan    nodeproto.LiveMigrationPlan
	Media   []NativeMigrationMediaPlan
}

type liveMigrationLocation struct {
	nativeMigrationLocation
	Qualification domain.StorageQualification
}

func (tx *PlatformTx) createLiveMigrationIntent(ctx context.Context, input domain.OperationCreate,
	selected domain.MigrateServerIntent, base nativeMigrationBase,
	capacityFreshAfter time.Time) (domain.Operation, bool, error) {
	if selected.Mode != domain.MigrationHybrid {
		return domain.Operation{}, false, fmt.Errorf("%w: retained-source migration requires hybrid mode", ErrInvalid)
	}
	if err := tx.requireNativeLiveMigrationCapability(ctx, base.Current.HostID,
		selected.TargetHostID, capacityFreshAfter); err != nil {
		return domain.Operation{}, false, err
	}
	location, err := tx.liveMigrationLocation(ctx, base,
		selected.TargetHostID, capacityFreshAfter)
	if err != nil {
		return domain.Operation{}, false, err
	}
	volumes, err := tx.planLiveMigrationVolumes(ctx, base, location)
	if err != nil {
		return domain.Operation{}, false, err
	}
	abiDigest, err := base.Config.Committed.Config.MigrationABIDigest()
	if err != nil {
		return domain.Operation{}, false, err
	}
	operation, reused, err := tx.reserveNativeMigration(ctx, input, base, selected.TargetHostID,
		location.ID, base.Current.IncarnationID, capacityFreshAfter)
	if err != nil || reused {
		return operation, reused, err
	}
	nics, err := tx.nativeMigrationNICs(ctx, base.Current.Generation, operation.ID, base.Placements)
	if err != nil {
		return domain.Operation{}, false, err
	}
	phaseOperations := nodeproto.LiveMigrationPhaseOperations{}
	phaseIDs := []*domain.OperationID{&phaseOperations.ArtifactStage, &phaseOperations.SourceBegin,
		&phaseOperations.DestinationPrepare, &phaseOperations.SourcePerform,
		&phaseOperations.DestinationFinish, &phaseOperations.SourceConfirm,
		&phaseOperations.PolicyApply, &phaseOperations.DestinationResume}
	for _, target := range phaseIDs {
		value, err := newID("operation")
		if err != nil {
			return domain.Operation{}, false, err
		}
		*target = domain.OperationID(value)
	}
	sessionID, err := newID("live-migration")
	if err != nil {
		return domain.Operation{}, false, err
	}
	expiresAt := tx.now.Add(liveMigrationLifetime)
	target := nodeproto.ServerTarget{ServerID: base.ServerID,
		IncarnationID: base.Current.IncarnationID,
		Native:        &domain.NativeBindingRef{DomainUUID: base.Current.Native.DomainUUID}}
	media := make([]nodeproto.NativeMigrationMedia, len(base.Media))
	for index := range base.Media {
		media[index] = base.Media[index].Media
	}
	plan := nodeproto.LiveMigrationPlan{
		SessionID: domain.LiveMigrationSessionID(sessionID), OperationID: operation.ID,
		Mode: selected.Mode, SourceHostID: base.Current.HostID,
		DestinationHostID: selected.TargetHostID, Target: target,
		SourceGeneration: base.Current.Generation, DestinationGeneration: input.BindingGeneration,
		ExpectedRevision: selected.ExpectedRevision, ABIDigest: abiDigest,
		ProviderArtifactSetDigest: base.ArtifactSetDigest,
		Configuration:             base.Config.Committed.Config, Volumes: volumes, NICs: nics,
		Media: media, Operations: phaseOperations, ExpiresAt: expiresAt,
	}
	session := domain.LiveMigrationSession{
		ID: plan.SessionID, OperationID: operation.ID, ServerID: base.ServerID,
		ProviderID: base.Current.ProviderID, SourceHostID: base.Current.HostID,
		DestinationHostID: selected.TargetHostID, SourceGeneration: base.Current.Generation,
		DestinationGeneration: input.BindingGeneration, IncarnationID: base.Current.IncarnationID,
		DomainUUID: base.Current.Native.DomainUUID, Mode: selected.Mode,
		ExpectedRevision: selected.ExpectedRevision, ABIDigest: abiDigest,
		State: domain.LiveMigrationReserved, Outcome: domain.LiveMigrationOutcomeSourceCurrent,
		CreatedAt: tx.now, ExpiresAt: expiresAt, UpdatedAt: tx.now,
	}
	if err := tx.insertLiveMigrationSession(ctx, session, plan, base.Media); err != nil {
		return domain.Operation{}, false, fmt.Errorf("store LiveMigrationSession: %w", err)
	}
	for _, volume := range volumes {
		if _, err := tx.rw.ExecContext(ctx, `INSERT INTO live_migration_volume_targets (
			session_id, volume_id, source_location_id, source_object_path,
			destination_location_id, destination_object_path, role, device_index,
			format, size_bytes
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, session.ID, volume.VolumeID,
			volume.Source.Location.LocationID, volume.Source.ObjectPath,
			volume.Destination.Location.LocationID, volume.Destination.ObjectPath,
			volume.Role, volume.DeviceIndex, volume.Format, dbBytes(volume.SizeBytes)); err != nil {
			return domain.Operation{}, false, fmt.Errorf("reserve live migration Volume target: %w", dbError(err))
		}
	}
	detail, _ := json.Marshal(map[string]any{"session_id": session.ID, "mode": session.Mode,
		"source_host_id": session.SourceHostID, "destination_host_id": session.DestinationHostID,
		"generation": session.DestinationGeneration})
	if err := tx.AppendOperationStep(ctx, operation.ID, "live_migration_reserved", "succeeded", detail); err != nil {
		return domain.Operation{}, false, err
	}
	return operation, false, nil
}

func (tx *PlatformTx) requireNativeLiveMigrationCapability(ctx context.Context, sourceHostID,
	destinationHostID domain.HostID, freshAfter time.Time) error {
	var supported bool
	err := tx.rw.QueryRowContext(ctx, `SELECT bool_and(live_migration AND 'tcp' = ANY(migration_transports)
		AND observed_at BETWEEN ? AND ?)
		FROM native_host_facts WHERE host_id IN (?, ?)
		HAVING COUNT(*) = 2`, freshAfter, tx.now.Add(time.Minute), sourceHostID, destinationHostID).Scan(&supported)
	if err != nil {
		return err
	}
	if !supported {
		return fmt.Errorf("capability_missing: Native Host does not have a fresh live TCP migration capability")
	}
	return nil
}

func (tx *PlatformTx) liveMigrationLocation(ctx context.Context, base nativeMigrationBase,
	destinationHostID domain.HostID,
	freshAfter time.Time) (liveMigrationLocation, error) {
	rows, err := tx.rw.QueryContext(ctx, `SELECT id, root_path, mount_identity,
		qualification_json, observed_at FROM storage_locations
		WHERE provider_id = ? AND host_id = ? AND active = TRUE AND lifecycle = 'active'
		ORDER BY capacity_bytes DESC, id`, base.TargetProviderID, destinationHostID)
	if err != nil {
		return liveMigrationLocation{}, err
	}
	var candidates []liveMigrationLocation
	for rows.Next() {
		var location liveMigrationLocation
		var qualificationRaw string
		var observedRaw time.Time
		if err := rows.Scan(&location.ID, &location.RootPath, &location.MountIdentity,
			&qualificationRaw, &observedRaw); err != nil {
			_ = rows.Close()
			return liveMigrationLocation{}, err
		}
		observedAt, err := readTime(observedRaw)
		if err != nil {
			_ = rows.Close()
			return liveMigrationLocation{}, err
		}
		if json.Unmarshal([]byte(qualificationRaw), &location.Qualification) != nil ||
			location.Qualification.Validate() != nil {
			_ = rows.Close()
			return liveMigrationLocation{}, fmt.Errorf("stored Native storage qualification is invalid")
		}
		if observedAt.Before(freshAfter) || observedAt.After(tx.now.Add(time.Minute)) {
			continue
		}
		candidates = append(candidates, location)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return liveMigrationLocation{}, err
	}
	if err := rows.Close(); err != nil {
		return liveMigrationLocation{}, err
	}
	for _, location := range candidates {
		if slices.ContainsFunc(base.SourceVolumes, func(volume nodeproto.NativeMigrationVolume) bool {
			return volume.Source.Location.MountIdentity == location.MountIdentity
		}) {
			continue
		}
		if err := tx.requireStorageCapacity(ctx,
			domain.StorageRef{LocationID: location.ID}, base.RequiredStorage); err != nil {
			if errors.Is(err, ErrConflict) {
				continue
			}
			return liveMigrationLocation{}, err
		}
		return location, nil
	}
	return liveMigrationLocation{}, fmt.Errorf("capability_missing: target Host has no qualified non-shared migration storage")
}

func (tx *PlatformTx) planLiveMigrationVolumes(ctx context.Context, base nativeMigrationBase,
	location liveMigrationLocation) ([]nodeproto.LiveMigrationVolume, error) {
	attachments := make(map[string]domain.NativeDiskAttachment, len(base.Config.Committed.Config.Disks))
	for _, attachment := range base.Config.Committed.Config.Disks {
		attachments[attachment.VolumeID] = attachment
	}
	result := make([]nodeproto.LiveMigrationVolume, 0, len(base.SourceVolumes))
	for _, source := range base.SourceVolumes {
		attachment, attached := attachments[source.SourceVolumeID]
		if !attached {
			return nil, fmt.Errorf("%w: Live migration storage mapping is incomplete", ErrConflict)
		}
		policy := domain.NativeDiskPolicy{Cache: attachment.Cache, IO: attachment.IO,
			Discard: attachment.Discard}
		if !location.Qualification.SupportsDiskPolicy(policy) {
			return nil, fmt.Errorf("capability_missing: target storage does not support the pinned disk policy")
		}
		destination := nodeproto.NativeDataTransferObject{Kind: nodeproto.NativeDataTransferVolume,
			Location: &nodeproto.NativeStorageTarget{LocationID: location.ID,
				RootPath: location.RootPath, MountIdentity: location.MountIdentity},
			ObjectPath: source.Source.ObjectPath}
		var conflicts int
		if err := tx.rw.QueryRowContext(ctx, `SELECT
			(SELECT COUNT(*) FROM volumes WHERE storage_location_id = ? AND object_path = ?
			  AND lifecycle <> 'deleted') +
			(SELECT COUNT(*) FROM live_migration_volume_targets target
			  JOIN live_migration_sessions session ON session.id = target.session_id
			  WHERE target.destination_location_id = ? AND target.destination_object_path = ?
			    AND session.state NOT IN ('succeeded', 'failed', 'resolved'))`,
			location.ID, source.Source.ObjectPath, location.ID, source.Source.ObjectPath).Scan(&conflicts); err != nil {
			return nil, err
		}
		if conflicts != 0 {
			return nil, fmt.Errorf("%w: Live migration destination object is already reserved", ErrConflict)
		}
		result = append(result, nodeproto.LiveMigrationVolume{VolumeID: source.SourceVolumeID,
			Role: source.Role, DeviceIndex: source.DeviceIndex,
			Format: source.DestinationVolume.Format, SizeBytes: source.DestinationVolume.SizeBytes,
			Source: source.Source, Destination: destination})
	}
	return result, nil
}

func (tx *PlatformTx) insertLiveMigrationSession(ctx context.Context,
	session domain.LiveMigrationSession, plan nodeproto.LiveMigrationPlan,
	media []NativeMigrationMediaPlan) error {
	if session.ID == "" || session.OperationID == "" || session.ServerID == "" ||
		session.ProviderID == "" || session.SourceHostID <= 0 || session.DestinationHostID <= 0 ||
		session.SourceHostID == session.DestinationHostID || session.SourceGeneration == 0 ||
		session.DestinationGeneration != session.SourceGeneration+1 || session.IncarnationID == "" ||
		!validUUIDText(session.DomainUUID) ||
		session.Mode != domain.MigrationHybrid ||
		!validDigest(session.ExpectedRevision) || !validDigest(session.ABIDigest) ||
		session.AuthorizationDigest != "" || session.State != domain.LiveMigrationReserved ||
		session.Outcome != domain.LiveMigrationOutcomeSourceCurrent || session.ErrorCode != "" ||
		session.CreatedAt.IsZero() || !session.ExpiresAt.After(session.CreatedAt) ||
		!session.UpdatedAt.Equal(session.CreatedAt) || session.FinishedAt != nil ||
		plan.Validate() != nil || plan.SessionID != session.ID || plan.OperationID != session.OperationID ||
		plan.Mode != session.Mode || plan.SourceHostID != session.SourceHostID ||
		plan.DestinationHostID != session.DestinationHostID ||
		plan.Target.ServerID != session.ServerID || plan.Target.IncarnationID != session.IncarnationID ||
		plan.Target.Native == nil || plan.Target.Native.DomainUUID != session.DomainUUID ||
		plan.SourceGeneration != session.SourceGeneration ||
		plan.DestinationGeneration != session.DestinationGeneration ||
		plan.ExpectedRevision != session.ExpectedRevision || plan.ABIDigest != session.ABIDigest ||
		!plan.ExpiresAt.Equal(session.ExpiresAt) {
		return fmt.Errorf("%w: LiveMigrationSession is invalid", ErrInvalid)
	}
	raw, err := json.Marshal(plan)
	if err != nil {
		return err
	}
	mediaRaw, err := json.Marshal(media)
	if media == nil {
		mediaRaw = []byte("[]")
	}
	if err != nil {
		return err
	}
	_, err = tx.rw.ExecContext(ctx, `INSERT INTO live_migration_sessions (
		id, operation_id, server_id, provider_id, source_host_id, destination_host_id,
		source_generation, destination_generation, incarnation_id, domain_uuid, mode,
		expected_revision, abi_digest, plan_json, media_plan_json, state, outcome,
		created_at, expires_at, updated_at
	) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 'reserved', 'source_current', ?, ?, ?)`,
		session.ID, session.OperationID, session.ServerID, session.ProviderID,
		session.SourceHostID, session.DestinationHostID, session.SourceGeneration,
		session.DestinationGeneration, session.IncarnationID, session.DomainUUID,
		session.Mode, session.ExpectedRevision, session.ABIDigest, string(raw), string(mediaRaw),
		databaseTime(session.CreatedAt), databaseTime(session.ExpiresAt), databaseTime(session.UpdatedAt))
	return dbError(err)
}

// LiveMigrationSession reads one operation-owned session and validates every
// persisted identity relationship before returning it to the dispatcher.
func (s *Platform) LiveMigrationSession(ctx context.Context,
	operationID domain.OperationID) (LiveMigrationRecord, error) {
	return loadLiveMigrationSession(ctx, s.db, operationID)
}

func loadLiveMigrationSession(ctx context.Context, queryer sqlQueryer,
	operationID domain.OperationID) (LiveMigrationRecord, error) {
	var record LiveMigrationRecord
	var rawPlan, rawMedia string
	var createdRaw, expiresRaw, updatedRaw time.Time
	var finishedRaw sql.NullTime
	if err := queryer.QueryRowContext(ctx, `SELECT id, operation_id, server_id, provider_id,
		source_host_id, destination_host_id, source_generation, destination_generation,
		incarnation_id, domain_uuid, mode, expected_revision, abi_digest,
		authorization_digest, state, outcome, error_code, plan_json, media_plan_json,
		created_at, expires_at, updated_at, finished_at
		FROM live_migration_sessions WHERE operation_id = ?`, operationID).Scan(
		&record.Session.ID, &record.Session.OperationID, &record.Session.ServerID,
		&record.Session.ProviderID, &record.Session.SourceHostID,
		&record.Session.DestinationHostID, &record.Session.SourceGeneration,
		&record.Session.DestinationGeneration, &record.Session.IncarnationID,
		&record.Session.DomainUUID, &record.Session.Mode, &record.Session.ExpectedRevision,
		&record.Session.ABIDigest, &record.Session.AuthorizationDigest,
		&record.Session.State, &record.Session.Outcome, &record.Session.ErrorCode, &rawPlan, &rawMedia,
		&createdRaw, &expiresRaw, &updatedRaw, &finishedRaw); err != nil {
		if errorsIsNoRows(err) {
			return LiveMigrationRecord{}, ErrNotFound
		}
		return LiveMigrationRecord{}, err
	}
	var err error
	record.Session.CreatedAt, err = readTime(createdRaw)
	if err == nil {
		record.Session.ExpiresAt, err = readTime(expiresRaw)
	}
	if err == nil {
		record.Session.UpdatedAt, err = readTime(updatedRaw)
	}
	if err == nil {
		record.Session.FinishedAt, err = timePtr(finishedRaw)
	}
	if err != nil {
		return LiveMigrationRecord{}, err
	}
	if json.Unmarshal([]byte(rawPlan), &record.Plan) != nil ||
		json.Unmarshal([]byte(rawMedia), &record.Media) != nil ||
		record.Plan.Validate() != nil || record.Plan.SessionID != record.Session.ID ||
		record.Plan.OperationID != record.Session.OperationID ||
		record.Plan.Target.ServerID != record.Session.ServerID || record.Plan.Target.Native == nil ||
		record.Plan.Target.IncarnationID != record.Session.IncarnationID ||
		record.Plan.Target.Native.DomainUUID != record.Session.DomainUUID ||
		record.Plan.Mode != record.Session.Mode ||
		record.Plan.SourceHostID != record.Session.SourceHostID ||
		record.Plan.DestinationHostID != record.Session.DestinationHostID ||
		record.Plan.SourceGeneration != record.Session.SourceGeneration ||
		record.Plan.DestinationGeneration != record.Session.DestinationGeneration ||
		record.Plan.ExpectedRevision != record.Session.ExpectedRevision ||
		record.Plan.ABIDigest != record.Session.ABIDigest ||
		!record.Plan.ExpiresAt.Equal(record.Session.ExpiresAt) ||
		record.Session.State.Terminal() != (record.Session.FinishedAt != nil) ||
		!validLiveMigrationMediaPlan(record.Plan.Media, record.Media) {
		return LiveMigrationRecord{}, fmt.Errorf("stored LiveMigrationSession is invalid")
	}
	return record, nil
}

func validLiveMigrationMediaPlan(wire []nodeproto.NativeMigrationMedia,
	media []NativeMigrationMediaPlan) bool {
	if len(wire) != len(media) {
		return false
	}
	for index := range media {
		item := media[index]
		if !validOpaqueID(item.SourceAssignmentID) ||
			!validOpaqueID(item.DestinationAssignmentID) ||
			!validOpaqueID(item.SourceImageCopyID) ||
			!validOpaqueID(item.DestinationImageCopyID) ||
			item.Media.Validate() != nil || !reflect.DeepEqual(wire[index], item.Media) {
			return false
		}
	}
	return true
}

// StartLiveMigration commits the authorized endpoints and starts the parent
// together, after both Nodes have passed preflight and before libvirt begins.
func (s *Platform) StartLiveMigration(ctx context.Context, id domain.OperationID, digest string) error {
	if !validDigest(digest) {
		return fmt.Errorf("%w: Live migration authorization is invalid", ErrInvalid)
	}
	return s.Write(ctx, func(tx *PlatformTx) error {
		if _, err := tx.StartOperation(ctx, id, string(domain.LiveMigrationSourceBeginning)); err != nil {
			return err
		}
		result, err := tx.rw.ExecContext(ctx, `UPDATE live_migration_sessions
			SET state = 'source_beginning', authorization_digest = ?, updated_at = ?
			WHERE operation_id = ? AND state = 'reserved' AND (authorization_digest = '' OR authorization_digest = ?)`,
			digest, databaseTime(tx.now), id, digest)
		if err != nil {
			return dbError(err)
		}
		return requireChanged(result)
	})
}

// LiveMigrationPolicyRequest compiles the complete destination Host policy,
// including this Operation's reserved NIC placements, before Binding switch.
func (s *Platform) LiveMigrationPolicyRequest(ctx context.Context,
	operationID domain.OperationID) (nodeproto.NICPolicyApplyRequest, error) {
	var request nodeproto.NICPolicyApplyRequest
	err := s.Write(ctx, func(tx *PlatformTx) error {
		record, err := loadLiveMigrationSession(ctx, tx.rw, operationID)
		if err != nil {
			return err
		}
		if record.Session.State != domain.LiveMigrationPolicyApplying {
			return fmt.Errorf("%w: Live migration policy phase is unavailable", ErrConflict)
		}
		host, err := tx.GetHost(ctx, record.Session.DestinationHostID)
		if err != nil {
			return err
		}
		generation, policies, err := tx.nativeNICPolicySnapshot(ctx, host.ID, operationID, record.Session.ServerID)
		if err != nil {
			return err
		}
		request = nodeproto.NICPolicyApplyRequest{
			Operation: nodeproto.OperationMeta{OperationID: record.Plan.Operations.PolicyApply,
				BindingGeneration: record.Session.DestinationGeneration},
			NICPolicySnapshot: nodeproto.NICPolicySnapshot{HostID: host.ID,
				InstallationID: host.InstallationID, Generation: generation,
				Revision: policyRevision("live-migration", record.Session.ID, generation),
				Policies: policies},
		}
		digest, err := nodeproto.NICPolicyApplyInputDigest(request)
		if err != nil {
			return err
		}
		request.Operation.InputDigest = digest
		return nil
	})
	return request, err
}

// LiveMigrationQuotaOwner identifies the source accumulator for the open cycle.
// After the switch, retry retirement against the exact cycle that was carried.
func (s *Platform) LiveMigrationQuotaOwner(ctx context.Context, session domain.LiveMigrationSession) (*nodeproto.MeterQuotaRetireRequest, error) {
	owner := nodeproto.MeterQuotaRetireRequest{ServerID: session.ServerID, BindingGeneration: session.SourceGeneration}
	err := s.db.QueryRowContext(ctx, `SELECT cycle.id, source.installation_id
		FROM usage_cycles cycle JOIN meter_sources source ON source.server_id = cycle.server_id
		WHERE cycle.server_id = ? AND source.host_id = ? AND source.binding_generation = ?
			AND source.counts_toward_allowance AND source.started_at < cycle.ends_at
			AND (source.ended_at IS NULL OR source.ended_at > cycle.started_at)
			AND CASE WHEN ? THEN cycle.quota_carry_binding_generation = ? ELSE cycle.state = 'open' END
		ORDER BY source.started_at DESC LIMIT 1`, session.ServerID, session.SourceHostID, session.SourceGeneration,
		session.State == domain.LiveMigrationMeterStarting, session.DestinationGeneration).Scan(&owner.CycleID, &owner.InstallationID)
	if errorsIsNoRows(err) {
		return nil, nil
	}
	return &owner, err
}

func (tx *PlatformTx) carryLiveMigrationQuota(ctx context.Context, session domain.LiveMigrationSession, quota nodeproto.MeterQuotaState) error {
	if quota.ServerID != session.ServerID || quota.BindingGeneration != session.SourceGeneration {
		return fmt.Errorf("%w: Live migration quota owner changed", ErrConflict)
	}
	updated, err := tx.rw.ExecContext(ctx, `UPDATE usage_cycles
		SET quota_carry_binding_generation = ?, quota_carry_ingress_bytes = ?, quota_carry_egress_bytes = ?
		WHERE id = ? AND server_id = ? AND state = 'open'`, session.DestinationGeneration,
		dbBytes(quota.IngressBytes), dbBytes(quota.EgressBytes), quota.CycleID, session.ServerID)
	if err != nil {
		return dbError(err)
	}
	if err := requireChanged(updated); err != nil {
		return fmt.Errorf("%w: Live migration quota cycle changed", ErrConflict)
	}
	return nil
}

// CompleteLiveMigrationBinding atomically moves the stable backend identity,
// Volume identities, placement and committed Native configuration to the
// paused destination. The VM cannot emit traffic until a Meter baseline is
// established and the later resume phase succeeds.
func (s *Platform) CompleteLiveMigrationBinding(ctx context.Context,
	operationID domain.OperationID, finish nodeproto.LiveMigrationDestinationFinishResult,
	inventory InventorySnapshot,
	artifacts *nodeproto.NativeProviderArtifactSet, quota *nodeproto.MeterQuotaState) (domain.ServerBinding, error) {
	return s.completeLiveMigrationBinding(ctx, operationID, "", finish.SessionID,
		finish.PhaseOperationID, finish.DomainUUID, finish.Power,
		finish.ConfigurationDigest, inventory, artifacts, quota)
}

func (s *Platform) completeLiveMigrationBinding(ctx context.Context,
	operationID, resolutionID domain.OperationID, sessionID domain.LiveMigrationSessionID,
	phaseOperationID domain.OperationID, domainUUID string, power domain.PowerState,
	configurationDigest string, inventory InventorySnapshot,
	artifacts *nodeproto.NativeProviderArtifactSet, quota *nodeproto.MeterQuotaState) (domain.ServerBinding, error) {
	var binding domain.ServerBinding
	err := s.Write(ctx, func(tx *PlatformTx) error {
		record, err := loadLiveMigrationSession(ctx, tx.rw, operationID)
		if err != nil {
			return err
		}
		plan := record.Plan
		if record.Session.State != domain.LiveMigrationBindingSwitching ||
			sessionID != plan.SessionID || domainUUID != record.Session.DomainUUID ||
			power != domain.PowerStatePaused || !validDigest(configurationDigest) ||
			inventory.Validate() != nil || inventory.Profile != domain.NodeProfileNativeQEMU ||
			inventory.Native == nil || inventory.CapturedAt.After(tx.now.Add(time.Minute)) ||
			artifacts == nil || artifacts.Validate() != nil {
			return fmt.Errorf("%w: Live migration destination proof is invalid", ErrConflict)
		}
		operation, err := tx.GetOperation(ctx, operationID)
		if err != nil {
			return err
		}
		if resolutionID == "" && (operation.State != domain.OperationStateRunning ||
			phaseOperationID != plan.Operations.DestinationFinish) {
			return fmt.Errorf("%w: Live migration Operation is not running", ErrConflict)
		}
		if resolutionID != "" {
			if operation.State != domain.OperationStateUncertain {
				return fmt.Errorf("%w: Live migration resolution is not active", ErrConflict)
			}
			if err := requireLiveMigrationResolution(ctx, tx.rw, resolutionID, operationID,
				domain.NativeMigrationKeepDestination); err != nil {
				return err
			}
		}
		intent, err := tx.getBindingIntent(ctx, operationID)
		if err != nil {
			return err
		}
		current, err := tx.CurrentBinding(ctx, record.Session.ServerID)
		if err != nil {
			return err
		}
		if current.ProviderID != record.Session.ProviderID ||
			current.HostID != record.Session.SourceHostID ||
			current.Generation != record.Session.SourceGeneration || current.Native == nil ||
			current.Native.DomainUUID != record.Session.DomainUUID ||
			current.IncarnationID != record.Session.IncarnationID {
			return fmt.Errorf("%w: Live migration source Binding changed", ErrConflict)
		}
		destination, err := tx.GetHost(ctx, record.Session.DestinationHostID)
		if err != nil {
			return err
		}
		if destination.ProviderID != intent.ProviderID ||
			destination.Profile != domain.NodeProfileNativeQEMU || destination.InstallationID == "" {
			return fmt.Errorf("%w: Live migration destination Host changed", ErrConflict)
		}
		if err := tx.ReconcileNativeInventorySnapshot(ctx, intent.ProviderID,
			record.Session.DestinationHostID, destination.InstallationID,
			inventory.CapturedAt, *inventory.Native); err != nil {
			return err
		}
		var inventoryID, observedRaw string
		var capturedRaw time.Time
		var classification domain.BackendClassification
		if err := tx.rw.QueryRowContext(ctx, `SELECT id, observed_json, observed_at, classification
			FROM backend_inventory WHERE provider_id = ? AND host_id = ?
			  AND backend_kind = 'native_qemu' AND backend_ref = ? AND template = FALSE
			  AND marker_server_id = ? AND marker_generation = ? AND marker_incarnation_id = ?
			  AND config_revision = ?`, intent.ProviderID, record.Session.DestinationHostID,
			record.Session.DomainUUID, intent.ServerID, intent.Generation,
			intent.IncarnationID, configurationDigest).Scan(&inventoryID, &observedRaw,
			&capturedRaw, &classification); err != nil {
			if errorsIsNoRows(err) {
				return fmt.Errorf("%w: exact Live migration destination is absent", ErrConflict)
			}
			return err
		}
		capturedAt, err := readTime(capturedRaw)
		if err != nil {
			return err
		}
		if !capturedAt.Equal(databaseTime(inventory.CapturedAt)) ||
			classification == domain.BackendMissing {
			return fmt.Errorf("%w: Live migration destination inventory is stale", ErrConflict)
		}
		var observed domain.NativeBackendObservation
		if json.Unmarshal([]byte(observedRaw), &observed) != nil ||
			observed.Power != domain.PowerStatePaused || observed.Autostart ||
			observed.ConfigurationDigest != configurationDigest ||
			observed.ArtifactSetDigest != artifacts.Digest || observed.Marker == nil ||
			observed.Marker.ServerID != intent.ServerID ||
			observed.Marker.Generation != intent.Generation ||
			observed.Marker.IncarnationID != intent.IncarnationID {
			return fmt.Errorf("%w: Live migration destination marker is invalid", ErrConflict)
		}
		configuration, err := liveMigratedConfig(plan, *artifacts)
		if err != nil {
			return err
		}
		if quota != nil {
			if err := tx.carryLiveMigrationQuota(ctx, record.Session, *quota); err != nil {
				return err
			}
		}
		if err := tx.CloseCurrentBinding(ctx, current.ServerID, current.Generation,
			current.IncarnationID, capturedAt); err != nil {
			return err
		}
		if _, err := tx.rw.ExecContext(ctx, `UPDATE backend_inventory SET classification = 'unclaimed'
			WHERE id = ? AND marker_server_id = ? AND marker_generation = ?
			  AND marker_incarnation_id = ?`, inventoryID, intent.ServerID,
			intent.Generation, intent.IncarnationID); err != nil {
			return dbError(err)
		}
		bindingID, err := newID("binding")
		if err != nil {
			return err
		}
		binding, err = tx.BindServerFromInventory(ctx, BindingClaim{OperationID: operationID,
			InventoryID: inventoryID, Binding: domain.ServerBinding{ID: bindingID,
				ServerID: intent.ServerID, ProviderID: intent.ProviderID, HostID: intent.HostID,
				Generation: intent.Generation, IncarnationID: intent.IncarnationID,
				Native:  &domain.NativeBindingRef{DomainUUID: intent.NativeDomainUUID},
				BoundAt: capturedAt}})
		if err != nil {
			return err
		}
		placement := NativeMigrationPlan{OperationID: operationID,
			SourceHostID:          record.Session.SourceHostID,
			DestinationHostID:     record.Session.DestinationHostID,
			CurrentGeneration:     record.Session.SourceGeneration,
			DestinationGeneration: record.Session.DestinationGeneration,
			CurrentTarget:         plan.Target, DestinationTarget: plan.Target,
			NICs: plan.NICs, Media: record.Media}
		if err := tx.switchNativeMigrationPlacement(ctx, intent, placement); err != nil {
			return err
		}
		if err := tx.switchNativeMigrationMedia(ctx, operationID, placement, capturedAt); err != nil {
			return err
		}
		for _, volume := range plan.Volumes {
			changed, err := tx.rw.ExecContext(ctx, `UPDATE volumes SET storage_location_id = ?,
				object_path = ?, binding_generation = ?, updated_at = ?
				WHERE id = ? AND server_id = ? AND storage_location_id = ? AND object_path = ?
				  AND binding_generation = ? AND lifecycle IN ('active', 'detached')`,
				volume.Destination.Location.LocationID, volume.Destination.ObjectPath,
				record.Session.DestinationGeneration, databaseTime(tx.now), volume.VolumeID,
				record.Session.ServerID, volume.Source.Location.LocationID,
				volume.Source.ObjectPath, record.Session.SourceGeneration)
			if err != nil {
				return dbError(err)
			}
			if err := requireChanged(changed); err != nil {
				return fmt.Errorf("%w: Live migration Volume changed", ErrConflict)
			}
		}
		if err := tx.bindNativeMigration(ctx, intent, binding.ID, current); err != nil {
			return err
		}
		if err := tx.recordInventoryObservation(ctx, binding, observedRaw,
			configurationDigest, capturedAt); err != nil {
			return err
		}
		if _, err := tx.appendNativeConfig(ctx, operation, intent.ServerID,
			intent.Generation, "migration", "", configuration,
			configurationDigest); err != nil {
			return err
		}
		if _, err := tx.storeNativeProviderArtifacts(ctx, operationID, intent.ServerID,
			intent.Generation, configurationDigest, *artifacts); err != nil {
			return err
		}
		result, err := tx.rw.ExecContext(ctx, `UPDATE live_migration_sessions SET
			state = 'meter_starting', outcome = 'destination_paused', updated_at = ?
			WHERE operation_id = ? AND state = 'binding_switching'`, databaseTime(tx.now), operationID)
		if err != nil {
			return dbError(err)
		}
		if err := requireChanged(result); err != nil {
			return fmt.Errorf("%w: Live migration Binding phase changed", ErrConflict)
		}
		if err := tx.RecordOperationProgress(ctx, operationID,
			string(domain.LiveMigrationMeterStarting), ""); err != nil {
			return err
		}
		before, _ := json.Marshal(map[string]any{"host_id": current.HostID,
			"generation": current.Generation})
		after, _ := json.Marshal(map[string]any{"host_id": binding.HostID,
			"generation": binding.Generation})
		_, err = tx.appendAudit(ctx, AuditCreate{RequestID: "operation:" + string(operationID),
			Actor: operation.Actor, Action: "server.binding.migrate.native.live",
			Resource: domain.ResourceRef{Kind: domain.ResourceKindServer,
				ID: string(intent.ServerID)}, OperationID: operationID,
			ProviderID: intent.ProviderID, HostID: binding.HostID,
			ServerID: intent.ServerID, BindingGeneration: binding.Generation,
			Before: before, After: after, Result: domain.AuditSucceeded})
		return err
	})
	return binding, err
}

func liveMigratedConfig(plan nodeproto.LiveMigrationPlan,
	artifacts nodeproto.NativeProviderArtifactSet) (domain.NativeConfig, error) {
	if artifacts.Validate() != nil {
		return domain.NativeConfig{}, fmt.Errorf("Live migration configuration is invalid")
	}
	config := plan.Configuration.Clone()
	nics := make(map[domain.NICID]nodeproto.NativeProvisionNIC, len(plan.NICs))
	for _, nic := range plan.NICs {
		nics[nic.NICID] = nic
	}
	for index := range config.NICs {
		nic, exists := nics[config.NICs[index].NICID]
		if !exists || nic.DeviceIndex != config.NICs[index].DeviceIndex ||
			nic.MAC != config.NICs[index].MAC {
			return domain.NativeConfig{}, fmt.Errorf("Live migration NIC mapping is incomplete")
		}
		config.NICs[index].Bridge = nic.Bridge
		config.NICs[index].VLANID = cloneVLANID(nic.VLANID)
	}
	media := make(map[string]nodeproto.NativeMigrationMedia, len(plan.Media))
	for _, item := range plan.Media {
		media[item.SourceAttachment.Device] = item
	}
	for index := range config.Media {
		item, exists := media[config.Media[index].Device]
		if !exists || !reflect.DeepEqual(config.Media[index], item.SourceAttachment) {
			return domain.NativeConfig{}, fmt.Errorf("Live migration media mapping is incomplete")
		}
		config.Media[index] = item.DestinationAttachment
	}
	if config.Unknown != nil {
		config.Unknown.ArtifactSetDigest = artifacts.Digest
	}
	if config.Validate() != nil {
		return domain.NativeConfig{}, fmt.Errorf("Live migration configuration is invalid")
	}
	return config, nil
}

// AdvanceLiveMigration commits one exact phase boundary. Terminal and
// uncertain outcomes require an error code; successful phases forbid one.
func (s *Platform) AdvanceLiveMigration(ctx context.Context, operationID domain.OperationID,
	from, to domain.LiveMigrationState, outcome domain.LiveMigrationOutcome,
	errorCode string) (LiveMigrationRecord, error) {
	if operationID == "" || from == "" || to == "" ||
		(outcome != domain.LiveMigrationOutcomeSourceCurrent &&
			outcome != domain.LiveMigrationOutcomeDestinationPaused &&
			outcome != domain.LiveMigrationOutcomeDestinationStopped &&
			outcome != domain.LiveMigrationOutcomeDestinationActive &&
			outcome != domain.LiveMigrationOutcomeUncertain) ||
		(to == domain.LiveMigrationUncertain || to == domain.LiveMigrationFailed ||
			to == domain.LiveMigrationResolved) != (errorCode != "") || len(errorCode) > 128 {
		return LiveMigrationRecord{}, fmt.Errorf("%w: Live migration transition is invalid", ErrInvalid)
	}
	var record LiveMigrationRecord
	err := s.Write(ctx, func(tx *PlatformTx) error {
		operation, err := tx.GetOperation(ctx, operationID)
		if err != nil {
			return err
		}
		if operation.State != domain.OperationStateRunning {
			return fmt.Errorf("%w: Live migration Operation is not running", ErrConflict)
		}
		finished := any(nil)
		if to.Terminal() {
			finished = databaseTime(tx.now)
		}
		result, err := tx.rw.ExecContext(ctx, `UPDATE live_migration_sessions SET
			state = ?, outcome = ?, error_code = ?, updated_at = ?, finished_at = ?
			WHERE operation_id = ? AND state = ?`, to, outcome, errorCode,
			databaseTime(tx.now), finished, operationID, from)
		if err != nil {
			return dbError(err)
		}
		if err := requireChanged(result); err != nil {
			current, loadErr := loadLiveMigrationSession(ctx, tx.rw, operationID)
			if loadErr != nil {
				return loadErr
			}
			if current.Session.State == to && current.Session.Outcome == outcome &&
				current.Session.ErrorCode == errorCode {
				record = current
				return nil
			}
			return fmt.Errorf("%w: Live migration phase changed", ErrConflict)
		}
		if err := tx.RecordOperationProgress(ctx, operationID, string(to), ""); err != nil {
			return err
		}
		record, err = loadLiveMigrationSession(ctx, tx.rw, operationID)
		return err
	})
	return record, err
}

// MarkLiveMigrationUncertain preserves the strongest endpoint fact known at
// the last committed phase. It does not release the Server lock; only an
// explicit endpoint resolution may decide which copy is authoritative.
func (s *Platform) MarkLiveMigrationUncertain(ctx context.Context,
	operationID domain.OperationID, outcome domain.LiveMigrationOutcome,
	code string) (domain.Operation, error) {
	if code == "" || len(code) > 128 ||
		(outcome != domain.LiveMigrationOutcomeSourceCurrent &&
			outcome != domain.LiveMigrationOutcomeDestinationPaused &&
			outcome != domain.LiveMigrationOutcomeDestinationActive &&
			outcome != domain.LiveMigrationOutcomeUncertain) {
		return domain.Operation{}, fmt.Errorf("%w: Live migration uncertain fact is invalid", ErrInvalid)
	}
	var operation domain.Operation
	err := s.Write(ctx, func(tx *PlatformTx) error {
		record, err := loadLiveMigrationSession(ctx, tx.rw, operationID)
		if err != nil {
			return err
		}
		current, err := tx.GetOperation(ctx, operationID)
		if err != nil {
			return err
		}
		if record.Session.State == domain.LiveMigrationUncertain {
			if record.Session.Outcome != outcome || record.Session.ErrorCode != code ||
				current.State != domain.OperationStateUncertain {
				return fmt.Errorf("%w: Live migration uncertain fact differs", ErrConflict)
			}
			operation = current
			return nil
		}
		if record.Session.State.Terminal() || current.State.Terminal() {
			return fmt.Errorf("%w: Live migration is already terminal", ErrConflict)
		}
		result, err := tx.rw.ExecContext(ctx, `UPDATE live_migration_sessions SET
			state = 'uncertain', outcome = ?, error_code = ?, updated_at = ?, finished_at = NULL
			WHERE operation_id = ? AND state = ?`, outcome, code, databaseTime(tx.now),
			operationID, record.Session.State)
		if err != nil {
			return dbError(err)
		}
		if err := requireChanged(result); err != nil {
			return fmt.Errorf("%w: Live migration phase changed", ErrConflict)
		}
		operation, err = tx.FinishOperation(ctx, operationID, current.State, OperationFinish{
			State: domain.OperationStateUncertain, Phase: string(domain.LiveMigrationUncertain),
			ErrorCode: code, ErrorMessage: "Live migration requires explicit endpoint resolution",
		})
		return err
	})
	return operation, err
}

// RetainLiveMigrationSource records the exact destination after the one resume
// attempt and completes the parent Operation without deleting the stopped source.
func (s *Platform) RetainLiveMigrationSource(ctx context.Context, operationID domain.OperationID,
	source, destination nodeproto.LiveMigrationEndpointResult) (domain.Operation, error) {
	var operation domain.Operation
	err := s.Write(ctx, func(tx *PlatformTx) error {
		record, err := loadLiveMigrationSession(ctx, tx.rw, operationID)
		if err != nil {
			return err
		}
		if record.Session.Mode != domain.MigrationHybrid ||
			record.Session.State != domain.LiveMigrationDestinationResuming ||
			!destination.Matches(record.Plan, nodeproto.DataTransferDestination) ||
			!destination.Present || destination.Autostart ||
			!destination.HasCompleteVolumeSet(record.Plan) ||
			(destination.Power != domain.PowerStateRunning &&
				destination.Power != domain.PowerStatePaused &&
				destination.Power != domain.PowerStateStopped) {
			return fmt.Errorf("%w: retained Live migration destination is invalid", ErrConflict)
		}
		if !source.Matches(record.Plan, nodeproto.DataTransferSource) || !source.Present ||
			source.Power != domain.PowerStateStopped || source.Autostart ||
			!source.HasCompleteVolumeSet(record.Plan) ||
			source.ConfigurationDigest != record.Plan.ExpectedRevision {
			return fmt.Errorf("%w: retained Live migration source is invalid", ErrConflict)
		}
		current, err := tx.CurrentBinding(ctx, record.Session.ServerID)
		if err != nil {
			return err
		}
		if current.HostID != record.Session.DestinationHostID ||
			current.Generation != record.Session.DestinationGeneration ||
			current.IncarnationID != record.Session.IncarnationID || current.Native == nil ||
			current.Native.DomainUUID != record.Session.DomainUUID {
			return fmt.Errorf("%w: retained Live migration Binding changed", ErrConflict)
		}
		source, err := bindingGeneration(ctx, tx.rw, record.Session.ServerID,
			record.Session.SourceGeneration)
		if err != nil {
			return err
		}
		if source.UnboundAt == nil || source.ProviderID != record.Session.ProviderID ||
			source.HostID != record.Session.SourceHostID {
			return fmt.Errorf("%w: retained Live migration source Binding is invalid", ErrConflict)
		}
		config, err := tx.NativeConfigState(ctx, record.Session.ServerID)
		if err != nil {
			return err
		}
		if config.Committed.BindingGeneration != record.Session.DestinationGeneration ||
			config.CommittedProviderRev != destination.ConfigurationDigest {
			return fmt.Errorf("%w: retained Live migration destination configuration changed", ErrConflict)
		}
		autoStart := domain.MigrationAutoStartFailed
		if destination.Power == domain.PowerStateRunning {
			autoStart = domain.MigrationAutoStartSucceeded
		}
		if err := tx.retainMigrationSource(ctx, domain.MigrationRetention{
			MigrationOperationID: operationID, ServerID: record.Session.ServerID,
			Kind: domain.MigrationRetentionHybrid, SourceHostID: record.Session.SourceHostID,
			AutoStart: autoStart,
		}); err != nil {
			return err
		}
		outcome := liveMigrationOutcome(destination.Power)
		result, err := tx.rw.ExecContext(ctx, `UPDATE live_migration_sessions SET
			state = 'source_retained', outcome = ?, error_code = '', updated_at = ?
			WHERE operation_id = ? AND state = 'destination_resuming'`,
			outcome, databaseTime(tx.now), operationID)
		if err != nil {
			return dbError(err)
		}
		if err := requireChanged(result); err != nil {
			return fmt.Errorf("%w: Live migration retention phase changed", ErrConflict)
		}
		if err := tx.RecordObservedServer(ctx, domain.ObservedServer{
			ServerID: record.Session.ServerID, BindingGeneration: record.Session.DestinationGeneration,
			Power: destination.Power, ProviderRevision: destination.ConfigurationDigest,
			ObservedAt: tx.now,
		}, ObservedResources{Name: config.Committed.Config.Name,
			VCPUs:       config.Committed.Config.Resources.VCPUs,
			MemoryBytes: config.Committed.Config.Resources.MemoryBytes}); err != nil {
			return err
		}
		parent, err := tx.GetOperation(ctx, operationID)
		if err != nil {
			return err
		}
		operation, err = tx.FinishOperation(ctx, operationID, parent.State, OperationFinish{
			State: domain.OperationStateSucceeded, Phase: string(domain.LiveMigrationSourceRetained)})
		return err
	})
	return operation, err
}

// LiveMigrationRetentionCleanupRequest authorizes deletion of only the exact
// stopped source endpoint under the human cleanup Operation identity.
func (s *Platform) LiveMigrationRetentionCleanupRequest(ctx context.Context,
	cleanupID domain.OperationID) (nodeproto.LiveMigrationEndpointCleanupRequest, error) {
	retention, err := s.MigrationRetentionForCleanup(ctx, cleanupID)
	if err != nil {
		return nodeproto.LiveMigrationEndpointCleanupRequest{}, err
	}
	record, err := s.LiveMigrationSession(ctx, retention.MigrationOperationID)
	if err != nil {
		return nodeproto.LiveMigrationEndpointCleanupRequest{}, err
	}
	if retention.Kind != domain.MigrationRetentionHybrid ||
		retention.State != domain.MigrationSourceCleaning ||
		record.Session.State != domain.LiveMigrationSourceRetained {
		return nodeproto.LiveMigrationEndpointCleanupRequest{},
			fmt.Errorf("%w: retained Live migration source cleanup is unavailable", ErrConflict)
	}
	request := nodeproto.LiveMigrationEndpointCleanupRequest{
		Operation: nodeproto.OperationMeta{OperationID: cleanupID,
			BindingGeneration: record.Session.SourceGeneration},
		Plan: record.Plan, Role: nodeproto.DataTransferSource,
		ExpectedConfigurationDigest: record.Plan.ExpectedRevision,
	}
	digest, err := nodeproto.LiveMigrationEndpointCleanupInputDigest(request)
	if err != nil {
		return nodeproto.LiveMigrationEndpointCleanupRequest{}, err
	}
	request.Operation.InputDigest = digest
	return request, nil
}

// CompleteLiveMigrationRetention closes the retained source only after an
// exact absence proof from the source Node.
func (s *Platform) CompleteLiveMigrationRetention(ctx context.Context,
	cleanupID domain.OperationID, source nodeproto.LiveMigrationEndpointResult) (domain.Operation, error) {
	var operation domain.Operation
	err := s.Write(ctx, func(tx *PlatformTx) error {
		retention, err := migrationRetentionForCleanup(ctx, tx.rw, cleanupID)
		if err != nil {
			return err
		}
		record, err := loadLiveMigrationSession(ctx, tx.rw, retention.MigrationOperationID)
		if err != nil {
			return err
		}
		if retention.Kind != domain.MigrationRetentionHybrid ||
			retention.State != domain.MigrationSourceCleaning ||
			record.Session.State != domain.LiveMigrationSourceRetained ||
			!source.Matches(record.Plan, nodeproto.DataTransferSource) || !source.Removed {
			return fmt.Errorf("%w: retained Live migration source cleanup result is invalid", ErrConflict)
		}
		sourceBinding, err := bindingGeneration(ctx, tx.rw, record.Session.ServerID,
			record.Session.SourceGeneration)
		if err != nil {
			return err
		}
		if sourceBinding.UnboundAt == nil || sourceBinding.ProviderID != record.Session.ProviderID ||
			sourceBinding.HostID != record.Session.SourceHostID || sourceBinding.Native == nil ||
			sourceBinding.Native.DomainUUID != record.Session.DomainUUID ||
			sourceBinding.IncarnationID != record.Session.IncarnationID {
			return fmt.Errorf("%w: retained Live migration source Binding is invalid", ErrConflict)
		}
		if err := tx.releaseMigrationSourceAllocation(ctx, sourceBinding, record.Session.DestinationHostID); err != nil {
			return err
		}
		now := databaseTime(tx.now)
		result, err := tx.rw.ExecContext(ctx, `UPDATE live_migration_sessions SET
			state = 'succeeded', error_code = '', updated_at = ?, finished_at = ?
			WHERE operation_id = ? AND state = 'source_retained'`, now, now,
			retention.MigrationOperationID)
		if err != nil {
			return dbError(err)
		}
		if err := requireChanged(result); err != nil {
			return fmt.Errorf("%w: retained Live migration completion changed", ErrConflict)
		}
		operation, err = tx.finishMigrationRetention(ctx, retention, cleanupID)
		return err
	})
	return operation, err
}
