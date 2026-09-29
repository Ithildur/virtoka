package store

import (
	"context"
	"crypto/sha256"
	"fmt"
	"time"

	"github.com/Ithildur/virtoka/internal/credential"
	"github.com/Ithildur/virtoka/internal/domain"
)

const maximumMFAEnrollmentAttempts = 5

// MFAEnrollmentChallenge is a short-lived, password-authorized setup fact.
// Its bearer token and TOTP seed never appear in this metadata value.
type MFAEnrollmentChallenge struct {
	ID            string
	PrincipalKind domain.PrincipalKind
	PrincipalID   string
	Attempts      uint8
	CreatedAt     time.Time
	ExpiresAt     time.Time
}

// ReplaceMFAEnrollmentChallenge invalidates any older setup bearer for the
// principal and stores the new seed encrypted under purpose-bound AAD. The
// password proof and privileged role must still be current when it is issued.
func (tx *PlatformTx) ReplaceMFAEnrollmentChallenge(ctx context.Context, kind domain.PrincipalKind,
	principalID, passwordHash string, tokenHash [sha256.Size]byte, seed string, expiresAt time.Time) (MFAEnrollmentChallenge, error) {
	if err := tx.RequirePassword(ctx, kind, principalID, passwordHash); err != nil {
		return MFAEnrollmentChallenge{}, err
	}
	role, err := tx.PrincipalRole(ctx, kind, principalID)
	if err != nil {
		return MFAEnrollmentChallenge{}, err
	}
	if role != domain.RoleAdministrator && role != domain.RoleOperator {
		return MFAEnrollmentChallenge{}, ErrNotFound
	}
	if seed == "" || !expiresAt.After(tx.now) || expiresAt.After(tx.now.Add(30*time.Minute)) {
		return MFAEnrollmentChallenge{}, fmt.Errorf("%w: MFA enrollment lifetime is invalid", ErrInvalid)
	}
	var existing bool
	if err := tx.rw.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM mfa_credentials
		WHERE principal_kind = ? AND principal_id = ?)`, kind, principalID).Scan(&existing); err != nil {
		return MFAEnrollmentChallenge{}, err
	}
	if existing {
		return MFAEnrollmentChallenge{}, fmt.Errorf("%w: MFA is already enabled", ErrConflict)
	}
	id, err := newID("mfa-enrollment")
	if err != nil {
		return MFAEnrollmentChallenge{}, err
	}
	envelope, err := tx.keyring.Seal("mfa-enrollment-seed", []string{string(kind), principalID, id}, []byte(seed))
	if err != nil {
		return MFAEnrollmentChallenge{}, err
	}
	if _, err := tx.rw.ExecContext(ctx, `DELETE FROM mfa_enrollment_challenges
		WHERE principal_kind = ? AND principal_id = ?`, kind, principalID); err != nil {
		return MFAEnrollmentChallenge{}, err
	}
	_, err = tx.rw.ExecContext(ctx, `INSERT INTO mfa_enrollment_challenges (
		id, principal_kind, principal_id, token_hash, seed_ciphertext,
		cipher_version, key_version, attempts, created_at, expires_at
	) VALUES (?, ?, ?, ?, ?, ?, ?, 0, ?, ?)`, id, kind, principalID, tokenHash[:],
		envelope.Ciphertext, envelope.CipherVersion, envelope.KeyVersion,
		databaseTime(tx.now), databaseTime(expiresAt))
	if err != nil {
		return MFAEnrollmentChallenge{}, dbError(err)
	}
	return MFAEnrollmentChallenge{ID: id, PrincipalKind: kind, PrincipalID: principalID,
		CreatedAt: tx.now, ExpiresAt: expiresAt}, nil
}

// MFAEnrollmentSeed opens one unexpired setup challenge inside the caller's
// transaction so verification and consumption cannot race.
func (tx *PlatformTx) MFAEnrollmentSeed(ctx context.Context, tokenHash [sha256.Size]byte) (MFAEnrollmentChallenge, []byte, error) {
	var challenge MFAEnrollmentChallenge
	var ciphertext []byte
	var cipherVersion, keyVersion uint32
	var createdAt, expiresAt time.Time
	err := tx.rw.QueryRowContext(ctx, `SELECT id, principal_kind, principal_id,
		seed_ciphertext, cipher_version, key_version, attempts, created_at, expires_at
		FROM mfa_enrollment_challenges WHERE token_hash = ?`, tokenHash[:]).Scan(
		&challenge.ID, &challenge.PrincipalKind, &challenge.PrincipalID, &ciphertext,
		&cipherVersion, &keyVersion, &challenge.Attempts, &createdAt, &expiresAt)
	if errorsIsNoRows(err) {
		return MFAEnrollmentChallenge{}, nil, ErrNotFound
	}
	if err != nil {
		return MFAEnrollmentChallenge{}, nil, err
	}
	challenge.CreatedAt, err = readTime(createdAt)
	if err != nil {
		return MFAEnrollmentChallenge{}, nil, err
	}
	challenge.ExpiresAt, err = readTime(expiresAt)
	if err != nil {
		return MFAEnrollmentChallenge{}, nil, err
	}
	if !challenge.ExpiresAt.After(tx.now) || challenge.Attempts >= maximumMFAEnrollmentAttempts {
		if _, err := tx.rw.ExecContext(ctx, `DELETE FROM mfa_enrollment_challenges WHERE id = ?`, challenge.ID); err != nil {
			return MFAEnrollmentChallenge{}, nil, dbError(err)
		}
		return MFAEnrollmentChallenge{}, nil, ErrNotFound
	}
	seed, err := tx.keyring.Open(credential.Envelope{CipherVersion: cipherVersion,
		KeyVersion: keyVersion, Ciphertext: ciphertext}, "mfa-enrollment-seed",
		[]string{string(challenge.PrincipalKind), challenge.PrincipalID, challenge.ID})
	if err != nil {
		return MFAEnrollmentChallenge{}, nil, err
	}
	return challenge, seed, nil
}

// RejectMFAEnrollmentAttempt consumes one bounded verification attempt.
func (tx *PlatformTx) RejectMFAEnrollmentAttempt(ctx context.Context, id string) error {
	result, err := tx.rw.ExecContext(ctx, `UPDATE mfa_enrollment_challenges
		SET attempts = attempts + 1 WHERE id = ? AND attempts < ?`, id, maximumMFAEnrollmentAttempts)
	if err != nil {
		return dbError(err)
	}
	return requireChanged(result)
}

// ConsumeMFAEnrollmentChallenge invalidates the setup bearer after EnableTOTP
// succeeded in the same transaction.
func (tx *PlatformTx) ConsumeMFAEnrollmentChallenge(ctx context.Context, id string) error {
	result, err := tx.rw.ExecContext(ctx, `DELETE FROM mfa_enrollment_challenges WHERE id = ?`, id)
	if err != nil {
		return dbError(err)
	}
	return requireChanged(result)
}
