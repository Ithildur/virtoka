package imagerevisionid

import (
	"net/http"

	"github.com/Ithildur/EiluneKit/http/routes"
	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/panel/control"
	"github.com/Ithildur/virtoka/internal/panel/httpboundary"
	"github.com/Ithildur/virtoka/internal/panel/routing"
)

type imageCopiesCreateRequest struct {
	Targets []domain.StorageRef `json:"targets"`
}

type imageCopyMutationResult struct {
	Storage   domain.StorageRef `json:"storage"`
	Operation *domain.Operation `json:"operation,omitzero"`
	Reused    bool              `json:"reused"`
	ErrorCode string            `json:"error_code,omitempty"`
}

type listCatalogImageCopyTargetsView struct {
	Items []domain.ImageCopyTarget `json:"items"`
}

func listCatalogImageCopyTargetsRoute(r *routes.Blueprint, h *handler) {
	r.Get("/copy-targets", "", h.listCatalogImageCopyTargetsHandler,
		routing.JSON[listCatalogImageCopyTargetsView](200),
	)
}

func (server *handler) listCatalogImageCopyTargetsHandler(w http.ResponseWriter, request *http.Request) {
	if err := httpboundary.RequireScope(request, "images:read"); err != nil {
		server.WriteError(w, request, err)
		return
	}
	if err := httpboundary.RequireRole(request, "administrator", "operator", "support", "viewer"); err != nil {
		server.WriteError(w, request, err)
		return
	}
	targets, err := server.Responder.Store.ListImageCopyTargets(request.Context(),
		domain.ImageRevisionID(request.PathValue("revisionID")))
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	httpboundary.WriteJSON(w, http.StatusOK, listCatalogImageCopyTargetsView{Items: targets})
}

type createCatalogImageCopiesView struct {
	Items []imageCopyMutationResult `json:"items"`
}

func createCatalogImageCopiesRoute(r *routes.Blueprint, h *handler) {
	r.Post("/copies", "", h.createCatalogImageCopiesHandler,
		routing.Body[imageCopiesCreateRequest](),
		routing.JSON[createCatalogImageCopiesView](207),
		routing.Idempotency(),
	)
}

func (server *handler) createCatalogImageCopiesHandler(w http.ResponseWriter, request *http.Request) {
	if err := httpboundary.RequireScope(request, "images:write"); err != nil {
		server.WriteError(w, request, err)
		return
	}
	if err := httpboundary.RequireRole(request, "administrator", "operator"); err != nil {
		server.WriteError(w, request, err)
		return
	}
	var input imageCopiesCreateRequest
	if err := httpboundary.DecodeJSON(request, &input); err != nil {
		server.WriteError(w, request, err)
		return
	}
	if len(input.Targets) == 0 {
		server.WriteError(w, request, httpboundary.Error{Code: httpboundary.HTTPErrorValidationFailed, Message: "at least one image copy target is required", Status: http.StatusBadRequest})
		return
	}
	seen := make(map[string]struct{}, len(input.Targets))
	for _, target := range input.Targets {
		if target.Validate() != nil {
			server.WriteError(w, request, httpboundary.Error{Code: httpboundary.HTTPErrorValidationFailed, Message: "image copy target is invalid", Status: http.StatusBadRequest})
			return
		}
		if _, exists := seen[target.ID()]; exists {
			server.WriteError(w, request, httpboundary.Error{Code: httpboundary.HTTPErrorValidationFailed, Message: "image copy target is duplicated", Status: http.StatusBadRequest})
			return
		}
		seen[target.ID()] = struct{}{}
	}
	command, err := httpboundary.CommandFromRequest(request)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	revisionID := domain.ImageRevisionID(request.PathValue("revisionID"))
	results := make([]imageCopyMutationResult, 0, len(input.Targets))
	for _, target := range input.Targets {
		created, err := server.management.CreateCatalogImageCopy(request.Context(), httpboundary.Principal(request), command,
			revisionID, control.ImageCopyCreate{Storage: target})
		result := imageCopyMutationResult{Storage: target}
		if err != nil {
			result.ErrorCode = string(httpboundary.ClassifyError(err).Code)
		} else {
			result.Operation = &created.Operation
			result.Reused = created.Reused
		}
		results = append(results, result)
	}
	httpboundary.WriteJSON(w, http.StatusMultiStatus, createCatalogImageCopiesView{Items: results})
}
