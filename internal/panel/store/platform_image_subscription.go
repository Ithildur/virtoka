package store

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/Ithildur/virtoka/internal/domain"
)

// SubscriptionImage is one stable upstream identity and its signed revision.
type SubscriptionImage struct {
	Key       string
	Name      string
	Kind      domain.CatalogImageKind
	Digest    string
	SizeBytes domain.Bytes
	Format    string
	Contract  domain.ImageContract
	SourceURL string
}

// ImageCatalog is one verified Catalog manifest ready for an atomic apply.
type ImageCatalog struct {
	Sequence       uint64
	ManifestDigest string
	Images         []SubscriptionImage
}

// ImageSubscription tracks one independent signing key and rollback floor.
type ImageSubscription struct {
	ID         string     `json:"id"`
	Name       string     `json:"name"`
	BaseURL    string     `json:"base_url"`
	PublicKey  []byte     `json:"-"`
	Enabled    bool       `json:"enabled"`
	Sequence   uint64     `json:"sequence"`
	CheckedAt  *time.Time `json:"checked_at,omitempty"`
	SyncedAt   *time.Time `json:"synced_at,omitempty"`
	SyncFailed bool       `json:"sync_failed"`
}

// ConfigureOfficialImages mirrors the optional deployment configuration at startup.
func (s *Platform) ConfigureOfficialImages(ctx context.Context, baseURL string, key []byte) error {
	return s.Write(ctx, func(tx *PlatformTx) error {
		if baseURL == "" {
			_, err := tx.rw.ExecContext(ctx, `UPDATE image_subscriptions SET enabled = false WHERE id = 'official' AND enabled`)
			return err
		}
		_, err := tx.rw.ExecContext(ctx, `INSERT INTO image_subscriptions AS s (id, name, base_url, public_key)
			VALUES ('official', 'Virtoka', ?, ?)
			ON CONFLICT (id) DO UPDATE SET base_url = excluded.base_url, public_key = excluded.public_key, enabled = true
			WHERE (s.base_url, s.public_key, s.enabled) IS DISTINCT FROM (excluded.base_url, excluded.public_key, true)`, baseURL, key)
		return dbError(err)
	})
}

const subscriptionSelect = `SELECT id, name, base_url, public_key, enabled, accepted_sequence, checked_at, synced_at, sync_failed FROM image_subscriptions`

func scanSubscription(row scanner) (ImageSubscription, error) {
	var sub ImageSubscription
	err := row.Scan(&sub.ID, &sub.Name, &sub.BaseURL, &sub.PublicKey, &sub.Enabled, &sub.Sequence, &sub.CheckedAt, &sub.SyncedAt, &sub.SyncFailed)
	if errorsIsNoRows(err) {
		return sub, ErrNotFound
	}
	return sub, err
}

// ImageSubscriptions lists the default source first.
func (s *Platform) ImageSubscriptions(ctx context.Context) ([]ImageSubscription, error) {
	rows, err := s.db.QueryContext(ctx, subscriptionSelect+` ORDER BY (id = 'official') DESC, name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := make([]ImageSubscription, 0)
	for rows.Next() {
		sub, err := scanSubscription(rows)
		if err != nil {
			return nil, err
		}
		items = append(items, sub)
	}
	return items, rows.Err()
}

// ImageSubscription returns the trusted origin and key used for a single sync.
func (s *Platform) ImageSubscription(ctx context.Context, id string) (ImageSubscription, error) {
	return scanSubscription(s.db.QueryRowContext(ctx, subscriptionSelect+" WHERE id = ?", id))
}

// SetImageSubscriptionEnabled pauses or resumes future checks without removing any image.
func (s *Platform) SetImageSubscriptionEnabled(ctx context.Context, id string, enabled bool, actor domain.PrincipalRef, requestID string) error {
	if id == "official" {
		return fmt.Errorf("%w: official subscription is configured by os-images.toml", ErrConflict)
	}
	return s.Write(ctx, func(tx *PlatformTx) error {
		result, err := tx.rw.ExecContext(ctx, `UPDATE image_subscriptions SET enabled = ? WHERE id = ?`, enabled, id)
		if err != nil {
			return err
		}
		if err := requireChanged(result); err != nil {
			return err
		}
		after, _ := json.Marshal(map[string]bool{"enabled": enabled})
		_, err = tx.AppendAudit(ctx, AuditCreate{RequestID: requestID, Actor: actor, Action: "image_subscription.enabled.change",
			Resource: domain.ResourceRef{Kind: domain.ResourceKindImageSubscription, ID: id}, After: after, Result: domain.AuditSucceeded})
		return err
	})
}

// MarkImageSyncFailed preserves the last verified catalog after a failed check.
func (s *Platform) MarkImageSyncFailed(ctx context.Context, id string) error {
	return s.Write(ctx, func(tx *PlatformTx) error {
		_, err := tx.rw.ExecContext(ctx, `UPDATE image_subscriptions SET checked_at = ?, sync_failed = true WHERE id = ? AND enabled`, tx.now, id)
		return err
	})
}

// ApplyImageCatalog registers a new source and its first verified snapshot together,
// or advances an existing source without touching any other catalog.
func (s *Platform) ApplyImageCatalog(ctx context.Context, source ImageSubscription, input ImageCatalog, actor domain.PrincipalRef) error {
	if err := validateImageCatalog(input); err != nil {
		return err
	}
	return s.Write(ctx, func(tx *PlatformTx) error {
		if source.ID == "" {
			if err := validateDisplayName(source.Name, "subscription name"); err != nil {
				return err
			}
			id, err := newID("subscription")
			if err != nil {
				return err
			}
			err = tx.rw.QueryRowContext(ctx, `INSERT INTO image_subscriptions (id, name, base_url, public_key)
				SELECT ?, ?, ?, ? WHERE NOT EXISTS (
					SELECT FROM image_subscriptions WHERE id = 'official' AND (name = ? OR base_url = ?)
				) RETURNING id`, id, source.Name, source.BaseURL, source.PublicKey, source.Name, source.BaseURL).Scan(&source.ID)
			if errorsIsNoRows(err) {
				return ErrConflict
			}
			if err != nil {
				return dbError(err)
			}
		}
		var sequence uint64
		var digest string
		err := tx.rw.QueryRowContext(ctx, `SELECT accepted_sequence, COALESCE(manifest_digest, '')
			FROM image_subscriptions WHERE id = ? AND enabled AND base_url = ? AND public_key = ? FOR UPDATE`,
			source.ID, source.BaseURL, source.PublicKey).Scan(&sequence, &digest)
		if errorsIsNoRows(err) {
			return fmt.Errorf("%w: subscription paused or changed", ErrConflict)
		}
		if err != nil {
			return err
		}
		if input.Sequence < sequence || input.Sequence == sequence && input.ManifestDigest != digest {
			return fmt.Errorf("%w: image catalog sequence is stale or inconsistent", ErrConflict)
		}
		if _, err := tx.rw.ExecContext(ctx, `UPDATE image_subscriptions SET accepted_sequence = ?, manifest_digest = ?,
			checked_at = ?, synced_at = ?, sync_failed = false WHERE id = ?`, input.Sequence, input.ManifestDigest, tx.now, tx.now, source.ID); err != nil {
			return err
		}
		if input.Sequence == sequence {
			return nil
		}
		keys := make([]string, len(input.Images))
		for i, entry := range input.Images {
			keys[i] = entry.Key
		}
		if _, err := tx.rw.ExecContext(ctx, `UPDATE catalog_images SET lifecycle = 'retired', current_revision_id = NULL, updated_at = ?
			WHERE subscription_id = ? AND lifecycle = 'active' AND upstream_key <> ALL(?::text[])`, tx.now, source.ID, textArray(keys)); err != nil {
			return dbError(err)
		}
		for _, entry := range input.Images {
			imageID, err := tx.subscriptionImageID(ctx, source.ID, entry)
			if err != nil {
				return err
			}
			revision, exists, err := tx.subscriptionRevision(ctx, imageID, entry)
			if err != nil {
				return err
			}
			if !exists {
				revision, err = tx.CreateImageRevisionSource(ctx, ImageSourceCreate{
					ImageID: imageID, ExpectedDigest: entry.Digest, Digest: entry.Digest,
					SizeBytes: entry.SizeBytes, Format: entry.Format,
					MediaType: "application/octet-stream", Contract: entry.Contract,
					SourceURL: []byte(entry.SourceURL),
					Actor:     actor,
					CheckedAt: tx.now,
				})
				if err != nil {
					return err
				}
				after, err := json.Marshal(map[string]any{
					"subscription_id": source.ID, "upstream_key": entry.Key, "sequence": input.Sequence,
					"revision_id": revision.ID, "digest": revision.Digest,
					"size_bytes": revision.SizeBytes,
				})
				if err != nil {
					return err
				}
				if _, err := tx.AppendAudit(ctx, AuditCreate{
					RequestID: fmt.Sprintf("%s:%d:%s", source.ID, input.Sequence, entry.Key),
					Actor:     actor,
					Action:    "catalog_image.revision.synced",
					Resource:  domain.ResourceRef{Kind: domain.ResourceKindImageRevision, ID: string(revision.ID)},
					After:     after, Result: domain.AuditSucceeded,
				}); err != nil {
					return err
				}
			}
			if _, err := tx.rw.ExecContext(ctx, `UPDATE catalog_images
				SET lifecycle = 'active', current_revision_id = ?, updated_at = ?
				WHERE id = ? AND current_revision_id IS DISTINCT FROM ?`, revision.ID, tx.now, imageID, revision.ID); err != nil {
				return dbError(err)
			}
		}

		return nil
	})
}

func validateImageCatalog(input ImageCatalog) error {
	if input.Sequence == 0 || input.Sequence > math.MaxInt64 ||
		!validSHA256Digest(input.ManifestDigest) || len(input.Images) == 0 {
		return fmt.Errorf("%w: image catalog identity is invalid", ErrInvalid)
	}
	keys := make(map[string]struct{}, len(input.Images))
	for _, image := range input.Images {
		if !validUpstreamImageKey(image.Key) ||
			validateDisplayName(image.Name, "subscription image name") != nil ||
			image.Kind.Validate() != nil || !validSHA256Digest(image.Digest) || image.SizeBytes == 0 ||
			(image.Format != "qcow2" && image.Format != "raw" && image.Format != "iso") ||
			validateImageContract(image.Contract, image.Format, time.Now().UTC()) != nil ||
			image.Kind.Accepts(image.Contract, image.Format) != nil ||
			!strings.HasPrefix(image.SourceURL, "https://") || len(image.SourceURL) > 2048 {
			return fmt.Errorf("%w: subscription image is invalid", ErrInvalid)
		}
		if _, exists := keys[image.Key]; exists {
			return fmt.Errorf("%w: subscription image key is duplicated", ErrInvalid)
		}
		keys[image.Key] = struct{}{}
	}
	return nil
}

func (tx *PlatformTx) subscriptionImageID(ctx context.Context, subscriptionID string, entry SubscriptionImage) (string, error) {
	var id, name string
	var kind domain.CatalogImageKind
	err := tx.rw.QueryRowContext(ctx, `SELECT id, name, kind FROM catalog_images
		WHERE subscription_id = ? AND upstream_key = ?`, subscriptionID, entry.Key).Scan(&id, &name, &kind)
	if errorsIsNoRows(err) {
		image, err := tx.createCatalogImage(ctx, subscriptionID, entry.Key, entry.Name, entry.Kind)
		return image.ID, err
	}
	if err != nil {
		return "", err
	}
	if name != entry.Name || kind != entry.Kind {
		return "", fmt.Errorf("%w: subscription image identity changed", ErrConflict)
	}
	return id, nil
}

func (tx *PlatformTx) subscriptionRevision(ctx context.Context, imageID string,
	entry SubscriptionImage) (domain.ImageRevision, bool, error) {
	revision, err := scanImageRevision(tx.rw.QueryRowContext(ctx, `SELECT id, image_id,
		revision_number, digest, size_bytes, format, contract_json, created_at,
		created_by, retired_at FROM image_revisions WHERE image_id = ? AND digest = ?`, imageID, entry.Digest))
	if errorsIsNoRows(err) {
		return domain.ImageRevision{}, false, nil
	}
	if err != nil {
		return domain.ImageRevision{}, false, err
	}
	source, err := tx.imageRevisionSource(ctx, revision.ID)
	if err != nil {
		return domain.ImageRevision{}, false, err
	}
	defer clear(source.URL)
	storedContract, err := json.Marshal(revision.Contract)
	if err != nil {
		return domain.ImageRevision{}, false, err
	}
	incomingContract, err := json.Marshal(entry.Contract)
	if err != nil {
		return domain.ImageRevision{}, false, err
	}
	if revision.SizeBytes != entry.SizeBytes || revision.Format != entry.Format ||
		!bytes.Equal(storedContract, incomingContract) || source.ExpectedDigest != entry.Digest ||
		revision.RetiredAt != nil {
		return domain.ImageRevision{}, false, fmt.Errorf("%w: signed subscription revision differs from stored content", ErrConflict)
	}
	if !bytes.Equal(source.URL, []byte(entry.SourceURL)) {
		envelope, err := tx.keyring.Seal(imageRevisionSourceEncryptionDomain,
			[]string{string(revision.ID)}, []byte(entry.SourceURL))
		if err != nil {
			return domain.ImageRevision{}, false, err
		}
		if _, err := tx.rw.ExecContext(ctx, `UPDATE image_revision_sources SET
			source_url_ciphertext = ?, cipher_version = ?, key_version = ?, checked_at = ?
			WHERE revision_id = ?`, envelope.Ciphertext, envelope.CipherVersion,
			envelope.KeyVersion, databaseTime(tx.now), revision.ID); err != nil {
			return domain.ImageRevision{}, false, dbError(err)
		}
	}
	return revision, true, nil
}
