package serverbatches

import (
	"github.com/Ithildur/EiluneKit/http/routes"
	store "github.com/Ithildur/virtoka/internal/panel/store"
	"net/http"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/panel/control"
	"github.com/Ithildur/virtoka/internal/panel/httpboundary"
	"github.com/Ithildur/virtoka/internal/panel/routing"
)

type listBatchReinstallImagesView struct {
	Items []store.InstallImageOption `json:"items"`
}

func listBatchReinstallImagesRoute(r *routes.Blueprint, h *handler) {
	r.Get("/reinstall-images", "", h.listBatchReinstallImagesHandler,
		routing.JSON[listBatchReinstallImagesView](200),
		routes.Parameters(routes.Parameter{Name: "server_id", In: routes.ParameterQuery, Required: true, Schema: routes.SchemaOf[[]string]("")}))
}

func (server *handler) listBatchReinstallImagesHandler(w http.ResponseWriter, request *http.Request) {
	if err := httpboundary.RequireScope(request, "servers:write"); err != nil {
		server.WriteError(w, request, err)
		return
	}
	rawIDs := request.URL.Query()["server_id"]
	if len(rawIDs) == 0 || len(rawIDs) > 50 {
		server.WriteError(w, request, httpboundary.Error{Code: httpboundary.HTTPErrorValidationFailed, Message: "batch must contain 1 to 50 Servers", Status: http.StatusBadRequest})
		return
	}
	ids := make([]domain.ServerID, 0, len(rawIDs))
	for _, rawID := range rawIDs {
		id := domain.ServerID(rawID)
		facts, err := server.Responder.Store.ServerAccessFacts(request.Context(), id, httpboundary.RequestTime(), httpboundary.Principal(request))
		if err != nil {
			server.WriteError(w, request, err)
			return
		}
		if err := control.AuthorizeServer(httpboundary.Principal(request), facts, domain.ActionServerReinstall); err != nil {
			server.WriteError(w, request, err)
			return
		}
		ids = append(ids, id)
	}
	items, err := server.Responder.Store.CommonReinstallImages(request.Context(), ids)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	httpboundary.WriteJSON(w, http.StatusOK, listBatchReinstallImagesView{Items: items})
}
