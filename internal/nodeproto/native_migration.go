package nodeproto

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strings"

	"github.com/Ithildur/virtoka/internal/domain"
)

// NativeMigrationOutcome records only facts that can be proved from one or
// both libvirt endpoints. It is not inferred from an RPC error.
type NativeMigrationOutcome string

const (
	NativeMigrationSourceCurrent      NativeMigrationOutcome = "source_current"
	NativeMigrationDestinationStaged  NativeMigrationOutcome = "destination_staged"
	NativeMigrationDestinationRunning NativeMigrationOutcome = "destination_running"
	NativeMigrationUncertain          NativeMigrationOutcome = "uncertain"
)

// NativeMigrationPreflightRequest is the exact read-only destination check
// performed before the source is stopped. Source already contains the pinned
// placement and configuration intent; ProviderArtifacts carries the current
// upstream documents only for this authenticated RPC.
type NativeMigrationPreflightRequest struct {
	Source            NativeMigrationSourceRequest `json:"source"`
	NICs              []NativeProvisionNIC         `json:"nics"`
	ProviderArtifacts NativeProviderArtifactSet    `json:"provider_artifacts"`
}

// Validate checks the complete immutable preflight input.
func (request NativeMigrationPreflightRequest) Validate() error {
	if request.Source.Validate() != nil || validateNativeProvisionNICs(request.NICs) != nil ||
		validateMigrationConfigNICs(request.Source.Configuration, request.NICs) != nil ||
		request.ProviderArtifacts.Validate() != nil ||
		request.ProviderArtifacts.Digest != request.Source.ExpectedArtifactSetDigest {
		return fmt.Errorf("Native migration preflight request is invalid")
	}
	return nil
}

// NativeMigrationPreflightResult binds a successful destination observation
// to the exact request. It is a fact, not a reservation or operation journal.
type NativeMigrationPreflightResult struct {
	ParentOperationID         domain.OperationID `json:"parent_operation_id"`
	DestinationTarget         ServerTarget       `json:"destination_target"`
	DestinationGeneration     uint64             `json:"destination_generation"`
	RequestDigest             string             `json:"request_digest"`
	ProviderArtifactSetDigest string             `json:"provider_artifact_set_digest"`
}

// Validate checks one successful preflight proof.
func (result NativeMigrationPreflightResult) Validate() error {
	if !nodeIdentifierPattern.MatchString(string(result.ParentOperationID)) ||
		result.DestinationTarget.Validate() != nil || result.DestinationTarget.Native == nil ||
		result.DestinationGeneration == 0 || !digestPattern.MatchString(result.RequestDigest) ||
		!digestPattern.MatchString(result.ProviderArtifactSetDigest) {
		return fmt.Errorf("Native migration preflight result is invalid")
	}
	return nil
}

// NativeMigrationPreflightDigest identifies the exact read-only check,
// including the protected Provider artifact bytes and all destination plans.
func NativeMigrationPreflightDigest(request NativeMigrationPreflightRequest) (string, error) {
	if request.Validate() != nil {
		return "", fmt.Errorf("Native migration preflight request is invalid")
	}
	raw, err := json.Marshal(request)
	if err != nil {
		return "", err
	}
	digest := sha256.Sum256(raw)
	return "sha256:" + hex.EncodeToString(digest[:]), nil
}

// NativeMigrationVolume binds one source Volume to one operation-owned target
// Volume. Manifest is absent before the stopped source has been hashed.
type NativeMigrationVolume struct {
	SourceVolumeID    string                   `json:"source_volume_id"`
	DestinationVolume NativeProvisionVolume    `json:"destination_volume"`
	Role              string                   `json:"role"`
	DeviceIndex       uint8                    `json:"device_index"`
	Source            NativeDataTransferObject `json:"source"`
	Manifest          domain.ObjectManifest    `json:"manifest,omitempty"`
}

func (volume NativeMigrationVolume) validate(requireManifest bool) error {
	if !nodeIdentifierPattern.MatchString(volume.SourceVolumeID) ||
		!nodeIdentifierPattern.MatchString(volume.DestinationVolume.VolumeID) ||
		volume.SourceVolumeID == volume.DestinationVolume.VolumeID ||
		volume.Source.Validate() != nil || volume.Source.Kind != NativeDataTransferVolume ||
		!domain.ValidBackupVolumeShape(domain.ProviderKindNativeQEMU, volume.Role,
			volume.DestinationVolume.Format, volume.DeviceIndex) ||
		volume.DestinationVolume.ObjectPath != volume.DestinationVolume.VolumeID+"."+
			volume.DestinationVolume.OwnershipToken+suffixForMigrationVolume(volume.Role,
			volume.DestinationVolume.Format) ||
		!nodeIdentifierPattern.MatchString(volume.DestinationVolume.OwnershipToken) ||
		volume.DestinationVolume.Location.Validate() != nil ||
		!nativeObjectPattern.MatchString(volume.DestinationVolume.ObjectPath) ||
		volume.DestinationVolume.SizeBytes < 1<<20 || volume.DestinationVolume.SizeBytes > 1<<50 ||
		uint64(volume.DestinationVolume.SizeBytes)%(1<<20) != 0 ||
		volume.DestinationVolume.QoS.Validate() != nil {
		return fmt.Errorf("Native migration Volume is invalid")
	}
	if !requireManifest {
		if volume.Manifest != (domain.ObjectManifest{}) {
			return fmt.Errorf("uninspected Native migration Volume contains a manifest")
		}
		return nil
	}
	if !nodeIdentifierPattern.MatchString(volume.Manifest.ObjectID) ||
		volume.Manifest.ObjectID != volume.SourceVolumeID || volume.Manifest.SizeBytes == 0 ||
		!digestPattern.MatchString(volume.Manifest.Digest) || volume.Manifest.ChunkSize < 64<<10 ||
		volume.Manifest.ChunkSize > 16<<20 || volume.Manifest.ChunkSize&(volume.Manifest.ChunkSize-1) != 0 {
		return fmt.Errorf("Native migration Volume manifest is invalid")
	}
	return nil
}

func suffixForMigrationVolume(role, format string) string {
	if role == "cloud_init" {
		return ".iso"
	}
	return "." + format
}

// NativeMigrationNVRAM binds UEFI variable stores without exposing either
// host path. It is absent for BIOS guests.
type NativeMigrationNVRAM struct {
	Source      NativeDataTransferObject `json:"source"`
	Destination NativeDataTransferObject `json:"destination"`
	Manifest    domain.ObjectManifest    `json:"manifest,omitempty"`
}

func (nvram NativeMigrationNVRAM) validate(requireManifest bool, sourceUUID, destinationUUID string) error {
	if nvram.Source.Validate() != nil || nvram.Destination.Validate() != nil ||
		nvram.Source.Kind != NativeDataTransferNVRAM || nvram.Destination.Kind != NativeDataTransferNVRAM ||
		nvram.Source.DomainUUID != sourceUUID || nvram.Destination.DomainUUID != destinationUUID {
		return fmt.Errorf("Native migration NVRAM endpoint is invalid")
	}
	if !requireManifest {
		if nvram.Manifest != (domain.ObjectManifest{}) {
			return fmt.Errorf("uninspected Native migration NVRAM contains a manifest")
		}
		return nil
	}
	if nvram.Manifest.ObjectID != "nvram" || nvram.Manifest.SizeBytes == 0 ||
		!digestPattern.MatchString(nvram.Manifest.Digest) || nvram.Manifest.ChunkSize < 64<<10 ||
		nvram.Manifest.ChunkSize > 16<<20 || nvram.Manifest.ChunkSize&(nvram.Manifest.ChunkSize-1) != 0 {
		return fmt.Errorf("Native migration NVRAM manifest is invalid")
	}
	return nil
}

// NativeMigrationTPM binds one stopped emulator state object to deterministic
// operation-owned transfer spools. A directory source is streamed as a
// canonical archive and restored to a directory on the destination.
type NativeMigrationTPM struct {
	Source      NativeDataTransferObject `json:"source"`
	Destination NativeDataTransferObject `json:"destination"`
	Manifest    domain.ObjectManifest    `json:"manifest"`
}

func (tpm NativeMigrationTPM) validate(sourceUUID, destinationUUID string,
	parentID domain.OperationID, currentGeneration uint64) error {
	if tpm.Source.Validate() != nil || tpm.Destination.Validate() != nil ||
		tpm.Source.Kind != NativeDataTransferTPM || tpm.Destination.Kind != NativeDataTransferTPM ||
		tpm.Source.DomainUUID != sourceUUID || tpm.Destination.DomainUUID != destinationUUID ||
		tpm.Source.OperationID != parentID || tpm.Destination.OperationID != parentID ||
		tpm.Source.Generation != currentGeneration || tpm.Destination.Generation != currentGeneration+1 ||
		tpm.Source.SourceType != tpm.Destination.SourceType || tpm.Manifest.ObjectID != "tpm" ||
		tpm.Manifest.SizeBytes == 0 || tpm.Manifest.SizeBytes > 64<<20 ||
		!digestPattern.MatchString(tpm.Manifest.Digest) || tpm.Manifest.ChunkSize < 64<<10 ||
		tpm.Manifest.ChunkSize > 16<<20 || tpm.Manifest.ChunkSize&(tpm.Manifest.ChunkSize-1) != 0 {
		return fmt.Errorf("Native migration TPM state is invalid")
	}
	return nil
}

// NativeMigrationMedia remaps one mounted immutable catalog object to a
// verified copy on the destination Host. Media bytes are not streamed as a
// Server Volume; both copies satisfy the same content manifest.
type NativeMigrationMedia struct {
	Slot                  uint8                        `json:"slot"`
	Source                NativeDataTransferObject     `json:"source"`
	Destination           NativeDataTransferObject     `json:"destination"`
	SourceAttachment      domain.NativeMediaAttachment `json:"source_attachment"`
	DestinationAttachment domain.NativeMediaAttachment `json:"destination_attachment"`
	Manifest              domain.ObjectManifest        `json:"manifest"`
}

// Validate checks one immutable source/destination media mapping.
func (media NativeMigrationMedia) Validate() error {
	if media.Slot > 3 || media.Source.Validate() != nil || media.Destination.Validate() != nil ||
		media.Source.Kind != NativeDataTransferVolume || media.Destination.Kind != NativeDataTransferVolume ||
		media.SourceAttachment.Validate() != nil || media.DestinationAttachment.Validate() != nil ||
		media.SourceAttachment.LocationID != media.Source.Location.LocationID ||
		media.SourceAttachment.ObjectPath != media.Source.ObjectPath ||
		media.DestinationAttachment.LocationID != media.Destination.Location.LocationID ||
		media.DestinationAttachment.ObjectPath != media.Destination.ObjectPath ||
		!nodeIdentifierPattern.MatchString(media.Manifest.ObjectID) || media.Manifest.SizeBytes == 0 ||
		!digestPattern.MatchString(media.Manifest.Digest) || media.Manifest.ChunkSize != 0 {
		return fmt.Errorf("Native migration media is invalid")
	}
	source, destination := media.SourceAttachment, media.DestinationAttachment
	source.LocationID, source.ObjectPath = "", ""
	destination.LocationID, destination.ObjectPath = "", ""
	if !reflect.DeepEqual(source, destination) || source.SourceKind != "file" || source.Format != "raw" {
		return fmt.Errorf("Native migration media ABI differs")
	}
	return nil
}

// NativeMigrationSourceRequest stops and inspects exactly one current Native
// incarnation. Destination resources are identifiers only; this Node cannot
// contact or mutate the target Host through this method.
type NativeMigrationSourceRequest struct {
	Operation                 OperationMeta           `json:"operation"`
	ParentOperationID         domain.OperationID      `json:"parent_operation_id"`
	CurrentTarget             ServerTarget            `json:"current_target"`
	CurrentGeneration         uint64                  `json:"current_generation"`
	ReplacementTarget         ServerTarget            `json:"replacement_target"`
	ExpectedRevision          string                  `json:"expected_revision"`
	ExpectedArtifactSetDigest string                  `json:"expected_artifact_set_digest"`
	Configuration             domain.NativeConfig     `json:"configuration"`
	Volumes                   []NativeMigrationVolume `json:"volumes"`
	Media                     []NativeMigrationMedia  `json:"media,omitempty"`
	NVRAM                     *NativeMigrationNVRAM   `json:"nvram,omitempty"`
	TPM                       bool                    `json:"tpm"`
}

func (request NativeMigrationSourceRequest) Validate() error {
	if request.Operation.Validate() != nil ||
		!nodeIdentifierPattern.MatchString(string(request.ParentOperationID)) ||
		request.ParentOperationID == request.Operation.OperationID ||
		request.CurrentTarget.Validate() != nil || request.CurrentTarget.Native == nil ||
		request.ReplacementTarget.Validate() != nil || request.ReplacementTarget.Native == nil ||
		request.CurrentTarget.ServerID != request.ReplacementTarget.ServerID ||
		request.CurrentTarget.IncarnationID == request.ReplacementTarget.IncarnationID ||
		request.CurrentTarget.Native.DomainUUID != request.ReplacementTarget.Native.DomainUUID ||
		request.CurrentGeneration == 0 || request.CurrentGeneration == ^uint64(0) ||
		request.Operation.BindingGeneration != request.CurrentGeneration+1 ||
		!digestPattern.MatchString(request.ExpectedRevision) ||
		!digestPattern.MatchString(request.ExpectedArtifactSetDigest) ||
		request.Configuration.Validate() != nil ||
		len(request.Volumes) == 0 || len(request.Volumes) > 33 {
		return fmt.Errorf("Native migration source request is invalid")
	}
	if err := validateMigrationVolumes(request.Volumes, false); err != nil {
		return err
	}
	if validateMigrationConfigVolumes(request.Configuration, request.Volumes) != nil {
		return fmt.Errorf("Native migration configuration Volume set is invalid")
	}
	if validateMigrationMedia(request.Configuration, request.Media) != nil {
		return fmt.Errorf("Native migration media set is invalid")
	}
	if request.NVRAM != nil && request.NVRAM.validate(false,
		request.CurrentTarget.Native.DomainUUID, request.ReplacementTarget.Native.DomainUUID) != nil {
		return fmt.Errorf("Native migration source NVRAM is invalid")
	}
	if request.TPM != (request.Configuration.Firmware.TPMModel != "") {
		return fmt.Errorf("Native migration source TPM intent is invalid")
	}
	return nil
}

// NativeMigrationSourceResult is produced only after the source is confirmed
// stopped and every object was hashed.
type NativeMigrationSourceResult struct {
	ParentOperationID         domain.OperationID      `json:"parent_operation_id"`
	CurrentTarget             ServerTarget            `json:"current_target"`
	CurrentGeneration         uint64                  `json:"current_generation"`
	ReplacementTarget         ServerTarget            `json:"replacement_target"`
	Configuration             domain.NativeConfig     `json:"configuration"`
	ConfigurationDigest       string                  `json:"configuration_digest"`
	ProviderArtifactSetDigest string                  `json:"provider_artifact_set_digest"`
	OnBoot                    bool                    `json:"on_boot"`
	Volumes                   []NativeMigrationVolume `json:"volumes"`
	Media                     []NativeMigrationMedia  `json:"media,omitempty"`
	NVRAM                     *NativeMigrationNVRAM   `json:"nvram,omitempty"`
	TPM                       *NativeMigrationTPM     `json:"tpm,omitempty"`
}

func (result NativeMigrationSourceResult) Validate() error {
	if !nodeIdentifierPattern.MatchString(string(result.ParentOperationID)) ||
		result.CurrentTarget.Validate() != nil || result.CurrentTarget.Native == nil ||
		result.ReplacementTarget.Validate() != nil || result.ReplacementTarget.Native == nil ||
		result.CurrentTarget.ServerID != result.ReplacementTarget.ServerID ||
		result.CurrentTarget.Native.DomainUUID != result.ReplacementTarget.Native.DomainUUID ||
		result.CurrentGeneration == 0 || result.CurrentGeneration == ^uint64(0) ||
		result.Configuration.Validate() != nil || result.Configuration.OnBoot != result.OnBoot ||
		!digestPattern.MatchString(result.ConfigurationDigest) ||
		!digestPattern.MatchString(result.ProviderArtifactSetDigest) ||
		len(result.Volumes) == 0 || len(result.Volumes) > 33 {
		return fmt.Errorf("Native migration source result is invalid")
	}
	if err := validateMigrationVolumes(result.Volumes, true); err != nil {
		return err
	}
	if validateMigrationConfigVolumes(result.Configuration, result.Volumes) != nil {
		return fmt.Errorf("Native migration configuration Volume set is invalid")
	}
	if validateMigrationMedia(result.Configuration, result.Media) != nil {
		return fmt.Errorf("Native migration media set is invalid")
	}
	firmware := result.Configuration.Firmware.Type
	if firmware == "uefi" {
		if result.NVRAM == nil || result.NVRAM.validate(true,
			result.CurrentTarget.Native.DomainUUID, result.ReplacementTarget.Native.DomainUUID) != nil {
			return fmt.Errorf("UEFI migration requires a complete NVRAM manifest")
		}
	} else if result.NVRAM != nil {
		return fmt.Errorf("BIOS migration cannot contain NVRAM")
	}
	if result.Configuration.Firmware.TPMModel != "" {
		if result.TPM == nil || result.TPM.validate(result.CurrentTarget.Native.DomainUUID,
			result.ReplacementTarget.Native.DomainUUID, result.ParentOperationID,
			result.CurrentGeneration) != nil {
			return fmt.Errorf("TPM migration requires complete emulator state")
		}
	} else if result.TPM != nil {
		return fmt.Errorf("TPM-free migration cannot contain TPM state")
	}
	return nil
}

// NativeMigrationDestinationRequest carries the immutable target contract.
// Activate additionally carries the complete destination Host NIC policy;
// prepare cannot mutate packet policy before the byte transfer is ready.
type NativeMigrationDestinationRequest struct {
	UpdateNetwork     bool                        `json:"update_network,omitzero"`
	Operation         OperationMeta               `json:"operation"`
	Source            NativeMigrationSourceResult `json:"source"`
	NICs              []NativeProvisionNIC        `json:"nics"`
	NativePolicy      *NICPolicySnapshot          `json:"native_policy,omitempty"`
	ProviderArtifacts *NativeProviderArtifactSet  `json:"provider_artifacts,omitempty"`
}

func (request NativeMigrationDestinationRequest) Validate() error {
	if request.ValidateIntent() != nil {
		return fmt.Errorf("Native migration destination request is invalid")
	}
	if request.ProviderArtifacts == nil || request.ProviderArtifacts.Validate() != nil ||
		request.ProviderArtifacts.Digest != request.Source.ProviderArtifactSetDigest {
		return fmt.Errorf("Native migration Provider artifact is invalid")
	}
	return nil
}

// ValidateIntent checks the durable migration contract without requiring the
// transient Provider artifact bytes carried only across an authenticated Node
// boundary. The artifact-set digest remains part of Source.Configuration.
func (request NativeMigrationDestinationRequest) ValidateIntent() error {
	if request.Operation.Validate() != nil || request.Source.Validate() != nil ||
		request.Operation.BindingGeneration != request.Source.CurrentGeneration+1 ||
		request.Operation.OperationID == request.Source.ParentOperationID ||
		validateNativeProvisionNICs(request.NICs) != nil ||
		request.NativePolicy != nil && request.NativePolicy.Validate() != nil {
		return fmt.Errorf("Native migration destination request is invalid")
	}
	if validateMigrationConfigNICs(request.Source.Configuration, request.NICs) != nil {
		return fmt.Errorf("Native migration configuration NIC set is invalid")
	}
	return nil
}

// NativeMigrationEndpointResult is the exact destination or source cleanup
// observation returned by a migration phase.
type NativeMigrationEndpointResult struct {
	ParentOperationID   domain.OperationID     `json:"parent_operation_id"`
	Target              ServerTarget           `json:"target"`
	Generation          uint64                 `json:"generation"`
	Outcome             NativeMigrationOutcome `json:"outcome"`
	Power               domain.PowerState      `json:"power"`
	ConfigurationDigest string                 `json:"configuration_digest,omitempty"`
	VolumeObjectIDs     []string               `json:"volume_object_ids,omitempty"`
	Removed             bool                   `json:"removed,omitempty"`
}

func (result NativeMigrationEndpointResult) Validate() error {
	if !nodeIdentifierPattern.MatchString(string(result.ParentOperationID)) || result.Target.Validate() != nil ||
		result.Target.Native == nil || result.Generation == 0 ||
		(result.Outcome != NativeMigrationSourceCurrent && result.Outcome != NativeMigrationDestinationStaged &&
			result.Outcome != NativeMigrationDestinationRunning && result.Outcome != NativeMigrationUncertain) ||
		(result.Power != domain.PowerStateRunning && result.Power != domain.PowerStateStopped &&
			result.Power != domain.PowerStatePaused && result.Power != domain.PowerStateUnknown) ||
		(result.ConfigurationDigest != "" && !digestPattern.MatchString(result.ConfigurationDigest)) ||
		len(result.VolumeObjectIDs) > 33 {
		return fmt.Errorf("Native migration endpoint result is invalid")
	}
	for index, objectID := range result.VolumeObjectIDs {
		if !nativeObjectPattern.MatchString(objectID) || index > 0 && result.VolumeObjectIDs[index-1] >= objectID {
			return fmt.Errorf("Native migration endpoint Volume set is invalid")
		}
	}
	return nil
}

// NativeMigrationObserveRequest performs no writes and is used after a lost
// response or by explicit resolution.
type NativeMigrationObserveRequest struct {
	ParentOperationID domain.OperationID      `json:"parent_operation_id"`
	Role              DataTransferRole        `json:"role"`
	Target            ServerTarget            `json:"target"`
	Generation        uint64                  `json:"generation"`
	ExpectedRevision  string                  `json:"expected_revision,omitempty"`
	Volumes           []NativeMigrationVolume `json:"volumes"`
}

func (request NativeMigrationObserveRequest) Validate() error {
	if !nodeIdentifierPattern.MatchString(string(request.ParentOperationID)) ||
		(request.Role != DataTransferSource && request.Role != DataTransferDestination) ||
		request.Target.Validate() != nil || request.Target.Native == nil || request.Generation == 0 ||
		(request.ExpectedRevision != "" && !digestPattern.MatchString(request.ExpectedRevision)) ||
		validateMigrationCleanupVolumes(request.Volumes) != nil {
		return fmt.Errorf("Native migration observation is invalid")
	}
	return nil
}

// NativeMigrationCleanupRequest deletes only an exact stopped endpoint and
// its listed generated objects after Manager-side resolution.
type NativeMigrationCleanupRequest struct {
	Operation         OperationMeta             `json:"operation"`
	ParentOperationID domain.OperationID        `json:"parent_operation_id"`
	Role              DataTransferRole          `json:"role"`
	Target            ServerTarget              `json:"target"`
	Generation        uint64                    `json:"generation"`
	ExpectedRevision  string                    `json:"expected_revision"`
	Volumes           []NativeMigrationVolume   `json:"volumes"`
	NVRAM             *NativeDataTransferObject `json:"nvram,omitempty"`
	TPM               *NativeDataTransferObject `json:"tpm,omitempty"`
	RetryToken        uint32                    `json:"retry_token,omitempty"`
}

func (request NativeMigrationCleanupRequest) Validate() error {
	if request.Operation.Validate() != nil || request.Operation.OperationID == request.ParentOperationID ||
		!nodeIdentifierPattern.MatchString(string(request.ParentOperationID)) ||
		(request.Role != DataTransferSource && request.Role != DataTransferDestination) ||
		request.Target.Validate() != nil || request.Target.Native == nil || request.Generation == 0 ||
		request.Operation.BindingGeneration != request.Generation ||
		!digestPattern.MatchString(request.ExpectedRevision) || validateMigrationCleanupVolumes(request.Volumes) != nil {
		return fmt.Errorf("Native migration cleanup is invalid")
	}
	if request.NVRAM != nil && (request.NVRAM.Validate() != nil ||
		request.NVRAM.Kind != NativeDataTransferNVRAM || request.NVRAM.DomainUUID != request.Target.Native.DomainUUID) {
		return fmt.Errorf("Native migration cleanup NVRAM is invalid")
	}
	if request.TPM != nil && (request.TPM.Validate() != nil ||
		request.TPM.Kind != NativeDataTransferTPM || request.TPM.DomainUUID != request.Target.Native.DomainUUID ||
		request.TPM.OperationID != request.ParentOperationID || request.TPM.Generation != request.Generation) {
		return fmt.Errorf("Native migration cleanup TPM state is invalid")
	}
	return nil
}

func validateMigrationCleanupVolumes(volumes []NativeMigrationVolume) error {
	for _, volume := range volumes {
		requireManifest := volume.Manifest != (domain.ObjectManifest{})
		if volume.validate(requireManifest) != nil {
			return fmt.Errorf("Native migration cleanup Volume set is invalid")
		}
	}
	return validateMigrationVolumeUniqueness(volumes)
}

func NativeMigrationSourceInputDigest(request NativeMigrationSourceRequest) (string, error) {
	request.Operation.InputDigest = "sha256:" + strings.Repeat("0", 64)
	if request.Validate() != nil {
		return "", fmt.Errorf("Native migration source request is invalid")
	}
	return typedOperationDigest(MethodNativeMigrationSourcePrepare, request)
}

func NativeMigrationDestinationInputDigest(method Method,
	request NativeMigrationDestinationRequest) (string, error) {
	if method != MethodNativeMigrationDestinationPrepare && method != MethodNativeMigrationDestinationActivate {
		return "", fmt.Errorf("Native migration destination method is invalid")
	}
	if method == MethodNativeMigrationDestinationPrepare && request.NativePolicy != nil ||
		method == MethodNativeMigrationDestinationActivate && request.NativePolicy == nil {
		return "", fmt.Errorf("Native migration destination policy does not match phase")
	}
	request.ProviderArtifacts = nil
	request.Operation.InputDigest = "sha256:" + strings.Repeat("0", 64)
	if request.ValidateIntent() != nil {
		return "", fmt.Errorf("Native migration destination request is invalid")
	}
	return typedOperationDigest(method, request)
}

func NativeMigrationCleanupInputDigest(request NativeMigrationCleanupRequest) (string, error) {
	request.RetryToken = 0
	request.Operation.InputDigest = "sha256:" + strings.Repeat("0", 64)
	if request.Validate() != nil {
		return "", fmt.Errorf("Native migration cleanup request is invalid")
	}
	return typedOperationDigest(MethodNativeMigrationCleanup, request)
}

func validateMigrationVolumes(volumes []NativeMigrationVolume, requireManifest bool) error {
	for _, volume := range volumes {
		if volume.validate(requireManifest) != nil {
			return fmt.Errorf("Native migration Volume set is invalid")
		}
	}
	return validateMigrationVolumeUniqueness(volumes)
}

func validateMigrationVolumeUniqueness(volumes []NativeMigrationVolume) error {
	seenSource, seenDestination, seenRole := make(map[string]struct{}, len(volumes)),
		make(map[string]struct{}, len(volumes)), make(map[string]struct{}, len(volumes))
	for _, volume := range volumes {
		role := volume.Role + ":" + fmt.Sprint(volume.DeviceIndex)
		if _, exists := seenSource[volume.SourceVolumeID]; exists {
			return fmt.Errorf("Native migration source Volume is duplicated")
		}
		if _, exists := seenDestination[volume.DestinationVolume.VolumeID]; exists {
			return fmt.Errorf("Native migration destination Volume is duplicated")
		}
		if _, exists := seenRole[role]; exists {
			return fmt.Errorf("Native migration device role is duplicated")
		}
		seenSource[volume.SourceVolumeID] = struct{}{}
		seenDestination[volume.DestinationVolume.VolumeID] = struct{}{}
		seenRole[role] = struct{}{}
	}
	return nil
}

func validateMigrationConfigVolumes(config domain.NativeConfig, volumes []NativeMigrationVolume) error {
	attachments := make(map[string]domain.NativeDiskAttachment, len(config.Disks))
	for _, disk := range config.Disks {
		attachments[disk.VolumeID] = disk
	}
	if len(attachments) != len(volumes) {
		return fmt.Errorf("Native migration Volume set differs from configuration")
	}
	for _, volume := range volumes {
		disk, exists := attachments[volume.SourceVolumeID]
		if !exists || disk.Role != volume.Role || disk.Format != volume.DestinationVolume.Format ||
			disk.DeviceIndex != volume.DeviceIndex || disk.QoS != volume.DestinationVolume.QoS {
			return fmt.Errorf("Native migration Volume differs from configuration")
		}
	}
	return nil
}

func validateMigrationConfigNICs(config domain.NativeConfig, nics []NativeProvisionNIC) error {
	attachments := make(map[domain.NICID]domain.NativeNICAttachment, len(config.NICs))
	for _, nic := range config.NICs {
		attachments[nic.NICID] = nic
	}
	if len(attachments) != len(nics) {
		return fmt.Errorf("Native migration NIC set differs from configuration")
	}
	for _, nic := range nics {
		attachment, exists := attachments[nic.NICID]
		if !exists || attachment.DeviceIndex != nic.DeviceIndex || attachment.MAC != nic.MAC ||
			attachment.Rate != nic.Rate {
			return fmt.Errorf("Native migration NIC differs from configuration")
		}
	}
	return nil
}

func validateMigrationMedia(config domain.NativeConfig, media []NativeMigrationMedia) error {
	if len(media) != len(config.Media) || len(media) > 4 {
		return fmt.Errorf("Native migration media set differs from configuration")
	}
	attachments := make(map[string]domain.NativeMediaAttachment, len(config.Media))
	for _, attachment := range config.Media {
		attachments[attachment.Device] = attachment
	}
	for index, item := range media {
		if item.Validate() != nil || index > 0 && media[index-1].Slot >= item.Slot {
			return fmt.Errorf("Native migration media is invalid")
		}
		attachment, exists := attachments[item.SourceAttachment.Device]
		if !exists || !reflect.DeepEqual(attachment, item.SourceAttachment) {
			return fmt.Errorf("Native migration media differs from configuration")
		}
		delete(attachments, item.SourceAttachment.Device)
	}
	if len(attachments) != 0 {
		return fmt.Errorf("Native migration media set is incomplete")
	}
	return nil
}

// SortedNativeMigrationObjectIDs returns the canonical destination object set
// used by Node observations and Manager reconciliation.
func SortedNativeMigrationObjectIDs(volumes []NativeMigrationVolume) []string {
	result := make([]string, 0, len(volumes))
	for _, volume := range volumes {
		result = append(result, volume.DestinationVolume.ObjectPath)
	}
	slices.Sort(result)
	return result
}
