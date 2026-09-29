package remoteconsole

import (
	"github.com/Ithildur/EiluneKit/http/routes"
	"github.com/Ithildur/virtoka/internal/panel/consolestate"
	"github.com/Ithildur/virtoka/internal/panel/control"
	"github.com/Ithildur/virtoka/internal/panel/httpboundary"
)

// Dependencies shares the existing console service, capacity and rate limits.
type Dependencies struct {
	Responder *httpboundary.Responder
	Console   *control.ConsoleService
	Tickets   *consolestate.Registry
	Limiter   *httpboundary.Limiter
}

// Routes exposes the Native RFB relay without browser-session authentication.
// The backend VNC server authenticates each external connection.
func Routes(deps Dependencies) *routes.Blueprint {
	r := routes.NewBlueprint(routes.DefaultAuth(routes.AuthPublic))
	h := &handler{Dependencies: deps}
	serveRemoteConsoleRoute(r, h)
	return r
}

type handler struct{ Dependencies }
