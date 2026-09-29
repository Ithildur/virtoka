package native

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"time"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/node/provider"
	"github.com/Ithildur/virtoka/internal/nodeproto"
	"golang.org/x/sys/unix"
)

const migrationChunkSize = 4 << 20

// PrepareNativeMigrationSource performs the irreversible source boundary: the
// exact current incarnation is stopped without a forced power-off, then every
// migration object is resolved through its pinned StorageLocation and hashed.
func (driver *Driver) PrepareNativeMigrationSource(ctx context.Context,
	request nodeproto.NativeMigrationSourceRequest) (nodeproto.NativeMigrationSourceResult, error) {
	if request.Validate() != nil {
		return nodeproto.NativeMigrationSourceResult{}, provider.ErrInvalidTarget
	}
	err := driver.backend.Do(ctx, func(session Session) error {
		ref, config, err := managedDomain(session, request.CurrentTarget, request.CurrentGeneration)
		if err != nil {
			return err
		}
		autostart, err := session.DomainAutostart(ref)
		if err != nil {
			return err
		}
		if autostart {
			return fmt.Errorf("%w: Native migration source bypasses the policy-first onboot controller",
				provider.ErrConfigChanged)
		}
		revision, err := configurationDigest(config)
		if err != nil || revision != request.ExpectedRevision || request.Configuration.OnBoot != config.Spec.OnBoot {
			return fmt.Errorf("%w: Native migration source revision changed before stop",
				provider.ErrConfigChanged)
		}
		if err := validateMigrationTPMIntent(config, request.TPM); err != nil {
			return err
		}
		if request.Configuration.Firmware.Type == "uefi" &&
			(request.NVRAM == nil || request.NVRAM.Source.DomainUUID != ref.UUID ||
				!pathInside(config.NVRAM, nvramDirectory)) {
			return provider.ErrOwnershipConflict
		}
		power, err := session.DomainState(ref)
		if err != nil {
			return err
		}
		switch power {
		case domain.PowerStateStopped:
			return nil
		case domain.PowerStateRunning:
			return session.ShutdownDomain(ref)
		default:
			return provider.ErrProviderBusy
		}
	})
	if err != nil {
		return nodeproto.NativeMigrationSourceResult{}, err
	}
	grace, cancel := context.WithTimeoutCause(ctx, 2*time.Minute, provider.ErrProviderBusy)
	err = driver.waitStopped(grace, request.CurrentTarget, request.CurrentGeneration)
	if err != nil && grace.Err() != nil {
		err = context.Cause(grace)
	}
	cancel()
	if err != nil {
		return nodeproto.NativeMigrationSourceResult{}, err
	}
	var config domainConfig
	var revision, artifactDigest string
	err = driver.backend.Do(ctx, func(session Session) error {
		ref, current, err := managedDomain(session, request.CurrentTarget, request.CurrentGeneration)
		if err != nil {
			return err
		}
		config = current
		power, err := session.DomainState(ref)
		if err != nil {
			return err
		}
		if power != domain.PowerStateStopped {
			return provider.ErrProviderBusy
		}
		autostart, err := session.DomainAutostart(ref)
		if err != nil {
			return err
		}
		if autostart {
			return fmt.Errorf("%w: Native migration source autostart fence was not committed",
				provider.ErrConfigChanged)
		}
		artifacts, err := protectedProviderArtifacts(session, ref.UUID, config.raw)
		if err != nil {
			return err
		}
		defer clearProviderArtifacts(artifacts)
		if artifacts.Digest != request.ExpectedArtifactSetDigest {
			return fmt.Errorf("%w: Native migration Provider artifact changed after stop",
				provider.ErrConfigChanged)
		}
		revision, err = configurationDigest(config)
		if err != nil || revision != request.ExpectedRevision {
			return fmt.Errorf("%w: Native migration source revision changed after stop",
				provider.ErrConfigChanged)
		}
		artifactDigest = artifacts.Digest
		return nil
	})
	if err != nil {
		return nodeproto.NativeMigrationSourceResult{}, err
	}
	volumes := slices.Clone(request.Volumes)
	for index := range volumes {
		path, err := driver.migrationSourcePath(ctx, config, request.Configuration, volumes[index])
		if err != nil {
			return nodeproto.NativeMigrationSourceResult{}, err
		}
		digest, size, err := driver.digest(ctx, path)
		if err != nil {
			return nodeproto.NativeMigrationSourceResult{}, err
		}
		volumes[index].Manifest = domain.ObjectManifest{ObjectID: volumes[index].SourceVolumeID,
			SizeBytes: size, Digest: digest, ChunkSize: migrationChunkSize}
	}
	for _, media := range request.Media {
		if err := driver.verifyMigrationMedia(ctx, config, media, true); err != nil {
			return nodeproto.NativeMigrationSourceResult{}, err
		}
	}
	tpm, err := driver.captureMigrationTPM(ctx, config, request)
	if err != nil {
		return nodeproto.NativeMigrationSourceResult{}, err
	}
	var nvram *nodeproto.NativeMigrationNVRAM
	if request.Configuration.Firmware.Type == "uefi" {
		if request.NVRAM == nil || request.NVRAM.Source.DomainUUID != request.CurrentTarget.Native.DomainUUID ||
			!pathInside(config.NVRAM, nvramDirectory) {
			return nodeproto.NativeMigrationSourceResult{}, provider.ErrOwnershipConflict
		}
		digest, size, err := driver.digest(ctx, config.NVRAM)
		if err != nil {
			return nodeproto.NativeMigrationSourceResult{}, err
		}
		value := *request.NVRAM
		value.Manifest = domain.ObjectManifest{ObjectID: "nvram", SizeBytes: size,
			Digest: digest, ChunkSize: migrationChunkSize}
		nvram = &value
	} else if request.NVRAM != nil {
		return nodeproto.NativeMigrationSourceResult{}, provider.ErrInvalidTarget
	}
	result := nodeproto.NativeMigrationSourceResult{
		ParentOperationID: request.ParentOperationID, CurrentTarget: request.CurrentTarget,
		CurrentGeneration: request.CurrentGeneration, ReplacementTarget: request.ReplacementTarget,
		Configuration: request.Configuration, ConfigurationDigest: revision,
		ProviderArtifactSetDigest: artifactDigest,
		OnBoot:                    config.Spec.OnBoot, Volumes: volumes, Media: request.Media, NVRAM: nvram,
		TPM: tpm,
	}
	if result.Validate() != nil {
		return nodeproto.NativeMigrationSourceResult{}, fmt.Errorf("Native migration source result is invalid")
	}
	return result, nil
}

func (driver *Driver) migrationSourcePath(ctx context.Context, config domainConfig,
	committed domain.NativeConfig, volume nodeproto.NativeMigrationVolume) (string, error) {
	attachmentIndex := slices.IndexFunc(committed.Disks, func(disk domain.NativeDiskAttachment) bool {
		return disk.VolumeID == volume.SourceVolumeID && disk.Role == volume.Role &&
			disk.DeviceIndex == volume.DeviceIndex
	})
	if attachmentIndex < 0 {
		return "", provider.ErrConfigChanged
	}
	attachment := committed.Disks[attachmentIndex]
	diskIndex := slices.IndexFunc(config.ObservedDisks, func(disk observedDomainDisk) bool {
		return disk.Target == attachment.Target
	})
	if diskIndex < 0 {
		return "", provider.ErrConfigChanged
	}
	wanted := config.ObservedDisks[diskIndex]
	if wanted.Type != "file" || wanted.ObjectID == "" || wanted.ObjectID != volume.Source.ObjectPath ||
		wanted.Bus != attachment.Bus || wanted.Format != attachment.Format {
		return "", provider.ErrConfigChanged
	}
	info, err := driver.resolveMigrationVolume(ctx, volume.Source)
	if err != nil || info.Path != wanted.Path ||
		info.Capacity != volume.DestinationVolume.SizeBytes {
		return "", provider.ErrOwnershipConflict
	}
	return info.Path, nil
}

// PrepareNativeMigrationDestination reserves exact operation-owned backend
// objects. It deliberately does not define or start the destination domain.
func (driver *Driver) PrepareNativeMigrationDestination(ctx context.Context,
	request nodeproto.NativeMigrationDestinationRequest) (nodeproto.NativeMigrationEndpointResult, error) {
	if request.Validate() != nil || request.NativePolicy != nil {
		return nodeproto.NativeMigrationEndpointResult{}, provider.ErrInvalidTarget
	}
	if err := driver.checkMigrationDestination(ctx, request); err != nil {
		return nodeproto.NativeMigrationEndpointResult{}, err
	}
	for _, volume := range request.Source.Volumes {
		if err := driver.ensureMigrationDestinationVolume(ctx, volume); err != nil {
			return nodeproto.NativeMigrationEndpointResult{}, err
		}
	}
	for _, media := range request.Source.Media {
		if err := driver.verifyMigrationMedia(ctx, domainConfig{}, media, false); err != nil {
			return nodeproto.NativeMigrationEndpointResult{}, err
		}
	}
	if request.Source.NVRAM != nil {
		if err := ensureMigrationNVRAM(request.Source.ReplacementTarget.Native.DomainUUID); err != nil {
			return nodeproto.NativeMigrationEndpointResult{}, err
		}
	}
	if request.Source.TPM != nil {
		if err := driver.ensureMigrationTPMDestination(*request.Source.TPM); err != nil {
			return nodeproto.NativeMigrationEndpointResult{}, err
		}
	}
	if request.ProviderArtifacts != nil {
		if _, err := driver.renderArtifactMigrationDomain(ctx, request); err != nil {
			return nodeproto.NativeMigrationEndpointResult{}, err
		}
	}
	return migrationEndpoint(request.Source, nodeproto.NativeMigrationDestinationStaged,
		domain.PowerStateStopped, ""), nil
}

func (driver *Driver) checkMigrationDestination(ctx context.Context, request nodeproto.NativeMigrationDestinationRequest) error {
	if !migrationBridgesAvailable(request.NICs) {
		return provider.ErrCapabilityMissing
	}
	return driver.backend.Do(ctx, func(session Session) error {
		if err := validateMigrationDestinationCapability(session, request.Source.Configuration, false); err != nil {
			return err
		}
		domains, err := session.Domains()
		if err != nil {
			return err
		}
		for _, ref := range domains {
			if ref.UUID == request.Source.ReplacementTarget.Native.DomainUUID {
				return provider.ErrOwnershipConflict
			}
		}
		return nil
	})
}

// InspectNativeMigrationPreparation verifies every prepared object without
// creating it. Disk placeholders alone do not prove that staging completed.
func (driver *Driver) InspectNativeMigrationPreparation(ctx context.Context,
	request nodeproto.NativeMigrationDestinationRequest) (nodeproto.NativeMigrationEndpointResult, error) {
	if request.Validate() != nil || request.NativePolicy != nil {
		return nodeproto.NativeMigrationEndpointResult{}, provider.ErrInvalidTarget
	}
	if err := driver.checkMigrationDestination(ctx, request); err != nil {
		return nodeproto.NativeMigrationEndpointResult{}, err
	}
	for _, volume := range request.Source.Volumes {
		object, err := driver.storage.Info(ctx, volume.DestinationVolume.Location, volume.DestinationVolume.ObjectPath)
		if err != nil || object.StoredSize != volume.Manifest.SizeBytes {
			return nodeproto.NativeMigrationEndpointResult{}, provider.ErrConfigChanged
		}
	}
	for _, media := range request.Source.Media {
		if err := driver.verifyMigrationMedia(ctx, domainConfig{}, media, false); err != nil {
			return nodeproto.NativeMigrationEndpointResult{}, err
		}
	}
	if request.Source.NVRAM != nil {
		file, err := openNativeStateFile(nativeNVRAMPath(request.Source.ReplacementTarget.Native.DomainUUID), unix.O_RDONLY)
		if err != nil {
			return nodeproto.NativeMigrationEndpointResult{}, err
		}
		info, statErr := file.Stat()
		closeErr := file.Close()
		if statErr != nil || closeErr != nil || !info.Mode().IsRegular() {
			return nodeproto.NativeMigrationEndpointResult{}, provider.ErrConfigChanged
		}
	}
	if request.Source.TPM != nil {
		path, err := driver.migrationTPMSpoolPath(request.Source.TPM.Destination)
		if err != nil {
			return nodeproto.NativeMigrationEndpointResult{}, err
		}
		file, err := openMigrationTPMSpool(path, false)
		if err != nil {
			return nodeproto.NativeMigrationEndpointResult{}, err
		}
		info, statErr := file.Stat()
		closeErr := file.Close()
		if statErr != nil || closeErr != nil || info.Size() != int64(request.Source.TPM.Manifest.SizeBytes) {
			return nodeproto.NativeMigrationEndpointResult{}, provider.ErrConfigChanged
		}
	}
	if request.ProviderArtifacts != nil {
		if _, err := driver.renderArtifactMigrationDomain(ctx, request); err != nil {
			return nodeproto.NativeMigrationEndpointResult{}, err
		}
	}
	return migrationEndpoint(request.Source, nodeproto.NativeMigrationDestinationStaged,
		domain.PowerStateStopped, ""), nil
}

func (driver *Driver) verifyMigrationMedia(ctx context.Context, config domainConfig,
	media nodeproto.NativeMigrationMedia, source bool) error {
	object, attachment := media.Destination, media.DestinationAttachment
	if source {
		object, attachment = media.Source, media.SourceAttachment
		if _, present := nativeRuntimeMediaAttachment(config, attachment); !present {
			return provider.ErrConfigChanged
		}
	}
	if object.Location == nil {
		return provider.ErrInvalidTarget
	}
	path, err := driver.storage.Path(*object.Location, object.ObjectPath)
	if err != nil || !validManagedPath(path) {
		return provider.ErrOwnershipConflict
	}
	if source {
		matched := false
		for _, disk := range config.ObservedDisks {
			if disk.Device == "cdrom" && disk.Target == attachment.Device && disk.Path == path {
				matched = true
				break
			}
		}
		if !matched {
			return provider.ErrOwnershipConflict
		}
	}
	digest, size, err := driver.digest(ctx, path)
	if err != nil || digest != media.Manifest.Digest || size != media.Manifest.SizeBytes {
		return provider.ErrConfigChanged
	}
	return nil
}

func migrationBridgesAvailable(wanted []nodeproto.NativeProvisionNIC) bool {
	observed, err := readLinuxInterfaces()
	if err != nil {
		return false
	}
	active := make(map[string]bool, len(observed))
	for _, bridge := range observed {
		if bridge.Kind == "bridge" || bridge.Kind == "" {
			active[bridge.Name] = bridge.Active
		}
	}
	for _, nic := range wanted {
		if !active[nic.Bridge] {
			return false
		}
	}
	return true
}

func (driver *Driver) ensureMigrationDestinationVolume(ctx context.Context,
	volume nodeproto.NativeMigrationVolume) error {
	target := volume.DestinationVolume
	info, err := driver.storage.Info(ctx, target.Location, target.ObjectPath)
	if err == nil {
		if info.StoredSize != volume.Manifest.SizeBytes {
			return provider.ErrOwnershipConflict
		}
		return nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	storage, err := driver.storage.Inspect(target.Location)
	if err != nil || storage.Available < volume.Manifest.SizeBytes {
		return provider.ErrProviderUnavailable
	}
	_, err = driver.storage.Create(ctx, target.Location, target.ObjectPath, "raw", volume.Manifest.SizeBytes)
	return err
}

func ensureMigrationNVRAM(uuid string) error {
	info, err := os.Stat(nvramDirectory)
	if err != nil || !info.IsDir() {
		return provider.ErrProviderUnavailable
	}
	path := nativeNVRAMPath(uuid)
	fd, err := unix.Open(path, unix.O_RDWR|unix.O_CREAT|unix.O_EXCL|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0o600)
	if err == nil {
		return unix.Close(fd)
	}
	if !errors.Is(err, unix.EEXIST) {
		return err
	}
	file, err := os.OpenFile(path, os.O_RDWR|unix.O_NOFOLLOW, 0)
	if err != nil {
		return err
	}
	defer file.Close()
	info, err = file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return provider.ErrOwnershipConflict
	}
	return nil
}

// ActivateNativeMigrationDestination verifies the completed byte contract,
// defines the replacement incarnation, then starts it through the same
// policy-before-tap boundary as every other Native start.
func (driver *Driver) ActivateNativeMigrationDestination(ctx context.Context,
	request nodeproto.NativeMigrationDestinationRequest) (nodeproto.NativeMigrationEndpointResult, error) {
	if request.Validate() != nil || request.NativePolicy == nil {
		return nodeproto.NativeMigrationEndpointResult{}, provider.ErrInvalidTarget
	}
	policies, err := request.NativePolicy.Compile()
	if err != nil {
		return nodeproto.NativeMigrationEndpointResult{}, provider.ErrInvalidTarget
	}
	for _, volume := range request.Source.Volumes {
		object := migrationDestinationObject(volume)
		if err := driver.verifyMigrationObject(ctx, object, volume.Manifest); err != nil {
			return nodeproto.NativeMigrationEndpointResult{}, err
		}
	}
	for _, media := range request.Source.Media {
		if err := driver.verifyMigrationMedia(ctx, domainConfig{}, media, false); err != nil {
			return nodeproto.NativeMigrationEndpointResult{}, err
		}
	}
	if request.Source.NVRAM != nil {
		if err := driver.verifyMigrationObject(ctx, request.Source.NVRAM.Destination,
			request.Source.NVRAM.Manifest); err != nil {
			return nodeproto.NativeMigrationEndpointResult{}, err
		}
	}
	if err := verifyMigrationTPMDestination(request.Source.TPM); err != nil {
		return nodeproto.NativeMigrationEndpointResult{}, err
	}
	err = driver.backend.Do(ctx, func(session Session) error {
		if err := validateMigrationDestinationCapability(session, request.Source.Configuration, false); err != nil {
			return err
		}
		domains, err := session.Domains()
		if err != nil {
			return err
		}
		var ref DomainRef
		for _, candidate := range domains {
			if candidate.UUID == request.Source.ReplacementTarget.Native.DomainUUID {
				ref = candidate
				break
			}
		}
		if ref.UUID == "" {
			if request.UpdateNetwork {
				if err := driver.updateMigrationNetwork(request); err != nil {
					return err
				}
			}
			var compatibility *nwFilterCompatibility
			var createdFilters []string
			if request.ProviderArtifacts != nil {
				compatibility, err = newNWFilterCompatibility(session, *request.ProviderArtifacts)
				if err == nil {
					createdFilters, err = compatibility.restore()
				}
				if err != nil {
					return err
				}
			}
			document, err := driver.renderMigrationDomain(ctx, request)
			if err != nil {
				return errors.Join(provider.ErrInvalidTarget, compatibility.rollback(createdFilters))
			}
			ref, err = session.DefineDomain(document)
			if err != nil {
				return errors.Join(err, compatibility.rollback(createdFilters))
			}
			if ref.UUID != request.Source.ReplacementTarget.Native.DomainUUID {
				return provider.ErrOwnershipConflict
			}
		}
		config, err := managedMigrationDestination(session, request)
		if err != nil {
			return err
		}
		if err := driver.verifyMigratedTPM(config, request.Source.TPM); err != nil {
			return err
		}
		if err := disableMigrationAutostart(session, ref); err != nil {
			return err
		}
		power, err := session.DomainState(ref)
		if err != nil || power != domain.PowerStateStopped && power != domain.PowerStateRunning {
			return provider.ErrProviderBusy
		}
		if config.Spec.OnBoot != request.Source.OnBoot {
			return provider.ErrConfigChanged
		}
		return nil
	})
	if err == nil {
		_, err = driver.StartLifecycleWithPolicy(ctx, nodeproto.MethodServerStart,
			request.Source.ReplacementTarget, request.Source.CurrentGeneration+1, policies)
	}
	if err != nil {
		return nodeproto.NativeMigrationEndpointResult{}, err
	}
	observed, observeErr := driver.ObserveNativeMigration(ctx, nodeproto.NativeMigrationObserveRequest{
		ParentOperationID: request.Source.ParentOperationID, Role: nodeproto.DataTransferDestination,
		Target: request.Source.ReplacementTarget, Generation: request.Source.CurrentGeneration + 1,
		Volumes: request.Source.Volumes,
	})
	if observeErr == nil && observed.Outcome == nodeproto.NativeMigrationDestinationRunning {
		return observed, nil
	}
	if observeErr != nil {
		return nodeproto.NativeMigrationEndpointResult{}, observeErr
	}
	return nodeproto.NativeMigrationEndpointResult{}, provider.ErrProviderBusy
}

func disableMigrationAutostart(session Session, ref DomainRef) error {
	if err := session.SetDomainAutostart(ref, false); err != nil {
		return err
	}
	observed, err := session.DomainAutostart(ref)
	if err != nil || observed {
		return provider.ErrConfigChanged
	}
	return nil
}

func (driver *Driver) verifyMigrationObject(ctx context.Context,
	object nodeproto.NativeDataTransferObject, manifest domain.ObjectManifest) error {
	var path string
	if object.Kind == nodeproto.NativeDataTransferNVRAM {
		path = nativeNVRAMPath(object.DomainUUID)
	} else {
		resolved, err := driver.resolveMigrationVolume(ctx, object)
		if err != nil {
			return err
		}
		path = resolved.Path
	}
	digest, size, err := driver.digest(ctx, path)
	if err != nil || digest != manifest.Digest || size != manifest.SizeBytes {
		return provider.ErrConfigChanged
	}
	return nil
}

func (driver *Driver) renderMigrationDomain(ctx context.Context,
	request nodeproto.NativeMigrationDestinationRequest) (string, error) {
	if request.ProviderArtifacts == nil {
		return "", provider.ErrInvalidTarget
	}
	return driver.renderArtifactMigrationDomain(ctx, request)
}

func (driver *Driver) updateMigrationNetwork(request nodeproto.NativeMigrationDestinationRequest) error {
	for _, volume := range request.Source.Volumes {
		if volume.Role != "cloud_init" {
			continue
		}
		target := volume.DestinationVolume
		seed, err := driver.networkSeed(target.Location, target.ObjectPath, request.NICs)
		if err != nil {
			return err
		}
		defer clear(seed)
		return driver.storage.Replace(target.Location, target.ObjectPath, bytes.NewReader(seed), uint64(len(seed)))
	}
	return provider.ErrCapabilityMissing
}

func nativeMigrationCPU(cpu domain.NativeCPUProfile) (string, bool) {
	if cpu.Mode == "host-model" {
		return cpu.Model, domain.ValidCPUType(cpu.Model)
	}
	return cpu.CPUType()
}

func validateMigrationDestinationCapability(session Session, config domain.NativeConfig, live bool) error {
	capability, err := readNativeMachineCapability(session, nativeMachineIdentity{
		Architecture: config.Machine.Architecture, Machine: config.Machine.Machine,
	})
	if err != nil || !capability.SupportsMigration(config, live) {
		return provider.ErrCapabilityMissing
	}
	return nil
}

func managedMigrationDestination(session Session,
	request nodeproto.NativeMigrationDestinationRequest) (domainConfig, error) {
	ref, config, err := managedDomain(session, request.Source.ReplacementTarget,
		request.Source.CurrentGeneration+1)
	if err != nil {
		return domainConfig{}, err
	}
	expected := make(map[string]struct{}, len(request.Source.Volumes))
	for _, volume := range request.Source.Volumes {
		expected[volume.DestinationVolume.ObjectPath] = struct{}{}
	}
	disks := slices.Clone(config.Disks)
	if config.CloudInit != nil {
		disks = append(disks, *config.CloudInit)
	}
	for _, disk := range disks {
		delete(expected, disk.ObjectID)
	}
	if len(expected) != 0 || ref.UUID != request.Source.ReplacementTarget.Native.DomainUUID {
		return domainConfig{}, provider.ErrOwnershipConflict
	}
	return config, nil
}

// ObserveNativeMigration is a read-only fact query used for lost responses and
// explicit resolution. It never infers a destination start from an RPC error.
func (driver *Driver) ObserveNativeMigration(ctx context.Context,
	request nodeproto.NativeMigrationObserveRequest) (nodeproto.NativeMigrationEndpointResult, error) {
	if request.Validate() != nil {
		return nodeproto.NativeMigrationEndpointResult{}, provider.ErrInvalidTarget
	}
	var result nodeproto.NativeMigrationEndpointResult
	err := driver.backend.Do(ctx, func(session Session) error {
		domains, err := session.Domains()
		if err != nil {
			return err
		}
		present := false
		for _, ref := range domains {
			if ref.UUID == request.Target.Native.DomainUUID {
				present = true
				break
			}
		}
		objects, anyObject, err := driver.migrationObjectsPresent(ctx, request.Role, request.Volumes)
		if err != nil {
			return err
		}
		outcome := nodeproto.NativeMigrationUncertain
		power := domain.PowerStateUnknown
		digest := ""
		if present {
			ref, config, err := managedDomain(session, request.Target, request.Generation)
			if err != nil {
				return err
			}
			power, err = session.DomainState(ref)
			if err != nil {
				return err
			}
			autostart, err := session.DomainAutostart(ref)
			if err != nil {
				return err
			}
			if autostart {
				return provider.ErrConfigChanged
			}
			digest, err = configurationDigest(config)
			if err != nil || request.ExpectedRevision != "" && digest != request.ExpectedRevision {
				return provider.ErrConfigChanged
			}
			if request.Role == nodeproto.DataTransferSource {
				outcome = nodeproto.NativeMigrationSourceCurrent
			} else if power == domain.PowerStateRunning && objects {
				outcome = nodeproto.NativeMigrationDestinationRunning
			} else if power == domain.PowerStateStopped && objects {
				outcome = nodeproto.NativeMigrationDestinationStaged
			}
		} else if request.Role == nodeproto.DataTransferDestination && objects {
			outcome, power = nodeproto.NativeMigrationDestinationStaged, domain.PowerStateStopped
		}
		result = nodeproto.NativeMigrationEndpointResult{ParentOperationID: request.ParentOperationID,
			Target: request.Target, Generation: request.Generation, Outcome: outcome, Power: power,
			ConfigurationDigest: digest, VolumeObjectIDs: migrationObjectIDs(request.Role, request.Volumes),
			Removed: !present && !anyObject}
		if result.Removed {
			result.Removed, err = driver.migrationStateRemoved(request)
			if err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return nodeproto.NativeMigrationEndpointResult{}, err
	}
	if result.Validate() != nil {
		return nodeproto.NativeMigrationEndpointResult{}, fmt.Errorf("Native migration observation is invalid")
	}
	return result, nil
}

// CleanupNativeMigration removes only an explicitly selected, exact stopped
// incarnation and the exact object set already pinned by the parent migration.
func (driver *Driver) CleanupNativeMigration(ctx context.Context,
	request nodeproto.NativeMigrationCleanupRequest) (nodeproto.NativeMigrationEndpointResult, error) {
	if request.Validate() != nil {
		return nodeproto.NativeMigrationEndpointResult{}, provider.ErrInvalidTarget
	}
	result := nodeproto.NativeMigrationEndpointResult{ParentOperationID: request.ParentOperationID,
		Target: request.Target, Generation: request.Generation, Outcome: nodeproto.NativeMigrationUncertain,
		Power: domain.PowerStateStopped, Removed: true}
	var mutableState []nativeBackupStateSource
	err := driver.backend.Do(ctx, func(session Session) error {
		domains, err := session.Domains()
		if err != nil {
			return err
		}
		var ref DomainRef
		for _, candidate := range domains {
			if candidate.UUID == request.Target.Native.DomainUUID {
				ref = candidate
				break
			}
		}
		_, _, err = driver.migrationObjectsPresent(ctx, request.Role, request.Volumes)
		if err != nil {
			return err
		}
		if ref.UUID != "" {
			ref, config, err := managedDomain(session, request.Target, request.Generation)
			if err != nil {
				return err
			}
			power, err := session.DomainState(ref)
			if err != nil || power != domain.PowerStateStopped {
				return provider.ErrProviderBusy
			}
			autostart, err := session.DomainAutostart(ref)
			if err != nil {
				return err
			}
			if autostart {
				return provider.ErrConfigChanged
			}
			digest, err := configurationDigest(config)
			if err != nil || digest != request.ExpectedRevision {
				return provider.ErrConfigChanged
			}
			sources, err := nativeBackupStateSources(config)
			if err != nil {
				return err
			}
			for _, source := range sources {
				switch source.Kind {
				case "nvram":
					if request.NVRAM == nil {
						return provider.ErrConfigChanged
					}
				case "tpm":
					if request.TPM == nil || request.TPM.SourceType != source.SourceType {
						return provider.ErrConfigChanged
					}
				default:
					return provider.ErrCapabilityMissing
				}
			}
			if (request.NVRAM != nil) != slices.ContainsFunc(sources,
				func(source nativeBackupStateSource) bool { return source.Kind == "nvram" }) ||
				(request.TPM != nil) != slices.ContainsFunc(sources,
					func(source nativeBackupStateSource) bool { return source.Kind == "tpm" }) {
				return provider.ErrConfigChanged
			}
			mutableState = slices.Clone(sources)
			if err := session.UndefineDomain(ref); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return nodeproto.NativeMigrationEndpointResult{}, err
	}
	for _, volume := range request.Volumes {
		object := volume.Source
		if request.Role == nodeproto.DataTransferDestination {
			object = migrationDestinationObject(volume)
		}
		if err := driver.deleteMigrationVolume(object); err != nil && !errors.Is(err, os.ErrNotExist) {
			return nodeproto.NativeMigrationEndpointResult{}, err
		}
	}
	if len(mutableState) == 0 && request.Role == nodeproto.DataTransferDestination {
		if request.NVRAM != nil {
			mutableState = append(mutableState, nativeBackupStateSource{Kind: "nvram",
				Path: nativeNVRAMPath(request.NVRAM.DomainUUID), SourceType: "file"})
		}
		if request.TPM != nil {
			path, err := nativeTPMStatePath(request.TPM.DomainUUID,
				request.TPM.Generation, request.TPM.SourceType)
			if err != nil {
				return nodeproto.NativeMigrationEndpointResult{}, err
			}
			mutableState = append(mutableState, nativeBackupStateSource{Kind: "tpm",
				Path: path, SourceType: request.TPM.SourceType})
		}
	}
	for _, state := range mutableState {
		root := nvramDirectory
		if state.Kind == "tpm" {
			root = swtpmStateDirectory
		}
		if err := removeNativeStateTree(state.Path, root); err != nil && !errors.Is(err, os.ErrNotExist) {
			return nodeproto.NativeMigrationEndpointResult{}, err
		}
	}
	if request.TPM != nil {
		if err := driver.removeMigrationTPMSpool(*request.TPM); err != nil {
			return nodeproto.NativeMigrationEndpointResult{}, err
		}
	}
	return result, nil
}

func (driver *Driver) resolveMigrationVolume(ctx context.Context,
	object nodeproto.NativeDataTransferObject) (nativeStorageObject, error) {
	if object.Validate() != nil || object.Kind != nodeproto.NativeDataTransferVolume {
		return nativeStorageObject{}, provider.ErrInvalidTarget
	}
	return driver.storage.Info(ctx, *object.Location, object.ObjectPath)
}

func (driver *Driver) deleteMigrationVolume(object nodeproto.NativeDataTransferObject) error {
	if object.Validate() != nil || object.Kind != nodeproto.NativeDataTransferVolume {
		return provider.ErrInvalidTarget
	}
	return driver.storage.Delete(*object.Location, object.ObjectPath)
}

func (driver *Driver) migrationObjectsPresent(ctx context.Context, role nodeproto.DataTransferRole,
	volumes []nodeproto.NativeMigrationVolume) (bool, bool, error) {
	if len(volumes) == 0 {
		return false, false, nil
	}
	all, any := true, false
	for _, volume := range volumes {
		object := volume.Source
		if role == nodeproto.DataTransferDestination {
			object = migrationDestinationObject(volume)
		}
		_, err := driver.resolveMigrationVolume(ctx, object)
		if errors.Is(err, os.ErrNotExist) {
			all = false
			continue
		}
		if err != nil {
			return false, false, err
		}
		any = true
	}
	return all, any, nil
}

func migrationDestinationObject(volume nodeproto.NativeMigrationVolume) nodeproto.NativeDataTransferObject {
	return nodeproto.NativeDataTransferObject{Kind: nodeproto.NativeDataTransferVolume,
		Location: &volume.DestinationVolume.Location, ObjectPath: volume.DestinationVolume.ObjectPath}
}

func migrationEndpoint(source nodeproto.NativeMigrationSourceResult, outcome nodeproto.NativeMigrationOutcome,
	power domain.PowerState, digest string) nodeproto.NativeMigrationEndpointResult {
	return nodeproto.NativeMigrationEndpointResult{ParentOperationID: source.ParentOperationID,
		Target: source.ReplacementTarget, Generation: source.CurrentGeneration + 1,
		Outcome: outcome, Power: power, ConfigurationDigest: digest,
		VolumeObjectIDs: nodeproto.SortedNativeMigrationObjectIDs(source.Volumes)}
}

func migrationObjectIDs(role nodeproto.DataTransferRole,
	volumes []nodeproto.NativeMigrationVolume) []string {
	result := make([]string, 0, len(volumes))
	for _, volume := range volumes {
		if role == nodeproto.DataTransferSource {
			result = append(result, volume.Source.ObjectPath)
		} else {
			result = append(result, volume.DestinationVolume.ObjectPath)
		}
	}
	slices.Sort(result)
	return result
}
