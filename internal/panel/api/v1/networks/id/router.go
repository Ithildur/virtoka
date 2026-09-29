package networkid

import (
	"github.com/Ithildur/EiluneKit/http/routes"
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
	getNetworkRoute(r, h)
	addNetworkPrefixRoute(r, h)
	getNetworkPrefixRoute(r, h)
	shareNetworkPrefixRoute(r, h)
	deleteNetworkPrefixRoute(r, h)
	addNetworkDelegationRoute(r, h)
	addNetworkIPRangeRoute(r, h)
	reserveNetworkIPRangeRoute(r, h)
	releaseNetworkIPReservationRoute(r, h)
	bindNetworkHostRoute(r, h)
	unbindNetworkHostRoute(r, h)
	return r
}
