package control

import (
	"context"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/panel/store"
)

type BackupPlanCreate struct {
	Name string `json:"name"`
}

type BackupPlanDraftUpdate struct {
	ExpectedRevision uint64              `json:"expected_revision"`
	Policy           domain.BackupPolicy `json:"policy"`
}

type BackupPlanCreated struct {
	Plan  domain.BackupPlan      `json:"plan"`
	Draft domain.BackupPlanDraft `json:"draft"`
}

type ServerBackupPlanChange struct {
	RevisionID domain.BackupPlanRevisionID `json:"revision_id"`
	Reason     string                      `json:"reason"`
}

func (service *ManagementService) CreateBackupPlan(ctx context.Context, actor domain.AuthPrincipal,
	command Command, input BackupPlanCreate) (BackupPlanCreated, bool, error) {
	if err := requireManagement(actor, "backup_plans:write", domain.RoleAdministrator, domain.RoleOperator); err != nil {
		return BackupPlanCreated{}, false, err
	}
	return runCommand(ctx, service, actor, command, "POST", "/api/v1/backup-plans", input, 201,
		func(tx *store.PlatformTx) (BackupPlanCreated, error) {
			plan, draft, err := tx.CreateBackupPlan(ctx, input.Name, domain.DefaultBackupPolicy(), actor.ID)
			if err != nil {
				return BackupPlanCreated{}, err
			}
			result := BackupPlanCreated{Plan: plan, Draft: draft}
			if err := auditMutation(ctx, tx, actor, command.RequestID, "backup_plan.create",
				domain.ResourceRef{Kind: domain.ResourceKindBackupPlan, ID: string(plan.ID)}, nil, result); err != nil {
				return BackupPlanCreated{}, err
			}
			return result, nil
		})
}

func (service *ManagementService) UpdateBackupPlanDraft(ctx context.Context, actor domain.AuthPrincipal,
	command Command, id domain.BackupPlanID, input BackupPlanDraftUpdate) (domain.BackupPlanDraft, bool, error) {
	if err := requireManagement(actor, "backup_plans:write", domain.RoleAdministrator, domain.RoleOperator); err != nil {
		return domain.BackupPlanDraft{}, false, err
	}
	return runCommand(ctx, service, actor, command, "PATCH", "/api/v1/backup-plans/"+string(id)+"/draft", input, 200,
		func(tx *store.PlatformTx) (domain.BackupPlanDraft, error) {
			draft, err := tx.UpdateBackupPlanDraft(ctx, id, input.ExpectedRevision, input.Policy, actor.ID)
			if err != nil {
				return domain.BackupPlanDraft{}, err
			}
			if err := auditMutation(ctx, tx, actor, command.RequestID, "backup_plan.draft.update",
				domain.ResourceRef{Kind: domain.ResourceKindBackupPlan, ID: string(id)},
				map[string]uint64{"revision": input.ExpectedRevision}, draft); err != nil {
				return domain.BackupPlanDraft{}, err
			}
			return draft, nil
		})
}

func (service *ManagementService) PublishBackupPlan(ctx context.Context, actor domain.AuthPrincipal,
	command Command, id domain.BackupPlanID, input PublishDraft) (domain.BackupPlanRevision, bool, error) {
	if err := requireManagement(actor, "backup_plans:write", domain.RoleAdministrator, domain.RoleOperator); err != nil {
		return domain.BackupPlanRevision{}, false, err
	}
	return runCommand(ctx, service, actor, command, "POST", "/api/v1/backup-plans/"+string(id)+"/publish", input, 201,
		func(tx *store.PlatformTx) (domain.BackupPlanRevision, error) {
			revision, err := tx.PublishBackupPlan(ctx, id, input.ExpectedRevision, actor.ID)
			if err != nil {
				return domain.BackupPlanRevision{}, err
			}
			if err := auditMutation(ctx, tx, actor, command.RequestID, "backup_plan.publish",
				domain.ResourceRef{Kind: domain.ResourceKindBackupPlanRevision, ID: string(revision.ID)}, nil, revision); err != nil {
				return domain.BackupPlanRevision{}, err
			}
			return revision, nil
		})
}

func (service *ManagementService) RetireBackupPlanRevision(ctx context.Context, actor domain.AuthPrincipal,
	command Command, id domain.BackupPlanRevisionID, input RetireRevision) (RevisionRetired, bool, error) {
	if err := requireManagement(actor, "backup_plans:write", domain.RoleAdministrator, domain.RoleOperator); err != nil {
		return RevisionRetired{}, false, err
	}
	return runCommand(ctx, service, actor, command, "POST", "/api/v1/backup-plan-revisions/"+string(id)+"/retire", input, 200,
		func(tx *store.PlatformTx) (RevisionRetired, error) {
			if err := tx.RetireBackupPlanRevision(ctx, id, actor.ID, input.Reason); err != nil {
				return RevisionRetired{}, err
			}
			result := RevisionRetired{ID: string(id), RetiredAt: service.now().UTC()}
			return result, auditMutation(ctx, tx, actor, command.RequestID, "backup_plan_revision.retire",
				domain.ResourceRef{Kind: domain.ResourceKindBackupPlanRevision, ID: string(id)}, nil,
				map[string]string{"reason": input.Reason})
		})
}

func requireBackupPlanAssignment(actor domain.AuthPrincipal) error {
	return requireManagement(actor, "servers:write", domain.RoleAdministrator, domain.RoleOperator)
}

func (service *ManagementService) AssignServerBackupPlan(ctx context.Context, actor domain.AuthPrincipal,
	command Command, serverID domain.ServerID, input ServerBackupPlanChange) (domain.ServerBackupPlanAssignment, bool, error) {
	if err := requireBackupPlanAssignment(actor); err != nil {
		return domain.ServerBackupPlanAssignment{}, false, err
	}
	return runCommand(ctx, service, actor, command, "PUT", "/api/v1/servers/"+string(serverID)+"/backup-plan", input, 200,
		func(tx *store.PlatformTx) (domain.ServerBackupPlanAssignment, error) {
			assignment, err := tx.AssignBackupPlan(ctx, serverID, input.RevisionID, actor.ID, input.Reason)
			if err != nil {
				return domain.ServerBackupPlanAssignment{}, err
			}
			if err := auditMutation(ctx, tx, actor, command.RequestID, "server.backup_plan.assign",
				domain.ResourceRef{Kind: domain.ResourceKindServer, ID: string(serverID)}, nil, assignment); err != nil {
				return domain.ServerBackupPlanAssignment{}, err
			}
			return assignment, nil
		})
}
