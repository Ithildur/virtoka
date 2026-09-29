package serverid

import (
	"errors"
	"net/http"
	"time"

	"github.com/Ithildur/EiluneKit/http/routes"
	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/panel/httpboundary"
	"github.com/Ithildur/virtoka/internal/panel/nodeclient"
	"github.com/Ithildur/virtoka/internal/panel/routing"
)

type consoleTicketResponse struct {
	URL       string    `json:"url"`
	Password  string    `json:"password"`
	ExpiresAt time.Time `json:"expires_at"`
}

func createConsoleTicketRoute(r *routes.Blueprint, h *handler) {
	r.Post("/console-tickets", "", h.createConsoleTicketHandler,
		routing.JSON[consoleTicketResponse](201),
	)
}

func (server *handler) createConsoleTicketHandler(w http.ResponseWriter, request *http.Request) {
	server.createBrowserConsoleTicket(w, request, false)
}

func createSerialConsoleTicketRoute(r *routes.Blueprint, h *handler) {
	r.Post("/serial-console-tickets", "Open a QEMU browser serial console", h.createSerialConsoleTicketHandler,
		routing.JSON[consoleTicketResponse](201),
	)
}

func (server *handler) createSerialConsoleTicketHandler(w http.ResponseWriter, request *http.Request) {
	server.createBrowserConsoleTicket(w, request, true)
}

func (server *handler) createBrowserConsoleTicket(w http.ResponseWriter, request *http.Request, serial bool) {
	identity := httpboundary.SessionIdentity(request)
	actor := httpboundary.Principal(request)
	serverID := domain.ServerID(request.PathValue("serverID"))
	if !identity.CookieAuth || serverID == "" ||
		!server.consoleLimiter.Allow("create:"+string(actor.Kind)+":"+actor.ID, time.Now().UTC()) {
		server.WriteError(w, request, httpboundary.Error{Code: httpboundary.HTTPErrorForbidden, Message: "browser session cannot open Console", Status: http.StatusForbidden})
		return
	}
	slot, err := server.consoleTickets.Reserve(actor, serverID)
	if err != nil {
		server.WriteError(w, request, httpboundary.Error{Code: httpboundary.HTTPErrorCapacityExceeded, Message: "Console concurrency limit reached", Status: http.StatusTooManyRequests})
		return
	}
	open := server.console.Open
	if serial {
		open = server.console.OpenSerial
	}
	lease, err := open(request.Context(), actor, serverID, httpboundary.RequestID(request.Context()))
	if err != nil {
		server.consoleTickets.ReleaseSlot(slot)
		if remote, ok := errors.AsType[*nodeclient.RemoteError](err); serial && ok {
			switch remote.Code {
			case "serial_console_busy", "serial_console_unavailable":
				err = httpboundary.Error{Code: httpboundary.HTTPErrorCode(remote.Code), Status: http.StatusConflict,
					Message: remote.Message, Cause: remote}
			}
		}
		server.WriteError(w, request, err)
		return
	}
	password := lease.Password
	lease.Password = ""
	id, ticket, expiresAt, err := server.consoleTickets.Register(slot, lease, time.Now().UTC())
	if err != nil {
		_ = lease.Relay.Cancel()
		server.WriteError(w, request, err)
		return
	}
	path := "/api/v1/console/" + id
	http.SetCookie(w, &http.Cookie{
		Name: server.ConsoleCookieName(id), Value: ticket, Path: path,
		Secure: server.Secure, HttpOnly: true, SameSite: http.SameSiteStrictMode,
		Expires: expiresAt,
	})
	httpboundary.WriteJSON(w, http.StatusCreated, consoleTicketResponse{URL: path, Password: password, ExpiresAt: expiresAt})
}
