package hostid

import (
	"net/http"

	"github.com/Ithildur/EiluneKit/http/routes"
	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/panel/control"
	"github.com/Ithildur/virtoka/internal/panel/httpboundary"
	"github.com/Ithildur/virtoka/internal/panel/routing"
	"github.com/Ithildur/virtoka/internal/panel/store"
)

func networkConfigurationRoutes(r *routes.Blueprint, h *handler) {
	r.Get("/network-configuration", "", h.getNetworkConfigurationHandler, routing.JSON[store.HostNetworkConfiguration](200))
	r.Put("/network-configuration", "", h.saveNetworkConfigurationHandler, routing.Body[store.NetworkConfigurationEdit](), routing.JSON[store.HostNetworkConfiguration](200), routing.Idempotency())
	r.Delete("/network-configuration", "", h.discardNetworkConfigurationHandler, routing.Body[control.NetworkConfigurationRevision](), routing.JSON[store.HostNetworkConfiguration](200), routing.Idempotency())
	r.Post("/network-configuration/apply", "", h.applyNetworkConfigurationHandler, routing.Body[control.NetworkConfigurationRevision](), routing.JSON[domain.Operation](202), routing.Idempotency())
}

func (h *handler) getNetworkConfigurationHandler(w http.ResponseWriter, request *http.Request) {
	if err := h.RequireHostRead(request); err != nil {
		h.WriteError(w, request, err)
		return
	}
	hostID, err := httpboundary.PositiveHostID(request.PathValue("hostID"))
	if err != nil {
		h.WriteError(w, request, err)
		return
	}
	result, err := h.Responder.Store.GetHostNetworkConfiguration(request.Context(), hostID)
	if err != nil {
		h.WriteError(w, request, err)
		return
	}
	httpboundary.WriteJSON(w, http.StatusOK, result)
}

func (h *handler) saveNetworkConfigurationHandler(w http.ResponseWriter, request *http.Request) {
	hostID, err := httpboundary.PositiveHostID(request.PathValue("hostID"))
	if err != nil {
		h.WriteError(w, request, err)
		return
	}
	var input store.NetworkConfigurationEdit
	if err := httpboundary.DecodeJSON(request, &input); err != nil {
		h.WriteError(w, request, err)
		return
	}
	command, err := httpboundary.CommandFromRequest(request)
	if err != nil {
		h.WriteError(w, request, err)
		return
	}
	result, _, err := h.management.SaveNetworkConfiguration(request.Context(), httpboundary.Principal(request), command, hostID, input)
	if err != nil {
		h.WriteError(w, request, err)
		return
	}
	httpboundary.WriteJSON(w, http.StatusOK, result)
}

func (h *handler) discardNetworkConfigurationHandler(w http.ResponseWriter, request *http.Request) {
	hostID, err := httpboundary.PositiveHostID(request.PathValue("hostID"))
	if err != nil {
		h.WriteError(w, request, err)
		return
	}
	var input control.NetworkConfigurationRevision
	if err := httpboundary.DecodeJSON(request, &input); err != nil {
		h.WriteError(w, request, err)
		return
	}
	command, err := httpboundary.CommandFromRequest(request)
	if err != nil {
		h.WriteError(w, request, err)
		return
	}
	result, _, err := h.management.DiscardNetworkConfiguration(request.Context(), httpboundary.Principal(request), command, hostID, input)
	if err != nil {
		h.WriteError(w, request, err)
		return
	}
	httpboundary.WriteJSON(w, http.StatusOK, result)
}

func (h *handler) applyNetworkConfigurationHandler(w http.ResponseWriter, request *http.Request) {
	hostID, err := httpboundary.PositiveHostID(request.PathValue("hostID"))
	if err != nil {
		h.WriteError(w, request, err)
		return
	}
	var input control.NetworkConfigurationRevision
	if err := httpboundary.DecodeJSON(request, &input); err != nil {
		h.WriteError(w, request, err)
		return
	}
	command, err := httpboundary.CommandFromRequest(request)
	if err != nil {
		h.WriteError(w, request, err)
		return
	}
	result, _, err := h.management.ApplyNetworkConfiguration(request.Context(), httpboundary.Principal(request), command, hostID, input)
	if err != nil {
		h.WriteError(w, request, err)
		return
	}
	httpboundary.WriteJSON(w, http.StatusAccepted, result)
}
