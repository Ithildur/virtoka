package nodeproto

import (
	"fmt"
	"strings"

	"github.com/Ithildur/virtoka/internal/domain"
)

// CrossMigrationConfig is the deliberately small QEMU ABI that can be
// reproduced by both managed PVE and Native QEMU. Exact Provider storage,
// machine-version, firmware paths, and cloud-init slots remain endpoint facts.
type CrossMigrationConfig struct {
	Name          string                    `json:"name"`
	Description   string                    `json:"description,omitempty"`
	Tags          []string                  `json:"tags,omitempty"`
	Architecture  string                    `json:"architecture"`
	MachineFamily string                    `json:"machine_family"`
	VCPUs         uint32                    `json:"vcpus"`
	MemoryBytes   domain.Bytes              `json:"memory_bytes"`
	CPUType       string                    `json:"cpu_type"`
	OnBoot        bool                      `json:"on_boot"`
	GuestAgent    bool                      `json:"guest_agent"`
	Hardware      domain.QEMUHardwarePolicy `json:"hardware"`
	OS            domain.GuestImageContract `json:"os"`
}

// Validate rejects Provider-private or currently unconvertible guest ABIs.
func (config CrossMigrationConfig) Validate() error {
	if domain.ValidateServerName(config.Name) != nil || len(config.Description) > 1024 ||
		strings.ContainsAny(config.Description, "\x00\r") || len(config.Tags) > 32 ||
		(config.Architecture != "x86_64" && config.Architecture != "aarch64") ||
		!domain.ValidQEMUMachineFamily(config.MachineFamily) ||
		(config.Architecture == "x86_64" && config.MachineFamily != "q35") ||
		(config.Architecture == "aarch64" && config.MachineFamily != "virt") ||
		config.VCPUs == 0 || config.VCPUs > 1024 || config.MemoryBytes < 16<<20 ||
		config.MemoryBytes > 1<<50 || uint64(config.MemoryBytes)%(1<<20) != 0 ||
		!domain.ValidCPUType(config.CPUType) || config.Hardware.Validate() != nil ||
		config.Hardware.MachineFamily != config.MachineFamily || config.OS.Validate() != nil ||
		config.OS.Architecture != config.Architecture || config.OS.Firmware.TPMModel != "" ||
		config.OS.Initialization.Kind != "linux_cloud_init" ||
		config.OS.Initialization.DataSource != "nocloud" || !config.GuestAgent || !config.OS.GuestAgent {
		return fmt.Errorf("cross-Provider QEMU configuration is invalid or not portable")
	}
	seen := make(map[string]struct{}, len(config.Tags))
	for _, tag := range config.Tags {
		if !pveTagPattern.MatchString(tag) || strings.HasPrefix(tag, domain.PVEMigrationTagPrefix) {
			return fmt.Errorf("cross-Provider QEMU tag is invalid")
		}
		if _, duplicate := seen[tag]; duplicate {
			return fmt.Errorf("cross-Provider QEMU tag is duplicated")
		}
		seen[tag] = struct{}{}
	}
	return nil
}

// CrossMigrationDisk maps one current platform Volume to one operation-owned
// target Volume. PVEBackendObjectID is a PVE volume identity, never a path.
type CrossMigrationDisk struct {
	SourceVolumeID      string                 `json:"source_volume_id"`
	DestinationVolumeID string                 `json:"destination_volume_id"`
	Role                string                 `json:"role"`
	DeviceIndex         uint8                  `json:"device_index"`
	Format              string                 `json:"format"`
	SizeBytes           domain.Bytes           `json:"size_bytes"`
	QoS                 domain.BlockIOPolicy   `json:"qos"`
	PVEBackendObjectID  string                 `json:"pve_backend_object_id,omitempty"`
	Source              DataTransferObject     `json:"source"`
	Destination         DataTransferObject     `json:"destination"`
	NativeDestination   *NativeProvisionVolume `json:"native_destination,omitempty"`
	Manifest            domain.ObjectManifest  `json:"manifest,omitempty"`
}

func (disk CrossMigrationDisk) validate(requireManifest bool) error {
	if !nodeIdentifierPattern.MatchString(disk.SourceVolumeID) ||
		!nodeIdentifierPattern.MatchString(disk.DestinationVolumeID) ||
		disk.SourceVolumeID == disk.DestinationVolumeID ||
		(disk.Role != "system" && disk.Role != "data") ||
		(disk.Role == "system" && disk.DeviceIndex != 0) ||
		(disk.Role == "data" && (disk.DeviceIndex == 0 || disk.DeviceIndex > 31)) ||
		(disk.Format != "raw" && disk.Format != "qcow2") || disk.SizeBytes < 1<<20 ||
		disk.SizeBytes > 1<<50 || uint64(disk.SizeBytes)%(1<<20) != 0 ||
		disk.QoS.Validate() != nil || disk.Source.Validate() != nil || disk.Destination.Validate() != nil ||
		(disk.Source.PVE == nil) == (disk.Destination.PVE == nil) {
		return fmt.Errorf("cross-Provider migration disk is invalid")
	}
	if disk.Source.PVE != nil {
		if !pveVolumeIDPattern.MatchString(disk.PVEBackendObjectID) || strings.Contains(disk.PVEBackendObjectID, "..") ||
			disk.Source.PVE.ObjectID != disk.SourceVolumeID || disk.Format != "raw" {
			return fmt.Errorf("PVE cross-Provider source disk is invalid")
		}
	} else if disk.PVEBackendObjectID != "" {
		return fmt.Errorf("Native cross-Provider source contains a PVE object")
	}
	if disk.Destination.Native != nil {
		if disk.NativeDestination == nil || validateCrossNativeVolume(*disk.NativeDestination) != nil ||
			disk.NativeDestination.VolumeID != disk.DestinationVolumeID ||
			disk.NativeDestination.Format != disk.Format || disk.NativeDestination.SizeBytes != disk.SizeBytes ||
			disk.NativeDestination.QoS != disk.QoS || disk.Destination.Native.Kind != NativeDataTransferVolume ||
			*disk.Destination.Native.Location != disk.NativeDestination.Location ||
			disk.Destination.Native.ObjectPath != disk.NativeDestination.ObjectPath {
			return fmt.Errorf("Native cross-Provider destination disk is invalid")
		}
	} else if disk.NativeDestination != nil || disk.Destination.PVE.ObjectID != disk.DestinationVolumeID {
		return fmt.Errorf("PVE cross-Provider destination disk is invalid")
	}
	if !requireManifest {
		if disk.Manifest != (domain.ObjectManifest{}) {
			return fmt.Errorf("uninspected cross-Provider disk contains a manifest")
		}
		return nil
	}
	if disk.Manifest.ObjectID != disk.SourceVolumeID || disk.Manifest.SizeBytes != disk.SizeBytes ||
		!digestPattern.MatchString(disk.Manifest.Digest) || disk.Manifest.ChunkSize < 64<<10 ||
		disk.Manifest.ChunkSize > 16<<20 || disk.Manifest.ChunkSize&(disk.Manifest.ChunkSize-1) != 0 {
		return fmt.Errorf("cross-Provider disk manifest is invalid")
	}
	return nil
}

// CrossMigrationNVRAM transfers the variable store required by UEFI guests.
// BIOS guests omit it. TPM state is deliberately outside the first portable
// ABI because PVE and libvirt do not expose one interchangeable contract.
type CrossMigrationNVRAM struct {
	Source      DataTransferObject    `json:"source"`
	Destination DataTransferObject    `json:"destination"`
	Manifest    domain.ObjectManifest `json:"manifest,omitempty"`
}

func (nvram CrossMigrationNVRAM) validate(requireManifest bool) error {
	if nvram.Source.Validate() != nil || nvram.Destination.Validate() != nil ||
		(nvram.Source.PVE == nil) == (nvram.Destination.PVE == nil) {
		return fmt.Errorf("cross-Provider NVRAM endpoint is invalid")
	}
	if nvram.Source.PVE != nil && nvram.Source.PVE.Kind != PVEDataTransferNVRAM ||
		nvram.Destination.PVE != nil && nvram.Destination.PVE.Kind != PVEDataTransferNVRAM ||
		nvram.Source.Native != nil && nvram.Source.Native.Kind != NativeDataTransferNVRAM ||
		nvram.Destination.Native != nil && nvram.Destination.Native.Kind != NativeDataTransferNVRAM {
		return fmt.Errorf("cross-Provider NVRAM kind is invalid")
	}
	if !requireManifest {
		if nvram.Manifest != (domain.ObjectManifest{}) {
			return fmt.Errorf("uninspected cross-Provider NVRAM contains a manifest")
		}
		return nil
	}
	if nvram.Manifest.ObjectID != "nvram" || nvram.Manifest.SizeBytes == 0 ||
		nvram.Manifest.SizeBytes > 64<<20 || !digestPattern.MatchString(nvram.Manifest.Digest) ||
		nvram.Manifest.ChunkSize < 64<<10 || nvram.Manifest.ChunkSize > 16<<20 ||
		nvram.Manifest.ChunkSize&(nvram.Manifest.ChunkSize-1) != 0 {
		return fmt.Errorf("cross-Provider NVRAM manifest is invalid")
	}
	return nil
}

// CrossMigrationSourceRequest reads and hashes one already stopped source.
// NativeConfiguration is the Manager-committed desired state and is present
// only for a Native source; a PVE source re-reads its typed config locally.
type CrossMigrationSourceRequest struct {
	Operation           OperationMeta                `json:"operation"`
	ParentOperationID   domain.OperationID           `json:"parent_operation_id"`
	CurrentTarget       ServerTarget                 `json:"current_target"`
	CurrentGeneration   uint64                       `json:"current_generation"`
	ReplacementTarget   ServerTarget                 `json:"replacement_target"`
	ExpectedRevision    string                       `json:"expected_revision"`
	OS                  domain.GuestImageContract    `json:"os"`
	NativeConfiguration *domain.NativeConfig         `json:"native_configuration,omitempty"`
	Disks               []CrossMigrationDisk         `json:"disks"`
	NVRAM               *CrossMigrationNVRAM         `json:"nvram,omitempty"`
	Initialization      CrossMigrationInitialization `json:"initialization"`
}

// Validate checks the immutable source boundary before any export work.
func (request CrossMigrationSourceRequest) Validate() error {
	if request.Operation.Validate() != nil ||
		!nodeIdentifierPattern.MatchString(string(request.ParentOperationID)) ||
		request.ParentOperationID == request.Operation.OperationID || request.CurrentTarget.Validate() != nil ||
		request.ReplacementTarget.Validate() != nil || request.CurrentTarget.ServerID != request.ReplacementTarget.ServerID ||
		request.CurrentTarget.IncarnationID == request.ReplacementTarget.IncarnationID ||
		(request.CurrentTarget.PVE == nil) == (request.ReplacementTarget.PVE == nil) ||
		request.CurrentGeneration == 0 || request.CurrentGeneration == ^uint64(0) ||
		request.Operation.BindingGeneration != request.CurrentGeneration+1 || request.OS.Validate() != nil ||
		!validCrossProviderRevision(request.ExpectedRevision) || len(request.Disks) == 0 || len(request.Disks) > 32 {
		return fmt.Errorf("cross-Provider migration source request is invalid")
	}
	if (request.CurrentTarget.Native != nil) != (request.NativeConfiguration != nil) ||
		request.NativeConfiguration != nil && request.NativeConfiguration.Validate() != nil {
		return fmt.Errorf("cross-Provider migration Native source configuration is invalid")
	}
	if err := validateCrossMigrationDisks(request.Disks, false); err != nil {
		return err
	}
	if request.Initialization.validate(false) != nil || !request.Initialization.matches(request.CurrentTarget, request.ReplacementTarget, request.ParentOperationID, request.CurrentGeneration) {
		return fmt.Errorf("cross-Provider initialization transfer is invalid")
	}
	for _, disk := range request.Disks {
		if (disk.Source.PVE != nil) != (request.CurrentTarget.PVE != nil) ||
			(disk.Destination.PVE != nil) != (request.ReplacementTarget.PVE != nil) {
			return fmt.Errorf("cross-Provider migration disk endpoint differs from target")
		}
	}
	uefi := request.OS.Firmware.Type == "uefi"
	if uefi != (request.NVRAM != nil) || request.NVRAM != nil && request.NVRAM.validate(false) != nil {
		return fmt.Errorf("cross-Provider migration firmware state is invalid")
	}
	return nil
}

// CrossMigrationSourceResult is returned only after the source is still
// stopped and every portable byte object has an exact manifest.
type CrossMigrationSourceResult struct {
	ParentOperationID domain.OperationID           `json:"parent_operation_id"`
	CurrentTarget     ServerTarget                 `json:"current_target"`
	CurrentGeneration uint64                       `json:"current_generation"`
	ReplacementTarget ServerTarget                 `json:"replacement_target"`
	Configuration     CrossMigrationConfig         `json:"configuration"`
	SourceRevision    string                       `json:"source_revision"`
	Disks             []CrossMigrationDisk         `json:"disks"`
	NVRAM             *CrossMigrationNVRAM         `json:"nvram,omitempty"`
	Initialization    CrossMigrationInitialization `json:"initialization"`
	// PVEVolumes fixes every source config volume, including initialization, EFI and unused disks.
	PVEVolumes []string `json:"pve_volumes,omitempty"`
}

// Validate checks the complete stopped-source proof.
func (result CrossMigrationSourceResult) Validate() error {
	if !nodeIdentifierPattern.MatchString(string(result.ParentOperationID)) ||
		result.CurrentTarget.Validate() != nil || result.ReplacementTarget.Validate() != nil ||
		result.CurrentTarget.ServerID != result.ReplacementTarget.ServerID || result.CurrentGeneration == 0 ||
		(result.CurrentTarget.PVE == nil) == (result.ReplacementTarget.PVE == nil) ||
		result.Configuration.Validate() != nil || !validCrossProviderRevision(result.SourceRevision) ||
		validateCrossMigrationDisks(result.Disks, true) != nil {
		return fmt.Errorf("cross-Provider migration source result is invalid")
	}
	if result.CurrentTarget.PVE != nil && validateCrossPVEVolumes(result.PVEVolumes, result.Disks) != nil ||
		result.CurrentTarget.Native != nil && len(result.PVEVolumes) != 0 {
		return fmt.Errorf("cross-Provider migration PVE source volumes are invalid")
	}
	if result.Initialization.validate(true) != nil || !result.Initialization.matches(result.CurrentTarget, result.ReplacementTarget, result.ParentOperationID, result.CurrentGeneration) {
		return fmt.Errorf("cross-Provider initialization manifest is invalid")
	}
	uefi := result.Configuration.OS.Firmware.Type == "uefi"
	if uefi != (result.NVRAM != nil) || result.NVRAM != nil && result.NVRAM.validate(true) != nil {
		return fmt.Errorf("cross-Provider migration source firmware result is invalid")
	}
	return nil
}

func validateCrossMigrationDisks(disks []CrossMigrationDisk, requireManifest bool) error {
	if len(disks) == 0 || len(disks) > 32 {
		return fmt.Errorf("cross-Provider migration disk set is invalid")
	}
	sourceIDs := make(map[string]struct{}, len(disks))
	destinationIDs := make(map[string]struct{}, len(disks))
	var indexes [32]bool
	systems := 0
	for _, disk := range disks {
		if disk.validate(requireManifest) != nil {
			return fmt.Errorf("cross-Provider migration disk set is invalid")
		}
		if _, duplicate := sourceIDs[disk.SourceVolumeID]; duplicate {
			return fmt.Errorf("cross-Provider source Volume is duplicated")
		}
		if _, duplicate := destinationIDs[disk.DestinationVolumeID]; duplicate {
			return fmt.Errorf("cross-Provider destination Volume is duplicated")
		}
		if indexes[disk.DeviceIndex] {
			return fmt.Errorf("cross-Provider disk index is duplicated")
		}
		sourceIDs[disk.SourceVolumeID], destinationIDs[disk.DestinationVolumeID] = struct{}{}, struct{}{}
		indexes[disk.DeviceIndex] = true
		if disk.Role == "system" {
			systems++
		}
	}
	if systems != 1 {
		return fmt.Errorf("cross-Provider migration requires one system disk")
	}
	return nil
}

// CrossNativeDestination carries only Native-local allocation facts. Disk
// objects and manifests remain in Source so both Nodes authorize identical
// bytes.
type CrossNativeDestination struct {
	Machine         string                `json:"machine"`
	CloudInitVolume NativeProvisionVolume `json:"cloud_init_volume"`
	NICs            []NativeProvisionNIC  `json:"nics"`
	NativePolicy    *NICPolicySnapshot    `json:"native_policy,omitempty"`
}

// CrossPVEDestination carries one target storage identity and PVE network
// attachments. The PVE Driver derives all spool paths and cloud-init slots.
type CrossPVEDestination struct {
	Storage string            `json:"storage"`
	NICs    []PVEProvisionNIC `json:"nics"`
}

// CrossMigrationDestinationRequest stages or activates the exact target. The
// method decides whether NativePolicy must be absent (prepare) or present
// (activate).
type CrossMigrationDestinationRequest struct {
	Operation OperationMeta              `json:"operation"`
	Source    CrossMigrationSourceResult `json:"source"`
	Native    *CrossNativeDestination    `json:"native,omitempty"`
	PVE       *CrossPVEDestination       `json:"pve,omitempty"`
}

func (request CrossMigrationDestinationRequest) validate(method Method) error {
	if request.Operation.Validate() != nil || request.Source.Validate() != nil ||
		request.Operation.OperationID == request.Source.ParentOperationID ||
		request.Operation.BindingGeneration != request.Source.CurrentGeneration+1 ||
		(request.Native == nil) == (request.PVE == nil) {
		return fmt.Errorf("cross-Provider migration destination request is invalid")
	}
	if request.Native != nil {
		seed := request.Source.Initialization.Destination.Native
		if seed == nil || seed.Location == nil || *seed.Location != request.Native.CloudInitVolume.Location ||
			seed.ObjectPath != CrossMigrationSeedSpool(request.Source.ParentOperationID) {
			return fmt.Errorf("Native initialization destination differs from reserved volume")
		}
		if request.Source.ReplacementTarget.Native == nil ||
			!domain.ValidNativeMachine(request.Source.Configuration.Architecture, request.Native.Machine) ||
			validateCrossNativeVolume(request.Native.CloudInitVolume) != nil ||
			request.Native.CloudInitVolume.Format != "raw" ||
			request.Native.CloudInitVolume.SizeBytes != domain.NativeCloudInitVolumeSize ||
			validateNativeProvisionNICs(request.Native.NICs) != nil ||
			(method == MethodCrossMigrationDestinationPrepare && request.Native.NativePolicy != nil) ||
			(method == MethodCrossMigrationDestinationActivate &&
				(request.Native.NativePolicy == nil || request.Native.NativePolicy.Validate() != nil)) {
			return fmt.Errorf("Native cross-Provider migration destination is invalid")
		}
	} else if request.Source.ReplacementTarget.PVE == nil || !pveStoragePattern.MatchString(request.PVE.Storage) ||
		ValidatePVEProvisionNICs(request.PVE.NICs) != nil {
		return fmt.Errorf("PVE cross-Provider migration destination is invalid")
	}
	if method != MethodCrossMigrationDestinationPrepare && method != MethodCrossMigrationDestinationActivate {
		return fmt.Errorf("cross-Provider migration destination method is invalid")
	}
	return nil
}

func validateCrossNativeVolume(volume NativeProvisionVolume) error {
	extension := volume.Format
	if volume.SizeBytes == domain.NativeCloudInitVolumeSize && volume.Format == "raw" {
		extension = "iso"
	}
	expected := volume.VolumeID + "." + volume.OwnershipToken + "." + extension
	if !nodeIdentifierPattern.MatchString(volume.VolumeID) ||
		!nodeIdentifierPattern.MatchString(volume.OwnershipToken) || volume.Location.Validate() != nil ||
		!nativeObjectPattern.MatchString(volume.ObjectPath) || volume.ObjectPath != expected ||
		(volume.Format != "raw" && volume.Format != "qcow2") || volume.SizeBytes < 1<<20 ||
		volume.SizeBytes > 1<<50 || uint64(volume.SizeBytes)%(1<<20) != 0 || volume.QoS.Validate() != nil {
		return fmt.Errorf("Native cross-Provider Volume is invalid")
	}
	return nil
}

// CrossMigrationEndpointResult records a directly observed endpoint fact.
type CrossMigrationEndpointResult struct {
	ParentOperationID   domain.OperationID     `json:"parent_operation_id"`
	Target              ServerTarget           `json:"target"`
	Generation          uint64                 `json:"generation"`
	Power               domain.PowerState      `json:"power"`
	ConfigurationDigest string                 `json:"configuration_digest,omitempty"`
	Staged              bool                   `json:"staged"`
	Running             bool                   `json:"running"`
	Removed             bool                   `json:"removed"`
	VolumeObjectIDs     []string               `json:"volume_object_ids,omitempty"`
	NativeProvision     *NativeProvisionResult `json:"native_provision,omitempty"`
	PVEProvision        *PVEProvisionResult    `json:"pve_provision,omitempty"`
}

// Validate checks one mutually exclusive endpoint observation.
func (result CrossMigrationEndpointResult) Validate() error {
	if !nodeIdentifierPattern.MatchString(string(result.ParentOperationID)) || result.Target.Validate() != nil ||
		result.Generation == 0 || boolCount(result.Staged, result.Running, result.Removed) != 1 || result.Running != (result.Power == domain.PowerStateRunning) ||
		result.Staged && result.Power != domain.PowerStateStopped || result.Removed && result.Power != domain.PowerStateStopped ||
		result.ConfigurationDigest != "" && !validCrossProviderRevision(result.ConfigurationDigest) ||
		result.NativeProvision != nil && result.PVEProvision != nil {
		return fmt.Errorf("cross-Provider migration endpoint result is invalid")
	}
	if result.NativeProvision != nil && (result.Target.Native == nil || result.NativeProvision.ConfigurationDigest != result.ConfigurationDigest) ||
		result.PVEProvision != nil && (result.Target.PVE == nil || result.PVEProvision.Validate() != nil) {
		return fmt.Errorf("cross-Provider migration endpoint Provider result is invalid")
	}
	return nil
}

// CrossMigrationObserveRequest re-reads one source or destination without
// performing a lifecycle write.
type CrossMigrationObserveRequest struct {
	ParentOperationID domain.OperationID   `json:"parent_operation_id"`
	Target            ServerTarget         `json:"target"`
	Generation        uint64               `json:"generation"`
	Role              DataTransferRole     `json:"role"`
	ExpectedRevision  string               `json:"expected_revision,omitempty"`
	Disks             []CrossMigrationDisk `json:"disks"`
	NVRAM             *CrossMigrationNVRAM `json:"nvram,omitempty"`
	PVEVolumes        []string             `json:"pve_volumes,omitempty"`
	PVEStorage        string               `json:"pve_storage,omitempty"`
	// NativeProvision carries the bounded canonical destination readback
	// contract. It is absent for a source or PVE destination observation.
	NativeProvision *NativeProvisionRequest `json:"native_provision,omitempty"`
}

func (request CrossMigrationObserveRequest) Validate() error {
	requireManifest := request.Role == DataTransferDestination
	if request.Role == DataTransferSource && len(request.Disks) != 0 {
		requireManifest = request.Disks[0].Manifest != (domain.ObjectManifest{})
	}
	if !nodeIdentifierPattern.MatchString(string(request.ParentOperationID)) || request.Target.Validate() != nil ||
		request.Generation == 0 || (request.Role != DataTransferSource && request.Role != DataTransferDestination) ||
		request.ExpectedRevision != "" && !validCrossProviderRevision(request.ExpectedRevision) ||
		validateCrossMigrationDisks(request.Disks, requireManifest) != nil ||
		request.NVRAM != nil && request.NVRAM.validate(requireManifest) != nil {
		return fmt.Errorf("cross-Provider migration observation request is invalid")
	}
	if err := validateCrossPVECleanup(request.Target, request.Role, request.Disks, request.PVEVolumes, request.PVEStorage, false); err != nil {
		return err
	}
	if request.Role == DataTransferSource && request.NativeProvision != nil ||
		request.Role == DataTransferDestination && request.Target.Native != nil &&
			(request.NativeProvision == nil || request.NativeProvision.Validate() != nil ||
				!request.NativeProvision.Target.Equal(request.Target) ||
				request.NativeProvision.Operation.BindingGeneration != request.Generation ||
				!request.NativeProvision.Imported) ||
		request.Role == DataTransferDestination && request.Target.PVE != nil && request.NativeProvision != nil {
		return fmt.Errorf("cross-Provider migration Native observation contract is invalid")
	}
	return nil
}

// CrossMigrationCleanupRequest removes an exact stopped endpoint and its VM resources.
type CrossMigrationCleanupRequest struct {
	Operation         OperationMeta               `json:"operation"`
	ParentOperationID domain.OperationID          `json:"parent_operation_id"`
	Target            ServerTarget                `json:"target"`
	Generation        uint64                      `json:"generation"`
	Role              DataTransferRole            `json:"role"`
	ExpectedRevision  string                      `json:"expected_revision"`
	Disks             []CrossMigrationDisk        `json:"disks"`
	NVRAM             *CrossMigrationNVRAM        `json:"nvram,omitempty"`
	NativeVolumes     []NativeManagedVolumeTarget `json:"native_volumes,omitempty"`
	PVEVolumes        []string                    `json:"pve_volumes,omitempty"`
	PVEStorage        string                      `json:"pve_storage,omitempty"`
	RetryToken        uint32                      `json:"retry_token,omitempty"`
}

func (request CrossMigrationCleanupRequest) Validate() error {
	if request.Operation.Validate() != nil || request.Operation.OperationID == request.ParentOperationID ||
		!nodeIdentifierPattern.MatchString(string(request.ParentOperationID)) || request.Target.Validate() != nil ||
		request.Generation == 0 || request.Operation.BindingGeneration != request.Generation ||
		(request.Role != DataTransferSource && request.Role != DataTransferDestination) ||
		!validCrossProviderRevision(request.ExpectedRevision) || validateCrossMigrationDisks(request.Disks, true) != nil ||
		request.NVRAM != nil && request.NVRAM.validate(true) != nil {
		return fmt.Errorf("cross-Provider migration cleanup request is invalid")
	}
	if err := validateCrossPVECleanup(request.Target, request.Role, request.Disks, request.PVEVolumes, request.PVEStorage, true); err != nil {
		return err
	}
	if request.Target.Native != nil {
		if len(request.NativeVolumes) < 2 || len(request.NativeVolumes) > 33 {
			return fmt.Errorf("Native cross-Provider cleanup Volume set is invalid")
		}
		for _, volume := range request.NativeVolumes {
			if volume.Validate() != nil {
				return fmt.Errorf("Native cross-Provider cleanup Volume is invalid")
			}
		}
	} else if len(request.NativeVolumes) != 0 {
		return fmt.Errorf("PVE cross-Provider cleanup contains Native Volumes")
	}
	return nil
}

func validateCrossPVECleanup(target ServerTarget, role DataTransferRole, disks []CrossMigrationDisk,
	volumes []string, storage string, requireSource bool) error {
	if target.Native != nil {
		if len(volumes) != 0 || storage != "" {
			return fmt.Errorf("Native cross-Provider endpoint contains PVE cleanup scope")
		}
		return nil
	}
	if role == DataTransferDestination {
		if len(volumes) != 0 || !pveStoragePattern.MatchString(storage) {
			return fmt.Errorf("PVE cross-Provider destination storage is invalid")
		}
		return nil
	}
	if storage != "" || (requireSource || len(volumes) != 0) && validateCrossPVEVolumes(volumes, disks) != nil {
		return fmt.Errorf("PVE cross-Provider source volumes are invalid")
	}
	return nil
}

func validateCrossPVEVolumes(volumes []string, disks []CrossMigrationDisk) error {
	if len(volumes) < len(disks)+1 {
		return fmt.Errorf("PVE source volume set is incomplete")
	}
	seen := make(map[string]bool, len(volumes))
	for _, volume := range volumes {
		if !pveVolumeIDPattern.MatchString(volume) || strings.Contains(volume, "..") || seen[volume] {
			return fmt.Errorf("PVE source volume is invalid or duplicated")
		}
		seen[volume] = true
	}
	for _, disk := range disks {
		if !seen[disk.PVEBackendObjectID] {
			return fmt.Errorf("PVE source disk is absent from cleanup scope")
		}
	}
	return nil
}

// CrossMigrationSourceInputDigest fixes one endpoint journal identity.
func CrossMigrationSourceInputDigest(request CrossMigrationSourceRequest) (string, error) {
	request.Operation.InputDigest = "sha256:" + strings.Repeat("0", 64)
	if err := request.Validate(); err != nil {
		return "", err
	}
	return typedOperationDigest(MethodCrossMigrationSourcePrepare, request)
}

// CrossMigrationDestinationInputDigest fixes prepare and activate separately.
func CrossMigrationDestinationInputDigest(method Method, request CrossMigrationDestinationRequest) (string, error) {
	request.Operation.InputDigest = "sha256:" + strings.Repeat("0", 64)
	if request.validate(method) != nil {
		return "", fmt.Errorf("cross-Provider migration destination request is invalid")
	}
	return typedOperationDigest(method, request)
}

// CrossMigrationCleanupInputDigest fixes one cleanup journal identity.
func CrossMigrationCleanupInputDigest(request CrossMigrationCleanupRequest) (string, error) {
	request.RetryToken = 0
	request.Operation.InputDigest = "sha256:" + strings.Repeat("0", 64)
	if err := request.Validate(); err != nil {
		return "", err
	}
	return typedOperationDigest(MethodCrossMigrationCleanup, request)
}

func validCrossProviderRevision(value string) bool {
	return digestPattern.MatchString(value) || pveConfigDigestPattern.MatchString(value)
}
