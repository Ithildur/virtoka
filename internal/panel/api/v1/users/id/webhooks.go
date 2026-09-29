package userid

import (
	"net/http"

	"github.com/Ithildur/EiluneKit/http/routes"
	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/panel/control"
	"github.com/Ithildur/virtoka/internal/panel/httpboundary"
	"github.com/Ithildur/virtoka/internal/panel/httpresource"
	"github.com/Ithildur/virtoka/internal/panel/routing"
)

func getUserMailPreferenceRoute(r *routes.Blueprint, h *handler) {
	r.Get("/notifications", "", h.getUserMailPreferenceHandler,
		routing.JSON[domain.MailPreference](200),
	)
}

func (server *handler) getUserMailPreferenceHandler(w http.ResponseWriter, request *http.Request) {
	preference, err := server.notifications.GetMailPreference(request.Context(), httpboundary.Principal(request), domain.UserID(request.PathValue("userID")))
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	httpboundary.WriteJSON(w, http.StatusOK, preference)
}

func setUserMailPreferenceRoute(r *routes.Blueprint, h *handler) {
	r.Put("/notifications", "", h.setUserMailPreferenceHandler,
		routing.Body[control.MailPreferenceChange](), routing.JSON[httpresource.MailPreferenceChangeView](200), routing.Idempotency())
}

func (server *handler) setUserMailPreferenceHandler(w http.ResponseWriter, request *http.Request) {
	server.SetMailPreferenceFor(w, request, domain.UserID(request.PathValue("userID")))
}
