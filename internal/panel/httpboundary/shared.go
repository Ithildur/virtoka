package httpboundary

import (
	"context"
	"net/http"
	"strconv"
	"time"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/panel/control"
)

// CommandFromRequest combines the idempotency key with the trusted request identity.
func CommandFromRequest(request *http.Request) (control.Command, error) {
	key, err := IdempotencyKey(request)
	if err != nil {
		return control.Command{}, err
	}
	return control.Command{Key: key, RequestID: RequestID(request.Context())}, nil
}

// PositiveHostID parses a positive Host identifier with the API validation error contract.
func PositiveHostID(raw string) (domain.HostID, error) {
	id, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || id <= 0 {
		return 0, Error{Code: HTTPErrorValidationFailed, Message: "Host ID is invalid", Status: http.StatusBadRequest}
	}
	return domain.HostID(id), nil
}

// OwnerBoundary returns the owner restriction for a customer principal.
func OwnerBoundary(actor domain.AuthPrincipal) domain.UserID {
	if actor.Role != domain.RoleUser {
		return ""
	}
	if actor.Kind == domain.PrincipalKindAPIToken {
		return actor.OwnerScopeID
	}
	return domain.UserID(actor.ID)
}

// RequestTime returns the current UTC time for HTTP command and access checks.
func RequestTime() time.Time { return time.Now().UTC() }

// HasAction reports whether the advertised actions contain the requested action.
func HasAction(actions []domain.Action, target domain.Action) bool {
	for _, action := range actions {
		if action == target {
			return true
		}
	}
	return false
}

// RequestID returns the diagnostic identity attached by root middleware.
func RequestID(ctx context.Context) string {
	id, _ := ctx.Value(ContextKey(RequestIDKey)).(string)
	return id
}
