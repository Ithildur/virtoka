package control

import (
	"context"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/panel/store"
)

// noticeCommandScope identifies persisted command receipts independently of HTTP routing.
const noticeCommandScope = "/api/v1/maintenances"

// MaintenanceChange fixes the revision and optional replacement notice content.
type MaintenanceChange struct {
	ExpectedRevision uint64                  `json:"expected_revision"`
	Spec             *domain.MaintenanceSpec `json:"spec,omitzero"`
}

// CreateMaintenance records an unpublished notice using the shared command boundary.
func (service *ManagementService) CreateMaintenance(ctx context.Context, actor domain.AuthPrincipal, command Command,
	spec domain.MaintenanceSpec) (domain.Maintenance, bool, error) {
	if err := requireManagement(actor, "servers:write", domain.RoleAdministrator, domain.RoleOperator); err != nil {
		return domain.Maintenance{}, false, err
	}
	return runCommand(ctx, service, actor, command, "POST", noticeCommandScope, spec, 201, func(tx *store.PlatformTx) (domain.Maintenance, error) {
		notice, err := tx.CreateMaintenance(ctx, spec, principalRef(actor))
		if err != nil {
			return notice, err
		}
		return notice, auditMutation(ctx, tx, actor, command.RequestID, "maintenance.create", domain.ResourceRef{Kind: domain.ResourceKindMaintenance, ID: notice.ID}, nil, notice)
	})
}

// ChangeMaintenance publishes, edits or concludes a notice without changing Host state.
func (service *ManagementService) ChangeMaintenance(ctx context.Context, actor domain.AuthPrincipal, command Command, id, action string,
	input MaintenanceChange) (domain.Maintenance, bool, error) {
	if err := requireManagement(actor, "servers:write", domain.RoleAdministrator, domain.RoleOperator); err != nil {
		return domain.Maintenance{}, false, err
	}
	return runCommand(ctx, service, actor, command, "POST", noticeCommandScope+"/"+id+"/"+action, input, 200, func(tx *store.PlatformTx) (domain.Maintenance, error) {
		notice, err := tx.ChangeMaintenance(ctx, id, input.ExpectedRevision, action, input.Spec, principalRef(actor))
		if err != nil {
			return notice, err
		}
		return notice, auditMutation(ctx, tx, actor, command.RequestID, "maintenance."+action, domain.ResourceRef{Kind: domain.ResourceKindMaintenance, ID: id}, nil, notice)
	})
}
