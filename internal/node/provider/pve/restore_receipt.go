package pve

import (
	"encoding/json/v2"
	"os"
	"path/filepath"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/node/provider"
	"github.com/Ithildur/virtoka/internal/nodeproto"
)

// Spec preserves the current resources/network while the archive replaces
// disks. Complete is written only after the accepted PVE task and readback.
type pveRestoreReceipt struct {
	InputDigest    string            `json:"input_digest"`
	Spec           domain.ServerSpec `json:"spec"`
	Devices        map[string]string `json:"devices"`
	Complete       bool              `json:"complete"`
	Network        map[string]string `json:"network"`
	Firewall       []byte            `json:"firewall"`
	Initialization []byte            `json:"initialization,omitempty"`
}

func (driver *Driver) saveRestoreReceipt(request nodeproto.BackupRestoreRequest, receipt pveRestoreReceipt) error {
	directory, err := driver.pveBackupStage(request.Operation.OperationID)
	if err != nil {
		return err
	}
	receipt.InputDigest, err = nodeproto.BackupRestoreInputDigest(request)
	if err != nil {
		return err
	}
	raw, err := json.Marshal(receipt)
	if err != nil {
		return err
	}
	defer clear(raw)
	file, err := os.CreateTemp(directory, ".restore-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	if _, err := file.Write(raw); err != nil {
		_ = file.Close()
		return err
	}
	if err := file.Sync(); err != nil {
		_ = file.Close()
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	if err := os.Rename(file.Name(), filepath.Join(directory, "restore.json")); err != nil {
		return err
	}
	dir, err := os.Open(directory)
	if err != nil {
		return err
	}
	defer dir.Close()
	return dir.Sync()
}

func (driver *Driver) loadRestoreReceipt(request nodeproto.BackupRestoreRequest) (pveRestoreReceipt, error) {
	directory, err := driver.pveBackupStage(request.Operation.OperationID)
	if err != nil {
		return pveRestoreReceipt{}, err
	}
	raw, err := os.ReadFile(filepath.Join(directory, "restore.json"))
	if err != nil {
		return pveRestoreReceipt{}, err
	}
	defer clear(raw)
	var receipt pveRestoreReceipt
	digest, digestErr := nodeproto.BackupRestoreInputDigest(request)
	if len(raw) > 8<<20 || json.Unmarshal(raw, &receipt) != nil || digestErr != nil || receipt.InputDigest != digest || receipt.Spec.Validate() != nil {
		return pveRestoreReceipt{}, provider.ErrOwnershipConflict
	}
	return receipt, nil
}
