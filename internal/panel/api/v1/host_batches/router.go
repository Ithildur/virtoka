package hostbatches

import (
	"github.com/Ithildur/EiluneKit/http/routes"
	hostbatcheidroutes "github.com/Ithildur/virtoka/internal/panel/api/v1/host_batches/id"
	"github.com/Ithildur/virtoka/internal/panel/control"
	"github.com/Ithildur/virtoka/internal/panel/httpboundary"
	"github.com/Ithildur/virtoka/internal/panel/httpresource"
)

// Dependencies contains the capabilities used by this route subtree.
type Dependencies struct {
	HostViews  *httpresource.HostViews
	Responder  *httpboundary.Responder
	Enrollment httpresource.HostEnroller
	Management *control.ManagementService
}

// Routes declares local endpoints and their immediate resource children.
func Routes(deps Dependencies) *routes.Blueprint {
	r := routes.NewBlueprint()
	r.Include("/{action}", hostbatcheidroutes.Routes(hostbatcheidroutes.Dependencies{
		HostViews:  deps.HostViews,
		Responder:  deps.Responder,
		Enrollment: deps.Enrollment,
		Management: deps.Management,
	}))
	return r
}
