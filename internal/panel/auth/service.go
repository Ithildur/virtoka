// Package auth owns password, MFA, session, CSRF, and Public API token lifecycles.
package auth

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/panel/security"
	"github.com/Ithildur/virtoka/internal/panel/store"
)

var (
	// ErrInvalidCredentials deliberately covers account, password, and second-factor failures.
	ErrInvalidCredentials = errors.New("invalid credentials")
	// ErrIncorrectCurrentPassword rejects a password change without invalidating the session.
	ErrIncorrectCurrentPassword = errors.New("current password is incorrect")
	// ErrMFAChoiceRequired means a privileged account with valid password
	// credentials must explicitly enroll MFA or continue without it.
	ErrMFAChoiceRequired = errors.New("MFA choice required")
	// ErrCSRF means a cookie-authenticated write did not prove its session-bound token.
	ErrCSRF = errors.New("CSRF validation failed")
)

const ticketLifetime = 2 * time.Hour

// Config fixes bounded token activity writes and session-rotation grace.
type Config struct {
	TokenActivityInterval time.Duration
	RotationGrace         time.Duration
}

// Service owns authentication state transitions over the platform fact store.
type Service struct {
	store  *store.Platform
	config Config
	now    func() time.Time
}

// SessionResult contains bearer values exactly once at login.
type SessionResult struct {
	Principal    domain.AuthPrincipal `json:"principal"`
	Session      domain.WebSession    `json:"session"`
	SessionToken string               `json:"session_token"`
	CSRFToken    string               `json:"csrf_token"`
}

// LoginRequest is the bounded password + second-factor request.
type LoginRequest struct {
	Account             string
	Password            string
	SecondFactor        string
	WithoutMFAConfirmed bool
	RequestID           string
	Session             *domain.WebSession
}

// APITokenRequest only narrows the current account's authorization. Role and
// Owner boundary are derived from the authenticated account.
type APITokenRequest struct {
	Name           string
	Scopes         []string
	ExpiresAt      *time.Time
	RequestID      string
	IdempotencyKey string
}

// APITokenResult returns the bearer exactly once alongside stored metadata.
type APITokenResult struct {
	Token  domain.APIToken `json:"token"`
	Bearer string          `json:"bearer,omitempty"`
	Reused bool            `json:"reused"`
}

// PasswordChange proves the current account password before replacing it.
type PasswordChange struct {
	CurrentPassword string
	NewPassword     string
	RequestID       string
}

// ProfileChange contains the mutable account profile fields.
type ProfileChange struct {
	Email     string
	LastName  string
	FirstName string
	RequestID string
}

// ListAPITokens returns bearer-free metadata owned by the current account.
func (service *Service) ListAPITokens(ctx context.Context, principal domain.AuthPrincipal, after string, limit int) ([]domain.APIToken, error) {
	if principal.Kind == domain.PrincipalKindAPIToken || principal.SessionID == "" {
		return nil, fmt.Errorf("API token listing requires an authenticated account session")
	}
	return service.store.ListPlatformAPITokens(ctx, principal.Kind, principal.ID, after, limit)
}

// RevokeAPIToken permanently revokes one token owned by the current account.
func (service *Service) RevokeAPIToken(ctx context.Context, principal domain.AuthPrincipal, tokenID, requestID, idempotencyKey string) (bool, error) {
	if principal.Kind == domain.PrincipalKindAPIToken || principal.SessionID == "" ||
		tokenID == "" || requestID == "" || idempotencyKey == "" {
		return false, fmt.Errorf("API token revocation requires an authenticated account session")
	}
	token, err := service.store.GetPlatformAPIToken(ctx, tokenID)
	if err != nil {
		return false, err
	}
	if token.OwnerPrincipalKind != principal.Kind || token.OwnerPrincipalID != principal.ID {
		return false, store.ErrNotFound
	}
	reused := false
	err = service.store.Write(ctx, func(tx *store.PlatformTx) error {
		input, _ := json.Marshal(map[string]string{"token_id": tokenID})
		receipt, err := tx.CommandReceipt(ctx, store.CommandRequest{
			PrincipalID: principal.ID, Method: "DELETE", Scope: "/api/v1/auth/tokens/" + tokenID,
			Key: idempotencyKey, Input: input, ExpiresAt: service.now().UTC().Add(7 * 24 * time.Hour),
		})
		if err != nil {
			return err
		}
		if receipt.Reused {
			reused = true
			return nil
		}
		if err := tx.RevokeAPIToken(ctx, tokenID); err != nil {
			return err
		}
		_, err = tx.AppendAudit(ctx, store.AuditCreate{
			RequestID: requestID, Actor: principalRef(principal), Action: "api_token.revoke",
			Resource: domain.ResourceRef{Kind: domain.ResourceKindAuthentication, ID: tokenID},
			Result:   domain.AuditSucceeded,
		})
		if err != nil {
			return err
		}
		return tx.CommitCommand(ctx, receipt, 204, json.RawMessage(`{}`))
	})
	return reused, err
}

// MFAEnrollmentStartRequest password-authorizes creation of one short-lived
// TOTP setup challenge. It does not create a Web session.
type MFAEnrollmentStartRequest struct {
	Account   string
	Password  string
	RequestID string
}

// MFAEnrollmentStartResult contains setup material exactly once. Only the
// encrypted seed and hashed challenge bearer are stored.
type MFAEnrollmentStartResult struct {
	ChallengeToken string    `json:"challenge_token"`
	Secret         string    `json:"secret"`
	URI            string    `json:"uri"`
	QRCode         string    `json:"qr_code"`
	ExpiresAt      time.Time `json:"expires_at"`
}

// MFAEnrollmentConfirmRequest proves possession of the setup seed.
type MFAEnrollmentConfirmRequest struct {
	ChallengeToken        string
	Code                  string
	GenerateRecoveryCodes bool
	RequestID             string
}

// MFAEnrollmentConfirmResult returns printable recovery codes once.
type MFAEnrollmentConfirmResult struct {
	RecoveryCodes []string `json:"recovery_codes"`
}

// New constructs the platform auth service.
func New(platform *store.Platform, config Config) (*Service, error) {
	if config.RotationGrace == 0 {
		config.RotationGrace = 30 * time.Second
	}
	if platform == nil || config.TokenActivityInterval < time.Minute || config.TokenActivityInterval > time.Hour ||
		config.RotationGrace < 5*time.Second || config.RotationGrace > 2*time.Minute {
		return nil, fmt.Errorf("platform auth configuration is invalid")
	}
	return &Service{store: platform, config: config, now: time.Now}, nil
}

// StartMFAEnrollment verifies the password for an administrator/operator who
// chooses MFA and issues a bounded setup bearer plus TOTP URI.
func (service *Service) StartMFAEnrollment(ctx context.Context, request MFAEnrollmentStartRequest) (MFAEnrollmentStartResult, error) {
	if request.RequestID == "" || len(request.Account) > 254 || len(request.Password) > security.MaxPasswordBytes {
		return MFAEnrollmentStartResult{}, ErrInvalidCredentials
	}
	principal, lookupErr := service.store.PasswordPrincipalByAccount(ctx, request.Account)
	passwordValid, _ := security.CheckPassword(request.Password, principal.PasswordHash)
	if lookupErr != nil && !errors.Is(lookupErr, store.ErrNotFound) {
		return MFAEnrollmentStartResult{}, lookupErr
	}
	if lookupErr != nil || principal.Lifecycle != domain.UserLifecycleActive || !passwordValid ||
		(principal.Role != domain.RoleAdministrator && principal.Role != domain.RoleOperator) {
		if err := service.auditDenied(ctx, request.RequestID, request.Account); err != nil {
			return MFAEnrollmentStartResult{}, err
		}
		return MFAEnrollmentStartResult{}, ErrInvalidCredentials
	}
	if _, seed, err := service.store.TOTPSecret(ctx, principal.Kind, principal.ID); err == nil {
		clear(seed)
		return MFAEnrollmentStartResult{}, fmt.Errorf("%w: MFA is already enabled", store.ErrConflict)
	} else if !errors.Is(err, store.ErrNotFound) {
		return MFAEnrollmentStartResult{}, err
	}
	secret, err := security.NewTOTPSecret()
	if err != nil {
		return MFAEnrollmentStartResult{}, err
	}
	token, err := security.NewMFAEnrollmentToken()
	if err != nil {
		return MFAEnrollmentStartResult{}, err
	}
	label := principal.Email
	if label == "" {
		label = principal.DisplayName
	}
	uri, err := security.TOTPURI(secret, "Virtoka", label)
	if err != nil {
		return MFAEnrollmentStartResult{}, err
	}
	expiresAt := service.now().UTC().Add(10 * time.Minute)
	err = service.store.Write(ctx, func(tx *store.PlatformTx) error {
		challenge, err := tx.ReplaceMFAEnrollmentChallenge(ctx, principal.Kind, principal.ID,
			principal.PasswordHash, security.MFAEnrollmentTokenHash(token), secret, expiresAt)
		if err != nil {
			return err
		}
		_, err = tx.AppendAudit(ctx, store.AuditCreate{
			RequestID: request.RequestID,
			Actor: domain.PrincipalRef{
				Kind: principal.Kind, ID: principal.ID, Role: principal.Role,
			},
			Action:   "mfa.enrollment.start",
			Resource: domain.ResourceRef{Kind: domain.ResourceKindAuthentication, ID: challenge.ID},
			Result:   domain.AuditAccepted,
		})
		return err
	})
	if err != nil {
		return MFAEnrollmentStartResult{}, authenticationError(err)
	}
	return MFAEnrollmentStartResult{ChallengeToken: token, Secret: secret, URI: uri, ExpiresAt: expiresAt}, nil
}

// ConfirmMFAEnrollment atomically verifies the first code, enables MFA,
// consumes the challenge, and returns recovery codes exactly once.
func (service *Service) ConfirmMFAEnrollment(ctx context.Context, request MFAEnrollmentConfirmRequest) (MFAEnrollmentConfirmResult, error) {
	if request.RequestID == "" || request.ChallengeToken == "" || len(request.ChallengeToken) > 256 || len(request.Code) != 6 {
		return MFAEnrollmentConfirmResult{}, ErrInvalidCredentials
	}
	codes := make([]string, 0)
	hashes := make([][sha256.Size]byte, 0)
	if request.GenerateRecoveryCodes {
		codes = make([]string, 10)
		hashes = make([][sha256.Size]byte, len(codes))
		for index := range codes {
			code, err := security.NewRecoveryCode()
			if err != nil {
				return MFAEnrollmentConfirmResult{}, err
			}
			codes[index] = code
			hashes[index] = security.RecoveryCodeHash(code)
		}
	}
	invalid := false
	err := service.store.Write(ctx, func(tx *store.PlatformTx) error {
		challenge, seed, err := tx.MFAEnrollmentSeed(ctx, security.MFAEnrollmentTokenHash(request.ChallengeToken))
		if err != nil {
			if errors.Is(err, store.ErrNotFound) {
				invalid = true
				return nil
			}
			return err
		}
		defer clear(seed)
		step, valid := security.VerifyTOTP(string(seed), request.Code, service.now().UTC(), 0)
		role, err := tx.PrincipalRole(ctx, challenge.PrincipalKind, challenge.PrincipalID)
		if err != nil {
			return err
		}
		actor := domain.PrincipalRef{Kind: challenge.PrincipalKind, ID: challenge.PrincipalID, Role: role}
		if valid {
			if err := tx.AcknowledgeMFAPrompt(ctx, challenge.PrincipalKind, challenge.PrincipalID); err != nil {
				return err
			}
			credential, err := tx.EnableTOTP(ctx, challenge.PrincipalKind, challenge.PrincipalID, string(seed), hashes)
			if err != nil {
				return err
			}
			if err := tx.AdvanceTOTPStep(ctx, credential.ID, step); err != nil {
				return err
			}
			if err := tx.ConsumeMFAEnrollmentChallenge(ctx, challenge.ID); err != nil {
				return err
			}
			_, err = tx.AppendAudit(ctx, store.AuditCreate{
				RequestID: request.RequestID, Actor: actor, Action: "mfa.enrollment.complete",
				Resource: domain.ResourceRef{Kind: domain.ResourceKindAuthentication, ID: challenge.PrincipalID},
				Result:   domain.AuditSucceeded,
			})
			return err
		}
		invalid = true
		if err := tx.RejectMFAEnrollmentAttempt(ctx, challenge.ID); err != nil {
			return err
		}
		_, err = tx.AppendAudit(ctx, store.AuditCreate{
			RequestID: request.RequestID, Actor: actor, Action: "mfa.enrollment.complete",
			Resource: domain.ResourceRef{Kind: domain.ResourceKindAuthentication, ID: challenge.PrincipalID},
			Result:   domain.AuditDenied,
		})
		return err
	})
	if err != nil {
		return MFAEnrollmentConfirmResult{}, err
	}
	if invalid {
		return MFAEnrollmentConfirmResult{}, ErrInvalidCredentials
	}
	return MFAEnrollmentConfirmResult{RecoveryCodes: codes}, nil
}

// SessionRenewal contains fresh browser values for one renewed ticket.
type SessionRenewal struct {
	SessionToken string
	CSRFToken    string
}

// RenewSession replaces the current opaque ticket and starts a fresh two-hour
// lifetime. A concurrent winner makes this call a no-op for this response.
func (service *Service) RenewSession(ctx context.Context, session domain.WebSession, currentToken string) (SessionRenewal, error) {
	token, err := security.NewSessionToken()
	if err != nil {
		return SessionRenewal{}, err
	}
	csrf, err := security.NewCSRFToken()
	if err != nil {
		return SessionRenewal{}, err
	}
	err = service.store.Write(ctx, func(tx *store.PlatformTx) error {
		return tx.RenewWebSession(ctx, session.ID, security.SessionTokenHash(currentToken),
			security.SessionTokenHash(token), security.CSRFTokenHash(csrf), ticketLifetime, service.config.RotationGrace)
	})
	if errors.Is(err, store.ErrNotFound) {
		return SessionRenewal{}, nil
	}
	if err != nil {
		return SessionRenewal{}, err
	}
	return SessionRenewal{SessionToken: token, CSRFToken: csrf}, nil
}

// Login verifies the password and any configured second factor before
// atomically consuming MFA state and creating an opaque server-side session.
// A privileged account without MFA must explicitly confirm that choice for
// its first login; the confirmation can never bypass an existing MFA credential.
func (service *Service) Login(ctx context.Context, request LoginRequest) (SessionResult, error) {
	if request.RequestID == "" || len(request.Account) > 254 || len(request.Password) > security.MaxPasswordBytes ||
		len(request.SecondFactor) > 128 {
		return SessionResult{}, ErrInvalidCredentials
	}
	principal, lookupErr := service.store.PasswordPrincipalByAccount(ctx, request.Account)
	passwordValid, upgrade := security.CheckPassword(request.Password, principal.PasswordHash)
	if lookupErr != nil && !errors.Is(lookupErr, store.ErrNotFound) {
		return SessionResult{}, lookupErr
	}
	if lookupErr != nil || principal.Lifecycle != domain.UserLifecycleActive || !passwordValid {
		if err := service.auditDenied(ctx, request.RequestID, request.Account); err != nil {
			return SessionResult{}, err
		}
		return SessionResult{}, ErrInvalidCredentials
	}
	if request.Session != nil && (request.Session.PrincipalKind != principal.Kind || request.Session.PrincipalID != principal.ID) {
		return SessionResult{}, ErrInvalidCredentials
	}
	credential, seed, mfaErr := service.store.TOTPSecret(ctx, principal.Kind, principal.ID)
	now := service.now().UTC()
	privileged := principal.Role == domain.RoleAdministrator || principal.Role == domain.RoleOperator
	acknowledgeMFAPrompt := privileged && errors.Is(mfaErr, store.ErrNotFound) && !principal.MFAPromptAcknowledged
	if acknowledgeMFAPrompt && !request.WithoutMFAConfirmed {
		return SessionResult{}, ErrMFAChoiceRequired
	}
	if mfaErr != nil && !errors.Is(mfaErr, store.ErrNotFound) {
		return SessionResult{}, mfaErr
	}
	consumeStep := uint64(0)
	var recoveryHash [sha256.Size]byte
	if mfaErr == nil {
		defer clear(seed)
		if step, valid := security.VerifyTOTP(string(seed), request.SecondFactor, now, credential.LastUsedStep); valid {
			consumeStep = step
		} else {
			recoveryHash = security.RecoveryCodeHash(request.SecondFactor)
		}
	} else if request.SecondFactor != "" {
		if err := service.auditDenied(ctx, request.RequestID, request.Account); err != nil {
			return SessionResult{}, err
		}
		return SessionResult{}, ErrInvalidCredentials
	}
	sessionToken, err := security.NewSessionToken()
	if err != nil {
		return SessionResult{}, err
	}
	csrfToken, err := security.NewCSRFToken()
	if err != nil {
		return SessionResult{}, err
	}
	var upgradedHash string
	if upgrade {
		upgradedHash, err = security.HashPassword(request.Password)
		if err != nil {
			return SessionResult{}, err
		}
	}
	var session domain.WebSession
	err = service.store.Write(ctx, func(tx *store.PlatformTx) error {
		if err := tx.RequirePassword(ctx, principal.Kind, principal.ID, principal.PasswordHash); err != nil {
			return authenticationError(err)
		}
		if err := tx.RequireMFACredential(ctx, principal.Kind, principal.ID, credential.ID); err != nil {
			return authenticationError(err)
		}
		if acknowledgeMFAPrompt {
			if err := tx.AcknowledgeMFAPrompt(ctx, principal.Kind, principal.ID); err != nil {
				if errors.Is(err, store.ErrConflict) {
					return ErrInvalidCredentials
				}
				return err
			}
			if _, err := tx.AppendAudit(ctx, store.AuditCreate{
				RequestID: request.RequestID,
				Actor:     domain.PrincipalRef{Kind: principal.Kind, ID: principal.ID, Role: principal.Role},
				Action:    "mfa.enrollment.skip",
				Resource:  domain.ResourceRef{Kind: domain.ResourceKindAuthentication, ID: principal.ID},
				Result:    domain.AuditSucceeded,
			}); err != nil {
				return err
			}
		}
		if mfaErr == nil {
			if consumeStep != 0 {
				if err := tx.AdvanceTOTPStep(ctx, credential.ID, consumeStep); err != nil {
					if errors.Is(err, store.ErrConflict) {
						return ErrInvalidCredentials
					}
					return err
				}
			} else if err := tx.ConsumeRecoveryCode(ctx, principal.Kind, principal.ID, recoveryHash); err != nil {
				return authenticationError(err)
			}
		}
		if upgrade {
			if err := tx.UpgradePasswordHash(ctx, principal.Kind, principal.ID, principal.PasswordHash, upgradedHash); err != nil {
				return authenticationError(err)
			}
		}
		if request.Session != nil {
			if err := tx.AuthenticateWebSession(ctx, *request.Session); err != nil {
				return authenticationError(err)
			}
			session = *request.Session
			session.AuthenticatedAt = now
		} else {
			session, err = tx.CreateWebSession(ctx, store.WebSessionCreate{
				PrincipalKind: principal.Kind, PrincipalID: principal.ID,
				TokenHash: security.SessionTokenHash(sessionToken), CSRFHash: security.CSRFTokenHash(csrfToken),
				ExpiresAt: now.Add(ticketLifetime), AuthenticatedAt: now,
			})
			if err != nil {
				return err
			}
		}
		action := "auth.login"
		if request.Session != nil {
			action = "auth.session.verify"
		}
		_, err = tx.AppendAudit(ctx, store.AuditCreate{
			RequestID: request.RequestID,
			Actor:     domain.PrincipalRef{Kind: principal.Kind, ID: principal.ID, Role: principal.Role},
			Action:    action, Resource: domain.ResourceRef{Kind: domain.ResourceKindAuthentication, ID: principal.ID},
			Result: domain.AuditSucceeded,
		})
		return err
	})
	if err != nil {
		if errors.Is(err, ErrInvalidCredentials) {
			if auditErr := service.auditDenied(ctx, request.RequestID, request.Account); auditErr != nil {
				return SessionResult{}, auditErr
			}
		}
		return SessionResult{}, err
	}
	authenticated := authPrincipal(principal, session.ID, now)
	return SessionResult{
		Principal: authenticated, Session: session, SessionToken: sessionToken, CSRFToken: csrfToken,
	}, nil
}

// ChangePassword verifies the current credential, writes one new Argon2id
// hash, and revokes every existing session and API token atomically.
func (service *Service) ChangePassword(ctx context.Context, principal domain.AuthPrincipal, request PasswordChange) error {
	if principal.SessionID == "" || principal.Kind == domain.PrincipalKindAPIToken || request.RequestID == "" {
		return ErrInvalidCredentials
	}
	stored, err := service.store.PasswordPrincipalByID(ctx, principal.Kind, principal.ID)
	valid, _ := security.CheckPassword(request.CurrentPassword, stored.PasswordHash)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return err
	}
	if err != nil || stored.Kind != principal.Kind || stored.ID != principal.ID {
		return ErrInvalidCredentials
	}
	if !valid {
		return ErrIncorrectCurrentPassword
	}
	if same, _ := security.CheckPassword(request.NewPassword, stored.PasswordHash); same {
		return fmt.Errorf("%w: new password must differ from the current password", store.ErrInvalid)
	}
	hash, err := security.HashPassword(request.NewPassword)
	if err != nil {
		return fmt.Errorf("%w: %v", store.ErrInvalid, err)
	}
	return service.store.Write(ctx, func(tx *store.PlatformTx) error {
		if err := tx.RequirePassword(ctx, principal.Kind, principal.ID, stored.PasswordHash); err != nil {
			return authenticationError(err)
		}
		if err := tx.UpdatePassword(ctx, principal.Kind, principal.ID, hash); err != nil {
			return err
		}
		_, err := tx.AppendAudit(ctx, store.AuditCreate{
			RequestID: request.RequestID, Actor: principalRef(principal), Action: "auth.password.change",
			Resource: domain.ResourceRef{Kind: domain.ResourceKindAuthentication, ID: principal.ID},
			Result:   domain.AuditSucceeded,
		})
		return err
	})
}

// ChangeProfile updates the current platform user's mutable contact data.
func (service *Service) ChangeProfile(ctx context.Context, principal domain.AuthPrincipal, request ProfileChange) (domain.User, error) {
	if principal.SessionID == "" || principal.Kind != domain.PrincipalKindUser || request.RequestID == "" {
		return domain.User{}, ErrInvalidCredentials
	}
	var user domain.User
	err := service.store.Write(ctx, func(tx *store.PlatformTx) error {
		before, err := tx.GetPlatformUser(ctx, domain.UserID(principal.ID))
		if err != nil {
			return err
		}
		user, err = tx.SetUserProfile(ctx, before.ID, request.Email, request.LastName, request.FirstName)
		if err != nil {
			return err
		}
		beforeJSON, err := json.Marshal(before)
		if err != nil {
			return err
		}
		afterJSON, err := json.Marshal(user)
		if err != nil {
			return err
		}
		_, err = tx.AppendAudit(ctx, store.AuditCreate{
			RequestID: request.RequestID, Actor: principalRef(principal), Action: "user.profile.change",
			Resource: domain.ResourceRef{Kind: domain.ResourceKindUser, ID: principal.ID},
			Before:   beforeJSON, After: afterJSON, Result: domain.AuditSucceeded,
		})
		return err
	})
	return user, err
}

// AuthenticateSession resolves an opaque, unexpired browser ticket.
func (service *Service) AuthenticateSession(ctx context.Context, token string, targetID domain.UserID) (domain.AuthPrincipal, domain.WebSession, [sha256.Size]byte, error) {
	if token == "" || len(token) > 256 {
		return domain.AuthPrincipal{}, domain.WebSession{}, [sha256.Size]byte{}, ErrInvalidCredentials
	}
	now := service.now().UTC()
	principal, session, csrfHash, err := service.store.PrincipalBySessionHash(ctx, security.SessionTokenHash(token), targetID, now)
	if err != nil {
		return domain.AuthPrincipal{}, domain.WebSession{}, [sha256.Size]byte{}, authenticationError(err)
	}
	return principal, session, csrfHash, nil
}

// VerifyCSRF checks the session-bound header without exposing the stored hash.
func VerifyCSRF(expected [sha256.Size]byte, token string) error {
	actual := security.CSRFTokenHash(token)
	if token == "" || subtle.ConstantTimeCompare(expected[:], actual[:]) != 1 {
		return ErrCSRF
	}
	return nil
}

// AuthenticateAPIToken resolves one scoped bearer and records bounded activity.
func (service *Service) AuthenticateAPIToken(ctx context.Context, bearer string) (domain.AuthPrincipal, error) {
	if !strings.HasPrefix(bearer, security.APITokenMarker) || len(bearer) > 256 {
		return domain.AuthPrincipal{}, ErrInvalidCredentials
	}
	now := service.now().UTC()
	principal, token, err := service.store.PrincipalByAPITokenHash(ctx, security.APITokenHash(bearer), now)
	if err != nil {
		return domain.AuthPrincipal{}, authenticationError(err)
	}
	cutoff := now.Add(-service.config.TokenActivityInterval)
	if token.LastUsedAt == nil || !token.LastUsedAt.After(cutoff) {
		service.store.SampleAPITokenActivity(ctx, token.ID, now, cutoff)
	}
	return principal, nil
}

func authenticationError(err error) error {
	if errors.Is(err, store.ErrNotFound) {
		return ErrInvalidCredentials
	}
	return err
}

// Logout revokes the exact current browser session.
func (service *Service) Logout(ctx context.Context, principal domain.AuthPrincipal, requestID string) error {
	if principal.SessionID == "" || principal.Impersonating() || requestID == "" {
		return ErrInvalidCredentials
	}
	return service.store.Write(ctx, func(tx *store.PlatformTx) error {
		if err := tx.RevokeWebSession(ctx, principal.SessionID); err != nil {
			return err
		}
		_, err := tx.AppendAudit(ctx, store.AuditCreate{
			RequestID: requestID, Actor: principalRef(principal), Action: "auth.logout",
			Resource: domain.ResourceRef{Kind: domain.ResourceKindAuthentication, ID: principal.ID},
			Result:   domain.AuditSucceeded,
		})
		return err
	})
}

// CreateAPIToken generates a bearer independent from every other key domain.
func (service *Service) CreateAPIToken(ctx context.Context, principal domain.AuthPrincipal, request APITokenRequest) (APITokenResult, error) {
	if request.RequestID == "" || request.IdempotencyKey == "" || principal.Kind == domain.PrincipalKindAPIToken {
		return APITokenResult{}, fmt.Errorf("API token creation requires an authenticated account session")
	}
	bearer, err := security.NewAPIToken()
	if err != nil {
		return APITokenResult{}, err
	}
	var token domain.APIToken
	var reused bool
	err = service.store.Write(ctx, func(tx *store.PlatformTx) error {
		input, err := json.Marshal(struct {
			Name      string     `json:"name"`
			Scopes    []string   `json:"scopes"`
			ExpiresAt *time.Time `json:"expires_at,omitempty"`
		}{request.Name, request.Scopes, request.ExpiresAt})
		if err != nil {
			return err
		}
		receipt, err := tx.CommandReceipt(ctx, store.CommandRequest{
			PrincipalID: principal.ID, Method: "POST", Scope: "/api/v1/auth/tokens",
			Key: request.IdempotencyKey, Input: input, ExpiresAt: service.now().UTC().Add(7 * 24 * time.Hour),
		})
		if err != nil {
			return err
		}
		if receipt.Reused {
			reused = true
			return json.Unmarshal(receipt.Response, &token)
		}
		ownerScope := domain.UserID("")
		if principal.Role == domain.RoleUser {
			ownerScope = domain.UserID(principal.ID)
		}
		token, err = tx.CreatePlatformAPIToken(ctx, store.PlatformAPITokenCreate{
			OwnerPrincipalKind: principal.Kind, OwnerPrincipalID: principal.ID,
			Name: request.Name, Prefix: security.APITokenPrefix(bearer), TokenHash: security.APITokenHash(bearer),
			Role: principal.Role, Scopes: request.Scopes, OwnerScopeID: ownerScope, ExpiresAt: request.ExpiresAt,
		})
		if err != nil {
			return err
		}
		_, err = tx.AppendAudit(ctx, store.AuditCreate{
			RequestID: request.RequestID, Actor: principalRef(principal), Action: "api_token.create",
			Resource: domain.ResourceRef{Kind: domain.ResourceKindAuthentication, ID: token.ID}, Result: domain.AuditSucceeded,
		})
		if err != nil {
			return err
		}
		response, err := json.Marshal(token)
		if err != nil {
			return err
		}
		return tx.CommitCommand(ctx, receipt, 201, response)
	})
	if err != nil {
		return APITokenResult{}, err
	}
	if reused {
		bearer = ""
	}
	return APITokenResult{Token: token, Bearer: bearer, Reused: reused}, nil
}

func (service *Service) auditDenied(ctx context.Context, requestID, username string) error {
	identity := sha256.Sum256([]byte(strings.ToLower(strings.TrimSpace(username))))
	return service.store.Write(ctx, func(tx *store.PlatformTx) error {
		_, err := tx.AppendAudit(ctx, store.AuditCreate{
			RequestID: requestID,
			Actor:     domain.PrincipalRef{Kind: domain.PrincipalKindSystem, ID: "anonymous"},
			Action:    "auth.login", Resource: domain.ResourceRef{
				Kind: domain.ResourceKindAuthentication, ID: fmt.Sprintf("login:%x", identity[:8]),
			}, Result: domain.AuditDenied,
		})
		return err
	})
}

func authPrincipal(principal store.PasswordPrincipal, sessionID string, authenticatedAt time.Time) domain.AuthPrincipal {
	result := domain.AuthPrincipal{
		Kind: principal.Kind, ID: principal.ID, DisplayName: principal.DisplayName,
		Role:      principal.Role,
		SessionID: sessionID, AuthenticatedAt: authenticatedAt,
	}
	if principal.Kind == domain.PrincipalKindUser && principal.Role == domain.RoleUser {
		result.OwnerScopeID = domain.UserID(principal.ID)
	}
	return result
}

func principalRef(principal domain.AuthPrincipal) domain.PrincipalRef {
	return domain.PrincipalRef{Kind: principal.Kind, ID: principal.ID, Role: principal.Role}
}
