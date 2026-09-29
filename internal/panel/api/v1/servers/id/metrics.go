package serverid

import (
	"net/http"
	"time"

	"github.com/Ithildur/EiluneKit/http/routes"
	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/panel/control"
	"github.com/Ithildur/virtoka/internal/panel/httpboundary"
	"github.com/Ithildur/virtoka/internal/panel/httpresource"
	"github.com/Ithildur/virtoka/internal/panel/routing"
)

func getServerMetricsRoute(r *routes.Blueprint, h *handler) {
	r.Get("/metrics", "", h.getServerMetricsHandler,
		routing.JSON[domain.MetricSeries](200),
		httpresource.MetricParameters(),
	)
}

func (server *handler) getServerMetricsHandler(w http.ResponseWriter, request *http.Request) {
	if err := httpboundary.RequireScope(request, "metrics:read"); err != nil {
		server.WriteError(w, request, err)
		return
	}
	serverID := domain.ServerID(request.PathValue("serverID"))
	facts, err := server.Responder.Store.ServerAccessFacts(request.Context(), serverID, time.Now().UTC(), httpboundary.Principal(request))
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	if err := control.AuthorizeServer(httpboundary.Principal(request), facts, domain.ActionServerMetricsRead); err != nil {
		server.WriteError(w, request, err)
		return
	}
	from, to, resolution, maximum, err := httpresource.MetricQuery(request)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	series, err := server.Responder.Store.QueryMetricSeries(request.Context(), domain.MetricScopeServer,
		string(serverID), resolution, from, to, maximum)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	httpboundary.WriteJSON(w, http.StatusOK, series)
}
