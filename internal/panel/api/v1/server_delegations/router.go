package serverdelegations

import (
	"github.com/Ithildur/EiluneKit/http/routes"
	serverdelegationidroutes "github.com/Ithildur/virtoka/internal/panel/api/v1/server_delegations/id"
	"github.com/Ithildur/virtoka/internal/panel/control"
	"github.com/Ithildur/virtoka/internal/panel/httpboundary"
)

// Dependencies contains the capabilities used by this route subtree.
type Dependencies struct {
	Responder  *httpboundary.Responder
	Management *control.ManagementService
}

// Routes declares local endpoints and their immediate resource children.
func Routes(deps Dependencies) *routes.Blueprint {
	r := routes.NewBlueprint()
	r.Include("/{delegationID}", serverdelegationidroutes.Routes(serverdelegationidroutes.Dependencies{
		Responder:  deps.Responder,
		Management: deps.Management,
	}))
	return r
}
