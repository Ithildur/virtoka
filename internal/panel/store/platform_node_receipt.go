package store

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json/v2"
	"fmt"
	"strconv"
	"time"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/nodeproto"
)

// ImportScheduledRun records a Node-owned occurrence against its historical
// authorization. It never manufactures a controller dispatch or executes work.
func (s *Platform) ImportScheduledRun(ctx context.Context, hostID domain.HostID, installationID string, run nodeproto.ScheduleRun) error {
	return s.Write(ctx, func(tx *PlatformTx) error {
		var plan nodeproto.Schedule
		var serverID domain.ServerID
		var fullAfter sql.NullTime
		err := tx.rw.QueryRowContext(ctx, `SELECT schedule_id, revision, server_id, method,
			anchor_at, interval_seconds, payload_json, full_after
			FROM node_schedule_revisions
			WHERE revision = ? AND schedule_id = ? AND host_id = ? AND installation_id = ? AND enabled`,
			run.Revision, run.ScheduleID, hostID, installationID).Scan(&plan.ID, &plan.Revision, &serverID,
			&plan.Method, &plan.AnchorAt, &plan.IntervalSeconds, &plan.Payload, &fullAfter)
		if err != nil {
			return dbError(err)
		}
		plan.FullAfter = fullAfter.Time
		if run.Method != plan.Method || !localScheduleTime(plan, run.ScheduledAt) || run.Operation.OperationID != plan.OccurrenceID(run.ScheduledAt) {
			return fmt.Errorf("%w: local occurrence differs from authorization", ErrConflict)
		}
		expected, err := plan.IntentAt(run.ScheduledAt)
		if err != nil {
			return err
		}
		canonical, err := canonicalJSON(run.Intent, 8<<20)
		if err != nil {
			return err
		}
		planned, err := canonicalJSON(expected.Payload, 8<<20)
		if err != nil || !bytes.Equal(planned, canonical) {
			return fmt.Errorf("%w: local intent differs from authorization", ErrConflict)
		}
		var request nodeproto.BackupCreateRequest
		if err := json.Unmarshal(expected.Payload, &request); err != nil {
			return err
		}
		status := run.Operation
		if request.Operation.InputDigest != status.InputDigest {
			return ErrConflict
		}
		if !validNodeOperationState(status.State) {
			return fmt.Errorf("%w: local task state is invalid", ErrInvalid)
		}
		id := status.OperationID
		var current nodeproto.OperationStatus
		var revision uint64
		var digest string
		err = tx.rw.QueryRowContext(ctx, `SELECT occurrence.revision, occurrence.node_digest,
			op.state, op.phase, op.provider_task_ref, op.error_code
			FROM node_schedule_occurrences occurrence JOIN operations op ON op.id = occurrence.operation_id
			WHERE occurrence.operation_id = ?`, id).Scan(&revision, &digest,
			&current.State, &current.Phase, &current.ProviderTaskRef, &current.ErrorCode)
		switch {
		case errorsIsNoRows(err):
			if err := tx.insertScheduledBackup(ctx, hostID, serverID, run, request, canonical); err != nil {
				return err
			}
			current.State = domain.OperationStateQueued
		case err != nil:
			return err
		case revision != run.Revision || digest != status.InputDigest:
			return ErrConflict
		case current.State.Terminal() && current.State != status.State:
			return ErrConflict
		case current.State.Terminal():
			return nil
		case current.State == status.State && current.Phase == status.Phase &&
			current.ProviderTaskRef == status.ProviderTaskRef && current.ErrorCode == status.ErrorCode:
			return nil
		}
		if status.State == domain.OperationStateQueued {
			return nil
		}
		if current.State == domain.OperationStateQueued {
			if _, err := tx.rw.ExecContext(ctx, `UPDATE operations SET state='running', started_at=?
				WHERE id=? AND state='queued'`, databaseTime(run.ScheduledAt), id); err != nil {
				return dbError(err)
			}
			current.State = domain.OperationStateRunning
		}
		switch status.State {
		case domain.OperationStateRunning, domain.OperationStateCancelRequested:
			_, err := tx.rw.ExecContext(ctx, `UPDATE operations SET state=?, phase=?, provider_task_ref=?, error_code=''
				WHERE id=?`, status.State, status.Phase, status.ProviderTaskRef, id)
			return dbError(err)
		case domain.OperationStateSucceeded:
			result, err := tx.completeBackup(ctx, id, request, status.Result)
			if err != nil {
				return err
			}
			if result.GuestThawFailed {
				if err := tx.recordBackupThawRecovery(ctx, id, request.BackupID); err != nil {
					return err
				}
			}
		case domain.OperationStateFailed, domain.OperationStateCancelled:
			if err := tx.failBackupCreate(ctx, id, request.BackupID, status.ErrorCode); err != nil {
				return err
			}
		}
		_, err = tx.FinishOperation(ctx, id, current.State, OperationFinish{
			State: status.State, Phase: status.Phase, ProviderTaskRef: status.ProviderTaskRef, ErrorCode: status.ErrorCode,
		})
		return err
	})
}

func (tx *PlatformTx) insertScheduledBackup(ctx context.Context, hostID domain.HostID, serverID domain.ServerID,
	run nodeproto.ScheduleRun, request nodeproto.BackupCreateRequest, intent []byte) error {
	id := run.Operation.OperationID
	generation := request.Operation.BindingGeneration
	at := databaseTime(run.ScheduledAt)
	origin, err := json.Marshal(struct {
		ScheduleID  string    `json:"schedule_id"`
		Revision    uint64    `json:"revision"`
		ScheduledAt time.Time `json:"scheduled_at"`
	}{run.ScheduleID, run.Revision, run.ScheduledAt.UTC()})
	if err != nil {
		return err
	}
	input, digest, err := canonicalOperationInput(origin)
	if err != nil {
		return err
	}
	_, err = tx.rw.ExecContext(ctx, `INSERT INTO operations
		(id, type, actor_kind, actor_id, actor_role, input_json, input_digest, binding_generation, state, phase, created_at)
		VALUES (?, ?, 'system', 'node-schedule', '', ?, ?, ?, 'queued', 'local_accepted', ?)`,
		id, run.Method, string(input), digest, generation, at)
	if err != nil {
		return dbError(err)
	}
	var providerID domain.ProviderID
	if err := tx.rw.QueryRowContext(ctx, `SELECT provider_id FROM server_bindings
		WHERE server_id = ? AND generation = ? AND host_id = ?`, serverID, generation, hostID).Scan(&providerID); err != nil {
		return dbError(err)
	}
	// The reservation trigger distinguishes an authorized receipt from a new backup.
	if _, err := tx.rw.ExecContext(ctx, `INSERT INTO node_schedule_occurrences
		(operation_id, revision, scheduled_at, node_digest, node_intent) VALUES (?, ?, ?, ?, ?)`,
		id, run.Revision, at, run.Operation.InputDigest, string(intent)); err != nil {
		return dbError(err)
	}
	backup := domain.Backup{
		ID: request.BackupID, ServerID: serverID, BindingGeneration: generation,
		RepositoryID: request.Repository.RepositoryID, RepositoryRevisionID: request.Repository.RepositoryRevisionID,
		ObjectID: string(request.BackupID), Consistency: request.DesiredConsistency,
		Method: request.Method, BaseBackupID: request.BaseBackupID, ChainRootID: request.ChainRootID,
		ChainDepth: request.ChainDepth, Checkpoint: request.Checkpoint, OperationID: id, CreatedAt: at,
		Volumes: backupVolumeManifest(request.Volumes),
	}
	if config := request.NativeConfiguration; config != nil {
		backup.NativeConfiguration = &domain.BackupNativeConfiguration{
			RevisionID: config.RevisionID, Digest: config.Digest, ProviderRevision: config.ProviderRevision,
		}
	}
	if err := tx.insertBackup(ctx, backup); err != nil {
		return err
	}
	_, err = tx.rw.ExecContext(ctx, `INSERT INTO operation_resources(operation_id, resource_kind, resource_id)
		VALUES (?, 'server', ?), (?, 'host', ?), (?, 'provider', ?), (?, 'backup', ?)`,
		id, serverID, id, strconv.FormatInt(int64(hostID), 10), id, providerID, id, backup.ID)
	if err != nil {
		return dbError(err)
	}
	_, err = tx.appendOutbox(ctx, "operation.accepted", "operation", string(id), origin)
	return err
}
