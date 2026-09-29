package notifications

import (
	"github.com/Ithildur/EiluneKit/http/routes"
	"github.com/Ithildur/virtoka/internal/panel/control"
	"github.com/Ithildur/virtoka/internal/panel/httpboundary"
)

type handler struct {
	*httpboundary.Responder
	notifications *control.NotificationService
}

// Dependencies contains the capabilities used by this route subtree.
type Dependencies struct {
	Responder     *httpboundary.Responder
	Notifications *control.NotificationService
}

// Routes declares local endpoints and their immediate resource children.
func Routes(deps Dependencies) *routes.Blueprint {
	r := routes.NewBlueprint()
	h := &handler{
		notifications: deps.Notifications,
		Responder:     deps.Responder,
	}
	listWebhooksRoute(r, h)
	createWebhookRoute(r, h)
	setWebhookStateRoute(r, h)
	getMailSettingsRoute(r, h)
	setMailSettingsRoute(r, h)
	listMailTemplatesRoute(r, h)
	setMailTemplateRoute(r, h)
	resetMailTemplateRoute(r, h)
	return r
}
