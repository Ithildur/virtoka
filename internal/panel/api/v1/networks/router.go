package networks

import (
	"github.com/Ithildur/EiluneKit/http/routes"
	networkidroutes "github.com/Ithildur/virtoka/internal/panel/api/v1/networks/id"
	"github.com/Ithildur/virtoka/internal/panel/control"
	"github.com/Ithildur/virtoka/internal/panel/httpboundary"
	"github.com/Ithildur/virtoka/internal/panel/httpresource"
)

type handler struct {
	*httpresource.Access
	*httpboundary.Responder
	management *control.ManagementService
}

// Dependencies contains the capabilities used by this route subtree.
type Dependencies struct {
	Access     *httpresource.Access
	Responder  *httpboundary.Responder
	Management *control.ManagementService
}

// Routes declares local endpoints and their immediate resource children.
func Routes(deps Dependencies) *routes.Blueprint {
	r := routes.NewBlueprint()
	h := &handler{
		management: deps.Management,
		Access:     deps.Access,
		Responder:  deps.Responder,
	}
	listEmergencyNetworkBlocksRoute(r, h)
	createEmergencyNetworkBlockRoute(r, h)
	getEmergencyNetworkBlockRoute(r, h)
	approveEmergencyNetworkBlockRoute(r, h)
	revokeEmergencyNetworkBlockRoute(r, h)
	listNetworksRoute(r, h)
	createNetworkRoute(r, h)
	r.Include("/{networkID}", networkidroutes.Routes(networkidroutes.Dependencies{
		Access:     deps.Access,
		Responder:  deps.Responder,
		Management: deps.Management,
	}))
	return r
}
