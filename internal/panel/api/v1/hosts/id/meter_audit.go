package hostid

import (
	"net/http"

	"github.com/Ithildur/EiluneKit/http/routes"
	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/panel/control"
	"github.com/Ithildur/virtoka/internal/panel/httpboundary"
	"github.com/Ithildur/virtoka/internal/panel/routing"
)

type resolveMeterAuditView struct {
	Event  domain.MeterIntegrityEvent `json:"event"`
	Reused bool                       `json:"reused"`
}

func resolveMeterAuditRoute(r *routes.Blueprint, h *handler) {
	r.Post("/meter/integrity-events/{eventID}/resolve", "", h.resolveMeterAuditHandler,
		routing.Body[control.MeterAuditResolution](),
		routing.JSON[resolveMeterAuditView](200),
		routing.Idempotency(),
	)
}

func (server *handler) resolveMeterAuditHandler(w http.ResponseWriter, request *http.Request) {
	hostID, err := httpboundary.PositiveHostID(request.PathValue("hostID"))
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	var input control.MeterAuditResolution
	if err := httpboundary.DecodeJSON(request, &input); err != nil {
		server.WriteError(w, request, err)
		return
	}
	command, err := httpboundary.CommandFromRequest(request)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	event, reused, err := server.management.ResolveMeterAudit(request.Context(),
		httpboundary.Principal(request), command, hostID, request.PathValue("eventID"), input)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	httpboundary.WriteJSON(w, http.StatusOK, resolveMeterAuditView{Event: event, Reused: reused})
}
