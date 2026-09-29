package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/nodeproto"
)

// ImageDeleteCreate fixes one exact, currently unreferenced backend copy.
type ImageDeleteCreate struct {
	CopyID      string
	Actor       domain.PrincipalRef
	RequestID   string
	Idempotency domain.OperationIdempotency
}

// CreateImageDeleteIntent reserves the copy's storage until its owning Node finishes deletion.
func (s *Platform) CreateImageDeleteIntent(ctx context.Context, input ImageDeleteCreate) (domain.Operation, error) {
	var operation domain.Operation
	err := s.Write(ctx, func(tx *PlatformTx) error {
		var err error
		operation, err = tx.createImageDeleteIntent(ctx, input)
		return err
	})
	return operation, err
}

func (tx *PlatformTx) createImageDeleteIntent(ctx context.Context, input ImageDeleteCreate) (domain.Operation, error) {
	if input.CopyID == "" || input.RequestID == "" {
		return domain.Operation{}, fmt.Errorf("%w: image copy and request identities are required", ErrInvalid)
	}
	intentRaw, err := json.Marshal(struct {
		CopyID string `json:"copy_id"`
	}{CopyID: input.CopyID})
	if err != nil {
		return domain.Operation{}, err
	}
	_, digest, err := canonicalOperationInput(intentRaw)
	if err != nil {
		return domain.Operation{}, err
	}
	if id, expected, found, err := tx.idempotentOperation(ctx, input.Actor.ID, input.Idempotency); err != nil {
		return domain.Operation{}, err
	} else if found {
		if expected != digest {
			return domain.Operation{}, fmt.Errorf("%w: idempotency key was already used with different input", ErrConflict)
		}
		return tx.GetOperation(ctx, id)
	}
	var revisionID domain.ImageRevisionID
	var poolID, locationID sql.NullString
	var providerID domain.ProviderID
	var hostResource, state string
	var revisionNumber uint64
	err = tx.rw.QueryRowContext(ctx, `SELECT copy.revision_id, copy.storage_pool_id,
		copy.storage_location_id, copy.state, revision.revision_number,
		COALESCE(pool.provider_id, location.provider_id), host_resource.resource_id
		FROM image_copies copy
		JOIN image_revisions revision ON revision.id = copy.revision_id
		JOIN catalog_images image ON image.id = revision.image_id
		LEFT JOIN storage_pools pool ON pool.id = copy.storage_pool_id AND pool.lifecycle = 'active'
		LEFT JOIN storage_locations location ON location.id = copy.storage_location_id AND location.lifecycle = 'active'
		JOIN operation_resources host_resource ON host_resource.operation_id = copy.operation_id
		  AND host_resource.resource_kind = 'host'
		WHERE copy.id = ? AND (pool.id IS NOT NULL OR location.id IS NOT NULL) FOR UPDATE OF image`, input.CopyID).Scan(
		&revisionID, &poolID, &locationID, &state,
		&revisionNumber, &providerID, &hostResource)
	if errorsIsNoRows(err) {
		return domain.Operation{}, ErrNotFound
	}
	if err != nil {
		return domain.Operation{}, err
	}
	storage, err := scannedStorageRef(poolID, locationID)
	if err != nil {
		return domain.Operation{}, err
	}
	hostValue, err := strconv.ParseInt(hostResource, 10, 64)
	if err != nil || hostValue <= 0 || state != "ready" {
		return domain.Operation{}, fmt.Errorf("%w: ImageCopy is not ready for deletion", ErrConflict)
	}
	if _, err := tx.rw.ExecContext(ctx, `DELETE FROM volume_image_refs ref USING volumes volume, operations operation
		WHERE ref.image_copy_id = ? AND volume.id = ref.volume_id AND operation.id = volume.operation_id
		  AND volume.backing_state = 'none'
		  AND operation.state IN ('succeeded', 'failed', 'cancelled')`, input.CopyID); err != nil {
		return domain.Operation{}, dbError(err)
	}
	var references uint64
	if err := tx.rw.QueryRowContext(ctx, `SELECT
		(SELECT COUNT(*) FROM volume_image_refs WHERE image_copy_id = ?) +
		(SELECT COUNT(*) FROM server_media_assignments WHERE active_image_copy_id = ?) +
		(SELECT COUNT(*) FROM rescue_sessions WHERE active_image_copy_id = ?) +
		(SELECT COUNT(*) FROM native_hardware_changes WHERE image_copy_id = ?)`,
		input.CopyID, input.CopyID, input.CopyID, input.CopyID).Scan(&references); err != nil {
		return domain.Operation{}, err
	}
	if references != 0 {
		return domain.Operation{}, fmt.Errorf("%w: ImageCopy is referenced by active resources", ErrConflict)
	}
	storageKind := domain.ResourceKindStoragePool
	if storage.LocationID != "" {
		storageKind = domain.ResourceKindStorageLocation
	}
	target := domain.ResourceRef{Kind: storageKind, ID: storage.ID()}
	resources := []domain.ResourceRef{
		{Kind: domain.ResourceKindProvider, ID: string(providerID)},
		{Kind: domain.ResourceKindHost, ID: hostResource},
		{Kind: domain.ResourceKindImageRevision, ID: string(revisionID)},
		target,
	}
	operation, reused, err := tx.CreateOperation(ctx, domain.OperationCreate{
		Type: domain.OperationTypeImageDelete, Actor: input.Actor, Input: intentRaw,
		IdempotencyInput: intentRaw, BindingGeneration: revisionNumber,
		Resources: resources, Locks: []domain.OperationLock{{Resource: target}},
		Idempotency: input.Idempotency, RequestID: input.RequestID,
	})
	if err != nil || reused {
		return operation, err
	}
	result, err := tx.rw.ExecContext(ctx, `UPDATE image_copies
		SET state = 'deleting', delete_operation_id = ?, updated_at = ?
		WHERE id = ? AND state = 'ready'`, operation.ID, databaseTime(tx.now), input.CopyID)
	if err != nil {
		return domain.Operation{}, dbError(err)
	}
	if err := requireChanged(result); err != nil {
		return domain.Operation{}, fmt.Errorf("%w: ImageCopy changed before deletion", ErrConflict)
	}
	return operation, nil
}

// PrepareImageDeleteDispatch derives the exact Provider ref from the locked
// copy; no backend identity is accepted from the HTTP caller.
func (s *Platform) PrepareImageDeleteDispatch(ctx context.Context, operationID domain.OperationID) (OperationDispatch, error) {
	var dispatch OperationDispatch
	err := s.Write(ctx, func(tx *PlatformTx) error {
		var err error
		dispatch, err = tx.prepareImageDeleteDispatch(ctx, operationID)
		return err
	})
	return dispatch, err
}

func (tx *PlatformTx) prepareImageDeleteDispatch(ctx context.Context, operationID domain.OperationID) (OperationDispatch, error) {
	if dispatch, err := getOperationDispatch(ctx, tx.rw, operationID); err == nil {
		return dispatch, nil
	} else if !errors.Is(err, ErrNotFound) {
		return OperationDispatch{}, err
	}
	operation, err := tx.GetOperation(ctx, operationID)
	if err != nil {
		return OperationDispatch{}, err
	}
	var intent struct {
		CopyID string `json:"copy_id"`
	}
	if json.Unmarshal(operation.Input, &intent) != nil || intent.CopyID == "" ||
		operation.Type != domain.OperationTypeImageDelete || operation.State != domain.OperationStateQueued {
		return OperationDispatch{}, fmt.Errorf("%w: queued Image delete Operation is required", ErrConflict)
	}
	var revisionID domain.ImageRevisionID
	var poolID, locationID sql.NullString
	var providerID domain.ProviderID
	var copyState, backendKind, digest, format, storageBackend, rootPath, mountIdentity string
	var size databaseBytes
	var pveType, pveDisk sql.NullString
	var pveVMID sql.NullInt64
	var pveMedia, nativeObject sql.NullString
	var createdByOperation domain.OperationID
	err = tx.rw.QueryRowContext(ctx, `SELECT copy.revision_id, copy.storage_pool_id, copy.storage_location_id, copy.state,
		copy.backend_kind, copy.pve_guest_type, copy.pve_template_vmid, copy.pve_system_disk,
		copy.pve_media_volume_id, copy.native_object_path, copy.operation_id, revision.digest, revision.size_bytes,
		revision.format, COALESCE(pool.provider_id, location.provider_id),
		COALESCE(pool.backend_identity, ''), COALESCE(location.root_path, ''), COALESCE(location.mount_identity, '')
		FROM image_copies copy JOIN image_revisions revision ON revision.id = copy.revision_id
		LEFT JOIN storage_pools pool ON pool.id = copy.storage_pool_id AND pool.lifecycle = 'active'
		LEFT JOIN storage_locations location ON location.id = copy.storage_location_id AND location.lifecycle = 'active'
		WHERE copy.id = ? AND (pool.id IS NOT NULL OR location.id IS NOT NULL)`, intent.CopyID).Scan(
		&revisionID, &poolID, &locationID, &copyState,
		&backendKind, &pveType, &pveVMID, &pveDisk, &pveMedia, &nativeObject, &createdByOperation,
		&digest, &size, &format, &providerID, &storageBackend, &rootPath, &mountIdentity)
	if err != nil {
		return OperationDispatch{}, err
	}
	sizeBytes, err := readDBBytes(size)
	if err != nil {
		return OperationDispatch{}, err
	}
	if copyState != "deleting" || operation.BindingGeneration == 0 {
		return OperationDispatch{}, fmt.Errorf("%w: ImageCopy deletion facts changed", ErrConflict)
	}
	storage, err := scannedStorageRef(poolID, locationID)
	if err != nil {
		return OperationDispatch{}, err
	}
	var hostResource string
	if err := tx.rw.QueryRowContext(ctx, `SELECT resource_id FROM operation_resources
		WHERE operation_id = ? AND resource_kind = 'host'`, operation.ID).Scan(&hostResource); err != nil {
		return OperationDispatch{}, err
	}
	hostValue, err := strconv.ParseInt(hostResource, 10, 64)
	if err != nil || hostValue <= 0 {
		return OperationDispatch{}, fmt.Errorf("stored Image delete Host is invalid")
	}
	host, err := tx.GetHost(ctx, domain.HostID(hostValue))
	if err != nil {
		return OperationDispatch{}, err
	}
	providerValue, err := tx.GetProvider(ctx, providerID)
	if err != nil {
		return OperationDispatch{}, err
	}
	if host.ProviderID != providerID || host.Lifecycle != domain.HostLifecycleEnrolled || host.Maintenance ||
		host.InstallationID == "" || providerValue.State != domain.ProviderStateActive ||
		!host.Capabilities.Has(domain.CapabilityImageDelete) ||
		!providerValue.Capabilities.Has(domain.CapabilityImageDelete) {
		return OperationDispatch{}, fmt.Errorf("%w: Image delete Host is not writable", ErrConflict)
	}
	request := nodeproto.ImageDeleteRequest{
		Operation: nodeproto.OperationMeta{OperationID: operation.ID, BindingGeneration: operation.BindingGeneration},
		CopyID:    intent.CopyID, RevisionID: revisionID, Storage: storage,
		Digest: digest, SizeBytes: sizeBytes, Format: format,
	}
	if backendKind == "pve_template" && providerValue.Kind == domain.ProviderKindPVE &&
		host.Profile == domain.NodeProfilePVE && pveType.Valid && pveVMID.Valid && pveDisk.Valid {
		request.PVE = &nodeproto.PVEImageDeleteTarget{Storage: storageBackend,
			CreatedByOperationID: createdByOperation, Ref: domain.PVEImageCopyRef{
				GuestType: domain.PVEGuestType(pveType.String), TemplateVMID: uint32(pveVMID.Int64),
				SystemDisk: pveDisk.String,
			}}
	} else if backendKind == "pve_media" && providerValue.Kind == domain.ProviderKindPVE &&
		host.Profile == domain.NodeProfilePVE && pveMedia.Valid {
		request.PVEMedia = &nodeproto.PVEMediaDeleteTarget{Storage: storageBackend, VolumeID: pveMedia.String}
	} else if (backendKind == "native_base" || backendKind == "native_media") &&
		providerValue.Kind == domain.ProviderKindNativeQEMU && host.Profile == domain.NodeProfileNativeQEMU && nativeObject.Valid {
		request.Native = &nodeproto.NativeImageImportTarget{Location: nodeproto.NativeStorageTarget{
			LocationID: storage.LocationID, RootPath: rootPath, MountIdentity: mountIdentity},
			ObjectPath: nativeObject.String}
	} else {
		return OperationDispatch{}, fmt.Errorf("%w: ImageCopy backend identity changed", ErrConflict)
	}
	digestValue, err := nodeproto.ImageDeleteInputDigest(request)
	if err != nil {
		return OperationDispatch{}, err
	}
	request.Operation.InputDigest = digestValue
	payload, err := json.Marshal(request)
	if err != nil {
		return OperationDispatch{}, err
	}
	_, err = tx.rw.ExecContext(ctx, `INSERT INTO operation_dispatches (
		operation_id, host_id, installation_id, protocol, method, payload_json,
		input_digest, state, created_at
	) VALUES (?, ?, ?, ?, ?, ?, ?, 'prepared', ?)`, operation.ID, host.ID,
		host.InstallationID, nodeproto.ProtocolBusinessV1, nodeproto.MethodImageDelete,
		string(payload), digestValue, databaseTime(tx.now))
	if err != nil {
		return OperationDispatch{}, dbError(err)
	}
	return getOperationDispatch(ctx, tx.rw, operation.ID)
}

// CompleteImageDelete removes the database copy only after the Node proves the
// exact backend object is absent.
func (s *Platform) CompleteImageDelete(ctx context.Context, dispatch OperationDispatch) (domain.Operation, error) {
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
		request, requestErr := nodeproto.DecodePayload[nodeproto.ImageDeleteRequest](current.Payload, 1<<20)
		result, resultErr := nodeproto.DecodePayload[nodeproto.ImageDeleteResult](current.NodeResult, 64<<10)
		if operation.Type != domain.OperationTypeImageDelete || current.Method != nodeproto.MethodImageDelete ||
			current.State != OperationDispatchAcknowledged || current.NodeState != domain.OperationStateSucceeded ||
			requestErr != nil || request.Validate() != nil || resultErr != nil || result.Validate() != nil ||
			result.CopyID != request.CopyID {
			return fmt.Errorf("%w: Image delete is not ready to complete", ErrConflict)
		}
		if err := tx.deleteImageCopy(ctx, request.CopyID); err != nil {
			return err
		}
		operation, err = tx.FinishOperation(ctx, operation.ID, operation.State, OperationFinish{
			State: domain.OperationStateSucceeded, Phase: "provider_succeeded",
			ProviderTaskRef: current.ProviderTaskRef,
		})
		return err
	})
	return operation, err
}

func (tx *PlatformTx) failImageDelete(ctx context.Context, operationID domain.OperationID) error {
	result, err := tx.rw.ExecContext(ctx, `UPDATE image_copies
		SET state = 'ready', delete_operation_id = NULL, updated_at = ?
		WHERE delete_operation_id = ? AND state = 'deleting'`, databaseTime(tx.now), operationID)
	if err != nil {
		return dbError(err)
	}
	return requireChanged(result)
}
