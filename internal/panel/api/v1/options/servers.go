package options

import (
	"github.com/Ithildur/EiluneKit/http/routes"
	store "github.com/Ithildur/virtoka/internal/panel/store"
	"net/http"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/panel/httpboundary"
	"github.com/Ithildur/virtoka/internal/panel/routing"
)

type listServerOptionsView struct {
	Items []store.ServerOption `json:"items"`
}

func listServerOptionsRoute(r *routes.Blueprint, h *handler) {
	r.Get("/servers", "", h.listServerOptionsHandler,
		routing.JSON[listServerOptionsView](200),
		routing.Query("exclude_owner_id", "q"),
	)
}

func (server *handler) listServerOptionsHandler(w http.ResponseWriter, request *http.Request) {
	if err := httpboundary.RequireScope(request, "servers:write"); err != nil {
		server.WriteError(w, request, err)
		return
	}
	if err := httpboundary.RequireRole(request, "administrator", "operator"); err != nil {
		server.WriteError(w, request, err)
		return
	}
	items, err := server.Responder.Store.SearchAssignableServers(request.Context(), request.URL.Query().Get("q"),
		domain.UserID(request.URL.Query().Get("exclude_owner_id")), 50)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	httpboundary.WriteJSON(w, http.StatusOK, listServerOptionsView{Items: items})
}
