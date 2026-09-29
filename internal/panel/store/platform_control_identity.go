package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"regexp"
	"strconv"
	"time"

	"github.com/Ithildur/virtoka/internal/domain"
)

var (
	controlFingerprintPattern = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)
	controlSerialPattern      = regexp.MustCompile(`^[0-9a-f]{1,32}$`)
)

type HostControlRenewal struct {
	HostID         domain.HostID
	InstallationID string
	Active         domain.HostControlIdentity
	Pending        *domain.HostControlIdentity
}

// HostControlRepair is the exact active/pending pair created for an explicit
// recovery. Any unreachable pending CSR identity is revoked first.
type HostControlRepair struct {
	HostID         domain.HostID
	InstallationID string
	Active         domain.HostControlIdentity
	Pending        domain.HostControlIdentity
}

// CreatePendingHostControlIdentity replaces only an unused enrollment
// certificate. It never stores the Node private key.
func (s *Platform) CreatePendingHostControlIdentity(ctx context.Context, hostID domain.HostID,
	fingerprint, keyFingerprint, serial string, expiresAt time.Time,
	certificate []byte) (domain.HostControlIdentity, error) {
	var identity domain.HostControlIdentity
	err := s.Write(ctx, func(tx *PlatformTx) error {
		var err error
		identity, err = tx.createPendingHostControlIdentity(ctx, hostID, fingerprint,
			keyFingerprint, serial, expiresAt, certificate)
		return err
	})
	return identity, err
}

// RevokePendingHostControlIdentity invalidates one exact unfinished pairing or
// rotation identity. Repeating cleanup after activation or revocation is safe.
func (s *Platform) RevokePendingHostControlIdentity(ctx context.Context, hostID domain.HostID,
	identityID string) error {
	if hostID <= 0 || identityID == "" {
		return fmt.Errorf("%w: pending Host control identity is invalid", ErrInvalid)
	}
	return s.Write(ctx, func(tx *PlatformTx) error {
		if _, err := tx.rw.ExecContext(ctx, `UPDATE host_control_identities
			SET state = 'revoked', revoked_at = ?
			WHERE id = ? AND host_id = ? AND state = 'pending'`,
			databaseTime(tx.now), identityID, hostID); err != nil {
			return dbError(err)
		}
		return nil
	})
}

func (tx *PlatformTx) createPendingHostControlIdentity(ctx context.Context, hostID domain.HostID,
	fingerprint, keyFingerprint, serial string, expiresAt time.Time,
	certificate []byte) (domain.HostControlIdentity, error) {
	if hostID <= 0 || !controlFingerprintPattern.MatchString(fingerprint) ||
		!controlFingerprintPattern.MatchString(keyFingerprint) || !controlSerialPattern.MatchString(serial) ||
		!expiresAt.After(tx.now.Add(time.Hour)) || len(certificate) == 0 || len(certificate) > 16<<10 {
		return domain.HostControlIdentity{}, fmt.Errorf("%w: Host control certificate metadata is invalid", ErrInvalid)
	}
	host, err := tx.GetHost(ctx, hostID)
	if err != nil {
		return domain.HostControlIdentity{}, err
	}
	if host.Lifecycle != domain.HostLifecyclePending {
		return domain.HostControlIdentity{}, fmt.Errorf("%w: only a pending Host can receive an enrollment certificate", ErrConflict)
	}
	now := databaseTime(tx.now)
	if _, err := tx.rw.ExecContext(ctx, `UPDATE host_control_identities
		SET state = 'revoked', revoked_at = ? WHERE host_id = ? AND state = 'pending'`, now, hostID); err != nil {
		return domain.HostControlIdentity{}, dbError(err)
	}
	return tx.insertPendingHostControlIdentity(ctx, hostID, fingerprint,
		keyFingerprint, serial, expiresAt, certificate)
}

// CreatePendingHostControlRotation records a public certificate while the
// existing active identity remains valid. The private key stays on the Node.
func (s *Platform) CreatePendingHostControlRotation(ctx context.Context, hostID domain.HostID,
	fingerprint, keyFingerprint, serial string, expiresAt time.Time,
	certificate []byte) (domain.HostControlIdentity, error) {
	var identity domain.HostControlIdentity
	err := s.Write(ctx, func(tx *PlatformTx) error {
		host, err := tx.GetHost(ctx, hostID)
		if err != nil {
			return err
		}
		if host.Lifecycle != domain.HostLifecycleEnrolled ||
			host.InstallationID == "" {
			return fmt.Errorf("%w: only an installed Host can rotate its control certificate", ErrConflict)
		}
		var active, pending int
		if err := tx.rw.QueryRowContext(ctx, `SELECT
			COUNT(*) FILTER (WHERE state = 'active'),
			COUNT(*) FILTER (WHERE state = 'pending')
			FROM host_control_identities WHERE host_id = ?`, hostID).Scan(&active, &pending); err != nil {
			return err
		}
		if active != 1 || pending != 0 {
			return fmt.Errorf("%w: Host control identity transition is already active", ErrConflict)
		}
		identity, err = tx.insertPendingHostControlIdentity(ctx, hostID, fingerprint,
			keyFingerprint, serial, expiresAt, certificate)
		return err
	})
	return identity, err
}

// CreatePendingHostControlRepair replaces any unfinished online rotation while
// preserving the current active identity until the repaired Node reconnects.
// It persists only the public certificate; the private key remains on Node.
func (s *Platform) CreatePendingHostControlRepair(ctx context.Context, hostID domain.HostID,
	fingerprint, keyFingerprint, serial string, expiresAt time.Time,
	certificate []byte) (HostControlRepair, error) {
	var repair HostControlRepair
	err := s.Write(ctx, func(tx *PlatformTx) error {
		host, err := tx.GetHost(ctx, hostID)
		if err != nil {
			return err
		}
		if host.Lifecycle != domain.HostLifecycleEnrolled ||
			host.InstallationID == "" {
			return fmt.Errorf("%w: only an installed Host can repair its control certificate", ErrConflict)
		}
		var activeID string
		if err := tx.rw.QueryRowContext(ctx, `SELECT id FROM host_control_identities
			WHERE host_id = ? AND state = 'active'`, hostID).Scan(&activeID); err != nil {
			if errorsIsNoRows(err) {
				return fmt.Errorf("%w: active Host control identity is unavailable", ErrConflict)
			}
			return err
		}
		active, err := tx.getHostControlIdentity(ctx, hostID, activeID)
		if err != nil {
			return err
		}
		if _, err := tx.rw.ExecContext(ctx, `UPDATE host_control_identities
			SET state = 'revoked', revoked_at = ? WHERE host_id = ? AND state = 'pending'`,
			databaseTime(tx.now), hostID); err != nil {
			return dbError(err)
		}
		pending, err := tx.insertPendingHostControlIdentity(ctx, hostID, fingerprint,
			keyFingerprint, serial, expiresAt, certificate)
		if err != nil {
			return err
		}
		repair = HostControlRepair{HostID: hostID, InstallationID: host.InstallationID,
			Active: active, Pending: pending}
		return nil
	})
	return repair, err
}

func (tx *PlatformTx) insertPendingHostControlIdentity(ctx context.Context, hostID domain.HostID,
	fingerprint, keyFingerprint, serial string, expiresAt time.Time,
	certificate []byte) (domain.HostControlIdentity, error) {
	if hostID <= 0 || !controlFingerprintPattern.MatchString(fingerprint) ||
		!controlFingerprintPattern.MatchString(keyFingerprint) || !controlSerialPattern.MatchString(serial) ||
		!expiresAt.After(tx.now.Add(time.Hour)) || len(certificate) == 0 || len(certificate) > 16<<10 {
		return domain.HostControlIdentity{}, fmt.Errorf("%w: Host control certificate metadata is invalid", ErrInvalid)
	}
	now := databaseTime(tx.now)
	id, err := newID("control_identity")
	if err != nil {
		return domain.HostControlIdentity{}, err
	}
	if _, err := tx.rw.ExecContext(ctx, `INSERT INTO host_control_identities (
		id, host_id, certificate_fingerprint, key_fingerprint, certificate_serial,
		certificate_pem, state, expires_at, created_at
	) VALUES (?, ?, ?, ?, ?, ?, 'pending', ?, ?)`, id, hostID, fingerprint, keyFingerprint,
		serial, certificate, databaseTime(expiresAt.UTC()), now); err != nil {
		return domain.HostControlIdentity{}, dbError(err)
	}
	return tx.getHostControlIdentity(ctx, hostID, id)
}

// ListHostControlRenewals returns installed Hosts with an unfinished rotation
// or an active certificate entering the renewal window.
func (s *Platform) ListHostControlRenewals(ctx context.Context,
	renewBefore time.Time, after domain.HostID, limit int) ([]HostControlRenewal, error) {
	if renewBefore.IsZero() || after < 0 || limit < 1 || limit > 1024 {
		return nil, fmt.Errorf("%w: Host control renewal query is invalid", ErrInvalid)
	}
	rows, err := s.db.QueryContext(ctx, `SELECT
		host.id, host.installation_id,
		active.id, active.certificate_fingerprint, active.key_fingerprint,
		active.certificate_serial, active.certificate_pem, active.expires_at,
		active.created_at, active.activated_at,
		pending.id, pending.certificate_fingerprint, pending.key_fingerprint,
		pending.certificate_serial, pending.certificate_pem, pending.expires_at,
		pending.created_at
		FROM hosts host
		JOIN host_control_identities active ON active.host_id = host.id AND active.state = 'active'
		LEFT JOIN host_control_identities pending ON pending.host_id = host.id AND pending.state = 'pending'
		WHERE host.lifecycle = 'enrolled' AND host.installation_id <> ''
		  AND (active.expires_at <= ? OR pending.id IS NOT NULL)
		  AND host.id > ?
		ORDER BY host.id
		LIMIT ?`, databaseTime(renewBefore.UTC()), after, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	renewals := make([]HostControlRenewal, 0)
	for rows.Next() {
		var renewal HostControlRenewal
		var activeExpires, activeCreated, activeActivated time.Time
		var pendingID, pendingFingerprint, pendingKeyFingerprint, pendingSerial sql.NullString
		var pendingCertificate []byte
		var pendingExpires, pendingCreated sql.NullTime
		if err := rows.Scan(&renewal.HostID, &renewal.InstallationID,
			&renewal.Active.ID, &renewal.Active.Fingerprint, &renewal.Active.KeyFingerprint,
			&renewal.Active.Serial, &renewal.Active.Certificate, &activeExpires,
			&activeCreated, &activeActivated,
			&pendingID, &pendingFingerprint, &pendingKeyFingerprint, &pendingSerial,
			&pendingCertificate, &pendingExpires, &pendingCreated); err != nil {
			return nil, err
		}
		renewal.Active.HostID = renewal.HostID
		renewal.Active.State = domain.HostControlIdentityActive
		renewal.Active.ExpiresAt, err = readTime(activeExpires)
		if err != nil {
			return nil, err
		}
		renewal.Active.CreatedAt, err = readTime(activeCreated)
		if err != nil {
			return nil, err
		}
		activatedAt, err := readTime(activeActivated)
		if err != nil {
			return nil, err
		}
		renewal.Active.ActivatedAt = &activatedAt
		if pendingID.Valid {
			pending := domain.HostControlIdentity{
				ID: pendingID.String, HostID: renewal.HostID,
				Fingerprint: pendingFingerprint.String, KeyFingerprint: pendingKeyFingerprint.String,
				Serial: pendingSerial.String, Certificate: pendingCertificate,
				State: domain.HostControlIdentityPending,
			}
			pending.ExpiresAt, err = readTime(pendingExpires.Time)
			if err != nil {
				return nil, err
			}
			pending.CreatedAt, err = readTime(pendingCreated.Time)
			if err != nil {
				return nil, err
			}
			renewal.Pending = &pending
		}
		renewals = append(renewals, renewal)
	}
	return renewals, rows.Err()
}

// CommitHostControlRotation atomically switches the exact old/new pair and
// appends the system audit fact. A stale worker cannot revoke a newer active
// identity.
func (s *Platform) CommitHostControlRotation(ctx context.Context, hostID domain.HostID,
	activeID, pendingID string) error {
	if hostID <= 0 || activeID == "" || pendingID == "" || activeID == pendingID {
		return fmt.Errorf("%w: Host control rotation identity is invalid", ErrInvalid)
	}
	return s.Write(ctx, func(tx *PlatformTx) error {
		active, pending, err := tx.SwitchHostControlIdentity(ctx, hostID, activeID, pendingID)
		if err != nil {
			return err
		}
		before, _ := json.Marshal(map[string]string{"fingerprint": active.Fingerprint})
		after, _ := json.Marshal(map[string]string{"fingerprint": pending.Fingerprint})
		_, err = tx.AppendAudit(ctx, AuditCreate{
			RequestID: "control-renewal:" + pending.ID,
			Actor:     domain.PrincipalRef{Kind: domain.PrincipalKindSystem, ID: "control-renewal"},
			Action:    "host.control_identity.rotated",
			Resource: domain.ResourceRef{Kind: domain.ResourceKindHost,
				ID: strconv.FormatInt(int64(hostID), 10)},
			HostID: hostID, Before: before, After: after, Result: domain.AuditSucceeded,
		})
		return err
	})
}

// SwitchHostControlIdentity atomically commits one exact active/pending pair.
// Callers add their domain-specific Audit fact in the same transaction.
func (tx *PlatformTx) SwitchHostControlIdentity(ctx context.Context, hostID domain.HostID,
	activeID, pendingID string) (domain.HostControlIdentity, domain.HostControlIdentity, error) {
	if hostID <= 0 || activeID == "" || pendingID == "" || activeID == pendingID {
		return domain.HostControlIdentity{}, domain.HostControlIdentity{},
			fmt.Errorf("%w: Host control identity transition is invalid", ErrInvalid)
	}
	var storedActive string
	if err := tx.rw.QueryRowContext(ctx, `SELECT id FROM host_control_identities
		WHERE host_id = ? AND state = 'active'`, hostID).Scan(&storedActive); err != nil {
		return domain.HostControlIdentity{}, domain.HostControlIdentity{}, err
	}
	if storedActive == pendingID {
		active, activeErr := tx.getHostControlIdentity(ctx, hostID, activeID)
		pending, pendingErr := tx.getHostControlIdentity(ctx, hostID, pendingID)
		if activeErr != nil || pendingErr != nil || active.State != domain.HostControlIdentityRevoked ||
			pending.State != domain.HostControlIdentityActive {
			return domain.HostControlIdentity{}, domain.HostControlIdentity{},
				fmt.Errorf("%w: committed Host control identity pair differs", ErrConflict)
		}
		return active, pending, nil
	}
	if storedActive != activeID {
		return domain.HostControlIdentity{}, domain.HostControlIdentity{},
			fmt.Errorf("%w: active Host control identity changed", ErrConflict)
	}
	active, err := tx.getHostControlIdentity(ctx, hostID, activeID)
	if err != nil {
		return domain.HostControlIdentity{}, domain.HostControlIdentity{}, err
	}
	pending, err := tx.getHostControlIdentity(ctx, hostID, pendingID)
	if err != nil {
		return domain.HostControlIdentity{}, domain.HostControlIdentity{}, err
	}
	if pending.State != domain.HostControlIdentityPending {
		return domain.HostControlIdentity{}, domain.HostControlIdentity{},
			fmt.Errorf("%w: pending Host control identity changed", ErrConflict)
	}
	if err := tx.ActivateHostControlIdentity(ctx, hostID, pendingID); err != nil {
		return domain.HostControlIdentity{}, domain.HostControlIdentity{}, err
	}
	return active, pending, nil
}

// ActivateHostControlIdentity commits the exact certificate only after the
// same transaction has enrolled the installation reached through it.
func (tx *PlatformTx) ActivateHostControlIdentity(ctx context.Context, hostID domain.HostID, identityID string) error {
	host, err := tx.GetHost(ctx, hostID)
	if err != nil {
		return err
	}
	if host.Lifecycle != domain.HostLifecycleEnrolled ||
		host.InstallationID == "" {
		return fmt.Errorf("%w: Host must be installed before its control certificate is activated", ErrConflict)
	}
	now := databaseTime(tx.now)
	if _, err := tx.rw.ExecContext(ctx, `UPDATE host_control_identities
		SET state = 'revoked', revoked_at = ? WHERE host_id = ? AND state = 'active'`, now, hostID); err != nil {
		return dbError(err)
	}
	result, err := tx.rw.ExecContext(ctx, `UPDATE host_control_identities
		SET state = 'active', activated_at = ?
		WHERE id = ? AND host_id = ? AND state = 'pending' AND expires_at > ?`,
		now, identityID, hostID, now)
	if err != nil {
		return dbError(err)
	}
	if err := requireChanged(result); err != nil {
		return fmt.Errorf("%w: pending Host control certificate is unavailable", ErrConflict)
	}
	return nil
}

// RevokeHostControlIdentities invalidates every certificate before the Host
// tombstone is committed. Immutable rows remain as an audit fact.
func (tx *PlatformTx) RevokeHostControlIdentities(ctx context.Context, hostID domain.HostID) error {
	if hostID <= 0 {
		return fmt.Errorf("%w: Host control identity is invalid", ErrInvalid)
	}
	_, err := tx.rw.ExecContext(ctx, `UPDATE host_control_identities
		SET state = 'revoked', revoked_at = ?
		WHERE host_id = ? AND state IN ('pending', 'active')`, databaseTime(tx.now), hostID)
	return dbError(err)
}

// AuthorizeNodeControl checks mTLS identity when registering a lane and before
// opening each logical RPC. An installed Host may use its active or single pending
// certificate so a crash between local promotion and Panel activation heals.
func (s *Platform) AuthorizeNodeControl(ctx context.Context, hostID domain.HostID,
	installationID, fingerprint string) error {
	if hostID <= 0 || !controlFingerprintPattern.MatchString(fingerprint) || installationID == "" {
		return fmt.Errorf("%w: Node control identity is invalid", ErrInvalid)
	}
	var lifecycle domain.HostLifecycle
	var storedInstallation string
	var state domain.HostControlIdentityState
	var expiresRaw time.Time
	err := s.db.QueryRowContext(ctx, `SELECT host.lifecycle, host.installation_id,
		identity.state, identity.expires_at
		FROM hosts host JOIN host_control_identities identity ON identity.host_id = host.id
		WHERE host.id = ? AND identity.certificate_fingerprint = ?`, hostID, fingerprint).
		Scan(&lifecycle, &storedInstallation, &state, &expiresRaw)
	if errorsIsNoRows(err) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	expiresAt, err := readTime(expiresRaw)
	if err != nil {
		return err
	}
	if !time.Now().UTC().Before(expiresAt) {
		return fmt.Errorf("%w: Node control certificate is expired", ErrConflict)
	}
	switch lifecycle {
	case domain.HostLifecyclePending:
		if state != domain.HostControlIdentityPending || storedInstallation != "" {
			return fmt.Errorf("%w: pending Node control identity is not current", ErrConflict)
		}
	case domain.HostLifecycleEnrolled:
		if (state != domain.HostControlIdentityActive && state != domain.HostControlIdentityPending) ||
			storedInstallation != installationID {
			return fmt.Errorf("%w: active Node control identity differs from Host", ErrConflict)
		}
	default:
		return fmt.Errorf("%w: removed Host cannot connect", ErrConflict)
	}
	return nil
}

func (tx *PlatformTx) getHostControlIdentity(ctx context.Context, hostID domain.HostID,
	identityID string) (domain.HostControlIdentity, error) {
	var identity domain.HostControlIdentity
	var expiresRaw, createdRaw time.Time
	var activatedRaw, revokedRaw sql.NullTime
	err := tx.rw.QueryRowContext(ctx, `SELECT id, host_id, certificate_fingerprint,
		key_fingerprint, certificate_serial, certificate_pem, state,
		expires_at, created_at, activated_at, revoked_at
		FROM host_control_identities WHERE id = ? AND host_id = ?`, identityID, hostID).Scan(
		&identity.ID, &identity.HostID, &identity.Fingerprint, &identity.KeyFingerprint,
		&identity.Serial, &identity.Certificate, &identity.State, &expiresRaw, &createdRaw,
		&activatedRaw, &revokedRaw)
	if errorsIsNoRows(err) {
		return domain.HostControlIdentity{}, ErrNotFound
	}
	if err != nil {
		return domain.HostControlIdentity{}, err
	}
	identity.ExpiresAt, err = readTime(expiresRaw)
	if err != nil {
		return domain.HostControlIdentity{}, err
	}
	identity.CreatedAt, err = readTime(createdRaw)
	if err != nil {
		return domain.HostControlIdentity{}, err
	}
	identity.ActivatedAt, err = timePtr(activatedRaw)
	if err != nil {
		return domain.HostControlIdentity{}, err
	}
	identity.RevokedAt, err = timePtr(revokedRaw)
	return identity, err
}
