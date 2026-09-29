package options

import (
	"github.com/Ithildur/EiluneKit/http/routes"
	store "github.com/Ithildur/virtoka/internal/panel/store"
	"net/http"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/panel/httpboundary"
	"github.com/Ithildur/virtoka/internal/panel/routing"
)

type listUserOptionsView struct {
	Items []store.UserOption `json:"items"`
}

func listUserOptionsRoute(r *routes.Blueprint, h *handler) {
	r.Get("/users", "", h.listUserOptionsHandler,
		routing.JSON[listUserOptionsView](200),
		routing.Query("q"),
	)
}

func (server *handler) listUserOptionsHandler(w http.ResponseWriter, request *http.Request) {
	if err := httpboundary.RequireScope(request, "servers:write"); err != nil {
		server.WriteError(w, request, err)
		return
	}
	if err := httpboundary.RequireRole(request, "administrator", "operator"); err != nil {
		server.WriteError(w, request, err)
		return
	}
	items, err := server.Responder.Store.SearchActiveUsers(request.Context(), request.URL.Query().Get("q"), 50)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	httpboundary.WriteJSON(w, http.StatusOK, listUserOptionsView{Items: items})
}

type listUserSSHKeyOptionsView struct {
	Items []domain.UserSSHKey `json:"items"`
}

func listUserSSHKeyOptionsRoute(r *routes.Blueprint, h *handler) {
	r.Get("/users/{userID}/ssh-keys", "", h.listUserSSHKeyOptionsHandler,
		routing.JSON[listUserSSHKeyOptionsView](200),
	)
}

func (server *handler) listUserSSHKeyOptionsHandler(w http.ResponseWriter, request *http.Request) {
	if err := httpboundary.RequireScope(request, "servers:write"); err != nil {
		server.WriteError(w, request, err)
		return
	}
	if err := httpboundary.RequireRole(request, "administrator", "operator"); err != nil {
		server.WriteError(w, request, err)
		return
	}
	items, err := server.Responder.Store.ListUserSSHKeys(request.Context(), domain.UserID(request.PathValue("userID")))
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	httpboundary.WriteJSON(w, http.StatusOK, listUserSSHKeyOptionsView{Items: items})
}
