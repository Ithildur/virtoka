package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strconv"
	"time"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/nodeproto"
)

// NativeMigrationPhase is the durable Manager-side coordinator state. Node
// operation journals and DataTransfer journals remain independent facts.
type NativeMigrationPhase string

const (
	NativeMigrationReserved              NativeMigrationPhase = "reserved"
	NativeMigrationSourcePreparing       NativeMigrationPhase = "source_preparing"
	NativeMigrationSourceStopped         NativeMigrationPhase = "source_stopped"
	NativeMigrationDestinationPreparing  NativeMigrationPhase = "destination_preparing"
	NativeMigrationDestinationStaged     NativeMigrationPhase = "destination_staged"
	NativeMigrationTransferring          NativeMigrationPhase = "transferring"
	NativeMigrationDestinationActivating NativeMigrationPhase = "destination_activating"
	NativeMigrationDestinationReady      NativeMigrationPhase = "destination_ready"
	NativeMigrationBindingSwitched       NativeMigrationPhase = "binding_switched"
	NativeMigrationSourceRetained        NativeMigrationPhase = "source_retained"
	NativeMigrationSucceeded             NativeMigrationPhase = "succeeded"
	NativeMigrationResolved              NativeMigrationPhase = "resolved"
	NativeMigrationUncertain             NativeMigrationPhase = "uncertain"
)

// NativeMigrationPlan contains only immutable placement decisions and durable
// phase facts. Ephemeral transfer keys are deliberately absent.
type NativeMigrationPlan struct {
	OperationID                    domain.OperationID
	SourceHostID                   domain.HostID
	DestinationHostID              domain.HostID
	CurrentGeneration              uint64
	DestinationGeneration          uint64
	CurrentTarget                  nodeproto.ServerTarget
	DestinationTarget              nodeproto.ServerTarget
	Volumes                        []nodeproto.NativeMigrationVolume
	NICs                           []nodeproto.NativeProvisionNIC
	Media                          []NativeMigrationMediaPlan
	DestinationPolicy              *nodeproto.NICPolicySnapshot
	SourceResult                   *nodeproto.NativeMigrationSourceResult
	SourceOperationID              domain.OperationID
	DestinationPrepareOperationID  domain.OperationID
	DestinationActivateOperationID domain.OperationID
	DestinationCleanupOperationID  domain.OperationID
	ActiveTransferID               domain.DataTransferID
	TransferIndex                  int
	DestinationRevision            string
	Phase                          NativeMigrationPhase
	Outcome                        nodeproto.NativeMigrationOutcome
	ErrorCode                      string
	SourceInstallation             string
	DestinationInstallation        string
	DestinationDataAddress         string
}

// NativeMigrationMediaPlan keeps platform assignment identities beside the
// Node-visible immutable media remap. The Node never receives catalog or
// assignment database identifiers.
type NativeMigrationMediaPlan struct {
	SourceAssignmentID      string                         `json:"source_assignment_id"`
	DestinationAssignmentID string                         `json:"destination_assignment_id"`
	SourceImageCopyID       string                         `json:"source_image_copy_id"`
	DestinationImageCopyID  string                         `json:"destination_image_copy_id"`
	Media                   nodeproto.NativeMigrationMedia `json:"media"`
}

type nativeMigrationLocation struct {
	ID            domain.StorageLocationID
	RootPath      string
	MountIdentity string
}

// CreateMigrationIntent selects the Provider-specific state machine without
// pretending that PVE and Native perform the same backend operation.
func (s *Platform) CreateMigrationIntent(ctx context.Context, input domain.OperationCreate,
	capacityFreshAfter time.Time) (domain.Operation, bool, error) {
	var operation domain.Operation
	var reused bool
	err := s.Write(ctx, func(tx *PlatformTx) error {
		if input.Type != domain.OperationTypeServerMigrate {
			return fmt.Errorf("%w: migration operation is required", ErrInvalid)
		}
		canonical, digest, err := canonicalOperationInput(input.Input)
		if err != nil {
			return err
		}
		input.Input = canonical
		if id, existingDigest, found, err := tx.idempotentOperation(ctx, input.Actor.ID, input.Idempotency); err != nil {
			return err
		} else if found {
			if existingDigest != digest {
				return fmt.Errorf("%w: idempotency key was already used with different input", ErrConflict)
			}
			operation, err = tx.GetOperation(ctx, id)
			if err != nil {
				return err
			}
			if operation.Type != input.Type {
				return fmt.Errorf("%w: migration idempotency operation changed", ErrConflict)
			}
			reused = true
			return nil
		}
		if capacityFreshAfter.IsZero() || capacityFreshAfter.After(tx.now) {
			return fmt.Errorf("%w: migration capacity freshness is invalid", ErrInvalid)
		}
		serverID, err := singleServerResource(input.Resources)
		if err != nil {
			return err
		}
		server, err := tx.GetServer(ctx, serverID)
		if err != nil {
			return err
		}
		if server.AdministrativeState != domain.AdministrativeStateEnabled || server.Suspended {
			return fmt.Errorf("%w: held or suspended Server cannot accept migration", ErrConflict)
		}
		var selected domain.MigrateServerIntent
		if json.Unmarshal(input.Input, &selected) != nil || selected.TargetHostID <= 0 {
			return fmt.Errorf("%w: migration target is invalid", ErrInvalid)
		}
		destination, err := tx.GetHost(ctx, selected.TargetHostID)
		if err != nil {
			return err
		}
		destinationProvider, err := tx.GetProvider(ctx, destination.ProviderID)
		if err != nil {
			return err
		}
		if server.Kind.ProviderKind() == domain.ProviderKindPVE && destinationProvider.Kind == domain.ProviderKindPVE {
			operation, reused, err = tx.createPVEMigrationIntent(ctx, input, selected, capacityFreshAfter)
			return err
		}
		if server.Kind.ProviderKind() != destinationProvider.Kind {
			if selected.AllowIPChange {
				return fmt.Errorf("%w: IP-change confirmation requires matching backends", ErrInvalid)
			}
			operation, reused, err = tx.createCrossMigrationIntent(ctx, input, selected, capacityFreshAfter)
			return err
		}
		switch server.Kind.ProviderKind() {
		case domain.ProviderKindNativeQEMU:
			operation, reused, err = tx.createNativeMigrationIntent(ctx, input, selected, destinationProvider, capacityFreshAfter)
		default:
			err = fmt.Errorf("%w: Server Provider cannot migrate", ErrConflict)
		}
		return err
	})
	return operation, reused, err
}

func (tx *PlatformTx) createNativeMigrationIntent(ctx context.Context, input domain.OperationCreate,
	selected domain.MigrateServerIntent, targetProvider domain.Provider, capacityFreshAfter time.Time) (domain.Operation, bool, error) {
	if !validDigest(selected.ExpectedRevision) ||
		selected.PreserveIP || selected.AllowIPChange && selected.Mode != domain.MigrationCold ||
		(selected.Mode != domain.MigrationCold && selected.Mode != domain.MigrationHybrid) {
		return domain.Operation{}, false, fmt.Errorf("%w: Native migration requires an explicit supported mode and exact revision", ErrInvalid)
	}
	base, err := tx.planNativeMigration(ctx, input, selected, targetProvider, capacityFreshAfter)
	if err != nil {
		return domain.Operation{}, false, err
	}
	if selected.Mode != domain.MigrationCold {
		return tx.createLiveMigrationIntent(ctx, input, selected, base, capacityFreshAfter)
	}
	serverID, current := base.ServerID, base.Current
	sourceVolumes := base.SourceVolumes
	placements, media := base.Placements, base.Media
	location, err := tx.nativeMigrationDestinationLocation(ctx, base.TargetProviderID, selected.TargetHostID,
		base.RequiredStorage, capacityFreshAfter)
	if err != nil {
		return domain.Operation{}, false, err
	}
	incarnationID, err := newID("incarnation")
	if err != nil {
		return domain.Operation{}, false, err
	}
	destinationUUID := current.Native.DomainUUID
	operation, reused, err := tx.reserveNativeMigration(ctx, input, base, selected.TargetHostID, location.ID, incarnationID, capacityFreshAfter)
	if err != nil || reused {
		return operation, reused, err
	}
	volumes := make([]nodeproto.NativeMigrationVolume, len(sourceVolumes))
	for index, sourceVolume := range sourceVolumes {
		volumeID, err := newID("volume")
		if err != nil {
			return domain.Operation{}, false, err
		}
		marker, err := newID("volume-marker")
		if err != nil {
			return domain.Operation{}, false, err
		}
		reserved, err := tx.reserveVolumeAt(ctx, operation.ID, serverID,
			domain.StorageRef{LocationID: location.ID},
			volumeID, marker, sourceVolume.DestinationVolume.Format,
			sourceVolume.Role, sourceVolume.DeviceIndex, sourceVolume.DestinationVolume.SizeBytes)
		if err != nil {
			return domain.Operation{}, false, err
		}
		if _, err := tx.rw.ExecContext(ctx, `INSERT INTO volume_image_refs (volume_id, image_copy_id)
			SELECT ?, image_copy_id FROM volume_image_refs WHERE volume_id = ?`, reserved.ID, sourceVolume.SourceVolumeID); err != nil {
			return domain.Operation{}, false, dbError(err)
		}
		sourceVolume.DestinationVolume = nodeproto.NativeProvisionVolume{
			VolumeID: reserved.ID, ObjectPath: reserved.ObjectPath,
			OwnershipToken: reserved.OwnershipMarker,
			Location: nodeproto.NativeStorageTarget{LocationID: location.ID,
				RootPath: location.RootPath, MountIdentity: location.MountIdentity},
			Format: reserved.Format, SizeBytes: reserved.SizeBytes,
			QoS: sourceVolume.DestinationVolume.QoS,
		}
		volumes[index] = sourceVolume
	}
	nics, err := tx.nativeMigrationNICs(ctx, current.Generation, operation.ID, placements)
	if err != nil {
		return domain.Operation{}, false, err
	}
	currentTarget := nodeproto.ServerTarget{ServerID: serverID, IncarnationID: current.IncarnationID,
		Native: &domain.NativeBindingRef{DomainUUID: current.Native.DomainUUID}}
	destinationTarget := nodeproto.ServerTarget{ServerID: serverID, IncarnationID: incarnationID,
		Native: &domain.NativeBindingRef{DomainUUID: destinationUUID}}
	ids := make([]domain.OperationID, 4)
	for index := range ids {
		value, err := newID("operation")
		if err != nil {
			return domain.Operation{}, false, err
		}
		ids[index] = domain.OperationID(value)
	}
	currentRaw, _ := json.Marshal(currentTarget)
	destinationRaw, _ := json.Marshal(destinationTarget)
	volumesRaw, _ := json.Marshal(volumes)
	nicsRaw, _ := json.Marshal(nics)
	mediaRaw, _ := json.Marshal(media)
	if _, err := tx.rw.ExecContext(ctx, `INSERT INTO native_migrations (
		operation_id, source_host_id, destination_host_id, current_generation,
		destination_generation, current_target_json, destination_target_json,
		volumes_json, nics_json, media_json, source_operation_id, destination_prepare_operation_id,
		destination_activate_operation_id, destination_cleanup_operation_id,
		phase, outcome, created_at, updated_at
	) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 'reserved', 'source_current', ?, ?)`,
		operation.ID, current.HostID, selected.TargetHostID, current.Generation, input.BindingGeneration,
		string(currentRaw), string(destinationRaw), string(volumesRaw), string(nicsRaw), string(mediaRaw),
		ids[0], ids[1], ids[2], ids[3], databaseTime(tx.now), databaseTime(tx.now)); err != nil {
		return domain.Operation{}, false, dbError(err)
	}
	detail, _ := json.Marshal(map[string]any{"source_host_id": current.HostID,
		"destination_host_id": selected.TargetHostID, "generation": input.BindingGeneration})
	if err := tx.AppendOperationStep(ctx, operation.ID, "native_target_reserved", "succeeded", detail); err != nil {
		return domain.Operation{}, false, err
	}
	return operation, false, nil
}

type nativeMigrationBase struct {
	ServerID          domain.ServerID
	Current           domain.ServerBinding
	Resources         domain.ResourceLimits
	SourceVolumes     []nodeproto.NativeMigrationVolume
	RequiredStorage   domain.Bytes
	TargetProviderID  domain.ProviderID
	Placements        []migrationNICPlan
	Config            domain.NativeConfigState
	Media             []NativeMigrationMediaPlan
	ArtifactSetDigest string
}

func (tx *PlatformTx) reserveNativeMigration(ctx context.Context, input domain.OperationCreate, base nativeMigrationBase,
	target domain.HostID, location domain.StorageLocationID, incarnationID string, capacityFreshAfter time.Time) (domain.Operation, bool, error) {
	serverID, current := base.ServerID, base.Current
	operationResources := []domain.ResourceRef{
		{Kind: domain.ResourceKindProvider, ID: string(current.ProviderID)},
		{Kind: domain.ResourceKindProvider, ID: string(base.TargetProviderID)},
		{Kind: domain.ResourceKindHost, ID: strconv.FormatInt(int64(current.HostID), 10)},
		{Kind: domain.ResourceKindHost, ID: strconv.FormatInt(int64(target), 10)},
		{Kind: domain.ResourceKindServer, ID: string(serverID)},
		{Kind: domain.ResourceKindStorageLocation, ID: string(location)},
	}
	for _, volume := range base.SourceVolumes {
		operationResources = append(operationResources, domain.ResourceRef{Kind: domain.ResourceKindVolume, ID: volume.SourceVolumeID})
	}
	for _, item := range base.Media {
		operationResources = append(operationResources,
			domain.ResourceRef{Kind: domain.ResourceKindMediaAssignment, ID: item.SourceAssignmentID},
			domain.ResourceRef{Kind: domain.ResourceKindImageRevision, ID: item.Media.Manifest.ObjectID})
	}
	input.Resources = placementNetworkResources(operationResources, base.Placements)
	input.Locks = []domain.OperationLock{{Resource: domain.ResourceRef{
		Kind: domain.ResourceKindServer, ID: string(serverID)}, Generation: input.BindingGeneration}}
	operation, reused, err := tx.CreateOperation(ctx, input)
	if err != nil || reused {
		return operation, reused, err
	}
	intent := domain.BindingIntent{OperationID: operation.ID, ServerID: serverID,
		ProviderID: base.TargetProviderID, HostID: target, Generation: input.BindingGeneration,
		IncarnationID: incarnationID, BackendKind: domain.ServerKindNativeQEMU,
		NativeDomainUUID: current.Native.DomainUUID, State: domain.BindingIntentReserved,
		CreatedAt: tx.now, UpdatedAt: tx.now}
	if err := tx.insertBindingIntent(ctx, intent); err != nil {
		return domain.Operation{}, false, err
	}
	if _, err := tx.reserveHostResources(ctx, operation.ID, intent.ProviderID,
		target, serverID, base.Resources, capacityFreshAfter); err != nil {
		return domain.Operation{}, false, err
	}
	if err := tx.reserveMigrationNICs(ctx, intent, base.Placements, false); err != nil {
		return domain.Operation{}, false, err
	}
	return operation, false, nil
}

func (tx *PlatformTx) planNativeMigration(ctx context.Context, input domain.OperationCreate,
	selected domain.MigrateServerIntent, targetProvider domain.Provider, capacityFreshAfter time.Time) (nativeMigrationBase, error) {
	serverID, err := singleServerResource(input.Resources)
	if err != nil {
		return nativeMigrationBase{}, err
	}
	server, err := tx.GetServer(ctx, serverID)
	if err != nil {
		return nativeMigrationBase{}, err
	}
	current, err := tx.CurrentBinding(ctx, serverID)
	if err != nil {
		return nativeMigrationBase{}, err
	}
	if server.Lifecycle != domain.ServerLifecycleActive || server.Kind != domain.ServerKindNativeQEMU ||
		current.Native == nil || current.Generation == ^uint64(0) ||
		input.BindingGeneration != current.Generation+1 || current.HostID == selected.TargetHostID {
		return nativeMigrationBase{}, fmt.Errorf("%w: Native migration must reserve the next generation on another Host", ErrConflict)
	}
	providerValue, err := tx.GetProvider(ctx, current.ProviderID)
	if err != nil {
		return nativeMigrationBase{}, err
	}
	source, err := tx.GetHost(ctx, current.HostID)
	if err != nil {
		return nativeMigrationBase{}, err
	}
	destination, err := tx.GetHost(ctx, selected.TargetHostID)
	if err != nil {
		return nativeMigrationBase{}, err
	}
	if err := validateMigrationEndpoints(providerValue, targetProvider, source, destination, selected.Mode); err != nil {
		return nativeMigrationBase{}, err
	}
	if err := tx.requireNativeMigrationSource(ctx, current, selected.Mode, selected.ExpectedRevision, capacityFreshAfter); err != nil {
		return nativeMigrationBase{}, err
	}
	resources, err := tx.currentMigrationResources(ctx, current)
	if err != nil {
		return nativeMigrationBase{}, err
	}
	config, err := tx.nativeConfigState(ctx, serverID)
	if err != nil {
		return nativeMigrationBase{}, err
	}
	volumes, requiredStorage, err := tx.nativeMigrationSourceVolumes(ctx, current, config.Committed.Config, selected.Mode == domain.MigrationHybrid)
	if err != nil {
		return nativeMigrationBase{}, err
	}
	placements, err := tx.planPlacementNICs(ctx, current, destination, selected.Mode == domain.MigrationCold, capacityFreshAfter)
	if err != nil {
		return nativeMigrationBase{}, err
	}
	if config.Committed.BindingGeneration != current.Generation ||
		config.CommittedProviderRev != selected.ExpectedRevision {
		return nativeMigrationBase{}, fmt.Errorf("%w: committed Native configuration differs from current revision", ErrConflict)
	}
	if config.Committed.Config.HasVirtFusionPolicies() {
		return nativeMigrationBase{}, domain.ErrVirtFusionNativeFilters
	}
	for _, nic := range placements {
		if !nic.changesAddresses() {
			continue
		}
		if err := tx.checkNativeNetworkChange(ctx, config.Committed.Config, domain.ChangeNICIntent{
			NICID: nic.NICID, Change: domain.NICReaddress,
		}); err != nil {
			return nativeMigrationBase{}, err
		}
		if !selected.AllowIPChange {
			return nativeMigrationBase{}, ErrNativeMigrationIPChange
		}
	}
	media, err := tx.nativeMigrationMedia(ctx, current, destination, config.Committed.Config)
	if err != nil {
		return nativeMigrationBase{}, err
	}
	targetMachines, err := nativeMachineInventory(ctx, tx.rw, selected.TargetHostID)
	if err != nil {
		return nativeMigrationBase{}, err
	}
	live := selected.Mode == domain.MigrationHybrid
	supportsGuest := func(machine domain.NativeMachineCapability) bool {
		return machine.SupportsMigration(config.Committed.Config, live)
	}
	if !slices.ContainsFunc(targetMachines, supportsGuest) {
		return nativeMigrationBase{}, fmt.Errorf("capability_missing: target Host does not support the Guest machine, CPU or firmware")
	}
	if live {
		sourceMachines, err := nativeMachineInventory(ctx, tx.rw, current.HostID)
		if err != nil {
			return nativeMigrationBase{}, err
		}
		if !slices.ContainsFunc(sourceMachines, supportsGuest) {
			return nativeMigrationBase{}, fmt.Errorf("capability_missing: source machine ABI is unavailable")
		}
		if err := validateLiveMigrationCPU(ctx, tx.rw, current.HostID, selected.TargetHostID, config.Committed.Config.CPU); err != nil {
			return nativeMigrationBase{}, err
		}
	}
	artifactSetDigest, err := tx.nativeMigrationArtifactDigest(ctx, current, selected.ExpectedRevision)
	if err != nil {
		return nativeMigrationBase{}, err
	}
	return nativeMigrationBase{ServerID: serverID, Current: current, Resources: resources,
		SourceVolumes: volumes, RequiredStorage: requiredStorage,
		TargetProviderID: destination.ProviderID, Placements: placements, Config: config, Media: media, ArtifactSetDigest: artifactSetDigest}, nil
}

func (tx *PlatformTx) nativeMigrationArtifactDigest(ctx context.Context, current domain.ServerBinding,
	expectedRevision string) (string, error) {
	var observedRaw string
	if err := tx.rw.QueryRowContext(ctx, `SELECT observed_json FROM backend_inventory
		WHERE provider_id = ? AND host_id = ? AND backend_kind = 'native_qemu'
		  AND backend_ref = ? AND marker_server_id = ? AND marker_generation = ?
		  AND marker_incarnation_id = ? AND classification = 'bound' AND config_revision = ?`,
		current.ProviderID, current.HostID, current.Native.DomainUUID, current.ServerID,
		current.Generation, current.IncarnationID, expectedRevision).Scan(&observedRaw); err != nil {
		if errorsIsNoRows(err) {
			return "", fmt.Errorf("%w: current Native Provider artifact fact is unavailable", ErrConflict)
		}
		return "", err
	}
	var observed domain.NativeBackendObservation
	if json.Unmarshal([]byte(observedRaw), &observed) != nil ||
		observed.ConfigurationDigest != expectedRevision || !validDigest(observed.ArtifactSetDigest) {
		return "", fmt.Errorf("%w: current Native Provider artifact fact is invalid", ErrConflict)
	}
	return observed.ArtifactSetDigest, nil
}

func validateLiveMigrationCPU(ctx context.Context, queryer sqlReadWriter, sourceHostID,
	targetHostID domain.HostID, cpu domain.NativeCPUProfile) error {
	if cpu.Mode == "custom" && cpu.Management.Level == domain.NativeManagementCanonical &&
		len(cpu.Features) == 0 && cpu.Topology == (domain.NativeCPUTopology{}) {
		return nil
	}
	sourceCPU, sourceQEMU, err := nativeHostCPUFact(ctx, queryer, sourceHostID)
	if err != nil {
		return err
	}
	targetCPU, targetQEMU, err := nativeHostCPUFact(ctx, queryer, targetHostID)
	if err != nil {
		return err
	}
	sourceDigest, sourceErr := sourceCPU.Digest()
	targetDigest, targetErr := targetCPU.Digest()
	if sourceErr != nil || targetErr != nil || sourceDigest != targetDigest || sourceQEMU != targetQEMU {
		return fmt.Errorf("capability_missing: Native Host CPU migration evidence does not match")
	}
	return nil
}

func nativeHostCPUFact(ctx context.Context, queryer sqlReadWriter,
	hostID domain.HostID) (domain.NativeHostCPU, string, error) {
	var cpu domain.NativeHostCPU
	var qemuVersion string
	if err := queryer.QueryRowContext(ctx, `SELECT host_cpu_architecture, host_cpu_model, host_cpu_vendor,
		host_cpu_features, qemu_version FROM native_host_facts WHERE host_id = ?`, hostID).Scan(
		&cpu.Architecture, &cpu.Model, &cpu.Vendor, scanTextArray(&cpu.Features), &qemuVersion); err != nil {
		return domain.NativeHostCPU{}, "", err
	}
	if cpu.Validate() != nil || qemuVersion == "" {
		return domain.NativeHostCPU{}, "", fmt.Errorf("stored Native Host CPU capability is invalid")
	}
	return cpu, qemuVersion, nil
}

func (tx *PlatformTx) requireNativeMigrationSource(ctx context.Context, current domain.ServerBinding,
	mode domain.MigrationMode, expectedRevision string, freshAfter time.Time) error {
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
	validPower := power == domain.PowerStateRunning || mode == domain.MigrationCold && power == domain.PowerStateStopped
	if stale || !validPower || revision != expectedRevision ||
		observedAt.Before(freshAfter) || observedAt.After(tx.now.Add(time.Minute)) {
		return fmt.Errorf("%w: Native migration source power or revision is not current", ErrConflict)
	}
	return nil
}

func (tx *PlatformTx) nativeMigrationSourceVolumes(ctx context.Context,
	current domain.ServerBinding, config domain.NativeConfig, live bool) ([]nodeproto.NativeMigrationVolume, domain.Bytes, error) {
	qosByVolume := make(map[string]domain.BlockIOPolicy, len(config.Disks))
	for _, disk := range config.Disks {
		qosByVolume[disk.VolumeID] = disk.QoS
	}
	rows, err := tx.rw.QueryContext(ctx, `SELECT volume.id, volume.object_path, volume.format,
		volume.role, volume.device_index, volume.size_bytes, location.id, location.root_path,
		location.mount_identity, volume.backing_state = 'none' AND volume.backing_chain_json = '[]'::jsonb AND volume.bitmaps_json = '[]'::jsonb
		FROM volumes volume JOIN storage_locations location ON location.id = volume.storage_location_id
		WHERE volume.server_id = ? AND volume.binding_generation = ?
		  AND volume.lifecycle IN ('active', 'detached') AND volume.role <> 'nvram'
		  AND location.provider_id = ? AND location.host_id = ? AND location.lifecycle = 'active'
		ORDER BY CASE volume.role WHEN 'system' THEN 0 WHEN 'data' THEN 1 ELSE 2 END,
		volume.device_index`, current.ServerID, current.Generation, current.ProviderID, current.HostID)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	var result []nodeproto.NativeMigrationVolume
	var total domain.Bytes
	for rows.Next() {
		var id, objectPath, format, role, rootPath, mountIdentity string
		var locationID domain.StorageLocationID
		var deviceIndex uint8
		var independent bool
		var sizeRaw databaseBytes
		if err := rows.Scan(&id, &objectPath, &format, &role, &deviceIndex, &sizeRaw,
			&locationID, &rootPath, &mountIdentity, &independent); err != nil {
			return nil, 0, err
		}
		if live && !independent {
			return nil, 0, fmt.Errorf("capability_missing: hybrid migration cannot preserve this Volume dependency or bitmap")
		}
		size, err := readDBBytes(sizeRaw)
		if err != nil {
			return nil, 0, err
		}
		if objectPath == "" || ^uint64(0)-uint64(total) < uint64(size) {
			return nil, 0, fmt.Errorf("stored Native migration Volume is invalid")
		}
		qos, exists := qosByVolume[id]
		if !exists {
			return nil, 0, fmt.Errorf("%w: Native migration Volume is absent from the committed configuration", ErrConflict)
		}
		total += size
		result = append(result, nodeproto.NativeMigrationVolume{SourceVolumeID: id,
			Role: role, DeviceIndex: deviceIndex,
			Source: nodeproto.NativeDataTransferObject{Kind: nodeproto.NativeDataTransferVolume,
				Location: &nodeproto.NativeStorageTarget{LocationID: locationID,
					RootPath: rootPath, MountIdentity: mountIdentity}, ObjectPath: objectPath},
			DestinationVolume: nodeproto.NativeProvisionVolume{Format: format, SizeBytes: size, QoS: qos},
		})
	}
	if err := rows.Err(); err != nil {
		return nil, 0, err
	}
	system, cloudInit := 0, 0
	for _, volume := range result {
		switch volume.Role {
		case "system":
			system++
		case "cloud_init":
			cloudInit++
		}
	}
	expectedCloudInit := 0
	for _, disk := range config.Disks {
		if disk.Role == "cloud_init" {
			expectedCloudInit++
		}
	}
	if len(result) == 0 || len(result) > 33 || system != 1 || cloudInit != expectedCloudInit || cloudInit > 1 {
		return nil, 0, fmt.Errorf("%w: Native migration Volume set is incomplete", ErrConflict)
	}
	return result, total, nil
}

func (tx *PlatformTx) nativeMigrationMedia(ctx context.Context, current domain.ServerBinding,
	destination domain.Host, config domain.NativeConfig) ([]NativeMigrationMediaPlan, error) {
	rows, err := tx.rw.QueryContext(ctx, `SELECT assignment.id, assignment.slot, copy.id,
		copy.revision_id, revision.digest, revision.size_bytes, revision.format,
		copy.native_object_path, location.id, location.root_path, location.mount_identity
		FROM server_media_assignments assignment
		JOIN image_copies copy ON copy.id = assignment.image_copy_id
		JOIN image_revisions revision ON revision.id = copy.revision_id
		JOIN storage_locations location ON location.id = copy.storage_location_id
		WHERE assignment.server_id = ? AND assignment.binding_generation = ?
		  AND assignment.state = 'mounted' AND copy.backend_kind = 'native_media'
		  AND copy.state = 'ready' AND location.provider_id = ? AND location.host_id = ?
		  AND location.lifecycle = 'active' ORDER BY assignment.slot`, current.ServerID,
		current.Generation, current.ProviderID, current.HostID)
	if err != nil {
		return nil, err
	}
	type sourceMedia struct {
		plan                                NativeMigrationMediaPlan
		slot                                uint8
		revisionID                          domain.ImageRevisionID
		digest, format, object, root, mount string
		size                                domain.Bytes
		location                            domain.StorageLocationID
	}
	sources := make([]sourceMedia, 0, len(config.Media))
	for rows.Next() {
		var source sourceMedia
		var sizeRaw databaseBytes
		if err := rows.Scan(&source.plan.SourceAssignmentID, &source.slot, &source.plan.SourceImageCopyID,
			&source.revisionID, &source.digest, &sizeRaw, &source.format, &source.object, &source.location,
			&source.root, &source.mount); err != nil {
			_ = rows.Close()
			return nil, err
		}
		var err error
		source.size, err = readDBBytes(sizeRaw)
		if err != nil {
			_ = rows.Close()
			return nil, err
		}
		if source.slot > 3 || source.format != "iso" || !validDigest(source.digest) {
			_ = rows.Close()
			return nil, fmt.Errorf("stored Native migration media is invalid")
		}
		sources = append(sources, source)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return nil, err
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}

	result := make([]NativeMigrationMediaPlan, 0, len(sources))
	for _, source := range sources {
		plan := source.plan
		device, ok := domain.NativeDiskTarget("sata", source.slot+1)
		if !ok {
			return nil, fmt.Errorf("stored Native migration media slot is invalid")
		}
		index := slices.IndexFunc(config.Media, func(attachment domain.NativeMediaAttachment) bool {
			return attachment.Device == device
		})
		if index < 0 || config.Media[index].LocationID != source.location ||
			config.Media[index].ObjectPath != source.object ||
			config.Media[index].Management.Level == domain.NativeManagementPreservedOnly {
			return nil, fmt.Errorf("%w: mounted Native media is not migration-managed", ErrConflict)
		}
		var destinationObject, destinationRoot, destinationMount string
		var destinationLocation domain.StorageLocationID
		if err := tx.rw.QueryRowContext(ctx, `SELECT copy.id, copy.native_object_path,
			location.id, location.root_path, location.mount_identity
			FROM image_copies copy JOIN storage_locations location
			  ON location.id = copy.storage_location_id
			WHERE copy.revision_id = ? AND copy.backend_kind = 'native_media'
			  AND copy.state = 'ready' AND location.provider_id = ? AND location.host_id = ?
			  AND location.lifecycle = 'active' ORDER BY location.id LIMIT 1`, source.revisionID,
			destination.ProviderID, destination.ID).Scan(&plan.DestinationImageCopyID,
			&destinationObject, &destinationLocation, &destinationRoot, &destinationMount); err != nil {
			if errorsIsNoRows(err) {
				return nil, fmt.Errorf("capability_missing: mounted media is not prepared on the destination Host")
			}
			return nil, err
		}
		plan.DestinationAssignmentID, err = newID("media-assignment")
		if err != nil {
			return nil, err
		}
		sourceAttachment := config.Media[index]
		destinationAttachment := sourceAttachment
		destinationAttachment.LocationID = destinationLocation
		destinationAttachment.ObjectPath = destinationObject
		plan.Media = nodeproto.NativeMigrationMedia{Slot: source.slot,
			Source: nodeproto.NativeDataTransferObject{Kind: nodeproto.NativeDataTransferVolume,
				Location: &nodeproto.NativeStorageTarget{LocationID: source.location,
					RootPath: source.root, MountIdentity: source.mount}, ObjectPath: source.object},
			Destination: nodeproto.NativeDataTransferObject{Kind: nodeproto.NativeDataTransferVolume,
				Location: &nodeproto.NativeStorageTarget{LocationID: destinationLocation,
					RootPath: destinationRoot, MountIdentity: destinationMount}, ObjectPath: destinationObject},
			SourceAttachment: sourceAttachment, DestinationAttachment: destinationAttachment,
			Manifest: domain.ObjectManifest{ObjectID: string(source.revisionID), SizeBytes: source.size, Digest: source.digest},
		}
		if plan.Media.Validate() != nil {
			return nil, fmt.Errorf("stored Native migration media mapping is invalid")
		}
		result = append(result, plan)
	}
	if len(result) != len(config.Media) {
		return nil, fmt.Errorf("%w: Native migration media set is incomplete", ErrConflict)
	}
	return result, nil
}

func (tx *PlatformTx) nativeMigrationDestinationLocation(ctx context.Context, providerID domain.ProviderID,
	hostID domain.HostID, required domain.Bytes, freshAfter time.Time) (nativeMigrationLocation, error) {
	rows, err := tx.rw.QueryContext(ctx, `SELECT location.id, location.root_path,
		location.mount_identity, location.capacity_bytes, capacity.observed_at
		FROM storage_locations location JOIN host_capacities capacity ON capacity.host_id = location.host_id
		WHERE location.provider_id = ? AND location.host_id = ? AND location.lifecycle = 'active'
		ORDER BY location.capacity_bytes DESC`, providerID, hostID)
	if err != nil {
		return nativeMigrationLocation{}, err
	}
	var candidates []nativeMigrationLocation
	for rows.Next() {
		var location nativeMigrationLocation
		var capacityRaw databaseBytes
		var observedRaw time.Time
		if err := rows.Scan(&location.ID, &location.RootPath, &location.MountIdentity,
			&capacityRaw, &observedRaw); err != nil {
			_ = rows.Close()
			return nativeMigrationLocation{}, err
		}
		capacity, err := readDBBytes(capacityRaw)
		if err != nil {
			_ = rows.Close()
			return nativeMigrationLocation{}, err
		}
		observedAt, err := readTime(observedRaw)
		if err != nil {
			_ = rows.Close()
			return nativeMigrationLocation{}, err
		}
		if capacity >= required && !observedAt.Before(freshAfter) &&
			!observedAt.After(tx.now.Add(time.Minute)) {
			candidates = append(candidates, location)
		}
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return nativeMigrationLocation{}, err
	}
	if err := rows.Close(); err != nil {
		return nativeMigrationLocation{}, err
	}
	for _, location := range candidates {
		if err := tx.requireStorageCapacity(ctx, domain.StorageRef{LocationID: location.ID}, required); err == nil {
			return location, nil
		} else if !errors.Is(err, ErrConflict) {
			return nativeMigrationLocation{}, err
		}
	}
	return nativeMigrationLocation{}, fmt.Errorf("capability_missing: target Host has no fresh Native storage capacity")
}

func (tx *PlatformTx) nativeMigrationNICs(ctx context.Context, generation uint64, operationID domain.OperationID,
	plans []migrationNICPlan) ([]nodeproto.NativeProvisionNIC, error) {
	result := make([]nodeproto.NativeProvisionNIC, 0, len(plans))
	for _, plan := range plans {
		nic, err := tx.runtimeNIC(ctx, plan.NICID, generation, "active", "active")
		if err != nil {
			return nil, err
		}
		nic.Bridge, nic.VLANID = plan.Bridge, nil
		if plan.VLANID.Valid {
			nic.VLANID = new(uint16(plan.VLANID.Int64))
		}
		if plan.changesAddresses() {
			replacement, err := readNICIPConfigs(ctx, tx.rw, nic.NICID, plan.DestinationNetwork, "reserved", operationID)
			if err != nil {
				return nil, err
			}
			replacement.replace(&nic)
		}
		result = append(result, nodeproto.NativeProvisionNIC(nic))
	}
	return result, nil
}

// NativeMigrationPlan reads and validates the durable coordinator fact.
func (s *Platform) NativeMigrationPlan(ctx context.Context,
	operationID domain.OperationID) (NativeMigrationPlan, error) {
	return loadNativeMigrationPlan(ctx, s.db, operationID)
}

func loadNativeMigrationPlan(ctx context.Context, queryer sqlQueryer,
	operationID domain.OperationID) (NativeMigrationPlan, error) {
	var plan NativeMigrationPlan
	var currentRaw, destinationRaw, volumesRaw, nicsRaw, mediaRaw, policyRaw, sourceRaw string
	if err := queryer.QueryRowContext(ctx, `SELECT migration.operation_id, migration.source_host_id,
		migration.destination_host_id, migration.current_generation, migration.destination_generation,
		migration.current_target_json, migration.destination_target_json, migration.volumes_json,
		migration.nics_json, migration.media_json, migration.destination_policy_json,
		migration.source_result_json, migration.source_operation_id,
		migration.destination_prepare_operation_id, migration.destination_activate_operation_id,
		migration.destination_cleanup_operation_id,
		COALESCE(migration.active_transfer_id, ''), migration.transfer_index,
		migration.destination_revision, migration.phase, migration.outcome, migration.error_code,
		source.installation_id, destination.installation_id, destination.data_plane_address
		FROM native_migrations migration
		JOIN hosts source ON source.id = migration.source_host_id
		JOIN hosts destination ON destination.id = migration.destination_host_id
		WHERE migration.operation_id = ?`, operationID).Scan(&plan.OperationID, &plan.SourceHostID,
		&plan.DestinationHostID, &plan.CurrentGeneration, &plan.DestinationGeneration,
		&currentRaw, &destinationRaw, &volumesRaw, &nicsRaw, &mediaRaw, &policyRaw, &sourceRaw,
		&plan.SourceOperationID, &plan.DestinationPrepareOperationID,
		&plan.DestinationActivateOperationID, &plan.DestinationCleanupOperationID,
		&plan.ActiveTransferID, &plan.TransferIndex,
		&plan.DestinationRevision, &plan.Phase, &plan.Outcome, &plan.ErrorCode,
		&plan.SourceInstallation, &plan.DestinationInstallation, &plan.DestinationDataAddress); err != nil {
		if errorsIsNoRows(err) {
			return NativeMigrationPlan{}, ErrNotFound
		}
		return NativeMigrationPlan{}, err
	}
	if json.Unmarshal([]byte(currentRaw), &plan.CurrentTarget) != nil ||
		json.Unmarshal([]byte(destinationRaw), &plan.DestinationTarget) != nil ||
		json.Unmarshal([]byte(volumesRaw), &plan.Volumes) != nil ||
		json.Unmarshal([]byte(nicsRaw), &plan.NICs) != nil ||
		json.Unmarshal([]byte(mediaRaw), &plan.Media) != nil {
		return NativeMigrationPlan{}, fmt.Errorf("stored Native migration plan is invalid")
	}
	for index, item := range plan.Media {
		if !validOpaqueID(item.SourceAssignmentID) || !validOpaqueID(item.DestinationAssignmentID) ||
			!validOpaqueID(item.SourceImageCopyID) || !validOpaqueID(item.DestinationImageCopyID) ||
			item.Media.Validate() != nil || index > 0 && plan.Media[index-1].Media.Slot >= item.Media.Slot {
			return NativeMigrationPlan{}, fmt.Errorf("stored Native migration media plan is invalid")
		}
	}
	if sourceRaw != "null" {
		var source nodeproto.NativeMigrationSourceResult
		if json.Unmarshal([]byte(sourceRaw), &source) != nil || source.Validate() != nil {
			return NativeMigrationPlan{}, fmt.Errorf("stored Native migration source result is invalid")
		}
		plan.SourceResult = &source
	}
	if policyRaw != "null" {
		var policy nodeproto.NICPolicySnapshot
		if json.Unmarshal([]byte(policyRaw), &policy) != nil || policy.Validate() != nil {
			return NativeMigrationPlan{}, fmt.Errorf("stored Native migration NIC policy is invalid")
		}
		plan.DestinationPolicy = &policy
	}
	return plan, nil
}

// RejectQueuedNativeMigration releases only a plan that never reached the
// source. The Operation retains the selection, resources and rejection code.
func (s *Platform) RejectQueuedNativeMigration(ctx context.Context, id domain.OperationID,
	mode domain.MigrationMode, code string) (domain.Operation, error) {
	var failed domain.Operation
	err := s.Write(ctx, func(tx *PlatformTx) error {
		var err error
		failed, err = tx.FinishOperation(ctx, id, domain.OperationStateQueued, OperationFinish{
			State: domain.OperationStateFailed, Phase: "migration_preflight_failed", ErrorCode: code,
		})
		if err != nil {
			return err
		}
		var result execResult
		switch mode {
		case domain.MigrationCold:
			// No child Operation or transfer exists for an unstarted reservation.
			result, err = tx.rw.ExecContext(ctx, `DELETE FROM native_migrations
				WHERE operation_id = ? AND phase = 'reserved'`, id)
		case domain.MigrationHybrid:
			now := databaseTime(tx.now)
			result, err = tx.rw.ExecContext(ctx, `UPDATE live_migration_sessions
				SET state = 'failed', error_code = ?, updated_at = ?, finished_at = ?
				WHERE operation_id = ? AND state = 'reserved'`, code, now, now, id)
		default:
			return ErrInvalid
		}
		if err != nil {
			return dbError(err)
		}
		if err := requireChanged(result); err != nil {
			return fmt.Errorf("%w: Native migration already started", ErrConflict)
		}
		return tx.releaseNativeMigrationTarget(ctx, id)
	})
	return failed, err
}

// StartNativeMigration durably starts the parent Operation before any Node is
// asked to stop a guest.
func (s *Platform) StartNativeMigration(ctx context.Context, operationID domain.OperationID) error {
	return s.Write(ctx, func(tx *PlatformTx) error {
		if _, err := tx.StartOperation(ctx, operationID, string(NativeMigrationSourcePreparing)); err != nil {
			return err
		}
		result, err := tx.rw.ExecContext(ctx, `UPDATE native_migrations SET
			phase = 'source_preparing', updated_at = ? WHERE operation_id = ? AND phase = 'reserved'`,
			databaseTime(tx.now), operationID)
		if err != nil {
			return dbError(err)
		}
		return requireChanged(result)
	})
}

func (s *Platform) NativeMigrationSourceRequest(ctx context.Context,
	operationID domain.OperationID) (nodeproto.NativeMigrationSourceRequest, error) {
	var request nodeproto.NativeMigrationSourceRequest
	err := s.Write(ctx, func(tx *PlatformTx) error {
		plan, err := loadNativeMigrationPlan(ctx, tx.rw, operationID)
		if err != nil {
			return err
		}
		operation, err := tx.GetOperation(ctx, operationID)
		if err != nil {
			return err
		}
		var selected domain.MigrateServerIntent
		if json.Unmarshal(operation.Input, &selected) != nil || selected.Mode != domain.MigrationCold {
			return fmt.Errorf("stored Native migration selection is invalid")
		}
		request = nodeproto.NativeMigrationSourceRequest{
			Operation: nodeproto.OperationMeta{OperationID: plan.SourceOperationID,
				BindingGeneration: plan.DestinationGeneration},
			ParentOperationID: operationID, CurrentTarget: plan.CurrentTarget,
			CurrentGeneration: plan.CurrentGeneration, ReplacementTarget: plan.DestinationTarget,
			ExpectedRevision: selected.ExpectedRevision, Volumes: plan.Volumes,
		}
		request.Media = make([]nodeproto.NativeMigrationMedia, len(plan.Media))
		for index := range plan.Media {
			request.Media[index] = plan.Media[index].Media
		}
		state, err := tx.nativeConfigState(ctx, plan.CurrentTarget.ServerID)
		if err != nil {
			return err
		}
		config := state.Committed
		if config.BindingGeneration != plan.CurrentGeneration || state.CommittedProviderRev != selected.ExpectedRevision {
			return fmt.Errorf("%w: committed Native configuration differs from migration source", ErrConflict)
		}
		request.Configuration = config.Config
		request.TPM = config.Config.Firmware.TPMModel != ""
		var observedRaw string
		if err := tx.rw.QueryRowContext(ctx, `SELECT observed_json FROM backend_inventory
			WHERE provider_id = (SELECT provider_id FROM server_bindings
			  WHERE server_id = ? AND generation = ? AND unbound_at IS NULL)
			  AND host_id = ? AND backend_kind = 'native_qemu' AND backend_ref = ?
			  AND marker_server_id = ? AND marker_generation = ? AND marker_incarnation_id = ?
			  AND classification = 'bound' AND config_revision = ?`, plan.CurrentTarget.ServerID,
			plan.CurrentGeneration, plan.SourceHostID, plan.CurrentTarget.Native.DomainUUID,
			plan.CurrentTarget.ServerID, plan.CurrentGeneration, plan.CurrentTarget.IncarnationID,
			selected.ExpectedRevision).Scan(&observedRaw); err != nil {
			if errorsIsNoRows(err) {
				return fmt.Errorf("%w: current Native Provider artifact fact is unavailable", ErrConflict)
			}
			return err
		}
		var observed domain.NativeBackendObservation
		if json.Unmarshal([]byte(observedRaw), &observed) != nil ||
			!validDigest(observed.ArtifactSetDigest) ||
			observed.ConfigurationDigest != selected.ExpectedRevision {
			return fmt.Errorf("%w: current Native Provider artifact fact is invalid", ErrConflict)
		}
		request.ExpectedArtifactSetDigest = observed.ArtifactSetDigest
		if config.Config.Firmware.Type == "uefi" {
			request.NVRAM = &nodeproto.NativeMigrationNVRAM{
				Source: nodeproto.NativeDataTransferObject{Kind: nodeproto.NativeDataTransferNVRAM,
					ObjectPath: "nvram", DomainUUID: plan.CurrentTarget.Native.DomainUUID},
				Destination: nodeproto.NativeDataTransferObject{Kind: nodeproto.NativeDataTransferNVRAM,
					ObjectPath: "nvram", DomainUUID: plan.DestinationTarget.Native.DomainUUID},
			}
		}
		digest, err := nodeproto.NativeMigrationSourceInputDigest(request)
		if err != nil {
			return fmt.Errorf("%w: %v", ErrInvalid, err)
		}
		request.Operation.InputDigest = digest
		return nil
	})
	return request, err
}

func (s *Platform) RecordNativeMigrationSource(ctx context.Context,
	operationID domain.OperationID, result nodeproto.NativeMigrationSourceResult) error {
	return s.Write(ctx, func(tx *PlatformTx) error {
		current, err := loadNativeMigrationPlan(ctx, tx.rw, operationID)
		if err != nil {
			return err
		}
		if result.Validate() != nil || result.ParentOperationID != operationID ||
			!sameNativeMigrationTarget(result.CurrentTarget, current.CurrentTarget) ||
			!sameNativeMigrationTarget(result.ReplacementTarget, current.DestinationTarget) ||
			result.CurrentGeneration != current.CurrentGeneration ||
			!sameNativeMigrationMediaPlan(current.Media, result.Media) {
			return fmt.Errorf("%w: Native migration source result differs from its plan", ErrConflict)
		}
		raw, err := json.Marshal(result)
		if err != nil {
			return err
		}
		volumesRaw, err := json.Marshal(result.Volumes)
		if err != nil {
			return err
		}
		changed, err := tx.rw.ExecContext(ctx, `UPDATE native_migrations SET
			source_result_json = ?, volumes_json = ?, phase = 'source_stopped',
			outcome = 'source_current', updated_at = ?
			WHERE operation_id = ? AND phase = 'source_preparing' AND source_result_json = 'null'::jsonb`,
			string(raw), string(volumesRaw), databaseTime(tx.now), operationID)
		if err != nil {
			return dbError(err)
		}
		if err := requireChanged(changed); err != nil {
			if current.SourceResult != nil && current.SourceResult.ConfigurationDigest == result.ConfigurationDigest {
				return nil
			}
			return fmt.Errorf("%w: Native migration source phase changed", ErrConflict)
		}
		if err := tx.RecordOperationProgress(ctx, operationID, string(NativeMigrationSourceStopped), ""); err != nil {
			return err
		}
		return tx.AppendOperationStep(ctx, operationID, "native_source_stopped", "succeeded", json.RawMessage(`{}`))
	})
}

func sameNativeMigrationMediaPlan(plan []NativeMigrationMediaPlan,
	media []nodeproto.NativeMigrationMedia) bool {
	if len(plan) != len(media) {
		return false
	}
	for index := range plan {
		if !reflect.DeepEqual(plan[index].Media, media[index]) {
			return false
		}
	}
	return true
}

func (s *Platform) AdvanceNativeMigration(ctx context.Context, operationID domain.OperationID,
	expected, next NativeMigrationPhase, outcome nodeproto.NativeMigrationOutcome) error {
	return s.Write(ctx, func(tx *PlatformTx) error {
		result, err := tx.rw.ExecContext(ctx, `UPDATE native_migrations SET phase = ?, outcome = ?,
			error_code = '', updated_at = ? WHERE operation_id = ? AND phase = ?`, next, outcome,
			databaseTime(tx.now), operationID, expected)
		if err != nil {
			return dbError(err)
		}
		changed, err := result.RowsAffected()
		if err != nil {
			return err
		}
		if changed == 0 {
			current, err := loadNativeMigrationPlan(ctx, tx.rw, operationID)
			if err != nil {
				return err
			}
			if current.Phase != next {
				return fmt.Errorf("%w: Native migration phase changed", ErrConflict)
			}
		}
		return tx.RecordOperationProgress(ctx, operationID, string(next), "")
	})
}

func (s *Platform) NativeMigrationDestinationRequest(ctx context.Context,
	operationID domain.OperationID, method nodeproto.Method) (nodeproto.NativeMigrationDestinationRequest, error) {
	var request nodeproto.NativeMigrationDestinationRequest
	err := s.Write(ctx, func(tx *PlatformTx) error {
		plan, err := loadNativeMigrationPlan(ctx, tx.rw, operationID)
		if err != nil {
			return err
		}
		if plan.SourceResult == nil {
			return fmt.Errorf("%w: Native migration source result is unavailable", ErrConflict)
		}
		childID := plan.DestinationPrepareOperationID
		if method == nodeproto.MethodNativeMigrationDestinationActivate {
			childID = plan.DestinationActivateOperationID
		} else if method != nodeproto.MethodNativeMigrationDestinationPrepare {
			return fmt.Errorf("%w: Native migration destination method is invalid", ErrInvalid)
		}
		request = nodeproto.NativeMigrationDestinationRequest{
			Operation: nodeproto.OperationMeta{OperationID: childID,
				BindingGeneration: plan.DestinationGeneration},
			Source: *plan.SourceResult, NICs: plan.NICs,
		}
		if method == nodeproto.MethodNativeMigrationDestinationActivate {
			if err := tx.rw.QueryRowContext(ctx, `SELECT EXISTS(SELECT FROM ip_assignments
				WHERE reservation_operation_id = ? AND lifecycle = 'reserved')`, operationID).Scan(&request.UpdateNetwork); err != nil {
				return err
			}
			host, hostErr := tx.GetHost(ctx, plan.DestinationHostID)
			if hostErr != nil {
				return hostErr
			}
			providerValue, providerErr := tx.GetProvider(ctx, host.ProviderID)
			if providerErr != nil {
				return providerErr
			}
			if host.InstallationID != plan.DestinationInstallation ||
				!host.Capabilities.Has(domain.CapabilityNetworkWrite) ||
				!providerValue.Capabilities.Has(domain.CapabilityNetworkWrite) {
				return fmt.Errorf("%w: Native migration destination cannot apply NIC policy", ErrConflict)
			}
			if plan.DestinationPolicy != nil {
				policy := *plan.DestinationPolicy
				if policy.HostID != plan.DestinationHostID ||
					policy.InstallationID != plan.DestinationInstallation {
					return fmt.Errorf("%w: Native migration destination NIC policy identity changed", ErrConflict)
				}
				request.NativePolicy = &policy
			} else {
				generation, policies, policyErr := tx.nativeNICPolicySnapshot(ctx,
					plan.DestinationHostID, operationID, plan.CurrentTarget.ServerID)
				if policyErr != nil {
					return fmt.Errorf("assemble Native migration destination NIC policy: %w", policyErr)
				}
				if len(policies) == 0 {
					return fmt.Errorf("%w: Native migration destination has no NIC policy", ErrConflict)
				}
				policy := nodeproto.NICPolicySnapshot{HostID: plan.DestinationHostID,
					InstallationID: plan.DestinationInstallation, Generation: generation,
					Revision: "migration_" + string(operationID), Policies: policies}
				policyRaw, marshalErr := json.Marshal(policy)
				if marshalErr != nil || len(policyRaw) > 8<<20 {
					return fmt.Errorf("encode Native migration destination NIC policy")
				}
				updated, updateErr := tx.rw.ExecContext(ctx, `UPDATE native_migrations
					SET destination_policy_json = ?, updated_at = ?
					WHERE operation_id = ? AND destination_policy_json = 'null'::jsonb`, string(policyRaw),
					databaseTime(tx.now), operationID)
				if updateErr != nil {
					return dbError(updateErr)
				}
				if changedErr := requireChanged(updated); changedErr != nil {
					return fmt.Errorf("%w: Native migration destination NIC policy changed", ErrConflict)
				}
				request.NativePolicy = &policy
			}
		}
		digest, digestErr := nodeproto.NativeMigrationDestinationInputDigest(method, request)
		if digestErr != nil {
			return digestErr
		}
		request.Operation.InputDigest = digest
		return nil
	})
	return request, err
}

func (s *Platform) RecordNativeMigrationDestination(ctx context.Context,
	operationID domain.OperationID, result nodeproto.NativeMigrationEndpointResult,
	activate bool) error {
	return s.Write(ctx, func(tx *PlatformTx) error {
		current, err := loadNativeMigrationPlan(ctx, tx.rw, operationID)
		if err != nil {
			return err
		}
		expectedPhase, nextPhase := NativeMigrationDestinationPreparing, NativeMigrationDestinationStaged
		expectedOutcome := nodeproto.NativeMigrationDestinationStaged
		if activate {
			expectedPhase, nextPhase = NativeMigrationDestinationActivating, NativeMigrationDestinationReady
		}
		if result.Validate() != nil || result.ParentOperationID != operationID ||
			!sameNativeMigrationTarget(result.Target, current.DestinationTarget) ||
			result.Generation != current.DestinationGeneration ||
			!activate && result.Outcome != expectedOutcome ||
			activate && result.Outcome != nodeproto.NativeMigrationDestinationRunning &&
				result.Outcome != nodeproto.NativeMigrationDestinationStaged ||
			activate && result.Outcome == nodeproto.NativeMigrationDestinationRunning &&
				result.Power != domain.PowerStateRunning ||
			activate && result.Outcome == nodeproto.NativeMigrationDestinationStaged &&
				result.Power != domain.PowerStateStopped {
			return fmt.Errorf("%w: Native migration destination result differs from its plan", ErrConflict)
		}
		updated, err := tx.rw.ExecContext(ctx, `UPDATE native_migrations SET phase = ?, outcome = ?,
			destination_revision = ?, updated_at = ? WHERE operation_id = ? AND phase = ?`,
			nextPhase, result.Outcome, result.ConfigurationDigest, databaseTime(tx.now), operationID, expectedPhase)
		if err != nil {
			return dbError(err)
		}
		if err := requireChanged(updated); err != nil {
			if current.Phase == nextPhase {
				return nil
			}
			return fmt.Errorf("%w: Native migration destination phase changed", ErrConflict)
		}
		return tx.RecordOperationProgress(ctx, operationID, string(nextPhase), "")
	})
}

func (s *Platform) CreateNativeMigrationTransfer(ctx context.Context,
	operationID domain.OperationID) (domain.DataTransfer, nodeproto.NativeDataTransferObject,
	nodeproto.NativeDataTransferObject, bool, error) {
	var transfer domain.DataTransfer
	var sourceObject, destinationObject nodeproto.NativeDataTransferObject
	var complete bool
	err := s.Write(ctx, func(tx *PlatformTx) error {
		plan, err := loadNativeMigrationPlan(ctx, tx.rw, operationID)
		if err != nil {
			return err
		}
		if plan.SourceResult == nil || plan.Phase != NativeMigrationDestinationStaged &&
			plan.Phase != NativeMigrationTransferring {
			return fmt.Errorf("%w: Native migration is not ready to transfer", ErrConflict)
		}
		objects := nativeMigrationTransferObjects(*plan.SourceResult)
		if plan.TransferIndex >= len(objects) {
			complete = true
			return nil
		}
		selected := objects[plan.TransferIndex]
		if plan.ActiveTransferID != "" {
			transfer, err = tx.GetDataTransfer(ctx, plan.ActiveTransferID)
			if err != nil {
				return err
			}
		} else {
			transfer, err = tx.CreateDataTransfer(ctx, operationID, domain.DataTransferColdMigration,
				domain.DataTransferEndpoint{Kind: domain.DataTransferEndpointHost, ID: strconv.FormatInt(int64(plan.SourceHostID), 10)},
				domain.DataTransferEndpoint{Kind: domain.DataTransferEndpointHost, ID: strconv.FormatInt(int64(plan.DestinationHostID), 10)},
				selected.Manifest, tx.now.Add(2*time.Hour))
			if err != nil {
				return err
			}
			if _, err := tx.rw.ExecContext(ctx, `UPDATE native_migrations SET active_transfer_id = ?,
				phase = 'transferring', updated_at = ? WHERE operation_id = ?
				AND phase = 'destination_staged' AND active_transfer_id IS NULL`, transfer.ID,
				databaseTime(tx.now), operationID); err != nil {
				return dbError(err)
			}
		}
		sourceObject, destinationObject = selected.Source, selected.Destination
		return nil
	})
	return transfer, sourceObject, destinationObject, complete, err
}

type nativeMigrationTransferObject struct {
	Manifest    domain.ObjectManifest
	Source      nodeproto.NativeDataTransferObject
	Destination nodeproto.NativeDataTransferObject
}

func nativeMigrationTransferObjects(source nodeproto.NativeMigrationSourceResult) []nativeMigrationTransferObject {
	objects := make([]nativeMigrationTransferObject, 0, len(source.Volumes)+2)
	for _, volume := range source.Volumes {
		objects = append(objects, nativeMigrationTransferObject{Manifest: volume.Manifest,
			Source: volume.Source, Destination: nodeproto.NativeDataTransferObject{
				Kind: nodeproto.NativeDataTransferVolume, Location: &volume.DestinationVolume.Location,
				ObjectPath: volume.DestinationVolume.ObjectPath}})
	}
	if source.NVRAM != nil {
		objects = append(objects, nativeMigrationTransferObject{Manifest: source.NVRAM.Manifest,
			Source: source.NVRAM.Source, Destination: source.NVRAM.Destination})
	}
	if source.TPM != nil {
		objects = append(objects, nativeMigrationTransferObject{Manifest: source.TPM.Manifest,
			Source: source.TPM.Source, Destination: source.TPM.Destination})
	}
	return objects
}

func sameNativeMigrationTarget(left, right nodeproto.ServerTarget) bool {
	return left.ServerID == right.ServerID && left.IncarnationID == right.IncarnationID &&
		left.Native != nil && right.Native != nil && left.PVE == nil && right.PVE == nil &&
		left.Native.DomainUUID == right.Native.DomainUUID
}

func (s *Platform) MarkNativeMigrationUncertain(ctx context.Context,
	operationID domain.OperationID, outcome nodeproto.NativeMigrationOutcome,
	code string) (domain.Operation, error) {
	var operation domain.Operation
	err := s.Write(ctx, func(tx *PlatformTx) error {
		if code == "" || len(code) > 128 || outcome != nodeproto.NativeMigrationSourceCurrent &&
			outcome != nodeproto.NativeMigrationDestinationStaged &&
			outcome != nodeproto.NativeMigrationDestinationRunning &&
			outcome != nodeproto.NativeMigrationUncertain {
			return fmt.Errorf("%w: Native migration uncertain fact is invalid", ErrInvalid)
		}
		current, err := tx.GetOperation(ctx, operationID)
		if err != nil {
			return err
		}
		if _, err := tx.rw.ExecContext(ctx, `UPDATE native_migrations SET phase = 'uncertain',
			outcome = ?, error_code = ?, updated_at = ? WHERE operation_id = ? AND phase <> 'succeeded'`,
			outcome, code, databaseTime(tx.now), operationID); err != nil {
			return dbError(err)
		}
		if current.State == domain.OperationStateUncertain {
			operation = current
			return nil
		}
		operation, err = tx.FinishOperation(ctx, operationID, current.State, OperationFinish{
			State: domain.OperationStateUncertain, Phase: string(NativeMigrationUncertain),
			ErrorCode: code, ErrorMessage: "Native migration requires explicit endpoint resolution",
		})
		return err
	})
	return operation, err
}

// CompleteNativeMigrationBinding accepts the destination only after a fresh
// inventory proves the exact running UUID/incarnation/generation and config.
func (s *Platform) CompleteNativeMigrationBinding(ctx context.Context,
	operationID domain.OperationID, endpoint nodeproto.NativeMigrationEndpointResult,
	inventory InventorySnapshot, artifacts *nodeproto.NativeProviderArtifactSet) (domain.ServerBinding, error) {
	var binding domain.ServerBinding
	err := s.Write(ctx, func(tx *PlatformTx) error {
		plan, err := loadNativeMigrationPlan(ctx, tx.rw, operationID)
		if err != nil {
			return err
		}
		if plan.SourceResult == nil || plan.Phase != NativeMigrationDestinationReady || endpoint.Validate() != nil ||
			(endpoint.Outcome != nodeproto.NativeMigrationDestinationRunning ||
				endpoint.Power != domain.PowerStateRunning) &&
				(endpoint.Outcome != nodeproto.NativeMigrationDestinationStaged ||
					endpoint.Power != domain.PowerStateStopped) ||
			!sameNativeMigrationTarget(endpoint.Target, plan.DestinationTarget) ||
			endpoint.Generation != plan.DestinationGeneration ||
			endpoint.ConfigurationDigest == "" || endpoint.ConfigurationDigest != plan.DestinationRevision ||
			inventory.Validate() != nil || inventory.Profile != domain.NodeProfileNativeQEMU ||
			inventory.Native == nil || inventory.CapturedAt.After(tx.now.Add(time.Minute)) {
			return fmt.Errorf("%w: Native destination proof is invalid", ErrConflict)
		}
		operation, err := tx.GetOperation(ctx, operationID)
		if err != nil {
			return err
		}
		if operation.State != domain.OperationStateRunning && operation.State != domain.OperationStateUncertain {
			return fmt.Errorf("%w: Native migration Operation is not running", ErrConflict)
		}
		intent, err := tx.getBindingIntent(ctx, operationID)
		if err != nil {
			return err
		}
		current, err := tx.CurrentBinding(ctx, plan.CurrentTarget.ServerID)
		if err != nil {
			return err
		}
		if current.Generation != plan.CurrentGeneration || current.Native == nil ||
			current.Native.DomainUUID != plan.CurrentTarget.Native.DomainUUID {
			return fmt.Errorf("%w: Native source Binding changed", ErrConflict)
		}
		if err := tx.ReconcileNativeInventorySnapshot(ctx, intent.ProviderID, plan.DestinationHostID,
			plan.DestinationInstallation, inventory.CapturedAt, *inventory.Native); err != nil {
			return err
		}
		var inventoryID, observedRaw string
		var capturedRaw time.Time
		var classification domain.BackendClassification
		if err := tx.rw.QueryRowContext(ctx, `SELECT id, observed_json, observed_at, classification
			FROM backend_inventory WHERE provider_id = ? AND host_id = ?
			  AND backend_kind = 'native_qemu' AND backend_ref = ? AND template = FALSE
			  AND marker_server_id = ? AND marker_generation = ? AND marker_incarnation_id = ?
			  AND config_revision = ?`, intent.ProviderID, plan.DestinationHostID,
			plan.DestinationTarget.Native.DomainUUID, intent.ServerID, intent.Generation,
			intent.IncarnationID, endpoint.ConfigurationDigest).Scan(&inventoryID, &observedRaw,
			&capturedRaw, &classification); err != nil {
			if errorsIsNoRows(err) {
				return fmt.Errorf("%w: exact Native destination is absent from inventory", ErrConflict)
			}
			return err
		}
		capturedAt, err := readTime(capturedRaw)
		if err != nil {
			return err
		}
		if !capturedAt.Equal(databaseTime(inventory.CapturedAt)) || classification == domain.BackendMissing {
			return fmt.Errorf("%w: Native destination inventory is stale", ErrConflict)
		}
		var observed domain.NativeBackendObservation
		if json.Unmarshal([]byte(observedRaw), &observed) != nil || observed.Power != endpoint.Power ||
			observed.Autostart ||
			observed.Marker == nil || observed.Marker.ServerID != intent.ServerID ||
			observed.Marker.Generation != intent.Generation ||
			observed.Marker.IncarnationID != intent.IncarnationID {
			return fmt.Errorf("%w: Native destination inventory marker is invalid", ErrConflict)
		}
		configuration, err := migratedNativeConfig(*plan.SourceResult, plan.NICs, artifacts)
		if err != nil || artifacts == nil || artifacts.Validate() != nil ||
			observed.ArtifactSetDigest != artifacts.Digest {
			return fmt.Errorf("%w: Native destination Provider artifact is invalid", ErrConflict)
		}
		if err := tx.CloseCurrentBinding(ctx, current.ServerID, current.Generation,
			current.IncarnationID, capturedAt); err != nil {
			return err
		}
		if _, err := tx.rw.ExecContext(ctx, `UPDATE backend_inventory SET classification = 'unclaimed'
			WHERE id = ? AND marker_server_id = ? AND marker_generation = ? AND marker_incarnation_id = ?`,
			inventoryID, intent.ServerID, intent.Generation, intent.IncarnationID); err != nil {
			return dbError(err)
		}
		bindingID, err := newID("binding")
		if err != nil {
			return err
		}
		binding, err = tx.BindServerFromInventory(ctx, BindingClaim{OperationID: operationID,
			InventoryID: inventoryID, Binding: domain.ServerBinding{ID: bindingID,
				ServerID: intent.ServerID, ProviderID: intent.ProviderID, HostID: intent.HostID,
				Generation: intent.Generation, IncarnationID: intent.IncarnationID,
				Native: &domain.NativeBindingRef{DomainUUID: intent.NativeDomainUUID}, BoundAt: capturedAt}})
		if err != nil {
			return err
		}
		if err := tx.switchNativeMigrationPlacement(ctx, intent, plan); err != nil {
			return err
		}
		if err := tx.switchNativeMigrationMedia(ctx, operationID, plan, capturedAt); err != nil {
			return err
		}
		for _, volume := range plan.SourceResult.Volumes {
			if _, err := tx.ActivateVolume(ctx, operationID, volume.DestinationVolume.VolumeID,
				volume.DestinationVolume.ObjectPath, intent.Generation); err != nil {
				return err
			}
		}
		if _, err := tx.rw.ExecContext(ctx, `UPDATE volumes SET lifecycle = 'detached', updated_at = ?
			WHERE server_id = ? AND binding_generation = ? AND lifecycle = 'active'`,
			databaseTime(tx.now), intent.ServerID, current.Generation); err != nil {
			return dbError(err)
		}
		if err := tx.bindNativeMigration(ctx, intent, binding.ID, current); err != nil {
			return err
		}
		if err := tx.recordInventoryObservation(ctx, binding, observedRaw,
			endpoint.ConfigurationDigest, capturedAt); err != nil {
			return err
		}
		if _, err := tx.appendNativeConfig(ctx, operation, intent.ServerID, intent.Generation,
			"migration", "", configuration, endpoint.ConfigurationDigest); err != nil {
			return err
		}
		if _, err := tx.storeNativeProviderArtifacts(ctx, operationID, intent.ServerID,
			intent.Generation, endpoint.ConfigurationDigest, *artifacts); err != nil {
			return err
		}
		if _, err := tx.rw.ExecContext(ctx, `UPDATE native_migrations SET phase = 'binding_switched',
			outcome = ?, updated_at = ?
			WHERE operation_id = ? AND phase = 'destination_ready'`, endpoint.Outcome,
			databaseTime(tx.now), operationID); err != nil {
			return dbError(err)
		}
		before, _ := json.Marshal(map[string]any{"host_id": current.HostID, "generation": current.Generation})
		after, _ := json.Marshal(map[string]any{"host_id": binding.HostID, "generation": binding.Generation})
		_, err = tx.appendAudit(ctx, AuditCreate{RequestID: "operation:" + string(operationID),
			Actor: operation.Actor, Action: "server.binding.migrate.native",
			Resource:    domain.ResourceRef{Kind: domain.ResourceKindServer, ID: string(intent.ServerID)},
			OperationID: operationID, ProviderID: intent.ProviderID, HostID: binding.HostID,
			ServerID: intent.ServerID, BindingGeneration: binding.Generation,
			Before: before, After: after, Result: domain.AuditSucceeded})
		return err
	})
	return binding, err
}

func migratedNativeConfig(source nodeproto.NativeMigrationSourceResult,
	nics []nodeproto.NativeProvisionNIC, artifacts *nodeproto.NativeProviderArtifactSet) (domain.NativeConfig, error) {
	config := source.Configuration.Clone()
	volumes := make(map[string]nodeproto.NativeMigrationVolume, len(source.Volumes))
	for _, volume := range source.Volumes {
		volumes[volume.SourceVolumeID] = volume
	}
	for index := range config.Disks {
		volume, exists := volumes[config.Disks[index].VolumeID]
		if !exists || volume.Role != config.Disks[index].Role ||
			volume.DeviceIndex != config.Disks[index].DeviceIndex {
			return domain.NativeConfig{}, fmt.Errorf("Native migration Volume mapping is incomplete")
		}
		config.Disks[index].VolumeID = volume.DestinationVolume.VolumeID
	}
	placements := make(map[domain.NICID]nodeproto.NativeProvisionNIC, len(nics))
	for _, nic := range nics {
		placements[nic.NICID] = nic
	}
	for index := range config.NICs {
		nic, exists := placements[config.NICs[index].NICID]
		if !exists || nic.DeviceIndex != config.NICs[index].DeviceIndex || nic.MAC != config.NICs[index].MAC {
			return domain.NativeConfig{}, fmt.Errorf("Native migration NIC mapping is incomplete")
		}
		config.NICs[index].Bridge = nic.Bridge
		config.NICs[index].VLANID = cloneVLANID(nic.VLANID)
	}
	media := make(map[string]nodeproto.NativeMigrationMedia, len(source.Media))
	for _, item := range source.Media {
		media[item.SourceAttachment.Device] = item
	}
	for index := range config.Media {
		item, exists := media[config.Media[index].Device]
		if !exists || !reflect.DeepEqual(config.Media[index], item.SourceAttachment) {
			return domain.NativeConfig{}, fmt.Errorf("Native migration media mapping is incomplete")
		}
		config.Media[index] = item.DestinationAttachment
	}
	if artifacts == nil || artifacts.Validate() != nil {
		return domain.NativeConfig{}, fmt.Errorf("Native migration Provider artifact is absent")
	}
	if config.Unknown != nil {
		config.Unknown.ArtifactSetDigest = artifacts.Digest
	}
	if config.Validate() != nil {
		return domain.NativeConfig{}, fmt.Errorf("migrated Native configuration is invalid")
	}
	return config, nil
}

func (tx *PlatformTx) switchNativeMigrationMedia(ctx context.Context, operationID domain.OperationID,
	plan NativeMigrationPlan, mountedAt time.Time) error {
	when := databaseTime(mountedAt)
	for _, item := range plan.Media {
		changed, err := tx.rw.ExecContext(ctx, `UPDATE server_media_assignments SET
			state = 'ejecting', eject_operation_id = ?, updated_at = ?
			WHERE id = ? AND server_id = ? AND binding_generation = ?
			  AND image_copy_id = ? AND slot = ? AND state = 'mounted'`, operationID, when,
			item.SourceAssignmentID, plan.CurrentTarget.ServerID, plan.CurrentGeneration,
			item.SourceImageCopyID, item.Media.Slot)
		if err != nil {
			return dbError(err)
		}
		if err := requireChanged(changed); err != nil {
			return fmt.Errorf("%w: Native source media assignment changed", ErrConflict)
		}
		changed, err = tx.rw.ExecContext(ctx, `UPDATE server_media_assignments SET
			state = 'ejected', ejected_at = ?, updated_at = ?
			WHERE id = ? AND state = 'ejecting' AND eject_operation_id = ?`, when, when,
			item.SourceAssignmentID, operationID)
		if err != nil {
			return dbError(err)
		}
		if err := requireChanged(changed); err != nil {
			return fmt.Errorf("%w: Native source media assignment cannot close", ErrConflict)
		}
		inserted, err := tx.rw.ExecContext(ctx, `INSERT INTO server_media_assignments (
			id, server_id, binding_generation, slot, image_copy_id, state,
			mount_operation_id, created_at, updated_at, mounted_at
		) SELECT ?, ?, ?, ?, copy.id, 'mounted', ?, ?, ?, ?
		  FROM image_copies copy WHERE copy.id = ? AND copy.state = 'ready'
		    AND copy.backend_kind = 'native_media'`, item.DestinationAssignmentID,
			plan.CurrentTarget.ServerID, plan.DestinationGeneration, item.Media.Slot,
			operationID, when, when, when, item.DestinationImageCopyID)
		if err != nil {
			return dbError(err)
		}
		if err := requireChanged(inserted); err != nil {
			return fmt.Errorf("%w: Native destination media copy changed", ErrConflict)
		}
	}
	return nil
}

func cloneVLANID(value *uint16) *uint16 {
	if value == nil {
		return nil
	}
	clone := *value
	return &clone
}

// A move within one provider continues to use the same UUID allocation.
func (tx *PlatformTx) releaseMigrationSourceAllocation(ctx context.Context, source domain.ServerBinding, target domain.HostID) error {
	var provider domain.ProviderID
	if err := tx.rw.QueryRowContext(ctx, "SELECT provider_id FROM hosts WHERE id = ?", target).Scan(&provider); err != nil {
		return err
	}
	if provider == source.ProviderID {
		return nil
	}
	return tx.releaseBackendAllocation(ctx, source)
}

func (tx *PlatformTx) bindNativeMigration(ctx context.Context, intent domain.BindingIntent, bindingID string, current domain.ServerBinding) error {
	if intent.ProviderID == current.ProviderID {
		return tx.bindReinstallIntent(ctx, intent, bindingID, current)
	}
	return tx.bindIntentAndAllocation(ctx, intent, bindingID, ProvisioningCompletion{})
}

func (tx *PlatformTx) switchNativeMigrationPlacement(ctx context.Context,
	intent domain.BindingIntent, plan NativeMigrationPlan) error {
	operationID := intent.OperationID
	now := databaseTime(tx.now)
	result, err := tx.rw.ExecContext(ctx, `UPDATE resource_reservations SET state = 'released',
		updated_at = ?, released_at = ? WHERE server_id = ? AND host_id = ?
		AND operation_id <> ? AND state IN ('allocated', 'uncertain')`, now, now,
		plan.CurrentTarget.ServerID, plan.SourceHostID, operationID)
	if err != nil {
		return dbError(err)
	}
	if err := requireChanged(result); err != nil {
		return fmt.Errorf("%w: Native source compute allocation is unavailable", ErrConflict)
	}
	result, err = tx.rw.ExecContext(ctx, `UPDATE resource_reservations SET state = 'allocated',
		updated_at = ? WHERE operation_id = ? AND server_id = ? AND host_id = ?
		AND state IN ('reserved', 'uncertain')`, now, operationID, plan.CurrentTarget.ServerID,
		plan.DestinationHostID)
	if err != nil {
		return dbError(err)
	}
	if err := requireChanged(result); err != nil {
		return fmt.Errorf("%w: Native destination compute reservation is unavailable", ErrConflict)
	}
	if err := tx.switchPlacementNetworks(ctx, intent, nil); err != nil {
		return err
	}
	nicCount := int64(len(plan.NICs))
	oldPlacements, err := tx.rw.ExecContext(ctx, `UPDATE nic_placements SET state = 'released',
		released_at = ? WHERE nic_id IN (SELECT id FROM server_nics WHERE server_id = ?
		AND lifecycle = 'active') AND binding_generation = ? AND host_id = ?
		AND state IN ('active', 'uncertain')`, now, plan.CurrentTarget.ServerID,
		plan.CurrentGeneration, plan.SourceHostID)
	if err != nil {
		return dbError(err)
	}
	changed, err := oldPlacements.RowsAffected()
	if err != nil {
		return err
	}
	if changed != nicCount {
		return fmt.Errorf("%w: Native source NIC placements are incomplete", ErrConflict)
	}
	newPlacements, err := tx.rw.ExecContext(ctx, `UPDATE nic_placements SET state = 'active',
		activated_at = ? WHERE nic_id IN (SELECT id FROM server_nics WHERE server_id = ?
		AND lifecycle = 'active') AND binding_generation = ? AND host_id = ?
		AND operation_id = ? AND state IN ('reserved', 'uncertain')`, now,
		plan.CurrentTarget.ServerID, plan.DestinationGeneration, plan.DestinationHostID, operationID)
	if err != nil {
		return dbError(err)
	}
	changed, err = newPlacements.RowsAffected()
	if err != nil {
		return err
	}
	if changed != nicCount {
		return fmt.Errorf("%w: Native destination NIC placements are incomplete", ErrConflict)
	}
	return nil
}

// RetainNativeMigrationSource completes placement while keeping the stopped
// source endpoint unavailable until a separate human cleanup Operation.
func (s *Platform) RetainNativeMigrationSource(ctx context.Context,
	operationID domain.OperationID) (domain.Operation, error) {
	var operation domain.Operation
	err := s.Write(ctx, func(tx *PlatformTx) error {
		plan, err := loadNativeMigrationPlan(ctx, tx.rw, operationID)
		if err != nil {
			return err
		}
		if plan.Phase != NativeMigrationBindingSwitched ||
			(plan.Outcome != nodeproto.NativeMigrationDestinationRunning &&
				plan.Outcome != nodeproto.NativeMigrationDestinationStaged) {
			return fmt.Errorf("%w: Native migration source cannot be retained", ErrConflict)
		}
		source, err := bindingGeneration(ctx, tx.rw, plan.CurrentTarget.ServerID,
			plan.CurrentGeneration)
		if err != nil {
			return err
		}
		destination, err := tx.CurrentBinding(ctx, plan.CurrentTarget.ServerID)
		if err != nil {
			return err
		}
		if source.UnboundAt == nil || source.HostID != plan.SourceHostID ||
			destination.Generation != plan.DestinationGeneration ||
			destination.HostID != plan.DestinationHostID {
			return fmt.Errorf("%w: Native migration placement is incomplete", ErrConflict)
		}
		autoStart := domain.MigrationAutoStartFailed
		if plan.Outcome == nodeproto.NativeMigrationDestinationRunning {
			autoStart = domain.MigrationAutoStartSucceeded
		}
		if err := tx.retainMigrationSource(ctx, domain.MigrationRetention{
			MigrationOperationID: operationID, ServerID: plan.CurrentTarget.ServerID,
			Kind: domain.MigrationRetentionNative, SourceHostID: source.HostID,
			AutoStart: autoStart,
		}); err != nil {
			return err
		}
		result, err := tx.rw.ExecContext(ctx, `UPDATE native_migrations SET
			phase = 'source_retained', updated_at = ?
			WHERE operation_id = ? AND phase = 'binding_switched'`, databaseTime(tx.now), operationID)
		if err != nil {
			return dbError(err)
		}
		if err := requireChanged(result); err != nil {
			return fmt.Errorf("%w: Native migration retention phase changed", ErrConflict)
		}
		current, err := tx.GetOperation(ctx, operationID)
		if err != nil {
			return err
		}
		operation, err = tx.FinishOperation(ctx, operationID, current.State, OperationFinish{
			State: domain.OperationStateSucceeded, Phase: string(NativeMigrationSourceRetained)})
		return err
	})
	return operation, err
}

// NativeMigrationRetentionCleanupRequest binds source deletion to the human
// cleanup Operation rather than the completed migration Operation.
func (s *Platform) NativeMigrationRetentionCleanupRequest(ctx context.Context,
	cleanupID domain.OperationID) (nodeproto.NativeMigrationCleanupRequest, error) {
	retention, err := s.MigrationRetentionForCleanup(ctx, cleanupID)
	if err != nil {
		return nodeproto.NativeMigrationCleanupRequest{}, err
	}
	plan, err := s.NativeMigrationPlan(ctx, retention.MigrationOperationID)
	if err != nil {
		return nodeproto.NativeMigrationCleanupRequest{}, err
	}
	if retention.Kind != domain.MigrationRetentionNative ||
		retention.State != domain.MigrationSourceCleaning || plan.SourceResult == nil ||
		plan.Phase != NativeMigrationSourceRetained {
		return nodeproto.NativeMigrationCleanupRequest{},
			fmt.Errorf("%w: retained Native source cleanup is unavailable", ErrConflict)
	}
	request := nodeproto.NativeMigrationCleanupRequest{
		Operation: nodeproto.OperationMeta{OperationID: cleanupID,
			BindingGeneration: plan.CurrentGeneration},
		ParentOperationID: plan.OperationID, Role: nodeproto.DataTransferSource,
		Target: plan.CurrentTarget, Generation: plan.CurrentGeneration,
		ExpectedRevision: plan.SourceResult.ConfigurationDigest,
		Volumes:          plan.SourceResult.Volumes,
	}
	if plan.SourceResult.NVRAM != nil {
		value := plan.SourceResult.NVRAM.Source
		request.NVRAM = &value
	}
	if plan.SourceResult.TPM != nil {
		value := plan.SourceResult.TPM.Source
		request.TPM = &value
	}
	digest, err := nodeproto.NativeMigrationCleanupInputDigest(request)
	if err != nil {
		return nodeproto.NativeMigrationCleanupRequest{}, err
	}
	request.Operation.InputDigest = digest
	return request, nil
}

// CompleteNativeMigrationRetention releases platform source resources only
// after the Node proves the exact retained endpoint is absent.
func (s *Platform) CompleteNativeMigrationRetention(ctx context.Context,
	cleanupID domain.OperationID, result nodeproto.NativeMigrationEndpointResult) (domain.Operation, error) {
	var operation domain.Operation
	err := s.Write(ctx, func(tx *PlatformTx) error {
		retention, err := migrationRetentionForCleanup(ctx, tx.rw, cleanupID)
		if err != nil {
			return err
		}
		plan, err := loadNativeMigrationPlan(ctx, tx.rw, retention.MigrationOperationID)
		if err != nil {
			return err
		}
		if retention.Kind != domain.MigrationRetentionNative ||
			retention.State != domain.MigrationSourceCleaning ||
			plan.Phase != NativeMigrationSourceRetained || result.Validate() != nil ||
			!result.Removed || result.ParentOperationID != plan.OperationID ||
			!sameNativeMigrationTarget(result.Target, plan.CurrentTarget) ||
			result.Generation != plan.CurrentGeneration {
			return fmt.Errorf("%w: retained Native source cleanup result is invalid", ErrConflict)
		}
		source, err := bindingGeneration(ctx, tx.rw, plan.CurrentTarget.ServerID,
			plan.CurrentGeneration)
		if err != nil {
			return err
		}
		if source.UnboundAt == nil || source.HostID != plan.SourceHostID ||
			source.Native == nil || source.Native.DomainUUID != plan.CurrentTarget.Native.DomainUUID ||
			source.IncarnationID != plan.CurrentTarget.IncarnationID {
			return fmt.Errorf("%w: retained Native source Binding is invalid", ErrConflict)
		}
		if err := tx.releaseMigrationSourceAllocation(ctx, source, plan.DestinationHostID); err != nil {
			return err
		}
		now := databaseTime(tx.now)
		if _, err := tx.rw.ExecContext(ctx, `UPDATE volumes SET lifecycle = 'deleted',
			deleted_at = ?, updated_at = ? WHERE server_id = ? AND binding_generation = ?
			AND lifecycle = 'detached'`, now, now, plan.CurrentTarget.ServerID,
			plan.CurrentGeneration); err != nil {
			return dbError(err)
		}
		updated, err := tx.rw.ExecContext(ctx, `UPDATE native_migrations SET phase = 'succeeded',
			error_code = '', updated_at = ? WHERE operation_id = ? AND phase = 'source_retained'`,
			now, plan.OperationID)
		if err != nil {
			return dbError(err)
		}
		if err := requireChanged(updated); err != nil {
			return fmt.Errorf("%w: retained Native migration completion changed", ErrConflict)
		}
		operation, err = tx.finishMigrationRetention(ctx, retention, cleanupID)
		return err
	})
	return operation, err
}

func (s *Platform) CompleteNativeMigrationTransfer(ctx context.Context,
	operationID domain.OperationID, id domain.DataTransferID) error {
	return s.Write(ctx, func(tx *PlatformTx) error {
		transfer, err := tx.GetDataTransfer(ctx, id)
		if err != nil {
			return err
		}
		if transfer.OperationID != operationID || transfer.State != domain.DataTransferStateSucceeded {
			return fmt.Errorf("%w: Native migration transfer is not complete", ErrConflict)
		}
		result, err := tx.rw.ExecContext(ctx, `UPDATE native_migrations SET active_transfer_id = NULL,
			transfer_index = transfer_index + 1, phase = 'destination_staged', updated_at = ?
			WHERE operation_id = ? AND active_transfer_id = ? AND phase = 'transferring'`,
			databaseTime(tx.now), operationID, id)
		if err != nil {
			return dbError(err)
		}
		if err := requireChanged(result); err != nil {
			return fmt.Errorf("%w: Native migration transfer phase changed", ErrConflict)
		}
		return nil
	})
}
