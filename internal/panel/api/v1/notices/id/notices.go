package noticeid

import (
	"net/http"
	"strconv"

	"github.com/Ithildur/EiluneKit/http/routes"
	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/panel/control"
	"github.com/Ithildur/virtoka/internal/panel/httpboundary"
	"github.com/Ithildur/virtoka/internal/panel/httpresource"
	"github.com/Ithildur/virtoka/internal/panel/routing"
)

type getNoticeView struct {
	Notice          domain.Maintenance `json:"notice"`
	DeliveryPending bool               `json:"delivery_pending"`
}

func getNoticeRoute(r *routes.Blueprint, h *handler) {
	r.Get("", "", h.getNoticeHandler,
		routing.JSON[getNoticeView](200),
	)
}

func (server *handler) getNoticeHandler(w http.ResponseWriter, r *http.Request) {
	if err := httpresource.RequireNoticeManagement(r, false); err != nil {
		server.WriteError(w, r, err)
		return
	}
	notice, err := server.Responder.Store.GetMaintenance(r.Context(), r.PathValue("noticeID"))
	if err != nil {
		server.WriteError(w, r, err)
		return
	}
	view := getNoticeView{Notice: notice}
	if notice.State == "completed" || notice.State == "cancelled" {
		view.DeliveryPending, err = server.Responder.Store.HasPendingMaintenanceDeliveries(r.Context(), notice.ID)
		if err != nil {
			server.WriteError(w, r, err)
			return
		}
	}
	httpboundary.WriteJSON(w, http.StatusOK, view)
}

type changeNoticeView struct {
	Notice domain.Maintenance `json:"notice"`
	Reused bool               `json:"reused"`
}

func changeNoticeRoute(r *routes.Blueprint, h *handler) {
	r.Post("/{action}", "", h.changeNoticeHandler,
		routing.Body[control.MaintenanceChange](),
		routing.JSON[changeNoticeView](200),
		routing.Idempotency(),
	)
}

func (server *handler) changeNoticeHandler(w http.ResponseWriter, r *http.Request) {
	if err := httpresource.RequireNoticeManagement(r, true); err != nil {
		server.WriteError(w, r, err)
		return
	}
	var input control.MaintenanceChange
	if err := httpboundary.DecodeJSON(r, &input); err != nil {
		server.WriteError(w, r, err)
		return
	}
	command, err := httpboundary.CommandFromRequest(r)
	if err != nil {
		server.WriteError(w, r, err)
		return
	}
	notice, reused, err := server.management.ChangeMaintenance(r.Context(), httpboundary.Principal(r), command, r.PathValue("noticeID"), r.PathValue("action"), input)
	if err != nil {
		server.WriteError(w, r, err)
		return
	}
	httpboundary.WriteJSON(w, http.StatusOK, changeNoticeView{Notice: notice, Reused: reused})
}

type noticeAudienceView struct {
	Servers     []domain.MaintenanceServer `json:"servers"`
	ServerCount int                        `json:"server_count"`
	UserCount   int                        `json:"user_count"`
}

func noticeAudienceRoute(r *routes.Blueprint, h *handler) {
	r.Get("/audience", "", h.noticeAudienceHandler,
		routing.JSON[noticeAudienceView](200),
	)
}

func (server *handler) noticeAudienceHandler(w http.ResponseWriter, r *http.Request) {
	if err := httpresource.RequireNoticeManagement(r, false); err != nil {
		server.WriteError(w, r, err)
		return
	}
	items, err := server.Responder.Store.NoticeAudience(r.Context(), r.PathValue("noticeID"))
	if err != nil {
		server.WriteError(w, r, err)
		return
	}
	users := make(map[domain.UserID]bool)
	for _, item := range items {
		users[item.OwnerID] = true
	}
	httpboundary.WriteJSON(w, http.StatusOK, noticeAudienceView{Servers: items, ServerCount: len(items), UserCount: len(users)})
}

func listNoticeRevisionsRoute(r *routes.Blueprint, h *handler) {
	r.Get("/revisions", "", h.listNoticeRevisionsHandler,
		routing.JSON[httpboundary.Page[domain.MaintenanceRevision]](200),
		routing.Query("cursor", "limit"),
	)
}

func (server *handler) listNoticeRevisionsHandler(w http.ResponseWriter, r *http.Request) {
	if err := httpresource.RequireNoticeManagement(r, false); err != nil {
		server.WriteError(w, r, err)
		return
	}
	after, limit, err := httpboundary.Pagination(r, 50, 200)
	if err != nil {
		server.WriteError(w, r, err)
		return
	}
	var revision uint64
	if after != "" {
		revision, err = strconv.ParseUint(after, 10, 64)
		if err != nil {
			server.WriteError(w, r, control.ErrValidation)
			return
		}
	}
	items, err := server.Responder.Store.ListMaintenanceRevisions(r.Context(), r.PathValue("noticeID"), revision, limit)
	if err != nil {
		server.WriteError(w, r, err)
		return
	}
	next := ""
	if len(items) == limit {
		next = strconv.FormatUint(items[len(items)-1].Revision, 10)
	}
	httpboundary.WriteJSON(w, http.StatusOK, httpboundary.Page[domain.MaintenanceRevision]{Items: items, NextCursor: next})
}

func listNoticeDeliveriesRoute(r *routes.Blueprint, h *handler) {
	r.Get("/deliveries", "", h.listNoticeDeliveriesHandler,
		routing.JSON[httpboundary.Page[domain.MaintenanceDelivery]](200),
		routing.Query("cursor", "limit"),
	)
}

func (server *handler) listNoticeDeliveriesHandler(w http.ResponseWriter, r *http.Request) {
	if err := httpresource.RequireNoticeManagement(r, false); err != nil {
		server.WriteError(w, r, err)
		return
	}
	after, limit, err := httpboundary.Pagination(r, 50, 200)
	if err != nil {
		server.WriteError(w, r, err)
		return
	}
	items, err := server.Responder.Store.ListMaintenanceDeliveries(r.Context(), r.PathValue("noticeID"), after, limit)
	if err != nil {
		server.WriteError(w, r, err)
		return
	}
	next := ""
	if len(items) == limit {
		next = items[len(items)-1].ID
	}
	httpboundary.WriteJSON(w, http.StatusOK, httpboundary.Page[domain.MaintenanceDelivery]{Items: items, NextCursor: next})
}
