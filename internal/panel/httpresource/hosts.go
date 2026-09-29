package httpresource

import (
	"time"

	"github.com/Ithildur/virtoka/internal/domain"
)

// HostSummary describes the public management view of a Host.
type HostSummary struct {
	ID                     domain.HostID             `json:"id"`
	ProviderID             domain.ProviderID         `json:"provider_id"`
	AvailabilityZoneID     domain.AvailabilityZoneID `json:"availability_zone_id"`
	AvailabilityZoneName   string                    `json:"availability_zone_name"`
	Name                   string                    `json:"name"`
	SSHAddress             string                    `json:"ssh_address"`
	SSHPort                uint16                    `json:"ssh_port"`
	Profile                domain.NodeProfile        `json:"profile"`
	ProviderProfile        domain.ProviderProfile    `json:"provider_profile"`
	Lifecycle              domain.HostLifecycle      `json:"lifecycle"`
	Enabled                bool                      `json:"enabled"`
	Maintenance            bool                      `json:"maintenance"`
	Connected              bool                      `json:"connected"`
	MigrationTransferReady bool                      `json:"migration_transfer_ready"`
	Architecture           string                    `json:"architecture,omitempty"`
	PVEClusterIdentity     string                    `json:"pve_cluster_identity,omitempty"`
	PVENodeName            string                    `json:"pve_node_name,omitempty"`
	Capabilities           domain.CapabilitySet      `json:"capabilities"`
	Version                string                    `json:"version,omitempty"`
	LastHeartbeatAt        *time.Time                `json:"last_heartbeat_at,omitempty"`
}

// Status follows the management list's connection, maintenance, and enabled priority.
func (host HostSummary) Status() string {
	if !host.Connected {
		return "unreachable"
	}
	if host.Maintenance {
		return "maintenance"
	}
	if !host.Enabled {
		return "disabled"
	}
	return "ready"
}

func hostSummaryFrom(host domain.Host) HostSummary {
	return HostSummary{
		ID: host.ID, ProviderID: host.ProviderID, AvailabilityZoneID: host.AvailabilityZoneID,
		AvailabilityZoneName: host.AvailabilityZoneName,
		Name:                 host.Name, Profile: host.Profile, ProviderProfile: host.ProviderProfile,
		SSHAddress: host.SSHAddress, SSHPort: host.SSHPort,
		Lifecycle: host.Lifecycle, Enabled: host.Enabled, Maintenance: host.Maintenance,
		Connected: host.Connected, MigrationTransferReady: host.DataPlaneAddress != "", Version: host.Version,
		Architecture: host.Architecture, PVEClusterIdentity: host.PVEClusterIdentity, PVENodeName: host.PVENodeName,
		Capabilities:    host.Capabilities,
		LastHeartbeatAt: host.LastSeenAt,
	}
}

// ConnectedHost projects the live control connection for the exact Host installation.
func (server *HostViews) ConnectedHost(host domain.Host) domain.Host {
	host.Connected = host.Lifecycle == domain.HostLifecycleEnrolled &&
		server.Connections.Connected(host.ID, host.InstallationID)
	return host
}

// HostSummary combines persisted Host facts with its live connection state.
func (server *HostViews) HostSummary(host domain.Host) HostSummary {
	return hostSummaryFrom(server.ConnectedHost(host))
}
