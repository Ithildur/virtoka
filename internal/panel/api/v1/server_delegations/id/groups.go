package serverdelegationid

import (
	"github.com/Ithildur/EiluneKit/http/routes"
	domain "github.com/Ithildur/virtoka/internal/domain"
	"net/http"

	"github.com/Ithildur/virtoka/internal/panel/control"
	"github.com/Ithildur/virtoka/internal/panel/httpboundary"
	"github.com/Ithildur/virtoka/internal/panel/routing"
)

type revokeServerDelegationView struct {
	Delegation domain.ServerDelegation `json:"delegation"`
	Reused     bool                    `json:"reused"`
}

func revokeServerDelegationRoute(r *routes.Blueprint, h *handler) {
	r.Delete("", "", h.revokeServerDelegationHandler,
		routing.Body[control.ServerDelegationRevoke](),
		routing.JSON[revokeServerDelegationView](200),
		routing.Idempotency(),
	)
}

func (server *handler) revokeServerDelegationHandler(w http.ResponseWriter, request *http.Request) {
	var input control.ServerDelegationRevoke
	command, ok := server.DecodeGroupCommand(w, request, &input)
	if !ok {
		return
	}
	delegation, reused, err := server.management.RevokeServerDelegation(request.Context(), httpboundary.Principal(request), command,
		request.PathValue("delegationID"), input)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	httpboundary.WriteJSON(w, http.StatusOK, revokeServerDelegationView{Delegation: delegation, Reused: reused})
}
