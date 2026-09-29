package planrevisions

import (
	"github.com/Ithildur/EiluneKit/http/routes"
	planrevisionidroutes "github.com/Ithildur/virtoka/internal/panel/api/v1/plan_revisions/id"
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
	r.Include("/{revisionID}", planrevisionidroutes.Routes(planrevisionidroutes.Dependencies{
		Responder:  deps.Responder,
		Management: deps.Management,
	}))
	return r
}
