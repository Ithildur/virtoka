package control

import (
	"context"
	"fmt"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/panel/store"
)

// MeterAuditResolution records the administrator's review of a Panel audit incident.
type MeterAuditResolution struct {
	Reason string `json:"reason"`
}

// ResolveMeterAudit closes only a Panel-owned audit incident, preserving historical loss evidence.
func (service *ManagementService) ResolveMeterAudit(ctx context.Context, actor domain.AuthPrincipal,
	command Command, hostID domain.HostID, eventID string, input MeterAuditResolution) (domain.MeterIntegrityEvent, bool, error) {
	if err := requireManagement(actor, "usage:write", domain.RoleAdministrator); err != nil {
		return domain.MeterIntegrityEvent{}, false, err
	}
	scope := fmt.Sprintf("/api/v1/hosts/%d/meter/integrity-events/%s/resolve", hostID, eventID)
	return runCommand(ctx, service, actor, command, "POST", scope, input, 200,
		func(tx *store.PlatformTx) (domain.MeterIntegrityEvent, error) {
			event, err := tx.ResolveMeterAudit(ctx, hostID, eventID, input.Reason)
			if err != nil {
				return domain.MeterIntegrityEvent{}, err
			}
			if err := auditMutation(ctx, tx, actor, command.RequestID, "meter.audit.resolve",
				domain.ResourceRef{Kind: domain.ResourceKindHost, ID: fmt.Sprint(hostID)}, nil, event); err != nil {
				return domain.MeterIntegrityEvent{}, err
			}
			return event, nil
		})
}
