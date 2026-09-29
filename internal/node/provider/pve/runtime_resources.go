package pve

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/node/provider"
	"github.com/Ithildur/virtoka/internal/nodeproto"
)

var pveUnusedDiskPattern = regexp.MustCompile(`^unused[0-9]{1,2}$`)

// StartVolumeGrow submits one digest-checked PVE resize task for the exact
// managed storage object. The PVE device name is discovered locally from the
// current config and never accepted from the Manager.
func (driver *Driver) StartVolumeGrow(ctx context.Context,
	request nodeproto.ServerVolumeGrowRequest) (nodeproto.ProviderTask, error) {
	if request.Validate() != nil || request.Target.PVE == nil {
		return nodeproto.ProviderTask{}, provider.ErrInvalidTarget
	}
	if err := driver.requireWriteReady(ctx); err != nil {
		return nodeproto.ProviderTask{}, err
	}
	base, config, err := driver.runtimeGuest(ctx, request.Target,
		request.Operation.BindingGeneration, true)
	if err != nil {
		return nodeproto.ProviderTask{}, err
	}
	device, current, found, err := pveAttachedVolume(config,
		request.Target.PVE.GuestType, request.ObjectID)
	if err != nil || !found || current != request.CurrentSize {
		return nodeproto.ProviderTask{}, provider.ErrConfigChanged
	}
	raw, err := driver.submit(ctx, []string{
		"set", base + "/resize",
		"--disk", device,
		"--size", strconv.FormatUint(uint64(request.RequestedSize)/(1<<20), 10) + "M",
		"--digest", config.Digest,
		"--output-format", "json",
	})
	if err != nil {
		return nodeproto.ProviderTask{}, fmt.Errorf("PVE Volume resize acceptance is uncertain")
	}
	upid, err := decodeUPID(raw)
	if err != nil {
		return nodeproto.ProviderTask{}, err
	}
	return nodeproto.ProviderTask{Reference: upid}, nil
}

// FinalizeVolumeGrow verifies the post-task capacity without another write.
func (driver *Driver) FinalizeVolumeGrow(ctx context.Context,
	request nodeproto.ServerVolumeGrowRequest) (nodeproto.ServerVolumeGrowResult, error) {
	result, state, err := driver.ReconcileVolumeGrow(ctx, request)
	if err != nil {
		return nodeproto.ServerVolumeGrowResult{}, err
	}
	if state != domain.OperationStateSucceeded {
		return nodeproto.ServerVolumeGrowResult{}, fmt.Errorf("PVE Volume resize readback is uncertain")
	}
	return result, nil
}

// ReconcileVolumeGrow observes only the exact backend object. The old size
// proves no resize; the requested size proves success; every other state stays
// uncertain for an operator instead of replaying a non-idempotent write.
func (driver *Driver) ReconcileVolumeGrow(ctx context.Context,
	request nodeproto.ServerVolumeGrowRequest) (nodeproto.ServerVolumeGrowResult, domain.OperationState, error) {
	if request.Validate() != nil || request.Target.PVE == nil {
		return nodeproto.ServerVolumeGrowResult{}, domain.OperationStateUncertain, provider.ErrInvalidTarget
	}
	_, config, err := driver.runtimeGuest(ctx, request.Target,
		request.Operation.BindingGeneration, false)
	if err != nil {
		return nodeproto.ServerVolumeGrowResult{}, domain.OperationStateUncertain, err
	}
	_, size, found, err := pveAttachedVolume(config,
		request.Target.PVE.GuestType, request.ObjectID)
	if err != nil || !found {
		return nodeproto.ServerVolumeGrowResult{}, domain.OperationStateUncertain, err
	}
	switch size {
	case request.RequestedSize:
		return nodeproto.ServerVolumeGrowResult{VolumeID: request.VolumeID,
			ObjectID: request.ObjectID, SizeBytes: size,
			ConfigurationDigest: config.Digest}, domain.OperationStateSucceeded, nil
	case request.CurrentSize:
		return nodeproto.ServerVolumeGrowResult{}, domain.OperationStateFailed, nil
	default:
		return nodeproto.ServerVolumeGrowResult{}, domain.OperationStateUncertain, nil
	}
}

// ChangeVolume applies one digest-checked PVE data Volume transition. Device
// names and backend volume IDs are derived from the typed request only.
func (driver *Driver) ChangeVolume(ctx context.Context,
	request nodeproto.ServerVolumeChangeRequest) (nodeproto.ServerVolumeChangeResult, error) {
	if request.Validate() != nil || request.Target.PVE == nil {
		return nodeproto.ServerVolumeChangeResult{}, provider.ErrInvalidTarget
	}
	if err := driver.requireWriteReady(ctx); err != nil {
		return nodeproto.ServerVolumeChangeResult{}, err
	}
	base, config, err := driver.runtimeGuest(ctx, request.Target, request.Operation.BindingGeneration, true)
	if err != nil {
		return nodeproto.ServerVolumeChangeResult{}, err
	}
	device := pveRuntimeVolumeDevice(request.Target.PVE.GuestType, request.DeviceIndex)
	attached, _, _, err := pveConfiguredVolume(config, device)
	if err != nil {
		return nodeproto.ServerVolumeChangeResult{}, provider.ErrConfigChanged
	}
	actualDevice, actualSize, objectAttached, err := pveAttachedVolume(config,
		request.Target.PVE.GuestType, request.ObjectID)
	if err != nil {
		return nodeproto.ServerVolumeChangeResult{}, provider.ErrConfigChanged
	}
	unusedKey, unused := pveUnusedVolume(config, request.ObjectID)
	arguments := []string{"set", base + "/config"}
	switch request.Change {
	case domain.VolumeCreateAttach:
		if attached {
			return nodeproto.ServerVolumeChangeResult{}, provider.ErrOwnershipConflict
		}
		arguments = append(arguments, "--"+device, pveNewVolumeValue(request))
	case domain.VolumeAttach:
		if attached || objectAttached || !unused {
			return nodeproto.ServerVolumeChangeResult{}, provider.ErrConfigChanged
		}
		arguments = append(arguments, "--"+device, pveAttachedVolumeValue(request), "--delete", unusedKey)
	case domain.VolumeDetach:
		if !objectAttached || actualSize != request.SizeBytes {
			return nodeproto.ServerVolumeChangeResult{}, provider.ErrConfigChanged
		}
		arguments = append(arguments, "--delete", actualDevice)
	case domain.VolumeDelete:
		if objectAttached || !unused {
			return nodeproto.ServerVolumeChangeResult{}, provider.ErrConfigChanged
		}
		// PVE's config API physically removes a volume when an unusedN key is
		// deleted. A second storage-content delete would race that operation.
		arguments = append(arguments, "--delete", unusedKey)
	default:
		return nodeproto.ServerVolumeChangeResult{}, provider.ErrInvalidTarget
	}
	arguments = append(arguments, "--digest", config.Digest, "--output-format", "json")
	if _, err := driver.run(ctx, arguments, nil); err != nil {
		return nodeproto.ServerVolumeChangeResult{}, errors.Join(provider.ErrWriteUncertain, err)
	}
	verified, state, err := driver.observePVEVolumeChange(ctx, request)
	if err != nil || state != domain.OperationStateSucceeded {
		if err != nil {
			return nodeproto.ServerVolumeChangeResult{}, errors.Join(provider.ErrWriteUncertain, err)
		}
		return nodeproto.ServerVolumeChangeResult{}, fmt.Errorf("%w: PVE Volume readback", provider.ErrWriteUncertain)
	}
	return verified, nil
}

// ReconcileVolumeChange observes PVE config and storage content without
// replaying either config mutation or physical deletion.
func (driver *Driver) ReconcileVolumeChange(ctx context.Context,
	request nodeproto.ServerVolumeChangeRequest) (nodeproto.ServerVolumeChangeResult, domain.OperationState, error) {
	if request.Validate() != nil || request.Target.PVE == nil {
		return nodeproto.ServerVolumeChangeResult{}, domain.OperationStateUncertain, provider.ErrInvalidTarget
	}
	return driver.observePVEVolumeChange(ctx, request)
}

func (driver *Driver) observePVEVolumeChange(ctx context.Context,
	request nodeproto.ServerVolumeChangeRequest) (nodeproto.ServerVolumeChangeResult, domain.OperationState, error) {
	_, config, err := driver.runtimeGuest(ctx, request.Target, request.Operation.BindingGeneration, false)
	if err != nil {
		return nodeproto.ServerVolumeChangeResult{}, domain.OperationStateUncertain, err
	}
	device := pveRuntimeVolumeDevice(request.Target.PVE.GuestType, request.DeviceIndex)
	canonicalAttached, canonicalID, canonicalSize, parseErr := pveConfiguredVolume(config, device)
	if parseErr != nil {
		return nodeproto.ServerVolumeChangeResult{}, domain.OperationStateUncertain, nil
	}
	objectID := request.ObjectID
	if request.Change == domain.VolumeCreateAttach && canonicalAttached {
		objectID = canonicalID
	}
	_, attachedSize, attached, parseErr := pveAttachedVolume(config,
		request.Target.PVE.GuestType, objectID)
	if parseErr != nil {
		return nodeproto.ServerVolumeChangeResult{}, domain.OperationStateUncertain, nil
	}
	_, unused := pveUnusedVolume(config, objectID)
	result := nodeproto.ServerVolumeChangeResult{VolumeID: request.VolumeID, Change: request.Change,
		ObjectID: objectID, DeviceIndex: request.DeviceIndex, SizeBytes: request.SizeBytes,
		ConfigurationDigest: config.Digest}
	switch request.Change {
	case domain.VolumeCreateAttach:
		if canonicalAttached && strings.HasPrefix(canonicalID, request.PVEStorage+":") && canonicalSize == request.SizeBytes {
			result.Attached = true
			return result, domain.OperationStateSucceeded, nil
		}
	case domain.VolumeAttach:
		if attached && attachedSize == request.SizeBytes {
			result.Attached = true
			return result, domain.OperationStateSucceeded, nil
		}
		if !attached && unused {
			return nodeproto.ServerVolumeChangeResult{}, domain.OperationStateFailed, nil
		}
	case domain.VolumeDetach:
		if !attached && unused {
			return result, domain.OperationStateSucceeded, nil
		}
		if attached && attachedSize == request.SizeBytes {
			return nodeproto.ServerVolumeChangeResult{}, domain.OperationStateFailed, nil
		}
	case domain.VolumeDelete:
		content, contentErr := driver.pveStorageVolumeExists(ctx, request.PVEStorage, request.ObjectID)
		if contentErr != nil {
			return nodeproto.ServerVolumeChangeResult{}, domain.OperationStateUncertain, contentErr
		}
		if !attached && !unused && !content {
			result.ObjectID, result.Deleted = "", true
			return result, domain.OperationStateSucceeded, nil
		}
		if !attached && unused && content {
			return nodeproto.ServerVolumeChangeResult{}, domain.OperationStateFailed, nil
		}
	}
	return nodeproto.ServerVolumeChangeResult{}, domain.OperationStateUncertain, nil
}

func pveAttachedVolume(config guestConfigView, kind domain.PVEGuestType,
	objectID string) (string, domain.Bytes, bool, error) {
	if objectID == "" {
		return "", 0, false, nil
	}
	device := ""
	var size domain.Bytes
	for key := range config.Fields {
		if !pveVolumeDevice(kind, key) {
			continue
		}
		if value, ok := config.stringField(key); ok &&
			(isInitializationDisk(value) || strings.Contains(value, "media=cdrom")) {
			continue
		}
		present, currentID, currentSize, err := pveConfiguredVolume(config, key)
		if err != nil {
			return "", 0, false, err
		}
		if !present || currentID != objectID {
			continue
		}
		if device != "" {
			return "", 0, false, fmt.Errorf("PVE Volume is attached more than once")
		}
		device, size = key, currentSize
	}
	return device, size, device != "", nil
}

func pveVolumeDevice(kind domain.PVEGuestType, device string) bool {
	if kind == domain.PVEGuestTypeLXC {
		return device == "rootfs" || strings.HasPrefix(device, "mp") &&
			len(device) >= 3 && len(device) <= 4 && digits(device[2:])
	}
	for _, prefix := range []string{"scsi", "sata", "virtio", "ide"} {
		if strings.HasPrefix(device, prefix) && len(device) > len(prefix) &&
			len(device) <= len(prefix)+2 && digits(device[len(prefix):]) {
			return true
		}
	}
	return false
}

func digits(value string) bool {
	if value == "" {
		return false
	}
	for _, character := range value {
		if character < '0' || character > '9' {
			return false
		}
	}
	return true
}

func pveRuntimeVolumeDevice(kind domain.PVEGuestType, index uint8) string {
	if kind == domain.PVEGuestTypeLXC {
		return "mp" + strconv.Itoa(int(index))
	}
	return "scsi" + strconv.Itoa(int(index))
}

func pveNewVolumeValue(request nodeproto.ServerVolumeChangeRequest) string {
	value := pveDiskAllocation(request.PVEStorage, request.SizeBytes)
	if request.Target.PVE.GuestType == domain.PVEGuestTypeLXC {
		value += ",mp=/mnt/data" + strconv.Itoa(int(request.DeviceIndex)) + ",backup=1"
	}
	return value
}

// PVE allocates from the GiB value after the colon; size is an observed field.
func pveDiskAllocation(storage string, size domain.Bytes) string {
	return storage + ":" + strconv.FormatFloat(float64(size)/(1<<30), 'f', -1, 64)
}

func pveAttachedVolumeValue(request nodeproto.ServerVolumeChangeRequest) string {
	value := request.ObjectID
	if request.Target.PVE.GuestType == domain.PVEGuestTypeLXC {
		value += ",mp=/mnt/data" + strconv.Itoa(int(request.DeviceIndex)) + ",backup=1"
	}
	return value
}

func pveConfiguredVolume(config guestConfigView, device string) (bool, string, domain.Bytes, error) {
	raw, exists := config.Fields[device]
	if !exists {
		return false, "", 0, nil
	}
	var value string
	if json.Unmarshal(raw, &value) != nil || strings.ContainsAny(value, "\x00\r\n") {
		return false, "", 0, fmt.Errorf("PVE Volume configuration is invalid")
	}
	objectID := strings.TrimSpace(strings.SplitN(value, ",", 2)[0])
	if objectID == "" || len(objectID) > 512 {
		return false, "", 0, fmt.Errorf("PVE Volume identity is invalid")
	}
	size, err := config.diskSize(device)
	return true, objectID, size, err
}

func pveUnusedVolume(config guestConfigView, objectID string) (string, bool) {
	if objectID == "" {
		return "", false
	}
	matched := ""
	for key, raw := range config.Fields {
		if !pveUnusedDiskPattern.MatchString(key) {
			continue
		}
		var value string
		if json.Unmarshal(raw, &value) != nil || strings.TrimSpace(strings.SplitN(value, ",", 2)[0]) != objectID {
			continue
		}
		if matched != "" {
			return "", false
		}
		matched = key
	}
	return matched, matched != ""
}

func (driver *Driver) pveStorageVolumeExists(ctx context.Context, storage, objectID string) (bool, error) {
	raw, err := driver.get(ctx, "/nodes/"+driver.nodeName+"/storage/"+storage+"/content")
	if err != nil {
		return false, err
	}
	var contents []struct {
		VolumeID string `json:"volid"`
	}
	if decodeData(raw, &contents) != nil || contents == nil || len(contents) > 1_000_000 {
		return false, fmt.Errorf("PVE storage content response is invalid")
	}
	for _, content := range contents {
		if content.VolumeID == objectID {
			return true, nil
		}
	}
	return false, nil
}

// ChangeNIC applies one digest-checked netN revision on a stopped PVE guest.
func (driver *Driver) ChangeNIC(ctx context.Context,
	request nodeproto.ServerNICChangeRequest) (nodeproto.ServerNICChangeResult, error) {
	if request.Validate() != nil || request.Target.PVE == nil {
		return nodeproto.ServerNICChangeResult{}, provider.ErrInvalidTarget
	}
	if err := driver.requireWriteReady(ctx); err != nil {
		return nodeproto.ServerNICChangeResult{}, err
	}
	if err := driver.requireIsolation(ctx, request.Target.PVE.GuestType); err != nil {
		return nodeproto.ServerNICChangeResult{}, err
	}
	base, config, err := driver.runtimeGuest(ctx, request.Target, request.Operation.BindingGeneration, true)
	if err != nil {
		return nodeproto.ServerNICChangeResult{}, err
	}
	identity := request.After
	if identity == nil {
		identity = request.Before
	}
	current, exists, err := pveNIC(config, request.Target.PVE.GuestType, identity.DeviceIndex)
	if err != nil {
		return nodeproto.ServerNICChangeResult{}, provider.ErrConfigChanged
	}
	if request.Change == domain.NICCreate && exists || request.Change != domain.NICCreate &&
		(!exists || !samePVEDevice(current, *request.Before)) {
		return nodeproto.ServerNICChangeResult{}, provider.ErrConfigChanged
	}
	var seed networkSeed
	defer seed.clear()
	if err := driver.networkInitialization(ctx, config, request, &seed, false); err != nil {
		return nodeproto.ServerNICChangeResult{}, err
	}
	arguments := []string{"set", base + "/config"}
	if request.Change == domain.NICAddressRelease || request.Change == domain.NICIPv4BlockRelease {
		// QEMU keeps its initialization data. LXC also grants the addresses in netN.
		if request.Target.PVE.GuestType == domain.PVEGuestTypeLXC {
			value, changed, err := prunePVEContainerAddresses(config, *request.After)
			if err != nil {
				return nodeproto.ServerNICChangeResult{}, err
			}
			if changed {
				arguments = append(arguments, "--net"+strconv.Itoa(int(identity.DeviceIndex)), value)
			}
		}
	} else if request.After == nil {
		keys := "net" + strconv.Itoa(int(identity.DeviceIndex))
		arguments = append(arguments, "--delete", keys)
	} else if request.Change == domain.NICUpdate || request.Change == domain.NICReaddress {
		currentValue, err := pveConfiguredNICValue(config, identity.DeviceIndex)
		if err != nil {
			return nodeproto.ServerNICChangeResult{}, provider.ErrConfigChanged
		}
		wanted := *request.After
		if !request.Change.UpdatesGuestNetwork() {
			wanted.IPv4, wanted.IPv6 = current.IPv4, current.IPv6
		}
		netValue := applyPVERuntimeNIC(currentValue, request.Target.PVE.GuestType, wanted)
		arguments = append(arguments, "--net"+strconv.Itoa(int(identity.DeviceIndex)), netValue)
		if request.Target.PVE.GuestType == domain.PVEGuestTypeQEMU && request.Change.UpdatesGuestNetwork() {
			key := "ipconfig" + strconv.Itoa(int(identity.DeviceIndex))
			parts := pveIPParts(*request.After)
			if len(parts) != 0 {
				arguments = append(arguments, "--"+key, strings.Join(parts, ","))
			} else if _, exists := config.Fields[key]; exists {
				arguments = append(arguments, "--delete", key)
			}
		}
	} else {
		arguments = appendProvisionNICs(arguments, request.Target.PVE.GuestType, []nodeproto.PVEProvisionNIC{*request.After}, config, nil)
	}
	if len(arguments) > 2 {
		arguments = append(arguments, "--digest", config.Digest, "--output-format", "json")
		if _, err := driver.run(ctx, arguments, nil); err != nil {
			return nodeproto.ServerNICChangeResult{}, errors.Join(provider.ErrWriteUncertain, err)
		}
	}
	result, state, err := driver.observePVENICChange(ctx, request, &seed)
	if err != nil || state != domain.OperationStateSucceeded {
		if err != nil {
			return nodeproto.ServerNICChangeResult{}, errors.Join(provider.ErrWriteUncertain, err)
		}
		return nodeproto.ServerNICChangeResult{}, fmt.Errorf("%w: PVE NIC readback", provider.ErrWriteUncertain)
	}
	return result, nil
}

// ReconcileNICChange observes the exact netN/ipconfigN state and idempotently
// repairs only the separately stored mandatory PVE anti-spoofing baseline.
func (driver *Driver) ReconcileNICChange(ctx context.Context,
	request nodeproto.ServerNICChangeRequest) (nodeproto.ServerNICChangeResult, domain.OperationState, error) {
	if request.Validate() != nil || request.Target.PVE == nil {
		return nodeproto.ServerNICChangeResult{}, domain.OperationStateUncertain, provider.ErrInvalidTarget
	}
	var seed networkSeed
	defer seed.clear()
	return driver.observePVENICChange(ctx, request, &seed)
}

func (driver *Driver) observePVENICChange(ctx context.Context,
	request nodeproto.ServerNICChangeRequest, seed *networkSeed) (nodeproto.ServerNICChangeResult, domain.OperationState, error) {
	base, config, err := driver.runtimeGuest(ctx, request.Target, request.Operation.BindingGeneration, true)
	if err != nil {
		return nodeproto.ServerNICChangeResult{}, domain.OperationStateUncertain, err
	}
	identity := request.After
	if identity == nil {
		identity = request.Before
	}
	current, exists, err := pveNIC(config, request.Target.PVE.GuestType, identity.DeviceIndex)
	if err != nil {
		return nodeproto.ServerNICChangeResult{}, domain.OperationStateUncertain, nil
	}
	after := request.After != nil && exists && samePVEDevice(current, *request.After)
	if after && request.Change.UpdatesGuestNetwork() {
		after = sameRuntimePVEConfig(current, *request.After)
	}
	before := request.Before != nil && exists && samePVEDevice(current, *request.Before)
	state := domain.OperationStateUncertain
	switch request.Change {
	case domain.NICCreate:
		if after {
			state = domain.OperationStateSucceeded
		} else if !exists {
			state = domain.OperationStateFailed
		}
	case domain.NICUpdate, domain.NICReaddress, domain.NICAddressRelease,
		domain.NICIPv4BlockRelease:
		if after {
			state = domain.OperationStateSucceeded
		} else if before {
			state = domain.OperationStateFailed
		}
	case domain.NICDelete:
		if !exists {
			state = domain.OperationStateSucceeded
		} else if before {
			state = domain.OperationStateFailed
		}
	}
	if state != domain.OperationStateSucceeded {
		return nodeproto.ServerNICChangeResult{}, state, nil
	}
	if request.Change.IsRemoval() && request.After != nil && request.Target.PVE.GuestType == domain.PVEGuestTypeLXC {
		if _, changed, err := prunePVEContainerAddresses(config, *request.After); err != nil || changed {
			return nodeproto.ServerNICChangeResult{}, domain.OperationStateUncertain, err
		}
	}
	if err := driver.networkInitialization(ctx, config, request, seed, true); err != nil {
		return nodeproto.ServerNICChangeResult{}, domain.OperationStateUncertain, err
	}
	if err := driver.ensurePVEIsolationChange(ctx, base, request); err != nil {
		return nodeproto.ServerNICChangeResult{}, domain.OperationStateUncertain, err
	}
	return nodeproto.ServerNICChangeResult{NICID: identity.NICID, Change: request.Change,
		Present: request.Change != domain.NICDelete, ConfigurationDigest: config.Digest}, state, nil
}

func (driver *Driver) runtimeGuest(ctx context.Context, target nodeproto.ServerTarget,
	generation uint64, requireStopped bool) (string, guestConfigView, error) {
	if target.Validate() != nil || target.PVE == nil || generation == 0 {
		return "", guestConfigView{}, provider.ErrInvalidTarget
	}
	base := "/nodes/" + driver.nodeName + "/" + string(target.PVE.GuestType) + "/" +
		strconv.FormatUint(uint64(target.PVE.VMID), 10)
	config, err := driver.readGuestConfig(ctx, base+"/config")
	if err != nil {
		return "", guestConfigView{}, err
	}
	if lock, err := config.configLock(); err != nil {
		return "", guestConfigView{}, err
	} else if lock != "" {
		return "", guestConfigView{}, provider.ErrProviderBusy
	}
	if requireStopped {
		raw, err := driver.get(ctx, base+"/status/current")
		if err != nil {
			return "", guestConfigView{}, err
		}
		var status struct {
			Status string `json:"status"`
		}
		if decodeData(raw, &status) != nil || status.Status != "stopped" {
			return "", guestConfigView{}, provider.ErrProviderBusy
		}
	}
	return base, config, nil
}

func pveNICIdentity(kind domain.PVEGuestType, fields map[string]string) (string, string, error) {
	model := "hwaddr"
	if kind == domain.PVEGuestTypeQEMU {
		model = ""
		for _, key := range []string{"virtio", "e1000", "e1000e", "vmxnet3"} {
			if fields[key] != "" {
				if model != "" || fields["hwaddr"] != "" {
					return "", "", fmt.Errorf("PVE NIC model is ambiguous")
				}
				model = key
			}
		}
	}
	mac, err := net.ParseMAC(fields[model])
	if err != nil || len(mac) != 6 {
		return "", "", fmt.Errorf("PVE NIC MAC is invalid")
	}
	return model, mac.String(), nil
}

// netN describes the device. QEMU guest addresses live separately in ipconfigN.
func pveDevice(config guestConfigView, kind domain.PVEGuestType,
	index uint8) (nodeproto.PVEProvisionNIC, map[string]string, error) {
	raw, exists := config.Fields["net"+strconv.Itoa(int(index))]
	if !exists {
		return nodeproto.PVEProvisionNIC{}, nil, nil
	}
	var value string
	if json.Unmarshal(raw, &value) != nil {
		return nodeproto.PVEProvisionNIC{}, nil, fmt.Errorf("PVE NIC config is invalid")
	}
	fields, err := pveOptionFields(value)
	if err != nil {
		return nodeproto.PVEProvisionNIC{}, nil, err
	}
	_, mac, err := pveNICIdentity(kind, fields)
	if err != nil || !pveBridgePattern.MatchString(fields["bridge"]) {
		return nodeproto.PVEProvisionNIC{}, nil, fmt.Errorf("PVE NIC identity is invalid")
	}
	nic := nodeproto.PVEProvisionNIC{DeviceIndex: index, MAC: mac,
		Bridge: fields["bridge"], Firewall: fields["firewall"] == "1"}
	if fields["firewall"] != "" && fields["firewall"] != "0" && fields["firewall"] != "1" {
		return nodeproto.PVEProvisionNIC{}, nil, fmt.Errorf("PVE NIC firewall is invalid")
	}
	if fields["tag"] != "" {
		value, err := strconv.ParseUint(fields["tag"], 10, 16)
		if err != nil || value == 0 || value > 4094 {
			return nodeproto.PVEProvisionNIC{}, nil, fmt.Errorf("PVE NIC VLAN is invalid")
		}
		nic.VLANID = new(uint16(value))
	}
	if fields["rate"] != "" {
		value, err := parsePVERate(fields["rate"])
		if err != nil {
			return nodeproto.PVEProvisionNIC{}, nil, fmt.Errorf("PVE NIC rate is invalid")
		}
		nic.Rate = domain.NICRatePolicy{
			Ingress: domain.NICRate{AverageBPS: value},
			Egress:  domain.NICRate{AverageBPS: value},
		}
	}
	if kind == domain.PVEGuestTypeQEMU && fields["queues"] != "" {
		queues, err := strconv.ParseUint(fields["queues"], 10, 16)
		nic.Rate.Queues = uint16(queues)
		if err != nil || nic.Rate.Validate() != nil {
			return nodeproto.PVEProvisionNIC{}, nil, fmt.Errorf("PVE NIC queue count is invalid")
		}
	}
	return nic, fields, nil
}

func pveNIC(config guestConfigView, kind domain.PVEGuestType,
	index uint8) (nodeproto.PVEProvisionNIC, bool, error) {
	nic, fields, err := pveDevice(config, kind, index)
	if err != nil || fields == nil {
		return nodeproto.PVEProvisionNIC{}, false, err
	}
	if kind == domain.PVEGuestTypeQEMU {
		raw, exists := config.Fields["ipconfig"+strconv.Itoa(int(index))]
		if !exists {
			return nic, true, nil
		}
		var value string
		if json.Unmarshal(raw, &value) != nil {
			return nodeproto.PVEProvisionNIC{}, false, fmt.Errorf("PVE IP config is invalid")
		}
		fields, err = pveOptionFields(value)
		if err != nil {
			return nodeproto.PVEProvisionNIC{}, false, err
		}
	}
	nic.IPv4, nic.IPv6, err = pveRuntimeIPs(fields)
	if err != nil {
		return nodeproto.PVEProvisionNIC{}, false, err
	}
	return nic, true, nil
}

// LXC implicitly allows the static addresses configured on netN even when
// they are absent from ipfilter-netN. Preserve every unrelated option.
func prunePVEContainerAddresses(config guestConfigView, nic nodeproto.PVEProvisionNIC) (string, bool, error) {
	value, err := pveConfiguredNICValue(config, nic.DeviceIndex)
	if err != nil {
		return "", false, err
	}
	fields, err := pveOptionFields(value)
	if err != nil {
		return "", false, err
	}
	drop := make(map[string]bool)
	for _, family := range []struct {
		ip, gateway string
		primary     *nodeproto.PVEIPConfig
	}{
		{"ip", "gw", nic.IPv4}, {"ip6", "gw6", nic.IPv6},
	} {
		if fields[family.ip] == "" {
			continue
		}
		prefix, err := netip.ParsePrefix(fields[family.ip])
		if err != nil {
			return "", false, provider.ErrConfigChanged
		}
		ip := prefix.Addr().String()
		if family.primary != nil && family.primary.Address == ip ||
			slices.ContainsFunc(nic.AdditionalIPv4, func(extra nodeproto.PVEIPConfig) bool { return extra.Address == ip }) {
			continue
		}
		drop[family.ip], drop[family.gateway] = true, true
	}
	if len(drop) == 0 {
		return value, false, nil
	}
	var kept []string
	for part := range strings.SplitSeq(value, ",") {
		key, _, _ := strings.Cut(strings.TrimSpace(part), "=")
		if !drop[key] {
			kept = append(kept, part)
		}
	}
	return strings.Join(kept, ","), true, nil
}

func applyPVERuntimeNIC(value string, kind domain.PVEGuestType, wanted nodeproto.PVEProvisionNIC) string {
	var output []string
	managed := map[string]struct{}{
		"bridge": {}, "firewall": {}, "tag": {}, "rate": {},
	}
	if kind == domain.PVEGuestTypeLXC {
		managed["ip"], managed["gw"], managed["ip6"], managed["gw6"] = struct{}{}, struct{}{}, struct{}{}, struct{}{}
	}
	// pveNIC verified the device and parsed all options from this same config.
	for part := range strings.SplitSeq(value, ",") {
		key, _, _ := strings.Cut(strings.TrimSpace(part), "=")
		if _, replace := managed[key]; !replace {
			output = append(output, part)
		}
	}
	output = append(output, "bridge="+wanted.Bridge)
	if wanted.Firewall {
		output = append(output, "firewall=1")
	}
	if wanted.VLANID != nil {
		output = append(output, "tag="+strconv.FormatUint(uint64(*wanted.VLANID), 10))
	}
	if rate, _ := wanted.Rate.SymmetricAverage(); rate != 0 {
		output = append(output, "rate="+formatPVERate(rate))
	}
	if kind == domain.PVEGuestTypeLXC {
		output = append(output, pveIPParts(wanted)...)
	}
	return strings.Join(output, ",")
}

func pveOptionFields(value string) (map[string]string, error) {
	fields := make(map[string]string)
	for _, part := range strings.Split(value, ",") {
		key, field, ok := strings.Cut(strings.TrimSpace(part), "=")
		if !ok || key == "" || field == "" || strings.ContainsAny(key+field, "\x00\r\n,") {
			return nil, fmt.Errorf("PVE option field is invalid")
		}
		if _, duplicate := fields[key]; duplicate {
			return nil, fmt.Errorf("PVE option field is duplicated")
		}
		fields[key] = field
	}
	return fields, nil
}

func pveRuntimeIPs(fields map[string]string) (*nodeproto.PVEIPConfig, *nodeproto.PVEIPConfig, error) {
	parse := func(address, gateway string, ipv4 bool) (*nodeproto.PVEIPConfig, error) {
		if address == "" {
			return nil, nil
		}
		value, bits, ok := strings.Cut(address, "/")
		prefix, err := strconv.ParseUint(bits, 10, 8)
		parsed := net.ParseIP(value)
		if !ok || err != nil || parsed == nil || ipv4 != (parsed.To4() != nil) ||
			ipv4 && prefix > 32 || !ipv4 && prefix > 128 {
			return nil, fmt.Errorf("PVE IP config is invalid")
		}
		return &nodeproto.PVEIPConfig{Address: value, PrefixLength: uint8(prefix), Gateway: gateway}, nil
	}
	ipv4, err := parse(fields["ip"], fields["gw"], true)
	if err != nil {
		return nil, nil, err
	}
	ipv6, err := parse(fields["ip6"], fields["gw6"], false)
	return ipv4, ipv6, err
}

func sameRuntimePVEConfig(current, wanted nodeproto.PVEProvisionNIC) bool {
	return samePVEDevice(current, wanted) && samePVEIP(current.IPv4, wanted.IPv4) && samePVEIP(current.IPv6, wanted.IPv6)
}

func samePVEDevice(current, wanted nodeproto.PVEProvisionNIC) bool {
	return current.DeviceIndex == wanted.DeviceIndex && current.MAC == wanted.MAC &&
		current.Bridge == wanted.Bridge && current.Firewall == wanted.Firewall &&
		current.Rate == wanted.Rate && samePVEVLAN(current.VLANID, wanted.VLANID)
}

func samePVEVLAN(left, right *uint16) bool {
	return left == nil && right == nil || left != nil && right != nil && *left == *right
}

func samePVEIP(left, right *nodeproto.PVEIPConfig) bool {
	return left == nil && right == nil || left != nil && right != nil && *left == *right
}
