package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strconv"
	"time"

	"github.com/Ithildur/virtoka/internal/domain"
)

const migrationRetentionSelect = `
	retention.migration_operation_id, retention.server_id, retention.kind,
	retention.source_host_id,
	retention.auto_start, retention.state, retention.cleanup_operation_id,
	retention.created_at`

type migrationFinishIntent struct {
	MigrationOperationID domain.OperationID `json:"migration_operation_id"`
}

func currentMigrationRetention(ctx context.Context, queryer sqlReadWriter,
	serverID domain.ServerID) (domain.MigrationRetention, error) {
	return scanMigrationRetention(queryer.QueryRowContext(ctx, `SELECT `+migrationRetentionSelect+`
		FROM migration_retentions retention
		WHERE retention.server_id = ?`, serverID))
}

func migrationRetentionForCleanup(ctx context.Context, queryer sqlReadWriter,
	operationID domain.OperationID) (domain.MigrationRetention, error) {
	return scanMigrationRetention(queryer.QueryRowContext(ctx, `SELECT `+migrationRetentionSelect+`
		FROM migration_retentions retention
		WHERE retention.cleanup_operation_id = ?`, operationID))
}

func scanMigrationRetention(row scanner) (domain.MigrationRetention, error) {
	var retention domain.MigrationRetention
	var cleanup sql.NullString
	var created time.Time
	if err := row.Scan(&retention.MigrationOperationID, &retention.ServerID, &retention.Kind,
		&retention.SourceHostID,
		&retention.AutoStart, &retention.State, &cleanup, &created); err != nil {
		if errorsIsNoRows(err) {
			return domain.MigrationRetention{}, ErrNotFound
		}
		return domain.MigrationRetention{}, err
	}
	var err error
	retention.CreatedAt, err = readTime(created)
	if err != nil {
		return domain.MigrationRetention{}, err
	}
	if cleanup.Valid {
		retention.CleanupOperationID = domain.OperationID(cleanup.String)
	}
	return retention, nil
}

// CurrentMigrationRetention returns the active source-retention fact for a Server.
func (s *Platform) CurrentMigrationRetention(ctx context.Context,
	serverID domain.ServerID) (domain.MigrationRetention, error) {
	return currentMigrationRetention(ctx, s.db, serverID)
}

// ActiveMigrationOperation returns the migration that currently owns the
// Server lock. Once source retention begins, the migration is terminal and no
// longer returned here.
func (s *Platform) ActiveMigrationOperation(ctx context.Context,
	serverID domain.ServerID) (domain.Operation, error) {
	var operationID domain.OperationID
	if err := s.db.QueryRowContext(ctx, `SELECT operation.id
		FROM operation_locks lock
		JOIN operations operation ON operation.id = lock.operation_id
		WHERE lock.resource_kind = 'server' AND lock.resource_id = ?
		  AND operation.type = 'server.migrate'
		  AND operation.state NOT IN ('succeeded', 'failed', 'cancelled')`,
		serverID).Scan(&operationID); err != nil {
		if errorsIsNoRows(err) {
			return domain.Operation{}, ErrNotFound
		}
		return domain.Operation{}, fmt.Errorf("read active migration Operation: %w", err)
	}
	return s.GetOperation(ctx, operationID)
}

// MigrationRetentionForCleanup returns the source-retention fact owned by one
// explicit cleanup Operation.
func (s *Platform) MigrationRetentionForCleanup(ctx context.Context,
	operationID domain.OperationID) (domain.MigrationRetention, error) {
	return migrationRetentionForCleanup(ctx, s.db, operationID)
}

func (tx *PlatformTx) retainMigrationSource(ctx context.Context,
	retention domain.MigrationRetention) error {
	if retention.MigrationOperationID == "" || retention.ServerID == "" ||
		retention.SourceHostID <= 0 ||
		(retention.Kind != domain.MigrationRetentionNative &&
			retention.Kind != domain.MigrationRetentionCross &&
			retention.Kind != domain.MigrationRetentionHybrid) ||
		(retention.AutoStart != domain.MigrationAutoStartSucceeded &&
			retention.AutoStart != domain.MigrationAutoStartFailed) {
		return fmt.Errorf("%w: migration retention is invalid", ErrInvalid)
	}
	now := databaseTime(tx.now)
	_, err := tx.rw.ExecContext(ctx, `INSERT INTO migration_retentions (
		migration_operation_id, server_id, kind, source_host_id,
		auto_start, state, created_at
	) VALUES (?, ?, ?, ?, ?, 'retained', ?)`,
		retention.MigrationOperationID, retention.ServerID, retention.Kind,
		retention.SourceHostID, retention.AutoStart, now)
	return dbError(err)
}

// CreateMigrationFinish records one recently confirmed source deletion. It
// deliberately takes no Server lock: the retained source is not the current VM.
func (s *Platform) CreateMigrationFinish(ctx context.Context, serverID domain.ServerID,
	create domain.OperationCreate) (domain.Operation, bool, error) {
	var operation domain.Operation
	var reused bool
	err := s.Write(ctx, func(tx *PlatformTx) error {
		if create.Type != domain.OperationTypeServerMigrateFinish {
			return fmt.Errorf("%w: migration finish Operation is required", ErrInvalid)
		}
		canonical, digest, err := canonicalOperationInput(create.Input)
		if err != nil {
			return err
		}
		if existingID, existingDigest, found, err := tx.idempotentOperation(ctx,
			create.Actor.ID, create.Idempotency); err != nil {
			return err
		} else if found {
			if existingDigest != digest {
				return fmt.Errorf("%w: idempotency key was already used with different input", ErrConflict)
			}
			operation, err = tx.GetOperation(ctx, existingID)
			reused = true
			return err
		}
		var intent migrationFinishIntent
		if json.Unmarshal(canonical, &intent) != nil || intent.MigrationOperationID == "" {
			return fmt.Errorf("%w: migration finish intent is invalid", ErrInvalid)
		}
		retention, err := currentMigrationRetention(ctx, tx.rw, serverID)
		if err != nil {
			return err
		}
		if retention.MigrationOperationID != intent.MigrationOperationID ||
			(retention.State != domain.MigrationSourceRetained && retention.State != domain.MigrationSourceCleaning) {
			return fmt.Errorf("%w: migration source is not ready for deletion", ErrConflict)
		}
		if retention.State == domain.MigrationSourceCleaning {
			if retention.CleanupOperationID == "" {
				return fmt.Errorf("%w: migration cleanup identity is missing", ErrConflict)
			}
			operation, err = tx.GetOperation(ctx, retention.CleanupOperationID)
			if err != nil {
				return err
			}
			if operation.Type != domain.OperationTypeServerMigrateFinish ||
				operation.State != domain.OperationStateUncertain || operation.Phase != "source_cleanup_uncertain" {
				return fmt.Errorf("%w: migration cleanup is not awaiting confirmation", ErrConflict)
			}
			result, err := tx.rw.ExecContext(ctx, `UPDATE operations SET
				phase = 'source_cleanup_confirmed', dispatch_count = dispatch_count + 1
				WHERE id = ? AND state = 'uncertain' AND phase = 'source_cleanup_uncertain'`, operation.ID)
			if err != nil {
				return dbError(err)
			}
			if err := requireChanged(result); err != nil {
				return fmt.Errorf("%w: migration cleanup changed while confirming retry", ErrConflict)
			}
			operation, err = tx.GetOperation(ctx, operation.ID)
			if err != nil {
				return err
			}
			now := databaseTime(tx.now)
			if _, err := tx.rw.ExecContext(ctx, `INSERT INTO idempotency_records (
				principal_id, method, resource_scope, key_hash, input_digest,
				operation_id, created_at, expires_at
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`, create.Actor.ID, create.Idempotency.Method,
				create.Idempotency.ResourceScope, create.Idempotency.KeyHash[:], digest,
				operation.ID, now, databaseTime(create.Idempotency.ExpiresAt)); err != nil {
				return dbError(err)
			}
			acceptedPayload, err := json.Marshal(map[string]any{
				"operation_id": operation.ID, "type": operation.Type, "state": operation.State,
			})
			if err != nil {
				return fmt.Errorf("encode Operation accepted event: %w", err)
			}
			if _, err := tx.appendAudit(ctx, AuditCreate{
				RequestID: create.RequestID, Actor: create.Actor, Action: "server.migrate.finish.retry",
				Resource:    domain.ResourceRef{Kind: domain.ResourceKindMigrationRetention, ID: string(retention.MigrationOperationID)},
				OperationID: operation.ID, After: acceptedPayload, Result: domain.AuditAccepted,
			}); err != nil {
				return err
			}
			_, err = tx.appendOutbox(ctx, "operation.accepted", "operation", string(operation.ID), acceptedPayload)
			return err
		}
		source, err := tx.GetHost(ctx, retention.SourceHostID)
		if err != nil {
			return err
		}
		create.Input = canonical
		create.Resources = []domain.ResourceRef{
			{Kind: domain.ResourceKindProvider, ID: string(source.ProviderID)},
			{Kind: domain.ResourceKindHost, ID: strconv.FormatInt(int64(retention.SourceHostID), 10)},
			{Kind: domain.ResourceKindServer, ID: string(serverID)},
			{Kind: domain.ResourceKindMigrationRetention, ID: string(retention.MigrationOperationID)},
		}
		create.Locks = []domain.OperationLock{{Resource: domain.ResourceRef{
			Kind: domain.ResourceKindMigrationRetention, ID: string(retention.MigrationOperationID)}}}
		operation, reused, err = tx.CreateOperation(ctx, create)
		if err != nil || reused {
			return err
		}
		result, err := tx.rw.ExecContext(ctx, `UPDATE migration_retentions SET
			state = 'cleaning', cleanup_operation_id = ?
			WHERE migration_operation_id = ? AND state = 'retained'
			  AND cleanup_operation_id IS NULL`, operation.ID,
			retention.MigrationOperationID)
		if err != nil {
			return dbError(err)
		}
		return requireChanged(result)
	})
	return operation, reused, err
}

// StartMigrationFinish moves only the explicit cleanup Operation to running.
func (s *Platform) StartMigrationFinish(ctx context.Context,
	operationID domain.OperationID) (domain.Operation, error) {
	var operation domain.Operation
	err := s.Write(ctx, func(tx *PlatformTx) error {
		retention, err := migrationRetentionForCleanup(ctx, tx.rw, operationID)
		if err != nil {
			return err
		}
		if retention.State != domain.MigrationSourceCleaning {
			return fmt.Errorf("%w: migration source cleanup is not active", ErrConflict)
		}
		operation, err = tx.StartOperation(ctx, operationID, "source_cleaning")
		return err
	})
	return operation, err
}

// FailMigrationFinish records a known failure or an uncertain delete result.
// A known failure requires another human confirmation before another attempt.
func (s *Platform) FailMigrationFinish(ctx context.Context, operationID domain.OperationID,
	uncertain bool, code string) (domain.Operation, error) {
	if code == "" || len(code) > 128 {
		return domain.Operation{}, fmt.Errorf("%w: migration cleanup failure code is invalid", ErrInvalid)
	}
	var operation domain.Operation
	err := s.Write(ctx, func(tx *PlatformTx) error {
		retention, err := migrationRetentionForCleanup(ctx, tx.rw, operationID)
		if err != nil {
			return err
		}
		current, err := tx.GetOperation(ctx, operationID)
		if err != nil {
			return err
		}
		phase := "source_cleanup_failed"
		message := "Migration source deletion failed"
		if uncertain {
			phase = "source_cleanup_uncertain"
			message = "Migration source deletion result is unknown; confirm before retrying"
		}
		if uncertain {
			operation, err = tx.FinishOperation(ctx, operationID, current.State, OperationFinish{
				State: domain.OperationStateUncertain, Phase: phase, ErrorCode: code, ErrorMessage: message})
			return err
		}
		result, err := tx.rw.ExecContext(ctx, `UPDATE migration_retentions SET
			state = 'retained', cleanup_operation_id = NULL
			WHERE migration_operation_id = ? AND state = 'cleaning'
			  AND cleanup_operation_id = ?`, retention.MigrationOperationID, operationID)
		if err != nil {
			return dbError(err)
		}
		if err := requireChanged(result); err != nil {
			return fmt.Errorf("%w: migration cleanup state changed", ErrConflict)
		}
		operation, err = tx.FinishOperation(ctx, operationID, current.State, OperationFinish{
			State: domain.OperationStateFailed, Phase: phase, ErrorCode: code, ErrorMessage: message})
		return err
	})
	return operation, err
}

func (tx *PlatformTx) finishMigrationRetention(ctx context.Context,
	retention domain.MigrationRetention, cleanupID domain.OperationID) (domain.Operation, error) {
	result, err := tx.rw.ExecContext(ctx, `DELETE FROM migration_retentions
		WHERE migration_operation_id = ? AND state = 'cleaning'
		  AND cleanup_operation_id = ?`, retention.MigrationOperationID, cleanupID)
	if err != nil {
		return domain.Operation{}, dbError(err)
	}
	if err := requireChanged(result); err != nil {
		return domain.Operation{}, fmt.Errorf("%w: migration source retention changed", ErrConflict)
	}
	operation, err := tx.GetOperation(ctx, cleanupID)
	if err != nil {
		return domain.Operation{}, err
	}
	return tx.FinishOperation(ctx, cleanupID, operation.State, OperationFinish{
		State: domain.OperationStateSucceeded, Phase: "complete"})
}
