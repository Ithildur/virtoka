package servers

import (
	"github.com/Ithildur/EiluneKit/http/routes"
	serveridroutes "github.com/Ithildur/virtoka/internal/panel/api/v1/servers/id"
	"github.com/Ithildur/virtoka/internal/panel/consolestate"
	"github.com/Ithildur/virtoka/internal/panel/control"
	"github.com/Ithildur/virtoka/internal/panel/httpboundary"
	"github.com/Ithildur/virtoka/internal/panel/httpresource"
)

type handler struct {
	*httpboundary.Responder
	management *control.ManagementService
}

// Dependencies contains the capabilities used by this route subtree.
type Dependencies struct {
	Access         *httpresource.Access
	Cookies        httpboundary.Cookies
	Responder      *httpboundary.Responder
	Configurations *control.ConfigurationService
	Console        *control.ConsoleService
	ConsoleLimiter *httpboundary.Limiter
	ConsoleTickets *consolestate.Registry
	Management     *control.ManagementService
	Servers        *control.ServerService
	Operations     *control.OperationService
}

// Routes declares local endpoints and their immediate resource children.
func Routes(deps Dependencies) *routes.Blueprint {
	r := routes.NewBlueprint()
	h := &handler{
		management: deps.Management,
		Responder:  deps.Responder,
	}
	listServersRoute(r, h)
	provisionServerRoute(r, h)
	preallocateServerRoute(r, h)
	r.Include("/{serverID}", serveridroutes.Routes(serveridroutes.Dependencies{
		Access:         deps.Access,
		Cookies:        deps.Cookies,
		Responder:      deps.Responder,
		Configurations: deps.Configurations,
		Console:        deps.Console,
		ConsoleLimiter: deps.ConsoleLimiter,
		ConsoleTickets: deps.ConsoleTickets,
		Management:     deps.Management,

		Servers:    deps.Servers,
		Operations: deps.Operations,
	}))
	return r
}
