package imagesubscriptions

import (
	"github.com/Ithildur/EiluneKit/http/routes"
	"github.com/Ithildur/virtoka/internal/panel/httpboundary"
	"github.com/Ithildur/virtoka/internal/panel/imagecatalog"
)

type handler struct {
	*httpboundary.Responder
	imageCatalog *imagecatalog.Worker
}

// Dependencies contains the capabilities used by this route subtree.
type Dependencies struct {
	Responder    *httpboundary.Responder
	ImageCatalog *imagecatalog.Worker
}

// Routes declares local endpoints and their immediate resource children.
func Routes(deps Dependencies) *routes.Blueprint {
	r := routes.NewBlueprint()
	h := &handler{
		imageCatalog: deps.ImageCatalog,
		Responder:    deps.Responder,
	}
	listRoute(r, h)
	importRoute(r, h)
	syncRoute(r, h)
	enabledRoute(r, h)
	return r
}
