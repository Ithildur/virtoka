package httpboundary

import (
	"crypto/sha256"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"sync"
	"time"

	"github.com/Ithildur/virtoka/internal/domain"
)

// PrincipalKey and ClientIPKey identify authenticated identity and trusted client address metadata.
const (
	PrincipalKey ContextKey = "principal"
	ClientIPKey  ContextKey = "client_ip"
)

// Identity carries authenticated principal, session and CSRF facts for one HTTP request.
type Identity struct {
	Principal  domain.AuthPrincipal
	Session    domain.WebSession
	CSRFHash   [sha256.Size]byte
	CookieAuth bool
}

type rateEntry struct {
	windowStart time.Time
	count       int
	lastSeen    time.Time
}

// Limiter bounds attempts per key in fixed windows. Fixed-size key digests keep
// retained memory bounded even before authentication rejects oversized input.
type Limiter struct {
	mu      sync.Mutex
	limit   int
	window  time.Duration
	maxKeys int
	entries map[[sha256.Size]byte]rateEntry
}

// Principal returns the request principal after applying the customer portal privilege reduction.
func Principal(request *http.Request) domain.AuthPrincipal {
	identity, _ := request.Context().Value(PrincipalKey).(Identity)
	value := identity.Principal
	// The public portal is a deliberate privilege reduction for managed
	// accounts. It lets staff use their own customer workspace without leaking
	// management-wide reads or actions into that interface.
	if request.Header.Get("X-Virtoka-Portal") == "user" && value.Kind == domain.PrincipalKindUser {
		value.Role = domain.RoleUser
		value.OwnerScopeID = domain.UserID(value.ID)
	}
	return value
}

// AccountPrincipal returns the authenticated account without the customer portal projection.
func AccountPrincipal(request *http.Request) domain.AuthPrincipal {
	identity, _ := request.Context().Value(PrincipalKey).(Identity)
	return identity.Principal
}

// SessionIdentity returns the authentication facts attached by the root middleware.
func SessionIdentity(request *http.Request) Identity {
	identity, _ := request.Context().Value(PrincipalKey).(Identity)
	return identity
}

// Mutating reports whether a method requires browser CSRF and write-readiness checks.
func Mutating(method string) bool {
	return method == http.MethodPost || method == http.MethodPut || method == http.MethodPatch || method == http.MethodDelete
}

// RequestPeer parses and normalizes the direct network peer address.
func RequestPeer(remote string) (netip.Addr, error) {
	host, _, err := net.SplitHostPort(remote)
	if err != nil {
		return netip.Addr{}, err
	}
	address, err := netip.ParseAddr(host)
	if err != nil || address.Zone() != "" {
		return netip.Addr{}, fmt.Errorf("invalid peer address")
	}
	return address.Unmap(), nil
}

// HasForwardedHeaders reports whether a request carries proxy-supplied address or origin headers.
func HasForwardedHeaders(header http.Header) bool {
	for _, name := range []string{"Forwarded", "X-Forwarded-For", "X-Forwarded-Host", "X-Forwarded-Proto", "X-Forwarded-Port", "X-Real-IP"} {
		if header.Get(name) != "" {
			return true
		}
	}
	return false
}

// StripForwardedHeaders removes proxy headers after the root boundary has evaluated them.
func StripForwardedHeaders(header http.Header) {
	for _, name := range []string{"Forwarded", "X-Forwarded-For", "X-Forwarded-Host", "X-Forwarded-Proto", "X-Forwarded-Port", "X-Real-IP"} {
		header.Del(name)
	}
}

// SetSessionCookies writes the session and CSRF cookies using the configured browser policy.
func (server *Cookies) SetSessionCookies(w http.ResponseWriter, sessionToken, csrfToken string) {
	http.SetCookie(w, &http.Cookie{
		Name: server.SessionCookie, Value: sessionToken, Path: "/", Secure: server.Secure,
		HttpOnly: true, SameSite: http.SameSiteStrictMode,
	})
	http.SetCookie(w, &http.Cookie{
		Name: server.CSRFCookie, Value: csrfToken, Path: "/", Secure: server.Secure,
		HttpOnly: false, SameSite: http.SameSiteStrictMode,
	})
}

// ClearSessionCookies expires both authentication cookies with their original attributes.
func (server *Cookies) ClearSessionCookies(w http.ResponseWriter) {
	for _, name := range []string{server.SessionCookie, server.CSRFCookie} {
		http.SetCookie(w, &http.Cookie{
			Name: name, Value: "", Path: "/", Secure: server.Secure, HttpOnly: name == server.SessionCookie,
			SameSite: http.SameSiteStrictMode, MaxAge: -1, Expires: time.Unix(1, 0),
		})
	}
}

// NewLimiter creates a bounded fixed-window attempt limiter.
func NewLimiter(limit int, window time.Duration, maxKeys int) *Limiter {
	return &Limiter{limit: limit, window: window, maxKeys: maxKeys, entries: make(map[[sha256.Size]byte]rateEntry)}
}

// Allow records an attempt and reports whether its key remains within the limit.
func (limiter *Limiter) Allow(key string, now time.Time) bool {
	ok, _, _ := limiter.Take(key, now)
	return ok
}

// RetryAt returns the end of a full window, or zero if another attempt is allowed.
func (limiter *Limiter) RetryAt(key string, now time.Time) time.Time {
	limiter.mu.Lock()
	defer limiter.mu.Unlock()
	entry := limiter.entries[sha256.Sum256([]byte(key))]
	if entry.count >= limiter.limit && now.Sub(entry.windowStart) < limiter.window {
		return entry.windowStart.Add(limiter.window)
	}
	return time.Time{}
}

// Take consumes one available request and reports the remaining budget and reset time.
func (limiter *Limiter) Take(key string, now time.Time) (bool, int, time.Time) {
	digest := sha256.Sum256([]byte(key))
	limiter.mu.Lock()
	defer limiter.mu.Unlock()
	entry := limiter.entries[digest]
	if entry.windowStart.IsZero() || now.Sub(entry.windowStart) >= limiter.window {
		entry = rateEntry{windowStart: now, lastSeen: now}
	}
	allowed := entry.count < limiter.limit
	if allowed {
		entry.count++
	}
	entry.lastSeen = now
	limiter.entries[digest] = entry
	if len(limiter.entries) > limiter.maxKeys {
		limiter.evictOldest()
	}
	return allowed, limiter.limit - entry.count, entry.windowStart.Add(limiter.window)
}

// Reset forgets successful authentication attempts for the supplied keys.
func (limiter *Limiter) Reset(keys ...string) {
	limiter.mu.Lock()
	defer limiter.mu.Unlock()
	for _, key := range keys {
		delete(limiter.entries, sha256.Sum256([]byte(key)))
	}
}

func (limiter *Limiter) evictOldest() {
	var oldestKey [sha256.Size]byte
	var oldest time.Time
	first := true
	for key, entry := range limiter.entries {
		if first || entry.lastSeen.Before(oldest) {
			oldestKey, oldest = key, entry.lastSeen
			first = false
		}
	}
	delete(limiter.entries, oldestKey)
}

// RemoteAddress returns the trusted client address established by the root boundary.
func RemoteAddress(request *http.Request) string {
	if address, ok := request.Context().Value(ClientIPKey).(netip.Addr); ok {
		return address.String()
	}
	address, err := RequestPeer(request.RemoteAddr)
	if err != nil {
		return "invalid"
	}
	return address.String()
}
