package backups

import (
	"github.com/Ithildur/EiluneKit/http/routes"
	"github.com/Ithildur/virtoka/internal/panel/httpboundary"
)

type handler struct {
	*httpboundary.Responder
}

// Dependencies contains the capabilities used by the backup collection.
type Dependencies struct {
	Responder *httpboundary.Responder
}

// Routes declares management queries independent of an active Server.
func Routes(deps Dependencies) *routes.Blueprint {
	r := routes.NewBlueprint()
	h := &handler{Responder: deps.Responder}
	listRetainedBackupsRoute(r, h)
	return r
}
