package control

import (
	"context"
	"crypto/sha256"
	"fmt"
	"strings"
	"time"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/panel/store"
)

// OwnerChange transfers an idle Server and its current usage period immediately.
type OwnerChange struct {
	OwnerID domain.UserID `json:"owner_id"`
	Reason  string        `json:"reason"`
}

// PlanChange selects the entitlement that takes effect on acceptance.
type PlanChange struct {
	PlanRevisionID domain.PlanRevisionID `json:"plan_revision_id"`
	Reason         string                `json:"reason"`
}

// ServerDestructiveLockChange changes only the platform safety preference.
// Disabling it requires a recently authenticated browser session.
type ServerDestructiveLockChange struct {
	Enabled bool `json:"enabled"`
}

// ServerBackupScheduleChange selects one Backup-Plan-bounded schedule. Disabling is
// explicit and carries no repository, interval, or start minute.
type ServerBackupScheduleChange struct {
	ExpectedRevision uint64                    `json:"expected_revision"`
	Enabled          bool                      `json:"enabled"`
	RepositoryID     domain.BackupRepositoryID `json:"repository_id,omitempty"`
	IntervalHours    uint32                    `json:"interval_hours"`
	StartMinuteUTC   uint16                    `json:"start_minute_utc"`
}

// TransferServerOwner transfers current ownership without resetting usage or allowance.
func (service *ManagementService) TransferServerOwner(ctx context.Context, actor domain.AuthPrincipal, command Command, serverID domain.ServerID, input OwnerChange) (domain.ServerAssignment, bool, error) {
	if err := requireManagement(actor, "servers:write", domain.RoleAdministrator); err != nil {
		return domain.ServerAssignment{}, false, err
	}
	return runCommand(ctx, service, actor, command, "POST", "/api/v1/servers/"+string(serverID)+"/assignment-changes", input, 201,
		func(tx *store.PlatformTx) (domain.ServerAssignment, error) {
			before, err := tx.GetServer(ctx, serverID)
			if err != nil || before.Lifecycle == domain.ServerLifecycleDeleted {
				if err == nil {
					err = store.ErrConflict
				}
				return domain.ServerAssignment{}, err
			}
			delegationCount, err := tx.CountEffectiveServerDelegationsForOwner(ctx, serverID, service.now().UTC())
			if err != nil {
				return domain.ServerAssignment{}, err
			}
			assignment, err := tx.TransferServerOwner(ctx, serverID, input.OwnerID, actor.ID, input.Reason)
			if err != nil {
				return domain.ServerAssignment{}, err
			}
			if err := auditMutation(ctx, tx, actor, command.RequestID, "server.owner.transfer",
				domain.ResourceRef{Kind: domain.ResourceKindServer, ID: string(serverID)}, nil,
				map[string]any{"assignment": assignment,
					"ended_delegation_count": delegationCount}); err != nil {
				return domain.ServerAssignment{}, err
			}
			return assignment, nil
		})
}

// PlanChangeResult identifies the accepted product. Billing starts at first installation.
type PlanChangeResult struct {
	RetainsQoS     bool                      `json:"retains_qos,omitempty"`
	PlanRevisionID domain.PlanRevisionID     `json:"plan_revision_id"`
	EffectiveAt    time.Time                 `json:"effective_at"`
	Entitlement    *domain.ServerEntitlement `json:"entitlement,omitempty"`
}

// ChangePlan applies the target plan to the installation reservation or the current period.
func (service *ManagementService) ChangePlan(ctx context.Context, actor domain.AuthPrincipal, command Command, serverID domain.ServerID, input PlanChange, configs *ConfigurationService) (PlanChangeResult, bool, error) {
	if err := requireManagement(actor, "servers:write", domain.RoleAdministrator, domain.RoleOperator); err != nil {
		return PlanChangeResult{}, false, err
	}
	if strings.TrimSpace(input.Reason) == "" || input.PlanRevisionID == "" {
		return PlanChangeResult{}, false, fmt.Errorf("%w: plan revision and reason are required", store.ErrInvalid)
	}
	hardware, prepareErr := service.planHardware(ctx, actor, serverID, input.PlanRevisionID, configs)
	return runCommand(ctx, service, actor, command, "POST", "/api/v1/servers/"+string(serverID)+"/plan-changes", input, 201,
		func(tx *store.PlatformTx) (PlanChangeResult, error) {
			result := PlanChangeResult{PlanRevisionID: input.PlanRevisionID, RetainsQoS: hardware.RetainsQoS}
			if prepareErr != nil {
				return result, prepareErr
			}
			if hardware.Preallocation {
				at, err := tx.ChangePreallocationPlan(ctx, serverID, input.PlanRevisionID)
				if err != nil {
					return result, err
				}
				result.EffectiveAt = at
			} else {
				entitlement, err := tx.ChangeEntitlement(ctx, serverID, input.PlanRevisionID, actor.ID, input.Reason)
				if err != nil {
					return result, err
				}
				if err := tx.ApplyPlanHardware(ctx, serverID, hardware, principalRef(actor), command.RequestID); err != nil {
					return result, err
				}
				result.Entitlement, result.EffectiveAt = &entitlement, entitlement.Interval.From
			}
			if err := auditMutation(ctx, tx, actor, command.RequestID, "server.plan.change",
				domain.ResourceRef{Kind: domain.ResourceKindServer, ID: string(serverID)}, nil, result); err != nil {
				return result, err
			}
			return result, nil
		})
}

// ProvisionServer fixes all revisions and reservations before dispatch.
func (service *ManagementService) ProvisionServer(ctx context.Context, actor domain.AuthPrincipal, command Command, input domain.ProvisionServerIntent) (store.ProvisioningIntentResult, error) {
	if err := requireManagement(actor, "servers:write", domain.RoleAdministrator, domain.RoleOperator); err != nil {
		return store.ProvisioningIntentResult{}, err
	}
	if command.Key == "" || len(command.Key) > maximumIdempotencyKeyBytes || command.RequestID == "" {
		return store.ProvisioningIntentResult{}, fmt.Errorf("%w: request ID and bounded idempotency key are required", store.ErrInvalid)
	}
	keyHash := sha256.Sum256(append([]byte("virtoka:operation-idempotency:v1\x00"), []byte(command.Key)...))
	return service.store.CreateProvisioningIntent(ctx, store.ProvisioningIntentCreate{
		Intent: input, Actor: principalRef(actor), RequestID: command.RequestID,
		Idempotency: domain.OperationIdempotency{
			Method: "POST", ResourceScope: "/api/v1/servers", KeyHash: keyHash,
			ExpiresAt: service.now().UTC().Add(7 * 24 * time.Hour),
		},
		CapacityFreshAfter: service.now().UTC().Add(-2 * time.Minute),
	})
}

// ChangeServerDestructiveLock protects destructive requests without depending
// on Provider reachability or changing power and administrative state.
func (service *ManagementService) ChangeServerDestructiveLock(ctx context.Context, actor domain.AuthPrincipal,
	command Command, serverID domain.ServerID, input ServerDestructiveLockChange) (domain.Server, bool, error) {
	now := service.now().UTC()
	facts, err := service.store.ServerAccessFacts(ctx, serverID, now, actor)
	if err != nil {
		return domain.Server{}, false, err
	}
	if err := AuthorizeServer(actor, facts, domain.ActionServerDestructiveLock); err != nil {
		return domain.Server{}, false, err
	}
	if !input.Enabled && !actor.HasActionAuthentication(now, dangerousReauthWindow) {
		return domain.Server{}, false, recentAuthenticationError(actor)
	}
	scope := "/api/v1/servers/" + string(serverID) + "/destructive-lock"
	return runCommand(ctx, service, actor, command, "PUT", scope, input, 200,
		func(tx *store.PlatformTx) (domain.Server, error) {
			before, err := tx.GetServer(ctx, serverID)
			if err != nil {
				return domain.Server{}, err
			}
			after, err := tx.SetServerDestructiveLock(ctx, serverID, input.Enabled,
				facts.OwnerID, facts.PlanRevision.ID)
			if err != nil {
				return domain.Server{}, err
			}
			if err := auditMutation(ctx, tx, actor, command.RequestID, "server.destructive_lock.change",
				domain.ResourceRef{Kind: domain.ResourceKindServer, ID: string(serverID)}, before, after); err != nil {
				return domain.Server{}, err
			}
			return after, nil
		})
}

// ChangeServerBackupSchedule appends one auditable selection without requiring
// the Host to be online. The scheduler rechecks current placement and Provider
// capability before it creates any backup Operation.
func (service *ManagementService) ChangeServerBackupSchedule(ctx context.Context,
	actor domain.AuthPrincipal, command Command, serverID domain.ServerID,
	input ServerBackupScheduleChange) (domain.ServerBackupSchedule, bool, error) {
	now := service.now().UTC()
	facts, err := service.store.ServerAccessFacts(ctx, serverID, now, actor)
	if err != nil {
		return domain.ServerBackupSchedule{}, false, err
	}
	if err := AuthorizeServer(actor, facts, domain.ActionBackupSchedule); err != nil {
		return domain.ServerBackupSchedule{}, false, err
	}
	before, err := service.store.GetServerBackupSchedule(ctx, serverID, now)
	if err != nil {
		return domain.ServerBackupSchedule{}, false, err
	}
	scope := "/api/v1/servers/" + string(serverID) + "/backup-schedule"
	return runCommand(ctx, service, actor, command, "PUT", scope, input, 200,
		func(tx *store.PlatformTx) (domain.ServerBackupSchedule, error) {
			after, err := tx.SetServerBackupSchedule(ctx, store.ServerBackupScheduleChange{
				ServerID: serverID, ExpectedRevision: input.ExpectedRevision,
				ExpectedOwner: facts.OwnerID, ExpectedPlan: facts.BackupPlanRevision.ID,
				Enabled: input.Enabled, RepositoryID: input.RepositoryID,
				IntervalHours: input.IntervalHours, StartMinuteUTC: input.StartMinuteUTC,
				ActorID: actor.ID,
			})
			if err != nil {
				return domain.ServerBackupSchedule{}, err
			}
			if err := auditMutation(ctx, tx, actor, command.RequestID, "server.backup_schedule.change",
				domain.ResourceRef{Kind: domain.ResourceKindServer, ID: string(serverID)}, before, after); err != nil {
				return domain.ServerBackupSchedule{}, err
			}
			return after, nil
		})
}
