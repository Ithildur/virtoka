package control

import (
	"context"
	"fmt"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/panel/store"
)

// AvailabilityZoneCreate creates one availability zone.
type AvailabilityZoneCreate struct {
	Name string `json:"name"`
}

// AvailabilityZoneRename changes one zone's display name.
type AvailabilityZoneRename struct {
	Name string `json:"name"`
}

// AvailabilityZoneChange moves a Host to one zone.
type AvailabilityZoneChange struct {
	AvailabilityZoneID domain.AvailabilityZoneID `json:"availability_zone_id"`
}

// CreateAvailabilityZone creates one independently selectable zone.
func (service *ManagementService) CreateAvailabilityZone(ctx context.Context, actor domain.AuthPrincipal,
	command Command, input AvailabilityZoneCreate) (domain.AvailabilityZone, bool, error) {
	if err := requireManagement(actor, "hosts:write", domain.RoleAdministrator, domain.RoleOperator); err != nil {
		return domain.AvailabilityZone{}, false, err
	}
	return runCommand(ctx, service, actor, command, "POST", "/api/v1/availability-zones", input, 201,
		func(tx *store.PlatformTx) (domain.AvailabilityZone, error) {
			zone, err := tx.CreateAvailabilityZone(ctx, input.Name)
			if err != nil {
				return domain.AvailabilityZone{}, err
			}
			if err := auditMutation(ctx, tx, actor, command.RequestID, "availability_zone.create",
				domain.ResourceRef{Kind: domain.ResourceKindAvailabilityZone, ID: string(zone.ID)}, nil, zone); err != nil {
				return domain.AvailabilityZone{}, err
			}
			return zone, nil
		})
}

// RenameAvailabilityZone changes only one non-default zone's display name.
func (service *ManagementService) RenameAvailabilityZone(ctx context.Context, actor domain.AuthPrincipal,
	command Command, id domain.AvailabilityZoneID, input AvailabilityZoneRename) (domain.AvailabilityZone, bool, error) {
	if err := requireManagement(actor, "hosts:write", domain.RoleAdministrator, domain.RoleOperator); err != nil {
		return domain.AvailabilityZone{}, false, err
	}
	scope := "/api/v1/availability-zones/" + string(id)
	return runCommand(ctx, service, actor, command, "PATCH", scope, input, 200,
		func(tx *store.PlatformTx) (domain.AvailabilityZone, error) {
			before, err := tx.GetAvailabilityZone(ctx, id)
			if err != nil {
				return domain.AvailabilityZone{}, err
			}
			if before.Default {
				return domain.AvailabilityZone{}, fmt.Errorf("%w: default Availability zone cannot be renamed", store.ErrConflict)
			}
			if before.Name == input.Name {
				return before, nil
			}
			zone, err := tx.RenameAvailabilityZone(ctx, id, input.Name)
			if err != nil {
				return domain.AvailabilityZone{}, err
			}
			if err := auditMutation(ctx, tx, actor, command.RequestID, "availability_zone.rename",
				domain.ResourceRef{Kind: domain.ResourceKindAvailabilityZone, ID: string(id)}, before, zone); err != nil {
				return domain.AvailabilityZone{}, err
			}
			return zone, nil
		})
}

// ChangeAvailabilityZone moves one Host and its current Servers to one zone.
func (service *ManagementService) ChangeAvailabilityZone(ctx context.Context, actor domain.AuthPrincipal,
	command Command, hostID domain.HostID, input AvailabilityZoneChange) (domain.Host, bool, error) {
	if err := requireManagement(actor, "hosts:write", domain.RoleAdministrator, domain.RoleOperator); err != nil {
		return domain.Host{}, false, err
	}
	scope := "/api/v1/hosts/" + fmt.Sprint(hostID) + "/availability-zone"
	return runCommand(ctx, service, actor, command, "PATCH", scope, input, 200,
		func(tx *store.PlatformTx) (domain.Host, error) {
			before, err := tx.GetHost(ctx, hostID)
			if err != nil {
				return domain.Host{}, err
			}
			if before.AvailabilityZoneID == input.AvailabilityZoneID {
				return before, nil
			}
			host, err := tx.SetAvailabilityZone(ctx, hostID, input.AvailabilityZoneID)
			if err != nil {
				return domain.Host{}, err
			}
			if err := auditMutation(ctx, tx, actor, command.RequestID, "host.availability_zone.change",
				domain.ResourceRef{Kind: domain.ResourceKindHost, ID: fmt.Sprint(hostID)}, before, host); err != nil {
				return domain.Host{}, err
			}
			return host, nil
		})
}
