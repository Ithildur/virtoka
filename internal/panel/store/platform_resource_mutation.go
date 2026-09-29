package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/nodeproto"
)

// CreateVolumeGrowthIntent atomically records the Operation and reserves the
// additional pool capacity without claiming that the backend already grew.
func (s *Platform) CreateVolumeGrowthIntent(ctx context.Context, create domain.OperationCreate,
	volumeID string, requested domain.Bytes) (domain.Operation, bool, error) {
	var operation domain.Operation
	var reused bool
	err := s.Write(ctx, func(tx *PlatformTx) error {
		var err error
		operation, reused, err = tx.submitHardwareChange(ctx, create, nil, func() (domain.Operation, bool, error) {
			return tx.createVolumeGrowthIntent(ctx, create, volumeID, requested)
		})
		return err
	})
	if err != nil {
		return domain.Operation{}, false, err
	}
	return operation, reused, nil
}

func (tx *PlatformTx) createVolumeGrowthIntent(ctx context.Context, create domain.OperationCreate,
	volumeID string, requested domain.Bytes) (domain.Operation, bool, error) {
	operation, reused, err := tx.CreateOperation(ctx, create)
	if err != nil {
		return domain.Operation{}, false, err
	}
	if reused {
		return operation, reused, nil
	}
	volume, err := tx.getVolume(ctx, volumeID)
	if err != nil {
		return domain.Operation{}, false, err
	}
	if operation.Type != domain.OperationTypeServerVolumeGrow || volume.ServerID == "" ||
		volume.Lifecycle != domain.VolumeLifecycleActive || volume.BindingGeneration != operation.BindingGeneration ||
		volume.Role != "system" && volume.Role != "data" ||
		volume.PendingSizeBytes != nil || requested <= volume.SizeBytes || requested > 1<<50 ||
		uint64(requested)%(1<<20) != 0 {
		return domain.Operation{}, false, fmt.Errorf("%w: Volume cannot be expanded from the current revision", ErrConflict)
	}
	if err := tx.requireOperationResourceLock(ctx, operation.ID, domain.ResourceKindServer, string(volume.ServerID)); err != nil {
		return domain.Operation{}, false, err
	}
	if err := tx.requireOperationResourceLock(ctx, operation.ID, domain.ResourceKindVolume, volume.ID); err != nil {
		return domain.Operation{}, false, err
	}
	binding, _, _, err := tx.requireMutationTarget(ctx, volume.ServerID, operation.BindingGeneration,
		domain.CapabilityStorageWrite)
	if err != nil {
		return domain.Operation{}, false, err
	}
	if err := tx.requirePlanStorage(ctx, volume.ServerID, requested-volume.SizeBytes); err != nil {
		return domain.Operation{}, false, err
	}
	if err := tx.requireStorageCapacity(ctx, volume.Storage, requested-volume.SizeBytes); err != nil {
		return domain.Operation{}, false, err
	}
	if binding.Native != nil {
		state, stateErr := tx.nativeConfigState(ctx, volume.ServerID)
		if stateErr != nil {
			return domain.Operation{}, false, stateErr
		}
		if state.Committed.BindingGeneration != binding.Generation {
			return domain.Operation{}, false, fmt.Errorf("%w: Native configuration Binding changed", ErrConflict)
		}
		if _, exists := nativeDiskAttachment(state.Committed.Config, volume.ID); !exists {
			return domain.Operation{}, false, fmt.Errorf("%w: Native disk attachment is unavailable", ErrConflict)
		}
	}
	result, err := tx.rw.ExecContext(ctx, `UPDATE volumes SET pending_size_bytes = ?,
			resize_operation_id = ?, resize_state = 'reserved', updated_at = ?
			WHERE id = ? AND lifecycle = 'active' AND binding_generation = ?
			  AND pending_size_bytes IS NULL AND resize_operation_id IS NULL AND resize_state IS NULL`,
		dbBytes(requested), operation.ID, databaseTime(tx.now), volume.ID, operation.BindingGeneration)
	if err != nil {
		return domain.Operation{}, false, dbError(err)
	}
	if err := requireChanged(result); err != nil {
		return domain.Operation{}, false, fmt.Errorf("%w: Volume growth revision changed", ErrConflict)
	}
	return operation, reused, nil
}

// CreateMediaMountIntent fixes the target Host copy for one ISO revision. The
// dispatcher waits for a staged copy before sending the mount to the Node.
func (s *Platform) CreateMediaMountIntent(ctx context.Context, create domain.OperationCreate,
	revisionID domain.ImageRevisionID, slot uint8) (domain.Operation, bool, error) {
	var operation domain.Operation
	var reused bool
	err := s.Write(ctx, func(tx *PlatformTx) error {
		var err error
		operation, reused, err = tx.submitHardwareChange(ctx, create, nil, func() (domain.Operation, bool, error) {
			return tx.createMediaMountIntent(ctx, create, revisionID, slot, "")
		})
		return err
	})
	if err != nil {
		return domain.Operation{}, false, err
	}
	return operation, reused, nil
}

func (tx *PlatformTx) createMediaMountIntent(ctx context.Context, create domain.OperationCreate,
	revisionID domain.ImageRevisionID, slot uint8, preparedCopy string) (domain.Operation, bool, error) {
	operation, reused, err := tx.CreateOperation(ctx, create)
	if err != nil {
		return domain.Operation{}, false, err
	}
	if reused {
		return operation, reused, nil
	}
	if operation.Type != domain.OperationTypeServerMediaMount || slot > 3 {
		return domain.Operation{}, false, fmt.Errorf("%w: media mount intent is invalid", ErrInvalid)
	}
	serverID, err := singleServerResource(operation.Resources)
	if err != nil {
		return domain.Operation{}, false, err
	}
	binding, _, _, err := tx.requireMutationTarget(ctx, serverID, operation.BindingGeneration,
		domain.CapabilityMediaWrite)
	if err != nil {
		return domain.Operation{}, false, err
	}
	if binding.PVE != nil && binding.PVE.GuestType != domain.PVEGuestTypeQEMU {
		return domain.Operation{}, false, fmt.Errorf("%w: PVE LXC has no virtual optical drive", ErrInvalid)
	}
	if err := tx.requireOperationResourceLock(ctx, operation.ID, domain.ResourceKindServer, string(serverID)); err != nil {
		return domain.Operation{}, false, err
	}
	var copy imageCopyRecord
	var storage domain.StorageRef
	if preparedCopy != "" {
		// The hardware application selected and pinned this Host copy before shutdown.
		err = tx.rw.QueryRowContext(ctx, `SELECT id, storage_location_id, native_object_path FROM image_copies
			WHERE id = ? AND revision_id = ? AND state = 'ready'`, preparedCopy, revisionID).
			Scan(&copy.ID, &storage.LocationID, &copy.NativeObjectPath)
	} else {
		copy, storage, err = tx.prepareMediaCopy(ctx, operation, binding, revisionID)
	}
	if err != nil {
		return domain.Operation{}, false, err
	}
	if binding.Native != nil {
		state, err := tx.nativeConfigState(ctx, serverID)
		if err != nil {
			return domain.Operation{}, false, err
		}
		if state.Committed.BindingGeneration != binding.Generation {
			return domain.Operation{}, false, fmt.Errorf("%w: Native configuration Binding changed", ErrConflict)
		}
		if _, err := state.Committed.Config.NewMediaAttachment(slot,
			storage.LocationID, copy.NativeObjectPath); err != nil {
			return domain.Operation{}, false, fmt.Errorf("%w: %v", ErrConflict, err)
		}
	}
	assignmentID, err := newID("media")
	if err != nil {
		return domain.Operation{}, false, err
	}
	now := databaseTime(tx.now)
	_, err = tx.rw.ExecContext(ctx, `INSERT INTO server_media_assignments (
			id, server_id, binding_generation, slot, image_copy_id, state,
			mount_operation_id, created_at, updated_at
		) VALUES (?, ?, ?, ?, ?, 'mounting', ?, ?, ?)`, assignmentID, serverID,
		binding.Generation, slot, copy.ID, operation.ID, now, now)
	if err != nil {
		return domain.Operation{}, false, dbError(err)
	}
	return operation, reused, nil
}

func (tx *PlatformTx) prepareMediaCopy(ctx context.Context, operation domain.Operation, binding domain.ServerBinding, revisionID domain.ImageRevisionID) (imageCopyRecord, domain.StorageRef, error) {
	if err := tx.requirePlanMedia(ctx, binding.ServerID, revisionID); err != nil {
		return imageCopyRecord{}, domain.StorageRef{}, err
	}
	storage, err := tx.mediaImageStorage(ctx, binding, revisionID)
	if err != nil {
		return imageCopyRecord{}, storage, err
	}
	copy, err := tx.ensureImageCopy(ctx, operation, revisionID, storage, binding.ProviderID, binding.HostID)
	return copy, storage, err
}

func (tx *PlatformTx) mediaImageStorage(ctx context.Context, binding domain.ServerBinding,
	revisionID domain.ImageRevisionID) (domain.StorageRef, error) {
	if binding.Native != nil {
		var locationID domain.StorageLocationID
		err := tx.rw.QueryRowContext(ctx, `SELECT copy.storage_location_id FROM image_copies copy
			JOIN storage_locations location ON location.id = copy.storage_location_id
			WHERE copy.revision_id = ? AND copy.backend_kind = 'native_media' AND copy.state = 'ready'
			  AND location.provider_id = ? AND location.host_id = ? AND location.lifecycle = 'active'
			ORDER BY copy.id LIMIT 1`, revisionID, binding.ProviderID, binding.HostID).Scan(&locationID)
		if err == nil {
			return domain.StorageRef{LocationID: locationID}, nil
		}
		if !errorsIsNoRows(err) {
			return domain.StorageRef{}, err
		}
		err = tx.rw.QueryRowContext(ctx, `SELECT volume.storage_location_id FROM volumes volume
			JOIN storage_locations location ON location.id = volume.storage_location_id
			WHERE volume.server_id = ? AND volume.binding_generation = ? AND volume.role = 'system'
			  AND volume.lifecycle = 'active' AND location.provider_id = ? AND location.host_id = ?
			  AND location.lifecycle = 'active'`, binding.ServerID, binding.Generation,
			binding.ProviderID, binding.HostID).Scan(&locationID)
		if err != nil {
			if errorsIsNoRows(err) {
				return domain.StorageRef{}, fmt.Errorf("%w: no Native storage can cache this ISO", ErrConflict)
			}
			return domain.StorageRef{}, err
		}
		return domain.StorageRef{LocationID: locationID}, nil
	}
	if binding.PVE == nil || binding.PVE.GuestType != domain.PVEGuestTypeQEMU {
		return domain.StorageRef{}, fmt.Errorf("%w: current Server cannot mount CD/DVD media", ErrConflict)
	}
	var poolID domain.StoragePoolID
	err := tx.rw.QueryRowContext(ctx, `SELECT copy.storage_pool_id FROM image_copies copy
		JOIN storage_pools pool ON pool.id = copy.storage_pool_id
		WHERE copy.revision_id = ? AND copy.backend_kind = 'pve_media' AND copy.state = 'ready'
		  AND pool.provider_id = ? AND pool.lifecycle = 'active'
		  AND (pool.shared = TRUE OR pool.host_id = ?)
		ORDER BY copy.id LIMIT 1`, revisionID, binding.ProviderID, binding.HostID).Scan(&poolID)
	if err == nil {
		return domain.StorageRef{PoolID: poolID}, nil
	}
	if !errorsIsNoRows(err) {
		return domain.StorageRef{}, err
	}
	err = tx.rw.QueryRowContext(ctx, `SELECT pool.id FROM storage_pools pool
		LEFT JOIN volumes volume ON volume.storage_pool_id = pool.id AND volume.server_id = ?
		  AND volume.binding_generation = ? AND volume.role = 'system' AND volume.lifecycle = 'active'
		WHERE pool.provider_id = ? AND pool.lifecycle = 'active'
		  AND (pool.shared = TRUE OR pool.host_id = ?)
		  AND 'iso' = ANY(pool.capabilities)
		ORDER BY (volume.id IS NOT NULL) DESC, pool.id LIMIT 1`, binding.ServerID,
		binding.Generation, binding.ProviderID, binding.HostID).Scan(&poolID)
	if err != nil {
		if errorsIsNoRows(err) {
			return domain.StorageRef{}, fmt.Errorf("%w: no PVE storage can cache this ISO", ErrConflict)
		}
		return domain.StorageRef{}, err
	}
	return domain.StorageRef{PoolID: poolID}, nil
}

func (tx *PlatformTx) requirePlanMedia(ctx context.Context, serverID domain.ServerID,
	revisionID domain.ImageRevisionID) error {
	var allowed bool
	now := databaseTime(tx.now)
	if err := tx.rw.QueryRowContext(ctx, `SELECT EXISTS(
		SELECT 1 FROM server_entitlements entitlement
		JOIN plan_revisions plan_revision ON plan_revision.id = entitlement.plan_revision_id
		JOIN image_revisions image_revision ON image_revision.id = ?
		JOIN catalog_images image ON image.id = image_revision.image_id
		WHERE entitlement.server_id = ? AND entitlement.effective_from <= ?
		  AND (entitlement.effective_until IS NULL OR entitlement.effective_until > ?)
		  AND image.kind = 'install_media' AND image.lifecycle = 'active' AND image.enabled = TRUE
		  AND image_revision.retired_at IS NULL AND image_revision.format = 'iso'
		  AND (image.subscription_id IS NULL OR image.current_revision_id = image_revision.id)
		  AND image_revision.contract_json ->> 'purpose' = 'install_media'
		  AND EXISTS (SELECT 1 FROM jsonb_array_elements_text(plan_revision.spec_json #> '{media,allowed_image_ids}') AS permitted(value)
		    WHERE permitted.value = image.id) FOR SHARE OF image
	)`, revisionID, serverID, now, now).Scan(&allowed); err != nil {
		return err
	}
	if !allowed {
		return fmt.Errorf("%w: CD/DVD image is not allowed by the current Plan", ErrConflict)
	}
	return nil
}

// CreateMediaEjectIntent marks one exact mounted assignment as pending eject.
func (s *Platform) CreateMediaEjectIntent(ctx context.Context, create domain.OperationCreate,
	assignmentID string) (domain.Operation, bool, error) {
	var operation domain.Operation
	var reused bool
	err := s.Write(ctx, func(tx *PlatformTx) error {
		var err error
		operation, reused, err = tx.submitHardwareChange(ctx, create, nil, func() (domain.Operation, bool, error) {
			return tx.createMediaEjectIntent(ctx, create, assignmentID)
		})
		return err
	})
	if err != nil {
		return domain.Operation{}, false, err
	}
	return operation, reused, nil
}

func (tx *PlatformTx) createMediaEjectIntent(ctx context.Context, create domain.OperationCreate,
	assignmentID string) (domain.Operation, bool, error) {
	operation, reused, err := tx.CreateOperation(ctx, create)
	if err != nil {
		return domain.Operation{}, false, err
	}
	if reused {
		return operation, reused, nil
	}
	assignment, err := tx.getMediaAssignment(ctx, assignmentID)
	if err != nil {
		return domain.Operation{}, false, err
	}
	if operation.Type != domain.OperationTypeServerMediaEject || assignment.State != domain.MediaAssignmentMounted ||
		assignment.BindingGeneration != operation.BindingGeneration {
		return domain.Operation{}, false, fmt.Errorf("%w: media assignment is not mounted on the current revision", ErrConflict)
	}
	if err := tx.requireOperationResourceLock(ctx, operation.ID, domain.ResourceKindServer, string(assignment.ServerID)); err != nil {
		return domain.Operation{}, false, err
	}
	if err := tx.requireOperationResourceLock(ctx, operation.ID, domain.ResourceKindMediaAssignment, assignment.ID); err != nil {
		return domain.Operation{}, false, err
	}
	binding, _, _, err := tx.requireMutationTarget(ctx, assignment.ServerID,
		operation.BindingGeneration, domain.CapabilityMediaWrite)
	if err != nil {
		return domain.Operation{}, false, err
	}
	if binding.PVE != nil && binding.PVE.GuestType != domain.PVEGuestTypeQEMU {
		return domain.Operation{}, false, fmt.Errorf("%w: PVE LXC has no virtual optical drive", ErrInvalid)
	}
	if binding.Native != nil {
		state, stateErr := tx.nativeConfigState(ctx, assignment.ServerID)
		if stateErr != nil {
			return domain.Operation{}, false, stateErr
		}
		if state.Committed.BindingGeneration != binding.Generation {
			return domain.Operation{}, false, fmt.Errorf("%w: Native configuration Binding changed", ErrConflict)
		}
		var objectID string
		if err := tx.rw.QueryRowContext(ctx, `SELECT native_object_path FROM image_copies
				WHERE id = ? AND backend_kind = 'native_media' AND state = 'ready'`,
			assignment.ImageCopyID).Scan(&objectID); err != nil {
			if errorsIsNoRows(err) {
				return domain.Operation{}, false, fmt.Errorf("%w: mounted ISO copy is unavailable", ErrConflict)
			}
			return domain.Operation{}, false, err
		}
		attachment, exists := nativeMediaAttachment(state.Committed.Config, assignment.Slot)
		if !exists || attachment.Management.Level == domain.NativeManagementPreservedOnly ||
			attachment.ObjectPath != objectID {
			return domain.Operation{}, false, fmt.Errorf("%w: Native media attachment is not writable", ErrConflict)
		}
	}
	result, err := tx.rw.ExecContext(ctx, `UPDATE server_media_assignments SET
			state = 'ejecting', eject_operation_id = ?, updated_at = ?
			WHERE id = ? AND state = 'mounted' AND binding_generation = ? AND eject_operation_id IS NULL`,
		operation.ID, databaseTime(tx.now), assignment.ID, operation.BindingGeneration)
	if err != nil {
		return domain.Operation{}, false, dbError(err)
	}
	if err := requireChanged(result); err != nil {
		return domain.Operation{}, false, err
	}
	return operation, reused, nil
}

type nativeMediaCopyFact struct {
	ID         string
	RevisionID domain.ImageRevisionID
	Digest     string
	Size       domain.Bytes
	Storage    domain.StorageRef
	Location   nodeproto.NativeStorageTarget
	ObjectID   string
}

type pveMediaCopyFact struct {
	ID         string
	RevisionID domain.ImageRevisionID
	Digest     string
	Size       domain.Bytes
	PoolID     domain.StoragePoolID
	Storage    string
	VolumeID   string
}

func (tx *PlatformTx) pveMediaCopy(ctx context.Context, binding domain.ServerBinding,
	copyID string, revisionID domain.ImageRevisionID) (pveMediaCopyFact, error) {
	var fact pveMediaCopyFact
	var size databaseBytes
	err := tx.rw.QueryRowContext(ctx, `SELECT copy.id, copy.revision_id, revision.digest,
		revision.size_bytes, pool.id, pool.backend_identity, copy.pve_media_volume_id
		FROM image_copies copy
		JOIN image_revisions revision ON revision.id = copy.revision_id
		JOIN catalog_images image ON image.id = revision.image_id
		JOIN storage_pools pool ON pool.id = copy.storage_pool_id
		WHERE copy.id = ? AND revision.id = ? AND revision.format = 'iso' AND revision.retired_at IS NULL
		  AND revision.contract_json ->> 'purpose' = 'install_media'
		  AND image.lifecycle = 'active' AND copy.backend_kind = 'pve_media' AND copy.state = 'ready'
		  AND pool.provider_id = ? AND pool.lifecycle = 'active'
		  AND (pool.shared = TRUE OR pool.host_id = ?)`, copyID, revisionID, binding.ProviderID, binding.HostID).Scan(
		&fact.ID, &fact.RevisionID, &fact.Digest, &size, &fact.PoolID, &fact.Storage, &fact.VolumeID)
	if err != nil {
		if errorsIsNoRows(err) {
			return pveMediaCopyFact{}, fmt.Errorf("%w: ready PVE ISO copy is unavailable on the current Host", ErrConflict)
		}
		return pveMediaCopyFact{}, err
	}
	fact.Size, err = readDBBytes(size)
	if err != nil || !validStoredPVEVolumeID(fact.VolumeID, fact.Storage) || !strings.Contains(fact.VolumeID, ":iso/") {
		return pveMediaCopyFact{}, fmt.Errorf("%w: stored PVE ISO identity is invalid", ErrConflict)
	}
	return fact, nil
}

func (tx *PlatformTx) nativeMediaCopy(ctx context.Context, binding domain.ServerBinding,
	copyID string, revisionID domain.ImageRevisionID) (nativeMediaCopyFact, error) {
	var fact nativeMediaCopyFact
	var size databaseBytes
	err := tx.rw.QueryRowContext(ctx, `SELECT copy.id, copy.revision_id, revision.digest,
		revision.size_bytes, location.id, location.root_path, location.mount_identity,
		copy.native_object_path
		FROM image_copies copy
		JOIN image_revisions revision ON revision.id = copy.revision_id
		JOIN catalog_images image ON image.id = revision.image_id
		JOIN storage_locations location ON location.id = copy.storage_location_id
		WHERE copy.id = ? AND revision.id = ? AND revision.format = 'iso' AND revision.retired_at IS NULL
		  AND revision.contract_json ->> 'purpose' = 'install_media'
		  AND image.lifecycle = 'active' AND copy.backend_kind = 'native_media' AND copy.state = 'ready'
		  AND location.provider_id = ? AND location.host_id = ? AND location.lifecycle = 'active'`,
		copyID, revisionID, binding.ProviderID, binding.HostID).Scan(&fact.ID, &fact.RevisionID,
		&fact.Digest, &size, &fact.Storage.LocationID, &fact.Location.RootPath,
		&fact.Location.MountIdentity, &fact.ObjectID)
	if err != nil {
		if errorsIsNoRows(err) {
			return nativeMediaCopyFact{}, fmt.Errorf("%w: ready ISO copy is unavailable on the current Host", ErrConflict)
		}
		return nativeMediaCopyFact{}, err
	}
	fact.Size, err = readDBBytes(size)
	fact.Location.LocationID = fact.Storage.LocationID
	return fact, err
}

func (tx *PlatformTx) requirePlanStorage(ctx context.Context, serverID domain.ServerID, additional domain.Bytes) error {
	var specJSON string
	if err := tx.rw.QueryRowContext(ctx, `SELECT revision.spec_json FROM server_entitlements entitlement
		JOIN plan_revisions revision ON revision.id = entitlement.plan_revision_id
		WHERE entitlement.server_id = ? AND entitlement.effective_from <= ?
		  AND (entitlement.effective_until IS NULL OR entitlement.effective_until > ?)`,
		serverID, databaseTime(tx.now), databaseTime(tx.now)).Scan(&specJSON); err != nil {
		if errorsIsNoRows(err) {
			return fmt.Errorf("%w: current Server entitlement is unavailable", ErrConflict)
		}
		return err
	}
	var spec domain.PlanSpec
	if err := json.Unmarshal([]byte(specJSON), &spec); err != nil || spec.Validate() != nil {
		return fmt.Errorf("stored Plan revision is invalid")
	}
	used, err := planStorageBytes(ctx, tx.rw, serverID)
	if err != nil {
		return err
	}
	limit := spec.Resources.StorageBytes
	if used > limit || additional > limit-used {
		return fmt.Errorf("%w: requested storage exceeds the current Plan", ErrConflict)
	}
	return nil
}

func (tx *PlatformTx) getMediaAssignment(ctx context.Context, id string) (domain.MediaAssignment, error) {
	var assignment domain.MediaAssignment
	var createdAt, updatedAt time.Time
	var mountedAt, ejectedAt sql.NullTime
	var ejectOperation sql.NullString
	err := tx.rw.QueryRowContext(ctx, `SELECT id, server_id, binding_generation, slot,
		image_copy_id, state, mount_operation_id, eject_operation_id,
		created_at, updated_at, mounted_at, ejected_at
		FROM server_media_assignments WHERE id = ?`, id).Scan(&assignment.ID, &assignment.ServerID,
		&assignment.BindingGeneration, &assignment.Slot, &assignment.ImageCopyID, &assignment.State,
		&assignment.MountOperationID, &ejectOperation, &createdAt, &updatedAt, &mountedAt, &ejectedAt)
	if err != nil {
		if errorsIsNoRows(err) {
			return domain.MediaAssignment{}, ErrNotFound
		}
		return domain.MediaAssignment{}, err
	}
	if ejectOperation.Valid {
		assignment.EjectOperationID = domain.OperationID(ejectOperation.String)
	}
	assignment.CreatedAt, err = readTime(createdAt)
	if err != nil {
		return domain.MediaAssignment{}, err
	}
	assignment.UpdatedAt, err = readTime(updatedAt)
	if err != nil {
		return domain.MediaAssignment{}, err
	}
	assignment.MountedAt, err = timePtr(mountedAt)
	if err != nil {
		return domain.MediaAssignment{}, err
	}
	assignment.EjectedAt, err = timePtr(ejectedAt)
	return assignment, err
}

func (tx *PlatformTx) releaseResourceMutation(ctx context.Context, operation domain.Operation) error {
	switch operation.Type {
	case domain.OperationTypeServerVolumeChange:
		intent, err := nodeproto.DecodePayload[domain.ChangeVolumeIntent](operation.Input, 64<<10)
		if err != nil || intent.Change != domain.VolumeCreateAttach {
			return err
		}
		result, err := tx.rw.ExecContext(ctx, `UPDATE volumes SET lifecycle = 'released', deleted_at = ?, updated_at = ?
			WHERE id = ? AND operation_id = ? AND lifecycle = 'reserved'`,
			databaseTime(tx.now), databaseTime(tx.now), intent.VolumeID, operation.ID)
		if err != nil {
			return dbError(err)
		}
		return requireChanged(result)
	case domain.OperationTypeServerNICChange:
		intent, err := nodeproto.DecodePayload[domain.ChangeNICIntent](operation.Input, 64<<10)
		if err != nil {
			return err
		}
		switch intent.Change {
		case domain.NICCreate:
			return tx.ReleaseNetworkReservation(ctx, operation.ID, intent.NICID)
		case domain.NICReaddress:
			return tx.ReleaseNICReaddress(ctx, operation.ID, intent.NICID)
		default:
			return nil
		}
	case domain.OperationTypeServerVolumeGrow:
		result, err := tx.rw.ExecContext(ctx, `UPDATE volumes SET pending_size_bytes = NULL,
			resize_operation_id = NULL, resize_state = NULL, updated_at = ?
			WHERE resize_operation_id = ? AND resize_state IN ('reserved', 'uncertain')`, databaseTime(tx.now), operation.ID)
		if err != nil {
			return dbError(err)
		}
		return requireChanged(result)
	case domain.OperationTypeServerMediaMount:
		result, err := tx.rw.ExecContext(ctx, `UPDATE server_media_assignments SET
			state = 'failed', updated_at = ?
			WHERE mount_operation_id = ? AND state IN ('mounting', 'uncertain')`, databaseTime(tx.now), operation.ID)
		if err != nil {
			return dbError(err)
		}
		return requireChanged(result)
	case domain.OperationTypeServerMediaEject:
		result, err := tx.rw.ExecContext(ctx, `UPDATE server_media_assignments SET
			state = 'mounted', eject_operation_id = NULL, updated_at = ?
			WHERE eject_operation_id = ? AND state IN ('ejecting', 'uncertain')`, databaseTime(tx.now), operation.ID)
		if err != nil {
			return dbError(err)
		}
		return requireChanged(result)
	default:
		return nil
	}
}

func (tx *PlatformTx) markResourceMutationUncertain(ctx context.Context, operation domain.Operation) error {
	switch operation.Type {
	case domain.OperationTypeServerVolumeGrow:
		_, err := tx.rw.ExecContext(ctx, `UPDATE volumes SET resize_state = 'uncertain', updated_at = ?
			WHERE resize_operation_id = ? AND resize_state = 'reserved'`, databaseTime(tx.now), operation.ID)
		return dbError(err)
	case domain.OperationTypeServerMediaMount:
		_, err := tx.rw.ExecContext(ctx, `UPDATE server_media_assignments SET state = 'uncertain', updated_at = ?
			WHERE mount_operation_id = ? AND state = 'mounting'`, databaseTime(tx.now), operation.ID)
		return dbError(err)
	case domain.OperationTypeServerMediaEject:
		_, err := tx.rw.ExecContext(ctx, `UPDATE server_media_assignments SET state = 'uncertain', updated_at = ?
			WHERE eject_operation_id = ? AND state = 'ejecting'`, databaseTime(tx.now), operation.ID)
		return dbError(err)
	default:
		return nil
	}
}

func isResourceMutation(operation domain.OperationType) bool {
	switch operation {
	case domain.OperationTypeServerVolumeGrow, domain.OperationTypeServerVolumeChange,
		domain.OperationTypeServerNICChange,
		domain.OperationTypeServerMediaMount,
		domain.OperationTypeServerMediaEject:
		return true
	default:
		return false
	}
}

// PrepareResourceMutationDispatch derives one path-free Native request from
// current platform facts and the operation-owned reservation.
func (s *Platform) PrepareResourceMutationDispatch(ctx context.Context,
	operationID domain.OperationID) (OperationDispatch, error) {
	var dispatch OperationDispatch
	err := s.Write(ctx, func(tx *PlatformTx) error {
		var err error
		dispatch, err = tx.prepareResourceMutationDispatch(ctx, operationID)
		return err
	})
	return dispatch, err
}

func (tx *PlatformTx) prepareResourceMutationDispatch(ctx context.Context,
	operationID domain.OperationID) (OperationDispatch, error) {
	if dispatch, err := getOperationDispatch(ctx, tx.rw, operationID); err == nil {
		return dispatch, nil
	} else if !errors.Is(err, ErrNotFound) {
		return OperationDispatch{}, err
	}
	operation, err := tx.GetOperation(ctx, operationID)
	if err != nil {
		return OperationDispatch{}, err
	}
	if operation.State != domain.OperationStateQueued {
		return OperationDispatch{}, fmt.Errorf("%w: queued resource mutation is required", ErrConflict)
	}
	serverID, err := singleServerResource(operation.Resources)
	if err != nil {
		return OperationDispatch{}, err
	}
	capability := domain.CapabilityStorageWrite
	if operation.Type == domain.OperationTypeServerMediaMount || operation.Type == domain.OperationTypeServerMediaEject {
		capability = domain.CapabilityMediaWrite
	} else if operation.Type == domain.OperationTypeServerNICChange {
		capability = domain.CapabilityNetworkWrite
	} else if operation.Type != domain.OperationTypeServerVolumeGrow && operation.Type != domain.OperationTypeServerVolumeChange {
		return OperationDispatch{}, fmt.Errorf("%w: unsupported resource mutation", ErrInvalid)
	}
	binding, host, _, err := tx.requireMutationTarget(ctx, serverID,
		operation.BindingGeneration, capability)
	if err != nil {
		return OperationDispatch{}, err
	}
	target := nodeproto.ServerTarget{ServerID: serverID, IncarnationID: binding.IncarnationID,
		PVE: binding.PVE, Native: binding.Native}
	meta := nodeproto.OperationMeta{OperationID: operation.ID, BindingGeneration: binding.Generation}
	var method nodeproto.Method
	var payload []byte
	var digest string
	switch operation.Type {
	case domain.OperationTypeServerVolumeChange:
		intent, err := nodeproto.DecodePayload[domain.ChangeVolumeIntent](operation.Input, 64<<10)
		if err != nil {
			return OperationDispatch{}, fmt.Errorf("%w: stored Volume change intent is invalid", ErrInvalid)
		}
		volume, err := tx.getVolume(ctx, intent.VolumeID)
		if err != nil {
			return OperationDispatch{}, err
		}
		if volume.ServerID != serverID || volume.Role != "data" || volume.DeviceIndex != intent.DeviceIndex ||
			volume.SizeBytes != intent.SizeBytes || volume.Storage != intent.Storage {
			return OperationDispatch{}, fmt.Errorf("%w: Volume change reservation changed", ErrConflict)
		}
		if intent.Change == domain.VolumeCreateAttach {
			if volume.OperationID != operation.ID || volume.Lifecycle != domain.VolumeLifecycleReserved {
				return OperationDispatch{}, fmt.Errorf("%w: new Volume reservation changed", ErrConflict)
			}
		} else if volume.BindingGeneration != binding.Generation || volumeObjectID(volume) == "" {
			return OperationDispatch{}, fmt.Errorf("%w: existing Volume revision changed", ErrConflict)
		}
		if intent.Change == domain.VolumeDelete {
			if err := tx.requireVolumeDeleteMode(ctx, volume, intent.DeleteMode); err != nil {
				return OperationDispatch{}, err
			}
		}
		pveStorage, nativeLocation, err := tx.nodeStorageTarget(ctx, binding, volume.Storage)
		if err != nil {
			return OperationDispatch{}, err
		}
		objectID := volumeObjectID(volume)
		request := nodeproto.ServerVolumeChangeRequest{Operation: meta, Target: target,
			Change: intent.Change, VolumeID: volume.ID, DeviceIndex: volume.DeviceIndex,
			SizeBytes: volume.SizeBytes, Format: volume.Format, ObjectID: objectID,
			Storage: volume.Storage, PVEStorage: pveStorage, NativeLocation: nativeLocation,
			DeleteMode: intent.DeleteMode}
		if binding.Native != nil {
			state, stateErr := tx.nativeConfigState(ctx, serverID)
			if stateErr != nil {
				return OperationDispatch{}, stateErr
			}
			if state.Committed.BindingGeneration != binding.Generation {
				return OperationDispatch{}, fmt.Errorf("%w: Native configuration Binding changed", ErrConflict)
			}
			request.ExpectedProviderDigest = state.CommittedProviderRev
			request.NativeAttachment, stateErr = tx.nativeVolumeChangeAttachment(ctx,
				state.Committed.Config, intent.Change, volume)
			if stateErr != nil {
				return OperationDispatch{}, stateErr
			}
		}
		payload, digest, err = buildDispatchPayload(&request, &request.Operation, nodeproto.ServerVolumeChangeInputDigest)
		if err != nil {
			return OperationDispatch{}, fmt.Errorf("encode Server Volume change dispatch: %w", err)
		}
		method = nodeproto.MethodServerVolumeChange
	case domain.OperationTypeServerNICChange:
		intent, err := nodeproto.DecodePayload[domain.ChangeNICIntent](operation.Input, 64<<10)
		if err != nil {
			return OperationDispatch{}, fmt.Errorf("%w: stored NIC change intent is invalid", ErrInvalid)
		}
		before, after, err := tx.nicChangeRuntimeStates(ctx, intent, binding.Generation, operation.ID)
		if err != nil {
			return OperationDispatch{}, err
		}
		request := nodeproto.ServerNICChangeRequest{Operation: meta, Target: target,
			Change: intent.Change, Before: before, After: after}
		if binding.Native != nil {
			state, stateErr := tx.nativeConfigState(ctx, serverID)
			if stateErr != nil {
				return OperationDispatch{}, stateErr
			}
			if state.Committed.BindingGeneration != binding.Generation {
				return OperationDispatch{}, fmt.Errorf("%w: Native configuration Binding changed", ErrConflict)
			}
			request.ExpectedProviderDigest = state.CommittedProviderRev
			request.NativeBefore, request.NativeAfter, stateErr = nativeNICChangeAttachments(
				state.Committed.Config, intent.Change, request.Before, request.After)
			if stateErr != nil {
				return OperationDispatch{}, stateErr
			}
			if request.Change == domain.NICAddressRelease || request.Change == domain.NICIPv4BlockRelease {
				// Imported filters retain their existing address-write boundary.
				items, err := tx.nativePolicyNICs(ctx, binding.HostID, "")
				if err != nil {
					return OperationDispatch{}, err
				}
				if item := items[intent.NICID]; item == nil || item.security != nil {
					return OperationDispatch{}, fmt.Errorf("%w: Native NIC address policy is not canonically writable", ErrConflict)
				}
			}
			beforeGeneration, beforePolicies, afterGeneration, afterPolicies, err :=
				tx.nativeNICPolicyTransition(ctx, binding.HostID, operation.ID, binding.ServerID)
			if err != nil {
				return OperationDispatch{}, fmt.Errorf("assemble Native NIC policy transition: %w", err)
			}
			request.NativePolicyBefore = &nodeproto.NICPolicySnapshot{
				HostID: binding.HostID, InstallationID: host.InstallationID,
				Generation: beforeGeneration, Revision: policyRevision("nic-change-rollback", operation.ID, beforeGeneration),
				Policies: beforePolicies,
			}
			request.NativePolicy = &nodeproto.NICPolicySnapshot{
				HostID: binding.HostID, InstallationID: host.InstallationID,
				Generation: afterGeneration, Revision: policyRevision("nic-change", operation.ID, afterGeneration),
				Policies: afterPolicies,
			}
			if request.Change.UpdatesGuestNetwork() {
				seed, seedErr := tx.nativeNICSeedChange(ctx, binding, state.Committed.Config, request)
				if seedErr != nil {
					return OperationDispatch{}, seedErr
				}
				request.NativeSeed = &seed
			}
		}
		payload, digest, err = buildDispatchPayload(&request, &request.Operation, nodeproto.ServerNICChangeInputDigest)
		if err != nil {
			return OperationDispatch{}, fmt.Errorf("encode Server NIC change dispatch: %w", err)
		}
		method = nodeproto.MethodServerNICChange
	case domain.OperationTypeServerVolumeGrow:
		intent, err := nodeproto.DecodePayload[domain.GrowVolumeIntent](operation.Input, 64<<10)
		if err != nil {
			return OperationDispatch{}, fmt.Errorf("%w: stored Volume growth intent is invalid", ErrInvalid)
		}
		volume, err := tx.getVolume(ctx, intent.VolumeID)
		if err != nil {
			return OperationDispatch{}, err
		}
		if volume.ServerID != serverID || volume.BindingGeneration != binding.Generation ||
			volume.ResizeOperationID != operation.ID || volume.PendingSizeBytes == nil ||
			*volume.PendingSizeBytes != intent.RequestedSize {
			return OperationDispatch{}, fmt.Errorf("%w: Volume growth reservation changed", ErrConflict)
		}
		pveStorage, nativeLocation, err := tx.nodeStorageTarget(ctx, binding, volume.Storage)
		if err != nil {
			return OperationDispatch{}, err
		}
		request := nodeproto.ServerVolumeGrowRequest{Operation: meta, Target: target,
			VolumeID: volume.ID, Storage: volume.Storage, PVEStorage: pveStorage,
			NativeLocation: nativeLocation, ObjectID: volumeObjectID(volume), Role: volume.Role,
			DeviceIndex: volume.DeviceIndex, CurrentSize: volume.SizeBytes,
			RequestedSize: intent.RequestedSize}
		payload, digest, err = buildDispatchPayload(&request, &request.Operation, nodeproto.ServerVolumeGrowInputDigest)
		if err != nil {
			return OperationDispatch{}, fmt.Errorf("encode Server Volume growth dispatch: %w", err)
		}
		method = nodeproto.MethodServerVolumeGrow
	case domain.OperationTypeServerMediaMount:
		intent, err := nodeproto.DecodePayload[domain.MountMediaIntent](operation.Input, 64<<10)
		if err != nil {
			return OperationDispatch{}, fmt.Errorf("%w: stored media mount intent is invalid", ErrInvalid)
		}
		var assignmentID, copyID string
		if err := tx.rw.QueryRowContext(ctx, `SELECT id, image_copy_id FROM server_media_assignments
			WHERE mount_operation_id = ? AND server_id = ? AND binding_generation = ? AND state = 'mounting'`,
			operation.ID, serverID, binding.Generation).Scan(&assignmentID, &copyID); err != nil {
			if errorsIsNoRows(err) {
				return OperationDispatch{}, fmt.Errorf("%w: media mount reservation changed", ErrConflict)
			}
			return OperationDispatch{}, err
		}
		if binding.Native != nil {
			state, stateErr := tx.nativeConfigState(ctx, serverID)
			if stateErr != nil {
				return OperationDispatch{}, stateErr
			}
			if state.Committed.BindingGeneration != binding.Generation {
				return OperationDispatch{}, fmt.Errorf("%w: Native configuration Binding changed", ErrConflict)
			}
			copy, err := tx.nativeMediaCopy(ctx, binding, copyID, intent.ImageRevisionID)
			if err != nil {
				return OperationDispatch{}, err
			}
			attachment, err := state.Committed.Config.NewMediaAttachment(intent.Slot,
				copy.Location.LocationID, copy.ObjectID)
			if err != nil {
				return OperationDispatch{}, fmt.Errorf("%w: %v", ErrConflict, err)
			}
			request := nodeproto.NativeMediaMountRequest{Operation: meta, Target: target, Slot: intent.Slot,
				Source: nodeproto.NativeMediaSource{AssignmentID: assignmentID, ImageCopyID: copy.ID,
					RevisionID: copy.RevisionID, Digest: copy.Digest, SizeBytes: copy.Size,
					Storage: copy.Storage, Location: copy.Location, ObjectID: copy.ObjectID},
				Attachment: attachment, ExpectedProviderDigest: state.CommittedProviderRev}
			payload, digest, err = buildDispatchPayload(&request, &request.Operation, nodeproto.NativeMediaMountInputDigest)
			if err != nil {
				return OperationDispatch{}, fmt.Errorf("encode Native media mount dispatch: %w", err)
			}
		} else {
			copy, err := tx.pveMediaCopy(ctx, binding, copyID, intent.ImageRevisionID)
			if err != nil {
				return OperationDispatch{}, err
			}
			request := nodeproto.PVEMediaMountRequest{Operation: meta, Target: target, Slot: intent.Slot,
				Source: nodeproto.PVEMediaSource{AssignmentID: assignmentID, ImageCopyID: copy.ID,
					RevisionID: copy.RevisionID, Digest: copy.Digest, SizeBytes: copy.Size,
					Storage: copy.Storage, VolumeID: copy.VolumeID}}
			payload, digest, err = buildDispatchPayload(&request, &request.Operation, nodeproto.PVEMediaMountInputDigest)
			if err != nil {
				return OperationDispatch{}, fmt.Errorf("encode PVE media mount dispatch: %w", err)
			}
		}
		method = nodeproto.MethodServerMediaMount
	case domain.OperationTypeServerMediaEject:
		intent, err := nodeproto.DecodePayload[domain.EjectMediaIntent](operation.Input, 64<<10)
		if err != nil {
			return OperationDispatch{}, fmt.Errorf("%w: stored media eject intent is invalid", ErrInvalid)
		}
		assignment, err := tx.getMediaAssignment(ctx, intent.AssignmentID)
		if err != nil {
			return OperationDispatch{}, err
		}
		if assignment.ServerID != serverID || assignment.BindingGeneration != binding.Generation ||
			assignment.EjectOperationID != operation.ID || assignment.State != domain.MediaAssignmentEjecting {
			return OperationDispatch{}, fmt.Errorf("%w: media eject reservation changed", ErrConflict)
		}
		if binding.Native != nil {
			state, stateErr := tx.nativeConfigState(ctx, serverID)
			if stateErr != nil {
				return OperationDispatch{}, stateErr
			}
			if state.Committed.BindingGeneration != binding.Generation {
				return OperationDispatch{}, fmt.Errorf("%w: Native configuration Binding changed", ErrConflict)
			}
			var objectID string
			if err := tx.rw.QueryRowContext(ctx, `SELECT native_object_path FROM image_copies
				WHERE id = ? AND backend_kind = 'native_media' AND state = 'ready'`,
				assignment.ImageCopyID).Scan(&objectID); err != nil {
				if errorsIsNoRows(err) {
					return OperationDispatch{}, fmt.Errorf("%w: mounted ISO copy is unavailable", ErrConflict)
				}
				return OperationDispatch{}, err
			}
			attachment, exists := nativeMediaAttachment(state.Committed.Config, assignment.Slot)
			if !exists || attachment.Management.Level == domain.NativeManagementPreservedOnly ||
				attachment.ObjectPath != objectID {
				return OperationDispatch{}, fmt.Errorf("%w: Native media attachment is not writable", ErrConflict)
			}
			request := nodeproto.NativeMediaEjectRequest{Operation: meta, Target: target,
				AssignmentID: assignment.ID, Slot: assignment.Slot, ObjectID: objectID,
				Attachment: attachment, ExpectedProviderDigest: state.CommittedProviderRev}
			payload, digest, err = buildDispatchPayload(&request, &request.Operation, nodeproto.NativeMediaEjectInputDigest)
		} else {
			var storage, volumeID string
			// PVE 迁移只改变 VM 的位置；弹出仍使用原挂载副本的身份。
			if err := tx.rw.QueryRowContext(ctx, `SELECT pool.backend_identity, copy.pve_media_volume_id
				FROM image_copies copy JOIN storage_pools pool ON pool.id = copy.storage_pool_id
				WHERE copy.id = ? AND copy.backend_kind = 'pve_media' AND copy.state = 'ready'`,
				assignment.ImageCopyID).Scan(&storage, &volumeID); err != nil {
				if errorsIsNoRows(err) {
					return OperationDispatch{}, fmt.Errorf("%w: mounted PVE ISO copy is unavailable", ErrConflict)
				}
				return OperationDispatch{}, err
			}
			request := nodeproto.PVEMediaEjectRequest{Operation: meta, Target: target,
				AssignmentID: assignment.ID, Slot: assignment.Slot, Storage: storage, VolumeID: volumeID}
			payload, digest, err = buildDispatchPayload(&request, &request.Operation, nodeproto.PVEMediaEjectInputDigest)
		}
		if err != nil {
			return OperationDispatch{}, fmt.Errorf("encode media eject dispatch: %w", err)
		}
		method = nodeproto.MethodServerMediaEject
	}
	_, err = tx.rw.ExecContext(ctx, `INSERT INTO operation_dispatches (
		operation_id, host_id, installation_id, protocol, method, payload_json,
		input_digest, state, created_at
	) VALUES (?, ?, ?, ?, ?, ?, ?, 'prepared', ?)`, operation.ID, binding.HostID,
		host.InstallationID, nodeproto.ProtocolBusinessV1, method, string(payload), digest, databaseTime(tx.now))
	if err != nil {
		return OperationDispatch{}, dbError(err)
	}
	return getOperationDispatch(ctx, tx.rw, operation.ID)
}

// CompleteResourceMutation applies only the exact validated Node readback.
func (s *Platform) CompleteResourceMutation(ctx context.Context,
	dispatch OperationDispatch) (domain.Operation, error) {
	var operation domain.Operation
	err := s.Write(ctx, func(tx *PlatformTx) error {
		current, err := getOperationDispatch(ctx, tx.rw, dispatch.OperationID)
		if err != nil {
			return err
		}
		operation, err = tx.GetOperation(ctx, dispatch.OperationID)
		if err != nil {
			return err
		}
		if current.State != OperationDispatchAcknowledged || current.NodeState != domain.OperationStateSucceeded ||
			len(current.NodeResult) == 0 || operation.State != domain.OperationStateRunning && operation.State != domain.OperationStateUncertain {
			return fmt.Errorf("%w: resource mutation is not ready to complete", ErrConflict)
		}
		switch operation.Type {
		case domain.OperationTypeServerVolumeChange:
			request, err := nodeproto.DecodePayload[nodeproto.ServerVolumeChangeRequest](current.Payload, 1<<20)
			result, resultErr := nodeproto.DecodePayload[nodeproto.ServerVolumeChangeResult](current.NodeResult, 64<<10)
			nativeFactExpected := err == nil && request.Target.Native != nil && request.Change != domain.VolumeDelete
			nativeAttachmentExpected := err == nil && request.Target.Native != nil &&
				(request.Change == domain.VolumeCreateAttach || request.Change == domain.VolumeAttach)
			if err != nil || resultErr != nil || result.Validate() != nil || result.VolumeID != request.VolumeID ||
				result.Change != request.Change || result.DeviceIndex != request.DeviceIndex ||
				result.SizeBytes != request.SizeBytes || (result.NativeObject != nil) != nativeFactExpected ||
				(result.NativeAttachment != nil) != nativeAttachmentExpected {
				return fmt.Errorf("%w: Server Volume result differs from intent", ErrConflict)
			}
			var nativeConfig *domain.NativeConfig
			if request.Target.Native != nil {
				state, stateErr := tx.nativeConfigState(ctx, request.Target.ServerID)
				if stateErr != nil {
					return stateErr
				}
				if state.Committed.BindingGeneration != request.Operation.BindingGeneration ||
					state.CommittedProviderRev != request.ExpectedProviderDigest {
					return fmt.Errorf("%w: Native configuration head changed", ErrConflict)
				}
				desired := state.Committed.Config
				switch request.Change {
				case domain.VolumeCreateAttach, domain.VolumeAttach:
					if !sameNativeDiskContract(*request.NativeAttachment, *result.NativeAttachment) {
						return fmt.Errorf("%w: Native disk readback differs from intent", ErrConflict)
					}
					desired, stateErr = desired.WithDiskAttachment(*result.NativeAttachment, true)
				case domain.VolumeDetach:
					desired, stateErr = desired.WithDiskAttachment(*request.NativeAttachment, false)
				case domain.VolumeDelete:
					if result.ConfigurationDigest != request.ExpectedProviderDigest {
						return fmt.Errorf("%w: Native detached Volume deletion changed Provider configuration", ErrConflict)
					}
				}
				if stateErr != nil {
					return fmt.Errorf("%w: %v", ErrConflict, stateErr)
				}
				if request.Change != domain.VolumeDelete {
					nativeConfig = &desired
				}
			}
			switch request.Change {
			case domain.VolumeCreateAttach:
				if result.ObjectID == "" {
					return fmt.Errorf("%w: created Volume identity is absent", ErrConflict)
				}
				if request.Target.PVE != nil && !validStoredPVEVolumeID(result.ObjectID, request.PVEStorage) {
					return fmt.Errorf("%w: created PVE Volume identity is invalid", ErrConflict)
				}
				if _, err := tx.ActivateVolume(ctx, operation.ID, request.VolumeID,
					result.ObjectID, request.Operation.BindingGeneration); err != nil {
					return err
				}
			case domain.VolumeAttach, domain.VolumeDetach:
				from, to := domain.VolumeLifecycleDetached, domain.VolumeLifecycleActive
				if request.Change == domain.VolumeDetach {
					from, to = domain.VolumeLifecycleActive, domain.VolumeLifecycleDetached
				}
				changed, err := tx.rw.ExecContext(ctx, `UPDATE volumes SET lifecycle = ?, updated_at = ?
					WHERE id = ? AND binding_generation = ? AND lifecycle = ?
					  AND ((storage_pool_id IS NOT NULL AND backend_object_id = ?)
					    OR (storage_location_id IS NOT NULL AND object_path = ?))`,
					to, databaseTime(tx.now), request.VolumeID, request.Operation.BindingGeneration,
					from, request.ObjectID, request.ObjectID)
				if err != nil {
					return dbError(err)
				}
				if err := requireChanged(changed); err != nil {
					return fmt.Errorf("%w: Volume lifecycle changed", ErrConflict)
				}
			case domain.VolumeDelete:
				if err := tx.MarkVolumeDeleted(ctx, request.VolumeID,
					request.Operation.BindingGeneration); err != nil {
					return err
				}
			}
			if result.NativeObject != nil {
				if err := tx.updateNativeVolumeFacts(ctx, request.VolumeID, *result.NativeObject); err != nil {
					return err
				}
			}
			if nativeConfig != nil {
				if err := tx.commitRuntimeNativeConfig(ctx, operation, request.Target.ServerID,
					request.Operation.BindingGeneration, request.ExpectedProviderDigest,
					*nativeConfig, result.ConfigurationDigest); err != nil {
					return err
				}
			}
		case domain.OperationTypeServerNICChange:
			request, err := nodeproto.DecodePayload[nodeproto.ServerNICChangeRequest](current.Payload, 1<<20)
			result, resultErr := nodeproto.DecodePayload[nodeproto.ServerNICChangeResult](current.NodeResult, 64<<10)
			intent, intentErr := nodeproto.DecodePayload[domain.ChangeNICIntent](operation.Input, 64<<10)
			nativeAttachmentExpected := err == nil && request.Target.Native != nil &&
				request.Change != domain.NICDelete
			if err != nil || request.Validate() != nil || resultErr != nil || intentErr != nil || intent.Change != request.Change ||
				intent.NICID == "" || result.Validate() != nil || result.Change != request.Change ||
				(result.NativeAttachment != nil) != nativeAttachmentExpected {
				return fmt.Errorf("%w: Server NIC result differs from intent", ErrConflict)
			}
			nic := request.After
			if nic == nil {
				nic = request.Before
			}
			if nic == nil || result.NICID != nic.NICID || intent.NICID != nic.NICID {
				return fmt.Errorf("%w: Server NIC identity differs from intent", ErrConflict)
			}
			var nativeConfig *domain.NativeConfig
			if request.Target.Native != nil {
				state, stateErr := tx.nativeConfigState(ctx, request.Target.ServerID)
				if stateErr != nil {
					return stateErr
				}
				if state.Committed.BindingGeneration != request.Operation.BindingGeneration ||
					state.CommittedProviderRev != request.ExpectedProviderDigest {
					return fmt.Errorf("%w: Native configuration head changed", ErrConflict)
				}
				desired := state.Committed.Config
				switch request.Change {
				case domain.NICCreate, domain.NICUpdate, domain.NICReaddress,
					domain.NICAddressRelease, domain.NICIPv4BlockRelease:
					if !sameNativeNICContract(*request.NativeAfter, *result.NativeAttachment) {
						return fmt.Errorf("%w: Native NIC readback differs from intent", ErrConflict)
					}
					desired, stateErr = desired.WithNICAttachment(*result.NativeAttachment, true)
				case domain.NICDelete:
					desired, stateErr = desired.WithNICAttachment(*request.NativeBefore, false)
				}
				if stateErr != nil {
					return fmt.Errorf("%w: %v", ErrConflict, stateErr)
				}
				nativeConfig = &desired
			}
			switch request.Change {
			case domain.NICCreate:
				if err := tx.ActivateNetworkReservation(ctx, operation.ID, nic.NICID); err != nil {
					return err
				}
			case domain.NICUpdate, domain.NICReaddress:
				if request.Change == domain.NICReaddress {
					if err := tx.ActivateNICReaddress(ctx, operation.ID, nic.NICID); err != nil {
						return err
					}
				}
				if request.Before.Firewall == nic.Firewall {
					break
				}
				changed, err := tx.rw.ExecContext(ctx, `UPDATE server_nics SET firewall_enabled = ?
                    WHERE id = ? AND lifecycle = 'active'`, nic.Firewall, nic.NICID)
				if err != nil {
					return dbError(err)
				}
				if err := requireChanged(changed); err != nil {
					return fmt.Errorf("%w: Server NIC policy changed", ErrConflict)
				}
			case domain.NICAddressRelease:
				if err := tx.ReleaseActiveNICAddress(ctx, nic.NICID, intent.AssignmentID); err != nil {
					return err
				}
			case domain.NICIPv4BlockRelease:
				if err := tx.ReleaseActiveIPv4Block(ctx, nic.NICID,
					intent.IPv4BlockAllocationID, intent.IPv4UnitPrefix); err != nil {
					return err
				}
			case domain.NICDelete:
				if err := tx.releaseActiveNIC(ctx, nic.NICID, request.Operation.BindingGeneration); err != nil {
					return err
				}
			}
			if nativeConfig != nil {
				if err := tx.commitRuntimeNativeConfig(ctx, operation, request.Target.ServerID,
					request.Operation.BindingGeneration, request.ExpectedProviderDigest,
					*nativeConfig, result.ConfigurationDigest); err != nil {
					return err
				}
			}
			if request.Change == domain.NICCreate || request.Change == domain.NICDelete {
				if err := tx.refreshEmergencyBlocks(ctx, current.HostID); err != nil {
					return err
				}
				if err := tx.evaluateUsageReadinessIfPresent(ctx, request.Target.ServerID); err != nil {
					return err
				}
			}
		case domain.OperationTypeServerVolumeGrow:
			request, err := nodeproto.DecodePayload[nodeproto.ServerVolumeGrowRequest](current.Payload, 1<<20)
			result, resultErr := nodeproto.DecodePayload[nodeproto.ServerVolumeGrowResult](current.NodeResult, 64<<10)
			nativeFactExpected := err == nil && request.Target.Native != nil
			if err != nil || resultErr != nil || result.Validate() != nil || result.VolumeID != request.VolumeID ||
				result.ObjectID != request.ObjectID || result.SizeBytes != request.RequestedSize ||
				(result.NativeObject != nil) != nativeFactExpected {
				return fmt.Errorf("%w: Server Volume growth result differs from intent", ErrConflict)
			}
			changed, err := tx.rw.ExecContext(ctx, `UPDATE volumes SET size_bytes = pending_size_bytes,
				pending_size_bytes = NULL, resize_operation_id = NULL, resize_state = NULL, updated_at = ?
				WHERE id = ? AND binding_generation = ?
				  AND ((storage_pool_id IS NOT NULL AND backend_object_id = ?)
				    OR (storage_location_id IS NOT NULL AND object_path = ?))
				  AND resize_operation_id = ? AND pending_size_bytes = ? AND resize_state IN ('reserved', 'uncertain')`,
				databaseTime(tx.now), request.VolumeID, request.Operation.BindingGeneration,
				request.ObjectID, request.ObjectID,
				operation.ID, dbBytes(request.RequestedSize))
			if err != nil {
				return dbError(err)
			}
			if err := requireChanged(changed); err != nil {
				return fmt.Errorf("%w: Volume growth reservation changed", ErrConflict)
			}
			if result.NativeObject != nil {
				if err := tx.updateNativeVolumeFacts(ctx, request.VolumeID, *result.NativeObject); err != nil {
					return err
				}
			}
		case domain.OperationTypeServerMediaMount, domain.OperationTypeServerMediaEject:
			var envelope struct {
				Target nodeproto.ServerTarget `json:"target"`
			}
			if err := json.Unmarshal(current.Payload, &envelope); err != nil || envelope.Target.Validate() != nil {
				return fmt.Errorf("%w: media target is invalid", ErrConflict)
			}
			var assignmentID string
			var slot uint8
			var mounted bool
			var nativeConfig *domain.NativeConfig
			var nativeExpectedDigest, nativeProviderDigest string
			var nativeServerID domain.ServerID
			var nativeGeneration uint64
			if envelope.Target.Native != nil {
				result, err := nodeproto.DecodePayload[nodeproto.NativeMediaResult](current.NodeResult, 64<<10)
				if err != nil || result.Validate() != nil {
					return fmt.Errorf("%w: Native media result is invalid", ErrConflict)
				}
				assignmentID, slot, mounted = result.AssignmentID, result.Slot, result.Mounted
				if operation.Type == domain.OperationTypeServerMediaMount {
					request, err := nodeproto.DecodePayload[nodeproto.NativeMediaMountRequest](current.Payload, 1<<20)
					if err != nil || !mounted || assignmentID != request.Source.AssignmentID ||
						slot != request.Slot || result.ObjectID != request.Source.ObjectID ||
						result.NativeAttachment == nil ||
						!sameNativeMediaContract(request.Attachment, *result.NativeAttachment) {
						return fmt.Errorf("%w: Native media mount result differs from intent", ErrConflict)
					}
					state, stateErr := tx.nativeConfigState(ctx, request.Target.ServerID)
					if stateErr != nil {
						return stateErr
					}
					if state.Committed.BindingGeneration != request.Operation.BindingGeneration ||
						state.CommittedProviderRev != request.ExpectedProviderDigest {
						return fmt.Errorf("%w: Native configuration head changed", ErrConflict)
					}
					desired, stateErr := state.Committed.Config.WithMediaAttachment(
						*result.NativeAttachment, true)
					if stateErr != nil {
						return fmt.Errorf("%w: %v", ErrConflict, stateErr)
					}
					nativeConfig, nativeExpectedDigest = &desired, request.ExpectedProviderDigest
					nativeServerID, nativeGeneration = request.Target.ServerID, request.Operation.BindingGeneration
				} else {
					request, err := nodeproto.DecodePayload[nodeproto.NativeMediaEjectRequest](current.Payload, 1<<20)
					if err != nil || mounted || assignmentID != request.AssignmentID || slot != request.Slot ||
						result.NativeAttachment != nil {
						return fmt.Errorf("%w: Native media eject result differs from intent", ErrConflict)
					}
					state, stateErr := tx.nativeConfigState(ctx, request.Target.ServerID)
					if stateErr != nil {
						return stateErr
					}
					if state.Committed.BindingGeneration != request.Operation.BindingGeneration ||
						state.CommittedProviderRev != request.ExpectedProviderDigest {
						return fmt.Errorf("%w: Native configuration head changed", ErrConflict)
					}
					desired, stateErr := state.Committed.Config.WithMediaAttachment(request.Attachment, false)
					if stateErr != nil {
						return fmt.Errorf("%w: %v", ErrConflict, stateErr)
					}
					nativeConfig, nativeExpectedDigest = &desired, request.ExpectedProviderDigest
					nativeServerID, nativeGeneration = request.Target.ServerID, request.Operation.BindingGeneration
				}
				nativeProviderDigest = result.ConfigurationDigest
			} else {
				result, err := nodeproto.DecodePayload[nodeproto.PVEMediaResult](current.NodeResult, 64<<10)
				if err != nil || result.Validate() != nil {
					return fmt.Errorf("%w: PVE media result is invalid", ErrConflict)
				}
				assignmentID, slot, mounted = result.AssignmentID, result.Slot, result.Mounted
				if operation.Type == domain.OperationTypeServerMediaMount {
					request, err := nodeproto.DecodePayload[nodeproto.PVEMediaMountRequest](current.Payload, 1<<20)
					if err != nil || !mounted || assignmentID != request.Source.AssignmentID ||
						slot != request.Slot || result.VolumeID != request.Source.VolumeID {
						return fmt.Errorf("%w: PVE media mount result differs from intent", ErrConflict)
					}
				} else {
					request, err := nodeproto.DecodePayload[nodeproto.PVEMediaEjectRequest](current.Payload, 1<<20)
					if err != nil || mounted || assignmentID != request.AssignmentID || slot != request.Slot {
						return fmt.Errorf("%w: PVE media eject result differs from intent", ErrConflict)
					}
				}
			}
			if operation.Type == domain.OperationTypeServerMediaMount {
				changed, err := tx.rw.ExecContext(ctx, `UPDATE server_media_assignments SET
					state = 'mounted', mounted_at = ?, updated_at = ?
					WHERE id = ? AND mount_operation_id = ? AND state IN ('mounting', 'uncertain')`,
					databaseTime(tx.now), databaseTime(tx.now), assignmentID, operation.ID)
				if err != nil {
					return dbError(err)
				}
				if err := requireChanged(changed); err != nil {
					return fmt.Errorf("%w: media mount reservation changed", ErrConflict)
				}
			} else {
				changed, err := tx.rw.ExecContext(ctx, `UPDATE server_media_assignments SET
					state = 'ejected', ejected_at = ?, updated_at = ?
					WHERE id = ? AND eject_operation_id = ? AND state IN ('ejecting', 'uncertain')`,
					databaseTime(tx.now), databaseTime(tx.now), assignmentID, operation.ID)
				if err != nil {
					return dbError(err)
				}
				if err := requireChanged(changed); err != nil {
					return fmt.Errorf("%w: media eject reservation changed", ErrConflict)
				}
			}
			if nativeConfig != nil {
				if err := tx.commitRuntimeNativeConfig(ctx, operation, nativeServerID, nativeGeneration,
					nativeExpectedDigest, *nativeConfig, nativeProviderDigest); err != nil {
					return err
				}
			}
		default:
			return fmt.Errorf("%w: Operation is not a resource mutation", ErrInvalid)
		}
		operation, err = tx.FinishOperation(ctx, operation.ID, operation.State, OperationFinish{
			State: domain.OperationStateSucceeded, Phase: "provider_succeeded",
			ProviderTaskRef: current.ProviderTaskRef,
		})
		return err
	})
	return operation, err
}

func nativeDiskAttachment(config domain.NativeConfig, volumeID string) (domain.NativeDiskAttachment, bool) {
	for _, attachment := range config.Disks {
		if attachment.VolumeID == volumeID {
			return attachment, true
		}
	}
	return domain.NativeDiskAttachment{}, false
}

func (tx *PlatformTx) nativeNICSeedChange(ctx context.Context, binding domain.ServerBinding,
	config domain.NativeConfig, request nodeproto.ServerNICChangeRequest) (nodeproto.NativeNICSeedChange, error) {
	if binding.Native == nil || request.Target.Native == nil || !nativeNICSeedManageable(config) ||
		!request.Change.UpdatesGuestNetwork() {
		return nodeproto.NativeNICSeedChange{}, fmt.Errorf("%w: Native NIC seed is not replaceable", ErrConflict)
	}
	var attachment domain.NativeDiskAttachment
	for _, disk := range config.Disks {
		if disk.Role == "cloud_init" {
			attachment = disk
			break
		}
	}
	volume, err := tx.getVolume(ctx, attachment.VolumeID)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return nodeproto.NativeNICSeedChange{}, fmt.Errorf("%w: Native cloud-init Volume is unavailable", ErrConflict)
		}
		return nodeproto.NativeNICSeedChange{}, err
	}
	if volume.ServerID != request.Target.ServerID ||
		volume.BindingGeneration != binding.Generation || volume.Lifecycle != domain.VolumeLifecycleActive ||
		volume.Role != "cloud_init" || volume.DeviceIndex != 32 || volume.Format != "raw" ||
		volume.Storage.LocationID == "" || volume.ObjectPath == "" || volume.OwnershipMarker == "" {
		return nodeproto.NativeNICSeedChange{}, fmt.Errorf("%w: Native cloud-init Volume is unavailable", ErrConflict)
	}
	_, location, err := tx.nodeStorageTarget(ctx, binding, volume.Storage)
	if err != nil {
		return nodeproto.NativeNICSeedChange{}, err
	}
	if location == nil {
		return nodeproto.NativeNICSeedChange{}, fmt.Errorf("%w: Native cloud-init storage is unavailable", ErrConflict)
	}
	before, err := tx.runtimeNICs(ctx, request.Target.ServerID, binding.Generation, "active", "active")
	if err != nil {
		if errorsIsNoRows(err) {
			return nodeproto.NativeNICSeedChange{}, fmt.Errorf("%w: Native NIC revision changed", ErrConflict)
		}
		return nodeproto.NativeNICSeedChange{}, err
	}
	after, err := applyRuntimeNICChange(before, request.Change, request.Before, request.After)
	if err != nil {
		return nodeproto.NativeNICSeedChange{}, fmt.Errorf("%w: Native NIC seed transition changed", ErrConflict)
	}
	seed := nodeproto.NativeNICSeedChange{
		Volume: nodeproto.NativeManagedVolumeTarget{
			VolumeID: volume.ID, OwnershipToken: volume.OwnershipMarker,
			Role: volume.Role, DeviceIndex: volume.DeviceIndex, Location: *location,
			ObjectPath: volume.ObjectPath, Format: volume.Format,
		},
		Name: config.Name,
		Initialization: domain.GuestInitialization{
			Kind: config.OSInit.Kind, DataSource: config.OSInit.DataSource,
		},
		Before: before,
		After:  after,
	}
	return seed, nil
}

func (tx *PlatformTx) nativeVolumeChangeAttachment(ctx context.Context, config domain.NativeConfig,
	change domain.VolumeChange, volume domain.Volume) (*domain.NativeDiskAttachment, error) {
	switch change {
	case domain.VolumeCreateAttach:
		attachment, err := config.NewDataDiskAttachment(volume.ID, volume.DeviceIndex, volume.Format)
		if err != nil {
			return nil, fmt.Errorf("%w: %v", ErrConflict, err)
		}
		return &attachment, nil
	case domain.VolumeAttach:
		attachment, err := tx.previousNativeDiskAttachment(ctx, volume.ServerID, volume.ID)
		if err != nil {
			if errors.Is(err, ErrNotFound) {
				return nil, fmt.Errorf("%w: previous Native disk attachment is unavailable", ErrConflict)
			}
			return nil, err
		}
		if attachment.DeviceIndex != volume.DeviceIndex || attachment.Format != volume.Format {
			return nil, fmt.Errorf("%w: previous Native disk attachment is unavailable", ErrConflict)
		}
		if _, err := config.WithDiskAttachment(attachment, true); err != nil {
			return nil, fmt.Errorf("%w: %v", ErrConflict, err)
		}
		return &attachment, nil
	case domain.VolumeDetach:
		attachment, exists := nativeDiskAttachment(config, volume.ID)
		if !exists || attachment.Management.Level == domain.NativeManagementPreservedOnly {
			return nil, fmt.Errorf("%w: Native disk attachment is not writable", ErrConflict)
		}
		return &attachment, nil
	case domain.VolumeDelete:
		if _, exists := nativeDiskAttachment(config, volume.ID); exists {
			return nil, fmt.Errorf("%w: attached Native Volume cannot be deleted", ErrConflict)
		}
		return nil, nil
	default:
		return nil, fmt.Errorf("%w: Native Volume change is invalid", ErrInvalid)
	}
}

func nativeNICAttachment(config domain.NativeConfig, id domain.NICID) (domain.NativeNICAttachment, bool) {
	for _, attachment := range config.NICs {
		if attachment.NICID == id {
			return attachment, true
		}
	}
	return domain.NativeNICAttachment{}, false
}

func nativeNICChangeAttachments(config domain.NativeConfig, change domain.NICChange,
	before, after *nodeproto.PVEProvisionNIC) (*domain.NativeNICAttachment,
	*domain.NativeNICAttachment, error) {
	switch change {
	case domain.NICCreate:
		if before != nil || after == nil {
			return nil, nil, fmt.Errorf("%w: Native NIC create transition is invalid", ErrInvalid)
		}
		attachment, err := config.NewNICAttachment(after.NICID, after.DeviceIndex, after.MAC,
			after.Bridge, after.VLANID, after.Rate)
		if err != nil {
			return nil, nil, fmt.Errorf("%w: %v", ErrConflict, err)
		}
		return nil, &attachment, nil
	case domain.NICUpdate, domain.NICReaddress, domain.NICAddressRelease,
		domain.NICIPv4BlockRelease, domain.NICDelete:
		if before == nil || (change == domain.NICUpdate || change == domain.NICReaddress ||
			change == domain.NICAddressRelease || change == domain.NICIPv4BlockRelease) && after == nil ||
			change == domain.NICDelete && after != nil {
			return nil, nil, fmt.Errorf("%w: Native NIC transition is invalid", ErrInvalid)
		}
		attachment, exists := nativeNICAttachment(config, before.NICID)
		if !exists || attachment.Management.Level == domain.NativeManagementPreservedOnly {
			return nil, nil, fmt.Errorf("%w: Native NIC attachment is not writable", ErrConflict)
		}
		if change == domain.NICDelete {
			return &attachment, nil, nil
		}
		updated := attachment
		if change == domain.NICUpdate {
			updated.Rate = after.Rate
		}
		return &attachment, &updated, nil
	default:
		return nil, nil, fmt.Errorf("%w: Native NIC change is invalid", ErrInvalid)
	}
}

func nativeMediaAttachment(config domain.NativeConfig, slot uint8) (domain.NativeMediaAttachment, bool) {
	device, ok := domain.NativeDiskTarget("sata", slot+1)
	if !ok {
		return domain.NativeMediaAttachment{}, false
	}
	for _, attachment := range config.Media {
		if attachment.Device == device {
			return attachment, true
		}
	}
	return domain.NativeMediaAttachment{}, false
}

func sameNativeDiskContract(expected, actual domain.NativeDiskAttachment) bool {
	if expected.Address == "" {
		expected.Address = actual.Address
	}
	return expected == actual
}

func sameNativeNICContract(expected, actual domain.NativeNICAttachment) bool {
	return expected.NICID == actual.NICID && expected.DeviceIndex == actual.DeviceIndex &&
		expected.MAC == actual.MAC && expected.Bridge == actual.Bridge &&
		sameOptionalUint16(expected.VLANID, actual.VLANID) && expected.Model == actual.Model &&
		expected.Target == actual.Target && (expected.Address == "" || expected.Address == actual.Address) &&
		expected.Rate == actual.Rate && expected.FilterDigest == actual.FilterDigest &&
		expected.Management == actual.Management
}

func sameNativeMediaContract(expected, actual domain.NativeMediaAttachment) bool {
	if expected.Address == "" {
		expected.Address = actual.Address
	}
	return expected == actual
}

func (tx *PlatformTx) previousNativeDiskAttachment(ctx context.Context, serverID domain.ServerID,
	volumeID string) (domain.NativeDiskAttachment, error) {
	return previousNativeDiskAttachmentFrom(ctx, tx.rw, serverID, volumeID)
}

func previousNativeDiskAttachmentFrom(ctx context.Context, queryer sqlQueryer,
	serverID domain.ServerID, volumeID string) (domain.NativeDiskAttachment, error) {
	var raw string
	err := queryer.QueryRowContext(ctx, `SELECT disk.value
		FROM native_config_revisions revision,
		jsonb_array_elements(revision.config_json -> 'disks') AS disk(value)
		WHERE revision.server_id = ?
		  AND disk.value ->> 'volume_id' = ?
		  AND disk.value ->> 'role' = 'data'
		ORDER BY revision.revision DESC LIMIT 1`, serverID, volumeID).Scan(&raw)
	if errorsIsNoRows(err) {
		// A retained create+attach failure never entered committed topology.
		// Its exact prepared attachment remains owned by the Volume's creator.
		err = queryer.QueryRowContext(ctx, `SELECT dispatch.payload_json -> 'native_attachment'
			FROM volumes volume JOIN operations operation ON operation.id = volume.operation_id
			JOIN operation_dispatches dispatch ON dispatch.operation_id = operation.id
			WHERE volume.id = ? AND volume.server_id = ? AND volume.lifecycle = 'detached'
			AND operation.type = 'server.volume.change' AND operation.state = 'failed'
			AND operation.error_code = 'volume_retained'
			AND dispatch.payload_json ->> 'change' = 'create_attach'`, volumeID, serverID).Scan(&raw)
	}
	if err != nil {
		if errorsIsNoRows(err) {
			return domain.NativeDiskAttachment{}, ErrNotFound
		}
		return domain.NativeDiskAttachment{}, err
	}
	var attachment domain.NativeDiskAttachment
	if json.Unmarshal([]byte(raw), &attachment) != nil || attachment.Validate() != nil ||
		attachment.VolumeID != volumeID || attachment.Role != "data" {
		return domain.NativeDiskAttachment{}, fmt.Errorf("stored Native disk attachment is invalid")
	}
	return attachment, nil
}

func (tx *PlatformTx) commitRuntimeNativeConfig(ctx context.Context, operation domain.Operation,
	serverID domain.ServerID, generation uint64, expectedProviderDigest string,
	config domain.NativeConfig, providerDigest string) error {
	state, err := tx.nativeConfigState(ctx, serverID)
	if err != nil {
		return err
	}
	if state.Committed.BindingGeneration != generation ||
		state.CommittedProviderRev != expectedProviderDigest {
		return fmt.Errorf("%w: Native configuration head changed", ErrConflict)
	}
	if _, err := tx.appendNativeConfig(ctx, operation, serverID, generation,
		"runtime_resource", "", config, providerDigest); err != nil {
		return err
	}
	if _, err := tx.rw.ExecContext(ctx, `UPDATE observed_servers SET provider_revision = ?
		WHERE server_id = ? AND binding_generation = ?`, providerDigest, serverID, generation); err != nil {
		return dbError(err)
	}
	state, err = tx.nativeConfigState(ctx, serverID)
	if err != nil {
		return err
	}
	if state.Tracking != domain.NativeConfigFollowHostSafe {
		return nil
	}
	binding, err := tx.CurrentBinding(ctx, serverID)
	if err != nil {
		return err
	}
	if binding.Generation != generation || binding.Native == nil {
		return fmt.Errorf("%w: Native configuration Binding changed", ErrConflict)
	}
	defaults, err := readHostDefault(ctx, tx.rw, binding.HostID)
	if errors.Is(err, ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	_, err = tx.materializeHostDefault(ctx, serverID, defaults, operation.Actor.ID, true)
	return err
}
