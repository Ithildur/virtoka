package backendinventoryid

import (
	"github.com/Ithildur/EiluneKit/http/routes"
	"github.com/Ithildur/virtoka/internal/panel/control"
	"github.com/Ithildur/virtoka/internal/panel/httpboundary"
)

type handler struct {
	*httpboundary.Responder
	importer *control.ImportService
}

// Dependencies contains the capabilities used by this route subtree.
type Dependencies struct {
	Responder *httpboundary.Responder
	Importer  *control.ImportService
}

// Routes declares local endpoints and their immediate resource children.
func Routes(deps Dependencies) *routes.Blueprint {
	r := routes.NewBlueprint()
	h := &handler{
		importer:  deps.Importer,
		Responder: deps.Responder,
	}
	previewPVEImportRoute(r, h)
	importPVEServerRoute(r, h)
	return r
}
