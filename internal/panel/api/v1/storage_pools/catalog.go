package storagepools

import (
	"net/http"

	"github.com/Ithildur/EiluneKit/http/routes"
	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/panel/httpboundary"
	"github.com/Ithildur/virtoka/internal/panel/routing"
)

func listStoragePoolsRoute(r *routes.Blueprint, h *handler) {
	r.Get("", "", h.listStoragePoolsHandler,
		routing.JSON[httpboundary.Page[domain.StoragePool]](200),
		routing.Query("cursor", "host_id", "limit", "provider_id"),
	)
}

func (server *handler) listStoragePoolsHandler(w http.ResponseWriter, request *http.Request) {
	hostRaw := request.URL.Query().Get("host_id")
	var authErr error
	if hostRaw == "" {
		authErr = httpboundary.RequireScope(request, "images:read")
		if authErr == nil {
			authErr = httpboundary.RequireRole(request, "administrator", "operator", "support", "viewer")
		}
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
	items, err := server.Responder.Store.ListStoragePools(request.Context(), hostID,
		domain.ProviderID(request.URL.Query().Get("provider_id")), domain.StoragePoolID(after), limit)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	next := ""
	if len(items) == limit {
		next = string(items[len(items)-1].ID)
	}
	httpboundary.WriteJSON(w, http.StatusOK, httpboundary.Page[domain.StoragePool]{Items: items, NextCursor: next})
}
