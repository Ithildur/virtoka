package state

import (
	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/nodeproto"
)

// RetainVolume atomically ends an uncertain operation with durable retained
// resource evidence. The journal still reports the original operation failed.
func (store *Store) RetainVolume(id domain.OperationID, review nodeproto.VolumeRetention) (Operation, error) {
	store.mu.Lock()
	defer store.mu.Unlock()
	operation, exists := store.journal[id]
	if !exists || operation.Method != nodeproto.MethodServerVolumeChange || operation.State != domain.OperationStateUncertain {
		return Operation{}, ErrConflict
	}
	request, err := nodeproto.DecodePayload[nodeproto.ServerVolumeChangeRequest](operation.Intent, 1<<20)
	digest, digestErr := review.Digest(operation.InputDigest)
	if err != nil || digestErr != nil || digest != review.EvidenceDigest || !review.Matches(request) {
		return Operation{}, ErrConflict
	}
	operation.State, operation.Phase, operation.ErrorCode = domain.OperationStateFailed, "volume_retained", "volume_retained"
	operation.RetainedVolume, operation.UpdatedAt = &review, store.now().UTC()
	if err := store.writeEnvelope(store.operationPath(id), operation); err != nil {
		return Operation{}, err
	}
	store.journal[id] = operation
	return cloneOperation(operation), nil
}
