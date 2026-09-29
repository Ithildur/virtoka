package serverid

import (
	"net/http"

	"github.com/Ithildur/EiluneKit/http/routes"
	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/panel/control"
	"github.com/Ithildur/virtoka/internal/panel/httpboundary"
	"github.com/Ithildur/virtoka/internal/panel/httpresource"
	"github.com/Ithildur/virtoka/internal/panel/routing"
)

type changeServerDestructiveLockView struct {
	Server httpresource.ServerProductResource `json:"server"`
	Reused bool                               `json:"reused"`
}

type changeServerDestructiveLockResponse = routing.Either[changeServerDestructiveLockView, changeServerStateView]

func changeServerDestructiveLockRoute(r *routes.Blueprint, h *handler) {
	r.Put("/destructive-lock", "", h.changeServerDestructiveLockHandler,
		routing.Body[control.ServerDestructiveLockChange](),
		routing.JSON[changeServerDestructiveLockResponse](200),
		routing.Idempotency(),
	)
}

func (server *handler) changeServerDestructiveLockHandler(w http.ResponseWriter, request *http.Request) {
	var input control.ServerDestructiveLockChange
	if err := httpboundary.DecodeJSON(request, &input); err != nil {
		server.WriteError(w, request, err)
		return
	}
	command, err := httpboundary.CommandFromRequest(request)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	actor := httpboundary.Principal(request)
	result, reused, err := server.management.ChangeServerDestructiveLock(request.Context(), actor,
		command, domain.ServerID(request.PathValue("serverID")), input)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	if actor.Role == domain.RoleUser {
		httpboundary.WriteJSON(w, http.StatusOK, changeServerDestructiveLockView{Server: httpresource.ProductServer(result), Reused: reused})
		return
	}
	httpboundary.WriteJSON(w, http.StatusOK, changeServerStateView{Server: result, Reused: reused})
}

type changeServerStateView struct {
	Server domain.Server `json:"server"`
	Reused bool          `json:"reused"`
}

func changeServerStateRoute(r *routes.Blueprint, h *handler) {
	r.Patch("/administrative-state", "", h.changeServerStateHandler,
		routing.Body[control.ServerStateChange](),
		routing.JSON[changeServerStateView](200),
		routing.Idempotency(),
	)
}

func (server *handler) changeServerStateHandler(w http.ResponseWriter, r *http.Request) {
	if err := httpboundary.RequireScope(r, "servers:write"); err != nil {
		server.WriteError(w, r, err)
		return
	}
	if err := httpboundary.RequireRole(r, "administrator", "operator"); err != nil {
		server.WriteError(w, r, err)
		return
	}
	var input control.ServerStateChange
	if err := httpboundary.DecodeJSON(r, &input); err != nil {
		server.WriteError(w, r, err)
		return
	}
	command, err := httpboundary.CommandFromRequest(r)
	if err != nil {
		server.WriteError(w, r, err)
		return
	}
	resource, reused, err := server.management.ChangeServerState(r.Context(), httpboundary.Principal(r), command, domain.ServerID(r.PathValue("serverID")), input)
	if err != nil {
		server.WriteError(w, r, err)
		return
	}
	httpboundary.WriteJSON(w, http.StatusOK, changeServerStateView{Server: resource, Reused: reused})
}
