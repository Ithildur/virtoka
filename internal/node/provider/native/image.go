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

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/node/provider"
	"github.com/Ithildur/virtoka/internal/node/transferfile"
	"github.com/Ithildur/virtoka/internal/nodeproto"
	"golang.org/x/sys/unix"
)

const maximumCatalogVirtualSize = domain.Bytes(16 << 40)

// ImportImage downloads, installs and verifies the immutable catalog copy.
func (driver *Driver) ImportImage(ctx context.Context, request nodeproto.ImageImportRequest) (nodeproto.ImageImportResult, error) {
	if request.Validate() != nil || request.Native == nil {
		return nodeproto.ImageImportResult{}, provider.ErrInvalidTarget
	}
	file, temporary, err := transferfile.Create(driver.transferRoot,
		string(request.Operation.OperationID)+".image.part")
	if err != nil {
		return nodeproto.ImageImportResult{}, fmt.Errorf("prepare image transfer spool: %w", err)
	}
	defer func() {
		_ = file.Close()
		_ = os.Remove(temporary)
	}()
	hash := sha256.New()
	written, err := driver.download(ctx, string(request.SourceURL), io.MultiWriter(file, hash), int64(request.MaximumBytes))
	if err != nil {
		return nodeproto.ImageImportResult{}, provider.ImageDownloadError(err)
	}
	actualDigest := "sha256:" + hex.EncodeToString(hash.Sum(nil))
	actualSize := domain.Bytes(written)
	if !request.AcceptsContent(actualDigest, actualSize) {
		return nodeproto.ImageImportResult{}, fmt.Errorf("%w: image bytes differ from expectation", provider.ErrContentInvalid)
	}
	if err := file.Sync(); err != nil {
		return nodeproto.ImageImportResult{}, fmt.Errorf("sync image transfer spool: %w", err)
	}
	facts, err := driver.inspect(ctx, temporary, request.Format, maximumCatalogVirtualSize)
	if err != nil || facts.Format != request.Format || facts.SizeBytes != actualSize {
		return nodeproto.ImageImportResult{}, fmt.Errorf("%w: image format validation failed", provider.ErrContentInvalid)
	}
	if _, err := driver.storage.Info(ctx, request.Native.Location, request.Native.ObjectPath); err == nil {
		return driver.verifyImportedImage(ctx, request)
	} else if !errors.Is(err, os.ErrNotExist) {
		return nodeproto.ImageImportResult{}, err
	}
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return nodeproto.ImageImportResult{}, err
	}
	if _, err := driver.storage.Install(ctx, request.Native.Location, request.Native.ObjectPath,
		file, uint64(facts.SizeBytes), true); err != nil {
		return nodeproto.ImageImportResult{}, err
	}
	result, err := driver.verifyImportedImage(ctx, request)
	if err == nil {
		return result, nil
	}
	if cleanupErr := driver.storage.Delete(request.Native.Location, request.Native.ObjectPath); cleanupErr != nil {
		return nodeproto.ImageImportResult{}, fmt.Errorf("catalog image cleanup is uncertain")
	}
	return nodeproto.ImageImportResult{}, err
}

// ReconcileImageImport is read-only. It never re-downloads content or creates
// a second object after a crash with an uncertain write result.
func (driver *Driver) ReconcileImageImport(ctx context.Context, request nodeproto.ImageImportRequest) (nodeproto.ImageImportResult, domain.OperationState, error) {
	if request.ValidateIntent() != nil || request.Native == nil {
		return nodeproto.ImageImportResult{}, domain.OperationStateFailed, provider.ErrInvalidTarget
	}
	if _, err := driver.storage.Info(ctx, request.Native.Location, request.Native.ObjectPath); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nodeproto.ImageImportResult{}, domain.OperationStateFailed, nil
		}
		return nodeproto.ImageImportResult{}, domain.OperationStateUncertain, err
	}
	result, err := driver.verifyImportedImage(ctx, request)
	if err != nil {
		return nodeproto.ImageImportResult{}, domain.OperationStateUncertain, err
	}
	return result, domain.OperationStateSucceeded, nil
}

func (driver *Driver) verifyImportedImage(ctx context.Context,
	request nodeproto.ImageImportRequest) (nodeproto.ImageImportResult, error) {
	path, err := driver.storage.Path(request.Native.Location, request.Native.ObjectPath)
	if err != nil {
		return nodeproto.ImageImportResult{}, err
	}
	digest, size, err := driver.digest(ctx, path)
	if err != nil || !request.AcceptsContent(digest, size) {
		return nodeproto.ImageImportResult{}, fmt.Errorf("%w: stored image differs from expectation", provider.ErrOwnershipConflict)
	}
	facts, err := driver.inspect(ctx, path, request.Format, maximumCatalogVirtualSize)
	if err != nil || facts.SizeBytes != size {
		return nodeproto.ImageImportResult{}, fmt.Errorf("%w: stored image format is invalid", provider.ErrOwnershipConflict)
	}
	readOnly, err := regularFileReadOnly(path)
	if err != nil || !readOnly {
		return nodeproto.ImageImportResult{}, fmt.Errorf("%w: catalog base image is writable", provider.ErrOwnershipConflict)
	}
	result := nodeproto.ImageImportResult{
		TransferID: request.TransferID, RevisionID: request.RevisionID, Storage: request.Storage,
		Ref:    domain.ImageCopyRef{Native: &domain.NativeImageCopyRef{ObjectPath: request.Native.ObjectPath}},
		Digest: digest, SizeBytes: size,
		Format: request.Format, ReadOnly: true,
	}
	if result.Validate() != nil {
		return nodeproto.ImageImportResult{}, fmt.Errorf("verified image result is invalid")
	}
	return result, nil
}

// StartImageDelete removes one exact verified catalog object. Missing content
// before the first write is drift, not an idempotent success guess.
func (driver *Driver) StartImageDelete(ctx context.Context, request nodeproto.ImageDeleteRequest) (nodeproto.ProviderTask, error) {
	if request.Validate() != nil || request.Native == nil {
		return nodeproto.ProviderTask{}, provider.ErrInvalidTarget
	}
	if err := driver.verifyDeleteObject(ctx, request); err != nil {
		return nodeproto.ProviderTask{}, err
	}
	if err := driver.storage.Delete(request.Native.Location, request.Native.ObjectPath); err != nil {
		return nodeproto.ProviderTask{}, err
	}
	return nodeproto.ProviderTask{Complete: true, Succeeded: true}, nil
}

// ReconcileImageDelete never repeats deletion. Absence is the only success
// fact. This synchronous unlink has no surviving worker after daemon restart;
// an unchanged object proves the deletion did not complete.
func (driver *Driver) ReconcileImageDelete(ctx context.Context, request nodeproto.ImageDeleteRequest) (nodeproto.ImageDeleteResult, domain.OperationState, error) {
	if request.Validate() != nil || request.Native == nil {
		return nodeproto.ImageDeleteResult{}, domain.OperationStateFailed, provider.ErrInvalidTarget
	}
	if _, err := driver.storage.Info(ctx, request.Native.Location, request.Native.ObjectPath); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nodeproto.ImageDeleteResult{CopyID: request.CopyID, Deleted: true},
				domain.OperationStateSucceeded, nil
		}
		return nodeproto.ImageDeleteResult{}, domain.OperationStateUncertain, err
	}
	if err := driver.verifyDeleteObject(ctx, request); err != nil {
		return nodeproto.ImageDeleteResult{}, domain.OperationStateUncertain, err
	}
	return nodeproto.ImageDeleteResult{}, domain.OperationStateFailed, nil
}

func (driver *Driver) verifyDeleteObject(ctx context.Context,
	request nodeproto.ImageDeleteRequest) error {
	path, err := driver.storage.Path(request.Native.Location, request.Native.ObjectPath)
	if err != nil {
		return err
	}
	digest, size, err := driver.digest(ctx, path)
	if err != nil || digest != request.Digest || size != request.SizeBytes {
		return provider.ErrOwnershipConflict
	}
	facts, err := driver.inspect(ctx, path, request.Format, maximumCatalogVirtualSize)
	if err != nil || facts.SizeBytes != size {
		return provider.ErrOwnershipConflict
	}
	readOnly, err := regularFileReadOnly(path)
	if err != nil || !readOnly {
		return provider.ErrOwnershipConflict
	}
	return nil
}

func regularFileReadOnly(path string) (bool, error) {
	file, info, err := openRegularNoFollow(path, unix.O_RDONLY)
	if err != nil {
		return false, err
	}
	defer file.Close()
	return info.Mode().Perm()&0o222 == 0, nil
}

func openRegularNoFollow(path string, flags int) (*os.File, os.FileInfo, error) {
	descriptor, err := unix.Open(path, flags|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0)
	if err != nil {
		return nil, nil, fmt.Errorf("open catalog image")
	}
	file := os.NewFile(uintptr(descriptor), filepath.Base(path))
	if file == nil {
		_ = unix.Close(descriptor)
		return nil, nil, fmt.Errorf("open catalog image")
	}
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		_ = file.Close()
		return nil, nil, fmt.Errorf("catalog image is not a regular file")
	}
	return file, info, nil
}
