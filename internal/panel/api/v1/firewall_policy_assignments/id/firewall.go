package firewallpolicyassignmentid

import (
	"github.com/Ithildur/EiluneKit/http/routes"
	store "github.com/Ithildur/virtoka/internal/panel/store"
	"net/http"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/panel/control"
	"github.com/Ithildur/virtoka/internal/panel/httpboundary"
	"github.com/Ithildur/virtoka/internal/panel/httpresource"
	"github.com/Ithildur/virtoka/internal/panel/routing"
)

type assignFirewallPolicyView struct {
	Assignment store.FirewallPolicyAssignResult `json:"assignment"`
	Reused     bool                             `json:"reused"`
}

func assignFirewallPolicyRoute(r *routes.Blueprint, h *handler) {
	r.Put("/{scopeID}", "", h.assignFirewallPolicyHandler,
		routing.Body[control.FirewallPolicyAssign](),
		routing.JSON[assignFirewallPolicyView](200),
		routing.Idempotency(),
	)
}

func (server *handler) assignFirewallPolicyHandler(w http.ResponseWriter, request *http.Request) {
	var input control.FirewallPolicyAssign
	if err := httpboundary.DecodeJSON(request, &input); err != nil {
		server.WriteError(w, request, err)
		return
	}
	command, err := httpboundary.CommandFromRequest(request)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	result, reused, err := server.management.AssignFirewallPolicy(request.Context(), httpboundary.Principal(request),
		command, domain.FirewallPolicyScope(request.PathValue("scope")), request.PathValue("scopeID"), input)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	httpboundary.WriteJSON(w, http.StatusOK, assignFirewallPolicyView{Assignment: result, Reused: reused})
}

type getFirewallPolicyAssignmentView struct {
	Assignment *domain.FirewallPolicyAssignment `json:"assignment" jsonschema:"nullable"`
}

func getFirewallPolicyAssignmentRoute(r *routes.Blueprint, h *handler) {
	r.Get("/{scopeID}", "", h.getFirewallPolicyAssignmentHandler,
		routing.JSON[getFirewallPolicyAssignmentView](200),
	)
}

func (server *handler) getFirewallPolicyAssignmentHandler(w http.ResponseWriter, request *http.Request) {
	if err := httpresource.RequireNetworkPolicyRead(request); err != nil {
		server.WriteError(w, request, err)
		return
	}
	assignment, found, err := server.Responder.Store.CurrentFirewallPolicyAssignment(request.Context(),
		domain.FirewallPolicyScope(request.PathValue("scope")), request.PathValue("scopeID"))
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	if !found {
		httpboundary.WriteJSON(w, http.StatusOK, getFirewallPolicyAssignmentView{})
		return
	}
	httpboundary.WriteJSON(w, http.StatusOK, getFirewallPolicyAssignmentView{Assignment: &assignment})
}
