package remoteconsole

import (
	"context"
	"net/http"
	"time"

	"github.com/Ithildur/EiluneKit/http/routes"
	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/panel/consolestate"
	"github.com/Ithildur/virtoka/internal/panel/httpboundary"
	"github.com/coder/websocket"
)

func serveRemoteConsoleRoute(r *routes.Blueprint, h *handler) {
	r.Get("/{assignmentID}", "", h.serveRemoteConsoleHandler,
		routes.Respond("101", routes.Response{Description: "Reusable Native VNC binary WebSocket relay. Backend VNC password authentication; no Panel session cookie. Controlled by remote_vnc_enabled."}))
}

func (h *handler) serveRemoteConsoleHandler(w http.ResponseWriter, request *http.Request) {
	if !h.Limiter.Allow("remote:"+httpboundary.RemoteAddress(request), time.Now().UTC()) {
		h.Responder.WriteError(w, request, httpboundary.Error{Code: httpboundary.HTTPErrorRateLimited, Message: "Console connection rate exceeded", Status: http.StatusTooManyRequests})
		return
	}
	lease, err := h.Console.RemoteTarget(request.Context(), request.PathValue("assignmentID"))
	if err != nil {
		h.Responder.WriteError(w, request, err)
		return
	}
	slot, err := h.Tickets.Reserve(domain.AuthPrincipal{Kind: domain.PrincipalKindSystem, ID: lease.AssignmentID}, lease.ServerID)
	if err != nil {
		h.Responder.WriteError(w, request, httpboundary.Error{Code: httpboundary.HTTPErrorCapacityExceeded, Message: "Console concurrency limit reached", Status: http.StatusTooManyRequests})
		return
	}
	defer h.Tickets.ReleaseSlot(slot)
	lease, err = h.Console.OpenRemote(request.Context(), lease, httpboundary.RequestID(request.Context()))
	if err != nil {
		h.Responder.WriteError(w, request, err)
		return
	}
	// External clients have no ambient Panel credentials. RFB authentication
	// stays end to end, so neither a browser Origin nor a Panel cookie is used.
	connection, err := websocket.Accept(w, request, &websocket.AcceptOptions{
		Subprotocols: []string{"binary"}, InsecureSkipVerify: true,
	})
	if err != nil {
		_ = lease.Relay.Cancel()
		return
	}
	clean := consolestate.Relay(request.Context(), connection, h.Console, lease)
	auditContext, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := h.Console.RecordClose(auditContext, lease, httpboundary.RequestID(request.Context()), clean); err != nil {
		h.Responder.Logger.Error("record remote console close audit", "server_id", lease.ServerID, "error", err)
	}
}
