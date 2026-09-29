package serverid

import (
	"net/http"

	"github.com/Ithildur/EiluneKit/http/routes"
	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/panel/httpboundary"
	"github.com/Ithildur/virtoka/internal/panel/routing"
)

func listServerAuditRoute(r *routes.Blueprint, h *handler) {
	r.Get("/audit", "", h.listServerAuditHandler,
		routing.JSON[httpboundary.Page[domain.AuditEvent]](200),
		routing.Query("cursor", "limit"),
	)
}

func (server *handler) listServerAuditHandler(w http.ResponseWriter, request *http.Request) {
	if err := httpboundary.RequireScope(request, "audit:read"); err != nil {
		server.WriteError(w, request, err)
		return
	}
	if err := httpboundary.RequireRole(request, "administrator", "operator", "support", "viewer"); err != nil {
		server.WriteError(w, request, err)
		return
	}
	serverID, err := server.AuthorizeServerRead(request)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	rawCursor, limit, err := httpboundary.Pagination(request, 50, 200)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	scope := "server-audit:" + string(serverID)
	after, err := httpboundary.DecodeListCursor(rawCursor, scope)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	items, err := server.Responder.Store.ListServerAuditEvents(request.Context(), serverID, after, limit)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	next := ""
	if len(items) == limit {
		last := items[len(items)-1]
		next = httpboundary.EncodeListCursor(scope, last.CreatedAt, last.ID)
	}
	httpboundary.WriteJSON(w, http.StatusOK, httpboundary.Page[domain.AuditEvent]{Items: items, NextCursor: next})
}
