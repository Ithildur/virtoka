package servernotices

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
	serverNoticesRoute(r, h)
	return r
}
