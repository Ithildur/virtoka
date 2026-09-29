package console

import (
	"github.com/Ithildur/EiluneKit/http/routes"
	consoleidroutes "github.com/Ithildur/virtoka/internal/panel/api/v1/console/id"
	"github.com/Ithildur/virtoka/internal/panel/consolestate"
	"github.com/Ithildur/virtoka/internal/panel/control"
	"github.com/Ithildur/virtoka/internal/panel/httpboundary"
)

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
	r.Include("/{consoleID}", consoleidroutes.Routes(consoleidroutes.Dependencies{
		Cookies:        deps.Cookies,
		Responder:      deps.Responder,
		Console:        deps.Console,
		ConsoleLimiter: deps.ConsoleLimiter,
		ConsoleTickets: deps.ConsoleTickets,
		Origin:         deps.Origin,
	}))
	return r
}
