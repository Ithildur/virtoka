package groupinvitationid

import (
	"github.com/Ithildur/EiluneKit/http/routes"
	domain "github.com/Ithildur/virtoka/internal/domain"
	"net/http"

	"github.com/Ithildur/virtoka/internal/panel/control"
	"github.com/Ithildur/virtoka/internal/panel/httpboundary"
	"github.com/Ithildur/virtoka/internal/panel/routing"
)

type respondGroupInvitationView struct {
	Invitation domain.GroupInvitation  `json:"invitation"`
	Membership *domain.GroupMembership `json:"membership" jsonschema:"nullable"`
	Reused     bool                    `json:"reused"`
}

func respondGroupInvitationRoute(r *routes.Blueprint, h *handler) {
	r.Post("/response", "", h.respondGroupInvitationHandler,
		routing.Body[control.GroupInvitationRespond](),
		routing.JSON[respondGroupInvitationView](200),
		routing.Idempotency(),
	)
}

func (server *handler) respondGroupInvitationHandler(w http.ResponseWriter, request *http.Request) {
	var input control.GroupInvitationRespond
	command, ok := server.DecodeGroupCommand(w, request, &input)
	if !ok {
		return
	}
	result, reused, err := server.management.RespondGroupInvitation(request.Context(), httpboundary.Principal(request), command,
		request.PathValue("invitationID"), input)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	httpboundary.WriteJSON(w, http.StatusOK, respondGroupInvitationView{Invitation: result.Invitation, Membership: result.Membership, Reused: reused})
}
