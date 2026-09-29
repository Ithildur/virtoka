package health

import (
	"context"

	"github.com/Ithildur/EiluneKit/http/routes"
	"github.com/Ithildur/virtoka/internal/panel/httpboundary"
)

type handler struct {
	*httpboundary.Responder
	readyCheck func(context.Context) error
}

// Dependencies contains the capabilities used by this route subtree.
type Dependencies struct {
	Responder  *httpboundary.Responder
	ReadyCheck func(context.Context) error
}

// Routes declares local endpoints and their immediate resource children.
func Routes(deps Dependencies) *routes.Blueprint {
	r := routes.NewBlueprint(routes.DefaultAuth(routes.AuthPublic))
	h := &handler{
		readyCheck: deps.ReadyCheck,
		Responder:  deps.Responder,
	}
	liveRoute(r, h)
	readyRoute(r, h)
	return r
}
