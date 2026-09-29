package hostbatcheid

import (
	"github.com/Ithildur/EiluneKit/http/routes"
	"github.com/Ithildur/virtoka/internal/panel/control"
	"github.com/Ithildur/virtoka/internal/panel/httpboundary"
	"github.com/Ithildur/virtoka/internal/panel/httpresource"
)

type handler struct {
	*httpresource.HostViews
	*httpboundary.Responder
	enrollment httpresource.HostEnroller
	management *control.ManagementService
}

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
	h := &handler{
		enrollment: deps.Enrollment,
		management: deps.Management,
		HostViews:  deps.HostViews,
		Responder:  deps.Responder,
	}
	submitHostBatchActionRoute(r, h)
	return r
}
