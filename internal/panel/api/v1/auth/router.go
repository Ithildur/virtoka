package auth

import (
	"time"

	"github.com/Ithildur/EiluneKit/http/routes"
	platformauth "github.com/Ithildur/virtoka/internal/panel/auth"
	"github.com/Ithildur/virtoka/internal/panel/control"
	"github.com/Ithildur/virtoka/internal/panel/httpboundary"
	"github.com/Ithildur/virtoka/internal/panel/httpresource"
)

type handler struct {
	httpboundary.Cookies
	*httpresource.MailPreferences
	*httpboundary.Responder
	auth            *platformauth.Service
	loginLimiter    *httpboundary.Limiter
	mfaLimiter      *httpboundary.Limiter
	notifications   *control.NotificationService
	origin          string
	recoveryLimiter *httpboundary.Limiter
	tokenLimiter    *httpboundary.Limiter
}

// Dependencies contains the capabilities used by this route subtree.
type Dependencies struct {
	Cookies         httpboundary.Cookies
	MailPreferences *httpresource.MailPreferences
	Responder       *httpboundary.Responder
	Auth            *platformauth.Service
	Notifications   *control.NotificationService
	Origin          string
}

// Routes declares local endpoints and their immediate resource children.
func Routes(deps Dependencies) *routes.Blueprint {
	r := routes.NewBlueprint()
	h := &handler{
		auth:            deps.Auth,
		loginLimiter:    httpboundary.NewLimiter(6, 5*time.Minute, 4096),
		mfaLimiter:      httpboundary.NewLimiter(10, 5*time.Minute, 4096),
		notifications:   deps.Notifications,
		origin:          deps.Origin,
		recoveryLimiter: httpboundary.NewLimiter(5, time.Hour, 4096),
		tokenLimiter:    httpboundary.NewLimiter(10, time.Hour, 4096),
		Cookies:         deps.Cookies,
		MailPreferences: deps.MailPreferences,
		Responder:       deps.Responder,
	}
	loginRoute(r, h)
	startMFAEnrollmentRoute(r, h)
	confirmMFAEnrollmentRoute(r, h)
	sessionRoute(r, h)
	impersonateRoute(r, h)
	renewSessionRoute(r, h)
	verifySessionRoute(r, h)
	accountProfileRoute(r, h)
	changeAccountProfileRoute(r, h)
	changePasswordRoute(r, h)
	logoutRoute(r, h)
	createAPITokenRoute(r, h)
	listAPITokensRoute(r, h)
	revokeAPITokenRoute(r, h)
	listOwnSSHKeysRoute(r, h)
	createOwnSSHKeyRoute(r, h)
	revokeOwnSSHKeyRoute(r, h)
	getOwnMailPreferenceRoute(r, h)
	setOwnMailPreferenceRoute(r, h)
	return r
}
