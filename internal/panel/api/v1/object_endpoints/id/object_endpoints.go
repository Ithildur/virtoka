package objectendpointid

import (
	"net/http"
	"strconv"

	"github.com/Ithildur/EiluneKit/http/routes"
	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/panel/control"
	"github.com/Ithildur/virtoka/internal/panel/httpboundary"
	"github.com/Ithildur/virtoka/internal/panel/routing"
)

func getObjectEndpointRoute(r *routes.Blueprint, h *handler) {
	r.Get("", "", h.getObjectEndpointHandler,
		routing.JSON[domain.ObjectEndpointView](200),
	)
}

func (server *handler) getObjectEndpointHandler(w http.ResponseWriter, request *http.Request) {
	if err := server.RequireProviderRead(request); err != nil {
		server.WriteError(w, request, err)
		return
	}
	item, err := server.Responder.Store.GetObjectEndpoint(request.Context(),
		domain.ObjectEndpointID(request.PathValue("endpointID")))
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	httpboundary.WriteJSON(w, http.StatusOK, item)
}

func listObjectEndpointRevisionsRoute(r *routes.Blueprint, h *handler) {
	r.Get("/revisions", "", h.listObjectEndpointRevisionsHandler,
		routing.JSON[httpboundary.Page[domain.ObjectEndpointRevision]](200),
		routing.Query("cursor", "limit"),
	)
}

func (server *handler) listObjectEndpointRevisionsHandler(w http.ResponseWriter, request *http.Request) {
	if err := server.RequireProviderRead(request); err != nil {
		server.WriteError(w, request, err)
		return
	}
	afterNumber, limit, err := httpboundary.NumericPagination(request, 50, 200)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	items, err := server.Responder.Store.ListObjectEndpointRevisions(request.Context(),
		domain.ObjectEndpointID(request.PathValue("endpointID")), afterNumber, limit)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	next := ""
	if len(items) == limit {
		next = strconv.FormatUint(items[len(items)-1].Number, 10)
	}
	httpboundary.WriteJSON(w, http.StatusOK, httpboundary.Page[domain.ObjectEndpointRevision]{Items: items, NextCursor: next})
}

type publishObjectEndpointRevisionView struct {
	Revision domain.ObjectEndpointRevision `json:"revision"`
	Reused   bool                          `json:"reused"`
}

func publishObjectEndpointRevisionRoute(r *routes.Blueprint, h *handler) {
	r.Post("/revisions", "", h.publishObjectEndpointRevisionHandler,
		routing.Body[control.ObjectEndpointRevisionCreate](),
		routing.JSON[publishObjectEndpointRevisionView](200, 201),
		routing.Idempotency(),
	)
}

func (server *handler) publishObjectEndpointRevisionHandler(w http.ResponseWriter, request *http.Request) {
	var input control.ObjectEndpointRevisionCreate
	if err := httpboundary.DecodeJSON(request, &input); err != nil {
		server.WriteError(w, request, err)
		return
	}
	command, err := httpboundary.CommandFromRequest(request)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	result, reused, err := server.management.PublishObjectEndpointRevision(request.Context(),
		httpboundary.Principal(request), command, domain.ObjectEndpointID(request.PathValue("endpointID")), input)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	status := http.StatusCreated
	if reused {
		status = http.StatusOK
	}
	httpboundary.WriteJSON(w, status, publishObjectEndpointRevisionView{Revision: result, Reused: reused})
}
