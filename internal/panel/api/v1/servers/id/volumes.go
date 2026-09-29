package serverid

import (
	"net/http"

	"github.com/Ithildur/EiluneKit/http/routes"
	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/panel/httpboundary"
	"github.com/Ithildur/virtoka/internal/panel/routing"
)

func listServerStorageOptionsRoute(r *routes.Blueprint, h *handler) {
	r.Get("/storage-options", "", h.listServerStorageOptionsHandler,
		routing.JSON[httpboundary.Page[domain.ServerStorageOption]](200),
		routing.Query("cursor", "limit"),
	)
}

func (server *handler) listServerStorageOptionsHandler(w http.ResponseWriter, request *http.Request) {
	summary, err := server.AuthorizeServer(request, domain.ActionServerVolumeCreate)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	after, limit, err := httpboundary.Pagination(request, 50, 200)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	items, err := server.Responder.Store.ListServerStorageOptions(request.Context(), summary.Server.ID, after, limit)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	next := ""
	if len(items) == limit {
		next = items[len(items)-1].Storage.ID()
	}
	httpboundary.WriteJSON(w, http.StatusOK, httpboundary.Page[domain.ServerStorageOption]{Items: items, NextCursor: next})
}
