package auth

import (
	"net/http"

	"github.com/Ithildur/EiluneKit/http/routes"
	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/panel/control"
	"github.com/Ithildur/virtoka/internal/panel/httpboundary"
	"github.com/Ithildur/virtoka/internal/panel/httpresource"
	"github.com/Ithildur/virtoka/internal/panel/routing"
)

func getOwnMailPreferenceRoute(r *routes.Blueprint, h *handler) {
	r.Get("/notifications", "", h.getOwnMailPreferenceHandler,
		routing.JSON[domain.MailPreference](200),
	)
}

func (server *handler) getOwnMailPreferenceHandler(w http.ResponseWriter, request *http.Request) {
	actor := httpboundary.AccountPrincipal(request)
	preference, err := server.notifications.GetMailPreference(request.Context(), actor, domain.UserID(actor.ID))
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	httpboundary.WriteJSON(w, http.StatusOK, preference)
}

func setOwnMailPreferenceRoute(r *routes.Blueprint, h *handler) {
	r.Put("/notifications", "", h.setOwnMailPreferenceHandler,
		routing.Body[control.MailPreferenceChange](), routing.JSON[httpresource.MailPreferenceChangeView](200), routing.Idempotency())
}

func (server *handler) setOwnMailPreferenceHandler(w http.ResponseWriter, request *http.Request) {
	server.SetMailPreferenceFor(w, request, domain.UserID(httpboundary.AccountPrincipal(request).ID))
}
