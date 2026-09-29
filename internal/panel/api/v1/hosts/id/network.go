package hostid

import (
	"net/http"

	"github.com/Ithildur/EiluneKit/http/routes"
	"github.com/Ithildur/virtoka/internal/panel/httpboundary"
	"github.com/Ithildur/virtoka/internal/panel/routing"
	"github.com/Ithildur/virtoka/internal/panel/store"
)

type hostNetworkInterfacesView struct {
	Items []store.HostNetworkInterface `json:"items"`
}

func listHostNetworkInterfacesRoute(r *routes.Blueprint, h *handler) {
	r.Get("/network-interfaces", "", h.listHostNetworkInterfacesHandler,
		routing.JSON[hostNetworkInterfacesView](200))
}

func (h *handler) listHostNetworkInterfacesHandler(w http.ResponseWriter, request *http.Request) {
	if err := h.RequireHostRead(request); err != nil {
		h.WriteError(w, request, err)
		return
	}
	hostID, err := httpboundary.PositiveHostID(request.PathValue("hostID"))
	if err != nil {
		h.WriteError(w, request, err)
		return
	}
	items, err := h.Responder.Store.ListHostNetworkInterfaces(request.Context(), hostID)
	if err != nil {
		h.WriteError(w, request, err)
		return
	}
	httpboundary.WriteJSON(w, http.StatusOK, hostNetworkInterfacesView{Items: items})
}

type hostNetworkMappingsView struct {
	Items []store.HostNetworkMapping `json:"items"`
}

func listHostNetworkMappingsRoute(r *routes.Blueprint, h *handler) {
	r.Get("/network-mappings", "", h.listHostNetworkMappingsHandler,
		routing.JSON[hostNetworkMappingsView](200))
}

func (h *handler) listHostNetworkMappingsHandler(w http.ResponseWriter, request *http.Request) {
	if err := h.RequireHostRead(request); err != nil {
		h.WriteError(w, request, err)
		return
	}
	hostID, err := httpboundary.PositiveHostID(request.PathValue("hostID"))
	if err != nil {
		h.WriteError(w, request, err)
		return
	}
	items, err := h.Responder.Store.ListHostNetworkMappings(request.Context(), hostID)
	if err != nil {
		h.WriteError(w, request, err)
		return
	}
	httpboundary.WriteJSON(w, http.StatusOK, hostNetworkMappingsView{Items: items})
}
