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
	"strconv"

	"github.com/Ithildur/virtoka/internal/node/provider"
	"github.com/Ithildur/virtoka/internal/nodeproto"
	"golang.org/x/sys/unix"
)

type nativeRestoreStatePath struct {
	SourceType string
	Path       string
}

func nativeTPMStatePath(uuid string, generation uint64, sourceType string) (string, error) {
	suffix := ".tpm"
	if sourceType == "dir" {
		suffix = ".tpmstate"
	} else if sourceType != "file" {
		return "", provider.ErrInvalidTarget
	}
	name := "virtoka-" + uuid + "-g" + strconv.FormatUint(generation, 10) + suffix
	if !nativeMediaObjectPattern.MatchString(name) {
		return "", provider.ErrInvalidTarget
	}
	return filepath.Join(swtpmStateDirectory, name), nil
}

func restoreNativeBackupState(current domainConfig,
	artifacts []nativeBackupStateObject) (map[string]nativeRestoreStatePath, error) {
	paths, err := nativeRestoreStatePaths(current, artifacts)
	if err != nil {
		return nil, err
	}
	for _, artifact := range artifacts {
		state := paths[artifact.Index.Kind]
		if err := removeNativeStateTree(state.Path, filepath.Dir(state.Path)); err != nil && !errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
		if err := installNativeBackupState(state.Path, artifact); err != nil {
			return nil, err
		}
	}
	return paths, nil
}

func nativeRestoreStatePaths(current domainConfig, artifacts []nativeBackupStateObject) (map[string]nativeRestoreStatePath, error) {
	sources, err := nativeBackupStateSources(current)
	if err != nil || len(sources) != len(artifacts) {
		return nil, provider.ErrConfigChanged
	}
	paths := make(map[string]nativeRestoreStatePath, len(sources))
	for _, source := range sources {
		root := nvramDirectory
		if source.Kind == "tpm" {
			root = swtpmStateDirectory
		}
		if !pathWithin(source.Path, root) {
			return nil, provider.ErrCapabilityMissing
		}
		paths[source.Kind] = nativeRestoreStatePath{SourceType: source.SourceType, Path: source.Path}
	}
	for _, artifact := range artifacts {
		state, exists := paths[artifact.Index.Kind]
		if !exists || state.SourceType != artifact.Index.SourceType {
			return nil, provider.ErrConfigChanged
		}
	}
	return paths, nil
}

func installNativeBackupState(path string, artifact nativeBackupStateObject) error {
	if artifact.Index.SourceType == "dir" {
		return installNativeStateDirectory(path, artifact)
	}
	if !pathWithin(path, filepath.Dir(path)) || !validNativeBackupStateIdentity(artifact.Index) ||
		artifact.Index.SourceType != "file" || uint64(len(artifact.Data)) != uint64(artifact.Index.PlaintextSize) {
		return provider.ErrInvalidTarget
	}
	directory := filepath.Dir(path)
	directoryFD, err := unix.Open(directory,
		unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0)
	if err != nil {
		return fmt.Errorf("open Native mutable-state directory: %w", err)
	}
	defer unix.Close(directoryFD)
	name := filepath.Base(path)
	descriptor, err := unix.Openat(directoryFD, name,
		unix.O_WRONLY|unix.O_CREAT|unix.O_EXCL|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0o600)
	if errors.Is(err, unix.EEXIST) {
		return verifyNativeBackupStatePath(path, artifact)
	}
	if err != nil {
		return fmt.Errorf("create Native mutable-state replacement: %w", err)
	}
	file := os.NewFile(uintptr(descriptor), name)
	if file == nil {
		_ = unix.Close(descriptor)
		return fmt.Errorf("create Native mutable-state replacement")
	}
	writeErr := func() error {
		if _, err := file.Write(artifact.Data); err != nil {
			return err
		}
		return file.Sync()
	}()
	closeErr := file.Close()
	if writeErr != nil || closeErr != nil {
		_ = unix.Unlinkat(directoryFD, name, 0)
		return fmt.Errorf("write Native mutable-state replacement")
	}
	if err := unix.Fsync(directoryFD); err != nil {
		return fmt.Errorf("sync Native mutable-state directory")
	}
	return verifyNativeBackupStatePath(path, artifact)
}

func verifyNativeBackupStatePath(path string, artifact nativeBackupStateObject) error {
	if artifact.Index.SourceType == "dir" {
		data, err := archiveNativeStateDirectory(path, int64(artifact.Index.PlaintextSize))
		if err != nil {
			return err
		}
		defer clear(data)
		digest := sha256.Sum256(data)
		if len(data) != int(artifact.Index.PlaintextSize) ||
			artifact.Index.Digest != "sha256:"+hex.EncodeToString(digest[:]) {
			return provider.ErrOwnershipConflict
		}
		return nil
	}
	file, err := openNativeStateFile(path, unix.O_RDONLY)
	if err != nil {
		return err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() != int64(artifact.Index.PlaintextSize) {
		return provider.ErrOwnershipConflict
	}
	hash := sha256.New()
	if _, err := io.Copy(hash, file); err != nil {
		return err
	}
	if artifact.Index.Digest != "sha256:"+hex.EncodeToString(hash.Sum(nil)) {
		return provider.ErrOwnershipConflict
	}
	return nil
}

func verifyRestoredNativeBackupState(config domainConfig, artifacts []nativeBackupStateObject) error {
	indexes := make([]nativeBackupStateArtifact, len(artifacts))
	for index := range artifacts {
		indexes[index] = artifacts[index].Index
	}
	return verifyRestoredNativeBackupStateIndexes(config, indexes)
}

func verifyRestoredNativeBackupStateIndexes(config domainConfig, indexes []nativeBackupStateArtifact) error {
	sources, err := nativeBackupStateSources(config)
	if err != nil || len(sources) != len(indexes) {
		return provider.ErrConfigChanged
	}
	for index := range sources {
		artifact := nativeBackupStateObject{Index: indexes[index]}
		if !validNativeBackupStateIdentity(artifact.Index) ||
			sources[index].Kind != artifact.Index.Kind || sources[index].Name != artifact.Index.Name ||
			sources[index].MediaType != artifact.Index.MediaType {
			return provider.ErrConfigChanged
		}
		if err := verifyNativeBackupStatePath(sources[index].Path, artifact); err != nil {
			return err
		}
	}
	return nil
}

func (driver *Driver) verifyNativeRestoreState(ctx context.Context, request nodeproto.BackupRestoreRequest,
	config domainConfig) error {
	sources, err := nativeBackupStateSources(config)
	if err != nil {
		return err
	}
	if len(sources) == 0 {
		return nil
	}
	expectation := nativeBackupExpectationFromRestore(request)
	target, _, err := driver.nativeRestoreBackupRepositoryState(request)
	if err != nil {
		return err
	}
	_, manifest, found, err := readNativeBackupManifestDocument(
		filepath.Join(target.Directory, target.ManifestName), expectation)
	if err != nil || !found {
		return provider.ErrOwnershipConflict
	}
	if !validNativeBackupStateArtifacts(manifest.StateArtifacts) {
		return provider.ErrOwnershipConflict
	}
	return verifyRestoredNativeBackupStateIndexes(config, manifest.StateArtifacts)
}
