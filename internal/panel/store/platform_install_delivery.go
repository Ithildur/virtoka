package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"slices"

	"github.com/Ithildur/virtoka/internal/domain"
)

func currentInstallNetworks(ctx context.Context, reader sqlReader, serverID domain.ServerID) ([]domain.NetworkAttachmentSpec, []domain.NICID, error) {
	rows, err := reader.QueryContext(ctx, `SELECT nic.id, nic.network_id, nic.firewall_enabled, nic.rate_policy_json,
		ips.v4, ips.v6, pd.prefix, ips.v4_count > 1 OR ips.v6_count > 1 OR pd.count > 1
		FROM server_nics nic
		CROSS JOIN LATERAL (SELECT
			MIN(prefix.id) FILTER (WHERE prefix.family = 4) AS v4, COUNT(DISTINCT prefix.id) FILTER (WHERE prefix.family = 4) AS v4_count,
			MIN(prefix.id) FILTER (WHERE prefix.family = 6) AS v6, COUNT(DISTINCT prefix.id) FILTER (WHERE prefix.family = 6) AS v6_count
			FROM ip_assignments assignment JOIN network_prefixes prefix ON prefix.id = assignment.prefix_id
			WHERE assignment.nic_id = nic.id AND assignment.lifecycle = 'active' AND prefix.allocation_mode = 'address') ips
		CROSS JOIN LATERAL (SELECT MIN(prefix_id) AS prefix, COUNT(DISTINCT prefix_id) AS count
			FROM prefix_delegations WHERE nic_id = nic.id AND lifecycle = 'active') pd
		WHERE nic.server_id = ? AND nic.lifecycle = 'active' ORDER BY nic.device_index`, serverID)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	var ids []domain.NICID
	var networks []domain.NetworkAttachmentSpec
	for rows.Next() {
		var id domain.NICID
		var nic domain.NetworkAttachmentSpec
		var raw string
		var ipv4, ipv6, delegation sql.NullString
		var multiple bool
		if err := rows.Scan(&id, &nic.NetworkID, &nic.Firewall, &raw, &ipv4, &ipv6, &delegation, &multiple); err != nil {
			return nil, nil, err
		}
		if multiple {
			return nil, nil, fmt.Errorf("%w: current NIC spans multiple prefix pools", ErrConflict)
		}
		if err := json.Unmarshal([]byte(raw), &nic.Rate); err != nil {
			return nil, nil, err
		}
		nic.IPv4PrefixID, nic.IPv6PrefixID, nic.IPv6DelegationPrefixID = ipv4.String, ipv6.String, delegation.String
		networks = append(networks, nic)
		ids = append(ids, id)
	}
	return networks, ids, rows.Err()
}

func (eligibility reinstallEligibility) delivery(ctx context.Context, reader sqlReadWriter, serverID domain.ServerID) (domain.ProvisioningProfileSpec, []domain.NativeMachineCapability, error) {
	networks, _, err := currentInstallNetworks(ctx, reader, serverID)
	if err != nil {
		return domain.ProvisioningProfileSpec{}, nil, err
	}
	for _, network := range networks {
		if err := requireServerNetwork(ctx, reader, eligibility.ProviderID, eligibility.HostID, network.NetworkID); err != nil {
			return domain.ProvisioningProfileSpec{}, nil, err
		}
	}
	spec := domain.ProvisioningProfileSpec{ProviderKind: eligibility.ProviderKind, Networks: networks, Server: domain.ServerTemplate{Kind: eligibility.Kind}}
	if _, err := profileNetworkAllocations(ctx, reader, eligibility.Plan, spec); err != nil {
		return spec, nil, err
	}
	if eligibility.PVE != nil {
		spec.StoragePool = eligibility.PVE.System.Storage.PoolID
		spec.SystemDiskSize = eligibility.PVE.System.Size
		return spec, nil, nil
	}
	if eligibility.Native != nil {
		host, err := getPlatformHost(ctx, reader, eligibility.HostID)
		if err != nil {
			return spec, nil, err
		}
		base, machines, err := installationBase(ctx, reader, host, domain.ProvisionServerIntent{
			ServerKind: eligibility.Kind, StorageLocation: eligibility.Native.SystemLocation, Networks: networks,
		}, eligibility.Plan)
		if err != nil {
			return spec, nil, err
		}
		base.SystemDiskSize = eligibility.Native.SystemSize
		for _, disk := range eligibility.Native.Data {
			if disk.Lifecycle == domain.VolumeLifecycleActive {
				base.DataDisks = append(base.DataDisks, domain.DataDiskSpec{SizeBytes: disk.Size, QoS: disk.QoS})
			}
		}
		base.Networks = networks
		current := eligibility.Native.State.Committed.Config
		qemu := &base.Server.NativeQEMU.QEMU
		qemu.OnBoot, qemu.Description, qemu.Tags = current.OnBoot, current.Description, current.Tags
		return base, machines, nil
	}
	return domain.ProvisioningProfileSpec{}, nil, fmt.Errorf("%w: current reinstall target is invalid", ErrConflict)
}

type installationRevision struct {
	id, name string
	revision domain.ImageRevisionID
}

// Submission locks the selected catalog row. Option lists use the same selection in a read snapshot.
func installationRevisions(ctx context.Context, reader sqlRowsQueryer, ids []string, storage domain.StorageRef, lock bool) ([]installationRevision, error) {
	query := `SELECT image.id, image.name, COALESCE(cached.revision_id, revision.id)
		FROM unnest(?::text[]) WITH ORDINALITY requested(id, position)
		JOIN catalog_images image ON image.id = requested.id
		JOIN LATERAL (
			SELECT id, contract_json FROM image_revisions WHERE image_id = image.id AND retired_at IS NULL
			ORDER BY (id = image.current_revision_id) DESC NULLS LAST, revision_number DESC LIMIT 1
		) revision ON revision.contract_json ->> 'purpose' = 'provisioning'
		` + cachedInstallationImage + `
		WHERE image.kind = 'bootable' AND image.enabled AND image.lifecycle = 'active'
		  AND (image.subscription_id IS NULL OR image.current_revision_id = revision.id)
		ORDER BY image.subscription_id IS NOT NULL, image.subscription_id = 'official', requested.position`
	if lock {
		query += " FOR SHARE OF image"
	}
	rows, err := reader.QueryContext(ctx, query, textArray(ids), nullStoragePoolID(storage.PoolID), nullStorageLocationID(storage.LocationID))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var revisions []installationRevision
	for rows.Next() {
		var item installationRevision
		if err := rows.Scan(&item.id, &item.name, &item.revision); err != nil {
			return nil, err
		}
		revisions = append(revisions, item)
	}
	return revisions, rows.Err()
}

func guestTimezone(requested, hostDefault string) (string, error) {
	if requested == "" {
		requested = hostDefault
	}
	if !domain.ValidGuestTimezone(requested) {
		return "", fmt.Errorf("%w: guest timezone is invalid", ErrInvalid)
	}
	return requested, nil
}

func (tx *PlatformTx) installationDelivery(ctx context.Context, intent domain.ProvisionServerIntent,
	plan domain.PlanSpec) (domain.ProvisioningProfileSpec, domain.Host, error) {
	var spec domain.ProvisioningProfileSpec
	if intent.HostID <= 0 || intent.ImageID == "" || intent.ServerKind.ProviderKind() == "" ||
		!slices.Contains(plan.SystemImages.AllowedImageIDs, intent.ImageID) {
		return spec, domain.Host{}, fmt.Errorf("%w: an allowed system image and target Host are required", ErrInvalid)
	}
	host, err := tx.GetHost(ctx, intent.HostID)
	if err != nil {
		return spec, host, err
	}
	spec, _, err = installationBase(ctx, tx.rw, host, intent, plan)
	if err != nil {
		return spec, host, err
	}
	spec, err = tx.pinInstallationImage(ctx, spec, intent.ImageID)
	return spec, host, err
}

func (tx *PlatformTx) lockInstallationImage(ctx context.Context, id string, storage domain.StorageRef) (domain.ImageRevisionID, error) {
	revisions, err := installationRevisions(ctx, tx.rw, []string{id}, storage, true)
	if err != nil {
		return "", err
	}
	if len(revisions) == 0 {
		return "", fmt.Errorf("%w: system image is unavailable", ErrConflict)
	}
	return revisions[0].revision, nil
}

func (tx *PlatformTx) pinInstallationImage(ctx context.Context, spec domain.ProvisioningProfileSpec, id string) (domain.ProvisioningProfileSpec, error) {
	revision, err := tx.lockInstallationImage(ctx, id, spec.StorageRef())
	if err != nil {
		return spec, err
	}
	spec.ImageRevision = revision
	if err := spec.Validate(); err != nil {
		return spec, fmt.Errorf("%w: installation resources are invalid: %v", ErrInvalid, err)
	}
	return spec, nil
}

func installationBase(ctx context.Context, reader sqlReadWriter, host domain.Host, intent domain.ProvisionServerIntent, plan domain.PlanSpec) (domain.ProvisioningProfileSpec, []domain.NativeMachineCapability, error) {
	var spec domain.ProvisioningProfileSpec
	if host.ProviderID == "" || intent.ServerKind.ProviderKind() != host.Profile.ProviderKind() {
		return spec, nil, fmt.Errorf("%w: Server kind does not match the Host", ErrConflict)
	}
	var err error
	var cpuTypes []string
	var machines []domain.NativeMachineCapability
	var qualification *domain.StorageQualification
	switch intent.ServerKind {
	case domain.ServerKindPVEQEMU:
		cpuTypes, err = pveHostCPUTypes(ctx, reader, host.ID)
	case domain.ServerKindNativeQEMU:
		machines, err = nativeHostMachineCapabilities(ctx, reader, host.ID)
		if err == nil {
			var location domain.StorageLocation
			location, err = getStorageLocation(ctx, reader, intent.StorageLocation)
			qualification = &location.Qualification
		}
	}
	if err != nil {
		return spec, nil, err
	}
	resolved, err := resolveProfileCreationDefaults(intent.ServerKind, host.VirtualizationDefaults, cpuTypes, machines, qualification)
	if err != nil {
		return spec, nil, err
	}
	spec = domain.ProvisioningProfileSpec{ProviderKind: intent.ServerKind.ProviderKind(),
		StoragePool: intent.StoragePool, StorageLocation: intent.StorageLocation,
		SystemDiskSize: plan.Resources.StorageBytes, SystemDiskQoS: plan.QoS.BlockIO,
		Networks: slices.Clone(intent.Networks),
		Server:   domain.ServerTemplate{Kind: intent.ServerKind}}
	for index := range spec.Networks {
		spec.Networks[index].Rate = plan.QoS.NIC
	}
	qemu := domain.QEMUSpec{VCPUs: plan.Resources.VCPUs, MemoryBytes: plan.Resources.MemoryBytes,
		CPUType: resolved.CPUType, OnBoot: resolved.OnBoot, GuestAgent: resolved.GuestAgent}
	switch intent.ServerKind {
	case domain.ServerKindPVEQEMU:
		spec.Server.PVEQEMU = &domain.PVEQEMUSpec{QEMU: qemu, Hardware: resolved.Hardware}
	case domain.ServerKindPVELXC:
		spec.Server.PVELXC = &domain.PVELXCSpec{Cores: plan.Resources.VCPUs,
			MemoryBytes: plan.Resources.MemoryBytes, OnBoot: resolved.OnBoot}
	case domain.ServerKindNativeQEMU:
		spec.Server.NativeQEMU = &domain.NativeQEMUSpec{QEMU: qemu, Hardware: *resolved.Hardware,
			Architecture: resolved.NativeMachine.Architecture, Machine: resolved.NativeMachine.Machine,
			BootOrder: []domain.NativeBootDevice{domain.NativeBootSystemDisk}}
	}
	return spec, machines, nil
}
