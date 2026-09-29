package domain

import (
	"fmt"
	"slices"
	"time"
)

// GroupID identifies a user-owned collaboration group.
type GroupID string

// GroupLifecycle separates an ordinary group from the security freeze caused
// by suspending its last available owner.
type GroupLifecycle string

const (
	GroupLifecycleActive           GroupLifecycle = "active"
	GroupLifecycleOwnerUnavailable GroupLifecycle = "owner_unavailable"
	GroupLifecycleClosing          GroupLifecycle = "closing"
	GroupLifecycleClosed           GroupLifecycle = "closed"
)

// GroupRole grants group administration only. It never grants Server access.
type GroupRole string

const (
	GroupRoleOwner  GroupRole = "owner"
	GroupRoleAdmin  GroupRole = "admin"
	GroupRoleMember GroupRole = "member"
)

// Group is a collaboration boundary. Server ownership and usage attribution remain on a User.
type Group struct {
	ID            GroupID        `json:"id"`
	CreatorUserID UserID         `json:"creator_user_id"`
	Name          string         `json:"name"`
	Lifecycle     GroupLifecycle `json:"lifecycle"`
	CreatedAt     time.Time      `json:"created_at"`
	UpdatedAt     time.Time      `json:"updated_at"`
	ClosedAt      *time.Time     `json:"closed_at,omitempty"`
	CloseReason   string         `json:"close_reason,omitempty"`
}

// GroupMembership is one immutable authorization interval. Role changes close
// the current interval and create the next generation.
type GroupMembership struct {
	ID         string            `json:"id"`
	GroupID    GroupID           `json:"group_id"`
	UserID     UserID            `json:"user_id"`
	Role       GroupRole         `json:"role"`
	Generation uint64            `json:"generation"`
	Interval   EffectiveInterval `json:"interval"`
	EndReason  string            `json:"end_reason,omitempty"`
}

// GroupMember combines the authorization interval with the minimum account
// identity needed by Group members to manage collaboration.
type GroupMember struct {
	Membership GroupMembership `json:"membership"`
	LastName   string          `json:"last_name"`
	Lifecycle  UserLifecycle   `json:"user_lifecycle"`
}

// GroupInvitationState is the one-way response lifecycle of an invitation.
type GroupInvitationState string

const (
	GroupInvitationPending  GroupInvitationState = "pending"
	GroupInvitationAccepted GroupInvitationState = "accepted"
	GroupInvitationRejected GroupInvitationState = "rejected"
	GroupInvitationRevoked  GroupInvitationState = "revoked"
	GroupInvitationExpired  GroupInvitationState = "expired"
)

// GroupInvitation is bound to an existing UserID. InviteeEmail records the
// address selected at invitation time; later email ownership grants no access.
type GroupInvitation struct {
	ID            string               `json:"id"`
	GroupID       GroupID              `json:"group_id"`
	GroupName     string               `json:"group_name"`
	InviteeEmail  string               `json:"invitee_email"`
	InviteeUserID UserID               `json:"invitee_user_id,omitzero"`
	InviterUserID UserID               `json:"inviter_user_id"`
	State         GroupInvitationState `json:"state"`
	ExpiresAt     time.Time            `json:"expires_at"`
	CreatedAt     time.Time            `json:"created_at"`
	RespondedAt   *time.Time           `json:"responded_at,omitempty"`
}

// ServerDelegation grants a bounded action set to one current Membership. It
// does not change Server ownership, entitlement, or usage attribution.
type ServerDelegation struct {
	ID                   string            `json:"id"`
	GroupID              GroupID           `json:"group_id"`
	ServerID             ServerID          `json:"server_id"`
	OwnerAssignmentID    string            `json:"owner_assignment_id"`
	GrantorUserID        UserID            `json:"grantor_user_id"`
	GranteeMembershipID  string            `json:"grantee_membership_id"`
	MembershipGeneration uint64            `json:"membership_generation"`
	Generation           uint64            `json:"generation"`
	Actions              []Action          `json:"actions"`
	Interval             EffectiveInterval `json:"interval"`
	EndReason            string            `json:"end_reason,omitempty"`
}

// GroupDelegation adds the collaboration identities needed to render one
// grant without loading unrelated Server and Membership pages in the client.
type GroupDelegation struct {
	ServerDelegation
	ServerName  string `json:"server_name"`
	GrantorName string `json:"grantor_name"`
	GranteeName string `json:"grantee_name"`
}

// NormalizeDelegatedActions validates, sorts, and deduplicates a Server
// delegation action set. Platform administration actions are deliberately not delegable.
func NormalizeDelegatedActions(actions []Action) ([]Action, error) {
	if len(actions) == 0 || len(actions) > 32 {
		return nil, fmt.Errorf("delegation must contain between 1 and 32 actions")
	}
	normalized := append([]Action(nil), actions...)
	slices.Sort(normalized)
	normalized = slices.Compact(normalized)
	for _, action := range normalized {
		if !delegableServerAction(action) {
			return nil, fmt.Errorf("action %q is not delegable", action)
		}
	}
	if !slices.Contains(normalized, ActionServerRead) {
		return nil, fmt.Errorf("delegation must include %q", ActionServerRead)
	}
	return normalized, nil
}

func delegableServerAction(action Action) bool {
	switch action {
	case ActionServerRead, ActionServerAddressRead, ActionServerStart,
		ActionServerShutdown, ActionServerPowerOff, ActionServerReboot,
		ActionServerReinstall, ActionServerRescueEnter, ActionServerRescueExit,
		ActionServerConsole, ActionServerVolumeGrow,
		ActionServerVolumeCreate, ActionServerVolumeAttach,
		ActionServerVolumeDelete, ActionServerNICCreate, ActionServerNICUpdate,
		ActionServerNICReaddress,
		ActionServerNICDelete, ActionServerMediaMount, ActionServerMediaEject,
		ActionServerReverseDNS,
		ActionServerMetricsRead, ActionServerUsageRead, ActionBackupRead, ActionBackupCreate,
		ActionBackupDelete, ActionBackupSchedule:
		return true
	default:
		return false
	}
}
