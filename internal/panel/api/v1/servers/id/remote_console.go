package serverid

import (
	"net/http"

	"github.com/Ithildur/EiluneKit/http/routes"
	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/panel/control"
	"github.com/Ithildur/virtoka/internal/panel/httpboundary"
	"github.com/Ithildur/virtoka/internal/panel/routing"
)

func getRemoteConsoleRoute(r *routes.Blueprint, h *handler) {
	r.Get("/remote-console", "", h.getRemoteConsoleHandler, routing.JSON[control.RemoteConsoleAccess](200))
}

func (h *handler) getRemoteConsoleHandler(w http.ResponseWriter, request *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	access, err := h.console.RemoteAccess(request.Context(), httpboundary.Principal(request),
		domain.ServerID(request.PathValue("serverID")), httpboundary.RequestID(request.Context()))
	if err != nil {
		h.WriteError(w, request, err)
		return
	}
	httpboundary.WriteJSON(w, http.StatusOK, access)
}
