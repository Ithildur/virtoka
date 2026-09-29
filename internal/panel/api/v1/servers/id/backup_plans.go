package serverid

import (
	"errors"
	"net/http"

	"github.com/Ithildur/EiluneKit/http/routes"
	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/panel/control"
	"github.com/Ithildur/virtoka/internal/panel/httpboundary"
	"github.com/Ithildur/virtoka/internal/panel/routing"
	"github.com/Ithildur/virtoka/internal/panel/store"
)

type getServerBackupPlanView struct {
	Assignment *domain.ServerBackupPlanAssignment `json:"assignment" jsonschema:"nullable"`
	Revision   *domain.BackupPlanRevision         `json:"revision,omitzero"`
	Plan       *domain.BackupPlan                 `json:"plan,omitzero"`
}

func getServerBackupPlanRoute(r *routes.Blueprint, h *handler) {
	r.Get("/backup-plan", "", h.getServerBackupPlanHandler,
		routing.JSON[getServerBackupPlanView](200),
	)
}

func (server *handler) getServerBackupPlanHandler(w http.ResponseWriter, request *http.Request) {
	serverID, err := server.AuthorizeServerRead(request)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	assignment, err := server.Responder.Store.CurrentBackupPlanAssignment(request.Context(), serverID, httpboundary.RequestTime())
	if errors.Is(err, store.ErrNotFound) {
		httpboundary.WriteJSON(w, http.StatusOK, getServerBackupPlanView{})
		return
	}
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	revision, err := server.Responder.Store.GetBackupPlanRevision(request.Context(), assignment.BackupPlanRevisionID)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	plan, err := server.Responder.Store.GetBackupPlan(request.Context(), revision.PlanID)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	httpboundary.WriteJSON(w, http.StatusOK, getServerBackupPlanView{Assignment: &assignment, Revision: &revision, Plan: &plan})
}

type assignServerBackupPlanView struct {
	Assignment domain.ServerBackupPlanAssignment `json:"assignment"`
	Reused     bool                              `json:"reused"`
}

func assignServerBackupPlanRoute(r *routes.Blueprint, h *handler) {
	r.Put("/backup-plan", "", h.assignServerBackupPlanHandler,
		routing.Body[control.ServerBackupPlanChange](),
		routing.JSON[assignServerBackupPlanView](200),
		routing.Idempotency(),
	)
}

func (server *handler) assignServerBackupPlanHandler(w http.ResponseWriter, request *http.Request) {
	var input control.ServerBackupPlanChange
	if err := httpboundary.DecodeJSON(request, &input); err != nil {
		server.WriteError(w, request, err)
		return
	}
	command, err := httpboundary.CommandFromRequest(request)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	assignment, reused, err := server.management.AssignServerBackupPlan(request.Context(), httpboundary.Principal(request), command,
		domain.ServerID(request.PathValue("serverID")), input)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	httpboundary.WriteJSON(w, http.StatusOK, assignServerBackupPlanView{Assignment: assignment, Reused: reused})
}
