package httpboundary

import "context"

// Browser and diagnostic identities.
const (
	SessionCookie       = "__Host-virtoka_session"
	CSRFCookie          = "__Host-virtoka_csrf"
	ImpersonationHeader = "X-Virtoka-Impersonate-User"
	RequestIDKey        = "request_id"
)

// ContextKey separates trusted HTTP request metadata from ordinary context values.
type ContextKey string

type routeKey struct{}

// TrackRoute shares a matched route template across request context copies.
// The caller reads the returned value only after the handler has returned.
func TrackRoute(ctx context.Context) (context.Context, *string) {
	pattern := new(string)
	return context.WithValue(ctx, routeKey{}, pattern), pattern
}

// RecordRoute records a registered template before authentication or endpoint
// handling. It does nothing when route tracking is disabled; never pass a raw URL.
func RecordRoute(ctx context.Context, pattern string) {
	if recorded, ok := ctx.Value(routeKey{}).(*string); ok {
		*recorded = pattern
	}
}
