package serverbatches

import (
	"github.com/Ithildur/EiluneKit/http/routes"
	serverbatcheidroutes "github.com/Ithildur/virtoka/internal/panel/api/v1/server_batches/id"
	"github.com/Ithildur/virtoka/internal/panel/control"
	"github.com/Ithildur/virtoka/internal/panel/httpboundary"
)

type handler struct {
	*httpboundary.Responder
}

// Dependencies contains the capabilities used by this route subtree.
type Dependencies struct {
	Responder *httpboundary.Responder
	Servers   *control.ServerService
}

// Routes declares local endpoints and their immediate resource children.
func Routes(deps Dependencies) *routes.Blueprint {
	r := routes.NewBlueprint()
	h := &handler{
		Responder: deps.Responder,
	}
	listBatchReinstallImagesRoute(r, h)
	r.Include("/{action}", serverbatcheidroutes.Routes(serverbatcheidroutes.Dependencies{
		Responder: deps.Responder,
		Servers:   deps.Servers,
	}))
	return r
}
