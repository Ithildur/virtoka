package ipgroups

import (
	"github.com/Ithildur/EiluneKit/http/routes"
	ipgroupidroutes "github.com/Ithildur/virtoka/internal/panel/api/v1/ip_groups/id"
	"github.com/Ithildur/virtoka/internal/panel/control"
	"github.com/Ithildur/virtoka/internal/panel/httpboundary"
	"github.com/Ithildur/virtoka/internal/panel/httpresource"
)

type handler struct {
	*httpresource.Access
	*httpboundary.Responder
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
		Access:    deps.Access,
		Responder: deps.Responder,
	}
	listIPGroupsRoute(r, h)
	r.Include("/{ipGroupID}", ipgroupidroutes.Routes(ipgroupidroutes.Dependencies{
		Access:     deps.Access,
		Responder:  deps.Responder,
		Management: deps.Management,
	}))
	return r
}
