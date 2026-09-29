package users

import (
	"net/http"

	"github.com/Ithildur/EiluneKit/http/routes"
	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/panel/control"
	"github.com/Ithildur/virtoka/internal/panel/httpboundary"
	"github.com/Ithildur/virtoka/internal/panel/routing"
)

type changeUsersLifecycleView struct {
	Users  []domain.User `json:"users"`
	Reused bool          `json:"reused"`
}

func changeUsersLifecycleRoute(r *routes.Blueprint, h *handler) {
	r.Post("/batch/lifecycle", "", h.changeUsersLifecycleHandler,
		routing.Body[control.UserLifecycleBatchChange](),
		routing.JSON[changeUsersLifecycleView](200),
		routing.Idempotency(),
	)
}

func (h *handler) changeUsersLifecycleHandler(w http.ResponseWriter, request *http.Request) {
	var input control.UserLifecycleBatchChange
	if err := httpboundary.DecodeJSON(request, &input); err != nil {
		h.WriteError(w, request, err)
		return
	}
	command, err := httpboundary.CommandFromRequest(request)
	if err != nil {
		h.WriteError(w, request, err)
		return
	}
	users, reused, err := h.management.ChangeUsersLifecycle(request.Context(), httpboundary.Principal(request), command, input)
	if err != nil {
		h.WriteError(w, request, err)
		return
	}
	httpboundary.WriteJSON(w, http.StatusOK, changeUsersLifecycleView{Users: users, Reused: reused})
}
