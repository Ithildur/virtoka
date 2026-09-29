package firewallpolicieid

import (
	"github.com/Ithildur/EiluneKit/http/routes"
	store "github.com/Ithildur/virtoka/internal/panel/store"
	"net/http"
	"strconv"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/panel/control"
	"github.com/Ithildur/virtoka/internal/panel/httpboundary"
	"github.com/Ithildur/virtoka/internal/panel/httpresource"
	"github.com/Ithildur/virtoka/internal/panel/routing"
)

func listFirewallPolicyRevisionsRoute(r *routes.Blueprint, h *handler) {
	r.Get("/revisions", "", h.listFirewallPolicyRevisionsHandler,
		routing.JSON[httpboundary.Page[domain.FirewallPolicyRevision]](200),
		routing.Query("cursor", "limit"),
	)
}

func (server *handler) listFirewallPolicyRevisionsHandler(w http.ResponseWriter, request *http.Request) {
	if err := httpresource.RequireNetworkPolicyRead(request); err != nil {
		server.WriteError(w, request, err)
		return
	}
	after, limit, err := httpboundary.NumericPagination(request, 50, 200)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	items, err := server.Responder.Store.ListFirewallPolicyRevisions(request.Context(),
		domain.FirewallPolicyID(request.PathValue("policyID")), after, limit)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	next := ""
	if len(items) == limit {
		next = strconv.FormatUint(items[len(items)-1].Number, 10)
	}
	httpboundary.WriteJSON(w, http.StatusOK, httpboundary.Page[domain.FirewallPolicyRevision]{Items: items, NextCursor: next})
}

type publishFirewallPolicyRevisionView struct {
	Revision domain.FirewallPolicyRevision `json:"revision"`
	Reused   bool                          `json:"reused"`
}

func publishFirewallPolicyRevisionRoute(r *routes.Blueprint, h *handler) {
	r.Post("/revisions", "", h.publishFirewallPolicyRevisionHandler,
		routing.Body[control.FirewallPolicyRevisionPublish](),
		routing.JSON[publishFirewallPolicyRevisionView](200, 201),
		routing.Idempotency(),
	)
}

func (server *handler) publishFirewallPolicyRevisionHandler(w http.ResponseWriter, request *http.Request) {
	var input control.FirewallPolicyRevisionPublish
	if err := httpboundary.DecodeJSON(request, &input); err != nil {
		server.WriteError(w, request, err)
		return
	}
	command, err := httpboundary.CommandFromRequest(request)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	revision, reused, err := server.management.PublishFirewallPolicyRevision(request.Context(),
		httpboundary.Principal(request), command, domain.FirewallPolicyID(request.PathValue("policyID")), input)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	status := http.StatusCreated
	if reused {
		status = http.StatusOK
	}
	httpboundary.WriteJSON(w, status, publishFirewallPolicyRevisionView{Revision: revision, Reused: reused})
}

func getFirewallPolicyRevisionRoute(r *routes.Blueprint, h *handler) {
	r.Get("/revisions/{revisionID}", "", h.getFirewallPolicyRevisionHandler,
		routing.JSON[domain.FirewallPolicyRevision](200),
	)
}

func (server *handler) getFirewallPolicyRevisionHandler(w http.ResponseWriter, request *http.Request) {
	if err := httpresource.RequireNetworkPolicyRead(request); err != nil {
		server.WriteError(w, request, err)
		return
	}
	revision, err := server.Responder.Store.GetFirewallPolicyRevision(request.Context(),
		domain.FirewallPolicyRevisionID(request.PathValue("revisionID")))
	if err == nil && revision.PolicyID != domain.FirewallPolicyID(request.PathValue("policyID")) {
		err = httpboundary.Error{Code: httpboundary.HTTPErrorNotFound, Message: "firewall policy revision was not found", Status: http.StatusNotFound}
	}
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	httpboundary.WriteJSON(w, http.StatusOK, revision)
}

func getFirewallPolicyImpactRoute(r *routes.Blueprint, h *handler) {
	r.Get("/revisions/{revisionID}/rollout-impact", "", h.getFirewallPolicyImpactHandler,
		routing.JSON[domain.FirewallPolicyImpact](200),
	)
}

func (server *handler) getFirewallPolicyImpactHandler(w http.ResponseWriter, request *http.Request) {
	if err := httpresource.RequireNetworkPolicyRead(request); err != nil {
		server.WriteError(w, request, err)
		return
	}
	impact, err := server.Responder.Store.GetFirewallPolicyImpact(request.Context(),
		domain.FirewallPolicyID(request.PathValue("policyID")),
		domain.FirewallPolicyRevisionID(request.PathValue("revisionID")))
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	httpboundary.WriteJSON(w, http.StatusOK, impact)
}

type rolloutFirewallPolicyRevisionView struct {
	Rollout store.FirewallPolicyRolloutResult `json:"rollout"`
	Reused  bool                              `json:"reused"`
}

func rolloutFirewallPolicyRevisionRoute(r *routes.Blueprint, h *handler) {
	r.Post("/revisions/{revisionID}/rollouts", "", h.rolloutFirewallPolicyRevisionHandler,
		routing.Body[control.FirewallPolicyRollout](),
		routing.JSON[rolloutFirewallPolicyRevisionView](200, 201),
		routing.Idempotency(),
	)
}

func (server *handler) rolloutFirewallPolicyRevisionHandler(w http.ResponseWriter, request *http.Request) {
	var input control.FirewallPolicyRollout
	if err := httpboundary.DecodeJSON(request, &input); err != nil {
		server.WriteError(w, request, err)
		return
	}
	command, err := httpboundary.CommandFromRequest(request)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	result, reused, err := server.management.RolloutFirewallPolicyRevision(request.Context(),
		httpboundary.Principal(request), command,
		domain.FirewallPolicyID(request.PathValue("policyID")),
		domain.FirewallPolicyRevisionID(request.PathValue("revisionID")), input)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	status := http.StatusCreated
	if reused {
		status = http.StatusOK
	}
	httpboundary.WriteJSON(w, status, rolloutFirewallPolicyRevisionView{Rollout: result, Reused: reused})
}
