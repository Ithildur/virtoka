package native

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/node/provider"
	"github.com/Ithildur/virtoka/internal/nodeproto"
)

// PrepareCrossMigrationSource verifies one already stopped canonical Native
// guest and hashes its exact managed objects. It does not stop a running VM;
// the public cold-migration contract requires an explicit stopped boundary.
func (driver *Driver) PrepareCrossMigrationSource(ctx context.Context,
	request nodeproto.CrossMigrationSourceRequest) (nodeproto.CrossMigrationSourceResult, error) {
	if request.Validate() != nil || request.CurrentTarget.Native == nil || request.NativeConfiguration == nil {
		return nodeproto.CrossMigrationSourceResult{}, provider.ErrInvalidTarget
	}
	var result nodeproto.CrossMigrationSourceResult
	err := driver.backend.Do(ctx, func(session Session) error {
		ref, config, err := managedDomain(session, request.CurrentTarget, request.CurrentGeneration)
		if err != nil {
			return err
		}
		power, err := session.DomainState(ref)
		if err != nil || power != domain.PowerStateStopped {
			return provider.ErrProviderBusy
		}
		autostart, err := session.DomainAutostart(ref)
		if err != nil || autostart {
			return provider.ErrConfigChanged
		}
		revision, err := configurationDigest(config)
		if err != nil || revision != request.ExpectedRevision {
			return provider.ErrConfigChanged
		}
		portable, err := nativeCrossMigrationConfig(*request.NativeConfiguration, request.OS)
		if err != nil {
			return errors.Join(provider.ErrCapabilityMissing, err)
		}
		disks := slices.Clone(request.Disks)
		for index := range disks {
			path, err := driver.crossMigrationSourcePath(ctx, config, *request.NativeConfiguration, disks[index])
			if err != nil {
				return err
			}
			digest, size, err := driver.digest(ctx, path)
			if err != nil {
				return err
			}
			disks[index].Manifest = domain.ObjectManifest{ObjectID: disks[index].SourceVolumeID,
				SizeBytes: size, Digest: digest, ChunkSize: migrationChunkSize}
		}
		var nvram *nodeproto.CrossMigrationNVRAM
		if request.NVRAM != nil {
			if config.Spec.Firmware != "uefi" || request.NVRAM.Source.Native == nil ||
				request.NVRAM.Source.Native.DomainUUID != ref.UUID || !pathInside(config.NVRAM, nvramDirectory) {
				return provider.ErrOwnershipConflict
			}
			digest, size, err := driver.digest(ctx, config.NVRAM)
			if err != nil {
				return err
			}
			value := *request.NVRAM
			value.Manifest = domain.ObjectManifest{ObjectID: "nvram", SizeBytes: size,
				Digest: digest, ChunkSize: migrationChunkSize}
			nvram = &value
		} else if config.Spec.Firmware == "uefi" {
			return provider.ErrConfigChanged
		}
		result = nodeproto.CrossMigrationSourceResult{
			ParentOperationID: request.ParentOperationID, CurrentTarget: request.CurrentTarget,
			CurrentGeneration: request.CurrentGeneration, ReplacementTarget: request.ReplacementTarget,
			Configuration: portable, SourceRevision: revision, Disks: disks, NVRAM: nvram,
		}
		seed := request.Initialization
		if seed.Source.Native == nil || config.CloudInit == nil ||
			seed.Source.Native.ObjectPath != config.CloudInit.ObjectID {
			return provider.ErrConfigChanged
		}
		seedPath, err := driver.storage.Path(*seed.Source.Native.Location, seed.Source.Native.ObjectPath)
		if err != nil || seedPath != config.CloudInit.Path {
			return provider.ErrConfigChanged
		}
		seedDigest, seedSize, err := driver.digest(ctx, seedPath)
		if err != nil {
			return err
		}
		seed.Manifest = domain.ObjectManifest{ObjectID: "initialization", SizeBytes: seedSize,
			Digest: seedDigest, ChunkSize: migrationChunkSize}
		result.Initialization = seed
		return nil
	})
	if err != nil {
		return nodeproto.CrossMigrationSourceResult{}, err
	}
	if result.Validate() != nil {
		return nodeproto.CrossMigrationSourceResult{}, fmt.Errorf("Native cross-Provider source result is invalid")
	}
	return result, nil
}

func nativeCrossMigrationConfig(config domain.NativeConfig,
	osContract domain.GuestImageContract) (nodeproto.CrossMigrationConfig, error) {
	if config.Validate() != nil || osContract.Validate() != nil || config.Unknown != nil || len(config.Media) != 0 ||
		config.Firmware.TPMModel != "" || config.Machine.Management.Level != domain.NativeManagementCanonical ||
		config.CPU.Management.Level != domain.NativeManagementCanonical ||
		config.Resources.Management.Level != domain.NativeManagementCanonical ||
		config.Firmware.Management.Level != domain.NativeManagementCanonical {
		return nodeproto.CrossMigrationConfig{}, fmt.Errorf("Native source contains a non-portable configuration")
	}
	family := ""
	switch {
	case strings.HasPrefix(config.Machine.Machine, "pc-q35-"):
		family = "q35"
	case strings.HasPrefix(config.Machine.Machine, "virt-"):
		family = "virt"
	}
	if family == "" || osContract.Architecture != config.Machine.Architecture ||
		osContract.Firmware.Type != config.Firmware.Type ||
		osContract.Firmware.SecureBoot != config.Firmware.SecureBoot ||
		osContract.Firmware.TPMModel != config.Firmware.TPMModel ||
		osContract.Firmware.TPMVersion != config.Firmware.TPMVersion ||
		osContract.Initialization.Kind != config.OSInit.Kind ||
		osContract.Initialization.DataSource != config.OSInit.DataSource ||
		osContract.GuestAgent != config.GuestAgent.Enabled ||
		!slices.Equal(osContract.HyperVFeatures, config.HyperV.Features) {
		return nodeproto.CrossMigrationConfig{}, fmt.Errorf("Native source differs from its image ABI")
	}
	cpuType, ok := nativeMigrationCPU(config.CPU)
	if !ok || cpuType == "host" || cpuType == "max" {
		return nodeproto.CrossMigrationConfig{}, fmt.Errorf("Native CPU ABI is not portable across Providers")
	}
	var system *domain.NativeDiskAttachment
	for index := range config.Disks {
		disk := &config.Disks[index]
		if disk.Role == "cloud_init" {
			continue
		}
		if disk.Management.Level != domain.NativeManagementCanonical || disk.Bus != "scsi" {
			return nodeproto.CrossMigrationConfig{}, fmt.Errorf("Native disk ABI is not canonical VirtIO SCSI")
		}
		if disk.Role == "system" {
			if system != nil {
				return nodeproto.CrossMigrationConfig{}, fmt.Errorf("Native system disk is duplicated")
			}
			system = disk
		}
	}
	if system == nil {
		return nodeproto.CrossMigrationConfig{}, fmt.Errorf("Native system disk is absent")
	}
	for _, nic := range config.NICs {
		if nic.Management.Level != domain.NativeManagementCanonical || nic.Model != "virtio" || nic.NICID == "" {
			return nodeproto.CrossMigrationConfig{}, fmt.Errorf("Native NIC ABI is not portable")
		}
	}
	policy := domain.QEMUDiskPolicy{Bus: system.Bus, Cache: system.Cache, IO: system.IO,
		Discard: system.Discard, SSD: system.SSD, IOThread: system.IOThread}
	portable := nodeproto.CrossMigrationConfig{
		Name: config.Name, Description: config.Description, Tags: slices.Clone(config.Tags),
		Architecture: config.Machine.Architecture, MachineFamily: family,
		VCPUs: config.Resources.VCPUs, MemoryBytes: config.Resources.MemoryBytes, CPUType: cpuType,
		OnBoot: config.OnBoot, GuestAgent: config.GuestAgent.Enabled,
		Hardware: domain.QEMUHardwarePolicy{MachineFamily: family,
			Balloon: config.Balloon.Enabled, SystemDisk: policy}, OS: osContract,
	}
	if portable.Validate() != nil {
		return nodeproto.CrossMigrationConfig{}, fmt.Errorf("Native source is outside the portable QEMU ABI")
	}
	return portable, nil
}

func (driver *Driver) crossMigrationSourcePath(ctx context.Context, providerConfig domainConfig,
	committed domain.NativeConfig, disk nodeproto.CrossMigrationDisk) (string, error) {
	if disk.Source.Native == nil {
		return "", provider.ErrInvalidTarget
	}
	attachment := slices.IndexFunc(committed.Disks, func(candidate domain.NativeDiskAttachment) bool {
		return candidate.VolumeID == disk.SourceVolumeID && candidate.Role == disk.Role &&
			candidate.DeviceIndex == disk.DeviceIndex && candidate.Format == disk.Format
	})
	if attachment < 0 {
		return "", provider.ErrConfigChanged
	}
	wanted := committed.Disks[attachment]
	observed := slices.IndexFunc(providerConfig.ObservedDisks, func(candidate observedDomainDisk) bool {
		return candidate.Target == wanted.Target && candidate.ObjectID == disk.Source.Native.ObjectPath
	})
	if observed < 0 || providerConfig.ObservedDisks[observed].Format != disk.Format {
		return "", provider.ErrConfigChanged
	}
	object, err := driver.resolveMigrationVolume(ctx, *disk.Source.Native)
	if err != nil || object.Path != providerConfig.ObservedDisks[observed].Path || object.Capacity != disk.SizeBytes {
		return "", provider.ErrOwnershipConflict
	}
	return object.Path, nil
}

// PrepareCrossMigrationDestination reserves the final Native volume objects
// and cloud-init seed object but does not define or start a domain.
func (driver *Driver) PrepareCrossMigrationDestination(ctx context.Context,
	request nodeproto.CrossMigrationDestinationRequest) (nodeproto.CrossMigrationEndpointResult, error) {
	if request.Native == nil || request.Source.ReplacementTarget.Native == nil ||
		validateNativeCrossDestination(request, nodeproto.MethodCrossMigrationDestinationPrepare) != nil {
		return nodeproto.CrossMigrationEndpointResult{}, provider.ErrInvalidTarget
	}
	if !migrationBridgesAvailable(request.Native.NICs) {
		return nodeproto.CrossMigrationEndpointResult{}, provider.ErrCapabilityMissing
	}
	provision, err := request.NativeProvision()
	if err != nil {
		return nodeproto.CrossMigrationEndpointResult{}, provider.ErrInvalidTarget
	}
	err = driver.backend.Do(ctx, func(session Session) error {
		if err := validateCrossNativeCapability(session, provision); err != nil {
			return err
		}
		domains, err := session.Domains()
		if err != nil {
			return err
		}
		for _, ref := range domains {
			if ref.UUID == provision.Target.Native.DomainUUID {
				return provider.ErrOwnershipConflict
			}
		}
		return nil
	})
	if err != nil {
		return nodeproto.CrossMigrationEndpointResult{}, err
	}
	for _, disk := range request.Source.Disks {
		if err := driver.ensureCrossMigrationVolume(ctx, disk); err != nil {
			return nodeproto.CrossMigrationEndpointResult{}, err
		}
	}
	if _, err := driver.storage.Info(ctx, provision.CloudInitVolume.Location,
		provision.CloudInitVolume.ObjectPath); errors.Is(err, os.ErrNotExist) {
		if _, err := driver.storage.Create(ctx, provision.CloudInitVolume.Location,
			provision.CloudInitVolume.ObjectPath, "raw", provision.CloudInitVolume.SizeBytes); err != nil {
			return nodeproto.CrossMigrationEndpointResult{}, err
		}
	} else if err != nil {
		return nodeproto.CrossMigrationEndpointResult{}, err
	}
	seedTransfer := request.Source.Initialization.Destination.Native
	if _, err := driver.storage.Info(ctx, *seedTransfer.Location, seedTransfer.ObjectPath); errors.Is(err, os.ErrNotExist) {
		if _, err := driver.storage.Create(ctx, *seedTransfer.Location, seedTransfer.ObjectPath,
			"raw", request.Source.Initialization.Manifest.SizeBytes); err != nil {
			return nodeproto.CrossMigrationEndpointResult{}, err
		}
	} else if err != nil {
		return nodeproto.CrossMigrationEndpointResult{}, err
	}
	if request.Source.NVRAM != nil {
		if request.Source.NVRAM.Destination.Native == nil ||
			request.Source.NVRAM.Destination.Native.DomainUUID != provision.Target.Native.DomainUUID ||
			ensureMigrationNVRAM(provision.Target.Native.DomainUUID) != nil {
			return nodeproto.CrossMigrationEndpointResult{}, provider.ErrOwnershipConflict
		}
	}
	return nativeCrossEndpoint(request.Source, false, true, "", nil), nil
}

func validateNativeCrossDestination(request nodeproto.CrossMigrationDestinationRequest,
	method nodeproto.Method) error {
	digest, err := nodeproto.CrossMigrationDestinationInputDigest(method, request)
	if err != nil || digest == "" {
		return provider.ErrInvalidTarget
	}
	return nil
}

func validateCrossNativeCapability(session Session, request nodeproto.NativeProvisionRequest) error {
	capability, err := readNativeMachineCapability(session, nativeMachineIdentity{
		Architecture: request.Architecture, Machine: request.Machine})
	if err != nil || !capability.SupportsCPU(request.VCPUs, request.CPUType, request.OS.Firmware.Type) ||
		!capability.SupportsGuest(request.OS.Firmware, request.GuestAgent) ||
		!capability.SupportsQEMUDisk(request.Hardware.SystemDisk) || !capability.VNC {
		return provider.ErrCapabilityMissing
	}
	return nil
}

func (driver *Driver) ensureCrossMigrationVolume(ctx context.Context, disk nodeproto.CrossMigrationDisk) error {
	if disk.NativeDestination == nil {
		return provider.ErrInvalidTarget
	}
	target := *disk.NativeDestination
	info, err := driver.storage.Info(ctx, target.Location, target.ObjectPath)
	if err == nil {
		if info.Format != target.Format || info.Capacity != target.SizeBytes {
			return provider.ErrOwnershipConflict
		}
		return nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	storage, err := driver.storage.Inspect(target.Location)
	if err != nil || storage.Available < target.SizeBytes {
		return provider.ErrProviderUnavailable
	}
	_, err = driver.storage.Create(ctx, target.Location, target.ObjectPath, target.Format, target.SizeBytes)
	return err
}

// ActivateCrossMigrationDestination verifies transferred objects, writes a
// fresh network-only cloud-init seed, defines the canonical domain, and starts
// it behind the complete target Host policy snapshot.
func (driver *Driver) ActivateCrossMigrationDestination(ctx context.Context,
	request nodeproto.CrossMigrationDestinationRequest) (nodeproto.CrossMigrationEndpointResult, error) {
	if request.Native == nil || request.Native.NativePolicy == nil || request.Source.ReplacementTarget.Native == nil ||
		validateNativeCrossDestination(request, nodeproto.MethodCrossMigrationDestinationActivate) != nil {
		return nodeproto.CrossMigrationEndpointResult{}, provider.ErrInvalidTarget
	}
	provision, err := request.NativeProvision()
	if err != nil {
		return nodeproto.CrossMigrationEndpointResult{}, err
	}
	policies, err := request.Native.NativePolicy.Compile()
	if err != nil {
		return nodeproto.CrossMigrationEndpointResult{}, provider.ErrInvalidTarget
	}
	for _, disk := range request.Source.Disks {
		if disk.Destination.Native == nil ||
			driver.verifyCrossMigrationVolume(ctx, *disk.Destination.Native, disk.Manifest) != nil {
			return nodeproto.CrossMigrationEndpointResult{}, provider.ErrConfigChanged
		}
	}
	if request.Source.NVRAM != nil {
		if request.Source.NVRAM.Destination.Native == nil || driver.verifyMigrationObject(ctx,
			*request.Source.NVRAM.Destination.Native, request.Source.NVRAM.Manifest) != nil {
			return nodeproto.CrossMigrationEndpointResult{}, provider.ErrConfigChanged
		}
	}
	seed, err := driver.crossMigrationInitialization(ctx, request, provision)
	if err != nil || uint64(len(seed)) > uint64(provision.CloudInitVolume.SizeBytes) {
		return nodeproto.CrossMigrationEndpointResult{}, provider.ErrInvalidTarget
	}
	if err := driver.storage.Write(provision.CloudInitVolume.Location,
		provision.CloudInitVolume.ObjectPath, bytes.NewReader(seed), uint64(len(seed))); err != nil {
		return nodeproto.CrossMigrationEndpointResult{}, err
	}
	paths := make(map[string]string, len(request.Source.Disks))
	for _, disk := range request.Source.Disks {
		info, err := driver.storage.Info(ctx, disk.NativeDestination.Location, disk.NativeDestination.ObjectPath)
		if err != nil {
			return nodeproto.CrossMigrationEndpointResult{}, err
		}
		paths[disk.Role+":"+fmt.Sprint(disk.DeviceIndex)] = info.Path
	}
	systemPath := paths["system:0"]
	dataPaths := make([]string, len(provision.DataVolumes))
	for index := range dataPaths {
		dataPaths[index] = paths["data:"+fmt.Sprint(index+1)]
		if dataPaths[index] == "" {
			return nodeproto.CrossMigrationEndpointResult{}, provider.ErrConfigChanged
		}
	}
	seedInfo, err := driver.storage.Info(ctx, provision.CloudInitVolume.Location,
		provision.CloudInitVolume.ObjectPath)
	if err != nil || systemPath == "" {
		return nodeproto.CrossMigrationEndpointResult{}, provider.ErrConfigChanged
	}
	err = driver.backend.Do(ctx, func(session Session) error {
		if err := validateCrossNativeCapability(session, provision); err != nil {
			return err
		}
		domains, err := session.Domains()
		if err != nil {
			return err
		}
		for _, ref := range domains {
			if ref.UUID != provision.Target.Native.DomainUUID {
				continue
			}
			_, _, err := managedDomain(session, provision.Target, provision.Operation.BindingGeneration)
			return err
		}
		model, err := nativeSecurityModel(session)
		if err != nil {
			return err
		}
		document, err := renderProvisionDomain(provision, systemPath, dataPaths, seedInfo.Path, model, nil)
		if err != nil {
			return provider.ErrInvalidTarget
		}
		defined, err := session.DefineDomain(document)
		if err != nil {
			return err
		}
		if defined.UUID != provision.Target.Native.DomainUUID {
			return provider.ErrOwnershipConflict
		}
		return session.SetDomainAutostart(defined, false)
	})
	if err != nil {
		return nodeproto.CrossMigrationEndpointResult{}, err
	}
	if _, err := driver.StartLifecycleWithPolicy(ctx, nodeproto.MethodServerStart,
		provision.Target, provision.Operation.BindingGeneration, policies); err != nil {
		return nodeproto.CrossMigrationEndpointResult{}, err
	}
	providerResult, err := driver.FinalizeProvision(ctx, provision)
	if err != nil {
		return nodeproto.CrossMigrationEndpointResult{}, err
	}
	return nativeCrossEndpoint(request.Source, true, false,
		providerResult.ConfigurationDigest, &providerResult), nil
}

func (driver *Driver) verifyCrossMigrationVolume(ctx context.Context,
	object nodeproto.NativeDataTransferObject, manifest domain.ObjectManifest) error {
	resolved, err := driver.resolveMigrationVolume(ctx, object)
	if err != nil {
		return err
	}
	digest, size, err := driver.digest(ctx, resolved.Path)
	if err != nil || digest != manifest.Digest || size != manifest.SizeBytes {
		return provider.ErrConfigChanged
	}
	return nil
}

func nativeCrossEndpoint(source nodeproto.CrossMigrationSourceResult, running, staged bool,
	revision string, provision *nodeproto.NativeProvisionResult) nodeproto.CrossMigrationEndpointResult {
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
		VolumeObjectIDs: objects, NativeProvision: provision}
}

// ObserveCrossMigration re-reads one exact Native domain and its managed
// objects. It performs no lifecycle write.
func (driver *Driver) ObserveCrossMigration(ctx context.Context,
	request nodeproto.CrossMigrationObserveRequest) (nodeproto.CrossMigrationEndpointResult, error) {
	if request.Validate() != nil || request.Target.Native == nil {
		return nodeproto.CrossMigrationEndpointResult{}, provider.ErrInvalidTarget
	}
	var result nodeproto.CrossMigrationEndpointResult
	err := driver.backend.Do(ctx, func(session Session) error {
		domains, err := session.Domains()
		if err != nil {
			return err
		}
		present := slices.ContainsFunc(domains, func(ref DomainRef) bool { return ref.UUID == request.Target.Native.DomainUUID })
		if !present {
			if request.Role == nodeproto.DataTransferSource {
				result = nodeproto.CrossMigrationEndpointResult{ParentOperationID: request.ParentOperationID,
					Target: request.Target, Generation: request.Generation,
					Power: domain.PowerStateStopped, Removed: true}
				return nil
			}
			missing := 0
			volumes := []nodeproto.NativeProvisionVolume{request.NativeProvision.SystemVolume}
			volumes = append(volumes, request.NativeProvision.DataVolumes...)
			volumes = append(volumes, request.NativeProvision.CloudInitVolume)
			for _, volume := range volumes {
				if _, err := driver.storage.Info(ctx, volume.Location,
					volume.ObjectPath); errors.Is(err, os.ErrNotExist) {
					missing++
				} else if err != nil {
					return err
				}
			}
			if request.NVRAM != nil {
				if _, err := os.Stat(nativeNVRAMPath(request.Target.Native.DomainUUID)); errors.Is(err, os.ErrNotExist) {
					missing++
				} else if err != nil {
					return err
				}
			}
			total := len(volumes)
			if request.NVRAM != nil {
				total++
			}
			if missing == total {
				result = nodeproto.CrossMigrationEndpointResult{ParentOperationID: request.ParentOperationID,
					Target: request.Target, Generation: request.Generation,
					Power: domain.PowerStateStopped, Removed: true}
				return nil
			}
			result = nodeproto.CrossMigrationEndpointResult{ParentOperationID: request.ParentOperationID,
				Target: request.Target, Generation: request.Generation, Power: domain.PowerStateStopped, Staged: true}
			return nil
		}
		ref, config, err := managedDomain(session, request.Target, request.Generation)
		if err != nil {
			return err
		}
		power, err := session.DomainState(ref)
		if err != nil {
			return err
		}
		revision, err := configurationDigest(config)
		if err != nil || request.ExpectedRevision != "" && revision != request.ExpectedRevision {
			return provider.ErrConfigChanged
		}
		result = nodeproto.CrossMigrationEndpointResult{ParentOperationID: request.ParentOperationID,
			Target: request.Target, Generation: request.Generation, Power: power,
			ConfigurationDigest: revision, Running: power == domain.PowerStateRunning,
			Staged: power == domain.PowerStateStopped}
		if !result.Running && !result.Staged {
			return provider.ErrProviderBusy
		}
		return nil
	})
	if err != nil {
		return nodeproto.CrossMigrationEndpointResult{}, err
	}
	if request.Role == nodeproto.DataTransferDestination && result.ConfigurationDigest != "" {
		provision, err := driver.FinalizeProvision(ctx, *request.NativeProvision)
		if err != nil || provision.ConfigurationDigest != result.ConfigurationDigest {
			if err != nil {
				return nodeproto.CrossMigrationEndpointResult{}, err
			}
			return nodeproto.CrossMigrationEndpointResult{}, provider.ErrConfigChanged
		}
		result.NativeProvision = &provision
		result.VolumeObjectIDs = make([]string, len(request.Disks))
		for index, disk := range request.Disks {
			result.VolumeObjectIDs[index] = disk.DestinationVolumeID
		}
	}
	return result, nil
}

// CleanupCrossMigration removes an exact stopped Native incarnation and only
// the centrally pinned managed Volume set.
func (driver *Driver) CleanupCrossMigration(ctx context.Context,
	request nodeproto.CrossMigrationCleanupRequest) (nodeproto.CrossMigrationEndpointResult, error) {
	if request.Validate() != nil || request.Target.Native == nil {
		return nodeproto.CrossMigrationEndpointResult{}, provider.ErrInvalidTarget
	}
	err := driver.backend.Do(ctx, func(session Session) error {
		domains, err := session.Domains()
		if err != nil {
			return err
		}
		index := slices.IndexFunc(domains, func(ref DomainRef) bool {
			return ref.UUID == request.Target.Native.DomainUUID
		})
		if index >= 0 {
			ref, config, err := managedDomain(session, request.Target, request.Generation)
			if err != nil {
				return err
			}
			revision, err := configurationDigest(config)
			if err != nil || revision != request.ExpectedRevision {
				return provider.ErrConfigChanged
			}
			power, err := session.DomainState(ref)
			if err != nil {
				return err
			}
			if power != domain.PowerStateStopped {
				return provider.ErrProviderBusy
			}
			if err := driver.verifyManagedVolumeSet(ctx, config, request.NativeVolumes); err != nil {
				return err
			}
			if err := session.UndefineDomain(ref); err != nil {
				return err
			}
		}
		return driver.deleteManagedVolumes(request.NativeVolumes)
	})
	if err != nil {
		return nodeproto.CrossMigrationEndpointResult{}, err
	}
	if request.NVRAM != nil {
		object := request.NVRAM.Source
		if request.Role == nodeproto.DataTransferDestination {
			object = request.NVRAM.Destination
		}
		if object.Native != nil {
			path := nativeNVRAMPath(object.Native.DomainUUID)
			if err := removeNativeStateTree(path, nvramDirectory); err != nil && !errors.Is(err, os.ErrNotExist) {
				return nodeproto.CrossMigrationEndpointResult{}, err
			}
		}
	}
	return nodeproto.CrossMigrationEndpointResult{ParentOperationID: request.ParentOperationID,
		Target: request.Target, Generation: request.Generation, Power: domain.PowerStateStopped, Removed: true}, nil
}
