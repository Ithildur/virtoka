package backuprepositorieid

import (
	"net/http"
	"strconv"

	"github.com/Ithildur/EiluneKit/http/routes"
	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/panel/control"
	"github.com/Ithildur/virtoka/internal/panel/httpboundary"
	"github.com/Ithildur/virtoka/internal/panel/routing"
)

func getBackupRepositoryRoute(r *routes.Blueprint, h *handler) {
	r.Get("", "", h.getBackupRepositoryHandler,
		routing.JSON[domain.BackupRepositoryView](200),
	)
}

func (server *handler) getBackupRepositoryHandler(w http.ResponseWriter, request *http.Request) {
	if err := server.RequireProviderRead(request); err != nil {
		server.WriteError(w, request, err)
		return
	}
	item, err := server.Responder.Store.GetBackupRepository(request.Context(),
		domain.BackupRepositoryID(request.PathValue("repositoryID")))
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	httpboundary.WriteJSON(w, http.StatusOK, item)
}

func listBackupRepositoryRevisionsRoute(r *routes.Blueprint, h *handler) {
	r.Get("/revisions", "", h.listBackupRepositoryRevisionsHandler,
		routing.JSON[httpboundary.Page[domain.BackupRepositoryRevision]](200),
		routing.Query("cursor", "limit"),
	)
}

func (server *handler) listBackupRepositoryRevisionsHandler(w http.ResponseWriter, request *http.Request) {
	if err := server.RequireProviderRead(request); err != nil {
		server.WriteError(w, request, err)
		return
	}
	afterNumber, limit, err := httpboundary.NumericPagination(request, 50, 200)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	items, err := server.Responder.Store.ListBackupRepositoryRevisions(request.Context(),
		domain.BackupRepositoryID(request.PathValue("repositoryID")), afterNumber, limit)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	next := ""
	if len(items) == limit {
		next = strconv.FormatUint(items[len(items)-1].Number, 10)
	}
	httpboundary.WriteJSON(w, http.StatusOK, httpboundary.Page[domain.BackupRepositoryRevision]{Items: items, NextCursor: next})
}

type publishBackupRepositoryRevisionView struct {
	Revision domain.BackupRepositoryRevision `json:"revision"`
	Reused   bool                            `json:"reused"`
}

func publishBackupRepositoryRevisionRoute(r *routes.Blueprint, h *handler) {
	r.Post("/revisions", "", h.publishBackupRepositoryRevisionHandler,
		routing.Body[control.BackupRepositoryRevisionCreate](),
		routing.JSON[publishBackupRepositoryRevisionView](200, 201),
		routing.Idempotency(),
	)
}

func (server *handler) publishBackupRepositoryRevisionHandler(w http.ResponseWriter, request *http.Request) {
	var input control.BackupRepositoryRevisionCreate
	if err := httpboundary.DecodeJSON(request, &input); err != nil {
		server.WriteError(w, request, err)
		return
	}
	command, err := httpboundary.CommandFromRequest(request)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	revision, reused, err := server.management.PublishBackupRepositoryRevision(request.Context(),
		httpboundary.Principal(request), command, domain.BackupRepositoryID(request.PathValue("repositoryID")), input)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	status := http.StatusCreated
	if reused {
		status = http.StatusOK
	}
	httpboundary.WriteJSON(w, status, publishBackupRepositoryRevisionView{Revision: revision, Reused: reused})
}
