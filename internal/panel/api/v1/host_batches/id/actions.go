package hostbatcheid

import (
	"net/http"
	"strconv"

	"github.com/Ithildur/EiluneKit/http/routes"
	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/panel/control"
	"github.com/Ithildur/virtoka/internal/panel/httpboundary"
	"github.com/Ithildur/virtoka/internal/panel/httpresource"
	"github.com/Ithildur/virtoka/internal/panel/routing"
)

type hostBatchActionRequest struct {
	HostIDs []domain.HostID `json:"host_ids"`
}

type hostBatchActionResult struct {
	HostID    domain.HostID             `json:"host_id"`
	Host      *httpresource.HostSummary `json:"host,omitzero"`
	Reused    bool                      `json:"reused,omitzero"`
	ErrorCode string                    `json:"error_code,omitempty"`
}

type submitHostBatchActionView struct {
	Items []hostBatchActionResult `json:"items"`
}

func submitHostBatchActionRoute(r *routes.Blueprint, h *handler) {
	r.Post("", "", h.submitHostBatchActionHandler,
		routing.Body[hostBatchActionRequest](),
		routing.JSON[submitHostBatchActionView](207),
	)
}

func (server *handler) submitHostBatchActionHandler(w http.ResponseWriter, request *http.Request) {
	if err := httpboundary.RequireScope(request, "hosts:write"); err != nil {
		server.WriteError(w, request, err)
		return
	}
	if err := httpboundary.RequireRole(request, "administrator", "operator"); err != nil {
		server.WriteError(w, request, err)
		return
	}
	action := request.PathValue("action")
	if action != "enable" && action != "disable" && action != "enter-maintenance" && action != "exit-maintenance" {
		server.WriteError(w, request, httpboundary.Error{Code: httpboundary.HTTPErrorNotFound, Message: "batch action is not available", Status: http.StatusNotFound})
		return
	}
	var input hostBatchActionRequest
	if err := httpboundary.DecodeJSON(request, &input); err != nil {
		server.WriteError(w, request, err)
		return
	}
	if len(input.HostIDs) == 0 || len(input.HostIDs) > 50 {
		server.WriteError(w, request, httpboundary.Error{Code: httpboundary.HTTPErrorValidationFailed, Message: "batch must contain 1 to 50 Hosts", Status: http.StatusBadRequest})
		return
	}
	seen := make(map[domain.HostID]struct{}, len(input.HostIDs))
	for _, hostID := range input.HostIDs {
		if hostID <= 0 {
			server.WriteError(w, request, httpboundary.Error{Code: httpboundary.HTTPErrorValidationFailed, Message: "batch contains an invalid Host ID", Status: http.StatusBadRequest})
			return
		}
		if _, exists := seen[hostID]; exists {
			server.WriteError(w, request, httpboundary.Error{Code: httpboundary.HTTPErrorValidationFailed, Message: "batch contains a duplicate Host", Status: http.StatusBadRequest})
			return
		}
		seen[hostID] = struct{}{}
	}
	results := make([]hostBatchActionResult, 0, len(input.HostIDs))
	for _, hostID := range input.HostIDs {
		var host domain.Host
		var reused bool
		var err error
		if action == "enable" || action == "disable" {
			host, reused, err = server.management.ChangeHostEnabled(request.Context(), httpboundary.Principal(request), control.Command{
				Key:       "batch:" + httpboundary.RequestID(request.Context()) + ":" + strconv.FormatInt(int64(hostID), 10),
				RequestID: httpboundary.RequestID(request.Context()),
			}, hostID, control.HostEnabledChange{Enabled: action == "enable"})
		} else {
			host, err = server.enrollment.SetHostMaintenance(request.Context(), hostID,
				action == "enter-maintenance", httpresource.EnrollmentAudit(request))
		}
		result := hostBatchActionResult{HostID: hostID, Reused: reused}
		if err != nil {
			result.ErrorCode = string(httpboundary.ClassifyError(err).Code)
		} else {
			summary := server.HostSummary(host)
			result.Host = &summary
		}
		results = append(results, result)
	}
	httpboundary.WriteJSON(w, http.StatusMultiStatus, submitHostBatchActionView{Items: results})
}
