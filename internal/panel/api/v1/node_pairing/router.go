package nodepairing

import (
	"context"
	"time"

	"github.com/Ithildur/EiluneKit/http/routes"
	"github.com/Ithildur/virtoka/internal/panel/httpboundary"
	"github.com/Ithildur/virtoka/internal/panel/httpresource"
)

type handler struct {
	*httpresource.HostViews
	*httpboundary.Responder
	enrollment     httpresource.HostEnroller
	pairingLimiter *httpboundary.Limiter
	readyCheck     func(context.Context) error
}

// Dependencies contains the capabilities used by this route subtree.
type Dependencies struct {
	HostViews  *httpresource.HostViews
	Responder  *httpboundary.Responder
	Enrollment httpresource.HostEnroller
	ReadyCheck func(context.Context) error
}

// Routes declares local endpoints and their immediate resource children.
func Routes(deps Dependencies) *routes.Blueprint {
	r := routes.NewBlueprint(routes.DefaultAuth(routes.AuthPublic))
	h := &handler{
		enrollment:     deps.Enrollment,
		pairingLimiter: httpboundary.NewLimiter(20, 5*time.Minute, 4096),
		readyCheck:     deps.ReadyCheck,
		HostViews:      deps.HostViews,
		Responder:      deps.Responder,
	}
	pairNodeIdentityRoute(r, h)
	completeNodePairingRoute(r, h)
	return r
}
