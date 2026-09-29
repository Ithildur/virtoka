package backuprepositories

import (
	"net/http"

	"github.com/Ithildur/EiluneKit/http/routes"
	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/panel/control"
	"github.com/Ithildur/virtoka/internal/panel/httpboundary"
	"github.com/Ithildur/virtoka/internal/panel/routing"
)

func listBackupRepositoriesRoute(r *routes.Blueprint, h *handler) {
	r.Get("", "", h.listBackupRepositoriesHandler,
		routing.JSON[httpboundary.Page[domain.BackupRepositoryView]](200),
		routing.Query("cursor", "host_id", "limit"),
	)
}

func (server *handler) listBackupRepositoriesHandler(w http.ResponseWriter, request *http.Request) {
	if err := server.RequireProviderRead(request); err != nil {
		server.WriteError(w, request, err)
		return
	}
	after, limit, err := httpboundary.Pagination(request, 50, 200)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	var hostID domain.HostID
	if raw := request.URL.Query().Get("host_id"); raw != "" {
		hostID, err = httpboundary.PositiveHostID(raw)
		if err != nil {
			server.WriteError(w, request, err)
			return
		}
	}
	items, err := server.Responder.Store.ListBackupRepositories(request.Context(), hostID,
		domain.BackupRepositoryID(after), limit)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	next := ""
	if len(items) == limit {
		next = string(items[len(items)-1].ID)
	}
	httpboundary.WriteJSON(w, http.StatusOK, httpboundary.Page[domain.BackupRepositoryView]{Items: items, NextCursor: next})
}

type createBackupRepositoryView struct {
	BackupRepository domain.BackupRepositoryView `json:"backup_repository"`
	Reused           bool                        `json:"reused"`
}

func createBackupRepositoryRoute(r *routes.Blueprint, h *handler) {
	r.Post("", "", h.createBackupRepositoryHandler,
		routing.Body[control.BackupRepositoryCreate](),
		routing.JSON[createBackupRepositoryView](200, 201),
		routing.Idempotency(),
	)
}

func (server *handler) createBackupRepositoryHandler(w http.ResponseWriter, request *http.Request) {
	var input control.BackupRepositoryCreate
	if err := httpboundary.DecodeJSON(request, &input); err != nil {
		server.WriteError(w, request, err)
		return
	}
	command, err := httpboundary.CommandFromRequest(request)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	result, reused, err := server.management.CreateBackupRepository(request.Context(), httpboundary.Principal(request), command, input)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	status := http.StatusCreated
	if reused {
		status = http.StatusOK
	}
	httpboundary.WriteJSON(w, status, createBackupRepositoryView{BackupRepository: result, Reused: reused})
}
