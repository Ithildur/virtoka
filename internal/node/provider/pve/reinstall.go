package pve

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/node/provider"
	"github.com/Ithildur/virtoka/internal/nodeproto"
)

const (
	pveReinstallStateVersion     = 2
	pveReinstallDeleteTaskPrefix = "pve-local:reinstall-delete:"
)

var pveReinstallDeleteTaskPattern = regexp.MustCompile(`^pve-local:reinstall-delete:[A-Za-z0-9_-]{1,160}$`)

type pveReinstallDiskState struct {
	Device   string   `json:"device"`
	ObjectID string   `json:"object_id"`
	Options  []string `json:"options,omitempty"`
}

type pveReinstallState struct {
	Version       int                           `json:"version"`
	OperationID   domain.OperationID            `json:"operation_id"`
	VMID          uint32                        `json:"vmid"`
	TargetDigest  string                        `json:"target_digest"`
	SourceObject  string                        `json:"source_object"`
	System        pveReinstallDiskState         `json:"system"`
	Data          []pveReinstallDiskState       `json:"data,omitempty"`
	EFIObjectID   string                        `json:"efi_object_id,omitempty"`
	BootOrder     string                        `json:"boot_order,omitempty"`
	SourceDeleted bool                          `json:"source_deleted,omitempty"`
	Replacement   *nodeproto.PVEProvisionResult `json:"replacement,omitempty"`
}

// PrepareReinstall captures the disks and explicit boot order before any
// destructive Provider write. The Node persists this state across task retries.
func (driver *Driver) PrepareReinstall(ctx context.Context,
	request nodeproto.ServerReinstallRequest) (bool, error) {
	if request.Validate() != nil || request.PVE == nil {
		return false, provider.ErrInvalidTarget
	}
	if err := driver.requireWriteReady(ctx); err != nil {
		return false, err
	}
	if state, err := driver.loadReinstallState(request); err == nil {
		if err := state.matches(request); err != nil {
			return false, err
		}
		return driver.reinstallNeedsStop(ctx, request.PVE.Target)
	} else if !errors.Is(err, os.ErrNotExist) {
		return false, err
	}
	state, err := driver.captureReinstallState(ctx, request)
	if err != nil {
		return false, err
	}
	if err := driver.saveReinstallState(state); err != nil {
		return false, err
	}
	return driver.reinstallNeedsStop(ctx, request.PVE.Target)
}

// StartReinstallDelete removes the old system and firmware Volumes before any
// replacement allocation. Data Volumes are included only for an explicit
// format-all request.
func (driver *Driver) StartReinstallDelete(ctx context.Context,
	request nodeproto.ServerReinstallRequest) (nodeproto.ProviderTask, error) {
	if request.Validate() != nil || request.PVE == nil {
		return nodeproto.ProviderTask{}, provider.ErrInvalidTarget
	}
	if err := driver.requireWriteReady(ctx); err != nil {
		return nodeproto.ProviderTask{}, err
	}
	if err := driver.requireIsolation(ctx, request.PVE.Target.PVE.GuestType); err != nil {
		return nodeproto.ProviderTask{}, err
	}
	state, err := driver.loadReinstallState(request)
	if err != nil || state.matches(request) != nil {
		return nodeproto.ProviderTask{}, provider.ErrConfigChanged
	}
	base, config, err := driver.runtimeGuest(ctx, request.PVE.Target,
		request.CurrentGeneration, true)
	if err != nil {
		return nodeproto.ProviderTask{}, err
	}
	if pending, err := driver.hasPendingConfiguration(ctx, base+"/pending"); err != nil {
		return nodeproto.ProviderTask{}, err
	} else if pending {
		return nodeproto.ProviderTask{}, provider.ErrProviderBusy
	}
	if transitioning, err := driver.inHATransition(ctx, domain.PVEGuestTypeQEMU,
		request.PVE.Target.PVE.VMID); err != nil {
		return nodeproto.ProviderTask{}, err
	} else if transitioning {
		return nodeproto.ProviderTask{}, provider.ErrProviderBusy
	}
	sourceObject, err := driver.reinstallSourceObject(ctx, request)
	if err != nil {
		return nodeproto.ProviderTask{}, err
	}
	if sourceObject != state.SourceObject {
		return nodeproto.ProviderTask{}, provider.ErrConfigChanged
	}
	if state.SourceDeleted {
		if err := driver.verifyReinstallSourceDeleted(ctx, state, config, request); err != nil {
			return nodeproto.ProviderTask{}, err
		}
		return pveReinstallDeleteTask(request.Operation.OperationID), nil
	}
	if err := driver.deleteReinstallSource(ctx, base, config, state, request); err != nil {
		return nodeproto.ProviderTask{}, err
	}
	state.SourceDeleted = true
	if err := driver.saveReinstallState(state); err != nil {
		return nodeproto.ProviderTask{}, err
	}
	return pveReinstallDeleteTask(request.Operation.OperationID), nil
}

// StartReinstall submits one async PVE config update that imports a fresh
// system disk and, when selected, allocates replacement data disks. The QEMU
// guest object and VMID are never deleted.
func (driver *Driver) StartReinstall(ctx context.Context,
	request nodeproto.ServerReinstallRequest) (nodeproto.ProviderTask, error) {
	if request.Validate() != nil || request.PVE == nil {
		return nodeproto.ProviderTask{}, provider.ErrInvalidTarget
	}
	if err := driver.requireWriteReady(ctx); err != nil {
		return nodeproto.ProviderTask{}, err
	}
	state, err := driver.loadReinstallState(request)
	if err != nil || state.matches(request) != nil {
		return nodeproto.ProviderTask{}, provider.ErrConfigChanged
	}
	if !state.SourceDeleted {
		return nodeproto.ProviderTask{}, provider.ErrConfigChanged
	}
	base, config, err := driver.runtimeGuest(ctx, request.PVE.Target,
		request.CurrentGeneration, true)
	if err != nil {
		return nodeproto.ProviderTask{}, err
	}
	if err := driver.verifyReinstallSourceDeleted(ctx, state, config, request); err != nil {
		return nodeproto.ProviderTask{}, err
	}
	if pending, err := driver.hasPendingConfiguration(ctx, base+"/pending"); err != nil {
		return nodeproto.ProviderTask{}, err
	} else if pending {
		return nodeproto.ProviderTask{}, provider.ErrProviderBusy
	}
	if transitioning, err := driver.inHATransition(ctx, domain.PVEGuestTypeQEMU,
		request.PVE.Target.PVE.VMID); err != nil {
		return nodeproto.ProviderTask{}, err
	} else if transitioning {
		return nodeproto.ProviderTask{}, provider.ErrProviderBusy
	}
	sourceObject, err := driver.reinstallSourceObject(ctx, request)
	if err != nil {
		return nodeproto.ProviderTask{}, err
	}
	if sourceObject != state.SourceObject {
		return nodeproto.ProviderTask{}, provider.ErrConfigChanged
	}
	arguments := []string{"create", base + "/config",
		"--" + state.System.Device, pveReinstallImportValue(request.PVE.SystemDisk.Storage,
			state.SourceObject, state.System.Options)}
	if request.FormatAllDisks {
		for index, disk := range request.PVE.DataDisks {
			arguments = append(arguments, "--"+state.Data[index].Device,
				pveReinstallEmptyDiskValue(disk.Storage, disk.SizeBytes, state.Data[index].Options))
		}
	}
	arguments = append(arguments, "--bios", map[string]string{"bios": "seabios", "uefi": "ovmf"}[request.PVE.OS.Firmware.Type])
	if request.PVE.OS.Firmware.Type == "uefi" {
		efi := request.PVE.SystemDisk.Storage + ":1,efitype=4m,pre-enrolled-keys=" +
			strconv.Itoa(boolNumber(request.PVE.OS.Firmware.SecureBoot))
		arguments = append(arguments, "--efidisk0", efi)
	}
	arguments = append(arguments, "--digest", config.Digest, "--output-format", "json")
	raw, err := driver.submit(ctx, arguments)
	if err != nil {
		return nodeproto.ProviderTask{}, fmt.Errorf("PVE reinstall acceptance is uncertain")
	}
	upid, err := decodeUPID(raw)
	if err != nil {
		return nodeproto.ProviderTask{}, err
	}
	return nodeproto.ProviderTask{Reference: upid}, nil
}

// FinalizeReinstall grows the replacement system disk to its platform
// capacity, applies cloud-init/network identity, and verifies the final layout.
func (driver *Driver) FinalizeReinstall(ctx context.Context,
	request nodeproto.ServerReinstallRequest) (nodeproto.PVEProvisionResult, error) {
	if request.Validate() != nil || request.PVE == nil {
		return nodeproto.PVEProvisionResult{}, provider.ErrInvalidTarget
	}
	if err := driver.requireWriteReady(ctx); err != nil {
		return nodeproto.PVEProvisionResult{}, err
	}
	state, err := driver.loadReinstallState(request)
	if err != nil || state.matches(request) != nil {
		return nodeproto.PVEProvisionResult{}, provider.ErrConfigChanged
	}
	if !state.SourceDeleted {
		return nodeproto.PVEProvisionResult{}, provider.ErrConfigChanged
	}
	if state.Replacement != nil {
		return *state.Replacement, nil
	}
	base := pveReinstallBase(driver.nodeName, request.PVE.Target.PVE.VMID)
	config, err := driver.readGuestConfig(ctx, base+"/config")
	if err != nil {
		return nodeproto.PVEProvisionResult{}, err
	}
	if lock, err := config.configLock(); err != nil {
		return nodeproto.PVEProvisionResult{}, err
	} else if lock != "" {
		return nodeproto.PVEProvisionResult{}, provider.ErrProviderBusy
	}
	if pending, err := driver.hasPendingConfiguration(ctx, base+"/pending"); err != nil {
		return nodeproto.PVEProvisionResult{}, err
	} else if pending {
		return nodeproto.PVEProvisionResult{}, provider.ErrProviderBusy
	}
	result, err := state.replacementResult(config, request)
	if err != nil {
		return nodeproto.PVEProvisionResult{}, err
	}
	currentSize, err := config.diskSize(state.System.Device)
	if err != nil || currentSize > request.PVE.SystemDisk.SizeBytes {
		return nodeproto.PVEProvisionResult{}, provider.ErrConfigChanged
	}
	if currentSize < request.PVE.SystemDisk.SizeBytes {
		if _, err := driver.run(ctx, []string{"set", base + "/resize", "--disk", state.System.Device,
			"--size", strconv.FormatUint(uint64(request.PVE.SystemDisk.SizeBytes)/(1<<20), 10) + "M",
			"--digest", config.Digest, "--output-format", "json"}, nil); err != nil {
			return nodeproto.PVEProvisionResult{}, fmt.Errorf("PVE reinstall system resize is uncertain")
		}
		config, err = driver.readGuestConfig(ctx, base+"/config")
		if err != nil {
			return nodeproto.PVEProvisionResult{}, err
		}
		if size, sizeErr := config.diskSize(state.System.Device); sizeErr != nil || size != request.PVE.SystemDisk.SizeBytes {
			return nodeproto.PVEProvisionResult{}, provider.ErrConfigChanged
		}
	}
	if err := driver.ensurePVEIsolation(ctx, base, request.PVE.NICs); err != nil {
		return nodeproto.PVEProvisionResult{}, err
	}
	config, err = driver.applyReinstallConfig(ctx, base, config, request, state.BootOrder)
	if err != nil {
		return nodeproto.PVEProvisionResult{}, err
	}
	if !pveReinstallFirmwareMatches(config, request.PVE.OS, request.PVE.SystemDisk.Storage) ||
		!pveReinstallNICsMatch(config, request.PVE.NICs) {
		return nodeproto.PVEProvisionResult{}, provider.ErrConfigChanged
	}
	verified, err := driver.readGuestConfig(ctx, base+"/config")
	if err != nil {
		return nodeproto.PVEProvisionResult{}, err
	}
	if state.BootOrder != "" && pveReinstallBootOrder(verified) != state.BootOrder {
		return nodeproto.PVEProvisionResult{}, fmt.Errorf("%w: PVE reinstall boot order differs", provider.ErrConfigChanged)
	}
	result, err = state.replacementResult(verified, request)
	if err != nil {
		return nodeproto.PVEProvisionResult{}, err
	}
	if request.PVE.Start {
		// Startup reconciliation uses the verified disk result without rewriting the seed.
		state.Replacement = &result
		if err := driver.saveReinstallState(state); err != nil {
			return nodeproto.PVEProvisionResult{}, err
		}
	}
	return result, nil
}

// ReconcileReinstall determines a lost import response from the exact disk
// identities captured before the write. It never replays the import itself.
func (driver *Driver) ReconcileReinstall(ctx context.Context,
	request nodeproto.ServerReinstallRequest) (nodeproto.PVEProvisionResult, domain.OperationState, error) {
	if request.Validate() != nil || request.PVE == nil {
		return nodeproto.PVEProvisionResult{}, domain.OperationStateUncertain, provider.ErrInvalidTarget
	}
	state, err := driver.loadReinstallState(request)
	if err != nil || state.matches(request) != nil {
		return nodeproto.PVEProvisionResult{}, domain.OperationStateUncertain, err
	}
	if state.Replacement != nil {
		return *state.Replacement, domain.OperationStateSucceeded, nil
	}
	base := pveReinstallBase(driver.nodeName, request.PVE.Target.PVE.VMID)
	config, err := driver.readGuestConfig(ctx, base+"/config")
	if err != nil {
		return nodeproto.PVEProvisionResult{}, domain.OperationStateUncertain, err
	}
	objectID, err := config.diskBackendID(state.System.Device)
	if !state.SourceDeleted {
		if err != nil {
			return nodeproto.PVEProvisionResult{}, domain.OperationStateUncertain, nil
		}
		if objectID != state.System.ObjectID || state.anyAncillaryDiskChanged(config, request) {
			return nodeproto.PVEProvisionResult{}, domain.OperationStateUncertain, nil
		}
		if lock, lockErr := config.configLock(); lockErr != nil || lock != "" {
			return nodeproto.PVEProvisionResult{}, domain.OperationStateUncertain, lockErr
		}
		return nodeproto.PVEProvisionResult{}, domain.OperationStateFailed, nil
	}
	if err != nil || objectID == "" {
		return nodeproto.PVEProvisionResult{}, domain.OperationStateUncertain, nil
	}
	result, err := driver.FinalizeReinstall(ctx, request)
	if err != nil {
		return nodeproto.PVEProvisionResult{}, domain.OperationStateUncertain, err
	}
	return result, domain.OperationStateSucceeded, nil
}

// ForgetReinstall removes Node-local pre-write facts only after the operation
// result itself is durable in the Node journal.
func (driver *Driver) ForgetReinstall(request nodeproto.ServerReinstallRequest) error {
	if request.PVE == nil || request.Operation.OperationID == "" {
		return provider.ErrInvalidTarget
	}
	err := os.Remove(driver.reinstallStatePath(request.Operation.OperationID))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

func (driver *Driver) captureReinstallState(ctx context.Context,
	request nodeproto.ServerReinstallRequest) (pveReinstallState, error) {
	base := pveReinstallBase(driver.nodeName, request.PVE.Target.PVE.VMID)
	config, err := driver.readGuestConfig(ctx, base+"/config")
	if err != nil {
		return pveReinstallState{}, err
	}
	if lock, err := config.configLock(); err != nil {
		return pveReinstallState{}, err
	} else if lock != "" {
		return pveReinstallState{}, provider.ErrProviderBusy
	}
	if pending, err := driver.hasPendingConfiguration(ctx, base+"/pending"); err != nil {
		return pveReinstallState{}, err
	} else if pending {
		return pveReinstallState{}, provider.ErrProviderBusy
	}
	if _, exists := config.Fields["cicustom"]; exists {
		return pveReinstallState{}, provider.ErrConfigChanged
	}
	if architecture, ok := config.qemuArchitecture(); !ok || architecture != request.PVE.OS.Architecture {
		return pveReinstallState{}, provider.ErrConfigChanged
	}
	if _, ok := driver.initializationRunner(config); !ok {
		return pveReinstallState{}, provider.ErrCapabilityMissing
	}
	if !pveReinstallDevicesMatch(config, request.PVE.NICs) {
		return pveReinstallState{}, provider.ErrConfigChanged
	}
	sourceObject, err := driver.reinstallSourceObject(ctx, request)
	if err != nil {
		return pveReinstallState{}, err
	}
	system, err := pveReinstallDiskFromConfig(config, request.PVE.SystemDisk.ObjectID)
	if err != nil || system.Device == "" {
		return pveReinstallState{}, provider.ErrConfigChanged
	}
	if size, sizeErr := config.diskSize(system.Device); sizeErr != nil || size != request.PVE.SystemDisk.SizeBytes {
		return pveReinstallState{}, provider.ErrConfigChanged
	}
	data := make([]pveReinstallDiskState, len(request.PVE.DataDisks))
	for index, disk := range request.PVE.DataDisks {
		data[index], err = pveReinstallDiskFromConfig(config, disk.ObjectID)
		if err != nil || data[index].Device == "" {
			return pveReinstallState{}, provider.ErrConfigChanged
		}
		if size, sizeErr := config.diskSize(data[index].Device); sizeErr != nil || size != disk.SizeBytes {
			return pveReinstallState{}, provider.ErrConfigChanged
		}
	}
	if !pveReinstallExactDiskSet(config, system, data) {
		return pveReinstallState{}, provider.ErrConfigChanged
	}
	efiObject := ""
	if raw, exists := config.Fields["efidisk0"]; exists {
		var value string
		if json.Unmarshal(raw, &value) != nil {
			return pveReinstallState{}, provider.ErrConfigChanged
		}
		efiObject, _, err = pveReinstallDiskParts(value)
		if err != nil {
			return pveReinstallState{}, provider.ErrConfigChanged
		}
	}
	return pveReinstallState{Version: pveReinstallStateVersion,
		OperationID: request.Operation.OperationID, VMID: request.PVE.Target.PVE.VMID,
		TargetDigest: config.Digest, SourceObject: sourceObject,
		System: system, Data: data, EFIObjectID: efiObject,
		BootOrder: pveReinstallBootOrder(config)}, nil
}

func (driver *Driver) reinstallSourceObject(ctx context.Context,
	request nodeproto.ServerReinstallRequest) (string, error) {
	raw, err := driver.get(ctx, "/cluster/resources", "--type", "vm")
	if err != nil {
		return "", err
	}
	var resources []guestResource
	if decodeData(raw, &resources) != nil {
		return "", fmt.Errorf("PVE guest inventory response is invalid")
	}
	found := false
	for _, resource := range resources {
		if uint32(resource.VMID) == request.PVE.Source.VMID && resource.Type == "qemu" &&
			resource.Node == driver.nodeName && bool(resource.Template) {
			found = true
		}
	}
	if !found {
		return "", provider.ErrSourceUnavailable
	}
	config, err := driver.readGuestConfig(ctx, "/nodes/"+driver.nodeName+"/qemu/"+
		strconv.FormatUint(uint64(request.PVE.Source.VMID), 10)+"/config")
	if err != nil {
		return "", err
	}
	objectID, err := config.diskBackendID(request.PVE.Source.SystemDisk)
	if err != nil || !pveManagedVolumePattern.MatchString(objectID) || strings.Contains(objectID, "..") {
		return "", provider.ErrSourceUnavailable
	}
	return objectID, nil
}

func (driver *Driver) reinstallNeedsStop(ctx context.Context, target nodeproto.ServerTarget) (bool, error) {
	base := pveReinstallBase(driver.nodeName, target.PVE.VMID)
	raw, err := driver.get(ctx, base+"/status/current")
	if err != nil {
		return false, err
	}
	var status struct {
		Status string `json:"status"`
	}
	if decodeData(raw, &status) != nil {
		return false, fmt.Errorf("PVE guest status is invalid")
	}
	switch status.Status {
	case "stopped":
		return false, nil
	case "running", "paused":
		return true, nil
	default:
		return false, provider.ErrProviderBusy
	}
}

func (state pveReinstallState) matches(request nodeproto.ServerReinstallRequest) error {
	if state.Version != pveReinstallStateVersion || state.OperationID != request.Operation.OperationID ||
		request.PVE == nil || state.VMID != request.PVE.Target.PVE.VMID ||
		state.System.ObjectID != request.PVE.SystemDisk.ObjectID ||
		!pveQEMUDiskPattern.MatchString(state.System.Device) ||
		!pveManagedVolumePattern.MatchString(state.SourceObject) ||
		len(state.Data) != len(request.PVE.DataDisks) {
		return provider.ErrConfigChanged
	}
	for index, disk := range state.Data {
		if disk.ObjectID != request.PVE.DataDisks[index].ObjectID || !pveQEMUDiskPattern.MatchString(disk.Device) {
			return provider.ErrConfigChanged
		}
	}
	return nil
}

func (state pveReinstallState) hasOriginalDisks(config guestConfigView,
	request nodeproto.ServerReinstallRequest) bool {
	objectID, err := config.diskBackendID(state.System.Device)
	if err != nil || objectID != state.System.ObjectID {
		return false
	}
	for index, disk := range state.Data {
		objectID, err = config.diskBackendID(disk.Device)
		if err != nil || objectID != request.PVE.DataDisks[index].ObjectID {
			return false
		}
	}
	return true
}

func (driver *Driver) deleteReinstallSource(ctx context.Context, base string, config guestConfigView,
	state pveReinstallState, request nodeproto.ServerReinstallRequest) error {
	if !pveReinstallDevicesMatch(config, request.PVE.NICs) ||
		config.Digest == state.TargetDigest && !state.hasOriginalDisks(config, request) {
		return provider.ErrConfigChanged
	}
	if err := state.verifySourceLayout(config, request, true); err != nil {
		return err
	}
	deletes := make([]string, 0, len(state.Data)+2)
	for _, disk := range state.deletedDisks(request) {
		objectID, exists, err := pveReinstallObjectAt(config, disk.Device)
		if err != nil || exists && objectID != disk.ObjectID {
			return provider.ErrConfigChanged
		}
		if exists {
			deletes = append(deletes, disk.Device)
		}
	}
	if state.EFIObjectID != "" {
		objectID, exists, err := pveReinstallObjectAt(config, "efidisk0")
		if err != nil || exists && objectID != state.EFIObjectID {
			return provider.ErrConfigChanged
		}
		if exists {
			deletes = append(deletes, "efidisk0")
		}
	}
	if len(deletes) != 0 {
		if _, err := driver.run(ctx, []string{"set", base + "/config", "--delete", strings.Join(deletes, ","),
			"--digest", config.Digest, "--output-format", "json"}, nil); err != nil {
			return fmt.Errorf("PVE reinstall source detach is uncertain")
		}
	}
	if err := driver.deleteReplacedPVEVolumes(ctx, base, state.deletedObjectIDs(request)); err != nil {
		return err
	}
	verified, err := driver.readGuestConfig(ctx, base+"/config")
	if err != nil {
		return err
	}
	return driver.verifyReinstallSourceDeleted(ctx, state, verified, request)
}

func (driver *Driver) verifyReinstallSourceDeleted(ctx context.Context, state pveReinstallState,
	config guestConfigView, request nodeproto.ServerReinstallRequest) error {
	if !pveReinstallDevicesMatch(config, request.PVE.NICs) {
		return provider.ErrConfigChanged
	}
	if err := state.verifySourceLayout(config, request, false); err != nil {
		return err
	}
	for _, objectID := range state.deletedObjectIDs(request) {
		storage, _, ok := strings.Cut(objectID, ":")
		if !ok {
			return provider.ErrConfigChanged
		}
		present, err := driver.pveStorageVolumeExists(ctx, storage, objectID)
		if err != nil {
			return err
		}
		if present {
			return fmt.Errorf("PVE reinstall source Volume still exists")
		}
	}
	return nil
}

func (state pveReinstallState) verifySourceLayout(config guestConfigView,
	request nodeproto.ServerReinstallRequest, deleting bool) error {
	known := make(map[string]struct{}, len(state.Data)+1)
	known[state.System.Device] = struct{}{}
	for _, disk := range state.Data {
		known[disk.Device] = struct{}{}
	}
	actual, ok := pveReinstallDiskDevices(config)
	if !ok {
		return provider.ErrConfigChanged
	}
	for device := range actual {
		if _, exists := known[device]; !exists {
			return provider.ErrConfigChanged
		}
	}
	selected := make(map[string]pveReinstallDiskState, len(state.Data)+1)
	for _, disk := range state.deletedDisks(request) {
		selected[disk.Device] = disk
	}
	for _, disk := range append([]pveReinstallDiskState{state.System}, state.Data...) {
		objectID, exists, err := pveReinstallObjectAt(config, disk.Device)
		if err != nil {
			return provider.ErrConfigChanged
		}
		_, deleteDisk := selected[disk.Device]
		if deleteDisk {
			if (!deleting && exists) || (exists && objectID != disk.ObjectID) {
				return provider.ErrConfigChanged
			}
			continue
		}
		if !exists || objectID != disk.ObjectID {
			return provider.ErrConfigChanged
		}
	}
	for index, disk := range state.Data {
		if request.FormatAllDisks {
			continue
		}
		if size, err := config.diskSize(disk.Device); err != nil || size != request.PVE.DataDisks[index].SizeBytes {
			return provider.ErrConfigChanged
		}
	}
	efiObject, efiExists, err := pveReinstallObjectAt(config, "efidisk0")
	if err != nil || (efiExists && efiObject != state.EFIObjectID) || (!deleting && efiExists) {
		return provider.ErrConfigChanged
	}
	if state.EFIObjectID == "" && efiExists {
		return provider.ErrConfigChanged
	}
	return nil
}

func (state pveReinstallState) deletedDisks(request nodeproto.ServerReinstallRequest) []pveReinstallDiskState {
	disks := []pveReinstallDiskState{state.System}
	if request.FormatAllDisks {
		disks = append(disks, state.Data...)
	}
	return disks
}

func (state pveReinstallState) deletedObjectIDs(request nodeproto.ServerReinstallRequest) []string {
	disks := state.deletedDisks(request)
	objects := make([]string, 0, len(disks)+1)
	for _, disk := range disks {
		objects = append(objects, disk.ObjectID)
	}
	if state.EFIObjectID != "" {
		objects = append(objects, state.EFIObjectID)
	}
	return objects
}

func pveReinstallObjectAt(config guestConfigView, device string) (string, bool, error) {
	raw, exists := config.Fields[device]
	if !exists {
		return "", false, nil
	}
	var value string
	if json.Unmarshal(raw, &value) != nil {
		return "", false, fmt.Errorf("PVE disk config is invalid")
	}
	objectID, _, err := pveReinstallDiskParts(value)
	return objectID, true, err
}

func (state pveReinstallState) replacementResult(config guestConfigView,
	request nodeproto.ServerReinstallRequest) (nodeproto.PVEProvisionResult, error) {
	systemID, err := config.diskBackendID(state.System.Device)
	if err != nil || !strings.HasPrefix(systemID, request.PVE.SystemDisk.Storage+":") {
		return nodeproto.PVEProvisionResult{}, provider.ErrConfigChanged
	}
	dataIDs := make([]string, len(state.Data))
	for index, disk := range state.Data {
		dataIDs[index], err = config.diskBackendID(disk.Device)
		if err != nil || !strings.HasPrefix(dataIDs[index], request.PVE.DataDisks[index].Storage+":") ||
			!request.FormatAllDisks && dataIDs[index] != disk.ObjectID {
			return nodeproto.PVEProvisionResult{}, provider.ErrConfigChanged
		}
		if size, sizeErr := config.diskSize(disk.Device); sizeErr != nil ||
			size != request.PVE.DataDisks[index].SizeBytes {
			return nodeproto.PVEProvisionResult{}, provider.ErrConfigChanged
		}
	}
	result := nodeproto.PVEProvisionResult{SystemVolumeBackendID: systemID,
		DataVolumeBackendIDs: dataIDs}
	if result.Validate() != nil {
		return nodeproto.PVEProvisionResult{}, provider.ErrConfigChanged
	}
	return result, nil
}

func (state pveReinstallState) anyAncillaryDiskChanged(config guestConfigView,
	request nodeproto.ServerReinstallRequest) bool {
	for index, disk := range state.Data {
		objectID, err := config.diskBackendID(disk.Device)
		if err != nil || objectID != request.PVE.DataDisks[index].ObjectID {
			return true
		}
	}
	if state.EFIObjectID == "" {
		return false
	}
	objectID, _, exists := pveReinstallEFI(config)
	return !exists || objectID != state.EFIObjectID
}

func pveReinstallDiskFromConfig(config guestConfigView, objectID string) (pveReinstallDiskState, error) {
	matched := pveReinstallDiskState{}
	for device, raw := range config.Fields {
		if !pveQEMUDiskPattern.MatchString(device) {
			continue
		}
		var value string
		if json.Unmarshal(raw, &value) != nil {
			return pveReinstallDiskState{}, fmt.Errorf("PVE disk config is invalid")
		}
		backend, options, err := pveReinstallDiskParts(value)
		if err != nil {
			return pveReinstallDiskState{}, err
		}
		if backend != objectID {
			continue
		}
		if matched.Device != "" {
			return pveReinstallDiskState{}, fmt.Errorf("PVE disk is attached more than once")
		}
		matched = pveReinstallDiskState{Device: device, ObjectID: backend, Options: options}
	}
	return matched, nil
}

func pveReinstallDiskParts(value string) (string, []string, error) {
	if value == "" || len(value) > 4096 || strings.ContainsAny(value, "\x00\r\n") {
		return "", nil, fmt.Errorf("PVE disk config is invalid")
	}
	parts := strings.Split(value, ",")
	objectID := strings.TrimSpace(parts[0])
	if !pveManagedVolumePattern.MatchString(objectID) || strings.Contains(objectID, "..") {
		return "", nil, fmt.Errorf("PVE disk identity is invalid")
	}
	options := make([]string, 0, len(parts)-1)
	seen := make(map[string]struct{}, len(parts)-1)
	for _, raw := range parts[1:] {
		part := strings.TrimSpace(raw)
		key, value, ok := strings.Cut(part, "=")
		if !ok || key == "" || value == "" || strings.ContainsAny(key+value, "\x00\r\n,") {
			return "", nil, fmt.Errorf("PVE disk option is invalid")
		}
		if _, duplicate := seen[key]; duplicate {
			return "", nil, fmt.Errorf("PVE disk option is duplicated")
		}
		seen[key] = struct{}{}
		if key != "size" && key != "import-from" {
			options = append(options, key+"="+value)
		}
	}
	return objectID, options, nil
}

func pveReinstallExactDiskSet(config guestConfigView, system pveReinstallDiskState,
	data []pveReinstallDiskState) bool {
	expected := map[string]struct{}{system.Device: {}}
	for _, disk := range data {
		expected[disk.Device] = struct{}{}
	}
	actual, ok := pveReinstallDiskDevices(config)
	return ok && maps.Equal(actual, expected)
}

func pveReinstallDiskDevices(config guestConfigView) (map[string]struct{}, bool) {
	actual := make(map[string]struct{})
	for device, raw := range config.Fields {
		if !pveQEMUDiskPattern.MatchString(device) {
			continue
		}
		var value string
		if json.Unmarshal(raw, &value) != nil {
			return nil, false
		}
		lower := strings.ToLower(value)
		if strings.Contains(lower, "media=cdrom") || strings.Contains(lower, "cloudinit") || isInitializationDisk(value) ||
			strings.HasPrefix(strings.TrimSpace(lower), "none") {
			continue
		}
		actual[device] = struct{}{}
	}
	return actual, true
}

func pveReinstallImportValue(storage, source string, options []string) string {
	parts := []string{storage + ":0", "import-from=" + source}
	return strings.Join(append(parts, options...), ",")
}

func pveReinstallEmptyDiskValue(storage string, size domain.Bytes, options []string) string {
	parts := []string{pveDiskAllocation(storage, size)}
	return strings.Join(append(parts, options...), ",")
}

func pveReinstallDeleteTask(operationID domain.OperationID) nodeproto.ProviderTask {
	return nodeproto.ProviderTask{
		Reference: pveReinstallDeleteTaskPrefix + string(operationID),
		Complete:  true,
		Succeeded: true,
	}
}

func pveReinstallBootOrder(config guestConfigView) string {
	boot, _ := config.stringField("boot")
	for option := range strings.SplitSeq(boot, ",") {
		if order, ok := strings.CutPrefix(option, "order="); ok {
			return order
		}
	}
	return ""
}

func (driver *Driver) applyReinstallConfig(ctx context.Context, base string, config guestConfigView,
	request nodeproto.ServerReinstallRequest, bootOrder string) (guestConfigView, error) {
	arguments := []string{"set", base + "/config", "--ciupgrade", "0"}
	// PVE drops detached devices from the boot order. Restore it once all
	// replacement slots exist again.
	if bootOrder != "" && bootOrder != pveReinstallBootOrder(config) {
		arguments = append(arguments, "--boot", "order="+bootOrder)
	}
	deletes := make([]string, 0, 2)
	cloudInitUser := ""
	if request.PVE.Access != nil {
		cloudInitUser = request.PVE.Access.Username
		keys := strings.ReplaceAll(url.QueryEscape(strings.Join(request.PVE.Access.PublicKeys, "\n")), "+", "%20")
		arguments = append(arguments, "--sshkeys", keys)
	} else {
		for _, key := range []string{"sshkeys"} {
			if _, exists := config.Fields[key]; exists {
				deletes = append(deletes, key)
			}
		}
	}
	if request.PVE.InitialCredential != nil {
		if cloudInitUser != "" && cloudInitUser != request.PVE.InitialCredential.Username {
			return guestConfigView{}, provider.ErrInvalidTarget
		}
		cloudInitUser = request.PVE.InitialCredential.Username
	}
	if cloudInitUser != "" {
		arguments = append(arguments, "--ciuser", cloudInitUser)
	} else if _, exists := config.Fields["ciuser"]; exists {
		deletes = append(deletes, "ciuser")
	}
	for _, nic := range request.PVE.NICs {
		key := "ipconfig" + strconv.Itoa(int(nic.DeviceIndex))
		parts := pveIPParts(nic)
		if len(parts) == 0 {
			if _, exists := config.Fields[key]; exists {
				deletes = append(deletes, key)
			}
			continue
		}
		arguments = append(arguments, "--"+key, strings.Join(parts, ","))
	}
	if len(deletes) != 0 {
		arguments = append(arguments, "--delete", strings.Join(deletes, ","))
	}
	arguments = append(arguments, "--digest", config.Digest, "--output-format", "json")
	if _, err := driver.run(ctx, arguments, nil); err != nil {
		return guestConfigView{}, fmt.Errorf("PVE reinstall configuration update is uncertain")
	}
	updated, err := driver.readGuestConfig(ctx, base+"/config")
	if err != nil {
		return guestConfigView{}, err
	}
	name, _ := updated.stringField("name")
	if err := driver.initializeGuest(ctx, request.PVE.Operation, request.PVE.Target, updated, name,
		request.PVE.NICs, request.PVE.OS.Initialization, request.PVE.Access, request.PVE.InitialCredential, request.PVE.Timezone); err != nil {
		return guestConfigView{}, err
	}
	if request.PVE.InitialCredential != nil {
		updated, err = driver.readGuestConfig(ctx, base+"/config")
		if err != nil {
			return guestConfigView{}, err
		}
	}
	provision := nodeproto.PVEProvisionRequest{
		Target: request.PVE.Target, Access: request.PVE.Access,
		InitialCredential: request.PVE.InitialCredential,
	}
	if !pveProvisionAccessMatches(updated, provision) {
		return guestConfigView{}, provider.ErrConfigChanged
	}
	return updated, nil
}

// Address release leaves ipconfigN intact until reinstall writes the IPAM assignments.
func pveReinstallDevicesMatch(config guestConfigView, nics []nodeproto.PVEProvisionNIC) bool {
	for _, wanted := range nics {
		current, fields, err := pveDevice(config, domain.PVEGuestTypeQEMU, wanted.DeviceIndex)
		if err != nil || fields == nil || !samePVEDevice(current, wanted) {
			return false
		}
	}
	return true
}

func pveReinstallNICsMatch(config guestConfigView, nics []nodeproto.PVEProvisionNIC) bool {
	for _, wanted := range nics {
		current, exists, err := pveNIC(config, domain.PVEGuestTypeQEMU, wanted.DeviceIndex)
		if err != nil || !exists || !sameRuntimePVEConfig(current, wanted) {
			return false
		}
	}
	return true
}

func pveReinstallFirmwareMatches(config guestConfigView, osContract domain.GuestImageContract,
	storage string) bool {
	arch, archOK := config.qemuArchitecture()
	bios, biosOK := config.stringField("bios")
	wantedBIOS := "seabios"
	if osContract.Firmware.Type == "uefi" {
		wantedBIOS = "ovmf"
	}
	if !archOK || arch != osContract.Architecture || !biosOK || bios != wantedBIOS {
		return false
	}
	objectID, fields, exists := pveReinstallEFI(config)
	if osContract.Firmware.Type != "uefi" {
		return !exists
	}
	if !exists || !strings.HasPrefix(objectID, storage+":") || fields["efitype"] != "4m" {
		return false
	}
	keys := fields["pre-enrolled-keys"]
	return osContract.Firmware.SecureBoot && keys == "1" ||
		!osContract.Firmware.SecureBoot && (keys == "" || keys == "0")
}

func pveReinstallEFI(config guestConfigView) (string, map[string]string, bool) {
	raw, exists := config.Fields["efidisk0"]
	if !exists {
		return "", nil, false
	}
	var value string
	if json.Unmarshal(raw, &value) != nil {
		return "", nil, false
	}
	parts := strings.Split(value, ",")
	if len(parts) < 2 {
		return "", nil, false
	}
	fields, err := pveOptionFields(strings.Join(parts[1:], ","))
	if err != nil {
		return "", nil, false
	}
	return strings.TrimSpace(parts[0]), fields, true
}

func (driver *Driver) deleteReplacedPVEVolumes(ctx context.Context, base string, objectIDs []string) error {
	for _, objectID := range objectIDs {
		config, err := driver.readGuestConfig(ctx, base+"/config")
		if err != nil {
			return err
		}
		if _, _, attached, err := pveAttachedVolume(config, domain.PVEGuestTypeQEMU, objectID); err != nil {
			return err
		} else if attached {
			return provider.ErrConfigChanged
		}
		unused, exists := pveUnusedVolume(config, objectID)
		if !exists {
			storage, _, ok := strings.Cut(objectID, ":")
			if !ok {
				return provider.ErrConfigChanged
			}
			present, err := driver.pveStorageVolumeExists(ctx, storage, objectID)
			if err != nil {
				return err
			}
			if present {
				return fmt.Errorf("replaced PVE Volume is orphaned")
			}
			continue
		}
		if _, err := driver.run(ctx, []string{"set", base + "/config", "--delete", unused,
			"--digest", config.Digest, "--output-format", "json"}, nil); err != nil {
			return fmt.Errorf("PVE replaced Volume deletion is uncertain")
		}
	}
	return nil
}

func pveReinstallBase(node string, vmid uint32) string {
	return "/nodes/" + node + "/qemu/" + strconv.FormatUint(uint64(vmid), 10)
}

func (driver *Driver) reinstallStatePath(operationID domain.OperationID) string {
	return filepath.Join(driver.reinstallRoot, string(operationID)+".json")
}

func (driver *Driver) loadReinstallState(request nodeproto.ServerReinstallRequest) (pveReinstallState, error) {
	raw, err := os.ReadFile(driver.reinstallStatePath(request.Operation.OperationID))
	if err != nil {
		return pveReinstallState{}, err
	}
	if len(raw) == 0 || len(raw) > 128<<10 {
		return pveReinstallState{}, fmt.Errorf("PVE reinstall state is invalid")
	}
	var state pveReinstallState
	if json.Unmarshal(raw, &state) != nil {
		return pveReinstallState{}, fmt.Errorf("PVE reinstall state is invalid")
	}
	return state, nil
}

func (driver *Driver) saveReinstallState(state pveReinstallState) error {
	if err := os.MkdirAll(driver.reinstallRoot, 0o700); err != nil {
		return err
	}
	raw, err := json.Marshal(state)
	if err != nil {
		return err
	}
	temporary, err := os.CreateTemp(driver.reinstallRoot, ".reinstall-*")
	if err != nil {
		return err
	}
	temporaryPath := temporary.Name()
	defer os.Remove(temporaryPath)
	if err := temporary.Chmod(0o600); err != nil {
		_ = temporary.Close()
		return err
	}
	if _, err := temporary.Write(raw); err != nil {
		_ = temporary.Close()
		return err
	}
	if err := temporary.Sync(); err != nil {
		_ = temporary.Close()
		return err
	}
	if err := temporary.Close(); err != nil {
		return err
	}
	return os.Rename(temporaryPath, driver.reinstallStatePath(state.OperationID))
}
