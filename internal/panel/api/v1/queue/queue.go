package queue

import (
	"net/http"
	"strings"

	"github.com/Ithildur/EiluneKit/http/routes"
	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/panel/httpboundary"
	"github.com/Ithildur/virtoka/internal/panel/routing"
)

func listQueueEventsRoute(r *routes.Blueprint, h *handler) {
	r.Get("/events", "", h.listQueueEventsHandler,
		routing.JSON[httpboundary.Page[domain.QueueEvent]](200),
		routing.Query("cursor", "limit", "q", "match"),
	)
}

func (server *handler) listQueueEventsHandler(w http.ResponseWriter, request *http.Request) {
	if err := httpboundary.RequireScope(request, "operations:read"); err != nil {
		server.WriteError(w, request, err)
		return
	}
	if err := httpboundary.RequireRole(request, "administrator", "operator", "support", "viewer"); err != nil {
		server.WriteError(w, request, err)
		return
	}
	rawCursor, limit, err := httpboundary.Pagination(request, 100, 200)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	search, err := httpboundary.ListSearch(request)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	scope := "queue-events"
	if search.Query != "" || len(search.Matches) != 0 {
		scope += "\x00" + search.Query + "\x00" + strings.Join(search.Matches, ",")
	}
	after, err := httpboundary.DecodeListCursor(rawCursor, scope)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	events, err := server.Responder.Store.ListQueueEvents(request.Context(), after, limit, search)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	next := ""
	if len(events) == limit {
		last := events[len(events)-1]
		next = httpboundary.EncodeListCursor(scope, last.CreatedAt, last.ID)
	}
	httpboundary.WriteJSON(w, http.StatusOK, httpboundary.Page[domain.QueueEvent]{Items: events, NextCursor: next})
}
