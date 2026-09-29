package serverid

import (
	"net/http"
	"time"

	"github.com/Ithildur/EiluneKit/http/routes"
	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/panel/control"
	"github.com/Ithildur/virtoka/internal/panel/httpboundary"
	"github.com/Ithildur/virtoka/internal/panel/routing"
)

type backupRepositorySummary struct {
	ID        domain.BackupRepositoryID `json:"id"`
	Name      string                    `json:"name"`
	Lifecycle domain.ResourceLifecycle  `json:"lifecycle"`
}

type serverProductBackupSchedule struct {
	ServerID       domain.ServerID             `json:"server_id"`
	RepositoryID   domain.BackupRepositoryID   `json:"repository_id,omitempty"`
	Enabled        bool                        `json:"enabled"`
	IntervalHours  uint32                      `json:"interval_hours"`
	StartMinuteUTC uint16                      `json:"start_minute_utc"`
	AnchorAt       time.Time                   `json:"anchor_at,omitempty"`
	Revision       uint64                      `json:"revision"`
	Source         domain.BackupScheduleSource `json:"source"`
	BlockedReason  string                      `json:"blocked_reason,omitempty"`
	Delivery       string                      `json:"delivery,omitempty"`
	UpdatedAt      time.Time                   `json:"updated_at"`
}

type getServerBackupScheduleResponse = routing.Either[domain.ServerBackupSchedule, serverProductBackupSchedule]

func getServerBackupScheduleRoute(r *routes.Blueprint, h *handler) {
	r.Get("/backup-schedule", "", h.getServerBackupScheduleHandler,
		routing.JSON[getServerBackupScheduleResponse](200),
	)
}

func (server *handler) getServerBackupScheduleHandler(w http.ResponseWriter, request *http.Request) {
	serverID, actions, err := server.AuthorizeServerActions(request)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	if !httpboundary.HasAction(actions, domain.ActionBackupRead) && !httpboundary.HasAction(actions, domain.ActionBackupSchedule) {
		server.WriteError(w, request, control.ErrForbidden)
		return
	}
	schedule, err := server.Responder.Store.GetServerBackupSchedule(request.Context(), serverID, httpboundary.RequestTime())
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	if httpboundary.Principal(request).Role == domain.RoleUser {
		httpboundary.WriteJSON(w, http.StatusOK, productBackupSchedule(schedule))
		return
	}
	httpboundary.WriteJSON(w, http.StatusOK, schedule)
}

type changeServerBackupScheduleView struct {
	Schedule domain.ServerBackupSchedule `json:"schedule"`
	Reused   bool                        `json:"reused"`
}

type changeServerBackupScheduleProductView struct {
	Schedule serverProductBackupSchedule `json:"schedule"`
	Reused   bool                        `json:"reused"`
}

type changeServerBackupScheduleResponse = routing.Either[changeServerBackupScheduleProductView, changeServerBackupScheduleView]

func changeServerBackupScheduleRoute(r *routes.Blueprint, h *handler) {
	r.Put("/backup-schedule", "", h.changeServerBackupScheduleHandler,
		routing.Body[control.ServerBackupScheduleChange](),
		routing.JSON[changeServerBackupScheduleResponse](200),
		routing.Idempotency(),
	)
}

func (server *handler) changeServerBackupScheduleHandler(w http.ResponseWriter, request *http.Request) {
	var input control.ServerBackupScheduleChange
	if err := httpboundary.DecodeJSON(request, &input); err != nil {
		server.WriteError(w, request, err)
		return
	}
	command, err := httpboundary.CommandFromRequest(request)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	schedule, reused, err := server.management.ChangeServerBackupSchedule(request.Context(),
		httpboundary.Principal(request), command, domain.ServerID(request.PathValue("serverID")), input)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	if httpboundary.Principal(request).Role == domain.RoleUser {
		httpboundary.WriteJSON(w, http.StatusOK, changeServerBackupScheduleProductView{Schedule: productBackupSchedule(schedule), Reused: reused})
		return
	}
	httpboundary.WriteJSON(w, http.StatusOK, changeServerBackupScheduleView{Schedule: schedule, Reused: reused})
}

func productBackupSchedule(schedule domain.ServerBackupSchedule) serverProductBackupSchedule {
	return serverProductBackupSchedule{ServerID: schedule.ServerID,
		RepositoryID: schedule.RepositoryID, Enabled: schedule.Enabled,
		IntervalHours: schedule.IntervalHours, StartMinuteUTC: schedule.StartMinuteUTC,
		AnchorAt: schedule.AnchorAt, Revision: schedule.Revision, Source: schedule.Source,
		BlockedReason: schedule.BlockedReason, Delivery: schedule.Delivery, UpdatedAt: schedule.UpdatedAt}
}

func listServerBackupRepositoriesRoute(r *routes.Blueprint, h *handler) {
	r.Get("/backup-repositories", "", h.listServerBackupRepositoriesHandler,
		routing.JSON[httpboundary.Page[backupRepositorySummary]](200),
		routing.Query("cursor", "limit"),
	)
}

func (server *handler) listServerBackupRepositoriesHandler(w http.ResponseWriter, request *http.Request) {
	summary, actions, err := server.AuthorizeServerWithActions(request)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	if !httpboundary.HasAction(actions, domain.ActionBackupCreate) && !httpboundary.HasAction(actions, domain.ActionBackupSchedule) {
		server.WriteError(w, request, control.ErrForbidden)
		return
	}
	if summary.HostID <= 0 {
		server.WriteError(w, request, control.ErrConfigChanged)
		return
	}
	after, limit, err := httpboundary.Pagination(request, 50, 200)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	repositories, err := server.Responder.Store.ListBackupRepositories(request.Context(), summary.HostID,
		domain.BackupRepositoryID(after), limit)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	items := make([]backupRepositorySummary, 0, len(repositories))
	for _, repository := range repositories {
		items = append(items, backupRepositorySummary{ID: repository.ID,
			Name: repository.Name, Lifecycle: repository.Lifecycle})
	}
	next := ""
	if len(repositories) == limit {
		next = string(repositories[len(repositories)-1].ID)
	}
	httpboundary.WriteJSON(w, http.StatusOK, httpboundary.Page[backupRepositorySummary]{Items: items, NextCursor: next})
}
