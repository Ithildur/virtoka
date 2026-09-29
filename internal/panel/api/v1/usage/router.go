package usage

import (
	"github.com/Ithildur/EiluneKit/http/routes"
	"github.com/Ithildur/virtoka/internal/panel/httpboundary"
	"github.com/Ithildur/virtoka/internal/panel/httpresource"
)

type handler struct {
	*httpresource.Access
	*httpboundary.Responder
}

// Dependencies contains the capabilities used by this route subtree.
type Dependencies struct {
	Access    *httpresource.Access
	Responder *httpboundary.Responder
}

// Routes declares local endpoints and their immediate resource children.
func Routes(deps Dependencies) *routes.Blueprint {
	r := routes.NewBlueprint()
	h := &handler{
		Access:    deps.Access,
		Responder: deps.Responder,
	}
	listUsageCyclesRoute(r, h)
	listHostUsageRoute(r, h)
	getUsageCycleRoute(r, h)
	exportUsageCycleRoute(r, h)
	getUsageEvidenceRoute(r, h)
	exportUsageEvidenceRoute(r, h)
	return r
}
