package control

import (
	"context"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/panel/store"
)

// ServerStateChange changes service authorization independently of guest power.
type ServerStateChange struct {
	State domain.AdministrativeState `json:"state"`
}

// ChangeServerState exposes the existing administrative state to service integrations.
func (service *ManagementService) ChangeServerState(ctx context.Context, actor domain.AuthPrincipal, command Command,
	id domain.ServerID, input ServerStateChange) (domain.Server, bool, error) {
	if err := requireManagement(actor, "servers:write", domain.RoleAdministrator, domain.RoleOperator); err != nil {
		return domain.Server{}, false, err
	}
	return runCommand(ctx, service, actor, command, "PATCH", "/api/v1/servers/"+string(id)+"/administrative-state", input, 200, func(tx *store.PlatformTx) (domain.Server, error) {
		before, err := tx.GetServer(ctx, id)
		if err != nil {
			return domain.Server{}, err
		}
		after, err := tx.SetServerAdministrativeState(ctx, id, input.State)
		if err != nil {
			return domain.Server{}, err
		}
		if before.AdministrativeState != after.AdministrativeState {
			err = auditMutation(ctx, tx, actor, command.RequestID, "server.administrative_state.change", domain.ResourceRef{Kind: domain.ResourceKindServer, ID: string(id)}, before, after)
		}
		return after, err
	})
}
