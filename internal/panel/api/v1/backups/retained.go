package backups

import (
	"net/http"

	"github.com/Ithildur/EiluneKit/http/routes"
	"github.com/Ithildur/virtoka/internal/panel/httpboundary"
	"github.com/Ithildur/virtoka/internal/panel/routing"
	"github.com/Ithildur/virtoka/internal/panel/store"
)

func listRetainedBackupsRoute(r *routes.Blueprint, h *handler) {
	r.Get("/retained", "", h.listRetainedBackupsHandler,
		routing.JSON[httpboundary.Page[store.RetainedBackup]](200),
		routing.Query("cursor", "limit"),
	)
}

func (h *handler) listRetainedBackupsHandler(w http.ResponseWriter, request *http.Request) {
	if err := httpboundary.RequireScope(request, "servers:read"); err != nil {
		h.WriteError(w, request, err)
		return
	}
	if err := httpboundary.RequireRole(request, "administrator", "operator", "support", "viewer"); err != nil {
		h.WriteError(w, request, err)
		return
	}
	rawCursor, limit, err := httpboundary.Pagination(request, 50, 200)
	if err != nil {
		h.WriteError(w, request, err)
		return
	}
	const scope = "retained-backups"
	after, err := httpboundary.DecodeListCursor(rawCursor, scope)
	if err != nil {
		h.WriteError(w, request, err)
		return
	}
	items, err := h.Store.ListRetainedBackups(request.Context(), after, limit)
	if err != nil {
		h.WriteError(w, request, err)
		return
	}
	next := ""
	if len(items) == limit {
		last := items[len(items)-1]
		next = httpboundary.EncodeListCursor(scope, last.CreatedAt, string(last.ID))
	}
	httpboundary.WriteJSON(w, http.StatusOK, httpboundary.Page[store.RetainedBackup]{Items: items, NextCursor: next})
}
