package volumes

import (
	"github.com/Ithildur/EiluneKit/http/routes"
	"github.com/Ithildur/virtoka/internal/panel/control"
	"github.com/Ithildur/virtoka/internal/panel/httpboundary"
	"github.com/Ithildur/virtoka/internal/panel/httpresource"
)

type handler struct {
	*httpresource.Access
	*httpboundary.Responder
	servers *control.ServerService
}

// Dependencies contains the capabilities used by this route subtree.
type Dependencies struct {
	Access    *httpresource.Access
	Responder *httpboundary.Responder
	Servers   *control.ServerService
}

// Routes declares local endpoints and their immediate resource children.
func Routes(deps Dependencies) *routes.Blueprint {
	r := routes.NewBlueprint()
	h := &handler{
		servers:   deps.Servers,
		Access:    deps.Access,
		Responder: deps.Responder,
	}
	listServerVolumesRoute(r, h)
	createServerVolumeRoute(r, h)
	growServerVolumeRoute(r, h)
	attachServerVolumeRoute(r, h)
	detachServerVolumeRoute(r, h)
	deleteServerVolumeRoute(r, h)
	return r
}
