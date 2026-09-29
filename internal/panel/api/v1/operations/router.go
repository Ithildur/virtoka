package operations

import (
	"github.com/Ithildur/EiluneKit/http/routes"
	operationidroutes "github.com/Ithildur/virtoka/internal/panel/api/v1/operations/id"
	"github.com/Ithildur/virtoka/internal/panel/control"
	"github.com/Ithildur/virtoka/internal/panel/httpboundary"
)

type handler struct {
	*httpboundary.Responder
}

// Dependencies contains the capabilities used by this route subtree.
type Dependencies struct {
	Responder  *httpboundary.Responder
	Operations *control.OperationService
}

// Routes declares local endpoints and their immediate resource children.
func Routes(deps Dependencies) *routes.Blueprint {
	r := routes.NewBlueprint()
	h := &handler{
		Responder: deps.Responder,
	}
	listOperationsRoute(r, h)
	r.Include("/{operationID}", operationidroutes.Routes(operationidroutes.Dependencies{
		Responder:  deps.Responder,
		Operations: deps.Operations,
	}))
	return r
}
