package httpresource

import (
	"net/http"

	"github.com/Ithildur/virtoka/internal/panel/httpboundary"
)

// RequireNetworkPolicyRead checks access to management-wide network policies.
func RequireNetworkPolicyRead(request *http.Request) error {
	if err := httpboundary.RequireScope(request, "settings:read"); err != nil {
		return err
	}
	return httpboundary.RequireRole(request, "administrator", "operator", "support", "viewer")
}
