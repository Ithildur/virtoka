package storagelocations

import (
	"net/http"

	"github.com/Ithildur/EiluneKit/http/routes"
	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/panel/control"
	"github.com/Ithildur/virtoka/internal/panel/httpboundary"
	"github.com/Ithildur/virtoka/internal/panel/routing"
)

func listStorageLocationsRoute(r *routes.Blueprint, h *handler) {
	r.Get("", "", h.listStorageLocationsHandler,
		routing.JSON[httpboundary.Page[domain.StorageLocation]](200),
		routing.Query("cursor", "host_id", "limit", "provider_id"),
	)
}

func (server *handler) listStorageLocationsHandler(w http.ResponseWriter, request *http.Request) {
	hostRaw := request.URL.Query().Get("host_id")
	var authErr error
	if hostRaw == "" {
		authErr = server.RequireProviderRead(request)
	} else {
		authErr = server.RequireHostRead(request)
	}
	if authErr != nil {
		server.WriteError(w, request, authErr)
		return
	}
	var hostID domain.HostID
	var err error
	if hostRaw != "" {
		hostID, err = httpboundary.PositiveHostID(hostRaw)
	}
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	after, limit, err := httpboundary.Pagination(request, 50, 200)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	items, err := server.Responder.Store.ListStorageLocations(request.Context(),
		hostID, domain.ProviderID(request.URL.Query().Get("provider_id")),
		domain.StorageLocationID(after), limit)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	next := ""
	if len(items) == limit {
		next = string(items[len(items)-1].ID)
	}
	httpboundary.WriteJSON(w, http.StatusOK, httpboundary.Page[domain.StorageLocation]{Items: items, NextCursor: next})
}

type createStorageLocationView struct {
	StorageLocation domain.StorageLocation `json:"storage_location"`
	Reused          bool                   `json:"reused"`
}

func createStorageLocationRoute(r *routes.Blueprint, h *handler) {
	r.Post("", "", h.createStorageLocationHandler,
		routing.Body[control.StorageLocationCreate](),
		routing.JSON[createStorageLocationView](200, 201),
		routing.Idempotency(),
	)
}

func (server *handler) createStorageLocationHandler(w http.ResponseWriter, request *http.Request) {
	if err := httpboundary.RequireScope(request, "providers:write"); err != nil {
		server.WriteError(w, request, err)
		return
	}
	if err := httpboundary.RequireRole(request, "administrator"); err != nil {
		server.WriteError(w, request, err)
		return
	}
	var input control.StorageLocationCreate
	if err := httpboundary.DecodeJSON(request, &input); err != nil {
		server.WriteError(w, request, err)
		return
	}
	command, err := httpboundary.CommandFromRequest(request)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	result, reused, err := server.management.CreateStorageLocation(request.Context(), httpboundary.Principal(request),
		command, input, server.hosts)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	status := http.StatusCreated
	if reused {
		status = http.StatusOK
	}
	httpboundary.WriteJSON(w, status, createStorageLocationView{StorageLocation: result, Reused: reused})
}
