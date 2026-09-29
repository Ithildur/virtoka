package pve

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/Ithildur/virtoka/internal/backupcrypto"
	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/node/objectstore"
	"github.com/Ithildur/virtoka/internal/node/pbsrepo"
	"github.com/Ithildur/virtoka/internal/node/provider"
	"github.com/Ithildur/virtoka/internal/node/transferfile"
	"github.com/Ithildur/virtoka/internal/nodeproto"
	"golang.org/x/sys/unix"
)

const (
	pveExternalManifestVersion = 1
	maximumPVEManifestBytes    = 1 << 20
)

type pveObjectRepository interface {
	Put(context.Context, string, string, string, domain.Bytes) error
	Fetch(context.Context, string, string, string, domain.Bytes) error
	FetchBounded(context.Context, string, string, string, domain.Bytes) (domain.Bytes, error)
	Delete(context.Context, string) error
	Close() error
}

type pveObjectRepositoryFactory func(context.Context, string, domain.OperationID,
	nodeproto.ObjectRepositoryTarget, *nodeproto.ObjectRepositoryCredential) (pveObjectRepository, error)

func openPVEObjectRepository(ctx context.Context, root string, operationID domain.OperationID,
	target nodeproto.ObjectRepositoryTarget,
	credential *nodeproto.ObjectRepositoryCredential) (pveObjectRepository, error) {
	return objectstore.New(ctx, root, operationID, target, credential)
}

type pveExternalArchive struct {
	ObjectID      string       `json:"object_id"`
	Digest        string       `json:"digest"`
	SizeBytes     domain.Bytes `json:"size_bytes"`
	PlaintextSize domain.Bytes `json:"plaintext_size"`
	ArchiveName   string       `json:"archive_name"`
}

type pveExternalManifest struct {
	Version      uint32                   `json:"version"`
	BackupID     domain.BackupID          `json:"backup_id"`
	Method       domain.BackupMethod      `json:"method"`
	BaseBackupID domain.BackupID          `json:"base_backup_id,omitempty"`
	ChainRootID  domain.BackupID          `json:"chain_root_id"`
	ChainDepth   uint32                   `json:"chain_depth"`
	Checkpoint   string                   `json:"checkpoint,omitempty"`
	Consistency  domain.BackupConsistency `json:"consistency"`
	Archive      pveExternalArchive       `json:"archive"`
	Volumes      []domain.BackupVolume    `json:"volumes"`
	Encryption   *backupcrypto.Envelope   `json:"encryption,omitempty"`
}

// archivePath preserves the vzdump name and compression suffix for PVE restore.
// PBS archive names identify stored streams, not their underlying file format.
func (manifest pveExternalManifest) archivePath(directory string) string {
	if manifest.Encryption == nil {
		return filepath.Join(directory, manifest.Archive.ArchiveName)
	}
	return filepath.Join(directory, manifest.Archive.ObjectID)
}

func (driver *Driver) pveObjectClient(ctx context.Context, operationID domain.OperationID,
	repository nodeproto.BackupRepositoryTarget) (pveObjectRepository, error) {
	if !repository.IsRemoteObject() || repository.Secrets.Object == nil || driver.openObject == nil {
		return nil, provider.ErrInvalidTarget
	}
	return driver.openObject(ctx, driver.objectRoot, operationID, *repository.Object, repository.Secrets.Object)
}

func (driver *Driver) pveBackupStage(operationID domain.OperationID) (string, error) {
	if operationID == "" || !filepath.IsAbs(driver.backupRoot) || filepath.Clean(driver.backupRoot) != driver.backupRoot ||
		driver.backupRoot == "/" {
		return "", provider.ErrInvalidTarget
	}
	if err := os.MkdirAll(driver.backupRoot, 0o700); err != nil || !protectedPVEBackupDirectory(driver.backupRoot) {
		return "", fmt.Errorf("PVE Backup staging root is unavailable")
	}
	directory := filepath.Join(driver.backupRoot, string(operationID))
	if filepath.Dir(directory) != driver.backupRoot {
		return "", provider.ErrInvalidTarget
	}
	if err := os.Mkdir(directory, 0o700); err != nil && !errors.Is(err, os.ErrExist) {
		return "", fmt.Errorf("create PVE Backup staging directory")
	}
	if !protectedPVEBackupDirectory(directory) {
		return "", fmt.Errorf("PVE Backup staging directory is not protected")
	}
	return directory, nil
}

func protectedPVEBackupDirectory(path string) bool {
	info, err := os.Lstat(path)
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 || info.Mode().Perm()&0o077 != 0 {
		return false
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	return ok && stat.Uid == 0
}

func findPVEExternalArchive(directory string, guestType domain.PVEGuestType,
	vmid uint32) (string, string, error) {
	entries, err := os.ReadDir(directory)
	if err != nil {
		return "", "", err
	}
	prefix := "vzdump-" + string(guestType) + "-" + strconv.FormatUint(uint64(vmid), 10) + "-"
	var found string
	for _, entry := range entries {
		if entry.IsDir() || entry.Type()&os.ModeSymlink != 0 || !strings.HasPrefix(entry.Name(), prefix) ||
			pveArchiveExtension(entry.Name(), guestType) == "" {
			continue
		}
		info, err := entry.Info()
		if err != nil || !info.Mode().IsRegular() || info.Size() <= 0 || found != "" {
			return "", "", provider.ErrOwnershipConflict
		}
		found = entry.Name()
	}
	if found == "" {
		return "", "", os.ErrNotExist
	}
	return filepath.Join(directory, found), found, nil
}

func pveArchiveExtension(name string, guestType domain.PVEGuestType) string {
	extensions := []string{".vma.zst", ".vma.gz", ".vma.lzo", ".vma"}
	if guestType == domain.PVEGuestTypeLXC {
		extensions = []string{".tar.zst", ".tar.gz", ".tar.lzo", ".tar"}
	}
	for _, extension := range extensions {
		if strings.HasSuffix(name, extension) {
			return extension
		}
	}
	return ""
}

func pveExternalNames(backupID domain.BackupID, extension string, encrypted bool) (string, string) {
	digest := sha256.Sum256([]byte("pve-external-backup\x00" + string(backupID)))
	prefix := "backup_" + hex.EncodeToString(digest[:])
	if encrypted {
		extension = ".virtokabak"
	}
	return prefix + extension, prefix + ".manifest.json"
}

func (driver *Driver) finalizePVEExternalBackup(ctx context.Context,
	request nodeproto.BackupCreateRequest) (nodeproto.BackupCreateResult, error) {
	directory, err := driver.pveBackupStage(request.Operation.OperationID)
	if err != nil {
		return nodeproto.BackupCreateResult{}, err
	}
	archivePath, archiveName, err := findPVEExternalArchive(directory,
		request.Target.PVE.GuestType, request.Target.PVE.VMID)
	if err != nil {
		return nodeproto.BackupCreateResult{}, fmt.Errorf("PVE external Backup archive is not visible")
	}
	extension := pveArchiveExtension(archiveName, request.Target.PVE.GuestType)
	objectID, manifestID := pveExternalNames(request.BackupID, extension,
		request.Repository.EncryptionRequired)
	if request.Repository.IsPBS() {
		objectID = "archive.img"
	}
	manifestPath := filepath.Join(directory, manifestID)
	if result, _, found, readErr := readPVEExternalCreateManifest(manifestPath, request); readErr != nil {
		return nodeproto.BackupCreateResult{}, readErr
	} else if found {
		if err := driver.publishPVEExternalBackup(ctx, request, result, manifestPath); err != nil {
			return nodeproto.BackupCreateResult{}, err
		}
		return result, nil
	}
	plainSize, err := sizePVEBackupFile(archivePath)
	if err != nil {
		return nodeproto.BackupCreateResult{}, err
	}
	storedPath := archivePath
	var envelope *backupcrypto.Envelope
	if request.Repository.EncryptionRequired {
		wrapped, dataKey, err := backupcrypto.NewEnvelope(request.Repository.Secrets.DataKey,
			string(request.Repository.RepositoryID), string(request.BackupID))
		if err != nil {
			return nodeproto.BackupCreateResult{}, err
		}
		defer clear(dataKey)
		storedPath = filepath.Join(directory, objectID)
		_ = os.Remove(storedPath)
		if err := encryptPVEBackupFile(ctx, archivePath, storedPath, plainSize, dataKey,
			string(request.Repository.RepositoryID), string(request.BackupID), objectID); err != nil {
			return nodeproto.BackupCreateResult{}, err
		}
		envelope = &wrapped
	}
	storedDigest, storedSize, err := digestPVEBackupFile(ctx, storedPath)
	if err != nil {
		return nodeproto.BackupCreateResult{}, err
	}
	volumes := make([]domain.BackupVolume, len(request.Volumes))
	for index, volume := range request.Volumes {
		volumes[index] = domain.BackupVolume{VolumeID: volume.VolumeID, Storage: volume.Storage,
			Role: volume.Role, Format: volume.Format, DeviceIndex: volume.DeviceIndex,
			Size: volume.SizeBytes, Digest: storedDigest, ObjectID: objectID}
	}
	manifest := pveExternalManifest{Version: pveExternalManifestVersion,
		BackupID: request.BackupID, Method: request.Method, BaseBackupID: request.BaseBackupID,
		ChainRootID: request.ChainRootID, ChainDepth: request.ChainDepth,
		Checkpoint: request.Checkpoint, Consistency: domain.BackupCrashConsistent,
		Archive: pveExternalArchive{ObjectID: objectID, Digest: storedDigest,
			SizeBytes: storedSize, PlaintextSize: plainSize, ArchiveName: archiveName},
		Volumes: volumes, Encryption: envelope}
	payload, err := json.Marshal(manifest)
	if err != nil || len(payload) > maximumPVEManifestBytes {
		return nodeproto.BackupCreateResult{}, fmt.Errorf("encode PVE external Backup manifest")
	}
	if err := writePVEBackupManifest(manifestPath, payload); err != nil {
		return nodeproto.BackupCreateResult{}, err
	}
	manifestDigest, _, err := digestPVEBackupFile(ctx, manifestPath)
	if err != nil {
		return nodeproto.BackupCreateResult{}, err
	}
	resultObjectID := manifestID
	if request.Repository.IsPBS() {
		resultObjectID, err = pbsrepo.Snapshot(request.Target.ServerID, request.BackupTimeUnix)
		if err != nil {
			return nodeproto.BackupCreateResult{}, err
		}
	}
	result := nodeproto.BackupCreateResult{BackupID: request.BackupID,
		Method: request.Method, BaseBackupID: request.BaseBackupID,
		ChainRootID: request.ChainRootID, ChainDepth: request.ChainDepth,
		Checkpoint: request.Checkpoint, ObjectID: resultObjectID, Digest: manifestDigest,
		SizeBytes: storedSize, Consistency: domain.BackupCrashConsistent, Volumes: volumes}
	if result.Validate() != nil {
		return nodeproto.BackupCreateResult{}, fmt.Errorf("PVE external Backup result is invalid")
	}
	if err := driver.publishPVEExternalBackup(ctx, request, result, manifestPath); err != nil {
		return nodeproto.BackupCreateResult{}, err
	}
	return result, nil
}

func (driver *Driver) publishPVEExternalBackup(ctx context.Context,
	request nodeproto.BackupCreateRequest, result nodeproto.BackupCreateResult,
	manifestPath string) (publishErr error) {
	defer func() {
		if publishErr != nil {
			publishErr = errors.Join(provider.ErrBackupPublish, fmt.Errorf("backup %s in repository %s, manifest %s: %w", request.BackupID, request.Repository.RepositoryID, result.ObjectID, publishErr))
		}
	}()
	_, manifest, found, err := readPVEExternalCreateManifest(manifestPath, request)
	if err != nil {
		return fmt.Errorf("read PVE external Backup manifest before publish: %w", err)
	}
	if !found {
		return fmt.Errorf("PVE external Backup manifest disappeared before publish: %w",
			provider.ErrOwnershipConflict)
	}
	if manifest.Archive.ObjectID == result.ObjectID {
		return fmt.Errorf("PVE external Backup manifest and archive identities collide: %w",
			provider.ErrOwnershipConflict)
	}
	directory := filepath.Dir(manifestPath)
	archivePath := manifest.archivePath(directory)
	_, manifestSize, err := digestPVEBackupFile(ctx, manifestPath)
	if err != nil {
		return err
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
		snapshot, err := client.Publish(ctx, request.Target.ServerID, request.BackupTimeUnix,
			[]pbsrepo.Archive{{Name: manifest.Archive.ObjectID, Source: archivePath,
				Digest: manifest.Archive.Digest, Size: manifest.Archive.SizeBytes},
				{Name: pbsrepo.ManifestArchive, Source: manifestPath,
					Digest: result.Digest, Size: manifestSize}}, request.Execution.RateLimitBPS())
		if err != nil {
			return fmt.Errorf("publish PVE Backup to PBS: %w", err)
		}
		if snapshot != result.ObjectID {
			return fmt.Errorf("PBS returned snapshot %q, expected %q: %w",
				snapshot, result.ObjectID, provider.ErrOwnershipConflict)
		}
		return nil
	}
	client, err := driver.pveObjectClient(ctx, request.Operation.OperationID, request.Repository)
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
			for _, name := range []string{result.ObjectID, manifest.Archive.ObjectID} {
				if err := client.Delete(cleanup, name); err != nil {
					publishErr = errors.Join(publishErr, provider.ErrBackupCleanup, fmt.Errorf("remove Backup object %s: %w", name, err))
				}
			}
		}
	}()
	if err := client.Put(ctx, manifest.Archive.ObjectID, archivePath,
		manifest.Archive.Digest, manifest.Archive.SizeBytes); err != nil {
		return fmt.Errorf("publish PVE Backup archive %s: %w", manifest.Archive.ObjectID, err)
	}
	return client.Put(ctx, result.ObjectID, manifestPath, result.Digest, manifestSize)
}

func readPVEExternalCreateManifest(path string, request nodeproto.BackupCreateRequest) (
	nodeproto.BackupCreateResult, pveExternalManifest, bool, error,
) {
	manifest, payload, found, err := readPVEExternalManifest(path)
	if err != nil || !found {
		return nodeproto.BackupCreateResult{}, manifest, found, err
	}
	if manifest.BackupID != request.BackupID || manifest.Method != request.Method ||
		manifest.BaseBackupID != request.BaseBackupID || manifest.ChainRootID != request.ChainRootID ||
		manifest.ChainDepth != request.ChainDepth || manifest.Checkpoint != request.Checkpoint ||
		!request.AcceptsConsistency(manifest.Consistency) ||
		(manifest.Encryption != nil) != request.Repository.EncryptionRequired ||
		!samePVECreateVolumes(manifest.Volumes, request.Volumes) {
		return nodeproto.BackupCreateResult{}, manifest, false, provider.ErrOwnershipConflict
	}
	digest := sha256.Sum256(payload)
	resultObjectID := filepath.Base(path)
	if request.Repository.IsPBS() {
		resultObjectID, err = pbsrepo.Snapshot(request.Target.ServerID, request.BackupTimeUnix)
		if err != nil {
			return nodeproto.BackupCreateResult{}, manifest, false, err
		}
	}
	result := nodeproto.BackupCreateResult{BackupID: manifest.BackupID, Method: manifest.Method,
		BaseBackupID: manifest.BaseBackupID, ChainRootID: manifest.ChainRootID,
		ChainDepth: manifest.ChainDepth, Checkpoint: manifest.Checkpoint,
		ObjectID: resultObjectID, Digest: "sha256:" + hex.EncodeToString(digest[:]),
		SizeBytes: manifest.Archive.SizeBytes, Consistency: manifest.Consistency,
		Volumes: slices.Clone(manifest.Volumes)}
	if result.Validate() != nil {
		return nodeproto.BackupCreateResult{}, manifest, false, provider.ErrOwnershipConflict
	}
	return result, manifest, true, nil
}

func readPVEExternalManifest(path string) (pveExternalManifest, []byte, bool, error) {
	file, err := os.OpenFile(path, os.O_RDONLY|unix.O_NOFOLLOW, 0)
	if errors.Is(err, os.ErrNotExist) {
		return pveExternalManifest{}, nil, false, nil
	}
	if err != nil {
		return pveExternalManifest{}, nil, false, fmt.Errorf("open PVE external Backup manifest")
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > maximumPVEManifestBytes {
		return pveExternalManifest{}, nil, false, provider.ErrOwnershipConflict
	}
	payload, err := io.ReadAll(io.LimitReader(file, maximumPVEManifestBytes+1))
	if err != nil || int64(len(payload)) != info.Size() {
		return pveExternalManifest{}, nil, false, fmt.Errorf("read PVE external Backup manifest")
	}
	decoder := json.NewDecoder(bytes.NewReader(payload))
	decoder.DisallowUnknownFields()
	var manifest pveExternalManifest
	if decoder.Decode(&manifest) != nil || decoder.Decode(&struct{}{}) != io.EOF ||
		manifest.Version != pveExternalManifestVersion || manifest.Consistency != domain.BackupCrashConsistent ||
		manifest.Archive.ObjectID == "" || !domain.ValidObjectKey(manifest.Archive.ObjectID) ||
		!validPVEBackupDigest(manifest.Archive.Digest) ||
		manifest.Archive.SizeBytes == 0 || manifest.Archive.PlaintextSize == 0 ||
		filepath.Base(manifest.Archive.ArchiveName) != manifest.Archive.ArchiveName ||
		len(manifest.Volumes) == 0 || len(manifest.Volumes) > domain.MaximumBackupVolumes {
		return pveExternalManifest{}, nil, false, provider.ErrOwnershipConflict
	}
	seen := make(map[string]struct{}, len(manifest.Volumes))
	for _, volume := range manifest.Volumes {
		if volume.Format != "pve_managed" || volume.ObjectID != manifest.Archive.ObjectID ||
			volume.Digest != manifest.Archive.Digest {
			return pveExternalManifest{}, nil, false, provider.ErrOwnershipConflict
		}
		if _, duplicate := seen[volume.VolumeID]; duplicate {
			return pveExternalManifest{}, nil, false, provider.ErrOwnershipConflict
		}
		seen[volume.VolumeID] = struct{}{}
	}
	if manifest.Encryption != nil && (manifest.Encryption.Algorithm != "xchacha20poly1305-envelope-v1" ||
		len(manifest.Encryption.Nonce) != 24 || len(manifest.Encryption.WrappedKey) != 48) {
		return pveExternalManifest{}, nil, false, provider.ErrOwnershipConflict
	}
	return manifest, payload, true, nil
}

func samePVECreateVolumes(stored []domain.BackupVolume, expected []nodeproto.BackupVolumeTarget) bool {
	if len(stored) != len(expected) {
		return false
	}
	byID := make(map[string]domain.BackupVolume, len(stored))
	for _, volume := range stored {
		if volume.ObjectID != stored[0].ObjectID || volume.Digest != stored[0].Digest ||
			!domain.ValidObjectKey(volume.ObjectID) || !validPVEBackupDigest(volume.Digest) {
			return false
		}
		if _, duplicate := byID[volume.VolumeID]; duplicate {
			return false
		}
		byID[volume.VolumeID] = volume
	}
	for _, volume := range expected {
		stored, exists := byID[volume.VolumeID]
		if !exists || stored.Storage != volume.Storage || stored.Role != volume.Role ||
			stored.Format != volume.Format || stored.DeviceIndex != volume.DeviceIndex ||
			stored.Size != volume.SizeBytes {
			return false
		}
	}
	return true
}

func validPVEBackupDigest(value string) bool {
	if len(value) != len("sha256:")+sha256.Size*2 || !strings.HasPrefix(value, "sha256:") {
		return false
	}
	_, err := hex.DecodeString(strings.TrimPrefix(value, "sha256:"))
	return err == nil
}

func writePVEBackupManifest(path string, payload []byte) error {
	directory := filepath.Dir(path)
	temporary, err := os.CreateTemp(directory, ".manifest-")
	if err != nil {
		return err
	}
	temporaryPath := temporary.Name()
	installed := false
	defer func() {
		_ = temporary.Close()
		if !installed {
			_ = os.Remove(temporaryPath)
		}
	}()
	if err := temporary.Chmod(0o600); err != nil {
		return err
	}
	if _, err := temporary.Write(payload); err != nil || temporary.Sync() != nil || temporary.Close() != nil {
		return fmt.Errorf("write PVE external Backup manifest")
	}
	if err := os.Link(temporaryPath, path); err != nil {
		return err
	}
	installed = true
	if err := os.Remove(temporaryPath); err != nil {
		return err
	}
	directoryFile, err := os.Open(directory)
	if err != nil {
		return err
	}
	defer directoryFile.Close()
	return directoryFile.Sync()
}

func digestPVEBackupFile(ctx context.Context, path string) (string, domain.Bytes, error) {
	file, err := os.OpenFile(path, os.O_RDONLY|unix.O_NOFOLLOW, 0)
	if err != nil {
		return "", 0, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() <= 0 {
		return "", 0, provider.ErrOwnershipConflict
	}
	digest, err := transferfile.Digest(ctx, file)
	if err != nil {
		return "", 0, err
	}
	return digest, domain.Bytes(info.Size()), nil
}

func sizePVEBackupFile(path string) (domain.Bytes, error) {
	file, err := os.OpenFile(path, os.O_RDONLY|unix.O_NOFOLLOW, 0)
	if err != nil {
		return 0, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() <= 0 {
		return 0, provider.ErrOwnershipConflict
	}
	return domain.Bytes(info.Size()), nil
}

func encryptPVEBackupFile(ctx context.Context, sourcePath, destinationPath string,
	plainSize domain.Bytes, dataKey []byte, associatedData ...string) error {
	source, err := os.OpenFile(sourcePath, os.O_RDONLY|unix.O_NOFOLLOW, 0)
	if err != nil {
		return err
	}
	defer source.Close()
	destination, err := os.OpenFile(destinationPath,
		os.O_WRONLY|os.O_CREATE|os.O_EXCL|unix.O_NOFOLLOW, 0o600)
	if err != nil {
		return err
	}
	complete := false
	defer func() {
		_ = destination.Close()
		if !complete {
			_ = os.Remove(destinationPath)
		}
	}()
	if err := backupcrypto.Encrypt(ctx, destination, source, uint64(plainSize), dataKey, associatedData...); err != nil {
		return err
	}
	if err := destination.Sync(); err != nil || destination.Close() != nil {
		return fmt.Errorf("sync encrypted PVE Backup archive")
	}
	complete = true
	return nil
}

func (driver *Driver) materializePVEExternalBackup(ctx context.Context,
	request nodeproto.BackupRestoreRequest) (string, error) {
	if !request.Repository.NeedsStaging() {
		return "", provider.ErrInvalidTarget
	}
	directory, err := driver.pveBackupStage(request.Operation.OperationID)
	if err != nil {
		return "", err
	}
	manifestLocalName := filepath.Base(request.BackupObjectID)
	if request.Repository.IsPBS() {
		manifestLocalName = "pbs-manifest.json"
	}
	manifestPath := filepath.Join(directory, manifestLocalName)
	maximum := domain.Bytes(maximumPVEManifestBytes)
	if request.Repository.Object != nil && request.Repository.Object.Spec.Policy.MaxObjectBytes < maximum {
		maximum = request.Repository.Object.Spec.Policy.MaxObjectBytes
	}
	if request.Repository.IsPBS() {
		client, err := driver.openPBS(driver.pbsRoot, request.Operation.OperationID, request.Repository)
		if err != nil {
			return "", err
		}
		defer client.Close()
		exists, err := client.Exists(ctx, request.BackupObjectID)
		if err != nil {
			return "", err
		}
		if !exists {
			return "", objectstore.ErrNotFound
		}
		if err := ensurePVEPBSFile(ctx, client, request.BackupObjectID, pbsrepo.ManifestArchive,
			manifestPath, request.BackupDigest, 0, maximum); err != nil {
			return "", err
		}
		manifest, err := verifyPVEExternalRestoreManifest(manifestPath, request)
		if err != nil {
			return "", err
		}
		storedPath := manifest.archivePath(directory)
		if err := ensurePVEPBSFile(ctx, client, request.BackupObjectID, manifest.Archive.ObjectID,
			storedPath, manifest.Archive.Digest, manifest.Archive.SizeBytes, 0); err != nil {
			return "", err
		}
		return driver.decryptPVEExternalArchive(ctx, request, directory, manifest, storedPath)
	}
	client, err := driver.pveObjectClient(ctx, request.Operation.OperationID, request.Repository)
	if err != nil {
		return "", err
	}
	defer client.Close()
	if err := ensurePVEExternalFile(ctx, client, manifestPath, request.BackupObjectID,
		request.BackupDigest, 0, maximum); err != nil {
		return "", err
	}
	manifest, err := verifyPVEExternalRestoreManifest(manifestPath, request)
	if err != nil {
		return "", err
	}
	storedPath := manifest.archivePath(directory)
	if err := ensurePVEExternalFile(ctx, client, storedPath, manifest.Archive.ObjectID,
		manifest.Archive.Digest, manifest.Archive.SizeBytes, 0); err != nil {
		return "", err
	}
	return driver.decryptPVEExternalArchive(ctx, request, directory, manifest, storedPath)
}

func ensurePVEPBSFile(ctx context.Context, client provider.PBSRepository, snapshot, archive,
	path, digest string, size, maximum domain.Bytes) error {
	actualDigest, actualSize, err := digestPVEBackupFile(ctx, path)
	if err == nil {
		validSize := size != 0 && actualSize == size || size == 0 && actualSize <= maximum
		if actualDigest == digest && validSize {
			return nil
		}
		if removeErr := os.Remove(path); removeErr != nil {
			return removeErr
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if size != 0 {
		return client.Fetch(ctx, snapshot, archive, path, digest, size, 0)
	}
	_, err = client.FetchBounded(ctx, snapshot, archive, path, digest, maximum, 0)
	return err
}

func (driver *Driver) decryptPVEExternalArchive(ctx context.Context,
	request nodeproto.BackupRestoreRequest, directory string,
	manifest pveExternalManifest, storedPath string) (string, error) {
	if manifest.Encryption == nil {
		return storedPath, nil
	}
	dataKey, err := backupcrypto.OpenEnvelope(request.Repository.Secrets.DataKey,
		*manifest.Encryption, string(request.Repository.RepositoryID), string(request.BackupID))
	if err != nil {
		return "", err
	}
	defer clear(dataKey)
	destination := filepath.Join(directory, manifest.Archive.ArchiveName)
	_ = os.Remove(destination)
	if err := decryptPVEBackupFile(ctx, storedPath, destination, manifest.Archive,
		dataKey, string(request.Repository.RepositoryID), string(request.BackupID),
		manifest.Archive.ObjectID); err != nil {
		return "", err
	}
	return destination, nil
}

func ensurePVEExternalFile(ctx context.Context, client pveObjectRepository,
	path, objectID, digest string, size, maximum domain.Bytes) error {
	actualDigest, actualSize, err := digestPVEBackupFile(ctx, path)
	if err == nil {
		validSize := size != 0 && actualSize == size || size == 0 && actualSize <= maximum
		if actualDigest == digest && validSize {
			return nil
		}
		if removeErr := os.Remove(path); removeErr != nil {
			return removeErr
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if size != 0 {
		return client.Fetch(ctx, objectID, path, digest, size)
	}
	_, err = client.FetchBounded(ctx, objectID, path, digest, maximum)
	return err
}

func verifyPVEExternalRestoreManifest(path string,
	request nodeproto.BackupRestoreRequest) (pveExternalManifest, error) {
	manifest, payload, found, err := readPVEExternalManifest(path)
	if err != nil || !found {
		return pveExternalManifest{}, provider.ErrOwnershipConflict
	}
	digest := sha256.Sum256(payload)
	if "sha256:"+hex.EncodeToString(digest[:]) != request.BackupDigest ||
		manifest.BackupID != request.BackupID || manifest.Method != request.Method ||
		manifest.BaseBackupID != request.BaseBackupID || manifest.ChainRootID != request.ChainRootID ||
		manifest.ChainDepth != request.ChainDepth || manifest.Checkpoint != request.Checkpoint ||
		manifest.Consistency != request.Consistency || manifest.Archive.SizeBytes != request.BackupSizeBytes ||
		(manifest.Encryption != nil) != request.Repository.EncryptionRequired ||
		!samePVERestoreVolumes(manifest.Volumes, request.Volumes) {
		return pveExternalManifest{}, provider.ErrOwnershipConflict
	}
	return manifest, nil
}

func samePVERestoreVolumes(stored []domain.BackupVolume,
	expected []nodeproto.BackupRestoreVolumeTarget) bool {
	if len(stored) != len(expected) {
		return false
	}
	byID := make(map[string]domain.BackupVolume, len(stored))
	for _, volume := range stored {
		if volume.ObjectID != stored[0].ObjectID || volume.Digest != stored[0].Digest {
			return false
		}
		if _, duplicate := byID[volume.VolumeID]; duplicate {
			return false
		}
		byID[volume.VolumeID] = volume
	}
	for _, volume := range expected {
		actual, exists := byID[volume.SourceVolumeID]
		if !exists || actual.Storage != volume.SourceStorage || actual.Role != volume.Role ||
			actual.Format != volume.Format || actual.DeviceIndex != volume.DeviceIndex ||
			actual.Size != volume.SizeBytes || actual.ObjectID != volume.SourceObject ||
			actual.Digest != volume.SourceDigest {
			return false
		}
	}
	return true
}

func decryptPVEBackupFile(ctx context.Context, sourcePath, destinationPath string,
	archive pveExternalArchive, dataKey []byte, associatedData ...string) error {
	source, err := os.OpenFile(sourcePath, os.O_RDONLY|unix.O_NOFOLLOW, 0)
	if err != nil {
		return err
	}
	defer source.Close()
	header, err := backupcrypto.ReadHeader(source)
	if err != nil || header.PlaintextSize != uint64(archive.PlaintextSize) {
		return provider.ErrOwnershipConflict
	}
	destination, err := os.OpenFile(destinationPath,
		os.O_WRONLY|os.O_CREATE|os.O_EXCL|unix.O_NOFOLLOW, 0o600)
	if err != nil {
		return err
	}
	complete := false
	defer func() {
		_ = destination.Close()
		if !complete {
			_ = os.Remove(destinationPath)
		}
	}()
	if err := backupcrypto.Decrypt(ctx, destination, source, header, dataKey, associatedData...); err != nil {
		return err
	}
	if err := destination.Sync(); err != nil || destination.Close() != nil {
		return fmt.Errorf("sync restored PVE Backup archive")
	}
	complete = true
	return nil
}

func (driver *Driver) verifyPVEExternalBackup(ctx context.Context,
	request nodeproto.BackupVerifyRequest) (domain.BackupHealth, error) {
	restore := pveExternalRestoreRequest(request)
	path, err := driver.materializePVEExternalBackup(ctx, restore)
	if errors.Is(err, objectstore.ErrNotFound) {
		return domain.BackupHealthMissing, nil
	}
	if errors.Is(err, objectstore.ErrCorrupt) || errors.Is(err, provider.ErrOwnershipConflict) {
		return domain.BackupHealthCorrupt, nil
	}
	if err != nil {
		return "", err
	}
	if _, _, err := digestPVEBackupFile(ctx, path); err != nil {
		return "", err
	}
	return domain.BackupHealthHealthy, nil
}

func pveExternalRestoreRequest(request nodeproto.BackupVerifyRequest) nodeproto.BackupRestoreRequest {
	volumes := make([]nodeproto.BackupRestoreVolumeTarget, len(request.Volumes))
	for index, volume := range request.Volumes {
		volumes[index] = nodeproto.BackupRestoreVolumeTarget{VolumeID: volume.VolumeID,
			SourceVolumeID: volume.VolumeID, SourceStorage: volume.Storage,
			Storage: volume.Storage, Role: volume.Role, Format: volume.Format,
			DeviceIndex: volume.DeviceIndex, SizeBytes: volume.Size,
			SourceObject: volume.ObjectID, SourceDigest: volume.Digest,
			PVEStorage: string(volume.Storage.PoolID)}
	}
	return nodeproto.BackupRestoreRequest{Operation: request.Operation,
		BackupID: request.BackupID, Method: request.Method, BaseBackupID: request.BaseBackupID,
		ChainRootID: request.ChainRootID, ChainDepth: request.ChainDepth,
		Checkpoint: request.Checkpoint, Repository: request.Repository,
		BackupObjectID: request.ObjectID, BackupDigest: request.Digest,
		BackupSizeBytes: request.SizeBytes, Consistency: request.Consistency, Volumes: volumes}
}

func (driver *Driver) deletePVEExternalBackup(ctx context.Context,
	request nodeproto.BackupDeleteRequest) error {
	if request.Repository.IsPBS() {
		client, err := driver.openPBS(driver.pbsRoot, request.Operation.OperationID, request.Repository)
		if err != nil {
			return err
		}
		defer client.Close()
		exists, err := client.Exists(ctx, request.ObjectID)
		if err != nil || !exists {
			return err
		}
		directory, err := driver.pveBackupStage(request.Operation.OperationID)
		if err != nil {
			return err
		}
		manifestPath := filepath.Join(directory, "pbs-delete-manifest.json")
		_ = os.Remove(manifestPath)
		if _, err := client.FetchBounded(ctx, request.ObjectID, pbsrepo.ManifestArchive,
			manifestPath, request.Digest, maximumPVEManifestBytes, 0); err != nil {
			return err
		}
		defer os.Remove(manifestPath)
		if _, err := verifyPVEExternalDeleteManifest(manifestPath, request); err != nil {
			return err
		}
		return client.Forget(ctx, request.ObjectID)
	}
	client, err := driver.pveObjectClient(ctx, request.Operation.OperationID, request.Repository)
	if err != nil {
		return err
	}
	defer client.Close()
	directory, err := driver.pveBackupStage(request.Operation.OperationID)
	if err != nil {
		return err
	}
	manifestPath := filepath.Join(directory, ".remote-"+filepath.Base(request.ObjectID))
	_ = os.Remove(manifestPath)
	maximum := domain.Bytes(maximumPVEManifestBytes)
	if request.Repository.Object.Spec.Policy.MaxObjectBytes < maximum {
		maximum = request.Repository.Object.Spec.Policy.MaxObjectBytes
	}
	_, err = client.FetchBounded(ctx, request.ObjectID, manifestPath, request.Digest, maximum)
	if errors.Is(err, objectstore.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	defer os.Remove(manifestPath)
	manifest, err := verifyPVEExternalDeleteManifest(manifestPath, request)
	if err != nil {
		return err
	}
	if err := client.Delete(ctx, manifest.Archive.ObjectID); err != nil {
		return err
	}
	return client.Delete(ctx, request.ObjectID)
}

func verifyPVEExternalDeleteManifest(path string,
	request nodeproto.BackupDeleteRequest) (pveExternalManifest, error) {
	manifest, payload, found, err := readPVEExternalManifest(path)
	if err != nil || !found {
		return pveExternalManifest{}, provider.ErrOwnershipConflict
	}
	digest := sha256.Sum256(payload)
	if "sha256:"+hex.EncodeToString(digest[:]) != request.Digest ||
		manifest.BackupID != request.BackupID || manifest.Method != request.Method ||
		manifest.BaseBackupID != request.BaseBackupID || manifest.ChainRootID != request.ChainRootID ||
		manifest.ChainDepth != request.ChainDepth || manifest.Checkpoint != request.Checkpoint ||
		manifest.Consistency != request.Consistency || manifest.Archive.SizeBytes != request.SizeBytes ||
		(manifest.Encryption != nil) != request.Repository.EncryptionRequired ||
		!slices.Equal(manifest.Volumes, request.Volumes) {
		return pveExternalManifest{}, provider.ErrOwnershipConflict
	}
	return manifest, nil
}
