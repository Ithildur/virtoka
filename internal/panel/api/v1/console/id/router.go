package consoleid

import (
	"github.com/Ithildur/EiluneKit/http/routes"
	"github.com/Ithildur/virtoka/internal/panel/consolestate"
	"github.com/Ithildur/virtoka/internal/panel/control"
	"github.com/Ithildur/virtoka/internal/panel/httpboundary"
)

type handler struct {
	httpboundary.Cookies
	*httpboundary.Responder
	console        *control.ConsoleService
	consoleLimiter *httpboundary.Limiter
	consoleTickets *consolestate.Registry
	origin         string
}

// Dependencies contains the capabilities used by this route subtree.
type Dependencies struct {
	Cookies        httpboundary.Cookies
	Responder      *httpboundary.Responder
	Console        *control.ConsoleService
	ConsoleLimiter *httpboundary.Limiter
	ConsoleTickets *consolestate.Registry
	Origin         string
}

// Routes declares local endpoints and their immediate resource children.
func Routes(deps Dependencies) *routes.Blueprint {
	r := routes.NewBlueprint()
	h := &handler{
		console:        deps.Console,
		consoleLimiter: deps.ConsoleLimiter,
		consoleTickets: deps.ConsoleTickets,
		origin:         deps.Origin,

		Cookies:   deps.Cookies,
		Responder: deps.Responder,
	}
	serveConsoleRoute(r, h)
	return r
}
