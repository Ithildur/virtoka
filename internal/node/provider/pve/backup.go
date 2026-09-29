package pve

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/node/provider"
	"github.com/Ithildur/virtoka/internal/nodeproto"
)

// VerifyBackup hashes the exact archive without mutating PVE storage. An
// absent or checksum-mismatched object is a completed health observation;
// transport/provider failures remain errors so callers do not record false
// corruption during an outage.
func (driver *Driver) VerifyBackup(ctx context.Context,
	request nodeproto.BackupVerifyRequest) (nodeproto.BackupVerifyResult, error) {
	if request.Validate() != nil || request.Profile != domain.NodeProfilePVE {
		return nodeproto.BackupVerifyResult{}, provider.ErrInvalidTarget
	}
	if request.Repository.NeedsStaging() {
		health, err := driver.verifyPVEExternalBackup(ctx, request)
		if err != nil {
			return nodeproto.BackupVerifyResult{}, err
		}
		return nodeproto.BackupVerifyResult{BackupID: request.BackupID, Health: health}, nil
	}
	deleteRequest := nodeproto.BackupDeleteRequest{Operation: request.Operation,
		Profile: request.Profile, BackupID: request.BackupID, Method: request.Method,
		BaseBackupID: request.BaseBackupID, ChainRootID: request.ChainRootID,
		ChainDepth: request.ChainDepth, Checkpoint: request.Checkpoint,
		Repository: request.Repository, ObjectID: request.ObjectID, Digest: request.Digest,
		SizeBytes: request.SizeBytes, Consistency: request.Consistency, Volumes: request.Volumes}
	found, err := driver.verifyBackupDeleteTarget(ctx, deleteRequest)
	if err != nil {
		if errors.Is(err, provider.ErrConfigChanged) || errors.Is(err, provider.ErrOwnershipConflict) {
			return nodeproto.BackupVerifyResult{BackupID: request.BackupID,
				Health: domain.BackupHealthCorrupt}, nil
		}
		return nodeproto.BackupVerifyResult{}, err
	}
	health := domain.BackupHealthHealthy
	if !found {
		health = domain.BackupHealthMissing
	}
	return nodeproto.BackupVerifyResult{BackupID: request.BackupID, Health: health}, nil
}

type backupContent struct {
	VolumeID string  `json:"volid"`
	Content  string  `json:"content"`
	Notes    string  `json:"notes"`
	VMID     pveUint `json:"vmid"`
	Size     pveUint `json:"size"`
}

// StartBackup submits one fixed vzdump request after proving the current
// Volume set and allowlisted PVE storage.
func (driver *Driver) StartBackup(ctx context.Context,
	request nodeproto.BackupCreateRequest) (nodeproto.ProviderTask, error) {
	providerRepository := request.Repository.Driver == domain.BackupRepositoryProviderStorage
	if request.Validate() != nil || request.Target.PVE == nil ||
		providerRepository && driver.backup == nil ||
		!request.AcceptsConsistency(domain.BackupCrashConsistent) ||
		request.Repository.Driver == domain.BackupRepositoryProviderStorage && request.Repository.EncryptionRequired ||
		request.Repository.Driver != domain.BackupRepositoryProviderStorage &&
			!request.Repository.NeedsStaging() {
		return nodeproto.ProviderTask{}, provider.ErrCapabilityMissing
	}
	if err := driver.verifyBackupTarget(ctx, request); err != nil {
		return nodeproto.ProviderTask{}, err
	}
	if request.Repository.NeedsStaging() {
		directory, err := driver.pveBackupStage(request.Operation.OperationID)
		if err != nil {
			return nodeproto.ProviderTask{}, err
		}
		if _, _, err := findPVEExternalArchive(directory, request.Target.PVE.GuestType,
			request.Target.PVE.VMID); err == nil {
			return nodeproto.ProviderTask{Reference: "pve-backup:" + string(request.BackupID),
				Complete: true, Succeeded: true}, nil
		} else if !errors.Is(err, os.ErrNotExist) {
			return nodeproto.ProviderTask{}, err
		}
	} else {
		existing, err := driver.findBackupContent(ctx, request)
		if err != nil {
			return nodeproto.ProviderTask{}, err
		}
		if existing != nil {
			return nodeproto.ProviderTask{Reference: "pve-backup:" + string(request.BackupID),
				Complete: true, Succeeded: true}, nil
		}
	}
	if err := driver.requireWriteReady(ctx); err != nil {
		return nodeproto.ProviderTask{}, err
	}
	marker := backupNote(request.BackupID)
	arguments := []string{
		"create", "/nodes/" + driver.nodeName + "/vzdump",
		"--vmid", strconv.FormatUint(uint64(request.Target.PVE.VMID), 10),
		"--mode", "snapshot", "--compress", "zstd", "--remove", "0",
		"--notes-template", marker,
		"--output-format", "json",
	}
	if request.Repository.NeedsStaging() {
		directory, err := driver.pveBackupStage(request.Operation.OperationID)
		if err != nil {
			return nodeproto.ProviderTask{}, err
		}
		arguments = append(arguments, "--dumpdir", directory)
	} else {
		arguments = append(arguments, "--storage", request.Repository.PVEStorage)
	}
	if limit := request.Execution.RateLimitBPS(); limit != 0 {
		// PVE vzdump accepts KiB/s. Round down only after keeping a minimum
		// non-zero limit so a configured cap can never become unlimited.
		kibPerSecond := uint64(limit) / 1024
		if kibPerSecond == 0 {
			kibPerSecond = 1
		}
		arguments = append(arguments, "--bwlimit", strconv.FormatUint(kibPerSecond, 10))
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

// FinalizeBackup binds the unique notes marker to a byte-level verified local
// archive. Each platform Volume points at the same vzdump object because PVE
// stores a guest backup as one archive.
func (driver *Driver) FinalizeBackup(ctx context.Context,
	request nodeproto.BackupCreateRequest) (nodeproto.BackupCreateResult, error) {
	if request.Validate() != nil || request.Target.PVE == nil ||
		request.Repository.Driver == domain.BackupRepositoryProviderStorage && driver.backup == nil {
		return nodeproto.BackupCreateResult{}, provider.ErrInvalidTarget
	}
	if request.Repository.NeedsStaging() {
		return driver.finalizePVEExternalBackup(ctx, request)
	}
	content, err := driver.findBackupContent(ctx, request)
	if err != nil {
		return nodeproto.BackupCreateResult{}, err
	}
	if content == nil {
		return nodeproto.BackupCreateResult{}, fmt.Errorf("PVE Backup object is not visible")
	}
	digest, size, err := driver.backup.BackupContentDigest(ctx,
		request.Repository.PVEStorage, content.VolumeID)
	if err != nil {
		return nodeproto.BackupCreateResult{}, err
	}
	if content.Size != 0 && domain.Bytes(content.Size) != size {
		return nodeproto.BackupCreateResult{}, fmt.Errorf("PVE Backup size differs from storage content")
	}
	volumes := make([]domain.BackupVolume, len(request.Volumes))
	for index, volume := range request.Volumes {
		volumes[index] = domain.BackupVolume{VolumeID: volume.VolumeID, Storage: volume.Storage,
			Role: volume.Role, Format: volume.Format, DeviceIndex: volume.DeviceIndex,
			Size: volume.SizeBytes, Digest: digest, ObjectID: content.VolumeID}
	}
	result := nodeproto.BackupCreateResult{BackupID: request.BackupID,
		Method: request.Method, BaseBackupID: request.BaseBackupID,
		ChainRootID: request.ChainRootID, ChainDepth: request.ChainDepth,
		Checkpoint: request.Checkpoint,
		ObjectID:   content.VolumeID, Digest: digest, SizeBytes: size,
		Consistency: domain.BackupCrashConsistent, Volumes: volumes}
	if result.Validate() != nil {
		return nodeproto.BackupCreateResult{}, fmt.Errorf("PVE Backup result is invalid")
	}
	return result, nil
}

// ReconcileBackup never starts another vzdump. A uniquely marked, readable
// archive proves success; absence cannot disprove a request whose UPID was
// lost, so it remains uncertain. Staged repositories resume publication of
// the operation-owned archive before reporting success.
func (driver *Driver) ReconcileBackup(ctx context.Context,
	request nodeproto.BackupCreateRequest) (provider.BackupCreateReconcile, error) {
	if request.Repository.NeedsStaging() {
		result, err := driver.finalizePVEExternalBackup(ctx, request)
		if err != nil {
			return provider.BackupCreateReconcile{State: domain.OperationStateUncertain}, err
		}
		return provider.BackupCreateReconcile{Result: result, State: domain.OperationStateSucceeded}, nil
	}
	result, err := driver.FinalizeBackup(ctx, request)
	if err != nil {
		return provider.BackupCreateReconcile{State: domain.OperationStateUncertain}, nil
	}
	return provider.BackupCreateReconcile{Result: result, State: domain.OperationStateSucceeded}, nil
}

// StartBackupDelete removes one exact verified archive. PVE may finish within
// the fixed delay and return null, or return a UPID for later reconciliation.
func (driver *Driver) StartBackupDelete(ctx context.Context,
	request nodeproto.BackupDeleteRequest) (nodeproto.ProviderTask, error) {
	if request.Validate() != nil || request.Profile != domain.NodeProfilePVE ||
		request.Repository.Driver == domain.BackupRepositoryProviderStorage && driver.backup == nil {
		return nodeproto.ProviderTask{}, provider.ErrInvalidTarget
	}
	if request.Repository.NeedsStaging() {
		if err := driver.deletePVEExternalBackup(ctx, request); err != nil {
			return nodeproto.ProviderTask{}, err
		}
		return nodeproto.ProviderTask{Reference: "pve-backup-delete:" + string(request.BackupID),
			Complete: true, Succeeded: true}, nil
	}
	found, err := driver.verifyBackupDeleteTarget(ctx, request)
	if err != nil {
		return nodeproto.ProviderTask{}, err
	}
	if !found {
		return nodeproto.ProviderTask{}, provider.ErrConfigChanged
	}
	if err := driver.requireWriteReady(ctx); err != nil {
		return nodeproto.ProviderTask{}, err
	}
	raw, err := driver.submit(ctx, []string{
		"delete", "/nodes/" + driver.nodeName + "/storage/" +
			request.Repository.PVEStorage + "/content/" + url.PathEscape(request.ObjectID),
		"--delay", "5", "--output-format", "json",
	})
	if err != nil {
		return nodeproto.ProviderTask{}, err
	}
	if upid, decodeErr := decodeUPID(raw); decodeErr == nil {
		return nodeproto.ProviderTask{Reference: upid}, nil
	}
	var completed any
	if json.Unmarshal(unwrapData(raw), &completed) != nil || completed != nil {
		return nodeproto.ProviderTask{}, fmt.Errorf("PVE Backup delete response is invalid")
	}
	return nodeproto.ProviderTask{Reference: "pve-backup-delete:" + string(request.BackupID),
		Complete: true, Succeeded: true}, nil
}

// FinalizeBackupDelete checks absence on Provider storage. Staged repositories
// finish deleting the pinned remote archive and manifest or PBS snapshot.
func (driver *Driver) FinalizeBackupDelete(ctx context.Context,
	request nodeproto.BackupDeleteRequest) (nodeproto.BackupDeleteResult, error) {
	if request.Validate() != nil || request.Profile != domain.NodeProfilePVE {
		return nodeproto.BackupDeleteResult{}, provider.ErrInvalidTarget
	}
	if request.Repository.NeedsStaging() {
		if err := driver.deletePVEExternalBackup(ctx, request); err != nil {
			return nodeproto.BackupDeleteResult{}, err
		}
		return nodeproto.BackupDeleteResult{BackupID: request.BackupID, Deleted: true}, nil
	}
	found, err := driver.verifyBackupDeleteTarget(ctx, request)
	if err != nil {
		return nodeproto.BackupDeleteResult{}, err
	}
	if found {
		return nodeproto.BackupDeleteResult{}, provider.ErrOwnershipConflict
	}
	return nodeproto.BackupDeleteResult{BackupID: request.BackupID, Deleted: true}, nil
}

// ReconcileBackupDelete only observes Provider storage; a surviving object
// remains uncertain. Staged repositories resume the pinned remote deletion.
func (driver *Driver) ReconcileBackupDelete(ctx context.Context,
	request nodeproto.BackupDeleteRequest) (nodeproto.BackupDeleteResult, domain.OperationState, error) {
	if request.Validate() != nil || request.Profile != domain.NodeProfilePVE {
		return nodeproto.BackupDeleteResult{}, domain.OperationStateFailed, provider.ErrInvalidTarget
	}
	if request.Repository.NeedsStaging() {
		if err := driver.deletePVEExternalBackup(ctx, request); err != nil {
			return nodeproto.BackupDeleteResult{}, domain.OperationStateUncertain, err
		}
		return nodeproto.BackupDeleteResult{BackupID: request.BackupID, Deleted: true},
			domain.OperationStateSucceeded, nil
	}
	found, err := driver.verifyBackupDeleteTarget(ctx, request)
	if err != nil {
		return nodeproto.BackupDeleteResult{}, domain.OperationStateUncertain, err
	}
	if found {
		return nodeproto.BackupDeleteResult{}, domain.OperationStateUncertain, nil
	}
	return nodeproto.BackupDeleteResult{BackupID: request.BackupID, Deleted: true},
		domain.OperationStateSucceeded, nil
}

func (driver *Driver) verifyBackupDeleteTarget(ctx context.Context,
	request nodeproto.BackupDeleteRequest) (bool, error) {
	if request.Validate() != nil || request.Profile != domain.NodeProfilePVE || driver.backup == nil {
		return false, provider.ErrInvalidTarget
	}
	raw, err := driver.get(ctx, "/nodes/"+driver.nodeName+"/storage/"+
		request.Repository.PVEStorage+"/content", "--content", "backup")
	if err != nil {
		return false, err
	}
	var contents []backupContent
	if decodeData(raw, &contents) != nil {
		return false, fmt.Errorf("PVE Backup content response is invalid")
	}
	for _, content := range contents {
		if content.VolumeID != request.ObjectID {
			continue
		}
		if content.Content != "backup" || content.Notes != backupNote(request.BackupID) ||
			content.Size != 0 && domain.Bytes(content.Size) != request.SizeBytes {
			return false, provider.ErrOwnershipConflict
		}
		digest, size, err := driver.backup.BackupContentDigest(ctx,
			request.Repository.PVEStorage, content.VolumeID)
		if err != nil {
			return false, err
		}
		if digest != request.Digest || size != request.SizeBytes {
			return false, provider.ErrConfigChanged
		}
		return true, nil
	}
	return false, nil
}

func (driver *Driver) verifyBackupTarget(ctx context.Context, request nodeproto.BackupCreateRequest) error {
	target := request.Target.PVE
	base := "/nodes/" + driver.nodeName + "/" + string(target.GuestType) + "/" +
		strconv.FormatUint(uint64(target.VMID), 10)
	config, err := driver.readGuestConfig(ctx, base+"/config")
	if err != nil {
		return err
	}
	if lock, err := config.configLock(); err != nil {
		return err
	} else if lock != "" {
		return provider.ErrProviderBusy
	}
	disks, err := inspectPVEDisks(config, target.GuestType)
	if err != nil || len(disks) != len(request.Volumes) {
		return provider.ErrConfigChanged
	}
	expectedDisks := make(map[string]nodeproto.BackupVolumeTarget, len(request.Volumes))
	for _, volume := range request.Volumes {
		expectedDisks[volume.ObjectID] = volume
	}
	for _, disk := range disks {
		volume, exists := expectedDisks[disk.BackendObjectID]
		if !exists || volume.PVEStorage != disk.Storage || volume.Role != disk.Role ||
			volume.SizeBytes != disk.SizeBytes {
			return provider.ErrConfigChanged
		}
		if !pveBackupDiskIncluded(config, target.GuestType, disk.Device) {
			return fmt.Errorf("%w: PVE disk %s is excluded from the full backup", provider.ErrConfigChanged, disk.Device)
		}
		delete(expectedDisks, disk.BackendObjectID)
	}
	if len(expectedDisks) != 0 {
		return provider.ErrConfigChanged
	}
	if err := driver.requireSchema(ctx, "create", "/nodes/"+driver.nodeName+"/vzdump"); err != nil {
		return provider.ErrCapabilityMissing
	}
	if request.Repository.NeedsStaging() {
		return nil
	}
	raw, err := driver.get(ctx, "/nodes/"+driver.nodeName+"/storage")
	if err != nil {
		return err
	}
	var storages []storageStatus
	if decodeData(raw, &storages) != nil {
		return fmt.Errorf("PVE storage response is invalid")
	}
	for _, storage := range storages {
		if storage.Storage == request.Repository.PVEStorage && bool(storage.Active) && bool(storage.Enabled) &&
			slices.Contains(splitPVEList(storage.Content), "backup") {
			return nil
		}
	}
	return provider.ErrProviderUnavailable
}

// QEMU disks default to included; LXC data mount points default to excluded.
// The platform's backup manifest must not claim data that vzdump will omit.
func pveBackupDiskIncluded(config guestConfigView, kind domain.PVEGuestType, device string) bool {
	if kind == domain.PVEGuestTypeLXC && device == "rootfs" {
		return true
	}
	value, ok := config.stringField(device)
	if !ok || value == "" {
		return false
	}
	for part := range strings.SplitSeq(value, ",") {
		key, backup, found := strings.Cut(strings.TrimSpace(part), "=")
		if found && key == "backup" {
			return slices.Contains([]string{"1", "on", "yes", "true"}, strings.ToLower(backup))
		}
	}
	return kind == domain.PVEGuestTypeQEMU
}

func (driver *Driver) findBackupContent(ctx context.Context,
	request nodeproto.BackupCreateRequest) (*backupContent, error) {
	raw, err := driver.get(ctx, "/nodes/"+driver.nodeName+"/storage/"+
		request.Repository.PVEStorage+"/content", "--content", "backup", "--vmid",
		strconv.FormatUint(uint64(request.Target.PVE.VMID), 10))
	if err != nil {
		return nil, err
	}
	var contents []backupContent
	if decodeData(raw, &contents) != nil {
		return nil, fmt.Errorf("PVE Backup content response is invalid")
	}
	marker := backupNote(request.BackupID)
	var matched *backupContent
	for index := range contents {
		content := &contents[index]
		if content.Content != "backup" || content.Notes != marker ||
			uint32(content.VMID) != request.Target.PVE.VMID ||
			!strings.HasPrefix(content.VolumeID, request.Repository.PVEStorage+":backup/") {
			continue
		}
		if matched != nil {
			return nil, provider.ErrOwnershipConflict
		}
		copy := *content
		matched = &copy
	}
	return matched, nil
}

func backupNote(id domain.BackupID) string {
	return "virtoka:" + string(id)
}
