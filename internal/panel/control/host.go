package control

import (
	"context"
	"fmt"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/panel/store"
)

// HostCreate starts enrollment without carrying a bootstrap credential.
type HostCreate struct {
	Name               string                    `json:"name"`
	AvailabilityZoneID domain.AvailabilityZoneID `json:"availability_zone_id"`
	SSHAddress         string                    `json:"ssh_address"`
	SSHPort            uint16                    `json:"ssh_port"`
	DataPlaneAddress   string                    `json:"data_plane_address,omitempty"`
	ProviderProfile    domain.ProviderProfile    `json:"provider_profile"`
}

// HostRename changes one Host's Panel display name.
type HostRename struct {
	Name string `json:"name"`
}

// HostEnabledChange controls whether one Host accepts new placements.
type HostEnabledChange struct {
	Enabled bool `json:"enabled"`
}

// HostDefaultPublish creates one immutable safe-default revision.
type HostDefaultPublish struct {
	ExpectedRevision uint64                  `json:"expected_revision"`
	Defaults         domain.HostSafeDefaults `json:"defaults"`
}

// NativeConfigTrackingChange selects whether future Host safe defaults may
// materialize complete pending revisions for one Native Server.
type NativeConfigTrackingChange struct {
	ExpectedRevision string                            `json:"expected_revision"`
	Policy           domain.NativeConfigTrackingPolicy `json:"policy"`
}

// CreateHost starts an enrollment record without accepting secrets. SSH is an
// optional address pair because outbound-only Nodes use manual pairing.
func (service *ManagementService) CreateHost(ctx context.Context, actor domain.AuthPrincipal, command Command, input HostCreate) (domain.Host, bool, error) {
	if err := requireManagement(actor, "hosts:write", domain.RoleAdministrator, domain.RoleOperator); err != nil {
		return domain.Host{}, false, err
	}
	return runCommand(ctx, service, actor, command, "POST", "/api/v1/hosts", input, 201,
		func(tx *store.PlatformTx) (domain.Host, error) {
			host, err := tx.CreateHost(ctx, store.HostCreate(input))
			if err != nil {
				return domain.Host{}, err
			}
			if host.Profile == domain.NodeProfileNativeQEMU {
				defaults, revision, err := tx.GlobalVirtualizationDefaults(ctx)
				if err != nil {
					return domain.Host{}, err
				}
				if revision != host.VirtualizationDefaultsSourceRevision {
					return domain.Host{}, fmt.Errorf("%w: global virtualization defaults changed during creation", store.ErrConflict)
				}
				if _, err := tx.PublishHostDefault(ctx, host.ID, 0,
					domain.HostSafeDefaults{SchemaVersion: 1, OnBoot: defaults.QEMU.OnBoot}, actor.ID); err != nil {
					return domain.Host{}, err
				}
			}
			if err := auditMutation(ctx, tx, actor, command.RequestID, "host.create",
				domain.ResourceRef{Kind: domain.ResourceKindHost, ID: fmt.Sprint(host.ID)}, nil, host); err != nil {
				return domain.Host{}, err
			}
			return host, nil
		})
}

// RenameHost changes only the Panel display name, not Provider identity.
func (service *ManagementService) RenameHost(ctx context.Context, actor domain.AuthPrincipal,
	command Command, hostID domain.HostID, input HostRename) (domain.Host, bool, error) {
	if err := requireManagement(actor, "hosts:write", domain.RoleAdministrator, domain.RoleOperator); err != nil {
		return domain.Host{}, false, err
	}
	scope := "/api/v1/hosts/" + fmt.Sprint(hostID)
	return runCommand(ctx, service, actor, command, "PATCH", scope, input, 200,
		func(tx *store.PlatformTx) (domain.Host, error) {
			before, err := tx.GetHost(ctx, hostID)
			if err != nil {
				return domain.Host{}, err
			}
			if before.Lifecycle == domain.HostLifecycleRemoved {
				return domain.Host{}, fmt.Errorf("%w: removed Host cannot be renamed", store.ErrConflict)
			}
			if before.Name == input.Name {
				return before, nil
			}
			host, err := tx.RenameHost(ctx, hostID, input.Name)
			if err != nil {
				return domain.Host{}, err
			}
			if err := auditMutation(ctx, tx, actor, command.RequestID, "host.rename",
				domain.ResourceRef{Kind: domain.ResourceKindHost, ID: fmt.Sprint(hostID)}, before, host); err != nil {
				return domain.Host{}, err
			}
			return host, nil
		})
}

// ChangeHostEnabled controls new placement eligibility without freezing current Servers.
func (service *ManagementService) ChangeHostEnabled(ctx context.Context, actor domain.AuthPrincipal,
	command Command, hostID domain.HostID, input HostEnabledChange) (domain.Host, bool, error) {
	if err := requireManagement(actor, "hosts:write", domain.RoleAdministrator, domain.RoleOperator); err != nil {
		return domain.Host{}, false, err
	}
	scope := "/api/v1/hosts/" + fmt.Sprint(hostID) + "/enabled"
	return runCommand(ctx, service, actor, command, "PATCH", scope, input, 200,
		func(tx *store.PlatformTx) (domain.Host, error) {
			before, err := tx.GetHost(ctx, hostID)
			if err != nil {
				return domain.Host{}, err
			}
			if before.Lifecycle != domain.HostLifecycleEnrolled {
				return domain.Host{}, fmt.Errorf("%w: Host is not enrolled", store.ErrConflict)
			}
			if before.Enabled == input.Enabled {
				return before, nil
			}
			host, err := tx.SetHostEnabled(ctx, hostID, input.Enabled)
			if err != nil {
				return domain.Host{}, err
			}
			if err := auditMutation(ctx, tx, actor, command.RequestID, "host.enabled.change",
				domain.ResourceRef{Kind: domain.ResourceKindHost, ID: fmt.Sprint(hostID)}, before, host); err != nil {
				return domain.Host{}, err
			}
			return host, nil
		})
}

// PublishHostDefault materializes safe defaults without creating a mutable
// runtime inheritance relation.
func (service *ManagementService) PublishHostDefault(ctx context.Context, actor domain.AuthPrincipal,
	command Command, hostID domain.HostID, input HostDefaultPublish) (domain.HostDefaultPublication, bool, error) {
	if err := requireManagement(actor, "hosts:write", domain.RoleAdministrator); err != nil {
		return domain.HostDefaultPublication{}, false, err
	}
	scope := "/api/v1/hosts/" + fmt.Sprint(hostID) + "/default-revisions"
	return runCommand(ctx, service, actor, command, "POST", scope, input, 201,
		func(tx *store.PlatformTx) (domain.HostDefaultPublication, error) {
			publication, err := tx.PublishHostDefault(ctx, hostID, input.ExpectedRevision,
				input.Defaults, actor.ID)
			if err != nil {
				return domain.HostDefaultPublication{}, err
			}
			if err := auditMutation(ctx, tx, actor, command.RequestID, "host.defaults.publish",
				domain.ResourceRef{Kind: domain.ResourceKindHost, ID: fmt.Sprint(hostID)},
				map[string]any{"expected_revision": input.ExpectedRevision}, publication); err != nil {
				return domain.HostDefaultPublication{}, err
			}
			return publication, nil
		})
}

// ChangeNativeConfigTracking updates only the administrative tracking policy;
// it does not apply a pending Provider change.
func (service *ManagementService) ChangeNativeConfigTracking(ctx context.Context, actor domain.AuthPrincipal,
	command Command, serverID domain.ServerID, input NativeConfigTrackingChange) (domain.NativeConfigState, bool, error) {
	if err := requireManagement(actor, "servers:write", domain.RoleAdministrator); err != nil {
		return domain.NativeConfigState{}, false, err
	}
	scope := "/api/v1/servers/" + string(serverID) + "/native-config-tracking"
	return runCommand(ctx, service, actor, command, "PATCH", scope, input, 200,
		func(tx *store.PlatformTx) (domain.NativeConfigState, error) {
			before, err := tx.NativeConfigState(ctx, serverID)
			if err != nil {
				return domain.NativeConfigState{}, err
			}
			after, err := tx.SetNativeConfigTracking(ctx, serverID, input.ExpectedRevision,
				input.Policy, actor.ID)
			if err != nil {
				return domain.NativeConfigState{}, err
			}
			if err := auditMutation(ctx, tx, actor, command.RequestID, "server.native_config_tracking.change",
				domain.ResourceRef{Kind: domain.ResourceKindServer, ID: string(serverID)}, before, after); err != nil {
				return domain.NativeConfigState{}, err
			}
			return after, nil
		})
}
