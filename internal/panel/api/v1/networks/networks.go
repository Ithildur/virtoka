package networks

import (
	"net/http"

	"github.com/Ithildur/EiluneKit/http/routes"
	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/panel/control"
	"github.com/Ithildur/virtoka/internal/panel/httpboundary"
	"github.com/Ithildur/virtoka/internal/panel/routing"
	"github.com/Ithildur/virtoka/internal/panel/store"
)

func listNetworksRoute(r *routes.Blueprint, h *handler) {
	r.Get("", "", h.listNetworksHandler,
		routing.JSON[httpboundary.Page[store.NetworkSummary]](200),
		routing.Query("cursor", "limit", "provider_id", "host_id"),
	)
}

func (server *handler) listNetworksHandler(w http.ResponseWriter, request *http.Request) {
	if err := server.RequireProviderRead(request); err != nil {
		server.WriteError(w, request, err)
		return
	}
	after, limit, err := httpboundary.Pagination(request, 50, 200)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	var hostID domain.HostID
	if raw := request.URL.Query().Get("host_id"); raw != "" {
		hostID, err = httpboundary.PositiveHostID(raw)
		if err != nil {
			server.WriteError(w, request, err)
			return
		}
	}
	items, err := server.Responder.Store.ListNetworks(request.Context(),
		domain.ProviderID(request.URL.Query().Get("provider_id")),
		hostID, domain.NetworkID(after), limit)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	next := ""
	if len(items) == limit {
		next = string(items[len(items)-1].ID)
	}
	httpboundary.WriteJSON(w, http.StatusOK, httpboundary.Page[store.NetworkSummary]{Items: items, NextCursor: next})
}

type createNetworkView struct {
	Network control.NetworkCreated `json:"network"`
	Reused  bool                   `json:"reused"`
}

func createNetworkRoute(r *routes.Blueprint, h *handler) {
	r.Post("", "", h.createNetworkHandler,
		routing.Body[control.NetworkCreate](),
		routing.JSON[createNetworkView](200, 201),
		routing.Idempotency(),
	)
}

func (server *handler) createNetworkHandler(w http.ResponseWriter, request *http.Request) {
	var input control.NetworkCreate
	if err := httpboundary.DecodeJSON(request, &input); err != nil {
		server.WriteError(w, request, err)
		return
	}
	command, err := httpboundary.CommandFromRequest(request)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	result, reused, err := server.management.CreateNetwork(request.Context(), httpboundary.Principal(request), command, input)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	status := http.StatusCreated
	if reused {
		status = http.StatusOK
	}
	httpboundary.WriteJSON(w, status, createNetworkView{Network: result, Reused: reused})
}
