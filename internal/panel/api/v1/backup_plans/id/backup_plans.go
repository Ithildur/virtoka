package backupplanid

import (
	"net/http"
	"strconv"

	"github.com/Ithildur/EiluneKit/http/routes"
	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/panel/control"
	"github.com/Ithildur/virtoka/internal/panel/httpboundary"
	"github.com/Ithildur/virtoka/internal/panel/routing"
)

func getBackupPlanRoute(r *routes.Blueprint, h *handler) {
	r.Get("", "", h.getBackupPlanHandler,
		routing.JSON[domain.BackupPlan](200),
	)
}

func (server *handler) getBackupPlanHandler(w http.ResponseWriter, request *http.Request) {
	if err := requireBackupPlanRead(request); err != nil {
		server.WriteError(w, request, err)
		return
	}
	item, err := server.Responder.Store.GetBackupPlan(request.Context(), domain.BackupPlanID(request.PathValue("planID")))
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	httpboundary.WriteJSON(w, http.StatusOK, item)
}

func getBackupPlanDraftRoute(r *routes.Blueprint, h *handler) {
	r.Get("/draft", "", h.getBackupPlanDraftHandler,
		routing.JSON[domain.BackupPlanDraft](200),
	)
}

func (server *handler) getBackupPlanDraftHandler(w http.ResponseWriter, request *http.Request) {
	if err := requireBackupPlanRead(request); err != nil {
		server.WriteError(w, request, err)
		return
	}
	item, err := server.Responder.Store.GetBackupPlanDraft(request.Context(), domain.BackupPlanID(request.PathValue("planID")))
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	httpboundary.WriteJSON(w, http.StatusOK, item)
}

func listBackupPlanRevisionsRoute(r *routes.Blueprint, h *handler) {
	r.Get("/revisions", "", h.listBackupPlanRevisionsHandler,
		routing.JSON[httpboundary.Page[domain.BackupPlanRevision]](200),
		routing.Query("cursor", "limit"),
	)
}

func (server *handler) listBackupPlanRevisionsHandler(w http.ResponseWriter, request *http.Request) {
	if err := requireBackupPlanRead(request); err != nil {
		server.WriteError(w, request, err)
		return
	}
	after, limit, err := httpboundary.NumericPagination(request, 100, 200)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	items, err := server.Responder.Store.ListBackupPlanRevisions(request.Context(), domain.BackupPlanID(request.PathValue("planID")), after, limit)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	next := ""
	if len(items) == limit {
		next = strconv.FormatUint(items[len(items)-1].Number, 10)
	}
	httpboundary.WriteJSON(w, http.StatusOK, httpboundary.Page[domain.BackupPlanRevision]{Items: items, NextCursor: next})
}

func requireBackupPlanRead(request *http.Request) error {
	if err := httpboundary.RequireScope(request, "backup_plans:read"); err != nil {
		return err
	}
	return httpboundary.RequireRole(request, "administrator", "operator", "support", "viewer")
}

type updateBackupPlanDraftView struct {
	Draft  domain.BackupPlanDraft `json:"draft"`
	Reused bool                   `json:"reused"`
}

func updateBackupPlanDraftRoute(r *routes.Blueprint, h *handler) {
	r.Patch("/draft", "", h.updateBackupPlanDraftHandler,
		routing.Body[control.BackupPlanDraftUpdate](),
		routing.JSON[updateBackupPlanDraftView](200),
		routing.Idempotency(),
	)
}

func (server *handler) updateBackupPlanDraftHandler(w http.ResponseWriter, request *http.Request) {
	var input control.BackupPlanDraftUpdate
	if err := httpboundary.DecodeJSON(request, &input); err != nil {
		server.WriteError(w, request, err)
		return
	}
	command, err := httpboundary.CommandFromRequest(request)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	draft, reused, err := server.management.UpdateBackupPlanDraft(request.Context(), httpboundary.Principal(request), command,
		domain.BackupPlanID(request.PathValue("planID")), input)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	httpboundary.WriteJSON(w, http.StatusOK, updateBackupPlanDraftView{Draft: draft, Reused: reused})
}

type publishBackupPlanView struct {
	Revision domain.BackupPlanRevision `json:"revision"`
	Reused   bool                      `json:"reused"`
}

func publishBackupPlanRoute(r *routes.Blueprint, h *handler) {
	r.Post("/publish", "", h.publishBackupPlanHandler,
		routing.Body[control.PublishDraft](),
		routing.JSON[publishBackupPlanView](200, 201),
		routing.Idempotency(),
	)
}

func (server *handler) publishBackupPlanHandler(w http.ResponseWriter, request *http.Request) {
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
	revision, reused, err := server.management.PublishBackupPlan(request.Context(), httpboundary.Principal(request), command,
		domain.BackupPlanID(request.PathValue("planID")), input)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	status := http.StatusCreated
	if reused {
		status = http.StatusOK
	}
	httpboundary.WriteJSON(w, status, publishBackupPlanView{Revision: revision, Reused: reused})
}
