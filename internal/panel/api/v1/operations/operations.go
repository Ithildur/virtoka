package operations

import (
	"net/http"
	"strconv"
	"strings"

	"github.com/Ithildur/EiluneKit/http/routes"
	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/panel/httpboundary"
	"github.com/Ithildur/virtoka/internal/panel/httpresource"
	"github.com/Ithildur/virtoka/internal/panel/routing"
	"github.com/Ithildur/virtoka/internal/panel/store"
)

type listOperationsResponse = routing.Either[httpboundary.Page[domain.Operation], httpboundary.Page[httpresource.ServerProductOperation]]

func listOperationsRoute(r *routes.Blueprint, h *handler) {
	r.Get("", "", h.listOperationsHandler,
		routing.JSON[listOperationsResponse](200),
		routing.Query("cursor", "limit", "server_id", "needs_attention", "state_group", "q", "match"),
	)
}

func (server *handler) listOperationsHandler(w http.ResponseWriter, request *http.Request) {
	if err := httpboundary.RequireScope(request, "operations:read"); err != nil {
		server.WriteError(w, request, err)
		return
	}
	rawCursor, limit, err := httpboundary.Pagination(request, 50, 200)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	search, err := httpboundary.ListSearch(request)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	filter := store.OperationFilter{
		UserID:     httpboundary.OwnerBoundary(httpboundary.Principal(request)),
		ServerID:   domain.ServerID(request.URL.Query().Get("server_id")),
		StateGroup: request.URL.Query().Get("state_group"),
		Query:      search.Query,
		Matches:    search.Matches,
	}
	if raw := request.URL.Query().Get("needs_attention"); raw != "" {
		filter.NeedsAttention, err = strconv.ParseBool(raw)
		if err != nil {
			server.WriteError(w, request, httpboundary.Error{Code: httpboundary.HTTPErrorValidationFailed, Message: "needs_attention must be boolean", Status: http.StatusBadRequest})
			return
		}
	}
	scope := "operations:" + string(filter.UserID) + ":" + string(filter.ServerID) + ":" + strconv.FormatBool(filter.NeedsAttention) + ":" + filter.StateGroup + ":" + strconv.Quote(filter.Query)
	if len(filter.Matches) != 0 {
		scope += "\x00" + strings.Join(filter.Matches, ",")
	}
	after, err := httpboundary.DecodeListCursor(rawCursor, scope)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	operations, err := server.Responder.Store.ListOperations(request.Context(), filter, after, limit)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	next := ""
	if len(operations) == limit {
		last := operations[len(operations)-1]
		next = httpboundary.EncodeListCursor(scope, last.CreatedAt, string(last.ID))
	}
	if httpboundary.Principal(request).Role == domain.RoleUser {
		items := make([]httpresource.ServerProductOperation, len(operations))
		for index := range operations {
			items[index] = httpresource.ProductOperation(operations[index])
		}
		httpboundary.WriteJSON(w, http.StatusOK, httpboundary.Page[httpresource.ServerProductOperation]{Items: items, NextCursor: next})
		return
	}
	httpboundary.WriteJSON(w, http.StatusOK, httpboundary.Page[domain.Operation]{Items: operations, NextCursor: next})
}
