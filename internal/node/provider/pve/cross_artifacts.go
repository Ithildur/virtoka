package pve

import (
	"context"
	"errors"
	"os"

	"github.com/Ithildur/virtoka/internal/node/provider"
	"github.com/Ithildur/virtoka/internal/nodeproto"
)

// RemoveCrossMigrationArtifacts unlinks only operation-owned transfer spools.
// It neither queries nor mutates the VM, which may have moved or been deleted.
func (driver *Driver) RemoveCrossMigrationArtifacts(ctx context.Context, request nodeproto.CrossMigrationArtifacts) error {
	if request.Validate() != nil || len(request.PVE) == 0 {
		return provider.ErrInvalidTarget
	}
	for _, object := range request.PVE {
		if err := ctx.Err(); err != nil {
			return err
		}
		path, err := driver.pveDataTransferPath(object)
		if err != nil {
			return err
		}
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return nil
}
