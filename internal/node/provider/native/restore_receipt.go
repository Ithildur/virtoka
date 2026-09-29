package native

import (
	"encoding/json/v2"
	"errors"
	"os"
	"path/filepath"

	"github.com/Ithildur/virtoka/internal/node/provider"
	"github.com/Ithildur/virtoka/internal/nodeproto"
)

// A receipt proves this exact write reached completion. Existing disk shape
// cannot distinguish a completed overwrite from a write that never started.
type nativeRestoreReceipt struct {
	InputDigest string `json:"input_digest"`
	Complete    bool   `json:"complete"`
}

func (driver *Driver) recordNativeRestore(request nodeproto.BackupRestoreRequest, complete bool) error {
	digest, err := nodeproto.BackupRestoreInputDigest(request)
	if err != nil {
		return err
	}
	stage, err := driver.nativeBackupStage(request.Operation.OperationID)
	if err != nil {
		return err
	}
	payload, err := json.Marshal(nativeRestoreReceipt{InputDigest: digest, Complete: complete})
	if err != nil {
		return err
	}
	return writeBackupDocument(stage.RootPath, "restore.json", string(request.Operation.OperationID), payload, true)
}

func (driver *Driver) nativeRestoreCompleted(request nodeproto.BackupRestoreRequest) (bool, error) {
	directory := filepath.Join(driver.backupRoot, string(request.Operation.OperationID))
	raw, err := os.ReadFile(filepath.Join(directory, "restore.json"))
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if len(raw) > 4096 || !protectedNativeBackupDirectory(driver.backupRoot) || !protectedNativeBackupDirectory(directory) {
		return false, provider.ErrOwnershipConflict
	}
	var receipt nativeRestoreReceipt
	digest, digestErr := nodeproto.BackupRestoreInputDigest(request)
	if json.Unmarshal(raw, &receipt) != nil || digestErr != nil || receipt.InputDigest != digest {
		return false, provider.ErrOwnershipConflict
	}
	return receipt.Complete, nil
}

func (driver *Driver) verifyRestoreVolumePaths(config domainConfig, request nodeproto.BackupRestoreRequest) error {
	attached := make(map[string]domainDisk, len(config.Disks)+1)
	for _, disk := range config.Disks {
		attached[disk.Path] = disk
	}
	if config.CloudInit != nil {
		attached[config.CloudInit.Path] = *config.CloudInit
	}
	for _, volume := range request.CurrentNativeVolumes {
		path, err := driver.storage.Path(volume.Location, volume.ObjectPath)
		if errors.Is(err, os.ErrNotExist) {
			path = filepath.Join(volume.Location.RootPath, volume.ObjectPath)
		} else if err != nil {
			return err
		}
		disk, exists := attached[path]
		if !exists || !config.ownsVolume(volume, disk.Device) || disk.ObjectID != volume.ObjectPath || disk.Format != volume.Format {
			return provider.ErrOwnershipConflict
		}
		delete(attached, path)
	}
	if len(attached) != 0 {
		return provider.ErrOwnershipConflict
	}
	return nil
}
