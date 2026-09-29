package routing

import (
	"net/http"

	"github.com/Ithildur/EiluneKit/http/routes"
)

type maintenanceHandler struct{ http.Handler }

// DuringMaintenance declares a control endpoint that remains available while
// business writes are closed. Authentication and endpoint authorization remain required.
func DuringMaintenance() routes.RouteOption {
	return func(route *routes.Route) {
		route.Handler = maintenanceHandler{route.Handler}
	}
}

// RequiresReadiness reports the business-write policy declared by a route.
func RequiresReadiness(route routes.Route) bool {
	switch route.Method {
	case http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete:
		_, maintenance := route.Handler.(maintenanceHandler)
		return !maintenance
	default:
		return false
	}
}
