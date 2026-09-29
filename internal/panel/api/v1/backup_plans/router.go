package backupplans

import (
	"github.com/Ithildur/EiluneKit/http/routes"
	backupplanidroutes "github.com/Ithildur/virtoka/internal/panel/api/v1/backup_plans/id"
	"github.com/Ithildur/virtoka/internal/panel/control"
	"github.com/Ithildur/virtoka/internal/panel/httpboundary"
)

type handler struct {
	*httpboundary.Responder
	management *control.ManagementService
}

// Dependencies contains the capabilities used by this route subtree.
type Dependencies struct {
	Responder  *httpboundary.Responder
	Management *control.ManagementService
}

// Routes declares local endpoints and their immediate resource children.
func Routes(deps Dependencies) *routes.Blueprint {
	r := routes.NewBlueprint()
	h := &handler{
		management: deps.Management,
		Responder:  deps.Responder,
	}
	listBackupPlansRoute(r, h)
	createBackupPlanRoute(r, h)
	r.Include("/{planID}", backupplanidroutes.Routes(backupplanidroutes.Dependencies{
		Responder:  deps.Responder,
		Management: deps.Management,
	}))
	return r
}
