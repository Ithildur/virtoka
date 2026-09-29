package system

import (
	"github.com/Ithildur/EiluneKit/http/routes"
	"github.com/Ithildur/virtoka/internal/panel/httpboundary"
	"github.com/Ithildur/virtoka/internal/panel/update"
)

type handler struct {
	*httpboundary.Responder
	credentialKeyPath string
	panelUpdates      *update.Controller
}

// Dependencies contains the capabilities used by this route subtree.
type Dependencies struct {
	Responder         *httpboundary.Responder
	CredentialKeyPath string
	PanelUpdates      *update.Controller
}

// Routes declares local endpoints and their immediate resource children.
func Routes(deps Dependencies) *routes.Blueprint {
	r := routes.NewBlueprint()
	h := &handler{
		credentialKeyPath: deps.CredentialKeyPath,
		panelUpdates:      deps.PanelUpdates,
		Responder:         deps.Responder,
	}
	listAuditRoute(r, h)
	rotateCredentialKeyRoute(r, h)
	rotateReleaseTrustRoute(r, h)
	getPanelUpdateRoute(r, h)
	startPanelUpdateRoute(r, h)
	recoverPanelUpdateRoute(r, h)
	retryNodeUpdateRoute(r, h)
	settingsRoute(r, h)
	statusRoute(r, h)
	appearanceRoute(r, h)
	updateSettingRoute(r, h)
	updateVirtualizationSettingsRoute(r, h)
	return r
}
