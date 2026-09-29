package storagelocations

import (
	"github.com/Ithildur/EiluneKit/http/routes"
	"github.com/Ithildur/virtoka/internal/panel/control"
	"github.com/Ithildur/virtoka/internal/panel/httpboundary"
	"github.com/Ithildur/virtoka/internal/panel/httpresource"
)

type handler struct {
	*httpresource.Access
	*httpboundary.Responder
	hosts      httpresource.HostRefresher
	management *control.ManagementService
}

// Dependencies contains the capabilities used by this route subtree.
type Dependencies struct {
	Access     *httpresource.Access
	Responder  *httpboundary.Responder
	Hosts      httpresource.HostRefresher
	Management *control.ManagementService
}

// Routes declares local endpoints and their immediate resource children.
func Routes(deps Dependencies) *routes.Blueprint {
	r := routes.NewBlueprint()
	h := &handler{
		hosts:      deps.Hosts,
		management: deps.Management,
		Access:     deps.Access,
		Responder:  deps.Responder,
	}
	listStorageLocationsRoute(r, h)
	createStorageLocationRoute(r, h)
	return r
}
