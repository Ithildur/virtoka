package networkinterfaces

import (
	"net/http"

	"github.com/Ithildur/EiluneKit/http/routes"
	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/panel/control"
	"github.com/Ithildur/virtoka/internal/panel/httpboundary"
	"github.com/Ithildur/virtoka/internal/panel/httpresource"
	"github.com/Ithildur/virtoka/internal/panel/routing"
)

type tenantFirewallApplyView struct {
	Firewall  domain.NICFirewallRules             `json:"firewall"`
	Operation httpresource.ServerProductOperation `json:"operation"`
}

func firewallStatusRoute(r *routes.Blueprint, h *handler) {
	r.Get("/{nicID}/firewall-status", "Read Native NIC firewall status and counters", h.firewallStatusHandler,
		routing.JSON[domain.NICFirewallStatus](200),
	)
}

func (server *handler) firewallStatusHandler(w http.ResponseWriter, request *http.Request) {
	status, err := server.configurations.NICFirewallStatus(request.Context(), httpboundary.Principal(request),
		domain.ServerID(request.PathValue("serverID")), domain.NICID(request.PathValue("nicID")))
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	httpboundary.WriteJSON(w, http.StatusOK, status)
}

func tenantFirewallRoutes(r *routes.Blueprint, h *handler) {
	r.Get("/{nicID}/tenant-firewall", "Read a Native NIC's tenant firewall", h.tenantFirewallHandler,
		routing.JSON[domain.NICFirewallRules](200),
	)
	r.Put("/{nicID}/tenant-firewall", "Apply a Native NIC's tenant firewall", h.applyTenantFirewallHandler,
		routing.Body[control.TenantFirewallApply](), routing.JSON[tenantFirewallApplyView](200),
	)
}

func (server *handler) tenantFirewallHandler(w http.ResponseWriter, request *http.Request) {
	serverID := domain.ServerID(request.PathValue("serverID"))
	owner, err := server.authorizeTenantFirewall(request, serverID, false)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	var current domain.NICFirewallRules
	nicID := domain.NICID(request.PathValue("nicID"))
	if owner == "" {
		current, err = server.Responder.Store.ManagedTenantNICFirewall(request.Context(), serverID, nicID)
	} else {
		current, err = server.Responder.Store.TenantNICFirewall(request.Context(), serverID, nicID, owner)
	}
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	httpboundary.WriteJSON(w, http.StatusOK, current)
}

func (server *handler) applyTenantFirewallHandler(w http.ResponseWriter, request *http.Request) {
	serverID := domain.ServerID(request.PathValue("serverID"))
	owner, err := server.authorizeTenantFirewall(request, serverID, true)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	var input control.TenantFirewallApply
	if err := httpboundary.DecodeJSON(request, &input); err != nil {
		server.WriteError(w, request, err)
		return
	}
	actor := httpboundary.Principal(request)
	if actor.Role != domain.RoleUser && (input.Rules == nil || len(input.Rules) != 0 || input.Enabled != nil) {
		server.WriteError(w, request, control.ErrForbidden)
		return
	}
	result, err := server.Responder.Store.ApplyTenantNICFirewall(request.Context(), serverID, domain.NICID(request.PathValue("nicID")),
		owner, input.ExpectedSequence, input.Rules, input.Enabled,
		domain.PrincipalRef{Kind: actor.Kind, ID: actor.ID, Role: actor.Role}, httpboundary.RequestID(request.Context()))
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	httpboundary.WriteJSON(w, http.StatusOK, tenantFirewallApplyView{
		Firewall: result.Firewall, Operation: httpresource.ProductOperation(result.Operation),
	})
}

func (server *handler) authorizeTenantFirewall(request *http.Request, id domain.ServerID, write bool) (domain.UserID, error) {
	actor := httpboundary.Principal(request)
	if actor.Role == domain.RoleUser {
		return httpboundary.OwnerBoundary(actor), server.AuthorizeServerAction(request, id, domain.ActionServerFirewall)
	}
	if write && (actor.Role != domain.RoleAdministrator || !actor.HasScope("settings:write")) ||
		!write && !actor.HasScope("settings:read") {
		return "", control.ErrForbidden
	}
	return "", server.AuthorizeServerAction(request, id, domain.ActionServerRead)
}
