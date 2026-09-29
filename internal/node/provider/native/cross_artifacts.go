package native

import (
	"context"
	"errors"
	"os"

	"github.com/Ithildur/virtoka/internal/node/provider"
	"github.com/Ithildur/virtoka/internal/nodeproto"
)

// RemoveCrossMigrationArtifacts removes the transferred seed copy, not the
// attached .iso or the VM's data disks and mutable firmware.
func (driver *Driver) RemoveCrossMigrationArtifacts(ctx context.Context, request nodeproto.CrossMigrationArtifacts) error {
	if request.Validate() != nil || request.Native == nil {
		return provider.ErrInvalidTarget
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	spool := nodeproto.CrossMigrationSeedSpool(request.OperationID)
	if err := driver.storage.Delete(*request.Native, spool); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}
