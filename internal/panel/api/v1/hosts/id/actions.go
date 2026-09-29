package hostid

import (
	"github.com/Ithildur/EiluneKit/http/routes"
	httpresource "github.com/Ithildur/virtoka/internal/panel/httpresource"
	"net/http"

	"github.com/Ithildur/virtoka/internal/panel/control"
	"github.com/Ithildur/virtoka/internal/panel/httpboundary"
	"github.com/Ithildur/virtoka/internal/panel/routing"
)

type renameHostView struct {
	Host   httpresource.HostSummary `json:"host"`
	Reused bool                     `json:"reused"`
}

func renameHostRoute(r *routes.Blueprint, h *handler) {
	r.Patch("", "", h.renameHostHandler,
		routing.Body[control.HostRename](),
		routing.JSON[renameHostView](200),
		routing.Idempotency(),
	)
}

func (server *handler) renameHostHandler(w http.ResponseWriter, request *http.Request) {
	hostID, err := httpboundary.PositiveHostID(request.PathValue("hostID"))
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	var input control.HostRename
	if err := httpboundary.DecodeJSON(request, &input); err != nil {
		server.WriteError(w, request, err)
		return
	}
	command, err := httpboundary.CommandFromRequest(request)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	host, reused, err := server.management.RenameHost(request.Context(), httpboundary.Principal(request), command, hostID, input)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	httpboundary.WriteJSON(w, http.StatusOK, renameHostView{Host: server.HostSummary(host), Reused: reused})
}

type changeHostEnabledView struct {
	Host   httpresource.HostSummary `json:"host"`
	Reused bool                     `json:"reused"`
}

type changeHostEnabledInput struct {
	Enabled *bool `json:"enabled"`
}

func changeHostEnabledRoute(r *routes.Blueprint, h *handler) {
	r.Patch("/enabled", "", h.changeHostEnabledHandler,
		routing.Body[changeHostEnabledInput](),
		routing.JSON[changeHostEnabledView](200),
		routing.Idempotency(),
	)
}

func (server *handler) changeHostEnabledHandler(w http.ResponseWriter, request *http.Request) {
	hostID, err := httpboundary.PositiveHostID(request.PathValue("hostID"))
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	var input changeHostEnabledInput
	if err := httpboundary.DecodeJSON(request, &input); err != nil {
		server.WriteError(w, request, err)
		return
	}
	if input.Enabled == nil {
		server.WriteError(w, request, httpboundary.Error{Code: httpboundary.HTTPErrorValidationFailed, Message: "enabled is required", Status: http.StatusBadRequest})
		return
	}
	command, err := httpboundary.CommandFromRequest(request)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	host, reused, err := server.management.ChangeHostEnabled(request.Context(), httpboundary.Principal(request), command,
		hostID, control.HostEnabledChange{Enabled: *input.Enabled})
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	httpboundary.WriteJSON(w, http.StatusOK, changeHostEnabledView{Host: server.HostSummary(host), Reused: reused})
}
