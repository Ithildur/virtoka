package ipgroups

import (
	"fmt"
	"net/http"
	"strconv"

	"github.com/Ithildur/EiluneKit/http/routes"
	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/panel/httpboundary"
	"github.com/Ithildur/virtoka/internal/panel/routing"
	"github.com/Ithildur/virtoka/internal/panel/store"
)

func listIPGroupsRoute(r *routes.Blueprint, h *handler) {
	r.Get("", "", h.listIPGroupsHandler,
		routing.JSON[httpboundary.Page[store.IPGroupSummary]](200),
		routing.Query("cursor", "availability_zone_id", "family", "limit", "provider_id", "q", "match"),
	)
}

func (server *handler) listIPGroupsHandler(w http.ResponseWriter, request *http.Request) {
	if err := server.RequireProviderRead(request); err != nil {
		server.WriteError(w, request, err)
		return
	}
	family, err := strconv.ParseUint(request.URL.Query().Get("family"), 10, 8)
	if err != nil || family != 4 && family != 6 {
		server.WriteError(w, request, fmt.Errorf("%w: family must be 4 or 6", store.ErrInvalid))
		return
	}
	after, limit, err := httpboundary.Pagination(request, 50, 200)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	search, err := httpboundary.ListSearch(request)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	items, err := server.Responder.Store.ListIPGroups(request.Context(), uint8(family),
		domain.AvailabilityZoneID(request.URL.Query().Get("availability_zone_id")),
		domain.ProviderID(request.URL.Query().Get("provider_id")), after, limit, search)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	next := ""
	if len(items) == limit {
		next = items[len(items)-1].ID
	}
	httpboundary.WriteJSON(w, http.StatusOK, httpboundary.Page[store.IPGroupSummary]{Items: items, NextCursor: next})
}
