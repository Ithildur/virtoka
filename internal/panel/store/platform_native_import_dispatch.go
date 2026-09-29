package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/nativefilter"
	"github.com/Ithildur/virtoka/internal/nicpolicy"
	"github.com/Ithildur/virtoka/internal/nodeproto"
)

// PrepareNativeImportDispatch derives the only ownership-metadata write from
// the immutable candidate and platform-owned resource reservations.
func (s *Platform) PrepareNativeImportDispatch(ctx context.Context,
	operationID domain.OperationID) (OperationDispatch, error) {
	var dispatch OperationDispatch
	err := s.Write(ctx, func(tx *PlatformTx) error {
		var err error
		dispatch, err = tx.prepareNativeImportDispatch(ctx, operationID)
		return err
	})
	return dispatch, err
}

func (tx *PlatformTx) prepareNativeImportDispatch(ctx context.Context,
	operationID domain.OperationID) (OperationDispatch, error) {
	if operationID == "" {
		return OperationDispatch{}, fmt.Errorf("%w: Operation ID is required", ErrInvalid)
	}
	if dispatch, err := getOperationDispatch(ctx, tx.rw, operationID); err == nil {
		return dispatch, nil
	} else if !errors.Is(err, ErrNotFound) {
		return OperationDispatch{}, err
	}
	operation, err := tx.GetOperation(ctx, operationID)
	if err != nil {
		return OperationDispatch{}, err
	}
	intent, err := tx.getBindingIntent(ctx, operationID)
	if err != nil {
		return OperationDispatch{}, err
	}
	if operation.Type != domain.OperationTypeServerImport || operation.State != domain.OperationStateQueued ||
		intent.State != domain.BindingIntentReserved || intent.BackendKind != domain.ServerKindNativeQEMU {
		return OperationDispatch{}, fmt.Errorf("%w: queued Native import is required", ErrConflict)
	}
	host, err := tx.GetHost(ctx, intent.HostID)
	if err != nil {
		return OperationDispatch{}, err
	}
	providerValue, err := tx.GetProvider(ctx, intent.ProviderID)
	if err != nil {
		return OperationDispatch{}, err
	}
	if host.ProviderID != intent.ProviderID || host.Profile != domain.NodeProfileNativeQEMU ||
		host.Lifecycle != domain.HostLifecycleEnrolled || host.Maintenance || host.InstallationID == "" ||
		providerValue.Kind != domain.ProviderKindNativeQEMU || providerValue.State != domain.ProviderStateActive ||
		!host.Capabilities.Has(domain.CapabilityServerImport) ||
		!providerValue.Capabilities.Has(domain.CapabilityServerImport) {
		return OperationDispatch{}, fmt.Errorf("%w: target Host cannot import Native Servers", ErrConflict)
	}
	candidate, err := nativeImportCandidateForOperation(ctx, tx.rw, operationID)
	if err != nil {
		return OperationDispatch{}, err
	}
	if candidate.State != "adopting" || candidate.OperationID != operationID ||
		candidate.ProviderID != intent.ProviderID || candidate.HostID != intent.HostID ||
		candidate.DomainUUID != intent.NativeDomainUUID {
		return OperationDispatch{}, fmt.Errorf("%w: Native import candidate changed", ErrConflict)
	}
	request, err := tx.nativeImportRequest(ctx, operation, intent, candidate)
	if err != nil {
		return OperationDispatch{}, err
	}
	request.VirtFusion = providerValue.Profile == domain.ProviderProfileVirtFusion
	digest, err := nodeproto.NativeImportInputDigest(request)
	if err != nil {
		return OperationDispatch{}, err
	}
	request.Operation.InputDigest = digest
	payload, err := json.Marshal(request)
	if err != nil || len(payload) > 1<<20 {
		return OperationDispatch{}, fmt.Errorf("encode Native import dispatch")
	}
	if _, err := tx.rw.ExecContext(ctx, `INSERT INTO operation_dispatches (
		operation_id, host_id, installation_id, protocol, method, payload_json,
		input_digest, state, created_at
	) VALUES (?, ?, ?, ?, ?, ?, ?, 'prepared', ?)`, operationID, intent.HostID,
		host.InstallationID, nodeproto.ProtocolBusinessV1, nodeproto.MethodServerImport,
		string(payload), digest, databaseTime(tx.now)); err != nil {
		return OperationDispatch{}, dbError(err)
	}
	return getOperationDispatch(ctx, tx.rw, operationID)
}

func nativeImportCandidateForOperation(ctx context.Context, queryer sqlQueryer,
	operationID domain.OperationID) (NativeImportCandidate, error) {
	var id domain.NativeImportCandidateID
	if err := queryer.QueryRowContext(ctx, `SELECT id FROM native_import_candidates
		WHERE operation_id = ?`, operationID).Scan(&id); err != nil {
		if errorsIsNoRows(err) {
			return NativeImportCandidate{}, ErrNotFound
		}
		return NativeImportCandidate{}, err
	}
	return getNativeImportCandidate(ctx, queryer, id)
}

func (tx *PlatformTx) nativeImportRequest(ctx context.Context, operation domain.Operation,
	intent domain.BindingIntent, candidate NativeImportCandidate) (nodeproto.NativeImportRequest, error) {
	request := nodeproto.NativeImportRequest{
		Operation: nodeproto.OperationMeta{OperationID: operation.ID, BindingGeneration: intent.Generation},
		Target: nodeproto.ServerTarget{ServerID: intent.ServerID, IncarnationID: intent.IncarnationID,
			Native: &domain.NativeBindingRef{DomainUUID: intent.NativeDomainUUID}},
		ExpectedDigest:                   candidate.ConfigurationDigest,
		ExpectedProviderDependencyDigest: candidate.Observation.ProviderDependencyDigest,
		OnBoot:                           candidate.Observation.Autostart,
	}
	rows, err := tx.rw.QueryContext(ctx, `SELECT mapping.device, volume.id,
		volume.storage_location_id, volume.object_path, location.root_path, location.mount_identity
		FROM native_import_volumes mapping
		JOIN volumes volume ON volume.id = mapping.volume_id
		JOIN storage_locations location ON location.id = volume.storage_location_id
		WHERE mapping.operation_id = ? AND volume.operation_id = ? AND volume.server_id = ?
		  AND volume.lifecycle = 'reserved' AND location.provider_id = ? AND location.host_id = ?
		  AND location.lifecycle = 'active'
		ORDER BY mapping.device`, operation.ID, operation.ID, intent.ServerID,
		intent.ProviderID, intent.HostID)
	if err != nil {
		return nodeproto.NativeImportRequest{}, err
	}
	locations := make(map[domain.StorageLocationID]nodeproto.NativeStorageTarget)
	for rows.Next() {
		var mapping nodeproto.NativeImportVolumeMapping
		var location nodeproto.NativeStorageTarget
		if err := rows.Scan(&mapping.Device, &mapping.VolumeID, &mapping.Location,
			&mapping.ObjectPath, &location.RootPath, &location.MountIdentity); err != nil {
			_ = rows.Close()
			return nodeproto.NativeImportRequest{}, err
		}
		location.LocationID = mapping.Location
		request.Volumes = append(request.Volumes, mapping)
		locations[location.LocationID] = location
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return nodeproto.NativeImportRequest{}, err
	}
	if err := rows.Close(); err != nil {
		return nodeproto.NativeImportRequest{}, err
	}
	for _, location := range locations {
		request.Locations = append(request.Locations, location)
	}
	slices.SortFunc(request.Locations, func(left, right nodeproto.NativeStorageTarget) int {
		return strings.Compare(string(left.LocationID), string(right.LocationID))
	})
	nicRows, err := tx.rw.QueryContext(ctx, `SELECT nic.id, nic.device_index, nic.mac
		FROM server_nics nic
		JOIN nic_placements placement ON placement.nic_id = nic.id
		WHERE nic.server_id = ? AND nic.reservation_operation_id = ? AND nic.lifecycle = 'reserved'
		  AND placement.operation_id = ? AND placement.host_id = ? AND placement.state = 'reserved'
		ORDER BY nic.device_index`, intent.ServerID, operation.ID, operation.ID, intent.HostID)
	if err != nil {
		return nodeproto.NativeImportRequest{}, err
	}
	for nicRows.Next() {
		var mapping nodeproto.NativeImportNICMapping
		var rawMAC databaseMAC
		if err := nicRows.Scan(&mapping.NICID, &mapping.DeviceIndex, &rawMAC); err != nil {
			_ = nicRows.Close()
			return nodeproto.NativeImportRequest{}, err
		}
		mapping.MAC = rawMAC.String()
		index := slices.IndexFunc(candidate.Observation.NICs, func(nic domain.NativeNICObservation) bool {
			return nic.DeviceIndex == mapping.DeviceIndex && nic.MAC == mapping.MAC
		})
		if index < 0 {
			_ = nicRows.Close()
			return nodeproto.NativeImportRequest{}, ErrConflict
		}
		mapping.VirtFusionPolicyDigest = candidate.Observation.NICs[index].VirtFusionPolicyDigest
		mapping.VirtFusionIPs = candidate.Observation.NICs[index].VirtFusionIPs
		request.NICs = append(request.NICs, mapping)
	}
	if err := nicRows.Err(); err != nil {
		_ = nicRows.Close()
		return nodeproto.NativeImportRequest{}, err
	}
	if err := nicRows.Close(); err != nil {
		return nodeproto.NativeImportRequest{}, err
	}
	return request, nil
}

// ReconcileAndCompleteNativeImport establishes platform ownership only after
// a fresh full inventory repeats the exact metadata and post-write digest.
func (s *Platform) ReconcileAndCompleteNativeImport(ctx context.Context,
	operationID domain.OperationID, inventory InventorySnapshot,
	artifacts *nodeproto.NativeProviderArtifactSet) (ProvisioningCompletionResult, error) {
	var completed ProvisioningCompletionResult
	err := s.Write(ctx, func(tx *PlatformTx) error {
		var err error
		completed, err = tx.reconcileAndCompleteNativeImport(ctx, operationID, inventory, artifacts)
		return err
	})
	return completed, err
}

func (tx *PlatformTx) reconcileAndCompleteNativeImport(ctx context.Context,
	operationID domain.OperationID, inventory InventorySnapshot,
	artifacts *nodeproto.NativeProviderArtifactSet) (ProvisioningCompletionResult, error) {
	if operationID == "" || inventory.Profile != domain.NodeProfileNativeQEMU || inventory.Native == nil ||
		inventory.CapturedAt.IsZero() || inventory.CapturedAt.After(tx.now.Add(time.Minute)) {
		return ProvisioningCompletionResult{}, fmt.Errorf("%w: Native inventory response is invalid", ErrInvalid)
	}
	dispatch, err := getOperationDispatch(ctx, tx.rw, operationID)
	if err != nil {
		return ProvisioningCompletionResult{}, err
	}
	if dispatch.Method != nodeproto.MethodServerImport || dispatch.State != OperationDispatchAcknowledged ||
		dispatch.NodeState != domain.OperationStateSucceeded || len(dispatch.NodeResult) == 0 ||
		inventory.CapturedAt.Before(dispatch.CreatedAt.Add(-time.Minute)) {
		return ProvisioningCompletionResult{}, fmt.Errorf("%w: Native import is not awaiting inventory", ErrConflict)
	}
	operation, err := tx.GetOperation(ctx, operationID)
	if err != nil {
		return ProvisioningCompletionResult{}, err
	}
	intent, err := tx.getBindingIntent(ctx, operationID)
	if err != nil {
		return ProvisioningCompletionResult{}, err
	}
	if operation.State == domain.OperationStateSucceeded {
		return tx.completedNativeImport(ctx, operation, intent)
	}
	if operation.Type != domain.OperationTypeServerImport ||
		(operation.State != domain.OperationStateRunning && operation.State != domain.OperationStateUncertain) ||
		intent.State != domain.BindingIntentReserved || intent.BackendKind != domain.ServerKindNativeQEMU {
		return ProvisioningCompletionResult{}, fmt.Errorf("%w: Native import is not awaiting completion", ErrConflict)
	}
	provider, err := tx.GetProvider(ctx, intent.ProviderID)
	if err != nil {
		return ProvisioningCompletionResult{}, err
	}
	if provider.Kind != domain.ProviderKindNativeQEMU {
		return ProvisioningCompletionResult{}, fmt.Errorf("%w: Native import Provider changed", ErrConflict)
	}
	var request nodeproto.NativeImportRequest
	var result nodeproto.NativeImportResult
	if json.Unmarshal(dispatch.Payload, &request) != nil || request.Validate() != nil ||
		json.Unmarshal(dispatch.NodeResult, &result) != nil || result.Validate() != nil ||
		result.PreviousConfigurationDigest != request.ExpectedDigest ||
		result.Observation.ConfigurationDigest == request.ExpectedDigest ||
		!nativeImportResultMatches(request, result.Observation) {
		return ProvisioningCompletionResult{}, fmt.Errorf("stored Node Native import result is invalid")
	}
	candidate, err := nativeImportCandidateForOperation(ctx, tx.rw, operationID)
	if err != nil {
		return ProvisioningCompletionResult{}, err
	}
	if candidate.State != "adopting" || candidate.OperationID != operationID ||
		candidate.ConfigurationDigest != request.ExpectedDigest || candidate.DomainUUID != intent.NativeDomainUUID {
		return ProvisioningCompletionResult{}, fmt.Errorf("%w: Native import candidate changed", ErrConflict)
	}
	fresh, found := nativeImportObservation(inventory.Native.Domains, intent.NativeDomainUUID)
	if !found || fresh.ConfigurationDigest != result.Observation.ConfigurationDigest ||
		fresh.ArtifactSetDigest != result.Observation.ArtifactSetDigest ||
		!nativeImportResultMatches(request, fresh) {
		return ProvisioningCompletionResult{}, fmt.Errorf("%w: imported ownership metadata is absent from fresh inventory", ErrConflict)
	}
	artifactDigest := ""
	if fresh.Observed.Security.ArtifactOnly || fresh.Observed.Security.NICPolicy == "libvirt_nwfilter" {
		if artifacts == nil || artifacts.Validate() != nil || artifacts.Digest != fresh.ArtifactSetDigest {
			return ProvisioningCompletionResult{}, fmt.Errorf("%w: protected Native Provider artifact does not match inventory", ErrConflict)
		}
		artifactDigest = artifacts.Digest
	} else if artifacts != nil {
		return ProvisioningCompletionResult{}, fmt.Errorf("%w: Native Provider artifact was not requested by inventory", ErrInvalid)
	}
	if err := tx.verifyNativeImportReservations(ctx, operationID, intent, request, fresh); err != nil {
		return ProvisioningCompletionResult{}, err
	}
	if err := tx.ReconcileNativeInventorySnapshot(ctx, intent.ProviderID, intent.HostID,
		dispatch.InstallationID, inventory.CapturedAt, *inventory.Native); err != nil {
		return ProvisioningCompletionResult{}, err
	}
	var inventoryID string
	if err := tx.rw.QueryRowContext(ctx, `SELECT id FROM backend_inventory
		WHERE provider_id = ? AND host_id = ? AND backend_kind = 'native_qemu' AND backend_ref = ?
		  AND classification = 'unclaimed' AND marker_server_id = ? AND marker_generation = ?
		  AND marker_incarnation_id = ? AND config_revision = ?`, intent.ProviderID, intent.HostID,
		intent.NativeDomainUUID, intent.ServerID, intent.Generation, intent.IncarnationID,
		fresh.ConfigurationDigest).Scan(&inventoryID); err != nil {
		if errorsIsNoRows(err) {
			return ProvisioningCompletionResult{}, fmt.Errorf("%w: imported Native backend is not claimable", ErrConflict)
		}
		return ProvisioningCompletionResult{}, err
	}
	bindingID, err := newID("binding")
	if err != nil {
		return ProvisioningCompletionResult{}, err
	}
	binding, err := tx.BindServerFromInventory(ctx, BindingClaim{OperationID: operationID,
		InventoryID: inventoryID, Binding: domain.ServerBinding{ID: bindingID, ServerID: intent.ServerID,
			ProviderID: intent.ProviderID, HostID: intent.HostID, Generation: intent.Generation,
			IncarnationID: intent.IncarnationID,
			Native:        &domain.NativeBindingRef{DomainUUID: intent.NativeDomainUUID}, BoundAt: tx.now}})
	if err != nil {
		return ProvisioningCompletionResult{}, err
	}
	if err := tx.activateNativeImportResources(ctx, operationID, intent, request); err != nil {
		return ProvisioningCompletionResult{}, err
	}
	if artifacts != nil {
		if _, err := tx.storeNativeProviderArtifacts(ctx, operationID, intent.ServerID,
			intent.Generation, fresh.ConfigurationDigest, *artifacts); err != nil {
			return ProvisioningCompletionResult{}, err
		}
		if provider.Profile == domain.ProviderProfileVirtFusion {
			if err := tx.storeVirtFusionNICSecurityPolicies(ctx, operationID, intent.ServerID,
				fresh.NICs, *artifacts); err != nil {
				return ProvisioningCompletionResult{}, err
			}
		}
	}
	config, err := tx.nativeImportedConfig(ctx, operationID, fresh, artifactDigest)
	if err != nil {
		return ProvisioningCompletionResult{}, err
	}
	if _, err := tx.commitInitialNativeConfig(ctx, operation, intent.ServerID, intent.Generation,
		"adopt", fresh.SourceExpression, config, fresh.ConfigurationDigest); err != nil {
		return ProvisioningCompletionResult{}, err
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
		OperationID: operationID, NativeDomainUUID: intent.NativeDomainUUID}); err != nil {
		return ProvisioningCompletionResult{}, err
	}
	if err := tx.RecordObservedServer(ctx, domain.ObservedServer{ServerID: intent.ServerID,
		BindingGeneration: intent.Generation, Power: fresh.Power,
		ProviderRevision: fresh.ConfigurationDigest, ObservedAt: inventory.CapturedAt}, ObservedResources{
		Name: fresh.Name, VCPUs: fresh.VCPUs, MemoryBytes: fresh.MemoryBytes,
	}); err != nil {
		return ProvisioningCompletionResult{}, err
	}
	if _, err := tx.rw.ExecContext(ctx, `UPDATE servers SET suspended = ? WHERE id = ?`, fresh.Suspended, intent.ServerID); err != nil {
		return ProvisioningCompletionResult{}, err
	}
	server.Suspended = fresh.Suspended
	updated, err := tx.rw.ExecContext(ctx, `UPDATE native_import_candidates
		SET state = 'adopted', updated_at = ? WHERE id = ? AND state = 'adopting' AND operation_id = ?`,
		databaseTime(tx.now), candidate.ID, operationID)
	if err != nil {
		return ProvisioningCompletionResult{}, dbError(err)
	}
	if err := requireChanged(updated); err != nil {
		return ProvisioningCompletionResult{}, fmt.Errorf("%w: Native import candidate state changed", ErrConflict)
	}
	operation, err = tx.FinishOperation(ctx, operationID, operation.State, OperationFinish{
		State: domain.OperationStateSucceeded, Phase: "complete", ProviderTaskRef: dispatch.ProviderTaskRef,
	})
	if err != nil {
		return ProvisioningCompletionResult{}, err
	}
	return ProvisioningCompletionResult{Operation: operation, Server: server, Binding: binding}, nil
}

func nativeImportResultMatches(request nodeproto.NativeImportRequest,
	observed domain.NativeBackendObservation) bool {
	if observed.DomainUUID != request.Target.Native.DomainUUID || observed.Marker == nil ||
		observed.MarkerState != domain.MarkerStateValid || observed.Marker.ServerID != request.Target.ServerID ||
		observed.Marker.Generation != request.Operation.BindingGeneration ||
		observed.Marker.IncarnationID != request.Target.IncarnationID || observed.Autostart != request.OnBoot ||
		observed.ProviderDependencyDigest != request.ExpectedProviderDependencyDigest ||
		len(observed.Disks) != len(request.Volumes) || len(observed.NICs) != len(request.NICs) {
		return false
	}
	disks := make(map[string]domain.NativeDiskObservation, len(observed.Disks))
	for _, disk := range observed.Disks {
		disks[disk.Device] = disk
	}
	for _, mapping := range request.Volumes {
		disk, exists := disks[mapping.Device]
		if !exists || disk.VolumeID != mapping.VolumeID || disk.LocationID != mapping.Location ||
			disk.ObjectPath != mapping.ObjectPath {
			return false
		}
	}
	nics := make(map[uint8]domain.NativeNICObservation, len(observed.NICs))
	for _, nic := range observed.NICs {
		nics[nic.DeviceIndex] = nic
	}
	for _, mapping := range request.NICs {
		nic, exists := nics[mapping.DeviceIndex]
		if !exists || nic.NICID != mapping.NICID || nic.MAC != mapping.MAC ||
			nic.VirtFusionPolicyDigest != mapping.VirtFusionPolicyDigest {
			return false
		}
	}
	return true
}

func nativeImportObservation(observations []domain.NativeBackendObservation,
	uuid string) (domain.NativeBackendObservation, bool) {
	for _, observed := range observations {
		if observed.DomainUUID == uuid {
			return observed, true
		}
	}
	return domain.NativeBackendObservation{}, false
}

// storeVirtFusionNICSecurityPolicies records only complete, closed-set
// recognitions for a VirtFusion Provider. Unknown filters intentionally create
// no row and continue to use the encrypted NWFilterCompatibility artifact.
func (tx *PlatformTx) storeVirtFusionNICSecurityPolicies(ctx context.Context,
	operationID domain.OperationID, serverID domain.ServerID,
	nics []domain.NativeNICObservation, artifacts nodeproto.NativeProviderArtifactSet) error {
	recognized, err := nativefilter.Recognize(artifacts)
	if err != nil {
		return fmt.Errorf("recognize protected VirtFusion policy: %w", err)
	}
	byMAC := make(map[string]nativefilter.Recognition, len(recognized))
	for _, recognition := range recognized {
		byMAC[recognition.MAC] = recognition
	}
	for _, nic := range nics {
		recognition, exists := byMAC[nic.MAC]
		if !exists {
			continue
		}
		if nic.NICID == "" || nic.FilterDigest == "" ||
			nic.FilterDigest != recognition.FilterRefDigest {
			return fmt.Errorf("%w: recognized Native NIC filter differs from inventory", ErrConflict)
		}
		probe := domain.NICPolicyInput{NICID: nic.NICID, Generation: 1,
			Target: domain.NativeNICTarget(nic.NICID), MAC: nic.MAC,
			IPv4:     slices.Clone(recognition.Policy.IPv4Prefixes),
			IPv6:     slices.Clone(recognition.Policy.IPv6Prefixes),
			Security: recognition.Policy,
			Layers:   []domain.NICPolicyLayer{{Kind: domain.NICPolicyPlatform, Revision: "recognition/v1"}}}
		if _, err := nicpolicy.CanonicalInput(probe); err != nil {
			return fmt.Errorf("recognized Native NIC policy is invalid: %w", err)
		}
		raw, err := json.Marshal(recognition.Policy)
		if err != nil || len(raw) > 128<<10 {
			return fmt.Errorf("recognized Native NIC policy is oversized")
		}
		var owner domain.ServerID
		if err := tx.rw.QueryRowContext(ctx, `SELECT server_id FROM server_nics
			WHERE id = ? AND server_id = ? AND lifecycle = 'active'`, nic.NICID, serverID).Scan(&owner); err != nil {
			return fmt.Errorf("%w: recognized Native NIC is unavailable", ErrConflict)
		}
		if _, err := tx.rw.ExecContext(ctx, `INSERT INTO native_nic_security_policies (
			nic_id, server_id, source_operation_id, profile, evidence_digest,
			filter_ref_digest, policy_json, binding_state, created_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, 'libvirt', ?)`, nic.NICID, serverID,
			operationID, recognition.Policy.Profile, recognition.Policy.EvidenceDigest,
			recognition.FilterRefDigest, string(raw), databaseTime(tx.now)); err != nil {
			return dbError(err)
		}
	}
	return nil
}

func (tx *PlatformTx) verifyNativeImportReservations(ctx context.Context, operationID domain.OperationID,
	intent domain.BindingIntent, request nodeproto.NativeImportRequest,
	observed domain.NativeBackendObservation) error {
	expected, err := NativeImportResourceLimits(observed)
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
	if vcpus != expected.VCPUs || nics != expected.NICs || memory != expected.MemoryBytes ||
		storage != expected.StorageBytes {
		return fmt.Errorf("%w: imported Native resources changed after confirmation", ErrConflict)
	}
	for _, mapping := range request.Volumes {
		disk, found := nativeImportDisk(observed.Disks, mapping.Device)
		if !found || disk.VolumeID != mapping.VolumeID || disk.LocationID != mapping.Location ||
			disk.ObjectPath != mapping.ObjectPath {
			return fmt.Errorf("%w: imported Native disk mapping changed", ErrConflict)
		}
		backing, err := json.Marshal(nonNilVolumeBacking(disk.BackingChain))
		if err != nil {
			return err
		}
		bitmaps, err := json.Marshal(nonNilVolumeBitmaps(disk.Bitmaps))
		if err != nil {
			return err
		}
		var count int
		if err := tx.rw.QueryRowContext(ctx, `SELECT COUNT(*) FROM native_import_volumes mapping
			JOIN volumes volume ON volume.id = mapping.volume_id
			WHERE mapping.operation_id = ? AND mapping.device = ? AND volume.id = ?
			  AND volume.server_id = ? AND volume.storage_location_id = ? AND volume.object_path = ?
			  AND volume.format = ? AND volume.size_bytes = ? AND volume.backing_state = ?
			  AND volume.backing_chain_json = ? AND volume.bitmaps_json = ?
			  AND volume.lifecycle = 'reserved'`, operationID, mapping.Device,
			mapping.VolumeID, intent.ServerID, mapping.Location, mapping.ObjectPath,
			disk.Format, dbBytes(disk.CapacityBytes), disk.BackingState,
			string(backing), string(bitmaps)).Scan(&count); err != nil {
			return err
		}
		if count != 1 {
			return fmt.Errorf("%w: imported Native Volume reservation changed", ErrConflict)
		}
	}
	for _, mapping := range request.NICs {
		var count int
		if _, err := canonicalMAC(mapping.MAC); err != nil {
			return fmt.Errorf("stored imported Native MAC is invalid")
		}
		if err := tx.rw.QueryRowContext(ctx, `SELECT COUNT(*) FROM server_nics nic
			JOIN nic_placements placement ON placement.nic_id = nic.id
			WHERE nic.id = ? AND nic.server_id = ? AND nic.reservation_operation_id = ?
			  AND nic.device_index = ? AND nic.mac = ? AND nic.lifecycle = 'reserved'
			  AND placement.binding_generation = ? AND placement.host_id = ?
			  AND placement.state = 'reserved' AND placement.operation_id = ?`, mapping.NICID,
			intent.ServerID, operationID, mapping.DeviceIndex, dbMAC(mapping.MAC), intent.Generation,
			intent.HostID, operationID).Scan(&count); err != nil {
			return err
		}
		if count != 1 {
			return fmt.Errorf("%w: imported Native NIC reservation changed", ErrConflict)
		}
	}
	return nil
}

func (tx *PlatformTx) activateNativeImportResources(ctx context.Context, operationID domain.OperationID,
	intent domain.BindingIntent, request nodeproto.NativeImportRequest) error {
	for _, mapping := range request.Volumes {
		if _, err := tx.ActivateVolume(ctx, operationID, mapping.VolumeID,
			mapping.ObjectPath, intent.Generation); err != nil {
			return err
		}
	}
	for _, mapping := range request.NICs {
		if err := tx.ActivateNetworkReservation(ctx, operationID, mapping.NICID); err != nil {
			return err
		}
	}
	return nil
}

func (tx *PlatformTx) nativeImportedConfig(ctx context.Context, operationID domain.OperationID,
	observed domain.NativeBackendObservation, artifactDigest string) (domain.NativeConfig, error) {
	roles := make(map[string]struct {
		role  string
		index uint8
	})
	rows, err := tx.rw.QueryContext(ctx, `SELECT mapping.device, volume.role, volume.device_index
		FROM native_import_volumes mapping JOIN volumes volume ON volume.id = mapping.volume_id
		WHERE mapping.operation_id = ? ORDER BY volume.device_index`, operationID)
	if err != nil {
		return domain.NativeConfig{}, err
	}
	for rows.Next() {
		var device, role string
		var index uint8
		if err := rows.Scan(&device, &role, &index); err != nil {
			_ = rows.Close()
			return domain.NativeConfig{}, err
		}
		roles[device] = struct {
			role  string
			index uint8
		}{role: role, index: index}
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return domain.NativeConfig{}, err
	}
	if err := rows.Close(); err != nil {
		return domain.NativeConfig{}, err
	}
	config := nativeConfigFromObservation(observed, roles, artifactDigest)
	for index := range config.NICs {
		nic := &config.NICs[index]
		if nic.FilterDigest == "" {
			continue
		}
		var filterDigest string
		err := tx.rw.QueryRowContext(ctx, `SELECT filter_ref_digest
			FROM native_nic_security_policies
			WHERE source_operation_id = ? AND nic_id = ? AND binding_state = 'libvirt'`,
			operationID, nic.NICID).Scan(&filterDigest)
		if errorsIsNoRows(err) {
			continue
		}
		if err != nil {
			return domain.NativeConfig{}, err
		}
		if filterDigest != nic.FilterDigest {
			return domain.NativeConfig{}, fmt.Errorf("%w: recognized Native NIC filter changed", ErrConflict)
		}
		nic.Management = domain.NativeManagement{Level: domain.NativeManagementCompatible,
			Reason: "existing_nic_policy"}
	}
	if config.Validate() != nil {
		return domain.NativeConfig{}, fmt.Errorf("%w: imported Native configuration cannot be represented safely", ErrConflict)
	}
	return config, nil
}

func nativeConfigFromObservation(observed domain.NativeBackendObservation, roles map[string]struct {
	role  string
	index uint8
}, artifactDigest string) domain.NativeConfig {
	config := domain.NativeConfig{SchemaVersion: 1, Name: observed.Name,
		Description: observed.Description, Tags: slices.Clone(observed.Tags), OnBoot: observed.Autostart,
		Machine: domain.NativeMachineABI{Architecture: observed.Observed.Machine.Architecture,
			Machine: observed.Observed.Machine.Machine, Management: observed.Observed.Machine.Management},
		CPU: domain.NativeCPUProfile{Mode: observed.Observed.CPU.Mode, Model: observed.Observed.CPU.Model,
			Topology: domain.NativeCPUTopology{Sockets: observed.Observed.CPU.Topology.Sockets,
				Dies: observed.Observed.CPU.Topology.Dies, Clusters: observed.Observed.CPU.Topology.Clusters,
				Cores: observed.Observed.CPU.Topology.Cores, Threads: observed.Observed.CPU.Topology.Threads},
			Management: observed.Observed.CPU.Management},
		Resources: domain.NativeResourceEnvelope{VCPUs: observed.Observed.Resources.VCPUsCurrent,
			VCPUsMaximum:       observed.Observed.Resources.VCPUsMaximum,
			MemoryBytes:        observed.Observed.Resources.MemoryCurrentBytes,
			MemoryMaximumBytes: observed.Observed.Resources.MemoryMaximumBytes,
			Management:         observed.Observed.Resources.Management},
		Firmware: domain.NativeFirmwarePolicy{Type: observed.Observed.Firmware.Type,
			SecureBoot: observed.Observed.Firmware.SecureBoot, NVRAM: observed.Observed.Firmware.NVRAM,
			TPMModel: observed.Observed.Firmware.TPMModel, TPMVersion: observed.Observed.Firmware.TPMVersion,
			Management: observed.Observed.Firmware.Management},
		Boot: domain.NativeBootPolicy{Management: observed.Observed.Boot.Management},
		GuestAgent: domain.NativeGuestAgentPolicy{Enabled: observed.Observed.GuestAgent,
			Management: domain.NativeManagement{Level: domain.NativeManagementCanonical}},
		OSInit: domain.NativeOSInitPolicy{Kind: "none", DataSource: "none",
			Management: domain.NativeManagement{Level: domain.NativeManagementCompatible,
				Reason: "existing_initialization"}},
		HyperV: domain.NativeHyperVPolicy{Enabled: observed.Observed.HyperV.Enabled,
			Features:   slices.Clone(observed.Observed.HyperV.Features),
			Management: observed.Observed.HyperV.Management},
		Console: domain.NativeConsolePolicy{Protocol: observed.Observed.Console.Protocol,
			Video: observed.Observed.Console.Video, Management: observed.Observed.Console.Management},
		Security: domain.NativeSecurityPolicy{Isolation: observed.Observed.Security.Isolation,
			NICPolicy: observed.Observed.Security.NICPolicy, Management: observed.Observed.Security.Management},
	}
	for _, feature := range observed.Observed.CPU.Features {
		config.CPU.Features = append(config.CPU.Features,
			domain.NativeCPUFeature{Name: feature.Name, Policy: feature.Policy})
	}
	slices.SortFunc(config.CPU.Features, domain.CompareNativeCPUFeatures)
	for _, item := range observed.Observed.Boot.Order {
		if item == "disk" {
			item = string(domain.NativeBootSystemDisk)
		}
		config.Boot.Order = append(config.Boot.Order, domain.NativeBootDevice(item))
	}
	if observed.Observed.Resources.BalloonModel != "" && observed.Observed.Resources.BalloonModel != "none" {
		config.Balloon = domain.NativeBalloonPolicy{Enabled: true,
			MinimumBytes: observed.Observed.Resources.MemoryCurrentBytes, TargetingPolicy: "fixed_minimum",
			Management: domain.NativeManagement{Level: domain.NativeManagementCompatible,
				Reason: "existing_balloon_policy"}}
	} else {
		config.Balloon = domain.NativeBalloonPolicy{TargetingPolicy: "disabled",
			Management: domain.NativeManagement{Level: domain.NativeManagementCanonical}}
	}
	if observed.Observed.Console.Management.Level == domain.NativeManagementCanonical {
		config.Console.Access = "panel_proxy"
	} else if observed.Observed.Console.Protocol == "vnc" && observed.Observed.Console.Loopback {
		config.Console.Access = "provider_loopback"
	} else {
		config.Console.Access = "provider_existing"
	}
	if observed.Observed.Security.Management.Level == domain.NativeManagementCanonical {
		config.Security.Isolation = "svirt_required"
	}
	for _, observedController := range observed.Observed.Controllers {
		config.Controllers = append(config.Controllers, domain.NativeController{Type: observedController.Type,
			Index: observedController.Index, Model: observedController.Model, IOThread: observedController.IOThread,
			Address:    observedController.Address,
			Management: observedController.Management})
	}
	slices.SortFunc(config.Controllers, func(left, right domain.NativeController) int {
		if order := strings.Compare(left.Type, right.Type); order != 0 {
			return order
		}
		if left.Index < right.Index {
			return -1
		}
		if left.Index > right.Index {
			return 1
		}
		return strings.Compare(left.Address, right.Address)
	})
	for _, observedDisk := range observed.Disks {
		mapping := roles[observedDisk.Device]
		config.Disks = append(config.Disks, domain.NativeDiskAttachment{VolumeID: observedDisk.VolumeID,
			Role: mapping.role, DeviceIndex: mapping.index, Serial: observedDisk.Serial, Format: observedDisk.DriverFormat,
			Bus: observedDisk.Bus, Target: observedDisk.Device, Address: observedDisk.Address,
			Cache: observedDisk.Cache, IO: observedDisk.IO, Discard: observedDisk.Discard, SSD: observedDisk.SSD,
			IOThread: observedDisk.IOThread,
			ReadOnly: observedDisk.ReadOnly, QoS: observedDisk.QoS, Management: observedDisk.Management})
	}
	slices.SortFunc(config.Disks, func(left, right domain.NativeDiskAttachment) int {
		return int(left.DeviceIndex) - int(right.DeviceIndex)
	})
	for _, observedMedia := range observed.Media {
		config.Media = append(config.Media, domain.NativeMediaAttachment{Device: observedMedia.Device,
			Bus: observedMedia.Bus, Address: observedMedia.Address, SourceKind: observedMedia.SourceKind,
			LocationID: observedMedia.LocationID, ObjectPath: observedMedia.ObjectPath,
			Format: observedMedia.Format, Management: observedMedia.Management})
	}
	slices.SortFunc(config.Media, func(left, right domain.NativeMediaAttachment) int {
		return strings.Compare(left.Bus+":"+left.Device+":"+left.Address,
			right.Bus+":"+right.Device+":"+right.Address)
	})
	for _, observedNIC := range observed.NICs {
		config.NICs = append(config.NICs, domain.NativeNICAttachment{NICID: observedNIC.NICID,
			DeviceIndex: observedNIC.DeviceIndex, MAC: observedNIC.MAC, Bridge: observedNIC.Bridge,
			VLANID: observedNIC.VLANID, Model: observedNIC.Model, Target: observedNIC.Target,
			Address: observedNIC.Address, Rate: observedNIC.Rate,
			FilterDigest: observedNIC.FilterDigest, VirtFusionPolicyDigest: observedNIC.VirtFusionPolicyDigest,
			Management: observedNIC.Management})
	}
	slices.SortFunc(config.NICs, func(left, right domain.NativeNICAttachment) int {
		return int(left.DeviceIndex) - int(right.DeviceIndex)
	})
	if observed.Observed.Security.ArtifactOnly {
		config.Unknown = &domain.NativeUnknownConfig{ArtifactSetDigest: artifactDigest,
			Management: domain.NativeManagement{Level: domain.NativeManagementPreservedOnly,
				Reason: "protected_provider_artifact"}}
	}
	return config
}

func (tx *PlatformTx) completedNativeImport(ctx context.Context, operation domain.Operation,
	intent domain.BindingIntent) (ProvisioningCompletionResult, error) {
	if operation.Type != domain.OperationTypeServerImport || intent.State != domain.BindingIntentBound ||
		intent.BindingID == "" {
		return ProvisioningCompletionResult{}, fmt.Errorf("completed Native import facts are invalid")
	}
	server, err := tx.GetServer(ctx, intent.ServerID)
	if err != nil {
		return ProvisioningCompletionResult{}, err
	}
	binding, err := tx.CurrentBinding(ctx, intent.ServerID)
	if err != nil {
		return ProvisioningCompletionResult{}, err
	}
	candidate, err := nativeImportCandidateForOperation(ctx, tx.rw, operation.ID)
	if err != nil {
		return ProvisioningCompletionResult{}, err
	}
	if server.Lifecycle != domain.ServerLifecycleActive || binding.ID != intent.BindingID ||
		binding.Generation != intent.Generation || binding.Native == nil ||
		binding.Native.DomainUUID != intent.NativeDomainUUID || candidate.State != "adopted" {
		return ProvisioningCompletionResult{}, fmt.Errorf("completed Native import facts differ")
	}
	return ProvisioningCompletionResult{Operation: operation, Server: server, Binding: binding, Reused: true}, nil
}
