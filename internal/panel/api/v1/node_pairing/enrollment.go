package nodepairing

import (
	"errors"
	"github.com/Ithildur/EiluneKit/http/routes"
	httpresource "github.com/Ithildur/virtoka/internal/panel/httpresource"
	"net/http"
	"time"

	"github.com/Ithildur/virtoka/internal/nodepair"
	"github.com/Ithildur/virtoka/internal/panel/enrollment"
	"github.com/Ithildur/virtoka/internal/panel/httpboundary"
	"github.com/Ithildur/virtoka/internal/panel/routing"
)

func pairNodeIdentityRoute(r *routes.Blueprint, h *handler) {
	r.Put("/identity", "", h.pairNodeIdentityHandler,
		routing.Body[nodepair.IdentityRequest](),
		routing.JSON[nodepair.Identity](200),
	)
}

func (server *handler) pairNodeIdentityHandler(w http.ResponseWriter, request *http.Request) {
	if !server.allowNodePairing(request) {
		server.NotFoundHandler(w, request)
		return
	}
	var input nodepair.IdentityRequest
	if err := httpboundary.DecodeJSON(request, &input); err != nil {
		server.WriteError(w, request, err)
		return
	}
	identity, err := server.enrollment.PairIdentity(request.Context(), input)
	input.Code = ""
	input.CSR = nil
	if err != nil {
		if errors.Is(err, enrollment.ErrPairingNotFound) {
			server.NotFoundHandler(w, request)
			return
		}
		server.WriteError(w, request, err)
		return
	}
	httpboundary.WriteJSON(w, http.StatusOK, identity)
}

type completeNodePairingView struct {
	Host httpresource.HostSummary `json:"host"`
}

func completeNodePairingRoute(r *routes.Blueprint, h *handler) {
	r.Put("/completion", "", h.completeNodePairingHandler,
		routing.Body[nodepair.Completion](),
		routing.JSON[completeNodePairingView](200),
	)
}

func (server *handler) completeNodePairingHandler(w http.ResponseWriter, request *http.Request) {
	if !server.allowNodePairing(request) {
		server.NotFoundHandler(w, request)
		return
	}
	var input nodepair.Completion
	if err := httpboundary.DecodeJSON(request, &input); err != nil {
		server.WriteError(w, request, err)
		return
	}
	host, err := server.enrollment.CompletePairing(request.Context(), input)
	input.Code = ""
	if err != nil {
		if errors.Is(err, enrollment.ErrPairingNotFound) {
			server.NotFoundHandler(w, request)
			return
		}
		server.WriteError(w, request, err)
		return
	}
	httpboundary.WriteJSON(w, http.StatusOK, completeNodePairingView{Host: server.HostSummary(host)})
}

func (server *handler) allowNodePairing(request *http.Request) bool {
	if server.readyCheck(request.Context()) != nil {
		return false
	}
	return server.enrollment.PairingAvailable() &&
		server.pairingLimiter.Allow("node-pairing:"+httpboundary.RemoteAddress(request), time.Now().UTC())
}
