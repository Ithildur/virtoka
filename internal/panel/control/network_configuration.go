package control

import (
	"context"
	"crypto/sha256"
	"fmt"
	"time"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/panel/store"
)

// NetworkConfigurationRevision identifies the exact pending draft.
type NetworkConfigurationRevision struct {
	ExpectedRevision uint64 `json:"expected_revision"`
}

// SaveNetworkConfiguration stages an interface edit without dispatching work.
func (service *ManagementService) SaveNetworkConfiguration(ctx context.Context, actor domain.AuthPrincipal, command Command, hostID domain.HostID, input store.NetworkConfigurationEdit) (store.HostNetworkConfiguration, bool, error) {
	if err := requireManagement(actor, "hosts:write", domain.RoleAdministrator, domain.RoleOperator); err != nil {
		return store.HostNetworkConfiguration{}, false, err
	}
	return runCommand(ctx, service, actor, command, "PUT", fmt.Sprintf("/api/v1/hosts/%d/network-configuration", hostID), input, 200,
		func(tx *store.PlatformTx) (store.HostNetworkConfiguration, error) {
			result, err := tx.SaveNetworkConfiguration(ctx, hostID, input)
			if err != nil {
				return result, err
			}
			return result, auditMutation(ctx, tx, actor, command.RequestID, "host.network.stage", domain.ResourceRef{Kind: domain.ResourceKindHost, ID: fmt.Sprint(hostID)}, nil, input)
		})
}

// DiscardNetworkConfiguration drops the pending draft without touching the host.
func (service *ManagementService) DiscardNetworkConfiguration(ctx context.Context, actor domain.AuthPrincipal, command Command, hostID domain.HostID, input NetworkConfigurationRevision) (store.HostNetworkConfiguration, bool, error) {
	if err := requireManagement(actor, "hosts:write", domain.RoleAdministrator, domain.RoleOperator); err != nil {
		return store.HostNetworkConfiguration{}, false, err
	}
	return runCommand(ctx, service, actor, command, "DELETE", fmt.Sprintf("/api/v1/hosts/%d/network-configuration", hostID), input, 200,
		func(tx *store.PlatformTx) (store.HostNetworkConfiguration, error) {
			result, err := tx.DiscardNetworkConfiguration(ctx, hostID, input.ExpectedRevision)
			if err != nil {
				return result, err
			}
			return result, auditMutation(ctx, tx, actor, command.RequestID, "host.network.discard", domain.ResourceRef{Kind: domain.ResourceKindHost, ID: fmt.Sprint(hostID)}, nil, input)
		})
}

// ApplyNetworkConfiguration submits the whole pending draft as one operation.
func (service *ManagementService) ApplyNetworkConfiguration(ctx context.Context, actor domain.AuthPrincipal, command Command, hostID domain.HostID, input NetworkConfigurationRevision) (domain.Operation, bool, error) {
	if err := requireManagement(actor, "hosts:write", domain.RoleAdministrator, domain.RoleOperator); err != nil {
		return domain.Operation{}, false, err
	}
	return runCommand(ctx, service, actor, command, "POST", fmt.Sprintf("/api/v1/hosts/%d/network-configuration/apply", hostID), input, 202,
		func(tx *store.PlatformTx) (domain.Operation, error) {
			return tx.ApplyNetworkConfiguration(ctx, hostID, input.ExpectedRevision, principalRef(actor), command.RequestID,
				domain.OperationIdempotency{Method: "POST", ResourceScope: fmt.Sprintf("/api/v1/hosts/%d/network-configuration/apply", hostID),
					KeyHash: sha256.Sum256(append([]byte("virtoka:operation-idempotency:v1\x00"), []byte(command.Key)...)), ExpiresAt: service.now().UTC().Add(7 * 24 * time.Hour)})
		})
}
