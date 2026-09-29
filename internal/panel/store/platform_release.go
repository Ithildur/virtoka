package store

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"database/sql"
	"fmt"
	"math"
	"slices"
	"time"

	releasepkg "github.com/Ithildur/virtoka/internal/release"
	"github.com/Ithildur/virtoka/internal/version"
)

// Release delivery and Node trust storage both accept at most 64 records.
const maxReleaseTrustRecords = 64

// BootstrapReleaseTrust records the out-of-band verified trust anchor. It can
// only initialize an empty release trust store.
func (tx *PlatformTx) BootstrapReleaseTrust(ctx context.Context, publicKey []byte) (releasepkg.TrustRecord, error) {
	if len(publicKey) != ed25519.PublicKeySize {
		return releasepkg.TrustRecord{}, fmt.Errorf("%w: release trust key must be Ed25519", ErrInvalid)
	}
	var count int
	if err := tx.rw.QueryRowContext(ctx, `SELECT COUNT(*) FROM release_trust_records`).Scan(&count); err != nil {
		return releasepkg.TrustRecord{}, fmt.Errorf("read release trust state: %w", err)
	}
	if count != 0 {
		return releasepkg.TrustRecord{}, fmt.Errorf("%w: release trust is already anchored", ErrConflict)
	}
	_, err := tx.rw.ExecContext(ctx, `INSERT INTO release_trust_records (
		sequence, public_key, activated_at
	) VALUES (1, ?, ?)`, publicKey, databaseTime(tx.now))
	if err != nil {
		return releasepkg.TrustRecord{}, dbError(err)
	}
	return releasepkg.TrustRecord{
		Sequence: 1, PublicKey: slices.Clone(publicKey), ActivatedAt: tx.now,
	}, nil
}

// RotateReleaseTrust accepts only the next key signed by the currently active key.
func (tx *PlatformTx) RotateReleaseTrust(ctx context.Context, publicKey, signature []byte) (releasepkg.TrustRecord, error) {
	if len(publicKey) != ed25519.PublicKeySize || len(signature) != ed25519.SignatureSize {
		return releasepkg.TrustRecord{}, fmt.Errorf("%w: release trust rotation material is invalid", ErrInvalid)
	}
	current, err := latestReleaseTrust(ctx, tx.rw)
	if err != nil {
		return releasepkg.TrustRecord{}, err
	}
	if current.Sequence >= maxReleaseTrustRecords {
		return releasepkg.TrustRecord{}, fmt.Errorf("%w: release trust history exceeds the supported bound", ErrConflict)
	}
	next := current.Sequence + 1
	message, err := releasepkg.RotationMessage(next, current.Sequence, publicKey)
	if err != nil || !ed25519.Verify(ed25519.PublicKey(current.PublicKey), message, signature) {
		return releasepkg.TrustRecord{}, fmt.Errorf("%w: release trust rotation signature is invalid", ErrInvalid)
	}
	_, err = tx.rw.ExecContext(ctx, `INSERT INTO release_trust_records (
		sequence, public_key, signed_by_sequence, signature, activated_at
	) VALUES (?, ?, ?, ?, ?)`, next, publicKey, current.Sequence, signature, databaseTime(tx.now))
	if err != nil {
		return releasepkg.TrustRecord{}, dbError(err)
	}
	return releasepkg.TrustRecord{
		Sequence: next, PublicKey: slices.Clone(publicKey), SignedBySequence: current.Sequence,
		Signature: slices.Clone(signature), ActivatedAt: tx.now,
	}, nil
}

// LatestReleaseTrust returns the currently active offline signing key metadata.
func (s *Platform) LatestReleaseTrust(ctx context.Context) (releasepkg.TrustRecord, error) {
	return latestReleaseTrust(ctx, s.db)
}

// GetReleaseTrust returns the immutable signing key bound to an imported release.
func (s *Platform) GetReleaseTrust(ctx context.Context, sequence uint64) (releasepkg.TrustRecord, error) {
	if sequence == 0 || sequence > math.MaxInt64 {
		return releasepkg.TrustRecord{}, fmt.Errorf("%w: release trust sequence is invalid", ErrInvalid)
	}
	return readReleaseTrust(s.db.QueryRowContext(ctx, `SELECT sequence, public_key, signed_by_sequence, signature, activated_at
		FROM release_trust_records WHERE sequence = ?`, sequence))
}

// ListReleaseTrust returns the complete bounded chain used to advance Nodes
// that were offline during one or more signing-key rotations.
func (s *Platform) ListReleaseTrust(ctx context.Context) ([]releasepkg.TrustRecord, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT sequence, public_key, signed_by_sequence, signature, activated_at
		FROM release_trust_records ORDER BY sequence`)
	if err != nil {
		return nil, fmt.Errorf("list release trust: %w", err)
	}
	defer rows.Close()
	var records []releasepkg.TrustRecord
	for rows.Next() {
		record, err := readReleaseTrust(rows)
		if err != nil {
			return nil, err
		}
		records = append(records, record)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(records) == 0 || len(records) > maxReleaseTrustRecords || records[0].Sequence != 1 {
		return nil, fmt.Errorf("stored release trust chain is invalid")
	}
	for index := 1; index < len(records); index++ {
		if records[index].Sequence != records[index-1].Sequence+1 {
			return nil, fmt.Errorf("stored release trust chain is not contiguous")
		}
	}
	return records, nil
}

func latestReleaseTrust(ctx context.Context, queryer sqlQueryer) (releasepkg.TrustRecord, error) {
	return readReleaseTrust(queryer.QueryRowContext(ctx, `SELECT sequence, public_key, signed_by_sequence, signature, activated_at
		FROM release_trust_records ORDER BY sequence DESC LIMIT 1`))
}

func readReleaseTrust(row scanner) (releasepkg.TrustRecord, error) {
	var record releasepkg.TrustRecord
	var signedBy sql.NullInt64
	var activated time.Time
	err := row.Scan(
		&record.Sequence, &record.PublicKey, &signedBy, &record.Signature, &activated)
	if errorsIsNoRows(err) {
		return releasepkg.TrustRecord{}, ErrNotFound
	}
	if err != nil {
		return releasepkg.TrustRecord{}, fmt.Errorf("read release trust: %w", err)
	}
	if signedBy.Valid {
		record.SignedBySequence = uint64(signedBy.Int64)
	}
	record.ActivatedAt, err = readTime(activated)
	if err != nil || len(record.PublicKey) != ed25519.PublicKeySize ||
		record.Sequence == 1 && (record.SignedBySequence != 0 || len(record.Signature) != 0) ||
		record.Sequence > 1 && (record.SignedBySequence+1 != record.Sequence || len(record.Signature) != ed25519.SignatureSize) {
		return releasepkg.TrustRecord{}, fmt.Errorf("stored release trust is invalid")
	}
	return record, nil
}

// ImportRelease verifies and stores one strictly newer release. Re-importing
// the exact same signed manifest is idempotent; version reuse is never accepted.
func (tx *PlatformTx) ImportRelease(ctx context.Context, raw, signature []byte, signingKeySequence uint64) (releasepkg.Imported, error) {
	trust, err := latestReleaseTrust(ctx, tx.rw)
	if err != nil {
		return releasepkg.Imported{}, err
	}
	if signingKeySequence != trust.Sequence {
		return releasepkg.Imported{}, fmt.Errorf("%w: release was not signed by the active trust key", ErrConflict)
	}
	verified, err := releasepkg.VerifySigned(raw, signature, trust.PublicKey, signingKeySequence)
	if err != nil {
		return releasepkg.Imported{}, fmt.Errorf("%w: %v", ErrInvalid, err)
	}
	if existing, found, err := getImportedRelease(ctx, tx.rw, verified.Manifest.ProductVersion); err != nil {
		return releasepkg.Imported{}, err
	} else if found {
		if existing.Digest == verified.Digest && bytes.Equal(existing.Canonical, verified.Canonical) &&
			bytes.Equal(existing.Signature, verified.Signature) && existing.SigningKeySequence == signingKeySequence {
			return existing, nil
		}
		return releasepkg.Imported{}, fmt.Errorf("%w: release version already identifies different bytes", ErrConflict)
	}
	var current string
	if err := tx.rw.QueryRowContext(ctx, `SELECT release_version FROM platform_state WHERE singleton = 1 FOR UPDATE`).Scan(&current); err != nil {
		return releasepkg.Imported{}, fmt.Errorf("read installed release: %w", err)
	}
	if current != "" && !version.Newer(verified.Manifest.ProductVersion, current) {
		return releasepkg.Imported{}, fmt.Errorf("%w: release must be newer than the installed version", ErrConflict)
	}
	_, err = tx.rw.ExecContext(ctx, `INSERT INTO releases (
		product_version, schema_version, manifest, manifest_digest, signature, signing_key_sequence, imported_at
	) VALUES (?, ?, ?, ?, ?, ?, ?)`,
		verified.Manifest.ProductVersion, verified.Manifest.SchemaVersion, verified.Canonical, verified.Digest,
		verified.Signature, verified.SigningKeySequence, databaseTime(tx.now))
	if err != nil {
		return releasepkg.Imported{}, dbError(err)
	}
	return releasepkg.Imported{SignedManifest: verified, ImportedAt: tx.now}, nil
}

// GetRelease returns one verified immutable release record.
func (s *Platform) GetRelease(ctx context.Context, productVersion string) (releasepkg.Imported, error) {
	imported, found, err := getImportedRelease(ctx, s.db, productVersion)
	if err != nil {
		return releasepkg.Imported{}, err
	}
	if !found {
		return releasepkg.Imported{}, ErrNotFound
	}
	return imported, nil
}

func getImportedRelease(ctx context.Context, queryer sqlQueryer, productVersion string) (releasepkg.Imported, bool, error) {
	if version.Validate(productVersion) != nil {
		return releasepkg.Imported{}, false, fmt.Errorf("%w: invalid release version", ErrInvalid)
	}
	var raw, signature []byte
	var digest string
	var importedAt time.Time
	var schemaVersion, signingKey uint64
	err := queryer.QueryRowContext(ctx, `SELECT schema_version, manifest, manifest_digest, signature,
		signing_key_sequence, imported_at FROM releases WHERE product_version = ?`, productVersion).Scan(
		&schemaVersion, &raw, &digest, &signature, &signingKey, &importedAt)
	if errorsIsNoRows(err) {
		return releasepkg.Imported{}, false, nil
	}
	if err != nil {
		return releasepkg.Imported{}, false, fmt.Errorf("read release: %w", err)
	}
	manifest, err := releasepkg.Parse(raw)
	if err != nil || manifest.ProductVersion != productVersion ||
		manifest.SchemaVersion != schemaVersion ||
		releasepkg.Digest(raw) != digest || len(signature) != ed25519.SignatureSize || signingKey == 0 {
		return releasepkg.Imported{}, false, fmt.Errorf("stored release is invalid")
	}
	when, err := readTime(importedAt)
	if err != nil {
		return releasepkg.Imported{}, false, err
	}
	return releasepkg.Imported{SignedManifest: releasepkg.SignedManifest{
		Manifest: manifest, Canonical: slices.Clone(raw), Digest: digest,
		Signature: slices.Clone(signature), SigningKeySequence: signingKey,
	}, ImportedAt: when}, true, nil
}
