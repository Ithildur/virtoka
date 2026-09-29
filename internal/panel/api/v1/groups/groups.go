package groups

import (
	"net/http"

	"github.com/Ithildur/EiluneKit/http/routes"
	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/panel/control"
	"github.com/Ithildur/virtoka/internal/panel/httpboundary"
	"github.com/Ithildur/virtoka/internal/panel/httpresource"
	"github.com/Ithildur/virtoka/internal/panel/routing"
)

func listGroupsRoute(r *routes.Blueprint, h *handler) {
	r.Get("", "", h.listGroupsHandler,
		routing.JSON[httpboundary.Page[domain.Group]](200),
		routing.Query("cursor", "limit", "q", "match"),
	)
}

func (server *handler) listGroupsHandler(w http.ResponseWriter, request *http.Request) {
	after, limit, err := httpboundary.Pagination(request, 50, 200)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	search, err := httpboundary.ListSearch(request)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	groups, err := server.management.ListGroups(request.Context(), httpboundary.Principal(request), search, domain.GroupID(after), limit)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	httpboundary.WriteJSON(w, http.StatusOK, httpboundary.Page[domain.Group]{Items: groups, NextCursor: nextGroupCursor(groups, limit)})
}

type createGroupView struct {
	Group      domain.Group           `json:"group"`
	Membership domain.GroupMembership `json:"membership"`
	Reused     bool                   `json:"reused"`
}

func createGroupRoute(r *routes.Blueprint, h *handler) {
	r.Post("", "", h.createGroupHandler,
		routing.Body[control.GroupCreate](),
		routing.JSON[createGroupView](200, 201),
		routing.Idempotency(),
	)
}

func (server *handler) createGroupHandler(w http.ResponseWriter, request *http.Request) {
	var input control.GroupCreate
	command, ok := server.DecodeGroupCommand(w, request, &input)
	if !ok {
		return
	}
	result, reused, err := server.management.CreateGroup(request.Context(), httpboundary.Principal(request), command, input)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	httpboundary.WriteJSON(w, httpresource.CreatedOrOK(reused), createGroupView{Group: result.Group, Membership: result.Membership, Reused: reused})
}

func nextGroupCursor(groups []domain.Group, limit int) string {
	if len(groups) == limit {
		return string(groups[len(groups)-1].ID)
	}
	return ""
}
