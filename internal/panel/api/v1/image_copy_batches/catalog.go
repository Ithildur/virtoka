package imagecopybatches

import (
	"net/http"

	"github.com/Ithildur/EiluneKit/http/routes"
	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/panel/httpboundary"
	"github.com/Ithildur/virtoka/internal/panel/routing"
)

type imageCopiesDeleteRequest struct {
	CopyIDs []string `json:"copy_ids"`
}

type imageCopyDeleteResult struct {
	CopyID    string            `json:"copy_id"`
	Operation *domain.Operation `json:"operation,omitzero"`
	ErrorCode string            `json:"error_code,omitempty"`
}

type deleteCatalogImageCopyBatchView struct {
	Items []imageCopyDeleteResult `json:"items"`
}

func deleteCatalogImageCopyBatchRoute(r *routes.Blueprint, h *handler) {
	r.Post("/delete", "", h.deleteCatalogImageCopyBatchHandler,
		routing.Body[imageCopiesDeleteRequest](),
		routing.JSON[deleteCatalogImageCopyBatchView](207),
		routing.Idempotency(),
	)
}

func (server *handler) deleteCatalogImageCopyBatchHandler(w http.ResponseWriter, request *http.Request) {
	if err := httpboundary.RequireScope(request, "images:write"); err != nil {
		server.WriteError(w, request, err)
		return
	}
	if err := httpboundary.RequireRole(request, "administrator", "operator"); err != nil {
		server.WriteError(w, request, err)
		return
	}
	var input imageCopiesDeleteRequest
	if err := httpboundary.DecodeJSON(request, &input); err != nil {
		server.WriteError(w, request, err)
		return
	}
	if len(input.CopyIDs) == 0 {
		server.WriteError(w, request, httpboundary.Error{Code: httpboundary.HTTPErrorValidationFailed, Message: "at least one ImageCopy is required", Status: http.StatusBadRequest})
		return
	}
	seen := make(map[string]struct{}, len(input.CopyIDs))
	for _, copyID := range input.CopyIDs {
		if copyID == "" || len(copyID) > 128 {
			server.WriteError(w, request, httpboundary.Error{Code: httpboundary.HTTPErrorValidationFailed, Message: "ImageCopy identity is invalid", Status: http.StatusBadRequest})
			return
		}
		if _, exists := seen[copyID]; exists {
			server.WriteError(w, request, httpboundary.Error{Code: httpboundary.HTTPErrorValidationFailed, Message: "ImageCopy identity is duplicated", Status: http.StatusBadRequest})
			return
		}
		seen[copyID] = struct{}{}
	}
	command, err := httpboundary.CommandFromRequest(request)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	results := make([]imageCopyDeleteResult, 0, len(input.CopyIDs))
	for _, copyID := range input.CopyIDs {
		operation, err := server.management.DeleteCatalogImageCopy(request.Context(), httpboundary.Principal(request), command, copyID)
		result := imageCopyDeleteResult{CopyID: copyID}
		if err != nil {
			result.ErrorCode = string(httpboundary.ClassifyError(err).Code)
		} else {
			result.Operation = &operation
		}
		results = append(results, result)
	}
	httpboundary.WriteJSON(w, http.StatusMultiStatus, deleteCatalogImageCopyBatchView{Items: results})
}
