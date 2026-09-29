package native

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/node/objectstore"
	"github.com/Ithildur/virtoka/internal/node/pbsrepo"
	"github.com/Ithildur/virtoka/internal/node/provider"
	"github.com/Ithildur/virtoka/internal/nodeproto"
)

type nativeObjectRepository interface {
	Put(context.Context, string, string, string, domain.Bytes) error
	Fetch(context.Context, string, string, string, domain.Bytes) error
	FetchBounded(context.Context, string, string, string, domain.Bytes) (domain.Bytes, error)
	Delete(context.Context, string) error
	Close() error
}

type nativeObjectRepositoryFactory func(context.Context, string, domain.OperationID,
	nodeproto.ObjectRepositoryTarget, *nodeproto.ObjectRepositoryCredential) (nativeObjectRepository, error)

func openNativeObjectRepository(ctx context.Context, root string, operationID domain.OperationID,
	target nodeproto.ObjectRepositoryTarget,
	credential *nodeproto.ObjectRepositoryCredential) (nativeObjectRepository, error) {
	return objectstore.New(ctx, root, operationID, target, credential)
}

func (driver *Driver) nativeBackupRepositoryLocation(operationID domain.OperationID,
	repository nodeproto.BackupRepositoryTarget) (nodeproto.NativeStorageTarget, error) {
	switch repository.Driver {
	case domain.BackupRepositoryProviderStorage:
		if repository.NativeLocation == nil {
			return nodeproto.NativeStorageTarget{}, provider.ErrInvalidTarget
		}
		return *repository.NativeLocation, nil
	case domain.BackupRepositoryObject:
		if repository.Object == nil {
			return nodeproto.NativeStorageTarget{}, provider.ErrInvalidTarget
		}
		if repository.Object.Spec.Driver == domain.ObjectEndpointLocalMount {
			if repository.Object.NativeLocation == nil {
				return nodeproto.NativeStorageTarget{}, provider.ErrInvalidTarget
			}
			return *repository.Object.NativeLocation, nil
		}
		return driver.nativeBackupStage(operationID)
	case domain.BackupRepositoryPBS:
		if repository.PBS == nil {
			return nodeproto.NativeStorageTarget{}, provider.ErrInvalidTarget
		}
		return driver.nativeBackupStage(operationID)
	default:
		return nodeproto.NativeStorageTarget{}, provider.ErrCapabilityMissing
	}
}

func (driver *Driver) nativeBackupStage(operationID domain.OperationID) (nodeproto.NativeStorageTarget, error) {
	if operationID == "" || !filepath.IsAbs(driver.backupRoot) || filepath.Clean(driver.backupRoot) != driver.backupRoot ||
		driver.backupRoot == "/" {
		return nodeproto.NativeStorageTarget{}, provider.ErrInvalidTarget
	}
	if err := os.MkdirAll(driver.backupRoot, 0o700); err != nil {
		return nodeproto.NativeStorageTarget{}, fmt.Errorf("create Native Backup staging root: %w", err)
	}
	if !protectedNativeBackupDirectory(driver.backupRoot) {
		return nodeproto.NativeStorageTarget{}, fmt.Errorf("Native Backup staging root is not protected")
	}
	directory := filepath.Join(driver.backupRoot, string(operationID))
	if filepath.Dir(directory) != driver.backupRoot {
		return nodeproto.NativeStorageTarget{}, provider.ErrInvalidTarget
	}
	if err := os.Mkdir(directory, 0o700); err != nil && !errors.Is(err, os.ErrExist) {
		return nodeproto.NativeStorageTarget{}, fmt.Errorf("create Native Backup staging directory: %w", err)
	}
	if !protectedNativeBackupDirectory(directory) {
		return nodeproto.NativeStorageTarget{}, fmt.Errorf("Native Backup staging directory is not protected")
	}
	mountIdentity, err := linuxMountIdentity(directory)
	if err != nil {
		return nodeproto.NativeStorageTarget{}, fmt.Errorf("resolve Native Backup staging mount: %w", err)
	}
	target := nodeproto.NativeStorageTarget{LocationID: "location_backup_staging",
		RootPath: directory, MountIdentity: mountIdentity}
	if target.Validate() != nil {
		return nodeproto.NativeStorageTarget{}, provider.ErrInvalidTarget
	}
	return target, nil
}

func protectedNativeBackupDirectory(path string) bool {
	info, err := os.Lstat(path)
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 || info.Mode().Perm()&0o077 != 0 {
		return false
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	return ok && stat.Uid == 0
}

func (driver *Driver) nativeObjectClient(ctx context.Context, operationID domain.OperationID,
	repository nodeproto.BackupRepositoryTarget) (nativeObjectRepository, error) {
	if !repository.IsRemoteObject() || repository.Secrets.Object == nil || driver.openObject == nil {
		return nil, provider.ErrInvalidTarget
	}
	return driver.openObject(ctx, driver.objectRoot, operationID, *repository.Object, repository.Secrets.Object)
}

func (driver *Driver) publishNativeExternalBackup(ctx context.Context,
	request nodeproto.BackupCreateRequest, result nodeproto.BackupCreateResult,
	target nativeBackupTarget) (publishErr error) {
	if !request.Repository.NeedsStaging() {
		return nil
	}
	defer func() {
		if publishErr != nil {
			publishErr = errors.Join(provider.ErrBackupPublish, fmt.Errorf("backup %s in repository %s, manifest %s: %w", request.BackupID, request.Repository.RepositoryID, result.ObjectID, publishErr))
		}
	}()
	manifestPath := filepath.Join(target.Directory, target.ManifestName)
	_, manifest, found, err := readNativeBackupManifestDocument(manifestPath,
		nativeBackupExpectationFromCreate(request))
	if err != nil {
		return fmt.Errorf("read Native external Backup manifest: %w", err)
	}
	if !found {
		return fmt.Errorf("Native external Backup manifest disappeared before publish: %w",
			provider.ErrOwnershipConflict)
	}
	expectedObjectID := target.ManifestName
	if request.Repository.IsPBS() {
		expectedObjectID, err = pbsrepo.Snapshot(request.Target.ServerID, request.BackupTimeUnix)
		if err != nil {
			return err
		}
	}
	if result.ObjectID != expectedObjectID {
		return fmt.Errorf("Native external Backup result identity differs from its repository: %w",
			provider.ErrOwnershipConflict)
	}
	names := make([]string, 0, len(manifest.Volumes)+len(manifest.ProviderArtifacts)+
		len(manifest.StateArtifacts))
	for _, volume := range manifest.Volumes {
		names = append(names, volume.ObjectID)
	}
	for _, artifact := range manifest.ProviderArtifacts {
		names = append(names, artifact.ObjectID)
	}
	for _, artifact := range manifest.StateArtifacts {
		names = append(names, artifact.ObjectID)
	}
	slices.Sort(names)
	for index := 1; index < len(names); index++ {
		if names[index] == names[index-1] {
			return provider.ErrOwnershipConflict
		}
	}
	manifestDigest, manifestSize, err := driver.digest(ctx, manifestPath)
	if err != nil || manifestDigest != result.Digest {
		return fmt.Errorf("verify Native external Backup manifest")
	}
	if request.Repository.IsPBS() {
		client, err := driver.openPBS(driver.pbsRoot, request.Operation.OperationID, request.Repository)
		if err != nil {
			return err
		}
		defer client.Close()
		defer func() {
			if publishErr != nil {
				if errors.Is(publishErr, objectstore.ErrCorrupt) || errors.Is(publishErr, provider.ErrOwnershipConflict) {
					publishErr = errors.Join(publishErr, provider.ErrBackupCleanup)
					return
				}
				cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
				defer cancel()
				if err := client.Forget(cleanup, result.ObjectID); err != nil {
					publishErr = errors.Join(publishErr, provider.ErrBackupCleanup, fmt.Errorf("remove PBS snapshot %s: %w", result.ObjectID, err))
				}
			}
		}()
		archives := make([]pbsrepo.Archive, 0, len(names)+1)
		for _, name := range names {
			path := filepath.Join(target.Directory, name)
			digest, size, err := driver.digest(ctx, path)
			if err != nil {
				return err
			}
			archives = append(archives, pbsrepo.Archive{Name: name, Source: path,
				Digest: digest, Size: size})
		}
		archives = append(archives, pbsrepo.Archive{Name: pbsrepo.ManifestArchive,
			Source: manifestPath, Digest: manifestDigest, Size: manifestSize})
		snapshot, err := client.Publish(ctx, request.Target.ServerID, request.BackupTimeUnix,
			archives, request.Execution.RateLimitBPS())
		if err != nil {
			return fmt.Errorf("publish Native Backup to PBS: %w", err)
		}
		if snapshot != result.ObjectID {
			return fmt.Errorf("PBS returned snapshot %q, expected %q: %w",
				snapshot, result.ObjectID, provider.ErrOwnershipConflict)
		}
		return nil
	}
	client, err := driver.nativeObjectClient(ctx, request.Operation.OperationID, request.Repository)
	if err != nil {
		return err
	}
	defer client.Close()
	defer func() {
		if publishErr != nil {
			if errors.Is(publishErr, objectstore.ErrCorrupt) || errors.Is(publishErr, provider.ErrOwnershipConflict) {
				publishErr = errors.Join(publishErr, provider.ErrBackupCleanup)
				return
			}
			cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
			defer cancel()
			for _, name := range append([]string{target.ManifestName}, names...) {
				if err := client.Delete(cleanup, name); err != nil {
					publishErr = errors.Join(publishErr, provider.ErrBackupCleanup, fmt.Errorf("remove Backup object %s: %w", name, err))
				}
			}
		}
	}()
	for _, name := range names {
		path := filepath.Join(target.Directory, name)
		digest, size, err := driver.digest(ctx, path)
		if err != nil {
			return err
		}
		if err := client.Put(ctx, name, path, digest, size); err != nil {
			return fmt.Errorf("publish Native Backup object %s: %w", name, err)
		}
	}
	if err := client.Put(ctx, target.ManifestName, manifestPath, manifestDigest, manifestSize); err != nil {
		return fmt.Errorf("publish Native Backup manifest: %w", err)
	}
	return nil
}

func (driver *Driver) materializeNativeExternalBackup(ctx context.Context,
	request nodeproto.BackupDeleteRequest) error {
	if !request.Repository.NeedsStaging() {
		return nil
	}
	volumeIDs := make([]string, len(request.Volumes))
	for index, volume := range request.Volumes {
		volumeIDs[index] = volume.VolumeID
	}
	target, _, err := driver.nativeBackupTarget(request.Operation.OperationID,
		request.BackupID, request.Repository, volumeIDs)
	if err != nil {
		return err
	}
	if request.Repository.IsRemoteObject() && request.ObjectID != target.ManifestName {
		return provider.ErrOwnershipConflict
	}
	if request.Repository.IsPBS() {
		return driver.materializeNativePBSBackup(ctx, request, target)
	}
	client, err := driver.nativeObjectClient(ctx, request.Operation.OperationID, request.Repository)
	if err != nil {
		return err
	}
	defer client.Close()
	manifestPath := filepath.Join(target.Directory, target.ManifestName)
	manifestMaximum := domain.Bytes(maximumNativeBackupManifestBytes)
	if endpointMaximum := request.Repository.Object.Spec.Policy.MaxObjectBytes; endpointMaximum < manifestMaximum {
		manifestMaximum = endpointMaximum
	}
	if err := driver.ensureNativeExternalObject(ctx, client, target.Repository,
		target.ManifestName, request.Digest, 0, manifestMaximum); err != nil {
		return err
	}
	manifest, err := verifyNativeBackupDeleteManifest(manifestPath, request)
	if err != nil {
		return err
	}
	for _, volume := range request.Volumes {
		if err := driver.ensureNativeExternalObject(ctx, client, target.Repository,
			volume.ObjectID, volume.Digest, 0,
			request.Repository.Object.Spec.Policy.MaxObjectBytes); err != nil {
			return err
		}
	}
	for _, artifact := range manifest.ProviderArtifacts {
		if err := driver.ensureNativeExternalObject(ctx, client, target.Repository,
			artifact.ObjectID, artifact.ObjectDigest, artifact.ObjectSize, 0); err != nil {
			return err
		}
	}
	for _, artifact := range manifest.StateArtifacts {
		if err := driver.ensureNativeExternalObject(ctx, client, target.Repository,
			artifact.ObjectID, artifact.ObjectDigest, artifact.ObjectSize, 0); err != nil {
			return err
		}
	}
	return nil
}

func (driver *Driver) materializeNativePBSBackup(ctx context.Context,
	request nodeproto.BackupDeleteRequest, target nativeBackupTarget) error {
	client, err := driver.openPBS(driver.pbsRoot, request.Operation.OperationID, request.Repository)
	if err != nil {
		return err
	}
	defer client.Close()
	exists, err := client.Exists(ctx, request.ObjectID)
	if err != nil {
		return err
	}
	if !exists {
		return objectstore.ErrNotFound
	}
	manifestPath := filepath.Join(target.Directory, target.ManifestName)
	if err := driver.ensureNativePBSArchive(ctx, client, request.ObjectID,
		pbsrepo.ManifestArchive, target.Repository, target.ManifestName,
		request.Digest, 0, maximumNativeBackupManifestBytes); err != nil {
		return err
	}
	manifest, err := verifyNativeBackupDeleteManifest(manifestPath, request)
	if err != nil {
		return err
	}
	for _, volume := range request.Volumes {
		if err := driver.ensureNativePBSArchive(ctx, client, request.ObjectID,
			volume.ObjectID, target.Repository, volume.ObjectID,
			volume.Digest, 0, request.SizeBytes); err != nil {
			return err
		}
	}
	for _, artifact := range manifest.ProviderArtifacts {
		if err := driver.ensureNativePBSArchive(ctx, client, request.ObjectID,
			artifact.ObjectID, target.Repository, artifact.ObjectID,
			artifact.ObjectDigest, artifact.ObjectSize, 0); err != nil {
			return err
		}
	}
	for _, artifact := range manifest.StateArtifacts {
		if err := driver.ensureNativePBSArchive(ctx, client, request.ObjectID,
			artifact.ObjectID, target.Repository, artifact.ObjectID,
			artifact.ObjectDigest, artifact.ObjectSize, 0); err != nil {
			return err
		}
	}
	return nil
}

func (driver *Driver) ensureNativePBSArchive(ctx context.Context, client provider.PBSRepository,
	snapshot, archive string, location nodeproto.NativeStorageTarget, localName,
	digest string, size, maximum domain.Bytes) error {
	path, err := driver.storage.Path(location, localName)
	if err == nil {
		actualDigest, actualSize, digestErr := driver.digest(ctx, path)
		if digestErr != nil && !errors.Is(digestErr, errEmptyBackupFile) {
			return digestErr
		}
		validSize := size != 0 && actualSize == size || size == 0 && actualSize != 0 && actualSize <= maximum
		if digestErr == nil && actualDigest == digest && validSize {
			return nil
		}
		if deleteErr := driver.storage.Delete(location, localName); deleteErr != nil {
			return deleteErr
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	destination := filepath.Join(location.RootPath, localName)
	if size != 0 {
		return client.Fetch(ctx, snapshot, archive, destination, digest, size, 0)
	}
	_, err = client.FetchBounded(ctx, snapshot, archive, destination, digest, maximum, 0)
	return err
}

func (driver *Driver) ensureNativeExternalObject(ctx context.Context, client nativeObjectRepository,
	location nodeproto.NativeStorageTarget, name, digest string, size, maximum domain.Bytes) error {
	path, err := driver.storage.Path(location, name)
	if err == nil {
		actualDigest, actualSize, digestErr := driver.digest(ctx, path)
		if digestErr != nil && !errors.Is(digestErr, errEmptyBackupFile) {
			return digestErr
		}
		validSize := size != 0 && actualSize == size || size == 0 && actualSize != 0 && actualSize <= maximum
		if digestErr == nil && actualDigest == digest && validSize {
			return nil
		}
		if deleteErr := driver.storage.Delete(location, name); deleteErr != nil {
			return deleteErr
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	destination := filepath.Join(location.RootPath, name)
	if size == 0 {
		_, err = client.FetchBounded(ctx, name, destination, digest, maximum)
	} else {
		err = client.Fetch(ctx, name, destination, digest, size)
	}
	return err
}

func nativeDeleteRequestFromRestore(request nodeproto.BackupRestoreRequest) nodeproto.BackupDeleteRequest {
	volumes := make([]domain.BackupVolume, len(request.Volumes))
	for index, volume := range request.Volumes {
		volumes[index] = domain.BackupVolume{VolumeID: volume.SourceVolumeID,
			Storage: volume.SourceStorage, Role: volume.Role, Format: volume.Format,
			DeviceIndex: volume.DeviceIndex, Size: volume.SizeBytes,
			Digest: volume.SourceDigest, ObjectID: volume.SourceObject}
	}
	return nodeproto.BackupDeleteRequest{Operation: request.Operation,
		Profile: domain.NodeProfileNativeQEMU, BackupID: request.BackupID,
		Method: request.Method, BaseBackupID: request.BaseBackupID,
		ChainRootID: request.ChainRootID, ChainDepth: request.ChainDepth,
		Checkpoint: request.Checkpoint, Repository: request.Repository,
		ObjectID: request.BackupObjectID, Digest: request.BackupDigest,
		SizeBytes: request.BackupSizeBytes, Consistency: request.Consistency, Volumes: volumes}
}

func nativeDeleteRequestFromRestoreSource(operation nodeproto.OperationMeta,
	repository nodeproto.BackupRepositoryTarget,
	source nodeproto.BackupRestoreSource) nodeproto.BackupDeleteRequest {
	return nodeproto.BackupDeleteRequest{Operation: operation,
		Profile: domain.NodeProfileNativeQEMU, BackupID: source.BackupID,
		Method: source.Method, BaseBackupID: source.BaseBackupID,
		ChainRootID: source.ChainRootID, ChainDepth: source.ChainDepth,
		Checkpoint: source.Checkpoint, Repository: repository,
		ObjectID: source.ObjectID, Digest: source.Digest,
		SizeBytes: source.SizeBytes, Consistency: source.Consistency,
		Volumes: slices.Clone(source.Volumes)}
}

func (driver *Driver) deleteNativeExternalBackup(ctx context.Context,
	request nodeproto.BackupDeleteRequest) error {
	if request.Repository.IsPBS() {
		return driver.deleteNativePBSBackup(ctx, request)
	}
	if !request.Repository.IsRemoteObject() {
		return provider.ErrInvalidTarget
	}
	client, err := driver.nativeObjectClient(ctx, request.Operation.OperationID, request.Repository)
	if err != nil {
		return err
	}
	defer client.Close()
	stage, err := driver.nativeBackupStage(request.Operation.OperationID)
	if err != nil {
		return err
	}
	remoteManifest := filepath.Join(stage.RootPath, ".remote-"+nativeBackupManifestName(request.BackupID))
	_ = os.Remove(remoteManifest)
	_, err = client.FetchBounded(ctx, request.ObjectID, remoteManifest, request.Digest,
		maximumNativeBackupManifestBytes)
	if errors.Is(err, objectstore.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	defer os.Remove(remoteManifest)
	manifest, err := verifyNativeBackupDeleteManifest(remoteManifest, request)
	if err != nil {
		return err
	}
	keys := make([]string, 0, len(request.Volumes)+len(manifest.ProviderArtifacts)+len(manifest.StateArtifacts))
	for _, volume := range request.Volumes {
		keys = append(keys, volume.ObjectID)
	}
	for _, artifact := range manifest.ProviderArtifacts {
		keys = append(keys, artifact.ObjectID)
	}
	for _, artifact := range manifest.StateArtifacts {
		keys = append(keys, artifact.ObjectID)
	}
	slices.Sort(keys)
	keys = slices.Compact(keys)
	for _, key := range keys {
		if key == request.ObjectID || strings.HasSuffix(key, ".manifest.json") {
			return provider.ErrOwnershipConflict
		}
		if err := client.Delete(ctx, key); err != nil {
			return err
		}
	}
	return client.Delete(ctx, request.ObjectID)
}

func (driver *Driver) deleteNativePBSBackup(ctx context.Context,
	request nodeproto.BackupDeleteRequest) error {
	client, err := driver.openPBS(driver.pbsRoot, request.Operation.OperationID, request.Repository)
	if err != nil {
		return err
	}
	defer client.Close()
	exists, err := client.Exists(ctx, request.ObjectID)
	if err != nil || !exists {
		return err
	}
	stage, err := driver.nativeBackupStage(request.Operation.OperationID)
	if err != nil {
		return err
	}
	manifestPath := filepath.Join(stage.RootPath, ".remote-"+nativeBackupManifestName(request.BackupID))
	_ = os.Remove(manifestPath)
	if _, err := client.FetchBounded(ctx, request.ObjectID, pbsrepo.ManifestArchive,
		manifestPath, request.Digest, maximumNativeBackupManifestBytes, 0); err != nil {
		return err
	}
	defer os.Remove(manifestPath)
	if _, err := verifyNativeBackupDeleteManifest(manifestPath, request); err != nil {
		return err
	}
	return client.Forget(ctx, request.ObjectID)
}
