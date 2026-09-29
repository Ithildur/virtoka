package store

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/nodeproto"
)

// BackupDeleteCreate selects one verified Backup. Provider identities are
// always derived from its immutable stored manifest.
type BackupDeleteCreate struct {
	ExpectedOwner domain.UserID
	ServerID      domain.ServerID
	BackupID      domain.BackupID
	Actor         domain.PrincipalRef
	RequestID     string
	Idempotency   domain.OperationIdempotency
}

// CreateBackupDeleteIntent locks one Backup before changing its lifecycle.
func (s *Platform) CreateBackupDeleteIntent(ctx context.Context,
	input BackupDeleteCreate) (domain.Operation, bool, error) {
	var operation domain.Operation
	var reused bool
	err := s.Write(ctx, func(tx *PlatformTx) error {
		var err error
		operation, reused, err = tx.createBackupDeleteIntent(ctx, input)
		return err
	})
	return operation, reused, err
}

func (tx *PlatformTx) createBackupDeleteIntent(ctx context.Context,
	input BackupDeleteCreate) (domain.Operation, bool, error) {
	if input.ServerID == "" || input.BackupID == "" || input.RequestID == "" {
		return domain.Operation{}, false, fmt.Errorf("%w: Server, Backup and request identities are required", ErrInvalid)
	}
	backup, err := tx.getBackup(ctx, input.BackupID)
	if err != nil {
		return domain.Operation{}, false, err
	}
	if backup.ServerID != input.ServerID {
		return domain.Operation{}, false, ErrNotFound
	}
	inputRaw, err := json.Marshal(domain.DeleteBackupIntent{BackupID: backup.ID})
	if err != nil {
		return domain.Operation{}, false, err
	}
	_, digest, err := canonicalOperationInput(inputRaw)
	if err != nil {
		return domain.Operation{}, false, err
	}
	if id, existingDigest, found, err := tx.idempotentOperation(ctx, input.Actor.ID, input.Idempotency); err != nil {
		return domain.Operation{}, false, err
	} else if found {
		if existingDigest != digest {
			return domain.Operation{}, false, fmt.Errorf("%w: idempotency key was already used with different input", ErrConflict)
		}
		operation, err := tx.GetOperation(ctx, id)
		return operation, true, err
	}
	if backup.State != domain.BackupStateReady || backup.VerifiedAt == nil ||
		backup.Digest == "" || backup.SizeBytes == 0 || len(backup.Volumes) == 0 {
		return domain.Operation{}, false, fmt.Errorf("%w: Backup is not ready for deletion", ErrConflict)
	}
	repository, err := tx.getBackupRepositoryRevision(ctx, backup.RepositoryRevisionID)
	if err != nil {
		return domain.Operation{}, false, err
	}
	host, providerValue, err := tx.backupExecutionHost(ctx, backup, repository)
	if err != nil {
		return domain.Operation{}, false, err
	}
	var repositoryLifecycle domain.ResourceLifecycle
	if err := tx.rw.QueryRowContext(ctx, `SELECT lifecycle FROM backup_repositories WHERE id = ?`,
		repository.RepositoryID).Scan(&repositoryLifecycle); err != nil {
		return domain.Operation{}, false, err
	}
	if repositoryLifecycle != domain.ResourceLifecycleActive && repositoryLifecycle != domain.ResourceLifecycleRetired {
		return domain.Operation{}, false, fmt.Errorf("%w: Backup Repository is not active", ErrConflict)
	}
	var references bool
	if err := tx.rw.QueryRowContext(ctx, `SELECT EXISTS(
		SELECT 1 FROM operation_locks lock
		WHERE lock.resource_kind = 'backup' AND lock.resource_id = ?
		UNION ALL
		SELECT 1 FROM backups child
		WHERE child.server_id = ? AND child.base_backup_id = ? AND child.state IN ('creating', 'ready', 'deleting')
		UNION ALL
		SELECT 1 FROM node_schedule_revisions plan
		WHERE plan.enabled AND plan.retired_at IS NULL AND plan.payload_json ->> 'base_backup_id' = ?
	)`, backup.ID, backup.ServerID, backup.ID, backup.ID).Scan(&references); err != nil {
		return domain.Operation{}, false, err
	}
	if references {
		return domain.Operation{}, false, fmt.Errorf("%w: Backup is referenced by an Operation, local schedule or dependent Backup", ErrConflict)
	}
	backupResource := domain.ResourceRef{Kind: domain.ResourceKindBackup, ID: string(backup.ID)}
	operation, reused, err := tx.CreateOperation(ctx, domain.OperationCreate{
		ExpectedOwner: input.ExpectedOwner,
		Type:          domain.OperationTypeBackupDelete, Actor: input.Actor, Input: inputRaw,
		IdempotencyInput: inputRaw, BindingGeneration: backup.BindingGeneration,
		Resources: []domain.ResourceRef{
			{Kind: domain.ResourceKindProvider, ID: string(providerValue.ID)},
			{Kind: domain.ResourceKindHost, ID: strconv.FormatInt(int64(host.ID), 10)},
			{Kind: domain.ResourceKindServer, ID: string(backup.ServerID)},
			backupResource,
		},
		Locks:       []domain.OperationLock{{Resource: backupResource, Generation: backup.BindingGeneration}},
		Idempotency: input.Idempotency, RequestID: input.RequestID,
	})
	if err != nil || reused {
		return operation, reused, err
	}
	result, err := tx.rw.ExecContext(ctx, `UPDATE backups SET state = 'deleting'
		WHERE id = ? AND state = 'ready'`, backup.ID)
	if err != nil {
		return domain.Operation{}, false, dbError(err)
	}
	if err := requireChanged(result); err != nil {
		return domain.Operation{}, false, fmt.Errorf("%w: Backup changed before deletion", ErrConflict)
	}
	if err := tx.createBackupRepositorySecret(ctx, operation.ID, backup.RepositoryRevisionID); err != nil {
		return domain.Operation{}, false, err
	}
	return operation, false, nil
}

// PrepareBackupDeleteDispatch derives one exact typed repository manifest.
func (s *Platform) PrepareBackupDeleteDispatch(ctx context.Context,
	operationID domain.OperationID) (OperationDispatch, error) {
	var dispatch OperationDispatch
	err := s.Write(ctx, func(tx *PlatformTx) error {
		var err error
		dispatch, err = tx.prepareBackupDeleteDispatch(ctx, operationID)
		return err
	})
	return dispatch, err
}

func (tx *PlatformTx) prepareBackupDeleteDispatch(ctx context.Context,
	operationID domain.OperationID) (OperationDispatch, error) {
	if dispatch, err := getOperationDispatch(ctx, tx.rw, operationID); err == nil {
		return dispatch, nil
	} else if !errors.Is(err, ErrNotFound) {
		return OperationDispatch{}, err
	}
	operation, err := tx.GetOperation(ctx, operationID)
	if err != nil {
		return OperationDispatch{}, err
	}
	var intent domain.DeleteBackupIntent
	if operation.Type != domain.OperationTypeBackupDelete || operation.State != domain.OperationStateQueued ||
		json.Unmarshal(operation.Input, &intent) != nil || intent.BackupID == "" {
		return OperationDispatch{}, fmt.Errorf("%w: queued Backup delete Operation is required", ErrConflict)
	}
	backup, err := tx.getBackup(ctx, intent.BackupID)
	if err != nil {
		return OperationDispatch{}, err
	}
	if backup.State != domain.BackupStateDeleting || backup.BindingGeneration != operation.BindingGeneration {
		return OperationDispatch{}, fmt.Errorf("%w: Backup deletion facts changed", ErrConflict)
	}
	repository, err := tx.getBackupRepositoryRevision(ctx, backup.RepositoryRevisionID)
	if err != nil {
		return OperationDispatch{}, err
	}
	host, providerValue, err := tx.backupExecutionHost(ctx, backup, repository)
	if err != nil {
		return OperationDispatch{}, err
	}
	var lifecycle domain.ResourceLifecycle
	if err := tx.rw.QueryRowContext(ctx, `SELECT lifecycle FROM backup_repositories WHERE id = ?`,
		repository.RepositoryID).Scan(&lifecycle); err != nil {
		return OperationDispatch{}, err
	}
	if (lifecycle != domain.ResourceLifecycleActive && lifecycle != domain.ResourceLifecycleRetired) ||
		host.Profile.ProviderKind() != providerValue.Kind || host.Lifecycle != domain.HostLifecycleEnrolled ||
		host.Maintenance || host.InstallationID == "" || providerValue.State != domain.ProviderStateActive ||
		!host.Capabilities.Has(domain.CapabilityBackupDelete) ||
		!providerValue.Capabilities.Has(domain.CapabilityBackupDelete) {
		return OperationDispatch{}, fmt.Errorf("%w: Backup Repository Host is not writable", ErrConflict)
	}
	repositoryTarget, err := tx.backupRepositoryTarget(ctx, repository)
	if err != nil {
		return OperationDispatch{}, err
	}
	request := nodeproto.BackupDeleteRequest{
		Operation: nodeproto.OperationMeta{OperationID: operation.ID,
			BindingGeneration: operation.BindingGeneration},
		Profile: host.Profile, BackupID: backup.ID,
		Method: backup.Method, BaseBackupID: backup.BaseBackupID,
		ChainRootID: backup.ChainRootID, ChainDepth: backup.ChainDepth,
		Checkpoint: backup.Checkpoint,
		Repository: repositoryTarget,
		ObjectID:   backup.ObjectID, Digest: backup.Digest, SizeBytes: backup.SizeBytes,
		Consistency: backup.Consistency, Volumes: backup.Volumes,
	}
	digest, err := nodeproto.BackupDeleteInputDigest(request)
	if err != nil {
		return OperationDispatch{}, fmt.Errorf("%w: stored Backup cannot form a delete request", ErrInvalid)
	}
	request.Operation.InputDigest = digest
	payload, err := json.Marshal(request)
	if err != nil || len(payload) > 1<<20 {
		return OperationDispatch{}, fmt.Errorf("encode Backup delete dispatch")
	}
	_, err = tx.rw.ExecContext(ctx, `INSERT INTO operation_dispatches (
		operation_id, host_id, installation_id, protocol, method, payload_json,
		input_digest, state, created_at
	) VALUES (?, ?, ?, ?, ?, ?, ?, 'prepared', ?)`, operation.ID, host.ID,
		host.InstallationID, nodeproto.ProtocolBusinessV1, nodeproto.MethodBackupDelete,
		string(payload), digest, databaseTime(tx.now))
	if err != nil {
		return OperationDispatch{}, dbError(err)
	}
	return getOperationDispatch(ctx, tx.rw, operation.ID)
}

// CompleteBackupDelete preserves the Backup tombstone after the Node proves
// that every object in the exact manifest is absent.
func (s *Platform) CompleteBackupDelete(ctx context.Context,
	dispatch OperationDispatch) (domain.Operation, error) {
	var operation domain.Operation
	err := s.Write(ctx, func(tx *PlatformTx) error {
		current, err := getOperationDispatch(ctx, tx.rw, dispatch.OperationID)
		if err != nil {
			return err
		}
		operation, err = tx.GetOperation(ctx, dispatch.OperationID)
		if err != nil {
			return err
		}
		request, requestErr := nodeproto.DecodePayload[nodeproto.BackupDeleteRequest](current.Payload, 1<<20)
		result, resultErr := nodeproto.DecodePayload[nodeproto.BackupDeleteResult](current.NodeResult, 64<<10)
		if operation.Type != domain.OperationTypeBackupDelete || current.Method != nodeproto.MethodBackupDelete ||
			current.State != OperationDispatchAcknowledged || current.NodeState != domain.OperationStateSucceeded ||
			requestErr != nil || request.ValidateIntent() != nil || resultErr != nil || result.Validate() != nil ||
			result.BackupID != request.BackupID {
			return fmt.Errorf("%w: Backup delete is not ready to complete", ErrConflict)
		}
		changed, err := tx.rw.ExecContext(ctx, `UPDATE backups SET state = 'missing', health = 'missing',
			health_checked_at = ?, deleted_at = ? WHERE id = ? AND state = 'deleting'`,
			databaseTime(tx.now), databaseTime(tx.now), request.BackupID)
		if err != nil {
			return dbError(err)
		}
		if err := requireChanged(changed); err != nil {
			return fmt.Errorf("%w: Backup deletion state changed", ErrConflict)
		}
		if request.Repository.NeedsSecrets() {
			if err := tx.applyInputOperationSecret(ctx, operation,
				domain.OperationSecretBackupRepository); err != nil {
				return err
			}
		}
		operation, err = tx.FinishOperation(ctx, operation.ID, operation.State, OperationFinish{
			State: domain.OperationStateSucceeded, Phase: "provider_succeeded",
			ProviderTaskRef: current.ProviderTaskRef,
		})
		return err
	})
	return operation, err
}

func (tx *PlatformTx) failBackupDelete(ctx context.Context, operationID domain.OperationID) error {
	result, err := tx.rw.ExecContext(ctx, `UPDATE backups SET state = 'ready'
		WHERE id = (SELECT input_json ->> 'backup_id' FROM operations WHERE id = ?)
		  AND state = 'deleting'`, operationID)
	if err != nil {
		return dbError(err)
	}
	return requireChanged(result)
}

func retentionIdempotency(at time.Time, backupID domain.BackupID) domain.OperationIdempotency {
	day := at.UTC().Truncate(24 * time.Hour)
	key := sha256.Sum256([]byte("backup.retention\x00" + string(backupID) + "\x00" + day.Format(time.RFC3339)))
	return domain.OperationIdempotency{
		Method: "backup.retention", ResourceScope: "backup/" + string(backupID),
		KeyHash: key, ExpiresAt: day.Add(32 * 24 * time.Hour),
	}
}
