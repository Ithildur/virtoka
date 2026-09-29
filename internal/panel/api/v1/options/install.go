package options

import (
	"net/http"

	"github.com/Ithildur/EiluneKit/http/routes"
	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/panel/httpboundary"
	"github.com/Ithildur/virtoka/internal/panel/routing"
	"github.com/Ithildur/virtoka/internal/panel/store"
)

func installResourcesRoute(r *routes.Blueprint, h *handler) {
	r.Get("/install-resources", "", h.installResourcesHandler,
		routing.JSON[store.InstallResources](200), routing.Query("host_id", "server_kind"))
}

type installImagesResponse struct {
	Items []store.InstallImageOption `json:"items"`
}

func installImagesRoute(r *routes.Blueprint, h *handler) {
	r.Get("/install-images", "", h.installImagesHandler,
		routing.JSON[installImagesResponse](200), routing.Query("host_id", "server_kind", "plan_revision_id", "storage_id"))
}

func (server *handler) installImagesHandler(w http.ResponseWriter, request *http.Request) {
	if err := httpboundary.RequireScope(request, "servers:write"); err != nil {
		server.WriteError(w, request, err)
		return
	}
	if err := httpboundary.RequireRole(request, "administrator", "operator"); err != nil {
		server.WriteError(w, request, err)
		return
	}
	hostID, err := httpboundary.PositiveHostID(request.URL.Query().Get("host_id"))
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	items, err := server.Responder.Store.InstallationImages(request.Context(), hostID,
		domain.ServerKind(request.URL.Query().Get("server_kind")), domain.PlanRevisionID(request.URL.Query().Get("plan_revision_id")), request.URL.Query().Get("storage_id"))
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	httpboundary.WriteJSON(w, http.StatusOK, installImagesResponse{Items: items})
}

func (server *handler) installResourcesHandler(w http.ResponseWriter, request *http.Request) {
	if err := httpboundary.RequireScope(request, "servers:write"); err != nil {
		server.WriteError(w, request, err)
		return
	}
	if err := httpboundary.RequireRole(request, "administrator", "operator"); err != nil {
		server.WriteError(w, request, err)
		return
	}
	hostID, err := httpboundary.PositiveHostID(request.URL.Query().Get("host_id"))
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	items, err := server.Responder.Store.InstallationResources(request.Context(), hostID, domain.ServerKind(request.URL.Query().Get("server_kind")))
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	httpboundary.WriteJSON(w, http.StatusOK, items)
}
