package native

import (
	"bytes"
	"context"
	"errors"
	"io"
	"slices"
	"time"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/node/provider"
	"github.com/Ithildur/virtoka/internal/nodeproto"
)

type liveMigrationBackend interface {
	migration(context.Context, domain.LiveMigrationSessionID, time.Time, migrationConnectionStep, func(Session) error) error
	closeMigration(domain.LiveMigrationSessionID)
}

func (driver *Driver) migration(ctx context.Context, plan nodeproto.LiveMigrationPlan,
	step migrationConnectionStep, action func(Session) error) error {
	backend, ok := driver.backend.(liveMigrationBackend)
	if !ok {
		return provider.ErrCapabilityMissing
	}
	return backend.migration(ctx, plan.SessionID, plan.ExpiresAt, step, action)
}

// CloseLiveMigration releases the local protocol connection before explicit
// resolution or after a phase cannot durably commit its result. It does not
// infer the VM's outcome; endpoint observation remains authoritative.
func (driver *Driver) CloseLiveMigration(id domain.LiveMigrationSessionID) {
	if backend, ok := driver.backend.(liveMigrationBackend); ok {
		backend.closeMigration(id)
	}
}

// BeginLiveMigrationSource validates the exact running source and starts the
// client-coordinated libvirt v3 protocol. The returned XML is opaque upstream
// material; it is sanitized and remains confined to the authenticated Node
// control lane.
func (driver *Driver) BeginLiveMigrationSource(ctx context.Context,
	request nodeproto.LiveMigrationSourceBeginRequest,
	sendCloudInit func(context.Context, domain.LiveMigrationSessionID, string, io.Reader) error) (nodeproto.LiveMigrationSourceBeginResult, error) {
	if request.Validate() != nil {
		return nodeproto.LiveMigrationSourceBeginResult{}, provider.ErrInvalidTarget
	}
	plan := request.Plan
	var result nodeproto.LiveMigrationSourceBeginResult
	err := driver.migration(ctx, plan, migrationConnectionBegin, func(session Session) error {
		migration, ok := session.(DomainLiveMigrationSession)
		if !ok {
			return provider.ErrCapabilityMissing
		}
		ref, config, err := managedDomain(session, plan.Target, plan.SourceGeneration)
		if err != nil {
			return err
		}
		power, err := session.DomainState(ref)
		if err != nil || power != domain.PowerStateRunning {
			return provider.ErrProviderBusy
		}
		autostart, err := session.DomainAutostart(ref)
		if err != nil || autostart {
			return provider.ErrConfigChanged
		}
		revision, err := configurationDigest(config)
		if err != nil || revision != plan.ExpectedRevision ||
			config.Spec.OnBoot != plan.Configuration.OnBoot {
			return provider.ErrConfigChanged
		}
		if err := driver.verifyLiveMigrationSourceStorage(ctx, config, plan); err != nil {
			return err
		}
		for _, media := range plan.Media {
			if err := driver.verifyMigrationMedia(ctx, config, media, true); err != nil {
				return err
			}
		}
		artifacts, err := protectedProviderArtifacts(session, ref.UUID, config.raw)
		if err != nil {
			return err
		}
		if artifacts.Digest != plan.ProviderArtifactSetDigest {
			clearProviderArtifacts(artifacts)
			return provider.ErrConfigChanged
		}
		defer clearProviderArtifacts(artifacts)
		if volume, ok := plan.CloudInit(); ok {
			file, err := driver.storage.Open(*volume.Source.Location, volume.Source.ObjectPath, false)
			if err != nil {
				return err
			}
			defer file.Close()
			if err := sendCloudInit(ctx, plan.SessionID, volume.VolumeID, file); err != nil {
				return err
			}
		}
		cookie, migrationDocument, err := migration.BeginDomainMigration(ref,
			liveMigrationOptions(plan))
		if err != nil {
			return err
		}
		protected, err := protectedDomainArtifact(ref.UUID, migrationDocument)
		if err != nil {
			clear(cookie)
			return err
		}
		result, err = nodeproto.NewLiveMigrationSourceBeginResult(plan, cookie,
			protected.Data)
		if err != nil {
			clear(protected.Data)
			clear(cookie)
		}
		return err
	})
	return result, err
}

// PrepareLiveMigrationDestination creates only non-shared destination objects,
// rewrites Host-local paths, and asks libvirt to listen on loopback. The Node
// tunnel service owns all externally reachable listeners.
func (driver *Driver) PrepareLiveMigrationDestination(ctx context.Context,
	request nodeproto.LiveMigrationDestinationPrepareRequest,
	artifacts nodeproto.NativeProviderArtifactSet,
	diskTarget string, seed []byte) (nodeproto.LiveMigrationDestinationPrepareResult, error) {
	if request.Validate() != nil ||
		artifacts.Validate() != nil || artifacts.Digest != request.Plan.ProviderArtifactSetDigest ||
		!loopbackMigrationURI(diskTarget) {
		return nodeproto.LiveMigrationDestinationPrepareResult{}, provider.ErrInvalidTarget
	}
	if err := driver.prepareLiveMigrationStorage(ctx, request.Plan, seed); err != nil {
		return nodeproto.LiveMigrationDestinationPrepareResult{}, err
	}
	migrationDocument, persistentDocument, err := driver.liveMigrationDefinitions(ctx, request.Plan,
		request.Source, artifacts)
	if err != nil {
		return nodeproto.LiveMigrationDestinationPrepareResult{}, err
	}
	defer clear(migrationDocument)
	defer clear(persistentDocument)
	var result nodeproto.LiveMigrationDestinationPrepareResult
	err = driver.migration(ctx, request.Plan, migrationConnectionBegin, func(session Session) error {
		migration, ok := session.(DomainLiveMigrationSession)
		if !ok {
			return provider.ErrCapabilityMissing
		}
		if err := validateMigrationDestinationCapability(session, request.Plan.Configuration, true); err != nil {
			return err
		}
		domains, err := session.Domains()
		if err != nil {
			return err
		}
		if slices.ContainsFunc(domains, func(ref DomainRef) bool {
			return ref.UUID == request.Plan.Target.Native.DomainUUID
		}) {
			return provider.ErrOwnershipConflict
		}
		compatibility, err := newNWFilterCompatibility(session, artifacts)
		if err != nil {
			return err
		}
		createdFilters, err := compatibility.restore()
		if err != nil {
			return err
		}
		cookie, memoryTarget, err := migration.PrepareDomainMigration(liveMigrationOptions(request.Plan),
			request.Source.Cookie, string(migrationDocument), string(persistentDocument), diskTarget)
		if err != nil {
			return errors.Join(err, compatibility.rollback(createdFilters))
		}
		result, err = nodeproto.NewLiveMigrationDestinationPrepareResult(request.Plan,
			request.Source, cookie, memoryTarget, diskTarget)
		return err
	})
	return result, err
}

// PerformLiveMigrationSource executes the non-replayable transfer boundary.
// Both URIs are loopback proxies allocated by the Node tunnel service.
func (driver *Driver) PerformLiveMigrationSource(ctx context.Context,
	request nodeproto.LiveMigrationSourcePerformRequest, memorySource,
	diskSource string) (nodeproto.LiveMigrationSourcePerformResult, error) {
	if request.Validate() != nil || !loopbackMigrationURI(memorySource) ||
		!loopbackMigrationURI(diskSource) {
		return nodeproto.LiveMigrationSourcePerformResult{}, provider.ErrInvalidTarget
	}
	var result nodeproto.LiveMigrationSourcePerformResult
	err := driver.migration(ctx, request.Plan, migrationConnectionContinue, func(session Session) error {
		migration, ok := session.(DomainLiveMigrationSession)
		if !ok {
			return provider.ErrCapabilityMissing
		}
		ref, _, err := managedDomain(session, request.Plan.Target, request.Plan.SourceGeneration)
		if err != nil {
			return err
		}
		cookie, err := migration.PerformDomainMigration(ref, liveMigrationOptions(request.Plan),
			request.Destination.Cookie, memorySource, diskSource)
		if err != nil {
			return err
		}
		result, err = nodeproto.NewLiveMigrationSourcePerformResult(request.Plan,
			request.Destination, cookie)
		return err
	})
	return result, err
}

// FinishLiveMigrationDestination commits the paused destination and proves its
// exact platform identity before the source is confirmed.
func (driver *Driver) FinishLiveMigrationDestination(ctx context.Context,
	request nodeproto.LiveMigrationDestinationFinishRequest,
	artifacts nodeproto.NativeProviderArtifactSet) (nodeproto.LiveMigrationDestinationFinishResult, error) {
	if request.Validate() != nil || artifacts.Validate() != nil ||
		artifacts.Digest != request.Plan.ProviderArtifactSetDigest {
		return nodeproto.LiveMigrationDestinationFinishResult{}, provider.ErrInvalidTarget
	}
	migrationDocument, persistentDocument, err := driver.liveMigrationDefinitions(ctx, request.Plan,
		request.Source, artifacts)
	if err != nil {
		return nodeproto.LiveMigrationDestinationFinishResult{}, err
	}
	defer clear(migrationDocument)
	defer clear(persistentDocument)
	var result nodeproto.LiveMigrationDestinationFinishResult
	err = driver.migration(ctx, request.Plan, migrationConnectionFinish, func(session Session) error {
		migration, ok := session.(DomainLiveMigrationSession)
		if !ok {
			return provider.ErrCapabilityMissing
		}
		ref, cookie, err := migration.FinishDomainMigration(liveMigrationOptions(request.Plan),
			request.Perform.Cookie, string(migrationDocument), string(persistentDocument))
		if err != nil {
			return err
		}
		if ref.UUID != request.Plan.Target.Native.DomainUUID {
			return provider.ErrOwnershipConflict
		}
		ref, config, err := managedDomain(session, request.Plan.Target,
			request.Plan.DestinationGeneration)
		if err != nil {
			return err
		}
		if err := disableMigrationAutostart(session, ref); err != nil {
			return err
		}
		power, err := session.DomainState(ref)
		if err != nil || power != domain.PowerStatePaused {
			return provider.ErrProviderBusy
		}
		if !driver.liveMigrationDestinationMatches(ctx, config, request.Plan) {
			return provider.ErrConfigChanged
		}
		digest, err := configurationDigest(config)
		if err != nil {
			return err
		}
		result, err = nodeproto.NewLiveMigrationDestinationFinishResult(request.Plan,
			request.Perform, cookie, ref.UUID, power, digest)
		return err
	})
	return result, err
}

// ConfirmLiveMigrationSource commits libvirt's source-side success decision.
// The stopped persistent source is retained for a later explicit cleanup phase.
func (driver *Driver) ConfirmLiveMigrationSource(ctx context.Context,
	request nodeproto.LiveMigrationSourceConfirmRequest) (nodeproto.LiveMigrationSourceConfirmResult, error) {
	if request.Validate() != nil {
		return nodeproto.LiveMigrationSourceConfirmResult{}, provider.ErrInvalidTarget
	}
	var result nodeproto.LiveMigrationSourceConfirmResult
	err := driver.migration(ctx, request.Plan, migrationConnectionFinish, func(session Session) error {
		migration, ok := session.(DomainLiveMigrationSession)
		if !ok {
			return provider.ErrCapabilityMissing
		}
		ref, _, err := managedDomain(session, request.Plan.Target, request.Plan.SourceGeneration)
		if err != nil {
			return err
		}
		if err := migration.ConfirmDomainMigration(ref, liveMigrationOptions(request.Plan),
			request.Finish.Cookie, false); err != nil {
			return err
		}
		power, err := session.DomainState(ref)
		if err != nil || power != domain.PowerStateStopped {
			return provider.ErrProviderBusy
		}
		result = nodeproto.LiveMigrationSourceConfirmResult{SessionID: request.Plan.SessionID,
			PhaseOperationID: request.Plan.Operations.SourceConfirm,
			FinishDigest:     request.Finish.ProtocolDigest, Confirmed: true, SourcePower: power}
		if result.Validate(request.Plan, request.Finish) != nil {
			return provider.ErrConfigChanged
		}
		return nil
	})
	return result, err
}

// ResumeLiveMigrationDestination performs only the final libvirt resume. The
// RPC layer applies and durably commits the complete NIC policy first.
func (driver *Driver) ResumeLiveMigrationDestination(ctx context.Context,
	request nodeproto.LiveMigrationDestinationResumeRequest) (nodeproto.LiveMigrationDestinationResumeResult, error) {
	if request.Validate() != nil {
		return nodeproto.LiveMigrationDestinationResumeResult{}, provider.ErrInvalidTarget
	}
	var result nodeproto.LiveMigrationDestinationResumeResult
	err := driver.backend.Do(ctx, func(session Session) error {
		pause, ok := session.(DomainPauseSession)
		if !ok {
			return provider.ErrCapabilityMissing
		}
		ref, config, err := managedDomain(session, request.Plan.Target,
			request.Plan.DestinationGeneration)
		if err != nil {
			return err
		}
		digest, err := configurationDigest(config)
		if err != nil || digest != request.Finish.ConfigurationDigest {
			return provider.ErrConfigChanged
		}
		power, err := session.DomainState(ref)
		if err != nil || power != domain.PowerStatePaused {
			return provider.ErrProviderBusy
		}
		if err := pause.ResumeDomain(ref); err != nil {
			return err
		}
		power, err = session.DomainState(ref)
		if err != nil || power != domain.PowerStateRunning {
			return provider.ErrProviderBusy
		}
		result = nodeproto.LiveMigrationDestinationResumeResult{SessionID: request.Plan.SessionID,
			PhaseOperationID: request.Plan.Operations.DestinationResume,
			FinishDigest:     request.Finish.ProtocolDigest, Target: request.Plan.Target,
			BindingGeneration: request.Plan.DestinationGeneration, Power: power,
			ConfigurationDigest: digest}
		if result.Validate(request.Plan, request.Finish) != nil {
			return provider.ErrConfigChanged
		}
		return nil
	})
	return result, err
}

func liveMigrationOptions(plan nodeproto.LiveMigrationPlan) LiveMigrationOptions {
	targets := make([]string, 0, len(plan.Volumes))
	for _, attachment := range plan.Configuration.Disks {
		if !attachment.ReadOnly {
			targets = append(targets, attachment.Target)
		}
	}
	slices.Sort(targets)
	return LiveMigrationOptions{NonShared: true, DiskTargets: targets}
}

func providerDomainDocument(artifacts nodeproto.NativeProviderArtifactSet) ([]byte, error) {
	var result []byte
	for _, artifact := range artifacts.Artifacts {
		if artifact.Kind != "domain" {
			continue
		}
		if result != nil {
			return nil, provider.ErrInvalidTarget
		}
		result = slices.Clone(artifact.Data)
	}
	if len(result) == 0 {
		return nil, provider.ErrInvalidTarget
	}
	return result, nil
}

func (driver *Driver) verifyLiveMigrationSourceStorage(ctx context.Context,
	config domainConfig, plan nodeproto.LiveMigrationPlan) error {
	for _, volume := range plan.Volumes {
		attachmentIndex := slices.IndexFunc(plan.Configuration.Disks,
			func(disk domain.NativeDiskAttachment) bool {
				return disk.VolumeID == volume.VolumeID && disk.Role == volume.Role &&
					disk.DeviceIndex == volume.DeviceIndex
			})
		if attachmentIndex < 0 {
			return provider.ErrConfigChanged
		}
		attachment := plan.Configuration.Disks[attachmentIndex]
		observedIndex := slices.IndexFunc(config.ObservedDisks,
			func(disk observedDomainDisk) bool { return disk.Target == attachment.Target })
		if observedIndex < 0 || volume.Source.Location == nil {
			return provider.ErrConfigChanged
		}
		observed := config.ObservedDisks[observedIndex]
		info, err := driver.storage.Info(ctx, *volume.Source.Location, volume.Source.ObjectPath)
		if err != nil || observed.Path != info.Path || observed.ObjectID != volume.Source.ObjectPath ||
			observed.ReadOnly != attachment.ReadOnly ||
			observed.Bus != attachment.Bus || observed.Format != volume.Format ||
			info.Format != volume.Format || info.Capacity != volume.SizeBytes {
			return provider.ErrOwnershipConflict
		}
	}
	return nil
}

func (driver *Driver) prepareLiveMigrationStorage(ctx context.Context,
	plan nodeproto.LiveMigrationPlan, seed []byte) error {
	if volume, ok := plan.CloudInit(); ok && domain.Bytes(len(seed)) != volume.SizeBytes {
		return provider.ErrInvalidTarget
	}
	for _, volume := range plan.Volumes {
		var err error
		if volume.Role == "cloud_init" {
			_, err = driver.storage.Install(ctx, *volume.Destination.Location,
				volume.Destination.ObjectPath, bytes.NewReader(seed), uint64(len(seed)), false)
		} else {
			_, err = driver.storage.Create(ctx, *volume.Destination.Location,
				volume.Destination.ObjectPath, volume.Format, volume.SizeBytes)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

func (driver *Driver) liveMigrationDefinitions(ctx context.Context, plan nodeproto.LiveMigrationPlan,
	source nodeproto.LiveMigrationSourceBeginResult,
	artifacts nodeproto.NativeProviderArtifactSet) ([]byte, []byte, error) {
	if source.Validate(plan) != nil || artifacts.Validate() != nil ||
		artifacts.Digest != plan.ProviderArtifactSetDigest {
		return nil, nil, provider.ErrInvalidTarget
	}
	persistent, err := providerDomainDocument(artifacts)
	if err != nil {
		return nil, nil, err
	}
	defer clear(persistent)
	nvramPath, tpmState, err := liveMigrationStatePaths(plan, persistent)
	if err != nil {
		return nil, nil, err
	}
	patches, err := driver.liveMigrationDiskPatches(ctx, plan)
	if err != nil {
		return nil, nil, err
	}
	media, err := driver.migrationMediaPatches(ctx, plan.Media, false)
	if err != nil {
		return nil, nil, err
	}
	rewrite := migrationDomainRewrite{Target: plan.Target,
		Generation: plan.DestinationGeneration, NICs: plan.NICs,
		NVRAMPath: nvramPath, TPM: tpmState}
	migrationDocument, err := rewriteMigratedDomainArtifact(source.MigrationDefinition,
		rewrite, patches, media)
	if err != nil {
		return nil, nil, err
	}
	persistentDocument, err := rewriteMigratedDomainArtifact(persistent,
		rewrite, patches, media)
	if err != nil {
		return nil, nil, err
	}
	return []byte(migrationDocument), []byte(persistentDocument), nil
}

func (driver *Driver) preflightLiveMigrationState(plan nodeproto.LiveMigrationPlan,
	artifacts nodeproto.NativeProviderArtifactSet) error {
	persistent, err := providerDomainDocument(artifacts)
	if err != nil {
		return err
	}
	defer clear(persistent)
	if err := validateMigrationHostDependencies(string(persistent)); err != nil {
		return err
	}
	nvramPath, tpmState, err := liveMigrationStatePaths(plan, persistent)
	if err != nil {
		return err
	}
	if nvramPath != "" {
		if err := preflightMigrationStateTarget(nvramDirectory, nvramPath); err != nil {
			return err
		}
	}
	if tpmState != nil {
		return preflightMigrationStateTarget(swtpmStateDirectory, tpmState.Path)
	}
	return nil
}

func liveMigrationStatePaths(plan nodeproto.LiveMigrationPlan,
	persistent []byte) (string, *nativeRestoreStatePath, error) {
	if plan.Target.Native == nil || plan.DestinationGeneration == 0 {
		return "", nil, provider.ErrInvalidTarget
	}
	config, err := parseDomain(string(persistent))
	if err != nil || config.UUID != plan.Target.Native.DomainUUID {
		return "", nil, provider.ErrConfigChanged
	}
	firmware, preserved := observeNativeFirmware(config)
	expected := plan.Configuration.Firmware
	if preserved || firmware.Type != expected.Type || firmware.NVRAM != expected.NVRAM ||
		firmware.SecureBoot != expected.SecureBoot || firmware.TPMModel != expected.TPMModel ||
		firmware.TPMVersion != expected.TPMVersion {
		return "", nil, provider.ErrConfigChanged
	}
	nvramPath := ""
	if firmware.NVRAM {
		if !pathWithin(config.NVRAM, nvramDirectory) {
			return "", nil, provider.ErrCapabilityMissing
		}
		nvramPath = nativeNVRAMPath(plan.Target.Native.DomainUUID)
	}
	if firmware.TPMModel == "" {
		return nvramPath, nil, nil
	}
	tpm, present, err := migrationTPMSource(config)
	if err != nil {
		return "", nil, err
	}
	if !present {
		return "", nil, provider.ErrConfigChanged
	}
	path, err := nativeTPMStatePath(plan.Target.Native.DomainUUID,
		plan.DestinationGeneration, tpm.SourceType)
	if err != nil {
		return "", nil, err
	}
	return nvramPath, &nativeRestoreStatePath{SourceType: tpm.SourceType, Path: path}, nil
}

type liveMigrationStateTarget struct {
	Path string
	Root string
}

// liveMigrationCleanupState returns only platform-reserved paths. libvirt
// normally removes firmware state with the Domain; these targets cover a
// failed destination preparation that created state before defining a Domain.
func liveMigrationCleanupState(plan nodeproto.LiveMigrationPlan,
	role nodeproto.DataTransferRole) ([]liveMigrationStateTarget, error) {
	generation := plan.SourceGeneration
	if role == nodeproto.DataTransferDestination {
		generation = plan.DestinationGeneration
	}
	targets := make([]liveMigrationStateTarget, 0, 3)
	if plan.Configuration.Firmware.NVRAM {
		targets = append(targets, liveMigrationStateTarget{
			Path: nativeNVRAMPath(plan.Target.Native.DomainUUID), Root: nvramDirectory})
	}
	if plan.Configuration.Firmware.TPMModel == "" {
		return targets, nil
	}
	for _, sourceType := range []string{"file", "dir"} {
		path, err := nativeTPMStatePath(plan.Target.Native.DomainUUID, generation, sourceType)
		if err != nil {
			return nil, err
		}
		targets = append(targets, liveMigrationStateTarget{Path: path, Root: swtpmStateDirectory})
	}
	return targets, nil
}

func (driver *Driver) liveMigrationDiskPatches(ctx context.Context,
	plan nodeproto.LiveMigrationPlan) (map[string]migrationDiskPatch, error) {
	patches := make(map[string]migrationDiskPatch, len(plan.Volumes))
	for _, volume := range plan.Volumes {
		index := slices.IndexFunc(plan.Configuration.Disks,
			func(disk domain.NativeDiskAttachment) bool {
				return disk.VolumeID == volume.VolumeID && disk.Role == volume.Role &&
					disk.DeviceIndex == volume.DeviceIndex
			})
		if index < 0 || volume.Destination.Location == nil {
			return nil, provider.ErrConfigChanged
		}
		attachment := plan.Configuration.Disks[index]
		info, err := driver.storage.Info(ctx, *volume.Destination.Location,
			volume.Destination.ObjectPath)
		if err != nil || !validManagedPath(info.Path) || info.Format != volume.Format ||
			info.Capacity != volume.SizeBytes {
			return nil, provider.ErrOwnershipConflict
		}
		if _, duplicate := patches[attachment.Target]; duplicate {
			return nil, provider.ErrConfigChanged
		}
		patches[attachment.Target] = migrationDiskPatch{Attachment: attachment,
			Path: info.Path, VolumeID: volume.VolumeID,
			LocationID: string(volume.Destination.Location.LocationID),
			ObjectPath: volume.Destination.ObjectPath}
	}
	return patches, nil
}

func (driver *Driver) liveMigrationDestinationMatches(ctx context.Context,
	config domainConfig, plan nodeproto.LiveMigrationPlan) bool {
	if config.UUID != plan.Target.Native.DomainUUID || config.Spec.OnBoot != plan.Configuration.OnBoot {
		return false
	}
	if err := driver.verifyLiveMigrationDestinationStorage(ctx, config, plan); err != nil {
		return false
	}
	for _, wanted := range plan.NICs {
		index := slices.IndexFunc(config.ObservedNICs,
			func(nic observedDomainNIC) bool { return nic.ID == wanted.NICID })
		if index < 0 {
			return false
		}
		observed := config.ObservedNICs[index]
		if observed.MAC != wanted.MAC || observed.Bridge != wanted.Bridge ||
			!sameVLAN(observed.VLANID, wanted.VLANID) {
			return false
		}
	}
	if plan.Configuration.Unknown != nil {
		return true
	}
	expected := plan.Configuration
	expected.NICs = slices.Clone(expected.NICs)
	for index := range expected.NICs {
		wantedIndex := slices.IndexFunc(plan.NICs,
			func(nic nodeproto.NativeProvisionNIC) bool { return nic.NICID == expected.NICs[index].NICID })
		if wantedIndex < 0 {
			return false
		}
		expected.NICs[index].Bridge = plan.NICs[wantedIndex].Bridge
		expected.NICs[index].VLANID = cloneUint16(plan.NICs[wantedIndex].VLANID)
	}
	expected.Media = slices.Clone(expected.Media)
	for index := range expected.Media {
		wantedIndex := slices.IndexFunc(plan.Media,
			func(media nodeproto.NativeMigrationMedia) bool {
				return media.SourceAttachment.Device == expected.Media[index].Device
			})
		if wantedIndex >= 0 {
			expected.Media[index] = plan.Media[wantedIndex].DestinationAttachment
		}
	}
	return nativeConfigMatchesDomain(config, expected)
}

func (driver *Driver) verifyLiveMigrationDestinationStorage(ctx context.Context,
	config domainConfig, plan nodeproto.LiveMigrationPlan) error {
	for _, volume := range plan.Volumes {
		attachmentIndex := slices.IndexFunc(plan.Configuration.Disks,
			func(disk domain.NativeDiskAttachment) bool { return disk.VolumeID == volume.VolumeID })
		if attachmentIndex < 0 || volume.Destination.Location == nil {
			return provider.ErrConfigChanged
		}
		attachment := plan.Configuration.Disks[attachmentIndex]
		observedIndex := slices.IndexFunc(config.ObservedDisks,
			func(disk observedDomainDisk) bool { return disk.Target == attachment.Target })
		if observedIndex < 0 {
			return provider.ErrConfigChanged
		}
		info, err := driver.storage.Info(ctx, *volume.Destination.Location,
			volume.Destination.ObjectPath)
		observed := config.ObservedDisks[observedIndex]
		if err != nil || observed.Path != info.Path || observed.ObjectID != volume.Destination.ObjectPath ||
			info.Format != volume.Format || info.Capacity != volume.SizeBytes {
			return provider.ErrOwnershipConflict
		}
	}
	return nil
}

func cloneUint16(value *uint16) *uint16 {
	if value == nil {
		return nil
	}
	copy := *value
	return &copy
}
