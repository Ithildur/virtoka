package store

import (
	"context"
	"fmt"
	"time"

	"github.com/Ithildur/virtoka/internal/domain"
)

// RecordControllerLease stores only the lease identity and expiry. The bearer
// token never crosses this persistence boundary.
func (s *Platform) RecordControllerLease(ctx context.Context, lease domain.ControllerLease) error {
	if lease.HostID <= 0 || lease.InstallationID == "" || lease.PanelInstanceID != s.instanceID ||
		lease.ControllerEpoch != s.controllerEpoch || lease.LeaseID == "" || lease.IssuedAt.IsZero() ||
		!lease.ExpiresAt.After(lease.IssuedAt) || lease.ExpiresAt.Sub(lease.IssuedAt) > 5*time.Minute ||
		lease.LastVerifiedAt.Before(lease.IssuedAt) || lease.LastVerifiedAt.After(lease.ExpiresAt) {
		return fmt.Errorf("%w: controller lease fact is invalid", ErrInvalid)
	}
	return s.Write(ctx, func(tx *PlatformTx) error {
		var installationID string
		if err := tx.rw.QueryRowContext(ctx, `SELECT installation_id FROM hosts
			WHERE id = ? AND lifecycle = 'enrolled'`, lease.HostID).Scan(&installationID); err != nil {
			if errorsIsNoRows(err) {
				return fmt.Errorf("%w: Host is not enrolled", ErrConflict)
			}
			return err
		}
		if installationID != lease.InstallationID {
			return fmt.Errorf("%w: Host installation changed", ErrConflict)
		}
		result, err := tx.rw.ExecContext(ctx, `INSERT INTO controller_leases (
			host_id, installation_id, panel_instance_id, controller_epoch,
			lease_id, issued_at, expires_at, last_verified_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(host_id) DO UPDATE SET
			installation_id = excluded.installation_id,
			panel_instance_id = excluded.panel_instance_id,
			controller_epoch = excluded.controller_epoch,
			lease_id = excluded.lease_id,
			issued_at = excluded.issued_at,
			expires_at = excluded.expires_at,
			last_verified_at = excluded.last_verified_at
		WHERE (
			controller_leases.panel_instance_id = excluded.panel_instance_id
			AND (
				controller_leases.controller_epoch < excluded.controller_epoch
				OR controller_leases.controller_epoch = excluded.controller_epoch
				   AND controller_leases.lease_id = excluded.lease_id
			)
		) OR controller_leases.expires_at <= ?`,
			lease.HostID, lease.InstallationID, lease.PanelInstanceID, lease.ControllerEpoch,
			lease.LeaseID, databaseTime(lease.IssuedAt), databaseTime(lease.ExpiresAt),
			databaseTime(lease.LastVerifiedAt), databaseTime(tx.now))
		if err != nil {
			return dbError(err)
		}
		if err := requireChanged(result); err != nil {
			return fmt.Errorf("%w: another Panel lease fact is still active", ErrConflict)
		}
		return nil
	})
}

// ControllerLease returns the current non-secret persisted lease fact.
func (s *Platform) ControllerLease(ctx context.Context, hostID domain.HostID) (domain.ControllerLease, error) {
	var lease domain.ControllerLease
	var issuedAt, expiresAt, verifiedAt time.Time
	if err := s.db.QueryRowContext(ctx, `SELECT host_id, installation_id, panel_instance_id,
		controller_epoch, lease_id, issued_at, expires_at, last_verified_at
		FROM controller_leases WHERE host_id = ?`, hostID).Scan(
		&lease.HostID, &lease.InstallationID, &lease.PanelInstanceID, &lease.ControllerEpoch,
		&lease.LeaseID, &issuedAt, &expiresAt, &verifiedAt,
	); err != nil {
		if errorsIsNoRows(err) {
			return domain.ControllerLease{}, ErrNotFound
		}
		return domain.ControllerLease{}, err
	}
	var err error
	if lease.IssuedAt, err = readTime(issuedAt); err != nil {
		return domain.ControllerLease{}, err
	}
	if lease.ExpiresAt, err = readTime(expiresAt); err != nil {
		return domain.ControllerLease{}, err
	}
	if lease.LastVerifiedAt, err = readTime(verifiedAt); err != nil {
		return domain.ControllerLease{}, err
	}
	return lease, nil
}
