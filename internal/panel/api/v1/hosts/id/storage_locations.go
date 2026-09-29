package hostid

import (
	"net/http"

	"github.com/Ithildur/EiluneKit/http/routes"
	"github.com/Ithildur/virtoka/internal/nodeproto"
	"github.com/Ithildur/virtoka/internal/panel/httpboundary"
	"github.com/Ithildur/virtoka/internal/panel/routing"
)

func probeStorageLocationRoute(r *routes.Blueprint, h *handler) {
	r.Post("/storage-location-probes", "", h.probeStorageLocationHandler,
		routing.Body[nodeproto.NativeStorageProbeRequest](),
		routing.JSON[nodeproto.NativeStorageProbeResponse](200),
	)
}

func (server *handler) probeStorageLocationHandler(w http.ResponseWriter, request *http.Request) {
	if err := httpboundary.RequireScope(request, "providers:write"); err != nil {
		server.WriteError(w, request, err)
		return
	}
	if err := httpboundary.RequireRole(request, "administrator"); err != nil {
		server.WriteError(w, request, err)
		return
	}
	hostID, err := httpboundary.PositiveHostID(request.PathValue("hostID"))
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	var input nodeproto.NativeStorageProbeRequest
	if err := httpboundary.DecodeJSON(request, &input); err != nil {
		server.WriteError(w, request, err)
		return
	}
	result, err := server.hosts.ProbeStorageLocation(request.Context(), hostID, input)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	httpboundary.WriteJSON(w, http.StatusOK, result)
}
