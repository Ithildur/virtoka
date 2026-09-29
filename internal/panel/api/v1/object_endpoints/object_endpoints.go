package objectendpoints

import (
	"net/http"

	"github.com/Ithildur/EiluneKit/http/routes"
	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/panel/control"
	"github.com/Ithildur/virtoka/internal/panel/httpboundary"
	"github.com/Ithildur/virtoka/internal/panel/routing"
)

func listObjectEndpointsRoute(r *routes.Blueprint, h *handler) {
	r.Get("", "", h.listObjectEndpointsHandler,
		routing.JSON[httpboundary.Page[domain.ObjectEndpointView]](200),
		routing.Query("cursor", "limit"),
	)
}

func (server *handler) listObjectEndpointsHandler(w http.ResponseWriter, request *http.Request) {
	if err := server.RequireProviderRead(request); err != nil {
		server.WriteError(w, request, err)
		return
	}
	after, limit, err := httpboundary.Pagination(request, 50, 200)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	items, err := server.Responder.Store.ListObjectEndpoints(request.Context(), domain.ObjectEndpointID(after), limit)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	next := ""
	if len(items) == limit {
		next = string(items[len(items)-1].ID)
	}
	httpboundary.WriteJSON(w, http.StatusOK, httpboundary.Page[domain.ObjectEndpointView]{Items: items, NextCursor: next})
}

type createObjectEndpointView struct {
	ObjectEndpoint domain.ObjectEndpointView `json:"object_endpoint"`
	Reused         bool                      `json:"reused"`
}

func createObjectEndpointRoute(r *routes.Blueprint, h *handler) {
	r.Post("", "", h.createObjectEndpointHandler,
		routing.Body[control.ObjectEndpointCreate](),
		routing.JSON[createObjectEndpointView](200, 201),
		routing.Idempotency(),
	)
}

func (server *handler) createObjectEndpointHandler(w http.ResponseWriter, request *http.Request) {
	var input control.ObjectEndpointCreate
	if err := httpboundary.DecodeJSON(request, &input); err != nil {
		server.WriteError(w, request, err)
		return
	}
	command, err := httpboundary.CommandFromRequest(request)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	result, reused, err := server.management.CreateObjectEndpoint(request.Context(),
		httpboundary.Principal(request), command, input)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	status := http.StatusCreated
	if reused {
		status = http.StatusOK
	}
	httpboundary.WriteJSON(w, status, createObjectEndpointView{ObjectEndpoint: result, Reused: reused})
}
