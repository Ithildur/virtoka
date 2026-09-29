package firewallpolicyassignmentid

import (
	"net/http"

	"github.com/Ithildur/EiluneKit/http/routes"
	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/panel/control"
	"github.com/Ithildur/virtoka/internal/panel/httpboundary"
	"github.com/Ithildur/virtoka/internal/panel/httpresource"
	"github.com/Ithildur/virtoka/internal/panel/routing"
	"github.com/Ithildur/virtoka/internal/panel/store"
)

func nicFirewallRulesRoute(r *routes.Blueprint, h *handler) {
	r.Get("/{scopeID}/rules", "Read Native NIC firewall rules", h.nicFirewallRulesHandler,
		routing.JSON[domain.NICFirewallRules](200),
	)
}

func (server *handler) nicFirewallRulesHandler(w http.ResponseWriter, request *http.Request) {
	if err := httpresource.RequireNetworkPolicyRead(request); err != nil {
		server.WriteError(w, request, err)
		return
	}
	if request.PathValue("scope") != string(domain.FirewallPolicyNIC) {
		server.WriteError(w, request, store.ErrNotFound)
		return
	}
	rules, err := server.Responder.Store.NICFirewallRules(request.Context(), domain.NICID(request.PathValue("scopeID")))
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	httpboundary.WriteJSON(w, http.StatusOK, rules)
}

func applyNICFirewallRulesRoute(r *routes.Blueprint, h *handler) {
	r.Put("/{scopeID}/rules", "Apply Native NIC firewall rules", h.applyNICFirewallRulesHandler,
		routing.Body[control.NICFirewallApply](),
		routing.JSON[store.NICFirewallApplyResult](200),
		routing.Idempotency(),
	)
}

func (server *handler) applyNICFirewallRulesHandler(w http.ResponseWriter, request *http.Request) {
	if request.PathValue("scope") != string(domain.FirewallPolicyNIC) {
		server.WriteError(w, request, store.ErrNotFound)
		return
	}
	var input control.NICFirewallApply
	if err := httpboundary.DecodeJSON(request, &input); err != nil {
		server.WriteError(w, request, err)
		return
	}
	command, err := httpboundary.CommandFromRequest(request)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	result, _, err := server.management.ApplyNICFirewallRules(request.Context(), httpboundary.Principal(request),
		command, domain.NICID(request.PathValue("scopeID")), input)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	httpboundary.WriteJSON(w, http.StatusOK, result)
}
