package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/Ithildur/virtoka/internal/backupcrypto"
	"github.com/Ithildur/virtoka/internal/credential"
	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/nodeproto"
)

var (
	sha256DigestPattern = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)
	pbsTokenIDPattern   = regexp.MustCompile(`^[A-Za-z0-9._-]+@[A-Za-z0-9._-]+![A-Za-z0-9._-]+$`)
)

const backupRepositoryCredentialDomain = "backup-repository-credential-v2"

const backupSelectColumns = `backup.id, backup.server_id, backup.binding_generation,
	revision.repository_id, backup.repository_revision_id, backup.object_id, backup.digest,
	backup.size_bytes, backup.consistency, backup.method, backup.base_backup_id,
	backup.chain_root_id, backup.chain_depth, backup.checkpoint, backup.native_config_revision_id,
	backup.native_config_digest, backup.native_provider_revision, backup.native_artifact_set_digest,
	backup.volume_manifest_json, backup.state, backup.health, backup.operation_id,
	backup.created_at, backup.verified_at, backup.health_checked_at, backup.deleted_at`

// BackupRepositoryCreate publishes one complete first revision. Provider
// paths, endpoint credentials, and PBS raw parameters are never inferred.
type BackupRepositoryCreate struct {
	Name           string
	Spec           domain.BackupRepositorySpec
	DataKey        []byte
	PBSTokenID     string
	PBSTokenSecret string
	ActorID        string
}

type BackupRepositoryRevisionCreate struct {
	RepositoryID   domain.BackupRepositoryID
	Spec           domain.BackupRepositorySpec
	DataKey        []byte
	PBSTokenID     string
	PBSTokenSecret string
	ActorID        string
}

type backupRepositorySecret struct {
	DataKey        []byte `json:"data_key,omitempty"`
	PBSTokenID     string `json:"pbs_token_id,omitempty"`
	PBSTokenSecret string `json:"pbs_token_secret,omitempty"`
}

// CreateBackupRepository creates a stable identity and its first immutable revision.
func (tx *PlatformTx) CreateBackupRepository(ctx context.Context,
	input BackupRepositoryCreate) (domain.BackupRepositoryView, error) {
	defer clear(input.DataKey)
	input.Name = strings.TrimSpace(input.Name)
	if err := validateDisplayName(input.Name, "backup repository name"); err != nil {
		return domain.BackupRepositoryView{}, err
	}
	if input.ActorID == "" {
		return domain.BackupRepositoryView{}, fmt.Errorf("%w: actor is required", ErrInvalid)
	}
	spec, rawSpec, err := tx.canonicalBackupRepositorySpec(ctx, input.Spec)
	if err != nil {
		return domain.BackupRepositoryView{}, err
	}
	kind, plaintext, err := canonicalBackupRepositorySecret(spec, input.DataKey,
		input.PBSTokenID, input.PBSTokenSecret)
	if err != nil {
		return domain.BackupRepositoryView{}, err
	}
	defer clear(plaintext)
	repositoryID, err := newID("repository")
	if err != nil {
		return domain.BackupRepositoryView{}, err
	}
	revisionID, err := newID("repository_revision")
	if err != nil {
		return domain.BackupRepositoryView{}, err
	}
	envelope, err := tx.sealBackupRepositorySecret(repositoryID, revisionID, spec.Driver, 1, plaintext)
	if err != nil {
		return domain.BackupRepositoryView{}, err
	}
	now := databaseTime(tx.now)
	if _, err := tx.rw.ExecContext(ctx, `INSERT INTO backup_repositories (
		id, name, lifecycle, created_at, updated_at
	) VALUES (?, ?, 'active', ?, ?)`, repositoryID, input.Name, now, now); err != nil {
		return domain.BackupRepositoryView{}, dbError(err)
	}
	if err := tx.insertBackupRepositoryRevision(ctx, repositoryID, revisionID, 1, spec,
		rawSpec, kind, envelope, input.ActorID); err != nil {
		return domain.BackupRepositoryView{}, err
	}
	return getBackupRepository(ctx, tx.rw, domain.BackupRepositoryID(repositoryID))
}

const backupRepositorySelect = `SELECT repository.id, repository.name, repository.lifecycle,
	repository.created_at, repository.updated_at, revision.id, revision.revision_number,
	revision.driver, revision.spec_json, revision.credential_kind,
	octet_length(revision.credential_ciphertext) > 0, revision.published_at, revision.published_by,
	endpoint.name, endpoint_revision.revision_number, endpoint.lifecycle` + backupRepositoryFrom

const backupRepositoryFrom = `
	FROM backup_repositories repository
	JOIN LATERAL (
		SELECT * FROM backup_repository_revisions
		WHERE repository_id = repository.id ORDER BY revision_number DESC LIMIT 1
	) revision ON TRUE
	LEFT JOIN object_endpoint_revisions endpoint_revision ON endpoint_revision.id = revision.object_endpoint_revision_id
	LEFT JOIN object_endpoints endpoint ON endpoint.id = endpoint_revision.endpoint_id`

const backupRepositoryAvailable = `repository.lifecycle = 'active'
	AND (selected_host.profile <> 'native_qemu' OR revision.encryption_required) AND (
		revision.driver = 'provider_storage' AND revision.host_id = selected_host.id AND (
			EXISTS (
				SELECT 1 FROM storage_pools pool
				JOIN pve_storage_inventory inventory ON inventory.provider_id = pool.provider_id
				  AND inventory.storage_id = pool.backend_identity AND inventory.host_id = selected_host.id
				WHERE pool.id = revision.storage_pool_id AND pool.lifecycle = 'active'
				  AND pool.provider_id = selected_host.provider_id AND (pool.shared OR pool.host_id = selected_host.id)
				  AND inventory.shared = pool.shared AND inventory.total_bytes > 0
				  AND inventory.active AND inventory.enabled AND 'backup' = ANY(inventory.content)
			)
			OR EXISTS (
				SELECT 1 FROM storage_locations location
				WHERE location.id = revision.storage_location_id AND location.host_id = selected_host.id
				  AND location.provider_id = selected_host.provider_id
				  AND location.lifecycle = 'active' AND location.active
			)
		)
		OR revision.driver = 'pbs' AND selected_host.pbs_supported
		OR revision.driver = 'object' AND endpoint.lifecycle = 'active' AND (
			endpoint_revision.driver = 'local_mount'
				AND (endpoint_revision.spec_json #>> '{local_mount,host_id}')::bigint = selected_host.id
				AND EXISTS (
					SELECT 1 FROM storage_locations location
					WHERE location.id = endpoint_revision.spec_json #>> '{local_mount,storage_location_id}'
					  AND location.host_id = selected_host.id AND location.lifecycle = 'active' AND location.active
				)
			OR endpoint_revision.driver <> 'local_mount' AND endpoint_revision.driver = ANY(selected_host.object_drivers)
		)
	)`

// ListBackupRepositories returns public repository facts in stable ID order.
func (s *Platform) ListBackupRepositories(ctx context.Context, hostID domain.HostID,
	after domain.BackupRepositoryID, limit int) ([]domain.BackupRepositoryView, error) {
	if limit < 1 || limit > 200 {
		return nil, fmt.Errorf("%w: repository page size must be between 1 and 200", ErrInvalid)
	}
	rows, err := s.db.QueryContext(ctx, backupRepositorySelect+`
		LEFT JOIN hosts selected_host ON selected_host.id = ?
		WHERE repository.id > ? AND (? = 0 OR `+backupRepositoryAvailable+`)
		ORDER BY repository.id LIMIT ?`, hostID, after, hostID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := make([]domain.BackupRepositoryView, 0, limit)
	for rows.Next() {
		item, err := scanBackupRepositoryView(rows)
		if err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return items, rows.Err()
}

// GetBackupRepository returns one public repository projection.
func (s *Platform) GetBackupRepository(ctx context.Context,
	id domain.BackupRepositoryID) (domain.BackupRepositoryView, error) {
	if id == "" {
		return domain.BackupRepositoryView{}, fmt.Errorf("%w: Backup Repository ID is required", ErrInvalid)
	}
	return getBackupRepository(ctx, s.db, id)
}

func getBackupRepository(ctx context.Context, queryer sqlQueryer, id domain.BackupRepositoryID) (domain.BackupRepositoryView, error) {
	item, err := scanBackupRepositoryView(queryer.QueryRowContext(ctx, backupRepositorySelect+` WHERE repository.id = ?`, id))
	if errorsIsNoRows(err) {
		return domain.BackupRepositoryView{}, ErrNotFound
	}
	return item, err
}

func (s *Platform) ListBackupRepositoryRevisions(ctx context.Context,
	repositoryID domain.BackupRepositoryID, after uint64, limit int) ([]domain.BackupRepositoryRevision, error) {
	if repositoryID == "" || limit < 1 || limit > 200 {
		return nil, fmt.Errorf("%w: Backup Repository revision query is invalid", ErrInvalid)
	}
	rows, err := s.db.QueryContext(ctx, `SELECT id, repository_id, revision_number, driver,
		spec_json, credential_kind, octet_length(credential_ciphertext) > 0, published_at, published_by
		FROM backup_repository_revisions WHERE repository_id = ? AND revision_number > ?
		ORDER BY revision_number LIMIT ?`, repositoryID, after, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := make([]domain.BackupRepositoryRevision, 0, limit)
	for rows.Next() {
		item, err := scanBackupRepositoryRevision(rows)
		if err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return items, rows.Err()
}

func (tx *PlatformTx) getBackupRepositoryRevision(ctx context.Context,
	id domain.BackupRepositoryRevisionID) (domain.BackupRepositoryRevision, error) {
	return getBackupRepositoryRevision(ctx, tx.rw, id)
}

func getBackupRepositoryRevision(ctx context.Context, queryer sqlQueryer,
	id domain.BackupRepositoryRevisionID) (domain.BackupRepositoryRevision, error) {
	item, err := scanBackupRepositoryRevision(queryer.QueryRowContext(ctx, `SELECT id, repository_id,
		revision_number, driver, spec_json, credential_kind, octet_length(credential_ciphertext) > 0,
		published_at, published_by FROM backup_repository_revisions WHERE id = ?`, id))
	if errorsIsNoRows(err) {
		return domain.BackupRepositoryRevision{}, ErrNotFound
	}
	return item, err
}

// PublishBackupRepositoryRevision publishes a complete replacement. Backups
// and transfers remain pinned to the revision they were created with.
func (tx *PlatformTx) PublishBackupRepositoryRevision(ctx context.Context,
	input BackupRepositoryRevisionCreate) (domain.BackupRepositoryRevision, error) {
	defer clear(input.DataKey)
	if input.RepositoryID == "" || input.ActorID == "" {
		return domain.BackupRepositoryRevision{}, fmt.Errorf("%w: repository and actor are required", ErrInvalid)
	}
	spec, rawSpec, err := tx.canonicalBackupRepositorySpec(ctx, input.Spec)
	if err != nil {
		return domain.BackupRepositoryRevision{}, err
	}
	kind, plaintext, err := canonicalBackupRepositorySecret(spec, input.DataKey,
		input.PBSTokenID, input.PBSTokenSecret)
	if err != nil {
		return domain.BackupRepositoryRevision{}, err
	}
	defer clear(plaintext)
	var number uint64
	if err := tx.rw.QueryRowContext(ctx, `SELECT COALESCE(MAX(revision.revision_number), 0) + 1
		FROM backup_repositories repository
		LEFT JOIN backup_repository_revisions revision ON revision.repository_id = repository.id
		WHERE repository.id = ? AND repository.lifecycle = 'active'`, input.RepositoryID).Scan(&number); err != nil {
		return domain.BackupRepositoryRevision{}, err
	}
	if number <= 1 {
		return domain.BackupRepositoryRevision{}, fmt.Errorf("%w: BackupRepository is unavailable", ErrNotFound)
	}
	revisionID, err := newID("repository_revision")
	if err != nil {
		return domain.BackupRepositoryRevision{}, err
	}
	envelope, err := tx.sealBackupRepositorySecret(string(input.RepositoryID), revisionID,
		spec.Driver, number, plaintext)
	if err != nil {
		return domain.BackupRepositoryRevision{}, err
	}
	if err := tx.insertBackupRepositoryRevision(ctx, string(input.RepositoryID), revisionID,
		number, spec, rawSpec, kind, envelope, input.ActorID); err != nil {
		return domain.BackupRepositoryRevision{}, err
	}
	return domain.BackupRepositoryRevision{ID: domain.BackupRepositoryRevisionID(revisionID),
		RepositoryID: input.RepositoryID, Number: number, Spec: spec, CredentialKind: kind,
		CredentialPresent: len(plaintext) != 0, PublishedAt: tx.now, PublishedBy: input.ActorID}, nil
}

func (tx *PlatformTx) insertBackupRepositoryRevision(ctx context.Context, repositoryID,
	revisionID string, number uint64, spec domain.BackupRepositorySpec, rawSpec []byte,
	kind domain.BackupRepositoryCredentialKind, envelope credential.Envelope, actorID string) error {
	var hostID any
	var poolID, locationID, endpointRevisionID any
	if spec.ProviderStorage != nil {
		hostID = spec.ProviderStorage.HostID
		poolID = nullStoragePoolID(spec.ProviderStorage.Storage.PoolID)
		locationID = nullStorageLocationID(spec.ProviderStorage.Storage.LocationID)
	}
	if spec.Object != nil {
		endpointRevisionID = spec.Object.EndpointRevisionID
	}
	ciphertext := envelope.Ciphertext
	if ciphertext == nil {
		ciphertext = []byte{}
	}
	_, err := tx.rw.ExecContext(ctx, `INSERT INTO backup_repository_revisions (
		id, repository_id, revision_number, driver, spec_json, host_id, storage_pool_id,
		storage_location_id, object_endpoint_revision_id, credential_kind,
		credential_ciphertext, cipher_version, key_version, encryption_required,
		published_at, published_by
	) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, revisionID, repositoryID,
		number, spec.Driver, string(rawSpec), hostID, poolID, locationID, endpointRevisionID,
		kind, ciphertext, envelope.CipherVersion, envelope.KeyVersion,
		spec.EncryptionRequired, databaseTime(tx.now), actorID)
	return dbError(err)
}

func (tx *PlatformTx) sealBackupRepositorySecret(repositoryID, revisionID string,
	driver domain.BackupRepositoryDriver, number uint64, plaintext []byte) (credential.Envelope, error) {
	if len(plaintext) == 0 {
		return credential.Envelope{}, nil
	}
	return tx.keyring.Seal(backupRepositoryCredentialDomain,
		backupRepositoryCredentialAAD(repositoryID, revisionID, driver, number), plaintext)
}

func backupRepositoryCredentialAAD(repositoryID, revisionID string,
	driver domain.BackupRepositoryDriver, number uint64) []string {
	return []string{repositoryID, revisionID, string(driver), strconv.FormatUint(number, 10)}
}

func scanBackupRepositoryView(row scanner) (domain.BackupRepositoryView, error) {
	var item domain.BackupRepositoryView
	var rawSpec string
	var createdAt, updatedAt, publishedAt time.Time
	var name, lifecycle sql.NullString
	var revisionNumber sql.NullInt64
	if err := row.Scan(&item.ID, &item.Name, &item.Lifecycle, &createdAt, &updatedAt,
		&item.LatestRevision.ID, &item.LatestRevision.Number, &item.LatestRevision.Spec.Driver,
		&rawSpec, &item.LatestRevision.CredentialKind, &item.LatestRevision.CredentialPresent,
		&publishedAt, &item.LatestRevision.PublishedBy, &name, &revisionNumber, &lifecycle); err != nil {
		return domain.BackupRepositoryView{}, err
	}
	item.LatestRevision.RepositoryID = item.ID
	if err := decodeStoredBackupRepositorySpec(rawSpec, &item.LatestRevision.Spec); err != nil {
		return domain.BackupRepositoryView{}, err
	}
	if item.LatestRevision.Spec.Driver == domain.BackupRepositoryObject {
		if !name.Valid || !revisionNumber.Valid || !lifecycle.Valid {
			return domain.BackupRepositoryView{}, fmt.Errorf("stored Backup Repository object endpoint is missing")
		}
		item.ObjectEndpoint = &domain.BackupRepositoryObjectEndpoint{
			Name: name.String, RevisionNumber: uint64(revisionNumber.Int64), Lifecycle: domain.ResourceLifecycle(lifecycle.String),
		}
	}
	var err error
	item.CreatedAt, err = readTime(createdAt)
	if err != nil {
		return domain.BackupRepositoryView{}, err
	}
	item.UpdatedAt, err = readTime(updatedAt)
	if err != nil {
		return domain.BackupRepositoryView{}, err
	}
	item.LatestRevision.PublishedAt, err = readTime(publishedAt)
	return item, err
}

func scanBackupRepositoryRevision(row scanner) (domain.BackupRepositoryRevision, error) {
	var item domain.BackupRepositoryRevision
	var rawSpec string
	var publishedAt time.Time
	if err := row.Scan(&item.ID, &item.RepositoryID, &item.Number, &item.Spec.Driver,
		&rawSpec, &item.CredentialKind, &item.CredentialPresent, &publishedAt,
		&item.PublishedBy); err != nil {
		return domain.BackupRepositoryRevision{}, err
	}
	if err := decodeStoredBackupRepositorySpec(rawSpec, &item.Spec); err != nil {
		return domain.BackupRepositoryRevision{}, err
	}
	var err error
	item.PublishedAt, err = readTime(publishedAt)
	return item, err
}

func decodeStoredBackupRepositorySpec(raw string, target *domain.BackupRepositorySpec) error {
	if json.Unmarshal([]byte(raw), target) != nil {
		return fmt.Errorf("stored BackupRepository spec is invalid")
	}
	canonical, _, err := canonicalBackupRepositorySpecValue(*target)
	if err != nil || !reflect.DeepEqual(canonical, *target) {
		return fmt.Errorf("stored BackupRepository spec is not canonical")
	}
	return nil
}

func (tx *PlatformTx) canonicalBackupRepositorySpec(ctx context.Context,
	spec domain.BackupRepositorySpec) (domain.BackupRepositorySpec, []byte, error) {
	spec, raw, err := canonicalBackupRepositorySpecValue(spec)
	if err != nil {
		return domain.BackupRepositorySpec{}, nil, fmt.Errorf("%w: %v", ErrInvalid, err)
	}
	switch spec.Driver {
	case domain.BackupRepositoryProviderStorage:
		profile, err := tx.requireProviderBackupStorage(ctx, *spec.ProviderStorage)
		if err != nil {
			return domain.BackupRepositorySpec{}, nil, err
		}
		if profile == domain.NodeProfilePVE && spec.EncryptionRequired {
			return domain.BackupRepositorySpec{}, nil, fmt.Errorf("%w: PVE repository encryption is unsupported", ErrInvalid)
		}
		if profile == domain.NodeProfileNativeQEMU && !spec.EncryptionRequired {
			return domain.BackupRepositorySpec{}, nil, fmt.Errorf("%w: Native Backup Repository encryption is required", ErrInvalid)
		}
	case domain.BackupRepositoryObject:
		var count int
		if err := tx.rw.QueryRowContext(ctx, `SELECT COUNT(*) FROM object_endpoint_revisions revision
			JOIN object_endpoints endpoint ON endpoint.id = revision.endpoint_id
			WHERE revision.id = ? AND endpoint.lifecycle = 'active'`,
			spec.Object.EndpointRevisionID).Scan(&count); err != nil {
			return domain.BackupRepositorySpec{}, nil, err
		}
		if count != 1 {
			return domain.BackupRepositorySpec{}, nil, fmt.Errorf("%w: ObjectEndpointRevision is unavailable", ErrConflict)
		}
	}
	return spec, raw, nil
}

func canonicalBackupRepositorySpecValue(spec domain.BackupRepositorySpec) (domain.BackupRepositorySpec, []byte, error) {
	if spec.ProviderStorage != nil {
		value := *spec.ProviderStorage
		spec.ProviderStorage = &value
	}
	if spec.Object != nil {
		value := *spec.Object
		spec.Object = &value
	}
	if spec.PBS != nil {
		value := *spec.PBS
		spec.PBS = &value
	}
	variants := countTrue([]bool{spec.ProviderStorage != nil, spec.Object != nil, spec.PBS != nil})
	if variants != 1 {
		return domain.BackupRepositorySpec{}, nil, fmt.Errorf("exactly one repository driver is required")
	}
	switch spec.Driver {
	case domain.BackupRepositoryProviderStorage:
		if spec.ProviderStorage == nil || spec.ProviderStorage.HostID <= 0 ||
			spec.ProviderStorage.Storage.Validate() != nil {
			return domain.BackupRepositorySpec{}, nil, fmt.Errorf("Provider storage repository is invalid")
		}
	case domain.BackupRepositoryObject:
		if spec.Object == nil || spec.Object.EndpointRevisionID == "" {
			return domain.BackupRepositorySpec{}, nil, fmt.Errorf("object repository is invalid")
		}
	case domain.BackupRepositoryPBS:
		if spec.PBS == nil || canonicalHost(&spec.PBS.Host) != nil || spec.PBS.Port == 0 ||
			!validToken(spec.PBS.Datastore, 64) || !validSHA256Digest(spec.PBS.Fingerprint) {
			return domain.BackupRepositorySpec{}, nil, fmt.Errorf("PBS repository is invalid")
		}
		namespace, err := canonicalObjectPrefix(spec.PBS.Namespace)
		if err != nil || namespace != "" && len(strings.Split(namespace, "/")) > 8 {
			return domain.BackupRepositorySpec{}, nil, fmt.Errorf("PBS namespace is invalid")
		}
		spec.PBS.Namespace = namespace
	default:
		return domain.BackupRepositorySpec{}, nil, fmt.Errorf("repository driver is invalid")
	}
	raw, err := json.Marshal(spec)
	if err != nil || len(raw) > 64<<10 {
		return domain.BackupRepositorySpec{}, nil, fmt.Errorf("repository spec is too large")
	}
	return spec, raw, nil
}

func canonicalBackupRepositorySecret(spec domain.BackupRepositorySpec, dataKey []byte,
	pbsTokenID, pbsTokenSecret string) (domain.BackupRepositoryCredentialKind, []byte, error) {
	if spec.EncryptionRequired != (len(dataKey) != 0) || len(dataKey) != 0 && len(dataKey) != backupcrypto.KeySize {
		return "", nil, fmt.Errorf("%w: Backup Repository data key is invalid", ErrInvalid)
	}
	secret := backupRepositorySecret{DataKey: append([]byte(nil), dataKey...)}
	defer clear(secret.DataKey)
	var kind domain.BackupRepositoryCredentialKind
	if spec.Driver == domain.BackupRepositoryPBS {
		if !pbsTokenIDPattern.MatchString(pbsTokenID) || !validSecret(pbsTokenSecret, 4096) {
			return "", nil, fmt.Errorf("%w: PBS credential is invalid", ErrInvalid)
		}
		secret.PBSTokenID, secret.PBSTokenSecret = pbsTokenID, pbsTokenSecret
		if spec.EncryptionRequired {
			kind = domain.BackupRepositoryCredentialPBSAndKey
		} else {
			kind = domain.BackupRepositoryCredentialPBSToken
		}
	} else {
		if pbsTokenID != "" || pbsTokenSecret != "" {
			return "", nil, fmt.Errorf("%w: PBS credential does not match repository driver", ErrInvalid)
		}
		if spec.EncryptionRequired {
			kind = domain.BackupRepositoryCredentialDataKey
		} else {
			return domain.BackupRepositoryCredentialNone, nil, nil
		}
	}
	raw, err := json.Marshal(secret)
	if err != nil || len(raw) > 64<<10 {
		return "", nil, fmt.Errorf("%w: Backup Repository credential is invalid", ErrInvalid)
	}
	return kind, raw, nil
}

// backupRepositoryTarget resolves the selected storage into the narrow Node
// contract. The public repository model never duplicates a Provider backend
// name, root path, or mount identity.
func (tx *PlatformTx) backupRepositoryTarget(ctx context.Context,
	revision domain.BackupRepositoryRevision) (nodeproto.BackupRepositoryTarget, error) {
	target := nodeproto.BackupRepositoryTarget{RepositoryID: revision.RepositoryID,
		RepositoryRevisionID: revision.ID, Driver: revision.Spec.Driver,
		EncryptionRequired: revision.Spec.EncryptionRequired}
	switch revision.Spec.Driver {
	case domain.BackupRepositoryObject:
		if revision.Spec.Object == nil {
			return nodeproto.BackupRepositoryTarget{}, fmt.Errorf("%w: Object Backup Repository is invalid", ErrConflict)
		}
		endpoint, err := scanObjectEndpointRevision(tx.rw.QueryRowContext(ctx, `SELECT revision.id,
			revision.endpoint_id, revision.revision_number, revision.driver, revision.spec_json,
			revision.credential_kind, octet_length(revision.credential_ciphertext) > 0,
			revision.published_at, revision.published_by
			FROM object_endpoint_revisions revision
			JOIN object_endpoints endpoint ON endpoint.id = revision.endpoint_id
			WHERE revision.id = ? AND endpoint.lifecycle = 'active'`,
			revision.Spec.Object.EndpointRevisionID))
		if err != nil {
			if errorsIsNoRows(err) {
				return nodeproto.BackupRepositoryTarget{}, fmt.Errorf("%w: ObjectEndpointRevision is unavailable", ErrConflict)
			}
			return nodeproto.BackupRepositoryTarget{}, err
		}
		target.Object = &nodeproto.ObjectRepositoryTarget{EndpointRevisionID: endpoint.ID,
			Spec: endpoint.Spec, CredentialKind: endpoint.CredentialKind}
		if endpoint.Spec.Driver != domain.ObjectEndpointLocalMount {
			return target, nil
		}
		if endpoint.Spec.LocalMount == nil {
			return nodeproto.BackupRepositoryTarget{}, fmt.Errorf("%w: local mount endpoint is invalid", ErrConflict)
		}
		location := nodeproto.NativeStorageTarget{LocationID: endpoint.Spec.LocalMount.StorageLocationID}
		var hostID domain.HostID
		if err := tx.rw.QueryRowContext(ctx, `SELECT root_path, mount_identity, host_id
			FROM storage_locations WHERE id = ? AND lifecycle = 'active'`,
			location.LocationID).Scan(&location.RootPath, &location.MountIdentity, &hostID); err != nil {
			if errorsIsNoRows(err) {
				return nodeproto.BackupRepositoryTarget{}, fmt.Errorf("%w: local mount endpoint is unavailable", ErrConflict)
			}
			return nodeproto.BackupRepositoryTarget{}, err
		}
		if hostID != endpoint.Spec.LocalMount.HostID {
			return nodeproto.BackupRepositoryTarget{}, fmt.Errorf("%w: local mount endpoint is unavailable", ErrConflict)
		}
		target.Object.NativeLocation = &location
		return target, nil
	case domain.BackupRepositoryPBS:
		if revision.Spec.PBS == nil {
			return nodeproto.BackupRepositoryTarget{}, fmt.Errorf("%w: PBS Backup Repository is invalid", ErrConflict)
		}
		pbs := *revision.Spec.PBS
		target.PBS = &pbs
		return target, nil
	case domain.BackupRepositoryProviderStorage:
	default:
		return nodeproto.BackupRepositoryTarget{}, fmt.Errorf("%w: Backup Repository driver is invalid", ErrConflict)
	}
	if revision.Spec.ProviderStorage == nil {
		return nodeproto.BackupRepositoryTarget{}, fmt.Errorf("%w: Provider Backup Repository is invalid", ErrConflict)
	}
	repository := revision.Spec.ProviderStorage
	host, err := tx.GetHost(ctx, repository.HostID)
	if err != nil {
		return nodeproto.BackupRepositoryTarget{}, err
	}
	target.Storage = repository.Storage
	switch host.Profile {
	case domain.NodeProfilePVE:
		if repository.Storage.ProviderKind() != domain.ProviderKindPVE {
			return nodeproto.BackupRepositoryTarget{}, fmt.Errorf("%w: PVE Backup Repository storage is invalid", ErrConflict)
		}
		var providerID domain.ProviderID
		var poolHost *domain.HostID
		var shared bool
		if err := tx.rw.QueryRowContext(ctx, `SELECT backend_identity, provider_id, host_id, shared
			FROM storage_pools WHERE id = ? AND lifecycle = 'active'`, repository.Storage.PoolID).Scan(
			&target.PVEStorage, &providerID, &poolHost, &shared); err != nil {
			if errorsIsNoRows(err) {
				return nodeproto.BackupRepositoryTarget{}, fmt.Errorf("%w: PVE Backup storage is unavailable", ErrConflict)
			}
			return nodeproto.BackupRepositoryTarget{}, err
		}
		if providerID != host.ProviderID || shared && poolHost != nil ||
			!shared && (poolHost == nil || *poolHost != host.ID) {
			return nodeproto.BackupRepositoryTarget{}, fmt.Errorf("%w: PVE Backup storage is unavailable", ErrConflict)
		}
		return target, nil
	case domain.NodeProfileNativeQEMU:
		if repository.Storage.ProviderKind() != domain.ProviderKindNativeQEMU {
			return nodeproto.BackupRepositoryTarget{}, fmt.Errorf("%w: Native Backup Repository storage is invalid", ErrConflict)
		}
		location := nodeproto.NativeStorageTarget{LocationID: repository.Storage.LocationID}
		var providerID domain.ProviderID
		var hostID domain.HostID
		if err := tx.rw.QueryRowContext(ctx, `SELECT root_path, mount_identity, provider_id, host_id
			FROM storage_locations WHERE id = ? AND lifecycle = 'active'`,
			repository.Storage.LocationID).Scan(&location.RootPath, &location.MountIdentity,
			&providerID, &hostID); err != nil {
			if errorsIsNoRows(err) {
				return nodeproto.BackupRepositoryTarget{}, fmt.Errorf("%w: Native Backup storage is unavailable", ErrConflict)
			}
			return nodeproto.BackupRepositoryTarget{}, err
		}
		if providerID != host.ProviderID || hostID != host.ID {
			return nodeproto.BackupRepositoryTarget{}, fmt.Errorf("%w: Native Backup storage is unavailable", ErrConflict)
		}
		target.NativeLocation = &location
		return target, nil
	default:
		return nodeproto.BackupRepositoryTarget{}, fmt.Errorf("%w: Host cannot own a Backup Repository", ErrConflict)
	}
}

func (tx *PlatformTx) requireBackupRepositoryHost(ctx context.Context,
	revision domain.BackupRepositoryRevision, hostID domain.HostID) error {
	if hostID <= 0 {
		return fmt.Errorf("%w: Backup Host is invalid", ErrInvalid)
	}
	switch revision.Spec.Driver {
	case domain.BackupRepositoryProviderStorage:
		if revision.Spec.ProviderStorage == nil || revision.Spec.ProviderStorage.HostID != hostID {
			return fmt.Errorf("%w: Provider Backup Repository is unavailable on this Host", ErrConflict)
		}
	case domain.BackupRepositoryObject:
		if revision.Spec.Object == nil {
			return fmt.Errorf("%w: Object Backup Repository is invalid", ErrConflict)
		}
		var driver domain.ObjectEndpointDriver
		var specJSON string
		var lifecycle domain.ResourceLifecycle
		err := tx.rw.QueryRowContext(ctx, `SELECT revision.driver, revision.spec_json, endpoint.lifecycle
			FROM object_endpoint_revisions revision
			JOIN object_endpoints endpoint ON endpoint.id = revision.endpoint_id
			WHERE revision.id = ?`, revision.Spec.Object.EndpointRevisionID).Scan(
			&driver, &specJSON, &lifecycle)
		if err != nil {
			if errorsIsNoRows(err) {
				return fmt.Errorf("%w: ObjectEndpointRevision is unavailable", ErrConflict)
			}
			return err
		}
		if lifecycle != domain.ResourceLifecycleActive {
			return fmt.Errorf("%w: ObjectEndpointRevision is unavailable", ErrConflict)
		}
		var spec domain.ObjectEndpointSpec
		if decodeStoredObjectEndpointSpec(specJSON, &spec) != nil || spec.Driver != driver {
			return fmt.Errorf("%w: ObjectEndpointRevision is invalid", ErrConflict)
		}
		if driver == domain.ObjectEndpointLocalMount {
			if spec.LocalMount == nil || spec.LocalMount.HostID != hostID {
				return fmt.Errorf("%w: local mount Backup Repository is unavailable on this Host", ErrConflict)
			}
		} else {
			host, err := tx.GetHost(ctx, hostID)
			if err != nil {
				return err
			}
			if !host.RepositorySupport.SupportsObject(driver) {
				return fmt.Errorf("%w: Object Repository protocol is unavailable on this Host", ErrConflict)
			}
		}
	case domain.BackupRepositoryPBS:
		if revision.Spec.PBS == nil {
			return fmt.Errorf("%w: PBS Backup Repository is invalid", ErrConflict)
		}
		host, err := tx.GetHost(ctx, hostID)
		if err != nil {
			return err
		}
		if !host.RepositorySupport.PBS {
			return fmt.Errorf("%w: PBS client is unavailable on this Host", ErrConflict)
		}
	default:
		return fmt.Errorf("%w: Backup Repository driver is invalid", ErrConflict)
	}
	return nil
}

func (tx *PlatformTx) backupExecutionHost(ctx context.Context, backup domain.Backup,
	repository domain.BackupRepositoryRevision) (domain.Host, domain.Provider, error) {
	var hostID domain.HostID
	var providerID domain.ProviderID
	if err := tx.rw.QueryRowContext(ctx, `SELECT host_id, provider_id FROM server_bindings
		WHERE server_id = ? AND generation = ?`, backup.ServerID, backup.BindingGeneration).Scan(
		&hostID, &providerID); err != nil {
		if errorsIsNoRows(err) {
			return domain.Host{}, domain.Provider{}, fmt.Errorf("%w: Backup Host binding is unavailable", ErrConflict)
		}
		return domain.Host{}, domain.Provider{}, err
	}
	if err := tx.requireBackupRepositoryHost(ctx, repository, hostID); err != nil {
		return domain.Host{}, domain.Provider{}, err
	}
	host, err := tx.GetHost(ctx, hostID)
	if err != nil {
		return domain.Host{}, domain.Provider{}, err
	}
	providerValue, err := tx.GetProvider(ctx, providerID)
	if err != nil {
		return domain.Host{}, domain.Provider{}, err
	}
	if host.ProviderID != providerID || host.Profile.ProviderKind() != providerValue.Kind {
		return domain.Host{}, domain.Provider{}, fmt.Errorf("%w: Backup Host Provider changed", ErrConflict)
	}
	return host, providerValue, nil
}

func (tx *PlatformTx) reserveBackup(ctx context.Context, operationID domain.OperationID,
	serverID domain.ServerID, generation uint64, repositoryID domain.BackupRepositoryID,
	consistency domain.BackupConsistency, forcedFullHours uint32, backupID string) (domain.Backup, error) {
	if err := tx.requireOperationResourceLock(ctx, operationID, domain.ResourceKindServer, string(serverID)); err != nil {
		return domain.Backup{}, err
	}
	backup, err := tx.planBackup(ctx, operationID, serverID, generation, repositoryID, consistency, forcedFullHours, backupID)
	if err != nil {
		return domain.Backup{}, err
	}
	if err := tx.insertBackup(ctx, backup); err != nil {
		return domain.Backup{}, err
	}
	return backup, nil
}

func (tx *PlatformTx) insertBackup(ctx context.Context, backup domain.Backup) error {
	rawManifest, err := json.Marshal(backup.Volumes)
	if err != nil {
		return err
	}
	var nativeRevision, nativeDigest, nativeProviderRevision any
	if configuration := backup.NativeConfiguration; configuration != nil {
		nativeRevision, nativeDigest, nativeProviderRevision = configuration.RevisionID, configuration.Digest, configuration.ProviderRevision
	}
	_, err = tx.rw.ExecContext(ctx, `INSERT INTO backups (
  id, server_id, binding_generation, repository_revision_id, object_id, digest,
  size_bytes, consistency, method, base_backup_id, chain_root_id, chain_depth, checkpoint,
  native_config_revision_id, native_config_digest, native_provider_revision,
  volume_manifest_json, state, health, operation_id, created_at
 ) VALUES (?, ?, ?, ?, ?, '', ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 'creating', 'pending', ?, ?)`,
		backup.ID, backup.ServerID, backup.BindingGeneration, backup.RepositoryRevisionID, backup.ObjectID,
		dbBytes(0), backup.Consistency, backup.Method, nullableBackupID(backup.BaseBackupID), backup.ChainRootID,
		backup.ChainDepth, backup.Checkpoint, nativeRevision, nativeDigest, nativeProviderRevision,
		string(rawManifest), backup.OperationID, databaseTime(backup.CreatedAt))
	return dbError(err)
}

func (tx *PlatformTx) planBackup(ctx context.Context, operationID domain.OperationID,
	serverID domain.ServerID, generation uint64, repositoryID domain.BackupRepositoryID,
	consistency domain.BackupConsistency, forcedFullHours uint32, backupID string) (domain.Backup, error) {
	if generation == 0 || repositoryID == "" ||
		forcedFullHours > 24*365*10 ||
		(consistency != domain.BackupCrashConsistent && consistency != domain.BackupGuestFrozen) {
		return domain.Backup{}, fmt.Errorf("%w: Backup reservation is invalid", ErrInvalid)
	}
	var backendKind domain.ServerKind
	var hostID domain.HostID
	var incremental bool
	if err := tx.rw.QueryRowContext(ctx, `SELECT binding.backend_kind, binding.host_id, `+nativeIncrementalEligible+`
		FROM server_bindings binding WHERE binding.server_id = ? AND binding.generation = ?
		AND binding.unbound_at IS NULL`, serverID, generation).Scan(&backendKind, &hostID, &incremental); err != nil {
		if errorsIsNoRows(err) {
			return domain.Backup{}, fmt.Errorf("%w: Server binding is unavailable", ErrConflict)
		}
		return domain.Backup{}, err
	}
	revision, err := scanBackupRepositoryRevision(tx.rw.QueryRowContext(ctx, `SELECT revision.id,
		revision.repository_id, revision.revision_number, revision.driver, revision.spec_json,
		revision.credential_kind, octet_length(revision.credential_ciphertext) > 0,
		revision.published_at, revision.published_by`+backupRepositoryFrom+`
		JOIN hosts selected_host ON selected_host.id = ? AND selected_host.lifecycle = 'enrolled'
		WHERE repository.id = ? AND `+backupRepositoryAvailable, hostID, repositoryID))
	if err != nil {
		if errorsIsNoRows(err) {
			return domain.Backup{}, fmt.Errorf("%w: Backup Repository is unavailable", ErrConflict)
		}
		return domain.Backup{}, err
	}
	if backendKind != domain.ServerKindPVEQEMU && backendKind != domain.ServerKindPVELXC &&
		backendKind != domain.ServerKindNativeQEMU {
		return domain.Backup{}, fmt.Errorf("%w: Backup Repository is unavailable on the current Host", ErrConflict)
	}
	var nativeConfiguration *domain.BackupNativeConfiguration
	if backendKind == domain.ServerKindNativeQEMU {
		state, err := tx.nativeConfigState(ctx, serverID)
		if err != nil {
			return domain.Backup{}, err
		}
		if state.Committed.BindingGeneration != generation ||
			!validDigest(state.Committed.Digest) || !validDigest(state.CommittedProviderRev) {
			return domain.Backup{}, fmt.Errorf("%w: Native Backup configuration is unavailable", ErrConflict)
		}
		nativeConfiguration = &domain.BackupNativeConfiguration{RevisionID: state.Committed.ID,
			Digest: state.Committed.Digest, ProviderRevision: state.CommittedProviderRev}
	}
	volumes, err := tx.backupVolumePlan(ctx, serverID, backendKind)
	if err != nil {
		return domain.Backup{}, err
	}
	var base domain.Backup
	if incremental {
		bases, err := tx.latestBackupBases(ctx, []domain.ServerID{serverID}, []domain.BackupRepositoryRevisionID{revision.ID})
		if err != nil {
			return domain.Backup{}, err
		}
		base = bases[serverID]
	}
	lineage, err := tx.selectBackupLineage(ctx, domain.BackupID(backupID), base, incremental, volumes, forcedFullHours)
	if err != nil {
		return domain.Backup{}, err
	}
	return domain.Backup{ID: domain.BackupID(backupID), ServerID: serverID,
		BindingGeneration: generation, RepositoryID: repositoryID,
		RepositoryRevisionID: revision.ID, ObjectID: backupID,
		Consistency: consistency, Method: lineage.Method, BaseBackupID: lineage.BaseBackupID,
		ChainRootID: lineage.ChainRootID, ChainDepth: lineage.ChainDepth,
		Checkpoint: lineage.Checkpoint, Volumes: volumes,
		NativeConfiguration: nativeConfiguration,
		State:               domain.BackupStateCreating, Health: domain.BackupHealthPending,
		OperationID: operationID, CreatedAt: tx.now}, nil
}

type backupLineage struct {
	BaseCheckpoint string
	FullAfter      time.Time
	Method         domain.BackupMethod
	BaseBackupID   domain.BackupID
	ChainRootID    domain.BackupID
	ChainDepth     uint32
	Checkpoint     string
}

// Pair each Server with its selected repository revision, then use the newest
// verified checkpoint on the current Binding. Ancestors are checked separately.
func (tx *PlatformTx) latestBackupBases(ctx context.Context, servers []domain.ServerID,
	repositories []domain.BackupRepositoryRevisionID) (map[domain.ServerID]domain.Backup, error) {
	if len(servers) == 0 {
		return nil, nil
	}
	rows, err := tx.rw.QueryContext(ctx, `SELECT `+backupSelectColumns+`
		FROM unnest(?::text[], ?::text[]) AS input(server_id, repository_revision_id)
		JOIN server_bindings binding ON binding.server_id = input.server_id AND binding.unbound_at IS NULL
		JOIN LATERAL (
			SELECT * FROM backups b
			WHERE b.server_id = binding.server_id AND b.binding_generation = binding.generation
			  AND b.repository_revision_id = input.repository_revision_id AND b.state = 'ready'
			  AND b.health = 'healthy' AND b.verified_at IS NOT NULL AND b.checkpoint <> ''
			ORDER BY b.created_at DESC, b.id DESC LIMIT 1
		) backup ON TRUE
		JOIN backup_repository_revisions revision ON revision.id = backup.repository_revision_id`,
		textArray(servers), textArray(repositories))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	bases := make(map[domain.ServerID]domain.Backup)
	for rows.Next() {
		base, err := scanBackup(rows)
		if err != nil {
			return nil, err
		}
		bases[base.ServerID] = base
	}
	return bases, rows.Err()
}

func (tx *PlatformTx) selectBackupLineage(ctx context.Context, backupID domain.BackupID, base domain.Backup,
	incremental bool, volumes []domain.BackupVolume, forcedFullHours uint32) (backupLineage, error) {
	full := backupLineage{Method: domain.BackupMethodFull, ChainRootID: backupID}
	if !incremental {
		return full, nil
	}
	full.Checkpoint = nativeBackupCheckpoint(backupID)
	if base.ID == "" {
		return full, nil
	}
	if base.ChainDepth >= domain.MaximumBackupChainDepth ||
		!sameIncrementalVolumeSet(base.Volumes, volumes, base.Checkpoint) {
		return full, nil
	}
	chain, err := backupRestoreChain(ctx, tx.rw, base)
	if errors.Is(err, ErrConflict) {
		return full, nil
	}
	if err != nil {
		return backupLineage{}, err
	}
	root := chain[0]
	if forcedFullHours != 0 && (tx.now.Before(root.CreatedAt) ||
		tx.now.Sub(root.CreatedAt) >= time.Duration(forcedFullHours)*time.Hour) {
		return full, nil
	}
	lineage := backupLineage{Method: domain.BackupMethodIncremental, BaseCheckpoint: base.Checkpoint,
		BaseBackupID: base.ID, ChainRootID: base.ChainRootID,
		ChainDepth: base.ChainDepth + 1, Checkpoint: nativeBackupCheckpoint(backupID)}
	if forcedFullHours != 0 {
		lineage.FullAfter = root.CreatedAt.Add(time.Duration(forcedFullHours) * time.Hour)
	}
	return lineage, nil
}

// Both immediate and scheduled backups require a live observation and bitmap
// support on every data-bearing disk. Cloud-init is regenerated separately.
const nativeIncrementalEligible = `binding.backend_kind = 'native_qemu' AND EXISTS (
	SELECT 1 FROM observed_servers observed
	WHERE observed.server_id = binding.server_id AND observed.binding_generation = binding.generation
	  AND NOT observed.stale AND observed.power_state IN ('running', 'paused')
) AND (
	SELECT COALESCE(bool_and(location.id IS NOT NULL AND volume.format = 'qcow2' AND location.active AND location.lifecycle = 'active'
		AND location.qualification_json @> '{"persistent_bitmap": true}'::jsonb), FALSE)
	FROM volumes volume LEFT JOIN storage_locations location ON location.id = volume.storage_location_id
	WHERE volume.server_id = binding.server_id AND volume.lifecycle = 'active' AND volume.role IN ('system', 'data')
)`

func sameIncrementalVolumeSet(base, current []domain.BackupVolume, checkpoint string) bool {
	if checkpoint == "" || len(base) != len(current) {
		return false
	}
	byID := make(map[string]domain.BackupVolume, len(base))
	for _, volume := range base {
		if volume.Role != "cloud_init" && volume.Bitmap != checkpoint ||
			volume.Role == "cloud_init" && volume.Bitmap != "" {
			return false
		}
		byID[volume.VolumeID] = volume
	}
	for _, volume := range current {
		stored, exists := byID[volume.VolumeID]
		if !exists || stored.Storage != volume.Storage || stored.Role != volume.Role ||
			stored.Format != volume.Format || stored.DeviceIndex != volume.DeviceIndex ||
			stored.Size != volume.Size {
			return false
		}
		delete(byID, volume.VolumeID)
	}
	return len(byID) == 0
}

func nativeBackupCheckpoint(backupID domain.BackupID) string {
	return "checkpoint_" + string(backupID)
}

func nullableBackupID(id domain.BackupID) any {
	if id == "" {
		return nil
	}
	return id
}

// CreateBackupIntent commits the Operation and exact backup object reservation
// in one transaction. Repeated requests return the same object and Operation.
func (s *Platform) CreateBackupIntent(ctx context.Context, create domain.OperationCreate,
	intent domain.CreateBackupIntent) (domain.Operation, bool, error) {
	var operation domain.Operation
	var reused bool
	err := s.Write(ctx, func(tx *PlatformTx) error {
		var err error
		operation, reused, err = tx.createBackupIntent(ctx, create, intent)
		return err
	})
	return operation, reused, err
}

func (tx *PlatformTx) createBackupIntent(ctx context.Context, create domain.OperationCreate,
	intent domain.CreateBackupIntent) (domain.Operation, bool, error) {
	if intent.RepositoryID == "" || intent.ForcedFullHours > 24*365*10 ||
		intent.Execution.Validate() != nil ||
		intent.DesiredConsistency != domain.BackupCrashConsistent && intent.DesiredConsistency != domain.BackupGuestFrozen ||
		intent.DesiredConsistency == domain.BackupCrashConsistent && intent.ConsistencyFailure != domain.BackupConsistencyFail ||
		intent.DesiredConsistency == domain.BackupGuestFrozen &&
			intent.ConsistencyFailure != domain.BackupConsistencyFail &&
			intent.ConsistencyFailure != domain.BackupConsistencyAllowCrashConsistent {
		return domain.Operation{}, false, fmt.Errorf("%w: Backup consistency policy is invalid", ErrInvalid)
	}
	serverID, err := singleServerResource(create.Resources)
	if err != nil {
		return domain.Operation{}, false, err
	}
	backupID, err := newID("backup")
	if err != nil {
		return domain.Operation{}, false, err
	}
	create.Resources = append(create.Resources, domain.ResourceRef{Kind: domain.ResourceKindBackup, ID: backupID})
	operation, reused, err := tx.CreateOperation(ctx, create)
	if err != nil {
		return domain.Operation{}, false, err
	}
	if reused {
		var existing string
		if err := tx.rw.QueryRowContext(ctx, `SELECT id FROM backups WHERE operation_id = ?`, operation.ID).Scan(&existing); err != nil {
			return domain.Operation{}, false, fmt.Errorf("stored Backup Operation has no reserved object: %w", err)
		}
		return operation, true, nil
	}
	backup, err := tx.reserveBackup(ctx, operation.ID, serverID, operation.BindingGeneration,
		intent.RepositoryID, intent.DesiredConsistency, intent.ForcedFullHours, backupID)
	if err != nil {
		return domain.Operation{}, false, err
	}
	if err := tx.createBackupRepositorySecret(ctx, operation.ID, backup.RepositoryRevisionID); err != nil {
		return domain.Operation{}, false, err
	}
	return operation, false, nil
}

const backupRepositorySecretTTL = 24 * time.Hour

func (tx *PlatformTx) createBackupRepositorySecret(ctx context.Context, operationID domain.OperationID,
	revisionID domain.BackupRepositoryRevisionID) error {
	secrets, required, err := tx.backupRepositorySecrets(ctx, revisionID)
	if err != nil || !required {
		return err
	}
	defer secrets.Clear()
	payload, err := json.Marshal(secrets)
	if err != nil {
		return err
	}
	if len(payload) == 0 || len(payload) > 64<<10 {
		return fmt.Errorf("%w: Backup Repository operation secret is invalid", ErrConflict)
	}
	defer clear(payload)
	_, err = tx.CreateOperationSecret(ctx, operationID, domain.SecretDirectionInput,
		domain.OperationSecretBackupRepository, payload, tx.now.Add(backupRepositorySecretTTL))
	return err
}

func (tx *PlatformTx) backupRepositorySecrets(ctx context.Context,
	revisionID domain.BackupRepositoryRevisionID) (nodeproto.BackupRepositorySecrets, bool, error) {
	var id, repositoryID string
	var driver domain.BackupRepositoryDriver
	var number uint64
	var ciphertext []byte
	var cipherVersion, keyVersion uint32
	var required bool
	if err := tx.rw.QueryRowContext(ctx, `SELECT revision.id, revision.repository_id,
		revision.driver, revision.revision_number, revision.credential_ciphertext,
		revision.cipher_version, revision.key_version, revision.encryption_required
		FROM backup_repository_revisions revision
		JOIN backup_repositories repository ON repository.id = revision.repository_id
		WHERE revision.id = ? AND repository.lifecycle IN ('active', 'retired')`, revisionID).Scan(
		&id, &repositoryID, &driver, &number, &ciphertext, &cipherVersion, &keyVersion, &required,
	); err != nil {
		if errorsIsNoRows(err) {
			return nodeproto.BackupRepositorySecrets{}, false, ErrNotFound
		}
		return nodeproto.BackupRepositorySecrets{}, false, err
	}
	var stored backupRepositorySecret
	if len(ciphertext) == 0 {
		if required || cipherVersion != 0 || keyVersion != 0 {
			return nodeproto.BackupRepositorySecrets{}, false, fmt.Errorf("%w: Backup Repository credential is missing", ErrConflict)
		}
	} else {
		if cipherVersion == 0 || keyVersion == 0 {
			return nodeproto.BackupRepositorySecrets{}, false, fmt.Errorf("%w: encrypted Backup Repository has no key", ErrConflict)
		}
		plaintext, err := tx.keyring.Open(credential.Envelope{CipherVersion: cipherVersion,
			KeyVersion: keyVersion, Ciphertext: ciphertext}, backupRepositoryCredentialDomain,
			backupRepositoryCredentialAAD(repositoryID, id, driver, number))
		if err != nil {
			return nodeproto.BackupRepositorySecrets{}, false, fmt.Errorf("open Backup Repository credential: %w", err)
		}
		defer clear(plaintext)
		if json.Unmarshal(plaintext, &stored) != nil {
			return nodeproto.BackupRepositorySecrets{}, false, fmt.Errorf("%w: Backup Repository credential is invalid", ErrConflict)
		}
	}
	if required != (len(stored.DataKey) != 0) ||
		len(stored.DataKey) != 0 && len(stored.DataKey) != backupcrypto.KeySize {
		return nodeproto.BackupRepositorySecrets{}, false, fmt.Errorf("%w: Backup Repository key has invalid length", ErrConflict)
	}
	result := nodeproto.BackupRepositorySecrets{DataKey: append([]byte(nil), stored.DataKey...)}
	switch driver {
	case domain.BackupRepositoryProviderStorage:
		if stored.PBSTokenID != "" || stored.PBSTokenSecret != "" {
			result.Clear()
			return nodeproto.BackupRepositorySecrets{}, false, fmt.Errorf("%w: Provider Repository has a PBS credential", ErrConflict)
		}
	case domain.BackupRepositoryObject:
		if stored.PBSTokenID != "" || stored.PBSTokenSecret != "" {
			result.Clear()
			return nodeproto.BackupRepositorySecrets{}, false, fmt.Errorf("%w: Object Repository has a PBS credential", ErrConflict)
		}
		revision, err := tx.getBackupRepositoryRevision(ctx, revisionID)
		if err != nil {
			result.Clear()
			return nodeproto.BackupRepositorySecrets{}, false, err
		}
		if revision.Spec.Object == nil {
			result.Clear()
			return nodeproto.BackupRepositorySecrets{}, false, fmt.Errorf("%w: Object Repository revision is invalid", ErrConflict)
		}
		result.Object, err = tx.objectEndpointCredential(ctx, revision.Spec.Object.EndpointRevisionID)
		if err != nil {
			result.Clear()
			return nodeproto.BackupRepositorySecrets{}, false, err
		}
	case domain.BackupRepositoryPBS:
		if !pbsTokenIDPattern.MatchString(stored.PBSTokenID) || !validSecret(stored.PBSTokenSecret, 4096) {
			result.Clear()
			return nodeproto.BackupRepositorySecrets{}, false, fmt.Errorf("%w: PBS Repository credential is invalid", ErrConflict)
		}
		result.PBS = &nodeproto.PBSRepositoryCredential{TokenID: stored.PBSTokenID,
			TokenSecret: stored.PBSTokenSecret}
	default:
		result.Clear()
		return nodeproto.BackupRepositorySecrets{}, false, fmt.Errorf("%w: Backup Repository driver is invalid", ErrConflict)
	}
	return result, len(result.DataKey) != 0 || result.Object != nil || result.PBS != nil, nil
}

func (tx *PlatformTx) objectEndpointCredential(ctx context.Context,
	revisionID domain.ObjectEndpointRevisionID) (*nodeproto.ObjectRepositoryCredential, error) {
	var id, endpointID string
	var driver domain.ObjectEndpointDriver
	var number uint64
	var kind domain.ObjectEndpointCredentialKind
	var ciphertext []byte
	var cipherVersion, keyVersion uint32
	if err := tx.rw.QueryRowContext(ctx, `SELECT revision.id, revision.endpoint_id,
		revision.driver, revision.revision_number, revision.credential_kind,
		revision.credential_ciphertext, revision.cipher_version, revision.key_version
		FROM object_endpoint_revisions revision
		JOIN object_endpoints endpoint ON endpoint.id = revision.endpoint_id
		WHERE revision.id = ? AND endpoint.lifecycle = 'active'`, revisionID).Scan(
		&id, &endpointID, &driver, &number, &kind, &ciphertext, &cipherVersion, &keyVersion); err != nil {
		if errorsIsNoRows(err) {
			return nil, fmt.Errorf("%w: ObjectEndpoint credential is unavailable", ErrConflict)
		}
		return nil, err
	}
	if kind == domain.ObjectEndpointCredentialNone {
		if len(ciphertext) != 0 || cipherVersion != 0 || keyVersion != 0 {
			return nil, fmt.Errorf("%w: credential-free ObjectEndpoint has encrypted material", ErrConflict)
		}
		return nil, nil
	}
	if len(ciphertext) == 0 || cipherVersion == 0 || keyVersion == 0 {
		return nil, fmt.Errorf("%w: ObjectEndpoint credential is missing", ErrConflict)
	}
	plaintext, err := tx.keyring.Open(credential.Envelope{CipherVersion: cipherVersion,
		KeyVersion: keyVersion, Ciphertext: ciphertext}, objectEndpointCredentialDomain,
		objectEndpointCredentialAAD(endpointID, id, driver, number))
	if err != nil {
		return nil, fmt.Errorf("open ObjectEndpoint credential: %w", err)
	}
	defer clear(plaintext)
	var result nodeproto.ObjectRepositoryCredential
	if json.Unmarshal(plaintext, &result) != nil || result.Kind != kind {
		result.Clear()
		return nil, fmt.Errorf("%w: ObjectEndpoint credential is invalid", ErrConflict)
	}
	return &result, nil
}

func (tx *PlatformTx) backupVolumePlan(ctx context.Context, serverID domain.ServerID,
	backendKind domain.ServerKind) ([]domain.BackupVolume, error) {
	roles := "role IN ('system', 'data')"
	limit := 32
	if backendKind == domain.ServerKindNativeQEMU {
		roles = "role IN ('system', 'data', 'cloud_init')"
		limit = domain.MaximumBackupVolumes
	}
	rows, err := tx.rw.QueryContext(ctx, `SELECT id, storage_pool_id, storage_location_id,
		role, format, device_index, size_bytes FROM volumes
		WHERE server_id = ? AND lifecycle = 'active' AND `+roles+`
		ORDER BY CASE role WHEN 'system' THEN 0 WHEN 'data' THEN 1 ELSE 2 END, device_index, id`, serverID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	volumes := make([]domain.BackupVolume, 0, 8)
	for rows.Next() {
		var volume domain.BackupVolume
		var size databaseBytes
		var poolID, locationID sql.NullString
		if err := rows.Scan(&volume.VolumeID, &poolID, &locationID, &volume.Role, &volume.Format,
			&volume.DeviceIndex, &size); err != nil {
			return nil, err
		}
		volume.Storage, err = scannedStorageRef(poolID, locationID)
		if err != nil {
			return nil, err
		}
		volume.Size, err = readDBBytes(size)
		if err != nil {
			return nil, err
		}
		volumes = append(volumes, volume)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(volumes) == 0 || len(volumes) > limit {
		return nil, fmt.Errorf("%w: Server has no bounded backup Volume set", ErrConflict)
	}
	return volumes, nil
}

// completeBackup checks the Node result against both the authorized request and
// the reserved volumes. Scheduled and Panel-dispatched backups share this path.
func (tx *PlatformTx) completeBackup(ctx context.Context, operationID domain.OperationID,
	request nodeproto.BackupCreateRequest, raw []byte) (nodeproto.BackupCreateResult, error) {
	result, err := nodeproto.DecodePayload[nodeproto.BackupCreateResult](raw, 64<<10)
	if err != nil || result.Validate() != nil || !request.MatchesLineage(result) ||
		!request.AcceptsConsistency(result.Consistency) ||
		!sameBackupVolumeResult(request.Volumes, result.Volumes) ||
		!sameNativeBackupConfiguration(request.NativeConfiguration, result.NativeConfiguration) {
		return nodeproto.BackupCreateResult{}, fmt.Errorf("%w: Node Backup manifest differs from the durable intent", ErrConflict)
	}
	backup, err := tx.backupByOperation(ctx, operationID)
	if err != nil {
		return nodeproto.BackupCreateResult{}, err
	}
	if backup.ID != request.BackupID || backup.State != domain.BackupStateCreating ||
		!sameBackupVolumeResult(request.Volumes, backup.Volumes) ||
		(backup.NativeConfiguration == nil) != (result.NativeConfiguration == nil) {
		return nodeproto.BackupCreateResult{}, fmt.Errorf("%w: Backup reservation changed", ErrConflict)
	}
	var artifactDigest string
	if result.NativeConfiguration != nil {
		artifactDigest = result.NativeConfiguration.ArtifactSetDigest
	}
	// ValidBackupVolumeShape assigns disjoint slots to system, data and cloud-init.
	var seenSlots [domain.MaximumBackupVolumes]bool
	for _, volume := range result.Volumes {
		expectedBitmap := ""
		if backup.NativeConfiguration != nil && volume.Role != "cloud_init" {
			expectedBitmap = backup.Checkpoint
		}
		if volume.Bitmap != expectedBitmap {
			return nodeproto.BackupCreateResult{}, fmt.Errorf("%w: completed Backup bitmap differs from its lineage", ErrConflict)
		}
		if seenSlots[volume.DeviceIndex] {
			return nodeproto.BackupCreateResult{}, fmt.Errorf("%w: completed Backup contains a duplicate attachment", ErrInvalid)
		}
		seenSlots[volume.DeviceIndex] = true
	}
	manifest, err := json.Marshal(result.Volumes)
	if err != nil {
		return nodeproto.BackupCreateResult{}, err
	}
	updated, err := tx.rw.ExecContext(ctx, `UPDATE backups SET object_id = ?, digest = ?, size_bytes = ?,
		consistency = ?, native_artifact_set_digest = ?, volume_manifest_json = ?, state = 'ready',
		health = 'healthy', verified_at = ?, health_checked_at = ?
		WHERE id = ? AND state = 'creating'`, result.ObjectID, result.Digest, dbBytes(result.SizeBytes), result.Consistency,
		nullString(artifactDigest), string(manifest), databaseTime(tx.now), databaseTime(tx.now), backup.ID)
	if err != nil {
		return nodeproto.BackupCreateResult{}, dbError(err)
	}
	if err := requireChanged(updated); err != nil {
		return nodeproto.BackupCreateResult{}, fmt.Errorf("%w: Backup is not creating", ErrConflict)
	}
	return result, nil
}

// FailBackup records a terminal creation failure without deleting the fact.
func (tx *PlatformTx) FailBackup(ctx context.Context, backupID domain.BackupID) error {
	result, err := tx.rw.ExecContext(ctx, `UPDATE backups SET state = 'failed'
		WHERE id = ? AND state = 'creating'`, backupID)
	if err != nil {
		return dbError(err)
	}
	return requireChanged(result)
}

// GetBackup reads one immutable backup fact.
func (s *Platform) GetBackup(ctx context.Context, id domain.BackupID) (domain.Backup, error) {
	if id == "" {
		return domain.Backup{}, fmt.Errorf("%w: Backup ID is required", ErrInvalid)
	}
	return getBackup(ctx, s.db, id)
}

func (tx *PlatformTx) getBackup(ctx context.Context, id domain.BackupID) (domain.Backup, error) {
	return getBackup(ctx, tx.rw, id)
}

func getBackup(ctx context.Context, db sqlQueryer, id domain.BackupID) (domain.Backup, error) {
	backup, err := scanBackup(db.QueryRowContext(ctx, `SELECT `+backupSelectColumns+` FROM backups backup
		JOIN backup_repository_revisions revision ON revision.id = backup.repository_revision_id
		WHERE backup.id = ?`, id))
	if errorsIsNoRows(err) {
		return domain.Backup{}, ErrNotFound
	}
	return backup, err
}

// RetainedBackup summarizes a remaining backup of a deleted Server for management.
type RetainedBackup struct {
	ID             domain.BackupID     `json:"id"`
	ServerID       domain.ServerID     `json:"server_id"`
	ServerName     string              `json:"server_name"`
	RepositoryName string              `json:"repository_name"`
	SizeBytes      domain.Bytes        `json:"size_bytes"`
	State          domain.BackupState  `json:"state"`
	Health         domain.BackupHealth `json:"health"`
	OperationID    domain.OperationID  `json:"operation_id"`
	CreatedAt      time.Time           `json:"created_at"`
}

// ListRetainedBackups returns remaining backups independently of current ownership and Binding.
func (s *Platform) ListRetainedBackups(ctx context.Context, after ListCursor, limit int) ([]RetainedBackup, error) {
	if limit < 1 || limit > 200 {
		return nil, fmt.Errorf("%w: retained backup query is invalid", ErrInvalid)
	}
	afterAt, afterID, err := listCursorValues(after)
	if err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT backup.id, backup.server_id, server.name,
		repository.name, backup.size_bytes, backup.state, backup.health, backup.operation_id, backup.created_at
		FROM backups backup JOIN servers server ON server.id = backup.server_id
		JOIN backup_repository_revisions revision ON revision.id = backup.repository_revision_id
		JOIN backup_repositories repository ON repository.id = revision.repository_id
		WHERE server.lifecycle = 'deleted' AND backup.deleted_at IS NULL
		AND (?::timestamptz IS NULL OR backup.created_at < ? OR (backup.created_at = ? AND backup.id < ?))
		ORDER BY backup.created_at DESC, backup.id DESC LIMIT ?`, afterAt, afterAt, afterAt, afterID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := make([]RetainedBackup, 0, limit)
	for rows.Next() {
		var item RetainedBackup
		var size databaseBytes
		if err := rows.Scan(&item.ID, &item.ServerID, &item.ServerName, &item.RepositoryName,
			&size, &item.State, &item.Health, &item.OperationID, &item.CreatedAt); err != nil {
			return nil, err
		}
		item.SizeBytes, err = readDBBytes(size)
		if err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return items, rows.Err()
}

// ListServerBackups returns a bounded page newest first.
func (s *Platform) ListServerBackups(ctx context.Context, serverID domain.ServerID,
	after ListCursor, limit int) ([]domain.Backup, error) {
	if serverID == "" || limit < 1 || limit > 200 {
		return nil, fmt.Errorf("%w: Backup query is invalid", ErrInvalid)
	}
	afterAt, afterID, err := listCursorValues(after)
	if err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT `+backupSelectColumns+` FROM backups backup
		JOIN backup_repository_revisions revision ON revision.id = backup.repository_revision_id
		WHERE backup.server_id = ? AND (?::timestamptz IS NULL OR backup.created_at < ? OR (backup.created_at = ? AND backup.id < ?))
		ORDER BY backup.created_at DESC, backup.id DESC LIMIT ?`, serverID, afterAt, afterAt, afterAt, afterID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := make([]domain.Backup, 0, limit)
	for rows.Next() {
		item, err := scanBackup(rows)
		if err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return items, rows.Err()
}

func scanBackup(row scanner) (domain.Backup, error) {
	var item domain.Backup
	var size databaseBytes
	var rawManifest string
	var createdAt time.Time
	var baseBackupID, nativeRevision, nativeDigest, nativeProviderRevision, nativeArtifactSetDigest sql.NullString
	var verifiedAt, healthCheckedAt, deletedAt sql.NullTime
	if err := row.Scan(&item.ID, &item.ServerID, &item.BindingGeneration, &item.RepositoryID,
		&item.RepositoryRevisionID, &item.ObjectID, &item.Digest, &size, &item.Consistency,
		&item.Method, &baseBackupID, &item.ChainRootID, &item.ChainDepth, &item.Checkpoint,
		&nativeRevision, &nativeDigest, &nativeProviderRevision, &nativeArtifactSetDigest,
		&rawManifest, &item.State, &item.Health, &item.OperationID, &createdAt, &verifiedAt,
		&healthCheckedAt, &deletedAt); err != nil {
		return domain.Backup{}, err
	}
	if baseBackupID.Valid {
		item.BaseBackupID = domain.BackupID(baseBackupID.String)
	}
	if err := item.ValidateLineage(); err != nil {
		return domain.Backup{}, fmt.Errorf("stored Backup lineage is invalid")
	}
	if nativeRevision.Valid != nativeDigest.Valid || nativeRevision.Valid != nativeProviderRevision.Valid ||
		nativeArtifactSetDigest.Valid && !nativeRevision.Valid {
		return domain.Backup{}, fmt.Errorf("stored Backup Native configuration is incomplete")
	}
	if nativeRevision.Valid {
		item.NativeConfiguration = &domain.BackupNativeConfiguration{
			RevisionID: domain.NativeConfigRevisionID(nativeRevision.String), Digest: nativeDigest.String,
			ProviderRevision: nativeProviderRevision.String, ArtifactSetDigest: nativeArtifactSetDigest.String,
		}
		if item.NativeConfiguration.RevisionID == "" || !validDigest(item.NativeConfiguration.Digest) ||
			!validDigest(item.NativeConfiguration.ProviderRevision) ||
			item.NativeConfiguration.ArtifactSetDigest != "" && !validDigest(item.NativeConfiguration.ArtifactSetDigest) {
			return domain.Backup{}, fmt.Errorf("stored Backup Native configuration is invalid")
		}
	}
	var err error
	item.SizeBytes, err = readDBBytes(size)
	if err != nil {
		return domain.Backup{}, err
	}
	if err := json.Unmarshal([]byte(rawManifest), &item.Volumes); err != nil {
		return domain.Backup{}, fmt.Errorf("decode stored Backup manifest: %w", err)
	}
	item.CreatedAt, err = readTime(createdAt)
	if err != nil {
		return domain.Backup{}, err
	}
	item.VerifiedAt, err = timePtr(verifiedAt)
	if err != nil {
		return domain.Backup{}, err
	}
	item.HealthCheckedAt, err = timePtr(healthCheckedAt)
	if err != nil {
		return domain.Backup{}, err
	}
	item.DeletedAt, err = timePtr(deletedAt)
	return item, err
}
