package store

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/nodeproto"
)

// ErrTenantFirewallRequiresNative rejects migration that would leave tenant rules unenforced.
var ErrTenantFirewallRequiresNative = errors.New("tenant firewall rules must be cleared and confirmed before migrating to PVE")

// ErrPVEMigrationNIC identifies a target NIC configuration PVE cannot apply.
var ErrPVEMigrationNIC = fmt.Errorf("%w: target NIC configuration is unsupported by PVE", ErrConflict)

// CrossMigrationPhase is the durable coordinator state for a cold migration
// whose source and destination use different Provider implementations.
type CrossMigrationPhase string

const (
	CrossMigrationReserved              CrossMigrationPhase = "reserved"
	CrossMigrationSourcePreparing       CrossMigrationPhase = "source_preparing"
	CrossMigrationSourceStopped         CrossMigrationPhase = "source_stopped"
	CrossMigrationDestinationPreparing  CrossMigrationPhase = "destination_preparing"
	CrossMigrationDestinationStaged     CrossMigrationPhase = "destination_staged"
	CrossMigrationTransferring          CrossMigrationPhase = "transferring"
	CrossMigrationDestinationActivating CrossMigrationPhase = "destination_activating"
	CrossMigrationDestinationReady      CrossMigrationPhase = "destination_ready"
	CrossMigrationBindingSwitched       CrossMigrationPhase = "binding_switched"
	CrossMigrationMeterStarting         CrossMigrationPhase = "meter_starting"
	CrossMigrationSourceRetained        CrossMigrationPhase = "source_retained"
	CrossMigrationSucceeded             CrossMigrationPhase = "succeeded"
	CrossMigrationResolved              CrossMigrationPhase = "resolved"
	CrossMigrationUncertain             CrossMigrationPhase = "uncertain"
)

// CrossMigrationPlan contains immutable placement and object decisions. The
// current and destination address leases stay distinct until binding commit.
type CrossMigrationPlan struct {
	OperationID                    domain.OperationID
	SourceProviderID               domain.ProviderID
	DestinationProviderID          domain.ProviderID
	SourceHostID                   domain.HostID
	DestinationHostID              domain.HostID
	CurrentGeneration              uint64
	DestinationGeneration          uint64
	CurrentTarget                  nodeproto.ServerTarget
	DestinationTarget              *nodeproto.ServerTarget
	OS                             domain.GuestImageContract
	NativeSourceConfig             *domain.NativeConfig
	Disks                          []nodeproto.CrossMigrationDisk
	NVRAM                          *nodeproto.CrossMigrationNVRAM
	NativeDestination              *nodeproto.CrossNativeDestination
	PVEDestination                 *nodeproto.CrossPVEDestination
	DestinationNativeConfig        *domain.NativeConfig
	SourceNativeVolumes            []nodeproto.NativeManagedVolumeTarget
	SourceResult                   *nodeproto.CrossMigrationSourceResult
	DestinationResult              *nodeproto.CrossMigrationEndpointResult
	SourceOperationID              domain.OperationID
	DestinationPrepareOperationID  domain.OperationID
	DestinationActivateOperationID domain.OperationID
	ActiveTransferID               domain.DataTransferID
	TransferIndex                  int
	DestinationRevision            string
	PreserveIP                     bool
	Phase                          CrossMigrationPhase
	Outcome                        nodeproto.NativeMigrationOutcome
	ErrorCode                      string
	SourceInstallation             string
	DestinationInstallation        string
	DestinationDataAddress         string
}

type crossMigrationVolume struct {
	ID              string
	Role            string
	DeviceIndex     uint8
	Format          string
	Size            domain.Bytes
	BackendObjectID string
	Ownership       string
	ObjectPath      string
	Location        *nodeproto.NativeStorageTarget
	QoS             domain.BlockIOPolicy
}

type migrationNICPlan struct {
	NICID              domain.NICID
	SourceNetworkID    domain.NetworkID
	DestinationNetwork domain.NetworkID
	Bridge             string
	VLANID             sql.NullInt64
	Revision           string
	IPv4PrefixID       string
	IPv6PrefixID       string
	Source             migrationAddressSet
}

type migrationAddressSet struct {
	ipv4      []netip.Addr
	ipv4Units []netip.Prefix
	ipv6      netip.Prefix
	delegated bool
}

func (tx *PlatformTx) createCrossMigrationIntent(ctx context.Context, input domain.OperationCreate,
	selected domain.MigrateServerIntent, capacityFreshAfter time.Time) (domain.Operation, bool, error) {
	if selected.Mode != domain.MigrationCold || !validCrossMigrationRevision(selected.ExpectedRevision) {
		return domain.Operation{}, false, fmt.Errorf("%w: cross-Provider migration requires a stopped cold-migration intent", ErrInvalid)
	}
	serverID, err := singleServerResource(input.Resources)
	if err != nil {
		return domain.Operation{}, false, err
	}
	server, err := tx.GetServer(ctx, serverID)
	if err != nil {
		return domain.Operation{}, false, err
	}
	current, err := tx.CurrentBinding(ctx, serverID)
	if err != nil {
		return domain.Operation{}, false, err
	}
	if server.Lifecycle != domain.ServerLifecycleActive || current.Generation == ^uint64(0) ||
		input.BindingGeneration != current.Generation+1 || current.HostID == selected.TargetHostID ||
		(server.Kind != domain.ServerKindPVEQEMU && server.Kind != domain.ServerKindNativeQEMU) {
		return domain.Operation{}, false, fmt.Errorf("%w: only an active QEMU Server can migrate across Providers", ErrConflict)
	}
	sourceHost, err := tx.GetHost(ctx, current.HostID)
	if err != nil {
		return domain.Operation{}, false, err
	}
	destinationHost, err := tx.GetHost(ctx, selected.TargetHostID)
	if err != nil {
		return domain.Operation{}, false, err
	}
	sourceProvider, err := tx.GetProvider(ctx, current.ProviderID)
	if err != nil {
		return domain.Operation{}, false, err
	}
	destinationProvider, err := tx.GetProvider(ctx, destinationHost.ProviderID)
	if err != nil {
		return domain.Operation{}, false, err
	}
	if err := validateMigrationEndpoints(sourceProvider, destinationProvider,
		sourceHost, destinationHost, selected.Mode); err != nil {
		return domain.Operation{}, false, err
	}
	if sourceProvider.Kind == destinationProvider.Kind ||
		sourceProvider.Kind != server.Kind.ProviderKind() {
		return domain.Operation{}, false, fmt.Errorf("%w: cross-Provider migration requires PVE and Native QEMU endpoints", ErrConflict)
	}
	if destinationProvider.Kind == domain.ProviderKindPVE {
		var tenantFirewall bool
		if err := tx.rw.QueryRowContext(ctx, `SELECT EXISTS (
			SELECT 1 FROM tenant_nic_firewall rules JOIN server_nics nic ON nic.id = rules.nic_id
			WHERE nic.server_id = ? AND nic.lifecycle = 'active'
			  AND (jsonb_array_length(rules.rules_json) > 0 OR rules.applied_sequence < rules.sequence)
		)`, serverID).Scan(&tenantFirewall); err != nil {
			return domain.Operation{}, false, err
		}
		if tenantFirewall {
			return domain.Operation{}, false, ErrTenantFirewallRequiresNative
		}
	}
	if err := tx.requireCrossMigrationSource(ctx, current, selected.ExpectedRevision,
		capacityFreshAfter); err != nil {
		return domain.Operation{}, false, err
	}
	resources, err := tx.currentMigrationResources(ctx, current)
	if err != nil {
		return domain.Operation{}, false, err
	}
	osContract, err := tx.crossMigrationOS(ctx, current)
	if err != nil {
		return domain.Operation{}, false, err
	}
	requiredHostArchitecture := map[string]string{"x86_64": "amd64", "aarch64": "arm64"}[osContract.Architecture]
	if requiredHostArchitecture == "" || destinationHost.Architecture != requiredHostArchitecture {
		return domain.Operation{}, false, fmt.Errorf("capability_missing: target Host architecture does not match the guest image")
	}
	if osContract.Family != domain.GuestOSLinux || !osContract.GuestAgent ||
		osContract.Initialization.Kind != "linux_cloud_init" ||
		osContract.Initialization.DataSource != "nocloud" {
		return domain.Operation{}, false, fmt.Errorf("capability_missing: cross-Provider migration requires a generalized Linux cloud-init image with Guest Agent")
	}
	sourceVolumes, sourceNativeVolumes, sourceConfig, requiredStorage, err :=
		tx.crossMigrationSourceVolumes(ctx, current, selected.ExpectedRevision)
	if err != nil {
		return domain.Operation{}, false, err
	}
	nicPlans, err := tx.planPlacementNICs(ctx, current, destinationHost, !selected.PreserveIP, capacityFreshAfter)
	if err != nil {
		return domain.Operation{}, false, err
	}
	incarnationID, err := newID("incarnation")
	if err != nil {
		return domain.Operation{}, false, err
	}
	intent := domain.BindingIntent{ServerID: serverID, ProviderID: destinationProvider.ID,
		HostID: destinationHost.ID, Generation: input.BindingGeneration,
		IncarnationID: incarnationID, State: domain.BindingIntentReserved,
		CreatedAt: tx.now, UpdatedAt: tx.now}
	var nativeLocation *nativeMigrationLocation
	pvePoolID, pveStorage := domain.StoragePoolID(""), ""
	switch destinationProvider.Kind {
	case domain.ProviderKindNativeQEMU:
		intent.BackendKind = domain.ServerKindNativeQEMU
		intent.NativeDomainUUID, err = newUUID()
		if err == nil {
			var location nativeMigrationLocation
			location, err = tx.nativeMigrationDestinationLocation(ctx, destinationProvider.ID,
				destinationHost.ID, requiredStorage+domain.NativeCloudInitVolumeSize, capacityFreshAfter)
			nativeLocation = &location
		}
	case domain.ProviderKindPVE:
		intent.BackendKind, intent.PVEGuestType = domain.ServerKindPVEQEMU, domain.PVEGuestTypeQEMU
		pvePoolID, pveStorage, err = tx.crossMigrationPVEStorage(ctx, destinationProvider.ID,
			destinationHost.ID, requiredStorage)
	default:
		err = fmt.Errorf("%w: cross-Provider destination kind is invalid", ErrConflict)
	}
	if err != nil {
		return domain.Operation{}, false, err
	}
	operationResources := []domain.ResourceRef{
		{Kind: domain.ResourceKindProvider, ID: string(current.ProviderID)},
		{Kind: domain.ResourceKindProvider, ID: string(destinationProvider.ID)},
		{Kind: domain.ResourceKindHost, ID: strconv.FormatInt(int64(current.HostID), 10)},
		{Kind: domain.ResourceKindHost, ID: strconv.FormatInt(int64(destinationHost.ID), 10)},
		{Kind: domain.ResourceKindServer, ID: string(serverID)},
	}
	for _, volume := range sourceVolumes {
		operationResources = append(operationResources,
			domain.ResourceRef{Kind: domain.ResourceKindVolume, ID: volume.ID})
	}
	if nativeLocation != nil {
		operationResources = append(operationResources, domain.ResourceRef{
			Kind: domain.ResourceKindStorageLocation, ID: string(nativeLocation.ID)})
	} else {
		operationResources = append(operationResources, domain.ResourceRef{
			Kind: domain.ResourceKindStoragePool, ID: string(pvePoolID)})
	}
	seenNetworks := make(map[domain.NetworkID]struct{}, len(nicPlans))
	for _, nic := range nicPlans {
		if _, exists := seenNetworks[nic.DestinationNetwork]; exists {
			continue
		}
		seenNetworks[nic.DestinationNetwork] = struct{}{}
		operationResources = append(operationResources, domain.ResourceRef{
			Kind: domain.ResourceKindNetwork, ID: string(nic.DestinationNetwork)})
	}
	input.Resources = operationResources
	input.Locks = []domain.OperationLock{{Resource: domain.ResourceRef{
		Kind: domain.ResourceKindServer, ID: string(serverID)}, Generation: input.BindingGeneration}}
	operation, reused, err := tx.CreateOperation(ctx, input)
	if err != nil || reused {
		return operation, reused, err
	}
	intent.OperationID = operation.ID
	if err := tx.insertBindingIntent(ctx, intent); err != nil {
		return domain.Operation{}, false, err
	}
	if _, err := tx.reserveHostResources(ctx, operation.ID, destinationProvider.ID,
		destinationHost.ID, serverID, resources, capacityFreshAfter); err != nil {
		return domain.Operation{}, false, err
	}
	if err := tx.reserveMigrationNICs(ctx, intent, nicPlans, selected.PreserveIP); err != nil {
		return domain.Operation{}, false, err
	}
	nics, err := tx.crossMigrationNICs(ctx, intent, nicPlans)
	if err != nil {
		return domain.Operation{}, false, err
	}
	disks, err := tx.reserveCrossMigrationVolumes(ctx, operation.ID, serverID, current,
		intent, sourceVolumes, nativeLocation, pvePoolID)
	if err != nil {
		return domain.Operation{}, false, err
	}
	currentTarget := crossMigrationServerTarget(current)
	var destinationTarget *nodeproto.ServerTarget
	var nativeDestination *nodeproto.CrossNativeDestination
	var pveDestination *nodeproto.CrossPVEDestination
	if intent.BackendKind == domain.ServerKindNativeQEMU {
		target := nodeproto.ServerTarget{ServerID: serverID, IncarnationID: intent.IncarnationID,
			Native: &domain.NativeBindingRef{DomainUUID: intent.NativeDomainUUID}}
		destinationTarget = &target
		machine, err := tx.crossMigrationNativeMachine(ctx, destinationHost.ID, osContract)
		if err != nil {
			return domain.Operation{}, false, err
		}
		cloudVolume, err := tx.reserveCrossMigrationCloudInit(ctx, operation.ID, serverID,
			*nativeLocation)
		if err != nil {
			return domain.Operation{}, false, err
		}
		nativeNICs := make([]nodeproto.NativeProvisionNIC, len(nics))
		for i, nic := range nics {
			nativeNICs[i] = nodeproto.NativeProvisionNIC(nic)
		}
		nativeDestination = &nodeproto.CrossNativeDestination{Machine: machine,
			CloudInitVolume: cloudVolume, NICs: nativeNICs}
	} else {
		pveDestination = &nodeproto.CrossPVEDestination{Storage: pveStorage, NICs: nics}
	}
	nvram := crossMigrationNVRAM(operation.ID, currentTarget, destinationTarget,
		intent, osContract)
	ids := make([]domain.OperationID, 3)
	for index := range ids {
		value, err := newID("operation")
		if err != nil {
			return domain.Operation{}, false, err
		}
		ids[index] = domain.OperationID(value)
	}
	currentRaw, _ := json.Marshal(currentTarget)
	destinationRaw := []byte("null")
	if destinationTarget != nil {
		destinationRaw, _ = json.Marshal(destinationTarget)
	}
	osRaw, _ := json.Marshal(osContract)
	sourceConfigRaw := []byte("null")
	if sourceConfig != nil {
		sourceConfigRaw, _ = json.Marshal(sourceConfig)
	}
	disksRaw, _ := json.Marshal(disks)
	nvramRaw := []byte("null")
	if nvram != nil {
		nvramRaw, _ = json.Marshal(nvram)
	}
	nativeDestinationRaw, pveDestinationRaw := []byte("null"), []byte("null")
	if nativeDestination != nil {
		nativeDestinationRaw, _ = json.Marshal(nativeDestination)
	} else {
		pveDestinationRaw, _ = json.Marshal(pveDestination)
	}
	sourceNativeVolumesRaw, _ := json.Marshal(sourceNativeVolumes)
	_, err = tx.rw.ExecContext(ctx, `INSERT INTO cross_provider_migrations (
		operation_id, source_provider_id, destination_provider_id, source_host_id,
		destination_host_id, current_generation, destination_generation,
		current_target_json, destination_target_json, os_json, native_source_config_json,
		disks_json, nvram_json, native_destination_json, pve_destination_json,
		source_native_volumes_json, source_operation_id, destination_prepare_operation_id,
		destination_activate_operation_id,
		preserve_ip, phase, outcome, created_at, updated_at
	) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?,
		'reserved', 'source_current', ?, ?)`, operation.ID, current.ProviderID,
		destinationProvider.ID, current.HostID, destinationHost.ID, current.Generation,
		intent.Generation, string(currentRaw), string(destinationRaw), string(osRaw),
		string(sourceConfigRaw), string(disksRaw), string(nvramRaw), string(nativeDestinationRaw),
		string(pveDestinationRaw), string(sourceNativeVolumesRaw), ids[0], ids[1], ids[2],
		selected.PreserveIP, databaseTime(tx.now), databaseTime(tx.now))
	if err != nil {
		return domain.Operation{}, false, dbError(err)
	}
	for _, nic := range nicPlans {
		if _, err := tx.rw.ExecContext(ctx, `INSERT INTO cross_provider_migration_nics (
			operation_id, nic_id, source_network_id, destination_network_id
		) VALUES (?, ?, ?, ?)`, operation.ID, nic.NICID, nic.SourceNetworkID,
			nic.DestinationNetwork); err != nil {
			return domain.Operation{}, false, dbError(err)
		}
	}
	detail, _ := json.Marshal(map[string]any{"source_host_id": current.HostID,
		"destination_host_id": destinationHost.ID, "generation": intent.Generation,
		"preserve_ip": selected.PreserveIP})
	if err := tx.AppendOperationStep(ctx, operation.ID, "cross_provider_target_reserved",
		"succeeded", detail); err != nil {
		return domain.Operation{}, false, err
	}
	return operation, false, nil
}

func validCrossMigrationRevision(value string) bool {
	return validDigest(value) || validPVERevision(value)
}

func validateMigrationEndpoints(sourceProvider, destinationProvider domain.Provider,
	source, destination domain.Host, mode domain.MigrationMode) error {
	if sourceProvider.State != domain.ProviderStateActive || destinationProvider.State != domain.ProviderStateActive ||
		source.ProviderID != sourceProvider.ID || destination.ProviderID != destinationProvider.ID ||
		source.Profile.ProviderKind() != sourceProvider.Kind || destination.Profile.ProviderKind() != destinationProvider.Kind ||
		source.Lifecycle != domain.HostLifecycleEnrolled || destination.Lifecycle != domain.HostLifecycleEnrolled ||
		!destination.Enabled || source.Maintenance || destination.Maintenance || source.InstallationID == "" ||
		destination.InstallationID == "" || destination.DataPlaneAddress == "" ||
		!sourceProvider.Capabilities.Has(domain.CapabilityServerMigrate) ||
		!destinationProvider.Capabilities.Has(domain.CapabilityServerMigrate) ||
		!source.Capabilities.Has(domain.CapabilityServerMigrate) ||
		!destination.Capabilities.Has(domain.CapabilityServerMigrate) ||
		source.Architecture == "" || source.Architecture != destination.Architecture ||
		mode == domain.MigrationCold && (!source.Capabilities.Has(domain.CapabilityDataTransferServe) ||
			!destination.Capabilities.Has(domain.CapabilityDataTransferServe)) {
		return fmt.Errorf("%w: migration endpoints are incompatible or unavailable", ErrConflict)
	}
	return nil
}

func (tx *PlatformTx) requireCrossMigrationSource(ctx context.Context, current domain.ServerBinding,
	expected string, freshAfter time.Time) error {
	var power domain.PowerState
	var stale bool
	var revision string
	var observedRaw time.Time
	if err := tx.rw.QueryRowContext(ctx, `SELECT power_state, stale, provider_revision, observed_at
		FROM observed_servers WHERE server_id = ? AND binding_generation = ?`, current.ServerID,
		current.Generation).Scan(&power, &stale, &revision, &observedRaw); err != nil {
		return err
	}
	observedAt, err := readTime(observedRaw)
	if err != nil {
		return err
	}
	if stale || power != domain.PowerStateStopped || revision != expected ||
		observedAt.Before(freshAfter) || observedAt.After(tx.now.Add(time.Minute)) {
		return fmt.Errorf("%w: cross-Provider migration source must be a fresh stopped revision", ErrConflict)
	}
	return nil
}

func crossMigrationServerTarget(binding domain.ServerBinding) nodeproto.ServerTarget {
	return nodeproto.ServerTarget{ServerID: binding.ServerID, IncarnationID: binding.IncarnationID,
		PVE: binding.PVE, Native: binding.Native}
}

func crossMigrationNVRAM(operationID domain.OperationID, current nodeproto.ServerTarget,
	destination *nodeproto.ServerTarget, intent domain.BindingIntent,
	osContract domain.GuestImageContract) *nodeproto.CrossMigrationNVRAM {
	if osContract.Firmware.Type != "uefi" {
		return nil
	}
	source := nodeproto.DataTransferObject{}
	if current.PVE != nil {
		source.PVE = &nodeproto.PVEDataTransferObject{Kind: nodeproto.PVEDataTransferNVRAM,
			OperationID: operationID, ObjectID: "nvram", Generation: intent.Generation - 1}
	} else {
		source.Native = &nodeproto.NativeDataTransferObject{Kind: nodeproto.NativeDataTransferNVRAM,
			ObjectPath: "nvram", DomainUUID: current.Native.DomainUUID}
	}
	target := nodeproto.DataTransferObject{}
	if destination != nil && destination.Native != nil {
		target.Native = &nodeproto.NativeDataTransferObject{Kind: nodeproto.NativeDataTransferNVRAM,
			ObjectPath: "nvram", DomainUUID: destination.Native.DomainUUID}
	} else {
		target.PVE = &nodeproto.PVEDataTransferObject{Kind: nodeproto.PVEDataTransferNVRAM,
			OperationID: operationID, ObjectID: "nvram", Generation: intent.Generation}
	}
	return &nodeproto.CrossMigrationNVRAM{Source: source, Destination: target}
}

func (tx *PlatformTx) crossMigrationOS(ctx context.Context,
	current domain.ServerBinding) (domain.GuestImageContract, error) {
	var format, raw string
	err := tx.rw.QueryRowContext(ctx, `SELECT revision.format, revision.contract_json
		FROM volumes volume JOIN volume_image_refs ref ON ref.volume_id = volume.id
		JOIN image_copies copy ON copy.id = ref.image_copy_id
		JOIN image_revisions revision ON revision.id = copy.revision_id
		WHERE volume.server_id = ? AND volume.binding_generation = ? AND volume.role = 'system'
		  AND volume.lifecycle = 'active'`, current.ServerID, current.Generation).Scan(&format, &raw)
	if err != nil {
		if errorsIsNoRows(err) {
			return domain.GuestImageContract{}, fmt.Errorf("%w: migration source image contract is unavailable", ErrConflict)
		}
		return domain.GuestImageContract{}, err
	}
	var contract domain.ImageContract
	if json.Unmarshal([]byte(raw), &contract) != nil || contract.Validate(format) != nil ||
		contract.Purpose != domain.ImagePurposeProvisioning || contract.Guest == nil ||
		contract.Guest.Validate() != nil {
		return domain.GuestImageContract{}, fmt.Errorf("%w: migration source image contract is invalid", ErrConflict)
	}
	return *contract.Guest, nil
}

func (tx *PlatformTx) crossMigrationPVEStorage(ctx context.Context, providerID domain.ProviderID,
	hostID domain.HostID, required domain.Bytes) (domain.StoragePoolID, string, error) {
	rows, err := tx.rw.QueryContext(ctx, `SELECT id, backend_identity FROM storage_pools
		WHERE provider_id = ? AND lifecycle = 'active' AND (shared = TRUE OR host_id = ?)
		ORDER BY capacity_bytes DESC, id`, providerID, hostID)
	if err != nil {
		return "", "", err
	}
	type candidate struct {
		id      domain.StoragePoolID
		backend string
	}
	candidates := make([]candidate, 0, 4)
	for rows.Next() {
		var item candidate
		if err := rows.Scan(&item.id, &item.backend); err != nil {
			_ = rows.Close()
			return "", "", err
		}
		candidates = append(candidates, item)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return "", "", err
	}
	if err := rows.Close(); err != nil {
		return "", "", err
	}
	for _, item := range candidates {
		if err := tx.requireStorageCapacity(ctx,
			domain.StorageRef{PoolID: item.id}, required); err == nil {
			return item.id, item.backend, nil
		} else if !errors.Is(err, ErrConflict) {
			return "", "", err
		}
	}
	return "", "", fmt.Errorf("capability_missing: target PVE Host has no storage capacity")
}

func (tx *PlatformTx) crossMigrationNativeMachine(ctx context.Context, hostID domain.HostID,
	osContract domain.GuestImageContract) (string, error) {
	capabilities, err := nativeHostMachineCapabilities(ctx, tx.rw, hostID)
	if err != nil {
		return "", err
	}
	wantedPrefix := "pc-q35-"
	if osContract.Architecture == "aarch64" {
		wantedPrefix = "virt-"
	}
	for index := len(capabilities) - 1; index >= 0; index-- {
		candidate := capabilities[index]
		if candidate.Architecture == osContract.Architecture &&
			strings.HasPrefix(candidate.Machine, wantedPrefix) && candidate.VNC &&
			candidate.SupportsGuest(osContract.Firmware, true) &&
			slices.Contains(candidate.DiskBuses, "scsi") && candidate.IOThreads {
			return candidate.Machine, nil
		}
	}
	return "", fmt.Errorf("capability_missing: target Native Host lacks a portable QEMU machine")
}

func (tx *PlatformTx) crossMigrationSourceVolumes(ctx context.Context, current domain.ServerBinding,
	expectedRevision string) ([]crossMigrationVolume, []nodeproto.NativeManagedVolumeTarget,
	*domain.NativeConfig, domain.Bytes, error) {
	var sourceConfig *domain.NativeConfig
	qos := make(map[string]domain.BlockIOPolicy)
	if current.Native != nil {
		state, err := tx.nativeConfigState(ctx, current.ServerID)
		if err != nil {
			return nil, nil, nil, 0, err
		}
		if state.Committed.BindingGeneration != current.Generation ||
			state.CommittedProviderRev != expectedRevision {
			return nil, nil, nil, 0, fmt.Errorf("%w: committed Native configuration differs from migration source", ErrConflict)
		}
		config := state.Committed.Config
		if config.HasVirtFusionPolicies() {
			return nil, nil, nil, 0, domain.ErrVirtFusionNativeFilters
		}
		sourceConfig = &config
		for _, disk := range config.Disks {
			qos[disk.VolumeID] = disk.QoS
		}
	}
	rows, err := tx.rw.QueryContext(ctx, `SELECT volume.id, volume.role, volume.device_index,
		volume.format, volume.size_bytes, volume.backend_object_id, volume.ownership_marker,
		volume.object_path, location.id, location.root_path, location.mount_identity
		FROM volumes volume LEFT JOIN storage_locations location
		  ON location.id = volume.storage_location_id
		WHERE volume.server_id = ? AND volume.binding_generation = ? AND volume.lifecycle = 'active'
		  AND volume.role IN ('system', 'data', 'cloud_init')
		ORDER BY CASE volume.role WHEN 'system' THEN 0 WHEN 'data' THEN 1 ELSE 2 END,
		volume.device_index`, current.ServerID, current.Generation)
	if err != nil {
		return nil, nil, nil, 0, err
	}
	defer rows.Close()
	var disks []crossMigrationVolume
	cleanup := make([]nodeproto.NativeManagedVolumeTarget, 0)
	var required domain.Bytes
	systems, cloudInit := 0, 0
	for rows.Next() {
		var volume crossMigrationVolume
		var sizeRaw databaseBytes
		var locationID, root, mount sql.NullString
		if err := rows.Scan(&volume.ID, &volume.Role, &volume.DeviceIndex, &volume.Format,
			&sizeRaw, &volume.BackendObjectID, &volume.Ownership, &volume.ObjectPath,
			&locationID, &root, &mount); err != nil {
			return nil, nil, nil, 0, err
		}
		volume.Size, err = readDBBytes(sizeRaw)
		if err != nil || volume.Size == 0 {
			return nil, nil, nil, 0, fmt.Errorf("stored migration Volume is invalid")
		}
		if current.Native != nil {
			if !locationID.Valid || !root.Valid || !mount.Valid {
				return nil, nil, nil, 0, fmt.Errorf("stored Native migration Volume location is invalid")
			}
			location := nodeproto.NativeStorageTarget{LocationID: domain.StorageLocationID(locationID.String),
				RootPath: root.String, MountIdentity: mount.String}
			volume.Location = &location
			volume.QoS = qos[volume.ID]
			target := nodeproto.NativeManagedVolumeTarget{VolumeID: volume.ID,
				OwnershipToken: volume.Ownership, Role: volume.Role, DeviceIndex: volume.DeviceIndex,
				Location: location, ObjectPath: volume.ObjectPath, Format: volume.Format}
			if target.Validate() != nil {
				return nil, nil, nil, 0, fmt.Errorf("stored Native cleanup Volume is invalid")
			}
			cleanup = append(cleanup, target)
		} else if volume.BackendObjectID == "" || volume.Format != "pve_managed" {
			return nil, nil, nil, 0, fmt.Errorf("stored PVE migration Volume is invalid")
		}
		switch volume.Role {
		case "system":
			systems++
		case "cloud_init":
			cloudInit++
			continue
		}
		if ^uint64(0)-uint64(required) < uint64(volume.Size) {
			return nil, nil, nil, 0, fmt.Errorf("migration Volume size overflows")
		}
		required += volume.Size
		disks = append(disks, volume)
	}
	if err := rows.Err(); err != nil {
		return nil, nil, nil, 0, err
	}
	if systems != 1 || len(disks) == 0 || len(disks) > 32 ||
		current.Native != nil && (cloudInit != 1 || len(cleanup) != len(disks)+1) {
		return nil, nil, nil, 0, fmt.Errorf("%w: migration Volume set is incomplete", ErrConflict)
	}
	return disks, cleanup, sourceConfig, required, nil
}

func (tx *PlatformTx) reserveCrossMigrationVolumes(ctx context.Context, operationID domain.OperationID,
	serverID domain.ServerID, current domain.ServerBinding, intent domain.BindingIntent,
	sources []crossMigrationVolume, nativeLocation *nativeMigrationLocation,
	pvePoolID domain.StoragePoolID) ([]nodeproto.CrossMigrationDisk, error) {
	disks := make([]nodeproto.CrossMigrationDisk, 0, len(sources))
	for _, source := range sources {
		volumeID, err := newID("volume")
		if err != nil {
			return nil, err
		}
		marker, err := newID("volume-marker")
		if err != nil {
			return nil, err
		}
		transferFormat := source.Format
		if current.PVE != nil {
			transferFormat = "raw"
		}
		storage := domain.StorageRef{PoolID: pvePoolID}
		storedFormat := "pve_managed"
		if nativeLocation != nil {
			storage = domain.StorageRef{LocationID: nativeLocation.ID}
			storedFormat = transferFormat
		}
		reserved, err := tx.reserveVolumeAt(ctx, operationID, serverID, storage,
			volumeID, marker, storedFormat, source.Role, source.DeviceIndex, source.Size)
		if err != nil {
			return nil, err
		}
		if _, err := tx.rw.ExecContext(ctx, `INSERT INTO volume_image_refs (volume_id, image_copy_id)
			SELECT ?, image_copy_id FROM volume_image_refs WHERE volume_id = ?`, reserved.ID, source.ID); err != nil {
			return nil, dbError(err)
		}
		disk := nodeproto.CrossMigrationDisk{SourceVolumeID: source.ID,
			DestinationVolumeID: reserved.ID, PVEBackendObjectID: source.BackendObjectID,
			Role: source.Role, DeviceIndex: source.DeviceIndex, Format: transferFormat,
			SizeBytes: source.Size, QoS: source.QoS}
		if current.PVE != nil {
			disk.Source.PVE = &nodeproto.PVEDataTransferObject{Kind: nodeproto.PVEDataTransferDisk,
				OperationID: operationID, ObjectID: source.ID, Generation: current.Generation}
		} else {
			value := nodeproto.NativeDataTransferObject{Kind: nodeproto.NativeDataTransferVolume,
				Location: source.Location, ObjectPath: source.ObjectPath}
			disk.Source.Native = &value
		}
		if nativeLocation != nil {
			location := nodeproto.NativeStorageTarget{LocationID: nativeLocation.ID,
				RootPath: nativeLocation.RootPath, MountIdentity: nativeLocation.MountIdentity}
			value := nodeproto.NativeDataTransferObject{Kind: nodeproto.NativeDataTransferVolume,
				Location: &location, ObjectPath: reserved.ObjectPath}
			disk.Destination.Native = &value
			disk.NativeDestination = &nodeproto.NativeProvisionVolume{VolumeID: reserved.ID,
				ObjectPath: reserved.ObjectPath, OwnershipToken: reserved.OwnershipMarker,
				Location: location, Format: transferFormat, SizeBytes: source.Size, QoS: source.QoS}
		} else {
			disk.Destination.PVE = &nodeproto.PVEDataTransferObject{Kind: nodeproto.PVEDataTransferDisk,
				OperationID: operationID, ObjectID: reserved.ID, Generation: intent.Generation}
		}
		disks = append(disks, disk)
	}
	return disks, nil
}

func (tx *PlatformTx) reserveCrossMigrationCloudInit(ctx context.Context,
	operationID domain.OperationID, serverID domain.ServerID,
	location nativeMigrationLocation) (nodeproto.NativeProvisionVolume, error) {
	id, err := newID("volume")
	if err != nil {
		return nodeproto.NativeProvisionVolume{}, err
	}
	marker, err := newID("volume-marker")
	if err != nil {
		return nodeproto.NativeProvisionVolume{}, err
	}
	reserved, err := tx.reserveVolumeAt(ctx, operationID, serverID,
		domain.StorageRef{LocationID: location.ID}, id, marker, "raw", "cloud_init", 32,
		domain.NativeCloudInitVolumeSize)
	if err != nil {
		return nodeproto.NativeProvisionVolume{}, err
	}
	return nodeproto.NativeProvisionVolume{VolumeID: reserved.ID,
		ObjectPath: reserved.ObjectPath, OwnershipToken: reserved.OwnershipMarker,
		Location: nodeproto.NativeStorageTarget{LocationID: location.ID,
			RootPath: location.RootPath, MountIdentity: location.MountIdentity},
		Format: "raw", SizeBytes: domain.NativeCloudInitVolumeSize}, nil
}

func (plan migrationNICPlan) matchesIPv4() bool {
	return len(plan.Source.ipv4) == 0 || plan.IPv4PrefixID != ""
}

func (plan migrationNICPlan) matchesIPv6() bool {
	return !plan.Source.ipv6.IsValid() || plan.IPv6PrefixID != ""
}

func (tx *PlatformTx) migrationTargetPrefixes(ctx context.Context, networkID domain.NetworkID,
	zoneID domain.AvailabilityZoneID, addresses migrationAddressSet, prior []migrationNICPlan, preserve bool) (migrationNICPlan, error) {
	plan := migrationNICPlan{DestinationNetwork: networkID, Source: addresses}
	// Random allocations share capacity until the whole plan is reserved.
	pending := make(map[string]int)
	if !preserve {
		for _, nic := range prior {
			if nic.IPv6PrefixID != "" {
				pending[nic.IPv6PrefixID]++
			}
			if nic.IPv4PrefixID != "" {
				pending[nic.IPv4PrefixID] += cmp.Or(len(nic.Source.ipv4Units), len(nic.Source.ipv4))
			}
		}
	}
	var err error
	if len(addresses.ipv4) != 0 {
		plan.IPv4PrefixID, err = tx.migrationTargetPrefix(ctx, networkID, zoneID, 4, addresses, pending, preserve)
		if err != nil || plan.IPv4PrefixID == "" {
			return plan, err
		}
	}
	if addresses.ipv6.IsValid() {
		plan.IPv6PrefixID, err = tx.migrationTargetPrefix(ctx, networkID, zoneID, 6, addresses, pending, preserve)
	}
	return plan, err
}

func (tx *PlatformTx) migrationSourceAddresses(ctx context.Context,
	nicID domain.NICID, allowDelegation bool) (migrationAddressSet, error) {
	var result migrationAddressSet
	var delegations int
	if err := tx.rw.QueryRowContext(ctx, `SELECT COUNT(*) FROM prefix_delegations
		WHERE nic_id = ? AND lifecycle = 'active'`, nicID).Scan(&delegations); err != nil {
		return result, err
	}
	result.delegated = delegations != 0
	if result.delegated && !allowDelegation {
		return result, fmt.Errorf("capability_missing: cross-Provider migration does not support delegated IPv6 prefixes")
	}
	rows, err := tx.rw.QueryContext(ctx, `SELECT prefix.family, assignment.address,
		assignment.ipv4_block_allocation_id, masklen(prefix.prefix)
		FROM ip_assignments assignment JOIN network_prefixes prefix
		  ON prefix.id = assignment.prefix_id
		WHERE assignment.nic_id = ? AND assignment.lifecycle = 'active' AND prefix.allocation_mode = 'address'
		ORDER BY prefix.family, assignment.address`, nicID)
	if err != nil {
		return result, err
	}
	var blockID string
	individualIPv4 := false
	for rows.Next() {
		var family int
		var raw []byte
		var assignmentBlock sql.NullString
		var bits int
		if err := rows.Scan(&family, &raw, &assignmentBlock, &bits); err != nil {
			_ = rows.Close()
			return result, err
		}
		address, ok := parseDBAddress(raw)
		if !ok || family == 4 && !address.Is4() || family == 6 && !address.Is6() {
			_ = rows.Close()
			return result, fmt.Errorf("stored migration NIC address set is invalid")
		}
		address = address.Unmap()
		switch family {
		case 4:
			if assignmentBlock.Valid {
				if individualIPv4 || blockID != "" && blockID != assignmentBlock.String {
					_ = rows.Close()
					return result, fmt.Errorf("stored migration NIC mixes IPv4 allocation ownership")
				}
				blockID = assignmentBlock.String
			} else {
				if blockID != "" {
					_ = rows.Close()
					return result, fmt.Errorf("stored migration NIC mixes IPv4 allocation ownership")
				}
				individualIPv4 = true
			}
			result.ipv4 = append(result.ipv4, address)
		case 6:
			if assignmentBlock.Valid || result.ipv6.IsValid() {
				_ = rows.Close()
				return result, fmt.Errorf("stored migration NIC IPv6 address set is invalid")
			}
			result.ipv6 = netip.PrefixFrom(address, bits)
		default:
			_ = rows.Close()
			return result, fmt.Errorf("stored migration NIC address family is invalid")
		}
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return result, err
	}
	if err := rows.Close(); err != nil {
		return result, err
	}
	if len(result.ipv4) > 1_012 {
		return result, fmt.Errorf("stored migration NIC IPv4 address set is invalid")
	}
	if blockID == "" {
		return result, nil
	}
	unitRows, err := tx.rw.QueryContext(ctx, `SELECT allocation.requested_units,
		unit.unit_prefix, masklen(unit.unit_prefix)
		FROM ipv4_block_allocations allocation
		JOIN ipv4_block_allocation_units unit ON unit.allocation_id = allocation.id
		  AND unit.released_at IS NULL
		WHERE allocation.id = ? AND allocation.nic_id = ? AND allocation.lifecycle = 'active'
		ORDER BY unit.unit_prefix`, blockID, nicID)
	if err != nil {
		return result, err
	}
	var requested uint8
	for unitRows.Next() {
		var currentRequested uint8
		var raw []byte
		var bits int
		if err := unitRows.Scan(&currentRequested, &raw, &bits); err != nil {
			_ = unitRows.Close()
			return result, err
		}
		address, ok := parseDBAddress(raw)
		if !ok || !address.Is4() || bits != 24 || requested != 0 && requested != currentRequested {
			_ = unitRows.Close()
			return result, fmt.Errorf("stored migration IPv4 block is invalid")
		}
		requested = currentRequested
		result.ipv4Units = append(result.ipv4Units,
			netip.PrefixFrom(address.Unmap(), 24).Masked())
	}
	if err := unitRows.Err(); err != nil {
		_ = unitRows.Close()
		return result, err
	}
	if err := unitRows.Close(); err != nil {
		return result, err
	}
	if requested < 1 || requested > 4 || len(result.ipv4Units) == 0 || len(result.ipv4Units) > int(requested) || len(result.ipv4) == 0 {
		return result, fmt.Errorf("stored migration IPv4 block is incomplete")
	}
	for _, address := range result.ipv4 {
		unit := netip.PrefixFrom(address, 24).Masked()
		if !slices.Contains(result.ipv4Units, unit) {
			return result, fmt.Errorf("stored migration IPv4 block address is outside its units")
		}
		octets := address.As4()
		if octets[3] < 2 || octets[3] > 254 {
			return result, fmt.Errorf("stored migration IPv4 block address is reserved")
		}
	}
	return result, nil
}

func (tx *PlatformTx) crossMigrationNetworkCandidates(ctx context.Context,
	target domain.Host, source domain.NetworkID) ([]domain.NetworkID, error) {
	rows, err := tx.rw.QueryContext(ctx, `SELECT network.id FROM networks source
		JOIN server_networks network ON network.kind = source.kind
		  AND network.counts_toward_allowance = source.counts_toward_allowance AND network.metering = source.metering
		JOIN network_host_bindings binding ON binding.network_id = network.id AND binding.host_id = ?
		WHERE source.id = ? AND network.provider_id = ? AND network.migration AND network.anti_spoofing
		ORDER BY network.name = source.name DESC, network.id`, target.ID, source, target.ProviderID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var result []domain.NetworkID
	for rows.Next() {
		var id domain.NetworkID
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		result = append(result, id)
	}
	return result, rows.Err()
}

func (tx *PlatformTx) migrationTargetPrefix(ctx context.Context, networkID domain.NetworkID,
	zoneID domain.AvailabilityZoneID, family int, source migrationAddressSet,
	pending map[string]int, preserve bool) (string, error) {
	mode := domain.AddressAssignmentIndividual
	addresses := source.ipv4
	if family == 6 {
		addresses = []netip.Addr{source.ipv6.Addr()}
	} else if len(source.ipv4Units) != 0 {
		mode = domain.AddressAssignmentWhole24
	}
	rows, err := tx.rw.QueryContext(ctx, `SELECT id FROM network_prefix_options
		WHERE deleted_at IS NULL AND network_id = ? AND availability_zone_id = ?
		  AND family = ? AND allocation_mode = 'address' AND address_assignment_mode = ?
		  AND (family = 4 OR masklen(prefix) = ?)
		  AND EXISTS (SELECT FROM network_ip_ranges r WHERE r.prefix_id = network_prefix_options.id)
		ORDER BY id`, networkID, zoneID, family, mode, source.ipv6.Bits())
	if err != nil {
		return "", err
	}
	var candidates []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			_ = rows.Close()
			return "", err
		}
		candidates = append(candidates, id)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return "", err
	}
	if err := rows.Close(); err != nil {
		return "", err
	}
	for _, id := range candidates {
		if mode == domain.AddressAssignmentWhole24 {
			free, err := tx.freeIPv4PoolUnits(ctx, id)
			if err != nil {
				return "", err
			}
			free = slices.DeleteFunc(free, func(unit netip.Prefix) bool {
				return slices.Contains(source.ipv4Units, unit) != preserve
			})
			if len(free) >= len(source.ipv4Units)+pending[id] {
				return id, nil
			}
			continue
		}
		if !preserve {
			free, err := tx.freePoolAddresses(ctx, id, addresses)
			if err != nil {
				return "", err
			}
			if hasFreeAddresses(free, len(addresses)+pending[id]) {
				return id, nil
			}
			continue
		}
		eligible, err := tx.exactIPsAvailable(ctx, id, networkID, addressStrings(addresses))
		if err != nil {
			return "", err
		}
		if eligible {
			return id, nil
		}
	}
	return "", nil
}

func (tx *PlatformTx) reserveMigrationNICs(ctx context.Context, intent domain.BindingIntent, nics []migrationNICPlan, preserve bool) error {
	for _, nic := range nics {
		if _, err := tx.rw.ExecContext(ctx, `INSERT INTO nic_placements (nic_id, network_id, binding_generation, host_id,
			bridge_name, vlan_id, capability_revision, state, operation_id, created_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, 'reserved', ?, ?)`, nic.NICID, nic.DestinationNetwork, intent.Generation,
			intent.HostID, nic.Bridge, nullableSQLInt64(nic.VLANID), nic.Revision, intent.OperationID, databaseTime(tx.now)); err != nil {
			return dbError(err)
		}
		if err := tx.reserveMigrationAddresses(ctx, intent.OperationID, nic, preserve); err != nil {
			return err
		}
	}
	return nil
}

func (tx *PlatformTx) reserveMigrationAddresses(ctx context.Context,
	operationID domain.OperationID, plan migrationNICPlan, preserve bool) error {
	if plan.IPv4PrefixID != "" {
		if len(plan.Source.ipv4Units) != 0 {
			var exactUnits, excluded []netip.Prefix
			if preserve {
				exactUnits = plan.Source.ipv4Units
			} else {
				excluded = plan.Source.ipv4Units
			}
			allocation, err := tx.reserveIPv4Units(ctx, operationID, plan.NICID,
				plan.IPv4PrefixID, uint8(len(plan.Source.ipv4Units)), plan.DestinationNetwork, exactUnits, excluded)
			if err != nil {
				return err
			}
			// Keep only the active host offsets, including holes in a partially released /24.
			if len(plan.Source.ipv4) != int(allocation.ActiveAddressCount) {
				addresses := slices.Clone(plan.Source.ipv4)
				for i, addr := range addresses {
					unit := slices.Index(plan.Source.ipv4Units, netip.PrefixFrom(addr, 24).Masked())
					addresses[i] = ipv4UnitAddress(allocation.Units[unit].Prefix, addr.As4()[3])
				}
				if err := tx.retainIPv4BlockAddresses(ctx, allocation.ID, addresses); err != nil {
					return err
				}
			}
		} else if err := tx.reserveCrossMigrationIndividualAddresses(ctx, operationID,
			plan.NICID, plan.DestinationNetwork, plan.IPv4PrefixID, 4,
			plan.Source.ipv4, preserve); err != nil {
			return err
		}
	}
	if plan.IPv6PrefixID != "" {
		if err := tx.reserveCrossMigrationIndividualAddresses(ctx, operationID,
			plan.NICID, plan.DestinationNetwork, plan.IPv6PrefixID, 6,
			[]netip.Addr{plan.Source.ipv6.Addr()}, preserve); err != nil {
			return err
		}
	}
	return nil
}

func (tx *PlatformTx) reserveCrossMigrationIndividualAddresses(ctx context.Context,
	operationID domain.OperationID, nicID domain.NICID, destinationNetwork domain.NetworkID,
	prefixID string, expectedFamily int, addresses []netip.Addr, preserve bool) error {
	if len(addresses) == 0 {
		return fmt.Errorf("stored cross-Provider migration address set is empty")
	}
	var networkID domain.NetworkID
	var family int
	var raw []byte
	var mode domain.IPAllocationMode
	var assignmentMode domain.AddressAssignmentMode
	if err := tx.rw.QueryRowContext(ctx, `SELECT network_id, family, prefix,
		allocation_mode, address_assignment_mode
		FROM network_prefix_options WHERE deleted_at IS NULL AND id = ? AND network_id = ?
		FOR UPDATE`, prefixID,
		destinationNetwork).Scan(&networkID, &family, &raw, &mode, &assignmentMode); err != nil {
		return err
	}
	if family != expectedFamily || mode != domain.IPAllocationAddress || assignmentMode != domain.AddressAssignmentIndividual {
		return fmt.Errorf("stored cross-Provider migration target Prefix is invalid")
	}
	if preserve {
		return tx.reserveExactIPs(ctx, operationID, nicID, networkID, prefixID, addresses)
	}
	return tx.reserveIPs(ctx, operationID, nicID, prefixID, networkID,
		family, raw, mode, assignmentMode, ipRandom, addresses, len(addresses))
}

func (tx *PlatformTx) crossMigrationNICs(ctx context.Context, intent domain.BindingIntent,
	plans []migrationNICPlan) ([]nodeproto.PVEProvisionNIC, error) {
	byNIC := make(map[domain.NICID]migrationNICPlan, len(plans))
	for _, plan := range plans {
		byNIC[plan.NICID] = plan
	}
	rows, err := tx.rw.QueryContext(ctx, `SELECT nic.id, nic.device_index, nic.mac,
		nic.firewall_enabled, nic.rate_policy_json, placement.bridge_name, placement.vlan_id
		FROM server_nics nic
		JOIN nic_placements placement ON placement.nic_id = nic.id
		  AND placement.binding_generation = ? AND placement.host_id = ?
		  AND placement.operation_id = ? AND placement.state = 'reserved'
		WHERE nic.lifecycle = 'active' ORDER BY nic.device_index`, intent.Generation,
		intent.HostID, intent.OperationID)
	if err != nil {
		return nil, err
	}
	prepared := make([]nodeproto.PVEProvisionNIC, 0, len(plans))
	for rows.Next() {
		var nic nodeproto.PVEProvisionNIC
		var rawMAC databaseMAC
		var rawRate string
		var vlan sql.NullInt64
		if err := rows.Scan(&nic.NICID, &nic.DeviceIndex, &rawMAC, &nic.Firewall,
			&rawRate, &nic.Bridge, &vlan); err != nil {
			_ = rows.Close()
			return nil, err
		}
		if _, ok := byNIC[nic.NICID]; !ok {
			_ = rows.Close()
			return nil, fmt.Errorf("stored target migration NIC mapping is incomplete")
		}
		nic.MAC = rawMAC.String()
		nic.Rate, err = decodeNICRatePolicy(rawRate)
		if err != nil {
			_ = rows.Close()
			return nil, err
		}
		if vlan.Valid {
			value := uint16(vlan.Int64)
			nic.VLANID = &value
		}
		prepared = append(prepared, nic)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return nil, err
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	if len(prepared) != len(plans) {
		return nil, fmt.Errorf("stored target migration NIC set is incomplete")
	}
	for i := range prepared {
		nic := &prepared[i]
		plan := byNIC[nic.NICID]
		addresses, err := readNICIPConfigs(ctx, tx.rw, nic.NICID, plan.DestinationNetwork, "reserved", intent.OperationID)
		if err != nil {
			return nil, err
		}
		if addresses.ipv4PrefixID != plan.IPv4PrefixID || addresses.ipv6PrefixID != plan.IPv6PrefixID {
			return nil, fmt.Errorf("stored target migration NIC addresses differ from the plan")
		}
		addresses.apply(nic)
		nic.Firewall = intent.BackendKind == domain.ServerKindPVEQEMU || nic.Firewall
	}
	if intent.BackendKind == domain.ServerKindPVEQEMU {
		if err := nodeproto.ValidatePVEProvisionNICs(prepared); err != nil {
			return nil, fmt.Errorf("%w: %v", ErrPVEMigrationNIC, err)
		}
	}
	return prepared, nil
}
