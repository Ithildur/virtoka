package rpc

import (
	"context"
	"crypto/sha256"
	"encoding/json/v2"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/Ithildur/virtoka/internal/domain"
	nodestate "github.com/Ithildur/virtoka/internal/node/state"
	"github.com/Ithildur/virtoka/internal/nodeproto"
)

type backupDeleteObserver interface {
	ObserveBackupDelete(context.Context, nodeproto.BackupDeleteRequest) (nodeproto.LifecycleObservation, error)
}

func (server *Server) deletionRecovery(operation nodestate.Operation) bool {
	if server.state.Identity().Profile != domain.NodeProfilePVE || operation.ProviderTaskRef != "" {
		return false
	}
	if operation.Method == nodeproto.MethodServerDestroy {
		return true
	}
	if operation.Method != nodeproto.MethodBackupDelete {
		return false
	}
	request, err := nodeproto.DecodePayload[nodeproto.BackupDeleteRequest](operation.Intent, 1<<20)
	return err == nil && request.Repository.Driver == domain.BackupRepositoryProviderStorage && !request.Repository.NeedsSecrets()
}

func (server *Server) probeDeletion(ctx context.Context, operation nodestate.Operation) (nodeproto.DeletionReview, error) {
	var review nodeproto.DeletionReview
	if _, busy := server.operationCalls.Load(operation.ID); busy {
		return review, fmt.Errorf("Node lifecycle worker is active")
	}
	if operation.Method == nodeproto.MethodServerDestroy {
		request, err := lifecycleIntent(operation)
		driver, ok := server.driver.(lifecycleObserver)
		if err != nil || !ok || request.Target.PVE == nil {
			return review, fmt.Errorf("PVE destroy inspection unavailable")
		}
		review.Observation, err = driver.ObserveLifecycle(ctx, request)
		if err != nil {
			return review, err
		}
		review.Scope = "pve_current_storage"
	} else {
		request, err := nodeproto.DecodePayload[nodeproto.BackupDeleteRequest](operation.Intent, 1<<20)
		digest, digestErr := nodeproto.BackupDeleteInputDigest(request)
		driver, ok := server.driver.(backupDeleteObserver)
		if err != nil || digestErr != nil || digest != operation.InputDigest || request.Operation.OperationID != operation.ID || request.Validate() != nil || !ok {
			return review, fmt.Errorf("PVE backup deletion inspection unavailable")
		}
		review.Observation, err = driver.ObserveBackupDelete(ctx, request)
		if err != nil {
			return review, err
		}
		review.ObjectID, review.Storage, review.Scope = request.ObjectID, request.Repository.PVEStorage, "exact_backup_archive"
	}
	observation := &review.Observation
	if !observation.Active && !observation.Pending && observation.Lock == "" {
		if observation.Exists {
			review.Outcome = domain.OperationStateFailed
		} else if len(observation.RemainingVolumes) == 0 {
			review.Outcome = domain.OperationStateSucceeded
		}
	}
	slices.Sort(observation.RemainingVolumes)
	slices.SortFunc(observation.Tasks, func(a, b nodeproto.LifecycleTask) int { return strings.Compare(a.Reference, b.Reference) })
	raw, err := json.Marshal(struct {
		InputDigest string                   `json:"input_digest"`
		Review      nodeproto.DeletionReview `json:"review"`
	}{operation.InputDigest, review})
	if err != nil {
		return review, err
	}
	review.EvidenceDigest = fmt.Sprintf("sha256:%x", sha256.Sum256(raw))
	review.CapturedAt = time.Now().UTC()
	return review, nil
}

// reconcileDeletion proposes an outcome first. Only a persisted confirmation of
// identical evidence can resolve the journal; this never reissues a delete.
func (server *Server) reconcileDeletion(ctx context.Context, operation nodestate.Operation) {
	if operation.Phase == "deletion_confirmation_required" && operation.Deletion != nil {
		return
	}
	review, err := server.probeDeletion(ctx, operation)
	if err != nil {
		_, persistErr := server.state.RecordDeletionReview(operation.ID, nil)
		server.logOperationPersistenceError(operation, operation.State, "deletion_probe_unavailable", persistErr)
		server.recordReconcileError(operation, "deletion_probe_unavailable", err)
		return
	}
	if operation.Phase == "deletion_confirmation_pending" && operation.Deletion != nil &&
		operation.Deletion.EvidenceDigest == review.EvidenceDigest && review.Outcome != "" {
		if review.Outcome == domain.OperationStateSucceeded && operation.Method == nodeproto.MethodBackupDelete {
			request, _ := nodeproto.DecodePayload[nodeproto.BackupDeleteRequest](operation.Intent, 1<<20)
			server.storeBackupDeleteResult(operation, nodeproto.BackupDeleteResult{BackupID: request.BackupID, Deleted: true})
		} else {
			code := ""
			if review.Outcome == domain.OperationStateFailed {
				code = "deletion_incomplete_confirmed"
			}
			server.persistOperationOutcome(operation, review.Outcome, "deletion_confirmed", code)
		}
		return
	}
	_, err = server.state.RecordDeletionReview(operation.ID, &review)
	server.logOperationPersistenceError(operation, operation.State, "deletion_probe_complete", err)
}

func (server *Server) inspectDeletion(operation nodestate.Operation, request nodeproto.OperationInspectRequest, resolve bool) (any, *nodeproto.Error) {
	if operation.State.Terminal() && resolve {
		return operationStatus(operation), nil
	}
	review := operation.Deletion
	if review == nil || review.EvidenceDigest == "" {
		return nil, &nodeproto.Error{Code: "provider_unavailable", Message: "Automatic deletion inspection has not completed", Retryable: true}
	}
	if !resolve {
		return nodeproto.OperationInspection{Operation: operationStatus(operation), Observation: review.Observation, Deletion: review}, nil
	}
	if operation.State != domain.OperationStateUncertain || review.Outcome == "" || request.EvidenceDigest != review.EvidenceDigest {
		return nil, &nodeproto.Error{Code: "config_changed", Message: "Deletion evidence changed; inspect the current result"}
	}
	runtime, done, started := server.beginOperationWork(operation.ID)
	if !started {
		return nil, &nodeproto.Error{Code: "operation_conflict", Message: "Deletion inspection is still active", Retryable: true}
	}
	confirmed, err := server.state.ConfirmDeletionReview(operation.ID, request.EvidenceDigest)
	if err != nil {
		done()
		return nil, internalFailure()
	}
	go func() {
		defer done()
		ctx, cancel := context.WithTimeout(runtime, 30*time.Minute)
		defer cancel()
		server.reconcileDeletion(ctx, confirmed)
	}()
	return operationStatus(confirmed), nil
}
