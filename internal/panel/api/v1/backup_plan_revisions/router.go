package backupplanrevisions

import (
	"github.com/Ithildur/EiluneKit/http/routes"
	backupplanrevisionidroutes "github.com/Ithildur/virtoka/internal/panel/api/v1/backup_plan_revisions/id"
	"github.com/Ithildur/virtoka/internal/panel/control"
	"github.com/Ithildur/virtoka/internal/panel/httpboundary"
)

// Dependencies contains the capabilities used by this route subtree.
type Dependencies struct {
	Responder  *httpboundary.Responder
	Management *control.ManagementService
}

// Routes declares local endpoints and their immediate resource children.
func Routes(deps Dependencies) *routes.Blueprint {
	r := routes.NewBlueprint()
	r.Include("/{revisionID}", backupplanrevisionidroutes.Routes(backupplanrevisionidroutes.Dependencies{
		Responder:  deps.Responder,
		Management: deps.Management,
	}))
	return r
}
