package httpresource

import (
	"net/http"

	"github.com/Ithildur/virtoka/internal/panel/httpboundary"
)

// RequireNoticeManagement checks the scope and role required to manage notices.
func RequireNoticeManagement(request *http.Request, write bool) error {
	scope := "servers:read"
	if write {
		scope = "servers:write"
	}
	if err := httpboundary.RequireScope(request, scope); err != nil {
		return err
	}
	if write {
		return httpboundary.RequireRole(request, "administrator", "operator")
	}
	return httpboundary.RequireRole(request, "administrator", "operator", "support", "viewer")
}
