package store

import (
	"context"
	"fmt"
	"time"

	"github.com/Ithildur/virtoka/internal/domain"
)

// DataTransferCleanup is one due attempt to remove keyless terminal journals
// from the exact Nodes that participated in a cold migration.
type DataTransferCleanup struct {
	TransferID      domain.DataTransferID
	OperationID     domain.OperationID
	Source          domain.DataTransferEndpoint
	Destination     domain.DataTransferEndpoint
	ExpiresAt       time.Time
	Attempts        uint32
	SourceDone      bool
	DestinationDone bool
}

// ListDataTransferCleanups seeds and returns a bounded due queue. A transfer is
// eligible only after it is terminal and no migration still references it as
// active, so housekeeping cannot advance the migration state machine.
func (s *Platform) ListDataTransferCleanups(ctx context.Context, limit int) ([]DataTransferCleanup, error) {
	if limit < 1 || limit > 64 {
		return nil, fmt.Errorf("%w: DataTransfer cleanup limit is invalid", ErrInvalid)
	}
	var cleanups []DataTransferCleanup
	err := s.Write(ctx, func(tx *PlatformTx) error {
		now := databaseTime(tx.now)
		if _, err := tx.rw.ExecContext(ctx, `INSERT INTO data_transfer_cleanups (
			transfer_id, next_attempt_at, created_at, updated_at
		) SELECT transfer.id, ?, ?, ? FROM data_transfers transfer
		WHERE transfer.purpose = 'cold_migration'
		  AND transfer.state IN ('succeeded', 'failed', 'expired')
		  AND NOT EXISTS (SELECT 1 FROM native_migrations migration
			WHERE migration.active_transfer_id = transfer.id)
		  AND NOT EXISTS (SELECT 1 FROM cross_provider_migrations migration
			WHERE migration.active_transfer_id = transfer.id)
		  AND NOT EXISTS (SELECT 1 FROM data_transfer_cleanups cleanup
			WHERE cleanup.transfer_id = transfer.id)
		ORDER BY transfer.finished_at, transfer.id LIMIT ?`, now, now, now, limit); err != nil {
			return dbError(err)
		}
		rows, err := tx.rw.QueryContext(ctx, `SELECT transfer.id, transfer.operation_id,
			transfer.source_kind, transfer.source_id, transfer.destination_kind,
			transfer.destination_id, transfer.expires_at, cleanup.attempts,
			cleanup.source_done, cleanup.destination_done
			FROM data_transfer_cleanups cleanup
			JOIN data_transfers transfer ON transfer.id = cleanup.transfer_id
			WHERE cleanup.next_attempt_at <= ?
			ORDER BY cleanup.next_attempt_at, transfer.id LIMIT ?`, now, limit)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var item DataTransferCleanup
			var expiresAt time.Time
			if err := rows.Scan(&item.TransferID, &item.OperationID,
				&item.Source.Kind, &item.Source.ID, &item.Destination.Kind,
				&item.Destination.ID, &expiresAt, &item.Attempts,
				&item.SourceDone, &item.DestinationDone); err != nil {
				return err
			}
			item.ExpiresAt, err = readTime(expiresAt)
			if err != nil {
				return err
			}
			cleanups = append(cleanups, item)
		}
		return rows.Err()
	})
	return cleanups, err
}

// RecordDataTransferCleanup advances endpoint completion monotonically and
// schedules a bounded exponential retry. Once both endpoint journals are gone,
// the disposable central transfer detail is removed as well.
func (s *Platform) RecordDataTransferCleanup(ctx context.Context, id domain.DataTransferID,
	expectedAttempts uint32, sourceDone, destinationDone bool, errorCode string) error {
	if id == "" || len(errorCode) > 128 {
		return fmt.Errorf("%w: DataTransfer cleanup result is invalid", ErrInvalid)
	}
	return s.Write(ctx, func(tx *PlatformTx) error {
		delay := time.Minute << min(expectedAttempts, uint32(6))
		result, err := tx.rw.ExecContext(ctx, `UPDATE data_transfer_cleanups SET
			source_done = source_done OR ?, destination_done = destination_done OR ?,
			attempts = attempts + 1, next_attempt_at = ?, last_error_code = ?, updated_at = ?
			WHERE transfer_id = ? AND attempts = ?`, sourceDone, destinationDone,
			databaseTime(tx.now.Add(delay)), errorCode, databaseTime(tx.now), id, expectedAttempts)
		if err != nil {
			return dbError(err)
		}
		if err := requireChanged(result); err != nil {
			return fmt.Errorf("%w: DataTransfer cleanup changed", ErrConflict)
		}
		var complete bool
		if err := tx.rw.QueryRowContext(ctx, `SELECT source_done AND destination_done
			FROM data_transfer_cleanups WHERE transfer_id = ?`, id).Scan(&complete); err != nil {
			return err
		}
		if !complete {
			return nil
		}
		return tx.deleteDisposableDataTransfer(ctx, id, false)
	})
}

// ExpireDataTransferCleanup forgets a retry only after every Node enforces the
// same local orphan-retention contract. It never changes migration outcome.
func (s *Platform) ExpireDataTransferCleanup(ctx context.Context, id domain.DataTransferID) error {
	if id == "" {
		return fmt.Errorf("%w: DataTransfer cleanup identity is invalid", ErrInvalid)
	}
	return s.Write(ctx, func(tx *PlatformTx) error {
		return tx.deleteDisposableDataTransfer(ctx, id, true)
	})
}

func (tx *PlatformTx) deleteDisposableDataTransfer(ctx context.Context, id domain.DataTransferID, expired bool) error {
	extra := ""
	arguments := []any{id}
	if expired {
		extra = " AND expires_at <= ?"
		arguments = append(arguments, databaseTime(tx.now.Add(-domain.DataTransferJournalRetention)))
	}
	result, err := tx.rw.ExecContext(ctx, `DELETE FROM data_transfers
		WHERE id = ? AND purpose = 'cold_migration'
		  AND state IN ('succeeded', 'failed', 'expired')
		  AND NOT EXISTS (SELECT 1 FROM native_migrations migration
			WHERE migration.active_transfer_id = data_transfers.id)
		  AND NOT EXISTS (SELECT 1 FROM cross_provider_migrations migration
			WHERE migration.active_transfer_id = data_transfers.id)`+extra, arguments...)
	if err != nil {
		return dbError(err)
	}
	if err := requireChanged(result); err != nil {
		return fmt.Errorf("%w: DataTransfer is not disposable", ErrConflict)
	}
	return nil
}
