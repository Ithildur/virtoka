package httpresource

import (
	"net/http"

	"github.com/Ithildur/virtoka/internal/domain"
)

// CreatedOrOK selects the success status for a new or reused idempotent command.
func CreatedOrOK(reused bool) int {
	if reused {
		return http.StatusOK
	}
	return http.StatusCreated
}

// NextInvitationCursor returns the last invitation identity for a full page.
func NextInvitationCursor(invitations []domain.GroupInvitation, limit int) string {
	if len(invitations) == limit {
		return invitations[len(invitations)-1].ID
	}
	return ""
}
