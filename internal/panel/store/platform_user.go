package store

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"

	"github.com/Ithildur/virtoka/internal/domain"
)

// PlatformUserCreate creates a managed platform account and separate credential.
type PlatformUserCreate struct {
	Email        string
	LastName     string
	FirstName    string
	Role         domain.Role
	PasswordHash string
}

// PasswordPrincipal is the private login lookup result.
type PasswordPrincipal struct {
	Kind                  domain.PrincipalKind
	ID                    string
	DisplayName           string
	Email                 string
	Role                  domain.Role
	Lifecycle             domain.UserLifecycle
	PasswordHash          string
	MFAPromptAcknowledged bool
}

// AdministratorReady reports whether the control plane has an active
// administrator. MFA is an independent account security capability.
func (s *Platform) AdministratorReady(ctx context.Context) (bool, error) {
	var count int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM users
		WHERE role = 'administrator' AND lifecycle = 'active'`).Scan(&count); err != nil {
		return false, fmt.Errorf("read administrator readiness: %w", err)
	}
	return count > 0, nil
}

// CreateUser persists an active platform user and its authentication credential.
func (tx *PlatformTx) CreatePlatformUser(ctx context.Context, input PlatformUserCreate) (domain.User, error) {
	email, err := normalizeEmail(input.Email)
	if err != nil {
		return domain.User{}, err
	}
	lastName, err := normalizePersonName("last name", input.LastName)
	if err != nil {
		return domain.User{}, err
	}
	firstName, err := normalizePersonName("first name", input.FirstName)
	if err != nil {
		return domain.User{}, err
	}
	if !validRole(input.Role) {
		return domain.User{}, fmt.Errorf("%w: user role is invalid", ErrInvalid)
	}
	if !strings.HasPrefix(input.PasswordHash, "$argon2id$") {
		return domain.User{}, fmt.Errorf("%w: user password hash must be Argon2id", ErrInvalid)
	}
	id, err := newID("user")
	if err != nil {
		return domain.User{}, err
	}
	now := databaseTime(tx.now)
	var number int64
	if err := tx.rw.QueryRowContext(ctx, `INSERT INTO users (
		id, email, last_name, first_name, role, lifecycle, created_at, updated_at
	) VALUES (?, ?, ?, ?, ?, 'active', ?, ?) RETURNING number`, id, email, lastName, firstName, input.Role, now, now).Scan(&number); err != nil {
		return domain.User{}, dbError(err)
	}
	if _, err := tx.rw.ExecContext(ctx, `INSERT INTO user_passwords (user_id, password_hash, changed_at)
		VALUES (?, ?, ?)`, id, input.PasswordHash, now); err != nil {
		return domain.User{}, dbError(err)
	}
	return domain.User{
		ID:        domain.UserID(id),
		Number:    number,
		Email:     email,
		LastName:  lastName,
		FirstName: firstName,
		Role:      input.Role,
		Lifecycle: domain.UserLifecycleActive,
		CreatedAt: tx.now,
		UpdatedAt: tx.now,
	}, nil
}

// GetPlatformUser reads one managed platform user.
func (s *Platform) GetPlatformUser(ctx context.Context, id domain.UserID) (domain.User, error) {
	return getPlatformUser(ctx, s.db, id)
}

// GetUser reads a platform user in a write transaction.
func (tx *PlatformTx) GetPlatformUser(ctx context.Context, id domain.UserID) (domain.User, error) {
	return getPlatformUser(ctx, tx.rw, id)
}

func getPlatformUser(ctx context.Context, queryer sqlQueryer, id domain.UserID) (domain.User, error) {
	user, err := scanPlatformUser(queryer.QueryRowContext(ctx, userSelect+` WHERE id = ?`, id))
	if errorsIsNoRows(err) {
		return domain.User{}, ErrNotFound
	}
	if err != nil {
		return domain.User{}, fmt.Errorf("read user: %w", err)
	}
	return user, nil
}

// ListPlatformUsers returns a stable ID-ordered page.
func (s *Platform) ListPlatformUsers(ctx context.Context, after domain.UserID, limit int, search ListSearch) ([]domain.User, error) {
	if limit < 1 || limit > 200 {
		return nil, fmt.Errorf("%w: user page size must be between 1 and 200", ErrInvalid)
	}
	rows, err := s.db.QueryContext(ctx, userSelect+` WHERE id > ?
		AND (strpos(lower(concat_ws(' ', number, email, last_name, first_name, role, lifecycle)), ?) > 0
		  OR EXISTS (SELECT 1 FROM jsonb_array_elements_text(?::jsonb) AS matched(value)
		    WHERE matched.value IN (role, lifecycle)))
		ORDER BY id LIMIT ?`, after, search.query(), search.valuesJSON(), limit)
	if err != nil {
		return nil, fmt.Errorf("list users: %w", err)
	}
	defer rows.Close()
	users := make([]domain.User, 0, limit)
	for rows.Next() {
		user, err := scanPlatformUser(rows)
		if err != nil {
			return nil, fmt.Errorf("scan user: %w", err)
		}
		users = append(users, user)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list users: %w", err)
	}
	return users, nil
}

// PasswordPrincipalByAccount resolves a normalized email without revealing
// which credential was absent.
func (s *Platform) PasswordPrincipalByAccount(ctx context.Context, account string) (PasswordPrincipal, error) {
	email, err := normalizeEmail(account)
	if err != nil {
		return PasswordPrincipal{}, ErrNotFound
	}
	var id string
	if err := s.db.QueryRowContext(ctx, `SELECT id FROM users WHERE email = ?`, email).Scan(&id); err != nil {
		if errorsIsNoRows(err) {
			return PasswordPrincipal{}, ErrNotFound
		}
		return PasswordPrincipal{}, fmt.Errorf("resolve login email: %w", err)
	}
	return s.passwordPrincipal(ctx, domain.PrincipalKindUser, id)
}

// PasswordPrincipalByID re-reads one authenticated credential without relying
// on a mutable display name or email address.
func (s *Platform) PasswordPrincipalByID(ctx context.Context, kind domain.PrincipalKind, id string) (PasswordPrincipal, error) {
	if id == "" {
		return PasswordPrincipal{}, ErrNotFound
	}
	return s.passwordPrincipal(ctx, kind, id)
}

func (s *Platform) passwordPrincipal(ctx context.Context, kind domain.PrincipalKind, id string) (PasswordPrincipal, error) {
	switch kind {
	case domain.PrincipalKindUser:
		var principal PasswordPrincipal
		var mfaPromptAcknowledged bool
		principal.Kind = kind
		principal.ID = id
		if err := s.db.QueryRowContext(ctx, `SELECT account.last_name, account.email, account.role, account.lifecycle,
			password.password_hash, account.mfa_prompt_acknowledged_at IS NOT NULL
			FROM users account JOIN user_passwords password ON password.user_id = account.id
			WHERE account.id = ?`, id).Scan(
			&principal.DisplayName, &principal.Email, &principal.Role, &principal.Lifecycle,
			&principal.PasswordHash, &mfaPromptAcknowledged,
		); err != nil {
			if errorsIsNoRows(err) {
				return PasswordPrincipal{}, ErrNotFound
			}
			return PasswordPrincipal{}, fmt.Errorf("read user credential: %w", err)
		}
		principal.MFAPromptAcknowledged = mfaPromptAcknowledged
		return principal, nil
	default:
		return PasswordPrincipal{}, fmt.Errorf("%w: unsupported login principal", ErrInvalid)
	}
}

// RequirePassword locks the credential that was verified outside the write
// transaction. A changed password or inactive account invalidates that proof.
func (tx *PlatformTx) RequirePassword(ctx context.Context, kind domain.PrincipalKind, id, passwordHash string) error {
	if kind != domain.PrincipalKindUser || id == "" || passwordHash == "" {
		return ErrNotFound
	}
	var matched int
	err := tx.rw.QueryRowContext(ctx, `SELECT 1 FROM user_passwords password
		JOIN users account ON account.id = password.user_id
		WHERE account.id = ? AND account.lifecycle = 'active' AND password.password_hash = ?
		FOR UPDATE OF password, account`, id, passwordHash).Scan(&matched)
	if errorsIsNoRows(err) {
		return ErrNotFound
	}
	return err
}

// AcknowledgeMFAPrompt records the privileged account's one-time decision to
// continue without MFA. It fails closed if MFA was enabled concurrently.
func (tx *PlatformTx) AcknowledgeMFAPrompt(ctx context.Context, kind domain.PrincipalKind, id string) error {
	if kind != domain.PrincipalKindUser || id == "" {
		return fmt.Errorf("%w: MFA prompt principal is invalid", ErrInvalid)
	}
	now := databaseTime(tx.now)
	result, err := tx.rw.ExecContext(ctx, `UPDATE users SET
		mfa_prompt_acknowledged_at = COALESCE(mfa_prompt_acknowledged_at, ?),
		updated_at = CASE WHEN mfa_prompt_acknowledged_at IS NULL THEN ? ELSE updated_at END
		WHERE id = ? AND NOT EXISTS (
			SELECT 1 FROM mfa_credentials WHERE principal_kind = ? AND principal_id = ?
		)`, now, now, id, kind, id)
	if err != nil {
		return dbError(err)
	}
	if err := requireChanged(result); err != nil {
		return fmt.Errorf("%w: MFA state changed while confirming the prompt", ErrConflict)
	}
	return nil
}

// UpdatePassword replaces the password and revokes browser sessions, API
// tokens and incomplete MFA enrollment authorized by the old credential.
func (tx *PlatformTx) UpdatePassword(ctx context.Context, kind domain.PrincipalKind, id string, passwordHash string) error {
	if err := tx.replacePassword(ctx, kind, id, passwordHash); err != nil {
		return err
	}
	return tx.revokePrincipalAuth(ctx, kind, id)
}

// UpgradePasswordHash changes only Argon2id parameters after a successful
// login, only if the verified hash still matches. Unrelated API tokens survive.
func (tx *PlatformTx) UpgradePasswordHash(ctx context.Context, kind domain.PrincipalKind, id, previousHash, passwordHash string) error {
	if kind != domain.PrincipalKindUser || previousHash == "" || !strings.HasPrefix(passwordHash, "$argon2id$") {
		return fmt.Errorf("%w: password upgrade credential is invalid", ErrInvalid)
	}
	result, err := tx.rw.ExecContext(ctx, `UPDATE user_passwords SET password_hash = ?
		WHERE user_id = ? AND password_hash = ?`, passwordHash, id, previousHash)
	if err != nil {
		return dbError(err)
	}
	return requireChanged(result)
}

func (tx *PlatformTx) replacePassword(ctx context.Context, kind domain.PrincipalKind, id string, passwordHash string) error {
	if !strings.HasPrefix(passwordHash, "$argon2id$") {
		return fmt.Errorf("%w: password hash must be Argon2id", ErrInvalid)
	}
	now := databaseTime(tx.now)
	var result execResult
	var err error
	switch kind {
	case domain.PrincipalKindUser:
		result, err = tx.rw.ExecContext(ctx, `UPDATE user_passwords SET password_hash = ?, changed_at = ? WHERE user_id = ?`, passwordHash, now, id)
	default:
		return fmt.Errorf("%w: password principal kind is invalid", ErrInvalid)
	}
	if err != nil {
		return dbError(err)
	}
	if err := requireChanged(result); err != nil {
		return err
	}
	return nil
}

// SetUserProfile updates the managed user's login address and names.
func (tx *PlatformTx) SetUserProfile(ctx context.Context, id domain.UserID, email, lastName, firstName string) (domain.User, error) {
	normalized, err := normalizeEmail(email)
	if err != nil {
		return domain.User{}, err
	}
	lastName, err = normalizePersonName("last name", lastName)
	if err != nil {
		return domain.User{}, err
	}
	firstName, err = normalizePersonName("first name", firstName)
	if err != nil {
		return domain.User{}, err
	}
	result, err := tx.rw.ExecContext(ctx, `UPDATE users SET email = ?, last_name = ?, first_name = ?, updated_at = ?
		WHERE id = ? AND lifecycle <> 'closed'`, normalized, lastName, firstName, databaseTime(tx.now), id)
	if err != nil {
		return domain.User{}, dbError(err)
	}
	if err := requireChanged(result); err != nil {
		return domain.User{}, err
	}
	return tx.GetPlatformUser(ctx, id)
}

// SetUserRole updates authorization and immediately revokes existing sessions/tokens.
func (tx *PlatformTx) SetUserRole(ctx context.Context, id domain.UserID, role domain.Role) (domain.User, error) {
	if !validRole(role) {
		return domain.User{}, fmt.Errorf("%w: user role is invalid", ErrInvalid)
	}
	if err := tx.requireRemainingAdministrator(ctx, id, role != domain.RoleAdministrator); err != nil {
		return domain.User{}, err
	}
	result, err := tx.rw.ExecContext(ctx, `UPDATE users SET role = ?,
		updated_at = ? WHERE id = ? AND lifecycle <> 'closed'`, role, databaseTime(tx.now), id)
	if err != nil {
		return domain.User{}, dbError(err)
	}
	if err := requireChanged(result); err != nil {
		return domain.User{}, err
	}
	if err := tx.revokePrincipalAuth(ctx, domain.PrincipalKindUser, string(id)); err != nil {
		return domain.User{}, err
	}
	return tx.GetPlatformUser(ctx, id)
}

// SetUserLifecycle applies suspension/close without changing ownership or usage facts.
func (tx *PlatformTx) SetUserLifecycle(ctx context.Context, id domain.UserID, lifecycle domain.UserLifecycle) (domain.User, error) {
	if !lifecycle.Valid() {
		return domain.User{}, fmt.Errorf("%w: user lifecycle is invalid", ErrInvalid)
	}
	if err := tx.requireRemainingAdministrator(ctx, id, lifecycle != domain.UserLifecycleActive); err != nil {
		return domain.User{}, err
	}
	closedAt := any(nil)
	if lifecycle == domain.UserLifecycleClosed {
		var blocked bool
		if err := tx.rw.QueryRowContext(ctx, `SELECT
			EXISTS (
				SELECT 1 FROM server_assignments assignment
				JOIN servers server ON server.id = assignment.server_id
				WHERE assignment.owner_id = ?
				  AND assignment.cancelled_at IS NULL
				  AND (assignment.effective_until IS NULL OR assignment.effective_until > ?)
				  AND server.lifecycle <> 'deleted'
			) OR EXISTS (
				SELECT 1 FROM usage_cycles cycle
				WHERE cycle.owner_id = ? AND cycle.state <> 'finalized'
			) OR EXISTS (
				SELECT 1 FROM group_memberships membership
				WHERE membership.user_id = ? AND membership.role = 'owner'
				  AND membership.effective_until IS NULL
			)`, id, databaseTime(tx.now), id, id).Scan(&blocked); err != nil {
			return domain.User{}, err
		}
		if blocked {
			return domain.User{}, fmt.Errorf("%w: User still owns a Server, open Usage Cycle, or Group", ErrConflict)
		}
		closedAt = databaseTime(tx.now)
	}
	if lifecycle == domain.UserLifecycleSuspended {
		if _, err := tx.rw.ExecContext(ctx, `UPDATE groups SET
			lifecycle = 'owner_unavailable', updated_at = ?
			WHERE lifecycle = 'active'
			  AND EXISTS (
				SELECT 1 FROM group_memberships target
				WHERE target.group_id = groups.id AND target.user_id = ?
				  AND target.role = 'owner' AND target.effective_until IS NULL
			  )
			  AND NOT EXISTS (
				SELECT 1 FROM group_memberships other
				JOIN users owner_user ON owner_user.id = other.user_id
				WHERE other.group_id = groups.id AND other.user_id <> ?
				  AND other.role = 'owner' AND other.effective_until IS NULL
				  AND owner_user.lifecycle = 'active'
			  )`, databaseTime(tx.now), id, id); err != nil {
			return domain.User{}, dbError(err)
		}
	}
	result, err := tx.rw.ExecContext(ctx, `UPDATE users SET lifecycle = ?, closed_at = ?,
		updated_at = ? WHERE id = ?`, lifecycle, closedAt, databaseTime(tx.now), id)
	if err != nil {
		return domain.User{}, dbError(err)
	}
	if err := requireChanged(result); err != nil {
		return domain.User{}, err
	}
	if lifecycle != domain.UserLifecycleActive {
		if err := tx.revokePrincipalAuth(ctx, domain.PrincipalKindUser, string(id)); err != nil {
			return domain.User{}, err
		}
	}
	return tx.GetPlatformUser(ctx, id)
}

func (tx *PlatformTx) requireRemainingAdministrator(ctx context.Context, id domain.UserID, removing bool) error {
	if !removing {
		return nil
	}
	// Serialize administrator removal across database connections before counting.
	var singleton int
	if err := tx.rw.QueryRowContext(ctx, `SELECT singleton FROM platform_state WHERE singleton = 1 FOR UPDATE`).Scan(&singleton); err != nil {
		return fmt.Errorf("lock administrator protection: %w", err)
	}
	var role domain.Role
	var lifecycle domain.UserLifecycle
	if err := tx.rw.QueryRowContext(ctx, `SELECT role, lifecycle FROM users WHERE id = ?`, id).Scan(&role, &lifecycle); err != nil {
		if errorsIsNoRows(err) {
			return ErrNotFound
		}
		return err
	}
	if role != domain.RoleAdministrator || lifecycle != domain.UserLifecycleActive {
		return nil
	}
	var others int
	if err := tx.rw.QueryRowContext(ctx, `SELECT COUNT(*) FROM users
		WHERE id <> ? AND role = 'administrator' AND lifecycle = 'active'`, id).Scan(&others); err != nil {
		return err
	}
	if others == 0 {
		return fmt.Errorf("%w: at least one active administrator is required", ErrConflict)
	}
	return nil
}

func (tx *PlatformTx) revokePrincipalAuth(ctx context.Context, kind domain.PrincipalKind, id string) error {
	now := databaseTime(tx.now)
	if _, err := tx.rw.ExecContext(ctx, `DELETE FROM mfa_enrollment_challenges
		WHERE principal_kind = ? AND principal_id = ?`, kind, id); err != nil {
		return fmt.Errorf("revoke MFA enrollment challenges: %w", err)
	}
	if _, err := tx.rw.ExecContext(ctx, `UPDATE web_sessions SET revoked_at = ?
		WHERE principal_kind = ? AND principal_id = ? AND revoked_at IS NULL`, now, kind, id); err != nil {
		return fmt.Errorf("revoke sessions: %w", err)
	}
	if _, err := tx.rw.ExecContext(ctx, `UPDATE api_tokens SET revoked_at = ?
		WHERE owner_principal_kind = ? AND owner_principal_id = ? AND revoked_at IS NULL`, now, kind, id); err != nil {
		return fmt.Errorf("revoke API tokens: %w", err)
	}
	return nil
}

const userSelect = `SELECT id, number, email, last_name, first_name, role, lifecycle, created_at, updated_at, closed_at FROM users`

func scanPlatformUser(scanner scanner) (domain.User, error) {
	var user domain.User
	var createdAt time.Time
	var updatedAt time.Time
	var closedAt sql.NullTime
	if err := scanner.Scan(&user.ID, &user.Number, &user.Email, &user.LastName, &user.FirstName, &user.Role, &user.Lifecycle, &createdAt, &updatedAt, &closedAt); err != nil {
		return domain.User{}, err
	}
	var err error
	user.CreatedAt, err = readTime(createdAt)
	if err != nil {
		return domain.User{}, err
	}
	user.UpdatedAt, err = readTime(updatedAt)
	if err != nil {
		return domain.User{}, err
	}
	user.ClosedAt, err = timePtr(closedAt)
	return user, err
}

func normalizeEmail(email string) (string, error) {
	if email == "" || len(email) > 254 || strings.TrimSpace(email) != email || strings.Count(email, "@") != 1 {
		return "", fmt.Errorf("%w: email address is invalid", ErrInvalid)
	}
	local, host, _ := strings.Cut(email, "@")
	if local == "" || host == "" || strings.ContainsAny(email, "\r\n") {
		return "", fmt.Errorf("%w: email address is invalid", ErrInvalid)
	}
	return strings.ToLower(local + "@" + host), nil
}

func normalizePersonName(field, name string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" || len([]rune(name)) > 100 || strings.ContainsAny(name, "\r\n") {
		return "", fmt.Errorf("%w: %s is invalid", ErrInvalid, field)
	}
	return name, nil
}

func validRole(role domain.Role) bool {
	switch role {
	case domain.RoleAdministrator, domain.RoleOperator, domain.RoleSupport, domain.RoleViewer, domain.RoleUser:
		return true
	default:
		return false
	}
}
