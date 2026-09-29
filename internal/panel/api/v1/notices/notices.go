package notices

import (
	"net/http"

	"github.com/Ithildur/EiluneKit/http/routes"
	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/panel/control"
	"github.com/Ithildur/virtoka/internal/panel/httpboundary"
	"github.com/Ithildur/virtoka/internal/panel/httpresource"
	"github.com/Ithildur/virtoka/internal/panel/routing"
)

func listNoticesRoute(r *routes.Blueprint, h *handler) {
	r.Get("", "", h.listNoticesHandler,
		routing.JSON[httpboundary.Page[domain.Maintenance]](200),
		routing.Query("cursor", "limit", "state"),
	)
}

func (server *handler) listNoticesHandler(w http.ResponseWriter, r *http.Request) {
	if err := httpresource.RequireNoticeManagement(r, false); err != nil {
		server.WriteError(w, r, err)
		return
	}
	after, limit, err := httpboundary.Pagination(r, 50, 200)
	if err != nil {
		server.WriteError(w, r, err)
		return
	}
	items, err := server.Responder.Store.ListMaintenances(r.Context(), after, r.URL.Query().Get("state"), limit)
	if err != nil {
		server.WriteError(w, r, err)
		return
	}
	next := ""
	if len(items) == limit {
		next = items[len(items)-1].ID
	}
	httpboundary.WriteJSON(w, http.StatusOK, httpboundary.Page[domain.Maintenance]{Items: items, NextCursor: next})
}

type createNoticeView struct {
	Notice domain.Maintenance `json:"notice"`
	Reused bool               `json:"reused"`
}

func createNoticeRoute(r *routes.Blueprint, h *handler) {
	r.Post("", "", h.createNoticeHandler,
		routing.Body[domain.MaintenanceSpec](),
		routing.JSON[createNoticeView](200, 201),
		routing.Idempotency(),
	)
}

func (server *handler) createNoticeHandler(w http.ResponseWriter, r *http.Request) {
	if err := httpresource.RequireNoticeManagement(r, true); err != nil {
		server.WriteError(w, r, err)
		return
	}
	var spec domain.MaintenanceSpec
	if err := httpboundary.DecodeJSON(r, &spec); err != nil {
		server.WriteError(w, r, err)
		return
	}
	command, err := httpboundary.CommandFromRequest(r)
	if err != nil {
		server.WriteError(w, r, err)
		return
	}
	notice, reused, err := server.management.CreateMaintenance(r.Context(), httpboundary.Principal(r), command, spec)
	if err != nil {
		server.WriteError(w, r, err)
		return
	}
	status := http.StatusCreated
	if reused {
		status = http.StatusOK
	}
	httpboundary.WriteJSON(w, status, createNoticeView{Notice: notice, Reused: reused})
}

func noticeInboxRoute(r *routes.Blueprint, h *handler) {
	r.Get("/inbox", "", h.noticeInboxHandler,
		routing.JSON[httpboundary.Page[domain.Maintenance]](200),
	)
}

func (server *handler) noticeInboxHandler(w http.ResponseWriter, r *http.Request) {
	if err := httpboundary.RequireScope(r, "servers:read"); err != nil {
		server.WriteError(w, r, err)
		return
	}
	actor := httpboundary.Principal(r)
	owner := actor.OwnerScopeID
	if owner == "" && actor.Kind == domain.PrincipalKindAPIToken {
		token, err := server.Responder.Store.GetPlatformAPIToken(r.Context(), actor.TokenID)
		if err != nil {
			server.WriteError(w, r, err)
			return
		}
		if token.OwnerPrincipalKind == domain.PrincipalKindUser {
			owner = domain.UserID(token.OwnerPrincipalID)
		}
	}
	if owner == "" && actor.Kind == domain.PrincipalKindUser {
		owner = domain.UserID(actor.ID)
	}
	if owner == "" {
		server.WriteError(w, r, control.ErrForbidden)
		return
	}
	items, err := server.Responder.Store.ListOwnerNotices(r.Context(), owner)
	if err != nil {
		server.WriteError(w, r, err)
		return
	}
	httpboundary.WriteJSON(w, http.StatusOK, httpboundary.Page[domain.Maintenance]{Items: items})
}

type previewNoticeView struct {
	Servers     []domain.MaintenanceServer `json:"servers"`
	ServerCount int                        `json:"server_count"`
	UserCount   int                        `json:"user_count"`
}

func previewNoticeRoute(r *routes.Blueprint, h *handler) {
	r.Post("/preview", "", h.previewNoticeHandler,
		routing.Body[domain.MaintenanceSpec](),
		routing.JSON[previewNoticeView](200),
	)
}

func (server *handler) previewNoticeHandler(w http.ResponseWriter, r *http.Request) {
	if err := httpresource.RequireNoticeManagement(r, false); err != nil {
		server.WriteError(w, r, err)
		return
	}
	var spec domain.MaintenanceSpec
	if err := httpboundary.DecodeJSON(r, &spec); err != nil {
		server.WriteError(w, r, err)
		return
	}
	items, err := server.Responder.Store.PreviewMaintenance(r.Context(), spec)
	if err != nil {
		server.WriteError(w, r, err)
		return
	}
	users := make(map[domain.UserID]bool)
	for _, item := range items {
		users[item.OwnerID] = true
	}
	httpboundary.WriteJSON(w, http.StatusOK, previewNoticeView{Servers: items, ServerCount: len(items), UserCount: len(users)})
}
