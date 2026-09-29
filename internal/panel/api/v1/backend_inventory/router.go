package backendinventory

import (
	"github.com/Ithildur/EiluneKit/http/routes"
	backendinventoryidroutes "github.com/Ithildur/virtoka/internal/panel/api/v1/backend_inventory/id"
	"github.com/Ithildur/virtoka/internal/panel/control"
	"github.com/Ithildur/virtoka/internal/panel/httpboundary"
)

// Dependencies contains the capabilities used by this route subtree.
type Dependencies struct {
	Responder *httpboundary.Responder
	Importer  *control.ImportService
}

// Routes declares local endpoints and their immediate resource children.
func Routes(deps Dependencies) *routes.Blueprint {
	r := routes.NewBlueprint()
	r.Include("/{inventoryID}", backendinventoryidroutes.Routes(backendinventoryidroutes.Dependencies{
		Responder: deps.Responder,
		Importer:  deps.Importer,
	}))
	return r
}
