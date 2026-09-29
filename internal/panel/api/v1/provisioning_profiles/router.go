package provisioningprofiles

import (
	"github.com/Ithildur/EiluneKit/http/routes"
	provisioningprofileidroutes "github.com/Ithildur/virtoka/internal/panel/api/v1/provisioning_profiles/id"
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
	listProfilesRoute(r, h)
	createProfileRoute(r, h)
	r.Include("/{profileID}", provisioningprofileidroutes.Routes(provisioningprofileidroutes.Dependencies{
		Responder:  deps.Responder,
		Management: deps.Management,
	}))
	return r
}
