package store

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/Ithildur/virtoka/internal/domain"
)

// ResolveImageCopyDependency keeps a queued Server operation behind the lazy
// Host pull that owns its selected ImageCopy.
func (s *Platform) ResolveImageCopyDependency(ctx context.Context,
	operationID domain.OperationID, refresh func(context.Context, string) error) (domain.Operation, bool, error) {
	if refresh == nil {
		return s.resolveImageCopy(ctx, operationID, nil, nil)
	}
	var subscription string
	operation, ready, err := s.resolveImageCopy(ctx, operationID, &subscription, nil)
	if err != nil || subscription == "" {
		return operation, ready, err
	}
	// Catalog synchronization performs network I/O and commits its own transaction.
	refreshErr := refresh(ctx, subscription)
	return s.resolveImageCopy(ctx, operationID, nil, refreshErr)
}

func (s *Platform) resolveImageCopy(ctx context.Context, operationID domain.OperationID,
	refresh *string, refreshErr error) (domain.Operation, bool, error) {
	var operation domain.Operation
	ready := false
	err := s.Write(ctx, func(tx *PlatformTx) error {
		var err error
		operation, err = tx.GetOperation(ctx, operationID)
		if err != nil {
			return err
		}
		if operation.State.Terminal() {
			return nil
		}
		if operation.State != domain.OperationStateQueued {
			return fmt.Errorf("%w: image dependency parent is no longer queued", ErrConflict)
		}
		copyID, required, err := tx.operationImageCopyID(ctx, operation)
		if err != nil || !required {
			ready = !required
			return err
		}
		var copyState string
		var imageOperationID domain.OperationID
		if err := tx.rw.QueryRowContext(ctx, `SELECT state, operation_id FROM image_copies
			WHERE id = ?`, copyID).Scan(&copyState, &imageOperationID); err != nil {
			return err
		}
		if copyState == "ready" {
			ready = true
			return nil
		}
		imageOperation, err := tx.GetOperation(ctx, imageOperationID)
		if err != nil {
			return err
		}
		if copyState == "staging" && !imageOperation.State.Terminal() {
			return nil
		}
		code := "image_copy_failed"
		if copyState == "failed" && imageOperation.State == domain.OperationStateFailed &&
			imageOperation.ErrorCode == "image_source_not_found" &&
			(operation.Type == domain.OperationTypeServerProvision || operation.Type == domain.OperationTypeServerReinstall) {
			code, err = tx.replaceMissingImage(ctx, operation, copyID, refresh, refreshErr)
			if err != nil || code == "" {
				return err
			}
		}
		if imageOperation.State == domain.OperationStateSucceeded {
			code = "image_copy_invalid"
		}
		operation, err = tx.failImageCopyParent(ctx, operation, code)
		return err
	})
	return operation, ready, err
}

// replaceMissingImage keeps the original import and request as evidence. A
// replacement is eligible only while the volume still refers to the initially
// selected revision, which also bounds recovery to one change across restarts.
func (tx *PlatformTx) replaceMissingImage(ctx context.Context, parent domain.Operation, copyID string,
	refresh *string, refreshErr error) (string, error) {
	initial, err := operationSingleResource(parent, domain.ResourceKindImageRevision)
	if err != nil {
		return "", err
	}
	var old, current domain.ImageRevisionID
	var subscription string
	var compatible bool
	var storage domain.StorageRef
	err = tx.rw.QueryRowContext(ctx, `SELECT old.id, COALESCE(current.id, ''),
		CASE WHEN image.enabled AND image.lifecycle = 'active' THEN COALESCE(image.subscription_id, '') ELSE '' END,
		COALESCE(current.retired_at IS NULL AND current.format = old.format AND current.contract_json = old.contract_json, FALSE),
		COALESCE(copy.storage_pool_id, ''), COALESCE(copy.storage_location_id, '')
		FROM image_copies copy JOIN image_revisions old ON old.id = copy.revision_id
		JOIN catalog_images image ON image.id = old.image_id
		LEFT JOIN image_revisions current ON current.id = image.current_revision_id AND current.image_id = old.image_id
		WHERE copy.id = ? FOR SHARE OF image`, copyID).Scan(&old, &current, &subscription, &compatible,
		&storage.PoolID, &storage.LocationID)
	if err != nil {
		return "", err
	}
	if subscription == "" {
		return "image_copy_failed", nil
	}
	if string(old) != initial {
		return "image_source_not_found", nil
	}
	if current == old || current == "" {
		if refresh != nil {
			*refresh = subscription
			return "", nil
		}
		if refreshErr != nil {
			return "image_catalog_refresh_failed", nil
		}
		return "image_source_not_found", nil
	}
	if !compatible {
		return "image_revision_incompatible", nil
	}
	binding, err := tx.getBindingIntent(ctx, parent.ID)
	if err != nil {
		return "", err
	}
	copy, err := tx.ensureImageCopy(ctx, parent, current, storage, binding.ProviderID, binding.HostID)
	if err != nil {
		return "", err
	}
	result, err := tx.rw.ExecContext(ctx, `UPDATE volume_image_refs ref SET image_copy_id = ?
		FROM volumes volume WHERE ref.volume_id = volume.id AND volume.operation_id = ?
		AND volume.role = 'system' AND volume.lifecycle = 'reserved' AND ref.image_copy_id = ?`,
		copy.ID, parent.ID, copyID)
	if err != nil {
		return "", err
	}
	if err := requireChanged(result); err != nil {
		return "", err
	}
	detail, err := json.Marshal(map[string]domain.ImageRevisionID{"from_revision": old, "to_revision": current})
	if err != nil {
		return "", err
	}
	return "", tx.AppendOperationStep(ctx, parent.ID, "image_copy_replaced", "resolved", detail)
}

func (tx *PlatformTx) operationImageCopyID(ctx context.Context,
	operation domain.Operation) (string, bool, error) {
	var query string
	switch operation.Type {
	case domain.OperationTypeServerProvision, domain.OperationTypeServerReinstall:
		query = `SELECT ref.image_copy_id FROM volumes volume
			JOIN volume_image_refs ref ON ref.volume_id = volume.id
			WHERE volume.operation_id = ? AND volume.role = 'system' AND volume.lifecycle = 'reserved'`
	case domain.OperationTypeServerRescueEnter:
		query = `SELECT image_copy_id FROM rescue_sessions
			WHERE enter_operation_id = ? AND state = 'entering'`
	case domain.OperationTypeServerMediaMount:
		query = `SELECT image_copy_id FROM server_media_assignments
			WHERE mount_operation_id = ? AND state = 'mounting'`
	default:
		return "", false, nil
	}
	var copyID string
	if err := tx.rw.QueryRowContext(ctx, query, operation.ID).Scan(&copyID); err != nil {
		return "", true, err
	}
	if copyID == "" {
		return "", true, fmt.Errorf("stored image dependency is invalid")
	}
	return copyID, true, nil
}

func (tx *PlatformTx) failImageCopyParent(ctx context.Context, operation domain.Operation,
	code string) (domain.Operation, error) {
	switch operation.Type {
	case domain.OperationTypeServerProvision:
		if err := tx.releaseProvisioningWithoutBackend(ctx, operation.ID, code); err != nil {
			return domain.Operation{}, err
		}
	case domain.OperationTypeServerReinstall:
		if err := tx.releaseRejectedReinstall(ctx, operation.ID); err != nil {
			return domain.Operation{}, err
		}
	case domain.OperationTypeServerRescueEnter:
		if err := tx.releaseFailedRescue(ctx, operation); err != nil {
			return domain.Operation{}, err
		}
	case domain.OperationTypeServerMediaMount:
		if err := tx.releaseResourceMutation(ctx, operation); err != nil {
			return domain.Operation{}, err
		}
	default:
		return domain.Operation{}, fmt.Errorf("%w: Operation has no image dependency", ErrInvalid)
	}
	detail, err := json.Marshal(map[string]string{"error_code": code})
	if err != nil {
		return domain.Operation{}, err
	}
	if err := tx.AppendOperationStep(ctx, operation.ID, "image_copy", "failed", detail); err != nil {
		return domain.Operation{}, err
	}
	return tx.FinishOperation(ctx, operation.ID, domain.OperationStateQueued, OperationFinish{
		State: domain.OperationStateFailed, Phase: "image_copy_failed", ErrorCode: code,
	})
}
