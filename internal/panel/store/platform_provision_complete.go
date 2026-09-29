package store

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"time"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/nodeproto"
)

// ProvisioningCompletion contains only Provider-confirmed outputs. Platform
// identity, placement, generation and incarnation are derived from the stored
// Binding intent and cannot be replaced by the caller.
type ProvisioningCompletion struct {
	OperationID           domain.OperationID
	InventoryID           string
	PVEVMID               uint32
	NativeDomainUUID      string
	SystemVolumeBackendID string
	CloudInitBackendID    string
	DataVolumeBackendIDs  []string
	NativeVolumeFacts     []nodeproto.NativeVolumeFact
	NativeConfig          *domain.NativeConfig
	NativeProviderDigest  string
	ProviderTaskRef       string
}

// ReconcileAndCompletePVEProvision atomically records a complete Node
// inventory snapshot and activates only the exact backend/result pinned by the
// acknowledged dispatch.
func (s *Platform) ReconcileAndCompletePVEProvision(ctx context.Context, operationID domain.OperationID, inventory InventorySnapshot) (ProvisioningCompletionResult, error) {
	var completed ProvisioningCompletionResult
	err := s.Write(ctx, func(tx *PlatformTx) error {
		var err error
		completed, err = tx.reconcileAndCompletePVEProvision(ctx, operationID, inventory)
		return err
	})
	return completed, err
}

func (tx *PlatformTx) reconcileAndCompletePVEProvision(ctx context.Context, operationID domain.OperationID, inventory InventorySnapshot) (ProvisioningCompletionResult, error) {
	if operationID == "" || inventory.Profile != domain.NodeProfilePVE || inventory.PVE == nil ||
		inventory.CapturedAt.IsZero() || inventory.CapturedAt.After(tx.now.Add(time.Minute)) {
		return ProvisioningCompletionResult{}, fmt.Errorf("%w: PVE inventory response is invalid", ErrInvalid)
	}
	dispatch, err := getOperationDispatch(ctx, tx.rw, operationID)
	if err != nil {
		return ProvisioningCompletionResult{}, err
	}
	if dispatch.Method != nodeproto.MethodServerProvision || dispatch.State != OperationDispatchAcknowledged ||
		dispatch.NodeState != domain.OperationStateSucceeded || len(dispatch.NodeResult) == 0 ||
		inventory.CapturedAt.Before(dispatch.CreatedAt.Add(-time.Minute)) {
		return ProvisioningCompletionResult{}, fmt.Errorf("%w: provision dispatch is not awaiting inventory", ErrConflict)
	}
	intent, err := tx.getBindingIntent(ctx, operationID)
	if err != nil {
		return ProvisioningCompletionResult{}, err
	}
	var allocation string
	if err := tx.rw.QueryRowContext(ctx, `SELECT value FROM backend_allocations
		WHERE operation_id = ? AND provider_id = ? AND kind = 'pve_vmid' AND state IN ('reserved', 'bound')`,
		operationID, intent.ProviderID).Scan(&allocation); err != nil {
		if errorsIsNoRows(err) {
			return ProvisioningCompletionResult{}, fmt.Errorf("%w: PVE VMID allocation is unavailable", ErrConflict)
		}
		return ProvisioningCompletionResult{}, err
	}
	vmid, err := strconv.ParseUint(allocation, 10, 32)
	if err != nil || vmid < 100 || vmid > 999999999 {
		return ProvisioningCompletionResult{}, fmt.Errorf("stored PVE VMID allocation is invalid")
	}
	var provisionResult nodeproto.PVEProvisionResult
	if err := json.Unmarshal(dispatch.NodeResult, &provisionResult); err != nil || provisionResult.Validate() != nil {
		return ProvisioningCompletionResult{}, fmt.Errorf("stored Node provision result is invalid")
	}
	if err := tx.ReconcilePVEInventorySnapshot(ctx, intent.ProviderID, intent.HostID, dispatch.InstallationID,
		inventory.CapturedAt, *inventory.PVE, inventory.Bindings); err != nil {
		return ProvisioningCompletionResult{}, err
	}
	var inventoryID string
	if err := tx.rw.QueryRowContext(ctx, `SELECT id FROM backend_inventory
		WHERE provider_id = ? AND host_id = ? AND backend_kind = ? AND backend_ref = ?
		  AND classification IN ('unclaimed', 'bound')`, intent.ProviderID,
		intent.HostID, intent.BackendKind, pveBackendRef(intent.PVEGuestType, uint32(vmid)),
	).Scan(&inventoryID); err != nil {
		if errorsIsNoRows(err) {
			return ProvisioningCompletionResult{}, fmt.Errorf("%w: exact provisioned backend is absent from inventory", ErrConflict)
		}
		return ProvisioningCompletionResult{}, err
	}
	return tx.completeProvisioning(ctx, ProvisioningCompletion{
		OperationID: operationID, InventoryID: inventoryID, PVEVMID: uint32(vmid),
		SystemVolumeBackendID: provisionResult.SystemVolumeBackendID,
		ProviderTaskRef:       dispatch.ProviderTaskRef,
	})
}

// ReconcileAndCompleteNativeProvision exposes a Native Server only after a
// fresh libvirt inventory proves the exact UUID, ownership marker, config
// digest, and operation-owned system volume returned by the Node.
func (s *Platform) ReconcileAndCompleteNativeProvision(ctx context.Context, operationID domain.OperationID, inventory InventorySnapshot) (ProvisioningCompletionResult, error) {
	var completed ProvisioningCompletionResult
	err := s.Write(ctx, func(tx *PlatformTx) error {
		var err error
		completed, err = tx.reconcileAndCompleteNativeProvision(ctx, operationID, inventory)
		return err
	})
	return completed, err
}

func (tx *PlatformTx) reconcileAndCompleteNativeProvision(ctx context.Context, operationID domain.OperationID, inventory InventorySnapshot) (ProvisioningCompletionResult, error) {
	if operationID == "" || inventory.Profile != domain.NodeProfileNativeQEMU || inventory.Native == nil ||
		inventory.CapturedAt.IsZero() || inventory.CapturedAt.After(tx.now.Add(time.Minute)) {
		return ProvisioningCompletionResult{}, fmt.Errorf("%w: Native inventory response is invalid", ErrInvalid)
	}
	dispatch, err := getOperationDispatch(ctx, tx.rw, operationID)
	if err != nil {
		return ProvisioningCompletionResult{}, err
	}
	if dispatch.Method != nodeproto.MethodServerProvision || dispatch.State != OperationDispatchAcknowledged ||
		dispatch.NodeState != domain.OperationStateSucceeded || len(dispatch.NodeResult) == 0 ||
		inventory.CapturedAt.Before(dispatch.CreatedAt.Add(-time.Minute)) {
		return ProvisioningCompletionResult{}, fmt.Errorf("%w: Native provision dispatch is not awaiting inventory", ErrConflict)
	}
	intent, err := tx.getBindingIntent(ctx, operationID)
	if err != nil {
		return ProvisioningCompletionResult{}, err
	}
	if intent.BackendKind != domain.ServerKindNativeQEMU || intent.NativeDomainUUID == "" {
		return ProvisioningCompletionResult{}, fmt.Errorf("%w: Native provisioning intent is unavailable", ErrConflict)
	}
	var result nodeproto.NativeProvisionResult
	if err := json.Unmarshal(dispatch.NodeResult, &result); err != nil || result.Validate() != nil ||
		result.DomainUUID != intent.NativeDomainUUID {
		return ProvisioningCompletionResult{}, fmt.Errorf("stored Node Native provision result is invalid")
	}
	var request nodeproto.NativeProvisionRequest
	if err := json.Unmarshal(dispatch.Payload, &request); err != nil || request.ValidateIntent() != nil {
		return ProvisioningCompletionResult{}, fmt.Errorf("stored Native provision request is invalid")
	}
	expectedConfig, err := request.CanonicalConfig()
	if err != nil {
		return ProvisioningCompletionResult{}, fmt.Errorf("stored Native provision configuration is invalid")
	}
	expectedConfigDigest, err := expectedConfig.Digest()
	if err != nil {
		return ProvisioningCompletionResult{}, err
	}
	resultConfigDigest, err := result.Configuration.Digest()
	if err != nil || expectedConfigDigest != resultConfigDigest {
		return ProvisioningCompletionResult{}, fmt.Errorf("%w: Node returned a different Native configuration", ErrConflict)
	}
	var expectedVolumeID, expectedObjectID, expectedCloudInitVolumeID, expectedCloudInitID string
	if err := tx.rw.QueryRowContext(ctx, `SELECT id, id || '.' || ownership_marker || '.qcow2'
		FROM volumes WHERE operation_id = ? AND server_id = ? AND role = 'system'
		  AND lifecycle = 'reserved' AND format = 'qcow2'`, operationID, intent.ServerID).Scan(
		&expectedVolumeID, &expectedObjectID); err != nil {
		if errorsIsNoRows(err) {
			return ProvisioningCompletionResult{}, fmt.Errorf("%w: Native system Volume reservation is unavailable", ErrConflict)
		}
		return ProvisioningCompletionResult{}, err
	}
	if result.SystemVolume.VolumeID != expectedVolumeID || result.SystemVolume.ObjectPath != expectedObjectID {
		return ProvisioningCompletionResult{}, fmt.Errorf("%w: Node returned a different Native system Volume", ErrConflict)
	}
	if err := tx.rw.QueryRowContext(ctx, `SELECT id, id || '.' || ownership_marker || '.iso'
		FROM volumes WHERE operation_id = ? AND server_id = ? AND role = 'cloud_init'
		  AND lifecycle = 'reserved' AND format = 'raw'`, operationID, intent.ServerID).Scan(
		&expectedCloudInitVolumeID, &expectedCloudInitID); err != nil {
		if errorsIsNoRows(err) {
			return ProvisioningCompletionResult{}, fmt.Errorf("%w: Native cloud-init Volume reservation is unavailable", ErrConflict)
		}
		return ProvisioningCompletionResult{}, err
	}
	if result.CloudInitVolume.VolumeID != expectedCloudInitVolumeID ||
		result.CloudInitVolume.ObjectPath != expectedCloudInitID {
		return ProvisioningCompletionResult{}, fmt.Errorf("%w: Node returned a different Native cloud-init Volume", ErrConflict)
	}
	expectedDataIDs, err := tx.nativeReservedDataObjectIDs(ctx, operationID, intent.ServerID)
	if err != nil {
		return ProvisioningCompletionResult{}, err
	}
	if !slices.Equal(nativeVolumeFactObjectPaths(result.DataVolumes), expectedDataIDs) {
		return ProvisioningCompletionResult{}, fmt.Errorf("%w: Node returned different Native data Volumes", ErrConflict)
	}
	if err := tx.ReconcileNativeInventorySnapshot(ctx, intent.ProviderID, intent.HostID,
		dispatch.InstallationID, inventory.CapturedAt, *inventory.Native); err != nil {
		return ProvisioningCompletionResult{}, err
	}
	var inventoryID string
	if err := tx.rw.QueryRowContext(ctx, `SELECT id FROM backend_inventory
		WHERE provider_id = ? AND host_id = ? AND backend_kind = 'native_qemu' AND backend_ref = ?
		  AND classification IN ('unclaimed', 'bound') AND marker_server_id = ?
		  AND marker_generation = ? AND marker_incarnation_id = ? AND config_revision = ?`,
		intent.ProviderID, intent.HostID, intent.NativeDomainUUID, intent.ServerID,
		intent.Generation, intent.IncarnationID, result.ConfigurationDigest).Scan(&inventoryID); err != nil {
		if errorsIsNoRows(err) {
			return ProvisioningCompletionResult{}, fmt.Errorf("%w: exact Native backend marker is absent from inventory", ErrConflict)
		}
		return ProvisioningCompletionResult{}, err
	}
	return tx.completeProvisioning(ctx, ProvisioningCompletion{
		OperationID: operationID, InventoryID: inventoryID,
		NativeDomainUUID:      intent.NativeDomainUUID,
		SystemVolumeBackendID: result.SystemVolume.ObjectPath,
		CloudInitBackendID:    result.CloudInitVolume.ObjectPath,
		DataVolumeBackendIDs:  nativeVolumeFactObjectPaths(result.DataVolumes),
		NativeVolumeFacts: append([]nodeproto.NativeVolumeFact{result.SystemVolume},
			append(slices.Clone(result.DataVolumes), result.CloudInitVolume)...),
		NativeConfig:         &result.Configuration,
		NativeProviderDigest: result.ConfigurationDigest,
		ProviderTaskRef:      dispatch.ProviderTaskRef,
	})
}

func nativeVolumeFactObjectPaths(facts []nodeproto.NativeVolumeFact) []string {
	objects := make([]string, len(facts))
	for index, fact := range facts {
		objects[index] = fact.ObjectPath
	}
	return objects
}

// ProvisioningCompletionResult is safe to return after a lost HTTP response;
// an exact repeated completion reports Reused without changing facts.
type ProvisioningCompletionResult struct {
	Operation domain.Operation     `json:"operation"`
	Server    domain.Server        `json:"server"`
	Binding   domain.ServerBinding `json:"binding"`
	Reused    bool                 `json:"reused"`
}

// completeProvisioning commits the inventory-backed Binding, allocations,
// entitlement, first Usage Cycle and terminal Operation in the current transaction.
func (tx *PlatformTx) completeProvisioning(ctx context.Context, input ProvisioningCompletion) (ProvisioningCompletionResult, error) {
	if input.OperationID == "" || input.InventoryID == "" || input.SystemVolumeBackendID == "" ||
		(input.NativeDomainUUID != "") != (input.CloudInitBackendID != "") ||
		(input.NativeDomainUUID != "") != (input.NativeConfig != nil) ||
		(input.NativeDomainUUID != "") != (input.NativeProviderDigest != "") ||
		(input.NativeDomainUUID == "" && len(input.DataVolumeBackendIDs) != 0) || len(input.DataVolumeBackendIDs) > 15 ||
		(input.NativeDomainUUID == "" && len(input.NativeVolumeFacts) != 0) ||
		(input.NativeDomainUUID != "" && len(input.NativeVolumeFacts) != len(input.DataVolumeBackendIDs)+2) ||
		len(input.SystemVolumeBackendID) > 512 || len(input.ProviderTaskRef) > 512 ||
		input.NativeConfig != nil && input.NativeConfig.Validate() != nil ||
		input.NativeProviderDigest != "" && !validDigest(input.NativeProviderDigest) {
		return ProvisioningCompletionResult{}, fmt.Errorf("%w: provisioning completion fields are invalid", ErrInvalid)
	}
	operation, err := tx.GetOperation(ctx, input.OperationID)
	if err != nil {
		return ProvisioningCompletionResult{}, err
	}
	if operation.Type != domain.OperationTypeServerProvision {
		return ProvisioningCompletionResult{}, fmt.Errorf("%w: Operation is not a provision", ErrConflict)
	}
	intent, err := tx.getBindingIntent(ctx, input.OperationID)
	if err != nil {
		return ProvisioningCompletionResult{}, err
	}
	if err := validateCompletionBackend(intent, input); err != nil {
		return ProvisioningCompletionResult{}, err
	}
	if operation.State == domain.OperationStateSucceeded {
		return tx.verifyCompletedProvisioning(ctx, operation, intent, input)
	}
	if err := tx.releasePVEAllocator(ctx, input.OperationID); err != nil {
		return ProvisioningCompletionResult{}, err
	}
	if operation.State != domain.OperationStateRunning && operation.State != domain.OperationStateUncertain ||
		intent.State != domain.BindingIntentReserved {
		return ProvisioningCompletionResult{}, fmt.Errorf("%w: provisioning is not awaiting a confirmed result", ErrConflict)
	}
	if err := tx.requireBackendAllocation(ctx, intent, input); err != nil {
		return ProvisioningCompletionResult{}, err
	}
	bindingID, err := newID("binding")
	if err != nil {
		return ProvisioningCompletionResult{}, err
	}
	binding := domain.ServerBinding{
		ID: bindingID, ServerID: intent.ServerID, ProviderID: intent.ProviderID,
		HostID: intent.HostID, Generation: intent.Generation,
		IncarnationID: intent.IncarnationID, BoundAt: tx.now,
	}
	if intent.PVEGuestType != "" {
		binding.PVE = &domain.PVEBindingRef{GuestType: intent.PVEGuestType, VMID: input.PVEVMID}
	} else {
		binding.Native = &domain.NativeBindingRef{DomainUUID: intent.NativeDomainUUID}
	}
	binding, err = tx.BindServerFromInventory(ctx, BindingClaim{
		OperationID: input.OperationID, InventoryID: input.InventoryID, Binding: binding,
	})
	if err != nil {
		return ProvisioningCompletionResult{}, err
	}
	var volumeID string
	if err := tx.rw.QueryRowContext(ctx, `SELECT id FROM volumes
		WHERE operation_id = ? AND server_id = ? AND role = 'system' AND lifecycle = 'reserved'`,
		input.OperationID, intent.ServerID).Scan(&volumeID); err != nil {
		if errorsIsNoRows(err) {
			return ProvisioningCompletionResult{}, fmt.Errorf("%w: reserved system Volume is unavailable", ErrConflict)
		}
		return ProvisioningCompletionResult{}, err
	}
	if _, err := tx.ActivateVolume(ctx, input.OperationID, volumeID, input.SystemVolumeBackendID, intent.Generation); err != nil {
		return ProvisioningCompletionResult{}, err
	}
	if input.CloudInitBackendID != "" {
		var cloudInitVolumeID string
		if err := tx.rw.QueryRowContext(ctx, `SELECT id FROM volumes
			WHERE operation_id = ? AND server_id = ? AND role = 'cloud_init' AND lifecycle = 'reserved'`,
			input.OperationID, intent.ServerID).Scan(&cloudInitVolumeID); err != nil {
			if errorsIsNoRows(err) {
				return ProvisioningCompletionResult{}, fmt.Errorf("%w: reserved cloud-init Volume is unavailable", ErrConflict)
			}
			return ProvisioningCompletionResult{}, err
		}
		if _, err := tx.ActivateVolume(ctx, input.OperationID, cloudInitVolumeID,
			input.CloudInitBackendID, intent.Generation); err != nil {
			return ProvisioningCompletionResult{}, err
		}
	}
	if input.NativeDomainUUID != "" {
		rows, err := tx.rw.QueryContext(ctx, `SELECT id FROM volumes
			WHERE operation_id = ? AND server_id = ? AND role = 'data' AND lifecycle = 'reserved'
			ORDER BY device_index`, input.OperationID, intent.ServerID)
		if err != nil {
			return ProvisioningCompletionResult{}, err
		}
		volumeIDs := make([]string, 0, len(input.DataVolumeBackendIDs))
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				_ = rows.Close()
				return ProvisioningCompletionResult{}, err
			}
			volumeIDs = append(volumeIDs, id)
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return ProvisioningCompletionResult{}, err
		}
		if err := rows.Close(); err != nil {
			return ProvisioningCompletionResult{}, err
		}
		if len(volumeIDs) != len(input.DataVolumeBackendIDs) {
			return ProvisioningCompletionResult{}, fmt.Errorf("%w: reserved Native data Volumes differ", ErrConflict)
		}
		for index, volumeID := range volumeIDs {
			if _, err := tx.ActivateVolume(ctx, input.OperationID, volumeID,
				input.DataVolumeBackendIDs[index], intent.Generation); err != nil {
				return ProvisioningCompletionResult{}, err
			}
		}
		for _, fact := range input.NativeVolumeFacts {
			if err := tx.updateNativeVolumeFacts(ctx, fact.VolumeID, fact); err != nil {
				return ProvisioningCompletionResult{}, err
			}
		}
	}
	nicRows, err := tx.rw.QueryContext(ctx, `SELECT id FROM server_nics
		WHERE server_id = ? AND reservation_operation_id = ? AND lifecycle = 'reserved'
		ORDER BY id`, intent.ServerID, input.OperationID)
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
	if len(nicIDs) == 0 {
		return ProvisioningCompletionResult{}, fmt.Errorf("%w: provisioning has no reserved NIC", ErrConflict)
	}
	for _, nicID := range nicIDs {
		if err := tx.ActivateNetworkReservation(ctx, input.OperationID, nicID); err != nil {
			return ProvisioningCompletionResult{}, err
		}
	}
	if input.NativeConfig != nil {
		if _, err := tx.commitInitialNativeConfig(ctx, operation, intent.ServerID,
			intent.Generation, "provision", domain.NativeSourceExpressionObservation{
				State: domain.NativeSourceExpressionPlatformExplicit,
			}, *input.NativeConfig, input.NativeProviderDigest); err != nil {
			return ProvisioningCompletionResult{}, err
		}
	}
	if err := tx.allocateResourceReservation(ctx, input.OperationID, intent.ServerID); err != nil {
		return ProvisioningCompletionResult{}, err
	}
	planRevisionID, err := operationSingleResource(operation, domain.ResourceKindPlanRevision)
	if err != nil {
		return ProvisioningCompletionResult{}, err
	}
	if err := tx.PrepareUsageActivation(ctx, input.OperationID, intent.ServerID,
		domain.PlanRevisionID(planRevisionID), operation.Actor.ID); err != nil {
		return ProvisioningCompletionResult{}, err
	}
	server, err := tx.ActivateServer(ctx, intent.ServerID)
	if err != nil {
		return ProvisioningCompletionResult{}, err
	}
	if _, err := tx.evaluateUsageReadiness(ctx, intent.ServerID); err != nil {
		return ProvisioningCompletionResult{}, err
	}
	if err := tx.bindIntentAndAllocation(ctx, intent, binding.ID, input); err != nil {
		return ProvisioningCompletionResult{}, err
	}
	var observation, revision string
	var capturedAt time.Time
	if err := tx.rw.QueryRowContext(ctx, `SELECT observed_json, config_revision, observed_at
		FROM backend_inventory WHERE id = ?`, input.InventoryID).Scan(&observation, &revision, &capturedAt); err != nil {
		return ProvisioningCompletionResult{}, err
	}
	if err := tx.recordInventoryObservation(ctx, binding, observation, revision, capturedAt); err != nil {
		return ProvisioningCompletionResult{}, err
	}
	if err := tx.completeGuestCredential(ctx, operation); err != nil {
		return ProvisioningCompletionResult{}, err
	}
	operation, err = tx.FinishOperation(ctx, input.OperationID, operation.State, OperationFinish{
		State: domain.OperationStateSucceeded, Phase: "complete", ProviderTaskRef: input.ProviderTaskRef,
	})
	if err != nil {
		return ProvisioningCompletionResult{}, err
	}
	return ProvisioningCompletionResult{Operation: operation, Server: server, Binding: binding}, nil
}

func validateCompletionBackend(intent domain.BindingIntent, input ProvisioningCompletion) error {
	switch intent.BackendKind {
	case domain.ServerKindPVEQEMU, domain.ServerKindPVELXC:
		if input.PVEVMID < 100 || input.PVEVMID > 999999999 || input.NativeDomainUUID != "" {
			return fmt.Errorf("%w: PVE completion backend identity is invalid", ErrInvalid)
		}
	case domain.ServerKindNativeQEMU:
		if input.PVEVMID != 0 || input.NativeDomainUUID != intent.NativeDomainUUID {
			return fmt.Errorf("%w: Native completion UUID differs from the reserved identity", ErrConflict)
		}
	default:
		return fmt.Errorf("stored Binding intent kind is invalid")
	}
	return nil
}

func (tx *PlatformTx) requireBackendAllocation(ctx context.Context, intent domain.BindingIntent, input ProvisioningCompletion) error {
	kind := "native_domain_uuid"
	value := intent.NativeDomainUUID
	if intent.PVEGuestType != "" {
		kind = "pve_vmid"
		value = strconv.FormatUint(uint64(input.PVEVMID), 10)
	}
	var count int
	if err := tx.rw.QueryRowContext(ctx, `SELECT COUNT(*) FROM backend_allocations
		WHERE operation_id = ? AND provider_id = ? AND kind = ? AND value = ? AND state = 'reserved'`,
		intent.OperationID, intent.ProviderID, kind, value).Scan(&count); err != nil {
		return err
	}
	if count != 1 {
		return fmt.Errorf("%w: exact backend allocation is unavailable", ErrConflict)
	}
	return nil
}

func (tx *PlatformTx) bindIntentAndAllocation(ctx context.Context, intent domain.BindingIntent, bindingID string, input ProvisioningCompletion) error {
	result, err := tx.rw.ExecContext(ctx, `UPDATE binding_intents SET
		state = 'bound', binding_id = ?, updated_at = ?
		WHERE operation_id = ? AND state IN ('reserved', 'uncertain')`, bindingID, databaseTime(tx.now), intent.OperationID)
	if err != nil {
		return dbError(err)
	}
	if err := requireChanged(result); err != nil {
		return fmt.Errorf("%w: Binding intent state changed", ErrConflict)
	}
	kind := "native_domain_uuid"
	value := intent.NativeDomainUUID
	if intent.PVEGuestType != "" {
		kind = "pve_vmid"
		value = strconv.FormatUint(uint64(input.PVEVMID), 10)
	}
	result, err = tx.rw.ExecContext(ctx, `UPDATE backend_allocations SET state = 'bound', updated_at = ?
		WHERE operation_id = ? AND provider_id = ? AND kind = ? AND value = ?
		  AND state IN ('reserved', 'uncertain')`,
		databaseTime(tx.now), intent.OperationID, intent.ProviderID, kind, value)
	if err != nil {
		return dbError(err)
	}
	if err := requireChanged(result); err != nil {
		return fmt.Errorf("%w: backend allocation state changed", ErrConflict)
	}
	return nil
}

// releaseBackendAllocation closes the exact backend identity only after the
// caller has proof that the corresponding backend no longer exists.
func (tx *PlatformTx) releaseBackendAllocation(ctx context.Context,
	binding domain.ServerBinding) error {
	kind := "native_domain_uuid"
	value := ""
	scope := string(binding.ProviderID)
	if binding.PVE != nil {
		kind = "pve_vmid"
		value = strconv.FormatUint(uint64(binding.PVE.VMID), 10)
		var err error
		scope, err = pveClusterScope(ctx, tx.rw, binding.ProviderID)
		if err != nil {
			return err
		}
	} else if binding.Native != nil {
		value = binding.Native.DomainUUID
	}
	if scope == "" || value == "" {
		return fmt.Errorf("%w: backend allocation identity is invalid", ErrInvalid)
	}
	now := databaseTime(tx.now)
	result, err := tx.rw.ExecContext(ctx, `UPDATE backend_allocations SET state = 'released',
		updated_at = ?, released_at = ? WHERE scope_key = ? AND kind = ? AND value = ?
		  AND state IN ('bound', 'uncertain')`, now, now, scope, kind, value)
	if err != nil {
		return dbError(err)
	}
	if err := requireChanged(result); err != nil {
		return fmt.Errorf("%w: backend allocation is unavailable", ErrConflict)
	}
	return nil
}

func (tx *PlatformTx) verifyCompletedProvisioning(ctx context.Context, operation domain.Operation, intent domain.BindingIntent, input ProvisioningCompletion) (ProvisioningCompletionResult, error) {
	if intent.State != domain.BindingIntentBound || intent.BindingID == "" {
		return ProvisioningCompletionResult{}, fmt.Errorf("completed Operation has no bound Binding intent")
	}
	if input.NativeConfig != nil {
		state, err := tx.nativeConfigState(ctx, intent.ServerID)
		if err != nil {
			return ProvisioningCompletionResult{}, err
		}
		revision := state.Committed
		digest, err := input.NativeConfig.Digest()
		if err != nil || revision.BindingGeneration != intent.Generation || revision.Digest != digest ||
			state.CommittedProviderRev != input.NativeProviderDigest {
			return ProvisioningCompletionResult{}, fmt.Errorf("completed Native configuration facts differ")
		}
	}
	binding, err := tx.CurrentBinding(ctx, intent.ServerID)
	if err != nil {
		return ProvisioningCompletionResult{}, err
	}
	if binding.ID != intent.BindingID || binding.ProviderID != intent.ProviderID || binding.HostID != intent.HostID ||
		binding.Generation != intent.Generation || binding.IncarnationID != intent.IncarnationID ||
		bindingBackendRef(binding) != completedBackendRef(intent, input) {
		return ProvisioningCompletionResult{}, fmt.Errorf("completed provisioning Binding facts differ")
	}
	var complete int
	if err := tx.rw.QueryRowContext(ctx, `SELECT COUNT(*) FROM servers server
		WHERE server.id = ? AND server.lifecycle = 'active'
		  AND EXISTS (SELECT 1 FROM backend_inventory inventory
		    WHERE inventory.id = ? AND inventory.provider_id = ? AND inventory.host_id = ?
		      AND inventory.backend_ref = ? AND inventory.classification = 'bound'
		      AND (? = '' OR (inventory.marker_server_id = ? AND inventory.marker_generation = ?
		        AND inventory.marker_incarnation_id = ?)))
		  AND EXISTS (SELECT 1 FROM volumes WHERE server_id = server.id AND role = 'system'
		    AND lifecycle = 'active' AND backend_object_id = ?)
		  AND (? = '' OR EXISTS (SELECT 1 FROM volumes WHERE server_id = server.id AND role = 'cloud_init'
		    AND lifecycle = 'active' AND backend_object_id = ?))
		  AND EXISTS (SELECT 1 FROM server_nics WHERE server_id = server.id AND lifecycle = 'active')
		  AND EXISTS (SELECT 1 FROM resource_reservations WHERE server_id = server.id AND state = 'allocated')
		  AND EXISTS (SELECT 1 FROM usage_readiness readiness
		    WHERE readiness.server_id = server.id AND readiness.pending_plan_revision_id IS NOT NULL
		      AND (readiness.activated_at IS NULL OR (
		        EXISTS (SELECT 1 FROM server_entitlements WHERE server_id = server.id AND effective_until IS NULL)
		        AND EXISTS (SELECT 1 FROM usage_cycles WHERE server_id = server.id AND state = 'open')
		      )))`,
		intent.ServerID, input.InventoryID, intent.ProviderID, intent.HostID,
		completedBackendRef(intent, input), input.NativeDomainUUID, intent.ServerID, intent.Generation,
		intent.IncarnationID, input.SystemVolumeBackendID,
		input.CloudInitBackendID, input.CloudInitBackendID).Scan(&complete); err != nil {
		return ProvisioningCompletionResult{}, err
	}
	if complete != 1 {
		return ProvisioningCompletionResult{}, fmt.Errorf("completed provisioning facts are incomplete")
	}
	if input.NativeDomainUUID != "" {
		rows, err := tx.rw.QueryContext(ctx, `SELECT backend_object_id FROM volumes
			WHERE server_id = ? AND role = 'data' AND binding_generation = ? AND lifecycle = 'active'
			ORDER BY device_index`, intent.ServerID, intent.Generation)
		if err != nil {
			return ProvisioningCompletionResult{}, err
		}
		stored := make([]string, 0, len(input.DataVolumeBackendIDs))
		for rows.Next() {
			var objectID string
			if err := rows.Scan(&objectID); err != nil {
				_ = rows.Close()
				return ProvisioningCompletionResult{}, err
			}
			stored = append(stored, objectID)
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return ProvisioningCompletionResult{}, err
		}
		if err := rows.Close(); err != nil {
			return ProvisioningCompletionResult{}, err
		}
		if !slices.Equal(stored, input.DataVolumeBackendIDs) {
			return ProvisioningCompletionResult{}, fmt.Errorf("completed Native data Volume facts differ")
		}
	}
	server, err := tx.GetServer(ctx, intent.ServerID)
	if err != nil {
		return ProvisioningCompletionResult{}, err
	}
	return ProvisioningCompletionResult{Operation: operation, Server: server, Binding: binding, Reused: true}, nil
}

func (tx *PlatformTx) nativeReservedDataObjectIDs(ctx context.Context, operationID domain.OperationID,
	serverID domain.ServerID) ([]string, error) {
	rows, err := tx.rw.QueryContext(ctx, `SELECT id || '.' || ownership_marker || '.qcow2'
		FROM volumes WHERE operation_id = ? AND server_id = ? AND role = 'data'
		  AND lifecycle = 'reserved' AND format = 'qcow2' ORDER BY device_index`, operationID, serverID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	objects := make([]string, 0, 15)
	for rows.Next() {
		var objectID string
		if err := rows.Scan(&objectID); err != nil {
			return nil, err
		}
		objects = append(objects, objectID)
	}
	return objects, rows.Err()
}

func completedBackendRef(intent domain.BindingIntent, input ProvisioningCompletion) string {
	if intent.PVEGuestType != "" {
		return pveBackendRef(intent.PVEGuestType, input.PVEVMID)
	}
	return input.NativeDomainUUID
}

func operationSingleResource(operation domain.Operation, kind domain.ResourceKind) (string, error) {
	var id string
	for _, resource := range operation.Resources {
		if resource.Kind != kind {
			continue
		}
		if id != "" {
			return "", fmt.Errorf("Operation contains multiple %s resources", kind)
		}
		id = resource.ID
	}
	if id == "" {
		return "", fmt.Errorf("Operation contains no %s resource", kind)
	}
	return id, nil
}
