package domain

import "time"

// AuthPrincipal is a platform identity resolved by session or Public API token.
type AuthPrincipal struct {
	Kind            PrincipalKind `json:"kind"`
	ID              string        `json:"id"`
	DisplayName     string        `json:"display_name"`
	Role            Role          `json:"role"`
	OwnerScopeID    UserID        `json:"owner_scope_id,omitempty"`
	SessionID       string        `json:"session_id,omitempty"`
	TokenID         string        `json:"token_id,omitempty"`
	Scopes          []string      `json:"scopes,omitempty"`
	AuthenticatedAt time.Time     `json:"authenticated_at"`
	ImpersonatorID  string        `json:"impersonator_id,omitempty"`
}

// Impersonating reports whether this is the target user identity of an
// administrator session. The authenticated administrator remains the session owner.
func (principal AuthPrincipal) Impersonating() bool { return principal.ImpersonatorID != "" }

// ImpersonatedUserID selects the same customer when revalidating a console.
func (principal AuthPrincipal) ImpersonatedUserID() UserID {
	if principal.Impersonating() {
		return UserID(principal.ID)
	}
	return ""
}

// HasScope reports whether a Public API token grants one bounded API domain.
// Browser sessions are role-authorized and therefore have no token scope list.
func (principal AuthPrincipal) HasScope(scope string) bool {
	if principal.Kind != PrincipalKindAPIToken {
		return true
	}
	for _, actual := range principal.Scopes {
		if actual == scope {
			return true
		}
	}
	return false
}

// HasRecentSession reports whether the principal is backed by a browser
// session whose primary authentication remains inside the caller's window.
func (principal AuthPrincipal) HasRecentSession(now time.Time, maximumAge time.Duration) bool {
	if principal.Kind == PrincipalKindAPIToken || principal.SessionID == "" ||
		principal.AuthenticatedAt.IsZero() || maximumAge <= 0 {
		return false
	}
	now = now.UTC()
	authenticatedAt := principal.AuthenticatedAt.UTC()
	return !authenticatedAt.After(now) && now.Sub(authenticatedAt) <= maximumAge
}

// HasActionAuthentication accepts an authenticated API token or a recently
// authenticated browser session. Callers must separately enforce role, scope,
// resource ownership and operation preconditions.
func (principal AuthPrincipal) HasActionAuthentication(now time.Time, maximumAge time.Duration) bool {
	if principal.Kind == PrincipalKindAPIToken {
		return principal.TokenID != "" && principal.ID == principal.TokenID
	}
	return principal.HasRecentSession(now, maximumAge)
}

// WebSession is an opaque server-side browser session.
type WebSession struct {
	ID              string        `json:"id"`
	PrincipalKind   PrincipalKind `json:"principal_kind"`
	PrincipalID     string        `json:"principal_id"`
	CreatedAt       time.Time     `json:"created_at"`
	RotatedAt       time.Time     `json:"rotated_at"`
	LastSeenAt      time.Time     `json:"last_seen_at"`
	ExpiresAt       time.Time     `json:"expires_at"`
	AuthenticatedAt time.Time     `json:"authenticated_at"`
	RevokedAt       *time.Time    `json:"revoked_at,omitempty"`
}

// APIToken is Public API authorization metadata; the bearer value is never returned here.
type APIToken struct {
	ID                 string        `json:"id"`
	OwnerPrincipalKind PrincipalKind `json:"owner_principal_kind"`
	OwnerPrincipalID   string        `json:"owner_principal_id"`
	Name               string        `json:"name"`
	Prefix             string        `json:"prefix"`
	Role               Role          `json:"role"`
	Scopes             []string      `json:"scopes"`
	OwnerScopeID       UserID        `json:"owner_scope_id,omitempty"`
	CreatedAt          time.Time     `json:"created_at"`
	ExpiresAt          *time.Time    `json:"expires_at,omitempty"`
	LastUsedAt         *time.Time    `json:"last_used_at,omitempty"`
	RevokedAt          *time.Time    `json:"revoked_at,omitempty"`
}

// MFACredential is encrypted TOTP metadata; Seed never leaves the auth service.
type MFACredential struct {
	ID            string        `json:"id"`
	PrincipalKind PrincipalKind `json:"principal_kind"`
	PrincipalID   string        `json:"principal_id"`
	EnabledAt     time.Time     `json:"enabled_at"`
	LastUsedStep  uint64        `json:"last_used_step"`
}
