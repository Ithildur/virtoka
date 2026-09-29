package httpboundary

import (
	"encoding/json"
	"net/http"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/panel/store"
)

// AuditDenied persists a denied HTTP action with its request identity and actor.
func (server *Responder) AuditDenied(request *http.Request, action, resourceID string) {
	actor := domain.PrincipalRef{Kind: domain.PrincipalKindSystem, ID: "anonymous"}
	if authenticated := Principal(request); authenticated.ID != "" {
		actor = domain.PrincipalRef{Kind: authenticated.Kind, ID: authenticated.ID, Role: authenticated.Role}
	}
	if err := server.Store.Write(request.Context(), func(tx *store.PlatformTx) error {
		_, err := tx.AppendAudit(request.Context(), store.AuditCreate{
			RequestID: RequestID(request.Context()), Actor: actor, Action: action,
			Resource: domain.ResourceRef{Kind: domain.ResourceKindAuthentication, ID: resourceID},
			After:    json.RawMessage(`{"denied":true}`), Result: domain.AuditDenied,
		})
		return err
	}); err != nil {
		server.Logger.Error("persist denied-request audit",
			"request_id", RequestID(request.Context()), "action", action, "error", err)
	}
}
