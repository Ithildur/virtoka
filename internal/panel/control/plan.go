package control

import (
	"context"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/panel/store"
)

// PlanCreate creates a stable Plan and its first draft.
type PlanCreate struct {
	Name string `json:"name"`
}

// PlanDraftUpdate replaces a mutable draft under optimistic concurrency.
type PlanDraftUpdate struct {
	ExpectedRevision uint64          `json:"expected_revision"`
	Spec             domain.PlanSpec `json:"spec"`
}

// PlanCreated is the exact non-secret response stored for idempotent replay.
type PlanCreated struct {
	Plan  domain.Plan      `json:"plan"`
	Draft domain.PlanDraft `json:"draft"`
}

// CreatePlan creates the stable identity and first mutable draft.
func (service *ManagementService) CreatePlan(ctx context.Context, actor domain.AuthPrincipal, command Command, input PlanCreate) (PlanCreated, bool, error) {
	if err := requireManagement(actor, "plans:write", domain.RoleAdministrator, domain.RoleOperator); err != nil {
		return PlanCreated{}, false, err
	}
	return runCommand(ctx, service, actor, command, "POST", "/api/v1/plans", input, 201,
		func(tx *store.PlatformTx) (PlanCreated, error) {
			plan, draft, err := tx.CreatePlan(ctx, input.Name, domain.DefaultPlanSpec(), actor.ID)
			result := PlanCreated{Plan: plan, Draft: draft}
			if err != nil {
				return PlanCreated{}, err
			}
			if err := auditMutation(ctx, tx, actor, command.RequestID, "plan.create",
				domain.ResourceRef{Kind: domain.ResourceKindPlan, ID: string(plan.ID)}, nil, result); err != nil {
				return PlanCreated{}, err
			}
			return result, nil
		})
}

// UpdatePlanDraft replaces only mutable draft content.
func (service *ManagementService) UpdatePlanDraft(ctx context.Context, actor domain.AuthPrincipal, command Command, id domain.PlanID, input PlanDraftUpdate) (domain.PlanDraft, bool, error) {
	if err := requireManagement(actor, "plans:write", domain.RoleAdministrator, domain.RoleOperator); err != nil {
		return domain.PlanDraft{}, false, err
	}
	return runCommand(ctx, service, actor, command, "PATCH", "/api/v1/plans/"+string(id)+"/draft", input, 200,
		func(tx *store.PlatformTx) (domain.PlanDraft, error) {
			draft, err := tx.UpdatePlanDraft(ctx, id, input.ExpectedRevision, input.Spec, actor.ID)
			if err != nil {
				return domain.PlanDraft{}, err
			}
			if err := auditMutation(ctx, tx, actor, command.RequestID, "plan.draft.update",
				domain.ResourceRef{Kind: domain.ResourceKindPlan, ID: string(id)},
				map[string]uint64{"revision": input.ExpectedRevision}, draft); err != nil {
				return domain.PlanDraft{}, err
			}
			return draft, nil
		})
}

// PublishPlan snapshots a mutable draft as an immutable revision.
func (service *ManagementService) PublishPlan(ctx context.Context, actor domain.AuthPrincipal, command Command, id domain.PlanID, input PublishDraft) (domain.PlanRevision, bool, error) {
	if err := requireManagement(actor, "plans:write", domain.RoleAdministrator, domain.RoleOperator); err != nil {
		return domain.PlanRevision{}, false, err
	}
	return runCommand(ctx, service, actor, command, "POST", "/api/v1/plans/"+string(id)+"/publish", input, 201,
		func(tx *store.PlatformTx) (domain.PlanRevision, error) {
			revision, err := tx.PublishPlan(ctx, id, input.ExpectedRevision, actor.ID)
			if err != nil {
				return domain.PlanRevision{}, err
			}
			if err := auditMutation(ctx, tx, actor, command.RequestID, "plan.publish",
				domain.ResourceRef{Kind: domain.ResourceKindPlanRevision, ID: string(revision.ID)}, nil, revision); err != nil {
				return domain.PlanRevision{}, err
			}
			return revision, nil
		})
}

// RetirePlanRevision prevents new assignments without changing its contents.
func (service *ManagementService) RetirePlanRevision(ctx context.Context, actor domain.AuthPrincipal, command Command, id domain.PlanRevisionID, input RetireRevision) (RevisionRetired, bool, error) {
	if err := requireManagement(actor, "plans:write", domain.RoleAdministrator, domain.RoleOperator); err != nil {
		return RevisionRetired{}, false, err
	}
	return runCommand(ctx, service, actor, command, "POST", "/api/v1/plan-revisions/"+string(id)+"/retire", input, 200,
		func(tx *store.PlatformTx) (RevisionRetired, error) {
			if err := tx.RetirePlanRevision(ctx, id, actor.ID, input.Reason); err != nil {
				return RevisionRetired{}, err
			}
			result := RevisionRetired{ID: string(id), RetiredAt: service.now().UTC()}
			return result, auditMutation(ctx, tx, actor, command.RequestID,
				"plan_revision.retire", domain.ResourceRef{Kind: domain.ResourceKindPlanRevision, ID: string(id)}, nil,
				map[string]string{"reason": input.Reason})
		})
}
