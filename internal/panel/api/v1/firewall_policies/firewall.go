package firewallpolicies

import (
	"net/http"

	"github.com/Ithildur/EiluneKit/http/routes"
	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/panel/control"
	"github.com/Ithildur/virtoka/internal/panel/httpboundary"
	"github.com/Ithildur/virtoka/internal/panel/httpresource"
	"github.com/Ithildur/virtoka/internal/panel/routing"
)

func listFirewallPoliciesRoute(r *routes.Blueprint, h *handler) {
	r.Get("", "", h.listFirewallPoliciesHandler,
		routing.JSON[httpboundary.Page[domain.FirewallPolicyView]](200),
		routing.Query("cursor", "limit"),
	)
}

func (server *handler) listFirewallPoliciesHandler(w http.ResponseWriter, request *http.Request) {
	if err := httpresource.RequireNetworkPolicyRead(request); err != nil {
		server.WriteError(w, request, err)
		return
	}
	after, limit, err := httpboundary.Pagination(request, 50, 200)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	items, err := server.Responder.Store.ListFirewallPolicies(request.Context(),
		domain.FirewallPolicyID(after), limit)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	next := ""
	if len(items) == limit {
		next = string(items[len(items)-1].ID)
	}
	httpboundary.WriteJSON(w, http.StatusOK, httpboundary.Page[domain.FirewallPolicyView]{Items: items, NextCursor: next})
}

type createFirewallPolicyView struct {
	FirewallPolicy control.FirewallPolicyCreated `json:"firewall_policy"`
	Reused         bool                          `json:"reused"`
}

func createFirewallPolicyRoute(r *routes.Blueprint, h *handler) {
	r.Post("", "", h.createFirewallPolicyHandler,
		routing.Body[control.FirewallPolicyCreate](),
		routing.JSON[createFirewallPolicyView](200, 201),
		routing.Idempotency(),
	)
}

func (server *handler) createFirewallPolicyHandler(w http.ResponseWriter, request *http.Request) {
	var input control.FirewallPolicyCreate
	if err := httpboundary.DecodeJSON(request, &input); err != nil {
		server.WriteError(w, request, err)
		return
	}
	command, err := httpboundary.CommandFromRequest(request)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	result, reused, err := server.management.CreateFirewallPolicy(request.Context(),
		httpboundary.Principal(request), command, input)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	status := http.StatusCreated
	if reused {
		status = http.StatusOK
	}
	httpboundary.WriteJSON(w, status, createFirewallPolicyView{FirewallPolicy: result, Reused: reused})
}
