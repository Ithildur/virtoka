package catalogimageid

import (
	"github.com/Ithildur/EiluneKit/http/routes"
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
	getCatalogImageRoute(r, h)
	changeCatalogImageEnabledRoute(r, h)
	deleteCatalogImageRoute(r, h)
	listCatalogImageRevisionsRoute(r, h)
	getCatalogImageRevisionRoute(r, h)
	importCatalogImageRoute(r, h)
	return r
}
