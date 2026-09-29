package store

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"fmt"
	"slices"
	"time"

	"github.com/Ithildur/virtoka/internal/credential"
	"github.com/Ithildur/virtoka/internal/domain"
)

// WebSessionCreate contains hashes of one-time generated browser secrets.
type WebSessionCreate struct {
	PrincipalKind   domain.PrincipalKind
	PrincipalID     string
	TokenHash       [sha256.Size]byte
	CSRFHash        [sha256.Size]byte
	ExpiresAt       time.Time
	AuthenticatedAt time.Time
}

// PlatformAPITokenCreate contains authorization metadata and a bearer-token hash.
type PlatformAPITokenCreate struct {
	OwnerPrincipalKind domain.PrincipalKind
	OwnerPrincipalID   string
	Name               string
	Prefix             string
	TokenHash          [sha256.Size]byte
	Role               domain.Role
	Scopes             []string
	OwnerScopeID       domain.UserID
	ExpiresAt          *time.Time
}

// CreateWebSession persists only opaque-token hashes.
func (tx *PlatformTx) CreateWebSession(ctx context.Context, input WebSessionCreate) (domain.WebSession, error) {
	if err := tx.requireActivePrincipal(ctx, input.PrincipalKind, input.PrincipalID); err != nil {
		return domain.WebSession{}, err
	}
	if input.ExpiresAt.IsZero() || input.AuthenticatedAt.IsZero() ||
		!input.ExpiresAt.After(tx.now) || input.AuthenticatedAt.After(tx.now) {
		return domain.WebSession{}, fmt.Errorf("%w: session expiry or authentication time is invalid", ErrInvalid)
	}
	id, err := newID("session")
	if err != nil {
		return domain.WebSession{}, err
	}
	_, err = tx.rw.ExecContext(ctx, `INSERT INTO web_sessions (
		id, principal_kind, principal_id, token_hash, csrf_hash, created_at,
		rotated_at, last_seen_at, expires_at, authenticated_at
	) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		id, input.PrincipalKind, input.PrincipalID, input.TokenHash[:], input.CSRFHash[:],
		databaseTime(tx.now), databaseTime(tx.now), databaseTime(tx.now), databaseTime(input.ExpiresAt),
		databaseTime(input.AuthenticatedAt))
	if err != nil {
		return domain.WebSession{}, dbError(err)
	}
	return domain.WebSession{
		ID: id, PrincipalKind: input.PrincipalKind, PrincipalID: input.PrincipalID,
		CreatedAt: tx.now, RotatedAt: tx.now, LastSeenAt: tx.now,
		ExpiresAt: input.ExpiresAt.UTC(), AuthenticatedAt: input.AuthenticatedAt.UTC(),
	}, nil
}

// PrincipalBySessionHash authenticates a browser ticket and its optional tab identity.
func (s *Platform) PrincipalBySessionHash(ctx context.Context, hash [sha256.Size]byte, targetID domain.UserID, now time.Time) (domain.AuthPrincipal, domain.WebSession, [sha256.Size]byte, error) {
	return s.webSession(ctx, hash[:], "", targetID, now)
}

// PrincipalBySessionID revalidates a console lease without retaining its bearer cookie.
func (s *Platform) PrincipalBySessionID(ctx context.Context, id string, targetID domain.UserID, now time.Time) (domain.AuthPrincipal, error) {
	principal, _, _, err := s.webSession(ctx, nil, id, targetID, now)
	return principal, err
}

func (s *Platform) webSession(ctx context.Context, hash []byte, id string, targetID domain.UserID, now time.Time) (domain.AuthPrincipal, domain.WebSession, [sha256.Size]byte, error) {
	match := "session.id = @id"
	if hash != nil {
		match = "(session.token_hash = @hash OR (session.previous_token_hash = @hash AND session.previous_token_expires_at > @now))"
	}
	// A rejected target must never fall back to the administrator.
	row := s.db.QueryRowContext(ctx, `SELECT
		session.id, session.principal_kind, session.principal_id,
		CASE WHEN session.previous_token_hash = @hash THEN session.previous_csrf_hash ELSE session.csrf_hash END,
		session.created_at, session.rotated_at, session.last_seen_at, session.expires_at, session.authenticated_at,
		COALESCE(target.last_name, account.last_name), COALESCE(target.role, account.role)
		FROM web_sessions session
		JOIN users account ON account.id = session.principal_id AND account.lifecycle = 'active'
		LEFT JOIN users target ON target.id = @target AND target.role = 'user' AND target.lifecycle = 'active'
		WHERE session.revoked_at IS NULL AND session.expires_at > @now
		  AND (@target = '' OR (account.role = 'administrator' AND target.id IS NOT NULL))
		  AND `+match, sql.Named("hash", hash), sql.Named("id", id), sql.Named("target", targetID), sql.Named("now", databaseTime(now)))
	var session domain.WebSession
	var principal domain.AuthPrincipal
	var csrf []byte
	if err := row.Scan(&session.ID, &session.PrincipalKind, &session.PrincipalID, &csrf,
		&session.CreatedAt, &session.RotatedAt, &session.LastSeenAt, &session.ExpiresAt, &session.AuthenticatedAt,
		&principal.DisplayName, &principal.Role); err != nil {
		if errorsIsNoRows(err) {
			return domain.AuthPrincipal{}, domain.WebSession{}, [sha256.Size]byte{}, ErrNotFound
		}
		return domain.AuthPrincipal{}, domain.WebSession{}, [sha256.Size]byte{}, fmt.Errorf("read web session: %w", err)
	}
	if len(csrf) != sha256.Size {
		return domain.AuthPrincipal{}, domain.WebSession{}, [sha256.Size]byte{}, ErrNotFound
	}
	for _, timestamp := range []*time.Time{&session.CreatedAt, &session.RotatedAt, &session.LastSeenAt, &session.ExpiresAt, &session.AuthenticatedAt} {
		parsed, err := readTime(*timestamp)
		if err != nil {
			return domain.AuthPrincipal{}, domain.WebSession{}, [sha256.Size]byte{}, err
		}
		*timestamp = parsed
	}
	principal.Kind, principal.ID = session.PrincipalKind, session.PrincipalID
	principal.SessionID, principal.AuthenticatedAt = session.ID, session.AuthenticatedAt
	if targetID != "" {
		principal.ImpersonatorID = session.PrincipalID
		principal.ID = string(targetID)
	}
	if principal.Role == domain.RoleUser {
		principal.OwnerScopeID = domain.UserID(principal.ID)
	}
	return principal, session, [sha256.Size]byte(csrf), nil
}

// RenewWebSession atomically replaces both browser bearer hashes and starts a
// fresh ticket lifetime. Requiring the exact current hash prevents concurrent
// renewals from restoring an older token.
func (tx *PlatformTx) RenewWebSession(ctx context.Context, id string, previousTokenHash, tokenHash, csrfHash [sha256.Size]byte, lifetime, grace time.Duration) error {
	if lifetime <= 0 || grace <= 0 || grace > 2*time.Minute {
		return fmt.Errorf("%w: session renewal lifetime or grace is invalid", ErrInvalid)
	}
	result, err := tx.rw.ExecContext(ctx, `UPDATE web_sessions SET
		previous_token_hash = token_hash, previous_token_expires_at = ?, previous_csrf_hash = csrf_hash,
		token_hash = ?, csrf_hash = ?, rotated_at = ?, last_seen_at = ?, expires_at = ?
		WHERE id = ? AND token_hash = ? AND revoked_at IS NULL
		  AND expires_at > ?`,
		databaseTime(tx.now.Add(grace)), tokenHash[:], csrfHash[:], databaseTime(tx.now), databaseTime(tx.now), databaseTime(tx.now.Add(lifetime)), id,
		previousTokenHash[:], databaseTime(tx.now))
	if err != nil {
		return dbError(err)
	}
	return requireChanged(result)
}

// AuthenticateWebSession updates the authentication time of an active session.
func (tx *PlatformTx) AuthenticateWebSession(ctx context.Context, session domain.WebSession) error {
	result, err := tx.rw.ExecContext(ctx, `UPDATE web_sessions SET authenticated_at = ?
		WHERE id = ? AND principal_kind = ? AND principal_id = ? AND revoked_at IS NULL AND expires_at > ?`,
		databaseTime(tx.now), session.ID, session.PrincipalKind, session.PrincipalID, databaseTime(tx.now))
	if err != nil {
		return dbError(err)
	}
	return requireChanged(result)
}

// RevokeWebSession invalidates a browser session without deleting its security history.
func (tx *PlatformTx) RevokeWebSession(ctx context.Context, id string) error {
	result, err := tx.rw.ExecContext(ctx, `UPDATE web_sessions SET revoked_at = ? WHERE id = ? AND revoked_at IS NULL`, databaseTime(tx.now), id)
	if err != nil {
		return dbError(err)
	}
	return requireChanged(result)
}

// CreateAPIToken persists a Public API bearer hash and bounded authorization.
func (tx *PlatformTx) CreatePlatformAPIToken(ctx context.Context, input PlatformAPITokenCreate) (domain.APIToken, error) {
	if err := tx.requireActivePrincipal(ctx, input.OwnerPrincipalKind, input.OwnerPrincipalID); err != nil {
		return domain.APIToken{}, err
	}
	if err := validateDisplayName(input.Name, "API token name"); err != nil {
		return domain.APIToken{}, err
	}
	if input.Prefix == "" || len(input.Prefix) > 32 || !validRole(input.Role) {
		return domain.APIToken{}, fmt.Errorf("%w: API token prefix or role is invalid", ErrInvalid)
	}
	scopes, err := canonicalScopes(input.Scopes)
	if err != nil {
		return domain.APIToken{}, err
	}
	ownerRole, err := tx.principalRole(ctx, input.OwnerPrincipalKind, input.OwnerPrincipalID)
	if err != nil {
		return domain.APIToken{}, err
	}
	if !canDelegateTokenRole(ownerRole, input.Role) {
		return domain.APIToken{}, fmt.Errorf("%w: API token role exceeds its owner", ErrInvalid)
	}
	if err := validateTokenBoundary(input.OwnerPrincipalID, input.Role, scopes, input.OwnerScopeID); err != nil {
		return domain.APIToken{}, err
	}
	if input.ExpiresAt != nil && !input.ExpiresAt.After(tx.now) {
		return domain.APIToken{}, fmt.Errorf("%w: API token expiry must be in the future", ErrInvalid)
	}
	id, err := newID("token")
	if err != nil {
		return domain.APIToken{}, err
	}
	rawScopes, err := json.Marshal(scopes)
	if err != nil {
		return domain.APIToken{}, err
	}
	_, err = tx.rw.ExecContext(ctx, `INSERT INTO api_tokens (
		id, owner_principal_kind, owner_principal_id, name, prefix, token_hash,
		role, scopes_json, owner_scope_id, created_at, expires_at
	) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		id, input.OwnerPrincipalKind, input.OwnerPrincipalID, input.Name, input.Prefix,
		input.TokenHash[:], input.Role, string(rawScopes), input.OwnerScopeID,
		databaseTime(tx.now), dbTimePtr(input.ExpiresAt))
	if err != nil {
		return domain.APIToken{}, dbError(err)
	}
	return domain.APIToken{
		ID:                 id,
		OwnerPrincipalKind: input.OwnerPrincipalKind,
		OwnerPrincipalID:   input.OwnerPrincipalID,
		Name:               input.Name,
		Prefix:             input.Prefix,
		Role:               input.Role,
		Scopes:             scopes,
		OwnerScopeID:       input.OwnerScopeID,
		CreatedAt:          tx.now,
		ExpiresAt:          input.ExpiresAt,
	}, nil
}

const apiTokenMetadata = `SELECT id, owner_principal_kind, owner_principal_id, name, prefix, role,
	scopes_json, owner_scope_id, created_at, expires_at, last_used_at, revoked_at FROM api_tokens`

// ListPlatformAPITokens returns only metadata owned by one account. Bearer
// hashes never leave the authentication store.
func (s *Platform) ListPlatformAPITokens(ctx context.Context, ownerKind domain.PrincipalKind, ownerID, after string, limit int) ([]domain.APIToken, error) {
	if ownerKind != domain.PrincipalKindUser ||
		ownerID == "" || len(after) > 256 || limit < 1 || limit > 200 {
		return nil, fmt.Errorf("%w: API token page is invalid", ErrInvalid)
	}
	rows, err := s.db.QueryContext(ctx, apiTokenMetadata+`
		WHERE owner_principal_kind = ? AND owner_principal_id = ? AND id > ?
		ORDER BY id LIMIT ?`, ownerKind, ownerID, after, limit)
	if err != nil {
		return nil, err
	}
	return collectRows(rows, limit, scanPlatformAPIToken)
}

// GetPlatformAPIToken returns one bearer-free token metadata record.
func (s *Platform) GetPlatformAPIToken(ctx context.Context, id string) (domain.APIToken, error) {
	if id == "" || len(id) > 256 {
		return domain.APIToken{}, ErrNotFound
	}
	token, err := scanPlatformAPIToken(s.db.QueryRowContext(ctx, apiTokenMetadata+" WHERE id = ?", id))
	if errorsIsNoRows(err) {
		return domain.APIToken{}, ErrNotFound
	}
	return token, err
}

func scanPlatformAPIToken(row scanner) (domain.APIToken, error) {
	var token domain.APIToken
	var scopesJSON []byte
	var createdAt time.Time
	var expiresAt, lastUsedAt, revokedAt sql.NullTime
	if err := row.Scan(
		&token.ID, &token.OwnerPrincipalKind, &token.OwnerPrincipalID, &token.Name,
		&token.Prefix, &token.Role, &scopesJSON, &token.OwnerScopeID, &createdAt,
		&expiresAt, &lastUsedAt, &revokedAt,
	); err != nil {
		return domain.APIToken{}, err
	}
	var err error
	if token.CreatedAt, err = readTime(createdAt); err != nil {
		return domain.APIToken{}, err
	}
	if token.ExpiresAt, err = timePtr(expiresAt); err != nil {
		return domain.APIToken{}, err
	}
	if token.LastUsedAt, err = timePtr(lastUsedAt); err != nil {
		return domain.APIToken{}, err
	}
	if token.RevokedAt, err = timePtr(revokedAt); err != nil {
		return domain.APIToken{}, err
	}
	if err := json.Unmarshal(scopesJSON, &token.Scopes); err != nil {
		return domain.APIToken{}, fmt.Errorf("decode API token scopes: %w", err)
	}
	return token, nil
}

// PrincipalByAPITokenHash authenticates an active Public API token.
func (s *Platform) PrincipalByAPITokenHash(ctx context.Context, hash [sha256.Size]byte, now time.Time) (domain.AuthPrincipal, domain.APIToken, error) {
	row := s.db.QueryRowContext(ctx, `SELECT
		token.id, token.owner_principal_kind, token.owner_principal_id, token.name,
		token.prefix, token.role, token.scopes_json, token.owner_scope_id,
		token.created_at, token.expires_at, token.last_used_at, token.revoked_at,
		account.last_name, account.lifecycle
		FROM api_tokens token
		JOIN users account ON account.id = token.owner_principal_id
		WHERE token.token_hash = ?`, hash[:])
	var token domain.APIToken
	var scopesJSON string
	var createdAt time.Time
	var expiresAt, lastUsedAt, revokedAt sql.NullTime
	var displayName string
	var lifecycle domain.UserLifecycle
	if err := row.Scan(
		&token.ID, &token.OwnerPrincipalKind, &token.OwnerPrincipalID, &token.Name,
		&token.Prefix, &token.Role, &scopesJSON, &token.OwnerScopeID,
		&createdAt, &expiresAt, &lastUsedAt, &revokedAt, &displayName, &lifecycle,
	); err != nil {
		if errorsIsNoRows(err) {
			return domain.AuthPrincipal{}, domain.APIToken{}, ErrNotFound
		}
		return domain.AuthPrincipal{}, domain.APIToken{}, fmt.Errorf("read API token: %w", err)
	}
	if revokedAt.Valid || lifecycle != domain.UserLifecycleActive {
		return domain.AuthPrincipal{}, domain.APIToken{}, ErrNotFound
	}
	var err error
	token.CreatedAt, err = readTime(createdAt)
	if err != nil {
		return domain.AuthPrincipal{}, domain.APIToken{}, err
	}
	token.ExpiresAt, err = timePtr(expiresAt)
	if err != nil {
		return domain.AuthPrincipal{}, domain.APIToken{}, err
	}
	if token.ExpiresAt != nil && !now.UTC().Before(*token.ExpiresAt) {
		return domain.AuthPrincipal{}, domain.APIToken{}, ErrNotFound
	}
	token.LastUsedAt, err = timePtr(lastUsedAt)
	if err != nil {
		return domain.AuthPrincipal{}, domain.APIToken{}, err
	}
	if err := json.Unmarshal([]byte(scopesJSON), &token.Scopes); err != nil {
		return domain.AuthPrincipal{}, domain.APIToken{}, fmt.Errorf("decode API token scopes: %w", err)
	}
	principal := domain.AuthPrincipal{
		Kind:            domain.PrincipalKindAPIToken,
		ID:              token.ID,
		DisplayName:     displayName,
		Role:            token.Role,
		OwnerScopeID:    token.OwnerScopeID,
		TokenID:         token.ID,
		Scopes:          slices.Clone(token.Scopes),
		AuthenticatedAt: now.UTC(),
	}
	return principal, token, nil
}

// SampleAPITokenActivity records diagnostic activity without joining business transactions.
func (s *Platform) SampleAPITokenActivity(ctx context.Context, id string, at, cutoff time.Time) {
	// The database logger reports write errors. A busy token row can be sampled on a later request.
	stamp := databaseTime(at)
	_, _ = s.db.ExecContext(ctx, `UPDATE api_tokens SET last_used_at = ?
		WHERE id = (SELECT id FROM api_tokens WHERE id = ? AND revoked_at IS NULL
			AND (expires_at IS NULL OR expires_at > ?)
			AND (last_used_at IS NULL OR last_used_at <= ?) FOR UPDATE SKIP LOCKED)`,
		stamp, id, stamp, databaseTime(cutoff))
}

// RevokeAPIToken permanently invalidates a bearer value.
func (tx *PlatformTx) RevokeAPIToken(ctx context.Context, id string) error {
	result, err := tx.rw.ExecContext(ctx, `UPDATE api_tokens SET revoked_at = ? WHERE id = ? AND revoked_at IS NULL`, databaseTime(tx.now), id)
	if err != nil {
		return dbError(err)
	}
	return requireChanged(result)
}

// EnableTOTP encrypts the seed and stores only recovery-code hashes. Recovery
// codes are optional; when present they are created as one bounded set.
func (tx *PlatformTx) EnableTOTP(ctx context.Context, kind domain.PrincipalKind, principalID string, seed string, recoveryHashes [][sha256.Size]byte) (domain.MFACredential, error) {
	if err := tx.requireActivePrincipal(ctx, kind, principalID); err != nil {
		return domain.MFACredential{}, err
	}
	if seed == "" || len(recoveryHashes) != 0 && (len(recoveryHashes) < 6 || len(recoveryHashes) > 20) {
		return domain.MFACredential{}, fmt.Errorf("%w: TOTP seed is required and recovery codes must be absent or contain 6 to 20 entries", ErrInvalid)
	}
	id, err := newID("mfa")
	if err != nil {
		return domain.MFACredential{}, err
	}
	envelope, err := tx.keyring.Seal("totp-seed", []string{string(kind), principalID, id}, []byte(seed))
	if err != nil {
		return domain.MFACredential{}, err
	}
	_, err = tx.rw.ExecContext(ctx, `INSERT INTO mfa_credentials (
		id, principal_kind, principal_id, seed_ciphertext, cipher_version,
		key_version, enabled_at
	) VALUES (?, ?, ?, ?, ?, ?, ?)`,
		id, kind, principalID, envelope.Ciphertext, envelope.CipherVersion,
		envelope.KeyVersion, databaseTime(tx.now))
	if err != nil {
		return domain.MFACredential{}, dbError(err)
	}
	for _, hash := range recoveryHashes {
		codeID, err := newID("recovery")
		if err != nil {
			return domain.MFACredential{}, err
		}
		if _, err := tx.rw.ExecContext(ctx, `INSERT INTO mfa_recovery_codes (
			id, credential_id, code_hash, created_at
		) VALUES (?, ?, ?, ?)`, codeID, id, hash[:], databaseTime(tx.now)); err != nil {
			return domain.MFACredential{}, dbError(err)
		}
	}
	return domain.MFACredential{
		ID:            id,
		PrincipalKind: kind,
		PrincipalID:   principalID,
		EnabledAt:     tx.now,
	}, nil
}

// TOTPSecret decrypts an MFA seed only for immediate verification.
func (s *Platform) TOTPSecret(ctx context.Context, kind domain.PrincipalKind, principalID string) (domain.MFACredential, []byte, error) {
	var credential domain.MFACredential
	var ciphertext []byte
	var cipherVersion, keyVersion uint32
	var enabledAt time.Time
	if err := s.db.QueryRowContext(ctx, `SELECT
		id, principal_kind, principal_id, seed_ciphertext, cipher_version,
		key_version, enabled_at, last_used_step
		FROM mfa_credentials WHERE principal_kind = ? AND principal_id = ?`, kind, principalID).Scan(
		&credential.ID, &credential.PrincipalKind, &credential.PrincipalID, &ciphertext,
		&cipherVersion, &keyVersion, &enabledAt, &credential.LastUsedStep,
	); err != nil {
		if errorsIsNoRows(err) {
			return domain.MFACredential{}, nil, ErrNotFound
		}
		return domain.MFACredential{}, nil, fmt.Errorf("read MFA credential: %w", err)
	}
	var err error
	credential.EnabledAt, err = readTime(enabledAt)
	if err != nil {
		return domain.MFACredential{}, nil, err
	}
	seed, err := s.keyring.Open(credentialEnvelope(cipherVersion, keyVersion, ciphertext), "totp-seed", []string{string(kind), principalID, credential.ID})
	if err != nil {
		return domain.MFACredential{}, nil, err
	}
	return credential, seed, nil
}

// RequireMFACredential verifies that the MFA identity used during authentication
// is still current. An empty credential ID proves that MFA remains disabled.
func (tx *PlatformTx) RequireMFACredential(ctx context.Context, kind domain.PrincipalKind, principalID, credentialID string) error {
	var current string
	if err := tx.rw.QueryRowContext(ctx, `SELECT COALESCE((SELECT id FROM mfa_credentials
		WHERE principal_kind = ? AND principal_id = ?), '')`, kind, principalID).Scan(&current); err != nil {
		return err
	}
	if current != credentialID {
		return ErrNotFound
	}
	return nil
}

// AdvanceTOTPStep consumes one non-replayed TOTP time step.
func (tx *PlatformTx) AdvanceTOTPStep(ctx context.Context, credentialID string, step uint64) error {
	result, err := tx.rw.ExecContext(ctx, `UPDATE mfa_credentials SET last_used_step = ?
		WHERE id = ? AND last_used_step < ?`, step, credentialID, step)
	if err != nil {
		return dbError(err)
	}
	if err := requireChanged(result); err != nil {
		return fmt.Errorf("%w: TOTP step was already consumed", ErrConflict)
	}
	return nil
}

// ConsumeRecoveryCode atomically consumes a matching one-time hash.
func (tx *PlatformTx) ConsumeRecoveryCode(ctx context.Context, kind domain.PrincipalKind, principalID string, hash [sha256.Size]byte) error {
	result, err := tx.rw.ExecContext(ctx, `UPDATE mfa_recovery_codes SET consumed_at = ?
		WHERE code_hash = ? AND consumed_at IS NULL AND credential_id = (
			SELECT id FROM mfa_credentials WHERE principal_kind = ? AND principal_id = ?
		)`, databaseTime(tx.now), hash[:], kind, principalID)
	if err != nil {
		return dbError(err)
	}
	if err := requireChanged(result); err != nil {
		return ErrNotFound
	}
	return nil
}

// MFAStatus exposes only lifecycle metadata; TOTP seeds and recovery hashes
// never cross the authentication storage boundary.
type MFAStatus struct {
	Enabled           bool       `json:"enabled"`
	EnabledAt         *time.Time `json:"enabled_at,omitempty"`
	RemainingRecovery uint64     `json:"remaining_recovery_codes"`
}

// UserMFAStatus returns bounded recovery metadata for one platform user.
func (s *Platform) UserMFAStatus(ctx context.Context, userID domain.UserID) (MFAStatus, error) {
	if userID == "" {
		return MFAStatus{}, fmt.Errorf("%w: user ID is required", ErrInvalid)
	}
	var enabledAt sql.NullTime
	var remaining uint64
	err := s.db.QueryRowContext(ctx, `SELECT credential.enabled_at,
		COUNT(code.id) FILTER (WHERE code.consumed_at IS NULL)
		FROM users account
		LEFT JOIN mfa_credentials credential
		  ON credential.principal_kind = 'user' AND credential.principal_id = account.id
		LEFT JOIN mfa_recovery_codes code ON code.credential_id = credential.id
		WHERE account.id = ? GROUP BY account.id, credential.enabled_at`, userID).Scan(&enabledAt, &remaining)
	if err != nil {
		if errorsIsNoRows(err) {
			return MFAStatus{}, ErrNotFound
		}
		return MFAStatus{}, err
	}
	status := MFAStatus{Enabled: enabledAt.Valid, RemainingRecovery: remaining}
	if enabledAt.Valid {
		parsed, err := readTime(enabledAt.Time)
		if err != nil {
			return MFAStatus{}, err
		}
		status.EnabledAt = &parsed
	}
	return status, nil
}

// ReplaceUserRecoveryCodes invalidates every unused code and installs a new
// independently generated set. The printable values remain owned by the
// caller and are never passed into this store.
func (tx *PlatformTx) ReplaceUserRecoveryCodes(ctx context.Context, userID domain.UserID,
	hashes [][sha256.Size]byte) (MFAStatus, error) {
	if len(hashes) < 6 || len(hashes) > 20 {
		return MFAStatus{}, fmt.Errorf("%w: 6 to 20 recovery code hashes are required", ErrInvalid)
	}
	if err := tx.requireActivePrincipal(ctx, domain.PrincipalKindUser, string(userID)); err != nil {
		return MFAStatus{}, err
	}
	var credentialID string
	var enabledAt time.Time
	if err := tx.rw.QueryRowContext(ctx, `SELECT id, enabled_at FROM mfa_credentials
		WHERE principal_kind = 'user' AND principal_id = ?`, userID).Scan(&credentialID, &enabledAt); err != nil {
		if errorsIsNoRows(err) {
			return MFAStatus{}, ErrNotFound
		}
		return MFAStatus{}, err
	}
	if _, err := tx.rw.ExecContext(ctx, `UPDATE mfa_recovery_codes SET consumed_at = ?
		WHERE credential_id = ? AND consumed_at IS NULL`, databaseTime(tx.now), credentialID); err != nil {
		return MFAStatus{}, dbError(err)
	}
	for _, hash := range hashes {
		id, err := newID("recovery")
		if err != nil {
			return MFAStatus{}, err
		}
		if _, err := tx.rw.ExecContext(ctx, `INSERT INTO mfa_recovery_codes (
			id, credential_id, code_hash, created_at
		) VALUES (?, ?, ?, ?)`, id, credentialID, hash[:], databaseTime(tx.now)); err != nil {
			return MFAStatus{}, dbError(err)
		}
	}
	parsed, err := readTime(enabledAt)
	if err != nil {
		return MFAStatus{}, err
	}
	return MFAStatus{Enabled: true, EnabledAt: &parsed, RemainingRecovery: uint64(len(hashes))}, nil
}

func (tx *PlatformTx) requireActivePrincipal(ctx context.Context, kind domain.PrincipalKind, id string) error {
	if id == "" {
		return fmt.Errorf("%w: principal id is required", ErrInvalid)
	}
	var exists bool
	switch kind {
	case domain.PrincipalKindUser:
		if err := tx.rw.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM users WHERE id = ? AND lifecycle = 'active')`, id).Scan(&exists); err != nil {
			return err
		}
	default:
		return fmt.Errorf("%w: principal kind is invalid", ErrInvalid)
	}
	if !exists {
		return ErrNotFound
	}
	return nil
}

// Administrators may grant every listed scope. The map values grant it to additional roles.
var apiTokenScopes = map[string][]domain.Role{
	"audit:read":         {domain.RoleOperator, domain.RoleSupport, domain.RoleViewer},
	"backup_plans:read":  {domain.RoleOperator, domain.RoleSupport, domain.RoleViewer},
	"backup_plans:write": {domain.RoleOperator},
	"groups:read":        {domain.RoleViewer, domain.RoleUser},
	"groups:write":       {domain.RoleUser},
	"hosts:read":         {domain.RoleOperator, domain.RoleSupport, domain.RoleViewer},
	"hosts:write":        {domain.RoleOperator},
	"images:read":        {domain.RoleOperator, domain.RoleSupport, domain.RoleViewer},
	"images:write":       {domain.RoleOperator},
	"metrics:read":       {domain.RoleOperator, domain.RoleSupport, domain.RoleViewer, domain.RoleUser},
	"operations:read":    {domain.RoleOperator, domain.RoleSupport, domain.RoleViewer, domain.RoleUser},
	"operations:write":   {domain.RoleOperator, domain.RoleUser},
	"plans:read":         {domain.RoleOperator, domain.RoleSupport, domain.RoleViewer},
	"plans:write":        nil,
	"profiles:read":      {domain.RoleOperator, domain.RoleSupport, domain.RoleViewer},
	"profiles:write":     nil,
	"providers:read":     {domain.RoleOperator, domain.RoleSupport, domain.RoleViewer},
	"providers:write":    {domain.RoleOperator},
	"servers:read":       {domain.RoleOperator, domain.RoleSupport, domain.RoleViewer, domain.RoleUser},
	"servers:write":      {domain.RoleOperator, domain.RoleUser},
	"settings:read":      {domain.RoleViewer},
	"settings:write":     nil,
	"usage:read":         {domain.RoleOperator, domain.RoleSupport, domain.RoleViewer, domain.RoleUser},
	"usage:write":        {domain.RoleOperator},
	"users:read":         {domain.RoleSupport, domain.RoleViewer},
	"users:write":        nil,
}

// APITokenScopes returns the scopes the account may grant in its current portal.
func APITokenScopes(owner, role domain.Role) []string {
	if !canDelegateTokenRole(owner, role) {
		return []string{}
	}
	scopes := make([]string, 0, len(apiTokenScopes))
	for scope := range apiTokenScopes {
		if roleAllowsTokenScope(role, scope) {
			scopes = append(scopes, scope)
		}
	}
	slices.Sort(scopes)
	return scopes
}

func canonicalScopes(scopes []string) ([]string, error) {
	if len(scopes) == 0 || len(scopes) > 32 {
		return nil, fmt.Errorf("%w: API token requires 1 to 32 scopes", ErrInvalid)
	}
	canonical := slices.Clone(scopes)
	slices.Sort(canonical)
	for index, scope := range canonical {
		if _, valid := apiTokenScopes[scope]; !valid || index > 0 && canonical[index-1] == scope {
			return nil, fmt.Errorf("%w: API token scope %q is invalid or duplicated", ErrInvalid, scope)
		}
	}
	return canonical, nil
}

func (tx *PlatformTx) principalRole(ctx context.Context, kind domain.PrincipalKind, id string) (domain.Role, error) {
	if kind != domain.PrincipalKindUser {
		return "", fmt.Errorf("%w: API token owner kind is invalid", ErrInvalid)
	}
	var role domain.Role
	if err := tx.rw.QueryRowContext(ctx, `SELECT role FROM users WHERE id = ? AND lifecycle = 'active'`, id).Scan(&role); err != nil {
		if errorsIsNoRows(err) {
			return "", ErrNotFound
		}
		return "", err
	}
	return role, nil
}

// PrincipalRole resolves an active account's current role inside the caller's
// transaction. It is used when a short-lived credential carries identity but
// deliberately does not snapshot authorization.
func (tx *PlatformTx) PrincipalRole(ctx context.Context, kind domain.PrincipalKind, id string) (domain.Role, error) {
	return tx.principalRole(ctx, kind, id)
}

func validateTokenBoundary(ownerID string, role domain.Role, scopes []string, ownerScope domain.UserID) error {
	if role == domain.RoleUser {
		if ownerScope == "" {
			return fmt.Errorf("%w: user API token requires an Owner scope", ErrInvalid)
		}
		if ownerScope != domain.UserID(ownerID) {
			return fmt.Errorf("%w: API token cannot cross its owner's boundary", ErrInvalid)
		}
	} else if ownerScope != "" {
		return fmt.Errorf("%w: only user API tokens may carry an Owner scope", ErrInvalid)
	}
	for _, scope := range scopes {
		if !roleAllowsTokenScope(role, scope) {
			return fmt.Errorf("%w: role %s cannot grant scope %s", ErrInvalid, role, scope)
		}
	}
	return nil
}

func roleAllowsTokenScope(role domain.Role, scope string) bool {
	roles, valid := apiTokenScopes[scope]
	return valid && (role == domain.RoleAdministrator || slices.Contains(roles, role))
}

func canDelegateTokenRole(owner, target domain.Role) bool {
	switch owner {
	case domain.RoleAdministrator:
		return validRole(target)
	case domain.RoleOperator:
		return target == domain.RoleOperator || target == domain.RoleSupport || target == domain.RoleViewer
	case domain.RoleSupport:
		return target == domain.RoleSupport || target == domain.RoleViewer
	case domain.RoleViewer:
		return target == domain.RoleViewer
	case domain.RoleUser:
		return target == domain.RoleUser
	default:
		return false
	}
}

func credentialEnvelope(cipherVersion uint32, keyVersion uint32, ciphertext []byte) credential.Envelope {
	return credential.Envelope{CipherVersion: cipherVersion, KeyVersion: keyVersion, Ciphertext: ciphertext}
}
