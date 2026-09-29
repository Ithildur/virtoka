package users

import (
	"net/http"

	"github.com/Ithildur/EiluneKit/http/routes"
	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/panel/control"
	"github.com/Ithildur/virtoka/internal/panel/httpboundary"
	"github.com/Ithildur/virtoka/internal/panel/routing"
)

func listUsersRoute(r *routes.Blueprint, h *handler) {
	r.Get("", "", h.listUsersHandler,
		routing.JSON[httpboundary.Page[domain.User]](200),
		routing.Query("cursor", "limit", "q", "match"),
	)
}

func (server *handler) listUsersHandler(w http.ResponseWriter, request *http.Request) {
	if err := httpboundary.RequireScope(request, "users:read"); err != nil {
		server.WriteError(w, request, err)
		return
	}
	actor := httpboundary.Principal(request)
	if actor.Role == domain.RoleUser {
		user, err := server.Responder.Store.GetPlatformUser(request.Context(), domain.UserID(actor.ID))
		if err != nil {
			server.WriteError(w, request, err)
			return
		}
		httpboundary.WriteJSON(w, http.StatusOK, httpboundary.Page[domain.User]{Items: []domain.User{user}})
		return
	}
	if err := httpboundary.RequireRole(request, "administrator", "operator", "support", "viewer"); err != nil {
		server.WriteError(w, request, err)
		return
	}
	after, limit, err := httpboundary.Pagination(request, 50, 200)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	search, err := httpboundary.ListSearch(request)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	users, err := server.Responder.Store.ListPlatformUsers(request.Context(), domain.UserID(after), limit, search)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	next := ""
	if len(users) == limit {
		next = string(users[len(users)-1].ID)
	}
	httpboundary.WriteJSON(w, http.StatusOK, httpboundary.Page[domain.User]{Items: users, NextCursor: next})
}

type createUserView struct {
	User   domain.User `json:"user"`
	Reused bool        `json:"reused"`
}

func createUserRoute(r *routes.Blueprint, h *handler) {
	r.Post("", "", h.createUserHandler,
		routing.Body[control.UserCreate](),
		routing.JSON[createUserView](200, 201),
		routing.Idempotency(),
	)
}

func (server *handler) createUserHandler(w http.ResponseWriter, request *http.Request) {
	var input control.UserCreate
	if err := httpboundary.DecodeJSON(request, &input); err != nil {
		server.WriteError(w, request, err)
		return
	}
	command, err := httpboundary.CommandFromRequest(request)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	user, reused, err := server.management.CreateUser(request.Context(), httpboundary.Principal(request), command, input)
	input.Password = ""
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	status := http.StatusCreated
	if reused {
		status = http.StatusOK
	}
	httpboundary.WriteJSON(w, status, createUserView{User: user, Reused: reused})
}
