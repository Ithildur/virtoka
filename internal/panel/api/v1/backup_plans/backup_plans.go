package backupplans

import (
	"net/http"

	"github.com/Ithildur/EiluneKit/http/routes"
	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/panel/control"
	"github.com/Ithildur/virtoka/internal/panel/httpboundary"
	"github.com/Ithildur/virtoka/internal/panel/routing"
)

func listBackupPlansRoute(r *routes.Blueprint, h *handler) {
	r.Get("", "", h.listBackupPlansHandler,
		routing.JSON[httpboundary.Page[domain.BackupPlan]](200),
		routing.Query("cursor", "limit", "q", "match"),
	)
}

func (server *handler) listBackupPlansHandler(w http.ResponseWriter, request *http.Request) {
	if err := httpboundary.RequireScope(request, "backup_plans:read"); err != nil {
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
	items, err := server.Responder.Store.ListBackupPlans(request.Context(), domain.BackupPlanID(after), limit, search)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	next := ""
	if len(items) == limit {
		next = string(items[len(items)-1].ID)
	}
	httpboundary.WriteJSON(w, http.StatusOK, httpboundary.Page[domain.BackupPlan]{Items: items, NextCursor: next})
}

type createBackupPlanView struct {
	Plan   domain.BackupPlan      `json:"plan"`
	Draft  domain.BackupPlanDraft `json:"draft"`
	Reused bool                   `json:"reused"`
}

func createBackupPlanRoute(r *routes.Blueprint, h *handler) {
	r.Post("", "", h.createBackupPlanHandler,
		routing.Body[control.BackupPlanCreate](),
		routing.JSON[createBackupPlanView](200, 201),
		routing.Idempotency(),
	)
}

func (server *handler) createBackupPlanHandler(w http.ResponseWriter, request *http.Request) {
	var input control.BackupPlanCreate
	if err := httpboundary.DecodeJSON(request, &input); err != nil {
		server.WriteError(w, request, err)
		return
	}
	command, err := httpboundary.CommandFromRequest(request)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	result, reused, err := server.management.CreateBackupPlan(request.Context(), httpboundary.Principal(request), command, input)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	status := http.StatusCreated
	if reused {
		status = http.StatusOK
	}
	httpboundary.WriteJSON(w, status, createBackupPlanView{Plan: result.Plan, Draft: result.Draft, Reused: reused})
}
