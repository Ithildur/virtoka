package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/nodeproto"
)

// PVEImportTarget is the immutable backend and optimistic revision pinned by
// one queued explicit import.
type PVEImportTarget struct {
	ProviderID     domain.ProviderID
	HostID         domain.HostID
	ServerID       domain.ServerID
	GuestType      domain.PVEGuestType
	VMID           uint32
	ExpectedDigest string
}

// GetPVEImportTarget reads the fixed pre-dispatch facts without exposing a
// general backend locator API.
func (s *Platform) GetPVEImportTarget(ctx context.Context, operationID domain.OperationID) (PVEImportTarget, error) {
	var target PVEImportTarget
	var inputRaw, allocation string
	var operationState domain.OperationState
	var intentState domain.BindingIntentState
	err := s.db.QueryRowContext(ctx, `SELECT intent.provider_id, intent.host_id, intent.server_id,
		intent.pve_guest_type, allocation.value, operation.input_json, operation.state, intent.state
		FROM binding_intents intent
		JOIN operations operation ON operation.id = intent.operation_id AND operation.type = 'server.import'
		JOIN backend_allocations allocation ON allocation.operation_id = operation.id
		  AND allocation.provider_id = intent.provider_id AND allocation.kind = 'pve_vmid'
		  AND allocation.state = 'reserved'
		WHERE operation.id = ?`, operationID).Scan(&target.ProviderID, &target.HostID, &target.ServerID,
		&target.GuestType, &allocation, &inputRaw, &operationState, &intentState)
	if errorsIsNoRows(err) {
		return PVEImportTarget{}, ErrNotFound
	}
	if err != nil {
		return PVEImportTarget{}, err
	}
	vmid, err := strconv.ParseUint(allocation, 10, 32)
	if err != nil || vmid < 100 || vmid > 999999999 || operationState != domain.OperationStateQueued ||
		intentState != domain.BindingIntentReserved {
		return PVEImportTarget{}, fmt.Errorf("%w: queued PVE import target is unavailable", ErrConflict)
	}
	var input domain.ImportServerIntent
	if json.Unmarshal([]byte(inputRaw), &input) != nil {
		return PVEImportTarget{}, fmt.Errorf("stored PVE import input is invalid")
	}
	target.VMID, target.ExpectedDigest = uint32(vmid), input.ExpectedDigest
	return target, nil
}

// PreparePVEImportDispatch builds the exact Node verification request from
// durable intent and allocation facts.
func (s *Platform) PreparePVEImportDispatch(ctx context.Context, operationID domain.OperationID) (OperationDispatch, error) {
	var dispatch OperationDispatch
	err := s.Write(ctx, func(tx *PlatformTx) error {
		var err error
		dispatch, err = tx.preparePVEImportDispatch(ctx, operationID)
		return err
	})
	return dispatch, err
}

func (tx *PlatformTx) preparePVEImportDispatch(ctx context.Context, operationID domain.OperationID) (OperationDispatch, error) {
	if dispatch, err := getOperationDispatch(ctx, tx.rw, operationID); err == nil {
		return dispatch, nil
	} else if !errors.Is(err, ErrNotFound) {
		return OperationDispatch{}, err
	}
	operation, err := tx.GetOperation(ctx, operationID)
	if err != nil {
		return OperationDispatch{}, err
	}
	if operation.Type != domain.OperationTypeServerImport || operation.State != domain.OperationStateQueued {
		return OperationDispatch{}, fmt.Errorf("%w: queued import Operation is required", ErrConflict)
	}
	intent, err := tx.getBindingIntent(ctx, operationID)
	if err != nil {
		return OperationDispatch{}, err
	}
	if intent.State != domain.BindingIntentReserved ||
		(intent.BackendKind != domain.ServerKindPVEQEMU && intent.BackendKind != domain.ServerKindPVELXC) {
		return OperationDispatch{}, fmt.Errorf("%w: reserved PVE import Binding intent is required", ErrConflict)
	}
	host, err := tx.GetHost(ctx, intent.HostID)
	if err != nil {
		return OperationDispatch{}, err
	}
	provider, err := tx.GetProvider(ctx, intent.ProviderID)
	if err != nil {
		return OperationDispatch{}, err
	}
	if host.ProviderID != intent.ProviderID || host.Profile != domain.NodeProfilePVE ||
		host.Lifecycle != domain.HostLifecycleEnrolled || host.Maintenance || host.InstallationID == "" ||
		provider.Kind != domain.ProviderKindPVE || provider.State != domain.ProviderStateActive ||
		!host.Capabilities.Has(domain.CapabilityServerImport) || !provider.Capabilities.Has(domain.CapabilityServerImport) {
		return OperationDispatch{}, fmt.Errorf("%w: target Host cannot import PVE Servers", ErrConflict)
	}
	var allocation string
	if err := tx.rw.QueryRowContext(ctx, `SELECT value FROM backend_allocations
		WHERE operation_id = ? AND provider_id = ? AND kind = 'pve_vmid' AND state = 'reserved'`,
		operationID, intent.ProviderID).Scan(&allocation); err != nil {
		if errorsIsNoRows(err) {
			return OperationDispatch{}, fmt.Errorf("%w: reserved imported PVE VMID is required", ErrConflict)
		}
		return OperationDispatch{}, err
	}
	vmid, err := strconv.ParseUint(allocation, 10, 32)
	if err != nil || vmid < 100 || vmid > 999999999 {
		return OperationDispatch{}, fmt.Errorf("stored imported PVE VMID is invalid")
	}
	var input domain.ImportServerIntent
	if json.Unmarshal(operation.Input, &input) != nil || input.ExpectedDigest == "" {
		return OperationDispatch{}, fmt.Errorf("stored PVE import input is invalid")
	}
	request := nodeproto.PVEImportRequest{
		Operation: nodeproto.OperationMeta{OperationID: operation.ID, BindingGeneration: intent.Generation},
		Target: nodeproto.ServerTarget{ServerID: intent.ServerID, IncarnationID: intent.IncarnationID,
			PVE: &domain.PVEBindingRef{GuestType: intent.PVEGuestType, VMID: uint32(vmid)}},
		ExpectedDigest: input.ExpectedDigest,
	}
	digest, err := nodeproto.PVEImportInputDigest(request)
	if err != nil {
		return OperationDispatch{}, err
	}
	request.Operation.InputDigest = digest
	payload, err := json.Marshal(request)
	if err != nil || len(payload) > 1<<20 {
		return OperationDispatch{}, fmt.Errorf("encode PVE import dispatch")
	}
	_, err = tx.rw.ExecContext(ctx, `INSERT INTO operation_dispatches (
		operation_id, host_id, installation_id, protocol, method, payload_json,
		input_digest, state, created_at
	) VALUES (?, ?, ?, ?, ?, ?, ?, 'prepared', ?)`, operation.ID, intent.HostID,
		host.InstallationID, nodeproto.ProtocolBusinessV1, nodeproto.MethodServerImport,
		string(payload), digest, databaseTime(tx.now))
	if err != nil {
		return OperationDispatch{}, dbError(err)
	}
	return getOperationDispatch(ctx, tx.rw, operation.ID)
}

// ReconcileAndCompletePVEImport records fresh inventory and activates the
// Server only when it matches the Node result and all resource mappings
// reserved before dispatch.
func (s *Platform) ReconcileAndCompletePVEImport(ctx context.Context, operationID domain.OperationID,
	inventory InventorySnapshot) (ProvisioningCompletionResult, error) {
	var completed ProvisioningCompletionResult
	err := s.Write(ctx, func(tx *PlatformTx) error {
		var err error
		completed, err = tx.reconcileAndCompletePVEImport(ctx, operationID, inventory)
		return err
	})
	return completed, err
}

func (tx *PlatformTx) reconcileAndCompletePVEImport(ctx context.Context, operationID domain.OperationID,
	inventory InventorySnapshot) (ProvisioningCompletionResult, error) {
	if operationID == "" || inventory.Profile != domain.NodeProfilePVE || inventory.PVE == nil ||
		inventory.CapturedAt.IsZero() || inventory.CapturedAt.After(tx.now.Add(time.Minute)) {
		return ProvisioningCompletionResult{}, fmt.Errorf("%w: PVE inventory response is invalid", ErrInvalid)
	}
	dispatch, err := getOperationDispatch(ctx, tx.rw, operationID)
	if err != nil {
		return ProvisioningCompletionResult{}, err
	}
	if dispatch.Method != nodeproto.MethodServerImport || dispatch.State != OperationDispatchAcknowledged ||
		dispatch.NodeState != domain.OperationStateSucceeded || len(dispatch.NodeResult) == 0 ||
		inventory.CapturedAt.Before(dispatch.CreatedAt.Add(-time.Minute)) {
		return ProvisioningCompletionResult{}, fmt.Errorf("%w: import dispatch is not awaiting inventory", ErrConflict)
	}
	operation, err := tx.GetOperation(ctx, operationID)
	if err != nil {
		return ProvisioningCompletionResult{}, err
	}
	intent, err := tx.getBindingIntent(ctx, operationID)
	if err != nil {
		return ProvisioningCompletionResult{}, err
	}
	if operation.Type != domain.OperationTypeServerImport ||
		(operation.State != domain.OperationStateRunning && operation.State != domain.OperationStateUncertain) ||
		intent.State != domain.BindingIntentReserved {
		return ProvisioningCompletionResult{}, fmt.Errorf("%w: PVE import is not awaiting completion", ErrConflict)
	}
	var result nodeproto.PVEImportResult
	if json.Unmarshal(dispatch.NodeResult, &result) != nil || result.Validate() != nil ||
		result.Inspection.Request.GuestType != intent.PVEGuestType {
		return ProvisioningCompletionResult{}, fmt.Errorf("stored Node PVE import result is invalid")
	}
	var allocation string
	if err := tx.rw.QueryRowContext(ctx, `SELECT value FROM backend_allocations WHERE operation_id = ?
		AND provider_id = ? AND kind = 'pve_vmid' AND state = 'reserved'`, operationID, intent.ProviderID).Scan(&allocation); err != nil {
		return ProvisioningCompletionResult{}, err
	}
	vmid, err := strconv.ParseUint(allocation, 10, 32)
	if err != nil || uint32(vmid) != result.Inspection.Request.VMID {
		return ProvisioningCompletionResult{}, fmt.Errorf("stored imported PVE VMID differs from Node result")
	}
	if err := tx.verifyImportedResources(ctx, operationID, intent, result.Inspection); err != nil {
		return ProvisioningCompletionResult{}, err
	}
	if err := tx.ReconcilePVEInventorySnapshot(ctx, intent.ProviderID, intent.HostID,
		dispatch.InstallationID, inventory.CapturedAt, *inventory.PVE, inventory.Bindings); err != nil {
		return ProvisioningCompletionResult{}, err
	}
	var inventoryID string
	if err := tx.rw.QueryRowContext(ctx, `SELECT id FROM backend_inventory
		WHERE provider_id = ? AND host_id = ? AND backend_kind = ? AND backend_ref = ?
		  AND classification = 'unclaimed'`, intent.ProviderID, intent.HostID,
		intent.BackendKind, pveBackendRef(intent.PVEGuestType, uint32(vmid))).Scan(&inventoryID); err != nil {
		if errorsIsNoRows(err) {
			return ProvisioningCompletionResult{}, fmt.Errorf("%w: imported backend is absent from fresh inventory", ErrConflict)
		}
		return ProvisioningCompletionResult{}, err
	}
	bindingID, err := newID("binding")
	if err != nil {
		return ProvisioningCompletionResult{}, err
	}
	binding, err := tx.BindServerFromInventory(ctx, BindingClaim{OperationID: operationID, InventoryID: inventoryID,
		Binding: domain.ServerBinding{ID: bindingID, ServerID: intent.ServerID, ProviderID: intent.ProviderID,
			HostID: intent.HostID, Generation: intent.Generation, IncarnationID: intent.IncarnationID,
			PVE: &domain.PVEBindingRef{GuestType: intent.PVEGuestType, VMID: uint32(vmid)}, BoundAt: tx.now}})
	if err != nil {
		return ProvisioningCompletionResult{}, err
	}
	rows, err := tx.rw.QueryContext(ctx, `SELECT mapping.volume_id, mapping.backend_object_id
		FROM pve_import_disks mapping JOIN volumes volume ON volume.id = mapping.volume_id
		WHERE mapping.operation_id = ? AND volume.server_id = ? AND volume.lifecycle = 'reserved'
		ORDER BY mapping.device`, operationID, intent.ServerID)
	if err != nil {
		return ProvisioningCompletionResult{}, err
	}
	var volumes [][2]string
	for rows.Next() {
		var pair [2]string
		if err := rows.Scan(&pair[0], &pair[1]); err != nil {
			_ = rows.Close()
			return ProvisioningCompletionResult{}, err
		}
		volumes = append(volumes, pair)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return ProvisioningCompletionResult{}, err
	}
	if err := rows.Close(); err != nil {
		return ProvisioningCompletionResult{}, err
	}
	if len(volumes) != len(result.Inspection.Disks) {
		return ProvisioningCompletionResult{}, fmt.Errorf("stored PVE import Volume mappings are incomplete")
	}
	for _, volume := range volumes {
		if _, err := tx.ActivateVolume(ctx, operationID, volume[0], volume[1], intent.Generation); err != nil {
			return ProvisioningCompletionResult{}, err
		}
	}
	nicRows, err := tx.rw.QueryContext(ctx, `SELECT id FROM server_nics
		WHERE server_id = ? AND reservation_operation_id = ? AND lifecycle = 'reserved' ORDER BY device_index`,
		intent.ServerID, operationID)
	if err != nil {
		return ProvisioningCompletionResult{}, err
	}
	var nicIDs []domain.NICID
	for nicRows.Next() {
		var id domain.NICID
		if err := nicRows.Scan(&id); err != nil {
			_ = nicRows.Close()
			return ProvisioningCompletionResult{}, err
		}
		nicIDs = append(nicIDs, id)
	}
	if err := nicRows.Err(); err != nil {
		_ = nicRows.Close()
		return ProvisioningCompletionResult{}, err
	}
	if err := nicRows.Close(); err != nil {
		return ProvisioningCompletionResult{}, err
	}
	if len(nicIDs) != len(result.Inspection.NICs) {
		return ProvisioningCompletionResult{}, fmt.Errorf("stored PVE import NIC mappings are incomplete")
	}
	for _, nicID := range nicIDs {
		if err := tx.ActivateNetworkReservation(ctx, operationID, nicID); err != nil {
			return ProvisioningCompletionResult{}, err
		}
	}
	if err := tx.allocateResourceReservation(ctx, operationID, intent.ServerID); err != nil {
		return ProvisioningCompletionResult{}, err
	}
	planID, err := operationSingleResource(operation, domain.ResourceKindPlanRevision)
	if err != nil {
		return ProvisioningCompletionResult{}, err
	}
	if err := tx.PrepareUsageActivation(ctx, operationID, intent.ServerID,
		domain.PlanRevisionID(planID), operation.Actor.ID); err != nil {
		return ProvisioningCompletionResult{}, err
	}
	server, err := tx.ActivateServer(ctx, intent.ServerID)
	if err != nil {
		return ProvisioningCompletionResult{}, err
	}
	if _, err := tx.evaluateUsageReadiness(ctx, intent.ServerID); err != nil {
		return ProvisioningCompletionResult{}, err
	}
	if err := tx.bindIntentAndAllocation(ctx, intent, binding.ID, ProvisioningCompletion{
		OperationID: operationID, PVEVMID: uint32(vmid), ProviderTaskRef: dispatch.ProviderTaskRef,
	}); err != nil {
		return ProvisioningCompletionResult{}, err
	}
	resources, err := importResourceLimits(result.Inspection)
	if err != nil {
		return ProvisioningCompletionResult{}, err
	}
	if err := tx.RecordObservedServer(ctx, domain.ObservedServer{ServerID: intent.ServerID,
		BindingGeneration: intent.Generation, Power: result.Inspection.Power,
		ProviderRevision: result.Inspection.ConfigurationDigest, ObservedAt: inventory.CapturedAt}, ObservedResources{
		Name: result.Inspection.Name, VCPUs: resources.VCPUs, MemoryBytes: resources.MemoryBytes,
	}); err != nil {
		return ProvisioningCompletionResult{}, err
	}
	operation, err = tx.FinishOperation(ctx, operationID, operation.State, OperationFinish{
		State: domain.OperationStateSucceeded, Phase: "complete", ProviderTaskRef: dispatch.ProviderTaskRef,
	})
	if err != nil {
		return ProvisioningCompletionResult{}, err
	}
	return ProvisioningCompletionResult{Operation: operation, Server: server, Binding: binding}, nil
}

func (tx *PlatformTx) verifyImportedResources(ctx context.Context, operationID domain.OperationID,
	intent domain.BindingIntent, inspection nodeproto.PVEBackendInspection) error {
	expected, err := importResourceLimits(inspection)
	if err != nil {
		return err
	}
	var vcpus uint32
	var nics uint16
	var memoryRaw, storageRaw databaseBytes
	if err := tx.rw.QueryRowContext(ctx, `SELECT vcpus, nics, memory_bytes, storage_bytes
		FROM resource_reservations WHERE operation_id = ? AND server_id = ? AND state = 'reserved'`,
		operationID, intent.ServerID).Scan(&vcpus, &nics, &memoryRaw, &storageRaw); err != nil {
		return err
	}
	memory, err := readDBBytes(memoryRaw)
	if err != nil {
		return err
	}
	storage, err := readDBBytes(storageRaw)
	if err != nil {
		return err
	}
	if vcpus != expected.VCPUs || nics != expected.NICs || memory != expected.MemoryBytes || storage != expected.StorageBytes {
		return fmt.Errorf("%w: imported compute resources changed after confirmation", ErrConflict)
	}
	for _, disk := range inspection.Disks {
		var count int
		if err := tx.rw.QueryRowContext(ctx, `SELECT COUNT(*) FROM pve_import_disks mapping
			JOIN volumes volume ON volume.id = mapping.volume_id
			JOIN storage_pools pool ON pool.id = volume.storage_pool_id
			WHERE mapping.operation_id = ? AND mapping.device = ? AND mapping.backend_object_id = ?
			  AND volume.server_id = ? AND volume.role = ? AND volume.size_bytes = ?
			  AND volume.lifecycle = 'reserved' AND pool.provider_id = ? AND pool.backend_identity = ?`,
			operationID, disk.Device, disk.BackendObjectID, intent.ServerID, disk.Role, dbBytes(disk.SizeBytes),
			intent.ProviderID, disk.Storage).Scan(&count); err != nil {
			return err
		}
		if count != 1 {
			return fmt.Errorf("%w: imported disk mapping changed after confirmation", ErrConflict)
		}
	}
	for _, nic := range inspection.NICs {
		if _, err := canonicalMAC(nic.MAC); err != nil {
			return fmt.Errorf("stored imported NIC MAC is invalid")
		}
		rawRate, err := encodeNICRatePolicy(nic.RatePolicy())
		if err != nil {
			return err
		}
		var count int
		if err := tx.rw.QueryRowContext(ctx, `SELECT COUNT(*) FROM server_nics nic
			JOIN nic_placements placement ON placement.nic_id = nic.id
			WHERE nic.server_id = ? AND nic.reservation_operation_id = ? AND nic.device_index = ?
			  AND nic.mac = ? AND nic.firewall_enabled = ? AND nic.rate_policy_json = ?
			  AND nic.lifecycle = 'reserved' AND placement.binding_generation = ?
			  AND placement.host_id = ? AND placement.bridge_name = ?
			  AND placement.vlan_id IS NOT DISTINCT FROM ?
			  AND placement.state = 'reserved' AND placement.operation_id = ?`, intent.ServerID,
			operationID, nic.DeviceIndex, dbMAC(nic.MAC), nic.Firewall, rawRate,
			intent.Generation, intent.HostID, nic.Bridge, nullableUint16(nic.VLANID), operationID).Scan(&count); err != nil {
			return err
		}
		if count != 1 {
			return fmt.Errorf("%w: imported NIC mapping changed after confirmation", ErrConflict)
		}
	}
	return nil
}
