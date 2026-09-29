package servers

import (
	"net/http"

	"github.com/Ithildur/EiluneKit/http/routes"
	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/panel/control"
	"github.com/Ithildur/virtoka/internal/panel/httpboundary"
	"github.com/Ithildur/virtoka/internal/panel/httpresource"
	"github.com/Ithildur/virtoka/internal/panel/routing"
	"github.com/Ithildur/virtoka/internal/panel/store"
)

type provisionServerRequest struct {
	preallocationRequest
	ImageID   string   `json:"image_id"`
	SSHKeyIDs []string `json:"ssh_key_ids,omitempty"`
	Timezone  string   `json:"timezone,omitempty"`
}

func provisionServerRoute(r *routes.Blueprint, h *handler) {
	r.Post("", "", h.provisionServerHandler,
		routing.Body[provisionServerRequest](),
		routing.JSON[store.ProvisioningIntentResult](200, 202),
		routing.Idempotency(),
	)
}

func (server *handler) provisionServerHandler(w http.ResponseWriter, request *http.Request) {
	var input provisionServerRequest
	if err := httpboundary.DecodeJSON(request, &input); err != nil {
		server.WriteError(w, request, err)
		return
	}
	command, err := httpboundary.CommandFromRequest(request)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	intent := input.intent()
	intent.ImageID, intent.SSHKeyIDs, intent.Timezone = input.ImageID, input.SSHKeyIDs, input.Timezone
	result, err := server.management.ProvisionServer(request.Context(), httpboundary.Principal(request), command, intent)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	status := http.StatusAccepted
	if result.Reused {
		status = http.StatusOK
	}
	httpboundary.WriteJSON(w, status, result)
}

type listServersResponse = routing.Either[httpboundary.Page[domain.ServerSummary], httpboundary.Page[httpresource.ServerProductSummary]]

func listServersRoute(r *routes.Blueprint, h *handler) {
	r.Get("", "", h.listServersHandler,
		routing.JSON[listServersResponse](200),
		routing.Query("cursor", "availability_zone_id", "host_id", "limit", "owner_id", "provider_id", "q", "match"),
	)
}

func (server *handler) listServersHandler(w http.ResponseWriter, request *http.Request) {
	if err := httpboundary.RequireScope(request, "servers:read"); err != nil {
		server.WriteError(w, request, err)
		return
	}
	after, limit, err := httpboundary.Pagination(request, 50, 200)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	owner := httpboundary.OwnerBoundary(httpboundary.Principal(request))
	query := request.URL.Query()
	requestedOwner := domain.UserID(query.Get("owner_id"))
	if owner != "" && requestedOwner != "" && requestedOwner != owner {
		server.WriteError(w, request, control.ErrForbidden)
		return
	}
	search, err := httpboundary.ListSearch(request)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	filter := store.ServerSummaryFilter{
		ListSearch:         search,
		OwnerID:            requestedOwner,
		ProviderID:         domain.ProviderID(query.Get("provider_id")),
		AvailabilityZoneID: domain.AvailabilityZoneID(query.Get("availability_zone_id")),
	}
	if rawHostID := query.Get("host_id"); rawHostID != "" {
		hostID, parseErr := httpboundary.PositiveHostID(rawHostID)
		if parseErr != nil {
			server.WriteError(w, request, parseErr)
			return
		}
		filter.HostID = hostID
	}
	servers, err := server.Responder.Store.ListServerSummariesFiltered(request.Context(), owner, filter,
		domain.ServerID(after), limit)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	next := ""
	if len(servers) == limit {
		next = string(servers[len(servers)-1].Server.ID)
	}
	if httpboundary.Principal(request).Role == domain.RoleUser {
		items := make([]httpresource.ServerProductSummary, len(servers))
		for index := range servers {
			items[index] = httpresource.ProductServerSummary(servers[index])
		}
		httpboundary.WriteJSON(w, http.StatusOK, httpboundary.Page[httpresource.ServerProductSummary]{Items: items, NextCursor: next})
		return
	}
	httpboundary.WriteJSON(w, http.StatusOK, httpboundary.Page[domain.ServerSummary]{Items: servers, NextCursor: next})
}
