package operationid

import (
	"github.com/Ithildur/EiluneKit/http/routes"
	"github.com/Ithildur/virtoka/internal/panel/control"
	"github.com/Ithildur/virtoka/internal/panel/httpboundary"
)

type handler struct {
	*httpboundary.Responder
	operations *control.OperationService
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
		operations: deps.Operations,
		Responder:  deps.Responder,
	}
	getOperationRoute(r, h)
	listOperationStepsRoute(r, h)
	claimOperationSecretRoute(r, h)
	cancelOperationRoute(r, h)
	retryOperationRoute(r, h)
	reviewOperationRoute(r, h)
	resolveOperationNotExecutedRoute(r, h)
	inspectExecutionRoute(r, h)
	resolveDeletionRoute(r, h)
	retainVolumeRoute(r, h)
	resolveMigrationRoute(r, h)
	return r
}
