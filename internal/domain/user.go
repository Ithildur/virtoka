package domain

import "time"

// UserID is the stable platform identity of a user account.
type UserID string

// UserLifecycle describes whether an account may authenticate and own new work.
type UserLifecycle string

const (
	UserLifecycleActive    UserLifecycle = "active"
	UserLifecycleSuspended UserLifecycle = "suspended"
	UserLifecycleClosed    UserLifecycle = "closed"
)

// Valid reports whether the lifecycle is a defined account state.
func (lifecycle UserLifecycle) Valid() bool {
	return lifecycle == UserLifecycleActive || lifecycle == UserLifecycleSuspended || lifecycle == UserLifecycleClosed
}

// Role is a platform role and never a PVE or SSH identity.
type Role string

const (
	RoleAdministrator Role = "administrator"
	RoleOperator      Role = "operator"
	RoleSupport       Role = "support"
	RoleViewer        Role = "viewer"
	RoleUser          Role = "user"
)

// User is a platform account. Authentication secrets are stored separately.
type User struct {
	ID        UserID        `json:"id"`
	Number    int64         `json:"number"`
	Email     string        `json:"email"`
	LastName  string        `json:"last_name"`
	FirstName string        `json:"first_name"`
	Role      Role          `json:"role"`
	Lifecycle UserLifecycle `json:"lifecycle"`
	CreatedAt time.Time     `json:"created_at"`
	UpdatedAt time.Time     `json:"updated_at"`
	ClosedAt  *time.Time    `json:"closed_at,omitempty"`
}

// UserSSHKey is one named public key available for Linux guest access.
// Revocation does not alter Operations that already captured the key material.
type UserSSHKey struct {
	ID          string     `json:"id"`
	UserID      UserID     `json:"user_id"`
	Name        string     `json:"name"`
	PublicKey   string     `json:"public_key"`
	Fingerprint string     `json:"fingerprint"`
	CreatedAt   time.Time  `json:"created_at"`
	RevokedAt   *time.Time `json:"revoked_at,omitempty"`
}

// EffectiveInterval is a half-open UTC interval. A nil end means open-ended.
type EffectiveInterval struct {
	From  time.Time  `json:"effective_from"`
	Until *time.Time `json:"effective_until,omitempty"`
}

// ServerAssignment binds one Owner to a Server for an immutable interval.
type ServerAssignment struct {
	ID       string            `json:"id"`
	ServerID ServerID          `json:"server_id"`
	OwnerID  UserID            `json:"owner_id"`
	Interval EffectiveInterval `json:"interval"`
	Reason   string            `json:"reason,omitempty"`
	ActorID  string            `json:"actor_id"`
}
