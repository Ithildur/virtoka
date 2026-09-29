package firewallpolicieid

import (
	"github.com/Ithildur/EiluneKit/http/routes"
	"github.com/Ithildur/virtoka/internal/panel/control"
	"github.com/Ithildur/virtoka/internal/panel/httpboundary"
)

type handler struct {
	*httpboundary.Responder
	management *control.ManagementService
}

// Dependencies contains the capabilities used by this route subtree.
type Dependencies struct {
	Responder  *httpboundary.Responder
	Management *control.ManagementService
}

// Routes declares local endpoints and their immediate resource children.
func Routes(deps Dependencies) *routes.Blueprint {
	r := routes.NewBlueprint()
	h := &handler{
		management: deps.Management,
		Responder:  deps.Responder,
	}
	listFirewallPolicyRevisionsRoute(r, h)
	publishFirewallPolicyRevisionRoute(r, h)
	getFirewallPolicyRevisionRoute(r, h)
	getFirewallPolicyImpactRoute(r, h)
	rolloutFirewallPolicyRevisionRoute(r, h)
	return r
}
