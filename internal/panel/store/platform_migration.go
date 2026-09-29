package store

import (
	"context"
	"database/sql"
	"encoding/hex"
	"fmt"
	"time"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/nodeproto"
)

type pvePlacement struct {
	ServerID     domain.ServerID
	SourceHostID domain.HostID
	TargetHostID domain.HostID
	Current      domain.ServerBinding
	Intent       domain.BindingIntent
}

type pvePlacementVolume struct {
	VolumeID        string
	SourcePoolID    string
	TargetPoolID    string
	BackendIdentity string
}

type migrationQueryer interface {
	sqlExecer
	sqlQueryer
	sqlRowsQueryer
}

func validatePVEPlacementEndpoints(sourceProvider, targetProvider domain.Provider,
	source, target domain.Host) error {
	if sourceProvider.Kind != domain.ProviderKindPVE || targetProvider.Kind != domain.ProviderKindPVE ||
		sourceProvider.State != domain.ProviderStateActive || targetProvider.State != domain.ProviderStateActive ||
		source.ProviderID != sourceProvider.ID || target.ProviderID != targetProvider.ID ||
		source.Profile != domain.NodeProfilePVE || target.Profile != domain.NodeProfilePVE ||
		source.Lifecycle != domain.HostLifecycleEnrolled || target.Lifecycle != domain.HostLifecycleEnrolled ||
		source.Architecture == "" || source.Architecture != target.Architecture ||
		!target.Enabled || source.Maintenance || target.Maintenance ||
		source.InstallationID == "" || target.InstallationID == "" ||
		!sourceProvider.Capabilities.Has(domain.CapabilityServerMigrate) ||
		!targetProvider.Capabilities.Has(domain.CapabilityServerMigrate) ||
		!source.Capabilities.Has(domain.CapabilityServerMigrate) ||
		!target.Capabilities.Has(domain.CapabilityServerMigrate) {
		return fmt.Errorf("%w: PVE Provider or migration endpoint is not writable", ErrConflict)
	}
	return nil
}

func (tx *PlatformTx) currentMigrationResources(ctx context.Context,
	current domain.ServerBinding) (domain.ResourceLimits, error) {
	rows, err := tx.rw.QueryContext(ctx, `SELECT provider_id, host_id, vcpus, nics,
		memory_bytes, storage_bytes FROM resource_reservations
		WHERE server_id = ? AND state IN ('allocated', 'uncertain') ORDER BY id`, current.ServerID)
	if err != nil {
		return domain.ResourceLimits{}, err
	}
	defer rows.Close()
	var resources domain.ResourceLimits
	count := 0
	for rows.Next() {
		var providerID domain.ProviderID
		var hostID domain.HostID
		var memoryRaw, storageRaw databaseBytes
		if err := rows.Scan(&providerID, &hostID, &resources.VCPUs, &resources.NICs,
			&memoryRaw, &storageRaw); err != nil {
			return domain.ResourceLimits{}, err
		}
		if providerID != current.ProviderID || hostID != current.HostID {
			return domain.ResourceLimits{}, fmt.Errorf("%w: current compute allocation differs from Binding", ErrConflict)
		}
		resources.MemoryBytes, err = readDBBytes(memoryRaw)
		if err != nil {
			return domain.ResourceLimits{}, err
		}
		resources.StorageBytes, err = readDBBytes(storageRaw)
		if err != nil {
			return domain.ResourceLimits{}, err
		}
		count++
	}
	if err := rows.Err(); err != nil {
		return domain.ResourceLimits{}, err
	}
	if count != 1 || resources.VCPUs == 0 || resources.MemoryBytes == 0 ||
		resources.StorageBytes == 0 || resources.NICs == 0 {
		return domain.ResourceLimits{}, fmt.Errorf("%w: current compute allocation is incomplete", ErrConflict)
	}
	return resources, nil
}

func (tx *PlatformTx) planPVEPlacementStorage(ctx context.Context, current domain.ServerBinding,
	targetProviderID domain.ProviderID, targetHostID domain.HostID,
	freshAfter time.Time) ([]pvePlacementVolume, []string, string, error) {
	rows, err := tx.rw.QueryContext(ctx, `SELECT volume.id, source.id, target.id,
		source.backend_identity, source.provider_id, source.shared, source.lifecycle,
		target.shared, target.lifecycle,
		inventory.active, inventory.enabled, inventory.shared, inventory.observed_at
		FROM volumes volume
		JOIN storage_pools source ON source.id = volume.storage_pool_id
		LEFT JOIN storage_pools target ON target.provider_id = ?
		  AND target.backend_identity = source.backend_identity AND target.shared = TRUE
		LEFT JOIN pve_storage_inventory inventory ON inventory.provider_id = ?
		  AND inventory.host_id = ? AND inventory.storage_id = source.backend_identity
		WHERE volume.server_id = ? AND volume.binding_generation = ?
		  AND volume.lifecycle IN ('active', 'detached') ORDER BY volume.id`, targetProviderID,
		targetProviderID, targetHostID, current.ServerID, current.Generation)
	if err != nil {
		return nil, nil, "", err
	}
	defer rows.Close()
	var volumes []pvePlacementVolume
	var poolIDs []string
	seenPools := make(map[string]struct{})
	targetStorage := ""
	for rows.Next() {
		var volume pvePlacementVolume
		var sourceProviderID domain.ProviderID
		var sourceShared bool
		var sourceLifecycle domain.ResourceLifecycle
		var targetPoolID, targetLifecycle sql.NullString
		var targetShared, active, enabled, inventoryShared sql.NullBool
		var observedRaw sql.NullTime
		if err := rows.Scan(&volume.VolumeID, &volume.SourcePoolID, &targetPoolID,
			&volume.BackendIdentity, &sourceProviderID, &sourceShared, &sourceLifecycle,
			&targetShared, &targetLifecycle, &active, &enabled, &inventoryShared,
			&observedRaw); err != nil {
			return nil, nil, "", err
		}
		if sourceProviderID != current.ProviderID || sourceLifecycle != domain.ResourceLifecycleActive {
			return nil, nil, "", fmt.Errorf("%w: source PVE storage placement changed", ErrConflict)
		}
		if !sourceShared {
			return nil, nil, "", fmt.Errorf("capability_missing: PVE migration requires shared source storage")
		}
		if !targetPoolID.Valid || !targetShared.Valid || !targetShared.Bool || !targetLifecycle.Valid ||
			domain.ResourceLifecycle(targetLifecycle.String) != domain.ResourceLifecycleActive {
			return nil, nil, "", fmt.Errorf("capability_missing: matching shared storage is unavailable on the target Provider")
		}
		if !active.Valid || !active.Bool || !enabled.Valid || !enabled.Bool ||
			!inventoryShared.Valid || !inventoryShared.Bool || !observedRaw.Valid {
			return nil, nil, "", fmt.Errorf("capability_missing: target Host has not reported the shared storage as active")
		}
		volume.TargetPoolID = targetPoolID.String
		observedAt, err := readTime(observedRaw.Time)
		if err != nil {
			return nil, nil, "", err
		}
		if observedAt.Before(freshAfter) || observedAt.After(tx.now.Add(time.Minute)) {
			return nil, nil, "", fmt.Errorf("%w: target shared storage inventory is stale", ErrConflict)
		}
		if targetStorage != "" && targetStorage != volume.BackendIdentity {
			return nil, nil, "", fmt.Errorf("capability_missing: migration of one guest across multiple PVE storage IDs is not supported")
		}
		targetStorage = volume.BackendIdentity
		volumes = append(volumes, volume)
		for _, poolID := range []string{volume.SourcePoolID, volume.TargetPoolID} {
			if _, exists := seenPools[poolID]; !exists {
				seenPools[poolID] = struct{}{}
				poolIDs = append(poolIDs, poolID)
			}
		}
	}
	if err := rows.Err(); err != nil {
		return nil, nil, "", err
	}
	if len(volumes) == 0 || targetStorage == "" {
		return nil, nil, "", fmt.Errorf("%w: current PVE Volume set is unavailable", ErrConflict)
	}
	return volumes, poolIDs, targetStorage, nil
}

func (tx *PlatformTx) insertPVEPlacementVolumes(ctx context.Context, operationID domain.OperationID,
	volumes []pvePlacementVolume) error {
	for _, volume := range volumes {
		if _, err := tx.rw.ExecContext(ctx, `INSERT INTO pve_placement_volumes (
			operation_id, volume_id, source_pool_id, target_pool_id, backend_identity
		) VALUES (?, ?, ?, ?, ?)`, operationID, volume.VolumeID, volume.SourcePoolID,
			volume.TargetPoolID, volume.BackendIdentity); err != nil {
			return dbError(err)
		}
	}
	return nil
}

func nullableSQLInt64(value sql.NullInt64) any {
	if !value.Valid {
		return nil
	}
	return value.Int64
}

func pvePlacementStorage(ctx context.Context, queryer sqlQueryer, operationID domain.OperationID,
	current domain.ServerBinding, targetProviderID domain.ProviderID) (string, error) {
	var targetStorage sql.NullString
	var mapped, identities, currentVolumes int
	if err := queryer.QueryRowContext(ctx, `SELECT MIN(mapping.backend_identity), COUNT(*),
		COUNT(DISTINCT mapping.backend_identity),
		(SELECT COUNT(*) FROM volumes current_volume WHERE current_volume.server_id = ?
		  AND current_volume.binding_generation = ?
		  AND current_volume.lifecycle IN ('active', 'detached'))
		FROM pve_placement_volumes mapping
		JOIN volumes volume ON volume.id = mapping.volume_id
		JOIN storage_pools source ON source.id = mapping.source_pool_id
		JOIN storage_pools target ON target.id = mapping.target_pool_id
		WHERE mapping.operation_id = ? AND volume.server_id = ?
		  AND volume.binding_generation = ? AND volume.lifecycle IN ('active', 'detached')
		  AND source.provider_id = ? AND source.shared = TRUE AND source.lifecycle = 'active'
		  AND target.provider_id = ? AND target.shared = TRUE AND target.lifecycle = 'active'
		  AND source.backend_identity = mapping.backend_identity
		  AND target.backend_identity = mapping.backend_identity`, current.ServerID,
		current.Generation, operationID, current.ServerID, current.Generation,
		current.ProviderID, targetProviderID).Scan(
		&targetStorage, &mapped, &identities, &currentVolumes); err != nil {
		return "", err
	}
	if !targetStorage.Valid || targetStorage.String == "" || mapped == 0 ||
		mapped != currentVolumes || identities != 1 {
		return "", fmt.Errorf("%w: fixed shared PVE storage mapping is unavailable", ErrConflict)
	}
	return targetStorage.String, nil
}

func (tx *PlatformTx) verifyPVEPlacementVolumes(ctx context.Context, plan pvePlacement,
	inspection nodeproto.PVEBackendInspection) error {
	stored := make(map[string]domain.Bytes)
	rows, err := tx.rw.QueryContext(ctx, `SELECT backend_object_id, size_bytes FROM volumes
		WHERE server_id = ? AND binding_generation = ? AND lifecycle IN ('active', 'detached')`,
		plan.ServerID, plan.Current.Generation)
	if err != nil {
		return err
	}
	for rows.Next() {
		var backendID string
		var sizeRaw databaseBytes
		if err := rows.Scan(&backendID, &sizeRaw); err != nil {
			_ = rows.Close()
			return err
		}
		size, err := readDBBytes(sizeRaw)
		if err != nil {
			_ = rows.Close()
			return err
		}
		stored[backendID] = size
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return err
	}
	if err := rows.Close(); err != nil {
		return err
	}
	if len(stored) != len(inspection.Disks) {
		return fmt.Errorf("%w: migrated PVE disk set differs from platform Volumes", ErrConflict)
	}
	for _, disk := range inspection.Disks {
		size, exists := stored[disk.BackendObjectID]
		if !exists || size != disk.SizeBytes {
			return fmt.Errorf("%w: migrated PVE disk identity or size differs", ErrConflict)
		}
	}
	return nil
}

func (tx *PlatformTx) switchPVEPlacement(ctx context.Context, operationID domain.OperationID,
	plan pvePlacement) error {
	now := databaseTime(tx.now)
	released, err := tx.rw.ExecContext(ctx, `UPDATE resource_reservations SET
		state = 'released', updated_at = ?, released_at = ?
		WHERE server_id = ? AND host_id = ? AND operation_id <> ? AND state IN ('allocated', 'uncertain')`,
		now, now, plan.ServerID, plan.SourceHostID, operationID)
	if err != nil {
		return dbError(err)
	}
	if err := requireChanged(released); err != nil {
		return fmt.Errorf("%w: source compute allocation is unavailable", ErrConflict)
	}
	allocated, err := tx.rw.ExecContext(ctx, `UPDATE resource_reservations SET
		state = 'allocated', updated_at = ? WHERE operation_id = ? AND server_id = ?
		  AND host_id = ? AND state IN ('reserved', 'uncertain')`, now, operationID,
		plan.ServerID, plan.TargetHostID)
	if err != nil {
		return dbError(err)
	}
	if err := requireChanged(allocated); err != nil {
		return fmt.Errorf("%w: target compute reservation is unavailable", ErrConflict)
	}
	var nicCount int64
	if err := tx.rw.QueryRowContext(ctx, `SELECT COUNT(*) FROM server_nics
		WHERE server_id = ? AND lifecycle = 'active'`, plan.ServerID).Scan(&nicCount); err != nil {
		return err
	}
	oldPlacements, err := tx.rw.ExecContext(ctx, `UPDATE nic_placements SET state = 'released', released_at = ?
		WHERE nic_id IN (SELECT id FROM server_nics WHERE server_id = ? AND lifecycle = 'active')
		  AND binding_generation = ? AND host_id = ? AND state IN ('active', 'uncertain')`,
		now, plan.ServerID, plan.Current.Generation, plan.SourceHostID)
	if err != nil {
		return dbError(err)
	}
	changed, err := oldPlacements.RowsAffected()
	if err != nil {
		return err
	}
	if changed != nicCount {
		return fmt.Errorf("%w: source NIC placement set is incomplete", ErrConflict)
	}
	newPlacements, err := tx.rw.ExecContext(ctx, `UPDATE nic_placements SET state = 'active', activated_at = ?
		WHERE nic_id IN (SELECT id FROM server_nics WHERE server_id = ? AND lifecycle = 'active')
		  AND binding_generation = ? AND host_id = ? AND operation_id = ?
		  AND state IN ('reserved', 'uncertain')`, now, plan.ServerID,
		plan.Intent.Generation, plan.TargetHostID, operationID)
	if err != nil {
		return dbError(err)
	}
	changed, err = newPlacements.RowsAffected()
	if err != nil {
		return err
	}
	if changed != nicCount {
		return fmt.Errorf("%w: target NIC placement set is incomplete", ErrConflict)
	}
	var mappedVolumes int64
	if err := tx.rw.QueryRowContext(ctx, `SELECT COUNT(*) FROM pve_placement_volumes
		WHERE operation_id = ?`, operationID).Scan(&mappedVolumes); err != nil {
		return err
	}
	volumes, err := tx.rw.ExecContext(ctx, `UPDATE volumes volume SET
		storage_pool_id = mapping.target_pool_id, binding_generation = ?, updated_at = ?
		FROM pve_placement_volumes mapping
		WHERE mapping.operation_id = ? AND mapping.volume_id = volume.id
		  AND volume.storage_pool_id = mapping.source_pool_id
		  AND volume.server_id = ? AND volume.binding_generation = ?
		  AND volume.lifecycle IN ('active', 'detached')`, plan.Intent.Generation, now, operationID, plan.ServerID, plan.Current.Generation)
	if err != nil {
		return dbError(err)
	}
	volumeCount, err := volumes.RowsAffected()
	if err != nil {
		return err
	}
	if volumeCount == 0 || volumeCount != mappedVolumes {
		return fmt.Errorf("%w: migrated Volume set is unavailable", ErrConflict)
	}
	return nil
}

// refreshPVEPlacementState advances location-bound facts without moving business identity.
func (tx *PlatformTx) refreshPVEPlacementState(ctx context.Context, operation domain.Operation,
	plan pvePlacement) error {
	now := databaseTime(tx.now)
	if _, err := tx.rw.ExecContext(ctx, `DELETE FROM usage_readiness_nics WHERE server_id = ?`,
		plan.ServerID); err != nil {
		return dbError(err)
	}
	if _, err := tx.rw.ExecContext(ctx, `UPDATE usage_readiness SET
		state = 'blocked', reason_code = 'meter_source_pending', generation = ?,
		pending_plan_revision_id = (SELECT plan_revision_id FROM server_entitlements
		  WHERE server_id = ? AND effective_until IS NULL),
		activation_actor_id = ?, requested_at = ?, evaluated_at = ?
		WHERE server_id = ?`, plan.Intent.Generation, plan.ServerID,
		operation.Actor.ID, now, now, plan.ServerID); err != nil {
		return dbError(err)
	}
	if _, err := tx.rw.ExecContext(ctx, `UPDATE server_media_assignments SET
		binding_generation = ?, updated_at = ?
		WHERE server_id = ? AND state IN ('mounting', 'mounted', 'ejecting', 'uncertain')`,
		plan.Intent.Generation, now, plan.ServerID); err != nil {
		return dbError(err)
	}
	return nil
}

// releaseRejectedBindingIntent drops target reservations without changing the
// current Binding or drift observations.
func (tx *PlatformTx) releaseRejectedBindingIntent(ctx context.Context,
	operationID domain.OperationID) error {
	intent, err := tx.getBindingIntent(ctx, operationID)
	if err != nil {
		return err
	}
	if intent.State != domain.BindingIntentReserved && intent.State != domain.BindingIntentUncertain {
		return fmt.Errorf("%w: migration target is not releasable", ErrConflict)
	}
	now := databaseTime(tx.now)
	if err := tx.releaseIPv4BlockReservationOperation(ctx, operationID, now); err != nil {
		return err
	}
	if _, err := tx.rw.ExecContext(ctx, `UPDATE ip_assignments SET lifecycle = 'released', released_at = ?
		WHERE reservation_operation_id = ? AND lifecycle = 'reserved'`, now, operationID); err != nil {
		return dbError(err)
	}
	updates := []struct {
		query string
		name  string
		args  []any
	}{
		{`UPDATE nic_placements SET state = 'released', released_at = ?
		  WHERE operation_id = ? AND state IN ('reserved', 'uncertain')`, "NIC placement", []any{now, operationID}},
		{`UPDATE resource_reservations SET state = 'released', updated_at = ?, released_at = ?
		  WHERE operation_id = ? AND state IN ('reserved', 'uncertain')`, "compute reservation", []any{now, now, operationID}},
		{`UPDATE binding_intents SET state = 'released', updated_at = ?, released_at = ?
		  WHERE operation_id = ? AND state IN ('reserved', 'uncertain')`, "Binding intent", []any{now, now, operationID}},
	}
	for _, update := range updates {
		result, err := tx.rw.ExecContext(ctx, update.query, update.args...)
		if err != nil {
			return dbError(err)
		}
		if err := requireChanged(result); err != nil {
			return fmt.Errorf("%w: migration target %s is unavailable", ErrConflict, update.name)
		}
	}
	return nil
}

func (tx *PlatformTx) markBindingIntentUncertain(ctx context.Context,
	operationID domain.OperationID) error {
	intent, err := tx.getBindingIntent(ctx, operationID)
	if err != nil {
		return err
	}
	now := databaseTime(tx.now)
	if _, err := tx.rw.ExecContext(ctx, `UPDATE binding_intents SET state = 'uncertain', updated_at = ?
		WHERE operation_id = ? AND state = 'reserved'`, now, operationID); err != nil {
		return dbError(err)
	}
	if _, err := tx.rw.ExecContext(ctx, `UPDATE resource_reservations SET state = 'uncertain', updated_at = ?
		WHERE operation_id = ? AND state = 'reserved'`, now, operationID); err != nil {
		return dbError(err)
	}
	if _, err := tx.rw.ExecContext(ctx, `UPDATE nic_placements SET state = 'uncertain'
		WHERE operation_id = ? AND state = 'reserved'`, operationID); err != nil {
		return dbError(err)
	}
	_, err = tx.MarkServerError(ctx, intent.ServerID)
	return err
}

func validPVERevision(value string) bool {
	if len(value) < 40 || len(value) > 64 || len(value)%2 != 0 {
		return false
	}
	_, err := hex.DecodeString(value)
	return err == nil
}
