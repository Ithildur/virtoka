package pve

import (
	"context"
	"fmt"
	"slices"
	"strconv"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/node/provider"
	"github.com/Ithildur/virtoka/internal/nodeproto"
)

// StartRestore overwrites the current stopped VM using the PVE restore task.
func (driver *Driver) StartRestore(ctx context.Context,
	request nodeproto.BackupRestoreRequest) (nodeproto.ProviderTask, error) {
	providerRepository := request.Repository.Driver == domain.BackupRepositoryProviderStorage
	if request.Validate() != nil || request.CurrentTarget.PVE == nil ||
		providerRepository && driver.backup == nil ||
		!providerRepository && !request.Repository.NeedsStaging() ||
		request.Consistency != domain.BackupCrashConsistent {
		return nodeproto.ProviderTask{}, provider.ErrCapabilityMissing
	}
	if err := driver.requireWriteReady(ctx); err != nil {
		return nodeproto.ProviderTask{}, err
	}
	currentConfig, currentSpec, err := driver.verifyPVERestoreCurrent(ctx, request)
	if err != nil {
		return nodeproto.ProviderTask{}, err
	}
	receipt, err := driver.captureRestorePolicy(ctx, request, currentConfig, currentSpec)
	if err != nil {
		return nodeproto.ProviderTask{}, err
	}
	defer clear(receipt.Initialization)
	receipt.Devices, err = capturePVERestoreDevices(currentConfig, request.CurrentTarget.PVE.GuestType, request.Volumes)
	if err != nil {
		return nodeproto.ProviderTask{}, err
	}
	if providerRepository {
		digest, size, err := driver.backup.BackupContentDigest(ctx,
			request.Repository.PVEStorage, request.BackupObjectID)
		if err != nil || digest != request.BackupDigest || size != request.BackupSizeBytes {
			return nodeproto.ProviderTask{}, provider.ErrOwnershipConflict
		}
	}
	if err := driver.verifyPVERestoreDestination(ctx, request); err != nil {
		return nodeproto.ProviderTask{}, err
	}
	target := request.CurrentTarget.PVE
	base := "/nodes/" + driver.nodeName + "/" + string(target.GuestType)
	if err := driver.requireSchema(ctx, "create", base); err != nil {
		return nodeproto.ProviderTask{}, provider.ErrCapabilityMissing
	}
	archive := request.BackupObjectID
	if request.Repository.NeedsStaging() {
		archive, err = driver.materializePVEExternalBackup(ctx, request)
		if err != nil {
			return nodeproto.ProviderTask{}, err
		}
	}
	arguments := []string{"create", base, "--vmid", strconv.FormatUint(uint64(target.VMID), 10)}
	if target.GuestType == domain.PVEGuestTypeQEMU {
		arguments = append(arguments, "--archive", archive)
	} else {
		arguments = append(arguments, "--ostemplate", archive, "--restore", "1")
	}
	arguments = append(arguments, "--force", "1", "--storage", request.Volumes[0].PVEStorage, "--start", "0",
		"--output-format", "json")
	if err := driver.saveRestoreReceipt(request, receipt); err != nil {
		return nodeproto.ProviderTask{}, err
	}
	raw, err := driver.submit(ctx, arguments)
	if err != nil {
		return nodeproto.ProviderTask{}, err
	}
	upid, err := decodeUPID(raw)
	if err != nil {
		return nodeproto.ProviderTask{}, err
	}
	return nodeproto.ProviderTask{Reference: upid}, nil
}

// PrepareRestoreTarget applies the current typed configuration to the restored
// current VM. Exact repeats are idempotent. Starting the guest is a separate
// journaled Provider dispatch.
func (driver *Driver) PrepareRestoreTarget(ctx context.Context,
	request nodeproto.BackupRestoreRequest) (bool, error) {
	durable := request
	durable.Repository.ClearSecrets()
	if durable.ValidateIntent() != nil || request.CurrentTarget.PVE == nil {
		return false, provider.ErrInvalidTarget
	}
	target := request.CurrentTarget.PVE
	targetBase := "/nodes/" + driver.nodeName + "/" + string(target.GuestType) + "/" +
		strconv.FormatUint(uint64(target.VMID), 10)
	targetConfig, err := driver.readGuestConfig(ctx, targetBase+"/config")
	if err != nil {
		return false, err
	}
	receipt, err := driver.loadRestoreReceipt(request)
	defer clear(receipt.Initialization)
	currentSpec := receipt.Spec
	if err != nil {
		return false, err
	}
	if !targetConfig.matches(currentSpec) {
		if err := driver.requireWriteReady(ctx); err != nil {
			return false, err
		}
		arguments, err := configureArguments(targetBase+"/config", targetConfig.Digest,
			ordinaryPVETags(currentSpec), currentSpec)
		if err != nil {
			return false, provider.ErrInvalidTarget
		}
		if _, err := driver.run(ctx, arguments, nil); err != nil {
			return false, fmt.Errorf("PVE restored configuration outcome is uncertain")
		}
		targetConfig, err = driver.readGuestConfig(ctx, targetBase+"/config")
		if err != nil {
			return false, fmt.Errorf("PVE restored configuration readback is uncertain")
		}
		if !targetConfig.matches(currentSpec) {
			return false, fmt.Errorf("PVE restored configuration is uncertain")
		}
	}
	if _, err := inspectPVERestoreVolumes(targetConfig, target.GuestType, request.Volumes, receipt.Devices); err != nil {
		return false, err
	}
	inspection, err := driver.InspectBackend(ctx, nodeproto.PVEBackendLocateRequest{
		GuestType: target.GuestType, VMID: target.VMID,
	})
	if err != nil {
		return false, err
	}
	if err := driver.applyRestorePolicy(ctx, request, targetConfig, receipt); err != nil {
		return false, err
	}
	receipt.Complete = true
	if err := driver.saveRestoreReceipt(request, receipt); err != nil {
		return false, err
	}
	if request.StartAfterRestore {
		switch inspection.Power {
		case domain.PowerStateRunning:
			return false, nil
		case domain.PowerStateStopped:
			return true, nil
		default:
			return false, provider.ErrProviderBusy
		}
	}
	if inspection.Power != domain.PowerStateStopped {
		return false, provider.ErrProviderBusy
	}
	return false, nil
}

// StartRestoreTarget submits the optional post-restore start as its own task.
func (driver *Driver) StartRestoreTarget(ctx context.Context,
	request nodeproto.BackupRestoreRequest) (nodeproto.ProviderTask, error) {
	durable := request
	durable.Repository.ClearSecrets()
	if durable.ValidateIntent() != nil || request.CurrentTarget.PVE == nil || !request.StartAfterRestore {
		return nodeproto.ProviderTask{}, provider.ErrInvalidTarget
	}
	return driver.StartLifecycle(ctx, nodeproto.MethodServerStart,
		request.CurrentTarget, request.Operation.BindingGeneration)
}

// FinalizeRestore is read-only. Provider writes and the optional start task
// have already crossed their own durable dispatch boundaries.
func (driver *Driver) FinalizeRestore(ctx context.Context,
	request nodeproto.BackupRestoreRequest) (nodeproto.BackupRestoreResult, error) {
	durable := request
	durable.Repository.ClearSecrets()
	if durable.ValidateIntent() != nil || request.CurrentTarget.PVE == nil {
		return nodeproto.BackupRestoreResult{}, provider.ErrInvalidTarget
	}
	target := request.CurrentTarget.PVE
	targetBase := "/nodes/" + driver.nodeName + "/" + string(target.GuestType) + "/" +
		strconv.FormatUint(uint64(target.VMID), 10)
	targetConfig, err := driver.readGuestConfig(ctx, targetBase+"/config")
	if err != nil {
		return nodeproto.BackupRestoreResult{}, err
	}
	receipt, err := driver.loadRestoreReceipt(request)
	defer clear(receipt.Initialization)
	currentSpec := receipt.Spec
	if err != nil {
		return nodeproto.BackupRestoreResult{}, err
	}
	if !targetConfig.matches(currentSpec) {
		return nodeproto.BackupRestoreResult{}, provider.ErrConfigChanged
	}
	volumes, err := inspectPVERestoreVolumes(targetConfig, target.GuestType, request.Volumes, receipt.Devices)
	if err != nil {
		return nodeproto.BackupRestoreResult{}, err
	}
	inspection, err := driver.InspectBackend(ctx, nodeproto.PVEBackendLocateRequest{
		GuestType: target.GuestType, VMID: target.VMID,
	})
	if err != nil {
		return nodeproto.BackupRestoreResult{}, err
	}
	targetConfig, err = driver.readGuestConfig(ctx, targetBase+"/config")
	if err != nil {
		return nodeproto.BackupRestoreResult{}, err
	}
	result := nodeproto.BackupRestoreResult{BackupID: request.BackupID,
		Target: request.CurrentTarget, Volumes: volumes,
		ConfigurationDigest: targetConfig.Digest, Power: inspection.Power}
	if result.Validate() != nil {
		return nodeproto.BackupRestoreResult{}, fmt.Errorf("PVE Backup restore result is invalid")
	}
	return result, nil
}

// ReconcileRestore never infers a completed overwrite from unchanged disk shape.
// The Node's stored UPID drives normal completion; a missing result can release
// occupation only after PVE proves all execution has ended.
func (driver *Driver) ReconcileRestore(ctx context.Context,
	request nodeproto.BackupRestoreRequest) (nodeproto.BackupRestoreResult, domain.OperationState, error) {
	receipt, err := driver.loadRestoreReceipt(request)
	defer clear(receipt.Initialization)
	// A completed overwrite does not prove the later start request has ended.
	observed, observeErr := driver.ObserveLifecycle(ctx, nodeproto.LifecycleRequest{Operation: request.Operation, Target: request.CurrentTarget})
	if observeErr != nil || observed.Active || observed.Lock != "" || observed.Pending {
		return nodeproto.BackupRestoreResult{}, domain.OperationStateUncertain, observeErr
	}
	if err == nil && receipt.Complete {
		result, err := driver.FinalizeRestore(ctx, request)
		if err != nil {
			return nodeproto.BackupRestoreResult{}, domain.OperationStateUncertain, err
		}
		return result, domain.OperationStateSucceeded, nil
	}
	return nodeproto.BackupRestoreResult{}, domain.OperationStateFailed, nil
}

func (driver *Driver) pveRestoreCurrentConfig(ctx context.Context,
	request nodeproto.BackupRestoreRequest) (guestConfigView, domain.ServerSpec, error) {
	current := request.CurrentTarget.PVE
	base := "/nodes/" + driver.nodeName + "/" + string(current.GuestType) + "/" +
		strconv.FormatUint(uint64(current.VMID), 10)
	config, err := driver.readGuestConfig(ctx, base+"/config")
	if err != nil {
		return guestConfigView{}, domain.ServerSpec{}, err
	}
	if config.Digest != request.ExpectedRevision {
		return guestConfigView{}, domain.ServerSpec{}, provider.ErrConfigChanged
	}
	spec, err := config.serverSpec(current.GuestType)
	if err != nil {
		return guestConfigView{}, domain.ServerSpec{}, err
	}
	return config, spec, nil
}

func (driver *Driver) verifyPVERestoreCurrent(ctx context.Context,
	request nodeproto.BackupRestoreRequest) (guestConfigView, domain.ServerSpec, error) {
	config, spec, err := driver.pveRestoreCurrentConfig(ctx, request)
	if err != nil {
		return guestConfigView{}, domain.ServerSpec{}, err
	}
	current := request.CurrentTarget.PVE
	located, err := driver.LocateBackend(ctx, nodeproto.PVEBackendLocateRequest{
		GuestType: current.GuestType, VMID: current.VMID,
	})
	if err != nil {
		return guestConfigView{}, domain.ServerSpec{}, err
	}
	if !located.Exists || located.Backend == nil || located.Backend.Power != domain.PowerStateStopped {
		return guestConfigView{}, domain.ServerSpec{}, provider.ErrProviderBusy
	}
	return config, spec, nil
}

func (driver *Driver) verifyPVERestoreDestination(ctx context.Context,
	request nodeproto.BackupRestoreRequest) error {
	raw, err := driver.get(ctx, "/nodes/"+driver.nodeName+"/storage")
	if err != nil {
		return err
	}
	var storages []storageStatus
	if decodeData(raw, &storages) != nil {
		return fmt.Errorf("PVE storage response is invalid")
	}
	content := "rootdir"
	if request.CurrentTarget.PVE.GuestType == domain.PVEGuestTypeQEMU {
		content = "images"
	}
	for _, storage := range storages {
		if storage.Storage == request.Volumes[0].PVEStorage && bool(storage.Active) &&
			bool(storage.Enabled) && slices.Contains(splitPVEList(storage.Content), content) {
			return nil
		}
	}
	return provider.ErrProviderUnavailable
}

// PVE replaces volume IDs on restore. Capture device identity before that write;
// platform DeviceIndex can differ from the PVE slot after an import.
func capturePVERestoreDevices(config guestConfigView, guestType domain.PVEGuestType,
	targets []nodeproto.BackupRestoreVolumeTarget) (map[string]string, error) {
	disks, err := inspectPVEDisks(config, guestType)
	if err != nil || len(disks) != len(targets) {
		return nil, provider.ErrConfigChanged
	}
	byObject := make(map[string]nodeproto.PVEImportDisk, len(disks))
	for _, disk := range disks {
		if _, duplicate := byObject[disk.BackendObjectID]; duplicate {
			return nil, provider.ErrConfigChanged
		}
		byObject[disk.BackendObjectID] = disk
	}
	devices := make(map[string]string, len(targets))
	for _, target := range targets {
		disk, exists := byObject[target.ObjectID]
		if !exists || disk.Role != target.Role {
			return nil, provider.ErrConfigChanged
		}
		devices[target.VolumeID] = disk.Device
		delete(byObject, target.ObjectID)
	}
	return devices, nil
}

func inspectPVERestoreVolumes(config guestConfigView, guestType domain.PVEGuestType,
	targets []nodeproto.BackupRestoreVolumeTarget, devices map[string]string) ([]nodeproto.BackupRestoreVolumeResult, error) {
	disks, err := inspectPVEDisks(config, guestType)
	if err != nil || len(disks) != len(targets) || len(devices) != len(targets) {
		return nil, provider.ErrConfigChanged
	}
	byDevice := make(map[string]nodeproto.PVEImportDisk, len(disks))
	for _, disk := range disks {
		byDevice[disk.Device] = disk
	}
	result := make([]nodeproto.BackupRestoreVolumeResult, 0, len(targets))
	for _, target := range targets {
		disk, exists := byDevice[devices[target.VolumeID]]
		if !exists || disk.Role != target.Role || disk.Storage != target.PVEStorage || disk.SizeBytes != target.SizeBytes {
			return nil, provider.ErrConfigChanged
		}
		result = append(result, nodeproto.BackupRestoreVolumeResult{VolumeID: target.VolumeID,
			ObjectID: disk.BackendObjectID})
		delete(byDevice, disk.Device)
	}
	return result, nil
}
