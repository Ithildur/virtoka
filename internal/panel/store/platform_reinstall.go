package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"time"
	"unicode/utf8"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/nodeproto"
)

// ReinstallIntentResult is the durable replacement intent created before the
// current backend is touched.
type ReinstallIntentResult struct {
	Operation domain.Operation `json:"operation"`
	Reused    bool             `json:"reused"`
}

// ReinstallOptions carries the initial password and authorization to start after replacing the disks.
type ReinstallOptions struct {
	Password []byte
	Start    bool
}

// ReinstallCompletionResult preserves the platform Server while replacing
// only its current backend Binding and operation-owned runtime resources.
type ReinstallCompletionResult struct {
	Operation domain.Operation     `json:"operation"`
	Server    domain.Server        `json:"server"`
	Binding   domain.ServerBinding `json:"binding"`
	Reused    bool                 `json:"reused"`
}

type reinstallOperationInput struct {
	domain.ReinstallServerIntent
	Delivery          *domain.ProvisioningProfileSpec `json:"delivery,omitempty"`
	InitialCredential *struct {
		Username string `json:"username"`
	} `json:"initial_credential,omitempty"`
	SSHAccess *domain.GuestSSHAccess `json:"ssh_access,omitzero"`
	Start     bool                   `json:"start,omitzero"`
}

type nativeReinstallCurrent struct {
	State          domain.NativeConfigState
	Resources      domain.ResourceLimits
	SystemID       string
	SystemLocation domain.StorageLocationID
	SystemSize     domain.Bytes
	SystemFormat   string
	CloudInitID    string
	Data           []nativeReinstallDataCurrent
}

type nativeReinstallDataCurrent struct {
	ID          string
	LocationID  domain.StorageLocationID
	DeviceIndex uint8
	Size        domain.Bytes
	Format      string
	QoS         domain.BlockIOPolicy
	Lifecycle   domain.VolumeLifecycle
}

type pveReinstallDiskCurrent struct {
	ID             string
	Storage        domain.StorageRef
	StorageBackend string
	ObjectID       string
	DeviceIndex    uint8
	Size           domain.Bytes
	Lifecycle      domain.VolumeLifecycle
}

type pveReinstallCurrent struct {
	Resources domain.ResourceLimits
	System    pveReinstallDiskCurrent
	Data      []pveReinstallDiskCurrent
}

func readPVEReinstallCurrent(ctx context.Context, reader sqlReader,
	serverID domain.ServerID, generation uint64) (pveReinstallCurrent, error) {
	var current pveReinstallCurrent
	var memoryRaw, storageRaw databaseBytes
	if err := reader.QueryRowContext(ctx, `SELECT vcpus, nics, memory_bytes, storage_bytes
		FROM resource_reservations WHERE server_id = ? AND state IN ('allocated', 'uncertain')
		ORDER BY created_at DESC LIMIT 1`, serverID).Scan(&current.Resources.VCPUs,
		&current.Resources.NICs, &memoryRaw, &storageRaw); err != nil {
		if errorsIsNoRows(err) {
			return pveReinstallCurrent{}, fmt.Errorf("%w: current PVE resource allocation is unavailable", ErrConflict)
		}
		return pveReinstallCurrent{}, err
	}
	var err error
	current.Resources.MemoryBytes, err = readDBBytes(memoryRaw)
	if err != nil {
		return pveReinstallCurrent{}, err
	}
	current.Resources.StorageBytes, err = readDBBytes(storageRaw)
	if err != nil || current.Resources.VCPUs == 0 || current.Resources.NICs == 0 ||
		current.Resources.MemoryBytes == 0 || current.Resources.StorageBytes == 0 {
		return pveReinstallCurrent{}, fmt.Errorf("%w: current PVE resource allocation is invalid", ErrConflict)
	}
	rows, err := reader.QueryContext(ctx, `SELECT volume.id, volume.role, volume.device_index,
		volume.size_bytes, volume.backend_object_id, volume.lifecycle, pool.id, pool.backend_identity
		FROM volumes volume JOIN storage_pools pool ON pool.id = volume.storage_pool_id
		WHERE volume.server_id = ? AND volume.binding_generation = ?
		  AND volume.role IN ('system', 'data') AND volume.lifecycle IN ('active', 'detached')
		ORDER BY volume.role DESC, volume.device_index, volume.id`, serverID, generation)
	if err != nil {
		return pveReinstallCurrent{}, err
	}
	defer rows.Close()
	for rows.Next() {
		var disk pveReinstallDiskCurrent
		var role string
		var sizeRaw databaseBytes
		var poolID domain.StoragePoolID
		if err := rows.Scan(&disk.ID, &role, &disk.DeviceIndex, &sizeRaw, &disk.ObjectID,
			&disk.Lifecycle, &poolID, &disk.StorageBackend); err != nil {
			return pveReinstallCurrent{}, err
		}
		disk.Size, err = readDBBytes(sizeRaw)
		if err != nil || disk.ID == "" || disk.ObjectID == "" || disk.StorageBackend == "" || disk.Size == 0 {
			return pveReinstallCurrent{}, fmt.Errorf("%w: current PVE Volume is invalid", ErrConflict)
		}
		disk.Storage = domain.StorageRef{PoolID: poolID}
		switch role {
		case "system":
			if current.System.ID != "" || disk.Lifecycle != domain.VolumeLifecycleActive || disk.DeviceIndex != 0 {
				return pveReinstallCurrent{}, fmt.Errorf("%w: current PVE system Volume is ambiguous", ErrConflict)
			}
			current.System = disk
		case "data":
			current.Data = append(current.Data, disk)
		}
	}
	if err := rows.Err(); err != nil {
		return pveReinstallCurrent{}, err
	}
	if current.System.ID == "" {
		return pveReinstallCurrent{}, fmt.Errorf("%w: current PVE system Volume is unavailable", ErrConflict)
	}
	return current, nil
}

func readNativeReinstallCurrent(ctx context.Context, reader sqlReader,
	serverID domain.ServerID, generation uint64) (nativeReinstallCurrent, error) {
	state, err := readNativeConfigState(ctx, reader, serverID)
	if err != nil {
		return nativeReinstallCurrent{}, err
	}
	if state.Committed.BindingGeneration != generation ||
		!state.Committed.Config.CanReplaceDefinition() {
		return nativeReinstallCurrent{}, fmt.Errorf("%w: current Native configuration cannot be reinstalled", ErrConflict)
	}
	// Reinstall consumes saved hardware first; assess the resulting optical slots.
	var mounting bool
	if err := reader.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM native_hardware_changes WHERE server_id = ?
		AND superseded_at IS NULL AND applied_at IS NULL AND COALESCE(target_json #>> '{media,image_revision_id}', '') <> '')`, serverID).Scan(&mounting); err != nil {
		return nativeReinstallCurrent{}, err
	}
	if mounting {
		return nativeReinstallCurrent{}, fmt.Errorf("%w: discard the saved ISO mount before reinstall", ErrConflict)
	}
	for _, media := range state.Committed.Config.Media {
		var slot uint8
		for ; slot < 4; slot++ {
			device, _ := domain.NativeDiskTarget("sata", slot+1)
			if device == media.Device {
				break
			}
		}
		if slot == 4 {
			return nativeReinstallCurrent{}, fmt.Errorf("%w: current Native media is not managed by the platform", ErrConflict)
		}
		var ejecting bool
		if err := reader.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM native_hardware_changes WHERE server_id = ?
			AND change_key = ? AND target_json -> 'media' IS NOT NULL
			AND COALESCE(target_json #>> '{media,image_revision_id}', '') = ''
			AND superseded_at IS NULL AND applied_at IS NULL)`, serverID, fmt.Sprintf("media/%d", slot)).Scan(&ejecting); err != nil {
			return nativeReinstallCurrent{}, err
		}
		if !ejecting {
			return nativeReinstallCurrent{}, fmt.Errorf("%w: eject CD/DVD media before reinstall", ErrConflict)
		}
	}
	current := nativeReinstallCurrent{State: state, Resources: domain.ResourceLimits{
		VCPUs:       state.Committed.Config.Resources.VCPUs,
		MemoryBytes: state.Committed.Config.Resources.MemoryMaximumBytes,
		NICs:        uint16(len(state.Committed.Config.NICs)),
	}}
	rows, err := reader.QueryContext(ctx, `SELECT id, role, format, size_bytes,
		COALESCE(storage_location_id, ''), device_index, lifecycle FROM volumes
		WHERE server_id = ? AND binding_generation = ? AND lifecycle IN ('active', 'detached')
		ORDER BY role, device_index, id`, serverID, generation)
	if err != nil {
		return nativeReinstallCurrent{}, err
	}
	defer rows.Close()
	for rows.Next() {
		var id, role, format string
		var locationID domain.StorageLocationID
		var lifecycle domain.VolumeLifecycle
		var deviceIndex uint8
		var rawSize databaseBytes
		if err := rows.Scan(&id, &role, &format, &rawSize, &locationID, &deviceIndex, &lifecycle); err != nil {
			return nativeReinstallCurrent{}, err
		}
		size, err := readDBBytes(rawSize)
		if err != nil {
			return nativeReinstallCurrent{}, err
		}
		switch role {
		case "system":
			if current.SystemID != "" || lifecycle != domain.VolumeLifecycleActive {
				return nativeReinstallCurrent{}, fmt.Errorf("%w: current Native system Volume is ambiguous", ErrConflict)
			}
			current.SystemID, current.SystemSize, current.SystemFormat = id, size, format
			current.SystemLocation = domain.StorageLocationID(locationID)
		case "cloud_init":
			if current.CloudInitID != "" || lifecycle != domain.VolumeLifecycleActive {
				return nativeReinstallCurrent{}, fmt.Errorf("%w: current Native cloud-init Volume is ambiguous", ErrConflict)
			}
			current.CloudInitID = id
		case "data":
			var qos domain.BlockIOPolicy
			for _, disk := range state.Committed.Config.Disks {
				if disk.Role == "data" && disk.VolumeID == id {
					qos = disk.QoS
					break
				}
			}
			if locationID == "" || deviceIndex == 0 || qos.Validate() != nil {
				return nativeReinstallCurrent{}, fmt.Errorf("%w: current Native data Volume is invalid", ErrConflict)
			}
			current.Data = append(current.Data, nativeReinstallDataCurrent{ID: id,
				LocationID: locationID, DeviceIndex: deviceIndex, Size: size, Format: format,
				QoS: qos, Lifecycle: lifecycle})
		default:
			return nativeReinstallCurrent{}, fmt.Errorf("%w: current Native Volume role is invalid", ErrConflict)
		}
		if role != "cloud_init" {
			if ^uint64(0)-uint64(current.Resources.StorageBytes) < uint64(size) {
				return nativeReinstallCurrent{}, fmt.Errorf("stored Native storage allocation overflow")
			}
			current.Resources.StorageBytes += size
		}
	}
	if err := rows.Err(); err != nil {
		return nativeReinstallCurrent{}, err
	}
	if current.SystemID == "" ||
		(current.SystemFormat != "qcow2" && current.SystemFormat != "raw") ||
		current.Resources.VCPUs == 0 || current.Resources.MemoryBytes == 0 ||
		current.Resources.StorageBytes == 0 || current.Resources.NICs == 0 {
		return nativeReinstallCurrent{}, fmt.Errorf("%w: current Native resource allocation is incomplete", ErrConflict)
	}
	return current, nil
}

type reinstallEligibility struct {
	Kind         domain.ServerKind
	ProviderKind domain.ProviderKind
	ProviderID   domain.ProviderID
	HostID       domain.HostID
	Generation   uint64
	PlanID       domain.PlanRevisionID
	Plan         domain.PlanSpec
	OwnerID      domain.UserID
	PVE          *pveReinstallCurrent
	Native       *nativeReinstallCurrent
}

type reinstallTarget struct {
	Copy      provisionImageCopy
	Resources domain.ResourceLimits
}

type reinstallDataReservation struct {
	volumeReservation
	storage    domain.StorageRef
	format     string
	replacedID string
}

func readReinstallEligibility(ctx context.Context, reader sqlReadWriter, now time.Time,
	serverID domain.ServerID) (reinstallEligibility, error) {
	var eligibility reinstallEligibility
	var rawPlan string
	at := databaseTime(now)
	err := reader.QueryRowContext(ctx, `SELECT server.kind, provider.kind,
		binding.provider_id, binding.host_id, binding.generation,
		entitlement.plan_revision_id, revision.spec_json, assignment.owner_id
		FROM servers server
		JOIN server_bindings binding ON binding.server_id = server.id AND binding.unbound_at IS NULL
		JOIN providers provider ON provider.id = binding.provider_id AND provider.state = 'active'
		JOIN hosts host ON host.id = binding.host_id AND host.provider_id = binding.provider_id
		  AND host.lifecycle = 'enrolled' AND host.maintenance = FALSE AND host.installation_id <> ''
		JOIN server_entitlements entitlement ON entitlement.server_id = server.id
		  AND entitlement.effective_from <= ?
		  AND (entitlement.effective_until IS NULL OR entitlement.effective_until > ?)
		JOIN plan_revisions revision ON revision.id = entitlement.plan_revision_id
		JOIN server_assignments assignment ON assignment.server_id = server.id
		  AND assignment.effective_from <= ?
		  AND (assignment.effective_until IS NULL OR assignment.effective_until > ?)
		WHERE server.id = ? AND server.lifecycle = 'active'
		  AND 'server.reinstall' = ANY(provider.capabilities)
		  AND 'server.reinstall' = ANY(host.capabilities)`,
		at, at, at, at, serverID).Scan(&eligibility.Kind, &eligibility.ProviderKind,
		&eligibility.ProviderID, &eligibility.HostID, &eligibility.Generation,
		&eligibility.PlanID, &rawPlan, &eligibility.OwnerID)
	if err != nil {
		if errorsIsNoRows(err) {
			return reinstallEligibility{}, fmt.Errorf("%w: current Server is not eligible for reinstall", ErrConflict)
		}
		return reinstallEligibility{}, err
	}
	if eligibility.Generation == 0 || eligibility.ProviderKind != eligibility.Kind.ProviderKind() ||
		json.Unmarshal([]byte(rawPlan), &eligibility.Plan) != nil || eligibility.Plan.Validate() != nil {
		return reinstallEligibility{}, fmt.Errorf("%w: current reinstall contract is invalid", ErrConflict)
	}
	withinNetwork, err := serverWithinPlanNetwork(ctx, reader, serverID, eligibility.Plan)
	if err != nil {
		return reinstallEligibility{}, err
	}
	if !withinNetwork {
		return reinstallEligibility{}, fmt.Errorf("%w: current Server network assignments differ from the current Plan", ErrConflict)
	}
	switch eligibility.Kind {
	case domain.ServerKindPVEQEMU:
		current, err := readPVEReinstallCurrent(ctx, reader, serverID, eligibility.Generation)
		if err != nil {
			return reinstallEligibility{}, err
		}
		eligibility.PVE = &current
	case domain.ServerKindPVELXC:
		return reinstallEligibility{}, fmt.Errorf("%w: PVE LXC root-only reinstall is unavailable", ErrConflict)
	case domain.ServerKindNativeQEMU:
		current, err := readNativeReinstallCurrent(ctx, reader, serverID, eligibility.Generation)
		if err != nil {
			return reinstallEligibility{}, err
		}
		eligibility.Native = &current
	}
	return eligibility, nil
}

func (eligibility reinstallEligibility) replacementTarget(ctx context.Context, reader sqlReadWriter,
	spec domain.ProvisioningProfileSpec, machines []domain.NativeMachineCapability) (reinstallTarget, error) {
	copy, err := provisioningImageOnHost(ctx, reader, domain.ProvisionServerIntent{
		ProviderID: eligibility.ProviderID, HostID: eligibility.HostID,
	}, spec)
	if err != nil {
		return reinstallTarget{}, err
	}
	return eligibility.checkReplacement(spec, machines, copy)
}

func (eligibility reinstallEligibility) checkReplacement(spec domain.ProvisioningProfileSpec, machines []domain.NativeMachineCapability, copy provisionImageCopy) (reinstallTarget, error) {
	if !validReinstallDelivery(spec) || spec.Server.Kind != eligibility.Kind ||
		spec.ProviderKind != eligibility.ProviderKind {
		return reinstallTarget{}, fmt.Errorf("%w: replacement image delivery does not match the current Server", ErrConflict)
	}
	imageContract := copy.Guest
	if eligibility.Native != nil {
		if !eligibility.Native.State.Committed.Config.Firmware.CanRetainTPM(imageContract.Firmware) {
			return reinstallTarget{}, fmt.Errorf("%w: replacement image cannot retain the existing TPM", ErrConflict)
		}
		if err := validateInstallationGuest(spec.Server, machines, imageContract); err != nil {
			return reinstallTarget{}, err
		}
	} else if !imageContract.GuestAgent {
		return reinstallTarget{}, fmt.Errorf("%w: QEMU reinstall requires a verified Guest Agent", ErrConflict)
	}
	var resources domain.ResourceLimits
	withinQoS := spec.WithinQoS(eligibility.Plan.QoS)
	if eligibility.PVE != nil {
		resources = eligibility.PVE.Resources
	} else if eligibility.Native != nil {
		resources = eligibility.Native.Resources
		resources.VCPUs, resources.MemoryBytes = spec.Server.NativeQEMU.QEMU.VCPUs, spec.Server.NativeQEMU.QEMU.MemoryBytes
	}
	if !eligibility.Plan.Resources.Contains(resources) || !withinQoS {
		return reinstallTarget{}, fmt.Errorf("%w: current Plan does not contain the replacement resources", ErrConflict)
	}
	return reinstallTarget{Copy: copy, Resources: resources}, nil
}

// VerifyPVEReinstallCurrent rejects a stale confirmation before the Meter
// boundary or destructive Node request. External migration and VMID changes
// are explicit conflicts.
func (s *Platform) VerifyPVEReinstallCurrent(ctx context.Context, operationID domain.OperationID,
	hostID domain.HostID, located nodeproto.PVEBackendLocateResponse) error {
	operation, err := s.GetOperation(ctx, operationID)
	if err != nil {
		return err
	}
	if operation.Type != domain.OperationTypeServerReinstall || operation.State != domain.OperationStateQueued ||
		located.Validate() != nil || !located.Exists || located.Backend == nil ||
		located.CapturedAt.Before(operation.CreatedAt.Add(-time.Minute)) ||
		located.CapturedAt.After(time.Now().UTC().Add(time.Minute)) {
		return fmt.Errorf("%w: current PVE backend cannot be proven for reinstall", ErrConflict)
	}
	serverID, err := singleServerResource(operation.Resources)
	if err != nil {
		return err
	}
	binding, err := s.CurrentBinding(ctx, serverID)
	if err != nil {
		return err
	}
	var nodeName string
	if err := s.db.QueryRowContext(ctx, `SELECT pve_node_name FROM hosts
		WHERE id = ? AND provider_id = ?`, hostID, binding.ProviderID).Scan(&nodeName); err != nil {
		if errorsIsNoRows(err) {
			return fmt.Errorf("%w: PVE Host topology is unavailable", ErrConflict)
		}
		return err
	}
	if binding.PVE == nil || binding.HostID != hostID || binding.Generation == ^uint64(0) ||
		binding.Generation+1 != operation.BindingGeneration || located.NodeName != nodeName ||
		located.Request.GuestType != binding.PVE.GuestType || located.Request.VMID != binding.PVE.VMID {
		return fmt.Errorf("config_changed: current PVE backend changed after reinstall confirmation")
	}
	return nil
}

// PrepareReinstallDispatch fixes both backend incarnations into the only
// typed Node request allowed to perform a reinstall.
func (s *Platform) PrepareReinstallDispatch(ctx context.Context,
	operationID domain.OperationID) (OperationDispatch, error) {
	var dispatch OperationDispatch
	err := s.Write(ctx, func(tx *PlatformTx) error {
		var err error
		dispatch, err = tx.prepareReinstallDispatch(ctx, operationID)
		return err
	})
	return dispatch, err
}

func (tx *PlatformTx) prepareReinstallDispatch(ctx context.Context,
	operationID domain.OperationID) (OperationDispatch, error) {
	if dispatch, err := getOperationDispatch(ctx, tx.rw, operationID); err == nil {
		return dispatch, nil
	} else if !errors.Is(err, ErrNotFound) {
		return OperationDispatch{}, err
	}
	operation, err := tx.GetOperation(ctx, operationID)
	if err != nil {
		return OperationDispatch{}, err
	}
	if operation.Type != domain.OperationTypeServerReinstall || operation.State != domain.OperationStateQueued {
		return OperationDispatch{}, fmt.Errorf("%w: queued reinstall Operation is required", ErrConflict)
	}
	intent, err := tx.getBindingIntent(ctx, operationID)
	if err != nil {
		return OperationDispatch{}, err
	}
	if intent.State != domain.BindingIntentReserved || intent.Generation != operation.BindingGeneration ||
		intent.Generation <= 1 {
		return OperationDispatch{}, fmt.Errorf("%w: reserved replacement Binding intent is required", ErrConflict)
	}
	current, err := tx.CurrentBinding(ctx, intent.ServerID)
	if err != nil {
		return OperationDispatch{}, err
	}
	if current.Generation+1 != intent.Generation || current.ProviderID != intent.ProviderID ||
		current.HostID != intent.HostID || bindingKind(current) != intent.BackendKind {
		return OperationDispatch{}, fmt.Errorf("%w: current Binding changed after reinstall confirmation", ErrConflict)
	}
	host, err := tx.GetHost(ctx, current.HostID)
	if err != nil {
		return OperationDispatch{}, err
	}
	providerValue, err := tx.GetProvider(ctx, current.ProviderID)
	if err != nil {
		return OperationDispatch{}, err
	}
	if host.ProviderID != current.ProviderID || host.Lifecycle != domain.HostLifecycleEnrolled ||
		host.Maintenance || host.InstallationID == "" || providerValue.State != domain.ProviderStateActive ||
		!host.Capabilities.Has(domain.CapabilityServerReinstall) ||
		!providerValue.Capabilities.Has(domain.CapabilityServerReinstall) {
		return OperationDispatch{}, fmt.Errorf("%w: current Provider or Host cannot reinstall this Server", ErrConflict)
	}
	profile, err := tx.operationDelivery(ctx, operation, providerValue.Kind, intent.BackendKind)
	if err != nil {
		return OperationDispatch{}, err
	}

	selection, err := operationReinstallSelection(operation)
	if err != nil {
		return OperationDispatch{}, err
	}
	request := nodeproto.ServerReinstallRequest{
		Operation: nodeproto.OperationMeta{OperationID: operation.ID, BindingGeneration: intent.Generation},
		CurrentTarget: nodeproto.ServerTarget{ServerID: current.ServerID,
			IncarnationID: current.IncarnationID, PVE: current.PVE, Native: current.Native},
		CurrentGeneration: current.Generation, FormatAllDisks: selection.FormatAllDisks,
	}
	if current.PVE != nil {
		replacement, err := tx.buildPVEReinstallReplacement(ctx, operation, intent, profile)
		if err != nil {
			return OperationDispatch{}, err
		}
		replacement.Timezone = selection.Timezone
		replacement.Start = selection.Start
		request.PVE = &replacement
	} else {
		state, err := tx.nativeConfigState(ctx, current.ServerID)
		if err != nil {
			return OperationDispatch{}, err
		}
		if state.Committed.BindingGeneration != current.Generation {
			return OperationDispatch{}, fmt.Errorf("%w: current Native configuration changed", ErrConflict)
		}
		request.CurrentNativeVolumes, err = tx.nativeManagedVolumes(ctx, current.ServerID, current.Generation, false)
		if err != nil {
			return OperationDispatch{}, err
		}
		request.CurrentNativeConfiguration = &state.Committed.Config
		request.CurrentNativeConfigurationDigest = state.CommittedProviderRev
		replacement, err := tx.buildNativeProvisionRequest(ctx, operation, intent, profile)
		if err != nil {
			return OperationDispatch{}, err
		}
		replacement.Timezone = selection.Timezone
		request.Native = &replacement
	}
	digest, err := nodeproto.ServerReinstallInputDigest(request)
	if err != nil {
		return OperationDispatch{}, fmt.Errorf("build reinstall input digest: %w", err)
	}
	request.Operation.InputDigest = digest
	if request.PVE != nil {
		request.PVE.Operation.InputDigest = digest
	} else {
		request.Native.Operation.InputDigest = digest
	}
	if request.ValidateIntent() != nil {
		return OperationDispatch{}, fmt.Errorf("built reinstall request is invalid")
	}
	payload, err := json.Marshal(request)
	if err != nil {
		return OperationDispatch{}, fmt.Errorf("encode reinstall dispatch: %w", err)
	}
	if len(payload) > 1<<20 {
		return OperationDispatch{}, fmt.Errorf("encode reinstall dispatch")
	}
	_, err = tx.rw.ExecContext(ctx, `INSERT INTO operation_dispatches (
		operation_id, host_id, installation_id, protocol, method, payload_json,
		input_digest, state, created_at
	) VALUES (?, ?, ?, ?, ?, ?, ?, 'prepared', ?)`, operation.ID, current.HostID,
		host.InstallationID, nodeproto.ProtocolBusinessV1, nodeproto.MethodServerReinstall,
		string(payload), digest, databaseTime(tx.now))
	if err != nil {
		return OperationDispatch{}, dbError(err)
	}
	return getOperationDispatch(ctx, tx.rw, operation.ID)
}

// CreateReinstallIntent fixes the replacement image, incarnation,
// resources, and next Binding generation in one transaction. It deliberately
// leaves Owner, entitlement, and the open Usage Cycle unchanged.
func (s *Platform) CreateReinstallIntent(ctx context.Context, input domain.OperationCreate,
	capacityFreshAfter time.Time, options ReinstallOptions) (domain.Operation, bool, error) {
	defer clear(options.Password)
	var result ReinstallIntentResult
	err := s.Write(ctx, func(tx *PlatformTx) error {
		var err error
		result, err = tx.createReinstallIntent(ctx, input, capacityFreshAfter, options)
		if err != nil || result.Reused {
			return err
		}
		// Only new external admission checks the freeze; an accepted hardware
		// application prepares its reinstall child through createReinstallIntent.
		serverID, err := singleServerResource(input.Resources)
		if err != nil {
			return err
		}
		server, err := tx.GetServer(ctx, serverID)
		if err != nil {
			return err
		}
		if server.AdministrativeState != domain.AdministrativeStateEnabled || server.Suspended {
			return fmt.Errorf("%w: Server cannot accept reinstall", ErrConflict)
		}
		return nil
	})
	return result.Operation, result.Reused, err
}

func (tx *PlatformTx) createReinstallIntent(ctx context.Context, input domain.OperationCreate,
	capacityFreshAfter time.Time, options ReinstallOptions) (ReinstallIntentResult, error) {
	password := options.Password
	if input.Type != domain.OperationTypeServerReinstall ||
		capacityFreshAfter.IsZero() || capacityFreshAfter.After(tx.now) {
		return ReinstallIntentResult{}, fmt.Errorf("%w: complete reinstall intent is required", ErrInvalid)
	}
	canonical, digest, err := canonicalOperationInput(input.Input)
	if err != nil {
		return ReinstallIntentResult{}, err
	}
	var selected domain.ReinstallServerIntent
	if err := json.Unmarshal(canonical, &selected); err != nil || selected.ImageID == "" {
		return ReinstallIntentResult{}, fmt.Errorf("%w: reinstall image selection is invalid", ErrInvalid)
	}
	if len(password) != 0 && (len(password) < 5 || len(password) > 1024 || !utf8.Valid(password) || len(selected.SSHKeyIDs) != 0) {
		return ReinstallIntentResult{}, fmt.Errorf("%w: reinstall password must contain 5 to 1024 UTF-8 bytes and cannot be combined with SSH keys", ErrInvalid)
	}
	if existingID, existingDigest, found, err := tx.idempotentOperation(ctx, input.Actor.ID, input.Idempotency); err != nil {
		return ReinstallIntentResult{}, err
	} else if found {
		if existingDigest != digest {
			return ReinstallIntentResult{}, fmt.Errorf("%w: idempotency key was already used with different input", ErrConflict)
		}
		existing, err := tx.GetOperation(ctx, existingID)
		if err != nil {
			return ReinstallIntentResult{}, err
		}
		if existing.Type != domain.OperationTypeServerReinstall {
			return ReinstallIntentResult{}, fmt.Errorf("stored idempotency record references the wrong Operation type")
		}
		return ReinstallIntentResult{Operation: existing, Reused: true}, nil
	}
	serverID, err := singleServerResource(input.Resources)
	if err != nil {
		return ReinstallIntentResult{}, err
	}
	current, err := tx.CurrentBinding(ctx, serverID)
	if err != nil {
		return ReinstallIntentResult{}, err
	}
	if current.Generation == ^uint64(0) || input.BindingGeneration != current.Generation+1 {
		return ReinstallIntentResult{}, fmt.Errorf("%w: reinstall must reserve the next Binding generation", ErrConflict)
	}
	eligibility, err := readReinstallEligibility(ctx, tx.rw, tx.now, serverID)
	if err != nil {
		return ReinstallIntentResult{}, err
	}
	if eligibility.ProviderID != current.ProviderID || eligibility.HostID != current.HostID ||
		eligibility.Generation != current.Generation || eligibility.Kind != bindingKind(current) {
		return ReinstallIntentResult{}, fmt.Errorf("%w: current reinstall target changed", ErrConflict)
	}
	if !slices.Contains(eligibility.Plan.SystemImages.AllowedImageIDs, selected.ImageID) {
		return ReinstallIntentResult{}, fmt.Errorf("%w: system image is not allowed by the Plan", ErrInvalid)
	}
	delivery, machines, err := eligibility.delivery(ctx, tx.rw, serverID)
	if err != nil {
		return ReinstallIntentResult{}, err
	}
	delivery.ImageRevision, err = tx.lockInstallationImage(ctx, selected.ImageID, delivery.StorageRef())
	if err != nil {
		return ReinstallIntentResult{}, err
	}
	target, err := eligibility.replacementTarget(ctx, tx.rw, delivery, machines)
	if err != nil {
		return ReinstallIntentResult{}, err
	}
	copy, imageContract := target.Copy, target.Copy.Guest
	host, err := tx.GetHost(ctx, eligibility.HostID)
	if err != nil {
		return ReinstallIntentResult{}, err
	}
	selected.Timezone, err = guestTimezone(selected.Timezone, host.GuestTimezone)
	if err != nil {
		return ReinstallIntentResult{}, err
	}
	input.Input, err = json.Marshal(selected)
	if err != nil {
		return ReinstallIntentResult{}, err
	}
	input.IdempotencyInput = canonical
	pveCurrent, nativeCurrent, reinstallResources := eligibility.PVE, eligibility.Native, target.Resources
	planID, ownerID := eligibility.PlanID, eligibility.OwnerID
	if imageContract.Family == domain.GuestOSWindows && len(selected.SSHKeyIDs) != 0 {
		return ReinstallIntentResult{}, fmt.Errorf("%w: Windows reinstall does not accept SSH keys", ErrInvalid)
	}
	sshAccess, err := selectedGuestSSHAccess(ctx, tx.rw, ownerID,
		imageContract.CredentialUser, selected.SSHKeyIDs)
	if err != nil {
		return ReinstallIntentResult{}, err
	}

	if current.Native != nil {
		pending, err := tx.hasSavedHardware(ctx, domain.OperationTypeServerReinstall, input.Resources)
		if err != nil {
			return ReinstallIntentResult{}, err
		}
		if pending {
			operation, reused, err := tx.CreateOperation(ctx, input)
			if err != nil || reused {
				return ReinstallIntentResult{Operation: operation, Reused: reused}, err
			}
			if sshAccess == nil {
				if len(password) == 0 {
					password, err = guestCredentialPassword()
					if err != nil {
						return ReinstallIntentResult{}, err
					}
					defer clear(password)
				}
				if _, err := tx.CreateOperationSecret(ctx, operation.ID, domain.SecretDirectionInput,
					domain.OperationSecretInitialCredential, password, time.Time{}); err != nil {
					return ReinstallIntentResult{}, err
				}
			}
			return ReinstallIntentResult{Operation: operation}, nil
		}
	}
	volumeID, err := newID("volume")
	if err != nil {
		return ReinstallIntentResult{}, err
	}
	volumeMarker, err := newID("volume-marker")
	if err != nil {
		return ReinstallIntentResult{}, err
	}
	cloudInitVolumeID, cloudInitVolumeMarker := "", ""
	if nativeCurrent != nil {
		cloudInitVolumeID, err = newID("volume")
		if err != nil {
			return ReinstallIntentResult{}, err
		}
		cloudInitVolumeMarker, err = newID("volume-marker")
		if err != nil {
			return ReinstallIntentResult{}, err
		}
	}
	dataVolumes := []reinstallDataReservation(nil)
	if selected.FormatAllDisks {
		switch {
		case pveCurrent != nil:
			for _, disk := range pveCurrent.Data {
				if disk.Lifecycle != domain.VolumeLifecycleActive {
					return ReinstallIntentResult{}, fmt.Errorf("%w: detached PVE data Volumes cannot be formatted by reinstall", ErrConflict)
				}
				dataVolumes = append(dataVolumes, reinstallDataReservation{
					volumeReservation: volumeReservation{deviceIndex: disk.DeviceIndex, size: disk.Size},
					storage:           disk.Storage, format: "pve_managed", replacedID: disk.ID,
				})
			}
		case nativeCurrent != nil:
			for _, disk := range nativeCurrent.Data {
				if disk.Lifecycle != domain.VolumeLifecycleActive {
					return ReinstallIntentResult{}, fmt.Errorf("%w: detached Native data Volumes cannot be formatted by reinstall", ErrConflict)
				}
				dataVolumes = append(dataVolumes, reinstallDataReservation{
					volumeReservation: volumeReservation{deviceIndex: disk.DeviceIndex, size: disk.Size},
					storage:           domain.StorageRef{LocationID: disk.LocationID}, format: disk.Format,
					replacedID: disk.ID,
				})
			}
		}
	}
	for index := range dataVolumes {
		dataVolume := &dataVolumes[index]
		dataVolume.id, err = newID("volume")
		if err != nil {
			return ReinstallIntentResult{}, err
		}
		dataVolume.marker, err = newID("volume-marker")
		if err != nil {
			return ReinstallIntentResult{}, err
		}
	}
	incarnationID, err := newID("incarnation")
	if err != nil {
		return ReinstallIntentResult{}, err
	}
	intent := domain.BindingIntent{
		ServerID: serverID, ProviderID: current.ProviderID, HostID: current.HostID,
		Generation: input.BindingGeneration, IncarnationID: incarnationID,
		BackendKind: eligibility.Kind, State: domain.BindingIntentReserved,
		CreatedAt: tx.now, UpdatedAt: tx.now,
	}
	switch eligibility.Kind {
	case domain.ServerKindPVEQEMU:
		intent.PVEGuestType = domain.PVEGuestTypeQEMU
	case domain.ServerKindNativeQEMU:
		if current.Native == nil || !validUUIDText(current.Native.DomainUUID) {
			return ReinstallIntentResult{}, fmt.Errorf("%w: current Native backend identity is invalid", ErrConflict)
		}
		intent.NativeDomainUUID = current.Native.DomainUUID
	default:
		return ReinstallIntentResult{}, fmt.Errorf("stored Server kind is invalid")
	}
	resources := []domain.ResourceRef{
		{Kind: domain.ResourceKindProvider, ID: string(current.ProviderID)},
		{Kind: domain.ResourceKindHost, ID: strconv.FormatInt(int64(current.HostID), 10)},
		{Kind: domain.ResourceKindServer, ID: string(serverID)},
		{Kind: domain.ResourceKindVolume, ID: volumeID},
		{Kind: domain.ResourceKindPlanRevision, ID: string(planID)},
		{Kind: domain.ResourceKindImageRevision, ID: string(delivery.ImageRevision)},
		storageResource(delivery.StorageRef()),
	}
	if pveCurrent != nil {
		storage := storageResource(pveCurrent.System.Storage)
		if !slices.Contains(resources, storage) {
			resources = append(resources, storage)
		}
	}
	if cloudInitVolumeID != "" {
		resources = append(resources, domain.ResourceRef{Kind: domain.ResourceKindVolume, ID: cloudInitVolumeID})
	}
	for _, volume := range dataVolumes {
		resources = append(resources, domain.ResourceRef{Kind: domain.ResourceKindVolume, ID: volume.id})
		storage := storageResource(volume.storage)
		if !slices.Contains(resources, storage) {
			resources = append(resources, storage)
		}
	}
	for _, attachment := range delivery.Networks {
		network := domain.ResourceRef{Kind: domain.ResourceKindNetwork, ID: string(attachment.NetworkID)}
		if !slices.Contains(resources, network) {
			resources = append(resources, network)
		}
	}
	input.Resources = resources
	input.Locks = []domain.OperationLock{{
		Resource:   domain.ResourceRef{Kind: domain.ResourceKindServer, ID: string(serverID)},
		Generation: input.BindingGeneration,
	}}
	resolvedInput := reinstallOperationInput{ReinstallServerIntent: selected, Delivery: &delivery, SSHAccess: sshAccess,
		Start: current.PVE != nil && options.Start}
	if sshAccess == nil {
		resolvedInput.InitialCredential = &struct {
			Username string `json:"username"`
		}{Username: imageContract.CredentialUser}
	}
	input.Input, err = json.Marshal(resolvedInput)
	if err != nil {
		return ReinstallIntentResult{}, fmt.Errorf("encode resolved reinstall intent: %w", err)
	}
	input.IdempotencyInput = canonical
	operation, reused, err := tx.CreateOperation(ctx, input)
	if err != nil {
		return ReinstallIntentResult{}, err
	}
	if reused {
		return ReinstallIntentResult{Operation: operation, Reused: true}, nil
	}
	if sshAccess == nil {
		if err := tx.createGuestCredential(ctx, operation.ID, serverID, intent.Generation,
			domain.OperationSecretInitialCredential, imageContract.CredentialUser, tx.now, time.Time{}, password); err != nil {
			return ReinstallIntentResult{}, err
		}
	}
	intent.OperationID = operation.ID
	if nativeCurrent != nil {
		if _, err := tx.reserveVolumeReplacing(ctx, operation.ID, serverID, delivery.StorageRef(),
			cloudInitVolumeID, cloudInitVolumeMarker, "raw", "cloud_init", 32,
			domain.NativeCloudInitVolumeSize, nativeCurrent.CloudInitID); err != nil {
			return ReinstallIntentResult{}, err
		}
	}
	for _, dataVolume := range dataVolumes {
		if _, err := tx.reserveVolumeReplacing(ctx, operation.ID, serverID, dataVolume.storage,
			dataVolume.id, dataVolume.marker, dataVolume.format, "data", dataVolume.deviceIndex,
			dataVolume.size, dataVolume.replacedID); err != nil {
			return ReinstallIntentResult{}, err
		}
	}
	systemStorage := delivery.StorageRef()
	var oldVolumeID, systemFormat string
	if pveCurrent != nil {
		oldVolumeID, systemFormat = pveCurrent.System.ID, "pve_managed"
	} else {
		oldVolumeID, systemFormat = nativeCurrent.SystemID, "qcow2"
	}
	if _, err := tx.reserveVolumeReplacing(ctx, operation.ID, serverID, systemStorage,
		volumeID, volumeMarker, systemFormat, "system", 0, delivery.SystemDiskSize, oldVolumeID); err != nil {
		return ReinstallIntentResult{}, err
	}
	if copy.ID == "" {
		materialized, err := tx.ensureImageCopy(ctx, operation, delivery.ImageRevision,
			systemStorage, current.ProviderID, current.HostID)
		if err != nil {
			return ReinstallIntentResult{}, err
		}
		copy.ID = materialized.ID
	}
	if err := tx.LinkReservedVolumeImage(ctx, operation.ID, volumeID, copy.ID); err != nil {
		return ReinstallIntentResult{}, err
	}
	if _, err := tx.reserveHostResourcesExcept(ctx, operation.ID, current.ProviderID, current.HostID,
		serverID, reinstallResources, capacityFreshAfter, serverID); err != nil {
		return ReinstallIntentResult{}, err
	}
	if err := tx.reserveReinstallNICPlacements(ctx, operation.ID, serverID, current.HostID,
		intent.Generation, delivery.Networks); err != nil {
		return ReinstallIntentResult{}, err
	}
	if err := tx.insertBindingIntent(ctx, intent); err != nil {
		return ReinstallIntentResult{}, err
	}
	detail, err := json.Marshal(map[string]any{
		"current_binding_generation": current.Generation,
		"replacement_generation":     intent.Generation,
		"replaced_volume_id":         oldVolumeID,
		"replacement_volume_id":      volumeID,
		"cloud_init_volume_id":       cloudInitVolumeID,
	})
	if err != nil {
		return ReinstallIntentResult{}, err
	}
	if err := tx.AppendOperationStep(ctx, operation.ID, "replacement_reserved", "succeeded", detail); err != nil {
		return ReinstallIntentResult{}, err
	}
	return ReinstallIntentResult{Operation: operation}, nil
}

// ReconcileAndCompleteReinstall commits the new Binding and the outcome of any
// automatic start together once the Node result and inventory prove replacement.
func (s *Platform) ReconcileAndCompleteReinstall(ctx context.Context, operationID domain.OperationID,
	inventory InventorySnapshot) (ReinstallCompletionResult, error) {
	var completed ReinstallCompletionResult
	err := s.Write(ctx, func(tx *PlatformTx) error {
		var err error
		completed, err = tx.reconcileAndCompleteReinstall(ctx, operationID, inventory)
		return err
	})
	return completed, err
}

func (tx *PlatformTx) reconcileAndCompleteReinstall(ctx context.Context, operationID domain.OperationID,
	inventory InventorySnapshot) (ReinstallCompletionResult, error) {
	if operationID == "" || inventory.Validate() != nil || inventory.CapturedAt.IsZero() ||
		inventory.CapturedAt.After(tx.now.Add(time.Minute)) {
		return ReinstallCompletionResult{}, fmt.Errorf("%w: reinstall inventory response is invalid", ErrInvalid)
	}
	dispatch, err := getOperationDispatch(ctx, tx.rw, operationID)
	if err != nil {
		return ReinstallCompletionResult{}, err
	}
	if dispatch.Method != nodeproto.MethodServerReinstall || dispatch.State != OperationDispatchAcknowledged ||
		dispatch.NodeState != domain.OperationStateSucceeded || len(dispatch.NodeResult) == 0 ||
		inventory.CapturedAt.Before(dispatch.CreatedAt.Add(-time.Minute)) {
		return ReinstallCompletionResult{}, fmt.Errorf("%w: reinstall dispatch is not awaiting inventory", ErrConflict)
	}
	request, err := nodeproto.DecodePayload[nodeproto.ServerReinstallRequest](dispatch.Payload, 1<<20)
	if err != nil || request.ValidateIntent() != nil {
		return ReinstallCompletionResult{}, fmt.Errorf("stored reinstall request is invalid")
	}
	digest, err := nodeproto.ServerReinstallInputDigest(request)
	if err != nil || digest != dispatch.InputDigest {
		return ReinstallCompletionResult{}, fmt.Errorf("stored reinstall request digest differs")
	}
	result, err := nodeproto.DecodePayload[nodeproto.ServerReinstallResult](dispatch.NodeResult, 64<<10)
	if err != nil || result.Validate() != nil {
		return ReinstallCompletionResult{}, fmt.Errorf("stored reinstall result is invalid")
	}
	operation, err := tx.GetOperation(ctx, operationID)
	if err != nil {
		return ReinstallCompletionResult{}, err
	}
	if operation.Type != domain.OperationTypeServerReinstall {
		return ReinstallCompletionResult{}, fmt.Errorf("%w: Operation is not a reinstall", ErrConflict)
	}
	intent, err := tx.getBindingIntent(ctx, operationID)
	if err != nil {
		return ReinstallCompletionResult{}, err
	}
	backendRef, volumeBackendID, cloudInitBackendID, dataVolumeBackendIDs, configRevision, err :=
		validateReinstallCompletion(intent, request, result)
	if err != nil {
		return ReinstallCompletionResult{}, err
	}
	if operation.State == domain.OperationStateSucceeded || operation.State == domain.OperationStateFailed &&
		result.StartError != "" && operation.ErrorCode == result.StartError {
		return tx.verifyCompletedReinstall(ctx, operation, intent, backendRef, volumeBackendID,
			cloudInitBackendID, dataVolumeBackendIDs)
	}
	if operation.State != domain.OperationStateRunning && operation.State != domain.OperationStateUncertain ||
		intent.State != domain.BindingIntentReserved && intent.State != domain.BindingIntentUncertain {
		return ReinstallCompletionResult{}, fmt.Errorf("%w: reinstall is not awaiting a confirmed result", ErrConflict)
	}
	current, err := tx.CurrentBinding(ctx, intent.ServerID)
	if err != nil {
		return ReinstallCompletionResult{}, err
	}
	if current.ProviderID != intent.ProviderID || current.HostID != intent.HostID ||
		current.Generation+1 != intent.Generation || bindingKind(current) != intent.BackendKind ||
		bindingBackendRef(current) != reinstallTargetBackendRef(request.CurrentTarget) ||
		current.IncarnationID != request.CurrentTarget.IncarnationID {
		return ReinstallCompletionResult{}, fmt.Errorf("%w: current Binding changed during reinstall", ErrConflict)
	}
	if inventory.CapturedAt.Before(current.BoundAt) {
		return ReinstallCompletionResult{}, fmt.Errorf("%w: replacement inventory predates current Binding", ErrConflict)
	}
	if current.PVE != nil {
		if inventory.Profile != domain.NodeProfilePVE || inventory.PVE == nil || result.PVE == nil {
			return ReinstallCompletionResult{}, fmt.Errorf("%w: PVE reinstall received non-PVE inventory", ErrConflict)
		}
		if err := tx.ReconcilePVEInventorySnapshot(ctx, intent.ProviderID, intent.HostID,
			dispatch.InstallationID, inventory.CapturedAt, *inventory.PVE, inventory.Bindings); err != nil {
			return ReinstallCompletionResult{}, err
		}
	} else {
		if inventory.Profile != domain.NodeProfileNativeQEMU || inventory.Native == nil || result.Native == nil {
			return ReinstallCompletionResult{}, fmt.Errorf("%w: Native reinstall received non-Native inventory", ErrConflict)
		}
		if err := tx.ReconcileNativeInventorySnapshot(ctx, intent.ProviderID, intent.HostID,
			dispatch.InstallationID, inventory.CapturedAt, *inventory.Native); err != nil {
			return ReinstallCompletionResult{}, err
		}
	}
	inventoryID, observedRaw, err := tx.requireReinstallReplacementInventory(ctx, intent,
		backendRef, configRevision, inventory.CapturedAt)
	if err != nil {
		return ReinstallCompletionResult{}, err
	}
	if err := tx.CloseCurrentBinding(ctx, current.ServerID, current.Generation,
		current.IncarnationID, inventory.CapturedAt); err != nil {
		return ReinstallCompletionResult{}, err
	}
	if current.PVE != nil {
		if _, err := tx.rw.ExecContext(ctx, `UPDATE backend_inventory SET classification = 'unclaimed'
			WHERE id = ? AND classification IN ('bound', 'drift')`, inventoryID); err != nil {
			return ReinstallCompletionResult{}, dbError(err)
		}
	} else if _, err := tx.rw.ExecContext(ctx, `UPDATE backend_inventory SET classification = 'unclaimed'
		WHERE id = ? AND marker_server_id = ? AND marker_generation = ?
		  AND marker_incarnation_id = ?`, inventoryID, intent.ServerID,
		intent.Generation, intent.IncarnationID); err != nil {
		return ReinstallCompletionResult{}, dbError(err)
	}
	bindingID, err := newID("binding")
	if err != nil {
		return ReinstallCompletionResult{}, err
	}
	binding := domain.ServerBinding{
		ID: bindingID, ServerID: intent.ServerID, ProviderID: intent.ProviderID,
		HostID: intent.HostID, Generation: intent.Generation,
		IncarnationID: intent.IncarnationID, BoundAt: inventory.CapturedAt,
	}
	if intent.PVEGuestType != "" {
		binding.PVE = &domain.PVEBindingRef{GuestType: intent.PVEGuestType, VMID: request.PVE.Target.PVE.VMID}
	} else {
		binding.Native = &domain.NativeBindingRef{DomainUUID: intent.NativeDomainUUID}
	}
	binding, err = tx.BindServerFromInventory(ctx, BindingClaim{
		OperationID: operationID, InventoryID: inventoryID, Binding: binding,
	})
	if err != nil {
		return ReinstallCompletionResult{}, err
	}
	oldVolumeID, newVolumeID, err := tx.reinstallVolumeIDs(ctx, operationID, intent.ServerID, current.Generation)
	if err != nil {
		return ReinstallCompletionResult{}, err
	}
	if err := tx.MarkVolumeDeleted(ctx, oldVolumeID, current.Generation); err != nil {
		return ReinstallCompletionResult{}, err
	}
	if _, err := tx.ActivateVolume(ctx, operationID, newVolumeID, volumeBackendID, intent.Generation); err != nil {
		return ReinstallCompletionResult{}, err
	}
	if cloudInitBackendID != "" {
		var oldCloudInitID, newCloudInitID string
		if err := tx.rw.QueryRowContext(ctx, `SELECT id FROM volumes
			WHERE server_id = ? AND binding_generation = ? AND role = 'cloud_init' AND lifecycle = 'active'`,
			intent.ServerID, current.Generation).Scan(&oldCloudInitID); err != nil {
			if !errorsIsNoRows(err) {
				return ReinstallCompletionResult{}, err
			}
		}
		if err := tx.rw.QueryRowContext(ctx, `SELECT id FROM volumes
			WHERE operation_id = ? AND server_id = ? AND role = 'cloud_init' AND lifecycle = 'reserved'`,
			operationID, intent.ServerID).Scan(&newCloudInitID); err != nil {
			if errorsIsNoRows(err) {
				return ReinstallCompletionResult{}, fmt.Errorf("%w: replacement cloud-init Volume is unavailable", ErrConflict)
			}
			return ReinstallCompletionResult{}, err
		}
		if oldCloudInitID != "" {
			if err := tx.MarkVolumeDeleted(ctx, oldCloudInitID, current.Generation); err != nil {
				return ReinstallCompletionResult{}, err
			}
		}
		if _, err := tx.ActivateVolume(ctx, operationID, newCloudInitID,
			cloudInitBackendID, intent.Generation); err != nil {
			return ReinstallCompletionResult{}, err
		}
	}
	if request.FormatAllDisks {
		oldData, err := tx.reinstallDataVolumeIDs(ctx, "", intent.ServerID, current.Generation)
		if err != nil {
			return ReinstallCompletionResult{}, err
		}
		newData, err := tx.reinstallDataVolumeIDs(ctx, operationID, intent.ServerID, 0)
		if err != nil {
			return ReinstallCompletionResult{}, err
		}
		if len(oldData) != len(dataVolumeBackendIDs) || len(newData) != len(dataVolumeBackendIDs) {
			return ReinstallCompletionResult{}, fmt.Errorf("%w: replacement data Volume set changed", ErrConflict)
		}
		for index := range oldData {
			if err := tx.MarkVolumeDeleted(ctx, oldData[index], current.Generation); err != nil {
				return ReinstallCompletionResult{}, err
			}
			if _, err := tx.ActivateVolume(ctx, operationID, newData[index],
				dataVolumeBackendIDs[index], intent.Generation); err != nil {
				return ReinstallCompletionResult{}, err
			}
		}
	} else {
		if _, err := tx.rw.ExecContext(ctx, `UPDATE volumes SET binding_generation = ?, updated_at = ?
			WHERE server_id = ? AND binding_generation = ? AND role = 'data'
			  AND lifecycle IN ('active', 'detached')`, intent.Generation, databaseTime(tx.now),
			intent.ServerID, current.Generation); err != nil {
			return ReinstallCompletionResult{}, dbError(err)
		}
	}
	if result.Native != nil {
		facts := append([]nodeproto.NativeVolumeFact{result.Native.SystemVolume},
			append(slices.Clone(result.Native.DataVolumes), result.Native.CloudInitVolume)...)
		for _, fact := range facts {
			if err := tx.updateNativeVolumeFacts(ctx, fact.VolumeID, fact); err != nil {
				return ReinstallCompletionResult{}, err
			}
		}
	}
	if err := tx.switchReinstallCapacityAndNICs(ctx, operationID, intent.ServerID,
		current.Generation, intent.Generation); err != nil {
		return ReinstallCompletionResult{}, err
	}
	if err := tx.bindReinstallIntent(ctx, intent, binding.ID, current); err != nil {
		return ReinstallCompletionResult{}, err
	}
	if err := tx.completeGuestCredential(ctx, operation); err != nil {
		return ReinstallCompletionResult{}, err
	}
	if err := tx.supersedeServerCredentials(ctx, intent.ServerID, current.Generation, ""); err != nil {
		return ReinstallCompletionResult{}, err
	}
	if err := tx.recordInventoryObservation(ctx, binding, observedRaw, configRevision,
		inventory.CapturedAt); err != nil {
		return ReinstallCompletionResult{}, err
	}
	if result.Native != nil {
		if _, err := tx.appendNativeConfig(ctx, operation, intent.ServerID, intent.Generation,
			"reinstall", "", result.Native.Configuration,
			result.Native.ConfigurationDigest); err != nil {
			return ReinstallCompletionResult{}, err
		}
	}

	finish := OperationFinish{
		State: domain.OperationStateSucceeded, Phase: "complete", ProviderTaskRef: dispatch.ProviderTaskRef,
	}
	if result.StartError != "" {
		finish.State, finish.Phase, finish.ErrorCode = domain.OperationStateFailed, result.StartError, result.StartError
	}
	operation, err = tx.FinishOperation(ctx, operationID, operation.State, finish)
	if err != nil {
		return ReinstallCompletionResult{}, err
	}
	server, err := tx.GetServer(ctx, intent.ServerID)
	if err != nil {
		return ReinstallCompletionResult{}, err
	}
	if server.Lifecycle == domain.ServerLifecycleError {
		server, err = tx.ActivateServer(ctx, intent.ServerID)
		if err != nil {
			return ReinstallCompletionResult{}, err
		}
	}
	return ReinstallCompletionResult{Operation: operation, Server: server, Binding: binding}, nil
}

func validateReinstallCompletion(intent domain.BindingIntent, request nodeproto.ServerReinstallRequest,
	result nodeproto.ServerReinstallResult) (backendRef string, volumeBackendID string,
	cloudInitBackendID string, dataVolumeBackendIDs []string, configRevision string, err error) {
	if request.Operation.OperationID != intent.OperationID ||
		request.Operation.BindingGeneration != intent.Generation ||
		request.CurrentTarget.ServerID != intent.ServerID || request.CurrentGeneration+1 != intent.Generation {
		return "", "", "", nil, "", fmt.Errorf("%w: reinstall result differs from its Binding intent", ErrConflict)
	}
	switch intent.BackendKind {
	case domain.ServerKindPVEQEMU:
		if request.PVE == nil || result.PVE == nil || request.Native != nil || result.Native != nil ||
			request.PVE.Target.PVE == nil || request.PVE.Target.PVE.GuestType != intent.PVEGuestType ||
			request.PVE.Target.ServerID != intent.ServerID ||
			request.PVE.Target.IncarnationID != intent.IncarnationID {
			return "", "", "", nil, "", fmt.Errorf("%w: PVE reinstall result differs from its intent", ErrConflict)
		}
		if len(result.PVE.DataVolumeBackendIDs) != len(request.PVE.DataDisks) {
			return "", "", "", nil, "", fmt.Errorf("%w: PVE reinstall data Volume result differs", ErrConflict)
		}
		for index, disk := range request.PVE.DataDisks {
			objectID := result.PVE.DataVolumeBackendIDs[index]
			if !validStoredPVEVolumeID(objectID, disk.Storage) ||
				(!request.FormatAllDisks && objectID != disk.ObjectID) {
				return "", "", "", nil, "", fmt.Errorf("%w: PVE reinstall data Volume result differs", ErrConflict)
			}
		}
		if !validStoredPVEVolumeID(result.PVE.SystemVolumeBackendID, request.PVE.SystemDisk.Storage) {
			return "", "", "", nil, "", fmt.Errorf("%w: PVE reinstall system Volume result differs", ErrConflict)
		}
		return pveBackendRef(intent.PVEGuestType, request.PVE.Target.PVE.VMID),
			result.PVE.SystemVolumeBackendID, "", slices.Clone(result.PVE.DataVolumeBackendIDs), "", nil
	case domain.ServerKindNativeQEMU:
		if request.Native == nil || result.Native == nil || request.PVE != nil || result.PVE != nil ||
			request.Native.Target.Native == nil {
			return "", "", "", nil, "", fmt.Errorf("%w: Native reinstall result differs from its intent", ErrConflict)
		}
		dataObjects, dataMatches := nativeReinstallDataFacts(request, result)
		expectedConfig, configErr := request.Native.CanonicalConfig()
		expectedDigest, expectedErr := expectedConfig.Digest()
		actualDigest, actualErr := result.Native.Configuration.Digest()
		if request.Native.Target.Native.DomainUUID != intent.NativeDomainUUID ||
			request.Native.Target.ServerID != intent.ServerID ||
			request.Native.Target.IncarnationID != intent.IncarnationID ||
			result.Native.DomainUUID != intent.NativeDomainUUID ||
			result.Native.SystemVolume.VolumeID != request.Native.SystemVolume.VolumeID ||
			result.Native.SystemVolume.ObjectPath != request.Native.SystemVolume.ObjectPath ||
			result.Native.CloudInitVolume.VolumeID != request.Native.CloudInitVolume.VolumeID ||
			result.Native.CloudInitVolume.ObjectPath != request.Native.CloudInitVolume.ObjectPath ||
			!dataMatches || configErr != nil || expectedErr != nil || actualErr != nil ||
			expectedDigest != actualDigest {
			return "", "", "", nil, "", fmt.Errorf("%w: Native reinstall result differs from its intent", ErrConflict)
		}
		return intent.NativeDomainUUID, result.Native.SystemVolume.ObjectPath,
			result.Native.CloudInitVolume.ObjectPath, dataObjects,
			result.Native.ConfigurationDigest, nil
	default:
		return "", "", "", nil, "", fmt.Errorf("stored reinstall Binding kind is invalid")
	}
}

func nativeReinstallDataFacts(request nodeproto.ServerReinstallRequest,
	result nodeproto.ServerReinstallResult) ([]string, bool) {
	if len(request.Native.DataVolumes) != len(result.Native.DataVolumes) {
		return nil, false
	}
	objects := make([]string, len(request.Native.DataVolumes))
	for index, volume := range request.Native.DataVolumes {
		fact := result.Native.DataVolumes[index]
		if fact.VolumeID != volume.VolumeID || fact.LocationID != volume.Location.LocationID ||
			fact.ObjectPath != volume.ObjectPath || fact.Format != volume.Format || fact.VirtualBytes != volume.SizeBytes {
			return nil, false
		}
		objects[index] = fact.ObjectPath
	}
	return objects, true
}

func reinstallTargetBackendRef(target nodeproto.ServerTarget) string {
	if target.PVE != nil {
		return pveBackendRef(target.PVE.GuestType, target.PVE.VMID)
	}
	if target.Native != nil {
		return target.Native.DomainUUID
	}
	return ""
}

func (tx *PlatformTx) requireReinstallReplacementInventory(ctx context.Context, intent domain.BindingIntent,
	backendRef, configRevision string, observedAt time.Time) (string, string, error) {
	if intent.PVEGuestType == "" {
		var markerCount int
		if err := tx.rw.QueryRowContext(ctx, `SELECT COUNT(*) FROM backend_inventory
			WHERE provider_id = ? AND marker_server_id = ? AND marker_generation = ?
			  AND marker_incarnation_id = ? AND classification <> 'missing'`, intent.ProviderID,
			intent.ServerID, intent.Generation, intent.IncarnationID).Scan(&markerCount); err != nil {
			return "", "", err
		}
		if markerCount != 1 {
			return "", "", fmt.Errorf("%w: Native replacement marker is absent or duplicated", ErrConflict)
		}
	}
	var inventoryID, observedRaw, storedRevision string
	var capturedRaw time.Time
	query := `SELECT id, observed_json, config_revision, observed_at FROM backend_inventory
		WHERE provider_id = ? AND host_id = ? AND backend_kind = ? AND backend_ref = ?
		  AND template = FALSE AND classification <> 'missing'`
	arguments := []any{intent.ProviderID, intent.HostID, intent.BackendKind, backendRef}
	if intent.PVEGuestType == "" {
		query += ` AND marker_server_id = ? AND marker_generation = ? AND marker_incarnation_id = ?`
		arguments = append(arguments, intent.ServerID, intent.Generation, intent.IncarnationID)
	}
	if err := tx.rw.QueryRowContext(ctx, query, arguments...).Scan(
		&inventoryID, &observedRaw, &storedRevision, &capturedRaw); err != nil {
		if errorsIsNoRows(err) {
			return "", "", fmt.Errorf("%w: exact replacement backend is absent from inventory", ErrConflict)
		}
		return "", "", err
	}
	capturedAt, err := readTime(capturedRaw)
	if err != nil {
		return "", "", err
	}
	if !capturedAt.Equal(databaseTime(observedAt)) || configRevision != "" && storedRevision != configRevision {
		return "", "", fmt.Errorf("%w: replacement inventory revision differs", ErrConflict)
	}
	var conflictingBindings int
	if err := tx.rw.QueryRowContext(ctx, `SELECT COUNT(*) FROM server_bindings
		WHERE provider_id = ? AND backend_kind = ? AND unbound_at IS NULL
		  AND ((? IN ('pve_qemu', 'pve_lxc') AND (? || ':' || pve_vmid) = ?)
		    OR (? = 'native_qemu' AND native_domain_uuid = ?))
		  AND server_id <> ?`, intent.ProviderID, intent.BackendKind, intent.BackendKind,
		intent.PVEGuestType, backendRef, intent.BackendKind, backendRef, intent.ServerID).Scan(&conflictingBindings); err != nil {
		return "", "", err
	}
	if conflictingBindings != 0 {
		return "", "", fmt.Errorf("%w: replacement backend is already bound", ErrConflict)
	}
	return inventoryID, observedRaw, nil
}

func (tx *PlatformTx) reinstallVolumeIDs(ctx context.Context, operationID domain.OperationID,
	serverID domain.ServerID, oldGeneration uint64) (string, string, error) {
	var oldID string
	if err := tx.rw.QueryRowContext(ctx, `SELECT id FROM volumes
		WHERE server_id = ? AND binding_generation = ? AND role = 'system'
		  AND lifecycle IN ('active', 'detached', 'uncertain')`, serverID, oldGeneration).Scan(&oldID); err != nil {
		if errorsIsNoRows(err) {
			return "", "", fmt.Errorf("%w: old system Volume is unavailable", ErrConflict)
		}
		return "", "", err
	}
	var newID string
	if err := tx.rw.QueryRowContext(ctx, `SELECT id FROM volumes
		WHERE operation_id = ? AND server_id = ? AND role = 'system' AND lifecycle = 'reserved'`,
		operationID, serverID).Scan(&newID); err != nil {
		if errorsIsNoRows(err) {
			return "", "", fmt.Errorf("%w: replacement system Volume is unavailable", ErrConflict)
		}
		return "", "", err
	}
	return oldID, newID, nil
}

func (tx *PlatformTx) reinstallDataVolumeIDs(ctx context.Context, operationID domain.OperationID,
	serverID domain.ServerID, generation uint64) ([]string, error) {
	query := `SELECT id FROM volumes WHERE server_id = ? AND role = 'data'`
	arguments := []any{serverID}
	if operationID == "" {
		query += ` AND binding_generation = ? AND lifecycle IN ('active', 'detached')`
		arguments = append(arguments, generation)
	} else {
		query += ` AND operation_id = ? AND binding_generation = 0 AND lifecycle = 'reserved'`
		arguments = append(arguments, operationID)
	}
	query += ` ORDER BY device_index, id`
	rows, err := tx.rw.QueryContext(ctx, query, arguments...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

func (tx *PlatformTx) switchReinstallCapacityAndNICs(ctx context.Context, operationID domain.OperationID,
	serverID domain.ServerID, oldGeneration, newGeneration uint64) error {
	now := databaseTime(tx.now)
	released, err := tx.rw.ExecContext(ctx, `UPDATE resource_reservations SET
		state = 'released', updated_at = ?, released_at = ?
		WHERE server_id = ? AND operation_id <> ? AND state IN ('allocated', 'uncertain')`,
		now, now, serverID, operationID)
	if err != nil {
		return dbError(err)
	}
	if err := requireChanged(released); err != nil {
		return fmt.Errorf("%w: current resource allocation is unavailable", ErrConflict)
	}
	allocated, err := tx.rw.ExecContext(ctx, `UPDATE resource_reservations SET
		state = 'allocated', updated_at = ? WHERE operation_id = ? AND server_id = ?
		  AND state IN ('reserved', 'uncertain')`, now, operationID, serverID)
	if err != nil {
		return dbError(err)
	}
	if err := requireChanged(allocated); err != nil {
		return fmt.Errorf("%w: replacement resource reservation is unavailable", ErrConflict)
	}
	var nicCount int64
	if err := tx.rw.QueryRowContext(ctx, `SELECT COUNT(*) FROM server_nics
		WHERE server_id = ? AND lifecycle = 'active'`, serverID).Scan(&nicCount); err != nil {
		return err
	}
	if nicCount == 0 {
		return fmt.Errorf("%w: active NICs are unavailable", ErrConflict)
	}
	oldPlacements, err := tx.rw.ExecContext(ctx, `UPDATE nic_placements SET state = 'released', released_at = ?
		WHERE nic_id IN (SELECT id FROM server_nics WHERE server_id = ? AND lifecycle = 'active')
		  AND binding_generation = ? AND state IN ('active', 'uncertain')`, now, serverID, oldGeneration)
	if err != nil {
		return dbError(err)
	}
	changed, err := oldPlacements.RowsAffected()
	if err != nil {
		return err
	}
	if changed != nicCount {
		return fmt.Errorf("%w: current NIC placement set is incomplete", ErrConflict)
	}
	newPlacements, err := tx.rw.ExecContext(ctx, `UPDATE nic_placements SET state = 'active', activated_at = ?
		WHERE nic_id IN (SELECT id FROM server_nics WHERE server_id = ? AND lifecycle = 'active')
		  AND binding_generation = ? AND operation_id = ? AND state IN ('reserved', 'uncertain')`,
		now, serverID, newGeneration, operationID)
	if err != nil {
		return dbError(err)
	}
	changed, err = newPlacements.RowsAffected()
	if err != nil {
		return err
	}
	if changed != nicCount {
		return fmt.Errorf("%w: replacement NIC placement set is incomplete", ErrConflict)
	}
	return nil
}

func (tx *PlatformTx) bindReinstallIntent(ctx context.Context, intent domain.BindingIntent,
	bindingID string, current domain.ServerBinding) error {
	scope, kind, value := string(intent.ProviderID), "native_domain_uuid", intent.NativeDomainUUID
	if intent.NativeDomainUUID != "" {
		if current.Native == nil || current.Native.DomainUUID != intent.NativeDomainUUID {
			return fmt.Errorf("%w: current Native backend identity changed", ErrConflict)
		}
	} else {
		var err error
		scope, err = pveClusterScope(ctx, tx.rw, intent.ProviderID)
		if err != nil {
			return err
		}
		kind, value = "pve_vmid", strconv.FormatUint(uint64(current.PVE.VMID), 10)
	}
	var bound bool
	if err := tx.rw.QueryRowContext(ctx, `SELECT EXISTS (
		SELECT 1 FROM backend_allocations
		WHERE scope_key = ? AND kind = ? AND value = ? AND state = 'bound'
	)`, scope, kind, value).Scan(&bound); err != nil {
		return err
	}
	if !bound {
		if intent.NativeDomainUUID != "" {
			return fmt.Errorf("%w: Native backend allocation is unavailable", ErrConflict)
		}
		return fmt.Errorf("%w: PVE VMID allocation is unavailable", ErrConflict)
	}
	result, err := tx.rw.ExecContext(ctx, `UPDATE binding_intents SET state = 'bound',
		binding_id = ?, updated_at = ? WHERE operation_id = ? AND state IN ('reserved', 'uncertain')`,
		bindingID, databaseTime(tx.now), intent.OperationID)
	if err != nil {
		return dbError(err)
	}
	if err := requireChanged(result); err != nil {
		return fmt.Errorf("%w: replacement Binding intent state changed", ErrConflict)
	}
	return nil
}

func (tx *PlatformTx) verifyCompletedReinstall(ctx context.Context, operation domain.Operation,
	intent domain.BindingIntent, backendRef, volumeBackendID, cloudInitBackendID string,
	dataVolumeBackendIDs []string) (ReinstallCompletionResult, error) {
	if intent.State != domain.BindingIntentBound || intent.BindingID == "" {
		return ReinstallCompletionResult{}, fmt.Errorf("completed reinstall has no bound intent")
	}
	binding, err := tx.CurrentBinding(ctx, intent.ServerID)
	if err != nil {
		return ReinstallCompletionResult{}, err
	}
	if binding.ID != intent.BindingID || binding.ProviderID != intent.ProviderID ||
		binding.HostID != intent.HostID || binding.Generation != intent.Generation ||
		binding.IncarnationID != intent.IncarnationID || bindingBackendRef(binding) != backendRef {
		return ReinstallCompletionResult{}, fmt.Errorf("completed reinstall Binding facts differ")
	}
	var complete int
	if err := tx.rw.QueryRowContext(ctx, `SELECT COUNT(*) FROM servers server
		WHERE server.id = ? AND server.lifecycle = 'active'
		  AND EXISTS (SELECT 1 FROM volumes WHERE server_id = server.id AND role = 'system'
		    AND binding_generation = ? AND lifecycle = 'active' AND backend_object_id = ?)
		  AND (? = '' OR EXISTS (SELECT 1 FROM volumes WHERE server_id = server.id AND role = 'cloud_init'
		    AND binding_generation = ? AND lifecycle = 'active' AND backend_object_id = ?))
		  AND EXISTS (SELECT 1 FROM volumes WHERE server_id = server.id AND role = 'system'
		    AND binding_generation < ? AND lifecycle = 'deleted')
		  AND EXISTS (SELECT 1 FROM resource_reservations WHERE server_id = server.id
		    AND operation_id = ? AND state = 'allocated')
		  AND EXISTS (SELECT 1 FROM server_assignments WHERE server_id = server.id
		    AND effective_from <= ? AND (effective_until IS NULL OR effective_until > ?))
		  AND EXISTS (SELECT 1 FROM server_entitlements WHERE server_id = server.id
		    AND effective_from <= ? AND (effective_until IS NULL OR effective_until > ?))
		  AND EXISTS (SELECT 1 FROM usage_cycles WHERE server_id = server.id AND state = 'open')`,
		intent.ServerID, intent.Generation, volumeBackendID, cloudInitBackendID,
		intent.Generation, cloudInitBackendID, intent.Generation, operation.ID,
		databaseTime(tx.now), databaseTime(tx.now), databaseTime(tx.now), databaseTime(tx.now)).Scan(&complete); err != nil {
		return ReinstallCompletionResult{}, err
	}
	if complete != 1 {
		return ReinstallCompletionResult{}, fmt.Errorf("completed reinstall facts are incomplete")
	}
	if len(dataVolumeBackendIDs) != 0 {
		rows, err := tx.rw.QueryContext(ctx, `SELECT CASE WHEN storage_pool_id IS NOT NULL
			THEN backend_object_id ELSE object_path END FROM volumes
			WHERE server_id = ? AND role = 'data' AND binding_generation = ? AND lifecycle = 'active'
			ORDER BY device_index`, intent.ServerID, intent.Generation)
		if err != nil {
			return ReinstallCompletionResult{}, err
		}
		stored := make([]string, 0, len(dataVolumeBackendIDs))
		for rows.Next() {
			var objectID string
			if err := rows.Scan(&objectID); err != nil {
				_ = rows.Close()
				return ReinstallCompletionResult{}, err
			}
			stored = append(stored, objectID)
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return ReinstallCompletionResult{}, err
		}
		if err := rows.Close(); err != nil {
			return ReinstallCompletionResult{}, err
		}
		if !slices.Equal(stored, dataVolumeBackendIDs) {
			return ReinstallCompletionResult{}, fmt.Errorf("completed data Volume facts differ")
		}
	}
	server, err := tx.GetServer(ctx, intent.ServerID)
	if err != nil {
		return ReinstallCompletionResult{}, err
	}
	return ReinstallCompletionResult{Operation: operation, Server: server, Binding: binding, Reused: true}, nil
}

// releaseRejectedReinstall is valid only for the Node's initial, known
// provider_rejected phase. No destroy was accepted, so only replacement
// reservations owned by this Operation are released.
func (tx *PlatformTx) releaseRejectedReinstall(ctx context.Context, operationID domain.OperationID) error {
	intent, err := tx.getBindingIntent(ctx, operationID)
	if err != nil {
		return err
	}
	if intent.State != domain.BindingIntentReserved && intent.State != domain.BindingIntentUncertain {
		return fmt.Errorf("%w: reinstall intent is not releasable", ErrConflict)
	}
	now := databaseTime(tx.now)
	if _, err := tx.rw.ExecContext(ctx, `DELETE FROM volume_image_refs
		WHERE volume_id IN (SELECT id FROM volumes WHERE operation_id = ? AND lifecycle = 'reserved')`,
		operationID); err != nil {
		return dbError(err)
	}
	updates := []struct {
		query string
		args  []any
		name  string
	}{
		{`UPDATE nic_placements SET state = 'released', released_at = ?
		  WHERE operation_id = ? AND state IN ('reserved', 'uncertain')`, []any{now, operationID}, "NIC placement"},
		{`UPDATE resource_reservations SET state = 'released', updated_at = ?, released_at = ?
		  WHERE operation_id = ? AND state IN ('reserved', 'uncertain')`, []any{now, now, operationID}, "resource reservation"},
		{`UPDATE volumes SET lifecycle = 'released', deleted_at = ?, updated_at = ?
		  WHERE operation_id = ? AND lifecycle = 'reserved'`, []any{now, now, operationID}, "Volume reservation"},
		{`UPDATE binding_intents SET state = 'released', updated_at = ?, released_at = ?
		  WHERE operation_id = ? AND state IN ('reserved', 'uncertain')`, []any{now, now, operationID}, "Binding intent"},
	}
	for _, update := range updates {
		result, err := tx.rw.ExecContext(ctx, update.query, update.args...)
		if err != nil {
			return dbError(err)
		}
		if err := requireChanged(result); err != nil {
			return fmt.Errorf("%w: replacement %s is unavailable", ErrConflict, update.name)
		}
	}
	if err := tx.expirePendingGuestCredential(ctx, operationID); err != nil {
		return err
	}
	if intent.State == domain.BindingIntentUncertain {
		_, err := tx.ActivateServer(ctx, intent.ServerID)
		return err
	}
	return nil
}

func (tx *PlatformTx) markReinstallUncertain(ctx context.Context, operationID domain.OperationID) error {
	intent, err := tx.getBindingIntent(ctx, operationID)
	if err != nil {
		return err
	}
	now := databaseTime(tx.now)
	if _, err := tx.rw.ExecContext(ctx, `UPDATE binding_intents SET state = 'uncertain', updated_at = ?
		WHERE operation_id = ? AND state = 'reserved'`, now, operationID); err != nil {
		return dbError(err)
	}
	if _, err := tx.rw.ExecContext(ctx, `UPDATE resource_reservations SET state = 'uncertain', updated_at = ?
		WHERE operation_id = ? AND state = 'reserved'`, now, operationID); err != nil {
		return dbError(err)
	}
	if _, err := tx.rw.ExecContext(ctx, `UPDATE nic_placements SET state = 'uncertain'
		WHERE operation_id = ? AND state = 'reserved'`, operationID); err != nil {
		return dbError(err)
	}
	_, err = tx.MarkServerError(ctx, intent.ServerID)
	return err
}

func (tx *PlatformTx) reserveReinstallNICPlacements(ctx context.Context, operationID domain.OperationID,
	serverID domain.ServerID, hostID domain.HostID, generation uint64,
	attachments []domain.NetworkAttachmentSpec) error {
	if generation < 2 {
		return fmt.Errorf("%w: replacement Binding generation is invalid", ErrInvalid)
	}
	current, ids, err := currentInstallNetworks(ctx, tx.rw, serverID)
	if err != nil {
		return err
	}
	if !slices.Equal(current, attachments) {
		return fmt.Errorf("%w: replacement Profile networks differ from the current Server", ErrConflict)
	}
	for index, nicID := range ids {
		attachment := current[index]
		placement, err := verifiedCurrentNICPlacement(ctx, tx.rw, nicID, hostID, generation-1)
		if err != nil {
			return err
		}
		result, err := tx.rw.ExecContext(ctx, `INSERT INTO nic_placements (
				nic_id, network_id, binding_generation, host_id, bridge_name, vlan_id,
				capability_revision, state, operation_id, created_at
			) VALUES (?, ?, ?, ?, ?, ?, ?, 'reserved', ?, ?)`, nicID, attachment.NetworkID, generation, hostID,
			placement.Bridge, nullableUint16(placement.VLANID), placement.Revision,
			operationID, databaseTime(tx.now))
		if err != nil {
			return dbError(err)
		}
		if err := requireChanged(result); err != nil {
			return fmt.Errorf("%w: replacement NIC placement is unavailable", ErrConflict)
		}
	}
	return nil
}
