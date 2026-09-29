package control

import (
	"context"
	"crypto/sha256"
	"encoding/json/v2"
	"fmt"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/panel/store"
)

type FirewallPolicyCreate struct {
	Name  string                   `json:"name"`
	Rules []domain.NICFirewallRule `json:"rules"`
}

type FirewallPolicyCreated struct {
	Policy   domain.FirewallPolicy         `json:"policy"`
	Revision domain.FirewallPolicyRevision `json:"revision"`
}

type FirewallPolicyRevisionPublish struct {
	Rules []domain.NICFirewallRule `json:"rules"`
}

type FirewallPolicyAssign struct {
	RevisionID domain.FirewallPolicyRevisionID `json:"revision_id,omitempty"`
}

type FirewallPolicyRollout struct {
	ImpactDigest string                               `json:"impact_digest,omitempty"`
	Targets      []domain.FirewallPolicyRolloutTarget `json:"targets,omitempty"`
}

// NICFirewallApply replaces the NIC's local rules against its current assignment.
type NICFirewallApply struct {
	ExpectedSequence uint64                   `json:"expected_sequence"`
	Rules            []domain.NICFirewallRule `json:"rules"`
}

// TenantFirewallApply replaces tenant rules or changes only their switch.
type TenantFirewallApply struct {
	ExpectedSequence uint64                   `json:"expected_sequence"`
	Rules            []domain.NICFirewallRule `json:"rules,omitzero"`
	Enabled          *bool                    `json:"enabled,omitzero"`
}

func (service *ManagementService) CreateFirewallPolicy(ctx context.Context, actor domain.AuthPrincipal,
	command Command, input FirewallPolicyCreate) (FirewallPolicyCreated, bool, error) {
	if err := requirePolicyAdministrator(actor); err != nil {
		return FirewallPolicyCreated{}, false, err
	}
	return runCommand(ctx, service, actor, command, "POST", "/api/v1/firewall-policies",
		input, 201, func(tx *store.PlatformTx) (FirewallPolicyCreated, error) {
			policy, revision, err := tx.CreateFirewallPolicy(ctx, input.Name, input.Rules, actor.ID)
			if err != nil {
				return FirewallPolicyCreated{}, err
			}
			result := FirewallPolicyCreated{Policy: policy, Revision: revision}
			err = auditMutation(ctx, tx, actor, command.RequestID, "firewall_policy.create",
				domain.ResourceRef{Kind: domain.ResourceKindNICPolicy, ID: string(policy.ID)}, nil, map[string]any{"name": policy.Name, "revision_id": revision.ID})
			return result, err
		})
}

func (service *ManagementService) PublishFirewallPolicyRevision(ctx context.Context,
	actor domain.AuthPrincipal, command Command, policyID domain.FirewallPolicyID,
	input FirewallPolicyRevisionPublish) (domain.FirewallPolicyRevision, bool, error) {
	if err := requirePolicyAdministrator(actor); err != nil {
		return domain.FirewallPolicyRevision{}, false, err
	}
	path := "/api/v1/firewall-policies/" + string(policyID) + "/revisions"
	return runCommand(ctx, service, actor, command, "POST", path, input, 201,
		func(tx *store.PlatformTx) (domain.FirewallPolicyRevision, error) {
			revision, err := tx.PublishFirewallPolicyRevision(ctx, policyID, input.Rules, actor.ID)
			if err != nil {
				return domain.FirewallPolicyRevision{}, err
			}
			err = auditMutation(ctx, tx, actor, command.RequestID, "firewall_policy.publish",
				domain.ResourceRef{Kind: domain.ResourceKindNICPolicy, ID: string(revision.ID)}, nil, map[string]any{"policy_id": policyID, "revision_id": revision.ID, "rules": len(revision.Rules)})
			return revision, err
		})
}

func (service *ManagementService) AssignFirewallPolicy(ctx context.Context,
	actor domain.AuthPrincipal, command Command, scope domain.FirewallPolicyScope, scopeID string,
	input FirewallPolicyAssign) (store.FirewallPolicyAssignResult, bool, error) {
	if err := requirePolicyAdministrator(actor); err != nil {
		return store.FirewallPolicyAssignResult{}, false, ErrForbidden
	}
	if !actor.HasActionAuthentication(service.now().UTC(), dangerousReauthWindow) {
		return store.FirewallPolicyAssignResult{}, false, recentAuthenticationError(actor)
	}
	path := fmt.Sprintf("/api/v1/firewall-policy-assignments/%s/%s", scope, scopeID)
	return runCommand(ctx, service, actor, command, "PUT", path, input, 200,
		func(tx *store.PlatformTx) (store.FirewallPolicyAssignResult, error) {
			result, err := tx.AssignFirewallPolicy(ctx, store.FirewallPolicyAssign{
				Scope: scope, ScopeID: scopeID, RevisionID: input.RevisionID,
				Actor: principalRef(actor), RequestID: command.RequestID,
			})
			if err != nil {
				return store.FirewallPolicyAssignResult{}, err
			}
			err = auditMutation(ctx, tx, actor, command.RequestID, "firewall_policy.assign",
				domain.ResourceRef{Kind: domain.ResourceKindNICPolicy,
					ID: string(scope) + ":" + scopeID}, nil, result.Assignment)
			return result, err
		})
}

func (service *ManagementService) RolloutFirewallPolicyRevision(ctx context.Context,
	actor domain.AuthPrincipal, command Command, policyID domain.FirewallPolicyID,
	revisionID domain.FirewallPolicyRevisionID,
	input FirewallPolicyRollout) (store.FirewallPolicyRolloutResult, bool, error) {
	if err := requirePolicyAdministrator(actor); err != nil {
		return store.FirewallPolicyRolloutResult{}, false, ErrForbidden
	}
	if !actor.HasActionAuthentication(service.now().UTC(), dangerousReauthWindow) {
		return store.FirewallPolicyRolloutResult{}, false, recentAuthenticationError(actor)
	}
	path := fmt.Sprintf("/api/v1/firewall-policies/%s/revisions/%s/rollouts", policyID, revisionID)
	raw, err := json.Marshal(input)
	if err != nil {
		return store.FirewallPolicyRolloutResult{}, false, err
	}
	digest := fmt.Sprintf("sha256:%x", sha256.Sum256(raw))
	return runCommand(ctx, service, actor, command, "POST", path, digest, 201,
		func(tx *store.PlatformTx) (store.FirewallPolicyRolloutResult, error) {
			result, err := tx.RolloutFirewallPolicyRevision(ctx, store.FirewallPolicyRollout{
				PolicyID: policyID, RevisionID: revisionID, Targets: input.Targets, ImpactDigest: input.ImpactDigest,
				Actor: principalRef(actor), RequestID: command.RequestID,
			})
			if err != nil {
				return store.FirewallPolicyRolloutResult{}, err
			}
			err = auditMutation(ctx, tx, actor, command.RequestID, "firewall_policy.rollout",
				domain.ResourceRef{Kind: domain.ResourceKindNICPolicy, ID: string(revisionID)},
				map[string]any{"request_digest": digest}, map[string]any{
					"rollout_id": result.RolloutID, "assignments": result.AssignmentCount, "hosts": result.HostCount,
				})
			return result, err
		})
}

// ApplyNICFirewallRules saves and dispatches one authorized NIC rule change.
func (service *ManagementService) ApplyNICFirewallRules(ctx context.Context,
	actor domain.AuthPrincipal, command Command, nicID domain.NICID, input NICFirewallApply) (store.NICFirewallApplyResult, bool, error) {
	if err := requirePolicyAdministrator(actor); err != nil {
		return store.NICFirewallApplyResult{}, false, err
	}
	if !actor.HasActionAuthentication(service.now().UTC(), dangerousReauthWindow) {
		return store.NICFirewallApplyResult{}, false, recentAuthenticationError(actor)
	}
	if input.Rules == nil {
		return store.NICFirewallApplyResult{}, false, fmt.Errorf("%w: NIC firewall rules are required", store.ErrInvalid)
	}
	path := "/api/v1/firewall-policy-assignments/nic/" + string(nicID) + "/rules"
	return runCommand(ctx, service, actor, command, "PUT", path, input, 200,
		func(tx *store.PlatformTx) (store.NICFirewallApplyResult, error) {
			result, err := tx.ApplyNICFirewallRules(ctx, nicID, input.ExpectedSequence, input.Rules, principalRef(actor), command.RequestID)
			if err != nil {
				return store.NICFirewallApplyResult{}, err
			}
			err = auditMutation(ctx, tx, actor, command.RequestID, "firewall_policy.nic_rules",
				domain.ResourceRef{Kind: domain.ResourceKindNICPolicy, ID: "nic:" + string(nicID)}, input.ExpectedSequence, result.Firewall.Sequence)
			return result, err
		})
}

func requirePolicyAdministrator(actor domain.AuthPrincipal) error {
	return requireManagement(actor, "settings:write", domain.RoleAdministrator)
}
