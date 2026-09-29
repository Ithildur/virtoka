package pve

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
	"strconv"
	"strings"

	"github.com/Ithildur/virtoka/internal/contextio"
	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/node/provider"
	"github.com/Ithildur/virtoka/internal/node/transferfile"
	"github.com/Ithildur/virtoka/internal/nodeproto"
)

const maximumPVEImageVirtualSize = domain.Bytes(16 << 40)

// StartImageImport validates source bytes on the Node and asks PVE to create
// one QEMU template directly from the private spool. The accepted UPID is the
// only asynchronous task identity.
func (driver *Driver) StartImageImport(ctx context.Context, request nodeproto.ImageImportRequest) (nodeproto.ProviderTask, error) {
	if request.Validate() != nil || request.PVE == nil && request.PVEMedia == nil {
		return nodeproto.ProviderTask{}, provider.ErrInvalidTarget
	}
	if err := driver.requireWriteReady(ctx); err != nil {
		return nodeproto.ProviderTask{}, err
	}
	if request.PVE != nil {
		if err := driver.validateImageTarget(ctx, *request.PVE); err != nil {
			return nodeproto.ProviderTask{}, err
		}
	} else if err := driver.validateMediaImageTarget(ctx, *request.PVEMedia); err != nil {
		return nodeproto.ProviderTask{}, err
	}
	file, spool, err := transferfile.Create(driver.transferRoot, imageSpoolName(request))
	if err != nil {
		return nodeproto.ProviderTask{}, fmt.Errorf("prepare image transfer spool: %w", err)
	}
	submitted := false
	defer func() {
		_ = file.Close()
		if !submitted {
			_ = os.Remove(spool)
		}
	}()
	hash := sha256.New()
	written, err := driver.download(ctx, string(request.SourceURL), io.MultiWriter(file, hash), int64(request.MaximumBytes))
	if err != nil {
		return nodeproto.ProviderTask{}, provider.ImageDownloadError(err)
	}
	actualDigest := "sha256:" + hex.EncodeToString(hash.Sum(nil))
	actualSize := domain.Bytes(written)
	if !request.AcceptsContent(actualDigest, actualSize) {
		return nodeproto.ProviderTask{}, fmt.Errorf("%w: image bytes differ from expectation", provider.ErrContentInvalid)
	}
	if err := file.Sync(); err != nil {
		return nodeproto.ProviderTask{}, fmt.Errorf("sync image transfer spool: %w", err)
	}
	if err := file.Close(); err != nil {
		return nodeproto.ProviderTask{}, fmt.Errorf("close image transfer spool: %w", err)
	}
	facts, err := driver.inspect(ctx, spool, request.Format, maximumPVEImageVirtualSize)
	if err != nil || facts.Format != request.Format || facts.SizeBytes != actualSize {
		return nodeproto.ProviderTask{}, fmt.Errorf("%w: image format validation failed", provider.ErrContentInvalid)
	}
	var arguments []string
	if request.PVEMedia != nil {
		upload, err := stagePVEUpload(ctx, spool)
		if err != nil {
			return nodeproto.ProviderTask{}, err
		}
		arguments = []string{"create", "/nodes/" + driver.nodeName + "/storage/" + request.PVEMedia.Storage + "/upload",
			"--content", "iso", "--filename", request.PVEMedia.Filename, "--tmpfilename", upload, "--output-format", "json"}
	} else {
		marker, err := domain.SetPVEImageTags("", domain.PVEImageMarker{
			RevisionID: request.RevisionID, OperationID: request.Operation.OperationID,
		})
		if err != nil {
			return nodeproto.ProviderTask{}, provider.ErrInvalidTarget
		}
		arguments, err = pveImageCreateArguments(driver.nodeName, *request.PVE, spool, marker)
		if err != nil {
			return nodeproto.ProviderTask{}, provider.ErrInvalidTarget
		}
	}
	// The worker may start even if its response is lost. Keep the source for read-back.
	submitted = true
	raw, err := driver.submit(ctx, arguments)
	if err != nil {
		return nodeproto.ProviderTask{}, err
	}
	upid, err := decodeUPID(raw)
	if err != nil {
		return nodeproto.ProviderTask{}, err
	}
	return nodeproto.ProviderTask{Reference: upid}, nil
}

// PVE chmods and unlinks its upload source. Keep the private import evidence
// available for reconciliation until the Node has journaled the final result.
func stagePVEUpload(ctx context.Context, spool string) (string, error) {
	source, err := os.Open(spool)
	if err != nil {
		return "", err
	}
	defer source.Close()
	file, err := os.CreateTemp("/var/tmp", "pveupload-")
	if err != nil {
		return "", err
	}
	_, copyErr := contextio.Copy(ctx, file, source)
	if err := errors.Join(copyErr, file.Close()); err != nil {
		_ = os.Remove(file.Name())
		return "", err
	}
	return file.Name(), nil
}

func pveImageCreateArguments(node string, target nodeproto.PVEImageImportTarget,
	spool, marker string) ([]string, error) {
	cloudInitDisk, ok := pveCloudInitDisk(target.Architecture)
	if !ok || !validPVEName(node) || target.Firmware.Validate() != nil ||
		target.Architecture == "aarch64" && target.Firmware.Type != "uefi" ||
		!filepath.IsAbs(spool) || marker == "" || strings.ContainsAny(marker, "\x00\r\n") {
		return nil, provider.ErrInvalidTarget
	}
	firmware := "seabios"
	if target.Firmware.Type == "uefi" {
		firmware = "ovmf"
	}
	arguments := []string{
		"create", "/nodes/" + node + "/qemu",
		"--vmid", strconv.FormatUint(uint64(target.VMID), 10),
		"--name", target.Name,
		"--template", "1",
		"--arch", target.Architecture,
		"--bios", firmware,
		"--scsihw", "virtio-scsi-single",
		"--scsi0", target.Storage + ":0,import-from=" + spool,
		"--" + cloudInitDisk, newInitializationDisk(target.Storage),
		"--tags", marker,
	}
	if target.Architecture == "aarch64" {
		arguments = append(arguments, "--machine", "virt")
	}
	if target.Firmware.Type == "uefi" {
		efiDisk := target.Storage + ":1,efitype=4m"
		if target.Firmware.SecureBoot {
			efiDisk += ",pre-enrolled-keys=1"
		} else {
			efiDisk += ",pre-enrolled-keys=0"
		}
		arguments = append(arguments, "--efidisk0", efiDisk)
	}
	return append(arguments, "--output-format", "json"), nil
}

// FinalizeImageImport verifies the exact template. The Node workspace sweep
// removes its evidence spool only after the terminal journal result is durable.
func (driver *Driver) FinalizeImageImport(ctx context.Context, request nodeproto.ImageImportRequest) (nodeproto.ImageImportResult, error) {
	result, state, err := driver.reconcileImageImport(ctx, request)
	if err != nil || state != domain.OperationStateSucceeded {
		if err != nil {
			return nodeproto.ImageImportResult{}, err
		}
		return nodeproto.ImageImportResult{}, provider.ErrOwnershipConflict
	}
	return result, nil
}

// ReconcileImageImport is read-only against PVE. A surviving spool plus a
// missing VMID means provider acceptance is unknown and remains uncertain.
func (driver *Driver) ReconcileImageImport(ctx context.Context, request nodeproto.ImageImportRequest) (nodeproto.ImageImportResult, domain.OperationState, error) {
	return driver.reconcileImageImport(ctx, request)
}

// ReconcileFailedImageImport uses a terminal failed UPID as additional
// evidence. A surviving spool no longer makes a missing backend object
// uncertain once the exact accepted Provider task has failed.
func (driver *Driver) ReconcileFailedImageImport(ctx context.Context,
	request nodeproto.ImageImportRequest) (nodeproto.ImageImportResult, domain.OperationState, error) {
	result, state, err := driver.reconcileImageImport(ctx, request)
	if state == domain.OperationStateUncertain && err == nil {
		state = domain.OperationStateFailed
	}
	return result, state, err
}

func (driver *Driver) reconcileImageImport(ctx context.Context, request nodeproto.ImageImportRequest) (nodeproto.ImageImportResult, domain.OperationState, error) {
	if request.ValidateIntent() != nil || request.PVE == nil && request.PVEMedia == nil {
		return nodeproto.ImageImportResult{}, domain.OperationStateFailed, provider.ErrInvalidTarget
	}
	if request.PVEMedia != nil {
		return driver.reconcileMediaImageImport(ctx, request)
	}
	target := request.PVE
	raw, err := driver.get(ctx, "/cluster/resources", "--type", "vm")
	if err != nil {
		return nodeproto.ImageImportResult{}, domain.OperationStateUncertain, err
	}
	var resources []guestResource
	if decodeData(raw, &resources) != nil {
		return nodeproto.ImageImportResult{}, domain.OperationStateUncertain, fmt.Errorf("PVE guest inventory response is invalid")
	}
	found := false
	for _, resource := range resources {
		if uint32(resource.VMID) != target.VMID {
			continue
		}
		if found || resource.Type != string(domain.PVEGuestTypeQEMU) || resource.Node != driver.nodeName ||
			!bool(resource.Template) || resource.Name != target.Name {
			return nodeproto.ImageImportResult{}, domain.OperationStateUncertain, provider.ErrOwnershipConflict
		}
		found = true
	}
	if !found {
		if _, statErr := os.Lstat(driver.imageSpoolPath(request)); statErr == nil {
			return nodeproto.ImageImportResult{}, domain.OperationStateUncertain, nil
		} else if !os.IsNotExist(statErr) {
			return nodeproto.ImageImportResult{}, domain.OperationStateUncertain, statErr
		}
		return nodeproto.ImageImportResult{}, domain.OperationStateFailed, nil
	}
	digest, size, err := digestPVEBackupFile(ctx, driver.imageSpoolPath(request))
	if err != nil || !request.AcceptsContent(digest, size) {
		return nodeproto.ImageImportResult{}, domain.OperationStateUncertain, provider.ErrOwnershipConflict
	}
	base := "/nodes/" + driver.nodeName + "/qemu/" + strconv.FormatUint(uint64(target.VMID), 10)
	config, err := driver.readGuestConfig(ctx, base+"/config")
	if err != nil {
		return nodeproto.ImageImportResult{}, domain.OperationStateUncertain, err
	}
	marker, markerState := domain.ParsePVEImageTags(config.Tags)
	expected := domain.PVEImageMarker{RevisionID: request.RevisionID, OperationID: request.Operation.OperationID}
	template, templateOK := config.boolField("template")
	disk, diskOK := config.stringField("scsi0")
	if markerState != domain.MarkerStateValid || marker == nil || *marker != expected ||
		!templateOK || !template || !diskOK || !validImportedSystemDisk(disk, target.Storage) ||
		!validPVECloudInitDisk(config, target.Storage, target.Architecture) ||
		!validPVEImageFirmware(config, *target) {
		return nodeproto.ImageImportResult{}, domain.OperationStateUncertain, provider.ErrOwnershipConflict
	}
	cloudInitDisk, _ := pveCloudInitDisk(target.Architecture)
	for key := range config.Fields {
		if key != "scsi0" && key != cloudInitDisk && pveQEMUDiskPattern.MatchString(key) {
			return nodeproto.ImageImportResult{}, domain.OperationStateUncertain, provider.ErrOwnershipConflict
		}
	}
	result := nodeproto.ImageImportResult{
		TransferID: request.TransferID, RevisionID: request.RevisionID, Storage: request.Storage,
		Ref: domain.ImageCopyRef{PVE: &domain.PVEImageCopyRef{
			GuestType: domain.PVEGuestTypeQEMU, TemplateVMID: target.VMID, SystemDisk: "scsi0",
		}},
		Digest: digest, SizeBytes: size,
		Format: request.Format, ReadOnly: true,
	}
	if !result.Matches(request) {
		return nodeproto.ImageImportResult{}, domain.OperationStateUncertain, fmt.Errorf("verified PVE image result is invalid")
	}
	return result, domain.OperationStateSucceeded, nil
}

func validPVECloudInitDisk(config guestConfigView, storage, architecture string) bool {
	name, ok := pveCloudInitDisk(architecture)
	if !ok {
		return false
	}
	disk, exists := config.stringField(name)
	if !exists {
		return false
	}
	backend, _, _ := strings.Cut(disk, ",")
	backendStorage, _, found := strings.Cut(strings.TrimSpace(backend), ":")
	return found && backendStorage == storage && isInitializationDisk(disk)
}

func pveCloudInitDisk(architecture string) (string, bool) {
	switch architecture {
	case "x86_64", "aarch64":
		return initializationDisk, true
	default:
		return "", false
	}
}

func validPVEImageFirmware(config guestConfigView, target nodeproto.PVEImageImportTarget) bool {
	arch, archOK := config.stringField("arch")
	bios, biosOK := config.stringField("bios")
	expectedBIOS := "seabios"
	if target.Firmware.Type == "uefi" {
		expectedBIOS = "ovmf"
	}
	if !archOK || arch != target.Architecture || !biosOK || bios != expectedBIOS {
		return false
	}
	if target.Architecture == "aarch64" {
		machine, ok := config.stringField("machine")
		if !ok || machine != "virt" {
			return false
		}
	}
	efiDisk, validEFI := config.stringField("efidisk0")
	_, hasEFI := config.Fields["efidisk0"]
	if !validEFI {
		return false
	}
	if target.Firmware.Type != "uefi" {
		return !hasEFI
	}
	if !hasEFI {
		return false
	}
	parts := strings.Split(efiDisk, ",")
	if len(parts) < 2 || !strings.HasPrefix(strings.TrimSpace(parts[0]), target.Storage+":") {
		return false
	}
	fields, err := pveOptionFields(strings.Join(parts[1:], ","))
	if err != nil ||
		fields["efitype"] != "4m" {
		return false
	}
	keys := fields["pre-enrolled-keys"]
	return target.Firmware.SecureBoot && keys == "1" || !target.Firmware.SecureBoot && (keys == "" || keys == "0")
}

func (driver *Driver) validateImageTarget(ctx context.Context, target nodeproto.PVEImageImportTarget) error {
	raw, err := driver.get(ctx, "/nodes/"+driver.nodeName+"/storage")
	if err != nil {
		return err
	}
	var storages []storageStatus
	if decodeData(raw, &storages) != nil {
		return fmt.Errorf("PVE storage response is invalid")
	}
	storageReady := false
	for _, storage := range storages {
		if storage.Storage == target.Storage {
			storageReady = bool(storage.Active) && bool(storage.Enabled) &&
				containsPVEContent(storage.Content, "images")
			break
		}
	}
	if !storageReady {
		return provider.ErrInvalidTarget
	}
	raw, err = driver.get(ctx, "/cluster/resources", "--type", "vm")
	if err != nil {
		return err
	}
	var resources []guestResource
	if decodeData(raw, &resources) != nil {
		return fmt.Errorf("PVE guest inventory response is invalid")
	}
	for _, resource := range resources {
		if uint32(resource.VMID) == target.VMID {
			return provider.ErrOwnershipConflict
		}
	}
	return nil
}

func (driver *Driver) validateMediaImageTarget(ctx context.Context, target nodeproto.PVEMediaImportTarget) error {
	raw, err := driver.get(ctx, "/nodes/"+driver.nodeName+"/storage")
	if err != nil {
		return err
	}
	var storages []storageStatus
	if decodeData(raw, &storages) != nil {
		return fmt.Errorf("PVE storage response is invalid")
	}
	ready := false
	for _, storage := range storages {
		if storage.Storage == target.Storage {
			ready = bool(storage.Active) && bool(storage.Enabled) && containsPVEContent(storage.Content, "iso")
			break
		}
	}
	if !ready {
		return provider.ErrInvalidTarget
	}
	volumeID := target.Storage + ":iso/" + target.Filename
	found, _, err := driver.pveMediaContent(ctx, target.Storage, volumeID)
	if err != nil {
		return err
	}
	if found {
		return provider.ErrOwnershipConflict
	}
	return nil
}

func (driver *Driver) reconcileMediaImageImport(ctx context.Context, request nodeproto.ImageImportRequest) (nodeproto.ImageImportResult, domain.OperationState, error) {
	target := request.PVEMedia
	volumeID := target.Storage + ":iso/" + target.Filename
	found, size, err := driver.pveMediaContent(ctx, target.Storage, volumeID)
	if err != nil {
		return nodeproto.ImageImportResult{}, domain.OperationStateUncertain, err
	}
	if found {
		digest, sourceSize, digestErr := digestPVEBackupFile(ctx, driver.imageSpoolPath(request))
		if digestErr != nil || !request.AcceptsContent(digest, sourceSize) || size != sourceSize {
			return nodeproto.ImageImportResult{}, domain.OperationStateUncertain, provider.ErrOwnershipConflict
		}
		result := nodeproto.ImageImportResult{
			TransferID: request.TransferID, RevisionID: request.RevisionID, Storage: request.Storage,
			Ref:    domain.ImageCopyRef{PVEMedia: &domain.PVEMediaImageCopyRef{VolumeID: volumeID}},
			Digest: digest, SizeBytes: sourceSize,
			Format: request.Format, ReadOnly: true,
		}
		if !result.Matches(request) {
			return nodeproto.ImageImportResult{}, domain.OperationStateUncertain, fmt.Errorf("verified PVE media result is invalid")
		}
		return result, domain.OperationStateSucceeded, nil
	}
	if _, statErr := os.Lstat(driver.imageSpoolPath(request)); statErr == nil {
		return nodeproto.ImageImportResult{}, domain.OperationStateUncertain, nil
	} else if !os.IsNotExist(statErr) {
		return nodeproto.ImageImportResult{}, domain.OperationStateUncertain, statErr
	}
	return nodeproto.ImageImportResult{}, domain.OperationStateFailed, nil
}

func (driver *Driver) pveMediaContent(ctx context.Context, storage, volumeID string) (bool, domain.Bytes, error) {
	raw, err := driver.get(ctx, "/nodes/"+driver.nodeName+"/storage/"+storage+"/content")
	if err != nil {
		return false, 0, err
	}
	var contents []struct {
		VolumeID string `json:"volid"`
		Content  string `json:"content"`
		Size     uint64 `json:"size"`
	}
	if decodeData(raw, &contents) != nil || len(contents) > 1_000_000 {
		return false, 0, fmt.Errorf("PVE storage content response is invalid")
	}
	found := false
	var size domain.Bytes
	for _, content := range contents {
		if content.VolumeID != volumeID {
			continue
		}
		if found || content.Content != "iso" || content.Size == 0 {
			return false, 0, provider.ErrOwnershipConflict
		}
		found, size = true, domain.Bytes(content.Size)
	}
	return found, size, nil
}

func validImportedSystemDisk(value, storage string) bool {
	backend := strings.TrimSpace(strings.SplitN(value, ",", 2)[0])
	return strings.HasPrefix(backend, storage+":") && backend != storage+":0" &&
		len(backend) <= 512 && !strings.ContainsAny(backend, "\x00\r\n") && !strings.Contains(backend, "..")
}

func containsPVEContent(raw, expected string) bool {
	for _, value := range strings.FieldsFunc(raw, func(character rune) bool {
		return character == ',' || character == ';' || character == ' '
	}) {
		if value == expected {
			return true
		}
	}
	return false
}

func imageSpoolName(request nodeproto.ImageImportRequest) string {
	if request.PVEMedia != nil {
		return request.PVEMedia.Filename
	}
	return string(request.Operation.OperationID) + ".image.part"
}

func (driver *Driver) imageSpoolPath(request nodeproto.ImageImportRequest) string {
	return filepath.Join(driver.transferRoot, imageSpoolName(request))
}

// StartImageDelete removes a verified catalog ISO or QEMU template.
func (driver *Driver) StartImageDelete(ctx context.Context, request nodeproto.ImageDeleteRequest) (nodeproto.ProviderTask, error) {
	if request.Validate() != nil || request.PVE == nil && request.PVEMedia == nil {
		return nodeproto.ProviderTask{}, provider.ErrInvalidTarget
	}
	if err := driver.requireWriteReady(ctx); err != nil {
		return nodeproto.ProviderTask{}, err
	}
	found, err := driver.verifyImageDeleteTarget(ctx, request)
	if err != nil {
		return nodeproto.ProviderTask{}, err
	}
	if !found {
		return nodeproto.ProviderTask{}, provider.ErrConfigChanged
	}
	if request.PVEMedia != nil {
		// PVE's local find_handler takes the full volume ID as the content path suffix.
		raw, err := driver.submit(ctx, []string{"delete", "/nodes/" + driver.nodeName + "/storage/" +
			request.PVEMedia.Storage + "/content/" + request.PVEMedia.VolumeID,
			"--output-format", "json"})
		if err != nil {
			return nodeproto.ProviderTask{}, err
		}
		if bytes.Equal(bytes.TrimSpace(unwrapData(raw)), []byte("null")) {
			return nodeproto.ProviderTask{Complete: true, Succeeded: true}, nil
		}
		upid, err := decodeUPID(raw)
		if err != nil {
			return nodeproto.ProviderTask{}, err
		}
		return nodeproto.ProviderTask{Reference: upid}, nil
	}
	vmid := strconv.FormatUint(uint64(request.PVE.Ref.TemplateVMID), 10)
	raw, err := driver.submit(ctx, []string{
		"delete", "/nodes/" + driver.nodeName + "/qemu/" + vmid,
		"--purge", "1", "--destroy-unreferenced-disks", "1",
		"--output-format", "json",
	})
	if err != nil {
		return nodeproto.ProviderTask{}, err
	}
	upid, err := decodeUPID(raw)
	if err != nil {
		return nodeproto.ProviderTask{}, err
	}
	return nodeproto.ProviderTask{Reference: upid}, nil
}

func (driver *Driver) ReconcileImageDelete(ctx context.Context, request nodeproto.ImageDeleteRequest) (nodeproto.ImageDeleteResult, domain.OperationState, error) {
	if request.Validate() != nil || request.PVE == nil && request.PVEMedia == nil {
		return nodeproto.ImageDeleteResult{}, domain.OperationStateFailed, provider.ErrInvalidTarget
	}
	found, err := driver.verifyImageDeleteTarget(ctx, request)
	if err != nil {
		return nodeproto.ImageDeleteResult{}, domain.OperationStateUncertain, err
	}
	if found {
		return nodeproto.ImageDeleteResult{}, domain.OperationStateUncertain, nil
	}
	return nodeproto.ImageDeleteResult{CopyID: request.CopyID, Deleted: true}, domain.OperationStateSucceeded, nil
}

func (driver *Driver) verifyImageDeleteTarget(ctx context.Context, request nodeproto.ImageDeleteRequest) (bool, error) {
	if request.PVEMedia != nil {
		found, size, err := driver.pveMediaContent(ctx, request.PVEMedia.Storage, request.PVEMedia.VolumeID)
		if err != nil {
			return false, err
		}
		if found && size != request.SizeBytes {
			return false, provider.ErrOwnershipConflict
		}
		return found, nil
	}
	target := request.PVE
	raw, err := driver.get(ctx, "/cluster/resources", "--type", "vm")
	if err != nil {
		return false, err
	}
	var resources []guestResource
	if decodeData(raw, &resources) != nil {
		return false, fmt.Errorf("PVE guest inventory response is invalid")
	}
	found := false
	for _, resource := range resources {
		if uint32(resource.VMID) != target.Ref.TemplateVMID {
			continue
		}
		if found || resource.Type != string(domain.PVEGuestTypeQEMU) || resource.Node != driver.nodeName ||
			!bool(resource.Template) {
			return false, provider.ErrOwnershipConflict
		}
		found = true
	}
	if !found {
		return false, nil
	}
	base := "/nodes/" + driver.nodeName + "/qemu/" + strconv.FormatUint(uint64(target.Ref.TemplateVMID), 10)
	config, err := driver.readGuestConfig(ctx, base+"/config")
	if err != nil {
		return false, err
	}
	marker, state := domain.ParsePVEImageTags(config.Tags)
	expected := domain.PVEImageMarker{RevisionID: request.RevisionID, OperationID: target.CreatedByOperationID}
	template, templateOK := config.boolField("template")
	disk, diskOK := config.stringField(target.Ref.SystemDisk)
	if state != domain.MarkerStateValid || marker == nil || *marker != expected || !templateOK || !template ||
		!diskOK || !validImportedSystemDisk(disk, target.Storage) {
		return false, provider.ErrOwnershipConflict
	}
	return true, nil
}
