package operationid

import (
	"net/http"

	"github.com/Ithildur/EiluneKit/http/routes"
	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/nodeproto"
	"github.com/Ithildur/virtoka/internal/panel/httpboundary"
	"github.com/Ithildur/virtoka/internal/panel/httpresource"
	"github.com/Ithildur/virtoka/internal/panel/routing"
)

func inspectExecutionRoute(r *routes.Blueprint, h *handler) {
	r.Get("/execution", "", h.inspectExecutionHandler, routing.JSON[nodeproto.OperationInspection](200))
}

func (h *handler) inspectExecutionHandler(w http.ResponseWriter, request *http.Request) {
	inspection, err := h.operations.InspectExecution(request.Context(), httpboundary.Principal(request), domain.OperationID(request.PathValue("operationID")))
	if err != nil {
		h.WriteError(w, request, err)
		return
	}
	httpboundary.WriteJSON(w, http.StatusOK, inspection)
}

type resolveDeletionInput struct {
	Reason         string `json:"reason"`
	EvidenceDigest string `json:"evidence_digest"`
}

func resolveDeletionRoute(r *routes.Blueprint, h *handler) {
	r.Post("/resolve-deletion", "", h.resolveDeletionHandler, routing.Body[resolveDeletionInput](),
		routing.JSON[httpresource.OperationSubmission](202), routing.Idempotency())
}

type retainVolumeInput struct {
	Reason         string `json:"reason"`
	EvidenceDigest string `json:"evidence_digest"`
}

func retainVolumeRoute(r *routes.Blueprint, h *handler) {
	r.Post("/retain-volume", "", h.retainVolumeHandler, routing.Body[retainVolumeInput](),
		routing.JSON[httpresource.OperationSubmission](202), routing.Idempotency())
}

func (h *handler) retainVolumeHandler(w http.ResponseWriter, request *http.Request) {
	key, err := httpboundary.IdempotencyKey(request)
	if err != nil {
		h.WriteError(w, request, err)
		return
	}
	var input retainVolumeInput
	if err := httpboundary.DecodeJSON(request, &input); err != nil {
		h.WriteError(w, request, err)
		return
	}
	operation, reused, err := h.operations.RetainVolume(request.Context(), httpboundary.Principal(request),
		domain.OperationID(request.PathValue("operationID")), input.Reason, input.EvidenceDigest, key, httpboundary.RequestID(request.Context()))
	if err != nil {
		h.WriteError(w, request, err)
		return
	}
	httpresource.WriteOperationResult(w, request, http.StatusAccepted, operation, reused)
}

func (h *handler) resolveDeletionHandler(w http.ResponseWriter, request *http.Request) {
	key, err := httpboundary.IdempotencyKey(request)
	if err != nil {
		h.WriteError(w, request, err)
		return
	}
	var input resolveDeletionInput
	if err := httpboundary.DecodeJSON(request, &input); err != nil {
		h.WriteError(w, request, err)
		return
	}
	operation, reused, err := h.operations.ResolveDeletion(request.Context(), httpboundary.Principal(request),
		domain.OperationID(request.PathValue("operationID")), input.Reason, input.EvidenceDigest, key, httpboundary.RequestID(request.Context()))
	if err != nil {
		h.WriteError(w, request, err)
		return
	}
	httpresource.WriteOperationResult(w, request, http.StatusAccepted, operation, reused)
}
