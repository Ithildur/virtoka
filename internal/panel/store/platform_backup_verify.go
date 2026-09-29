package store

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strconv"
	"time"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/nodeproto"
)

type backupHealthCandidate struct {
	backupID      domain.BackupID
	serverID      domain.ServerID
	generation    uint64
	providerID    domain.ProviderID
	hostID        domain.HostID
	repositoryID  domain.BackupRepositoryRevisionID
	intervalHours uint32
}

// ScheduleBackupHealthChecks creates at most one read-only verification
// Operation for each due ready Backup. Repository outages do not change the
// previous health fact; only a completed Node observation does.
func (s *Platform) ScheduleBackupHealthChecks(ctx context.Context,
	at time.Time, remaining int) error {
	if at.IsZero() || remaining < 1 || remaining > 500 {
		return fmt.Errorf("%w: Backup health scheduler input is invalid", ErrInvalid)
	}
	return s.Write(ctx, func(tx *PlatformTx) error {
		candidates, err := tx.backupHealthCandidates(ctx, at)
		if err != nil {
			return err
		}
		for _, candidate := range candidates {
			repository, err := tx.getBackupRepositoryRevision(ctx, candidate.repositoryID)
			if err == nil {
				err = tx.requireBackupRepositoryHost(ctx, repository, candidate.hostID)
			}
			if errors.Is(err, ErrNotFound) || errors.Is(err, ErrConflict) {
				continue
			}
			if err != nil {
				return err
			}
			interval := time.Duration(candidate.intervalHours) * time.Hour
			slot := at.UTC().Truncate(interval)
			intent := domain.VerifyBackupIntent{BackupID: candidate.backupID}
			raw, err := json.Marshal(intent)
			if err != nil {
				return err
			}
			key := sha256.Sum256([]byte("backup.health\x00" + string(candidate.backupID) + "\x00" +
				slot.Format(time.RFC3339Nano)))
			backupResource := domain.ResourceRef{Kind: domain.ResourceKindBackup, ID: string(candidate.backupID)}
			operation, reused, err := tx.CreateOperation(ctx, domain.OperationCreate{
				Type:  domain.OperationTypeBackupVerify,
				Actor: domain.PrincipalRef{Kind: domain.PrincipalKindSystem, ID: "backup-health"},
				Input: raw, BindingGeneration: candidate.generation,
				Resources: []domain.ResourceRef{
					{Kind: domain.ResourceKindProvider, ID: string(candidate.providerID)},
					{Kind: domain.ResourceKindHost, ID: strconv.FormatInt(int64(candidate.hostID), 10)},
					{Kind: domain.ResourceKindServer, ID: string(candidate.serverID)}, backupResource,
				},
				Locks: []domain.OperationLock{{Resource: backupResource, Generation: candidate.generation}},
				Idempotency: domain.OperationIdempotency{Method: "backup.health",
					ResourceScope: "backup/" + string(candidate.backupID), KeyHash: key,
					ExpiresAt: slot.Add(2 * interval)},
				RequestID: "scheduler:backup-health:" + string(candidate.backupID) + ":" +
					slot.Format(time.RFC3339Nano),
			})
			if err != nil {
				if errors.Is(err, ErrConflict) {
					continue
				}
				return err
			}
			if reused {
				continue
			}
			if err := tx.createBackupRepositorySecret(ctx, operation.ID, candidate.repositoryID); err != nil {
				return err
			}
			remaining--
			if remaining == 0 {
				break
			}
		}
		return nil
	})
}

func (tx *PlatformTx) backupHealthCandidates(ctx context.Context,
	at time.Time) ([]backupHealthCandidate, error) {
	rows, err := tx.rw.QueryContext(ctx, `SELECT backup.id, backup.server_id,
		backup.binding_generation, host.provider_id, host.id, repository_revision.id, schedule.hours
		FROM backups backup
		JOIN backup_repository_revisions repository_revision
		  ON repository_revision.id = backup.repository_revision_id
		JOIN backup_repositories repository ON repository.id = repository_revision.repository_id
		 AND repository.lifecycle IN ('active', 'retired')
		JOIN server_bindings binding ON binding.server_id = backup.server_id
		 AND binding.generation = backup.binding_generation
		JOIN hosts host ON host.id = binding.host_id
		 AND host.lifecycle = 'enrolled' AND host.maintenance = FALSE AND host.installation_id <> ''
		JOIN providers provider ON provider.id = host.provider_id AND provider.state = 'active'
		JOIN servers server ON server.id = backup.server_id AND server.lifecycle = 'active'
		 AND server.administrative_state <> 'held'
		JOIN server_backup_plan_assignments assignment ON assignment.server_id = server.id
		 AND assignment.effective_from <= ?
		 AND (assignment.effective_until IS NULL OR assignment.effective_until > ?)
		JOIN backup_plan_revisions plan_revision ON plan_revision.id = assignment.backup_plan_revision_id
		CROSS JOIN LATERAL (SELECT (plan_revision.policy_json::jsonb #>> '{schedule,health_check_interval_hours}')::integer AS hours) schedule
		WHERE backup.state = 'ready' AND schedule.hours > 0
		  AND COALESCE(backup.health_checked_at, backup.verified_at, backup.created_at) + schedule.hours * interval '1 hour' <= ?
		  AND NOT EXISTS (SELECT 1 FROM operation_locks lock
		    WHERE lock.resource_kind = 'backup' AND lock.resource_id = backup.id)
		ORDER BY COALESCE(backup.health_checked_at, backup.verified_at, backup.created_at), backup.id`,
		databaseTime(at), databaseTime(at), databaseTime(at))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var items []backupHealthCandidate
	for rows.Next() {
		var item backupHealthCandidate
		if err := rows.Scan(&item.backupID, &item.serverID, &item.generation, &item.providerID,
			&item.hostID, &item.repositoryID, &item.intervalHours); err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return items, rows.Err()
}

// PrepareBackupVerifyDispatch binds a health check to one exact immutable
// manifest and its pinned repository revision.
func (s *Platform) PrepareBackupVerifyDispatch(ctx context.Context,
	operationID domain.OperationID) (OperationDispatch, error) {
	var dispatch OperationDispatch
	err := s.Write(ctx, func(tx *PlatformTx) error {
		var err error
		dispatch, err = tx.prepareBackupVerifyDispatch(ctx, operationID)
		return err
	})
	return dispatch, err
}

func (tx *PlatformTx) prepareBackupVerifyDispatch(ctx context.Context,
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
	if operation.Type != domain.OperationTypeBackupVerify || operation.State != domain.OperationStateQueued {
		return OperationDispatch{}, fmt.Errorf("%w: queued Backup verify Operation is required", ErrConflict)
	}
	var intent domain.VerifyBackupIntent
	if json.Unmarshal(operation.Input, &intent) != nil || intent.BackupID == "" {
		return OperationDispatch{}, fmt.Errorf("%w: Backup verify intent is invalid", ErrInvalid)
	}
	backup, err := tx.getBackup(ctx, intent.BackupID)
	if err != nil {
		return OperationDispatch{}, err
	}
	if backup.State != domain.BackupStateReady || backup.BindingGeneration != operation.BindingGeneration {
		return OperationDispatch{}, fmt.Errorf("%w: Backup is not ready for verification", ErrConflict)
	}
	repository, err := tx.getBackupRepositoryRevision(ctx, backup.RepositoryRevisionID)
	if err != nil {
		return OperationDispatch{}, err
	}
	host, provider, err := tx.backupExecutionHost(ctx, backup, repository)
	if err != nil {
		return OperationDispatch{}, err
	}
	if host.Lifecycle != domain.HostLifecycleEnrolled || host.Maintenance || host.InstallationID == "" ||
		provider.State != domain.ProviderStateActive || host.Profile.ProviderKind() != provider.Kind ||
		!host.Capabilities.Has(domain.CapabilityBackupCreate) ||
		!provider.Capabilities.Has(domain.CapabilityBackupCreate) {
		return OperationDispatch{}, fmt.Errorf("%w: Backup repository Host is unavailable", ErrConflict)
	}
	repositoryTarget, err := tx.backupRepositoryTarget(ctx, repository)
	if err != nil {
		return OperationDispatch{}, err
	}
	request := nodeproto.BackupVerifyRequest{
		Operation: nodeproto.OperationMeta{OperationID: operation.ID,
			BindingGeneration: backup.BindingGeneration},
		Profile: host.Profile, BackupID: backup.ID, Method: backup.Method,
		BaseBackupID: backup.BaseBackupID, ChainRootID: backup.ChainRootID,
		ChainDepth: backup.ChainDepth, Checkpoint: backup.Checkpoint,
		Repository: repositoryTarget, ObjectID: backup.ObjectID, Digest: backup.Digest,
		SizeBytes: backup.SizeBytes, Consistency: backup.Consistency, Volumes: backup.Volumes,
	}
	digest, err := nodeproto.BackupVerifyInputDigest(request)
	if err != nil {
		return OperationDispatch{}, fmt.Errorf("%w: Backup verify request is invalid", ErrInvalid)
	}
	request.Operation.InputDigest = digest
	payload, err := json.Marshal(request)
	if err != nil || len(payload) > 1<<20 {
		return OperationDispatch{}, fmt.Errorf("encode Backup verify dispatch")
	}
	_, err = tx.rw.ExecContext(ctx, `INSERT INTO operation_dispatches (
		operation_id, host_id, installation_id, protocol, method, payload_json,
		input_digest, state, created_at
	) VALUES (?, ?, ?, ?, ?, ?, ?, 'prepared', ?)`, operation.ID, host.ID,
		host.InstallationID, nodeproto.ProtocolBusinessV1, nodeproto.MethodBackupVerify,
		string(payload), digest, databaseTime(tx.now))
	if err != nil {
		return OperationDispatch{}, dbError(err)
	}
	return getOperationDispatch(ctx, tx.rw, operation.ID)
}

// CompleteBackupVerify records only a completed repository observation.
func (s *Platform) CompleteBackupVerify(ctx context.Context,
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
		request, requestErr := nodeproto.DecodePayload[nodeproto.BackupVerifyRequest](current.Payload, 1<<20)
		result, resultErr := nodeproto.DecodePayload[nodeproto.BackupVerifyResult](current.NodeResult, 64<<10)
		if operation.Type != domain.OperationTypeBackupVerify || current.Method != nodeproto.MethodBackupVerify ||
			current.State != OperationDispatchAcknowledged || current.NodeState != domain.OperationStateSucceeded ||
			requestErr != nil || request.ValidateIntent() != nil || resultErr != nil || result.Validate() != nil ||
			request.BackupID != result.BackupID {
			return fmt.Errorf("%w: Backup verify is not ready to complete", ErrConflict)
		}
		backup, err := tx.getBackup(ctx, request.BackupID)
		if err != nil {
			return err
		}
		if !backupMatchesVerifyRequest(backup, request) || backup.State != domain.BackupStateReady {
			return fmt.Errorf("%w: Backup manifest changed before verification", ErrConflict)
		}
		state := backup.State
		if result.Health == domain.BackupHealthMissing {
			state = domain.BackupStateMissing
		}
		changed, err := tx.rw.ExecContext(ctx, `UPDATE backups SET state = ?, health = ?,
			health_checked_at = ? WHERE id = ? AND state = 'ready'`, state, result.Health,
			databaseTime(tx.now), backup.ID)
		if err != nil {
			return dbError(err)
		}
		if err := requireChanged(changed); err != nil {
			return fmt.Errorf("%w: Backup health state changed", ErrConflict)
		}
		if request.Repository.NeedsSecrets() {
			if err := tx.applyInputOperationSecret(ctx, operation,
				domain.OperationSecretBackupRepository); err != nil {
				return err
			}
		}
		if err := tx.notifyBackupHealthChange(ctx, backup, result.Health); err != nil {
			return err
		}
		finish := OperationFinish{
			State: domain.OperationStateSucceeded, Phase: "provider_succeeded",
			ProviderTaskRef: current.ProviderTaskRef,
		}
		if result.Health != domain.BackupHealthHealthy {
			finish.State = domain.OperationStateFailed
			finish.Phase = "verification_failed"
			finish.ErrorCode = "backup_" + string(result.Health)
			finish.ErrorMessage = "Backup verification found the stored object " + string(result.Health) + "."
		}
		operation, err = tx.FinishOperation(ctx, operation.ID, operation.State, finish)
		return err
	})
	return operation, err
}

func backupMatchesVerifyRequest(backup domain.Backup, request nodeproto.BackupVerifyRequest) bool {
	return backup.ID == request.BackupID && backup.BindingGeneration == request.Operation.BindingGeneration &&
		backup.Method == request.Method && backup.BaseBackupID == request.BaseBackupID &&
		backup.ChainRootID == request.ChainRootID && backup.ChainDepth == request.ChainDepth &&
		backup.Checkpoint == request.Checkpoint && backup.RepositoryRevisionID == request.Repository.RepositoryRevisionID &&
		backup.ObjectID == request.ObjectID && backup.Digest == request.Digest &&
		backup.SizeBytes == request.SizeBytes && backup.Consistency == request.Consistency &&
		reflect.DeepEqual(backup.Volumes, request.Volumes)
}

func (tx *PlatformTx) notifyBackupHealthChange(ctx context.Context, backup domain.Backup, health domain.BackupHealth) error {
	if health == domain.BackupHealthHealthy || backup.Health == health {
		return nil
	}
	details, err := json.Marshal(map[string]any{"backup_id": backup.ID, "server_id": backup.ServerID, "health": health})
	if err != nil {
		return err
	}
	_, err = tx.appendOutbox(ctx, "backup.health_changed", "backup", string(backup.ID), details)
	return err
}
