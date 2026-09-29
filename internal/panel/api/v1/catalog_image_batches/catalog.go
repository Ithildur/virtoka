package catalogimagebatches

import (
	"net/http"

	"github.com/Ithildur/EiluneKit/http/routes"
	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/panel/control"
	"github.com/Ithildur/virtoka/internal/panel/httpboundary"
	"github.com/Ithildur/virtoka/internal/panel/routing"
)

type catalogImageBatchDeleteRequest struct {
	ImageIDs []string `json:"image_ids"`
}

type catalogImageBatchDeleteResult struct {
	ImageID   string               `json:"image_id"`
	Image     *domain.CatalogImage `json:"image,omitzero"`
	ErrorCode string               `json:"error_code,omitempty"`
}

type deleteCatalogImageBatchView struct {
	Items []catalogImageBatchDeleteResult `json:"items"`
}

func deleteCatalogImageBatchRoute(r *routes.Blueprint, h *handler) {
	r.Post("/delete", "", h.deleteCatalogImageBatchHandler,
		routing.Body[catalogImageBatchDeleteRequest](),
		routing.JSON[deleteCatalogImageBatchView](207),
	)
}

func (server *handler) deleteCatalogImageBatchHandler(w http.ResponseWriter, request *http.Request) {
	if err := httpboundary.RequireScope(request, "images:write"); err != nil {
		server.WriteError(w, request, err)
		return
	}
	if err := httpboundary.RequireRole(request, "administrator", "operator"); err != nil {
		server.WriteError(w, request, err)
		return
	}
	var input catalogImageBatchDeleteRequest
	if err := httpboundary.DecodeJSON(request, &input); err != nil {
		server.WriteError(w, request, err)
		return
	}
	if len(input.ImageIDs) == 0 {
		server.WriteError(w, request, httpboundary.Error{Code: httpboundary.HTTPErrorValidationFailed, Message: "at least one Catalog Image is required", Status: http.StatusBadRequest})
		return
	}
	seen := make(map[string]struct{}, len(input.ImageIDs))
	for _, imageID := range input.ImageIDs {
		if imageID == "" || len(imageID) > 128 {
			server.WriteError(w, request, httpboundary.Error{Code: httpboundary.HTTPErrorValidationFailed, Message: "batch contains an invalid Catalog Image ID", Status: http.StatusBadRequest})
			return
		}
		if _, exists := seen[imageID]; exists {
			server.WriteError(w, request, httpboundary.Error{Code: httpboundary.HTTPErrorValidationFailed, Message: "batch contains a duplicate Catalog Image", Status: http.StatusBadRequest})
			return
		}
		seen[imageID] = struct{}{}
	}
	results := make([]catalogImageBatchDeleteResult, 0, len(input.ImageIDs))
	for _, imageID := range input.ImageIDs {
		image, _, err := server.management.DeleteCatalogImage(request.Context(), httpboundary.Principal(request), control.Command{
			Key: "batch:" + httpboundary.RequestID(request.Context()) + ":" + imageID, RequestID: httpboundary.RequestID(request.Context()),
		}, imageID)
		result := catalogImageBatchDeleteResult{ImageID: imageID}
		if err != nil {
			result.ErrorCode = string(httpboundary.ClassifyError(err).Code)
		} else {
			result.Image = &image
		}
		results = append(results, result)
	}
	httpboundary.WriteJSON(w, http.StatusMultiStatus, deleteCatalogImageBatchView{Items: results})
}
