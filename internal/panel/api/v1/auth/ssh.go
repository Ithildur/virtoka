package auth

import (
	"net/http"

	"github.com/Ithildur/EiluneKit/http/routes"
	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/panel/control"
	"github.com/Ithildur/virtoka/internal/panel/httpboundary"
	"github.com/Ithildur/virtoka/internal/panel/routing"
)

type userSSHKeyInput struct {
	Name      string `json:"name"`
	PublicKey string `json:"public_key"`
}

func browserUser(request *http.Request) (domain.AuthPrincipal, error) {
	identity := httpboundary.Principal(request)
	if identity.SessionID == "" || identity.Kind != domain.PrincipalKindUser || identity.ID == "" {
		return domain.AuthPrincipal{}, control.ErrForbidden
	}
	return identity, nil
}

type listOwnSSHKeysView struct {
	Items []domain.UserSSHKey `json:"items"`
}

func listOwnSSHKeysRoute(r *routes.Blueprint, h *handler) {
	r.Get("/ssh-keys", "", h.listOwnSSHKeysHandler,
		routing.JSON[listOwnSSHKeysView](200),
	)
}

func (server *handler) listOwnSSHKeysHandler(w http.ResponseWriter, request *http.Request) {
	identity, err := browserUser(request)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	keys, err := server.Responder.Store.ListUserSSHKeys(request.Context(), domain.UserID(identity.ID))
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	httpboundary.WriteJSON(w, http.StatusOK, listOwnSSHKeysView{Items: keys})
}

type createOwnSSHKeyView struct {
	Key domain.UserSSHKey `json:"key"`
}

func createOwnSSHKeyRoute(r *routes.Blueprint, h *handler) {
	r.Post("/ssh-keys", "", h.createOwnSSHKeyHandler,
		routing.Body[userSSHKeyInput](),
		routing.JSON[createOwnSSHKeyView](201),
	)
}

func (server *handler) createOwnSSHKeyHandler(w http.ResponseWriter, request *http.Request) {
	identity, err := browserUser(request)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	var input userSSHKeyInput
	if err := httpboundary.DecodeJSON(request, &input); err != nil {
		server.WriteError(w, request, err)
		return
	}
	key, err := server.Responder.Store.CreateUserSSHKey(request.Context(), domain.UserID(identity.ID),
		input.Name, input.PublicKey, domain.PrincipalRef{Kind: identity.Kind, ID: identity.ID, Role: identity.Role},
		httpboundary.RequestID(request.Context()))
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	httpboundary.WriteJSON(w, http.StatusCreated, createOwnSSHKeyView{Key: key})
}

func revokeOwnSSHKeyRoute(r *routes.Blueprint, h *handler) {
	r.Delete("/ssh-keys/{keyID}", "", h.revokeOwnSSHKeyHandler,
		routing.Empty(204),
	)
}

func (server *handler) revokeOwnSSHKeyHandler(w http.ResponseWriter, request *http.Request) {
	identity, err := browserUser(request)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	if err := server.Responder.Store.RevokeUserSSHKey(request.Context(), domain.UserID(identity.ID),
		request.PathValue("keyID"), domain.PrincipalRef{Kind: identity.Kind, ID: identity.ID, Role: identity.Role},
		httpboundary.RequestID(request.Context())); err != nil {
		server.WriteError(w, request, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
