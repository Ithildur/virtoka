package serverbatcheid

import (
	"encoding/json"
	"net/http"
	"uuid"

	"github.com/Ithildur/EiluneKit/http/routes"
	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/panel/control"
	"github.com/Ithildur/virtoka/internal/panel/httpboundary"
	"github.com/Ithildur/virtoka/internal/panel/httpresource"
	"github.com/Ithildur/virtoka/internal/panel/routing"
)

type serverBatchActionRequest struct {
	Items []serverBatchActionItem `json:"items"`
}

type serverBatchActionItem struct {
	ServerID       domain.ServerID `json:"server_id"`
	IdempotencyKey string          `json:"idempotency_key,omitempty"`
	ImageID        string          `json:"image_id,omitempty"`
	Timezone       string          `json:"timezone,omitempty"`
	FormatAllDisks bool            `json:"format_all_disks,omitzero"`
	Password       string          `json:"password,omitempty"`
}

type serverBatchActionResult struct {
	ServerID  domain.ServerID   `json:"server_id"`
	Operation *domain.Operation `json:"operation,omitzero"`
	Reused    bool              `json:"reused,omitzero"`
	ErrorCode string            `json:"error_code,omitempty"`
}

type serverProductBatchActionResult struct {
	ServerID  domain.ServerID                      `json:"server_id"`
	Operation *httpresource.ServerProductOperation `json:"operation,omitzero"`
	Reused    bool                                 `json:"reused,omitzero"`
	ErrorCode string                               `json:"error_code,omitempty"`
}

type submitServerBatchActionView struct {
	Items []serverBatchActionResult `json:"items"`
}

type submitServerBatchActionProductView struct {
	Items []serverProductBatchActionResult `json:"items"`
}

type submitServerBatchActionResponse = routing.Either[submitServerBatchActionProductView, submitServerBatchActionView]

func submitServerBatchActionRoute(r *routes.Blueprint, h *handler) {
	r.Post("", "", h.submitServerBatchActionHandler,
		routing.Body[serverBatchActionRequest](),
		routing.JSON[submitServerBatchActionResponse](207),
	)
}

func (server *handler) submitServerBatchActionHandler(w http.ResponseWriter, request *http.Request) {
	if err := httpboundary.RequireScope(request, "servers:write"); err != nil {
		server.WriteError(w, request, err)
		return
	}
	action, ok := httpresource.PublicServerAction(request.PathValue("action"))
	if !ok || action != domain.ActionServerStart && action != domain.ActionServerShutdown && action != domain.ActionServerReinstall {
		server.WriteError(w, request, httpboundary.Error{Code: httpboundary.HTTPErrorNotFound, Message: "batch action is not available", Status: http.StatusNotFound})
		return
	}
	var input serverBatchActionRequest
	if err := httpboundary.DecodeJSON(request, &input); err != nil {
		server.WriteError(w, request, err)
		return
	}
	if len(input.Items) == 0 || len(input.Items) > 50 {
		server.WriteError(w, request, httpboundary.Error{Code: httpboundary.HTTPErrorValidationFailed, Message: "batch must contain 1 to 50 Servers", Status: http.StatusBadRequest})
		return
	}
	seen := make(map[domain.ServerID]struct{}, len(input.Items))
	for _, item := range input.Items {
		if item.ServerID == "" || len(item.IdempotencyKey) > 256 {
			server.WriteError(w, request, httpboundary.Error{Code: httpboundary.HTTPErrorValidationFailed, Message: "each batch item requires a Server ID and an optional bounded idempotency key", Status: http.StatusBadRequest})
			return
		}
		if _, exists := seen[item.ServerID]; exists {
			server.WriteError(w, request, httpboundary.Error{Code: httpboundary.HTTPErrorValidationFailed, Message: "batch contains a duplicate Server", Status: http.StatusBadRequest})
			return
		}
		seen[item.ServerID] = struct{}{}
		if action == domain.ActionServerReinstall && item.ImageID == "" ||
			action != domain.ActionServerReinstall && (item.ImageID != "" || item.Timezone != "" || item.FormatAllDisks || item.Password != "") {
			server.WriteError(w, request, httpboundary.Error{Code: httpboundary.HTTPErrorValidationFailed, Message: "reinstall options are accepted only for reinstall", Status: http.StatusBadRequest})
			return
		}
	}
	results := make([]serverBatchActionResult, 0, len(input.Items))
	for index, item := range input.Items {
		if item.IdempotencyKey == "" {
			item.IdempotencyKey = uuid.New().String()
		}
		raw := json.RawMessage(`{}`)
		if action == domain.ActionServerReinstall {
			raw, _ = json.Marshal(domain.ReinstallServerIntent{
				ImageID:        item.ImageID,
				Timezone:       item.Timezone,
				FormatAllDisks: item.FormatAllDisks,
			})
		}
		operation, reused, err := server.servers.SubmitAction(request.Context(), httpboundary.Principal(request), control.ServerActionRequest{
			ServerID: item.ServerID, Action: action, Input: raw,
			ForceShutdown: action == domain.ActionServerShutdown &&
				(httpboundary.Principal(request).Role == domain.RoleAdministrator || httpboundary.Principal(request).Role == domain.RoleOperator),
			Password:       []byte(item.Password),
			IdempotencyKey: item.IdempotencyKey, RequestID: httpboundary.RequestID(request.Context()),
		})
		input.Items[index].Password = ""
		result := serverBatchActionResult{ServerID: item.ServerID, Reused: reused}
		if err != nil {
			result.ErrorCode = string(httpboundary.ClassifyError(err).Code)
		} else {
			result.Operation = &operation
		}
		results = append(results, result)
	}
	if httpboundary.Principal(request).Role == domain.RoleUser {
		views := make([]serverProductBatchActionResult, len(results))
		for index, result := range results {
			views[index] = serverProductBatchActionResult{ServerID: result.ServerID,
				Reused: result.Reused, ErrorCode: result.ErrorCode}
			if result.Operation != nil {
				operation := httpresource.ProductOperation(*result.Operation)
				views[index].Operation = &operation
			}
		}
		httpboundary.WriteJSON(w, http.StatusMultiStatus, submitServerBatchActionProductView{Items: views})
		return
	}
	httpboundary.WriteJSON(w, http.StatusMultiStatus, submitServerBatchActionView{Items: results})
}
