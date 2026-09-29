package native

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/Ithildur/virtoka/internal/backupcrypto"
	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/node/provider"
	"github.com/Ithildur/virtoka/internal/nodeproto"
	"golang.org/x/sys/unix"
)

const (
	maximumNVRAMStateBytes = 64 << 20
	maximumTPMStateBytes   = 64 << 20
	swtpmStateDirectory    = "/var/lib/libvirt/swtpm"
)

// nativeBackupStateSource is a mutable Provider-owned file which must be
// captured at the same paused boundary as the disk backup point. It never
// crosses the Native Driver boundary as a host path.
type nativeBackupStateSource struct {
	Kind       string
	Name       string
	MediaType  string
	SourceType string
	Path       string
	Maximum    int64
}

// nativeBackupStateArtifact indexes one independently encrypted mutable
// Provider state object. It is deliberately separate from libvirt XML
// artifacts: binary NVRAM/TPM bytes are not configuration documents.
type nativeBackupStateArtifact struct {
	Kind          string                 `json:"kind"`
	Name          string                 `json:"name"`
	MediaType     string                 `json:"media_type"`
	SourceType    string                 `json:"source_type"`
	FormatVersion uint32                 `json:"format_version"`
	Digest        string                 `json:"digest"`
	PlaintextSize domain.Bytes           `json:"plaintext_size"`
	ObjectID      string                 `json:"object_id"`
	ObjectDigest  string                 `json:"object_digest"`
	ObjectSize    domain.Bytes           `json:"object_size"`
	Envelope      *backupcrypto.Envelope `json:"envelope,omitempty"`
}

type nativeBackupStateObject struct {
	Index nativeBackupStateArtifact
	Data  []byte
}

func nativeBackupStateSources(config domainConfig) ([]nativeBackupStateSource, error) {
	sources := make([]nativeBackupStateSource, 0, 2)
	if config.document.OS.NVRAM != nil {
		if !pathWithin(config.NVRAM, nvramDirectory) {
			return nil, fmt.Errorf("%w: Native NVRAM storage is outside the managed state root", provider.ErrCapabilityMissing)
		}
		sources = append(sources, nativeBackupStateSource{Kind: "nvram", Name: config.document.UUID,
			MediaType: "application/vnd.libvirt.nvram", SourceType: "file",
			Path: config.NVRAM, Maximum: maximumNVRAMStateBytes})
	}
	if tpm := config.document.Devices.TPM; tpm != nil {
		if tpm.Backend.Type != "emulator" || tpm.Backend.Source == nil ||
			(tpm.Backend.Source.Type != "file" && tpm.Backend.Source.Type != "dir") ||
			!pathWithin(tpm.Backend.Source.Path, swtpmStateDirectory) {
			return nil, fmt.Errorf("%w: Native TPM state has no explicit managed file or directory source", provider.ErrCapabilityMissing)
		}
		sources = append(sources, nativeBackupStateSource{Kind: "tpm", Name: config.document.UUID,
			MediaType: "application/vnd.libvirt.tpm-state", Path: tpm.Backend.Source.Path,
			SourceType: tpm.Backend.Source.Type, Maximum: maximumTPMStateBytes})
	}
	slices.SortFunc(sources, func(left, right nativeBackupStateSource) int {
		return strings.Compare(left.Kind+"\x00"+left.Name, right.Kind+"\x00"+right.Name)
	})
	return sources, nil
}

func nativeBackupHasTPM(sources []nativeBackupStateSource) bool {
	for _, source := range sources {
		if source.Kind == "tpm" {
			return true
		}
	}
	return false
}

func pathWithin(path, root string) bool {
	cleanPath, cleanRoot := filepath.Clean(path), filepath.Clean(root)
	if !filepath.IsAbs(cleanPath) || !filepath.IsAbs(cleanRoot) || cleanPath == cleanRoot {
		return false
	}
	relative, err := filepath.Rel(cleanRoot, cleanPath)
	return err == nil && relative != "." && relative != ".." &&
		!strings.HasPrefix(relative, ".."+string(filepath.Separator))
}

func captureNativeBackupState(sources []nativeBackupStateSource) ([]nativeBackupStateObject, error) {
	objects := make([]nativeBackupStateObject, 0, len(sources))
	for _, source := range sources {
		data, err := captureNativeBackupStateSource(source)
		if err != nil {
			clearNativeBackupStateObjects(objects)
			return nil, err
		}
		digest := sha256.Sum256(data)
		objects = append(objects, nativeBackupStateObject{Index: nativeBackupStateArtifact{
			Kind: source.Kind, Name: source.Name, MediaType: source.MediaType,
			SourceType: source.SourceType, FormatVersion: 1,
			Digest: "sha256:" + hex.EncodeToString(digest[:]), PlaintextSize: domain.Bytes(len(data)),
		}, Data: data})
	}
	return objects, nil
}

func captureNativeBackupStateSource(source nativeBackupStateSource) ([]byte, error) {
	if source.SourceType == "dir" {
		return archiveNativeStateDirectory(source.Path, source.Maximum)
	}
	if source.SourceType != "file" {
		return nil, provider.ErrCapabilityMissing
	}
	file, err := openNativeStateFile(source.Path, unix.O_RDONLY)
	if err != nil {
		return nil, err
	}
	info, statErr := file.Stat()
	if statErr != nil || !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > source.Maximum {
		_ = file.Close()
		return nil, fmt.Errorf("Native %s state file is invalid", source.Kind)
	}
	data, readErr := io.ReadAll(io.LimitReader(file, source.Maximum+1))
	closeErr := file.Close()
	if readErr != nil || closeErr != nil || int64(len(data)) != info.Size() {
		clear(data)
		return nil, fmt.Errorf("read Native %s state", source.Kind)
	}
	return data, nil
}

func openNativeStateFile(path string, flags int) (*os.File, error) {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path || path == "/" {
		return nil, provider.ErrOwnershipConflict
	}
	descriptor, err := unix.Open(path, flags|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0)
	if err != nil {
		return nil, fmt.Errorf("open Native mutable state: %w", err)
	}
	file := os.NewFile(uintptr(descriptor), filepath.Base(path))
	if file == nil {
		_ = unix.Close(descriptor)
		return nil, fmt.Errorf("open Native mutable state")
	}
	return file, nil
}

func clearNativeBackupStateObjects(objects []nativeBackupStateObject) {
	for index := range objects {
		clear(objects[index].Data)
	}
}

func nativeBackupStateArtifactObjectName(backupID domain.BackupID,
	artifact nativeBackupStateArtifact, pbs bool) string {
	digest := sha256.Sum256([]byte("state-artifact\x00" + string(backupID) + "\x00" +
		artifact.Kind + "\x00" + artifact.Name + "\x00" + artifact.SourceType))
	if pbs {
		return "state_" + hex.EncodeToString(digest[:]) + ".img"
	}
	return "backup_state_" + hex.EncodeToString(digest[:]) + ".virtokabak"
}

func nativeBackupStateAAD(repositoryID, backupID string,
	artifact nativeBackupStateArtifact, objectID string) []string {
	return []string{repositoryID, backupID, "state_artifact", artifact.Kind,
		artifact.Name, artifact.SourceType, artifact.Digest, objectID}
}

func (driver *Driver) publishNativeBackupStateArtifacts(ctx context.Context, target nativeBackupTarget,
	artifacts []nativeBackupStateObject, repositoryID string, repositoryKey []byte) (
	indexes []nativeBackupStateArtifact, objects map[string]nativeBackupObject, resultErr error,
) {
	if target.BackupID == "" || target.Repository.Validate() != nil || len(artifacts) > 2 ||
		len(repositoryKey) != backupcrypto.KeySize {
		return nil, nil, provider.ErrInvalidTarget
	}
	objects = make(map[string]nativeBackupObject, len(artifacts))
	created := make(map[string]nativeBackupObject, len(artifacts))
	defer func() {
		if resultErr != nil {
			resultErr = errors.Join(resultErr, driver.removeNativeBackupObjects(created))
		}
	}()
	indexes = make([]nativeBackupStateArtifact, 0, len(artifacts))
	for _, state := range artifacts {
		index := state.Index
		if !validNativeBackupStateIdentity(index) || uint64(len(state.Data)) != uint64(index.PlaintextSize) {
			return nil, nil, provider.ErrInvalidTarget
		}
		name := nativeBackupStateArtifactObjectName(target.BackupID, index, target.PBS)
		if _, found, err := driver.nativeBackupObject(ctx, target.Repository, name); err != nil {
			return nil, nil, err
		} else if found {
			return nil, nil, provider.ErrOwnershipConflict
		}
		envelope, dataKey, err := backupcrypto.NewEnvelope(repositoryKey,
			nativeBackupStateAAD(repositoryID, string(target.BackupID), index, name)...)
		if err != nil {
			return nil, nil, err
		}
		ciphertextSize, sizeErr := backupcrypto.CiphertextSize(uint64(len(state.Data)))
		if sizeErr != nil || ciphertextSize > uint64(^domain.Bytes(0)) {
			clear(dataKey)
			return nil, nil, fmt.Errorf("Native Backup state artifact size is invalid")
		}
		stored, err := driver.storage.Create(ctx, target.Repository, name, "raw", domain.Bytes(ciphertextSize))
		if err == nil {
			created[name] = nativeBackupObject{Location: target.Repository, Name: name, nativeStorageObject: stored}
			writer, openErr := driver.storage.Open(target.Repository, name, true)
			if openErr != nil {
				err = openErr
			} else {
				err = backupcrypto.Encrypt(ctx, writer, bytes.NewReader(state.Data),
					uint64(len(state.Data)), dataKey,
					nativeBackupStateAAD(repositoryID, string(target.BackupID), index, name)...)
				if err == nil {
					err = writer.Sync()
				}
				if closeErr := writer.Close(); err == nil {
					err = closeErr
				}
			}
		}
		clear(dataKey)
		if err != nil {
			return nil, nil, fmt.Errorf("write encrypted Native Backup state artifact: %w", err)
		}
		index.Envelope = &envelope
		if !validManagedPath(stored.Path) {
			return nil, nil, provider.ErrOwnershipConflict
		}
		object, found, err := driver.nativeBackupObject(ctx, target.Repository, name)
		if err != nil || !found {
			return nil, nil, fmt.Errorf("read back Native Backup state artifact")
		}
		index.ObjectID = name
		index.ObjectDigest, index.ObjectSize, err = driver.digest(ctx, object.Path)
		if err != nil || index.ObjectSize == 0 {
			return nil, nil, fmt.Errorf("verify Native Backup state artifact")
		}
		opened, err := driver.readNativeBackupStateArtifact(ctx, target.Repository, index,
			repositoryKey, repositoryID, string(target.BackupID))
		if err != nil || !bytes.Equal(opened.Data, state.Data) {
			clear(opened.Data)
			return nil, nil, fmt.Errorf("verify Native Backup state artifact content")
		}
		clear(opened.Data)
		indexes = append(indexes, index)
		objects[name] = object
	}
	if !validNativeBackupStateArtifacts(indexes) {
		return nil, nil, provider.ErrInvalidTarget
	}
	return indexes, objects, nil
}

func (driver *Driver) readNativeBackupStateArtifact(ctx context.Context,
	repository nodeproto.NativeStorageTarget, index nativeBackupStateArtifact,
	repositoryKey []byte, repositoryID, backupID string) (nativeBackupStateObject, error) {
	if !validNativeBackupStateArtifact(index) ||
		len(repositoryKey) != backupcrypto.KeySize {
		return nativeBackupStateObject{}, provider.ErrInvalidTarget
	}
	object, found, err := driver.nativeBackupObject(ctx, repository, index.ObjectID)
	if err != nil {
		return nativeBackupStateObject{}, err
	}
	if !found {
		return nativeBackupStateObject{}, provider.ErrOwnershipConflict
	}
	digest, size, err := driver.digest(ctx, object.Path)
	if err != nil {
		return nativeBackupStateObject{}, err
	}
	if digest != index.ObjectDigest || size != index.ObjectSize {
		return nativeBackupStateObject{}, provider.ErrOwnershipConflict
	}
	file, err := driver.storage.Open(repository, index.ObjectID, false)
	if err != nil {
		return nativeBackupStateObject{}, err
	}
	defer file.Close()
	dataKey, openErr := backupcrypto.OpenEnvelope(repositoryKey, *index.Envelope,
		nativeBackupStateAAD(repositoryID, backupID, index, index.ObjectID)...)
	if openErr != nil {
		return nativeBackupStateObject{}, openErr
	}
	defer clear(dataKey)
	header, headerErr := backupcrypto.ReadHeader(file)
	if headerErr != nil || header.PlaintextSize != uint64(index.PlaintextSize) {
		return nativeBackupStateObject{}, provider.ErrOwnershipConflict
	}
	var plaintext bytes.Buffer
	plaintext.Grow(int(index.PlaintextSize))
	if err := backupcrypto.Decrypt(ctx, &plaintext, file, header, dataKey,
		nativeBackupStateAAD(repositoryID, backupID, index, index.ObjectID)...); err != nil {
		clear(plaintext.Bytes())
		return nativeBackupStateObject{}, err
	}
	data := plaintext.Bytes()
	plainDigest := sha256.Sum256(data)
	if index.Digest != "sha256:"+hex.EncodeToString(plainDigest[:]) {
		clear(data)
		return nativeBackupStateObject{}, provider.ErrOwnershipConflict
	}
	return nativeBackupStateObject{Index: index, Data: data}, nil
}

func (driver *Driver) readNativeBackupStateArtifacts(ctx context.Context,
	repository nodeproto.NativeStorageTarget, indexes []nativeBackupStateArtifact,
	repositoryKey []byte, repositoryID, backupID string) ([]nativeBackupStateObject, domain.Bytes, error) {
	if !validNativeBackupStateArtifacts(indexes) {
		return nil, 0, provider.ErrOwnershipConflict
	}
	result := make([]nativeBackupStateObject, 0, len(indexes))
	var total domain.Bytes
	for _, index := range indexes {
		object, err := driver.readNativeBackupStateArtifact(ctx, repository, index,
			repositoryKey, repositoryID, backupID)
		if err != nil {
			clearNativeBackupStateObjects(result)
			return nil, 0, err
		}
		if ^uint64(0)-uint64(total) < uint64(index.ObjectSize) {
			clear(object.Data)
			clearNativeBackupStateObjects(result)
			return nil, 0, provider.ErrOwnershipConflict
		}
		total += index.ObjectSize
		result = append(result, object)
	}
	return result, total, nil
}

// Ownership follows the fixed Backup and state source, even if the Node stopped
// before publishing the content digest and encryption receipt in the attempt.
func (driver *Driver) nativeBackupStateArtifactObjects(ctx context.Context, target nativeBackupTarget) (map[string]nativeBackupObject, error) {
	objects := make(map[string]nativeBackupObject, len(target.StateSources))
	for _, source := range target.StateSources {
		name := nativeBackupStateArtifactObjectName(target.BackupID, nativeBackupStateArtifact{
			Kind: source.Kind, Name: source.Name, SourceType: source.SourceType,
		}, target.PBS)
		object, found, err := driver.nativeBackupObject(ctx, target.Repository, name)
		if err != nil {
			return nil, err
		}
		if found {
			objects[name] = object
		}
	}
	return objects, nil
}

func validNativeBackupStateIdentity(artifact nativeBackupStateArtifact) bool {
	maximum := domain.Bytes(maximumNVRAMStateBytes)
	mediaType := "application/vnd.libvirt.nvram"
	if artifact.Kind == "tpm" {
		maximum = maximumTPMStateBytes
		mediaType = "application/vnd.libvirt.tpm-state"
	} else if artifact.Kind != "nvram" {
		return false
	}
	sourceType := artifact.SourceType == "file" || artifact.Kind == "tpm" && artifact.SourceType == "dir"
	return sourceType && validProviderArtifactName(artifact.Name) && artifact.MediaType == mediaType &&
		artifact.FormatVersion == 1 && validNativeBackupDigest(artifact.Digest) &&
		artifact.PlaintextSize > 0 && artifact.PlaintextSize <= maximum
}

func validNativeBackupStateArtifact(artifact nativeBackupStateArtifact) bool {
	if !validNativeBackupStateIdentity(artifact) || !nativeMediaObjectPattern.MatchString(artifact.ObjectID) ||
		!validNativeBackupDigest(artifact.ObjectDigest) || artifact.ObjectSize == 0 ||
		artifact.Envelope == nil {
		return false
	}
	expected, err := backupcrypto.CiphertextSize(uint64(artifact.PlaintextSize))
	if err != nil || expected != uint64(artifact.ObjectSize) {
		return false
	}
	return true
}

func validNativeBackupStateArtifacts(artifacts []nativeBackupStateArtifact) bool {
	if len(artifacts) > 2 {
		return false
	}
	previous := ""
	objects := make(map[string]struct{}, len(artifacts))
	for _, artifact := range artifacts {
		key := artifact.Kind + "\x00" + artifact.Name
		if !validNativeBackupStateArtifact(artifact) || key <= previous {
			return false
		}
		if _, duplicate := objects[artifact.ObjectID]; duplicate {
			return false
		}
		objects[artifact.ObjectID] = struct{}{}
		previous = key
	}
	return true
}

func validateNativeBackupStateSet(providerArtifacts nodeproto.NativeProviderArtifactSet,
	state []nativeBackupStateArtifact) error {
	if providerArtifacts.Validate() != nil || !validNativeBackupStateArtifacts(state) {
		return provider.ErrOwnershipConflict
	}
	var document []byte
	for _, artifact := range providerArtifacts.Artifacts {
		if artifact.Kind == "domain" {
			document = artifact.Data
			break
		}
	}
	config, err := parseDomain(string(document))
	if err != nil {
		return provider.ErrOwnershipConflict
	}
	sources, err := nativeBackupStateSources(config)
	if err != nil || len(sources) != len(state) {
		return provider.ErrOwnershipConflict
	}
	for index := range sources {
		if sources[index].Kind != state[index].Kind || sources[index].Name != state[index].Name ||
			sources[index].MediaType != state[index].MediaType || sources[index].SourceType != state[index].SourceType {
			return provider.ErrOwnershipConflict
		}
	}
	return nil
}
