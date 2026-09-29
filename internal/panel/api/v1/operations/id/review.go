package operationid

import (
	"net/http"

	"github.com/Ithildur/EiluneKit/http/routes"
	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/panel/httpboundary"
	"github.com/Ithildur/virtoka/internal/panel/routing"
)

func reviewOperationRoute(r *routes.Blueprint, h *handler) {
	r.Post("/review", "", h.reviewOperationHandler,
		routing.Body[struct{}](), routing.JSON[domain.Operation](200), routing.Idempotency())
}

func (server *handler) reviewOperationHandler(w http.ResponseWriter, request *http.Request) {
	if err := httpboundary.RequireScope(request, "operations:write"); err != nil {
		server.WriteError(w, request, err)
		return
	}
	key, err := httpboundary.IdempotencyKey(request)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	var input struct{}
	if err := httpboundary.DecodeJSON(request, &input); err != nil {
		server.WriteError(w, request, err)
		return
	}
	operation, err := server.operations.Review(request.Context(), httpboundary.Principal(request),
		domain.OperationID(request.PathValue("operationID")), key, httpboundary.RequestID(request.Context()))
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	httpboundary.WriteJSON(w, http.StatusOK, operation)
}
