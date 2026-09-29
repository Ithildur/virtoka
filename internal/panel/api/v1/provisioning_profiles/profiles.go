package provisioningprofiles

import (
	"net/http"

	"github.com/Ithildur/EiluneKit/http/routes"
	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/panel/control"
	"github.com/Ithildur/virtoka/internal/panel/httpboundary"
	"github.com/Ithildur/virtoka/internal/panel/routing"
)

func listProfilesRoute(r *routes.Blueprint, h *handler) {
	r.Get("", "", h.listProfilesHandler,
		routing.JSON[httpboundary.Page[domain.ProvisioningProfile]](200),
		routing.Query("cursor", "limit", "q", "match"),
	)
}

func (server *handler) listProfilesHandler(w http.ResponseWriter, request *http.Request) {
	if err := httpboundary.RequireScope(request, "profiles:read"); err != nil {
		server.WriteError(w, request, err)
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
	profiles, err := server.Responder.Store.ListProvisioningProfiles(request.Context(), domain.ProvisioningProfileID(after), limit, search)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	next := ""
	if len(profiles) == limit {
		next = string(profiles[len(profiles)-1].ID)
	}
	httpboundary.WriteJSON(w, http.StatusOK, httpboundary.Page[domain.ProvisioningProfile]{Items: profiles, NextCursor: next})
}

type createProfileView struct {
	Profile domain.ProvisioningProfile      `json:"profile"`
	Draft   domain.ProvisioningProfileDraft `json:"draft"`
	Reused  bool                            `json:"reused"`
}

func createProfileRoute(r *routes.Blueprint, h *handler) {
	r.Post("", "", h.createProfileHandler,
		routing.Body[control.ProfileCreate](),
		routing.JSON[createProfileView](200, 201),
		routing.Idempotency(),
	)
}

func (server *handler) createProfileHandler(w http.ResponseWriter, request *http.Request) {
	var input control.ProfileCreate
	if err := httpboundary.DecodeJSON(request, &input); err != nil {
		server.WriteError(w, request, err)
		return
	}
	command, err := httpboundary.CommandFromRequest(request)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	result, reused, err := server.management.CreateProfile(request.Context(), httpboundary.Principal(request), command, input)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	status := http.StatusCreated
	if reused {
		status = http.StatusOK
	}
	httpboundary.WriteJSON(w, status, createProfileView{Profile: result.Profile, Draft: result.Draft, Reused: reused})
}
