package store

import (
	"context"
	"encoding/json"
	"fmt"
	"math/bits"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/nodeproto"
)

// RejectQueuedImport releases a rejected confirmation before any Node dispatch.
func (s *Platform) RejectQueuedImport(ctx context.Context, operationID domain.OperationID, code string) (domain.Operation, error) {
	var failed domain.Operation
	err := s.Write(ctx, func(tx *PlatformTx) error {
		operation, err := tx.GetOperation(ctx, operationID)
		if err != nil {
			return err
		}
		if operation.Type != domain.OperationTypeServerImport || operation.State != domain.OperationStateQueued {
			return fmt.Errorf("%w: queued import is required", ErrConflict)
		}
		var dispatched bool
		if err := tx.rw.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM operation_dispatches WHERE operation_id = ?)`, operationID).Scan(&dispatched); err != nil {
			return err
		}
		if dispatched {
			return fmt.Errorf("%w: import was already dispatched", ErrConflict)
		}
		if err := tx.releaseProvisioningWithoutBackend(ctx, operationID, "import_confirmation_changed"); err != nil {
			return err
		}
		failed, err = tx.FinishOperation(ctx, operationID, domain.OperationStateQueued, OperationFinish{
			State: domain.OperationStateFailed, Phase: "import_rejected", ErrorCode: code,
		})
		return err
	})
	return failed, err
}

// PVEImportCandidate is the bounded inventory identity an administrator may
// inspect. It contains no backend configuration or credential.
type PVEImportCandidate struct {
	InventoryID string               `json:"inventory_id"`
	ProviderID  domain.ProviderID    `json:"provider_id"`
	HostID      domain.HostID        `json:"host_id"`
	Kind        domain.ServerKind    `json:"kind"`
	PVE         domain.PVEBindingRef `json:"pve"`
	DisplayName string               `json:"display_name"`
	ObservedAt  time.Time            `json:"observed_at"`
}

// GetPVEImportCandidate returns only an unclaimed PVE backend.
func (s *Platform) GetPVEImportCandidate(ctx context.Context, inventoryID string) (PVEImportCandidate, error) {
	return getPVEImportCandidate(ctx, s.db, inventoryID)
}

func getPVEImportCandidate(ctx context.Context, queryer sqlQueryer, inventoryID string) (PVEImportCandidate, error) {
	var candidate PVEImportCandidate
	var backendRef string
	var observedRaw time.Time
	var classification domain.BackendClassification
	var template bool
	if inventoryID == "" {
		return PVEImportCandidate{}, fmt.Errorf("%w: backend inventory ID is required", ErrInvalid)
	}
	if err := queryer.QueryRowContext(ctx, `SELECT id, provider_id, host_id, backend_kind,
		backend_ref, display_name, template, classification, observed_at
		FROM backend_inventory WHERE id = ?`, inventoryID).Scan(
		&candidate.InventoryID, &candidate.ProviderID, &candidate.HostID, &candidate.Kind,
		&backendRef, &candidate.DisplayName, &template, &classification, &observedRaw,
	); err != nil {
		if errorsIsNoRows(err) {
			return PVEImportCandidate{}, ErrNotFound
		}
		return PVEImportCandidate{}, err
	}
	guestType, vmidText, found := strings.Cut(backendRef, ":")
	vmid, err := strconv.ParseUint(vmidText, 10, 32)
	if !found || err != nil || vmid < 100 || vmid > 999999999 || template ||
		classification != domain.BackendUnclaimed ||
		(candidate.Kind != domain.ServerKindPVEQEMU && candidate.Kind != domain.ServerKindPVELXC) {
		return PVEImportCandidate{}, fmt.Errorf("%w: backend is not an unclaimed PVE Server", ErrConflict)
	}
	candidate.PVE = domain.PVEBindingRef{GuestType: domain.PVEGuestType(guestType), VMID: uint32(vmid)}
	if candidate.Kind == domain.ServerKindPVEQEMU && candidate.PVE.GuestType != domain.PVEGuestTypeQEMU ||
		candidate.Kind == domain.ServerKindPVELXC && candidate.PVE.GuestType != domain.PVEGuestTypeLXC {
		return PVEImportCandidate{}, fmt.Errorf("stored PVE backend kind is invalid")
	}
	candidate.ObservedAt, err = readTime(observedRaw)
	if err != nil {
		return PVEImportCandidate{}, err
	}
	return candidate, nil
}

// PVEImportIntentCreate combines the administrator mapping with the exact
// Node inspection used to reserve platform facts before the binding commit.
type PVEImportIntentCreate struct {
	Intent             domain.ImportServerIntent
	Inspection         nodeproto.PVEBackendInspection
	Actor              domain.PrincipalRef
	Idempotency        domain.OperationIdempotency
	RequestID          string
	CapacityFreshAfter time.Time
}

// PVEImportIntentResult identifies the durable aggregate created before the
// database binding is committed.
type PVEImportIntentResult struct {
	Operation domain.Operation `json:"operation"`
	Server    domain.Server    `json:"server"`
	Reused    bool             `json:"reused"`
}

// CreatePVEImportIntent atomically reserves the existing backend and every
// corresponding platform resource. It never calls the Provider.
func (s *Platform) CreatePVEImportIntent(ctx context.Context, input PVEImportIntentCreate) (PVEImportIntentResult, error) {
	var result PVEImportIntentResult
	err := s.Write(ctx, func(tx *PlatformTx) error {
		var err error
		result, err = tx.createPVEImportIntent(ctx, input)
		return err
	})
	return result, err
}

func (tx *PlatformTx) createPVEImportIntent(ctx context.Context, input PVEImportIntentCreate) (PVEImportIntentResult, error) {
	if err := validateOperationActor(input.Actor); err != nil {
		return PVEImportIntentResult{}, err
	}
	if input.RequestID == "" || input.Idempotency.Method == "" || input.Idempotency.ResourceScope == "" ||
		!input.Idempotency.ExpiresAt.After(tx.now) || input.CapacityFreshAfter.IsZero() {
		return PVEImportIntentResult{}, fmt.Errorf("%w: import request identity is invalid", ErrInvalid)
	}
	intent, err := canonicalImportIntent(input.Intent)
	if err != nil {
		return PVEImportIntentResult{}, err
	}
	input.Intent = intent
	rawInput, err := json.Marshal(intent)
	if err != nil {
		return PVEImportIntentResult{}, err
	}
	canonicalInput, digest, err := canonicalOperationInput(rawInput)
	if err != nil {
		return PVEImportIntentResult{}, err
	}
	if existingID, existingDigest, found, err := tx.idempotentOperation(ctx, input.Actor.ID, input.Idempotency); err != nil {
		return PVEImportIntentResult{}, err
	} else if found {
		if existingDigest != digest {
			return PVEImportIntentResult{}, fmt.Errorf("%w: idempotency key was already used with different input", ErrConflict)
		}
		operation, err := tx.GetOperation(ctx, existingID)
		if err != nil {
			return PVEImportIntentResult{}, err
		}
		if operation.Type != domain.OperationTypeServerImport {
			return PVEImportIntentResult{}, fmt.Errorf("stored idempotency record does not reference a PVE import")
		}
		serverID, err := operationServerID(operation)
		if err != nil {
			return PVEImportIntentResult{}, err
		}
		server, err := tx.GetServer(ctx, serverID)
		return PVEImportIntentResult{Operation: operation, Server: server, Reused: true}, err
	}

	candidate, err := getPVEImportCandidate(ctx, tx.rw, intent.InventoryID)
	if err != nil {
		return PVEImportIntentResult{}, err
	}
	if tx.now.Sub(candidate.ObservedAt) > 2*time.Minute || candidate.ObservedAt.After(tx.now.Add(time.Minute)) {
		return PVEImportIntentResult{}, fmt.Errorf("%w: backend inventory is stale", ErrConflict)
	}
	inspection := input.Inspection
	if inspection.Validate() != nil ||
		inspection.Request != (nodeproto.PVEBackendLocateRequest{GuestType: candidate.PVE.GuestType, VMID: candidate.PVE.VMID}) ||
		inspection.NodeName == "" || inspection.ConfigurationDigest != intent.ExpectedDigest ||
		inspection.Spec.Kind != candidate.Kind || inspection.CapturedAt.Before(tx.now.Add(-2*time.Minute)) ||
		inspection.CapturedAt.After(tx.now.Add(time.Minute)) {
		return PVEImportIntentResult{}, fmt.Errorf("%w: PVE inspection changed or is not importable", ErrConflict)
	}
	host, err := tx.GetHost(ctx, candidate.HostID)
	if err != nil {
		return PVEImportIntentResult{}, err
	}
	provider, err := tx.GetProvider(ctx, candidate.ProviderID)
	if err != nil {
		return PVEImportIntentResult{}, err
	}
	if host.ProviderID != candidate.ProviderID || host.Profile != domain.NodeProfilePVE ||
		host.Lifecycle != domain.HostLifecycleEnrolled || host.Maintenance || host.InstallationID == "" ||
		provider.Kind != domain.ProviderKindPVE || provider.State != domain.ProviderStateActive ||
		!host.Capabilities.Has(domain.CapabilityServerImport) || !provider.Capabilities.Has(domain.CapabilityServerImport) {
		return PVEImportIntentResult{}, fmt.Errorf("%w: Provider or Host cannot import PVE Servers", ErrConflict)
	}
	plan, err := tx.planRevisionAvailable(ctx, intent.PlanRevisionID)
	if err != nil {
		return PVEImportIntentResult{}, err
	}
	if err := requirePlanZone(plan.Spec, host.AvailabilityZoneID); err != nil {
		return PVEImportIntentResult{}, err
	}
	resources, err := importResourceLimits(inspection)
	if err != nil || !plan.Spec.Resources.Contains(resources) {
		return PVEImportIntentResult{}, fmt.Errorf("%w: Plan limits do not contain imported resources", ErrConflict)
	}
	if err := validateImportMappings(inspection, intent); err != nil {
		return PVEImportIntentResult{}, err
	}

	incarnationID, err := newID("incarnation")
	if err != nil {
		return PVEImportIntentResult{}, err
	}
	server, _, err := tx.CreateProvisioningServer(ctx, ProvisioningServerCreate{
		Name: inspection.Name, Kind: inspection.Spec.Kind, AvailabilityZoneID: host.AvailabilityZoneID,
		OwnerID: intent.OwnerID, ActorID: input.Actor.ID,
	})
	if err != nil {
		return PVEImportIntentResult{}, err
	}
	backendID := string(candidate.ProviderID) + "/" + string(candidate.PVE.GuestType) + "/" +
		strconv.FormatUint(uint64(candidate.PVE.VMID), 10)
	operation, reused, err := tx.CreateOperation(ctx, domain.OperationCreate{
		Type: domain.OperationTypeServerImport, Actor: input.Actor, Input: canonicalInput,
		BindingGeneration: 1,
		Resources: []domain.ResourceRef{
			{Kind: domain.ResourceKindProvider, ID: string(candidate.ProviderID)},
			{Kind: domain.ResourceKindHost, ID: fmt.Sprint(candidate.HostID)},
			{Kind: domain.ResourceKindServer, ID: string(server.ID)},
			{Kind: domain.ResourceKindBackend, ID: backendID},
			{Kind: domain.ResourceKindPlanRevision, ID: string(plan.ID)},
		},
		Locks: []domain.OperationLock{
			{Resource: domain.ResourceRef{Kind: domain.ResourceKindServer, ID: string(server.ID)}, Generation: 1},
			{Resource: domain.ResourceRef{Kind: domain.ResourceKindBackend, ID: backendID}, Generation: 1},
		},
		CancellationAllowed: false, RetryAllowed: false,
		Idempotency: input.Idempotency, RequestID: input.RequestID,
	})
	if err != nil {
		return PVEImportIntentResult{}, err
	}
	if reused {
		return PVEImportIntentResult{}, fmt.Errorf("idempotency changed during one write transaction")
	}
	bindingIntent := domain.BindingIntent{
		OperationID: operation.ID, ServerID: server.ID, ProviderID: candidate.ProviderID,
		HostID: candidate.HostID, Generation: 1, IncarnationID: incarnationID,
		BackendKind: candidate.Kind, PVEGuestType: candidate.PVE.GuestType,
		State: domain.BindingIntentReserved, CreatedAt: tx.now, UpdatedAt: tx.now,
	}
	if err := tx.insertBindingIntent(ctx, bindingIntent); err != nil {
		return PVEImportIntentResult{}, err
	}
	if _, err := tx.ReservePVEVMID(ctx, operation.ID, candidate.PVE.VMID); err != nil {
		return PVEImportIntentResult{}, err
	}
	if _, err := tx.reserveHostResources(ctx, operation.ID, candidate.ProviderID, candidate.HostID,
		server.ID, resources, input.CapacityFreshAfter); err != nil {
		return PVEImportIntentResult{}, err
	}
	for _, inspected := range inspection.NICs {
		mapping := importNetworkMapping(intent.NetworkMappings, inspected.DeviceIndex)
		if _, err := tx.reserveImportedNIC(ctx, operation.ID, server.ID, candidate.HostID, 1, mapping.NetworkID, inspected); err != nil {
			return PVEImportIntentResult{}, err
		}
	}
	dataDiskIndex := uint8(0)
	for _, inspected := range inspection.Disks {
		mapping := importStorageMapping(intent.StorageMappings, inspected.Device)
		volumeID, err := newID("volume")
		if err != nil {
			return PVEImportIntentResult{}, err
		}
		marker, err := newID("volume-marker")
		if err != nil {
			return PVEImportIntentResult{}, err
		}
		if err := tx.requireImportStorage(ctx, candidate.ProviderID, candidate.HostID, mapping.PoolID, inspected.Storage); err != nil {
			return PVEImportIntentResult{}, err
		}
		deviceIndex := uint8(0)
		if inspected.Role == "data" {
			dataDiskIndex++
			deviceIndex = dataDiskIndex
		}
		volume, err := tx.reserveVolumeAt(ctx, operation.ID, server.ID,
			domain.StorageRef{PoolID: mapping.PoolID}, volumeID, marker,
			"pve_managed", inspected.Role, deviceIndex, inspected.SizeBytes)
		if err != nil {
			return PVEImportIntentResult{}, err
		}
		if _, err := tx.rw.ExecContext(ctx, `INSERT INTO pve_import_disks (
			operation_id, device, volume_id, backend_object_id
		) VALUES (?, ?, ?, ?)`, operation.ID, inspected.Device, volume.ID, inspected.BackendObjectID); err != nil {
			return PVEImportIntentResult{}, dbError(err)
		}
	}
	return PVEImportIntentResult{Operation: operation, Server: server}, nil
}

func canonicalImportIntent(intent domain.ImportServerIntent) (domain.ImportServerIntent, error) {
	if intent.InventoryID == "" || intent.OwnerID == "" || intent.PlanRevisionID == "" ||
		len(intent.ExpectedDigest) < 8 || len(intent.ExpectedDigest) > 128 ||
		len(intent.NetworkMappings) == 0 || len(intent.NetworkMappings) > 8 ||
		len(intent.StorageMappings) == 0 || len(intent.StorageMappings) > 32 {
		return domain.ImportServerIntent{}, fmt.Errorf("%w: complete bounded PVE import selection is required", ErrInvalid)
	}
	intent.NetworkMappings = slices.Clone(intent.NetworkMappings)
	intent.StorageMappings = slices.Clone(intent.StorageMappings)
	slices.SortFunc(intent.NetworkMappings, func(left, right domain.PVEImportNetworkMapping) int {
		return int(left.DeviceIndex) - int(right.DeviceIndex)
	})
	slices.SortFunc(intent.StorageMappings, func(left, right domain.PVEImportStorageMapping) int {
		return strings.Compare(left.Device, right.Device)
	})
	for index, mapping := range intent.NetworkMappings {
		if mapping.DeviceIndex >= 8 || mapping.NetworkID == "" ||
			index > 0 && intent.NetworkMappings[index-1].DeviceIndex == mapping.DeviceIndex {
			return domain.ImportServerIntent{}, fmt.Errorf("%w: PVE import Network mapping is invalid", ErrInvalid)
		}
	}
	for index, mapping := range intent.StorageMappings {
		if mapping.Device == "" || len(mapping.Device) > 32 || mapping.PoolID == "" ||
			index > 0 && intent.StorageMappings[index-1].Device == mapping.Device {
			return domain.ImportServerIntent{}, fmt.Errorf("%w: PVE import Storage mapping is invalid", ErrInvalid)
		}
	}
	return intent, nil
}

func validateImportMappings(inspection nodeproto.PVEBackendInspection, intent domain.ImportServerIntent) error {
	if len(inspection.NICs) != len(intent.NetworkMappings) || len(inspection.Disks) != len(intent.StorageMappings) {
		return fmt.Errorf("%w: every imported NIC and disk requires exactly one mapping", ErrInvalid)
	}
	for _, nic := range inspection.NICs {
		if importNetworkMapping(intent.NetworkMappings, nic.DeviceIndex).NetworkID == "" {
			return fmt.Errorf("%w: imported NIC mapping is missing", ErrInvalid)
		}
	}
	for _, disk := range inspection.Disks {
		if importStorageMapping(intent.StorageMappings, disk.Device).PoolID == "" {
			return fmt.Errorf("%w: imported disk mapping is missing", ErrInvalid)
		}
	}
	return nil
}

func importNetworkMapping(mappings []domain.PVEImportNetworkMapping, index uint8) domain.PVEImportNetworkMapping {
	position, found := slices.BinarySearchFunc(mappings, index, func(mapping domain.PVEImportNetworkMapping, wanted uint8) int {
		return int(mapping.DeviceIndex) - int(wanted)
	})
	if !found {
		return domain.PVEImportNetworkMapping{}
	}
	return mappings[position]
}

func importStorageMapping(mappings []domain.PVEImportStorageMapping, device string) domain.PVEImportStorageMapping {
	position, found := slices.BinarySearchFunc(mappings, device, func(mapping domain.PVEImportStorageMapping, wanted string) int {
		return strings.Compare(mapping.Device, wanted)
	})
	if !found {
		return domain.PVEImportStorageMapping{}
	}
	return mappings[position]
}

func importResourceLimits(inspection nodeproto.PVEBackendInspection) (domain.ResourceLimits, error) {
	resources := domain.ResourceLimits{NICs: uint16(len(inspection.NICs))}
	switch inspection.Spec.Kind {
	case domain.ServerKindPVEQEMU:
		resources.VCPUs = inspection.Spec.PVEQEMU.QEMU.VCPUs
		resources.MemoryBytes = inspection.Spec.PVEQEMU.QEMU.MemoryBytes
	case domain.ServerKindPVELXC:
		resources.VCPUs = inspection.Spec.PVELXC.Cores
		resources.MemoryBytes = inspection.Spec.PVELXC.MemoryBytes
	default:
		return domain.ResourceLimits{}, fmt.Errorf("%w: imported Server kind is invalid", ErrInvalid)
	}
	var storage uint64
	for _, disk := range inspection.Disks {
		next, carry := bits.Add64(storage, uint64(disk.SizeBytes), 0)
		if carry != 0 {
			return domain.ResourceLimits{}, fmt.Errorf("%w: imported storage exceeds uint64", ErrInvalid)
		}
		storage = next
	}
	resources.StorageBytes = domain.Bytes(storage)
	if resources.VCPUs == 0 || resources.MemoryBytes == 0 || resources.StorageBytes == 0 || resources.NICs == 0 {
		return domain.ResourceLimits{}, fmt.Errorf("%w: imported resources are incomplete", ErrInvalid)
	}
	return resources, nil
}

func (tx *PlatformTx) reserveImportedNIC(ctx context.Context, operationID domain.OperationID, serverID domain.ServerID,
	hostID domain.HostID, generation uint64, networkID domain.NetworkID, inspected nodeproto.PVEImportNIC) (domain.ServerNIC, error) {
	return tx.reserveObservedNIC(ctx, operationID, serverID, hostID, generation, networkID, observedNIC{
		DeviceIndex: inspected.DeviceIndex, MAC: inspected.MAC, Bridge: inspected.Bridge,
		VLANID: inspected.VLANID, Firewall: inspected.Firewall, Rate: inspected.RatePolicy(),
	})
}

type observedNIC struct {
	DeviceIndex uint8
	MAC         string
	Bridge      string
	VLANID      *uint16
	Firewall    bool
	Rate        domain.NICRatePolicy
}

func (tx *PlatformTx) reserveObservedNIC(ctx context.Context, operationID domain.OperationID, serverID domain.ServerID,
	hostID domain.HostID, generation uint64, networkID domain.NetworkID, inspected observedNIC) (domain.ServerNIC, error) {
	if err := tx.requireOperationResourceLock(ctx, operationID, domain.ResourceKindServer, string(serverID)); err != nil {
		return domain.ServerNIC{}, err
	}
	canonical, err := canonicalMAC(inspected.MAC)
	if err != nil || canonical != inspected.MAC {
		return domain.ServerNIC{}, fmt.Errorf("%w: imported NIC MAC is invalid", ErrInvalid)
	}
	placement, err := resolveNetworkPlacement(ctx, tx.rw, networkID, hostID, false)
	if err != nil {
		return domain.ServerNIC{}, err
	}
	if placement.Bridge != inspected.Bridge || !sameOptionalUint16(placement.VLANID, inspected.VLANID) {
		return domain.ServerNIC{}, fmt.Errorf("%w: platform Network bridge or VLAN differs from the imported NIC", ErrConflict)
	}
	id, err := newID("nic")
	if err != nil {
		return domain.ServerNIC{}, err
	}
	now := databaseTime(tx.now)
	rawRate, err := encodeNICRatePolicy(inspected.Rate)
	if err != nil {
		return domain.ServerNIC{}, err
	}
	if _, err := tx.rw.ExecContext(ctx, `INSERT INTO server_nics (
		id, server_id, network_id, device_index, mac, firewall_enabled, rate_policy_json,
		lifecycle, reservation_operation_id, created_at
	) VALUES (?, ?, ?, ?, ?, ?, ?, 'reserved', ?, ?)`, id, serverID, networkID,
		inspected.DeviceIndex, dbMAC(inspected.MAC), inspected.Firewall, rawRate,
		operationID, now); err != nil {
		return domain.ServerNIC{}, dbError(err)
	}
	if _, err := tx.rw.ExecContext(ctx, `INSERT INTO nic_placements (
		nic_id, network_id, binding_generation, host_id, bridge_name, vlan_id, capability_revision,
		state, operation_id, created_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, 'reserved', ?, ?)`, id, networkID, generation, hostID, placement.Bridge,
		nullableUint16(placement.VLANID), placement.Revision, operationID, now); err != nil {
		return domain.ServerNIC{}, dbError(err)
	}
	return domain.ServerNIC{ID: domain.NICID(id), ServerID: serverID, NetworkID: networkID,
		DeviceIndex: inspected.DeviceIndex, MAC: inspected.MAC, FirewallEnabled: inspected.Firewall,
		Rate: inspected.Rate, Lifecycle: domain.AllocationReserved,
		ReservationOperationID: operationID, CreatedAt: tx.now}, nil
}

func (tx *PlatformTx) requireImportStorage(ctx context.Context, providerID domain.ProviderID, hostID domain.HostID,
	poolID domain.StoragePoolID, storageID string) error {
	var count int
	if err := tx.rw.QueryRowContext(ctx, `SELECT COUNT(*) FROM storage_pools
		WHERE id = ? AND provider_id = ? AND lifecycle = 'active'
		  AND backend_identity = ? AND (shared = TRUE OR host_id = ?)`, poolID, providerID, storageID, hostID).Scan(&count); err != nil {
		return err
	}
	if count != 1 {
		return fmt.Errorf("%w: imported disk storage is unavailable in current PVE inventory", ErrConflict)
	}
	return nil
}

func sameOptionalUint16(left, right *uint16) bool {
	return left == nil && right == nil || left != nil && right != nil && *left == *right
}
