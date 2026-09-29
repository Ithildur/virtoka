package availabilityzoneid

import (
	"net/http"

	"github.com/Ithildur/EiluneKit/http/routes"
	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/panel/control"
	"github.com/Ithildur/virtoka/internal/panel/httpboundary"
	"github.com/Ithildur/virtoka/internal/panel/routing"
)

type renameAvailabilityZoneView struct {
	AvailabilityZone domain.AvailabilityZone `json:"availability_zone"`
	Reused           bool                    `json:"reused"`
}

func renameAvailabilityZoneRoute(r *routes.Blueprint, h *handler) {
	r.Patch("", "", h.renameAvailabilityZoneHandler,
		routing.Body[control.AvailabilityZoneRename](),
		routing.JSON[renameAvailabilityZoneView](200),
		routing.Idempotency(),
	)
}

func (server *handler) renameAvailabilityZoneHandler(w http.ResponseWriter, request *http.Request) {
	zoneID := domain.AvailabilityZoneID(request.PathValue("zoneID"))
	if zoneID == "" {
		server.WriteError(w, request, httpboundary.Error{Code: httpboundary.HTTPErrorValidationFailed, Message: "availability zone ID is required", Status: http.StatusBadRequest})
		return
	}
	var input control.AvailabilityZoneRename
	if err := httpboundary.DecodeJSON(request, &input); err != nil {
		server.WriteError(w, request, err)
		return
	}
	command, err := httpboundary.CommandFromRequest(request)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	zone, reused, err := server.management.RenameAvailabilityZone(request.Context(), httpboundary.Principal(request), command, zoneID, input)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	httpboundary.WriteJSON(w, http.StatusOK, renameAvailabilityZoneView{AvailabilityZone: zone, Reused: reused})
}
