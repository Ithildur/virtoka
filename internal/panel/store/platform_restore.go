package store

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"strconv"

	"github.com/Ithildur/virtoka/internal/domain"
)

// BeginRestoreTakeover invalidates copied controller facts and snapshots the
// exact Host identities that must be replaced before restored state may write.
func (s *Platform) BeginRestoreTakeover(ctx context.Context) (uint64, error) {
	instanceID, err := newID("panel")
	if err != nil {
		return 0, err
	}
	var epoch uint64
	var controllerEpoch uint64
	err = s.Write(ctx, func(tx *PlatformTx) error {
		var currentEpoch uint64
		var required bool
		if err := tx.rw.QueryRowContext(ctx, `SELECT restore_epoch, controller_epoch, takeover_required
			FROM platform_state WHERE singleton = 1`).Scan(&currentEpoch, &controllerEpoch, &required); err != nil {
			return err
		}
		if required {
			return fmt.Errorf("%w: a restore takeover is already pending", ErrConflict)
		}
		if currentEpoch >= math.MaxInt64 || controllerEpoch >= math.MaxInt64 {
			return fmt.Errorf("restore or controller epoch is exhausted")
		}
		var activeUpdates uint64
		if err := tx.rw.QueryRowContext(ctx, `SELECT COUNT(*) FROM update_transactions
			WHERE phase <> 'complete'`).Scan(&activeUpdates); err != nil {
			return err
		}
		if activeUpdates != 0 {
			return fmt.Errorf("%w: an active release update cannot be restored", ErrConflict)
		}
		epoch = currentEpoch + 1
		controllerEpoch++
		if _, err := tx.rw.ExecContext(ctx, `UPDATE platform_state SET
			mode = 'maintenance', instance_id = ?, restore_epoch = ?, takeover_required = TRUE,
			controller_epoch = ?, updated_at = ?
			WHERE singleton = 1`, instanceID, epoch, controllerEpoch, databaseTime(tx.now)); err != nil {
			return dbError(err)
		}
		if _, err := tx.rw.ExecContext(ctx, `DELETE FROM controller_leases`); err != nil {
			return err
		}
		if _, err := tx.rw.ExecContext(ctx, `INSERT INTO restore_takeover_hosts (
			restore_epoch, host_id, previous_identity_id
		) SELECT ?, host.id, identity.id
		FROM hosts host JOIN host_identities identity
		  ON identity.host_id = host.id AND identity.state = 'active'
		WHERE host.lifecycle = 'enrolled'`, epoch); err != nil {
			return dbError(err)
		}
		var missing uint64
		if err := tx.rw.QueryRowContext(ctx, `SELECT COUNT(*) FROM hosts host
			WHERE host.lifecycle = 'enrolled' AND NOT EXISTS (
				SELECT 1 FROM restore_takeover_hosts takeover
				WHERE takeover.restore_epoch = ? AND takeover.host_id = host.id
			)`, epoch).Scan(&missing); err != nil {
			return err
		}
		if missing != 0 {
			return fmt.Errorf("%w: an enrolled Host has no active SSH identity", ErrConflict)
		}
		after, _ := json.Marshal(map[string]any{"restore_epoch": epoch, "takeover_required": true})
		_, err := tx.AppendAudit(ctx, AuditCreate{
			RequestID: "restore:" + strconv.FormatUint(epoch, 10),
			Actor:     domain.PrincipalRef{Kind: domain.PrincipalKindSystem, ID: "restore"},
			Action:    "platform.restore.staged",
			Resource:  domain.ResourceRef{Kind: domain.ResourceKindRelease, ID: "platform"},
			After:     after, Result: domain.AuditSucceeded,
		})
		return err
	})
	if err == nil {
		s.instanceID = instanceID
		s.controllerEpoch = controllerEpoch
	}
	return epoch, err
}

// RestoreTakeoverHosts returns the bounded identity snapshot for the current
// restore. The caller must acquire the current lease and rotate each identity.
func (s *Platform) RestoreTakeoverHosts(ctx context.Context) (uint64, []domain.HostID, error) {
	status, err := s.PlatformStatus(ctx)
	if err != nil {
		return 0, nil, err
	}
	if !status.TakeoverRequired || status.RestoreEpoch == 0 {
		return 0, nil, ErrNotFound
	}
	rows, err := s.db.QueryContext(ctx, `SELECT host_id FROM restore_takeover_hosts
		WHERE restore_epoch = ? AND completed_identity_id IS NULL ORDER BY host_id`, status.RestoreEpoch)
	if err != nil {
		return 0, nil, err
	}
	defer rows.Close()
	hosts := make([]domain.HostID, 0)
	for rows.Next() {
		var hostID domain.HostID
		if err := rows.Scan(&hostID); err != nil {
			return 0, nil, err
		}
		hosts = append(hosts, hostID)
	}
	return status.RestoreEpoch, hosts, rows.Err()
}

// ConfirmRestoreHost records only a proven active identity replacement and a
// current controller lease belonging to this restored Panel process.
func (s *Platform) ConfirmRestoreHost(ctx context.Context, restoreEpoch uint64, hostID domain.HostID) error {
	return s.Write(ctx, func(tx *PlatformTx) error {
		var previous, active string
		if err := tx.rw.QueryRowContext(ctx, `SELECT takeover.previous_identity_id, identity.id
			FROM restore_takeover_hosts takeover
			JOIN host_identities identity ON identity.host_id = takeover.host_id AND identity.state = 'active'
			WHERE takeover.restore_epoch = ? AND takeover.host_id = ?`, restoreEpoch, hostID).Scan(&previous, &active); err != nil {
			return err
		}
		if active == previous {
			return fmt.Errorf("%w: Host identity has not rotated", ErrConflict)
		}
		var leaseCount uint64
		if err := tx.rw.QueryRowContext(ctx, `SELECT COUNT(*) FROM controller_leases lease
			JOIN hosts host ON host.id = lease.host_id
			WHERE lease.host_id = ? AND lease.installation_id = host.installation_id
			  AND lease.panel_instance_id = ? AND lease.controller_epoch = ? AND lease.expires_at > ?`,
			hostID, s.instanceID, s.controllerEpoch, databaseTime(tx.now)).Scan(&leaseCount); err != nil {
			return err
		}
		if leaseCount != 1 {
			return fmt.Errorf("%w: restored Panel does not hold the Host controller lease", ErrConflict)
		}
		result, err := tx.rw.ExecContext(ctx, `UPDATE restore_takeover_hosts SET
			completed_identity_id = ?, completed_at = ?
			WHERE restore_epoch = ? AND host_id = ? AND completed_identity_id IS NULL`,
			active, databaseTime(tx.now), restoreEpoch, hostID)
		if err != nil {
			return dbError(err)
		}
		return requireChanged(result)
	})
}

// CompleteRestoreTakeover opens the normal startup reconciliation path only
// after every Host has a new identity and current lease.
func (s *Platform) CompleteRestoreTakeover(ctx context.Context, restoreEpoch uint64) error {
	return s.Write(ctx, func(tx *PlatformTx) error {
		var pending uint64
		if err := tx.rw.QueryRowContext(ctx, `SELECT COUNT(*) FROM restore_takeover_hosts
			WHERE restore_epoch = ? AND completed_identity_id IS NULL`, restoreEpoch).Scan(&pending); err != nil {
			return err
		}
		if pending != 0 {
			return fmt.Errorf("%w: restore takeover still has pending Hosts", ErrConflict)
		}
		result, err := tx.rw.ExecContext(ctx, `UPDATE platform_state SET
			takeover_required = FALSE, mode = 'starting', updated_at = ?
			WHERE singleton = 1 AND restore_epoch = ? AND takeover_required = TRUE AND mode = 'maintenance'`,
			databaseTime(tx.now), restoreEpoch)
		if err != nil {
			return dbError(err)
		}
		if err := requireChanged(result); err != nil {
			return fmt.Errorf("%w: restore takeover state changed", ErrConflict)
		}
		after, _ := json.Marshal(map[string]any{"restore_epoch": restoreEpoch, "takeover_required": false})
		_, err = tx.AppendAudit(ctx, AuditCreate{
			RequestID: "restore:" + strconv.FormatUint(restoreEpoch, 10),
			Actor:     domain.PrincipalRef{Kind: domain.PrincipalKindSystem, ID: "restore-takeover"},
			Action:    "platform.restore.takeover_completed",
			Resource:  domain.ResourceRef{Kind: domain.ResourceKindRelease, ID: "platform"},
			After:     after, Result: domain.AuditSucceeded,
		})
		return err
	})
}
