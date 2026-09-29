package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/nodeproto"
)

func storageResource(ref domain.StorageRef) domain.ResourceRef {
	if ref.PoolID != "" {
		return domain.ResourceRef{Kind: domain.ResourceKindStoragePool, ID: string(ref.PoolID)}
	}
	return domain.ResourceRef{Kind: domain.ResourceKindStorageLocation, ID: string(ref.LocationID)}
}

func volumeObjectID(volume domain.Volume) string {
	if volume.Storage.PoolID != "" {
		return volume.BackendObjectID
	}
	return volume.ObjectPath
}

func (tx *PlatformTx) nodeStorageTarget(ctx context.Context, binding domain.ServerBinding,
	storage domain.StorageRef) (string, *nodeproto.NativeStorageTarget, error) {
	if storage.Validate() != nil {
		return "", nil, fmt.Errorf("%w: storage identity is invalid", ErrConflict)
	}
	if storage.PoolID != "" {
		if binding.PVE == nil {
			return "", nil, fmt.Errorf("%w: PVE storage cannot serve a Native Binding", ErrConflict)
		}
		var backend string
		if err := tx.rw.QueryRowContext(ctx, `SELECT backend_identity FROM storage_pools
			WHERE id = ? AND provider_id = ? AND lifecycle = 'active'
			  AND (shared = TRUE OR host_id = ?)`, storage.PoolID, binding.ProviderID,
			binding.HostID).Scan(&backend); err != nil {
			if errorsIsNoRows(err) {
				return "", nil, fmt.Errorf("%w: PVE storage is unavailable", ErrConflict)
			}
			return "", nil, err
		}
		return backend, nil, nil
	}
	if binding.Native == nil {
		return "", nil, fmt.Errorf("%w: Native storage cannot serve a PVE Binding", ErrConflict)
	}
	target := nodeproto.NativeStorageTarget{LocationID: storage.LocationID}
	if err := tx.rw.QueryRowContext(ctx, `SELECT root_path, mount_identity FROM storage_locations
		WHERE id = ? AND provider_id = ? AND host_id = ? AND lifecycle = 'active'`,
		storage.LocationID, binding.ProviderID, binding.HostID).Scan(
		&target.RootPath, &target.MountIdentity); err != nil {
		if errorsIsNoRows(err) {
			return "", nil, fmt.Errorf("%w: Native storage location is unavailable", ErrConflict)
		}
		return "", nil, err
	}
	return "", &target, nil
}

// NativeStorageTargets returns the complete active storage set that a Host
// must observe in one inventory snapshot.
func (s *Platform) NativeStorageTargets(ctx context.Context,
	hostID domain.HostID) ([]nodeproto.NativeStorageTarget, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, root_path, mount_identity
		FROM storage_locations WHERE host_id = ? AND lifecycle = 'active'
		ORDER BY id LIMIT ?`, hostID, nodeproto.MaximumInventoryStorages+1)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	targets := make([]nodeproto.NativeStorageTarget, 0, 16)
	for rows.Next() {
		var target nodeproto.NativeStorageTarget
		if err := rows.Scan(&target.LocationID, &target.RootPath, &target.MountIdentity); err != nil {
			return nil, err
		}
		targets = append(targets, target)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(targets) > nodeproto.MaximumInventoryStorages {
		return nil, fmt.Errorf("Native StorageLocation count exceeds Node inventory limit")
	}
	return targets, nil
}

// reconcilePVEStoragePools maintains stable internal references for the current
// PVE storage inventory. Eligibility, capacity, and content always come from
// PVE; administrators never register a second storage configuration.
func (tx *PlatformTx) reconcilePVEStoragePools(ctx context.Context, providerID domain.ProviderID,
	hostID domain.HostID, observedAt time.Time, storages []nodeproto.PVEStorageObservation) error {
	now := databaseTime(observedAt)
	for _, storage := range storages {
		if !storage.Active || !storage.Enabled || storage.TotalBytes == 0 || len(storage.Content) == 0 {
			continue
		}
		capabilities, err := storageCapabilities(storage.Content)
		if err != nil {
			return fmt.Errorf("%w: PVE storage content: %v", ErrInvalid, err)
		}
		id, err := newID("pool")
		if err != nil {
			return err
		}
		if storage.Shared {
			_, err = tx.rw.ExecContext(ctx, `INSERT INTO storage_pools (
				id, provider_id, host_id, name, shared, backend_identity,
				capacity_bytes, capabilities, lifecycle, created_at, updated_at
			) VALUES (?, ?, NULL, ?, TRUE, ?, ?, ?, 'active', ?, ?)
			ON CONFLICT (provider_id, backend_identity) WHERE shared = TRUE DO UPDATE SET
				name = EXCLUDED.name, capacity_bytes = EXCLUDED.capacity_bytes,
				capabilities = EXCLUDED.capabilities,
				lifecycle = 'active', updated_at = EXCLUDED.updated_at`, id, providerID,
				storage.ID, storage.ID, dbBytes(storage.TotalBytes), textArray(capabilities), now, now)
		} else {
			_, err = tx.rw.ExecContext(ctx, `INSERT INTO storage_pools (
				id, provider_id, host_id, name, shared, backend_identity,
				capacity_bytes, capabilities, lifecycle, created_at, updated_at
			) VALUES (?, ?, ?, ?, FALSE, ?, ?, ?, 'active', ?, ?)
			ON CONFLICT (provider_id, host_id, backend_identity) WHERE shared = FALSE DO UPDATE SET
				name = EXCLUDED.name, capacity_bytes = EXCLUDED.capacity_bytes,
				capabilities = EXCLUDED.capabilities,
				lifecycle = 'active', updated_at = EXCLUDED.updated_at`, id, providerID, hostID,
				storage.ID, storage.ID, dbBytes(storage.TotalBytes), textArray(capabilities), now, now)
		}
		if err != nil {
			return dbError(err)
		}
	}
	if _, err := tx.rw.ExecContext(ctx, `UPDATE storage_pools AS pool
		SET lifecycle = 'disabled', updated_at = ?
		WHERE pool.provider_id = ? AND pool.host_id = ? AND pool.shared = FALSE
		  AND pool.lifecycle = 'active' AND NOT EXISTS (
			SELECT 1 FROM pve_storage_inventory inventory
			WHERE inventory.provider_id = pool.provider_id AND inventory.host_id = pool.host_id
			  AND inventory.storage_id = pool.backend_identity AND inventory.shared = FALSE
			  AND inventory.active = TRUE AND inventory.enabled = TRUE
			  AND inventory.total_bytes > 0 AND cardinality(inventory.content) > 0
		  )`, now, providerID, hostID); err != nil {
		return dbError(err)
	}
	if _, err := tx.rw.ExecContext(ctx, `UPDATE storage_pools AS pool
		SET lifecycle = 'disabled', updated_at = ?
		WHERE pool.provider_id = ? AND pool.shared = TRUE AND pool.lifecycle = 'active'
		  AND NOT EXISTS (
			SELECT 1 FROM pve_storage_inventory inventory
			WHERE inventory.provider_id = pool.provider_id
			  AND inventory.storage_id = pool.backend_identity AND inventory.shared = TRUE
			  AND inventory.active = TRUE AND inventory.enabled = TRUE
			  AND inventory.total_bytes > 0 AND cardinality(inventory.content) > 0
		  )`, now, providerID); err != nil {
		return dbError(err)
	}
	return nil
}

// Retirement removes placement targets, never the administrator's files. Old
// repository revisions remain readable for backups executed on other Hosts.
func (tx *PlatformTx) retireHostStorage(ctx context.Context, hostID domain.HostID) error {
	if _, err := tx.rw.ExecContext(ctx, `UPDATE storage_pools SET lifecycle = 'retired', updated_at = ?
		WHERE provider_id = (SELECT provider_id FROM hosts WHERE id = ?) AND lifecycle <> 'retired'`,
		databaseTime(tx.now), hostID); err != nil {
		return dbError(err)
	}
	if _, err := tx.rw.ExecContext(ctx, `UPDATE storage_locations AS location
		SET lifecycle = 'retired', active = FALSE, updated_at = ?
		WHERE location.host_id = ? AND location.lifecycle <> 'retired'`,
		databaseTime(tx.now), hostID); err != nil {
		return dbError(err)
	}
	_, err := tx.rw.ExecContext(ctx, `UPDATE backup_repositories AS repository
		SET lifecycle = 'retired', updated_at = ?
		WHERE repository.lifecycle <> 'retired' AND EXISTS (
			SELECT 1 FROM backup_repository_revisions revision
			WHERE revision.repository_id = repository.id AND revision.host_id = ?
			AND revision.revision_number = (SELECT MAX(latest.revision_number)
				FROM backup_repository_revisions latest WHERE latest.repository_id = repository.id)
		)`, databaseTime(tx.now), hostID)
	return dbError(err)
}

// StorageLocationCreate is a Node-verified Native storage root. The caller
// cannot synthesize these facts from a path string alone.
type StorageLocationCreate struct {
	ProviderID     domain.ProviderID
	HostID         domain.HostID
	Name           string
	RootPath       string
	MountIdentity  string
	Filesystem     string
	Device         string
	CapacityBytes  domain.Bytes
	UsedBytes      domain.Bytes
	AvailableBytes domain.Bytes
	Qualification  domain.StorageQualification
	ObservedAt     time.Time
}

// CreateStorageLocation persists one exact Node observation.
func (tx *PlatformTx) CreateStorageLocation(ctx context.Context,
	input StorageLocationCreate) (domain.StorageLocation, error) {
	if err := validateDisplayName(input.Name, "storage location name"); err != nil {
		return domain.StorageLocation{}, err
	}
	if input.ProviderID == "" || input.HostID == 0 || input.CapacityBytes == 0 ||
		!filepath.IsAbs(input.RootPath) || filepath.Clean(input.RootPath) != input.RootPath || input.RootPath == "/" ||
		len(input.RootPath) > 4096 || len(input.MountIdentity) != 71 || !strings.HasPrefix(input.MountIdentity, "sha256:") ||
		input.Filesystem == "" || len(input.Filesystem) > 64 || input.Device == "" || len(input.Device) > 128 {
		return domain.StorageLocation{}, fmt.Errorf("%w: verified StorageLocation facts are invalid", ErrInvalid)
	}
	if input.UsedBytes > input.CapacityBytes || input.AvailableBytes > input.CapacityBytes ||
		input.ObservedAt.IsZero() || input.ObservedAt.Before(tx.now.Add(-5*time.Minute)) ||
		input.ObservedAt.After(tx.now.Add(time.Minute)) {
		return domain.StorageLocation{}, fmt.Errorf("%w: StorageLocation observation is stale or invalid", ErrInvalid)
	}
	var available int
	if err := tx.rw.QueryRowContext(ctx, `SELECT COUNT(*) FROM hosts host
		JOIN providers provider ON provider.id = host.provider_id
		WHERE host.id = ? AND host.provider_id = ? AND host.profile = 'native_qemu'
		  AND host.lifecycle = 'enrolled' AND provider.kind = 'native_qemu'
		  AND provider.state = 'active'`, input.HostID, input.ProviderID).Scan(&available); err != nil {
		return domain.StorageLocation{}, err
	}
	if available != 1 {
		return domain.StorageLocation{}, fmt.Errorf("%w: Native Host is unavailable", ErrConflict)
	}
	if input.Qualification.Validate() != nil || input.Qualification.QualifiedAt.Before(input.ObservedAt) ||
		input.Qualification.QualifiedAt.Before(tx.now.Add(-5*time.Minute)) ||
		input.Qualification.QualifiedAt.After(tx.now.Add(time.Minute)) {
		return domain.StorageLocation{}, fmt.Errorf("%w: storage qualification is stale or invalid", ErrInvalid)
	}
	var count int
	if err := tx.rw.QueryRowContext(ctx, `SELECT COUNT(*) FROM storage_locations
		WHERE host_id = ? AND lifecycle = 'active'`, input.HostID).Scan(&count); err != nil {
		return domain.StorageLocation{}, err
	}
	if count >= nodeproto.MaximumInventoryStorages {
		return domain.StorageLocation{}, fmt.Errorf("%w: Native storage locations exceed the Node inventory limit", ErrCapacity)
	}
	rawQualification, err := json.Marshal(input.Qualification)
	if err != nil {
		return domain.StorageLocation{}, err
	}
	id, err := newID("location")
	if err != nil {
		return domain.StorageLocation{}, err
	}
	now := databaseTime(tx.now)
	if _, err := tx.rw.ExecContext(ctx, `INSERT INTO storage_locations (
		id, provider_id, host_id, name, root_path, mount_identity, filesystem, device,
		active, capacity_bytes, used_bytes, available_bytes, qualification_json,
		lifecycle, created_at, observed_at, updated_at
	) VALUES (?, ?, ?, ?, ?, ?, ?, ?, TRUE, ?, ?, ?, ?, 'active', ?, ?, ?)`, id, input.ProviderID,
		input.HostID, input.Name, input.RootPath, input.MountIdentity, input.Filesystem, input.Device,
		dbBytes(input.CapacityBytes), dbBytes(input.UsedBytes), dbBytes(input.AvailableBytes), string(rawQualification),
		now, databaseTime(input.ObservedAt), now); err != nil {
		return domain.StorageLocation{}, dbError(err)
	}
	return domain.StorageLocation{ID: domain.StorageLocationID(id), ProviderID: input.ProviderID,
		HostID: input.HostID, Name: input.Name, RootPath: input.RootPath,
		MountIdentity: input.MountIdentity, Filesystem: input.Filesystem, Device: input.Device,
		Active: true, CapacityBytes: input.CapacityBytes, UsedBytes: input.UsedBytes,
		AvailableBytes: input.AvailableBytes, Qualification: input.Qualification, ObservedAt: input.ObservedAt,
		Lifecycle: domain.ResourceLifecycleActive, CreatedAt: tx.now, UpdatedAt: tx.now}, nil
}

func (tx *PlatformTx) reserveVolumeAt(ctx context.Context, operationID domain.OperationID,
	serverID domain.ServerID, storage domain.StorageRef, id, marker, format, role string,
	deviceIndex uint8, size domain.Bytes) (domain.Volume, error) {
	return tx.reserveVolumeReplacing(ctx, operationID, serverID, storage, id, marker,
		format, role, deviceIndex, size, "")
}

func (tx *PlatformTx) reserveVolumeReplacing(ctx context.Context, operationID domain.OperationID,
	serverID domain.ServerID, storage domain.StorageRef, id, marker, format, role string,
	deviceIndex uint8, size domain.Bytes, replacedVolumeID string) (domain.Volume, error) {
	if err := tx.requireOperationResourceLock(ctx, operationID, domain.ResourceKindServer, string(serverID)); err != nil {
		return domain.Volume{}, err
	}
	if storage.Validate() != nil || id == "" || marker == "" || size == 0 || !allowedVolumeFormat(format) ||
		!validVolumeDeviceIndex(role, deviceIndex) {
		return domain.Volume{}, fmt.Errorf("%w: Volume size, format, or role is invalid", ErrInvalid)
	}
	if err := tx.requireStorageCapacityExcluding(ctx, storage, size, replacedVolumeID); err != nil {
		return domain.Volume{}, err
	}
	return tx.insertReservedVolume(ctx, operationID, serverID, storage, id, marker, format, role, deviceIndex, size)
}

func (tx *PlatformTx) insertReservedVolume(ctx context.Context, operationID domain.OperationID,
	serverID domain.ServerID, storage domain.StorageRef, id, marker, format, role string,
	deviceIndex uint8, size domain.Bytes) (domain.Volume, error) {
	objectPath := ""
	sourceKind := domain.VolumeSourcePVE
	if storage.LocationID != "" {
		sourceKind = domain.VolumeSourceFile
		extension := format
		if role == "cloud_init" {
			extension = "iso"
		} else if role == "nvram" {
			extension = "fd"
		}
		objectPath = id + "." + marker + "." + extension
	}
	now := databaseTime(tx.now)
	_, err := tx.rw.ExecContext(ctx, `INSERT INTO volumes (
		id, server_id, storage_pool_id, storage_location_id, binding_generation, backend_object_id, object_path,
		source_kind, ownership_marker, format, role, device_index, size_bytes, allocated_bytes,
		backing_state, backing_chain_json, bitmaps_json, lifecycle, operation_id,
		created_at, updated_at
	) VALUES (?, ?, ?, ?, 0, '', ?, ?, ?, ?, ?, ?, ?, ?, 'none', '[]', '[]', 'reserved', ?, ?, ?)`,
		id, serverID, nullStoragePoolID(storage.PoolID), nullStorageLocationID(storage.LocationID), objectPath,
		sourceKind, marker, format, role, deviceIndex, dbBytes(size), dbBytes(0), operationID, now, now)
	if err != nil {
		return domain.Volume{}, dbError(err)
	}
	return domain.Volume{
		ID: id, ServerID: serverID, Storage: storage, SourceKind: sourceKind,
		ObjectPath: objectPath, OwnershipMarker: marker, Format: format, Role: role,
		DeviceIndex: deviceIndex, SizeBytes: size, BackingState: domain.VolumeBackingNone,
		Lifecycle:   domain.VolumeLifecycleReserved,
		OperationID: operationID, CreatedAt: tx.now, UpdatedAt: tx.now,
	}, nil
}

// ActivateVolume binds a reservation to the confirmed backend incarnation exactly once.
func (tx *PlatformTx) ActivateVolume(ctx context.Context, operationID domain.OperationID, volumeID, backendObjectID string, generation uint64) (domain.Volume, error) {
	if backendObjectID == "" || len(backendObjectID) > 512 || generation == 0 {
		return domain.Volume{}, fmt.Errorf("%w: backend Volume identity is invalid", ErrInvalid)
	}
	var valid int
	if err := tx.rw.QueryRowContext(ctx, `SELECT COUNT(*) FROM volumes volume
		JOIN server_bindings binding ON binding.server_id = volume.server_id
		LEFT JOIN storage_pools pool ON pool.id = volume.storage_pool_id
		LEFT JOIN storage_locations location ON location.id = volume.storage_location_id
		WHERE volume.id = ? AND volume.operation_id = ? AND volume.lifecycle = 'reserved'
		  AND binding.generation = ? AND binding.unbound_at IS NULL
		  AND ((pool.id IS NOT NULL AND pool.provider_id = binding.provider_id
		        AND (pool.shared = TRUE OR pool.host_id = binding.host_id))
		    OR (location.id IS NOT NULL AND location.provider_id = binding.provider_id
		        AND location.host_id = binding.host_id))
		  AND (volume.storage_pool_id IS NOT NULL OR volume.object_path = ?)`,
		volumeID, operationID, generation, backendObjectID).Scan(&valid); err != nil {
		return domain.Volume{}, err
	}
	if valid != 1 {
		return domain.Volume{}, fmt.Errorf("%w: Volume reservation does not match the current Binding", ErrConflict)
	}
	result, err := tx.rw.ExecContext(ctx, `UPDATE volumes SET
		binding_generation = ?, backend_object_id = CASE WHEN storage_pool_id IS NOT NULL THEN ? ELSE '' END,
		lifecycle = 'active', updated_at = ?
		WHERE id = ? AND operation_id = ? AND lifecycle = 'reserved'`,
		generation, backendObjectID, databaseTime(tx.now), volumeID, operationID)
	if err != nil {
		return domain.Volume{}, dbError(err)
	}
	if err := requireChanged(result); err != nil {
		return domain.Volume{}, fmt.Errorf("%w: Volume reservation is unavailable", ErrConflict)
	}
	return tx.getVolume(ctx, volumeID)
}

// updateNativeVolumeFacts records only exact Node readback for an already
// reserved or active file object. It cannot retarget the object or introduce a
// backing Location outside the current Provider and Host.
func (tx *PlatformTx) updateNativeVolumeFacts(ctx context.Context,
	volumeID string, fact nodeproto.NativeVolumeFact) error {
	if fact.VolumeID != volumeID || fact.Validate() != nil {
		return fmt.Errorf("%w: Native Volume storage fact is invalid", ErrInvalid)
	}
	var providerID domain.ProviderID
	var hostID domain.HostID
	var objectPath, format, currentBackingState, currentBacking, currentBitmaps string
	var sizeRaw, currentAllocated databaseBytes
	if err := tx.rw.QueryRowContext(ctx, `SELECT location.provider_id, location.host_id,
		volume.object_path, volume.format, volume.size_bytes, volume.allocated_bytes,
		volume.backing_state, volume.backing_chain_json, volume.bitmaps_json
		FROM volumes volume JOIN storage_locations location ON location.id = volume.storage_location_id
		WHERE volume.id = ? AND volume.source_kind = 'file'
		  AND volume.lifecycle IN ('reserved', 'active', 'detached', 'uncertain')`, volumeID).Scan(
		&providerID, &hostID, &objectPath, &format, &sizeRaw, &currentAllocated,
		&currentBackingState, &currentBacking, &currentBitmaps); err != nil {
		if errorsIsNoRows(err) {
			return fmt.Errorf("%w: Native Volume is unavailable", ErrConflict)
		}
		return err
	}
	size, err := readDBBytes(sizeRaw)
	if err != nil {
		return err
	}
	if fact.LocationID == "" || fact.ObjectPath != objectPath ||
		fact.Format != format || fact.VirtualBytes != size {
		return fmt.Errorf("%w: Native Volume storage fact differs from its reservation", ErrConflict)
	}
	for _, backing := range fact.BackingChain {
		var count int
		if err := tx.rw.QueryRowContext(ctx, `SELECT COUNT(*) FROM storage_locations
			WHERE id = ? AND provider_id = ? AND host_id = ? AND lifecycle = 'active'`,
			backing.LocationID, providerID, hostID).Scan(&count); err != nil {
			return err
		}
		if count != 1 {
			return fmt.Errorf("%w: Native Volume backing Location is unavailable", ErrConflict)
		}
	}
	backing, err := json.Marshal(nonNilVolumeBacking(fact.BackingChain))
	if err != nil {
		return err
	}
	bitmaps, err := json.Marshal(nonNilVolumeBitmaps(fact.Bitmaps))
	if err != nil {
		return err
	}
	currentAllocatedBytes, err := readDBBytes(currentAllocated)
	if err != nil {
		return err
	}
	allocated := dbBytes(fact.AllocatedBytes)
	if currentAllocatedBytes == fact.AllocatedBytes && currentBackingState == string(fact.BackingState) &&
		currentBacking == string(backing) && currentBitmaps == string(bitmaps) {
		return nil
	}
	result, err := tx.rw.ExecContext(ctx, `UPDATE volumes SET allocated_bytes = ?, backing_state = ?,
		backing_chain_json = ?, bitmaps_json = ?, updated_at = ?
		WHERE id = ? AND storage_location_id = ? AND object_path = ? AND format = ? AND size_bytes = ?`,
		allocated, fact.BackingState, string(backing), string(bitmaps),
		databaseTime(tx.now), volumeID, fact.LocationID, fact.ObjectPath, fact.Format, dbBytes(fact.VirtualBytes))
	if err != nil {
		return dbError(err)
	}
	if err := requireChanged(result); err != nil {
		return fmt.Errorf("%w: Native Volume storage fact changed", ErrConflict)
	}
	return nil
}

func nonNilVolumeBacking(values []domain.VolumeBacking) []domain.VolumeBacking {
	if values == nil {
		return []domain.VolumeBacking{}
	}
	return values
}

func nonNilVolumeBitmaps(values []domain.VolumeBitmap) []domain.VolumeBitmap {
	if values == nil {
		return []domain.VolumeBitmap{}
	}
	return values
}

// MarkVolumeDeleted records backend-confirmed deletion without removing history.
func (tx *PlatformTx) MarkVolumeDeleted(ctx context.Context, volumeID string, generation uint64) error {
	if _, err := tx.rw.ExecContext(ctx, `DELETE FROM volume_image_refs
		WHERE volume_id = ? AND EXISTS (
			SELECT 1 FROM volumes WHERE id = volume_image_refs.volume_id
			  AND binding_generation = ? AND lifecycle IN ('active', 'detached', 'uncertain')
		)`, volumeID, generation); err != nil {
		return dbError(err)
	}
	result, err := tx.rw.ExecContext(ctx, `UPDATE volumes SET lifecycle = 'deleted', deleted_at = ?, updated_at = ?
		WHERE id = ? AND binding_generation = ? AND lifecycle IN ('active', 'detached', 'uncertain')
		`,
		databaseTime(tx.now), databaseTime(tx.now), volumeID, generation)
	if err != nil {
		return dbError(err)
	}
	if err := requireChanged(result); err != nil {
		return fmt.Errorf("%w: Volume is still referenced or generation changed", ErrConflict)
	}
	return nil
}

// Platform-owned seed and firmware volumes consume physical space only.
func planStorageBytes(ctx context.Context, q sqlQueryer, serverID domain.ServerID) (domain.Bytes, error) {
	var used domain.Bytes
	err := q.QueryRowContext(ctx, `SELECT COALESCE(sum(COALESCE(pending_size_bytes, size_bytes)), 0)::text
		FROM volumes WHERE server_id = ? AND role IN ('system', 'data')
		  AND lifecycle NOT IN ('released', 'deleted')`, serverID).Scan(&used)
	return used, err
}

func (tx *PlatformTx) requireStorageCapacity(ctx context.Context, storage domain.StorageRef, additional domain.Bytes) error {
	return tx.requireStorageCapacityExcluding(ctx, storage, additional, "")
}

func (tx *PlatformTx) requireStorageCapacityExcluding(ctx context.Context, storage domain.StorageRef,
	additional domain.Bytes, excludeVolumeID string) error {
	if storage.Validate() != nil {
		return fmt.Errorf("%w: storage identity is invalid", ErrInvalid)
	}
	var fits bool
	err := tx.rw.QueryRowContext(ctx, `WITH capacity AS (
		SELECT capacity_bytes FROM storage_pools WHERE id = @pool AND lifecycle = 'active'
		UNION ALL
		SELECT capacity_bytes FROM storage_locations WHERE id = @location AND lifecycle = 'active'
	), allocations(bytes) AS (
		SELECT COALESCE(v.pending_size_bytes, growth.requested_size, v.size_bytes)
		FROM volumes v LEFT JOIN plan_disk_growth growth ON growth.volume_id = v.id
		WHERE (v.storage_pool_id = @pool OR v.storage_location_id = @location)
		  AND v.lifecycle NOT IN ('released', 'deleted') AND v.id <> @replaced
		UNION ALL
		SELECT storage_bytes FROM server_preallocations
		WHERE (storage_pool_id = @pool OR storage_location_id = @location) AND operation_id IS NULL
		UNION ALL
		SELECT target.size_bytes
		FROM live_migration_volume_targets target
		JOIN live_migration_sessions session ON session.id = target.session_id
		WHERE target.destination_location_id = @location AND session.state NOT IN ('succeeded', 'failed', 'resolved')
		UNION ALL
		SELECT GREATEST((source->>'size_bytes')::numeric - CASE
			WHEN volume.storage_pool_id = @pool OR volume.storage_location_id = @location
			THEN volume.size_bytes ELSE 0 END, 0)
		FROM operations operation
		JOIN operation_resources resource ON resource.operation_id = operation.id AND resource.resource_kind = 'volume'
		JOIN volumes volume ON volume.id = resource.resource_id
		JOIN backups backup ON backup.id = operation.input_json->>'backup_id'
		CROSS JOIN LATERAL jsonb_array_elements(backup.volume_manifest_json) source
		WHERE operation.type = 'backup.restore' AND operation.state NOT IN ('succeeded', 'failed', 'cancelled')
		  AND (operation.input_json->>'destination_storage_pool_id' = @pool
		    OR volume.storage_location_id = @location AND COALESCE(operation.input_json->>'destination_storage_pool_id', '') = '')
		  AND source->>'role' = volume.role AND (source->>'device_index')::bigint = volume.device_index
	)
	SELECT (SELECT COALESCE(sum(bytes), 0) FROM allocations) + CAST(@additional AS numeric) <= capacity_bytes
	FROM capacity`, sql.Named("pool", nullStoragePoolID(storage.PoolID)), sql.Named("location", nullStorageLocationID(storage.LocationID)),
		sql.Named("replaced", excludeVolumeID), sql.Named("additional", dbBytes(additional))).Scan(&fits)
	if errorsIsNoRows(err) {
		return fmt.Errorf("%w: storage target is unavailable", ErrInvalid)
	}
	if err != nil {
		return err
	}
	if !fits {
		return fmt.Errorf("%w: storage capacity is exhausted", ErrConflict)
	}
	return nil
}

func (tx *PlatformTx) getVolume(ctx context.Context, id string) (domain.Volume, error) {
	var volume domain.Volume
	var rawSize databaseBytes
	var rawAllocated databaseBytes
	var rawPending databaseBytes
	var rawBacking, rawBitmaps string
	var createdAt, updatedAt time.Time
	var deletedAt sql.NullTime
	var resizeOperation sql.NullString
	var poolID, locationID sql.NullString
	if err := tx.rw.QueryRowContext(ctx, `SELECT
		id, server_id, storage_pool_id, storage_location_id, binding_generation, backend_object_id, object_path,
		source_kind, ownership_marker, format, role, device_index, size_bytes, allocated_bytes,
		backing_state, backing_chain_json, bitmaps_json, pending_size_bytes,
		resize_operation_id, lifecycle, operation_id,
		created_at, updated_at, deleted_at
		FROM volumes WHERE id = ?`, id).Scan(
		&volume.ID, &volume.ServerID, &poolID, &locationID, &volume.BindingGeneration,
		&volume.BackendObjectID, &volume.ObjectPath, &volume.SourceKind, &volume.OwnershipMarker,
		&volume.Format, &volume.Role, &volume.DeviceIndex, &rawSize, &rawAllocated,
		&volume.BackingState, &rawBacking, &rawBitmaps, &rawPending, &resizeOperation,
		&volume.Lifecycle, &volume.OperationID, &createdAt, &updatedAt, &deletedAt,
	); err != nil {
		if errorsIsNoRows(err) {
			return domain.Volume{}, ErrNotFound
		}
		return domain.Volume{}, err
	}
	if poolID.Valid {
		volume.Storage.PoolID = domain.StoragePoolID(poolID.String)
	}
	if locationID.Valid {
		volume.Storage.LocationID = domain.StorageLocationID(locationID.String)
	}
	if volume.Storage.Validate() != nil {
		return domain.Volume{}, fmt.Errorf("stored Volume storage identity is invalid")
	}
	var err error
	volume.SizeBytes, err = readDBBytes(rawSize)
	if err != nil {
		return domain.Volume{}, err
	}
	volume.AllocatedBytes, err = readDBBytes(rawAllocated)
	if err != nil || json.Unmarshal([]byte(rawBacking), &volume.BackingChain) != nil ||
		json.Unmarshal([]byte(rawBitmaps), &volume.Bitmaps) != nil || volume.ValidateObjectFacts() != nil {
		return domain.Volume{}, fmt.Errorf("stored Volume object facts are invalid")
	}
	if rawPending.valid {
		pending, pendingErr := readDBBytes(rawPending)
		if pendingErr != nil {
			return domain.Volume{}, pendingErr
		}
		volume.PendingSizeBytes = &pending
	}
	if resizeOperation.Valid {
		volume.ResizeOperationID = domain.OperationID(resizeOperation.String)
	}
	volume.CreatedAt, err = readTime(createdAt)
	if err != nil {
		return domain.Volume{}, err
	}
	volume.UpdatedAt, err = readTime(updatedAt)
	if err != nil {
		return domain.Volume{}, err
	}
	volume.DeletedAt, err = timePtr(deletedAt)
	return volume, err
}

func allowedVolumeFormat(value string) bool {
	return value == "qcow2" || value == "raw" || value == "pve_managed"
}

func validVolumeDeviceIndex(role string, index uint8) bool {
	switch role {
	case "system", "nvram":
		return index == 0
	case "data":
		return index >= 1 && index <= 31
	case "cloud_init":
		return index == 32
	default:
		return false
	}
}

func storageCapabilities(values []string) ([]string, error) {
	if len(values) > 32 {
		return nil, fmt.Errorf("too many values")
	}
	canonical := append([]string(nil), values...)
	slices.Sort(canonical)
	for index, value := range canonical {
		if value == "" || len(value) > 64 || strings.TrimSpace(value) != value || index > 0 && value == canonical[index-1] {
			return nil, fmt.Errorf("value is empty, duplicated, or too long")
		}
	}
	return canonical, nil
}

func nullStoragePoolID(value domain.StoragePoolID) any {
	if value == "" {
		return nil
	}
	return value
}

func nullStorageLocationID(value domain.StorageLocationID) any {
	if value == "" {
		return nil
	}
	return value
}

func scannedStorageRef(poolID, locationID sql.NullString) (domain.StorageRef, error) {
	ref := domain.StorageRef{}
	if poolID.Valid {
		ref.PoolID = domain.StoragePoolID(poolID.String)
	}
	if locationID.Valid {
		ref.LocationID = domain.StorageLocationID(locationID.String)
	}
	if err := ref.Validate(); err != nil {
		return domain.StorageRef{}, fmt.Errorf("stored storage identity is invalid")
	}
	return ref, nil
}
