package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/netip"
	"slices"
	"strings"
	"time"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/nodeproto"
)

// CreateVolumeChangeIntent records one stopped-instance data-disk transition.
// Backend identities are never accepted from the caller.
func (s *Platform) CreateVolumeChangeIntent(ctx context.Context, create domain.OperationCreate,
	intent domain.ChangeVolumeIntent) (domain.Operation, bool, error) {
	var operation domain.Operation
	var reused bool
	err := s.Write(ctx, func(tx *PlatformTx) error {
		var err error
		operation, reused, err = tx.submitHardwareChange(ctx, create, nil, func() (domain.Operation, bool, error) {
			return tx.createVolumeChangeIntent(ctx, create, intent)
		})
		return err
	})
	if err != nil {
		return domain.Operation{}, false, err
	}
	return operation, reused, nil
}

func (tx *PlatformTx) createVolumeChangeIntent(ctx context.Context, create domain.OperationCreate,
	intent domain.ChangeVolumeIntent) (domain.Operation, bool, error) {
	serverID, err := singleServerResource(create.Resources)
	if err != nil {
		return domain.Operation{}, false, err
	}
	binding, _, providerValue, err := tx.requireMutationTarget(ctx, serverID,
		create.BindingGeneration, domain.CapabilityStorageWrite)
	if err != nil {
		return domain.Operation{}, false, err
	}
	stableInput := append([]byte(nil), create.Input...)
	var volume domain.Volume
	switch intent.Change {
	case domain.VolumeCreateAttach:
		if intent.VolumeID != "" || intent.Storage.Validate() != nil || intent.SizeBytes < 1<<20 ||
			intent.SizeBytes > 1<<50 || uint64(intent.SizeBytes)%(1<<20) != 0 || intent.DeleteMode != "" {
			return domain.Operation{}, false, fmt.Errorf("%w: new data Volume intent is invalid", ErrInvalid)
		}
		if err := tx.validRuntimeVolumeStorage(ctx, intent.Storage, providerValue, binding); err != nil {
			return domain.Operation{}, false, err
		}
		if err := tx.requirePlanStorage(ctx, serverID, intent.SizeBytes); err != nil {
			return domain.Operation{}, false, err
		}
		if err := tx.requireStorageCapacity(ctx, intent.Storage, intent.SizeBytes); err != nil {
			return domain.Operation{}, false, err
		}
		device, err := tx.nextDataVolumeDevice(ctx, serverID)
		if err != nil {
			return domain.Operation{}, false, err
		}
		id, err := newID("volume")
		if err != nil {
			return domain.Operation{}, false, err
		}
		marker, err := newID("volume-marker")
		if err != nil {
			return domain.Operation{}, false, err
		}
		intent.VolumeID, intent.DeviceIndex = id, device
		format := "pve_managed"
		if providerValue.Kind == domain.ProviderKindNativeQEMU {
			format = "qcow2"
		}
		volume = domain.Volume{ID: id, ServerID: serverID, Storage: intent.Storage,
			OwnershipMarker: marker, Format: format, Role: "data", DeviceIndex: device,
			SizeBytes: intent.SizeBytes, Lifecycle: domain.VolumeLifecycleReserved}
		create.Resources = append(create.Resources,
			domain.ResourceRef{Kind: domain.ResourceKindVolume, ID: id}, storageResource(intent.Storage))
		create.Locks = append(create.Locks, domain.OperationLock{Resource: domain.ResourceRef{Kind: domain.ResourceKindVolume, ID: id}, Generation: binding.Generation})
	case domain.VolumeAttach, domain.VolumeDetach, domain.VolumeDelete:
		if intent.VolumeID == "" || intent.Storage != (domain.StorageRef{}) || intent.SizeBytes != 0 || intent.DeviceIndex != 0 {
			return domain.Operation{}, false, fmt.Errorf("%w: existing data Volume intent is invalid", ErrInvalid)
		}
		if intent.Change == domain.VolumeDelete {
			if intent.DeleteMode.Validate() != nil {
				return domain.Operation{}, false, fmt.Errorf("%w: Volume delete mode is invalid", ErrInvalid)
			}
		} else if intent.DeleteMode != "" {
			return domain.Operation{}, false, fmt.Errorf("%w: Volume delete mode is only valid for deletion", ErrInvalid)
		}
		volume, err = tx.getVolume(ctx, intent.VolumeID)
		if err != nil {
			return domain.Operation{}, false, err
		}
		if volume.ServerID != serverID || volume.Role != "data" ||
			volume.BindingGeneration != binding.Generation || volume.PendingSizeBytes != nil {
			return domain.Operation{}, false, fmt.Errorf("%w: data Volume does not belong to the current Binding", ErrConflict)
		}
		if intent.Change == domain.VolumeAttach && volume.Lifecycle != domain.VolumeLifecycleDetached ||
			intent.Change == domain.VolumeDetach && volume.Lifecycle != domain.VolumeLifecycleActive ||
			intent.Change == domain.VolumeDelete && volume.Lifecycle != domain.VolumeLifecycleDetached {
			return domain.Operation{}, false, fmt.Errorf("%w: data Volume lifecycle does not allow the transition", ErrConflict)
		}
		if intent.Change == domain.VolumeDelete {
			if err := tx.requireVolumeDeleteMode(ctx, volume, intent.DeleteMode); err != nil {
				return domain.Operation{}, false, err
			}
		}
		intent.Storage, intent.SizeBytes, intent.DeviceIndex = volume.Storage, volume.SizeBytes, volume.DeviceIndex
	default:
		return domain.Operation{}, false, fmt.Errorf("%w: data Volume change is invalid", ErrInvalid)
	}
	if binding.Native != nil {
		state, err := tx.nativeConfigState(ctx, serverID)
		if err != nil {
			return domain.Operation{}, false, err
		}
		if state.Committed.BindingGeneration != binding.Generation {
			return domain.Operation{}, false, fmt.Errorf("%w: Native configuration Binding changed", ErrConflict)
		}
		if _, err := tx.nativeVolumeChangeAttachment(ctx, state.Committed.Config,
			intent.Change, volume); err != nil {
			return domain.Operation{}, false, err
		}
	}
	resolved, err := json.Marshal(intent)
	if err != nil {
		return domain.Operation{}, false, err
	}
	create.Input, create.IdempotencyInput = resolved, stableInput
	operation, reused, err := tx.CreateOperation(ctx, create)
	if err != nil {
		return domain.Operation{}, false, err
	}
	if reused {
		return operation, reused, nil
	}
	if intent.Change == domain.VolumeCreateAttach {
		volume.OperationID = operation.ID
		_, err = tx.reserveVolumeAt(ctx, operation.ID, volume.ServerID, volume.Storage,
			volume.ID, volume.OwnershipMarker, volume.Format, volume.Role,
			volume.DeviceIndex, volume.SizeBytes)
	}
	if err != nil {
		return domain.Operation{}, false, err
	}
	return operation, reused, nil
}

func (tx *PlatformTx) requireVolumeDeleteMode(ctx context.Context, volume domain.Volume,
	mode domain.VolumeDeleteMode) error {
	if mode == domain.VolumeDeleteLogical {
		return nil
	}
	if mode != domain.VolumeDeleteDiscard || volume.Storage.LocationID == "" {
		return fmt.Errorf("%w: Volume delete mode is unsupported by this storage", ErrConflict)
	}
	var raw string
	if err := tx.rw.QueryRowContext(ctx, `SELECT qualification_json FROM storage_locations
		WHERE id = ? AND lifecycle = 'active'`, volume.Storage.LocationID).Scan(&raw); err != nil {
		if errorsIsNoRows(err) {
			return fmt.Errorf("%w: StorageLocation qualification is unavailable", ErrConflict)
		}
		return err
	}
	var qualification domain.StorageQualification
	if json.Unmarshal([]byte(raw), &qualification) != nil || qualification.Validate() != nil ||
		!qualification.Discard {
		return fmt.Errorf("%w: StorageLocation does not support discard", ErrConflict)
	}
	return nil
}

func (tx *PlatformTx) validRuntimeVolumeStorage(ctx context.Context, storage domain.StorageRef,
	providerValue domain.Provider, binding domain.ServerBinding) error {
	if storage.ProviderKind() != providerValue.Kind {
		return fmt.Errorf("%w: data Volume storage does not match the Provider", ErrInvalid)
	}
	if storage.LocationID != "" {
		location, err := tx.GetStorageLocation(ctx, storage.LocationID)
		if err != nil {
			return err
		}
		if location.ProviderID != providerValue.ID || location.HostID != binding.HostID ||
			location.Lifecycle != domain.ResourceLifecycleActive || !location.Active || binding.Native == nil {
			return fmt.Errorf("%w: Native data Volume location is unavailable on the current Host", ErrConflict)
		}
		return nil
	}
	pool, err := tx.GetStoragePool(ctx, storage.PoolID)
	if err != nil {
		return err
	}
	if providerValue.Kind != domain.ProviderKindPVE || binding.PVE == nil ||
		pool.ProviderID != providerValue.ID || pool.Lifecycle != domain.ResourceLifecycleActive ||
		!pool.Shared && (pool.HostID == nil || *pool.HostID != binding.HostID) {
		return fmt.Errorf("%w: PVE data Volume pool is unavailable on the current Host", ErrConflict)
	}
	required := "images"
	if binding.PVE.GuestType == domain.PVEGuestTypeLXC {
		required = "rootdir"
	}
	for _, capability := range pool.Capabilities {
		if capability == required {
			return nil
		}
	}
	return fmt.Errorf("%w: PVE data Volume pool lacks %s content", ErrConflict, required)
}

func (tx *PlatformTx) nextDataVolumeDevice(ctx context.Context, serverID domain.ServerID) (uint8, error) {
	rows, err := tx.rw.QueryContext(ctx, `SELECT device_index FROM volumes
		WHERE server_id = ? AND role = 'data' AND lifecycle NOT IN ('released', 'deleted')`, serverID)
	if err != nil {
		return 0, err
	}
	defer rows.Close()
	used := make(map[uint8]struct{}, 15)
	for rows.Next() {
		var index uint8
		if err := rows.Scan(&index); err != nil {
			return 0, err
		}
		used[index] = struct{}{}
	}
	if err := rows.Err(); err != nil {
		return 0, err
	}
	for index := uint8(1); index <= 15; index++ {
		if _, exists := used[index]; !exists {
			return index, nil
		}
	}
	return 0, fmt.Errorf("%w: Server data Volume slots are exhausted", ErrConflict)
}

// CreateNICChangeIntent records one stopped-instance NIC transition. New MAC,
// IP and placement facts are reserved in the same transaction as the Operation.
func (s *Platform) CreateNICChangeIntent(ctx context.Context, create domain.OperationCreate,
	intent domain.ChangeNICIntent) (domain.Operation, bool, error) {
	var operation domain.Operation
	var reused bool
	err := s.Write(ctx, func(tx *PlatformTx) error {
		var err error
		operation, reused, err = tx.submitHardwareChange(ctx, create, nil, func() (domain.Operation, bool, error) {
			return tx.createNICChangeIntent(ctx, create, intent)
		})
		return err
	})
	if err != nil {
		return domain.Operation{}, false, err
	}
	return operation, reused, nil
}

func (tx *PlatformTx) createNICChangeIntent(ctx context.Context, create domain.OperationCreate,
	intent domain.ChangeNICIntent) (domain.Operation, bool, error) {
	serverID, err := singleServerResource(create.Resources)
	if err != nil {
		return domain.Operation{}, false, err
	}
	binding, _, providerValue, err := tx.requireMutationTarget(ctx, serverID,
		create.BindingGeneration, domain.CapabilityNetworkWrite)
	if err != nil {
		return domain.Operation{}, false, err
	}
	var nativeConfig *domain.NativeConfig
	if binding.Native != nil {
		state, err := tx.nativeConfigState(ctx, serverID)
		if err != nil {
			return domain.Operation{}, false, err
		}
		if state.Committed.BindingGeneration != binding.Generation {
			return domain.Operation{}, false, fmt.Errorf("%w: Native configuration Binding changed", ErrConflict)
		}
		nativeConfig = &state.Committed.Config
		if err := tx.checkNativeNetworkChange(ctx, *nativeConfig, intent); err != nil {
			return domain.Operation{}, false, err
		}
	}
	stableInput := append([]byte(nil), create.Input...)
	if binding.PVE != nil && (intent.Change == domain.NICCreate || intent.Change == domain.NICUpdate) && !intent.FirewallEnabled {
		return domain.Operation{}, false, fmt.Errorf("%w: PVE NIC anti-spoofing firewall cannot be disabled", ErrInvalid)
	}
	var nic domain.ServerNIC
	var allocation provisionNetworkAllocation
	switch intent.Change {
	case domain.NICCreate:
		if intent.NICID != "" || intent.NetworkID == "" {
			return domain.Operation{}, false, fmt.Errorf("%w: new NIC intent is invalid", ErrInvalid)
		}
		if intent.IPv6DelegationPrefixID != "" && intent.IPv6PrefixID == "" {
			return domain.Operation{}, false, fmt.Errorf("%w: IPv6 prefix delegation requires an IPv6 next-hop Prefix", ErrInvalid)
		}
		if providerValue.Kind == domain.ProviderKindPVE && intent.IPv6DelegationPrefixID != "" {
			return domain.Operation{}, false, fmt.Errorf("%w: PVE runtime NICs do not support IPv6 prefix delegation", ErrInvalid)
		}
		plan, err := tx.requirePlanNICCapacity(ctx, serverID)
		if err != nil {
			return domain.Operation{}, false, err
		}
		intent.Rate, err = tx.currentServerNICRatePolicy(ctx, serverID, intent.NetworkID)
		if err != nil {
			return domain.Operation{}, false, err
		}
		if err := tx.requirePlanNICPolicy(ctx, serverID, intent.Rate); err != nil {
			return domain.Operation{}, false, err
		}
		device, err := tx.nextNICDevice(ctx, serverID)
		if err != nil {
			return domain.Operation{}, false, err
		}
		allocation, err = tx.networkAllocation(ctx, int(device), plan.Networks[device], intent)
		if err != nil {
			return domain.Operation{}, false, err
		}
		id, err := newID("nic")
		if err != nil {
			return domain.Operation{}, false, err
		}
		textMAC, err := randomMAC()
		if err != nil {
			return domain.Operation{}, false, err
		}
		intent.NICID = domain.NICID(id)
		nic = domain.ServerNIC{ID: intent.NICID, ServerID: serverID,
			NetworkID: intent.NetworkID, DeviceIndex: device, MAC: textMAC,
			FirewallEnabled: intent.FirewallEnabled, Rate: intent.Rate,
			Lifecycle: domain.AllocationReserved}
		create.Resources = append(create.Resources,
			domain.ResourceRef{Kind: domain.ResourceKindNetworkInterface, ID: id})
		create.Locks = append(create.Locks, domain.OperationLock{Resource: domain.ResourceRef{Kind: domain.ResourceKindNetworkInterface, ID: id}, Generation: binding.Generation})
	case domain.NICUpdate, domain.NICReaddress, domain.NICAddressRelease,
		domain.NICIPv4BlockRelease, domain.NICDelete:
		if intent.NICID == "" || intent.NetworkID != "" ||
			intent.Change != domain.NICReaddress && (intent.IPv4PrefixID != "" ||
				intent.IPv6PrefixID != "" || intent.IPv6DelegationPrefixID != "") ||
			intent.Change == domain.NICReaddress && (intent.IPv4PrefixID == "" &&
				intent.IPv6PrefixID == "" || intent.IPv6DelegationPrefixID != "") ||
			intent.Change == domain.NICAddressRelease &&
				(intent.AssignmentID == "" || intent.IPv4BlockAllocationID != "") ||
			intent.Change == domain.NICIPv4BlockRelease &&
				(intent.IPv4BlockAllocationID == "" || intent.AssignmentID != "") ||
			intent.Change != domain.NICAddressRelease &&
				intent.Change != domain.NICIPv4BlockRelease &&
				(intent.AssignmentID != "" || intent.IPv4BlockAllocationID != "") {
			return domain.Operation{}, false, fmt.Errorf("%w: existing NIC intent is invalid", ErrInvalid)
		}
		nic, err = tx.getActiveServerNIC(ctx, serverID, intent.NICID, binding.Generation)
		if err != nil {
			return domain.Operation{}, false, err
		}
		if intent.Change == domain.NICDelete {
			var remaining bool
			if err := tx.rw.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM server_nics
				WHERE server_id = ? AND lifecycle = 'active' AND id <> ?)`, serverID, nic.ID).Scan(&remaining); err != nil {
				return domain.Operation{}, false, err
			}
			if !remaining {
				return domain.Operation{}, false, fmt.Errorf("%w: Server must retain at least one managed NIC", ErrConflict)
			}
		}
		intent.NetworkID = nic.NetworkID
		intent.Rate = nic.Rate
		if intent.Change == domain.NICUpdate && nic.FirewallEnabled == intent.FirewallEnabled {
			return domain.Operation{}, false, fmt.Errorf("%w: NIC policy contains no change", ErrInvalid)
		}
		if binding.PVE != nil && intent.Change == domain.NICUpdate {
			var assigned bool
			if err := tx.rw.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM ip_assignments
				WHERE nic_id = ? AND lifecycle = 'active')`, nic.ID).Scan(&assigned); err != nil {
				return domain.Operation{}, false, err
			}
			if !assigned {
				return domain.Operation{}, false, fmt.Errorf("%w: enabling PVE NIC isolation requires managed addresses", ErrConflict)
			}
		}
		if intent.Change == domain.NICReaddress {
			intent.FirewallEnabled = binding.PVE != nil || nic.FirewallEnabled
			plan, err := tx.currentServerPlan(ctx, serverID)
			if err != nil {
				return domain.Operation{}, false, err
			}
			if int(nic.DeviceIndex) >= len(plan.Networks) {
				return domain.Operation{}, false, fmt.Errorf("%w: NIC is outside the current Plan", ErrConflict)
			}
			allocation, err = tx.networkAllocation(ctx, int(nic.DeviceIndex), plan.Networks[nic.DeviceIndex], intent)
			if err != nil {
				return domain.Operation{}, false, err
			}
		} else if intent.Change == domain.NICAddressRelease {
			if err := tx.requireNICAddressRelease(ctx, nic.ID, intent.AssignmentID); err != nil {
				return domain.Operation{}, false, err
			}
		} else if intent.Change == domain.NICIPv4BlockRelease {
			if err := tx.requireNICIPv4BlockRelease(ctx, nic.ID,
				intent.IPv4BlockAllocationID, intent.IPv4UnitPrefix); err != nil {
				return domain.Operation{}, false, err
			}
		}
	default:
		return domain.Operation{}, false, fmt.Errorf("%w: NIC change is invalid", ErrInvalid)
	}
	if intent.Change == domain.NICCreate || intent.Change == domain.NICReaddress {
		host, err := tx.GetHost(ctx, binding.HostID)
		if err != nil {
			return domain.Operation{}, false, err
		}
		if err := tx.requireIPGroupsInZone(ctx, host.AvailabilityZoneID,
			intent.IPv4PrefixID, intent.IPv6PrefixID, intent.IPv6DelegationPrefixID); err != nil {
			return domain.Operation{}, false, err
		}
	}
	resolved, err := json.Marshal(intent)
	if err != nil {
		return domain.Operation{}, false, err
	}
	create.Input, create.IdempotencyInput = resolved, stableInput
	operation, reused, err := tx.CreateOperation(ctx, create)
	if err != nil {
		return domain.Operation{}, false, err
	}
	if reused {
		return operation, reused, nil
	}
	switch intent.Change {
	case domain.NICCreate:
		nic.ReservationOperationID = operation.ID
		if _, err := tx.reserveServerNIC(ctx, operation.ID, serverID, nic.NetworkID,
			nic.DeviceIndex, nic.FirewallEnabled, nic.Rate, nic.ID, nic.MAC); err != nil {
			return domain.Operation{}, false, err
		}
		if err := tx.reserveNICPlacement(ctx, operation.ID, nic.ID, nic.NetworkID,
			binding.HostID, binding.Generation); err != nil {
			return domain.Operation{}, false, err
		}
		if err := tx.reserveNICIPs(ctx, operation.ID, nic.ID,
			domain.NetworkAttachmentSpec{NetworkID: intent.NetworkID,
				IPv4PrefixID: intent.IPv4PrefixID, IPv6PrefixID: intent.IPv6PrefixID,
				IPv6DelegationPrefixID: intent.IPv6DelegationPrefixID}, allocation); err != nil {
			return domain.Operation{}, false, err
		}
	case domain.NICReaddress:
		if allocation.IPv424Units != 0 {
			if _, err := tx.ReserveIPv4Units(ctx, operation.ID, nic.ID,
				intent.IPv4PrefixID, allocation.IPv424Units); err != nil {
				return domain.Operation{}, false, err
			}
		}
		if allocation.IPv4Addresses > 0 {
			if err := tx.reserveReplacementIPs(ctx, operation.ID, nic.ID,
				intent.IPv4PrefixID, int(allocation.IPv4Addresses)); err != nil {
				return domain.Operation{}, false, err
			}
		}
		if allocation.IPv6 {
			if err := tx.reserveReplacementIPs(ctx, operation.ID, nic.ID,
				intent.IPv6PrefixID, 1); err != nil {
				return domain.Operation{}, false, err
			}
		}
	}
	if nativeConfig != nil {
		before, after, err := tx.nicChangeRuntimeStates(ctx, intent, binding.Generation, operation.ID)
		if err != nil {
			return domain.Operation{}, false, err
		}
		if _, _, err := nativeNICChangeAttachments(*nativeConfig,
			intent.Change, before, after); err != nil {
			return domain.Operation{}, false, err
		}
	}
	return operation, reused, nil
}

func (tx *PlatformTx) currentServerNICRatePolicy(ctx context.Context, serverID domain.ServerID,
	networkID domain.NetworkID) (domain.NICRatePolicy, error) {
	var raw string
	if err := tx.rw.QueryRowContext(ctx, `SELECT rate_policy_json FROM server_nics
		WHERE server_id = ? AND lifecycle = 'active'
		ORDER BY CASE WHEN network_id = ? THEN 0 ELSE 1 END, device_index LIMIT 1`,
		serverID, networkID).Scan(&raw); err != nil {
		if errorsIsNoRows(err) {
			return domain.NICRatePolicy{}, fmt.Errorf("%w: Server has no NIC policy to inherit", ErrConflict)
		}
		return domain.NICRatePolicy{}, err
	}
	return decodeNICRatePolicy(raw)
}

func (tx *PlatformTx) requirePlanNICPolicy(ctx context.Context, serverID domain.ServerID,
	rate domain.NICRatePolicy) error {
	spec, err := tx.currentServerPlan(ctx, serverID)
	if err != nil {
		return err
	}
	if !rate.Within(spec.QoS.NIC) {
		return fmt.Errorf("%w: NIC rate policy exceeds the current Plan", ErrConflict)
	}
	return nil
}

func (tx *PlatformTx) requirePlanNICCapacity(ctx context.Context,
	serverID domain.ServerID) (domain.PlanSpec, error) {
	spec, err := tx.currentServerPlan(ctx, serverID)
	if err != nil {
		return domain.PlanSpec{}, err
	}
	var current uint16
	if err := tx.rw.QueryRowContext(ctx, `SELECT COUNT(*) FROM server_nics
		WHERE server_id = ? AND lifecycle <> 'released'`, serverID).Scan(&current); err != nil {
		return domain.PlanSpec{}, err
	}
	if current >= spec.Resources.NICs {
		return domain.PlanSpec{}, fmt.Errorf("%w: NIC count exceeds the current Plan", ErrConflict)
	}
	return spec, nil
}

func (tx *PlatformTx) nextNICDevice(ctx context.Context, serverID domain.ServerID) (uint8, error) {
	rows, err := tx.rw.QueryContext(ctx, `SELECT device_index FROM server_nics
		WHERE server_id = ? AND lifecycle <> 'released'`, serverID)
	if err != nil {
		return 0, err
	}
	defer rows.Close()
	used := make(map[uint8]struct{}, 8)
	for rows.Next() {
		var index uint8
		if err := rows.Scan(&index); err != nil {
			return 0, err
		}
		used[index] = struct{}{}
	}
	if err := rows.Err(); err != nil {
		return 0, err
	}
	for index := uint8(0); index < 8; index++ {
		if _, exists := used[index]; !exists {
			return index, nil
		}
	}
	return 0, fmt.Errorf("%w: Server NIC slots are exhausted", ErrConflict)
}

func (tx *PlatformTx) getActiveServerNIC(ctx context.Context, serverID domain.ServerID,
	nicID domain.NICID, generation uint64) (domain.ServerNIC, error) {
	var nic domain.ServerNIC
	var rawMAC databaseMAC
	var rawRate string
	var createdAt time.Time
	var activatedAt sql.NullTime
	err := tx.rw.QueryRowContext(ctx, `SELECT nic.id, nic.network_id, nic.device_index,
		nic.mac, nic.firewall_enabled, nic.rate_policy_json, nic.reservation_operation_id,
		nic.created_at, nic.activated_at FROM server_nics nic
		JOIN nic_placements placement ON placement.nic_id = nic.id
		  AND placement.binding_generation = ? AND placement.state = 'active'
		WHERE nic.id = ? AND nic.server_id = ? AND nic.lifecycle = 'active'`,
		generation, nicID, serverID).Scan(&nic.ID, &nic.NetworkID, &nic.DeviceIndex,
		&rawMAC, &nic.FirewallEnabled, &rawRate, &nic.ReservationOperationID,
		&createdAt, &activatedAt)
	if err != nil {
		if errorsIsNoRows(err) {
			return domain.ServerNIC{}, ErrNotFound
		}
		return domain.ServerNIC{}, err
	}
	nic.ServerID, nic.MAC, nic.Lifecycle = serverID, rawMAC.String(), domain.AllocationActive
	nic.Rate, err = decodeNICRatePolicy(rawRate)
	if err == nil {
		nic.CreatedAt, err = readTime(createdAt)
	}
	if err == nil {
		nic.ActivatedAt, err = timePtr(activatedAt)
	}
	return nic, err
}

func (tx *PlatformTx) requireNICAddressRelease(ctx context.Context, nicID domain.NICID,
	assignmentID string) error {
	var exists bool
	if err := tx.rw.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM ip_assignments
		WHERE id = ? AND nic_id = ? AND lifecycle = 'active'
		  AND ipv4_block_allocation_id IS NOT NULL)`, assignmentID, nicID).Scan(&exists); err != nil {
		return err
	}
	if !exists {
		return fmt.Errorf("%w: active NIC address is unavailable", ErrConflict)
	}
	return nil
}

func (tx *PlatformTx) requireNICIPv4BlockRelease(ctx context.Context, nicID domain.NICID,
	allocationID, unitPrefix string) error {
	if unitPrefix != "" {
		prefix, err := netip.ParsePrefix(unitPrefix)
		if err != nil || !prefix.Addr().Is4() || prefix.Bits() != 24 || prefix != prefix.Masked() {
			return fmt.Errorf("%w: a canonical IPv4 /24 prefix is required", ErrInvalid)
		}
	}
	var exists bool
	if err := tx.rw.QueryRowContext(ctx, `SELECT EXISTS(
		SELECT 1 FROM ipv4_block_allocations
		WHERE id = ? AND nic_id = ? AND lifecycle = 'active'
		  AND (? = '' OR EXISTS (SELECT 1 FROM ipv4_block_allocation_units unit
		    WHERE unit.allocation_id = ipv4_block_allocations.id
		      AND unit.unit_prefix = NULLIF(?, '')::cidr AND unit.released_at IS NULL))
	)`, allocationID, nicID, unitPrefix, unitPrefix).Scan(&exists); err != nil {
		return err
	}
	if !exists {
		return fmt.Errorf("%w: active IPv4 block is unavailable", ErrConflict)
	}
	return nil
}

func (tx *PlatformTx) requireMutationTarget(ctx context.Context, serverID domain.ServerID,
	generation uint64, capability domain.Capability) (domain.ServerBinding, domain.Host, domain.Provider, error) {
	binding, err := tx.CurrentBinding(ctx, serverID)
	if err != nil {
		return domain.ServerBinding{}, domain.Host{}, domain.Provider{}, err
	}
	host, err := tx.GetHost(ctx, binding.HostID)
	if err != nil {
		return domain.ServerBinding{}, domain.Host{}, domain.Provider{}, err
	}
	providerValue, err := tx.GetProvider(ctx, binding.ProviderID)
	if err != nil {
		return domain.ServerBinding{}, domain.Host{}, domain.Provider{}, err
	}
	expectedProfile := domain.NodeProfileNativeQEMU
	if providerValue.Kind == domain.ProviderKindPVE {
		expectedProfile = domain.NodeProfilePVE
	}
	if binding.Generation != generation || (binding.PVE == nil) == (binding.Native == nil) ||
		binding.PVE != nil && providerValue.Kind != domain.ProviderKindPVE ||
		binding.Native != nil && providerValue.Kind != domain.ProviderKindNativeQEMU ||
		providerValue.State != domain.ProviderStateActive || host.Profile != expectedProfile ||
		host.ProviderID != providerValue.ID || host.Lifecycle != domain.HostLifecycleEnrolled ||
		host.Maintenance || host.InstallationID == "" || !host.Capabilities.Has(capability) ||
		!providerValue.Capabilities.Has(capability) {
		return domain.ServerBinding{}, domain.Host{}, domain.Provider{},
			fmt.Errorf("%w: current resource target lacks the required capability", ErrConflict)
	}
	return binding, host, providerValue, nil
}

func validStoredPVEVolumeID(value, storage string) bool {
	return len(value) > len(storage)+1 && len(value) <= 512 && strings.HasPrefix(value, storage+":") &&
		strings.TrimSpace(value) == value && !strings.ContainsAny(value, "\x00\r\n") && !strings.Contains(value, "..")
}

type currentIPConfigs struct {
	ipv4PrefixID, ipv6PrefixID string
	ipv4                       *nodeproto.PVEIPConfig
	additionalIPv4             []nodeproto.PVEIPConfig
	ipv4Blocks                 []nodeproto.IPv4Block
	ipv6                       *nodeproto.PVEIPConfig
	routedIPv6                 []nodeproto.PVEIPConfig
}

func (ips currentIPConfigs) apply(nic *nodeproto.PVEProvisionNIC) {
	nic.IPv4, nic.AdditionalIPv4, nic.IPv4Blocks = ips.ipv4, ips.additionalIPv4, ips.ipv4Blocks
	nic.IPv6, nic.RoutedIPv6 = ips.ipv6, ips.routedIPv6
}

func (ips currentIPConfigs) replace(nic *nodeproto.PVEProvisionNIC) {
	if ips.ipv4 != nil {
		nic.IPv4, nic.AdditionalIPv4, nic.IPv4Blocks = ips.ipv4, ips.additionalIPv4, ips.ipv4Blocks
	}
	if ips.ipv6 != nil {
		nic.IPv6 = ips.ipv6
	}
}

func readNICIPConfigs(ctx context.Context, queryer sqlRowsQueryer, nicID domain.NICID,
	networkID domain.NetworkID, lifecycle string, operationID domain.OperationID) (currentIPConfigs, error) {
	var result currentIPConfigs
	rows, err := queryer.QueryContext(ctx, `SELECT prefix.id, prefix.family, COALESCE(prefix.delegated_prefix_length, masklen(prefix.prefix)),
		prefix.allocation_mode,
		prefix.gateway, assignment.address, assignment.ipv4_block_allocation_id
		FROM ip_assignments assignment
		JOIN network_prefixes prefix ON prefix.id = assignment.prefix_id
		WHERE assignment.nic_id = ? AND assignment.network_id = ? AND assignment.lifecycle = ?
		  AND (? = '' OR assignment.reservation_operation_id = ?)
		ORDER BY prefix.family, assignment.address`, nicID, networkID, lifecycle, operationID, operationID)
	if err != nil {
		return result, err
	}
	defer rows.Close()
	for rows.Next() {
		var prefixID string
		var family, prefixLength int
		var mode domain.IPAllocationMode
		var gateway, address []byte
		var blockID sql.NullString
		if err := rows.Scan(&prefixID, &family, &prefixLength, &mode, &gateway, &address, &blockID); err != nil {
			return result, err
		}
		config, err := assignmentIPConfig(family, prefixLength, gateway, address, blockID.Valid)
		if err != nil {
			return result, err
		}
		if mode == domain.IPAllocationPrefixDelegation {
			result.routedIPv6 = append(result.routedIPv6, config)
		} else if family == 4 && result.ipv4 == nil {
			result.ipv4, result.ipv4PrefixID = &config, prefixID
		} else if family == 4 && result.ipv4PrefixID == prefixID {
			config.Gateway = ""
			result.additionalIPv4 = append(result.additionalIPv4, config)
		} else if family == 6 && !blockID.Valid && result.ipv6 == nil {
			result.ipv6, result.ipv6PrefixID = &config, prefixID
		} else {
			return result, fmt.Errorf("stored NIC address family or pool is inconsistent")
		}
	}
	if err := rows.Err(); err != nil {
		return result, err
	}
	if err := rows.Close(); err != nil {
		return result, err
	}
	result.ipv4Blocks, err = loadNICIPv4Blocks(ctx, queryer, nicID, lifecycle, string(operationID))
	return result, err
}

func (tx *PlatformTx) runtimeNIC(ctx context.Context, nicID domain.NICID,
	generation uint64, lifecycle, placementState string) (nodeproto.PVEProvisionNIC, error) {
	var nic nodeproto.PVEProvisionNIC
	var rawMAC databaseMAC
	var networkID domain.NetworkID
	var rawRate string
	var vlan sql.NullInt64
	err := tx.rw.QueryRowContext(ctx, `SELECT nic.network_id, nic.device_index, nic.mac, nic.firewall_enabled,
		nic.rate_policy_json, placement.bridge_name, placement.vlan_id
		FROM server_nics nic JOIN nic_placements placement ON placement.nic_id = nic.id
		  AND placement.binding_generation = ? AND placement.state = ?
		WHERE nic.id = ? AND nic.lifecycle = ?`, generation, placementState, nicID, lifecycle).Scan(
		&networkID, &nic.DeviceIndex, &rawMAC, &nic.Firewall, &rawRate, &nic.Bridge, &vlan)
	if err != nil {
		return nodeproto.PVEProvisionNIC{}, err
	}
	nic.NICID, nic.MAC = nicID, rawMAC.String()
	nic.Rate, err = decodeNICRatePolicy(rawRate)
	if err != nil {
		return nodeproto.PVEProvisionNIC{}, err
	}
	if vlan.Valid {
		value := uint16(vlan.Int64)
		nic.VLANID = &value
	}
	addresses, err := readNICIPConfigs(ctx, tx.rw, nicID, networkID, lifecycle, "")
	if err != nil {
		return nodeproto.PVEProvisionNIC{}, err
	}
	addresses.apply(&nic)
	return nic, nil
}

func (tx *PlatformTx) nicChangeRuntimeStates(ctx context.Context, intent domain.ChangeNICIntent,
	generation uint64, operationID domain.OperationID) (*nodeproto.PVEProvisionNIC,
	*nodeproto.PVEProvisionNIC, error) {
	switch intent.Change {
	case domain.NICCreate:
		after, err := tx.runtimeNIC(ctx, intent.NICID, generation, "reserved", "reserved")
		return nil, &after, err
	case domain.NICUpdate, domain.NICReaddress, domain.NICAddressRelease,
		domain.NICIPv4BlockRelease, domain.NICDelete:
		before, err := tx.runtimeNIC(ctx, intent.NICID, generation, "active", "active")
		if err != nil {
			if errorsIsNoRows(err) {
				return nil, nil, fmt.Errorf("%w: current NIC revision changed", ErrConflict)
			}
			return nil, nil, err
		}
		if intent.Change == domain.NICDelete {
			return &before, nil, nil
		}
		after := cloneRuntimeNIC(before)
		if intent.Change == domain.NICUpdate {
			after.Firewall, after.Rate = intent.FirewallEnabled, intent.Rate
			return &before, &after, nil
		}
		if intent.Change == domain.NICAddressRelease {
			var raw []byte
			if err := tx.rw.QueryRowContext(ctx, `SELECT address FROM ip_assignments
				WHERE id = ? AND nic_id = ? AND lifecycle = 'active'`,
				intent.AssignmentID, intent.NICID).Scan(&raw); err != nil {
				return nil, nil, err
			}
			address, ok := parseDBAddress(raw)
			if !ok || !removeRuntimeAddress(&after, address.Unmap()) {
				return nil, nil, fmt.Errorf("stored NIC address removal is invalid")
			}
			return &before, &after, nil
		}
		if intent.Change == domain.NICIPv4BlockRelease {
			if !removeRuntimeIPv4Block(&after, intent.IPv4BlockAllocationID, intent.IPv4UnitPrefix) {
				return nil, nil, fmt.Errorf("stored IPv4 block removal is invalid")
			}
			return &before, &after, nil
		}
		replacement, err := readNICIPConfigs(ctx, tx.rw, intent.NICID, intent.NetworkID, "reserved", operationID)
		if err != nil {
			return nil, nil, err
		}
		if replacement.ipv4 == nil && replacement.ipv6 == nil {
			return nil, nil, fmt.Errorf("%w: replacement NIC address reservation is unavailable", ErrConflict)
		}
		after.Firewall = before.Firewall || intent.FirewallEnabled
		replacement.replace(&after)
		return &before, &after, nil
	default:
		return nil, nil, fmt.Errorf("%w: NIC change is invalid", ErrInvalid)
	}
}

func cloneRuntimeNIC(nic nodeproto.PVEProvisionNIC) nodeproto.PVEProvisionNIC {
	nic.AdditionalIPv4 = slices.Clone(nic.AdditionalIPv4)
	nic.IPv4Blocks = slices.Clone(nic.IPv4Blocks)
	for index := range nic.IPv4Blocks {
		nic.IPv4Blocks[index].Units = slices.Clone(nic.IPv4Blocks[index].Units)
	}
	return nic
}

func removeRuntimeAddress(nic *nodeproto.PVEProvisionNIC, address netip.Addr) bool {
	if address.Is6() && !address.Is4In6() {
		if nic.IPv6 == nil || nic.IPv6.Address != address.String() {
			return false
		}
		nic.IPv6 = nil
		return true
	}
	if !address.Is4() || nic.IPv4 == nil {
		return false
	}
	gateway := nic.IPv4.Gateway
	removed := false
	configs := make([]nodeproto.PVEIPConfig, 0, len(nic.AdditionalIPv4)+1)
	for _, config := range append([]nodeproto.PVEIPConfig{*nic.IPv4}, nic.AdditionalIPv4...) {
		if config.Address == address.String() {
			removed = true
			continue
		}
		configs = append(configs, config)
	}
	if !removed {
		return false
	}
	setRuntimeIPv4(nic, configs, gateway)
	for index := len(nic.IPv4Blocks) - 1; index >= 0; index-- {
		if runtimeBlockHasAddress(nic.IPv4Blocks[index], configs) {
			continue
		}
		nic.IPv4Blocks = slices.Delete(nic.IPv4Blocks, index, index+1)
	}
	return true
}

func removeRuntimeIPv4Block(nic *nodeproto.PVEProvisionNIC, allocationID, unitPrefix string) bool {
	index := slices.IndexFunc(nic.IPv4Blocks, func(block nodeproto.IPv4Block) bool {
		return block.AllocationID == allocationID
	})
	if index < 0 {
		return false
	}
	block := nic.IPv4Blocks[index]
	if unitPrefix != "" {
		unit := slices.IndexFunc(block.Units, func(unit nodeproto.IPv4BlockUnit) bool { return unit.Prefix == unitPrefix })
		if unit < 0 {
			return false
		}
		block.Units = []nodeproto.IPv4BlockUnit{block.Units[unit]}
	}
	gateway := ""
	if nic.IPv4 != nil {
		gateway = nic.IPv4.Gateway
	}
	configs := make([]nodeproto.PVEIPConfig, 0, len(nic.AdditionalIPv4)+1)
	if nic.IPv4 != nil {
		for _, config := range append([]nodeproto.PVEIPConfig{*nic.IPv4}, nic.AdditionalIPv4...) {
			address, err := netip.ParseAddr(config.Address)
			if err != nil || !runtimeBlockContains(block, address) {
				configs = append(configs, config)
			}
		}
	}
	if unitPrefix == "" || len(nic.IPv4Blocks[index].Units) == 1 {
		nic.IPv4Blocks = slices.Delete(nic.IPv4Blocks, index, index+1)
	} else {
		nic.IPv4Blocks[index].Units = slices.DeleteFunc(nic.IPv4Blocks[index].Units,
			func(unit nodeproto.IPv4BlockUnit) bool { return unit.Prefix == unitPrefix })
	}
	setRuntimeIPv4(nic, configs, gateway)
	return true
}

func setRuntimeIPv4(nic *nodeproto.PVEProvisionNIC, configs []nodeproto.PVEIPConfig,
	fallbackGateway string) {
	if len(configs) == 0 {
		nic.IPv4, nic.AdditionalIPv4 = nil, nil
		return
	}
	primary := configs[0]
	primary.Gateway = runtimeIPv4Gateway(*nic, primary.Address, fallbackGateway)
	nic.IPv4 = &primary
	nic.AdditionalIPv4 = slices.Clone(configs[1:])
	for index := range nic.AdditionalIPv4 {
		nic.AdditionalIPv4[index].Gateway = ""
	}
}

func runtimeIPv4Gateway(nic nodeproto.PVEProvisionNIC, address, fallback string) string {
	parsed, err := netip.ParseAddr(address)
	if err != nil {
		return fallback
	}
	for _, block := range nic.IPv4Blocks {
		for _, unit := range block.Units {
			prefix, err := netip.ParsePrefix(unit.Prefix)
			if err == nil && prefix.Contains(parsed) {
				return unit.Gateway
			}
		}
	}
	return fallback
}

func runtimeBlockHasAddress(block nodeproto.IPv4Block,
	configs []nodeproto.PVEIPConfig) bool {
	for _, config := range configs {
		address, err := netip.ParseAddr(config.Address)
		if err == nil && runtimeBlockContains(block, address) {
			return true
		}
	}
	return false
}

func runtimeBlockContains(block nodeproto.IPv4Block, address netip.Addr) bool {
	for _, unit := range block.Units {
		prefix, err := netip.ParsePrefix(unit.Prefix)
		if err == nil && prefix.Contains(address) {
			return true
		}
	}
	return false
}

func (tx *PlatformTx) runtimeNICs(ctx context.Context, serverID domain.ServerID,
	generation uint64, lifecycle, placementState string) ([]nodeproto.PVEProvisionNIC, error) {
	rows, err := tx.rw.QueryContext(ctx, `SELECT nic.id FROM server_nics nic
		JOIN nic_placements placement ON placement.nic_id = nic.id
		  AND placement.binding_generation = ? AND placement.state = ?
		WHERE nic.server_id = ? AND nic.lifecycle = ? ORDER BY nic.device_index`,
		generation, placementState, serverID, lifecycle)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	ids := make([]domain.NICID, 0, 8)
	for rows.Next() {
		var id domain.NICID
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	nics := make([]nodeproto.PVEProvisionNIC, 0, len(ids))
	for _, id := range ids {
		nic, err := tx.runtimeNIC(ctx, id, generation, lifecycle, placementState)
		if err != nil {
			return nil, err
		}
		nics = append(nics, nic)
	}
	return nics, nil
}

func (tx *PlatformTx) checkNativeNetworkChange(ctx context.Context, config domain.NativeConfig, intent domain.ChangeNICIntent) error {
	if !intent.Change.UpdatesGuestNetwork() {
		return nil
	}
	if !nativeNICSeedManageable(config) {
		return fmt.Errorf("%w: Native boot-time network configuration is not manageable", ErrConflict)
	}
	if intent.Change == domain.NICReaddress {
		var custom bool
		if err := tx.rw.QueryRowContext(ctx, `SELECT EXISTS (
			SELECT FROM native_nic_security_policies p JOIN server_nics n ON n.id = p.nic_id
			WHERE p.nic_id = ? AND p.source_operation_id = n.reservation_operation_id
		)`, intent.NICID).Scan(&custom); err != nil {
			return err
		}
		if custom {
			return domain.ErrVirtFusionNativeFilters
		}
	}
	return nil
}

func nativeNICSeedManageable(config domain.NativeConfig) bool {
	return config.OSInit.Kind == "linux_cloud_init" && config.OSInit.DataSource == "nocloud" && nativeSeedManageable(config)
}

func nativeSeedManageable(config domain.NativeConfig) bool {
	if config.OSInit.Management.Level != domain.NativeManagementCanonical {
		return false
	}
	count := 0
	for _, disk := range config.Disks {
		if disk.Role == "cloud_init" {
			count++
			if disk.Management.Level != domain.NativeManagementCanonical || !disk.ReadOnly || disk.Format != "raw" {
				return false
			}
		}
	}
	return count == 1
}

func applyRuntimeNICChange(nics []nodeproto.PVEProvisionNIC, change domain.NICChange,
	before, after *nodeproto.PVEProvisionNIC) ([]nodeproto.PVEProvisionNIC, error) {
	updated := slices.Clone(nics)
	identity := after
	if identity == nil {
		identity = before
	}
	index := slices.IndexFunc(updated, func(nic nodeproto.PVEProvisionNIC) bool {
		return nic.NICID == identity.NICID
	})
	switch change {
	case domain.NICCreate:
		if index >= 0 || after == nil {
			return nil, fmt.Errorf("runtime NIC create conflicts")
		}
		updated = append(updated, *after)
	case domain.NICDelete:
		if index < 0 || before == nil {
			return nil, fmt.Errorf("runtime NIC delete conflicts")
		}
		updated = slices.Delete(updated, index, index+1)
	case domain.NICReaddress, domain.NICAddressRelease, domain.NICIPv4BlockRelease:
		if index < 0 || before == nil || after == nil || before.NICID != after.NICID ||
			before.DeviceIndex != after.DeviceIndex || before.MAC != after.MAC {
			return nil, fmt.Errorf("runtime NIC address change conflicts")
		}
		updated[index] = *after
	default:
		return nil, fmt.Errorf("runtime NIC seed transition is unsupported")
	}
	slices.SortFunc(updated, func(left, right nodeproto.PVEProvisionNIC) int {
		return int(left.DeviceIndex) - int(right.DeviceIndex)
	})
	return updated, nil
}

func (tx *PlatformTx) releaseActiveNIC(ctx context.Context, nicID domain.NICID, generation uint64) error {
	placement, err := tx.rw.ExecContext(ctx, `UPDATE nic_placements SET state = 'released', released_at = ?
		WHERE nic_id = ? AND binding_generation = ? AND state = 'active'`,
		databaseTime(tx.now), nicID, generation)
	if err != nil {
		return dbError(err)
	}
	if err := requireChanged(placement); err != nil {
		return fmt.Errorf("%w: active NIC placement changed", ErrConflict)
	}
	if _, err := tx.rw.ExecContext(ctx, `UPDATE ip_assignments SET lifecycle = 'released', released_at = ?
		WHERE nic_id = ? AND lifecycle = 'active'`, databaseTime(tx.now), nicID); err != nil {
		return dbError(err)
	}
	if _, err := tx.rw.ExecContext(ctx, `UPDATE prefix_delegations SET lifecycle = 'released', released_at = ?
		WHERE nic_id = ? AND lifecycle = 'active'`, databaseTime(tx.now), nicID); err != nil {
		return dbError(err)
	}
	if _, err := tx.rw.ExecContext(ctx, `UPDATE ipv4_block_allocation_units SET released_at = ?
		WHERE allocation_id IN (SELECT id FROM ipv4_block_allocations
			WHERE nic_id = ? AND lifecycle = 'active') AND released_at IS NULL`,
		databaseTime(tx.now), nicID); err != nil {
		return dbError(err)
	}
	if _, err := tx.rw.ExecContext(ctx, `UPDATE ipv4_block_allocations
		SET lifecycle = 'released', released_at = ?
		WHERE nic_id = ? AND lifecycle = 'active'`, databaseTime(tx.now), nicID); err != nil {
		return dbError(err)
	}
	nic, err := tx.rw.ExecContext(ctx, `UPDATE server_nics SET lifecycle = 'released', released_at = ?
		WHERE id = ? AND lifecycle = 'active'`, databaseTime(tx.now), nicID)
	if err != nil {
		return dbError(err)
	}
	if err := requireChanged(nic); err != nil {
		return fmt.Errorf("%w: active NIC changed", ErrConflict)
	}
	return nil
}
