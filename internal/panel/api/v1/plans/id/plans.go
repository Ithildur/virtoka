package planid

import (
	"net/http"
	"strconv"

	"github.com/Ithildur/EiluneKit/http/routes"
	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/panel/control"
	"github.com/Ithildur/virtoka/internal/panel/httpboundary"
	"github.com/Ithildur/virtoka/internal/panel/routing"
)

func getPlanRoute(r *routes.Blueprint, h *handler) {
	r.Get("", "", h.getPlanHandler,
		routing.JSON[domain.Plan](200),
	)
}

func (server *handler) getPlanHandler(w http.ResponseWriter, request *http.Request) {
	if err := httpboundary.RequireScope(request, "plans:read"); err != nil {
		server.WriteError(w, request, err)
		return
	}
	if err := httpboundary.RequireRole(request, "administrator", "operator", "support", "viewer"); err != nil {
		server.WriteError(w, request, err)
		return
	}
	plan, err := server.Responder.Store.GetPlan(request.Context(), domain.PlanID(request.PathValue("planID")))
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	httpboundary.WriteJSON(w, http.StatusOK, plan)
}

func listPlanRevisionsRoute(r *routes.Blueprint, h *handler) {
	r.Get("/revisions", "", h.listPlanRevisionsHandler,
		routing.JSON[httpboundary.Page[domain.PlanRevision]](200),
		routing.Query("cursor", "limit"),
	)
}

func (server *handler) listPlanRevisionsHandler(w http.ResponseWriter, request *http.Request) {
	if err := httpboundary.RequireScope(request, "plans:read"); err != nil {
		server.WriteError(w, request, err)
		return
	}
	if err := httpboundary.RequireRole(request, "administrator", "operator", "support", "viewer"); err != nil {
		server.WriteError(w, request, err)
		return
	}
	after, limit, err := httpboundary.NumericPagination(request, 100, 200)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	revisions, err := server.Responder.Store.ListPlanRevisions(request.Context(), domain.PlanID(request.PathValue("planID")), after, limit)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	next := ""
	if len(revisions) == limit {
		next = strconv.FormatUint(revisions[len(revisions)-1].Number, 10)
	}
	httpboundary.WriteJSON(w, http.StatusOK, httpboundary.Page[domain.PlanRevision]{Items: revisions, NextCursor: next})
}

func getPlanDraftRoute(r *routes.Blueprint, h *handler) {
	r.Get("/draft", "", h.getPlanDraftHandler,
		routing.JSON[domain.PlanDraft](200),
	)
}

func (server *handler) getPlanDraftHandler(w http.ResponseWriter, request *http.Request) {
	if err := httpboundary.RequireScope(request, "plans:read"); err != nil {
		server.WriteError(w, request, err)
		return
	}
	if err := httpboundary.RequireRole(request, "administrator", "operator", "support", "viewer"); err != nil {
		server.WriteError(w, request, err)
		return
	}
	draft, err := server.Responder.Store.GetPlanDraft(request.Context(), domain.PlanID(request.PathValue("planID")))
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	httpboundary.WriteJSON(w, http.StatusOK, draft)
}

type updatePlanDraftView struct {
	Draft  domain.PlanDraft `json:"draft"`
	Reused bool             `json:"reused"`
}

func updatePlanDraftRoute(r *routes.Blueprint, h *handler) {
	r.Patch("/draft", "", h.updatePlanDraftHandler,
		routing.Body[control.PlanDraftUpdate](),
		routing.JSON[updatePlanDraftView](200),
		routing.Idempotency(),
	)
}

func (server *handler) updatePlanDraftHandler(w http.ResponseWriter, request *http.Request) {
	var input control.PlanDraftUpdate
	if err := httpboundary.DecodeJSON(request, &input); err != nil {
		server.WriteError(w, request, err)
		return
	}
	command, err := httpboundary.CommandFromRequest(request)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	draft, reused, err := server.management.UpdatePlanDraft(request.Context(), httpboundary.Principal(request), command,
		domain.PlanID(request.PathValue("planID")), input)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	httpboundary.WriteJSON(w, http.StatusOK, updatePlanDraftView{Draft: draft, Reused: reused})
}

type publishPlanView struct {
	Revision domain.PlanRevision `json:"revision"`
	Reused   bool                `json:"reused"`
}

func publishPlanRoute(r *routes.Blueprint, h *handler) {
	r.Post("/publish", "", h.publishPlanHandler,
		routing.Body[control.PublishDraft](),
		routing.JSON[publishPlanView](200, 201),
		routing.Idempotency(),
	)
}

func (server *handler) publishPlanHandler(w http.ResponseWriter, request *http.Request) {
	var input control.PublishDraft
	if err := httpboundary.DecodeJSON(request, &input); err != nil {
		server.WriteError(w, request, err)
		return
	}
	command, err := httpboundary.CommandFromRequest(request)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	revision, reused, err := server.management.PublishPlan(request.Context(), httpboundary.Principal(request), command,
		domain.PlanID(request.PathValue("planID")), input)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	status := http.StatusCreated
	if reused {
		status = http.StatusOK
	}
	httpboundary.WriteJSON(w, status, publishPlanView{Revision: revision, Reused: reused})
}
