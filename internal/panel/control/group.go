package control

import (
	"context"
	"slices"
	"time"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/panel/store"
)

// GroupCreate creates one user collaboration boundary.
type GroupCreate struct {
	Name string `json:"name"`
}

// GroupRename changes only the display name.
type GroupRename struct {
	Name string `json:"name"`
}

// GroupClose closes all Group-derived authorization.
type GroupClose struct {
	Reason string `json:"reason"`
}

// GroupInvitationCreate targets one normalized email.
type GroupInvitationCreate struct {
	InviteeEmail string    `json:"invitee_email"`
	ExpiresAt    time.Time `json:"expires_at"`
}

// GroupInvitationRespond accepts or rejects a target-bound invitation.
type GroupInvitationRespond struct {
	Accept bool `json:"accept"`
}

// GroupInvitationRevoke closes a pending invitation. The reason is audit context.
type GroupInvitationRevoke struct {
	Reason string `json:"reason"`
}

// GroupMembershipRoleChange replaces one exact Membership generation.
type GroupMembershipRoleChange struct {
	ExpectedGeneration uint64           `json:"expected_generation"`
	Role               domain.GroupRole `json:"role"`
}

// GroupMembershipRemove closes one exact Membership generation.
type GroupMembershipRemove struct {
	ExpectedGeneration uint64 `json:"expected_generation"`
	Reason             string `json:"reason"`
}

// GroupOwnerRestore is the administrator-only recovery from owner_unavailable.
type GroupOwnerRestore struct {
	UserID domain.UserID `json:"user_id"`
}

// ServerDelegationChange replaces one current member/Server grant.
type ServerDelegationChange struct {
	MembershipID string          `json:"membership_id"`
	Actions      []domain.Action `json:"actions"`
}

// ServerDelegationRevoke closes one exact Delegation generation.
type ServerDelegationRevoke struct {
	ExpectedGeneration uint64 `json:"expected_generation"`
	Reason             string `json:"reason"`
}

// GroupCreated is the complete non-secret result of Group creation.
type GroupCreated struct {
	Group      domain.Group           `json:"group"`
	Membership domain.GroupMembership `json:"membership"`
}

// GroupOwnerRestored reports both facts changed by administrator recovery.
type GroupOwnerRestored struct {
	Group      domain.Group           `json:"group"`
	Membership domain.GroupMembership `json:"membership"`
}

// ListGroups returns either the caller's Groups or the administrator view.
func (service *ManagementService) ListGroups(ctx context.Context, actor domain.AuthPrincipal,
	search store.ListSearch, after domain.GroupID, limit int) ([]domain.Group, error) {
	if actor.Role == domain.RoleAdministrator && actor.HasScope("groups:read") {
		return service.store.ListGroups(ctx, store.GroupFilter{ListSearch: search}, after, limit)
	}
	userID, err := groupActorUserID(actor, "groups:read")
	if err != nil {
		return nil, err
	}
	return service.store.ListGroups(ctx, store.GroupFilter{UserID: userID, ListSearch: search}, after, limit)
}

// GetGroup returns a Group only to a current member or administrator.
func (service *ManagementService) GetGroup(ctx context.Context, actor domain.AuthPrincipal,
	groupID domain.GroupID) (domain.Group, error) {
	group, err := service.store.GetGroup(ctx, groupID)
	if err != nil {
		return domain.Group{}, err
	}
	if actor.Role == domain.RoleAdministrator && actor.HasScope("groups:read") {
		return group, nil
	}
	userID, err := groupActorUserID(actor, "groups:read")
	if err != nil {
		return domain.Group{}, err
	}
	if _, err := service.store.CurrentGroupMembership(ctx, groupID, userID); err != nil {
		return domain.Group{}, ErrForbidden
	}
	return group, nil
}

// ListGroupMemberships returns current members to current members or administrator.
func (service *ManagementService) ListGroupMemberships(ctx context.Context, actor domain.AuthPrincipal,
	groupID domain.GroupID, after string, limit int) ([]domain.GroupMember, error) {
	if _, err := service.GetGroup(ctx, actor, groupID); err != nil {
		return nil, err
	}
	return service.store.ListGroupMemberships(ctx, groupID, after, limit)
}

// ListGroupInvitations is restricted to Group owner/admin or platform administrator.
func (service *ManagementService) ListGroupInvitations(ctx context.Context, actor domain.AuthPrincipal,
	groupID domain.GroupID, after string, limit int) ([]domain.GroupInvitation, error) {
	if actor.Role != domain.RoleAdministrator || !actor.HasScope("groups:read") {
		userID, err := groupActorUserID(actor, "groups:read")
		if err != nil {
			return nil, err
		}
		membership, err := service.store.CurrentGroupMembership(ctx, groupID, userID)
		if err != nil || membership.Role != domain.GroupRoleOwner && membership.Role != domain.GroupRoleAdmin {
			return nil, ErrForbidden
		}
	}
	return service.store.ListGroupInvitations(ctx, groupID, after, limit)
}

// ListPendingGroupInvitations returns the caller's invitation inbox.
func (service *ManagementService) ListPendingGroupInvitations(ctx context.Context,
	actor domain.AuthPrincipal, after string, limit int) ([]domain.GroupInvitation, error) {
	userID, err := groupActorUserID(actor, "groups:read")
	if err != nil {
		return nil, err
	}
	user, err := service.store.GetPlatformUser(ctx, userID)
	if err != nil {
		return nil, err
	}
	return service.store.ListPendingGroupInvitations(ctx, user, after, limit)
}

// ListGroupDelegations returns current grants to Group members or administrator.
func (service *ManagementService) ListGroupDelegations(ctx context.Context, actor domain.AuthPrincipal,
	groupID domain.GroupID, serverID domain.ServerID, after string, limit int) ([]domain.GroupDelegation, error) {
	if _, err := service.GetGroup(ctx, actor, groupID); err != nil {
		return nil, err
	}
	return service.store.ListGroupDelegations(ctx, groupID, serverID, actor.Role, after, limit)
}

// CreateGroup creates the first owner in the same idempotent transaction.
func (service *ManagementService) CreateGroup(ctx context.Context, actor domain.AuthPrincipal,
	command Command, input GroupCreate) (GroupCreated, bool, error) {
	userID, err := groupActorUserID(actor, "groups:write")
	if err != nil {
		return GroupCreated{}, false, err
	}
	return runCommand(ctx, service, actor, command, "POST", "/api/v1/groups", input, 201,
		func(tx *store.PlatformTx) (GroupCreated, error) {
			group, membership, err := tx.CreateGroup(ctx, userID, input.Name)
			if err != nil {
				return GroupCreated{}, err
			}
			result := GroupCreated{Group: group, Membership: membership}
			return result, auditMutationWithContext(ctx, tx, actor, command.RequestID, "group.create",
				domain.ResourceRef{Kind: domain.ResourceKindGroup, ID: string(group.ID)}, nil, result,
				store.AuditCreate{GroupID: group.ID, MembershipID: membership.ID,
					MembershipGeneration: membership.Generation})
		})
}

// RenameGroup requires the current owner generation at execution time.
func (service *ManagementService) RenameGroup(ctx context.Context, actor domain.AuthPrincipal,
	command Command, groupID domain.GroupID, input GroupRename) (domain.Group, bool, error) {
	userID, err := groupActorUserID(actor, "groups:write")
	if err != nil {
		return domain.Group{}, false, err
	}
	return runCommand(ctx, service, actor, command, "PATCH", "/api/v1/groups/"+string(groupID), input, 200,
		func(tx *store.PlatformTx) (domain.Group, error) {
			if _, err := requireGroupRoles(ctx, tx, groupID, userID, domain.GroupRoleOwner); err != nil {
				return domain.Group{}, err
			}
			before, err := tx.GetGroup(ctx, groupID)
			if err != nil {
				return domain.Group{}, err
			}
			group, err := tx.RenameGroup(ctx, groupID, input.Name)
			if err != nil {
				return domain.Group{}, err
			}
			return group, auditMutationWithContext(ctx, tx, actor, command.RequestID, "group.rename",
				domain.ResourceRef{Kind: domain.ResourceKindGroup, ID: string(groupID)}, before, group,
				store.AuditCreate{GroupID: groupID})
		})
}

// CloseGroup requires a current owner and preserves every authorization interval.
func (service *ManagementService) CloseGroup(ctx context.Context, actor domain.AuthPrincipal,
	command Command, groupID domain.GroupID, input GroupClose) (domain.Group, bool, error) {
	userID, err := groupActorUserID(actor, "groups:write")
	if err != nil {
		return domain.Group{}, false, err
	}
	return runCommand(ctx, service, actor, command, "POST", "/api/v1/groups/"+string(groupID)+"/close", input, 200,
		func(tx *store.PlatformTx) (domain.Group, error) {
			if _, err := requireGroupRoles(ctx, tx, groupID, userID, domain.GroupRoleOwner); err != nil {
				return domain.Group{}, err
			}
			before, err := tx.GetGroup(ctx, groupID)
			if err != nil {
				return domain.Group{}, err
			}
			group, err := tx.CloseGroup(ctx, groupID, input.Reason)
			if err != nil {
				return domain.Group{}, err
			}
			return group, auditMutationWithContext(ctx, tx, actor, command.RequestID, "group.close",
				domain.ResourceRef{Kind: domain.ResourceKindGroup, ID: string(groupID)}, before, group,
				store.AuditCreate{GroupID: groupID})
		})
}

// CreateGroupInvitation requires current Group owner/admin authority.
func (service *ManagementService) CreateGroupInvitation(ctx context.Context, actor domain.AuthPrincipal,
	command Command, groupID domain.GroupID, input GroupInvitationCreate) (domain.GroupInvitation, bool, error) {
	userID, err := groupActorUserID(actor, "groups:write")
	if err != nil {
		return domain.GroupInvitation{}, false, err
	}
	return runCommand(ctx, service, actor, command, "POST", "/api/v1/groups/"+string(groupID)+"/invitations", input, 201,
		func(tx *store.PlatformTx) (domain.GroupInvitation, error) {
			if _, err := requireGroupRoles(ctx, tx, groupID, userID, domain.GroupRoleOwner, domain.GroupRoleAdmin); err != nil {
				return domain.GroupInvitation{}, err
			}
			invitation, err := tx.CreateGroupInvitation(ctx, store.GroupInvitationCreate{
				GroupID: groupID, InviterUserID: userID, InviteeEmail: input.InviteeEmail,
				ExpiresAt: input.ExpiresAt,
			})
			if err != nil {
				return domain.GroupInvitation{}, err
			}
			return invitation, auditMutationWithContext(ctx, tx, actor, command.RequestID, "group.invitation.create",
				domain.ResourceRef{Kind: domain.ResourceKindGroup, ID: string(groupID)}, nil,
				groupInvitationAudit(invitation), store.AuditCreate{GroupID: groupID})
		})
}

// RespondGroupInvitation lets only the target active User consume the invitation.
func (service *ManagementService) RespondGroupInvitation(ctx context.Context, actor domain.AuthPrincipal,
	command Command, invitationID string, input GroupInvitationRespond) (store.GroupInvitationResponse, bool, error) {
	userID, err := groupActorUserID(actor, "groups:write")
	if err != nil {
		return store.GroupInvitationResponse{}, false, err
	}
	return runCommand(ctx, service, actor, command, "POST", "/api/v1/group-invitations/"+invitationID+"/response", input, 200,
		func(tx *store.PlatformTx) (store.GroupInvitationResponse, error) {
			result, err := tx.RespondGroupInvitation(ctx, invitationID, userID, input.Accept)
			if err != nil {
				return store.GroupInvitationResponse{}, err
			}
			audit := store.AuditCreate{GroupID: result.Invitation.GroupID}
			if result.Membership != nil {
				audit.MembershipID = result.Membership.ID
				audit.MembershipGeneration = result.Membership.Generation
			}
			return result, auditMutationWithContext(ctx, tx, actor, command.RequestID, "group.invitation.respond",
				domain.ResourceRef{Kind: domain.ResourceKindGroup, ID: string(result.Invitation.GroupID)}, nil,
				map[string]any{"invitation": groupInvitationAudit(result.Invitation), "membership": result.Membership}, audit)
		})
}

// RevokeGroupInvitation requires current Group owner/admin authority.
func (service *ManagementService) RevokeGroupInvitation(ctx context.Context, actor domain.AuthPrincipal,
	command Command, groupID domain.GroupID, invitationID string,
	input GroupInvitationRevoke) (domain.GroupInvitation, bool, error) {
	userID, err := groupActorUserID(actor, "groups:write")
	if err != nil {
		return domain.GroupInvitation{}, false, err
	}
	scope := "/api/v1/groups/" + string(groupID) + "/invitations/" + invitationID
	return runCommand(ctx, service, actor, command, "DELETE", scope, input, 200,
		func(tx *store.PlatformTx) (domain.GroupInvitation, error) {
			if _, err := requireGroupRoles(ctx, tx, groupID, userID, domain.GroupRoleOwner, domain.GroupRoleAdmin); err != nil {
				return domain.GroupInvitation{}, err
			}
			invitation, err := tx.RevokeGroupInvitation(ctx, groupID, invitationID)
			if err != nil {
				return domain.GroupInvitation{}, err
			}
			return invitation, auditMutationWithContext(ctx, tx, actor, command.RequestID, "group.invitation.revoke",
				domain.ResourceRef{Kind: domain.ResourceKindGroup, ID: string(groupID)}, nil,
				map[string]any{"invitation": groupInvitationAudit(invitation), "reason": input.Reason},
				store.AuditCreate{GroupID: groupID})
		})
}

// ChangeGroupMembershipRole is owner-only; the Store enforces the last-owner invariant.
func (service *ManagementService) ChangeGroupMembershipRole(ctx context.Context, actor domain.AuthPrincipal,
	command Command, groupID domain.GroupID, userID domain.UserID,
	input GroupMembershipRoleChange) (domain.GroupMembership, bool, error) {
	actorID, err := groupActorUserID(actor, "groups:write")
	if err != nil {
		return domain.GroupMembership{}, false, err
	}
	scope := "/api/v1/groups/" + string(groupID) + "/memberships/" + string(userID) + "/role"
	return runCommand(ctx, service, actor, command, "POST", scope, input, 200,
		func(tx *store.PlatformTx) (domain.GroupMembership, error) {
			if _, err := requireGroupRoles(ctx, tx, groupID, actorID, domain.GroupRoleOwner); err != nil {
				return domain.GroupMembership{}, err
			}
			membership, err := tx.SetGroupMembershipRole(ctx, groupID, userID,
				input.ExpectedGeneration, input.Role)
			if err != nil {
				return domain.GroupMembership{}, err
			}
			return membership, auditMutationWithContext(ctx, tx, actor, command.RequestID, "group.membership.role.change",
				domain.ResourceRef{Kind: domain.ResourceKindGroupMembership, ID: membership.ID}, nil, membership,
				store.AuditCreate{GroupID: groupID, MembershipID: membership.ID,
					MembershipGeneration: membership.Generation})
		})
}

// RemoveGroupMembership implements owner/admin removal and member leave without role escalation.
func (service *ManagementService) RemoveGroupMembership(ctx context.Context, actor domain.AuthPrincipal,
	command Command, groupID domain.GroupID, userID domain.UserID,
	input GroupMembershipRemove) (domain.GroupMembership, bool, error) {
	actorID, err := groupActorUserID(actor, "groups:write")
	if err != nil {
		return domain.GroupMembership{}, false, err
	}
	scope := "/api/v1/groups/" + string(groupID) + "/memberships/" + string(userID)
	return runCommand(ctx, service, actor, command, "DELETE", scope, input, 200,
		func(tx *store.PlatformTx) (domain.GroupMembership, error) {
			actorMembership, err := tx.CurrentGroupMembership(ctx, groupID, actorID)
			if err != nil {
				return domain.GroupMembership{}, ErrForbidden
			}
			target, err := tx.CurrentGroupMembership(ctx, groupID, userID)
			if err != nil {
				return domain.GroupMembership{}, err
			}
			allowed := actorID == userID || actorMembership.Role == domain.GroupRoleOwner ||
				actorMembership.Role == domain.GroupRoleAdmin && target.Role == domain.GroupRoleMember
			if !allowed {
				return domain.GroupMembership{}, ErrForbidden
			}
			membership, err := tx.RemoveGroupMembership(ctx, groupID, userID,
				input.ExpectedGeneration, input.Reason)
			if err != nil {
				return domain.GroupMembership{}, err
			}
			return membership, auditMutationWithContext(ctx, tx, actor, command.RequestID, "group.membership.remove",
				domain.ResourceRef{Kind: domain.ResourceKindGroupMembership, ID: membership.ID}, target, membership,
				store.AuditCreate{GroupID: groupID, MembershipID: membership.ID,
					MembershipGeneration: membership.Generation})
		})
}

// RestoreGroupOwner is a narrow platform-administrator recovery action.
func (service *ManagementService) RestoreGroupOwner(ctx context.Context, actor domain.AuthPrincipal,
	command Command, groupID domain.GroupID, input GroupOwnerRestore) (GroupOwnerRestored, bool, error) {
	if err := requireManagement(actor, "groups:write", domain.RoleAdministrator); err != nil {
		return GroupOwnerRestored{}, false, err
	}
	return runCommand(ctx, service, actor, command, "POST", "/api/v1/groups/"+string(groupID)+"/owner-restore", input, 200,
		func(tx *store.PlatformTx) (GroupOwnerRestored, error) {
			before, err := tx.GetGroup(ctx, groupID)
			if err != nil {
				return GroupOwnerRestored{}, err
			}
			group, membership, err := tx.RestoreGroupOwner(ctx, groupID, input.UserID)
			if err != nil {
				return GroupOwnerRestored{}, err
			}
			result := GroupOwnerRestored{Group: group, Membership: membership}
			return result, auditMutationWithContext(ctx, tx, actor, command.RequestID, "group.owner.restore",
				domain.ResourceRef{Kind: domain.ResourceKindGroup, ID: string(groupID)}, before, result,
				store.AuditCreate{GroupID: groupID, MembershipID: membership.ID,
					MembershipGeneration: membership.Generation})
		})
}

// ChangeServerDelegation lets only the current Server Owner create or replace a grant.
func (service *ManagementService) ChangeServerDelegation(ctx context.Context, actor domain.AuthPrincipal,
	command Command, groupID domain.GroupID, serverID domain.ServerID,
	input ServerDelegationChange) (domain.ServerDelegation, bool, error) {
	userID, err := groupActorUserID(actor, "groups:write")
	if err != nil {
		return domain.ServerDelegation{}, false, err
	}
	if err := service.requireCurrentServerOwner(ctx, actor, serverID, userID); err != nil {
		return domain.ServerDelegation{}, false, err
	}
	scope := "/api/v1/groups/" + string(groupID) + "/servers/" + string(serverID) + "/delegations"
	return runCommand(ctx, service, actor, command, "PUT", scope, input, 200,
		func(tx *store.PlatformTx) (domain.ServerDelegation, error) {
			delegation, err := tx.SetServerDelegation(ctx, groupID, serverID, userID,
				input.MembershipID, input.Actions)
			if err != nil {
				return domain.ServerDelegation{}, err
			}
			return delegation, auditMutationWithContext(ctx, tx, actor, command.RequestID, "server.delegation.change",
				domain.ResourceRef{Kind: domain.ResourceKindServerDelegation, ID: delegation.ID}, nil, delegation,
				delegationAudit(userID, delegation))
		})
}

// RevokeServerDelegation lets only its current Server Owner close the exact generation.
func (service *ManagementService) RevokeServerDelegation(ctx context.Context, actor domain.AuthPrincipal,
	command Command, delegationID string, input ServerDelegationRevoke) (domain.ServerDelegation, bool, error) {
	userID, err := groupActorUserID(actor, "groups:write")
	if err != nil {
		return domain.ServerDelegation{}, false, err
	}
	delegation, err := service.store.CurrentServerDelegation(ctx, delegationID)
	if err != nil {
		return domain.ServerDelegation{}, false, err
	}
	if delegation.GrantorUserID != userID {
		return domain.ServerDelegation{}, false, ErrForbidden
	}
	if err := service.requireCurrentServerOwner(ctx, actor, delegation.ServerID, userID); err != nil {
		return domain.ServerDelegation{}, false, err
	}
	return runCommand(ctx, service, actor, command, "DELETE", "/api/v1/server-delegations/"+delegationID, input, 200,
		func(tx *store.PlatformTx) (domain.ServerDelegation, error) {
			delegation, err := tx.RevokeServerDelegation(ctx, delegationID, userID,
				input.ExpectedGeneration, input.Reason)
			if err != nil {
				return domain.ServerDelegation{}, err
			}
			return delegation, auditMutationWithContext(ctx, tx, actor, command.RequestID, "server.delegation.revoke",
				domain.ResourceRef{Kind: domain.ResourceKindServerDelegation, ID: delegation.ID}, nil, delegation,
				delegationAudit(userID, delegation))
		})
}

func (service *ManagementService) requireCurrentServerOwner(ctx context.Context, actor domain.AuthPrincipal,
	serverID domain.ServerID, userID domain.UserID) error {
	facts, err := service.store.ServerAccessFacts(ctx, serverID, service.now().UTC(), actor)
	if err != nil {
		return err
	}
	if facts.OwnerID != userID {
		return ErrForbidden
	}
	return nil
}

func groupActorUserID(actor domain.AuthPrincipal, scope string) (domain.UserID, error) {
	if actor.ID == "" || !actor.HasScope(scope) {
		return "", ErrForbidden
	}
	switch actor.Kind {
	case domain.PrincipalKindUser:
		return domain.UserID(actor.ID), nil
	case domain.PrincipalKindAPIToken:
		if actor.OwnerScopeID != "" {
			return actor.OwnerScopeID, nil
		}
	}
	return "", ErrForbidden
}

func groupInvitationAudit(invitation domain.GroupInvitation) map[string]any {
	return map[string]any{
		"id": invitation.ID, "group_id": invitation.GroupID, "state": invitation.State,
		"expires_at": invitation.ExpiresAt, "responded_at": invitation.RespondedAt,
	}
}

func delegationAudit(ownerID domain.UserID, delegation domain.ServerDelegation) store.AuditCreate {
	return store.AuditCreate{
		OwnerID: ownerID, GroupID: delegation.GroupID, ServerID: delegation.ServerID,
		MembershipID:         delegation.GranteeMembershipID,
		MembershipGeneration: delegation.MembershipGeneration,
		DelegationID:         delegation.ID, DelegationGeneration: delegation.Generation,
	}
}

func requireGroupRoles(ctx context.Context, tx *store.PlatformTx, groupID domain.GroupID,
	userID domain.UserID, roles ...domain.GroupRole) (domain.GroupMembership, error) {
	membership, err := tx.CurrentGroupMembership(ctx, groupID, userID)
	if err != nil || !slices.Contains(roles, membership.Role) {
		return domain.GroupMembership{}, ErrForbidden
	}
	return membership, nil
}
