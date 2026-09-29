package store

import (
	"context"
	"encoding/json/v2"
	"fmt"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/nodeproto"
)

func validateVolumeRetention(dispatch OperationDispatch, status nodeproto.OperationStatus) ([]byte, error) {
	if dispatch.Method != nodeproto.MethodServerVolumeChange || status.State != domain.OperationStateFailed ||
		status.Phase != "volume_retained" || status.ErrorCode != "volume_retained" || status.RetainedVolume == nil || len(status.Result) != 0 {
		return nil, fmt.Errorf("%w: retained Volume result is invalid", ErrConflict)
	}
	request, err := nodeproto.DecodePayload[nodeproto.ServerVolumeChangeRequest](dispatch.Payload, 1<<20)
	review := status.RetainedVolume
	digest, digestErr := review.Digest(dispatch.InputDigest)
	if err != nil || !review.Matches(request) || digestErr != nil || digest != review.EvidenceDigest {
		return nil, fmt.Errorf("%w: retained Volume evidence differs from dispatch", ErrConflict)
	}
	raw, err := json.Marshal(review)
	if err != nil {
		return nil, err
	}
	return canonicalJSON(raw, 64<<10)
}

// retainUnattachedVolume commits the existing object before releasing its
// execution lock. Capacity remains owned by the same Volume and Server.
func (tx *PlatformTx) retainUnattachedVolume(ctx context.Context, operation domain.Operation, dispatch OperationDispatch, review nodeproto.VolumeRetention) error {
	request, err := nodeproto.DecodePayload[nodeproto.ServerVolumeChangeRequest](dispatch.Payload, 1<<20)
	if err != nil || !review.Matches(request) {
		return fmt.Errorf("%w: retained Volume request differs", ErrConflict)
	}
	binding, err := tx.CurrentBinding(ctx, request.Target.ServerID)
	if err != nil {
		return err
	}
	if binding.Native == nil || binding.HostID != dispatch.HostID || binding.Generation != operation.BindingGeneration || binding.IncarnationID != request.Target.IncarnationID {
		return fmt.Errorf("%w: retained Volume Binding changed", ErrConflict)
	}
	state, err := tx.nativeConfigState(ctx, binding.ServerID)
	if err != nil {
		return err
	}
	if state.CommittedProviderRev != review.ConfigurationDigest {
		return fmt.Errorf("%w: Native configuration changed", ErrConflict)
	}
	if _, exists := nativeDiskAttachment(state.Committed.Config, request.VolumeID); exists {
		return fmt.Errorf("%w: Volume is attached", ErrConflict)
	}
	volume, err := tx.getVolume(ctx, request.VolumeID)
	if err != nil {
		return err
	}
	if volume.ServerID != binding.ServerID || volume.ObjectPath != request.ObjectID || volume.Storage != request.Storage ||
		volume.SizeBytes != request.SizeBytes || volume.DeviceIndex != request.DeviceIndex || volume.Role != "data" {
		return fmt.Errorf("%w: retained Volume ownership changed", ErrConflict)
	}
	if request.Change == domain.VolumeCreateAttach {
		if _, err := tx.ActivateVolume(ctx, operation.ID, volume.ID, request.ObjectID, binding.Generation); err != nil {
			return err
		}
		if _, err := tx.rw.ExecContext(ctx, `UPDATE volumes SET lifecycle = 'detached', updated_at = ? WHERE id = ?`, databaseTime(tx.now), volume.ID); err != nil {
			return dbError(err)
		}
	} else if volume.Lifecycle != domain.VolumeLifecycleDetached || volume.BindingGeneration != binding.Generation {
		return fmt.Errorf("%w: retained Volume is not detached", ErrConflict)
	}
	if err := tx.updateNativeVolumeFacts(ctx, volume.ID, review.Object); err != nil {
		return err
	}
	// The administrator ends this attempt retaining the object. Its original
	// pending create/delete target must not silently run on the next start.
	_, err = tx.rw.ExecContext(ctx, `UPDATE native_hardware_changes SET superseded_at = ?
		WHERE id IN (SELECT change_id FROM native_hardware_steps WHERE operation_id = ?)
		AND applied_at IS NULL AND superseded_at IS NULL`, databaseTime(tx.now), operation.ID)
	return dbError(err)
}
