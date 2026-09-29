package consoleid

import (
	"context"
	"net/http"
	"time"

	"github.com/Ithildur/EiluneKit/http/routes"

	"github.com/Ithildur/virtoka/internal/panel/consolestate"
	"github.com/Ithildur/virtoka/internal/panel/httpboundary"
	"github.com/coder/websocket"
)

func serveConsoleRoute(r *routes.Blueprint, h *handler) {
	r.Get("", "", h.serveConsoleHandler,
		routes.Respond("101", routes.Response{Description: "Binary WebSocket relay. Requires a session, exact HTTPS Origin and the single-use console ticket cookie; see api.md.", Headers: map[string]routes.Header{
			"Upgrade":    {Required: true, Schema: routes.SchemaOf[string]("")},
			"Connection": {Required: true, Schema: routes.SchemaOf[string]("")},
		}}),
		func(route *routes.Route) {
			route.Security = []routes.SecurityRequirement{{{Name: "session", Type: routes.SecurityAPIKey, In: routes.ParameterCookie, ParameterName: httpboundary.SessionCookie}}}
		},
	)
}

func (server *handler) serveConsoleHandler(w http.ResponseWriter, request *http.Request) {
	if request.Header.Get("Origin") != server.origin || !httpboundary.SessionIdentity(request).CookieAuth ||
		!server.consoleLimiter.Allow("connect:"+httpboundary.RemoteAddress(request), time.Now().UTC()) {
		server.WriteError(w, request, httpboundary.Error{Code: httpboundary.HTTPErrorForbidden, Message: "Console origin is not trusted", Status: http.StatusForbidden})
		return
	}
	id := request.PathValue("consoleID")
	cookie, err := request.Cookie(server.ConsoleCookieName(id))
	if err != nil {
		server.WriteError(w, request, httpboundary.Error{Code: httpboundary.HTTPErrorUnauthorized, Message: "Console ticket is required", Status: http.StatusUnauthorized})
		return
	}
	lease, ok := server.consoleTickets.Claim(id, cookie.Value, httpboundary.SessionIdentity(request), time.Now().UTC())
	if !ok {
		server.WriteError(w, request, httpboundary.Error{Code: httpboundary.HTTPErrorUnauthorized, Message: "Console ticket is invalid or already used", Status: http.StatusUnauthorized})
		return
	}
	server.clearConsoleCookie(w, id)
	if !server.console.StillAuthorized(request.Context(), lease) {
		server.consoleTickets.Remove(id)
		_ = lease.Relay.Cancel()
		server.WriteError(w, request, httpboundary.Error{Code: httpboundary.HTTPErrorForbidden, Message: "Console authorization changed", Status: http.StatusForbidden})
		return
	}
	connection, err := websocket.Accept(w, request, &websocket.AcceptOptions{
		Subprotocols: []string{"binary"}, OriginPatterns: []string{server.origin},
	})
	if err != nil {
		server.consoleTickets.Remove(id)
		_ = lease.Relay.Cancel()
		return
	}
	clean := consolestate.Relay(request.Context(), connection, server.console, lease)
	server.consoleTickets.Remove(id)
	auditContext, cancel := context.WithTimeout(context.WithoutCancel(request.Context()), 3*time.Second)
	if err := server.console.RecordClose(auditContext, lease, httpboundary.RequestID(request.Context()), clean); err != nil {
		server.Responder.Logger.Error("record console close audit", "request_id", httpboundary.RequestID(request.Context()),
			"console_id", id, "error", err)
	}
	cancel()
}

func (server *handler) clearConsoleCookie(w http.ResponseWriter, id string) {
	http.SetCookie(w, &http.Cookie{
		Name: server.ConsoleCookieName(id), Value: "", Path: "/api/v1/console/" + id,
		Secure: server.Secure, HttpOnly: true, SameSite: http.SameSiteStrictMode,
		MaxAge: -1, Expires: time.Unix(1, 0),
	})
}
