package store

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Ithildur/virtoka/internal/credential"
	"github.com/Ithildur/virtoka/internal/domain"
)

const imageRevisionSourceEncryptionDomain = "image-revision-source"

// ImageSourceCreate registers metadata and an encrypted URL for a catalog
// revision source.
type ImageSourceCreate struct {
	ImageID        string
	ExpectedDigest string
	Digest         string
	SizeBytes      domain.Bytes
	Format         string
	MediaType      string
	Contract       domain.ImageContract
	SourceURL      []byte
	Actor          domain.PrincipalRef
	CheckedAt      time.Time
}

type imageRevisionSource struct {
	ExpectedDigest string
	MediaType      string
	URL            []byte
	CheckedAt      time.Time
}

type imageCopyRecord struct {
	ID               string
	State            string
	OperationID      domain.OperationID
	BackendKind      string
	PVEGuestType     domain.PVEGuestType
	PVETemplateVMID  uint32
	PVESystemDisk    string
	PVEMediaVolumeID string
	NativeObjectPath string
}

// CreateCatalogImage creates a stable catalog name without mutable content.
func (tx *PlatformTx) CreateCatalogImage(ctx context.Context, name string,
	kind domain.CatalogImageKind) (domain.CatalogImage, error) {
	return tx.createCatalogImage(ctx, "", "", name, kind)
}

func (tx *PlatformTx) createCatalogImage(ctx context.Context, subscriptionID, key, name string,
	kind domain.CatalogImageKind) (domain.CatalogImage, error) {
	if err := validateDisplayName(name, "catalog image name"); err != nil {
		return domain.CatalogImage{}, err
	}
	if key != "" && !validUpstreamImageKey(key) {
		return domain.CatalogImage{}, fmt.Errorf("%w: subscription image key is invalid", ErrInvalid)
	}
	if err := kind.Validate(); err != nil {
		return domain.CatalogImage{}, fmt.Errorf("%w: %v", ErrInvalid, err)
	}
	id, err := newID("image")
	if err != nil {
		return domain.CatalogImage{}, err
	}
	now := databaseTime(tx.now)
	_, err = tx.rw.ExecContext(ctx, `INSERT INTO catalog_images (
		id, name, kind, subscription_id, upstream_key, enabled, lifecycle, created_at, updated_at
	) VALUES (?, ?, ?, ?, ?, TRUE, 'active', ?, ?)`, id, name, kind, nullString(subscriptionID), nullString(key), now, now)
	if err != nil {
		return domain.CatalogImage{}, dbError(err)
	}
	return domain.CatalogImage{
		ID: id, Name: name, Kind: kind, SubscriptionID: subscriptionID, Enabled: true,
		Lifecycle: domain.ImageLifecycleActive,
		CreatedAt: tx.now, UpdatedAt: tx.now,
	}, nil
}

// RetireCatalogImage prevents new imports and future Server use while keeping
// immutable revisions available to resources that already reference them.
func (tx *PlatformTx) RetireCatalogImage(ctx context.Context, id string) (domain.CatalogImage, bool, error) {
	if id == "" {
		return domain.CatalogImage{}, false, fmt.Errorf("%w: Catalog Image identity is required", ErrInvalid)
	}
	current, err := tx.GetCatalogImage(ctx, id)
	if err != nil {
		return domain.CatalogImage{}, false, err
	}
	if current.SubscriptionID != "" {
		return domain.CatalogImage{}, false, fmt.Errorf("%w: subscription image cannot be deleted", ErrConflict)
	}
	result, err := tx.rw.ExecContext(ctx, `UPDATE catalog_images SET lifecycle = 'retired', updated_at = ?
		WHERE id = ? AND lifecycle = 'active'`, databaseTime(tx.now), id)
	if err != nil {
		return domain.CatalogImage{}, false, dbError(err)
	}
	rows, err := result.RowsAffected()
	if err != nil {
		return domain.CatalogImage{}, false, err
	}
	image, err := tx.GetCatalogImage(ctx, id)
	if err != nil {
		return domain.CatalogImage{}, false, err
	}
	return image, rows == 1, nil
}

// SetCatalogImageEnabled controls whether an image is offered for new work.
func (tx *PlatformTx) SetCatalogImageEnabled(ctx context.Context, id string, enabled bool) (domain.CatalogImage, error) {
	if _, err := tx.rw.ExecContext(ctx, `UPDATE catalog_images SET enabled = ?, updated_at = ? WHERE id = ?`,
		enabled, tx.now, id); err != nil {
		return domain.CatalogImage{}, dbError(err)
	}
	return tx.GetCatalogImage(ctx, id)
}

// StageImageCopy creates a controlled storage target for a verified transfer.
func (tx *PlatformTx) StageImageCopy(ctx context.Context, operationID domain.OperationID,
	revisionID domain.ImageRevisionID, storage domain.StorageRef, ref domain.ImageCopyRef) (string, error) {
	if err := tx.requireImageCopyOperationResources(ctx, operationID, revisionID, storage); err != nil {
		return "", err
	}
	if storage.Validate() != nil {
		return "", fmt.Errorf("%w: image storage identity is invalid", ErrInvalid)
	}
	var providerKind domain.ProviderKind
	var format string
	query := `SELECT provider.kind, revision.format FROM image_revisions revision
		JOIN storage_pools storage ON storage.id = ? AND storage.lifecycle = 'active'
		JOIN providers provider ON provider.id = storage.provider_id
		WHERE revision.id = ? AND revision.retired_at IS NULL`
	storageID := any(storage.PoolID)
	if storage.LocationID != "" {
		query = `SELECT provider.kind, revision.format FROM image_revisions revision
			JOIN storage_locations storage ON storage.id = ? AND storage.lifecycle = 'active'
			JOIN providers provider ON provider.id = storage.provider_id
			WHERE revision.id = ? AND revision.retired_at IS NULL`
		storageID = storage.LocationID
	}
	if err := tx.rw.QueryRowContext(ctx, query, storageID, revisionID).Scan(&providerKind, &format); err != nil {
		if errorsIsNoRows(err) {
			return "", fmt.Errorf("%w: image revision or storage target is unavailable", ErrInvalid)
		}
		return "", err
	}
	backendKind, pveType, pveVMID, pveDisk, pveMedia, nativeObject, err := imageCopyColumns(providerKind, format, ref)
	if err != nil {
		return "", err
	}
	id, err := newID("image-copy")
	if err != nil {
		return "", err
	}
	now := databaseTime(tx.now)
	_, err = tx.rw.ExecContext(ctx, `INSERT INTO image_copies (
		id, revision_id, storage_pool_id, storage_location_id, backend_kind, pve_guest_type,
		pve_template_vmid, pve_system_disk, pve_media_volume_id, native_object_path, state, operation_id,
		created_at, updated_at
	) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 'staging', ?, ?, ?)`, id, revisionID,
		nullStoragePoolID(storage.PoolID), nullStorageLocationID(storage.LocationID),
		backendKind, pveType, pveVMID, pveDisk, pveMedia, nativeObject, operationID, now, now)
	if err != nil {
		return "", dbError(err)
	}
	return id, nil
}

func (tx *PlatformTx) requireImageCopyOperationResources(ctx context.Context,
	operationID domain.OperationID, revisionID domain.ImageRevisionID, storage domain.StorageRef) error {
	storageKind := domain.ResourceKindStoragePool
	if storage.LocationID != "" {
		storageKind = domain.ResourceKindStorageLocation
	}
	var count int
	if err := tx.rw.QueryRowContext(ctx, `SELECT COUNT(*) FROM operation_resources resource
		JOIN operations operation ON operation.id = resource.operation_id
		WHERE operation.id = ? AND operation.state IN ('queued', 'running', 'cancel_requested')
		  AND ((resource.resource_kind = 'image_revision' AND resource.resource_id = ?)
		    OR (resource.resource_kind = ? AND resource.resource_id = ?))`,
		operationID, revisionID, storageKind, storage.ID()).Scan(&count); err != nil {
		return err
	}
	if count != 2 {
		return fmt.Errorf("%w: ImageCopy Operation resources are incomplete", ErrConflict)
	}
	return nil
}

func imageCopyColumns(providerKind domain.ProviderKind, format string, ref domain.ImageCopyRef) (string, any, any, any, any, any, error) {
	if providerKind == domain.ProviderKindPVE && format != "iso" && ref.PVE != nil && ref.PVEMedia == nil && ref.Native == nil {
		pve := ref.PVE
		validDisk := pve.GuestType == domain.PVEGuestTypeLXC && pve.SystemDisk == "rootfs" ||
			pve.GuestType == domain.PVEGuestTypeQEMU &&
				(pve.SystemDisk == "scsi0" || pve.SystemDisk == "virtio0" || pve.SystemDisk == "sata0" || pve.SystemDisk == "ide0")
		if pve.TemplateVMID < 100 || pve.TemplateVMID > 999999999 || !validDisk {
			return "", nil, nil, nil, nil, nil, fmt.Errorf("%w: PVE template identity is invalid", ErrInvalid)
		}
		return "pve_template", pve.GuestType, pve.TemplateVMID, pve.SystemDisk, nil, nil, nil
	}
	if providerKind == domain.ProviderKindPVE && format == "iso" && ref.PVEMedia != nil && ref.PVE == nil && ref.Native == nil {
		volumeID := ref.PVEMedia.VolumeID
		if len(volumeID) > 512 || !strings.Contains(volumeID, ":iso/") || strings.ContainsAny(volumeID, "\\\x00\r\n") {
			return "", nil, nil, nil, nil, nil, fmt.Errorf("%w: PVE media identity is invalid", ErrInvalid)
		}
		return "pve_media", nil, nil, nil, volumeID, nil, nil
	}
	if providerKind == domain.ProviderKindNativeQEMU && ref.Native != nil && ref.PVE == nil && ref.PVEMedia == nil {
		objectID := ref.Native.ObjectPath
		if objectID == "" || len(objectID) > 160 || strings.ContainsAny(objectID, "/\\\x00\r\n") {
			return "", nil, nil, nil, nil, nil, fmt.Errorf("%w: Native image object identity is invalid", ErrInvalid)
		}
		for _, character := range objectID {
			if character != '-' && character != '_' && character != '.' &&
				(character < '0' || character > '9') && (character < 'A' || character > 'Z') &&
				(character < 'a' || character > 'z') {
				return "", nil, nil, nil, nil, nil, fmt.Errorf("%w: Native image object identity is invalid", ErrInvalid)
			}
		}
		backendKind := "native_base"
		if format == "iso" {
			backendKind = "native_media"
		} else if format != "qcow2" && format != "raw" {
			return "", nil, nil, nil, nil, nil, fmt.Errorf("%w: Native image format is unsupported", ErrInvalid)
		}
		return backendKind, nil, nil, nil, nil, objectID, nil
	}
	return "", nil, nil, nil, nil, nil, fmt.Errorf("%w: image copy identity does not match Provider kind", ErrInvalid)
}

// MarkImageCopyReady records digest verification completion.
func (tx *PlatformTx) MarkImageCopyReady(ctx context.Context, id string) error {
	result, err := tx.rw.ExecContext(ctx, `UPDATE image_copies SET state = 'ready', verified_at = ?, checked_at = ?, updated_at = ?
		WHERE id = ? AND state = 'staging'`, databaseTime(tx.now), databaseTime(tx.now), databaseTime(tx.now), id)
	if err != nil {
		return dbError(err)
	}
	return requireChanged(result)
}

// LinkVolumeImage increments the effective content refcount through a durable relation.
func (tx *PlatformTx) LinkVolumeImage(ctx context.Context, volumeID, copyID string) error {
	result, err := tx.rw.ExecContext(ctx, `INSERT INTO volume_image_refs (volume_id, image_copy_id)
		SELECT volume.id, copy.id FROM volumes volume
		JOIN image_copies copy ON copy.id = ?
		  AND copy.storage_pool_id IS NOT DISTINCT FROM volume.storage_pool_id
		  AND copy.storage_location_id IS NOT DISTINCT FROM volume.storage_location_id
		  AND copy.state = 'ready'
		WHERE volume.id = ? AND volume.lifecycle IN ('reserved', 'active')`, copyID, volumeID)
	if err != nil {
		return dbError(err)
	}
	if err := requireChanged(result); err != nil {
		return fmt.Errorf("%w: Volume and ready image copy do not share a storage pool", ErrInvalid)
	}
	return nil
}

// LinkReservedVolumeImage records the exact lazy copy dependency owned by one
// queued provision or reinstall Operation. Dispatch waits until it is ready.
func (tx *PlatformTx) LinkReservedVolumeImage(ctx context.Context,
	operationID domain.OperationID, volumeID, copyID string) error {
	result, err := tx.rw.ExecContext(ctx, `INSERT INTO volume_image_refs (volume_id, image_copy_id)
		SELECT volume.id, copy.id FROM volumes volume
		JOIN operations operation ON operation.id = volume.operation_id
		JOIN image_copies copy ON copy.id = ?
		  AND copy.storage_pool_id IS NOT DISTINCT FROM volume.storage_pool_id
		  AND copy.storage_location_id IS NOT DISTINCT FROM volume.storage_location_id
		  AND copy.state IN ('staging', 'ready')
		WHERE volume.id = ? AND volume.operation_id = ? AND volume.lifecycle = 'reserved'
		  AND operation.state = 'queued'`, copyID, volumeID, operationID)
	if err != nil {
		return dbError(err)
	}
	if err := requireChanged(result); err != nil {
		return fmt.Errorf("%w: reserved Volume and ImageCopy dependency do not match", ErrConflict)
	}
	return nil
}

// deleteImageCopy removes only a copy already locked by an ImageDelete
// Operation. It requires zero live references and preserves the revision.
func (tx *PlatformTx) deleteImageCopy(ctx context.Context, id string) error {
	result, err := tx.rw.ExecContext(ctx, `DELETE FROM image_copies
		WHERE id = ? AND state = 'deleting'
		  AND NOT EXISTS (SELECT 1 FROM volume_image_refs WHERE image_copy_id = image_copies.id)
		  AND NOT EXISTS (SELECT 1 FROM server_media_assignments
		    WHERE active_image_copy_id = image_copies.id)
		  AND NOT EXISTS (SELECT 1 FROM rescue_sessions
		    WHERE active_image_copy_id = image_copies.id)
		  AND NOT EXISTS (SELECT 1 FROM native_hardware_changes WHERE image_copy_id = image_copies.id)`, id)
	if err != nil {
		return dbError(err)
	}
	if err := requireChanged(result); err != nil {
		return fmt.Errorf("%w: image copy is referenced or not deletable", ErrConflict)
	}
	return nil
}

func validSHA256Digest(value string) bool {
	if !strings.HasPrefix(value, "sha256:") || len(value) != len("sha256:")+sha256.Size*2 {
		return false
	}
	_, err := hex.DecodeString(strings.TrimPrefix(value, "sha256:"))
	return err == nil
}

func validateImageContract(contract domain.ImageContract, format string, now time.Time) error {
	if err := contract.Validate(format); err != nil {
		return fmt.Errorf("%w: %v", ErrInvalid, err)
	}
	if contract.Purpose == domain.ImagePurposeRescue &&
		(contract.ExpiresAt == nil || !contract.ExpiresAt.After(now.UTC())) {
		return fmt.Errorf("%w: rescue image expiry must be in the future", ErrInvalid)
	}
	return nil
}

// CreateImageRevisionSource adds an immutable catalog revision whose bytes are
// materialized lazily into Provider storage when a Server first uses it.
func (tx *PlatformTx) CreateImageRevisionSource(ctx context.Context, input ImageSourceCreate) (domain.ImageRevision, error) {
	if input.ImageID == "" ||
		input.ExpectedDigest != "" && !validSHA256Digest(input.ExpectedDigest) ||
		input.Digest != "" && !validSHA256Digest(input.Digest) ||
		(input.Digest == "") != (input.SizeBytes == 0) ||
		input.Digest != "" && input.ExpectedDigest != input.Digest ||
		(input.Format != "qcow2" && input.Format != "raw" && input.Format != "iso") ||
		len(input.MediaType) > 255 || strings.ContainsAny(input.MediaType, "\x00\r\n") ||
		len(input.SourceURL) < len("http://a.b/") || len(input.SourceURL) > 2048 ||
		!utf8.Valid(input.SourceURL) || input.CheckedAt.IsZero() {
		return domain.ImageRevision{}, fmt.Errorf("%w: image source contract is invalid", ErrInvalid)
	}
	if err := validateOperationActor(input.Actor); err != nil {
		return domain.ImageRevision{}, err
	}
	if err := validateImageContract(input.Contract, input.Format, tx.now); err != nil {
		return domain.ImageRevision{}, err
	}
	contractRaw, err := json.Marshal(input.Contract)
	if err != nil {
		return domain.ImageRevision{}, fmt.Errorf("%w: image contract is invalid", ErrInvalid)
	}
	image, err := tx.GetCatalogImage(ctx, input.ImageID)
	if err != nil {
		return domain.ImageRevision{}, err
	}
	if image.Lifecycle != domain.ImageLifecycleActive {
		return domain.ImageRevision{}, fmt.Errorf("%w: Catalog Image is retired", ErrConflict)
	}
	if err := image.Kind.Accepts(input.Contract, input.Format); err != nil {
		return domain.ImageRevision{}, fmt.Errorf("%w: %v", ErrInvalid, err)
	}
	var number uint64
	if err := tx.rw.QueryRowContext(ctx, `SELECT COALESCE(MAX(revision_number), 0) + 1
		FROM image_revisions WHERE image_id = ?`, input.ImageID).Scan(&number); err != nil {
		return domain.ImageRevision{}, err
	}
	id, err := newID("image-revision")
	if err != nil {
		return domain.ImageRevision{}, err
	}
	revision := domain.ImageRevision{ID: domain.ImageRevisionID(id), ImageID: input.ImageID,
		Number: number, Digest: input.Digest, SizeBytes: input.SizeBytes,
		Format: input.Format, Contract: input.Contract,
		CreatedAt: tx.now, CreatedBy: input.Actor.ID}
	envelope, err := tx.keyring.Seal(imageRevisionSourceEncryptionDomain,
		[]string{string(revision.ID)}, input.SourceURL)
	if err != nil {
		return domain.ImageRevision{}, err
	}
	_, err = tx.rw.ExecContext(ctx, `INSERT INTO image_revisions (
		id, image_id, revision_number, digest, size_bytes, format,
		contract_json, created_at, created_by
	) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`, revision.ID, revision.ImageID,
		revision.Number, revision.Digest, dbBytes(revision.SizeBytes), revision.Format,
		string(contractRaw), databaseTime(tx.now), revision.CreatedBy)
	if err != nil {
		return domain.ImageRevision{}, dbError(err)
	}
	_, err = tx.rw.ExecContext(ctx, `INSERT INTO image_revision_sources (
		revision_id, expected_digest, media_type, source_url_ciphertext,
		cipher_version, key_version, checked_at
	) VALUES (?, ?, ?, ?, ?, ?, ?)`, revision.ID, input.ExpectedDigest, input.MediaType,
		envelope.Ciphertext, envelope.CipherVersion, envelope.KeyVersion, databaseTime(input.CheckedAt))
	if err != nil {
		return domain.ImageRevision{}, dbError(err)
	}
	return revision, nil
}

func (tx *PlatformTx) imageRevisionSource(ctx context.Context,
	revisionID domain.ImageRevisionID) (imageRevisionSource, error) {
	var source imageRevisionSource
	var envelope credential.Envelope
	var checkedAt time.Time
	err := tx.rw.QueryRowContext(ctx, `SELECT expected_digest, media_type,
		source_url_ciphertext, cipher_version, key_version, checked_at
		FROM image_revision_sources WHERE revision_id = ?`, revisionID).Scan(
		&source.ExpectedDigest, &source.MediaType, &envelope.Ciphertext,
		&envelope.CipherVersion, &envelope.KeyVersion, &checkedAt)
	if err != nil {
		if errorsIsNoRows(err) {
			return imageRevisionSource{}, fmt.Errorf("%w: ImageRevision source is unavailable", ErrConflict)
		}
		return imageRevisionSource{}, err
	}
	source.CheckedAt, err = readTime(checkedAt)
	if err != nil {
		return imageRevisionSource{}, err
	}
	source.URL, err = tx.keyring.Open(envelope, imageRevisionSourceEncryptionDomain,
		[]string{string(revisionID)})
	if err != nil {
		return imageRevisionSource{}, fmt.Errorf("open ImageRevision source: %w", err)
	}
	if len(source.URL) < len("http://a.b/") || len(source.URL) > 2048 ||
		source.ExpectedDigest != "" && !validSHA256Digest(source.ExpectedDigest) {
		clear(source.URL)
		return imageRevisionSource{}, fmt.Errorf("stored ImageRevision source is invalid")
	}
	return source, nil
}

func (tx *PlatformTx) imageCopy(ctx context.Context, revisionID domain.ImageRevisionID,
	storage domain.StorageRef) (imageCopyRecord, bool, error) {
	var copy imageCopyRecord
	var pveType, pveDisk, pveMedia, nativeObject sql.NullString
	var pveVMID sql.NullInt64
	query := `SELECT id, state, operation_id, backend_kind, pve_guest_type,
		pve_template_vmid, pve_system_disk, pve_media_volume_id, native_object_path
		FROM image_copies WHERE revision_id = ? AND storage_pool_id = ?`
	storageID := any(storage.PoolID)
	if storage.LocationID != "" {
		query = `SELECT id, state, operation_id, backend_kind, pve_guest_type,
			pve_template_vmid, pve_system_disk, pve_media_volume_id, native_object_path
			FROM image_copies WHERE revision_id = ? AND storage_location_id = ?`
		storageID = storage.LocationID
	}
	err := tx.rw.QueryRowContext(ctx, query, revisionID, storageID).Scan(
		&copy.ID, &copy.State, &copy.OperationID, &copy.BackendKind, &pveType,
		&pveVMID, &pveDisk, &pveMedia, &nativeObject)
	if errorsIsNoRows(err) {
		return imageCopyRecord{}, false, nil
	}
	if err != nil {
		return imageCopyRecord{}, false, err
	}
	if pveType.Valid {
		copy.PVEGuestType = domain.PVEGuestType(pveType.String)
	}
	if pveVMID.Valid {
		copy.PVETemplateVMID = uint32(pveVMID.Int64)
	}
	if pveDisk.Valid {
		copy.PVESystemDisk = pveDisk.String
	}
	if pveMedia.Valid {
		copy.PVEMediaVolumeID = pveMedia.String
	}
	if nativeObject.Valid {
		copy.NativeObjectPath = nativeObject.String
	}
	return copy, true, nil
}

func (tx *PlatformTx) validateImageCopyDestination(ctx context.Context, revision domain.ImageRevision,
	storage domain.StorageRef, providerID domain.ProviderID, hostID domain.HostID,
	requireImport bool) (domain.ProviderKind, error) {
	if storage.Validate() != nil || providerID == "" || hostID <= 0 {
		return "", fmt.Errorf("%w: image copy destination is invalid", ErrInvalid)
	}
	providerValue, err := tx.GetProvider(ctx, providerID)
	if err != nil {
		return "", err
	}
	host, err := tx.GetHost(ctx, hostID)
	if err != nil {
		return "", err
	}
	expectedProfile := nodeProfileForProvider(providerValue.Kind)
	if providerValue.State != domain.ProviderStateActive || host.ProviderID != providerID ||
		host.Profile != expectedProfile || host.Lifecycle != domain.HostLifecycleEnrolled ||
		host.Maintenance || host.InstallationID == "" || requireImport &&
		(!providerValue.Capabilities.Has(domain.CapabilityImageImport) ||
			!host.Capabilities.Has(domain.CapabilityImageImport)) {
		return "", fmt.Errorf("%w: target Host cannot materialize Catalog Images", ErrConflict)
	}
	if storage.PoolID != "" {
		pool, err := tx.GetStoragePool(ctx, storage.PoolID)
		if err != nil {
			return "", err
		}
		requiredContent := "images"
		if revision.Format == "iso" {
			requiredContent = "iso"
		}
		if providerValue.Kind != domain.ProviderKindPVE || pool.ProviderID != providerID ||
			pool.Lifecycle != domain.ResourceLifecycleActive || !validPVEStorageID(pool.BackendIdentity) ||
			!slices.Contains(pool.Capabilities, requiredContent) ||
			pool.HostID != nil && *pool.HostID != hostID {
			return "", fmt.Errorf("%w: target PVE storage cannot materialize this image", ErrConflict)
		}
		if revision.Contract.Guest != nil {
			requiredArchitecture := map[string]string{"x86_64": "amd64", "aarch64": "arm64"}[revision.Contract.Guest.Architecture]
			if requiredArchitecture == "" || host.Architecture != requiredArchitecture {
				return "", fmt.Errorf("%w: image architecture differs from target Host", ErrConflict)
			}
		}
		return providerValue.Kind, nil
	}
	location, err := tx.GetStorageLocation(ctx, storage.LocationID)
	if err != nil {
		return "", err
	}
	if providerValue.Kind != domain.ProviderKindNativeQEMU || location.ProviderID != providerID ||
		location.HostID != hostID || location.Lifecycle != domain.ResourceLifecycleActive || !location.Active {
		return "", fmt.Errorf("%w: target Native storage cannot materialize this image", ErrConflict)
	}
	return providerValue.Kind, nil
}

// ensureImageCopy returns the selected ready copy or stages one lazy Host pull.
// The caller records the returned copy as its durable dependency.
func (tx *PlatformTx) ensureImageCopy(ctx context.Context, parent domain.Operation,
	revisionID domain.ImageRevisionID, storage domain.StorageRef,
	providerID domain.ProviderID, hostID domain.HostID) (imageCopyRecord, error) {
	if parent.ID == "" || parent.State != domain.OperationStateQueued {
		return imageCopyRecord{}, fmt.Errorf("%w: queued parent Operation is required", ErrConflict)
	}
	if err := tx.lockImageCopyTarget(ctx, revisionID, storage); err != nil {
		return imageCopyRecord{}, err
	}
	revision, err := tx.GetImageRevision(ctx, revisionID)
	if err != nil {
		return imageCopyRecord{}, err
	}
	if revision.RetiredAt != nil {
		return imageCopyRecord{}, fmt.Errorf("%w: ImageRevision is retired", ErrConflict)
	}
	copy, found, err := tx.imageCopy(ctx, revisionID, storage)
	if err != nil {
		return imageCopyRecord{}, err
	}
	providerKind, err := tx.validateImageCopyDestination(ctx, revision, storage, providerID, hostID,
		!found || copy.State == "failed" || copy.State == "missing")
	if err != nil {
		return imageCopyRecord{}, err
	}
	if found && (copy.State == "ready" || copy.State == "staging") {
		return copy, nil
	}
	if found && copy.State == "deleting" {
		return imageCopyRecord{}, fmt.Errorf("%w: ImageCopy is being deleted", ErrConflict)
	}
	source, err := tx.imageRevisionSource(ctx, revisionID)
	if err != nil {
		return imageCopyRecord{}, err
	}
	clear(source.URL)
	manifest := domain.ObjectManifest{ObjectID: string(revision.ID), Digest: source.ExpectedDigest,
		ChunkSize: 4 << 20}
	if revision.Digest != "" {
		manifest.Digest, manifest.SizeBytes = revision.Digest, revision.SizeBytes
	}
	intent := domain.ImportImageIntent{ImageID: revision.ImageID, RevisionID: revision.ID,
		Storage: storage, SourceManifest: manifest,
		MaximumBytes: domain.MaximumCatalogImageBytes, Format: revision.Format}
	operationInput, err := json.Marshal(intent)
	if err != nil {
		return imageCopyRecord{}, err
	}
	storageKind := domain.ResourceKindStoragePool
	if storage.LocationID != "" {
		storageKind = domain.ResourceKindStorageLocation
	}
	resources := []domain.ResourceRef{
		{Kind: domain.ResourceKindProvider, ID: string(providerID)},
		{Kind: domain.ResourceKindHost, ID: strconv.FormatInt(int64(hostID), 10)},
		{Kind: domain.ResourceKindCatalogImage, ID: revision.ImageID},
		{Kind: domain.ResourceKindImageRevision, ID: string(revision.ID)},
		{Kind: storageKind, ID: storage.ID()},
	}
	keyHash := sha256.Sum256(bytesJoin([]byte("image-copy-v1"), []byte(parent.ID), []byte(revision.ID)))
	operation, reused, err := tx.CreateOperation(ctx, domain.OperationCreate{
		Type:  domain.OperationTypeImageImport,
		Actor: domain.PrincipalRef{Kind: domain.PrincipalKindSystem, ID: "image-materializer"},
		Input: operationInput, BindingGeneration: revision.Number,
		Resources: resources,
		Idempotency: domain.OperationIdempotency{Method: "POST",
			ResourceScope: "/internal/image-copies/" + string(parent.ID), KeyHash: keyHash,
			ExpiresAt: tx.now.Add(7 * 24 * time.Hour)},
		RequestID: "image-materializer:" + string(parent.ID),
	})
	if err != nil {
		return imageCopyRecord{}, err
	}
	if !reused {
		if err := tx.stageImageImport(ctx, operation.ID, revision.ID, storage,
			providerKind, revision.Format); err != nil {
			return imageCopyRecord{}, err
		}
	}
	copy, found, err = tx.imageCopy(ctx, revisionID, storage)
	if err != nil {
		return imageCopyRecord{}, err
	}
	if !found || copy.OperationID != operation.ID || copy.State != "staging" {
		return imageCopyRecord{}, fmt.Errorf("%w: staged ImageCopy is unavailable", ErrConflict)
	}
	return copy, nil
}

func validPVEStorageID(value string) bool {
	if value == "" || len(value) > 64 {
		return false
	}
	for index, character := range value {
		if index == 0 && !isASCIIAlphaNumeric(character) ||
			index > 0 && !isASCIIAlphaNumeric(character) && character != '_' && character != '.' && character != '-' {
			return false
		}
	}
	return true
}

func validUpstreamImageKey(value string) bool {
	if len(value) == 0 || len(value) > 64 {
		return false
	}
	for index := range len(value) {
		character := value[index]
		if character >= 'a' && character <= 'z' || character >= '0' && character <= '9' ||
			index > 0 && character == '-' {
			continue
		}
		return false
	}
	return true
}

func isASCIIAlphaNumeric(character rune) bool {
	return character >= 'a' && character <= 'z' || character >= 'A' && character <= 'Z' ||
		character >= '0' && character <= '9'
}

func bytesJoin(values ...[]byte) []byte {
	size := 0
	if len(values) > 1 {
		size = len(values) - 1
	}
	for _, value := range values {
		size += len(value)
	}
	joined := make([]byte, 0, size)
	for index, value := range values {
		if index != 0 {
			joined = append(joined, 0)
		}
		joined = append(joined, value...)
	}
	return joined
}

func nativeCatalogObjectID(revisionID domain.ImageRevisionID, format string) string {
	return "image-" + strings.TrimPrefix(string(revisionID), "image-revision_") + "." + format
}

func (tx *PlatformTx) stageImageImport(ctx context.Context, operationID domain.OperationID,
	revisionID domain.ImageRevisionID, storage domain.StorageRef, providerKind domain.ProviderKind,
	format string) error {
	if err := tx.requireImageCopyOperationResources(ctx, operationID, revisionID, storage); err != nil {
		return err
	}
	if providerKind == domain.ProviderKindNativeQEMU {
		if storage.ProviderKind() != domain.ProviderKindNativeQEMU {
			return fmt.Errorf("%w: Native image storage is invalid", ErrInvalid)
		}
		return tx.stageNativeImageImport(ctx, operationID, revisionID, storage.LocationID,
			nativeCatalogObjectID(revisionID, format))
	}
	if providerKind != domain.ProviderKindPVE || storage.ProviderKind() != domain.ProviderKindPVE {
		return fmt.Errorf("%w: image import Provider kind is unsupported", ErrInvalid)
	}
	backendKind := "pve_template"
	pveGuestType := any("qemu")
	if format == "iso" {
		backendKind = "pve_media"
		pveGuestType = nil
	}
	var id, state string
	err := tx.rw.QueryRowContext(ctx, `SELECT id, state FROM image_copies
		WHERE revision_id = ? AND storage_pool_id = ?`, revisionID, storage.PoolID).Scan(&id, &state)
	if err == nil {
		if state != "failed" && state != "missing" {
			return fmt.Errorf("%w: ImageRevision already has a non-retryable copy in this pool", ErrConflict)
		}
		result, updateErr := tx.rw.ExecContext(ctx, `UPDATE image_copies SET state = 'staging',
			operation_id = ?, backend_kind = ?, pve_guest_type = ?,
			pve_template_vmid = NULL, pve_system_disk = NULL, pve_media_volume_id = NULL, native_object_path = NULL,
			verified_at = NULL, updated_at = ? WHERE id = ? AND state IN ('failed', 'missing')`,
			operationID, backendKind, pveGuestType, databaseTime(tx.now), id)
		if updateErr != nil {
			return dbError(updateErr)
		}
		return requireChanged(result)
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	copyID, err := newID("image-copy")
	if err != nil {
		return err
	}
	now := databaseTime(tx.now)
	_, err = tx.rw.ExecContext(ctx, `INSERT INTO image_copies (
		id, revision_id, storage_pool_id, backend_kind, pve_guest_type, state,
		operation_id, created_at, updated_at
	) VALUES (?, ?, ?, ?, ?, 'staging', ?, ?, ?)`,
		copyID, revisionID, storage.PoolID, backendKind, pveGuestType, operationID, now, now)
	return dbError(err)
}

func (tx *PlatformTx) stageNativeImageImport(ctx context.Context, operationID domain.OperationID,
	revisionID domain.ImageRevisionID, locationID domain.StorageLocationID, objectPath string) error {
	var id, state string
	err := tx.rw.QueryRowContext(ctx, `SELECT id, state FROM image_copies
		WHERE revision_id = ? AND storage_location_id = ?`, revisionID, locationID).Scan(&id, &state)
	if err == nil {
		if state != "failed" && state != "missing" {
			return fmt.Errorf("%w: ImageRevision already has a non-retryable copy in this pool", ErrConflict)
		}
		result, err := tx.rw.ExecContext(ctx, `UPDATE image_copies SET state = 'staging',
			operation_id = ?, native_object_path = ?, verified_at = NULL, updated_at = ?
			WHERE id = ? AND state IN ('failed', 'missing')`, operationID, objectPath, databaseTime(tx.now), id)
		if err != nil {
			return dbError(err)
		}
		return requireChanged(result)
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	_, err = tx.StageImageCopy(ctx, operationID, revisionID,
		domain.StorageRef{LocationID: locationID},
		domain.ImageCopyRef{Native: &domain.NativeImageCopyRef{ObjectPath: objectPath}})
	return err
}

func (tx *PlatformTx) dataTransferByOperation(ctx context.Context, operationID domain.OperationID) (domain.DataTransfer, error) {
	var id domain.DataTransferID
	if err := tx.rw.QueryRowContext(ctx, `SELECT id FROM data_transfers WHERE operation_id = ?`, operationID).Scan(&id); err != nil {
		if errorsIsNoRows(err) {
			return domain.DataTransfer{}, ErrNotFound
		}
		return domain.DataTransfer{}, err
	}
	return tx.GetDataTransfer(ctx, id)
}

// GetCatalogImage reads one stable catalog name.
func (s *Platform) GetCatalogImage(ctx context.Context, id string) (domain.CatalogImage, error) {
	return getCatalogImage(ctx, s.db, id)
}

func (tx *PlatformTx) GetCatalogImage(ctx context.Context, id string) (domain.CatalogImage, error) {
	return getCatalogImage(ctx, tx.rw, id)
}

const selectCatalogImage = `SELECT id, name, kind, COALESCE(subscription_id, ''),
	COALESCE((SELECT name FROM image_subscriptions WHERE id = image.subscription_id), ''),
	enabled AND lifecycle = 'active' AND EXISTS (
		SELECT FROM catalog_images other
		WHERE other.name = image.name AND other.kind = image.kind AND other.id <> image.id
		  AND other.enabled AND other.lifecycle = 'active'
	), enabled, lifecycle, created_at, updated_at
	FROM catalog_images image`

func getCatalogImage(ctx context.Context, queryer sqlQueryer, id string) (domain.CatalogImage, error) {
	return scanCatalogImage(queryer.QueryRowContext(ctx, selectCatalogImage+" WHERE id = ?", id))
}

func scanCatalogImage(row scanner) (domain.CatalogImage, error) {
	var image domain.CatalogImage
	var created, updated time.Time
	if err := row.Scan(&image.ID, &image.Name, &image.Kind, &image.SubscriptionID, &image.SubscriptionName,
		&image.NameConflict, &image.Enabled,
		&image.Lifecycle, &created, &updated); err != nil {
		if errorsIsNoRows(err) {
			return domain.CatalogImage{}, ErrNotFound
		}
		return domain.CatalogImage{}, err
	}
	var err error
	image.CreatedAt, err = readTime(created)
	if err == nil {
		image.UpdatedAt, err = readTime(updated)
	}
	return image, err
}

const selectStoragePool = `SELECT id, provider_id, host_id, name, shared,
	backend_identity, capacity_bytes, capabilities, lifecycle, created_at, updated_at
	FROM storage_pools`

// GetStoragePool reads one PVE-observed storage target.
func (s *Platform) GetStoragePool(ctx context.Context, id domain.StoragePoolID) (domain.StoragePool, error) {
	return getStoragePool(ctx, s.db, id)
}

func (tx *PlatformTx) GetStoragePool(ctx context.Context, id domain.StoragePoolID) (domain.StoragePool, error) {
	return getStoragePool(ctx, tx.rw, id)
}

func getStoragePool(ctx context.Context, queryer sqlQueryer, id domain.StoragePoolID) (domain.StoragePool, error) {
	return scanStoragePool(queryer.QueryRowContext(ctx, selectStoragePool+` WHERE id = ?`, id))
}

func scanStoragePool(row scanner) (domain.StoragePool, error) {
	var pool domain.StoragePool
	var host sql.NullInt64
	var capacity databaseBytes
	var created, updated time.Time
	if err := row.Scan(&pool.ID, &pool.ProviderID, &host, &pool.Name,
		&pool.Shared, &pool.BackendIdentity, &capacity,
		scanTextArray(&pool.Capabilities), &pool.Lifecycle, &created, &updated); err != nil {
		if errorsIsNoRows(err) {
			return domain.StoragePool{}, ErrNotFound
		}
		return domain.StoragePool{}, err
	}
	if host.Valid {
		pool.HostID = new(domain.HostID(host.Int64))
	}
	var err error
	pool.CapacityBytes, err = readDBBytes(capacity)
	if err == nil {
		pool.CreatedAt, err = readTime(created)
	}
	if err == nil {
		pool.UpdatedAt, err = readTime(updated)
	}
	return pool, err
}

const selectStorageLocation = `SELECT id, provider_id, host_id, name, root_path,
	mount_identity, filesystem, device, active, capacity_bytes, used_bytes, available_bytes,
	qualification_json, lifecycle, created_at, observed_at, updated_at
	FROM storage_locations`

// GetStorageLocation reads one verified Native storage root.
func (s *Platform) GetStorageLocation(ctx context.Context,
	id domain.StorageLocationID) (domain.StorageLocation, error) {
	return getStorageLocation(ctx, s.db, id)
}

func (tx *PlatformTx) GetStorageLocation(ctx context.Context,
	id domain.StorageLocationID) (domain.StorageLocation, error) {
	return getStorageLocation(ctx, tx.rw, id)
}

func getStorageLocation(ctx context.Context, queryer sqlQueryer,
	id domain.StorageLocationID) (domain.StorageLocation, error) {
	return scanStorageLocation(queryer.QueryRowContext(ctx, selectStorageLocation+` WHERE id = ?`, id))
}

func scanStorageLocation(row scanner) (domain.StorageLocation, error) {
	var location domain.StorageLocation
	var capacity, used, available databaseBytes
	var qualification string
	var created, observed, updated time.Time
	if err := row.Scan(
		&location.ID, &location.ProviderID, &location.HostID, &location.Name, &location.RootPath,
		&location.MountIdentity, &location.Filesystem, &location.Device, &location.Active,
		&capacity, &used, &available, &qualification, &location.Lifecycle,
		&created, &observed, &updated); err != nil {
		if errorsIsNoRows(err) {
			return domain.StorageLocation{}, ErrNotFound
		}
		return domain.StorageLocation{}, err
	}
	var err error
	location.CapacityBytes, err = readDBBytes(capacity)
	if err == nil {
		location.UsedBytes, err = readDBBytes(used)
	}
	if err == nil {
		location.AvailableBytes, err = readDBBytes(available)
	}
	if err == nil {
		err = json.Unmarshal([]byte(qualification), &location.Qualification)
	}
	if err == nil {
		err = location.Qualification.Validate()
	}
	if err == nil {
		location.CreatedAt, err = readTime(created)
	}
	if err == nil {
		location.ObservedAt, err = readTime(observed)
	}
	if err == nil {
		location.UpdatedAt, err = readTime(updated)
	}
	return location, err
}

func scanImageRevision(row scanner, trailing ...any) (domain.ImageRevision, error) {
	var revision domain.ImageRevision
	var size databaseBytes
	var contract string
	var created time.Time
	var retired sql.NullTime
	fields := []any{&revision.ID, &revision.ImageID, &revision.Number, &revision.Digest,
		&size, &revision.Format, &contract, &created, &revision.CreatedBy, &retired}
	if err := row.Scan(append(fields, trailing...)...); err != nil {
		return domain.ImageRevision{}, err
	}
	var err error
	revision.SizeBytes, err = readDBBytes(size)
	if err == nil {
		err = json.Unmarshal([]byte(contract), &revision.Contract)
	}
	if err == nil {
		err = revision.Contract.Validate(revision.Format)
	}
	if err == nil {
		revision.CreatedAt, err = readTime(created)
	}
	if err == nil {
		revision.RetiredAt, err = timePtr(retired)
	}
	return revision, err
}

// ListCatalogImages returns stable names in ID order, optionally constrained
// by product kind and lifecycle.
func (s *Platform) ListCatalogImages(ctx context.Context, after string, limit int,
	kind domain.CatalogImageKind, lifecycle domain.ImageLifecycle, search ListSearch) ([]domain.CatalogImage, error) {
	return s.ListCatalogImagesForPurpose(ctx, after, limit, kind, lifecycle, "", search)
}

// ListCatalogImagesForPurpose filters on the current installable revision before pagination.
func (s *Platform) ListCatalogImagesForPurpose(ctx context.Context, after string, limit int,
	kind domain.CatalogImageKind, lifecycle domain.ImageLifecycle, purpose domain.ImagePurpose, search ListSearch) ([]domain.CatalogImage, error) {
	if limit < 1 || limit > 200 {
		return nil, fmt.Errorf("%w: Catalog Image page limit is invalid", ErrInvalid)
	}
	if kind != "" && kind.Validate() != nil {
		return nil, fmt.Errorf("%w: Catalog Image kind is invalid", ErrInvalid)
	}
	if lifecycle != "" && lifecycle != domain.ImageLifecycleActive && lifecycle != domain.ImageLifecycleRetired {
		return nil, fmt.Errorf("%w: Catalog Image lifecycle is invalid", ErrInvalid)
	}
	if purpose != "" && purpose != domain.ImagePurposeProvisioning && purpose != domain.ImagePurposeRescue && purpose != domain.ImagePurposeInstallMedia {
		return nil, fmt.Errorf("%w: Catalog Image purpose is invalid", ErrInvalid)
	}
	rows, err := s.db.QueryContext(ctx, selectCatalogImage+` WHERE id > ? AND (? = '' OR kind = ?)
		  AND (? = '' OR lifecycle = ?)
		  AND (? = '' OR ? = (SELECT revision.contract_json ->> 'purpose' FROM image_revisions revision
		    WHERE revision.image_id = image.id AND revision.retired_at IS NULL
		    ORDER BY (revision.id = image.current_revision_id) DESC NULLS LAST, revision.revision_number DESC LIMIT 1))
		  AND (strpos(lower(concat_ws(' ', id, name, lifecycle, CASE WHEN enabled THEN lifecycle ELSE 'disabled' END)), ?) > 0
		    OR (CASE WHEN enabled THEN lifecycle ELSE 'disabled' END) IN (SELECT jsonb_array_elements_text(?::jsonb)))
		ORDER BY id LIMIT ?`, after, kind, kind, lifecycle, lifecycle, purpose, purpose, search.query(), search.valuesJSON(), limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := make([]domain.CatalogImage, 0, limit)
	for rows.Next() {
		item, err := scanCatalogImage(rows)
		if err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return items, rows.Err()
}

// GetImageRevision returns one immutable revision.
func (s *Platform) GetImageRevision(ctx context.Context, id domain.ImageRevisionID) (domain.ImageRevision, error) {
	return getImageRevision(ctx, s.db, id)
}

func (tx *PlatformTx) GetImageRevision(ctx context.Context, id domain.ImageRevisionID) (domain.ImageRevision, error) {
	return getImageRevision(ctx, tx.rw, id)
}

func getImageRevision(ctx context.Context, queryer sqlReadWriter,
	id domain.ImageRevisionID) (domain.ImageRevision, error) {
	revision, err := scanImageRevision(queryer.QueryRowContext(ctx, `SELECT id, image_id,
		revision_number, digest, size_bytes, format, contract_json, created_at,
		created_by, retired_at FROM image_revisions WHERE id = ?`, id))
	if errorsIsNoRows(err) {
		return domain.ImageRevision{}, ErrNotFound
	}
	return revision, err
}

// ListImageRevisions returns newest revisions first for one stable image.
func (s *Platform) ListImageRevisions(ctx context.Context, imageID string,
	after uint64, limit int) ([]domain.ImageRevision, error) {
	if imageID == "" || limit < 1 || limit > 200 {
		return nil, fmt.Errorf("%w: ImageRevision list contract is invalid", ErrInvalid)
	}
	rows, err := s.db.QueryContext(ctx, `SELECT id, image_id, revision_number, digest,
		size_bytes, format, contract_json, created_at, created_by, retired_at
		FROM image_revisions WHERE image_id = ? AND (? = 0 OR revision_number < ?)
		AND EXISTS (SELECT 1 FROM catalog_images image WHERE image.id = image_id
		  AND (image.subscription_id IS NULL OR image.current_revision_id = image_revisions.id))
		ORDER BY revision_number DESC LIMIT ?`, imageID, after, after, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := make([]domain.ImageRevision, 0, limit)
	for rows.Next() {
		item, err := scanImageRevision(rows)
		if err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return items, rows.Err()
}

// ListStoragePools returns PVE-observed targets with Provider and Host filters
// applied before pagination. A Host sees its local and shared Provider pools.
func (s *Platform) ListStoragePools(ctx context.Context, hostID domain.HostID,
	providerID domain.ProviderID, after domain.StoragePoolID, limit int) ([]domain.StoragePool, error) {
	if limit < 1 || limit > 200 {
		return nil, fmt.Errorf("%w: StoragePool page limit is invalid", ErrInvalid)
	}
	var rows *sql.Rows
	var err error
	if hostID == 0 {
		rows, err = s.db.QueryContext(ctx, selectStoragePool+`
			WHERE (? = '' OR provider_id = ?) AND id > ? ORDER BY id LIMIT ?`,
			providerID, providerID, after, limit)
	} else {
		host, hostErr := s.GetHost(ctx, hostID)
		if hostErr != nil {
			return nil, hostErr
		}
		if providerID != "" && providerID != host.ProviderID {
			return []domain.StoragePool{}, nil
		}
		rows, err = s.db.QueryContext(ctx, selectStoragePool+`
			WHERE provider_id = ? AND (shared OR host_id = ?) AND id > ?
			ORDER BY id LIMIT ?`, host.ProviderID, hostID, after, limit)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := make([]domain.StoragePool, 0, limit)
	for rows.Next() {
		pool, err := scanStoragePool(rows)
		if err != nil {
			return nil, err
		}
		items = append(items, pool)
	}
	return items, rows.Err()
}

// ListStorageLocations returns Native storage roots with Provider and Host
// filters applied before pagination.
func (s *Platform) ListStorageLocations(ctx context.Context, hostID domain.HostID,
	providerID domain.ProviderID, after domain.StorageLocationID, limit int) ([]domain.StorageLocation, error) {
	if limit < 1 || limit > 200 {
		return nil, fmt.Errorf("%w: StorageLocation page limit is invalid", ErrInvalid)
	}
	var rows *sql.Rows
	var err error
	if hostID == 0 {
		rows, err = s.db.QueryContext(ctx, selectStorageLocation+`
			WHERE (? = '' OR provider_id = ?) AND id > ? ORDER BY id LIMIT ?`,
			providerID, providerID, after, limit)
	} else {
		host, hostErr := s.GetHost(ctx, hostID)
		if hostErr != nil {
			return nil, hostErr
		}
		if providerID != "" && providerID != host.ProviderID {
			return []domain.StorageLocation{}, nil
		}
		rows, err = s.db.QueryContext(ctx, selectStorageLocation+`
			WHERE host_id = ? AND id > ? ORDER BY id LIMIT ?`, hostID, after, limit)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := make([]domain.StorageLocation, 0, limit)
	for rows.Next() {
		item, err := scanStorageLocation(rows)
		if err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return items, rows.Err()
}
