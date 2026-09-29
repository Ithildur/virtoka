package hostid

import (
	"fmt"
	"net/http"
	"strconv"

	"github.com/Ithildur/EiluneKit/http/routes"
	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/panel/control"
	"github.com/Ithildur/virtoka/internal/panel/httpboundary"
	"github.com/Ithildur/virtoka/internal/panel/httpresource"
	"github.com/Ithildur/virtoka/internal/panel/routing"
)

func getHostMetricsRoute(r *routes.Blueprint, h *handler) {
	r.Get("/metrics", "", h.getHostMetricsHandler,
		routing.JSON[domain.MetricSeries](200),
		httpresource.MetricParameters(),
	)
}

func (server *handler) getHostMetricsHandler(w http.ResponseWriter, request *http.Request) {
	if err := httpboundary.RequireScope(request, "metrics:read"); err != nil {
		server.WriteError(w, request, err)
		return
	}
	if err := httpboundary.RequireRole(request, "administrator", "operator", "support", "viewer"); err != nil {
		server.WriteError(w, request, err)
		return
	}
	hostID, err := strconv.ParseInt(request.PathValue("hostID"), 10, 64)
	if err != nil || hostID <= 0 {
		server.WriteError(w, request, fmt.Errorf("%w: Host ID is invalid", control.ErrValidation))
		return
	}
	if _, err := server.Responder.Store.GetHost(request.Context(), domain.HostID(hostID)); err != nil {
		server.WriteError(w, request, err)
		return
	}
	from, to, resolution, maximum, err := httpresource.MetricQuery(request)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	series, err := server.Responder.Store.QueryMetricSeries(request.Context(), domain.MetricScopeHost,
		strconv.FormatInt(hostID, 10), resolution, from, to, maximum)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	httpboundary.WriteJSON(w, http.StatusOK, series)
}
