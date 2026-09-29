package servernotices

import (
	"net/http"

	"github.com/Ithildur/EiluneKit/http/routes"
	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/panel/control"
	"github.com/Ithildur/virtoka/internal/panel/httpboundary"
	"github.com/Ithildur/virtoka/internal/panel/routing"
)

type serverNoticesView struct {
	Servers map[domain.ServerID][]domain.Maintenance `json:"servers"`
}

func serverNoticesRoute(r *routes.Blueprint, h *handler) {
	r.Get("", "", h.serverNoticesHandler,
		routing.JSON[serverNoticesView](200),
		routes.Parameters(routes.Parameter{Name: "server_id", In: routes.ParameterQuery, Required: true, Schema: routes.SchemaOf[[]string]("")}),
	)
}

func (server *handler) serverNoticesHandler(w http.ResponseWriter, r *http.Request) {
	if err := httpboundary.RequireScope(r, "servers:read"); err != nil {
		server.WriteError(w, r, err)
		return
	}
	ids := r.URL.Query()["server_id"]
	if len(ids) == 0 || len(ids) > 200 {
		server.WriteError(w, r, control.ErrValidation)
		return
	}
	serverIDs := make([]domain.ServerID, len(ids))
	for i, id := range ids {
		serverIDs[i] = domain.ServerID(id)
	}
	database := server.Responder.Store
	if err := control.AuthorizeServerReads(r.Context(), database, httpboundary.Principal(r), serverIDs, httpboundary.RequestTime()); err != nil {
		server.WriteError(w, r, err)
		return
	}
	notices, err := database.ListServerMaintenances(r.Context(), serverIDs)
	if err != nil {
		server.WriteError(w, r, err)
		return
	}
	httpboundary.WriteJSON(w, http.StatusOK, serverNoticesView{Servers: notices})
}
