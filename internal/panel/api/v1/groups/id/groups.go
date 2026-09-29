package groupid

import (
	"errors"
	"net/http"
	"time"

	"github.com/Ithildur/EiluneKit/http/routes"
	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/panel/control"
	"github.com/Ithildur/virtoka/internal/panel/httpboundary"
	"github.com/Ithildur/virtoka/internal/panel/httpresource"
	"github.com/Ithildur/virtoka/internal/panel/routing"
	"github.com/Ithildur/virtoka/internal/panel/store"
)

type groupDetail struct {
	Group      domain.Group            `json:"group"`
	Membership *domain.GroupMembership `json:"membership,omitzero"`
}

func getGroupRoute(r *routes.Blueprint, h *handler) {
	r.Get("", "", h.getGroupHandler,
		routing.JSON[groupDetail](200),
	)
}

func (server *handler) getGroupHandler(w http.ResponseWriter, request *http.Request) {
	actor := httpboundary.Principal(request)
	group, err := server.management.GetGroup(request.Context(), actor,
		domain.GroupID(request.PathValue("groupID")))
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	detail := groupDetail{Group: group}
	if userID := groupPrincipalUserID(actor); userID != "" {
		membership, err := server.Responder.Store.CurrentGroupMembership(request.Context(), group.ID, userID)
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			server.WriteError(w, request, err)
			return
		}
		if err == nil {
			detail.Membership = &membership
		}
	}
	httpboundary.WriteJSON(w, http.StatusOK, detail)
}

func groupPrincipalUserID(actor domain.AuthPrincipal) domain.UserID {
	switch actor.Kind {
	case domain.PrincipalKindUser:
		return domain.UserID(actor.ID)
	case domain.PrincipalKindAPIToken:
		return actor.OwnerScopeID
	default:
		return ""
	}
}

type renameGroupView struct {
	Group  domain.Group `json:"group"`
	Reused bool         `json:"reused"`
}

func renameGroupRoute(r *routes.Blueprint, h *handler) {
	r.Patch("", "", h.renameGroupHandler,
		routing.Body[control.GroupRename](),
		routing.JSON[renameGroupView](200),
		routing.Idempotency(),
	)
}

func (server *handler) renameGroupHandler(w http.ResponseWriter, request *http.Request) {
	var input control.GroupRename
	command, ok := server.DecodeGroupCommand(w, request, &input)
	if !ok {
		return
	}
	group, reused, err := server.management.RenameGroup(request.Context(), httpboundary.Principal(request), command,
		domain.GroupID(request.PathValue("groupID")), input)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	httpboundary.WriteJSON(w, http.StatusOK, renameGroupView{Group: group, Reused: reused})
}

type closeGroupView struct {
	Group  domain.Group `json:"group"`
	Reused bool         `json:"reused"`
}

func closeGroupRoute(r *routes.Blueprint, h *handler) {
	r.Post("/close", "", h.closeGroupHandler,
		routing.Body[control.GroupClose](),
		routing.JSON[closeGroupView](200),
		routing.Idempotency(),
	)
}

func (server *handler) closeGroupHandler(w http.ResponseWriter, request *http.Request) {
	var input control.GroupClose
	command, ok := server.DecodeGroupCommand(w, request, &input)
	if !ok {
		return
	}
	group, reused, err := server.management.CloseGroup(request.Context(), httpboundary.Principal(request), command,
		domain.GroupID(request.PathValue("groupID")), input)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	httpboundary.WriteJSON(w, http.StatusOK, closeGroupView{Group: group, Reused: reused})
}

func listGroupMembershipsRoute(r *routes.Blueprint, h *handler) {
	r.Get("/memberships", "", h.listGroupMembershipsHandler,
		routing.JSON[httpboundary.Page[domain.GroupMember]](200),
		routing.Query("cursor", "limit"),
	)
}

func (server *handler) listGroupMembershipsHandler(w http.ResponseWriter, request *http.Request) {
	after, limit, err := httpboundary.Pagination(request, 50, 200)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	memberships, err := server.management.ListGroupMemberships(request.Context(), httpboundary.Principal(request),
		domain.GroupID(request.PathValue("groupID")), after, limit)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	httpboundary.WriteJSON(w, http.StatusOK, httpboundary.Page[domain.GroupMember]{Items: memberships,
		NextCursor: nextMembershipCursor(memberships, limit)})
}

type changeGroupMembershipRoleView struct {
	Membership domain.GroupMembership `json:"membership"`
	Reused     bool                   `json:"reused"`
}

func changeGroupMembershipRoleRoute(r *routes.Blueprint, h *handler) {
	r.Post("/memberships/{userID}/role", "", h.changeGroupMembershipRoleHandler,
		routing.Body[control.GroupMembershipRoleChange](),
		routing.JSON[changeGroupMembershipRoleView](200),
		routing.Idempotency(),
	)
}

func (server *handler) changeGroupMembershipRoleHandler(w http.ResponseWriter, request *http.Request) {
	var input control.GroupMembershipRoleChange
	command, ok := server.DecodeGroupCommand(w, request, &input)
	if !ok {
		return
	}
	membership, reused, err := server.management.ChangeGroupMembershipRole(request.Context(), httpboundary.Principal(request), command,
		domain.GroupID(request.PathValue("groupID")), domain.UserID(request.PathValue("userID")), input)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	httpboundary.WriteJSON(w, http.StatusOK, changeGroupMembershipRoleView{Membership: membership, Reused: reused})
}

type removeGroupMembershipView struct {
	Membership domain.GroupMembership `json:"membership"`
	Reused     bool                   `json:"reused"`
}

func removeGroupMembershipRoute(r *routes.Blueprint, h *handler) {
	r.Delete("/memberships/{userID}", "", h.removeGroupMembershipHandler,
		routing.Body[control.GroupMembershipRemove](),
		routing.JSON[removeGroupMembershipView](200),
		routing.Idempotency(),
	)
}

func (server *handler) removeGroupMembershipHandler(w http.ResponseWriter, request *http.Request) {
	var input control.GroupMembershipRemove
	command, ok := server.DecodeGroupCommand(w, request, &input)
	if !ok {
		return
	}
	membership, reused, err := server.management.RemoveGroupMembership(request.Context(), httpboundary.Principal(request), command,
		domain.GroupID(request.PathValue("groupID")), domain.UserID(request.PathValue("userID")), input)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	httpboundary.WriteJSON(w, http.StatusOK, removeGroupMembershipView{Membership: membership, Reused: reused})
}

func listGroupInvitationsRoute(r *routes.Blueprint, h *handler) {
	r.Get("/invitations", "", h.listGroupInvitationsHandler,
		routing.JSON[httpboundary.Page[domain.GroupInvitation]](200),
		routing.Query("cursor", "limit"),
	)
}

func (server *handler) listGroupInvitationsHandler(w http.ResponseWriter, request *http.Request) {
	after, limit, err := httpboundary.Pagination(request, 50, 200)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	invitations, err := server.management.ListGroupInvitations(request.Context(), httpboundary.Principal(request),
		domain.GroupID(request.PathValue("groupID")), after, limit)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	httpboundary.WriteJSON(w, http.StatusOK, httpboundary.Page[domain.GroupInvitation]{Items: invitations,
		NextCursor: httpresource.NextInvitationCursor(invitations, limit)})
}

type createGroupInvitationView struct {
	Invitation domain.GroupInvitation `json:"invitation"`
	Reused     bool                   `json:"reused"`
}

func createGroupInvitationRoute(r *routes.Blueprint, h *handler) {
	r.Post("/invitations", "", h.createGroupInvitationHandler,
		routing.Body[control.GroupInvitationCreate](),
		routing.JSON[createGroupInvitationView](200, 201),
		routing.Idempotency(),
	)
}

func (server *handler) createGroupInvitationHandler(w http.ResponseWriter, request *http.Request) {
	var input control.GroupInvitationCreate
	command, ok := server.DecodeGroupCommand(w, request, &input)
	if !ok {
		return
	}
	invitation, reused, err := server.management.CreateGroupInvitation(request.Context(), httpboundary.Principal(request), command,
		domain.GroupID(request.PathValue("groupID")), input)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	httpboundary.WriteJSON(w, httpresource.CreatedOrOK(reused), createGroupInvitationView{Invitation: invitation, Reused: reused})
}

type revokeGroupInvitationView struct {
	Invitation domain.GroupInvitation `json:"invitation"`
	Reused     bool                   `json:"reused"`
}

func revokeGroupInvitationRoute(r *routes.Blueprint, h *handler) {
	r.Delete("/invitations/{invitationID}", "", h.revokeGroupInvitationHandler,
		routing.Body[control.GroupInvitationRevoke](),
		routing.JSON[revokeGroupInvitationView](200),
		routing.Idempotency(),
	)
}

func (server *handler) revokeGroupInvitationHandler(w http.ResponseWriter, request *http.Request) {
	var input control.GroupInvitationRevoke
	command, ok := server.DecodeGroupCommand(w, request, &input)
	if !ok {
		return
	}
	invitation, reused, err := server.management.RevokeGroupInvitation(request.Context(), httpboundary.Principal(request), command,
		domain.GroupID(request.PathValue("groupID")), request.PathValue("invitationID"), input)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	httpboundary.WriteJSON(w, http.StatusOK, revokeGroupInvitationView{Invitation: invitation, Reused: reused})
}

func listGroupDelegationsRoute(r *routes.Blueprint, h *handler) {
	r.Get("/delegations", "", h.listGroupDelegationsHandler,
		routing.JSON[httpboundary.Page[domain.GroupDelegation]](200),
		routing.Query("cursor", "limit", "server_id"),
	)
}

func (server *handler) listGroupDelegationsHandler(w http.ResponseWriter, request *http.Request) {
	after, limit, err := httpboundary.Pagination(request, 50, 200)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	delegations, err := server.management.ListGroupDelegations(request.Context(), httpboundary.Principal(request),
		domain.GroupID(request.PathValue("groupID")), domain.ServerID(request.URL.Query().Get("server_id")), after, limit)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	httpboundary.WriteJSON(w, http.StatusOK, httpboundary.Page[domain.GroupDelegation]{Items: delegations,
		NextCursor: nextDelegationCursor(delegations, limit)})
}

type changeServerDelegationView struct {
	Delegation domain.ServerDelegation `json:"delegation"`
	Reused     bool                    `json:"reused"`
}

func changeServerDelegationRoute(r *routes.Blueprint, h *handler) {
	r.Put("/servers/{serverID}/delegations", "", h.changeServerDelegationHandler,
		routing.Body[control.ServerDelegationChange](),
		routing.JSON[changeServerDelegationView](200),
		routing.Idempotency(),
	)
}

func (server *handler) changeServerDelegationHandler(w http.ResponseWriter, request *http.Request) {
	var input control.ServerDelegationChange
	command, ok := server.DecodeGroupCommand(w, request, &input)
	if !ok {
		return
	}
	delegation, reused, err := server.management.ChangeServerDelegation(request.Context(), httpboundary.Principal(request), command,
		domain.GroupID(request.PathValue("groupID")), domain.ServerID(request.PathValue("serverID")), input)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	httpboundary.WriteJSON(w, http.StatusOK, changeServerDelegationView{Delegation: delegation, Reused: reused})
}

type restoreGroupOwnerView struct {
	Group      domain.Group           `json:"group"`
	Membership domain.GroupMembership `json:"membership"`
	Reused     bool                   `json:"reused"`
}

func restoreGroupOwnerRoute(r *routes.Blueprint, h *handler) {
	r.Post("/owner-restore", "", h.restoreGroupOwnerHandler,
		routing.Body[control.GroupOwnerRestore](),
		routing.JSON[restoreGroupOwnerView](200),
		routing.Idempotency(),
	)
}

func (server *handler) restoreGroupOwnerHandler(w http.ResponseWriter, request *http.Request) {
	if err := httpboundary.RequireScope(request, "groups:write"); err != nil {
		server.WriteError(w, request, err)
		return
	}
	if err := httpboundary.RequireRole(request, "administrator"); err != nil {
		server.WriteError(w, request, err)
		return
	}
	actor := httpboundary.Principal(request)
	var input control.GroupOwnerRestore
	command, ok := server.DecodeGroupCommand(w, request, &input)
	if !ok {
		return
	}
	if !actor.HasActionAuthentication(time.Now().UTC(), 10*time.Minute) {
		server.WriteError(w, request, httpboundary.Error{Code: httpboundary.HTTPErrorRecentAuthenticationRequired, Message: "recent browser authentication is required", Status: http.StatusForbidden})
		return
	}
	result, reused, err := server.management.RestoreGroupOwner(request.Context(), actor, command,
		domain.GroupID(request.PathValue("groupID")), input)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	httpboundary.WriteJSON(w, http.StatusOK, restoreGroupOwnerView{Group: result.Group, Membership: result.Membership, Reused: reused})
}

func nextMembershipCursor(memberships []domain.GroupMember, limit int) string {
	if len(memberships) == limit {
		return memberships[len(memberships)-1].Membership.ID
	}
	return ""
}

func nextDelegationCursor(delegations []domain.GroupDelegation, limit int) string {
	if len(delegations) == limit {
		return delegations[len(delegations)-1].ID
	}
	return ""
}
