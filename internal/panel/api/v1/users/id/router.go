package userid

import (
	"github.com/Ithildur/EiluneKit/http/routes"
	"github.com/Ithildur/virtoka/internal/panel/control"
	"github.com/Ithildur/virtoka/internal/panel/httpboundary"
	"github.com/Ithildur/virtoka/internal/panel/httpresource"
)

type handler struct {
	*httpresource.MailPreferences
	*httpboundary.Responder
	management    *control.ManagementService
	notifications *control.NotificationService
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
		management:      deps.Management,
		notifications:   deps.Notifications,
		MailPreferences: deps.MailPreferences,
		Responder:       deps.Responder,
	}
	getUserRoute(r, h)
	listUserGroupsRoute(r, h)
	changeUserProfileRoute(r, h)
	resetUserPasswordRoute(r, h)
	getUserMFARoute(r, h)
	replaceUserRecoveryCodesRoute(r, h)
	changeUserRoleRoute(r, h)
	changeUserLifecycleRoute(r, h)
	getUserMailPreferenceRoute(r, h)
	setUserMailPreferenceRoute(r, h)
	return r
}
