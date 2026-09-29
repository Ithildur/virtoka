package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math/big"
	"net/netip"
	"slices"
	"strings"
	"time"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/nodeproto"
)

// NetworkDetail is the complete public configuration of one platform Network.
// Provider-specific device strings remain confined to verified Host bindings.
type NetworkDetail struct {
	Network  domain.Network              `json:"network"`
	Prefixes []domain.NetworkPrefix      `json:"prefixes"`
	Bindings []domain.NetworkHostBinding `json:"bindings"`
}

// IPGroupSummary is one address-family-specific allocation group in the
// unified IPAM namespace.
type IPGroupSummary struct {
	ID                            string                       `json:"id"`
	NetworkID                     domain.NetworkID             `json:"network_id"`
	NetworkName                   string                       `json:"network_name"`
	ProviderID                    domain.ProviderID            `json:"provider_id"`
	ProviderKind                  domain.ProviderKind          `json:"provider_kind"`
	Networks                      []IPGroupNetwork             `json:"networks"`
	AvailabilityZoneID            domain.AvailabilityZoneID    `json:"availability_zone_id"`
	Family                        uint8                        `json:"family"`
	Prefix                        netip.Prefix                 `json:"prefix"`
	Gateway                       netip.Addr                   `json:"gateway"`
	AllocationMode                domain.IPAllocationMode      `json:"allocation_mode"`
	AddressAssignmentMode         domain.AddressAssignmentMode `json:"address_assignment_mode"`
	DelegatedPrefixLength         uint8                        `json:"delegated_prefix_length,omitzero"`
	RangeCount                    uint32                       `json:"range_count"`
	ReservationCount              uint32                       `json:"reservation_count"`
	AssignedAddressCount          uint32                       `json:"assigned_address_count"`
	TotalIPv424Units              uint8                        `json:"total_ipv4_24_units,omitzero"`
	AllocatedIPv424Units          uint8                        `json:"allocated_ipv4_24_units,omitzero"`
	AvailableIPv424Units          uint8                        `json:"available_ipv4_24_units,omitzero"`
	DelegatedPrefixCount          uint32                       `json:"delegated_prefix_count"`
	DelegatedPrefixCapacity       string                       `json:"delegated_prefix_capacity,omitempty"`
	AvailableDelegatedPrefixCount string                       `json:"available_delegated_prefix_count,omitempty"`
	CreatedAt                     time.Time                    `json:"created_at"`
}

// IPGroupNetwork identifies an active Network using an address pool.
type IPGroupNetwork struct {
	ID   domain.NetworkID `json:"id"`
	Name string           `json:"name"`
}

// HostVirtualization is the typed virtualization observation shown on the
// Host administration page. It never exposes raw backend payloads or command output.
type HostVirtualization struct {
	Profile  domain.NodeProfile   `json:"profile"`
	Capacity *domain.HostCapacity `json:"capacity,omitzero"`
	PVE      *PVEHostFacts        `json:"pve,omitzero"`
	Native   *NativeHostFacts     `json:"native,omitzero"`
}

type PVEHostFacts struct {
	NodeName          string                     `json:"node_name"`
	Version           string                     `json:"version"`
	CPUModel          string                     `json:"cpu_model"`
	CPUTypes          []string                   `json:"cpu_types"`
	Nodes             []nodeproto.PVEClusterNode `json:"nodes"`
	ObservedAt        time.Time                  `json:"observed_at"`
	NetworkObservedAt *time.Time                 `json:"network_observed_at,omitempty"`
}

type NativeHostFacts struct {
	HostIdentity      string                           `json:"host_identity"`
	LibvirtVersion    string                           `json:"libvirt_version"`
	QEMUVersion       string                           `json:"qemu_version"`
	SecurityDriver    string                           `json:"security_driver"`
	OperatingSystem   domain.NativeHostOS              `json:"operating_system"`
	KVMAvailable      bool                             `json:"kvm_available"`
	CgroupV2          bool                             `json:"cgroup_v2"`
	QEMUUser          string                           `json:"qemu_user,omitempty"`
	QEMUUserVerified  bool                             `json:"qemu_user_verified"`
	PrivilegedQEMU    bool                             `json:"privileged_qemu"`
	TimeSynchronized  bool                             `json:"time_synchronized"`
	Migration         domain.NativeMigrationCapability `json:"migration"`
	CPUModel          string                           `json:"cpu_model"`
	HostCPU           domain.NativeHostCPU             `json:"host_cpu"`
	Machines          []domain.NativeMachineCapability `json:"machines"`
	ObservedAt        time.Time                        `json:"observed_at"`
	NetworkObservedAt *time.Time                       `json:"network_observed_at,omitempty"`
}

// GetHostVirtualization returns the latest immutable-shape Host capability
// observation for exactly one installed profile.
func (s *Platform) GetHostVirtualization(ctx context.Context, hostID domain.HostID) (HostVirtualization, error) {
	var profile domain.NodeProfile
	if err := s.db.QueryRowContext(ctx, `SELECT profile FROM hosts WHERE id = ?
		AND lifecycle = 'enrolled'`, hostID).Scan(&profile); err != nil {
		if errorsIsNoRows(err) {
			return HostVirtualization{}, ErrNotFound
		}
		return HostVirtualization{}, err
	}
	result := HostVirtualization{Profile: profile}
	switch profile {
	case domain.NodeProfilePVE:
		var fact PVEHostFacts
		var clusterIdentity, nodesRaw string
		var observedRaw time.Time
		var networkRaw sql.NullTime
		if err := s.db.QueryRowContext(ctx, `SELECT host.pve_cluster_identity, host.pve_node_name, pve_version, cpu_model,
			cpu_types, nodes_json, observed_at, network_observed_at FROM pve_host_facts fact
			JOIN hosts host ON host.id = fact.host_id WHERE host_id = ?`,
			hostID).Scan(&clusterIdentity, &fact.NodeName, &fact.Version, &fact.CPUModel, scanTextArray(&fact.CPUTypes), &nodesRaw,
			&observedRaw, &networkRaw); err != nil {
			return HostVirtualization{}, err
		}
		if clusterIdentity == "" || json.Unmarshal([]byte(nodesRaw), &fact.Nodes) != nil {
			return HostVirtualization{}, fmt.Errorf("stored PVE Host facts are invalid")
		}
		var err error
		fact.ObservedAt, err = readTime(observedRaw)
		if err == nil && networkRaw.Valid {
			var value time.Time
			value, err = readTime(networkRaw.Time)
			fact.NetworkObservedAt = &value
		}
		if err != nil {
			return HostVirtualization{}, err
		}
		result.PVE = &fact
	case domain.NodeProfileNativeQEMU:
		var fact NativeHostFacts
		var machinesRaw string
		var observedRaw time.Time
		var networkRaw sql.NullTime
		if err := s.db.QueryRowContext(ctx, `SELECT host.native_machine_id, libvirt_version, qemu_version,
			security_driver, os_id, os_version_id, kvm_available, cgroup_v2, qemu_user,
			qemu_user_verified, privileged_qemu, time_synchronized, live_migration, migration_transports,
			cpu_model, host_cpu_architecture, host_cpu_model, host_cpu_vendor, host_cpu_features,
			machine_capabilities_json, observed_at, network_observed_at
			FROM native_host_facts fact JOIN hosts host ON host.id = fact.host_id WHERE host_id = ?`, hostID).Scan(&fact.HostIdentity,
			&fact.LibvirtVersion, &fact.QEMUVersion, &fact.SecurityDriver, &fact.OperatingSystem.ID, &fact.OperatingSystem.VersionID,
			&fact.KVMAvailable, &fact.CgroupV2, &fact.QEMUUser, &fact.QEMUUserVerified,
			&fact.PrivilegedQEMU, &fact.TimeSynchronized, &fact.Migration.Live, scanTextArray(&fact.Migration.Transports),
			&fact.CPUModel, &fact.HostCPU.Architecture, &fact.HostCPU.Model, &fact.HostCPU.Vendor,
			scanTextArray(&fact.HostCPU.Features), &machinesRaw, &observedRaw, &networkRaw); err != nil {
			return HostVirtualization{}, err
		}
		if json.Unmarshal([]byte(machinesRaw), &fact.Machines) != nil ||
			fact.OperatingSystem.Validate() != nil || fact.Migration.Validate() != nil ||
			fact.HostCPU.Validate() != nil {
			return HostVirtualization{}, fmt.Errorf("stored Native Host facts are invalid")
		}
		if fact.Machines == nil {
			fact.Machines = []domain.NativeMachineCapability{}
		}
		for _, machine := range fact.Machines {
			if machine.Validate() != nil {
				return HostVirtualization{}, fmt.Errorf("stored Native machine capability is invalid")
			}
		}
		var err error
		fact.ObservedAt, err = readTime(observedRaw)
		if err == nil && networkRaw.Valid {
			var value time.Time
			value, err = readTime(networkRaw.Time)
			fact.NetworkObservedAt = &value
		}
		if err != nil {
			return HostVirtualization{}, err
		}
		result.Native = &fact
	default:
		return HostVirtualization{}, fmt.Errorf("stored Host profile is invalid")
	}
	capacity, err := getHostCapacity(ctx, s.db, hostID)
	if err == nil {
		result.Capacity = &capacity
	} else if !errors.Is(err, ErrNotFound) {
		return HostVirtualization{}, err
	}
	return result, nil
}

// ProfileHostOption is one Host on which the selected storage target can provision.
type ProfileHostOption struct {
	ID   domain.HostID `json:"id"`
	Name string        `json:"name"`
}

// ProfileImageOption is one ready immutable image copy compatible with a Server kind.
type ProfileImageOption struct {
	Revision domain.ImageRevision `json:"revision"`
	Name     string               `json:"name"`
}

// ProfileNetworkOption exposes a Provider Network and the eligible Hosts on
// which its verified binding intersects the selected storage target.
type ProfileNetworkOption struct {
	Detail  NetworkDetail   `json:"detail"`
	HostIDs []domain.HostID `json:"host_ids"`
}

// ProfileResourceOptions is the complete bounded input vocabulary for a
// Provisioning Profile. The write path revalidates the same invariants.
type ProfileResourceOptions struct {
	Storage        ProfileStorageOption             `json:"storage"`
	Provider       domain.Provider                  `json:"provider"`
	Hosts          []ProfileHostOption              `json:"hosts"`
	Defaults       ProfileCreationDefaults          `json:"defaults"`
	CPUTypes       []string                         `json:"cpu_types,omitempty"`
	NativeMachines []domain.NativeMachineCapability `json:"native_machines,omitempty"`
	Images         []ProfileImageOption             `json:"images"`
	Networks       []ProfileNetworkOption           `json:"networks"`
}

// ProfileCreationDefaults is an exact, capability-bounded starting point for
// one new delivery draft. It is never consulted by a published revision.
type ProfileCreationDefaults struct {
	CPUType       string                     `json:"cpu_type,omitempty"`
	OnBoot        bool                       `json:"on_boot"`
	GuestAgent    bool                       `json:"guest_agent"`
	Hardware      *domain.QEMUHardwarePolicy `json:"hardware,omitzero"`
	NetworkQueues uint16                     `json:"network_queues,omitzero"`
	NativeMachine *ProfileMachineDefault     `json:"native_machine,omitzero"`
}

// ProfileMachineDefault pins the Host-resolved ABI used to seed a Native draft.
type ProfileMachineDefault struct {
	Architecture string `json:"architecture"`
	Machine      string `json:"machine"`
}

// ProfileStorageOption is one active Host storage target available to the
// profile editor. The hidden source identity remains inside Storage.
type ProfileStorageOption struct {
	Storage       domain.StorageRef            `json:"storage"`
	Name          string                       `json:"name"`
	ProviderKind  domain.ProviderKind          `json:"provider_kind"`
	HostName      string                       `json:"host_name"`
	HostID        *domain.HostID               `json:"host_id,omitzero"`
	Shared        bool                         `json:"shared"`
	Qualification *domain.StorageQualification `json:"qualification,omitzero"`
}

// ServerPlanChangeOptions lists candidate plans and the current resource allocation.
type ServerPlanChangeOptions struct {
	CurrentResources domain.ResourceLimits `json:"current_resources"`
	Items            []PlanRevisionOption  `json:"items"`
}

// SearchProfileStorages provides a bounded PVE pool and Native location search.
// The selected reference remains present while its display name does not match the query.
func (s *Platform) SearchProfileStorages(ctx context.Context, query string,
	selected domain.StorageRef, limit int) ([]ProfileStorageOption, error) {
	query = strings.TrimSpace(query)
	if len(query) > 96 || limit < 1 || limit > 100 || selected.PoolID != "" && selected.LocationID != "" {
		return nil, fmt.Errorf("%w: Profile storage option query is invalid", ErrInvalid)
	}
	pattern := "%" + escapeLike(query) + "%"
	rows, err := s.db.QueryContext(ctx, `SELECT storage_kind, storage_id, storage_name,
		provider_kind, host_name, host_id, shared, qualification_json FROM (
			SELECT 'pool' AS storage_kind, pool.id AS storage_id, pool.name AS storage_name,
				provider.kind AS provider_kind, COALESCE(host.name, provider.name) AS host_name,
				pool.host_id AS host_id, pool.shared AS shared, NULL AS qualification_json
			FROM storage_pools pool JOIN providers provider ON provider.id = pool.provider_id
			LEFT JOIN hosts host ON host.id = pool.host_id AND host.provider_id = provider.id
				AND host.lifecycle <> 'removed'
			WHERE pool.lifecycle = 'active' AND provider.state = 'active' AND provider.kind = 'pve'
			  AND pool.capabilities && ARRAY['images', 'rootdir']
			  AND 'server.provision' = ANY(provider.capabilities)
			  AND EXISTS (SELECT 1 FROM hosts eligible
				WHERE eligible.provider_id = provider.id AND eligible.lifecycle = 'enrolled' AND eligible.maintenance = FALSE
				  AND (pool.shared = TRUE OR eligible.id = pool.host_id)
				  AND 'server.provision' = ANY(eligible.capabilities))
			  AND ((? = '' OR pool.name LIKE ? ESCAPE '\' OR COALESCE(host.name, provider.name) LIKE ? ESCAPE '\')
			    OR pool.id = ?)
			UNION ALL
			SELECT 'location', location.id, location.name, provider.kind, host.name,
				location.host_id, FALSE, location.qualification_json
			FROM storage_locations location JOIN providers provider ON provider.id = location.provider_id
			JOIN hosts host ON host.id = location.host_id AND host.provider_id = provider.id
			WHERE location.lifecycle = 'active' AND location.active = TRUE
			  AND provider.state = 'active' AND provider.kind = 'native_qemu'
			  AND host.lifecycle = 'enrolled' AND host.maintenance = FALSE
			  AND 'server.provision' = ANY(provider.capabilities)
			  AND 'server.provision' = ANY(host.capabilities)
			  AND ((? = '' OR location.name LIKE ? ESCAPE '\' OR host.name LIKE ? ESCAPE '\')
			    OR location.id = ?)
		)
		ORDER BY CASE WHEN storage_id = ? OR storage_id = ? THEN 0 ELSE 1 END,
			host_name, storage_name, storage_id LIMIT ?`,
		query, pattern, pattern, selected.PoolID, query, pattern, pattern, selected.LocationID,
		selected.PoolID, selected.LocationID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := make([]ProfileStorageOption, 0, limit)
	for rows.Next() {
		var item ProfileStorageOption
		var kind, id string
		var hostID sql.NullInt64
		var rawQualification sql.NullString
		if err := rows.Scan(&kind, &id, &item.Name, &item.ProviderKind, &item.HostName,
			&hostID, &item.Shared, &rawQualification); err != nil {
			return nil, err
		}
		switch kind {
		case "pool":
			item.Storage.PoolID = domain.StoragePoolID(id)
		case "location":
			item.Storage.LocationID = domain.StorageLocationID(id)
			var qualification domain.StorageQualification
			if !rawQualification.Valid || json.Unmarshal([]byte(rawQualification.String), &qualification) != nil ||
				qualification.Validate() != nil {
				return nil, fmt.Errorf("stored StorageLocation qualification is invalid")
			}
			item.Qualification = &qualification
		default:
			return nil, fmt.Errorf("stored Profile storage kind is invalid")
		}
		if hostID.Valid {
			value := domain.HostID(hostID.Int64)
			item.HostID = &value
		}
		items = append(items, item)
	}
	return items, rows.Err()
}

// ProvisioningProfileOptions returns only resources which can participate in
// a real provisioning path for the selected storage target and Server kind.
func (s *Platform) ProvisioningProfileOptions(ctx context.Context, storageRef domain.StorageRef,
	serverKind domain.ServerKind, selectedRevisionID domain.ImageRevisionID) (ProfileResourceOptions, error) {
	if selectedRevisionID != "" && !validOpaqueID(string(selectedRevisionID)) {
		return ProfileResourceOptions{}, fmt.Errorf("%w: selected ImageRevision identity is invalid", ErrInvalid)
	}
	storage, provider, err := s.profileStorage(ctx, storageRef)
	if err != nil {
		return ProfileResourceOptions{}, err
	}
	if serverKind.ProviderKind() == "" || serverKind.ProviderKind() != provider.Kind {
		return ProfileResourceOptions{}, fmt.Errorf("%w: storage target and Server kind are not available for provisioning", ErrInvalid)
	}
	if storageRef.PoolID != "" {
		if err := requirePVEProfileStorageContent(ctx, s.db, storageRef.PoolID, serverKind); err != nil {
			return ProfileResourceOptions{}, err
		}
	}
	if !provider.Capabilities.Has(domain.CapabilityServerProvision) {
		return ProfileResourceOptions{}, fmt.Errorf("%w: storage Provider cannot provision Servers", ErrInvalid)
	}

	hostQuery := `SELECT id, name FROM hosts WHERE provider_id = ?
		AND lifecycle = 'enrolled' AND maintenance = FALSE
		AND 'server.provision' = ANY(capabilities)`
	hostArgs := []any{provider.ID}
	if storage.HostID != nil {
		hostQuery += ` AND id = ?`
		hostArgs = append(hostArgs, *storage.HostID)
	}
	hostQuery += ` ORDER BY id`
	rows, err := s.db.QueryContext(ctx, hostQuery, hostArgs...)
	if err != nil {
		return ProfileResourceOptions{}, err
	}
	hosts, err := collectRows(rows, 0, func(row scanner) (ProfileHostOption, error) {
		var host ProfileHostOption
		err := row.Scan(&host.ID, &host.Name)
		return host, err
	})
	if err != nil {
		return ProfileResourceOptions{}, err
	}
	if len(hosts) == 0 {
		return ProfileResourceOptions{}, fmt.Errorf("%w: storage target has no eligible Host", ErrConflict)
	}
	// Native 存储固定归属一个 Host；PVE Source 的有效 Host 由数据库唯一约束保证。
	hostID := hosts[0].ID
	virtualizationDefaults, err := profileVirtualizationDefaults(ctx, s.db, hostID)
	if err != nil {
		return ProfileResourceOptions{}, err
	}

	copyColumn := "copy.storage_pool_id"
	copyKind := "copy.backend_kind = 'pve_template' AND copy.pve_guest_type = 'qemu'"
	if serverKind == domain.ServerKindPVELXC {
		copyKind = "copy.backend_kind = 'pve_template' AND copy.pve_guest_type = 'lxc'"
	}
	if serverKind == domain.ServerKindNativeQEMU {
		copyColumn = "copy.storage_location_id"
		copyKind = "copy.backend_kind = 'native_base'"
	}
	imageRows, err := s.db.QueryContext(ctx, fmt.Sprintf(`SELECT revision.id, revision.image_id,
		revision.revision_number, revision.digest, revision.size_bytes, revision.format,
		revision.contract_json, revision.created_at, revision.created_by, revision.retired_at, image.name
		FROM image_copies copy
		JOIN image_revisions revision ON revision.id = copy.revision_id AND revision.retired_at IS NULL
		JOIN catalog_images image ON image.id = revision.image_id
		  AND image.lifecycle = 'active'
		WHERE %s = ? AND copy.state = 'ready' AND %s
		  AND revision.contract_json ->> 'purpose' = 'provisioning'
		  AND (image.enabled = TRUE OR revision.id = ?)
		  AND (image.subscription_id IS NULL OR revision.id = ? OR `+preferredReadyImageCopy+`)
		ORDER BY image.name, revision.revision_number DESC, revision.id`, copyColumn, copyKind),
		storage.Storage.ID(), selectedRevisionID, selectedRevisionID)
	if err != nil {
		return ProfileResourceOptions{}, err
	}
	images, err := collectRows(imageRows, 0, func(row scanner) (ProfileImageOption, error) {
		var name string
		revision, err := scanImageRevision(row, &name)
		return ProfileImageOption{Revision: revision, Name: name}, err
	})
	if err != nil {
		return ProfileResourceOptions{}, err
	}
	networks, err := s.profileNetworks(ctx, provider.ID, hostID)
	if err != nil {
		return ProfileResourceOptions{}, err
	}
	var nativeMachines []domain.NativeMachineCapability
	var cpuTypes []string
	if serverKind == domain.ServerKindPVEQEMU {
		cpuTypes, err = pveHostCPUTypes(ctx, s.db, hostID)
		if err != nil {
			return ProfileResourceOptions{}, err
		}
	}
	if serverKind == domain.ServerKindNativeQEMU {
		nativeMachines, err = nativeHostMachineCapabilities(ctx, s.db, hostID)
		if err != nil {
			return ProfileResourceOptions{}, err
		}
		if len(nativeMachines) == 0 {
			return ProfileResourceOptions{}, fmt.Errorf("%w: Native Host has no supported machine ABI", ErrConflict)
		}
	}
	creationDefaults, err := resolveProfileCreationDefaults(serverKind, virtualizationDefaults,
		cpuTypes, nativeMachines, storage.Qualification)
	if err != nil {
		return ProfileResourceOptions{}, err
	}
	return ProfileResourceOptions{Storage: storage, Provider: provider, Hosts: hosts, Defaults: creationDefaults,
		CPUTypes: cpuTypes, NativeMachines: nativeMachines, Images: images, Networks: networks}, nil
}

func profileVirtualizationDefaults(ctx context.Context, queryer sqlReadWriter,
	hostID domain.HostID) (domain.VirtualizationDefaults, error) {
	var raw string
	if err := queryer.QueryRowContext(ctx, `SELECT virtualization_defaults_json FROM hosts
		WHERE id = ? AND lifecycle = 'enrolled'`, hostID).Scan(&raw); err != nil {
		return domain.VirtualizationDefaults{}, err
	}
	var defaults domain.VirtualizationDefaults
	if json.Unmarshal([]byte(raw), &defaults) != nil || defaults.Validate() != nil {
		return domain.VirtualizationDefaults{}, fmt.Errorf("stored Host virtualization defaults are invalid")
	}
	return defaults, nil
}

func resolveProfileCreationDefaults(kind domain.ServerKind, defaults domain.VirtualizationDefaults,
	cpuTypes []string, machines []domain.NativeMachineCapability,
	qualification *domain.StorageQualification) (ProfileCreationDefaults, error) {
	switch kind {
	case domain.ServerKindPVEQEMU:
		if !slices.Contains(cpuTypes, defaults.QEMU.CPUType) {
			return ProfileCreationDefaults{}, fmt.Errorf("%w: PVE CPU default is not supported by the selected Host", ErrConflict)
		}
		hardware := qemuHardwareDefaults(defaults.QEMU)
		return ProfileCreationDefaults{CPUType: defaults.QEMU.CPUType, OnBoot: defaults.QEMU.OnBoot,
			GuestAgent: defaults.QEMU.GuestAgent, Hardware: &hardware,
			NetworkQueues: defaults.QEMU.NetworkQueues}, nil
	case domain.ServerKindPVELXC:
		return ProfileCreationDefaults{OnBoot: defaults.LXC.OnBoot}, nil
	case domain.ServerKindNativeQEMU:
		if qualification == nil {
			return ProfileCreationDefaults{}, fmt.Errorf("Native Profile storage qualification is absent")
		}
		var machine *domain.NativeMachineCapability
		for index := len(machines) - 1; index >= 0; index-- {
			candidate := &machines[index]
			if nativeMachineFamily(candidate.Machine) == defaults.QEMU.MachineFamily &&
				slices.Contains(candidate.CPUTypes, defaults.QEMU.CPUType) &&
				candidate.SupportsQEMUDisk(defaults.QEMU.SystemDisk) {
				machine = candidate
				break
			}
		}
		if machine == nil {
			return ProfileCreationDefaults{}, fmt.Errorf("%w: Native virtualization defaults are not supported by the selected Host", ErrConflict)
		}
		hardware := qemuHardwareDefaults(defaults.QEMU)
		if !qualification.SupportsDiskPolicy(hardware.SystemDisk.IOPolicy()) {
			return ProfileCreationDefaults{}, fmt.Errorf("%w: Native storage does not support the Host disk defaults", ErrConflict)
		}
		return ProfileCreationDefaults{CPUType: defaults.QEMU.CPUType, OnBoot: defaults.QEMU.OnBoot,
			GuestAgent: defaults.QEMU.GuestAgent, Hardware: &hardware,
			NetworkQueues: defaults.QEMU.NetworkQueues,
			NativeMachine: &ProfileMachineDefault{Architecture: machine.Architecture, Machine: machine.Machine},
		}, nil
	default:
		return ProfileCreationDefaults{}, fmt.Errorf("%w: Server kind is invalid", ErrInvalid)
	}
}

func qemuHardwareDefaults(defaults domain.QEMUDefaults) domain.QEMUHardwarePolicy {
	return domain.QEMUHardwarePolicy{MachineFamily: defaults.MachineFamily,
		Balloon: defaults.Balloon, SystemDisk: defaults.SystemDisk}
}

func pveHostCPUTypes(ctx context.Context, queryer sqlReadWriter,
	hostID domain.HostID) ([]string, error) {
	var types []string
	if err := queryer.QueryRowContext(ctx, `SELECT cpu_types FROM pve_host_facts
		WHERE host_id = ?`, hostID).Scan(scanTextArray(&types)); err != nil {
		return nil, err
	}
	if len(types) == 0 || !slices.IsSorted(types) {
		return nil, fmt.Errorf("stored PVE Host CPU types are invalid")
	}
	for index, cpuType := range types {
		if !domain.ValidCPUType(cpuType) || index > 0 && types[index-1] == cpuType {
			return nil, fmt.Errorf("stored PVE Host CPU types are invalid")
		}
	}
	return types, nil
}

func (s *Platform) profileStorage(ctx context.Context,
	ref domain.StorageRef) (ProfileStorageOption, domain.Provider, error) {
	if err := ref.Validate(); err != nil {
		return ProfileStorageOption{}, domain.Provider{}, fmt.Errorf("%w: %v", ErrInvalid, err)
	}
	var option ProfileStorageOption
	var providerID domain.ProviderID
	switch {
	case ref.PoolID != "":
		pool, err := s.GetStoragePool(ctx, ref.PoolID)
		if err != nil {
			return ProfileStorageOption{}, domain.Provider{}, err
		}
		if pool.Lifecycle != domain.ResourceLifecycleActive {
			return ProfileStorageOption{}, domain.Provider{}, fmt.Errorf("%w: storage target is inactive", ErrInvalid)
		}
		providerID = pool.ProviderID
		option = ProfileStorageOption{Storage: ref, Name: pool.Name, HostID: pool.HostID, Shared: pool.Shared}
		if !pool.Shared && pool.HostID == nil {
			return ProfileStorageOption{}, domain.Provider{}, fmt.Errorf("stored local StoragePool has no Host")
		}
	case ref.LocationID != "":
		location, err := s.GetStorageLocation(ctx, ref.LocationID)
		if err != nil {
			return ProfileStorageOption{}, domain.Provider{}, err
		}
		if location.Lifecycle != domain.ResourceLifecycleActive || !location.Active {
			return ProfileStorageOption{}, domain.Provider{}, fmt.Errorf("%w: storage target is inactive", ErrInvalid)
		}
		providerID = location.ProviderID
		hostID := location.HostID
		qualification := location.Qualification
		option = ProfileStorageOption{Storage: ref, Name: location.Name, HostID: &hostID,
			Qualification: &qualification}
	}
	provider, err := s.GetProvider(ctx, providerID)
	if err != nil {
		return ProfileStorageOption{}, domain.Provider{}, err
	}
	if provider.State != domain.ProviderStateActive || provider.Kind != ref.ProviderKind() {
		return ProfileStorageOption{}, domain.Provider{}, fmt.Errorf("%w: storage Provider is unavailable", ErrInvalid)
	}
	option.ProviderKind = provider.Kind
	if option.HostID == nil {
		option.HostName = provider.Name
	} else if err := s.db.QueryRowContext(ctx, `SELECT name FROM hosts
		WHERE id = ? AND provider_id = ? AND lifecycle <> 'removed'`, *option.HostID, provider.ID).
		Scan(&option.HostName); err != nil {
		return ProfileStorageOption{}, domain.Provider{}, err
	}
	return option, provider, nil
}

func requirePVEProfileStorageContent(ctx context.Context, queryer sqlReadWriter,
	poolID domain.StoragePoolID, kind domain.ServerKind) error {
	required := "images"
	if kind == domain.ServerKindPVELXC {
		required = "rootdir"
	} else if kind != domain.ServerKindPVEQEMU {
		return fmt.Errorf("%w: PVE storage cannot serve this Server kind", ErrInvalid)
	}
	var available bool
	if err := queryer.QueryRowContext(ctx, `SELECT EXISTS(
		SELECT 1 FROM storage_pools pool
		WHERE pool.id = ? AND pool.lifecycle = 'active' AND ? = ANY(pool.capabilities)
	)`, poolID, required).Scan(&available); err != nil {
		return err
	}
	if !available {
		return fmt.Errorf("%w: PVE storage does not provide %s content", ErrInvalid, required)
	}
	return nil
}

// NetworkSummary includes the Network's source for selection across Hosts.
type NetworkSummary struct {
	domain.Network
	ProviderKind domain.ProviderKind `json:"provider_kind"`
	ProviderName string              `json:"provider_name"`
}

// ListNetworks returns Networks filtered by Provider and optionally available in a Host's scope.
func (s *Platform) ListNetworks(ctx context.Context, providerID domain.ProviderID, hostID domain.HostID,
	after domain.NetworkID, limit int) ([]NetworkSummary, error) {
	if limit < 1 || limit > 200 {
		return nil, fmt.Errorf("%w: Network page size must be between 1 and 200", ErrInvalid)
	}
	rows, err := s.db.QueryContext(ctx, `SELECT network.id, network.provider_id, network.name,
		network.kind, network.topology, network.vlan_id, network.dns_json,
		network.counts_toward_allowance, network.anti_spoofing, network.firewall,
		network.migration, network.metering, network.reverse_dns_provider_id,
		network.lifecycle, network.created_at, network.updated_at, provider.kind, provider.name
		FROM networks network JOIN providers provider ON provider.id = network.provider_id
		LEFT JOIN hosts host ON host.id = ? AND host.lifecycle = 'enrolled'
		WHERE network.id > ? AND (? = '' OR network.provider_id = ?)
		  AND (? = 0 OR (network.lifecycle = 'active' AND network.provider_id = host.provider_id))
		ORDER BY network.id LIMIT ?`, hostID, after, providerID, providerID, hostID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := make([]NetworkSummary, 0, limit)
	for rows.Next() {
		item, err := scanNetworkSummary(rows)
		if err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return items, rows.Err()
}

// ListIPGroups returns one address family from the combined prefix table.
func (s *Platform) ListIPGroups(ctx context.Context, family uint8,
	zoneID domain.AvailabilityZoneID, providerID domain.ProviderID,
	after string, limit int, search ListSearch) ([]IPGroupSummary, error) {
	if family != 4 && family != 6 {
		return nil, fmt.Errorf("%w: IP group family must be 4 or 6", ErrInvalid)
	}
	if limit < 1 || limit > 200 {
		return nil, fmt.Errorf("%w: IP group page size must be between 1 and 200", ErrInvalid)
	}
	rows, err := s.db.QueryContext(ctx, `SELECT DISTINCT ON (prefix.id) prefix.id, prefix.network_id, network.name,
		network.provider_id, provider.kind, prefix.availability_zone_id, prefix.family, prefix.prefix,
		masklen(prefix.prefix), prefix.gateway, prefix.allocation_mode,
		prefix.address_assignment_mode, prefix.delegated_prefix_length,
		(SELECT COUNT(*) FROM network_ip_ranges range WHERE range.prefix_id = prefix.id),
		(SELECT COUNT(*) FROM network_ip_reservations reservation
			WHERE reservation.prefix_id = prefix.id AND reservation.released_at IS NULL),
		(SELECT COUNT(*) FROM ip_assignments assignment
			WHERE assignment.prefix_id = prefix.id AND assignment.lifecycle IN ('reserved', 'active')),
		(SELECT COUNT(*) FROM prefix_delegations delegation
			WHERE delegation.prefix_id = prefix.id AND delegation.lifecycle IN ('reserved', 'active')),
		CASE WHEN prefix.allocation_mode = 'prefix_delegation' THEN
			(SELECT COUNT(*) FROM (`+unavailableDelegatedPrefixes+`) occupied WHERE occupied.prefix_id = prefix.id)
			ELSE 0 END,
		prefix.created_at,
		(SELECT jsonb_agg(jsonb_build_object('id', member.id, 'name', member.name) ORDER BY member.name, member.id)
		 FROM network_prefix_bindings binding JOIN networks member ON member.id = binding.network_id
		 WHERE binding.prefix_id = prefix.id AND member.lifecycle = 'active')
		FROM network_prefix_options prefix
		JOIN networks network ON network.id = prefix.network_id AND network.lifecycle = 'active'
		JOIN providers provider ON provider.id = network.provider_id
		JOIN availability_zones zone ON zone.id = prefix.availability_zone_id
		WHERE prefix.deleted_at IS NULL AND prefix.id > ? AND prefix.family = ?
		  AND (? = '' OR prefix.availability_zone_id = ?)
		  AND (? = '' OR network.provider_id = ?)
		  AND (? = '' OR strpos(lower(concat_ws(' ', prefix.id, prefix.prefix::text, network.name,
		    host(prefix.gateway), zone.name, prefix.allocation_mode, prefix.address_assignment_mode)), ?) > 0
		    OR EXISTS (SELECT 1 FROM jsonb_array_elements_text(CAST(? AS jsonb)) AS matched(value)
		      WHERE matched.value IN (prefix.allocation_mode, prefix.address_assignment_mode,
		        CASE WHEN zone.default_zone THEN 'availability_zone_default' END)))
	ORDER BY prefix.id, prefix.network_id LIMIT ?`, after, family, zoneID, zoneID,
		providerID, providerID, search.query(), search.query(), search.valuesJSON(), limit)
	if err != nil {
		return nil, err
	}
	items := make([]IPGroupSummary, 0, limit)
	for rows.Next() {
		var item IPGroupSummary
		var storedFamily, bits int
		var prefixRaw, gatewayRaw, networks []byte
		var delegated sql.NullInt64
		var ranges, reservations, addresses, delegations, unavailable uint64
		var createdAt time.Time
		if err := rows.Scan(&item.ID, &item.NetworkID, &item.NetworkName, &item.ProviderID, &item.ProviderKind,
			&item.AvailabilityZoneID, &storedFamily, &prefixRaw, &bits, &gatewayRaw,
			&item.AllocationMode, &item.AddressAssignmentMode, &delegated, &ranges, &reservations, &addresses,
			&delegations, &unavailable, &createdAt, &networks); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(networks, &item.Networks); err != nil {
			return nil, err
		}
		prefixAddress, ok := parseDBAddress(prefixRaw)
		familyBits := 128
		if storedFamily == 4 {
			familyBits = 32
		}
		if !ok || storedFamily != int(family) || prefixAddress.BitLen() != familyBits ||
			bits < 0 || bits > familyBits || ranges > uint64(^uint32(0)) ||
			reservations > uint64(^uint32(0)) || addresses > uint64(^uint32(0)) ||
			delegations > uint64(^uint32(0)) {
			return nil, fmt.Errorf("stored IP group is invalid")
		}
		item.Family = uint8(storedFamily)
		item.Prefix = netip.PrefixFrom(prefixAddress.Unmap(), bits).Masked()
		if len(gatewayRaw) != 0 {
			gateway, valid := parseDBAddress(gatewayRaw)
			if !valid || gateway.BitLen() != familyBits {
				return nil, fmt.Errorf("stored IP group gateway is invalid")
			}
			item.Gateway = gateway.Unmap()
		}
		if item.AllocationMode != domain.IPAllocationAddress &&
			item.AllocationMode != domain.IPAllocationPrefixDelegation {
			return nil, fmt.Errorf("stored IP group allocation mode is invalid")
		}
		if delegated.Valid {
			if item.Family != 6 || delegated.Int64 <= int64(bits) || delegated.Int64 > 128 {
				return nil, fmt.Errorf("stored delegated IP group is invalid")
			}
			item.DelegatedPrefixLength = uint8(delegated.Int64)
			capacity := new(big.Int).Lsh(big.NewInt(1), uint(delegated.Int64-int64(bits)))
			available := new(big.Int).Sub(capacity, new(big.Int).SetUint64(unavailable))
			if available.Sign() < 0 {
				return nil, fmt.Errorf("stored delegated IP group exceeds its capacity")
			}
			item.DelegatedPrefixCapacity = capacity.String()
			item.AvailableDelegatedPrefixCount = available.String()
		}
		item.RangeCount = uint32(ranges)
		item.ReservationCount = uint32(reservations)
		item.AssignedAddressCount = uint32(addresses)
		item.DelegatedPrefixCount = uint32(delegations)
		item.CreatedAt, err = readTime(createdAt)
		if err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return nil, err
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	if family == 4 {
		if err := s.loadIPv424UnitAvailability(ctx, items); err != nil {
			return nil, err
		}
	}
	return items, nil
}

func (s *Platform) loadIPv424UnitAvailability(ctx context.Context, items []IPGroupSummary) error {
	var ids []string
	groups := make(map[string]*IPGroupSummary)
	for i := range items {
		if items[i].AddressAssignmentMode == domain.AddressAssignmentWhole24 {
			ids = append(ids, items[i].ID)
			groups[items[i].ID] = &items[i]
		}
	}
	if len(ids) == 0 {
		return nil
	}
	rows, err := s.db.QueryContext(ctx, `SELECT prefix_id, count(*), count(*) FILTER (WHERE allocated),
		count(*) FILTER (WHERE available) FROM ipv4_pool_units WHERE prefix_id IN ? GROUP BY prefix_id`, ids)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		var total, allocated, available uint8
		if err := rows.Scan(&id, &total, &allocated, &available); err != nil {
			return err
		}
		group := groups[id]
		group.TotalIPv424Units, group.AllocatedIPv424Units, group.AvailableIPv424Units = total, allocated, available
	}
	return rows.Err()
}

// GetNetworkDetail returns the allocation ranges and verified Host mappings.
func (s *Platform) GetNetworkDetail(ctx context.Context, id domain.NetworkID) (NetworkDetail, error) {
	item, err := getNetwork(ctx, s.db, id)
	if err != nil {
		return NetworkDetail{}, err
	}
	details, err := s.networkDetails(ctx, []domain.Network{item})
	if err != nil {
		return NetworkDetail{}, err
	}
	return details[0], nil
}

func (s *Platform) profileNetworks(ctx context.Context, providerID domain.ProviderID, hostID domain.HostID) ([]ProfileNetworkOption, error) {
	rows, err := s.db.QueryContext(ctx, networkColumns+` FROM server_networks n
		WHERE n.provider_id = ? AND EXISTS (
			SELECT 1 FROM network_host_bindings b WHERE b.network_id = n.id AND b.host_id = ?
		) ORDER BY n.name, n.id`, providerID, hostID)
	if err != nil {
		return nil, err
	}
	networks, err := collectRows(rows, 0, scanNetwork)
	if err != nil {
		return nil, err
	}
	details, err := s.networkDetails(ctx, networks)
	if err != nil {
		return nil, err
	}
	options := make([]ProfileNetworkOption, 0, len(details))
	for _, detail := range details {
		if len(detail.Prefixes) != 0 && slices.ContainsFunc(detail.Bindings, func(b domain.NetworkHostBinding) bool { return b.HostID == hostID }) {
			options = append(options, ProfileNetworkOption{Detail: detail, HostIDs: []domain.HostID{hostID}})
		}
	}
	return options, nil
}

const networkColumns = `SELECT id, provider_id, name, kind, topology, vlan_id,
	dns_json, counts_toward_allowance, anti_spoofing, firewall, migration, metering,
	reverse_dns_provider_id, lifecycle, created_at, updated_at`

func getNetwork(ctx context.Context, queryer sqlQueryer, id domain.NetworkID) (domain.Network, error) {
	item, err := scanNetwork(queryer.QueryRowContext(ctx, networkColumns+` FROM networks WHERE id = ?`, id))
	if errorsIsNoRows(err) {
		return domain.Network{}, ErrNotFound
	}
	return item, err
}

func scanNetwork(row scanner) (domain.Network, error) {
	return scanNetworkRecord(row, nil)
}

func scanNetworkSummary(row scanner) (NetworkSummary, error) {
	var summary NetworkSummary
	var err error
	summary.Network, err = scanNetworkRecord(row, &summary)
	return summary, err
}

func scanNetworkRecord(row scanner, summary *NetworkSummary) (domain.Network, error) {
	var item domain.Network
	var vlan sql.NullInt64
	var reverseDNS sql.NullString
	var dns string
	var createdAt, updatedAt time.Time
	destinations := []any{&item.ID, &item.ProviderID, &item.Name, &item.Kind, &item.Topology, &vlan,
		&dns, &item.CountsTowardAllowance, &item.Capabilities.AntiSpoofing, &item.Capabilities.Firewall,
		&item.Capabilities.Migration, &item.Capabilities.Metering, &reverseDNS,
		&item.Lifecycle, &createdAt, &updatedAt}
	if summary != nil {
		destinations = append(destinations, &summary.ProviderKind, &summary.ProviderName)
	}
	if err := row.Scan(destinations...); err != nil {
		return domain.Network{}, err
	}
	if vlan.Valid {
		value := uint16(vlan.Int64)
		item.VLANID = &value
	}
	if reverseDNS.Valid {
		item.ReverseDNSProviderID = reverseDNS.String
	}
	if err := json.Unmarshal([]byte(dns), &item.DNS); err != nil {
		return domain.Network{}, fmt.Errorf("decode Network DNS: %w", err)
	}
	var err error
	item.CreatedAt, err = readTime(createdAt)
	if err == nil {
		item.UpdatedAt, err = readTime(updatedAt)
	}
	return item, err
}

// GetNetworkPrefix reads one network's prefix and its address inventory.
func (s *Platform) GetNetworkPrefix(ctx context.Context, networkID domain.NetworkID, prefixID string) (domain.NetworkPrefix, error) {
	prefix, err := getNetworkPrefix(ctx, s.db, prefixID, networkID)
	if err != nil {
		return domain.NetworkPrefix{}, err
	}
	prefixes := []domain.NetworkPrefix{prefix}
	if err := s.loadNetworkPrefixInventory(ctx, prefixes); err != nil {
		return domain.NetworkPrefix{}, err
	}
	return prefixes[0], nil
}

func (s *Platform) networkDetails(ctx context.Context, networks []domain.Network) ([]NetworkDetail, error) {
	details := make([]NetworkDetail, len(networks))
	if len(networks) == 0 {
		return details, nil
	}
	ids := make([]domain.NetworkID, len(networks))
	byID := make(map[domain.NetworkID]*NetworkDetail, len(networks))
	for i, network := range networks {
		ids[i] = network.ID
		details[i] = NetworkDetail{Network: network, Prefixes: []domain.NetworkPrefix{}, Bindings: []domain.NetworkHostBinding{}}
		byID[network.ID] = &details[i]
	}
	rows, err := s.db.QueryContext(ctx, networkPrefixSelect+`
		WHERE deleted_at IS NULL AND network_id = ANY(?::text[])
		ORDER BY network_id, family, prefix, id`, textArray(ids))
	if err != nil {
		return nil, err
	}
	prefixes, err := collectRows(rows, 0, scanNetworkPrefix)
	if err != nil {
		return nil, err
	}
	if err := s.loadNetworkPrefixInventory(ctx, prefixes); err != nil {
		return nil, err
	}
	for _, prefix := range prefixes {
		detail := byID[prefix.NetworkID]
		detail.Prefixes = append(detail.Prefixes, prefix)
	}
	rows, err = s.db.QueryContext(ctx, `SELECT network_id, host_id, bridge_name, target_revision, verified_at
		FROM network_host_bindings WHERE network_id = ANY(?::text[]) ORDER BY network_id, host_id`, textArray(ids))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var binding domain.NetworkHostBinding
		var verifiedAt time.Time
		if err := rows.Scan(&binding.NetworkID, &binding.HostID,
			&binding.Target.BridgeName, &binding.Target.Revision, &verifiedAt); err != nil {
			return nil, err
		}
		binding.VerifiedAt, err = readTime(verifiedAt)
		if err != nil {
			return nil, err
		}
		detail := byID[binding.NetworkID]
		detail.Bindings = append(detail.Bindings, binding)
	}
	return details, rows.Err()
}

// A prefix may be bound to several networks. Load its inventory once and
// retain the network identity of each binding.
func (s *Platform) loadNetworkPrefixInventory(ctx context.Context, prefixes []domain.NetworkPrefix) error {
	if len(prefixes) == 0 {
		return nil
	}
	byID := make(map[string]*domain.NetworkPrefix, len(prefixes))
	for i := range prefixes {
		prefix := &prefixes[i]
		prefix.Ranges = []domain.NetworkIPRange{}
		prefix.Reservations = []domain.IPReservation{}
		byID[prefix.ID] = prefix
	}
	ids := slices.Collect(maps.Keys(byID))
	if err := s.loadNetworkIPRanges(ctx, ids, byID); err != nil {
		return err
	}
	if err := loadNetworkIPReservations(ctx, s.db, ids, byID); err != nil {
		return err
	}
	for i := range prefixes {
		inventory := byID[prefixes[i].ID]
		prefixes[i].Ranges = inventory.Ranges
		prefixes[i].Reservations = inventory.Reservations
	}
	return nil
}

func (s *Platform) loadNetworkIPRanges(ctx context.Context, ids []string, byID map[string]*domain.NetworkPrefix) error {
	rows, err := s.db.QueryContext(ctx, `SELECT prefix_id, id, first_address, last_address, created_at
		FROM network_ip_ranges WHERE prefix_id = ANY(?::text[]) ORDER BY prefix_id, first_address, last_address, id`, textArray(ids))
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var item domain.NetworkIPRange
		var firstRaw, lastRaw []byte
		var createdAt time.Time
		if err := rows.Scan(&item.PrefixID, &item.ID, &firstRaw, &lastRaw, &createdAt); err != nil {
			return err
		}
		prefix := byID[item.PrefixID]
		first, firstOK := parseDBAddress(firstRaw)
		last, lastOK := parseDBAddress(lastRaw)
		if !firstOK || !lastOK || !prefix.Prefix.Contains(first.Unmap()) || !prefix.Prefix.Contains(last.Unmap()) {
			return fmt.Errorf("stored Network IP range is invalid")
		}
		item.Start, item.End = first.Unmap(), last.Unmap()
		item.CreatedAt, err = readTime(createdAt)
		if err != nil {
			return err
		}
		prefix.Ranges = append(prefix.Ranges, item)
	}
	return rows.Err()
}

func loadNetworkIPReservations(ctx context.Context, reader sqlRowsQueryer, ids []string, byID map[string]*domain.NetworkPrefix) error {
	rows, err := reader.QueryContext(ctx, `SELECT prefix_id, id, first_address, last_address, reason, created_by,
		created_at, released_at FROM network_ip_reservations
		WHERE prefix_id = ANY(?::text[]) ORDER BY prefix_id, first_address, last_address, id`, textArray(ids))
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var item domain.IPReservation
		var firstRaw, lastRaw []byte
		var createdAt time.Time
		var releasedAt sql.NullTime
		if err := rows.Scan(&item.PrefixID, &item.ID, &firstRaw, &lastRaw, &item.Reason, &item.CreatedBy,
			&createdAt, &releasedAt); err != nil {
			return err
		}
		prefix := byID[item.PrefixID]
		first, firstOK := parseDBAddress(firstRaw)
		last, lastOK := parseDBAddress(lastRaw)
		if !firstOK || !lastOK || !prefix.Prefix.Contains(first.Unmap()) || !prefix.Prefix.Contains(last.Unmap()) {
			return fmt.Errorf("stored Network IP reservation is invalid")
		}
		item.Start, item.End = first.Unmap(), last.Unmap()
		item.CreatedAt, err = readTime(createdAt)
		if err == nil && releasedAt.Valid {
			var value time.Time
			value, err = readTime(releasedAt.Time)
			item.ReleasedAt = &value
		}
		if err != nil {
			return err
		}
		prefix.Reservations = append(prefix.Reservations, item)
	}
	return rows.Err()
}

// PVEImportNetworkOption is one exact Network mapping accepted for an inspected NIC.
type PVEImportNetworkOption struct {
	DeviceIndex           uint8              `json:"device_index"`
	NetworkID             domain.NetworkID   `json:"network_id"`
	Name                  string             `json:"name"`
	Kind                  domain.NetworkKind `json:"kind"`
	CountsTowardAllowance bool               `json:"counts_toward_allowance"`
}

// NativeImportNetworkOptions returns only logical Networks whose Host binding
// exactly matches each observed bridge/VLAN pair.
func (s *Platform) NativeImportNetworkOptions(ctx context.Context,
	candidate NativeImportCandidate) ([]PVEImportNetworkOption, error) {
	if candidate.ProviderID == "" || candidate.HostID <= 0 ||
		candidate.Observation.DomainUUID != candidate.DomainUUID {
		return nil, fmt.Errorf("%w: Native import resource query is invalid", ErrInvalid)
	}
	options := make([]PVEImportNetworkOption, 0, len(candidate.Observation.NICs))
	for _, nic := range candidate.Observation.NICs {
		if nic.SourceKind != "bridge" || nic.Bridge == "" {
			continue
		}
		matches, err := s.importNetworkOptions(ctx, candidate.ProviderID, candidate.HostID, nic.DeviceIndex, nic.Bridge, nic.VLANID)
		if err != nil {
			return nil, err
		}
		options = append(options, matches...)
	}
	return options, nil
}

func (s *Platform) importNetworkOptions(ctx context.Context, providerID domain.ProviderID, hostID domain.HostID,
	device uint8, bridge string, vlan *uint16) ([]PVEImportNetworkOption, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT network.id, network.name, network.kind, network.counts_toward_allowance
		FROM server_networks network JOIN network_host_bindings binding ON binding.network_id = network.id
		WHERE binding.host_id = ? AND network.provider_id = ? AND binding.bridge_name = ?
		  AND network.vlan_id IS NOT DISTINCT FROM ?
		ORDER BY network.id`, hostID, providerID, bridge, nullableUint16(vlan))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var options []PVEImportNetworkOption
	for rows.Next() {
		option := PVEImportNetworkOption{DeviceIndex: device}
		if err := rows.Scan(&option.NetworkID, &option.Name, &option.Kind, &option.CountsTowardAllowance); err != nil {
			return nil, err
		}
		options = append(options, option)
	}
	return options, rows.Err()
}

// PVEImportStorageOption is one exact StoragePool mapping accepted for an inspected disk.
type PVEImportStorageOption struct {
	Device string               `json:"device"`
	PoolID domain.StoragePoolID `json:"pool_id"`
	Name   string               `json:"name"`
	Shared bool                 `json:"shared"`
}

// PVEImportResourceOptions derives only resources which exactly match the fresh
// Host placement and current PVE storage content.
func (s *Platform) PVEImportResourceOptions(ctx context.Context, providerID domain.ProviderID,
	hostID domain.HostID, inspection nodeproto.PVEBackendInspection) ([]PVEImportNetworkOption, []PVEImportStorageOption, error) {
	if inspection.Validate() != nil || providerID == "" || hostID <= 0 {
		return nil, nil, fmt.Errorf("%w: import resource query is invalid", ErrInvalid)
	}
	networks := make([]PVEImportNetworkOption, 0, len(inspection.NICs))
	for _, nic := range inspection.NICs {
		matches, err := s.importNetworkOptions(ctx, providerID, hostID, nic.DeviceIndex, nic.Bridge, nic.VLANID)
		if err != nil {
			return nil, nil, err
		}
		networks = append(networks, matches...)
	}
	requiredContent := "images"
	if inspection.Request.GuestType == domain.PVEGuestTypeLXC {
		requiredContent = "rootdir"
	}
	storage := make([]PVEImportStorageOption, 0, len(inspection.Disks))
	for _, disk := range inspection.Disks {
		rows, err := s.db.QueryContext(ctx, `SELECT id, name, shared FROM storage_pools
			WHERE provider_id = ? AND lifecycle = 'active'
			  AND backend_identity = ? AND (shared = TRUE OR host_id = ?)
			  AND ? = ANY(capabilities)
			ORDER BY id`, providerID, disk.Storage, hostID, requiredContent)
		if err != nil {
			return nil, nil, err
		}
		for rows.Next() {
			var option PVEImportStorageOption
			option.Device = disk.Device
			if err := rows.Scan(&option.PoolID, &option.Name, &option.Shared); err != nil {
				rows.Close()
				return nil, nil, err
			}
			storage = append(storage, option)
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return nil, nil, err
		}
		if err := rows.Close(); err != nil {
			return nil, nil, err
		}
	}
	return networks, storage, nil
}

// UserOption is the bounded identity shown by remote search selectors.
type UserOption struct {
	ID        domain.UserID `json:"id"`
	Email     string        `json:"email"`
	LastName  string        `json:"last_name"`
	FirstName string        `json:"first_name"`
}

// ServerOption is the bounded identity used by management selectors. Current
// Owner facts are included so a transfer never requires per-row lookups.
type ServerOption struct {
	ID        domain.ServerID   `json:"id"`
	Name      string            `json:"name"`
	Kind      domain.ServerKind `json:"kind"`
	OwnerID   domain.UserID     `json:"owner_id"`
	OwnerName string            `json:"owner_name"`
}

// SearchAssignableServers returns current, non-deleted Server identities. The
// optional excluded Owner is applied before the limit so valid options cannot
// disappear behind the first page.
func (s *Platform) SearchAssignableServers(ctx context.Context, query string,
	excludedOwnerID domain.UserID, limit int) ([]ServerOption, error) {
	query = strings.TrimSpace(query)
	if len(query) > 96 || limit < 1 || limit > 100 {
		return nil, fmt.Errorf("%w: Server option query is invalid", ErrInvalid)
	}
	pattern := "%" + escapeLike(query) + "%"
	now := databaseTime(time.Now().UTC())
	rows, err := s.db.QueryContext(ctx, `SELECT server.id, server.name, server.kind,
		assignment.owner_id, owner.last_name
		FROM servers server
		JOIN server_assignments assignment ON assignment.server_id = server.id
		  AND assignment.effective_from <= ?
		  AND (assignment.effective_until IS NULL OR assignment.effective_until > ?)
		JOIN users owner ON owner.id = assignment.owner_id
		WHERE server.lifecycle <> 'deleted'
		  AND (? = '' OR assignment.owner_id <> ?)
		  AND (? = '' OR server.id LIKE ? ESCAPE '\' OR server.name LIKE ? ESCAPE '\'
		    OR owner.last_name LIKE ? ESCAPE '\' OR owner.email LIKE ? ESCAPE '\')
		ORDER BY server.name, server.id LIMIT ?`, now, now, excludedOwnerID, excludedOwnerID,
		query, pattern, pattern, pattern, pattern, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := make([]ServerOption, 0, limit)
	for rows.Next() {
		var item ServerOption
		if err := rows.Scan(&item.ID, &item.Name, &item.Kind, &item.OwnerID, &item.OwnerName); err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return items, rows.Err()
}

// SearchActiveUsers avoids browser-side fan-out and never returns suspended accounts.
func (s *Platform) SearchActiveUsers(ctx context.Context, query string, limit int) ([]UserOption, error) {
	query = strings.TrimSpace(query)
	if len(query) > 96 || limit < 1 || limit > 100 {
		return nil, fmt.Errorf("%w: user option query is invalid", ErrInvalid)
	}
	pattern := "%" + escapeLike(query) + "%"
	rows, err := s.db.QueryContext(ctx, `SELECT id, email, last_name, first_name FROM users
		WHERE lifecycle = 'active' AND (? = '' OR email LIKE ? ESCAPE '\'
			OR last_name LIKE ? ESCAPE '\' OR first_name LIKE ? ESCAPE '\')
		ORDER BY last_name, first_name, email LIMIT ?`, query, pattern, pattern, pattern, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := make([]UserOption, 0, limit)
	for rows.Next() {
		var item UserOption
		if err := rows.Scan(&item.ID, &item.Email, &item.LastName, &item.FirstName); err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return items, rows.Err()
}

// PlanRevisionOption is an active immutable entitlement suitable for assignment.
type PlanRevisionOption struct {
	ID        domain.PlanRevisionID   `json:"id"`
	PlanID    domain.PlanID           `json:"plan_id"`
	PlanName  string                  `json:"plan_name"`
	Number    uint64                  `json:"number"`
	Resources domain.ResourceLimits   `json:"resources"`
	Networks  []domain.NICEntitlement `json:"networks"`
}

// BackupPlanRevisionOption is an active independent backup policy suitable
// for assignment to a server.
type BackupPlanRevisionOption struct {
	ID       domain.BackupPlanRevisionID `json:"id"`
	PlanID   domain.BackupPlanID         `json:"plan_id"`
	PlanName string                      `json:"plan_name"`
	Number   uint64                      `json:"number"`
	Policy   domain.BackupPolicy         `json:"policy"`
}

// SearchActiveBackupPlanRevisions returns assignable backup policies without
// exposing internal assignment records.
func (s *Platform) SearchActiveBackupPlanRevisions(ctx context.Context, query string, limit int) ([]BackupPlanRevisionOption, error) {
	query = strings.TrimSpace(query)
	if len(query) > 96 || limit < 1 || limit > 100 {
		return nil, fmt.Errorf("%w: Backup Plan revision option query is invalid", ErrInvalid)
	}
	pattern := "%" + escapeLike(query) + "%"
	rows, err := s.db.QueryContext(ctx, `SELECT revision.id, revision.plan_id, plan.name,
		revision.revision_number, revision.policy_json
		FROM backup_plan_revisions revision
		JOIN backup_plans plan ON plan.id = revision.plan_id
		LEFT JOIN backup_plan_revision_retirements retirement ON retirement.revision_id = revision.id
		WHERE retirement.revision_id IS NULL AND plan.lifecycle = 'active'
		  AND (? = '' OR plan.name LIKE ? ESCAPE '\')
		ORDER BY plan.name, revision.revision_number DESC LIMIT ?`, query, pattern, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := make([]BackupPlanRevisionOption, 0, limit)
	for rows.Next() {
		var item BackupPlanRevisionOption
		var raw string
		if err := rows.Scan(&item.ID, &item.PlanID, &item.PlanName, &item.Number, &raw); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(raw), &item.Policy); err != nil {
			return nil, fmt.Errorf("decode Backup Plan revision option: %w", err)
		}
		items = append(items, item)
	}
	return items, rows.Err()
}

// ProfileRevisionOption is one currently deliverable immutable Profile revision.
type ProfileRevisionOption struct {
	ID           domain.ProvisioningProfileRevisionID `json:"id"`
	ProfileID    domain.ProvisioningProfileID         `json:"profile_id"`
	ProfileName  string                               `json:"profile_name"`
	Number       uint64                               `json:"number"`
	ProviderID   domain.ProviderID                    `json:"provider_id"`
	ProviderName string                               `json:"provider_name"`
	ProviderKind domain.ProviderKind                  `json:"provider_kind"`
	ServerKind   domain.ServerKind                    `json:"server_kind"`
	OSFamily     domain.GuestOSFamily                 `json:"os_family"`
	Resources    domain.ResourceLimits                `json:"resources"`
}

// SearchActiveProfileRevisions returns only revisions whose complete delivery
// graph is still usable now. Provisioning repeats the same validation inside
// its write transaction.
func (s *Platform) SearchActiveProfileRevisions(ctx context.Context, query string,
	providerID domain.ProviderID, zoneID domain.AvailabilityZoneID, hostID domain.HostID,
	limit int) ([]ProfileRevisionOption, error) {
	query = strings.TrimSpace(query)
	if len(query) > 96 || hostID < 0 || hostID != 0 && zoneID != "" || limit < 1 || limit > 100 {
		return nil, fmt.Errorf("%w: Profile revision option query is invalid", ErrInvalid)
	}
	reader, err := s.db.begin(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer rollback(reader)

	// The cursor keeps one placement snapshot. Only fetch another batch if a
	// Native machine or disk policy is no longer supported.
	_, err = reader.ExecContext(ctx, `DECLARE profile_options NO SCROLL CURSOR FOR
		SELECT r.id, r.profile_id, p.name, r.revision_number, provider.id, provider.name,
			r.provider_kind, r.server_kind, r.spec_json, image.contract_json->'guest'->>'family',
			image.contract_json->'guest'->'firmware', location.qualification_json, facts.machine_capabilities_json
		FROM provisioning_profiles p
		JOIN provisioning_profile_revisions r ON r.profile_id = p.id
		JOIN image_revisions image ON image.id = r.image_revision_id AND image.retired_at IS NULL
		JOIN catalog_images catalog ON catalog.id = image.image_id AND catalog.lifecycle = 'active' AND catalog.enabled
		LEFT JOIN storage_pools pool ON pool.id = r.storage_pool_id AND pool.lifecycle = 'active'
		LEFT JOIN storage_locations location ON location.id = r.storage_location_id AND location.lifecycle = 'active' AND location.active
		LEFT JOIN native_host_facts facts ON facts.host_id = location.host_id
		JOIN providers provider ON provider.id = COALESCE(pool.provider_id, location.provider_id)
		LEFT JOIN image_copies copy ON copy.revision_id = image.id AND copy.state = 'ready'
			AND (copy.storage_pool_id = pool.id OR copy.storage_location_id = location.id)
		WHERE p.lifecycle = 'active' AND p.name LIKE ? ESCAPE '\'
		  AND NOT EXISTS (SELECT FROM provisioning_profile_revision_retirements WHERE revision_id = r.id)
		  AND (? = '' OR provider.id = ?) AND provider.state = 'active' AND 'server.provision' = ANY(provider.capabilities)
		  AND (pool.id IS NULL OR (CASE r.server_kind WHEN 'pve_lxc' THEN 'rootdir' ELSE 'images' END) = ANY(pool.capabilities))
		  AND CASE
			WHEN copy.id IS NULL THEN r.server_kind <> 'pve_lxc' AND 'image.import' = ANY(provider.capabilities)
				AND EXISTS (SELECT FROM image_revision_sources WHERE revision_id = image.id)
			WHEN r.server_kind = 'native_qemu' THEN copy.backend_kind = 'native_base' AND copy.native_object_path <> ''
			ELSE copy.backend_kind = 'pve_template' AND 'pve_' || copy.pve_guest_type = r.server_kind
		  END
		  AND EXISTS (
			SELECT FROM hosts h
			WHERE h.provider_id = provider.id AND h.profile = r.provider_kind
			  AND h.lifecycle = 'enrolled' AND h.enabled AND NOT h.maintenance
			  AND (? = 0 OR h.id = ?) AND (? = '' OR h.availability_zone_id = ?)
			  AND (pool.shared OR h.id = COALESCE(pool.host_id, location.host_id))
			  AND 'server.provision' = ANY(h.capabilities) AND (copy.id IS NOT NULL OR 'image.import' = ANY(h.capabilities))
			  AND (CASE h.architecture WHEN 'amd64' THEN 'x86_64' WHEN 'arm64' THEN 'aarch64' ELSE h.architecture END)
				= image.contract_json->'guest'->>'architecture'
			  AND (r.server_kind <> 'pve_qemu' OR EXISTS (
				SELECT FROM pve_host_facts f WHERE f.host_id = h.id
				  AND r.spec_json #>> '{server,pve_qemu,qemu,cpu_type}' = ANY(f.cpu_types)))
			  AND NOT EXISTS (
				SELECT FROM provisioning_profile_revision_networks a
				LEFT JOIN provisioning_network_hosts n ON n.network_id = a.network_id AND n.host_id = h.id
				WHERE a.revision_id = r.id AND (n.host_id IS NULL
				  OR a.ipv6_delegation_prefix_id IS NOT NULL AND n.topology <> 'routed'
				  OR EXISTS (SELECT FROM network_prefixes prefix
					WHERE prefix.id IN (a.ipv4_prefix_id, a.ipv6_prefix_id, a.ipv6_delegation_prefix_id)
					  AND (prefix.deleted_at IS NOT NULL OR prefix.availability_zone_id <> h.availability_zone_id)))
			  )
		  )
		ORDER BY p.name, r.revision_number DESC`, "%"+escapeLike(query)+"%", providerID, providerID, hostID, hostID, zoneID, zoneID)
	if err != nil {
		return nil, err
	}
	items := make([]ProfileRevisionOption, 0, limit)
	fetch := fmt.Sprintf("FETCH FORWARD %d FROM profile_options", limit)
	for len(items) < limit {
		rows, err := reader.QueryContext(ctx, fetch)
		if err != nil {
			return nil, err
		}
		read := 0
		for rows.Next() {
			read++
			option, err := scanProfileOption(rows)
			if imageUnavailable(err) {
				continue
			}
			if err != nil {
				rows.Close()
				return nil, err
			}
			items = append(items, option)
			if len(items) == limit {
				break
			}
		}
		if err := rows.Close(); err != nil {
			return nil, err
		}
		if err := rows.Err(); err != nil {
			return nil, err
		}
		if read < limit {
			break
		}
	}
	return items, nil
}

func scanProfileOption(row scanner) (ProfileRevisionOption, error) {
	var option ProfileRevisionOption
	var raw, firmware, qualification, machines []byte
	if err := row.Scan(&option.ID, &option.ProfileID, &option.ProfileName, &option.Number, &option.ProviderID,
		&option.ProviderName, &option.ProviderKind, &option.ServerKind, &raw, &option.OSFamily,
		&firmware, &qualification, &machines); err != nil {
		return option, err
	}
	var spec domain.ProvisioningProfileSpec
	if err := json.Unmarshal(raw, &spec); err != nil {
		return option, fmt.Errorf("decode Profile revision option: %w", err)
	}
	if err := spec.Validate(); err != nil {
		return option, fmt.Errorf("decode Profile revision option: %w", err)
	}
	if native := spec.Server.NativeQEMU; native != nil {
		var guest domain.GuestFirmwareContract
		if err := json.Unmarshal(firmware, &guest); err != nil {
			return option, err
		}
		if err := validateNativePlacement(*native, guest, qualification, machines); err != nil {
			return option, err
		}
	}
	option.Resources = spec.Resources()
	return option, nil
}

// HostStorageOption is one current Provider-observed storage identity.
type HostStorageOption struct {
	Name            string              `json:"name"`
	BackendIdentity string              `json:"backend_identity"`
	MountIdentity   string              `json:"mount_identity"`
	ProviderKind    domain.ProviderKind `json:"provider_kind"`
	StorageKind     string              `json:"storage_kind"`
	Shared          bool                `json:"shared"`
	Active          bool                `json:"active"`
	Enabled         bool                `json:"enabled"`
	Content         []string            `json:"content"`
	CapacityBytes   domain.Bytes        `json:"capacity_bytes"`
	UsedBytes       domain.Bytes        `json:"used_bytes"`
	AvailableBytes  domain.Bytes        `json:"available_bytes"`
	ObservedAt      string              `json:"observed_at"`
}

// HostNetworkOption is one typed Host target eligible for a Network binding.
type HostNetworkOption struct {
	Name         string                   `json:"name"`
	ProviderKind domain.ProviderKind      `json:"provider_kind"`
	Kind         string                   `json:"kind"`
	Active       bool                     `json:"active"`
	VLANAware    bool                     `json:"vlan_aware"`
	Target       domain.NetworkHostTarget `json:"target"`
}

// HostResourceOptions returns typed storage and network identities observed by Node.
func (s *Platform) HostResourceOptions(ctx context.Context, hostID domain.HostID) ([]HostStorageOption, []HostNetworkOption, error) {
	var providerID domain.ProviderID
	var providerKind domain.ProviderKind
	var profile domain.NodeProfile
	if err := s.db.QueryRowContext(ctx, `SELECT host.provider_id, provider.kind, host.profile
		FROM hosts host JOIN providers provider ON provider.id = host.provider_id
		WHERE host.id = ? AND host.lifecycle = 'enrolled'`, hostID).Scan(
		&providerID, &providerKind, &profile); err != nil {
		if errorsIsNoRows(err) {
			return nil, nil, ErrNotFound
		}
		return nil, nil, err
	}
	storages := make([]HostStorageOption, 0, 16)
	networks := make([]HostNetworkOption, 0, 16)
	switch profile {
	case domain.NodeProfilePVE:
		rows, err := s.db.QueryContext(ctx, `SELECT storage_id, storage_kind, content,
			active, enabled, shared, total_bytes, used_bytes, available_bytes, observed_at
			FROM pve_storage_inventory WHERE provider_id = ? AND host_id = ?
			ORDER BY storage_id LIMIT ?`, providerID, hostID, nodeproto.MaximumInventoryStorages+1)
		if err != nil {
			return nil, nil, err
		}
		for rows.Next() {
			var item HostStorageOption
			var capacity, used, available databaseBytes
			item.ProviderKind = providerKind
			if err := rows.Scan(&item.Name, &item.StorageKind, scanTextArray(&item.Content), &item.Active, &item.Enabled,
				&item.Shared, &capacity, &used, &available, &item.ObservedAt); err != nil {
				rows.Close()
				return nil, nil, err
			}
			item.BackendIdentity = item.Name
			item.MountIdentity = item.Name
			item.CapacityBytes, err = readDBBytes(capacity)
			if err == nil {
				item.UsedBytes, err = readDBBytes(used)
			}
			if err == nil {
				item.AvailableBytes, err = readDBBytes(available)
			}
			if err != nil {
				rows.Close()
				return nil, nil, err
			}
			storages = append(storages, item)
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return nil, nil, err
		}
		if err := rows.Close(); err != nil {
			return nil, nil, err
		}
		rows, err = s.db.QueryContext(ctx, `SELECT interface_name, interface_kind, active,
			vlan_aware, observed_at FROM pve_network_inventory
			WHERE provider_id = ? AND host_id = ? AND interface_kind = 'bridge'
			ORDER BY interface_name LIMIT ?`, providerID, hostID, nodeproto.MaximumInventoryNetworks+1)
		if err != nil {
			return nil, nil, err
		}
		for rows.Next() {
			var item HostNetworkOption
			item.ProviderKind = providerKind
			var observedAt time.Time
			if err := rows.Scan(&item.Name, &item.Kind, &item.Active, &item.VLANAware, &observedAt); err != nil {
				rows.Close()
				return nil, nil, err
			}
			item.Target = domain.NetworkHostTarget{BridgeName: item.Name, Revision: canonicalTime(observedAt)}
			networks = append(networks, item)
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return nil, nil, err
		}
		if err := rows.Close(); err != nil {
			return nil, nil, err
		}
	case domain.NodeProfileNativeQEMU:
		rows, err := s.db.QueryContext(ctx, `SELECT name, id, mount_identity, active,
			capacity_bytes, used_bytes, available_bytes, observed_at FROM storage_locations
			WHERE provider_id = ? AND host_id = ? AND lifecycle = 'active'
			ORDER BY name LIMIT ?`, providerID, hostID, nodeproto.MaximumInventoryStorages+1)
		if err != nil {
			return nil, nil, err
		}
		for rows.Next() {
			var item HostStorageOption
			var capacity, used, available databaseBytes
			item.ProviderKind = providerKind
			item.StorageKind = "directory"
			item.Enabled = true
			if err := rows.Scan(&item.Name, &item.BackendIdentity, &item.MountIdentity,
				&item.Active, &capacity, &used, &available, &item.ObservedAt); err != nil {
				rows.Close()
				return nil, nil, err
			}
			item.CapacityBytes, err = readDBBytes(capacity)
			if err == nil {
				item.UsedBytes, err = readDBBytes(used)
			}
			if err == nil {
				item.AvailableBytes, err = readDBBytes(available)
			}
			if err != nil {
				rows.Close()
				return nil, nil, err
			}
			storages = append(storages, item)
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return nil, nil, err
		}
		if err := rows.Close(); err != nil {
			return nil, nil, err
		}
		rows, err = s.db.QueryContext(ctx, `SELECT bridge_name, active, vlan_aware, observed_at
			FROM native_network_inventory WHERE provider_id = ? AND host_id = ?
			AND interface_kind = 'bridge'
			ORDER BY bridge_name LIMIT ?`, providerID, hostID, nodeproto.MaximumInventoryNetworks+1)
		if err != nil {
			return nil, nil, err
		}
		for rows.Next() {
			item := HostNetworkOption{ProviderKind: providerKind, Kind: "bridge"}
			var observedAt time.Time
			if err := rows.Scan(&item.Name, &item.Active, &item.VLANAware, &observedAt); err != nil {
				rows.Close()
				return nil, nil, err
			}
			item.Target = domain.NetworkHostTarget{BridgeName: item.Name, Revision: canonicalTime(observedAt)}
			networks = append(networks, item)
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return nil, nil, err
		}
		if err := rows.Close(); err != nil {
			return nil, nil, err
		}
	default:
		return nil, nil, fmt.Errorf("stored Host profile is invalid")
	}
	if len(storages) > nodeproto.MaximumInventoryStorages ||
		len(networks) > nodeproto.MaximumInventoryNetworks {
		return nil, nil, fmt.Errorf("stored Host resource inventory exceeds Node protocol limits")
	}
	return storages, networks, nil
}

// requireProviderBackupStorage verifies that the selected Provider resource
// belongs to the Host and can hold backups alongside other managed objects.
func (tx *PlatformTx) requireProviderBackupStorage(ctx context.Context,
	input domain.ProviderStorageRepository) (domain.NodeProfile, error) {
	if input.HostID <= 0 || input.Storage.Validate() != nil {
		return "", fmt.Errorf("%w: Backup Repository storage is invalid", ErrInvalid)
	}
	var profile domain.NodeProfile
	var providerID domain.ProviderID
	if err := tx.rw.QueryRowContext(ctx, `SELECT profile, provider_id FROM hosts
		WHERE id = ? AND lifecycle = 'enrolled' AND maintenance = FALSE`, input.HostID).Scan(&profile, &providerID); err != nil {
		if errorsIsNoRows(err) {
			return "", fmt.Errorf("%w: Backup Repository Host is unavailable", ErrConflict)
		}
		return "", err
	}
	var matches int
	switch profile {
	case domain.NodeProfilePVE:
		if input.Storage.ProviderKind() != domain.ProviderKindPVE {
			return "", fmt.Errorf("%w: PVE Backup Repository requires StoragePool", ErrInvalid)
		}
		var backendIdentity string
		var poolHost *domain.HostID
		var shared bool
		if err := tx.rw.QueryRowContext(ctx, `SELECT backend_identity, host_id, shared
			FROM storage_pools WHERE id = ? AND provider_id = ? AND lifecycle = 'active'`,
			input.Storage.PoolID, providerID).Scan(&backendIdentity, &poolHost, &shared); err != nil {
			if errorsIsNoRows(err) {
				return "", fmt.Errorf("%w: PVE Backup storage is unavailable", ErrConflict)
			}
			return "", err
		}
		if shared && poolHost != nil || !shared && (poolHost == nil || *poolHost != input.HostID) {
			return "", fmt.Errorf("%w: PVE Backup storage is unavailable", ErrConflict)
		}
		err := tx.rw.QueryRowContext(ctx, `SELECT 1 FROM pve_storage_inventory
			WHERE provider_id = ? AND host_id = ? AND storage_id = ?
			  AND shared = ? AND total_bytes > 0 AND active AND enabled AND 'backup' = ANY(content)`,
			providerID, input.HostID, backendIdentity, shared).Scan(&matches)
		if errorsIsNoRows(err) {
			return "", fmt.Errorf("%w: PVE storage does not currently provide backup content", ErrConflict)
		}
		if err != nil {
			return "", err
		}
	case domain.NodeProfileNativeQEMU:
		if input.Storage.ProviderKind() != domain.ProviderKindNativeQEMU {
			return "", fmt.Errorf("%w: Native Backup Repository requires StorageLocation", ErrInvalid)
		}
		if err := tx.rw.QueryRowContext(ctx, `SELECT 1 FROM storage_locations
			WHERE id = ? AND provider_id = ? AND host_id = ? AND lifecycle = 'active' AND active`,
			input.Storage.LocationID, providerID, input.HostID).Scan(&matches); err != nil {
			return "", fmt.Errorf("%w: Native Backup storage is unavailable", ErrConflict)
		}
	default:
		return "", fmt.Errorf("%w: Host profile cannot own a Backup Repository", ErrConflict)
	}
	return profile, nil
}

// GetServerPlanChangeOptions derives option constraints from stored facts. The
// write path validates the selected revision again.
func (s *Platform) GetServerPlanChangeOptions(ctx context.Context, serverID domain.ServerID,
	query string) (ServerPlanChangeOptions, error) {
	if serverID == "" {
		return ServerPlanChangeOptions{}, fmt.Errorf("%w: Server ID is required", ErrInvalid)
	}
	pending, err := s.Preallocation(ctx, serverID)
	if err == nil {
		plan, err := s.GetPlanRevision(ctx, pending.PlanRevisionID)
		if err != nil {
			return ServerPlanChangeOptions{}, err
		}
		items, err := s.searchPlanRevisions(ctx, query, pending.AvailabilityZoneID, domain.ResourceLimits{}, func(spec domain.PlanSpec) bool {
			return slices.Equal(plan.Spec.Networks, spec.Networks)
		})
		return ServerPlanChangeOptions{CurrentResources: plan.Spec.Resources, Items: items}, err
	}
	if !errors.Is(err, ErrNotFound) {
		return ServerPlanChangeOptions{}, err
	}
	var observedJSON string
	var zoneID domain.AvailabilityZoneID
	if err := s.db.QueryRowContext(ctx, `SELECT o.observed_json, s.availability_zone_id
		FROM observed_servers o JOIN servers s ON s.id = o.server_id
		WHERE o.server_id = ? AND o.stale = FALSE`, serverID).Scan(&observedJSON, &zoneID); err != nil {
		if errorsIsNoRows(err) {
			return ServerPlanChangeOptions{}, fmt.Errorf("%w: fresh Server resources are required for a Plan change", ErrConflict)
		}
		return ServerPlanChangeOptions{}, err
	}
	resources, err := currentServerResources(ctx, s.db, serverID, observedJSON)
	if err != nil {
		return ServerPlanChangeOptions{}, err
	}
	qos, err := readServerQoS(ctx, s.db, serverID)
	if err != nil {
		return ServerPlanChangeOptions{}, err
	}
	minimum := domain.ResourceLimits{StorageBytes: resources.StorageBytes, NICs: resources.NICs}
	network, err := readPlanNetwork(ctx, s.db, serverID)
	if err != nil {
		return ServerPlanChangeOptions{}, err
	}
	items, err := s.searchPlanRevisions(ctx, query, zoneID, minimum, func(spec domain.PlanSpec) bool {
		return qos.Within(spec.QoS) && network.matches(spec.Networks)
	})
	if err != nil {
		return ServerPlanChangeOptions{}, err
	}
	return ServerPlanChangeOptions{CurrentResources: resources, Items: items}, nil
}

func escapeLike(value string) string {
	value = strings.ReplaceAll(value, `\`, `\\`)
	value = strings.ReplaceAll(value, `%`, `\%`)
	return strings.ReplaceAll(value, `_`, `\_`)
}
