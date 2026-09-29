package store

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/Ithildur/virtoka/internal/domain"
)

// resolveCachedImage keeps a subscription selection attached to its stable image.
// A verified cache remains usable until the scheduled replacement succeeds.
// Custom image selections continue to address exact content.
func resolveCachedImage(ctx context.Context, reader sqlReadWriter, revisionID domain.ImageRevisionID,
	storage domain.StorageRef) (domain.ImageRevisionID, error) {
	var enabled bool
	var selected sql.NullString
	if err := reader.QueryRowContext(ctx, `SELECT image.enabled AND image.lifecycle = 'active',
		CASE WHEN image.subscription_id IS NULL THEN revision.id
		     ELSE COALESCE(cached.revision_id, image.current_revision_id) END
		FROM image_revisions revision JOIN catalog_images image ON image.id = revision.image_id
		`+cachedInstallationImage+` WHERE revision.id = ? FOR SHARE OF image`,
		nullStoragePoolID(storage.PoolID), nullStorageLocationID(storage.LocationID), revisionID).Scan(&enabled, &selected); err != nil {
		if errorsIsNoRows(err) {
			return "", ErrNotFound
		}
		return "", dbError(err)
	}
	if !enabled || !selected.Valid {
		return "", fmt.Errorf("%w: image is not offered", ErrConflict)
	}
	return domain.ImageRevisionID(selected.String), nil
}

const cachedInstallationImage = `LEFT JOIN LATERAL (
	SELECT copy.revision_id FROM image_copies copy
	JOIN image_revisions r ON r.id = copy.revision_id
	WHERE r.image_id = image.id AND copy.state = 'ready'
	  AND copy.storage_pool_id IS NOT DISTINCT FROM ?
	  AND copy.storage_location_id IS NOT DISTINCT FROM ?
	ORDER BY (copy.revision_id = image.current_revision_id) DESC, copy.verified_at DESC, copy.id DESC LIMIT 1
) cached ON image.subscription_id IS NOT NULL`

// The signed current revision wins, followed by the most recently verified copy on this storage.
const preferredReadyImageCopy = `NOT EXISTS (SELECT 1 FROM image_copies newer
	JOIN image_revisions other ON other.id = newer.revision_id
	WHERE other.image_id = image.id AND newer.state = 'ready'
	  AND newer.storage_pool_id IS NOT DISTINCT FROM copy.storage_pool_id
	  AND newer.storage_location_id IS NOT DISTINCT FROM copy.storage_location_id
	  AND (newer.revision_id IS NOT DISTINCT FROM image.current_revision_id, newer.verified_at, newer.id)
	    > (copy.revision_id IS NOT DISTINCT FROM image.current_revision_id, copy.verified_at, copy.id))`

// RefreshImageCaches schedules one check per existing subscription cache each UTC
// week. The Panel owns the schedule; Nodes only execute durable image operations.
func (s *Platform) RefreshImageCaches(ctx context.Context) error {
	now := time.Now().UTC()
	week := now.Truncate(24*time.Hour).AddDate(0, 0, -(int(now.Weekday())+6)%7)
	rows, err := s.db.QueryContext(ctx, `SELECT copy.id FROM image_copies copy
		JOIN image_revisions revision ON revision.id = copy.revision_id
		JOIN catalog_images image ON image.id = revision.image_id
		WHERE image.subscription_id IS NOT NULL AND image.enabled AND image.lifecycle = 'active' AND image.current_revision_id IS NOT NULL
		  AND copy.state = 'ready' AND COALESCE(copy.checked_at, copy.verified_at) < ?
		  AND `+preferredReadyImageCopy+`
		ORDER BY copy.id`, databaseTime(week))
	if err != nil {
		return err
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return err
		}
		ids = append(ids, id)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return err
	}
	var failures []error
	for _, id := range ids {
		if err := s.refreshImageCache(ctx, id, week); err != nil {
			failures = append(failures, fmt.Errorf("refresh image cache %s: %w", id, err))
		}
	}
	return errors.Join(failures...)
}

func (s *Platform) refreshImageCache(ctx context.Context, copyID string, week time.Time) error {
	return s.Write(ctx, func(tx *PlatformTx) error {
		var cached, current domain.ImageRevisionID
		var pool, location sql.NullString
		var checked time.Time
		err := tx.rw.QueryRowContext(ctx, `SELECT copy.revision_id, image.current_revision_id,
			copy.storage_pool_id, copy.storage_location_id, COALESCE(copy.checked_at, copy.verified_at)
			FROM image_copies copy JOIN image_revisions revision ON revision.id = copy.revision_id
			JOIN catalog_images image ON image.id = revision.image_id
			WHERE copy.id = ? AND copy.state = 'ready' AND image.current_revision_id IS NOT NULL
			  AND image.enabled AND image.lifecycle = 'active' FOR SHARE OF image FOR UPDATE OF copy`, copyID).Scan(&cached, &current, &pool, &location, &checked)
		if errorsIsNoRows(err) || err == nil && !checked.Before(week) {
			return nil
		}
		if err != nil {
			return err
		}
		storage, err := scannedStorageRef(pool, location)
		if err != nil {
			return err
		}
		if cached != current {
			requestID := "image-cache:" + copyID + ":" + week.Format("2006-01-02")
			_, err := tx.createImageCopyIntent(ctx, ImageCopyCreate{
				RevisionID: current, Storage: storage,
				Actor:     domain.PrincipalRef{Kind: domain.PrincipalKindSystem, ID: "image-cache"},
				RequestID: requestID,
				Idempotency: domain.OperationIdempotency{Method: "POST", ResourceScope: "/internal/image-caches/" + copyID,
					KeyHash: sha256.Sum256([]byte(requestID)), ExpiresAt: week.AddDate(0, 0, 7)},
			}, nil)
			if err != nil {
				return err
			}
		}
		_, err = tx.rw.ExecContext(ctx, `UPDATE image_copies SET checked_at = ? WHERE id = ?`, databaseTime(tx.now), copyID)
		return dbError(err)
	})
}

// Only a verified current copy on the same storage supersedes a still-offered image.
const unusedImageCaches = ` FROM image_copies old
	JOIN image_revisions revision ON revision.id = old.revision_id
	JOIN catalog_images image ON image.id = revision.image_id
	JOIN operation_resources owner ON owner.operation_id = old.operation_id AND owner.resource_kind = 'host'
	JOIN hosts host ON host.id::text = owner.resource_id AND host.lifecycle = 'enrolled' AND NOT host.maintenance
	WHERE image.subscription_id IS NOT NULL AND old.state = 'ready'
	  AND NOT EXISTS (SELECT 1 FROM server_media_assignments WHERE active_image_copy_id = old.id)
	  AND NOT EXISTS (SELECT 1 FROM rescue_sessions WHERE active_image_copy_id = old.id)
	  AND NOT EXISTS (SELECT 1 FROM native_hardware_changes WHERE image_copy_id = old.id)
	  AND NOT EXISTS (SELECT 1 FROM operations rejected
	    WHERE rejected.type = 'image.delete' AND rejected.state = 'failed' AND rejected.phase = 'node_rejected'
	      AND rejected.input_json ->> 'copy_id' = old.id AND rejected.error_code NOT IN ('provider_busy', 'provider_unavailable'))
	  AND (NOT image.enabled OR image.lifecycle = 'retired' OR
	    (old.revision_id <> image.current_revision_id AND EXISTS (
	      SELECT 1 FROM image_copies replacement
	      WHERE replacement.revision_id = image.current_revision_id AND replacement.state = 'ready'
	        AND replacement.storage_pool_id IS NOT DISTINCT FROM old.storage_pool_id
	        AND replacement.storage_location_id IS NOT DISTINCT FROM old.storage_location_id)))`

// PruneImageCaches schedules deletion of unreferenced withdrawn, disabled or superseded copies.
func (s *Platform) PruneImageCaches(ctx context.Context) error {
	rows, err := s.db.QueryContext(ctx, "SELECT old.id"+unusedImageCaches+" ORDER BY old.id")
	if err != nil {
		return err
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return err
		}
		ids = append(ids, id)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return err
	}
	var failures []error
	for _, id := range ids {
		err := s.Write(ctx, func(tx *PlatformTx) error {
			var imageID string
			if err := tx.rw.QueryRowContext(ctx, `SELECT image.id FROM image_copies copy
				JOIN image_revisions revision ON revision.id = copy.revision_id
				JOIN catalog_images image ON image.id = revision.image_id
				WHERE copy.id = ? FOR UPDATE OF image`, id).Scan(&imageID); err != nil {
				if errorsIsNoRows(err) {
					return nil
				}
				return err
			}
			// A new catalog, an enable change or a manual deletion can change eligibility.
			var unused bool
			if err := tx.rw.QueryRowContext(ctx, "SELECT EXISTS (SELECT 1"+unusedImageCaches+" AND old.id = ?)", id).Scan(&unused); err != nil {
				return err
			}
			if !unused {
				return nil
			}
			requestID := "image-cache:prune:" + id + ":" + tx.now.Format(time.RFC3339Nano)
			_, err := tx.createImageDeleteIntent(ctx, ImageDeleteCreate{CopyID: id,
				Actor: domain.PrincipalRef{Kind: domain.PrincipalKindSystem, ID: "image-cache"}, RequestID: requestID,
				Idempotency: domain.OperationIdempotency{Method: "DELETE", ResourceScope: "/internal/image-caches/" + id,
					KeyHash: sha256.Sum256([]byte(requestID)), ExpiresAt: tx.now.AddDate(0, 0, 7)}})
			return err
		})
		// A clone or another storage operation may still own the cache. The
		// next pass retries deletion after that operation releases its locks.
		if err != nil && !errors.Is(err, ErrConflict) && !errors.Is(err, ErrNotFound) {
			failures = append(failures, fmt.Errorf("prune image cache %s: %w", id, err))
		}
	}
	return errors.Join(failures...)
}
