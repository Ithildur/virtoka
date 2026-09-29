package operationid

import (
	"net/http"
	"strconv"
	"time"

	"github.com/Ithildur/EiluneKit/http/routes"
	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/panel/httpboundary"
	"github.com/Ithildur/virtoka/internal/panel/httpresource"
	"github.com/Ithildur/virtoka/internal/panel/routing"
	"github.com/invopop/jsonschema"
)

type serverProductOperationStep struct {
	OperationID domain.OperationID `json:"operation_id"`
	Sequence    uint64             `json:"sequence"`
	Phase       string             `json:"phase"`
	State       string             `json:"state"`
	CreatedAt   time.Time          `json:"created_at"`
}

type migrationResolutionInput struct {
	Decision domain.NativeMigrationResolveDecision `json:"decision"`
}

type claimCredentialPurpose domain.OperationSecretPurpose

func (claimCredentialPurpose) JSONSchema() *jsonschema.Schema {
	return &jsonschema.Schema{Type: "string", Enum: []any{domain.OperationSecretInitialCredential, domain.OperationSecretRescueCredential}}
}

type claimOperationSecretView struct {
	Purpose claimCredentialPurpose `json:"purpose"`
	Secret  string                 `json:"secret"`
}

type claimOperationSecretInput struct {
	Purpose claimCredentialPurpose `json:"purpose"`
}

func claimOperationSecretRoute(r *routes.Blueprint, h *handler) {
	r.Post("/secret-claims", "", h.claimOperationSecretHandler,
		routing.Body[claimOperationSecretInput](),
		routing.JSON[claimOperationSecretView](200),
	)
}

func (server *handler) claimOperationSecretHandler(w http.ResponseWriter, request *http.Request) {
	if err := httpboundary.RequireScope(request, "operations:write"); err != nil {
		server.WriteError(w, request, err)
		return
	}
	var input claimOperationSecretInput
	if err := httpboundary.DecodeJSON(request, &input); err != nil {
		server.WriteError(w, request, err)
		return
	}
	plaintext, err := server.operations.ClaimSecret(request.Context(), httpboundary.Principal(request),
		domain.OperationID(request.PathValue("operationID")), domain.OperationSecretPurpose(input.Purpose), httpboundary.RequestID(request.Context()))
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	defer clear(plaintext)
	httpboundary.WriteJSON(w, http.StatusOK, claimOperationSecretView{Purpose: input.Purpose, Secret: string(plaintext)})
}

func getOperationRoute(r *routes.Blueprint, h *handler) {
	r.Get("", "", h.getOperationHandler,
		routing.JSON[httpresource.OperationView](200),
	)
}

func (server *handler) getOperationHandler(w http.ResponseWriter, request *http.Request) {
	if err := httpboundary.RequireScope(request, "operations:read"); err != nil {
		server.WriteError(w, request, err)
		return
	}
	operation, err := server.operations.Read(request.Context(), httpboundary.Principal(request), domain.OperationID(request.PathValue("operationID")))
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	httpresource.WriteOperation(w, request, http.StatusOK, operation)
}

type listOperationStepsResponse = routing.Either[httpboundary.Page[domain.OperationStep], httpboundary.Page[serverProductOperationStep]]

func listOperationStepsRoute(r *routes.Blueprint, h *handler) {
	r.Get("/steps", "", h.listOperationStepsHandler,
		routing.JSON[listOperationStepsResponse](200),
		routing.Query("cursor", "limit"),
	)
}

func (server *handler) listOperationStepsHandler(w http.ResponseWriter, request *http.Request) {
	if err := httpboundary.RequireScope(request, "operations:read"); err != nil {
		server.WriteError(w, request, err)
		return
	}
	id := domain.OperationID(request.PathValue("operationID"))
	if _, err := server.operations.Read(request.Context(), httpboundary.Principal(request), id); err != nil {
		server.WriteError(w, request, err)
		return
	}
	sequence, limit, err := httpboundary.NumericPagination(request, 100, 500)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	steps, err := server.Responder.Store.ListOperationSteps(request.Context(), id, sequence, limit)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	next := ""
	if len(steps) == limit {
		next = strconv.FormatUint(steps[len(steps)-1].Sequence, 10)
	}
	if httpboundary.Principal(request).Role == domain.RoleUser {
		items := make([]serverProductOperationStep, len(steps))
		for index, step := range steps {
			items[index] = serverProductOperationStep{OperationID: step.OperationID,
				Sequence: step.Sequence, Phase: step.Phase, State: step.State,
				CreatedAt: step.CreatedAt}
		}
		httpboundary.WriteJSON(w, http.StatusOK, httpboundary.Page[serverProductOperationStep]{Items: items, NextCursor: next})
		return
	}
	httpboundary.WriteJSON(w, http.StatusOK, httpboundary.Page[domain.OperationStep]{Items: steps, NextCursor: next})
}

func cancelOperationRoute(r *routes.Blueprint, h *handler) {
	r.Post("/cancel", "", h.cancelOperationHandler,
		routing.Body[struct{}](),
		routing.JSON[httpresource.OperationView](200, 202),
		routing.Idempotency(),
	)
}

func (server *handler) cancelOperationHandler(w http.ResponseWriter, request *http.Request) {
	if err := httpboundary.RequireScope(request, "operations:write"); err != nil {
		server.WriteError(w, request, err)
		return
	}
	key, err := httpboundary.IdempotencyKey(request)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	var input map[string]any
	if err = httpboundary.DecodeJSON(request, &input); err != nil || len(input) != 0 {
		if err == nil {
			err = httpboundary.Error{Code: httpboundary.HTTPErrorValidationFailed, Message: "cancel accepts an empty object", Status: http.StatusBadRequest}
		}
		server.WriteError(w, request, err)
		return
	}
	operation, reused, err := server.operations.Cancel(request.Context(), httpboundary.Principal(request),
		domain.OperationID(request.PathValue("operationID")), key, httpboundary.RequestID(request.Context()))
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	status := http.StatusAccepted
	if reused {
		status = http.StatusOK
	}
	httpresource.WriteOperation(w, request, status, operation)
}

func retryOperationRoute(r *routes.Blueprint, h *handler) {
	r.Post("/retry", "", h.retryOperationHandler,
		routing.Body[struct{}](),
		routing.JSON[httpresource.OperationSubmission](200, 202),
		routing.Idempotency(),
	)
}

func (server *handler) retryOperationHandler(w http.ResponseWriter, request *http.Request) {
	if err := httpboundary.RequireScope(request, "operations:write"); err != nil {
		server.WriteError(w, request, err)
		return
	}
	key, err := httpboundary.IdempotencyKey(request)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	var input map[string]any
	if err := httpboundary.DecodeJSON(request, &input); err != nil || len(input) != 0 {
		if err == nil {
			err = httpboundary.Error{Code: httpboundary.HTTPErrorValidationFailed, Message: "retry accepts an empty object", Status: http.StatusBadRequest}
		}
		server.WriteError(w, request, err)
		return
	}
	operation, reused, err := server.operations.Retry(request.Context(), httpboundary.Principal(request),
		domain.OperationID(request.PathValue("operationID")), key, httpboundary.RequestID(request.Context()))
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	httpresource.WriteOperationSubmission(w, request, operation, reused)
}

func resolveOperationNotExecutedRoute(r *routes.Blueprint, h *handler) {
	r.Post("/resolve-not-executed", "", h.resolveOperationNotExecutedHandler,
		routing.Body[struct{}](),
		routing.JSON[httpresource.OperationSubmission](200),
		routing.Idempotency(),
	)
}

func (server *handler) resolveOperationNotExecutedHandler(w http.ResponseWriter, request *http.Request) {
	if err := httpboundary.RequireScope(request, "operations:write"); err != nil {
		server.WriteError(w, request, err)
		return
	}
	key, err := httpboundary.IdempotencyKey(request)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	var input map[string]any
	if err := httpboundary.DecodeJSON(request, &input); err != nil || len(input) != 0 {
		if err == nil {
			err = httpboundary.Error{Code: httpboundary.HTTPErrorValidationFailed, Message: "resolution accepts an empty object", Status: http.StatusBadRequest}
		}
		server.WriteError(w, request, err)
		return
	}
	operation, reused, err := server.operations.ResolveNotExecuted(request.Context(), httpboundary.Principal(request),
		domain.OperationID(request.PathValue("operationID")), key, httpboundary.RequestID(request.Context()))
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	httpresource.WriteOperationResult(w, request, http.StatusOK, operation, reused)
}

func resolveMigrationRoute(r *routes.Blueprint, h *handler) {
	r.Post("/resolve-migration", "", h.resolveMigrationHandler,
		routing.Body[migrationResolutionInput](),
		routing.JSON[httpresource.OperationSubmission](200, 202),
		routing.Idempotency(),
	)
}

func (server *handler) resolveMigrationHandler(w http.ResponseWriter, request *http.Request) {
	if err := httpboundary.RequireScope(request, "operations:write"); err != nil {
		server.WriteError(w, request, err)
		return
	}
	key, err := httpboundary.IdempotencyKey(request)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	var input migrationResolutionInput
	if err := httpboundary.DecodeJSON(request, &input); err != nil ||
		(input.Decision != domain.NativeMigrationKeepSource &&
			input.Decision != domain.NativeMigrationKeepDestination) {
		if err == nil {
			err = httpboundary.Error{Code: httpboundary.HTTPErrorValidationFailed,
				Message: "decision must be keep_source or keep_destination", Status: http.StatusBadRequest}
		}
		server.WriteError(w, request, err)
		return
	}
	operation, reused, err := server.operations.ResolveMigration(request.Context(), httpboundary.Principal(request),
		domain.OperationID(request.PathValue("operationID")), input.Decision, key, httpboundary.RequestID(request.Context()))
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	httpresource.WriteOperationSubmission(w, request, operation, reused)
}
