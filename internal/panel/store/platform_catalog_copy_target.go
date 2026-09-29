package store

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"

	"github.com/Ithildur/virtoka/internal/domain"
)

// ImageCopyCreate fixes one administrator-selected storage target. The Panel
// resolves the execution Host from current capabilities.
type ImageCopyCreate struct {
	RevisionID  domain.ImageRevisionID
	Storage     domain.StorageRef
	Actor       domain.PrincipalRef
	RequestID   string
	Idempotency domain.OperationIdempotency
}

// ImageCopyCreateResult identifies the independent import Operation.
type ImageCopyCreateResult struct {
	Operation domain.Operation `json:"operation"`
	Reused    bool             `json:"reused"`
}

type imageCopyPlan struct {
	providerID    domain.ProviderID
	providerKind  domain.ProviderKind
	hostID        domain.HostID
	syncAvailable bool
	copyID        string
	state         string
	operationID   domain.OperationID
}

// ListImageCopyTargets returns every non-retired storage domain applicable to one revision.
func (s *Platform) ListImageCopyTargets(ctx context.Context,
	revisionID domain.ImageRevisionID) ([]domain.ImageCopyTarget, error) {
	return listImageCopyTargets(ctx, s.db, revisionID)
}

func listImageCopyTargets(ctx context.Context, queryer sqlReadWriter,
	revisionID domain.ImageRevisionID) ([]domain.ImageCopyTarget, error) {
	if revisionID == "" {
		return nil, fmt.Errorf("%w: ImageRevision identity is required", ErrInvalid)
	}
	revision, err := getImageRevision(ctx, queryer, revisionID)
	if err != nil {
		return nil, err
	}
	image, err := getCatalogImage(ctx, queryer, revision.ImageID)
	if err != nil {
		return nil, err
	}
	requiredContent, requiredArchitecture := imageCopyRequirements(revision)
	targets, err := listPVEImageCopyTargets(ctx, queryer, revisionID, requiredContent, requiredArchitecture)
	if err != nil {
		return nil, err
	}
	native, err := listNativeImageCopyTargets(ctx, queryer, revisionID, requiredArchitecture)
	if err != nil {
		return nil, err
	}
	targets = append(targets, native...)
	if !image.Enabled || image.Lifecycle != domain.ImageLifecycleActive {
		for index := range targets {
			targets[index].SyncAvailable = false
		}
	}
	slices.SortFunc(targets, func(left, right domain.ImageCopyTarget) int {
		return cmp.Or(
			cmp.Compare(left.ProviderKind, right.ProviderKind),
			cmp.Compare(left.HostName, right.HostName),
			cmp.Compare(left.StorageName, right.StorageName),
			cmp.Compare(left.Storage.ID(), right.Storage.ID()),
		)
	})
	return targets, nil
}

func listPVEImageCopyTargets(ctx context.Context, queryer sqlReadWriter, revisionID domain.ImageRevisionID,
	requiredContent, requiredArchitecture string) ([]domain.ImageCopyTarget, error) {
	rows, err := queryer.QueryContext(ctx, `SELECT pool.id, pool.name, provider.id,
		owner.id, owner.name, pool.shared,
		download.id IS NOT NULL, copy.id, COALESCE(copy.state, 'missing'),
		operation.id, operation.state, copy.verified_at, COALESCE(copy.update_available, FALSE)
		FROM storage_pools pool
		JOIN providers provider ON provider.id = pool.provider_id
		LEFT JOIN LATERAL (
		  SELECT cached.*, (image.subscription_id IS NOT NULL AND cached.state = 'ready'
		    AND cached.revision_id <> image.current_revision_id) AS update_available FROM image_copies cached
		  JOIN image_revisions content ON content.id = cached.revision_id
		  JOIN image_revisions selected ON selected.id = ?
		  JOIN catalog_images image ON image.id = selected.image_id
		  WHERE cached.storage_pool_id = pool.id AND
		    (cached.revision_id = selected.id OR image.subscription_id IS NOT NULL AND content.image_id = image.id)
		  ORDER BY (cached.state = 'ready') DESC, (cached.revision_id = image.current_revision_id) DESC NULLS LAST,
		    cached.verified_at DESC NULLS LAST, cached.created_at DESC LIMIT 1
		) copy ON TRUE
		LEFT JOIN operations operation ON operation.id = COALESCE(copy.delete_operation_id, copy.operation_id)
		LEFT JOIN hosts owner ON owner.id = pool.host_id AND owner.provider_id = provider.id
		LEFT JOIN LATERAL (
			SELECT host.id, host.name FROM hosts host
			JOIN pve_storage_inventory inventory ON inventory.provider_id = provider.id
			  AND inventory.host_id = host.id AND inventory.storage_id = pool.backend_identity
			  AND inventory.active = TRUE AND inventory.enabled = TRUE
			  AND inventory.shared = pool.shared
			WHERE host.provider_id = provider.id AND host.lifecycle = 'enrolled'
			  AND host.enabled = TRUE AND host.maintenance = FALSE AND host.installation_id <> ''
			  AND provider.state = 'active' AND pool.lifecycle = 'active'
			  AND (pool.shared OR host.id = pool.host_id)
			  AND (? = '' OR host.architecture = ?)
			  AND 'image.import' = ANY(provider.capabilities)
			  AND 'image.import' = ANY(host.capabilities)
			  AND ? = ANY(inventory.content)
			ORDER BY host.id LIMIT 1
		) download ON TRUE
		WHERE provider.kind = 'pve' AND provider.state <> 'removed'
		  AND pool.lifecycle <> 'retired'
		  AND (copy.id IS NOT NULL OR ? = ANY(pool.capabilities))
		ORDER BY provider.id, pool.id`, revisionID, requiredArchitecture, requiredArchitecture,
		requiredContent, requiredContent)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanImageCopyTargets(rows, domain.ProviderKindPVE)
}

func listNativeImageCopyTargets(ctx context.Context, queryer sqlReadWriter, revisionID domain.ImageRevisionID,
	requiredArchitecture string) ([]domain.ImageCopyTarget, error) {
	rows, err := queryer.QueryContext(ctx, `SELECT location.id, location.name, provider.id,
		host.id, host.name, FALSE,
		(provider.state = 'active' AND location.lifecycle = 'active' AND location.active = TRUE
		  AND host.lifecycle = 'enrolled' AND host.enabled = TRUE AND host.maintenance = FALSE
		  AND host.installation_id <> '' AND (? = '' OR host.architecture = ?)
		  AND 'image.import' = ANY(host.capabilities)
		  AND 'image.import' = ANY(provider.capabilities)),
		copy.id, COALESCE(copy.state, 'missing'), operation.id, operation.state, copy.verified_at, COALESCE(copy.update_available, FALSE)
		FROM storage_locations location
		JOIN providers provider ON provider.id = location.provider_id
		JOIN hosts host ON host.id = location.host_id AND host.provider_id = provider.id
		LEFT JOIN LATERAL (
		  SELECT cached.*, (image.subscription_id IS NOT NULL AND cached.state = 'ready'
		    AND cached.revision_id <> image.current_revision_id) AS update_available FROM image_copies cached
		  JOIN image_revisions content ON content.id = cached.revision_id
		  JOIN image_revisions selected ON selected.id = ?
		  JOIN catalog_images image ON image.id = selected.image_id
		  WHERE cached.storage_location_id = location.id AND
		    (cached.revision_id = selected.id OR image.subscription_id IS NOT NULL AND content.image_id = image.id)
		  ORDER BY (cached.state = 'ready') DESC, (cached.revision_id = image.current_revision_id) DESC NULLS LAST,
		    cached.verified_at DESC NULLS LAST, cached.created_at DESC LIMIT 1
		) copy ON TRUE
		LEFT JOIN operations operation ON operation.id = COALESCE(copy.delete_operation_id, copy.operation_id)
		WHERE provider.kind = 'native_qemu' AND provider.state <> 'removed'
		  AND location.lifecycle <> 'retired'
		ORDER BY provider.id, host.id, location.id`, requiredArchitecture, requiredArchitecture, revisionID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanImageCopyTargets(rows, domain.ProviderKindNativeQEMU)
}

func scanImageCopyTargets(rows *sql.Rows, providerKind domain.ProviderKind) ([]domain.ImageCopyTarget, error) {
	targets := make([]domain.ImageCopyTarget, 0)
	for rows.Next() {
		var target domain.ImageCopyTarget
		var storageID string
		var hostID sql.NullInt64
		var hostName sql.NullString
		var copyID, operationID, operationState sql.NullString
		var verified sql.NullTime
		if err := rows.Scan(&storageID, &target.StorageName, &target.ProviderID,
			&hostID, &hostName, &target.Shared, &target.SyncAvailable,
			&copyID, &target.State, &operationID, &operationState, &verified, &target.UpdateAvailable); err != nil {
			return nil, err
		}
		target.ProviderKind = providerKind
		if providerKind == domain.ProviderKindPVE {
			target.Storage.PoolID = domain.StoragePoolID(storageID)
		} else {
			target.Storage.LocationID = domain.StorageLocationID(storageID)
		}
		if hostID.Valid {
			target.HostID = new(domain.HostID(hostID.Int64))
		}
		target.HostName = hostName.String
		target.CopyID = copyID.String
		target.OperationID = domain.OperationID(operationID.String)
		target.OperationState = operationState.String
		var err error
		target.VerifiedAt, err = timePtr(verified)
		if err != nil {
			return nil, err
		}
		targets = append(targets, target)
	}
	return targets, rows.Err()
}

// CreateImageCopyIntent reuses a ready or staging copy, otherwise creates one
// independently dispatchable ImageImport Operation.
func (s *Platform) CreateImageCopyIntent(ctx context.Context, input ImageCopyCreate) (ImageCopyCreateResult, error) {
	if input.RevisionID == "" || input.Storage.Validate() != nil || input.RequestID == "" {
		return ImageCopyCreateResult{}, fmt.Errorf("%w: ImageCopy request is invalid", ErrInvalid)
	}
	if err := validateOperationActor(input.Actor); err != nil {
		return ImageCopyCreateResult{}, err
	}
	request, err := json.Marshal(struct {
		RevisionID domain.ImageRevisionID `json:"revision_id"`
		Storage    domain.StorageRef      `json:"storage"`
	}{input.RevisionID, input.Storage})
	if err != nil {
		return ImageCopyCreateResult{}, err
	}
	_, digest, err := canonicalOperationInput(request)
	if err != nil {
		return ImageCopyCreateResult{}, err
	}
	var created ImageCopyCreateResult
	err = s.Write(ctx, func(tx *PlatformTx) error {
		if input.Idempotency.Method == "" || input.Idempotency.ResourceScope == "" || !input.Idempotency.ExpiresAt.After(tx.now) {
			return fmt.Errorf("%w: unexpired image copy idempotency is required", ErrInvalid)
		}
		if id, expected, found, err := tx.idempotentOperation(ctx, input.Actor.ID, input.Idempotency); err != nil {
			return err
		} else if found {
			if expected != digest {
				return fmt.Errorf("%w: idempotency key was already used with different input", ErrConflict)
			}
			created.Operation, err = tx.GetOperation(ctx, id)
			created.Reused = true
			return err
		}
		var err error
		input.RevisionID, err = resolveCachedImage(ctx, tx.rw, input.RevisionID, input.Storage)
		if err != nil {
			return err
		}
		created, err = tx.createImageCopyIntent(ctx, input, request)
		if err == nil && created.Reused {
			// The target lock may have waited for another controller to accept this key.
			if id, expected, found, lookupErr := tx.idempotentOperation(ctx, input.Actor.ID, input.Idempotency); lookupErr != nil {
				return lookupErr
			} else if found {
				if expected != digest {
					return fmt.Errorf("%w: idempotency key was already used with different input", ErrConflict)
				}
				created.Operation, err = tx.GetOperation(ctx, id)
				return err
			}
			_, err = tx.rw.ExecContext(ctx, `INSERT INTO idempotency_records
				(principal_id,method,resource_scope,key_hash,input_digest,operation_id,created_at,expires_at)
				VALUES (?,?,?,?,?,?,?,?)`, input.Actor.ID, input.Idempotency.Method, input.Idempotency.ResourceScope,
				input.Idempotency.KeyHash[:], digest, created.Operation.ID, databaseTime(tx.now), databaseTime(input.Idempotency.ExpiresAt))
		}
		return err
	})
	return created, err
}

func (tx *PlatformTx) createImageCopyIntent(ctx context.Context, input ImageCopyCreate, request json.RawMessage) (ImageCopyCreateResult, error) {
	if err := tx.lockImageCopyTarget(ctx, input.RevisionID, input.Storage); err != nil {
		return ImageCopyCreateResult{}, err
	}
	revision, err := tx.GetImageRevision(ctx, input.RevisionID)
	if err != nil {
		return ImageCopyCreateResult{}, err
	}
	plan, err := resolveImageCopyPlan(ctx, tx.rw, revision, input.Storage)
	if err != nil {
		return ImageCopyCreateResult{}, err
	}
	if plan.copyID != "" && (plan.state == "ready" || plan.state == "staging") {
		operation, err := tx.GetOperation(ctx, plan.operationID)
		if err != nil {
			return ImageCopyCreateResult{}, err
		}
		return ImageCopyCreateResult{Operation: operation, Reused: true}, nil
	}
	if plan.state == "deleting" {
		return ImageCopyCreateResult{}, fmt.Errorf("%w: ImageCopy is being deleted", ErrConflict)
	}
	if !plan.syncAvailable || plan.hostID == 0 {
		return ImageCopyCreateResult{}, fmt.Errorf("%w: no eligible Host can synchronize the image target", ErrConflict)
	}
	if revision.RetiredAt != nil {
		return ImageCopyCreateResult{}, fmt.Errorf("%w: ImageRevision is retired", ErrConflict)
	}
	image, err := tx.GetCatalogImage(ctx, revision.ImageID)
	if err != nil {
		return ImageCopyCreateResult{}, err
	}
	if image.Lifecycle != domain.ImageLifecycleActive {
		return ImageCopyCreateResult{}, fmt.Errorf("%w: Catalog Image is retired", ErrConflict)
	}
	source, err := tx.imageRevisionSource(ctx, revision.ID)
	if err != nil {
		return ImageCopyCreateResult{}, err
	}
	defer clear(source.URL)
	manifest := domain.ObjectManifest{
		ObjectID: string(revision.ID), Digest: cmp.Or(revision.Digest, source.ExpectedDigest),
		SizeBytes: revision.SizeBytes, ChunkSize: 4 << 20,
	}
	intent := domain.ImportImageIntent{
		ImageID: revision.ImageID, RevisionID: revision.ID, Storage: input.Storage,
		SourceManifest: manifest, MaximumBytes: domain.MaximumCatalogImageBytes,
		Format: revision.Format,
	}
	operationInput, err := json.Marshal(intent)
	if err != nil {
		return ImageCopyCreateResult{}, err
	}
	storageKind := domain.ResourceKindStoragePool
	if input.Storage.LocationID != "" {
		storageKind = domain.ResourceKindStorageLocation
	}
	operation, reused, err := tx.CreateOperation(ctx, domain.OperationCreate{
		Type: domain.OperationTypeImageImport, Actor: input.Actor,
		Input: operationInput, IdempotencyInput: request,
		BindingGeneration: revision.Number,
		Resources: []domain.ResourceRef{
			{Kind: domain.ResourceKindProvider, ID: string(plan.providerID)},
			{Kind: domain.ResourceKindHost, ID: strconv.FormatInt(int64(plan.hostID), 10)},
			{Kind: domain.ResourceKindCatalogImage, ID: revision.ImageID},
			{Kind: domain.ResourceKindImageRevision, ID: string(revision.ID)},
			{Kind: storageKind, ID: input.Storage.ID()},
		},
		Idempotency: input.Idempotency, RequestID: input.RequestID,
	})
	if err != nil {
		return ImageCopyCreateResult{}, err
	}
	if !reused {
		if err := tx.stageImageImport(ctx, operation.ID, revision.ID, input.Storage,
			plan.providerKind, revision.Format); err != nil {
			return ImageCopyCreateResult{}, err
		}
	}
	return ImageCopyCreateResult{Operation: operation, Reused: reused}, nil
}

func imageCopyRequirements(revision domain.ImageRevision) (string, string) {
	content := "images"
	if revision.Format == "iso" {
		content = "iso"
	}
	architecture := ""
	if revision.Contract.Guest != nil {
		architecture = map[string]string{"x86_64": "amd64", "aarch64": "arm64"}[revision.Contract.Guest.Architecture]
	}
	return content, architecture
}

func resolveImageCopyPlan(ctx context.Context, queryer sqlReadWriter, revision domain.ImageRevision,
	storage domain.StorageRef) (imageCopyPlan, error) {
	requiredContent, requiredArchitecture := imageCopyRequirements(revision)
	if storage.PoolID != "" {
		return resolvePVEImageCopyPlan(ctx, queryer, revision.ID, storage.PoolID,
			requiredContent, requiredArchitecture)
	}
	return resolveNativeImageCopyPlan(ctx, queryer, revision.ID, storage.LocationID,
		requiredArchitecture)
}

func resolvePVEImageCopyPlan(ctx context.Context, queryer sqlReadWriter, revisionID domain.ImageRevisionID,
	poolID domain.StoragePoolID, requiredContent, requiredArchitecture string) (imageCopyPlan, error) {
	var plan imageCopyPlan
	var downloadHost sql.NullInt64
	var copyID, operationID sql.NullString
	err := queryer.QueryRowContext(ctx, `SELECT provider.id, download.id,
		download.id IS NOT NULL, copy.id, COALESCE(copy.state, 'missing'), copy.operation_id
		FROM storage_pools pool
		JOIN providers provider ON provider.id = pool.provider_id
		LEFT JOIN image_copies copy ON copy.revision_id = ? AND copy.storage_pool_id = pool.id
		LEFT JOIN LATERAL (
			SELECT host.id FROM hosts host
			JOIN pve_storage_inventory inventory ON inventory.provider_id = provider.id
			  AND inventory.host_id = host.id AND inventory.storage_id = pool.backend_identity
			  AND inventory.active = TRUE AND inventory.enabled = TRUE
			  AND inventory.shared = pool.shared
			WHERE host.provider_id = provider.id AND host.lifecycle = 'enrolled'
			  AND host.enabled = TRUE AND host.maintenance = FALSE AND host.installation_id <> ''
			  AND provider.state = 'active' AND pool.lifecycle = 'active'
			  AND (pool.shared OR host.id = pool.host_id)
			  AND (? = '' OR host.architecture = ?)
			  AND 'image.import' = ANY(provider.capabilities)
			  AND 'image.import' = ANY(host.capabilities)
			  AND ? = ANY(inventory.content)
			ORDER BY host.id LIMIT 1
		) download ON TRUE
		WHERE pool.id = ? AND provider.kind = 'pve' AND provider.state <> 'removed'
		  AND pool.lifecycle <> 'retired'
		  AND (copy.id IS NOT NULL OR ? = ANY(pool.capabilities))`, revisionID, requiredArchitecture, requiredArchitecture,
		requiredContent, poolID, requiredContent).Scan(&plan.providerID, &downloadHost,
		&plan.syncAvailable, &copyID, &plan.state, &operationID)
	if errorsIsNoRows(err) {
		return imageCopyPlan{}, ErrNotFound
	}
	if err != nil {
		return imageCopyPlan{}, err
	}
	plan.providerKind = domain.ProviderKindPVE
	if downloadHost.Valid {
		plan.hostID = domain.HostID(downloadHost.Int64)
	}
	plan.copyID = copyID.String
	plan.operationID = domain.OperationID(operationID.String)
	return plan, nil
}

func resolveNativeImageCopyPlan(ctx context.Context, queryer sqlReadWriter,
	revisionID domain.ImageRevisionID, locationID domain.StorageLocationID,
	requiredArchitecture string) (imageCopyPlan, error) {
	var plan imageCopyPlan
	var copyID, operationID sql.NullString
	err := queryer.QueryRowContext(ctx, `SELECT provider.id, host.id,
		(provider.state = 'active' AND location.lifecycle = 'active' AND location.active = TRUE
		  AND host.lifecycle = 'enrolled' AND host.enabled = TRUE AND host.maintenance = FALSE
		  AND host.installation_id <> '' AND (? = '' OR host.architecture = ?)
		  AND 'image.import' = ANY(host.capabilities)
		  AND 'image.import' = ANY(provider.capabilities)),
		copy.id, COALESCE(copy.state, 'missing'), copy.operation_id
		FROM storage_locations location
		JOIN providers provider ON provider.id = location.provider_id
		JOIN hosts host ON host.id = location.host_id AND host.provider_id = provider.id
		LEFT JOIN image_copies copy ON copy.revision_id = ? AND copy.storage_location_id = location.id
		WHERE location.id = ? AND provider.kind = 'native_qemu' AND provider.state <> 'removed'
		  AND location.lifecycle <> 'retired'`, requiredArchitecture, requiredArchitecture,
		revisionID, locationID).Scan(&plan.providerID, &plan.hostID,
		&plan.syncAvailable, &copyID, &plan.state, &operationID)
	if errorsIsNoRows(err) {
		return imageCopyPlan{}, ErrNotFound
	}
	if err != nil {
		return imageCopyPlan{}, err
	}
	plan.providerKind = domain.ProviderKindNativeQEMU
	plan.copyID = copyID.String
	plan.operationID = domain.OperationID(operationID.String)
	return plan, nil
}

func (tx *PlatformTx) lockImageCopyTarget(ctx context.Context, revisionID domain.ImageRevisionID,
	storage domain.StorageRef) error {
	var locked string
	if err := tx.rw.QueryRowContext(ctx, `SELECT id FROM image_revisions WHERE id = ? FOR UPDATE`,
		revisionID).Scan(&locked); err != nil {
		if errorsIsNoRows(err) {
			return ErrNotFound
		}
		return err
	}
	query := `SELECT id FROM storage_pools WHERE id = ? FOR UPDATE`
	if storage.LocationID != "" {
		query = `SELECT id FROM storage_locations WHERE id = ? FOR UPDATE`
	}
	if err := tx.rw.QueryRowContext(ctx, query, storage.ID()).Scan(&locked); err != nil {
		if errorsIsNoRows(err) {
			return ErrNotFound
		}
		return err
	}
	return nil
}
