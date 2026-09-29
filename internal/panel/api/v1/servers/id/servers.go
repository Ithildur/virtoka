package serverid

import (
	"errors"
	"net/http"
	"slices"
	"time"

	"github.com/Ithildur/EiluneKit/http/routes"
	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/panel/control"
	"github.com/Ithildur/virtoka/internal/panel/httpboundary"
	"github.com/Ithildur/virtoka/internal/panel/httpresource"
	"github.com/Ithildur/virtoka/internal/panel/routing"
	"github.com/Ithildur/virtoka/internal/panel/store"
)

type serverDetail struct {
	domain.ServerSummary
	serverDetailFields
	UsageReadiness *domain.UsageReadiness `json:"usage_readiness,omitzero"`
}

type serverProductDetail struct {
	httpresource.ServerProductSummary
	serverDetailFields
}

type serverDetailFields struct {
	ProductConfiguration    *serverProductConfiguration `json:"product_configuration,omitzero"`
	AllowedActions          []domain.Action             `json:"allowed_actions"`
	ConsoleRequiresStart    bool                        `json:"console_requires_start,omitempty"`
	SerialConsoleSupported  bool                        `json:"serial_console_supported,omitzero"`
	RemoteConsoleSupported  bool                        `json:"remote_console_supported,omitzero"`
	BackupScheduleAvailable bool                        `json:"backup_schedule_available,omitzero"`
	HardwareChangesDeferred bool                        `json:"hardware_changes_deferred,omitzero"`
	Credential              *domain.ServerCredential    `json:"credential,omitzero"`
	Rescue                  *domain.RescueStatus        `json:"rescue,omitzero"`
	Migration               *serverMigrationStatus      `json:"migration,omitzero"`
}

type serverProductConfiguration struct {
	VCPUs       uint32       `json:"vcpus"`
	MemoryBytes domain.Bytes `json:"memory_bytes"`
}

type serverMigrationState string

const serverMigrationRunning serverMigrationState = "running"

type serverMigrationStatus struct {
	State     serverMigrationState      `json:"state"`
	AutoStart domain.MigrationAutoStart `json:"auto_start,omitempty"`
	CreatedAt time.Time                 `json:"created_at"`
}

type transferServerOwnerView struct {
	Assignment domain.ServerAssignment `json:"assignment"`
	Reused     bool                    `json:"reused"`
}

func transferServerOwnerRoute(r *routes.Blueprint, h *handler) {
	r.Post("/assignment-changes", "", h.transferServerOwnerHandler,
		routing.Body[control.OwnerChange](),
		routing.JSON[transferServerOwnerView](200, 201),
		routing.Idempotency(),
	)
}

func (server *handler) transferServerOwnerHandler(w http.ResponseWriter, request *http.Request) {
	var input control.OwnerChange
	if err := httpboundary.DecodeJSON(request, &input); err != nil {
		server.WriteError(w, request, err)
		return
	}
	command, err := httpboundary.CommandFromRequest(request)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	result, reused, err := server.management.TransferServerOwner(request.Context(), httpboundary.Principal(request), command,
		domain.ServerID(request.PathValue("serverID")), input)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	status := http.StatusCreated
	if reused {
		status = http.StatusOK
	}
	httpboundary.WriteJSON(w, status, transferServerOwnerView{Assignment: result, Reused: reused})
}

type changePlanView struct {
	control.PlanChangeResult
	Reused bool `json:"reused"`
}

func changePlanRoute(r *routes.Blueprint, h *handler) {
	r.Post("/plan-changes", "", h.changePlanHandler,
		routing.Body[control.PlanChange](),
		routing.JSON[changePlanView](200, 201),
		routing.Idempotency(),
	)
}

func (server *handler) changePlanHandler(w http.ResponseWriter, request *http.Request) {
	var input control.PlanChange
	if err := httpboundary.DecodeJSON(request, &input); err != nil {
		server.WriteError(w, request, err)
		return
	}
	command, err := httpboundary.CommandFromRequest(request)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	result, reused, err := server.management.ChangePlan(request.Context(), httpboundary.Principal(request), command,
		domain.ServerID(request.PathValue("serverID")), input, server.configurations)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	status := http.StatusCreated
	if reused {
		status = http.StatusOK
	}
	httpboundary.WriteJSON(w, status, changePlanView{PlanChangeResult: result, Reused: reused})
}

func listServerPlanChangeOptionsRoute(r *routes.Blueprint, h *handler) {
	r.Get("/plan-change-options", "", h.listServerPlanChangeOptionsHandler,
		routing.JSON[store.ServerPlanChangeOptions](200),
		routing.Query("q"),
	)
}

func (server *handler) listServerPlanChangeOptionsHandler(w http.ResponseWriter, request *http.Request) {
	if err := httpboundary.RequireScope(request, "servers:write"); err != nil {
		server.WriteError(w, request, err)
		return
	}
	if err := httpboundary.RequireRole(request, "administrator", "operator"); err != nil {
		server.WriteError(w, request, err)
		return
	}
	items, err := server.Responder.Store.GetServerPlanChangeOptions(request.Context(),
		domain.ServerID(request.PathValue("serverID")), request.URL.Query().Get("q"))
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	httpboundary.WriteJSON(w, http.StatusOK, items)
}

type getServerResponse = routing.Either[serverDetail, serverProductDetail]

func getServerRoute(r *routes.Blueprint, h *handler) {
	r.Get("", "", h.getServerHandler,
		routing.JSON[getServerResponse](200),
	)
}

func (server *handler) getServerHandler(w http.ResponseWriter, request *http.Request) {
	if err := httpboundary.RequireScope(request, "servers:read"); err != nil {
		server.WriteError(w, request, err)
		return
	}
	id := domain.ServerID(request.PathValue("serverID"))
	summary, err := server.Responder.Store.GetServerSummary(request.Context(), id)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	actor := httpboundary.Principal(request)
	facts, err := server.Responder.Store.ServerAccessFacts(request.Context(), id, httpboundary.RequestTime(), actor)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	detail := serverDetailFields{AllowedActions: control.AllowedServerActions(actor, facts)}
	if !slices.Contains(detail.AllowedActions, domain.ActionServerRead) {
		server.WriteError(w, request, control.ErrForbidden)
		return
	}
	if !summary.InstallationPending && facts.Observed != nil && facts.CurrentResources.VCPUs != 0 && facts.CurrentResources.MemoryBytes != 0 {
		detail.ProductConfiguration = &serverProductConfiguration{
			VCPUs: facts.CurrentResources.VCPUs, MemoryBytes: facts.CurrentResources.MemoryBytes,
		}
	}
	detail.ConsoleRequiresStart = control.ServerConsoleRequiresStart(actor, facts)
	if binding := facts.Binding; binding != nil {
		detail.HardwareChangesDeferred = binding.Native != nil
		if slices.Contains(detail.AllowedActions, domain.ActionServerConsole) {
			detail.RemoteConsoleSupported = binding.Native != nil
			detail.SerialConsoleSupported = binding.Native != nil || binding.PVE != nil && binding.PVE.GuestType == domain.PVEGuestTypeQEMU
		}
		detail.BackupScheduleAvailable = facts.Server.Lifecycle == domain.ServerLifecycleActive && facts.BackupPlanRevision.ID != "" &&
			(slices.Contains(detail.AllowedActions, domain.ActionBackupRead) || slices.Contains(detail.AllowedActions, domain.ActionBackupSchedule))
	}
	if facts.Migration != nil {
		detail.Migration = &serverMigrationStatus{State: serverMigrationState(facts.Migration.State),
			AutoStart: facts.Migration.AutoStart, CreatedAt: facts.Migration.CreatedAt}
	} else if facts.ActiveOperationLock {
		migration, migrationErr := server.Responder.Store.ActiveMigrationOperation(request.Context(), id)
		if migrationErr == nil {
			detail.Migration = &serverMigrationStatus{State: serverMigrationRunning,
				CreatedAt: migration.CreatedAt}
		} else if !errors.Is(migrationErr, store.ErrNotFound) {
			server.WriteError(w, request, migrationErr)
			return
		}
	}
	if slices.Contains(detail.AllowedActions, domain.ActionServerCredentialRead) && facts.Binding != nil {
		credential, credentialErr := server.Responder.Store.CurrentServerCredential(request.Context(), id,
			facts.Binding.Generation, facts.OwnerID, httpboundary.RequestTime())
		if credentialErr == nil {
			detail.Credential = &credential
		} else if !errors.Is(credentialErr, store.ErrNotFound) {
			server.WriteError(w, request, credentialErr)
			return
		}
	}
	if facts.Rescue != nil {
		detail.Rescue = &domain.RescueStatus{State: facts.Rescue.State,
			ExpiresAt: facts.Rescue.ExpiresAt, ActivatedAt: facts.Rescue.ActivatedAt}
	}
	if actor.Role == domain.RoleUser {
		if httpboundary.OwnerBoundary(actor) == facts.OwnerID {
			summary.Access = []domain.ServerSummaryAccess{{Kind: "owner"}}
		} else {
			for _, grant := range facts.Delegations {
				summary.Access = append(summary.Access, domain.ServerSummaryAccess{
					Kind: "delegated", GroupID: grant.GroupID, GroupName: grant.GroupName,
					MembershipID: grant.MembershipID, DelegationID: grant.DelegationID, Actions: grant.Actions,
				})
			}
		}
		httpboundary.WriteJSON(w, http.StatusOK, serverProductDetail{
			ServerProductSummary: httpresource.ProductServerSummary(summary),
			serverDetailFields:   detail,
		})
		return
	}
	httpboundary.WriteJSON(w, http.StatusOK, serverDetail{
		ServerSummary: summary, serverDetailFields: detail, UsageReadiness: facts.UsageReadiness,
	})
}
