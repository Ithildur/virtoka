package backups

import (
	"github.com/Ithildur/EiluneKit/http/routes"
	"github.com/Ithildur/virtoka/internal/panel/control"
	"github.com/Ithildur/virtoka/internal/panel/httpboundary"
	"github.com/Ithildur/virtoka/internal/panel/httpresource"
)

type handler struct {
	*httpresource.Access
	*httpboundary.Responder
	configurations *control.ConfigurationService
	servers        *control.ServerService
}

// Dependencies contains the capabilities used by this route subtree.
type Dependencies struct {
	Access         *httpresource.Access
	Responder      *httpboundary.Responder
	Configurations *control.ConfigurationService
	Servers        *control.ServerService
}

// Routes declares local endpoints and their immediate resource children.
func Routes(deps Dependencies) *routes.Blueprint {
	r := routes.NewBlueprint()
	h := &handler{
		configurations: deps.Configurations,
		servers:        deps.Servers,
		Access:         deps.Access,
		Responder:      deps.Responder,
	}
	listServerBackupsRoute(r, h)
	createServerBackupRoute(r, h)
	deleteServerBackupRoute(r, h)
	planServerBackupRestoreRoute(r, h)
	restoreServerBackupRoute(r, h)
	return r
}
