package provisioningprofilerevisionid

import (
	"net/http"

	"github.com/Ithildur/EiluneKit/http/routes"
	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/panel/control"
	"github.com/Ithildur/virtoka/internal/panel/httpboundary"
	"github.com/Ithildur/virtoka/internal/panel/routing"
)

type retireProfileRevisionView struct {
	Retirement control.RevisionRetired `json:"retirement"`
	Reused     bool                    `json:"reused"`
}

func retireProfileRevisionRoute(r *routes.Blueprint, h *handler) {
	r.Post("/retire", "", h.retireProfileRevisionHandler,
		routing.Body[control.RetireRevision](),
		routing.JSON[retireProfileRevisionView](200),
		routing.Idempotency(),
	)
}

func (server *handler) retireProfileRevisionHandler(w http.ResponseWriter, request *http.Request) {
	var input control.RetireRevision
	if err := httpboundary.DecodeJSON(request, &input); err != nil {
		server.WriteError(w, request, err)
		return
	}
	command, err := httpboundary.CommandFromRequest(request)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	result, reused, err := server.management.RetireProfileRevision(request.Context(), httpboundary.Principal(request), command,
		domain.ProvisioningProfileRevisionID(request.PathValue("revisionID")), input)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	httpboundary.WriteJSON(w, http.StatusOK, retireProfileRevisionView{Retirement: result, Reused: reused})
}
