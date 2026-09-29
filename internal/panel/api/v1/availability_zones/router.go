package availabilityzones

import (
	"github.com/Ithildur/EiluneKit/http/routes"
	availabilityzoneidroutes "github.com/Ithildur/virtoka/internal/panel/api/v1/availability_zones/id"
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
	listAvailabilityZonesRoute(r, h)
	createAvailabilityZoneRoute(r, h)
	r.Include("/{zoneID}", availabilityzoneidroutes.Routes(availabilityzoneidroutes.Dependencies{
		Responder:  deps.Responder,
		Management: deps.Management,
	}))
	return r
}
