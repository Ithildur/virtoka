package native

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/node/provider"
	"github.com/Ithildur/virtoka/internal/node/transferfile"
	"github.com/Ithildur/virtoka/internal/nodeproto"
	"golang.org/x/sys/unix"
)

func migrationTPMSource(config domainConfig) (nativeBackupStateSource, bool, error) {
	sources, err := nativeBackupStateSources(config)
	if err != nil {
		return nativeBackupStateSource{}, false, err
	}
	index := slices.IndexFunc(sources, func(source nativeBackupStateSource) bool {
		return source.Kind == "tpm"
	})
	if index < 0 {
		return nativeBackupStateSource{}, false, nil
	}
	return sources[index], true, nil
}

func validateMigrationTPMIntent(config domainConfig, expected bool) error {
	_, present, err := migrationTPMSource(config)
	if err != nil {
		return err
	}
	if present != expected {
		return provider.ErrConfigChanged
	}
	return nil
}

func (driver *Driver) captureMigrationTPM(ctx context.Context, config domainConfig,
	request nodeproto.NativeMigrationSourceRequest) (*nodeproto.NativeMigrationTPM, error) {
	source, present, err := migrationTPMSource(config)
	if err != nil || present != request.TPM {
		return nil, provider.ErrConfigChanged
	}
	if !present {
		return nil, nil
	}
	data, err := captureNativeBackupStateSource(source)
	if err != nil {
		return nil, err
	}
	defer clear(data)
	sourceObject := nodeproto.NativeDataTransferObject{Kind: nodeproto.NativeDataTransferTPM,
		ObjectPath: "tpm", DomainUUID: request.CurrentTarget.Native.DomainUUID,
		OperationID: request.ParentOperationID, Generation: request.CurrentGeneration,
		SourceType: source.SourceType}
	destinationObject := sourceObject
	destinationObject.DomainUUID = request.ReplacementTarget.Native.DomainUUID
	destinationObject.Generation = request.CurrentGeneration + 1
	digest := sha256.Sum256(data)
	manifest := domain.ObjectManifest{ObjectID: "tpm", SizeBytes: domain.Bytes(len(data)),
		Digest: "sha256:" + hex.EncodeToString(digest[:]), ChunkSize: migrationChunkSize}
	if err := driver.writeMigrationTPMSpool(ctx, sourceObject, data, manifest); err != nil {
		return nil, err
	}
	return &nodeproto.NativeMigrationTPM{Source: sourceObject,
		Destination: destinationObject, Manifest: manifest}, nil
}

func (driver *Driver) migrationTPMSpoolPath(object nodeproto.NativeDataTransferObject) (string, error) {
	if object.Validate() != nil || object.Kind != nodeproto.NativeDataTransferTPM ||
		!filepath.IsAbs(driver.transferRoot) || filepath.Clean(driver.transferRoot) != driver.transferRoot ||
		driver.transferRoot == "/" {
		return "", provider.ErrInvalidTarget
	}
	digest := sha256.Sum256([]byte(string(object.OperationID) + "\x00" + object.DomainUUID + "\x00" +
		strconv.FormatUint(object.Generation, 10) + "\x00" + object.SourceType))
	return filepath.Join(driver.transferRoot, "migration_tpm_"+hex.EncodeToString(digest[:])+".state"), nil
}

func (driver *Driver) writeMigrationTPMSpool(ctx context.Context, object nodeproto.NativeDataTransferObject,
	data []byte, manifest domain.ObjectManifest) error {
	path, err := driver.migrationTPMSpoolPath(object)
	if err != nil || len(data) == 0 || len(data) > maximumTPMStateBytes ||
		domain.Bytes(len(data)) != manifest.SizeBytes {
		return provider.ErrInvalidTarget
	}
	file, _, err := transferfile.Create(driver.transferRoot, filepath.Base(path))
	if errors.Is(err, os.ErrExist) {
		return driver.verifyMigrationTPMSpool(ctx, object, manifest)
	}
	if err != nil {
		return err
	}
	writeErr := func() error {
		if _, err := file.Write(data); err != nil {
			return err
		}
		return file.Sync()
	}()
	closeErr := file.Close()
	if writeErr != nil || closeErr != nil {
		_ = os.Remove(path)
		return fmt.Errorf("write Native migration TPM spool")
	}
	return driver.verifyMigrationTPMSpool(ctx, object, manifest)
}

func (driver *Driver) ensureMigrationTPMDestination(tpm nodeproto.NativeMigrationTPM) error {
	path, err := driver.migrationTPMSpoolPath(tpm.Destination)
	if err != nil || tpm.Manifest.SizeBytes == 0 || tpm.Manifest.SizeBytes > maximumTPMStateBytes {
		return provider.ErrInvalidTarget
	}
	file, _, err := transferfile.Create(driver.transferRoot, filepath.Base(path))
	if errors.Is(err, os.ErrExist) {
		file, err = openMigrationTPMSpool(path, true)
		if err != nil {
			return err
		}
		defer file.Close()
		info, statErr := file.Stat()
		if statErr != nil || info.Size() != int64(tpm.Manifest.SizeBytes) {
			return provider.ErrOwnershipConflict
		}
		return nil
	}
	if err != nil {
		return err
	}
	if err := file.Truncate(int64(tpm.Manifest.SizeBytes)); err != nil {
		_ = file.Close()
		_ = os.Remove(path)
		return err
	}
	if err := file.Sync(); err != nil {
		_ = file.Close()
		_ = os.Remove(path)
		return err
	}
	return file.Close()
}

func openMigrationTPMSpool(path string, writable bool) (*os.File, error) {
	flags := unix.O_RDONLY
	if writable {
		flags = unix.O_RDWR
	}
	file, err := openNativeStateFile(path, flags)
	if err != nil {
		return nil, err
	}
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > maximumTPMStateBytes {
		_ = file.Close()
		return nil, provider.ErrOwnershipConflict
	}
	return file, nil
}

func (driver *Driver) verifyMigrationTPMSpool(ctx context.Context,
	object nodeproto.NativeDataTransferObject, manifest domain.ObjectManifest) error {
	path, err := driver.migrationTPMSpoolPath(object)
	if err != nil {
		return err
	}
	digest, size, err := driver.digest(ctx, path)
	if err != nil || digest != manifest.Digest || size != manifest.SizeBytes {
		return provider.ErrConfigChanged
	}
	return nil
}

func (driver *Driver) finalizeMigrationTPM(ctx context.Context,
	object nodeproto.NativeDataTransferObject, manifest domain.ObjectManifest) error {
	if err := driver.verifyMigrationTPMSpool(ctx, object, manifest); err != nil {
		return err
	}
	path, err := driver.migrationTPMSpoolPath(object)
	if err != nil {
		return err
	}
	file, err := openMigrationTPMSpool(path, false)
	if err != nil {
		return err
	}
	data, readErr := io.ReadAll(io.LimitReader(file, maximumTPMStateBytes+1))
	closeErr := file.Close()
	if readErr != nil || closeErr != nil || domain.Bytes(len(data)) != manifest.SizeBytes {
		clear(data)
		return provider.ErrOwnershipConflict
	}
	defer clear(data)
	artifact := nativeBackupStateObject{Index: nativeBackupStateArtifact{Kind: "tpm",
		Name: object.DomainUUID, MediaType: "application/vnd.libvirt.tpm-state",
		SourceType: object.SourceType, FormatVersion: 1, Digest: manifest.Digest,
		PlaintextSize: manifest.SizeBytes}, Data: data}
	finalPath, err := nativeTPMStatePath(object.DomainUUID, object.Generation, object.SourceType)
	if err != nil {
		return err
	}
	if err := installNativeBackupState(finalPath, artifact); err != nil {
		return err
	}
	return verifyNativeBackupStatePath(finalPath, artifact)
}

func (driver *Driver) verifyMigratedTPM(config domainConfig, tpm *nodeproto.NativeMigrationTPM) error {
	if tpm == nil {
		if _, present, err := migrationTPMSource(config); err != nil || present {
			return provider.ErrConfigChanged
		}
		return nil
	}
	source, present, err := migrationTPMSource(config)
	if err != nil || !present || source.SourceType != tpm.Destination.SourceType {
		return provider.ErrConfigChanged
	}
	path, err := nativeTPMStatePath(tpm.Destination.DomainUUID,
		tpm.Destination.Generation, tpm.Destination.SourceType)
	if err != nil || source.Path != path {
		return provider.ErrConfigChanged
	}
	return verifyMigrationTPMPath(path, tpm)
}

func verifyMigrationTPMDestination(tpm *nodeproto.NativeMigrationTPM) error {
	if tpm == nil {
		return nil
	}
	path, err := nativeTPMStatePath(tpm.Destination.DomainUUID,
		tpm.Destination.Generation, tpm.Destination.SourceType)
	if err != nil {
		return err
	}
	return verifyMigrationTPMPath(path, tpm)
}

func verifyMigrationTPMPath(path string, tpm *nodeproto.NativeMigrationTPM) error {
	artifact := nativeBackupStateObject{Index: nativeBackupStateArtifact{Kind: "tpm",
		Name: tpm.Destination.DomainUUID, MediaType: "application/vnd.libvirt.tpm-state",
		SourceType: tpm.Destination.SourceType, FormatVersion: 1, Digest: tpm.Manifest.Digest,
		PlaintextSize: tpm.Manifest.SizeBytes}}
	return verifyNativeBackupStatePath(path, artifact)
}

// migrationStateRemoved checks the reserved endpoint paths even after the
// domain XML is gone. Cleanup must also remove its operation-owned TPM spool.
func (driver *Driver) migrationStateRemoved(request nodeproto.NativeMigrationObserveRequest) (bool, error) {
	uuid := request.Target.Native.DomainUUID
	paths := []string{nativeNVRAMPath(uuid)}
	for _, sourceType := range []string{"file", "dir"} {
		path, err := nativeTPMStatePath(uuid, request.Generation, sourceType)
		if err != nil {
			return false, err
		}
		spool, err := driver.migrationTPMSpoolPath(nodeproto.NativeDataTransferObject{
			Kind: nodeproto.NativeDataTransferTPM, ObjectPath: "tpm", DomainUUID: uuid,
			OperationID: request.ParentOperationID, Generation: request.Generation, SourceType: sourceType})
		if err != nil {
			return false, err
		}
		paths = append(paths, path, spool)
	}
	return nativeStatePathsAbsent(paths)
}

func (driver *Driver) removeMigrationTPMSpool(object nodeproto.NativeDataTransferObject) error {
	path, err := driver.migrationTPMSpoolPath(object)
	if err != nil {
		return err
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}
