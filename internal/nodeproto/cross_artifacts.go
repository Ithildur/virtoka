package nodeproto

import (
	"crypto/sha256"
	"fmt"

	"github.com/Ithildur/virtoka/internal/domain"
)

// CrossMigrationArtifacts names disposable spools, never VM disks or firmware.
// Native identifies storage for an operation-named .seed transfer copy, never
// a VM volume. PVE objects resolve exclusively under the transfer directory.
type CrossMigrationArtifacts struct {
	OperationID domain.OperationID      `json:"operation_id"`
	PVE         []PVEDataTransferObject `json:"pve,omitempty"`
	Native      *NativeStorageTarget    `json:"native,omitempty"`
}

func (request CrossMigrationArtifacts) Validate() error {
	if !nodeIdentifierPattern.MatchString(string(request.OperationID)) ||
		(len(request.PVE) == 0) == (request.Native == nil) || len(request.PVE) > 34 {
		return fmt.Errorf("migration artifact identity is invalid")
	}
	for _, object := range request.PVE {
		if object.Validate() != nil || object.OperationID != request.OperationID {
			return fmt.Errorf("migration spool belongs to another operation")
		}
	}
	if target := request.Native; target != nil && target.Validate() != nil {
		return fmt.Errorf("migration initialization spool is invalid")
	}
	return nil
}

// CrossMigrationSeedSpool is disjoint from managed .raw, .qcow2 and .iso disks.
func CrossMigrationSeedSpool(operationID domain.OperationID) string {
	return fmt.Sprintf("migration-%x.seed", sha256.Sum256([]byte(operationID)))
}
