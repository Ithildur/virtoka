package control

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/panel/store"
)

// EmergencyNetworkBlockCreate is intentionally deny-only and bounded. Per-rule
// expiry is rejected; one immutable block has one auditable expiry.
type EmergencyNetworkBlockCreate struct {
	Scope        domain.EmergencyNetworkScope `json:"scope"`
	ScopeID      string                       `json:"scope_id,omitempty"`
	Deny         []domain.NICDenyRule         `json:"deny"`
	Reason       string                       `json:"reason"`
	ExpiresAt    time.Time                    `json:"expires_at"`
	Confirmation string                       `json:"confirmation"`
}

type EmergencyNetworkBlockDecision struct {
	Reason       string `json:"reason,omitempty"`
	Confirmation string `json:"confirmation"`
}

func (service *ManagementService) CreateEmergencyNetworkBlock(ctx context.Context,
	actor domain.AuthPrincipal, command Command, input EmergencyNetworkBlockCreate) (store.EmergencyNetworkBlockResult, bool, error) {
	if err := requireEmergencyAdministrator(actor, service.now().UTC()); err != nil {
		return store.EmergencyNetworkBlockResult{}, false, err
	}
	if actor.Kind != domain.PrincipalKindAPIToken && input.Confirmation != emergencyCreateConfirmation(input.Scope, input.ScopeID) {
		return store.EmergencyNetworkBlockResult{}, false, fmt.Errorf("validation_failed: exact emergency confirmation is required")
	}
	return runCommand(ctx, service, actor, command, "POST", "/api/v1/networks/emergency-blocks",
		input, 201, func(tx *store.PlatformTx) (store.EmergencyNetworkBlockResult, error) {
			result, err := tx.CreateEmergencyNetworkBlock(ctx, store.EmergencyNetworkBlockCreate{
				Scope: input.Scope, ScopeID: input.ScopeID, Deny: input.Deny, Reason: input.Reason,
				ExpiresAt: input.ExpiresAt, Actor: principalRef(actor), RequestID: command.RequestID,
			})
			if err != nil {
				return store.EmergencyNetworkBlockResult{}, err
			}
			err = auditMutation(ctx, tx, actor, command.RequestID, "emergency_network_block.create",
				domain.ResourceRef{Kind: domain.ResourceKindNICPolicy, ID: string(result.Block.ID)}, nil, result.Block)
			return result, err
		})
}

func (service *ManagementService) ApproveEmergencyNetworkBlock(ctx context.Context,
	actor domain.AuthPrincipal, command Command, id domain.EmergencyNetworkBlockID,
	input EmergencyNetworkBlockDecision) (store.EmergencyNetworkBlockResult, bool, error) {
	if err := requireEmergencyAdministrator(actor, service.now().UTC()); err != nil {
		return store.EmergencyNetworkBlockResult{}, false, err
	}
	if input.Reason != "" || actor.Kind != domain.PrincipalKindAPIToken && input.Confirmation != "APPROVE "+string(id) {
		return store.EmergencyNetworkBlockResult{}, false, fmt.Errorf("validation_failed: exact emergency approval confirmation is required")
	}
	return runCommand(ctx, service, actor, command, "POST",
		"/api/v1/networks/emergency-blocks/"+string(id)+"/approval", input, 200,
		func(tx *store.PlatformTx) (store.EmergencyNetworkBlockResult, error) {
			result, err := tx.ApproveEmergencyNetworkBlock(ctx, id, principalRef(actor), command.RequestID)
			if err != nil {
				return store.EmergencyNetworkBlockResult{}, err
			}
			err = auditMutation(ctx, tx, actor, command.RequestID, "emergency_network_block.approve",
				domain.ResourceRef{Kind: domain.ResourceKindNICPolicy, ID: string(id)}, nil, result.Block)
			return result, err
		})
}

func (service *ManagementService) RevokeEmergencyNetworkBlock(ctx context.Context,
	actor domain.AuthPrincipal, command Command, id domain.EmergencyNetworkBlockID,
	input EmergencyNetworkBlockDecision) (store.EmergencyNetworkBlockResult, bool, error) {
	if err := requireEmergencyAdministrator(actor, service.now().UTC()); err != nil {
		return store.EmergencyNetworkBlockResult{}, false, err
	}
	if strings.TrimSpace(input.Reason) == "" || actor.Kind != domain.PrincipalKindAPIToken && input.Confirmation != "REVOKE "+string(id) {
		return store.EmergencyNetworkBlockResult{}, false, fmt.Errorf("validation_failed: reason and exact emergency revocation confirmation are required")
	}
	return runCommand(ctx, service, actor, command, "POST",
		"/api/v1/networks/emergency-blocks/"+string(id)+"/revocation", input, 200,
		func(tx *store.PlatformTx) (store.EmergencyNetworkBlockResult, error) {
			result, err := tx.RevokeEmergencyNetworkBlock(ctx, id, principalRef(actor), input.Reason, command.RequestID)
			if err != nil {
				return store.EmergencyNetworkBlockResult{}, err
			}
			err = auditMutation(ctx, tx, actor, command.RequestID, "emergency_network_block.revoke",
				domain.ResourceRef{Kind: domain.ResourceKindNICPolicy, ID: string(id)}, nil, result.Block)
			return result, err
		})
}

func requireEmergencyAdministrator(actor domain.AuthPrincipal, now time.Time) error {
	if err := requireManagement(actor, "settings:write", domain.RoleAdministrator); err != nil {
		return ErrForbidden
	}
	if !actor.HasActionAuthentication(now, dangerousReauthWindow) {
		return recentAuthenticationError(actor)
	}
	return nil
}

func emergencyCreateConfirmation(scope domain.EmergencyNetworkScope, id string) string {
	if scope == domain.EmergencyScopeGlobal {
		return "BLOCK GLOBAL"
	}
	return "BLOCK " + string(scope) + ":" + id
}
