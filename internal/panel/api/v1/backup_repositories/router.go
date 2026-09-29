package backuprepositories

import (
	"github.com/Ithildur/EiluneKit/http/routes"
	backuprepositorieidroutes "github.com/Ithildur/virtoka/internal/panel/api/v1/backup_repositories/id"
	"github.com/Ithildur/virtoka/internal/panel/control"
	"github.com/Ithildur/virtoka/internal/panel/httpboundary"
	"github.com/Ithildur/virtoka/internal/panel/httpresource"
)

type handler struct {
	*httpresource.Access
	*httpboundary.Responder
	management *control.ManagementService
}

// Dependencies contains the capabilities used by this route subtree.
type Dependencies struct {
	Access     *httpresource.Access
	Responder  *httpboundary.Responder
	Management *control.ManagementService
}

// Routes declares local endpoints and their immediate resource children.
func Routes(deps Dependencies) *routes.Blueprint {
	r := routes.NewBlueprint()
	h := &handler{
		management: deps.Management,
		Access:     deps.Access,
		Responder:  deps.Responder,
	}
	listBackupRepositoriesRoute(r, h)
	createBackupRepositoryRoute(r, h)
	r.Include("/{repositoryID}", backuprepositorieidroutes.Routes(backuprepositorieidroutes.Dependencies{
		Access:     deps.Access,
		Responder:  deps.Responder,
		Management: deps.Management,
	}))
	return r
}
