package plans

import (
	"net/http"

	"github.com/Ithildur/EiluneKit/http/routes"
	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/panel/control"
	"github.com/Ithildur/virtoka/internal/panel/httpboundary"
	"github.com/Ithildur/virtoka/internal/panel/routing"
)

func listPlansRoute(r *routes.Blueprint, h *handler) {
	r.Get("", "", h.listPlansHandler,
		routing.JSON[httpboundary.Page[domain.Plan]](200),
		routing.Query("cursor", "limit", "q", "match"),
	)
}

func (server *handler) listPlansHandler(w http.ResponseWriter, request *http.Request) {
	if err := httpboundary.RequireScope(request, "plans:read"); err != nil {
		server.WriteError(w, request, err)
		return
	}
	if err := httpboundary.RequireRole(request, "administrator", "operator", "support", "viewer"); err != nil {
		server.WriteError(w, request, err)
		return
	}
	after, limit, err := httpboundary.Pagination(request, 50, 200)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	search, err := httpboundary.ListSearch(request)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	plans, err := server.Responder.Store.ListPlans(request.Context(), domain.PlanID(after), limit, search)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	next := ""
	if len(plans) == limit {
		next = string(plans[len(plans)-1].ID)
	}
	httpboundary.WriteJSON(w, http.StatusOK, httpboundary.Page[domain.Plan]{Items: plans, NextCursor: next})
}

type createPlanView struct {
	Plan   domain.Plan      `json:"plan"`
	Draft  domain.PlanDraft `json:"draft"`
	Reused bool             `json:"reused"`
}

func createPlanRoute(r *routes.Blueprint, h *handler) {
	r.Post("", "", h.createPlanHandler,
		routing.Body[control.PlanCreate](),
		routing.JSON[createPlanView](200, 201),
		routing.Idempotency(),
	)
}

func (server *handler) createPlanHandler(w http.ResponseWriter, request *http.Request) {
	var input control.PlanCreate
	if err := httpboundary.DecodeJSON(request, &input); err != nil {
		server.WriteError(w, request, err)
		return
	}
	command, err := httpboundary.CommandFromRequest(request)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	result, reused, err := server.management.CreatePlan(request.Context(), httpboundary.Principal(request), command, input)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	status := http.StatusCreated
	if reused {
		status = http.StatusOK
	}
	httpboundary.WriteJSON(w, status, createPlanView{Plan: result.Plan, Draft: result.Draft, Reused: reused})
}
