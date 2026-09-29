package health

import (
	"net/http"

	"github.com/Ithildur/EiluneKit/http/routes"
	"github.com/Ithildur/virtoka/internal/panel/httpboundary"
	"github.com/Ithildur/virtoka/internal/panel/routing"
)

type liveView struct {
	Ok bool `json:"ok"`
}

func liveRoute(r *routes.Blueprint, h *handler) {
	r.Get("/live", "", h.liveHandler,
		routing.JSON[liveView](200),
	)
}

func (server *handler) liveHandler(w http.ResponseWriter, _ *http.Request) {
	httpboundary.WriteJSON(w, http.StatusOK, liveView{Ok: true})
}

type readyView struct {
	Ready bool `json:"ready"`
}

func readyRoute(r *routes.Blueprint, h *handler) {
	r.Get("/ready", "", h.readyHandler,
		routing.JSON[readyView](200),
	)
}

func (server *handler) readyHandler(w http.ResponseWriter, request *http.Request) {
	if err := server.readyCheck(request.Context()); err != nil {
		server.Responder.Logger.Warn("Panel readiness check failed", "error", err)
		server.WriteError(w, request, httpboundary.Error{Code: httpboundary.HTTPErrorNotReady, Message: "platform is not ready", Status: http.StatusServiceUnavailable, Cause: err})
		return
	}
	httpboundary.WriteJSON(w, http.StatusOK, readyView{Ready: true})
}
