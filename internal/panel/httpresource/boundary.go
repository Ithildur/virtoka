package httpresource

import (
	"github.com/Ithildur/virtoka/internal/panel/control"
	"github.com/Ithildur/virtoka/internal/panel/httpboundary"
	"github.com/Ithildur/virtoka/internal/panel/store"
)

// Access provides the HTTP resource authorization boundary.
type Access struct {
	Store *store.Platform
}

// HostViews provides the HTTP Host connection representations.
type HostViews struct {
	Connections HostConnections
}

// MailPreferences provides the HTTP shared mail preference command.
type MailPreferences struct {
	*httpboundary.Responder
	Notifications *control.NotificationService
}
