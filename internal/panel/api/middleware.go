package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/netip"
	"runtime/debug"
	"strings"

	"github.com/Ithildur/EiluneKit/http/routes"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/panel/api/vf"
	platformauth "github.com/Ithildur/virtoka/internal/panel/auth"
	"github.com/Ithildur/virtoka/internal/panel/httpboundary"
	"github.com/Ithildur/virtoka/internal/panel/store"
)

func (server *Server) newRequestID() string {
	return fmt.Sprintf("request_%s%016x", server.requestPrefix, server.requestSequence.Add(1))
}

func (server *Server) recoverPanics(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		defer func() {
			if recovered := recover(); recovered != nil {
				attributes := []any{
					"request_id", httpboundary.RequestID(request.Context()),
					"method", request.Method,
					"path", request.URL.Path,
					"panic_type", fmt.Sprintf("%T", recovered),
					"stack", string(debug.Stack()),
				}
				server.Logger.Error("HTTP handler panic", append(attributes, httpboundary.RequestResourceAttributes(request.URL.Path)...)...)
				server.WriteError(w, request, errors.New("internal handler failure"))
			}
		}()
		next.ServeHTTP(w, request)
	})
}

func (server *Server) authenticated(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		targets := impersonationHeaders(request)
		identity, err := server.authenticate(request, targets)
		if err != nil {
			if errors.Is(err, platformauth.ErrInvalidCredentials) {
				// A rejected target must not clear the shared browser cookies.
				if len(targets) == 0 {
					server.ClearSessionCookies(w)
				}
				server.WriteError(w, request, httpboundary.Error{Code: httpboundary.HTTPErrorUnauthorized, Message: "authentication required", Status: http.StatusUnauthorized})
			} else {
				server.WriteError(w, request, err)
			}
			return
		}
		ctx := context.WithValue(request.Context(), httpboundary.PrincipalKey, identity)
		if identity.Principal.Impersonating() {
			ctx = store.WithImpersonationAudit(ctx, identity.Principal)
		}
		request = request.WithContext(ctx)
		if identity.CookieAuth && httpboundary.Mutating(request.Method) {
			if request.Header.Get("Origin") != server.origin {
				server.WriteError(w, request, httpboundary.Error{Code: httpboundary.HTTPErrorForbidden, Message: "request origin is not trusted", Status: http.StatusForbidden})
				return
			}
			cookie, cookieErr := request.Cookie(server.CSRFCookie)
			header := request.Header.Get("X-CSRF-Token")
			if cookieErr != nil || cookie.Value != header || platformauth.VerifyCSRF(identity.CSRFHash, header) != nil {
				server.WriteError(w, request, platformauth.ErrCSRF)
				return
			}
		}
		next.ServeHTTP(w, request.WithContext(routes.WithAuthenticated(request.Context())))
	})
}

func (server *Server) requireReady(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		if err := server.readyCheck(request.Context()); err != nil {
			if strings.HasPrefix(request.URL.Path, vf.Prefix+"/") {
				httpboundary.WriteJSON(w, http.StatusServiceUnavailable, map[string]string{"msg": "service unavailable"})
				return
			}
			server.WriteError(w, request, httpboundary.Error{Code: httpboundary.HTTPErrorNotReady, Message: "platform is read-only until controller health is restored", Status: http.StatusServiceUnavailable, Cause: err})
			return
		}
		next.ServeHTTP(w, request)
	})
}

// Browser WebSockets can offer subprotocols but cannot set custom headers.
func impersonationHeaders(request *http.Request) []string {
	ids := request.Header.Values(httpboundary.ImpersonationHeader)
	if !strings.EqualFold(request.Header.Get("Upgrade"), "websocket") {
		return ids
	}
	for _, protocols := range request.Header.Values("Sec-WebSocket-Protocol") {
		for protocol := range strings.SplitSeq(protocols, ",") {
			if id, ok := strings.CutPrefix(strings.TrimSpace(protocol), "virtoka.impersonate-user."); ok {
				ids = append(ids, id)
			}
		}
	}
	return ids
}

func (server *Server) authenticate(request *http.Request, targets []string) (httpboundary.Identity, error) {
	authorization := strings.TrimSpace(request.Header.Get("Authorization"))
	var targetID domain.UserID
	if len(targets) != 0 {
		if len(targets) != 1 || targets[0] == "" || len(targets[0]) > 160 || authorization != "" {
			return httpboundary.Identity{}, platformauth.ErrInvalidCredentials
		}
		targetID = domain.UserID(targets[0])
	}
	cookie, cookieErr := request.Cookie(server.SessionCookie)
	if authorization != "" && cookieErr == nil {
		return httpboundary.Identity{}, platformauth.ErrInvalidCredentials
	}
	if authorization != "" {
		bearer, ok := strings.CutPrefix(authorization, "Bearer ")
		if !ok || bearer == "" || strings.ContainsAny(bearer, " \t\r\n") {
			return httpboundary.Identity{}, platformauth.ErrInvalidCredentials
		}
		principal, err := server.auth.AuthenticateAPIToken(request.Context(), bearer)
		return httpboundary.Identity{Principal: principal}, err
	}
	if cookieErr != nil {
		return httpboundary.Identity{}, platformauth.ErrInvalidCredentials
	}
	principal, session, csrfHash, err := server.auth.AuthenticateSession(request.Context(), cookie.Value, targetID)
	if err != nil {
		return httpboundary.Identity{}, err
	}
	return httpboundary.Identity{Principal: principal, Session: session, CSRFHash: csrfHash, CookieAuth: true}, nil
}

func (server *Server) requestIdentity(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		id := server.newRequestID()
		w.Header().Set("X-Request-ID", id)
		next.ServeHTTP(w, request.WithContext(context.WithValue(request.Context(), httpboundary.ContextKey(httpboundary.RequestIDKey), id)))
	})
}

func (server *Server) proxyBoundary(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		peer, err := httpboundary.RequestPeer(request.RemoteAddr)
		if err != nil {
			server.WriteError(w, request, httpboundary.Error{Code: httpboundary.HTTPErrorInvalidRequest, Message: "request peer is invalid", Status: http.StatusBadRequest})
			return
		}
		forwarded := httpboundary.HasForwardedHeaders(request.Header)
		if len(server.trustedProxies) == 0 {
			if request.TLS == nil || forwarded {
				server.WriteError(w, request, httpboundary.Error{Code: httpboundary.HTTPErrorInvalidRequest, Message: "direct requests require HTTPS without forwarded headers", Status: http.StatusBadRequest})
				return
			}
			next.ServeHTTP(w, request.WithContext(context.WithValue(request.Context(), httpboundary.ClientIPKey, peer)))
			return
		}
		if !server.trustedProxy(peer) {
			server.WriteError(w, request, httpboundary.Error{Code: httpboundary.HTTPErrorForbidden, Message: "request did not come from a trusted proxy", Status: http.StatusForbidden})
			return
		}
		client, err := server.forwardedClient(request)
		if err != nil {
			server.WriteError(w, request, httpboundary.Error{Code: httpboundary.HTTPErrorInvalidRequest, Message: err.Error(), Status: http.StatusBadRequest})
			return
		}
		httpboundary.StripForwardedHeaders(request.Header)
		next.ServeHTTP(w, request.WithContext(context.WithValue(request.Context(), httpboundary.ClientIPKey, client)))
	})
}

func (server *Server) trustedProxy(address netip.Addr) bool {
	for _, prefix := range server.trustedProxies {
		if prefix.Contains(address) {
			return true
		}
	}
	return false
}

func (server *Server) forwardedClient(request *http.Request) (netip.Addr, error) {
	if request.Header.Get("Forwarded") != "" || request.Header.Get("X-Real-IP") != "" {
		return netip.Addr{}, fmt.Errorf("ambiguous forwarded headers are not accepted")
	}
	proto := request.Header.Get("X-Forwarded-Proto")
	host := request.Header.Get("X-Forwarded-Host")
	if proto != "https" || host == "" || strings.Contains(host, ",") || !strings.EqualFold(host, server.originHost) {
		return netip.Addr{}, fmt.Errorf("forwarded HTTPS origin does not match the configured origin")
	}
	raw := request.Header.Get("X-Forwarded-For")
	parts := strings.Split(raw, ",")
	if raw == "" || len(parts) > 16 {
		return netip.Addr{}, fmt.Errorf("forwarded client chain is missing or too long")
	}
	chain := make([]netip.Addr, len(parts))
	for index, part := range parts {
		address, err := netip.ParseAddr(strings.TrimSpace(part))
		if err != nil || address.Zone() != "" {
			return netip.Addr{}, fmt.Errorf("forwarded client chain is invalid")
		}
		chain[index] = address.Unmap()
	}
	client, err := httpboundary.RequestPeer(request.RemoteAddr)
	if err != nil {
		return netip.Addr{}, err
	}
	for index := len(chain) - 1; index >= 0 && server.trustedProxy(client); index-- {
		client = chain[index]
	}
	return client, nil
}

func (server *Server) limitBodies(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		if strings.HasPrefix(request.URL.Path, "/api/") && httpboundary.Mutating(request.Method) {
			request.Body = http.MaxBytesReader(w, request.Body, server.maxBody)
		}
		next.ServeHTTP(w, request)
	})
}

func (server *Server) securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		if strings.HasPrefix(request.URL.Path, "/api/") {
			w.Header().Set("Cache-Control", "no-store")
			w.Header().Set("Pragma", "no-cache")
		}
		w.Header().Set("Content-Security-Policy", "default-src 'self'; base-uri 'none'; frame-ancestors 'none'; object-src 'none'; form-action 'self'; img-src 'self' data: blob:; font-src 'self' data:; connect-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; worker-src 'self' blob:")
		w.Header().Set("Permissions-Policy", "camera=(), geolocation=(), microphone=(), payment=(), usb=()")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "DENY")
		if server.hsts {
			w.Header().Set("Strict-Transport-Security", "max-age=31536000; includeSubDomains")
		}
		next.ServeHTTP(w, request)
	})
}
