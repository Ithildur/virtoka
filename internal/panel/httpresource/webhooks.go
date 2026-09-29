package httpresource

import (
	"net/http"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/panel/control"
	"github.com/Ithildur/virtoka/internal/panel/httpboundary"
)

// MailPreferenceChangeView is the result of an idempotent preference change.
type MailPreferenceChangeView struct {
	Preference domain.MailPreference `json:"preference"`
	Reused     bool                  `json:"reused"`
}

// SetMailPreferenceFor executes an idempotent mail preference change.
func (server *MailPreferences) SetMailPreferenceFor(w http.ResponseWriter, request *http.Request, userID domain.UserID) {
	var input control.MailPreferenceChange
	if err := httpboundary.DecodeJSON(request, &input); err != nil {
		server.WriteError(w, request, err)
		return
	}
	command, err := httpboundary.CommandFromRequest(request)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	preference, reused, err := server.Notifications.SetMailPreference(request.Context(), httpboundary.Principal(request), command, userID, input)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	httpboundary.WriteJSON(w, http.StatusOK, MailPreferenceChangeView{Preference: preference, Reused: reused})
}
