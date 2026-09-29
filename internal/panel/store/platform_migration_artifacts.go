package store

import (
	"context"
	"fmt"
	"time"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/nodeproto"
)

// MigrationArtifactCleanup retains a housekeeping retry independently of the
// completed migration. Requests derive from its immutable endpoint identities.
type MigrationArtifactCleanup struct {
	OperationID domain.OperationID
	Attempts    uint32
	Endpoints   []MigrationArtifactEndpoint
}

// MigrationArtifactEndpoint pins temporary objects to their original Host.
type MigrationArtifactEndpoint struct {
	HostID  domain.HostID
	Request nodeproto.CrossMigrationArtifacts
}

// ListMigrationArtifactCleanups cannot expose spools until their consumer, the
// migration Operation, has ended. Individual transfer completion is too early.
func (s *Platform) ListMigrationArtifactCleanups(ctx context.Context, limit int) ([]MigrationArtifactCleanup, error) {
	if limit < 1 || limit > 64 {
		return nil, fmt.Errorf("%w: migration cleanup limit is invalid", ErrInvalid)
	}
	var items []MigrationArtifactCleanup
	err := s.Write(ctx, func(tx *PlatformTx) error {
		now := databaseTime(tx.now)
		if _, err := tx.rw.ExecContext(ctx, `INSERT INTO migration_artifact_cleanups (operation_id, next_attempt_at)
			SELECT migration.operation_id, ? FROM cross_provider_migrations migration
			JOIN operations operation ON operation.id = migration.operation_id
			WHERE operation.state IN ('succeeded', 'failed', 'cancelled')
			AND NOT EXISTS (SELECT 1 FROM migration_artifact_cleanups cleanup WHERE cleanup.operation_id = migration.operation_id)
			ORDER BY migration.operation_id LIMIT ? ON CONFLICT DO NOTHING`, now, limit); err != nil {
			return dbError(err)
		}
		rows, err := tx.rw.QueryContext(ctx, `SELECT operation_id, attempts FROM migration_artifact_cleanups
			WHERE completed_at IS NULL AND next_attempt_at <= ? ORDER BY next_attempt_at, operation_id LIMIT ?`, now, limit)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var item MigrationArtifactCleanup
			if err := rows.Scan(&item.OperationID, &item.Attempts); err != nil {
				return err
			}
			items = append(items, item)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, err
	}
	for index := range items {
		plan, err := s.CrossMigrationPlan(ctx, items[index].OperationID)
		if err != nil {
			return nil, err
		}
		items[index].Endpoints, err = crossMigrationArtifacts(plan)
		if err != nil {
			return nil, err
		}
	}
	return items, nil
}

func crossMigrationArtifacts(plan CrossMigrationPlan) ([]MigrationArtifactEndpoint, error) {
	var endpoints []MigrationArtifactEndpoint
	for _, role := range []nodeproto.DataTransferRole{nodeproto.DataTransferSource, nodeproto.DataTransferDestination} {
		host, target, generation := plan.SourceHostID, &plan.CurrentTarget, plan.CurrentGeneration
		if role == nodeproto.DataTransferDestination {
			host, target, generation = plan.DestinationHostID, plan.DestinationTarget, plan.DestinationGeneration
		}
		if target == nil {
			continue
		}
		request := nodeproto.CrossMigrationArtifacts{OperationID: plan.OperationID}
		if target.PVE != nil {
			request.PVE = append(request.PVE, nodeproto.PVEDataTransferObject{OperationID: plan.OperationID,
				Kind: nodeproto.PVEDataTransferDisk, ObjectID: "initialization", Generation: generation})
			for _, disk := range plan.Disks {
				object := disk.Source
				if role == nodeproto.DataTransferDestination {
					object = disk.Destination
				}
				if object.PVE == nil {
					return nil, fmt.Errorf("stored migration PVE spool is missing")
				}
				request.PVE = append(request.PVE, *object.PVE)
			}
			if plan.NVRAM != nil {
				object := plan.NVRAM.Source
				if role == nodeproto.DataTransferDestination {
					object = plan.NVRAM.Destination
				}
				if object.PVE == nil {
					return nil, fmt.Errorf("stored migration PVE firmware spool is missing")
				}
				request.PVE = append(request.PVE, *object.PVE)
			}
		} else if role == nodeproto.DataTransferDestination && plan.NativeDestination != nil {
			request.Native = &plan.NativeDestination.CloudInitVolume.Location
		} else {
			continue // Native source disks and seed are retained VM resources.
		}
		if err := request.Validate(); err != nil {
			return nil, err
		}
		endpoints = append(endpoints, MigrationArtifactEndpoint{HostID: host, Request: request})
	}
	return endpoints, nil
}

// RecordMigrationArtifactCleanup records failure and schedules another bounded
// attempt without changing migration success, reservations or VM locks.
func (s *Platform) RecordMigrationArtifactCleanup(ctx context.Context, item MigrationArtifactCleanup, failedHosts []domain.HostID) error {
	if item.OperationID == "" {
		return fmt.Errorf("%w: migration cleanup result is invalid", ErrInvalid)
	}
	code := ""
	if len(failedHosts) != 0 {
		code = "migration_artifact_cleanup_failed"
	}
	return s.Write(ctx, func(tx *PlatformTx) error {
		var previousCode string
		if err := tx.rw.QueryRowContext(ctx, `SELECT last_error_code FROM migration_artifact_cleanups
			WHERE operation_id = ?`, item.OperationID).Scan(&previousCode); err != nil {
			return dbError(err)
		}
		var completed any
		if code == "" {
			completed = databaseTime(tx.now)
		}
		delay := time.Minute << min(item.Attempts, uint32(6))
		result, err := tx.rw.ExecContext(ctx, `UPDATE migration_artifact_cleanups SET attempts = attempts + 1,
			next_attempt_at = ?, last_error_code = ?, completed_at = ?
			WHERE operation_id = ? AND attempts = ? AND completed_at IS NULL`,
			databaseTime(tx.now.Add(delay)), code, completed, item.OperationID, item.Attempts)
		if err != nil {
			return dbError(err)
		}
		if err := requireChanged(result); err != nil {
			return fmt.Errorf("%w: migration cleanup changed", ErrConflict)
		}
		return tx.recordMigrationCleanupEvent(ctx, item.OperationID, failedHosts, item.Attempts+1, tx.now.Add(delay), previousCode)
	})
}
