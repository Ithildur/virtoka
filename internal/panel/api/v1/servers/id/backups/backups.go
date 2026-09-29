package backups

import (
	"net/http"
	"time"

	"github.com/Ithildur/EiluneKit/http/routes"
	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/panel/control"
	"github.com/Ithildur/virtoka/internal/panel/httpboundary"
	"github.com/Ithildur/virtoka/internal/panel/httpresource"
	"github.com/Ithildur/virtoka/internal/panel/routing"
)

type backupSummary struct {
	ID                domain.BackupID           `json:"id"`
	ServerID          domain.ServerID           `json:"server_id"`
	BindingGeneration uint64                    `json:"binding_generation"`
	RepositoryID      domain.BackupRepositoryID `json:"repository_id"`
	Digest            string                    `json:"digest,omitempty"`
	SizeBytes         domain.Bytes              `json:"size_bytes"`
	Consistency       domain.BackupConsistency  `json:"consistency"`
	Method            domain.BackupMethod       `json:"method"`
	BaseBackupID      domain.BackupID           `json:"base_backup_id,omitempty"`
	ChainRootID       domain.BackupID           `json:"chain_root_id"`
	ChainDepth        uint32                    `json:"chain_depth"`
	Volumes           []domain.BackupVolume     `json:"volumes"`
	State             domain.BackupState        `json:"state"`
	Health            domain.BackupHealth       `json:"health"`
	OperationID       domain.OperationID        `json:"operation_id"`
	CreatedAt         time.Time                 `json:"created_at"`
	VerifiedAt        *time.Time                `json:"verified_at,omitempty"`
	HealthCheckedAt   *time.Time                `json:"health_checked_at,omitempty"`
}

type serverProductBackupVolume struct {
	Role        string       `json:"role"`
	DeviceIndex uint8        `json:"device_index"`
	SizeBytes   domain.Bytes `json:"size_bytes"`
}

type serverProductBackupSummary struct {
	ID              domain.BackupID             `json:"id"`
	SizeBytes       domain.Bytes                `json:"size_bytes"`
	Consistency     domain.BackupConsistency    `json:"consistency"`
	Method          domain.BackupMethod         `json:"method"`
	Volumes         []serverProductBackupVolume `json:"volumes"`
	State           domain.BackupState          `json:"state"`
	Health          domain.BackupHealth         `json:"health"`
	OperationID     domain.OperationID          `json:"operation_id"`
	CreatedAt       time.Time                   `json:"created_at"`
	VerifiedAt      *time.Time                  `json:"verified_at,omitempty"`
	HealthCheckedAt *time.Time                  `json:"health_checked_at,omitempty"`
}

type backupCreateInput struct {
	RepositoryID domain.BackupRepositoryID `json:"repository_id"`
}

type backupRestoreInput struct {
	ExpectedRevision         string                     `json:"expected_revision"`
	DestinationStoragePoolID domain.StoragePoolID       `json:"destination_storage_pool_id,omitempty"`
	OverwritePolicy          domain.BackupRestorePolicy `json:"overwrite_policy"`
	StartAfterRestore        bool                       `json:"start_after_restore"`
}

func createServerBackupRoute(r *routes.Blueprint, h *handler) {
	r.Post("", "", h.createServerBackupHandler,
		routing.Body[backupCreateInput](),
		routing.JSON[httpresource.OperationSubmission](200, 202),
		routing.Idempotency(),
	)
}

func (server *handler) createServerBackupHandler(w http.ResponseWriter, request *http.Request) {
	if err := httpboundary.RequireScope(request, "servers:write"); err != nil {
		server.WriteError(w, request, err)
		return
	}
	key, err := httpboundary.IdempotencyKey(request)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	var input backupCreateInput
	if err := httpboundary.DecodeJSON(request, &input); err != nil {
		server.WriteError(w, request, err)
		return
	}
	operation, reused, err := server.servers.SubmitBackupCreate(request.Context(), httpboundary.Principal(request),
		control.BackupCreateRequest{ServerID: domain.ServerID(request.PathValue("serverID")),
			RepositoryID:   input.RepositoryID,
			IdempotencyKey: key, RequestID: httpboundary.RequestID(request.Context())})
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	httpresource.WriteOperationSubmission(w, request, operation, reused)
}

type deleteServerBackupInput struct{}

func deleteServerBackupRoute(r *routes.Blueprint, h *handler) {
	r.Delete("/{backupID}", "", h.deleteServerBackupHandler,
		routing.Body[deleteServerBackupInput](),
		routing.JSON[httpresource.OperationSubmission](200, 202),
		routing.Idempotency(),
	)
}

func (server *handler) deleteServerBackupHandler(w http.ResponseWriter, request *http.Request) {
	if err := httpboundary.RequireScope(request, "servers:write"); err != nil {
		server.WriteError(w, request, err)
		return
	}
	key, err := httpboundary.IdempotencyKey(request)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	var input deleteServerBackupInput
	if err := httpboundary.DecodeJSON(request, &input); err != nil {
		server.WriteError(w, request, err)
		return
	}
	operation, reused, err := server.servers.SubmitBackupDelete(request.Context(), httpboundary.Principal(request),
		control.BackupDeleteRequest{ServerID: domain.ServerID(request.PathValue("serverID")),
			BackupID: domain.BackupID(request.PathValue("backupID")), IdempotencyKey: key,
			RequestID: httpboundary.RequestID(request.Context())})
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	httpresource.WriteOperationSubmission(w, request, operation, reused)
}

func planServerBackupRestoreRoute(r *routes.Blueprint, h *handler) {
	r.Get("/{backupID}/restore-plan", "", h.planServerBackupRestoreHandler,
		routing.JSON[control.BackupRestorePlan](200),
	)
}

func (server *handler) planServerBackupRestoreHandler(w http.ResponseWriter, request *http.Request) {
	plan, err := server.configurations.PlanBackupRestore(request.Context(), httpboundary.Principal(request),
		domain.ServerID(request.PathValue("serverID")), domain.BackupID(request.PathValue("backupID")))
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	httpboundary.WriteJSON(w, http.StatusOK, plan)
}

func restoreServerBackupRoute(r *routes.Blueprint, h *handler) {
	r.Post("/{backupID}/restore", "", h.restoreServerBackupHandler,
		routing.Body[backupRestoreInput](),
		routing.JSON[httpresource.OperationSubmission](200, 202),
		routing.Idempotency(),
	)
}

func (server *handler) restoreServerBackupHandler(w http.ResponseWriter, request *http.Request) {
	if err := httpboundary.RequireScope(request, "servers:write"); err != nil {
		server.WriteError(w, request, err)
		return
	}
	key, err := httpboundary.IdempotencyKey(request)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	var input backupRestoreInput
	if err := httpboundary.DecodeJSON(request, &input); err != nil {
		server.WriteError(w, request, err)
		return
	}
	actor := httpboundary.Principal(request)
	if actor.Role == domain.RoleUser {
		server.WriteError(w, request, control.ErrForbidden)
		return
	}
	if input.ExpectedRevision == "" {
		server.WriteError(w, request, control.ErrValidation)
		return
	}
	operation, reused, err := server.servers.SubmitBackupRestore(request.Context(), actor,
		control.BackupRestoreRequest{ServerID: domain.ServerID(request.PathValue("serverID")),
			BackupID:         domain.BackupID(request.PathValue("backupID")),
			ExpectedRevision: input.ExpectedRevision, OverwritePolicy: input.OverwritePolicy,
			DestinationStoragePoolID: input.DestinationStoragePoolID,
			StartAfterRestore:        input.StartAfterRestore, IdempotencyKey: key,
			RequestID: httpboundary.RequestID(request.Context())})
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	httpresource.WriteOperationSubmission(w, request, operation, reused)
}

type listServerBackupsResponse = routing.Either[httpboundary.Page[backupSummary], httpboundary.Page[serverProductBackupSummary]]

func listServerBackupsRoute(r *routes.Blueprint, h *handler) {
	r.Get("", "", h.listServerBackupsHandler,
		routing.JSON[listServerBackupsResponse](200),
		routing.Query("cursor", "limit"),
	)
}

func (server *handler) listServerBackupsHandler(w http.ResponseWriter, request *http.Request) {
	serverID := domain.ServerID(request.PathValue("serverID"))
	if err := httpboundary.RequireScope(request, "servers:read"); err != nil {
		server.WriteError(w, request, err)
		return
	}
	if httpboundary.Principal(request).Role == domain.RoleUser {
		if err := server.AuthorizeServerAction(request, serverID, domain.ActionBackupRead); err != nil {
			server.WriteError(w, request, err)
			return
		}
	} else {
		if err := httpboundary.RequireRole(request, "administrator", "operator", "support", "viewer"); err != nil {
			server.WriteError(w, request, err)
			return
		}
		if _, err := server.Responder.Store.GetServer(request.Context(), serverID); err != nil {
			server.WriteError(w, request, err)
			return
		}
	}
	rawCursor, limit, err := httpboundary.Pagination(request, 50, 200)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	scope := "server-backups:" + string(serverID)
	after, err := httpboundary.DecodeListCursor(rawCursor, scope)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	backups, err := server.Responder.Store.ListServerBackups(request.Context(), serverID, after, limit)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	if httpboundary.Principal(request).Role == domain.RoleUser {
		items := make([]serverProductBackupSummary, 0, len(backups))
		for _, backup := range backups {
			volumes := make([]serverProductBackupVolume, len(backup.Volumes))
			for index, volume := range backup.Volumes {
				volumes[index] = serverProductBackupVolume{Role: volume.Role,
					DeviceIndex: volume.DeviceIndex, SizeBytes: volume.Size}
			}
			items = append(items, serverProductBackupSummary{ID: backup.ID,
				SizeBytes: backup.SizeBytes, Consistency: backup.Consistency,
				Method: backup.Method, Volumes: volumes, State: backup.State, Health: backup.Health,
				OperationID: backup.OperationID, CreatedAt: backup.CreatedAt,
				VerifiedAt: backup.VerifiedAt, HealthCheckedAt: backup.HealthCheckedAt})
		}
		next := ""
		if len(backups) == limit {
			last := backups[len(backups)-1]
			next = httpboundary.EncodeListCursor(scope, last.CreatedAt, string(last.ID))
		}
		httpboundary.WriteJSON(w, http.StatusOK, httpboundary.Page[serverProductBackupSummary]{Items: items, NextCursor: next})
		return
	}
	items := make([]backupSummary, 0, len(backups))
	for _, backup := range backups {
		volumes := make([]domain.BackupVolume, len(backup.Volumes))
		copy(volumes, backup.Volumes)
		for index := range volumes {
			volumes[index].ObjectID = ""
		}
		items = append(items, backupSummary{ID: backup.ID, ServerID: backup.ServerID,
			BindingGeneration: backup.BindingGeneration, RepositoryID: backup.RepositoryID,
			Digest: backup.Digest, SizeBytes: backup.SizeBytes, Consistency: backup.Consistency,
			Method: backup.Method, BaseBackupID: backup.BaseBackupID, ChainRootID: backup.ChainRootID,
			ChainDepth: backup.ChainDepth, Volumes: volumes, State: backup.State, Health: backup.Health,
			OperationID: backup.OperationID, CreatedAt: backup.CreatedAt,
			VerifiedAt: backup.VerifiedAt, HealthCheckedAt: backup.HealthCheckedAt})
	}
	next := ""
	if len(backups) == limit {
		last := backups[len(backups)-1]
		next = httpboundary.EncodeListCursor(scope, last.CreatedAt, string(last.ID))
	}
	httpboundary.WriteJSON(w, http.StatusOK, httpboundary.Page[backupSummary]{Items: items, NextCursor: next})
}
