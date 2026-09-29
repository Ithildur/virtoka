package options

import (
	"github.com/Ithildur/EiluneKit/http/routes"
	"github.com/Ithildur/virtoka/internal/panel/httpboundary"
)

type handler struct {
	*httpboundary.Responder
}

// Dependencies contains the capabilities used by this route subtree.
type Dependencies struct {
	Responder *httpboundary.Responder
}

// Routes declares local endpoints and their immediate resource children.
func Routes(deps Dependencies) *routes.Blueprint {
	r := routes.NewBlueprint()
	h := &handler{
		Responder: deps.Responder,
	}
	installResourcesRoute(r, h)
	installImagesRoute(r, h)
	listBackupPlanRevisionOptionsRoute(r, h)
	listPlanRevisionOptionsRoute(r, h)
	listProfileRevisionOptionsRoute(r, h)
	listProfileStorageOptionsRoute(r, h)
	getProfileResourceOptionsRoute(r, h)
	listServerOptionsRoute(r, h)
	listUserOptionsRoute(r, h)
	listUserSSHKeyOptionsRoute(r, h)
	return r
}
