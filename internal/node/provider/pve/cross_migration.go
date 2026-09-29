package pve

import (
	"context"
	"crypto/sha256"
	"encoding/base32"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/node/provider"
	"github.com/Ithildur/virtoka/internal/nodeproto"
	"golang.org/x/sys/unix"
)

// PrepareCrossMigrationSource fences one stopped QEMU guest and materializes
// operation-owned portable spools. PVE managed volume IDs are resolved only
// by fixed pvesm/qemu-img adapters on this Node.
func (driver *Driver) PrepareCrossMigrationSource(ctx context.Context,
	request nodeproto.CrossMigrationSourceRequest) (nodeproto.CrossMigrationSourceResult, error) {
	if request.Validate() != nil || request.CurrentTarget.PVE == nil ||
		request.CurrentTarget.PVE.GuestType != domain.PVEGuestTypeQEMU || driver.portable == nil {
		return nodeproto.CrossMigrationSourceResult{}, provider.ErrInvalidTarget
	}
	located, err := driver.LocateBackend(ctx, nodeproto.PVEBackendLocateRequest{
		GuestType: domain.PVEGuestTypeQEMU, VMID: request.CurrentTarget.PVE.VMID,
	})
	if err != nil || !located.Exists || located.NodeName != driver.nodeName || located.Backend == nil {
		return nodeproto.CrossMigrationSourceResult{}, provider.ErrInvalidTarget
	}
	if located.Backend.Power != domain.PowerStateStopped {
		return nodeproto.CrossMigrationSourceResult{}, provider.ErrProviderBusy
	}
	base := "/nodes/" + driver.nodeName + "/qemu/" + strconv.FormatUint(uint64(request.CurrentTarget.PVE.VMID), 10)
	config, err := driver.readGuestConfig(ctx, base+"/config")
	if err != nil {
		return nodeproto.CrossMigrationSourceResult{}, err
	}
	if config.Digest != request.ExpectedRevision {
		return nodeproto.CrossMigrationSourceResult{}, provider.ErrConfigChanged
	}
	if lock, err := config.configLock(); err != nil {
		return nodeproto.CrossMigrationSourceResult{}, err
	} else if lock != "" {
		return nodeproto.CrossMigrationSourceResult{}, provider.ErrProviderBusy
	}
	if pending, err := driver.hasPendingConfiguration(ctx, base+"/pending"); err != nil {
		return nodeproto.CrossMigrationSourceResult{}, err
	} else if pending {
		return nodeproto.CrossMigrationSourceResult{}, provider.ErrProviderBusy
	}
	if state, transition, err := driver.haState(ctx, domain.PVEGuestTypeQEMU,
		request.CurrentTarget.PVE.VMID); err != nil {
		return nodeproto.CrossMigrationSourceResult{}, err
	} else if state != "" || transition {
		return nodeproto.CrossMigrationSourceResult{}, provider.ErrProviderBusy
	}
	inspection, err := driver.inspectBackendAt(ctx, nodeproto.PVEBackendLocateRequest{
		GuestType: domain.PVEGuestTypeQEMU, VMID: request.CurrentTarget.PVE.VMID,
	}, driver.nodeName, domain.PowerStateStopped)
	if err != nil || inspection.ConfigurationDigest != request.ExpectedRevision {
		return nodeproto.CrossMigrationSourceResult{}, provider.ErrConfigChanged
	}
	portable, nvramBackend, nvramSize, err := pveCrossMigrationConfig(config, inspection, request.OS)
	if err != nil {
		return nodeproto.CrossMigrationSourceResult{}, errors.Join(provider.ErrCapabilityMissing, err)
	}
	volumes, err := pveCrossSourceVolumes(config)
	if err != nil {
		return nodeproto.CrossMigrationSourceResult{}, err
	}
	if err := driver.requireWriteReady(ctx); err != nil {
		return nodeproto.CrossMigrationSourceResult{}, err
	}
	onBoot, ok := config.boolField("onboot")
	if !ok {
		return nodeproto.CrossMigrationSourceResult{}, provider.ErrConfigChanged
	}
	disks := slices.Clone(request.Disks)
	inspectedByBackend := make(map[string]nodeproto.PVEImportDisk, len(inspection.Disks))
	for _, disk := range inspection.Disks {
		inspectedByBackend[disk.BackendObjectID] = disk
	}
	for index := range disks {
		observed, exists := inspectedByBackend[disks[index].PVEBackendObjectID]
		if !exists || observed.Role != disks[index].Role || observed.SizeBytes != disks[index].SizeBytes ||
			disks[index].Source.PVE == nil {
			return nodeproto.CrossMigrationSourceResult{}, provider.ErrConfigChanged
		}
		qos, err := config.diskQoS(observed.Device)
		if err != nil {
			return nodeproto.CrossMigrationSourceResult{}, errors.Join(provider.ErrCapabilityMissing, err)
		}
		disks[index].QoS = qos
		if disks[index].NativeDestination != nil {
			disks[index].NativeDestination.QoS = qos
		}
		path, err := driver.pveDataTransferPath(*disks[index].Source.PVE)
		if err != nil {
			return nodeproto.CrossMigrationSourceResult{}, err
		}
		manifest, err := driver.portable.ExportPortableVolume(ctx,
			disks[index].PVEBackendObjectID, path, disks[index].SizeBytes)
		if err != nil {
			return nodeproto.CrossMigrationSourceResult{}, err
		}
		manifest.ObjectID = disks[index].SourceVolumeID
		disks[index].Manifest = manifest
	}
	var nvram *nodeproto.CrossMigrationNVRAM
	if request.NVRAM != nil {
		if nvramBackend == "" || nvramSize == 0 || request.NVRAM.Source.PVE == nil {
			return nodeproto.CrossMigrationSourceResult{}, provider.ErrConfigChanged
		}
		path, err := driver.pveDataTransferPath(*request.NVRAM.Source.PVE)
		if err != nil {
			return nodeproto.CrossMigrationSourceResult{}, err
		}
		manifest, err := driver.portable.ExportPortableVolume(ctx, nvramBackend, path, nvramSize)
		if err != nil {
			return nodeproto.CrossMigrationSourceResult{}, err
		}
		manifest.ObjectID = "nvram"
		value := *request.NVRAM
		value.Manifest = manifest
		nvram = &value
	} else if nvramBackend != "" {
		return nodeproto.CrossMigrationSourceResult{}, provider.ErrConfigChanged
	}
	seed := request.Initialization
	seedValue, exists := config.stringField(initializationDisk)
	if !exists || !isInitializationDisk(seedValue) || seed.Source.PVE == nil {
		return nodeproto.CrossMigrationSourceResult{}, provider.ErrConfigChanged
	}
	seedBackend, _, _ := strings.Cut(seedValue, ",")
	seedSize, err := config.diskSize(initializationDisk)
	if err != nil || seedSize > domain.NativeCloudInitVolumeSize {
		return nodeproto.CrossMigrationSourceResult{}, provider.ErrConfigChanged
	}
	seedPath, err := driver.pveDataTransferPath(*seed.Source.PVE)
	if err != nil {
		return nodeproto.CrossMigrationSourceResult{}, err
	}
	seed.Manifest, err = driver.portable.ExportPortableVolume(ctx, seedBackend, seedPath, seedSize)
	if err != nil {
		return nodeproto.CrossMigrationSourceResult{}, err
	}
	seed.Manifest.ObjectID = "initialization"
	if onBoot {
		if !driver.schemaAvailable(ctx, "set", base+"/config") {
			return nodeproto.CrossMigrationSourceResult{}, provider.ErrCapabilityMissing
		}
		if _, err := driver.run(ctx, []string{"set", base + "/config", "--onboot", "0",
			"--digest", config.Digest, "--output-format", "json"}, nil); err != nil {
			return nodeproto.CrossMigrationSourceResult{}, err
		}
		config, err = driver.readGuestConfig(ctx, base+"/config")
		if err != nil {
			return nodeproto.CrossMigrationSourceResult{}, err
		}
		fenced, valid := config.boolField("onboot")
		if !valid || fenced {
			return nodeproto.CrossMigrationSourceResult{}, provider.ErrConfigChanged
		}
		inspection, err = driver.inspectBackendAt(ctx, nodeproto.PVEBackendLocateRequest{
			GuestType: domain.PVEGuestTypeQEMU, VMID: request.CurrentTarget.PVE.VMID,
		}, driver.nodeName, domain.PowerStateStopped)
		if err != nil || inspection.ConfigurationDigest != config.Digest {
			return nodeproto.CrossMigrationSourceResult{}, provider.ErrConfigChanged
		}
	}
	result := nodeproto.CrossMigrationSourceResult{
		Initialization:    seed,
		ParentOperationID: request.ParentOperationID, CurrentTarget: request.CurrentTarget,
		CurrentGeneration: request.CurrentGeneration, ReplacementTarget: request.ReplacementTarget,
		Configuration: portable, SourceRevision: config.Digest, Disks: disks, NVRAM: nvram,
		PVEVolumes: volumes,
	}
	if result.Validate() != nil {
		return nodeproto.CrossMigrationSourceResult{}, fmt.Errorf("PVE cross-Provider source result is invalid")
	}
	return result, nil
}

func pveCrossSourceVolumes(config guestConfigView) ([]string, error) {
	var volumes []string
	for device := range config.Fields {
		if !pveQEMUDiskPattern.MatchString(device) && !pveUnusedDiskPattern.MatchString(device) && device != "efidisk0" {
			continue
		}
		value, ok := config.stringField(device)
		object, _, _ := strings.Cut(value, ",")
		if ok && (object == "none" || object == "cdrom") {
			continue
		}
		if !ok || !pveManagedVolumePattern.MatchString(object) || strings.Contains(object, "..") {
			return nil, provider.ErrConfigChanged
		}
		volumes = append(volumes, object)
	}
	slices.Sort(volumes)
	return slices.Compact(volumes), nil
}

func pveCrossMigrationConfig(config guestConfigView, inspection nodeproto.PVEBackendInspection,
	osContract domain.GuestImageContract) (nodeproto.CrossMigrationConfig, string, domain.Bytes, error) {
	if inspection.Spec.PVEQEMU == nil || osContract.Validate() != nil {
		return nodeproto.CrossMigrationConfig{}, "", 0, fmt.Errorf("PVE source OS contract is unavailable")
	}
	arch, archOK := config.qemuArchitecture()
	bios, biosOK := config.stringField("bios")
	machine, machineOK := config.stringField("machine")
	if value, _, found := strings.Cut(machine, ","); found {
		machine = value
	}
	if value, found := strings.CutPrefix(machine, "type="); found {
		machine = value
	}
	family := machine
	if family == "pc" {
		family = "i440fx"
	}
	if !archOK || !biosOK || !machineOK || arch != osContract.Architecture ||
		(arch == "x86_64" && family != "q35") || (arch == "aarch64" && family != "virt") {
		return nodeproto.CrossMigrationConfig{}, "", 0, fmt.Errorf("PVE machine ABI is not portable")
	}
	wantedBIOS := "seabios"
	if osContract.Firmware.Type == "uefi" {
		wantedBIOS = "ovmf"
	}
	if bios != wantedBIOS {
		return nodeproto.CrossMigrationConfig{}, "", 0, fmt.Errorf("PVE firmware differs from image contract")
	}
	if _, exists := config.Fields["tpmstate0"]; exists || pveCrossMigrationHasMedia(config) {
		return nodeproto.CrossMigrationConfig{}, "", 0, fmt.Errorf("PVE TPM or mounted media is not portable")
	}
	system := slices.IndexFunc(inspection.Disks, func(disk nodeproto.PVEImportDisk) bool { return disk.Role == "system" })
	if system < 0 || inspection.Disks[system].Device != "scsi0" {
		return nodeproto.CrossMigrationConfig{}, "", 0, fmt.Errorf("PVE system disk is not canonical VirtIO SCSI")
	}
	policy, err := pveCrossMigrationDiskPolicy(config, inspection.Disks[system].Device)
	if err != nil {
		return nodeproto.CrossMigrationConfig{}, "", 0, err
	}
	for _, disk := range inspection.Disks {
		if !strings.HasPrefix(disk.Device, "scsi") {
			return nodeproto.CrossMigrationConfig{}, "", 0, fmt.Errorf("PVE disk bus is not portable")
		}
	}
	balloon, balloonOK := config.uintField("balloon")
	if !balloonOK {
		return nodeproto.CrossMigrationConfig{}, "", 0, fmt.Errorf("PVE balloon policy is invalid")
	}
	hardware := domain.QEMUHardwarePolicy{MachineFamily: family, Balloon: balloon != 0, SystemDisk: policy}
	portable := nodeproto.CrossMigrationConfig{
		Name: inspection.Spec.Name, Description: inspection.Spec.PVEQEMU.QEMU.Description,
		Tags: slices.Clone(inspection.Spec.PVEQEMU.QEMU.Tags), Architecture: arch,
		MachineFamily: family, VCPUs: inspection.Spec.PVEQEMU.QEMU.VCPUs,
		MemoryBytes: inspection.Spec.PVEQEMU.QEMU.MemoryBytes, CPUType: inspection.Spec.PVEQEMU.QEMU.CPUType,
		OnBoot: inspection.Spec.PVEQEMU.QEMU.OnBoot, GuestAgent: inspection.Spec.PVEQEMU.QEMU.GuestAgent,
		Hardware: hardware, OS: osContract,
	}
	if portable.Validate() != nil {
		return nodeproto.CrossMigrationConfig{}, "", 0, fmt.Errorf("PVE source configuration is outside the portable ABI")
	}
	cloudInit := false
	for name, raw := range config.Fields {
		if !pveQEMUDiskPattern.MatchString(name) {
			continue
		}
		var value string
		if json.Unmarshal(raw, &value) == nil && isInitializationDisk(value) {
			cloudInit = true
		}
	}
	if !cloudInit {
		return nodeproto.CrossMigrationConfig{}, "", 0, fmt.Errorf("PVE cloud-init device is absent")
	}
	if osContract.Firmware.Type != "uefi" {
		return portable, "", 0, nil
	}
	raw, exists := config.Fields["efidisk0"]
	if !exists {
		return nodeproto.CrossMigrationConfig{}, "", 0, fmt.Errorf("PVE UEFI variable disk is absent")
	}
	var value string
	if json.Unmarshal(raw, &value) != nil {
		return nodeproto.CrossMigrationConfig{}, "", 0, fmt.Errorf("PVE UEFI variable disk is invalid")
	}
	parts := strings.Split(value, ",")
	backend := strings.TrimSpace(parts[0])
	size := domain.Bytes(0)
	secureBoot := false
	for _, part := range parts[1:] {
		key, setting, found := strings.Cut(strings.TrimSpace(part), "=")
		if !found {
			continue
		}
		switch key {
		case "size":
			size, err = parsePVESize(setting)
		case "pre-enrolled-keys":
			secureBoot = setting == "1"
		}
	}
	if !pveManagedVolumePattern.MatchString(backend) || size == 0 || err != nil ||
		secureBoot != osContract.Firmware.SecureBoot {
		return nodeproto.CrossMigrationConfig{}, "", 0, fmt.Errorf("PVE UEFI variable disk differs from image contract")
	}
	return portable, backend, size, nil
}

func pveCrossMigrationHasMedia(config guestConfigView) bool {
	for name, raw := range config.Fields {
		if !pveQEMUDiskPattern.MatchString(name) {
			continue
		}
		var value string
		if json.Unmarshal(raw, &value) != nil || !strings.Contains(value, "media=cdrom") {
			continue
		}
		if !strings.Contains(value, "cloudinit") {
			return true
		}
	}
	return false
}

func pveCrossMigrationDiskPolicy(config guestConfigView, device string) (domain.QEMUDiskPolicy, error) {
	raw, exists := config.Fields[device]
	if !exists {
		return domain.QEMUDiskPolicy{}, fmt.Errorf("PVE system disk is absent")
	}
	var value string
	if json.Unmarshal(raw, &value) != nil {
		return domain.QEMUDiskPolicy{}, fmt.Errorf("PVE system disk is invalid")
	}
	options := make(map[string]string)
	for _, part := range strings.Split(value, ",")[1:] {
		key, setting, found := strings.Cut(strings.TrimSpace(part), "=")
		if found {
			options[key] = setting
		}
	}
	policy := domain.QEMUDiskPolicy{Bus: "scsi", Cache: options["cache"], IO: options["aio"],
		Discard: options["discard"] == "on", SSD: options["ssd"] == "1", IOThread: options["iothread"] == "1"}
	scsi, scsiOK := config.stringField("scsihw")
	if policy.Validate() != nil || !scsiOK || policy.IOThread && scsi != "virtio-scsi-single" ||
		!policy.IOThread && scsi != "virtio-scsi-pci" {
		return domain.QEMUDiskPolicy{}, fmt.Errorf("PVE VirtIO SCSI policy is not portable")
	}
	return policy, nil
}

// PrepareCrossMigrationDestination reserves only operation-owned transfer
// spools. No VM is created until every manifest has been committed.
func (driver *Driver) PrepareCrossMigrationDestination(ctx context.Context,
	request nodeproto.CrossMigrationDestinationRequest) (nodeproto.CrossMigrationEndpointResult, error) {
	if request.PVE == nil || request.Source.ReplacementTarget.PVE == nil ||
		request.Source.ReplacementTarget.PVE.GuestType != domain.PVEGuestTypeQEMU ||
		requestValidateCrossDestination(request, nodeproto.MethodCrossMigrationDestinationPrepare) != nil {
		return nodeproto.CrossMigrationEndpointResult{}, provider.ErrInvalidTarget
	}
	located, err := driver.LocateBackend(ctx, nodeproto.PVEBackendLocateRequest{GuestType: domain.PVEGuestTypeQEMU,
		VMID: request.Source.ReplacementTarget.PVE.VMID})
	if err != nil {
		return nodeproto.CrossMigrationEndpointResult{}, err
	}
	if located.Exists {
		return nodeproto.CrossMigrationEndpointResult{}, provider.ErrOwnershipConflict
	}
	if err := driver.ensurePVETransferSpool(*request.Source.Initialization.Destination.PVE,
		request.Source.Initialization.Manifest.SizeBytes); err != nil {
		return nodeproto.CrossMigrationEndpointResult{}, err
	}
	for _, disk := range request.Source.Disks {
		if disk.Destination.PVE == nil {
			return nodeproto.CrossMigrationEndpointResult{}, provider.ErrInvalidTarget
		}
		if err := driver.ensurePVETransferSpool(*disk.Destination.PVE, disk.Manifest.SizeBytes); err != nil {
			return nodeproto.CrossMigrationEndpointResult{}, err
		}
	}
	if request.Source.NVRAM != nil {
		if request.Source.NVRAM.Destination.PVE == nil {
			return nodeproto.CrossMigrationEndpointResult{}, provider.ErrInvalidTarget
		}
		if err := driver.ensurePVETransferSpool(*request.Source.NVRAM.Destination.PVE,
			request.Source.NVRAM.Manifest.SizeBytes); err != nil {
			return nodeproto.CrossMigrationEndpointResult{}, err
		}
	}
	return pveCrossEndpoint(request.Source, false, true, "", nil), nil
}

func (driver *Driver) ensurePVETransferSpool(object nodeproto.PVEDataTransferObject, size domain.Bytes) error {
	path, err := driver.pveDataTransferPath(object)
	if err != nil || size == 0 || size > 1<<50 {
		return provider.ErrInvalidTarget
	}
	if err := os.MkdirAll(driver.transferRoot, 0o700); err != nil {
		return err
	}
	file, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE|os.O_EXCL|unix.O_NOFOLLOW, 0o600)
	if errors.Is(err, os.ErrExist) {
		info, statErr := os.Lstat(path)
		if statErr != nil || !info.Mode().IsRegular() || info.Size() != int64(size) {
			return provider.ErrOwnershipConflict
		}
		return nil
	}
	if err != nil {
		return err
	}
	if err := file.Truncate(int64(size)); err != nil {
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

// ActivateCrossMigrationDestination imports verified spools, starts the exact
// VMID, and returns a post-start configuration readback.
func (driver *Driver) ActivateCrossMigrationDestination(ctx context.Context,
	request nodeproto.CrossMigrationDestinationRequest) (result nodeproto.CrossMigrationEndpointResult, err error) {
	if request.PVE == nil || request.Source.ReplacementTarget.PVE == nil ||
		requestValidateCrossDestination(request, nodeproto.MethodCrossMigrationDestinationActivate) != nil {
		return nodeproto.CrossMigrationEndpointResult{}, provider.ErrInvalidTarget
	}
	for _, disk := range request.Source.Disks {
		path, err := driver.pveDataTransferPath(*disk.Destination.PVE)
		if err != nil {
			return nodeproto.CrossMigrationEndpointResult{}, err
		}
		manifest, err := inspectPortableSpool(ctx, path, disk.Manifest.ObjectID, disk.Manifest.SizeBytes)
		if err != nil || manifest.Digest != disk.Manifest.Digest {
			return nodeproto.CrossMigrationEndpointResult{}, provider.ErrConfigChanged
		}
	}
	if request.Source.NVRAM != nil {
		path, err := driver.pveDataTransferPath(*request.Source.NVRAM.Destination.PVE)
		if err != nil {
			return nodeproto.CrossMigrationEndpointResult{}, err
		}
		manifest, err := inspectPortableSpool(ctx, path, "nvram", request.Source.NVRAM.Manifest.SizeBytes)
		if err != nil || manifest.Digest != request.Source.NVRAM.Manifest.Digest {
			return nodeproto.CrossMigrationEndpointResult{}, provider.ErrConfigChanged
		}
	}
	target := request.Source.ReplacementTarget
	located, err := driver.LocateBackend(ctx, nodeproto.PVEBackendLocateRequest{GuestType: domain.PVEGuestTypeQEMU,
		VMID: target.PVE.VMID})
	if err != nil {
		return nodeproto.CrossMigrationEndpointResult{}, err
	}
	if located.Exists {
		return nodeproto.CrossMigrationEndpointResult{}, provider.ErrOwnershipConflict
	}
	if err := driver.requireIsolation(ctx, domain.PVEGuestTypeQEMU); err != nil {
		return nodeproto.CrossMigrationEndpointResult{}, err
	}
	if err := driver.createCrossMigrationVM(ctx, request); err != nil {
		return nodeproto.CrossMigrationEndpointResult{}, err
	}
	defer func() {
		if err != nil {
			err = errors.Join(provider.ErrWriteUncertain, err)
		}
	}()
	destination, err := driver.inspectCrossMigrationDestination(ctx, request.Source.ParentOperationID,
		target, request.Source.CurrentGeneration+1)
	if err != nil {
		return nodeproto.CrossMigrationEndpointResult{}, err
	}
	if destination.power == domain.PowerStateStopped {
		base := "/nodes/" + driver.nodeName + "/qemu/" + strconv.FormatUint(uint64(target.PVE.VMID), 10)
		if err := driver.ensurePVEIsolation(ctx, base, request.PVE.NICs); err != nil {
			return nodeproto.CrossMigrationEndpointResult{}, err
		}
		if err := driver.initializeCrossMigration(ctx, request, base); err != nil {
			return nodeproto.CrossMigrationEndpointResult{}, err
		}
		raw, err := driver.submit(ctx, []string{"create", base + "/status/start", "--output-format", "json"})
		if err != nil {
			return nodeproto.CrossMigrationEndpointResult{}, err
		}
		upid, err := decodeUPID(raw)
		if err != nil || driver.waitCrossMigrationTask(ctx, upid) != nil {
			return nodeproto.CrossMigrationEndpointResult{}, fmt.Errorf("PVE cross-Provider target start is uncertain")
		}
	}
	destination, err = driver.inspectCrossMigrationDestination(ctx, request.Source.ParentOperationID,
		target, request.Source.CurrentGeneration+1)
	if err != nil {
		return nodeproto.CrossMigrationEndpointResult{}, err
	}
	if destination.power != domain.PowerStateRunning || !destination.initialized {
		return nodeproto.CrossMigrationEndpointResult{}, provider.ErrProviderBusy
	}
	inspection, err := destination.config.backendInspection(nodeproto.PVEBackendLocateRequest{
		GuestType: domain.PVEGuestTypeQEMU, VMID: target.PVE.VMID}, driver.nodeName, destination.power)
	if err != nil {
		return nodeproto.CrossMigrationEndpointResult{}, err
	}
	providerResult, err := pveCrossObservedProvision(request.Source.Disks, inspection)
	if err != nil {
		return nodeproto.CrossMigrationEndpointResult{}, err
	}
	return pveCrossEndpoint(request.Source, true, false,
		inspection.ConfigurationDigest, &providerResult), nil
}

func (driver *Driver) createCrossMigrationVM(ctx context.Context,
	request nodeproto.CrossMigrationDestinationRequest) error {
	config, target := request.Source.Configuration, request.Source.ReplacementTarget
	cpu, ok := pveCPUModel(config.CPUType)
	if !ok {
		return provider.ErrCapabilityMissing
	}
	tags := strings.Join(append(slices.Clone(config.Tags), crossMigrationTag(request.Source.ParentOperationID,
		target, request.Source.CurrentGeneration+1)), ";")
	bios := "seabios"
	if config.OS.Firmware.Type == "uefi" {
		bios = "ovmf"
	}
	arguments := []string{"create", "/nodes/" + driver.nodeName + "/qemu",
		"--vmid", strconv.FormatUint(uint64(target.PVE.VMID), 10), "--name", config.Name,
		"--description", config.Description, "--tags", tags, "--cores", strconv.FormatUint(uint64(config.VCPUs), 10),
		"--sockets", "1", "--memory", strconv.FormatUint(uint64(config.MemoryBytes)/(1<<20), 10),
		"--cpu", cpu, "--agent", "enabled=1", "--onboot", strconv.Itoa(boolNumber(config.OnBoot)),
		"--arch", config.Architecture, "--bios", bios, "--machine", config.MachineFamily,
		"--balloon", strconv.FormatUint(uint64(crossMigrationBalloon(config))/(1<<20), 10),
		"--scsihw", crossMigrationSCSIController(config.Hardware.SystemDisk),
	}
	disks := slices.Clone(request.Source.Disks)
	slices.SortFunc(disks, func(left, right nodeproto.CrossMigrationDisk) int {
		return int(left.DeviceIndex) - int(right.DeviceIndex)
	})
	for _, disk := range disks {
		if disk.DeviceIndex >= 30 {
			return provider.ErrCapabilityMissing
		}
		path, err := driver.pveDataTransferPath(*disk.Destination.PVE)
		if err != nil {
			return err
		}
		value, err := crossPVEDiskImportValue(request.PVE.Storage, path, config.Hardware.SystemDisk, disk.QoS)
		if err != nil {
			return err
		}
		arguments = append(arguments, "--scsi"+strconv.Itoa(int(disk.DeviceIndex)), value)
	}
	arguments = append(arguments, "--"+initializationDisk, newInitializationDisk(request.PVE.Storage))
	if request.Source.NVRAM != nil {
		path, err := driver.pveDataTransferPath(*request.Source.NVRAM.Destination.PVE)
		if err != nil {
			return err
		}
		value := request.PVE.Storage + ":0,import-from=" + path + ",efitype=4m"
		if config.OS.Firmware.SecureBoot {
			value += ",pre-enrolled-keys=1"
		}
		arguments = append(arguments, "--efidisk0", value)
	}
	arguments = appendProvisionNICs(arguments, domain.PVEGuestTypeQEMU, request.PVE.NICs, guestConfigView{}, nil)
	arguments = append(arguments, "--output-format", "json")
	raw, err := driver.submit(ctx, arguments)
	if err != nil {
		return errors.Join(provider.ErrWriteUncertain, err)
	}
	upid, err := decodeUPID(raw)
	if err != nil {
		return errors.Join(provider.ErrWriteUncertain, err)
	}
	if err := driver.waitCrossMigrationTask(ctx, upid); err != nil {
		return errors.Join(provider.ErrWriteUncertain, err)
	}
	return nil
}

// The receipt is part of the create request, so a lost response does not lose
// destination identity. Ordinary configuration may remove it only after the
// migration releases the Server lock; it is not the VM's permanent identity.
func crossMigrationTag(operationID domain.OperationID, target nodeproto.ServerTarget, generation uint64) string {
	digest := sha256.Sum256(fmt.Appendf(nil, "%s\n%s\n%s\n%d\n%d", operationID,
		target.ServerID, target.IncarnationID, target.PVE.VMID, generation))
	return domain.PVEMigrationTagPrefix + strings.ToLower(base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(digest[:]))
}

func (config guestConfigView) crossMigrationInitialized(operationID domain.OperationID,
	target nodeproto.ServerTarget, generation uint64) (bool, error) {
	wanted := crossMigrationTag(operationID, target, generation)
	found, initialized := false, false
	for tag := range strings.SplitSeq(config.Tags, ";") {
		if !strings.HasPrefix(tag, domain.PVEMigrationTagPrefix) {
			continue
		}
		if tag != wanted && tag != wanted+"_ready" || found {
			return false, provider.ErrOwnershipConflict
		}
		found = true
		initialized = tag == wanted+"_ready"
	}
	if !found {
		return false, provider.ErrOwnershipConflict
	}
	return initialized, nil
}

type crossMigrationDestination struct {
	config      guestConfigView
	power       domain.PowerState
	initialized bool
}

func (driver *Driver) inspectCrossMigrationDestination(ctx context.Context, operationID domain.OperationID,
	target nodeproto.ServerTarget, generation uint64) (crossMigrationDestination, error) {
	request := nodeproto.PVEBackendLocateRequest{GuestType: domain.PVEGuestTypeQEMU, VMID: target.PVE.VMID}
	located, err := driver.LocateBackend(ctx, request)
	if err != nil {
		return crossMigrationDestination{}, err
	}
	if !located.Exists || located.NodeName != driver.nodeName || located.Backend == nil {
		return crossMigrationDestination{}, provider.ErrOwnershipConflict
	}
	base := "/nodes/" + driver.nodeName + "/qemu/" + strconv.FormatUint(uint64(target.PVE.VMID), 10)
	config, err := driver.readGuestConfig(ctx, base+"/config")
	if err != nil {
		return crossMigrationDestination{}, err
	}
	initialized, err := config.crossMigrationInitialized(operationID, target, generation)
	if err != nil {
		return crossMigrationDestination{}, err
	}
	if lock, err := config.configLock(); err != nil {
		return crossMigrationDestination{}, err
	} else if lock != "" {
		return crossMigrationDestination{}, provider.ErrProviderBusy
	}
	return crossMigrationDestination{config: config, power: located.Backend.Power, initialized: initialized}, nil
}

func crossMigrationBalloon(config nodeproto.CrossMigrationConfig) domain.Bytes {
	if config.Hardware.Balloon {
		return config.MemoryBytes
	}
	return 0
}

func crossMigrationSCSIController(policy domain.QEMUDiskPolicy) string {
	if policy.IOThread {
		return "virtio-scsi-single"
	}
	return "virtio-scsi-pci"
}

func crossPVEDiskImportValue(storage, path string, policy domain.QEMUDiskPolicy,
	qos domain.BlockIOPolicy) (string, error) {
	if !pveStorageIDPattern.MatchString(storage) || !validPVETransferSpoolPath(path) ||
		policy.Validate() != nil || qos.Validate() != nil || uint64(qos.ReadBPS)%(128<<10) != 0 ||
		uint64(qos.WriteBPS)%(128<<10) != 0 {
		return "", provider.ErrInvalidTarget
	}
	parts := []string{storage + ":0", "import-from=" + path, "cache=" + policy.Cache, "aio=" + policy.IO}
	if policy.Discard {
		parts = append(parts, "discard=on")
	}
	if policy.SSD {
		parts = append(parts, "ssd=1")
	}
	if policy.IOThread {
		parts = append(parts, "iothread=1")
	}
	if qos.ReadBPS != 0 {
		parts = append(parts, "bps_rd="+strconv.FormatUint(uint64(qos.ReadBPS), 10))
	}
	if qos.WriteBPS != 0 {
		parts = append(parts, "bps_wr="+strconv.FormatUint(uint64(qos.WriteBPS), 10))
	}
	if qos.ReadIOPS != 0 {
		parts = append(parts, "iops_rd="+strconv.FormatUint(qos.ReadIOPS, 10))
	}
	if qos.WriteIOPS != 0 {
		parts = append(parts, "iops_wr="+strconv.FormatUint(qos.WriteIOPS, 10))
	}
	return strings.Join(parts, ","), nil
}

func (driver *Driver) waitCrossMigrationTask(ctx context.Context, upid string) error {
	for {
		task, err := driver.TaskStatus(ctx, upid)
		if err != nil {
			return err
		}
		if task.Complete {
			if !task.Succeeded {
				return fmt.Errorf("PVE cross-Provider task failed")
			}
			return nil
		}
		timer := time.NewTimer(500 * time.Millisecond)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
	}
}

func pveCrossEndpoint(source nodeproto.CrossMigrationSourceResult, running, staged bool,
	revision string, provision *nodeproto.PVEProvisionResult) nodeproto.CrossMigrationEndpointResult {
	power := domain.PowerStateStopped
	if running {
		power = domain.PowerStateRunning
	}
	objects := make([]string, len(source.Disks))
	for index, disk := range source.Disks {
		objects[index] = disk.DestinationVolumeID
	}
	return nodeproto.CrossMigrationEndpointResult{ParentOperationID: source.ParentOperationID,
		Target: source.ReplacementTarget, Generation: source.CurrentGeneration + 1,
		Power: power, ConfigurationDigest: revision, Running: running, Staged: staged,
		VolumeObjectIDs: objects, PVEProvision: provision}
}

// ObserveCrossMigration reports only source-current, destination-staged, or
// destination-running facts. It never starts or deletes a VM.
func (driver *Driver) ObserveCrossMigration(ctx context.Context,
	request nodeproto.CrossMigrationObserveRequest) (nodeproto.CrossMigrationEndpointResult, error) {
	if request.Validate() != nil || request.Target.PVE == nil {
		return nodeproto.CrossMigrationEndpointResult{}, provider.ErrInvalidTarget
	}
	located, err := driver.LocateBackend(ctx, nodeproto.PVEBackendLocateRequest{
		GuestType: domain.PVEGuestTypeQEMU, VMID: request.Target.PVE.VMID})
	if err != nil {
		return nodeproto.CrossMigrationEndpointResult{}, err
	}
	if request.Role == nodeproto.DataTransferSource {
		if !located.Exists {
			if err := driver.confirmCrossPVEVolumesRemoved(ctx, request.Target, request.Role, request.PVEVolumes, request.PVEStorage); err != nil {
				return nodeproto.CrossMigrationEndpointResult{}, err
			}
			return nodeproto.CrossMigrationEndpointResult{ParentOperationID: request.ParentOperationID,
				Target: request.Target, Generation: request.Generation,
				Power: domain.PowerStateStopped, Removed: true}, nil
		}
		inspection, err := driver.InspectBackend(ctx, nodeproto.PVEBackendLocateRequest{
			GuestType: domain.PVEGuestTypeQEMU, VMID: request.Target.PVE.VMID})
		if err != nil || inspection.ConfigurationDigest != request.ExpectedRevision {
			return nodeproto.CrossMigrationEndpointResult{}, provider.ErrConfigChanged
		}
		running := inspection.Power == domain.PowerStateRunning
		staged := inspection.Power == domain.PowerStateStopped
		if !running && !staged {
			return nodeproto.CrossMigrationEndpointResult{}, provider.ErrProviderBusy
		}
		return nodeproto.CrossMigrationEndpointResult{ParentOperationID: request.ParentOperationID,
			Target: request.Target, Generation: request.Generation, Power: inspection.Power,
			ConfigurationDigest: inspection.ConfigurationDigest, Running: running, Staged: staged}, nil
	}
	if located.Exists {
		destination, err := driver.inspectCrossMigrationDestination(ctx, request.ParentOperationID,
			request.Target, request.Generation)
		if err != nil {
			return nodeproto.CrossMigrationEndpointResult{}, err
		}
		if request.ExpectedRevision != "" && destination.config.Digest != request.ExpectedRevision {
			return nodeproto.CrossMigrationEndpointResult{}, provider.ErrConfigChanged
		}
		running := destination.power == domain.PowerStateRunning
		staged := destination.power == domain.PowerStateStopped
		if !running && !staged {
			return nodeproto.CrossMigrationEndpointResult{}, provider.ErrProviderBusy
		}
		result := nodeproto.CrossMigrationEndpointResult{ParentOperationID: request.ParentOperationID,
			Target: request.Target, Generation: request.Generation, Power: destination.power,
			ConfigurationDigest: destination.config.Digest, Running: running, Staged: staged}
		if !destination.initialized {
			if running {
				return nodeproto.CrossMigrationEndpointResult{}, provider.ErrConfigChanged
			}
			return result, nil
		}
		inspection, err := destination.config.backendInspection(nodeproto.PVEBackendLocateRequest{
			GuestType: domain.PVEGuestTypeQEMU, VMID: request.Target.PVE.VMID}, driver.nodeName, destination.power)
		if err != nil {
			return nodeproto.CrossMigrationEndpointResult{}, err
		}
		provision, err := pveCrossObservedProvision(request.Disks, inspection)
		if err != nil {
			return nodeproto.CrossMigrationEndpointResult{}, err
		}
		result.PVEProvision = &provision
		result.VolumeObjectIDs = make([]string, len(request.Disks))
		for index, disk := range request.Disks {
			result.VolumeObjectIDs[index] = disk.DestinationVolumeID
		}
		return result, nil
	}
	if err := driver.confirmCrossPVEVolumesRemoved(ctx, request.Target, request.Role, request.PVEVolumes, request.PVEStorage); err != nil {
		return nodeproto.CrossMigrationEndpointResult{}, err
	}
	present := 0
	for _, disk := range request.Disks {
		if disk.Destination.PVE == nil {
			return nodeproto.CrossMigrationEndpointResult{}, provider.ErrInvalidTarget
		}
		path, err := driver.pveDataTransferPath(*disk.Destination.PVE)
		if err != nil {
			return nodeproto.CrossMigrationEndpointResult{}, err
		}
		exists, err := portableSpoolPresent(path, disk.Manifest.SizeBytes)
		if err != nil {
			return nodeproto.CrossMigrationEndpointResult{}, provider.ErrConfigChanged
		}
		if !exists {
			continue
		}
		present++
	}
	if request.NVRAM != nil {
		if request.NVRAM.Destination.PVE == nil {
			return nodeproto.CrossMigrationEndpointResult{}, provider.ErrInvalidTarget
		}
		path, err := driver.pveDataTransferPath(*request.NVRAM.Destination.PVE)
		if err != nil {
			return nodeproto.CrossMigrationEndpointResult{}, err
		}
		exists, err := portableSpoolPresent(path, request.NVRAM.Manifest.SizeBytes)
		if err != nil {
			return nodeproto.CrossMigrationEndpointResult{}, provider.ErrConfigChanged
		}
		if exists {
			present++
		}
	}
	if present == 0 {
		return nodeproto.CrossMigrationEndpointResult{ParentOperationID: request.ParentOperationID,
			Target: request.Target, Generation: request.Generation,
			Power: domain.PowerStateStopped, Removed: true}, nil
	}
	return nodeproto.CrossMigrationEndpointResult{ParentOperationID: request.ParentOperationID,
		Target: request.Target, Generation: request.Generation, Power: domain.PowerStateStopped, Staged: true}, nil
}

func portableSpoolPresent(path string, size domain.Bytes) (bool, error) {
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil || !info.Mode().IsRegular() || info.Size() != int64(size) {
		return false, provider.ErrConfigChanged
	}
	return true, nil
}

func pveCrossObservedProvision(disks []nodeproto.CrossMigrationDisk,
	inspection nodeproto.PVEBackendInspection) (nodeproto.PVEProvisionResult, error) {
	byDevice := make(map[string]nodeproto.PVEImportDisk, len(inspection.Disks))
	for _, disk := range inspection.Disks {
		byDevice[disk.Device] = disk
	}
	ordered := slices.Clone(disks)
	slices.SortFunc(ordered, func(left, right nodeproto.CrossMigrationDisk) int {
		return int(left.DeviceIndex) - int(right.DeviceIndex)
	})
	var result nodeproto.PVEProvisionResult
	for _, disk := range ordered {
		observed, exists := byDevice["scsi"+strconv.Itoa(int(disk.DeviceIndex))]
		if !exists || observed.Role != disk.Role || observed.SizeBytes != disk.SizeBytes {
			return nodeproto.PVEProvisionResult{}, provider.ErrConfigChanged
		}
		if disk.Role == "system" {
			result.SystemVolumeBackendID = observed.BackendObjectID
		} else {
			result.DataVolumeBackendIDs = append(result.DataVolumeBackendIDs, observed.BackendObjectID)
		}
	}
	if result.Validate() != nil {
		return nodeproto.PVEProvisionResult{}, provider.ErrConfigChanged
	}
	return result, nil
}

// CleanupCrossMigration removes the exact revision-bound PVE endpoint.
// Temporary transfer files have a separate housekeeping lifetime.
func (driver *Driver) CleanupCrossMigration(ctx context.Context,
	request nodeproto.CrossMigrationCleanupRequest) (nodeproto.CrossMigrationEndpointResult, error) {
	if request.Validate() != nil || request.Target.PVE == nil {
		return nodeproto.CrossMigrationEndpointResult{}, provider.ErrInvalidTarget
	}
	located, err := driver.LocateBackend(ctx, nodeproto.PVEBackendLocateRequest{
		GuestType: domain.PVEGuestTypeQEMU, VMID: request.Target.PVE.VMID})
	if err != nil {
		return nodeproto.CrossMigrationEndpointResult{}, err
	}
	if located.Exists {
		if located.Backend == nil || located.Backend.Power != domain.PowerStateStopped {
			return nodeproto.CrossMigrationEndpointResult{}, provider.ErrProviderBusy
		}
		var revision string
		if request.Role == nodeproto.DataTransferDestination {
			destination, readErr := driver.inspectCrossMigrationDestination(ctx, request.ParentOperationID,
				request.Target, request.Generation)
			if readErr != nil {
				return nodeproto.CrossMigrationEndpointResult{}, readErr
			}
			revision = destination.config.Digest
		} else {
			inspection, readErr := driver.InspectBackend(ctx, nodeproto.PVEBackendLocateRequest{
				GuestType: domain.PVEGuestTypeQEMU, VMID: request.Target.PVE.VMID})
			if readErr != nil {
				return nodeproto.CrossMigrationEndpointResult{}, readErr
			}
			revision = inspection.ConfigurationDigest
		}
		if revision != request.ExpectedRevision {
			return nodeproto.CrossMigrationEndpointResult{}, provider.ErrConfigChanged
		}
		task, err := driver.StartLifecycle(ctx, nodeproto.MethodServerDestroy, request.Target, request.Generation)
		if err != nil {
			return nodeproto.CrossMigrationEndpointResult{}, err
		}
		if task.Complete {
			if !task.Succeeded {
				return nodeproto.CrossMigrationEndpointResult{}, fmt.Errorf("PVE cross-Provider cleanup failed")
			}
		} else if err := driver.waitCrossMigrationTask(ctx, task.Reference); err != nil {
			return nodeproto.CrossMigrationEndpointResult{}, errors.Join(provider.ErrWriteUncertain, err)
		}
		located, err = driver.LocateBackend(ctx, nodeproto.PVEBackendLocateRequest{
			GuestType: domain.PVEGuestTypeQEMU, VMID: request.Target.PVE.VMID})
		if err != nil {
			return nodeproto.CrossMigrationEndpointResult{}, errors.Join(provider.ErrWriteUncertain, err)
		}
		if located.Exists {
			return nodeproto.CrossMigrationEndpointResult{}, provider.ErrWriteUncertain
		}
	}
	if err := driver.confirmCrossPVEVolumesRemoved(ctx, request.Target, request.Role, request.PVEVolumes, request.PVEStorage); err != nil {
		return nodeproto.CrossMigrationEndpointResult{}, errors.Join(provider.ErrWriteUncertain, err)
	}
	return nodeproto.CrossMigrationEndpointResult{ParentOperationID: request.ParentOperationID,
		Target: request.Target, Generation: request.Generation,
		Power: domain.PowerStateStopped, Removed: true}, nil
}

// Config absence does not prove disk removal: PVE can remove a config after a volume deletion warning.
func (driver *Driver) confirmCrossPVEVolumesRemoved(ctx context.Context, target nodeproto.ServerTarget,
	role nodeproto.DataTransferRole, volumes []string, storage string) error {
	if role == nodeproto.DataTransferSource {
		if len(volumes) == 0 {
			return provider.ErrConfigChanged
		}
		for _, volume := range volumes {
			storage, _, _ := strings.Cut(volume, ":")
			exists, err := driver.pveStorageVolumeExists(ctx, storage, volume)
			if err != nil {
				return err
			}
			if exists {
				return fmt.Errorf("%w: PVE source volume %s remains", provider.ErrWriteUncertain, volume)
			}
		}
		return nil
	}
	// Every destination disk, including initialization and EFI, is created in the selected storage.
	raw, err := driver.run(ctx, []string{"get", "/nodes/" + driver.nodeName + "/storage/" + storage + "/content",
		"--content", "images", "--vmid", strconv.FormatUint(uint64(target.PVE.VMID), 10), "--output-format", "json"}, nil)
	if err != nil {
		return err
	}
	var contents []json.RawMessage
	if decodeData(raw, &contents) != nil || contents == nil {
		return fmt.Errorf("PVE destination storage content response is invalid")
	}
	if len(contents) != 0 {
		return fmt.Errorf("%w: PVE destination volumes remain", provider.ErrWriteUncertain)
	}
	return nil
}

// requestValidateCrossDestination keeps the Node protocol validator private
// to nodeproto while still requiring every Provider entry point to re-run it.
func requestValidateCrossDestination(request nodeproto.CrossMigrationDestinationRequest,
	method nodeproto.Method) error {
	digest, err := nodeproto.CrossMigrationDestinationInputDigest(method, request)
	if err != nil || digest == "" {
		return provider.ErrInvalidTarget
	}
	return nil
}
