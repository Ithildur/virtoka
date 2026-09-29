package httpboundary

import (
	"log/slog"

	"github.com/Ithildur/virtoka/internal/panel/store"
)

// Responder provides the HTTP error and audit boundary.
type Responder struct {
	Logger *slog.Logger
	Store  *store.Platform
}

// Cookies provides the HTTP configured browser cookie policy.
type Cookies struct {
	CSRFCookie    string
	Secure        bool
	SessionCookie string
}
