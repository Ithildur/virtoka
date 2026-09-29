package hostid

import (
	"github.com/Ithildur/EiluneKit/http/routes"
	httpresource "github.com/Ithildur/virtoka/internal/panel/httpresource"
	"net/http"

	"github.com/Ithildur/virtoka/internal/panel/control"
	"github.com/Ithildur/virtoka/internal/panel/httpboundary"
	"github.com/Ithildur/virtoka/internal/panel/routing"
)

type changeAvailabilityZoneView struct {
	Host   httpresource.HostSummary `json:"host"`
	Reused bool                     `json:"reused"`
}

func changeAvailabilityZoneRoute(r *routes.Blueprint, h *handler) {
	r.Patch("/availability-zone", "", h.changeAvailabilityZoneHandler,
		routing.Body[control.AvailabilityZoneChange](),
		routing.JSON[changeAvailabilityZoneView](200),
		routing.Idempotency(),
	)
}

func (server *handler) changeAvailabilityZoneHandler(w http.ResponseWriter, request *http.Request) {
	hostID, err := httpboundary.PositiveHostID(request.PathValue("hostID"))
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	var input control.AvailabilityZoneChange
	if err := httpboundary.DecodeJSON(request, &input); err != nil {
		server.WriteError(w, request, err)
		return
	}
	command, err := httpboundary.CommandFromRequest(request)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	host, reused, err := server.management.ChangeAvailabilityZone(request.Context(), httpboundary.Principal(request), command, hostID, input)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	httpboundary.WriteJSON(w, http.StatusOK, changeAvailabilityZoneView{Host: server.HostSummary(host), Reused: reused})
}
