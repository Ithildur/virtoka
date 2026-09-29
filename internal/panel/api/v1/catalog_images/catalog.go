package catalogimages

import (
	"net/http"

	"github.com/Ithildur/EiluneKit/http/routes"
	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/panel/control"
	"github.com/Ithildur/virtoka/internal/panel/httpboundary"
	"github.com/Ithildur/virtoka/internal/panel/routing"
)

func listCatalogImagesRoute(r *routes.Blueprint, h *handler) {
	r.Get("", "", h.listCatalogImagesHandler,
		routing.JSON[httpboundary.Page[domain.CatalogImage]](200),
		routing.Query("cursor", "kind", "lifecycle", "limit", "q", "match", "purpose"),
	)
}

func (server *handler) listCatalogImagesHandler(w http.ResponseWriter, request *http.Request) {
	if err := httpboundary.RequireScope(request, "images:read"); err != nil {
		server.WriteError(w, request, err)
		return
	}
	if err := httpboundary.RequireRole(request, "administrator", "operator", "support", "viewer"); err != nil {
		server.WriteError(w, request, err)
		return
	}
	after, limit, err := httpboundary.Pagination(request, 50, 200)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	kind := domain.CatalogImageKind(request.URL.Query().Get("kind"))
	lifecycle := domain.ImageLifecycle(request.URL.Query().Get("lifecycle"))
	search, err := httpboundary.ListSearch(request)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	items, err := server.Responder.Store.ListCatalogImagesForPurpose(request.Context(), after, limit, kind, lifecycle, domain.ImagePurpose(request.URL.Query().Get("purpose")), search)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	next := ""
	if len(items) == limit {
		next = items[len(items)-1].ID
	}
	httpboundary.WriteJSON(w, http.StatusOK, httpboundary.Page[domain.CatalogImage]{Items: items, NextCursor: next})
}

type createCatalogImageView struct {
	Image    domain.CatalogImage  `json:"image"`
	Revision domain.ImageRevision `json:"revision"`
	Reused   bool                 `json:"reused"`
}

func createCatalogImageRoute(r *routes.Blueprint, h *handler) {
	r.Post("", "", h.createCatalogImageHandler,
		routing.Body[control.CatalogImageCreate](),
		routing.JSON[createCatalogImageView](200, 201),
		routing.Idempotency(),
	)
}

func (server *handler) createCatalogImageHandler(w http.ResponseWriter, request *http.Request) {
	var input control.CatalogImageCreate
	if err := httpboundary.DecodeJSON(request, &input); err != nil {
		server.WriteError(w, request, err)
		return
	}
	command, err := httpboundary.CommandFromRequest(request)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	result, reused, err := server.management.CreateCatalogImage(request.Context(), httpboundary.Principal(request), command, input)
	input.Revision.SourceURL = ""
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	status := http.StatusCreated
	if reused {
		status = http.StatusOK
	}
	httpboundary.WriteJSON(w, status, createCatalogImageView{Image: result.Image, Revision: result.Revision, Reused: reused})
}
