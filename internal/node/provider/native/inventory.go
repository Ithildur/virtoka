package native

import (
	"context"
	"fmt"
	"net"
	"path/filepath"
	"slices"
	"strings"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/nodeproto"
)

func readNativeStatus(session Session, hostIdentity string) (*nodeproto.NativeStatus, error) {
	refs, err := session.Domains()
	if err != nil {
		return nil, err
	}
	powers, err := session.DomainPowerStates(refs)
	if err != nil {
		return nil, err
	}
	status := &nodeproto.NativeStatus{HostIdentity: hostIdentity, Domains: make([]nodeproto.NativeDomainStatus, 0, len(refs))}
	for _, ref := range refs {
		config, err := readDomain(session, ref, false)
		if err != nil {
			return nil, err
		}
		if config.MarkerState != domain.MarkerStateValid || config.Marker == nil {
			continue
		}
		power, ok := powers[ref.UUID]
		if !ok {
			return nil, fmt.Errorf("Native domain power state is absent")
		}
		digest, err := configurationDigest(config)
		if err != nil {
			return nil, err
		}
		status.Domains = append(status.Domains, nodeproto.NativeDomainStatus{
			DomainUUID: ref.UUID, Marker: *config.Marker, ConfigurationDigest: digest, Power: power,
		})
	}
	return status, nil
}

func canonicalNativeManagement() domain.NativeManagement {
	return domain.NativeManagement{Level: domain.NativeManagementCanonical}
}

func compatibleNativeManagement(reason string) domain.NativeManagement {
	return domain.NativeManagement{Level: domain.NativeManagementCompatible, Reason: reason}
}

func preservedNativeManagement(reason string) domain.NativeManagement {
	return domain.NativeManagement{Level: domain.NativeManagementPreservedOnly, Reason: reason}
}

func observeNativeConfig(config domainConfig, confinementReady bool) domain.NativeConfigObservation {
	document := config.document
	machineManagement := compatibleNativeManagement("existing_machine_abi")
	if !boundedXMLToken(document.OS.Type.Arch, 32) || !boundedXMLToken(document.OS.Type.Machine, 128) {
		machineManagement = preservedNativeManagement("machine_abi_unreadable")
	} else if domain.ValidNativeMachine(document.OS.Type.Arch, document.OS.Type.Machine) {
		machineManagement = canonicalNativeManagement()
	}
	machine := domain.NativeMachineObservation{Architecture: safeObservedToken(document.OS.Type.Arch, 32),
		Machine: safeObservedToken(document.OS.Type.Machine, 128), Management: machineManagement}

	cpu, cpuPreserved := observeNativeCPU(document.OS.Type.Arch, document.CPU)
	resourceManagement := compatibleNativeManagement("existing_resource_envelope")
	if config.VCPUsCurrent == config.VCPUsMaximum && config.MemoryCurrent == config.MemoryMaximum &&
		config.VCPUsMaximum <= 1024 && config.MemoryMaximum <= 1<<50 {
		resourceManagement = canonicalNativeManagement()
	}
	resources := domain.NativeResourceObservation{VCPUsCurrent: config.VCPUsCurrent,
		VCPUsMaximum: config.VCPUsMaximum, MemoryCurrentBytes: config.MemoryCurrent,
		MemoryMaximumBytes: config.MemoryMaximum, Management: resourceManagement}
	if document.Devices.Balloon != nil {
		resources.BalloonModel = safeObservedToken(document.Devices.Balloon.Model, 32)
		if resources.BalloonModel == "" && document.Devices.Balloon.Model != "" {
			resources.Management = preservedNativeManagement("balloon_model_unreadable")
		} else if resources.BalloonModel != "none" {
			resources.Management = compatibleNativeManagement("existing_balloon_policy")
		}
	}

	firmware, firmwarePreserved := observeNativeFirmware(config)
	boot, bootPreserved := observeNativeBoot(document)
	hyperV, hyperVPreserved := observeNativeHyperV(document.Features.HyperV)
	controllers, controllersPreserved := observeNativeControllers(document.Devices.Controllers)
	console, consolePreserved := observeNativeConsole(document.Devices.Graphics, document.Devices.Video)

	nicPolicy := "effective_nic_policy"
	for _, nic := range config.ObservedNICs {
		if nic.Filter {
			nicPolicy = "libvirt_nwfilter"
			break
		}
	}
	securityManagement := compatibleNativeManagement("existing_security_policy")
	if confinementReady && config.Secure && nicPolicy == "effective_nic_policy" && !config.HasUnknown {
		securityManagement = canonicalNativeManagement()
	}
	artifactOnly := config.HasUnknown || cpuPreserved || firmwarePreserved || bootPreserved ||
		hyperVPreserved || controllersPreserved || consolePreserved
	if artifactOnly {
		securityManagement = preservedNativeManagement("protected_provider_artifact")
	}
	isolation := "unconfined"
	if config.Secure {
		isolation = "svirt"
	}

	return domain.NativeConfigObservation{Machine: machine, CPU: cpu, Resources: resources,
		Firmware: firmware, Boot: boot, HyperV: hyperV, GuestAgent: config.Spec.GuestAgent,
		Controllers: controllers, Console: console,
		Security: domain.NativeSecurityObservation{Isolation: isolation, NICPolicy: nicPolicy,
			ArtifactOnly: artifactOnly, Management: securityManagement}}
}

func observeNativeCPU(architecture string, cpu cpuXML) (domain.NativeCPUObservation, bool) {
	result := domain.NativeCPUObservation{Mode: safeObservedToken(cpu.Mode, 64),
		Management: compatibleNativeManagement("existing_cpu_abi")}
	preserved := cpu.Mode != "" && result.Mode == ""
	if cpu.Model != nil {
		model := strings.TrimSpace(cpu.Model.Value)
		if cpu.Mode == "custom" {
			if mapped, ok := observedNativeCPUType(architecture, model, cpu.Features); ok {
				model = mapped
			}
		}
		result.Model = safeObservedToken(model, 128)
		preserved = preserved || model != "" && result.Model == ""
	}
	for _, feature := range cpu.Features {
		name := safeObservedToken(feature.Name, 128)
		policy := safeObservedToken(feature.Policy, 32)
		if name == "" || feature.Policy != "" && policy == "" {
			preserved = true
			continue
		}
		result.Features = append(result.Features, domain.NativeCPUFeatureObservation{Name: name, Policy: policy})
	}
	if cpu.Topology != nil {
		result.Topology = domain.NativeCPUTopologyObservation{Sockets: cpu.Topology.Sockets,
			Dies: cpu.Topology.Dies, Clusters: cpu.Topology.Clusters, Cores: cpu.Topology.Cores,
			Threads: cpu.Topology.Threads}
	}
	if preserved {
		result.Management = preservedNativeManagement("cpu_abi_unreadable")
	} else if (result.Mode == "custom" && result.Model != "") ||
		((result.Mode == "host-passthrough" || result.Mode == "maximum") &&
			result.Model == "" && len(result.Features) == 0 &&
			result.Topology == (domain.NativeCPUTopologyObservation{})) {
		result.Management = canonicalNativeManagement()
	}
	return result, preserved
}

func observeNativeFirmware(config domainConfig) (domain.NativeFirmwareObservation, bool) {
	document := config.document
	firmware := domain.NativeFirmwareObservation{Type: safeObservedToken(config.Spec.Firmware, 32),
		NVRAM: document.OS.NVRAM != nil, Management: compatibleNativeManagement("existing_firmware_abi")}
	if document.OS.FirmwareFeatures != nil {
		for _, feature := range document.OS.FirmwareFeatures.Features {
			if feature.Name == "secure-boot" && feature.Enabled == "yes" {
				firmware.SecureBoot = true
			}
		}
	}
	if document.Devices.TPM != nil {
		firmware.TPMModel = safeObservedToken(document.Devices.TPM.Model, 32)
		firmware.TPMVersion = safeObservedToken(document.Devices.TPM.Backend.Version, 16)
	}
	preserved := firmware.Type == "" || config.Spec.Firmware != firmware.Type ||
		document.Devices.TPM != nil && (document.Devices.TPM.Model != "" && firmware.TPMModel == "" ||
			document.Devices.TPM.Backend.Version != "" && firmware.TPMVersion == "")
	if preserved {
		firmware.Management = preservedNativeManagement("firmware_abi_unreadable")
	} else if (firmware.Type == "bios" || firmware.Type == "uefi") &&
		(firmware.TPMModel == "" || firmware.TPMModel == "tpm-tis" || firmware.TPMModel == "tpm-crb") {
		firmware.Management = canonicalNativeManagement()
	}
	return firmware, preserved
}

func observeNativeBoot(document domainXML) (domain.NativeBootObservation, bool) {
	result := domain.NativeBootObservation{Management: compatibleNativeManagement("existing_boot_policy")}
	for _, boot := range document.OS.Boot {
		result.Order = append(result.Order, nativeBootClass(boot.Device))
	}
	if len(result.Order) == 0 {
		type orderedBoot struct {
			order uint32
			class string
		}
		var ordered []orderedBoot
		for _, disk := range document.Devices.Disks {
			if disk.Boot != nil && disk.Boot.Order != 0 {
				class := "disk"
				if disk.Device == "cdrom" {
					class = "media"
				}
				ordered = append(ordered, orderedBoot{order: disk.Boot.Order, class: class})
			}
		}
		for _, nic := range document.Devices.Interfaces {
			if nic.Boot != nil && nic.Boot.Order != 0 {
				ordered = append(ordered, orderedBoot{order: nic.Boot.Order, class: "network"})
			}
		}
		slices.SortFunc(ordered, func(left, right orderedBoot) int {
			if left.order < right.order {
				return -1
			}
			if left.order > right.order {
				return 1
			}
			return strings.Compare(left.class, right.class)
		})
		for _, boot := range ordered {
			result.Order = append(result.Order, boot.class)
		}
	}
	preserved := len(result.Order) == 0
	for _, class := range result.Order {
		if class == "unknown" {
			preserved = true
		}
	}
	if preserved {
		result.Management = preservedNativeManagement("boot_policy_unreadable")
	} else if len(result.Order) <= 2 && result.Order[0] == "disk" {
		canonical := true
		for _, class := range result.Order {
			canonical = canonical && (class == "disk" || class == "media")
		}
		if canonical {
			result.Management = canonicalNativeManagement()
		}
	}
	return result, preserved
}

func nativeBootClass(value string) string {
	switch value {
	case "hd":
		return "disk"
	case "cdrom":
		return "media"
	case "network":
		return "network"
	case "fd":
		return "floppy"
	default:
		return "unknown"
	}
}

func observeNativeHyperV(hyperV *hyperVXML) (domain.NativeHyperVObservation, bool) {
	result := domain.NativeHyperVObservation{Management: canonicalNativeManagement()}
	if hyperV == nil {
		return result, false
	}
	result.Enabled = hyperV.Mode != "none"
	preserved := false
	for _, feature := range hyperV.Features {
		name := safeObservedToken(feature.XMLName.Local, 64)
		state := ""
		for _, attribute := range feature.Attrs {
			if attribute.Name.Local == "state" {
				state = safeObservedToken(attribute.Value, 16)
			}
		}
		if name == "" || state == "" {
			preserved = true
			continue
		}
		result.Features = append(result.Features, name+":"+state)
	}
	slices.Sort(result.Features)
	if preserved {
		result.Management = preservedNativeManagement("hyperv_features_unreadable")
	} else if result.Enabled {
		result.Management = compatibleNativeManagement("existing_hyperv_policy")
	}
	return result, preserved
}

func observeNativeControllers(controllers []controllerXML) ([]domain.NativeControllerObservation, bool) {
	result := make([]domain.NativeControllerObservation, 0, len(controllers))
	preserved := false
	for _, controller := range controllers {
		kind := safeObservedToken(controller.Type, 32)
		model := safeObservedToken(controller.Model, 64)
		management := compatibleNativeManagement("libvirt_controller")
		if kind == "" || controller.Model != "" && model == "" {
			management = preservedNativeManagement("controller_unreadable")
			preserved = true
		}
		result = append(result, domain.NativeControllerObservation{Type: kind, Index: controller.Index,
			Model: model, IOThread: controllerIOThread(controller),
			Address: formatDeviceAddress(controller.Address), Management: management})
	}
	return result, preserved
}

func controllerIOThread(controller controllerXML) uint32 {
	if controller.Driver == nil {
		return 0
	}
	return controller.Driver.IOThread
}

func observeNativeConsole(graphics []graphicsXML, videos []videoXML) (domain.NativeConsoleObservation, bool) {
	result := domain.NativeConsoleObservation{Management: compatibleNativeManagement("existing_console_policy")}
	if len(graphics) == 0 {
		result.Management = preservedNativeManagement("console_unavailable")
		return result, true
	}
	result.Protocol = safeObservedToken(graphics[0].Type, 32)
	result.Loopback = graphicsLoopback(graphics[0])
	if len(videos) != 0 {
		result.Video = safeObservedToken(videos[0].Model.Type, 32)
	}
	preserved := result.Protocol == "" || graphics[0].Type != result.Protocol ||
		len(videos) != 0 && videos[0].Model.Type != "" && result.Video == ""
	if preserved {
		result.Management = preservedNativeManagement("console_policy_unreadable")
	} else if result.Protocol == "vnc" && result.Loopback && (result.Video == "virtio" || result.Video == "vga") {
		result.Management = canonicalNativeManagement()
	}
	return result, preserved
}

func graphicsLoopback(graphics graphicsXML) bool {
	if graphics.Socket != "" {
		return filepath.IsAbs(graphics.Socket)
	}
	if vncUsesSocket(&graphics) {
		socket := graphics.Listeners[0].Socket
		return socket == "" || filepath.IsAbs(socket)
	}
	addresses := []string{graphics.Listen}
	for _, listener := range graphics.Listeners {
		if listener.Type == "address" {
			addresses = append(addresses, listener.Address)
		}
	}
	found := false
	for _, address := range addresses {
		if address == "" {
			continue
		}
		parsed := net.ParseIP(address)
		if parsed == nil || !parsed.IsLoopback() {
			return false
		}
		found = true
	}
	return found
}

type diskObject struct {
	location nodeproto.NativeStorageTarget
	path     string
}

// A domain's live and saved XML can describe different devices backed by
// the same file. Share only successful qemu-img reads within this observation.
type diskProbe struct {
	storage nativeStorage
	objects map[diskObject]nativeStorageObject
}

func (p diskProbe) info(ctx context.Context, location nodeproto.NativeStorageTarget, path string) (nativeStorageObject, error) {
	key := diskObject{location, path}
	if stored, ok := p.objects[key]; ok {
		return stored, nil
	}
	stored, err := p.storage.Info(ctx, location, path)
	if err == nil && p.objects != nil {
		p.objects[key] = stored
	}
	return stored, err
}

func (p diskProbe) observe(ctx context.Context, disks []observedDomainDisk,
	locations []nodeproto.NativeStorageTarget, ownership []ownershipVolumeXML) ([]domain.NativeDiskObservation, []domain.NativeMediaObservation) {
	observedDisks := make([]domain.NativeDiskObservation, 0, len(disks))
	observedMedia := make([]domain.NativeMediaObservation, 0, 4)
	for _, disk := range disks {
		locationID, objectPath, mapped := nativeStoragePath(disk.Path, locations)
		objectID := ""
		if nativeMediaObjectPattern.MatchString(disk.ObjectID) {
			objectID = disk.ObjectID
		}
		management := compatibleNativeManagement("existing_disk_policy")
		if disk.SourceKind != "file" || !mapped {
			management = preservedNativeManagement("storage_source_unmapped")
		} else if !boundedDiskObservation(disk) {
			management = preservedNativeManagement("disk_policy_unreadable")
		}
		if disk.Device == "cdrom" {
			media := domain.NativeMediaObservation{Device: safeObservedToken(disk.Target, 32),
				Bus: safeObservedToken(disk.Bus, 32), Address: disk.Address, SourceKind: disk.SourceKind,
				ObjectID: objectID, LocationID: locationID, ObjectPath: objectPath,
				Format: safeObservedToken(disk.Format, 32), Management: management}
			if mapped {
				if location, ok := nativeStorageLocation(locationID, locations); ok {
					if stored, err := p.info(ctx, location, objectPath); err == nil {
						media.ProtectedPermissions = stored.Protected
					} else {
						media.Management = preservedNativeManagement("storage_object_unreadable")
					}
				}
			}
			if media.Management.Level != domain.NativeManagementPreservedOnly && disk.ReadOnly &&
				disk.SourceKind == "file" && disk.Bus == "sata" {
				media.Management = canonicalNativeManagement()
			}
			observedMedia = append(observedMedia, media)
			continue
		}
		entry := domain.NativeDiskObservation{Device: safeObservedToken(disk.Target, 32),
			Bus: safeObservedToken(disk.Bus, 32), Address: disk.Address, SourceKind: disk.SourceKind,
			Serial:   safeObservedToken(disk.Serial, 128),
			ObjectID: objectID, LocationID: locationID, ObjectPath: objectPath,
			DriverFormat: safeObservedToken(disk.Format, 32), Cache: safeObservedToken(disk.Cache, 32),
			IO: safeObservedToken(disk.IO, 32), Discard: disk.Discard, SSD: disk.SSD, IOThread: disk.IOThread,
			ReadOnly: disk.ReadOnly,
			QoS:      disk.QoS, Management: management}
		for _, mapped := range ownership {
			if mapped.Device == entry.Device && mapped.LocationID == string(locationID) && mapped.ObjectPath == objectPath {
				entry.VolumeID = mapped.VolumeID
				break
			}
		}
		if entry.VolumeID == "" && strings.HasPrefix(disk.Serial, "volume_") &&
			boundedXMLToken(disk.Serial, 160) {
			entry.VolumeID = disk.Serial
		}
		if mapped {
			location, ok := nativeStorageLocation(locationID, locations)
			if ok {
				if stored, err := p.info(ctx, location, objectPath); err == nil {
					entry.CapacityBytes, entry.AllocationBytes = stored.Capacity, stored.Allocated
					entry.ProtectedPermissions = stored.Protected
					entry.Bitmaps = slices.Clone(stored.Bitmaps)
					entry.Format = stored.Format
					if entry.DriverFormat != stored.Format {
						entry.Management = preservedNativeManagement("disk_format_mismatch")
					}
					entry.BackingState, entry.BackingChain = p.backingChain(ctx,
						location, objectPath, stored, locations)
					if entry.BackingState == domain.VolumeBackingProtected {
						entry.Management = preservedNativeManagement("backing_chain_unmapped")
					}
				} else {
					entry.Management = preservedNativeManagement("storage_object_unreadable")
				}
			}
		}
		diskPolicy := domain.NativeDiskPolicy{Cache: disk.Cache, IO: disk.IO, Discard: disk.Discard}
		if entry.Management.Level != domain.NativeManagementPreservedOnly && entry.VolumeID != "" &&
			disk.Serial == entry.VolumeID && disk.SourceKind == "file" &&
			entry.DriverFormat == entry.Format && (entry.Format == "qcow2" || entry.Format == "raw") &&
			slices.Contains([]string{"virtio", "scsi", "sata"}, disk.Bus) &&
			(!disk.IOThread || disk.Bus == "virtio" || disk.Bus == "scsi") &&
			diskPolicy.Validate() == nil {
			entry.Management = canonicalNativeManagement()
		}
		observedDisks = append(observedDisks, entry)
	}
	return observedDisks, observedMedia
}

// backingChain resolves only files that map back to verified
// StorageLocations. Any external, cyclic, unreadable, or excessively deep
// dependency is represented as protected; raw Host paths never leave Node.
func (p diskProbe) backingChain(ctx context.Context, topLocation nodeproto.NativeStorageTarget,
	topObject string, top nativeStorageObject, locations []nodeproto.NativeStorageTarget) (
	domain.VolumeBackingState, []domain.VolumeBacking) {
	if top.BackingFilename == "" {
		return domain.VolumeBackingNone, nil
	}
	if top.Format != "qcow2" {
		return domain.VolumeBackingProtected, nil
	}
	seen := map[string]struct{}{string(topLocation.LocationID) + "\x00" + topObject: {}}
	chain := make([]domain.VolumeBacking, 0, 4)
	location, object, raw := topLocation, topObject, top.BackingFilename
	for len(chain) < 32 {
		backingPath, ok := nativeBackingPath(location, object, raw)
		if !ok {
			return domain.VolumeBackingProtected, nil
		}
		locationID, objectPath, mapped := nativeStoragePath(backingPath, locations)
		if !mapped {
			return domain.VolumeBackingProtected, nil
		}
		key := string(locationID) + "\x00" + objectPath
		if _, duplicate := seen[key]; duplicate {
			return domain.VolumeBackingProtected, nil
		}
		seen[key] = struct{}{}
		mappedLocation, exists := nativeStorageLocation(locationID, locations)
		if !exists {
			return domain.VolumeBackingProtected, nil
		}
		stored, err := p.info(ctx, mappedLocation, objectPath)
		if err != nil {
			return domain.VolumeBackingProtected, nil
		}
		chain = append(chain, domain.VolumeBacking{LocationID: locationID, ObjectPath: objectPath,
			Format: stored.Format, VirtualBytes: stored.Capacity})
		if stored.BackingFilename == "" {
			return domain.VolumeBackingMapped, chain
		}
		if stored.Format != "qcow2" {
			return domain.VolumeBackingProtected, nil
		}
		location, object, raw = mappedLocation, objectPath, stored.BackingFilename
	}
	return domain.VolumeBackingProtected, nil
}

func nativeBackingPath(location nodeproto.NativeStorageTarget, object, backing string) (string, bool) {
	if backing == "" || strings.ContainsAny(backing, "\x00\r\n") {
		return "", false
	}
	if filepath.IsAbs(backing) {
		clean := filepath.Clean(backing)
		return clean, clean == backing
	}
	if filepath.Clean(backing) != backing || backing == "." {
		return "", false
	}
	current := filepath.Join(location.RootPath, filepath.FromSlash(object))
	return filepath.Clean(filepath.Join(filepath.Dir(current), filepath.FromSlash(backing))), true
}

func boundedDiskObservation(disk observedDomainDisk) bool {
	return boundedXMLToken(disk.Target, 32) && boundedXMLToken(disk.Bus, 32) &&
		(disk.Serial == "" || boundedXMLToken(disk.Serial, 128)) &&
		(disk.Format == "" || boundedXMLToken(disk.Format, 32)) &&
		(disk.Cache == "" || boundedXMLToken(disk.Cache, 32)) &&
		(disk.IO == "" || boundedXMLToken(disk.IO, 32))
}

func nativeStoragePath(path string, locations []nodeproto.NativeStorageTarget) (domain.StorageLocationID, string, bool) {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path || strings.ContainsAny(path, "\x00\r\n") {
		return "", "", false
	}
	bestRoot := ""
	var bestID domain.StorageLocationID
	bestObject := ""
	for _, location := range locations {
		if location.Validate() != nil {
			continue
		}
		relative, err := filepath.Rel(location.RootPath, path)
		if err != nil || relative == "." || relative == ".." || strings.HasPrefix(relative, ".."+string(filepath.Separator)) ||
			filepath.IsAbs(relative) {
			continue
		}
		if len(location.RootPath) > len(bestRoot) {
			bestRoot, bestID, bestObject = location.RootPath, location.LocationID, filepath.ToSlash(relative)
		}
	}
	if bestRoot == "" || !validNativeStorageObjectPath(bestObject) {
		return "", "", false
	}
	return bestID, bestObject, true
}

func validNativeStorageObjectPath(value string) bool {
	if value == "" || len(value) > 1024 || strings.HasPrefix(value, "/") ||
		strings.Contains(value, "//") || strings.ContainsAny(value, "\x00\r\n") {
		return false
	}
	for _, part := range strings.Split(value, "/") {
		if part == "" || part == "." || part == ".." || len(part) > 160 {
			return false
		}
		for _, character := range part {
			if character >= 'a' && character <= 'z' || character >= 'A' && character <= 'Z' ||
				character >= '0' && character <= '9' || strings.ContainsRune("_.+-", character) {
				continue
			}
			return false
		}
	}
	return true
}

func nativeStorageLocation(id domain.StorageLocationID,
	locations []nodeproto.NativeStorageTarget) (nodeproto.NativeStorageTarget, bool) {
	for _, location := range locations {
		if location.LocationID == id {
			return location, true
		}
	}
	return nodeproto.NativeStorageTarget{}, false
}

func observeNativeNICs(nics []observedDomainNIC, ownership []ownershipNICXML) []domain.NativeNICObservation {
	result := make([]domain.NativeNICObservation, 0, len(nics))
	for index, nic := range nics {
		id := nic.ID
		var vfPolicy string
		if !boundedIdentifier(string(id), 160) {
			id = ""
		}
		for _, mapped := range ownership {
			if mapped.MAC == nic.MAC {
				if id == "" || id == domain.NICID(mapped.NICID) {
					id = domain.NICID(mapped.NICID)
					vfPolicy = mapped.VirtFusionPolicyDigest
				}
				break
			}
		}
		bridge := safeObservedToken(nic.Bridge, 32)
		model := safeObservedToken(nic.Model, 32)
		target := safeObservedToken(nic.Target, 64)
		sourceKind := safeObservedToken(nic.SourceKind, 32)
		management := compatibleNativeManagement("existing_nic_policy")
		meter := domain.NativeMeterPointObservation{State: domain.NativeMeterPointBlocked,
			Reason: "unsupported_topology"}
		if sourceKind == "bridge" {
			meter = domain.NativeMeterPointObservation{State: domain.NativeMeterPointPending,
				CalibrationID: domain.MeterCalibrationNativeQEMUTapBridge, Reason: "server_stopped"}
		}
		if sourceKind == "" || nic.SourceKind != sourceKind || nic.MAC == "" ||
			nic.SourceKind == "bridge" && bridge == "" || nic.Model != "" && model == "" ||
			nic.Target != "" && target == "" || nic.Filter && nic.FilterDigest == "" {
			management = preservedNativeManagement("nic_policy_unreadable")
		} else if sourceKind == "bridge" && domain.ValidNativeNICModel(model) && id != "" &&
			target == domain.NativeNICTarget(id) && !nic.Filter && nic.Rate == (domain.NICRatePolicy{}) {
			management = canonicalNativeManagement()
		}
		result = append(result, domain.NativeNICObservation{NICID: id, DeviceIndex: uint8(index),
			SourceKind: sourceKind, MAC: nic.MAC, Bridge: bridge, Target: target, Model: model,
			Address: nic.Address, VLANID: nic.VLANID, Rate: nic.Rate,
			FilterDigest: nic.FilterDigest, VirtFusionPolicyDigest: vfPolicy, Meter: meter, Management: management})
	}
	return result
}

func safeObservedToken(value string, maximum int) string {
	if value == "" || !boundedXMLToken(value, maximum) {
		return ""
	}
	return value
}

func boundedIdentifier(value string, maximum int) bool {
	if value == "" || len(value) > maximum {
		return false
	}
	for _, character := range value {
		if character >= 'a' && character <= 'z' || character >= 'A' && character <= 'Z' ||
			character >= '0' && character <= '9' || character == '_' || character == '-' {
			continue
		}
		return false
	}
	return true
}
