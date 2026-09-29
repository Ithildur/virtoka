package groupinvitations

import (
	"net/http"

	"github.com/Ithildur/EiluneKit/http/routes"
	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/panel/httpboundary"
	"github.com/Ithildur/virtoka/internal/panel/httpresource"
	"github.com/Ithildur/virtoka/internal/panel/routing"
)

func listPendingGroupInvitationsRoute(r *routes.Blueprint, h *handler) {
	r.Get("", "", h.listPendingGroupInvitationsHandler,
		routing.JSON[httpboundary.Page[domain.GroupInvitation]](200),
		routing.Query("cursor", "limit"),
	)
}

func (server *handler) listPendingGroupInvitationsHandler(w http.ResponseWriter, request *http.Request) {
	after, limit, err := httpboundary.Pagination(request, 50, 200)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	invitations, err := server.management.ListPendingGroupInvitations(request.Context(), httpboundary.Principal(request), after, limit)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	httpboundary.WriteJSON(w, http.StatusOK, httpboundary.Page[domain.GroupInvitation]{Items: invitations,
		NextCursor: httpresource.NextInvitationCursor(invitations, limit)})
}
