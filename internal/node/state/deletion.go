package state

import (
	"fmt"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/nodeproto"
)

// RecordDeletionReview persists automatic evidence separately from a successful
// provider result. A changed or unavailable observation invalidates approval.
func (store *Store) RecordDeletionReview(id domain.OperationID, review *nodeproto.DeletionReview) (Operation, error) {
	store.mu.Lock()
	defer store.mu.Unlock()
	operation, exists := store.journal[id]
	if !exists || operation.State != domain.OperationStateUncertain ||
		(operation.Method != nodeproto.MethodServerDestroy && operation.Method != nodeproto.MethodBackupDelete) {
		return Operation{}, ErrConflict
	}
	operation.Deletion = review
	operation.Phase = "deletion_probe_unavailable"
	if review != nil {
		if !validDigest(review.EvidenceDigest) || review.CapturedAt.IsZero() ||
			(review.Outcome != "" && review.Outcome != domain.OperationStateSucceeded && review.Outcome != domain.OperationStateFailed) {
			return Operation{}, fmt.Errorf("invalid deletion evidence")
		}
		operation.Phase = "deletion_probe_blocked"
		if review.Outcome != "" {
			operation.Phase = "deletion_confirmation_required"
		}
	}
	operation.ErrorCode = operation.Phase
	operation.UpdatedAt = store.now().UTC()
	operation = cloneOperation(operation)
	if err := store.writeEnvelope(store.operationPath(id), operation); err != nil {
		return Operation{}, err
	}
	store.journal[id] = operation
	return cloneOperation(operation), nil
}

// ConfirmDeletionReview binds approval to the currently persisted proposal.
func (store *Store) ConfirmDeletionReview(id domain.OperationID, digest string) (Operation, error) {
	store.mu.Lock()
	defer store.mu.Unlock()
	operation, exists := store.journal[id]
	if !exists || operation.State != domain.OperationStateUncertain || operation.Deletion == nil ||
		operation.Deletion.Outcome == "" || operation.Deletion.EvidenceDigest != digest ||
		(operation.Phase != "deletion_confirmation_required" && operation.Phase != "deletion_confirmation_pending") {
		return Operation{}, ErrConflict
	}
	operation.Phase = "deletion_confirmation_pending"
	operation.UpdatedAt = store.now().UTC()
	if err := store.writeEnvelope(store.operationPath(id), operation); err != nil {
		return Operation{}, err
	}
	store.journal[id] = operation
	return cloneOperation(operation), nil
}
