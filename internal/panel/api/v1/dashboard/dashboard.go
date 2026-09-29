package dashboard

import (
	"github.com/Ithildur/EiluneKit/http/routes"
	store "github.com/Ithildur/virtoka/internal/panel/store"
	"net/http"

	"github.com/Ithildur/virtoka/internal/panel/httpboundary"
	"github.com/Ithildur/virtoka/internal/panel/routing"
)

func getDashboardRoute(r *routes.Blueprint, h *handler) {
	r.Get("", "", h.getDashboardHandler,
		routing.JSON[store.DashboardSummary](200),
	)
}

func (server *handler) getDashboardHandler(w http.ResponseWriter, request *http.Request) {
	if err := httpboundary.RequireScope(request, "servers:read"); err != nil {
		server.WriteError(w, request, err)
		return
	}
	if err := httpboundary.RequireScope(request, "operations:read"); err != nil {
		server.WriteError(w, request, err)
		return
	}
	summary, err := server.Responder.Store.GetDashboardSummary(request.Context(), httpboundary.OwnerBoundary(httpboundary.Principal(request)))
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	httpboundary.WriteJSON(w, http.StatusOK, summary)
}
