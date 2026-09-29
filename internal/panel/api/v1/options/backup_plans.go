package options

import (
	"github.com/Ithildur/EiluneKit/http/routes"
	store "github.com/Ithildur/virtoka/internal/panel/store"
	"net/http"

	"github.com/Ithildur/virtoka/internal/panel/httpboundary"
	"github.com/Ithildur/virtoka/internal/panel/routing"
)

type listBackupPlanRevisionOptionsView struct {
	Items []store.BackupPlanRevisionOption `json:"items"`
}

func listBackupPlanRevisionOptionsRoute(r *routes.Blueprint, h *handler) {
	r.Get("/backup-plan-revisions", "", h.listBackupPlanRevisionOptionsHandler,
		routing.JSON[listBackupPlanRevisionOptionsView](200),
		routing.Query("q"),
	)
}

func (server *handler) listBackupPlanRevisionOptionsHandler(w http.ResponseWriter, request *http.Request) {
	if err := httpboundary.RequireScope(request, "servers:write"); err != nil {
		server.WriteError(w, request, err)
		return
	}
	if err := httpboundary.RequireRole(request, "administrator", "operator"); err != nil {
		server.WriteError(w, request, err)
		return
	}
	items, err := server.Responder.Store.SearchActiveBackupPlanRevisions(request.Context(), request.URL.Query().Get("q"), 50)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	httpboundary.WriteJSON(w, http.StatusOK, listBackupPlanRevisionOptionsView{Items: items})
}
