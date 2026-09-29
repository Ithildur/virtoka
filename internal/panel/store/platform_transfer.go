package store

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"

	"github.com/Ithildur/virtoka/internal/domain"
)

// CreateDataTransfer persists one constrained large-object intent.
func (tx *PlatformTx) CreateDataTransfer(ctx context.Context, operationID domain.OperationID, purpose domain.DataTransferPurpose, source domain.DataTransferEndpoint, destination domain.DataTransferEndpoint, manifest domain.ObjectManifest, expiresAt time.Time) (domain.DataTransfer, error) {
	if err := validateTransferShape(purpose, source, destination, manifest); err != nil {
		return domain.DataTransfer{}, err
	}
	return tx.createDataTransfer(ctx, operationID, purpose, source, destination, manifest, expiresAt)
}

// CreateImageImportDataTransfer persists an import whose source size is not
// known until the Node finishes the bounded download. Digest may be empty or
// contain the caller's expected SHA-256.
func (tx *PlatformTx) CreateImageImportDataTransfer(ctx context.Context, operationID domain.OperationID,
	source, destination domain.DataTransferEndpoint, manifest domain.ObjectManifest,
	expiresAt time.Time) (domain.DataTransfer, error) {
	if source.Kind != domain.DataTransferEndpointCatalog || destination.Kind != domain.DataTransferEndpointHost ||
		source.ID == "" || destination.ID == "" || source == destination ||
		!domain.ValidObjectKey(manifest.ObjectID) ||
		manifest.Digest != "" && !validSHA256Digest(manifest.Digest) ||
		manifest.SizeBytes > 0 && !validSHA256Digest(manifest.Digest) ||
		manifest.SizeBytes > domain.MaximumCatalogImageBytes ||
		manifest.ChunkSize < 64*1024 || manifest.ChunkSize > 16*1024*1024 ||
		manifest.ChunkSize&(manifest.ChunkSize-1) != 0 {
		return domain.DataTransfer{}, fmt.Errorf("%w: Image DataTransfer endpoints or content expectation are invalid", ErrInvalid)
	}
	return tx.createDataTransfer(ctx, operationID, domain.DataTransferImageImport,
		source, destination, manifest, expiresAt)
}

func (tx *PlatformTx) createDataTransfer(ctx context.Context, operationID domain.OperationID,
	purpose domain.DataTransferPurpose, source, destination domain.DataTransferEndpoint,
	manifest domain.ObjectManifest, expiresAt time.Time) (domain.DataTransfer, error) {
	if !expiresAt.After(tx.now) || expiresAt.Sub(tx.now) > 24*time.Hour {
		return domain.DataTransfer{}, fmt.Errorf("%w: DataTransfer expiry must be within 24 hours", ErrInvalid)
	}
	operation, err := tx.GetOperation(ctx, operationID)
	if err != nil {
		return domain.DataTransfer{}, err
	}
	if operation.State.Terminal() {
		return domain.DataTransfer{}, fmt.Errorf("%w: terminal Operation cannot own a DataTransfer", ErrConflict)
	}
	id, err := newID("transfer")
	if err != nil {
		return domain.DataTransfer{}, err
	}
	zero := dbBytes(0)
	_, err = tx.rw.ExecContext(ctx, `INSERT INTO data_transfers (
		id, operation_id, purpose, source_kind, source_id, destination_kind,
		destination_id, object_id, size_bytes, digest, chunk_size,
		committed_offset, state, created_at, expires_at
	) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 'pending', ?, ?)`,
		id, operationID, purpose, source.Kind, source.ID, destination.Kind,
		destination.ID, manifest.ObjectID, dbBytes(manifest.SizeBytes), manifest.Digest,
		manifest.ChunkSize, zero, databaseTime(tx.now), databaseTime(expiresAt))
	if err != nil {
		return domain.DataTransfer{}, dbError(err)
	}
	return domain.DataTransfer{
		ID: domain.DataTransferID(id), OperationID: operationID, Purpose: purpose,
		Source: source, Destination: destination, Manifest: manifest,
		State: domain.DataTransferStatePending, CreatedAt: tx.now, ExpiresAt: expiresAt.UTC(),
	}, nil
}

// SealImageImportDataTransfer replaces an unverified source expectation with
// the exact content facts returned by the Node and commits the whole object.
func (tx *PlatformTx) SealImageImportDataTransfer(ctx context.Context, id domain.DataTransferID,
	digest string, size domain.Bytes) (domain.DataTransfer, error) {
	if !validSHA256Digest(digest) || size == 0 || size > domain.MaximumCatalogImageBytes {
		return domain.DataTransfer{}, fmt.Errorf("%w: verified Image DataTransfer content is invalid", ErrInvalid)
	}
	result, err := tx.rw.ExecContext(ctx, `UPDATE data_transfers SET
		size_bytes = ?, digest = ?, committed_offset = ?
		WHERE id = ? AND purpose = 'image_import' AND state IN ('transferring', 'uncertain')
		  AND committed_offset = 0 AND (size_bytes = 0 OR size_bytes = ?)
		  AND (digest = '' OR digest = ?)`, dbBytes(size), digest, dbBytes(size), id, dbBytes(size), digest)
	if err != nil {
		return domain.DataTransfer{}, dbError(err)
	}
	if err := requireChanged(result); err != nil {
		return domain.DataTransfer{}, fmt.Errorf("%w: Image DataTransfer content changed", ErrConflict)
	}
	return tx.GetDataTransfer(ctx, id)
}

func (tx *PlatformTx) authorizeDataTransfer(ctx context.Context, id domain.DataTransferID, sourceFingerprint string, destinationFingerprint string, authorizationDigest string) error {
	if !validFingerprint(sourceFingerprint) || !validFingerprint(destinationFingerprint) ||
		!strings.HasPrefix(authorizationDigest, "sha256:") || len(authorizationDigest) != 71 {
		return fmt.Errorf("%w: DataTransfer authorization fingerprints or digest are invalid", ErrInvalid)
	}
	result, err := tx.rw.ExecContext(ctx, `UPDATE data_transfers SET
		state = 'authorized', source_fingerprint = ?, destination_fingerprint = ?, authorization_digest = ?
		WHERE id = ? AND state = 'pending' AND expires_at > ?`,
		sourceFingerprint, destinationFingerprint, authorizationDigest, id, databaseTime(tx.now))
	if err != nil {
		return dbError(err)
	}
	if err := requireChanged(result); err != nil {
		return fmt.Errorf("%w: DataTransfer cannot be authorized", ErrConflict)
	}
	return nil
}

// AuthorizeExternalDataTransfer binds a catalog HTTP(S) or repository-local
// transfer to a one-time authorization digest. Endpoint certificate
// fingerprints are intentionally absent; only Node-to-Node uses mutual pinning.
func (tx *PlatformTx) AuthorizeExternalDataTransfer(ctx context.Context, id domain.DataTransferID, authorizationDigest string) (domain.DataTransfer, error) {
	if !validSHA256Digest(authorizationDigest) {
		return domain.DataTransfer{}, fmt.Errorf("%w: DataTransfer authorization digest is invalid", ErrInvalid)
	}
	result, err := tx.rw.ExecContext(ctx, `UPDATE data_transfers SET
		state = 'authorized', authorization_digest = ?
		WHERE id = ? AND state = 'pending' AND purpose IN ('image_import', 'backup_read', 'backup_write')
		  AND expires_at > ?`, authorizationDigest, id, databaseTime(tx.now))
	if err != nil {
		return domain.DataTransfer{}, dbError(err)
	}
	if err := requireChanged(result); err != nil {
		return domain.DataTransfer{}, fmt.Errorf("%w: external DataTransfer cannot be authorized", ErrConflict)
	}
	return tx.GetDataTransfer(ctx, id)
}

// StartDataTransfer moves a mutually authenticated transfer into streaming.
func (tx *PlatformTx) StartDataTransfer(ctx context.Context, id domain.DataTransferID) (domain.DataTransfer, error) {
	result, err := tx.rw.ExecContext(ctx, `UPDATE data_transfers SET state = 'transferring'
		WHERE id = ? AND state = 'authorized' AND expires_at > ?`, id, databaseTime(tx.now))
	if err != nil {
		return domain.DataTransfer{}, dbError(err)
	}
	if err := requireChanged(result); err != nil {
		return domain.DataTransfer{}, fmt.Errorf("%w: DataTransfer cannot start", ErrConflict)
	}
	return tx.GetDataTransfer(ctx, id)
}

// CommitDataTransferOffset advances an exact durable chunk boundary.
func (tx *PlatformTx) CommitDataTransferOffset(ctx context.Context, id domain.DataTransferID, expected domain.Bytes, next domain.Bytes) (domain.DataTransfer, error) {
	if next <= expected {
		return domain.DataTransfer{}, fmt.Errorf("%w: DataTransfer offset must advance", ErrInvalid)
	}
	result, err := tx.rw.ExecContext(ctx, `UPDATE data_transfers SET committed_offset = ?
		WHERE id = ? AND state IN ('transferring', 'uncertain') AND committed_offset = ? AND size_bytes >= ?`,
		dbBytes(next), id, dbBytes(expected), dbBytes(next))
	if err != nil {
		return domain.DataTransfer{}, dbError(err)
	}
	if err := requireChanged(result); err != nil {
		return domain.DataTransfer{}, fmt.Errorf("%w: DataTransfer offset changed or exceeds manifest", ErrConflict)
	}
	return tx.GetDataTransfer(ctx, id)
}

// FinishDataTransfer records verification/terminal facts; uncertain never guesses success.
func (tx *PlatformTx) SetDataTransferState(ctx context.Context, id domain.DataTransferID, expected domain.DataTransferState, state domain.DataTransferState) (domain.DataTransfer, error) {
	if !validDataTransferState(state) || !validDataTransferState(expected) || state == domain.DataTransferStatePending {
		return domain.DataTransfer{}, fmt.Errorf("%w: DataTransfer state is invalid", ErrInvalid)
	}
	finishedAt := any(nil)
	if state == domain.DataTransferStateSucceeded || state == domain.DataTransferStateFailed || state == domain.DataTransferStateExpired {
		finishedAt = databaseTime(tx.now)
	}
	additional := ""
	if state == domain.DataTransferStateSucceeded {
		additional = " AND committed_offset = size_bytes"
	}
	query := `UPDATE data_transfers SET state = ?, finished_at = ? WHERE id = ? AND state = ?` + additional
	result, err := tx.rw.ExecContext(ctx, query, state, finishedAt, id, expected)
	if err != nil {
		return domain.DataTransfer{}, dbError(err)
	}
	if err := requireChanged(result); err != nil {
		return domain.DataTransfer{}, fmt.Errorf("%w: DataTransfer state changed or manifest is incomplete", ErrConflict)
	}
	return tx.GetDataTransfer(ctx, id)
}

// GetDataTransfer reads one durable transfer.
func (s *Platform) GetDataTransfer(ctx context.Context, id domain.DataTransferID) (domain.DataTransfer, error) {
	return getDataTransfer(ctx, s.db, id)
}

func (tx *PlatformTx) GetDataTransfer(ctx context.Context, id domain.DataTransferID) (domain.DataTransfer, error) {
	return getDataTransfer(ctx, tx.rw, id)
}

func getDataTransfer(ctx context.Context, queryer sqlQueryer, id domain.DataTransferID) (domain.DataTransfer, error) {
	var transfer domain.DataTransfer
	var size, offset databaseBytes
	var createdAt, expiresAt time.Time
	var finishedAt sql.NullTime
	if err := queryer.QueryRowContext(ctx, `SELECT
		id, operation_id, purpose, source_kind, source_id, destination_kind,
		destination_id, object_id, size_bytes, digest, chunk_size, committed_offset,
		source_fingerprint, destination_fingerprint, authorization_digest,
		state, created_at, expires_at, finished_at
		FROM data_transfers WHERE id = ?`, id).Scan(
		&transfer.ID, &transfer.OperationID, &transfer.Purpose,
		&transfer.Source.Kind, &transfer.Source.ID, &transfer.Destination.Kind,
		&transfer.Destination.ID, &transfer.Manifest.ObjectID, &size,
		&transfer.Manifest.Digest, &transfer.Manifest.ChunkSize, &offset,
		&transfer.SourceFingerprint, &transfer.DestinationFingerprint,
		&transfer.AuthorizationDigest, &transfer.State, &createdAt, &expiresAt, &finishedAt,
	); err != nil {
		if errorsIsNoRows(err) {
			return domain.DataTransfer{}, ErrNotFound
		}
		return domain.DataTransfer{}, fmt.Errorf("read DataTransfer: %w", err)
	}
	var err error
	transfer.Manifest.SizeBytes, err = readDBBytes(size)
	if err != nil {
		return domain.DataTransfer{}, err
	}
	transfer.CommittedOffset, err = readDBBytes(offset)
	if err != nil {
		return domain.DataTransfer{}, err
	}
	transfer.CreatedAt, err = readTime(createdAt)
	if err != nil {
		return domain.DataTransfer{}, err
	}
	transfer.ExpiresAt, err = readTime(expiresAt)
	if err != nil {
		return domain.DataTransfer{}, err
	}
	transfer.FinishedAt, err = timePtr(finishedAt)
	return transfer, err
}

func validateTransferShape(purpose domain.DataTransferPurpose, source domain.DataTransferEndpoint, destination domain.DataTransferEndpoint, manifest domain.ObjectManifest) error {
	if source.ID == "" || destination.ID == "" || source == destination ||
		!domain.ValidObjectKey(manifest.ObjectID) || manifest.SizeBytes == 0 {
		return fmt.Errorf("%w: DataTransfer endpoints and manifest are incomplete", ErrInvalid)
	}
	if !validSHA256Digest(manifest.Digest) ||
		manifest.ChunkSize < 64*1024 || manifest.ChunkSize > 16*1024*1024 || manifest.ChunkSize&(manifest.ChunkSize-1) != 0 {
		return fmt.Errorf("%w: DataTransfer digest or chunk size is invalid", ErrInvalid)
	}
	valid := false
	switch purpose {
	case domain.DataTransferImageImport:
		valid = source.Kind == domain.DataTransferEndpointCatalog && destination.Kind == domain.DataTransferEndpointHost
	case domain.DataTransferBackupRead:
		valid = source.Kind == domain.DataTransferEndpointBackupRepositoryRevision && destination.Kind == domain.DataTransferEndpointHost
	case domain.DataTransferBackupWrite:
		valid = source.Kind == domain.DataTransferEndpointHost && destination.Kind == domain.DataTransferEndpointBackupRepositoryRevision
	case domain.DataTransferColdMigration:
		valid = source.Kind == domain.DataTransferEndpointHost && destination.Kind == domain.DataTransferEndpointHost
	}
	if !valid {
		return fmt.Errorf("%w: DataTransfer endpoints do not match purpose", ErrInvalid)
	}
	return nil
}

func validFingerprint(value string) bool {
	return strings.HasPrefix(value, "sha256:") && len(value) == 71
}

func validDataTransferState(state domain.DataTransferState) bool {
	switch state {
	case domain.DataTransferStatePending, domain.DataTransferStateAuthorized,
		domain.DataTransferStateTransferring, domain.DataTransferStateVerifying,
		domain.DataTransferStateSucceeded, domain.DataTransferStateFailed,
		domain.DataTransferStateUncertain, domain.DataTransferStateExpired:
		return true
	default:
		return false
	}
}
