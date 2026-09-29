package users

import (
	"github.com/Ithildur/EiluneKit/http/routes"
	useridroutes "github.com/Ithildur/virtoka/internal/panel/api/v1/users/id"
	"github.com/Ithildur/virtoka/internal/panel/control"
	"github.com/Ithildur/virtoka/internal/panel/httpboundary"
	"github.com/Ithildur/virtoka/internal/panel/httpresource"
)

type handler struct {
	*httpboundary.Responder
	management *control.ManagementService
}

// Dependencies contains the capabilities used by this route subtree.
type Dependencies struct {
	MailPreferences *httpresource.MailPreferences
	Responder       *httpboundary.Responder
	Management      *control.ManagementService
	Notifications   *control.NotificationService
}

// Routes declares local endpoints and their immediate resource children.
func Routes(deps Dependencies) *routes.Blueprint {
	r := routes.NewBlueprint()
	h := &handler{
		management: deps.Management,
		Responder:  deps.Responder,
	}
	listUsersRoute(r, h)
	createUserRoute(r, h)
	changeUsersLifecycleRoute(r, h)
	r.Include("/{userID}", useridroutes.Routes(useridroutes.Dependencies{
		MailPreferences: deps.MailPreferences,
		Responder:       deps.Responder,
		Management:      deps.Management,
		Notifications:   deps.Notifications,
	}))
	return r
}
