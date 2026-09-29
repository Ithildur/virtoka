package serverid

import (
	"net/http"

	"github.com/Ithildur/EiluneKit/http/routes"
	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/panel/control"
	"github.com/Ithildur/virtoka/internal/panel/httpboundary"
	"github.com/Ithildur/virtoka/internal/panel/httpresource"
	"github.com/Ithildur/virtoka/internal/panel/routing"
	"github.com/Ithildur/virtoka/internal/panel/store"
)

type installImagesResponse struct {
	Items           []store.InstallImageOption `json:"items"`
	DefaultTimezone string                     `json:"default_timezone"`
}

type installResponse struct {
	Operation httpresource.ServerProductOperation `json:"operation"`
	Reused    bool                                `json:"reused"`
}

func listInstallImagesRoute(r *routes.Blueprint, h *handler) {
	r.Get("/install-images", "", h.listInstallImagesHandler, routing.JSON[installImagesResponse](200))
}
func (server *handler) listInstallImagesHandler(w http.ResponseWriter, request *http.Request) {
	summary, err := server.AuthorizeServer(request, domain.ActionServerInstall)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	items, err := server.Responder.Store.PreallocationImages(request.Context(), summary.Server.ID)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	httpboundary.WriteJSON(w, http.StatusOK, installImagesResponse{Items: items.Items, DefaultTimezone: items.DefaultTimezone})
}

func installPreallocationRoute(r *routes.Blueprint, h *handler) {
	r.Post("/actions/install", "", h.installPreallocationHandler, routing.Body[domain.InstallServerIntent](), routing.JSON[installResponse](200, 202), routing.Idempotency())
}
func (server *handler) installPreallocationHandler(w http.ResponseWriter, request *http.Request) {
	var input domain.InstallServerIntent
	if err := httpboundary.DecodeJSON(request, &input); err != nil {
		server.WriteError(w, request, err)
		return
	}
	command, err := httpboundary.CommandFromRequest(request)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	result, err := server.management.InstallPreallocation(request.Context(), httpboundary.Principal(request), command, domain.ServerID(request.PathValue("serverID")), input)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	status := http.StatusAccepted
	if result.Reused {
		status = http.StatusOK
	}
	httpboundary.WriteJSON(w, status, installResponse{Operation: httpresource.ProductOperation(result.Operation), Reused: result.Reused})
}

func cancelPreallocationRoute(r *routes.Blueprint, h *handler) {
	r.Delete("/preallocation", "", h.cancelPreallocationHandler, routing.JSON[domain.Server](200), routing.Idempotency())
}
func (server *handler) cancelPreallocationHandler(w http.ResponseWriter, request *http.Request) {
	actor := httpboundary.Principal(request)
	if actor.Role != domain.RoleAdministrator && actor.Role != domain.RoleOperator {
		server.WriteError(w, request, control.ErrForbidden)
		return
	}
	command, err := httpboundary.CommandFromRequest(request)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	result, _, err := server.management.CancelPreallocation(request.Context(), actor, command, domain.ServerID(request.PathValue("serverID")))
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	httpboundary.WriteJSON(w, http.StatusOK, result)
}
