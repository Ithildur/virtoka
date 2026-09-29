package provisioningprofileid

import (
	"net/http"
	"strconv"

	"github.com/Ithildur/EiluneKit/http/routes"
	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/panel/control"
	"github.com/Ithildur/virtoka/internal/panel/httpboundary"
	"github.com/Ithildur/virtoka/internal/panel/routing"
)

func getProfileRoute(r *routes.Blueprint, h *handler) {
	r.Get("", "", h.getProfileHandler,
		routing.JSON[domain.ProvisioningProfile](200),
	)
}

func (server *handler) getProfileHandler(w http.ResponseWriter, request *http.Request) {
	if err := httpboundary.RequireScope(request, "profiles:read"); err != nil {
		server.WriteError(w, request, err)
		return
	}
	if err := httpboundary.RequireRole(request, "administrator", "operator", "support", "viewer"); err != nil {
		server.WriteError(w, request, err)
		return
	}
	profile, err := server.Responder.Store.GetProvisioningProfile(request.Context(), domain.ProvisioningProfileID(request.PathValue("profileID")))
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	httpboundary.WriteJSON(w, http.StatusOK, profile)
}

func listProfileRevisionsRoute(r *routes.Blueprint, h *handler) {
	r.Get("/revisions", "", h.listProfileRevisionsHandler,
		routing.JSON[httpboundary.Page[domain.ProvisioningProfileRevision]](200),
		routing.Query("cursor", "limit"),
	)
}

func (server *handler) listProfileRevisionsHandler(w http.ResponseWriter, request *http.Request) {
	if err := httpboundary.RequireScope(request, "profiles:read"); err != nil {
		server.WriteError(w, request, err)
		return
	}
	if err := httpboundary.RequireRole(request, "administrator", "operator", "support", "viewer"); err != nil {
		server.WriteError(w, request, err)
		return
	}
	after, limit, err := httpboundary.NumericPagination(request, 100, 200)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	revisions, err := server.Responder.Store.ListProvisioningProfileRevisions(request.Context(), domain.ProvisioningProfileID(request.PathValue("profileID")), after, limit)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	next := ""
	if len(revisions) == limit {
		next = strconv.FormatUint(revisions[len(revisions)-1].Number, 10)
	}
	httpboundary.WriteJSON(w, http.StatusOK, httpboundary.Page[domain.ProvisioningProfileRevision]{Items: revisions, NextCursor: next})
}

func getProfileDraftRoute(r *routes.Blueprint, h *handler) {
	r.Get("/draft", "", h.getProfileDraftHandler,
		routing.JSON[domain.ProvisioningProfileDraft](200),
	)
}

func (server *handler) getProfileDraftHandler(w http.ResponseWriter, request *http.Request) {
	if err := httpboundary.RequireScope(request, "profiles:read"); err != nil {
		server.WriteError(w, request, err)
		return
	}
	if err := httpboundary.RequireRole(request, "administrator", "operator", "support", "viewer"); err != nil {
		server.WriteError(w, request, err)
		return
	}
	draft, err := server.Responder.Store.GetProvisioningProfileDraft(request.Context(), domain.ProvisioningProfileID(request.PathValue("profileID")))
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	httpboundary.WriteJSON(w, http.StatusOK, draft)
}

type updateProfileDraftView struct {
	Draft  domain.ProvisioningProfileDraft `json:"draft"`
	Reused bool                            `json:"reused"`
}

func updateProfileDraftRoute(r *routes.Blueprint, h *handler) {
	r.Patch("/draft", "", h.updateProfileDraftHandler,
		routing.Body[control.ProfileDraftUpdate](),
		routing.JSON[updateProfileDraftView](200),
		routing.Idempotency(),
	)
}

func (server *handler) updateProfileDraftHandler(w http.ResponseWriter, request *http.Request) {
	var input control.ProfileDraftUpdate
	if err := httpboundary.DecodeJSON(request, &input); err != nil {
		server.WriteError(w, request, err)
		return
	}
	command, err := httpboundary.CommandFromRequest(request)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	draft, reused, err := server.management.UpdateProfileDraft(request.Context(), httpboundary.Principal(request), command,
		domain.ProvisioningProfileID(request.PathValue("profileID")), input)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	httpboundary.WriteJSON(w, http.StatusOK, updateProfileDraftView{Draft: draft, Reused: reused})
}

type publishProfileView struct {
	Revision domain.ProvisioningProfileRevision `json:"revision"`
	Reused   bool                               `json:"reused"`
}

func publishProfileRoute(r *routes.Blueprint, h *handler) {
	r.Post("/publish", "", h.publishProfileHandler,
		routing.Body[control.PublishDraft](),
		routing.JSON[publishProfileView](200, 201),
		routing.Idempotency(),
	)
}

func (server *handler) publishProfileHandler(w http.ResponseWriter, request *http.Request) {
	var input control.PublishDraft
	if err := httpboundary.DecodeJSON(request, &input); err != nil {
		server.WriteError(w, request, err)
		return
	}
	command, err := httpboundary.CommandFromRequest(request)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	revision, reused, err := server.management.PublishProfile(request.Context(), httpboundary.Principal(request), command,
		domain.ProvisioningProfileID(request.PathValue("profileID")), input)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	status := http.StatusCreated
	if reused {
		status = http.StatusOK
	}
	httpboundary.WriteJSON(w, status, publishProfileView{Revision: revision, Reused: reused})
}
