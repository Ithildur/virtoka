package catalogimageid

import (
	"net/http"
	"strconv"

	"github.com/Ithildur/EiluneKit/http/routes"
	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/panel/control"
	"github.com/Ithildur/virtoka/internal/panel/httpboundary"
	"github.com/Ithildur/virtoka/internal/panel/routing"
	"github.com/Ithildur/virtoka/internal/panel/store"
)

func getCatalogImageRoute(r *routes.Blueprint, h *handler) {
	r.Get("", "", h.getCatalogImageHandler,
		routing.JSON[domain.CatalogImage](200),
	)
}

func (server *handler) getCatalogImageHandler(w http.ResponseWriter, request *http.Request) {
	if err := httpboundary.RequireScope(request, "images:read"); err != nil {
		server.WriteError(w, request, err)
		return
	}
	if err := httpboundary.RequireRole(request, "administrator", "operator", "support", "viewer"); err != nil {
		server.WriteError(w, request, err)
		return
	}
	item, err := server.Responder.Store.GetCatalogImage(request.Context(), request.PathValue("imageID"))
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	httpboundary.WriteJSON(w, http.StatusOK, item)
}

func listCatalogImageRevisionsRoute(r *routes.Blueprint, h *handler) {
	r.Get("/revisions", "", h.listCatalogImageRevisionsHandler,
		routing.JSON[httpboundary.Page[domain.ImageRevision]](200),
		routing.Query("cursor", "limit"),
	)
}

func (server *handler) listCatalogImageRevisionsHandler(w http.ResponseWriter, request *http.Request) {
	if err := httpboundary.RequireScope(request, "images:read"); err != nil {
		server.WriteError(w, request, err)
		return
	}
	if err := httpboundary.RequireRole(request, "administrator", "operator", "support", "viewer"); err != nil {
		server.WriteError(w, request, err)
		return
	}
	after, limit, err := httpboundary.NumericPagination(request, 100, 200)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	items, err := server.Responder.Store.ListImageRevisions(request.Context(), request.PathValue("imageID"), after, limit)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	next := ""
	if len(items) == limit {
		next = strconv.FormatUint(items[len(items)-1].Number, 10)
	}
	httpboundary.WriteJSON(w, http.StatusOK, httpboundary.Page[domain.ImageRevision]{Items: items, NextCursor: next})
}

func getCatalogImageRevisionRoute(r *routes.Blueprint, h *handler) {
	r.Get("/revisions/{revisionID}", "", h.getCatalogImageRevisionHandler,
		routing.JSON[domain.ImageRevision](200),
	)
}

func (server *handler) getCatalogImageRevisionHandler(w http.ResponseWriter, request *http.Request) {
	if err := httpboundary.RequireScope(request, "images:read"); err != nil {
		server.WriteError(w, request, err)
		return
	}
	if err := httpboundary.RequireRole(request, "administrator", "operator", "support", "viewer"); err != nil {
		server.WriteError(w, request, err)
		return
	}
	item, err := server.Responder.Store.GetImageRevision(request.Context(),
		domain.ImageRevisionID(request.PathValue("revisionID")))
	if err == nil && item.ImageID != request.PathValue("imageID") {
		err = store.ErrNotFound
	}
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	httpboundary.WriteJSON(w, http.StatusOK, item)
}

type importCatalogImageView struct {
	Revision domain.ImageRevision `json:"revision"`
	Reused   bool                 `json:"reused"`
}

func importCatalogImageRoute(r *routes.Blueprint, h *handler) {
	r.Post("/imports", "", h.importCatalogImageHandler,
		routing.Body[control.ImageImportCreate](),
		routing.JSON[importCatalogImageView](200, 201),
		routing.Idempotency(),
	)
}

func (server *handler) importCatalogImageHandler(w http.ResponseWriter, request *http.Request) {
	var input control.ImageImportCreate
	if err := httpboundary.DecodeJSON(request, &input); err != nil {
		server.WriteError(w, request, err)
		return
	}
	command, err := httpboundary.CommandFromRequest(request)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	revision, reused, err := server.management.ImportCatalogImage(request.Context(), httpboundary.Principal(request), command,
		request.PathValue("imageID"), input)
	input.SourceURL = ""
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	status := http.StatusCreated
	if reused {
		status = http.StatusOK
	}
	httpboundary.WriteJSON(w, status, importCatalogImageView{Revision: revision, Reused: reused})
}

type deleteCatalogImageView struct {
	Image  domain.CatalogImage `json:"image"`
	Reused bool                `json:"reused"`
}

func deleteCatalogImageRoute(r *routes.Blueprint, h *handler) {
	r.Delete("", "", h.deleteCatalogImageHandler,
		routing.JSON[deleteCatalogImageView](200),
		routing.Idempotency(),
	)
}

func (server *handler) deleteCatalogImageHandler(w http.ResponseWriter, request *http.Request) {
	command, err := httpboundary.CommandFromRequest(request)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	image, reused, err := server.management.DeleteCatalogImage(request.Context(), httpboundary.Principal(request),
		command, request.PathValue("imageID"))
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	httpboundary.WriteJSON(w, http.StatusOK, deleteCatalogImageView{Image: image, Reused: reused})
}

type changeCatalogImageEnabledView struct {
	Image  domain.CatalogImage `json:"image"`
	Reused bool                `json:"reused"`
}

type changeCatalogImageEnabledInput struct {
	Enabled *bool `json:"enabled"`
}

func changeCatalogImageEnabledRoute(r *routes.Blueprint, h *handler) {
	r.Patch("/enabled", "", h.changeCatalogImageEnabledHandler,
		routing.Body[changeCatalogImageEnabledInput](),
		routing.JSON[changeCatalogImageEnabledView](200),
		routing.Idempotency(),
	)
}

func (server *handler) changeCatalogImageEnabledHandler(w http.ResponseWriter, request *http.Request) {
	var input changeCatalogImageEnabledInput
	if err := httpboundary.DecodeJSON(request, &input); err != nil {
		server.WriteError(w, request, err)
		return
	}
	if input.Enabled == nil {
		server.WriteError(w, request, httpboundary.Error{Code: httpboundary.HTTPErrorValidationFailed, Message: "enabled is required", Status: http.StatusBadRequest})
		return
	}
	command, err := httpboundary.CommandFromRequest(request)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	image, reused, err := server.management.ChangeCatalogImageEnabled(request.Context(), httpboundary.Principal(request),
		command, request.PathValue("imageID"), control.CatalogImageEnabledChange{Enabled: *input.Enabled})
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	httpboundary.WriteJSON(w, http.StatusOK, changeCatalogImageEnabledView{Image: image, Reused: reused})
}
