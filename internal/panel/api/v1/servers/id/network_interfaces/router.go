package networkinterfaces

import (
	"github.com/Ithildur/EiluneKit/http/routes"
	"github.com/Ithildur/virtoka/internal/panel/control"
	"github.com/Ithildur/virtoka/internal/panel/httpboundary"
	"github.com/Ithildur/virtoka/internal/panel/httpresource"
)

type handler struct {
	*httpresource.Access
	*httpboundary.Responder
	servers        *control.ServerService
	configurations *control.ConfigurationService
}

// Dependencies contains the capabilities used by this route subtree.
type Dependencies struct {
	Access         *httpresource.Access
	Responder      *httpboundary.Responder
	Servers        *control.ServerService
	Configurations *control.ConfigurationService
}

// Routes declares local endpoints and their immediate resource children.
func Routes(deps Dependencies) *routes.Blueprint {
	r := routes.NewBlueprint()
	h := &handler{
		servers:        deps.Servers,
		configurations: deps.Configurations,
		Access:         deps.Access,
		Responder:      deps.Responder,
	}
	listServerNICsRoute(r, h)
	listServerNICAddressesRoute(r, h)
	tenantFirewallRoutes(r, h)
	firewallStatusRoute(r, h)
	createServerNICRoute(r, h)
	updateServerNICRoute(r, h)
	readdressServerNICRoute(r, h)
	deleteServerNICAddressRoute(r, h)
	deleteServerNICIPv4BlockRoute(r, h)
	deleteServerNICRoute(r, h)
	return r
}
