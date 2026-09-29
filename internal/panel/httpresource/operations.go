package httpresource

import (
	"encoding/json"
	"net/http"
	"time"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/panel/httpboundary"
)

// ServerProductOperation contains the customer-visible projection of a Server operation.
type ServerProductOperation struct {
	ID            domain.OperationID            `json:"id"`
	Type          domain.OperationType          `json:"type"`
	State         domain.OperationState         `json:"state"`
	Attention     string                        `json:"attention,omitempty"`
	Phase         string                        `json:"phase"`
	RetryOf       domain.OperationID            `json:"retry_of,omitempty"`
	ServerID      domain.ServerID               `json:"server_id,omitempty"`
	ErrorCode     string                        `json:"error_code,omitempty"`
	SecretPurpose domain.OperationSecretPurpose `json:"secret_purpose,omitempty"`
	CreatedAt     time.Time                     `json:"created_at"`
	StartedAt     *time.Time                    `json:"started_at,omitempty"`
	FinishedAt    *time.Time                    `json:"finished_at,omitempty"`
}

// PublicServerAction maps an internal operation type to its customer action.
func PublicServerAction(raw string) (domain.Action, bool) {
	switch raw {
	case "start":
		return domain.ActionServerStart, true
	case "suspend":
		return domain.ActionServerSuspend, true
	case "unsuspend":
		return domain.ActionServerUnsuspend, true
	case "shutdown":
		return domain.ActionServerShutdown, true
	case "power-off":
		return domain.ActionServerPowerOff, true
	case "reboot":
		return domain.ActionServerReboot, true
	case "reinstall":
		return domain.ActionServerReinstall, true
	case "rescue-enter":
		return domain.ActionServerRescueEnter, true
	case "rescue-exit":
		return domain.ActionServerRescueExit, true
	case "migrate":
		return domain.ActionServerMigrate, true
	case "destroy":
		return domain.ActionServerDestroy, true
	default:
		return "", false
	}
}

// ProductOperation projects an operation without provider execution details.
func ProductOperation(operation domain.Operation) ServerProductOperation {
	view := ServerProductOperation{ID: operation.ID, Type: operation.Type,
		State: operation.State, Attention: operation.Attention, Phase: operation.Phase, RetryOf: operation.RetryOf,
		ErrorCode: operation.ErrorCode, CreatedAt: operation.CreatedAt,
		StartedAt: operation.StartedAt, FinishedAt: operation.FinishedAt}
	for _, resource := range operation.Resources {
		if resource.Kind == domain.ResourceKindServer {
			if view.ServerID != "" {
				view.ServerID = ""
				break
			}
			view.ServerID = domain.ServerID(resource.ID)
		}
	}
	switch operation.Type {
	case domain.OperationTypeServerProvision, domain.OperationTypeServerReinstall:
		var input struct {
			InitialCredential json.RawMessage `json:"initial_credential"`
		}
		if json.Unmarshal(operation.Input, &input) == nil && len(input.InitialCredential) != 0 &&
			string(input.InitialCredential) != "null" {
			view.SecretPurpose = domain.OperationSecretInitialCredential
		}
	case domain.OperationTypeServerRescueEnter:
		view.SecretPurpose = domain.OperationSecretRescueCredential
	}
	return view
}

// WriteOperation writes the operation projection allowed for the request principal.
func WriteOperation(w http.ResponseWriter, request *http.Request, status int, operation domain.Operation) {
	if httpboundary.Principal(request).Role == domain.RoleUser {
		httpboundary.WriteJSON(w, status, ProductOperation(operation))
		return
	}
	httpboundary.WriteJSON(w, status, operation)
}
