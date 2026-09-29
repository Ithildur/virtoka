package ipgroupid

import (
	"net/http"

	"github.com/Ithildur/EiluneKit/http/routes"
	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/panel/control"
	"github.com/Ithildur/virtoka/internal/panel/httpboundary"
	"github.com/Ithildur/virtoka/internal/panel/routing"
)

type changeIPGroupAvailabilityZoneView struct {
	IPGroup domain.NetworkPrefix `json:"ip_group"`
	Reused  bool                 `json:"reused"`
}

func changeIPGroupAvailabilityZoneRoute(r *routes.Blueprint, h *handler) {
	r.Patch("/availability-zone", "", h.changeIPGroupAvailabilityZoneHandler,
		routing.Body[control.IPGroupAvailabilityZoneChange](),
		routing.JSON[changeIPGroupAvailabilityZoneView](200),
		routing.Idempotency(),
	)
}

func (server *handler) changeIPGroupAvailabilityZoneHandler(w http.ResponseWriter, request *http.Request) {
	var input control.IPGroupAvailabilityZoneChange
	if err := httpboundary.DecodeJSON(request, &input); err != nil {
		server.WriteError(w, request, err)
		return
	}
	command, err := httpboundary.CommandFromRequest(request)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	ipGroup, reused, err := server.management.ChangeIPGroupAvailabilityZone(request.Context(),
		httpboundary.Principal(request), command, request.PathValue("ipGroupID"), input)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	httpboundary.WriteJSON(w, http.StatusOK, changeIPGroupAvailabilityZoneView{IPGroup: ipGroup, Reused: reused})
}

type changeIPGroupAddressAssignmentModeView struct {
	IPGroup domain.NetworkPrefix `json:"ip_group"`
	Reused  bool                 `json:"reused"`
}

func changeIPGroupAddressAssignmentModeRoute(r *routes.Blueprint, h *handler) {
	r.Patch("/assignment-mode", "", h.changeIPGroupAddressAssignmentModeHandler,
		routing.Body[control.IPGroupAddressAssignmentModeChange](),
		routing.JSON[changeIPGroupAddressAssignmentModeView](200),
		routing.Idempotency(),
	)
}

func (server *handler) changeIPGroupAddressAssignmentModeHandler(w http.ResponseWriter, request *http.Request) {
	var input control.IPGroupAddressAssignmentModeChange
	if err := httpboundary.DecodeJSON(request, &input); err != nil {
		server.WriteError(w, request, err)
		return
	}
	command, err := httpboundary.CommandFromRequest(request)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	ipGroup, reused, err := server.management.ChangeIPGroupAddressAssignmentMode(request.Context(),
		httpboundary.Principal(request), command, request.PathValue("ipGroupID"), input)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	httpboundary.WriteJSON(w, http.StatusOK, changeIPGroupAddressAssignmentModeView{IPGroup: ipGroup, Reused: reused})
}
