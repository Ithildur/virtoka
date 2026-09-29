package serverid

import (
	"net/http"
	"slices"

	"github.com/Ithildur/EiluneKit/http/routes"
	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/panel/control"
	"github.com/Ithildur/virtoka/internal/panel/httpboundary"
	"github.com/Ithildur/virtoka/internal/panel/routing"
)

func listServerNetworkOptionsRoute(r *routes.Blueprint, h *handler) {
	r.Get("/network-options", "", h.listServerNetworkOptionsHandler,
		routing.JSON[httpboundary.Page[domain.ServerNetworkOption]](200),
		routing.Query("cursor", "limit"),
	)
}

func (server *handler) listServerNetworkOptionsHandler(w http.ResponseWriter, request *http.Request) {
	summary, actions, err := server.AuthorizeServerWithActions(request)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	canCreate := slices.Contains(actions, domain.ActionServerNICCreate)
	if !canCreate && !slices.Contains(actions, domain.ActionServerNICReaddress) {
		server.WriteError(w, request, control.ErrForbidden)
		return
	}
	after, limit, err := httpboundary.Pagination(request, 50, 200)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	items, err := server.Responder.Store.ListServerNetworkOptions(request.Context(), summary.Server.ID,
		!canCreate, domain.NetworkID(after), limit)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	next := ""
	if len(items) == limit {
		next = string(items[len(items)-1].ID)
	}
	if httpboundary.Principal(request).Role == domain.RoleUser {
		for index := range items {
			items[index].VLANID = nil
		}
	}
	httpboundary.WriteJSON(w, http.StatusOK, httpboundary.Page[domain.ServerNetworkOption]{Items: items, NextCursor: next})
}
