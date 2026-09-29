package pve

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/node/provider"
	"github.com/Ithildur/virtoka/internal/nodeproto"
	"golang.org/x/sys/unix"
)

// OpenDataTransferSource opens only a spool previously materialized by the
// typed PVE cold-migration source phase.
func (driver *Driver) OpenDataTransferSource(ctx context.Context,
	object nodeproto.DataTransferObject) (*os.File, error) {
	return driver.openPVEDataTransferObject(ctx, object, false)
}

// OpenDataTransferDestination opens only a spool previously reserved by the
// typed PVE cold-migration destination phase.
func (driver *Driver) OpenDataTransferDestination(ctx context.Context,
	object nodeproto.DataTransferObject) (*os.File, error) {
	return driver.openPVEDataTransferObject(ctx, object, true)
}

func (driver *Driver) openPVEDataTransferObject(ctx context.Context,
	object nodeproto.DataTransferObject, writable bool) (*os.File, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if object.Validate() != nil || object.PVE == nil {
		return nil, provider.ErrInvalidTarget
	}
	path, err := driver.pveDataTransferPath(*object.PVE)
	if err != nil {
		return nil, err
	}
	flags := os.O_RDONLY | unix.O_NOFOLLOW
	if writable {
		flags = os.O_RDWR | unix.O_NOFOLLOW
	}
	file, err := os.OpenFile(path, flags, 0)
	if err != nil {
		return nil, err
	}
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		_ = file.Close()
		return nil, provider.ErrOwnershipConflict
	}
	return file, nil
}

// FinalizeDataTransferDestination proves the operation-owned spool still
// resolves to one regular file after fsync and byte verification.
func (driver *Driver) FinalizeDataTransferDestination(ctx context.Context,
	object nodeproto.DataTransferObject, _ domain.ObjectManifest) error {
	file, err := driver.openPVEDataTransferObject(ctx, object, false)
	if err != nil {
		return err
	}
	return file.Close()
}

// ReleaseDataTransferObject is intentionally a no-op. The cross-Provider
// migration coordinator owns spool cleanup because a completed transfer is
// still required until destination import and source cleanup are reconciled.
func (driver *Driver) ReleaseDataTransferObject(object nodeproto.DataTransferObject) error {
	if object.Validate() != nil || object.PVE == nil {
		return provider.ErrInvalidTarget
	}
	return nil
}

func (driver *Driver) pveDataTransferPath(object nodeproto.PVEDataTransferObject) (string, error) {
	if object.Validate() != nil || !filepath.IsAbs(driver.transferRoot) ||
		filepath.Clean(driver.transferRoot) != driver.transferRoot || driver.transferRoot == "/" {
		return "", provider.ErrInvalidTarget
	}
	digest := sha256.Sum256([]byte(fmt.Sprintf("pve-cross-migration-v1\x00%s\x00%s\x00%s\x00%d",
		object.OperationID, object.Kind, object.ObjectID, object.Generation)))
	extension := ".img"
	if object.Kind == nodeproto.PVEDataTransferNVRAM {
		extension = ".fd"
	}
	return filepath.Join(driver.transferRoot,
		"cross-migration-"+hex.EncodeToString(digest[:])+extension), nil
}
