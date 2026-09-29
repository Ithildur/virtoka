package nodeproto

import (
	"fmt"
	"strings"

	"github.com/Ithildur/virtoka/internal/domain"
)

// BackupVolumeTarget binds a platform Volume to the exact current backend
// object. PVE uses its storage ID; Native uses one verified StorageLocation.
type BackupVolumeTarget struct {
	VolumeID       string               `json:"volume_id"`
	Storage        domain.StorageRef    `json:"storage"`
	Role           string               `json:"role"`
	Format         string               `json:"format"`
	SizeBytes      domain.Bytes         `json:"size_bytes"`
	DeviceIndex    uint8                `json:"device_index"`
	PVEStorage     string               `json:"pve_storage,omitempty"`
	NativeLocation *NativeStorageTarget `json:"native_location,omitempty"`
	ObjectID       string               `json:"object_id,omitempty"`
}

// NativeBackupConfiguration is the immutable typed revision captured by one
// Native backup. Upstream libvirt XML remains a separate Provider artifact;
// this index binds the revision, exact Provider readback, and artifact set.
type NativeBackupConfiguration struct {
	RevisionID        domain.NativeConfigRevisionID `json:"revision_id"`
	Digest            string                        `json:"digest"`
	ProviderRevision  string                        `json:"provider_revision"`
	ArtifactSetDigest string                        `json:"artifact_set_digest,omitempty"`
	Configuration     domain.NativeConfig           `json:"configuration"`
}

// Validate checks a complete backup configuration after the Provider artifact
// set has been captured.
func (configuration NativeBackupConfiguration) Validate() error {
	return configuration.validate(true)
}

// BackupCreateRequest fixes the current incarnation, repository and complete
// Volume set before the Provider starts writing.
type BackupCreateRequest struct {
	Operation           OperationMeta                   `json:"operation"`
	Target              ServerTarget                    `json:"target"`
	BackupID            domain.BackupID                 `json:"backup_id"`
	Method              domain.BackupMethod             `json:"method"`
	BaseBackupID        domain.BackupID                 `json:"base_backup_id,omitempty"`
	BaseCheckpoint      string                          `json:"base_checkpoint,omitempty"`
	ChainRootID         domain.BackupID                 `json:"chain_root_id"`
	ChainDepth          uint32                          `json:"chain_depth"`
	Checkpoint          string                          `json:"checkpoint,omitempty"`
	BackupTimeUnix      int64                           `json:"backup_time_unix,omitempty"`
	Repository          BackupRepositoryTarget          `json:"repository"`
	DesiredConsistency  domain.BackupConsistency        `json:"desired_consistency"`
	ConsistencyFailure  domain.BackupConsistencyFailure `json:"consistency_failure"`
	Execution           domain.BackupExecutionPolicy    `json:"execution"`
	Volumes             []BackupVolumeTarget            `json:"volumes"`
	NativeConfiguration *NativeBackupConfiguration      `json:"native_configuration,omitempty"`
}

// BackupCreateResult is the immutable verified object manifest returned by a
// Provider-specific backup implementation.
type BackupCreateResult struct {
	BackupID            domain.BackupID                   `json:"backup_id"`
	Method              domain.BackupMethod               `json:"method"`
	BaseBackupID        domain.BackupID                   `json:"base_backup_id,omitempty"`
	ChainRootID         domain.BackupID                   `json:"chain_root_id"`
	ChainDepth          uint32                            `json:"chain_depth"`
	Checkpoint          string                            `json:"checkpoint,omitempty"`
	ObjectID            string                            `json:"object_id"`
	Digest              string                            `json:"digest"`
	SizeBytes           domain.Bytes                      `json:"size_bytes"`
	Consistency         domain.BackupConsistency          `json:"consistency"`
	GuestThawFailed     bool                              `json:"guest_thaw_failed"`
	Volumes             []domain.BackupVolume             `json:"volumes"`
	NativeConfiguration *domain.BackupNativeConfiguration `json:"native_configuration,omitempty"`
}

// BackupCreateThawRecoveredError preserves a recovered guest-filesystem
// safety event on a failed Backup, where a result manifest is forbidden.
const BackupCreateThawRecoveredError = "backup_not_created_after_guest_thaw_recovery"

// BackupDeleteRequest fixes one verified repository object manifest. It does
// not carry a filesystem path or a Server backend identity.
type BackupDeleteRequest struct {
	Operation    OperationMeta            `json:"operation"`
	Profile      domain.NodeProfile       `json:"profile"`
	BackupID     domain.BackupID          `json:"backup_id"`
	Method       domain.BackupMethod      `json:"method"`
	BaseBackupID domain.BackupID          `json:"base_backup_id,omitempty"`
	ChainRootID  domain.BackupID          `json:"chain_root_id"`
	ChainDepth   uint32                   `json:"chain_depth"`
	Checkpoint   string                   `json:"checkpoint,omitempty"`
	Repository   BackupRepositoryTarget   `json:"repository"`
	ObjectID     string                   `json:"object_id"`
	Digest       string                   `json:"digest"`
	SizeBytes    domain.Bytes             `json:"size_bytes"`
	Consistency  domain.BackupConsistency `json:"consistency"`
	Volumes      []domain.BackupVolume    `json:"volumes"`
}

// BackupDeleteResult is returned only after every manifest object is absent.
type BackupDeleteResult struct {
	BackupID domain.BackupID `json:"backup_id"`
	Deleted  bool            `json:"deleted"`
}

// BackupVerifyRequest fixes the same immutable manifest as deletion while
// authorizing no mutation. Repository credentials remain operation-scoped.
type BackupVerifyRequest struct {
	Operation    OperationMeta            `json:"operation"`
	Profile      domain.NodeProfile       `json:"profile"`
	BackupID     domain.BackupID          `json:"backup_id"`
	Method       domain.BackupMethod      `json:"method"`
	BaseBackupID domain.BackupID          `json:"base_backup_id,omitempty"`
	ChainRootID  domain.BackupID          `json:"chain_root_id"`
	ChainDepth   uint32                   `json:"chain_depth"`
	Checkpoint   string                   `json:"checkpoint,omitempty"`
	Repository   BackupRepositoryTarget   `json:"repository"`
	ObjectID     string                   `json:"object_id"`
	Digest       string                   `json:"digest"`
	SizeBytes    domain.Bytes             `json:"size_bytes"`
	Consistency  domain.BackupConsistency `json:"consistency"`
	Volumes      []domain.BackupVolume    `json:"volumes"`
}

// BackupVerifyResult is a completed repository observation. Provider or
// network unavailability is an Operation error, not a false health result.
type BackupVerifyResult struct {
	BackupID domain.BackupID     `json:"backup_id"`
	Health   domain.BackupHealth `json:"health"`
}

func (configuration NativeBackupConfiguration) validate(requireArtifact bool) error {
	if !nodeIdentifierPattern.MatchString(string(configuration.RevisionID)) ||
		!digestPattern.MatchString(configuration.Digest) ||
		!digestPattern.MatchString(configuration.ProviderRevision) ||
		configuration.Configuration.Validate() != nil {
		return fmt.Errorf("Native Backup configuration is invalid")
	}
	digest, err := configuration.Configuration.Digest()
	if err != nil || digest != configuration.Digest ||
		(requireArtifact || configuration.ArtifactSetDigest != "") && !digestPattern.MatchString(configuration.ArtifactSetDigest) {
		return fmt.Errorf("Native Backup configuration digest is invalid")
	}
	if configuration.Configuration.Unknown != nil &&
		configuration.Configuration.Unknown.ArtifactSetDigest != configuration.ArtifactSetDigest {
		return fmt.Errorf("Native Backup protected artifact differs from its configuration")
	}
	return nil
}

func validNativeBackupConfigurationRef(configuration *domain.BackupNativeConfiguration) bool {
	return configuration != nil && nodeIdentifierPattern.MatchString(string(configuration.RevisionID)) &&
		digestPattern.MatchString(configuration.Digest) &&
		digestPattern.MatchString(configuration.ProviderRevision) &&
		digestPattern.MatchString(configuration.ArtifactSetDigest)
}

// Validate rejects paths, incomplete Volume sets and repository identities
// that do not match the selected Provider.
func (request BackupCreateRequest) Validate() error {
	durable := request
	durable.Repository.ClearSecrets()
	if durable.ValidateIntent() != nil || request.Repository.validateSecrets() != nil {
		return fmt.Errorf("Backup create request secret is invalid")
	}
	return nil
}

// ValidateIntent validates the durable, secret-free part of a backup request.
func (request BackupCreateRequest) ValidateIntent() error {
	if request.Operation.Validate() != nil || request.Target.Validate() != nil ||
		!nodeIdentifierPattern.MatchString(string(request.BackupID)) ||
		!validBackupLineage(request.BackupID, request.Method, request.BaseBackupID,
			request.ChainRootID, request.ChainDepth, request.Checkpoint) ||
		request.Repository.validateIntent() != nil ||
		!validBackupConsistencyPolicy(request.DesiredConsistency, request.ConsistencyFailure) ||
		request.Execution.Validate() != nil ||
		len(request.Volumes) == 0 || len(request.Volumes) > domain.MaximumBackupVolumes {
		return fmt.Errorf("Backup create request is invalid")
	}
	if request.Method == domain.BackupMethodFull && request.BaseCheckpoint != "" ||
		request.Method == domain.BackupMethodIncremental &&
			(!nodeIdentifierPattern.MatchString(request.BaseCheckpoint) ||
				request.BaseCheckpoint == request.Checkpoint) {
		return fmt.Errorf("Backup base checkpoint is invalid")
	}
	if request.Repository.Driver == domain.BackupRepositoryPBS {
		if request.BackupTimeUnix <= 0 {
			return fmt.Errorf("PBS Backup identity is invalid")
		}
	} else if request.BackupTimeUnix != 0 {
		return fmt.Errorf("Backup timestamp is not used by this Repository")
	}
	if request.Target.PVE != nil {
		providerStorage := request.Repository.Driver == domain.BackupRepositoryProviderStorage &&
			request.Repository.Storage.ProviderKind() == domain.ProviderKindPVE &&
			pveStoragePattern.MatchString(request.Repository.PVEStorage) &&
			request.Repository.NativeLocation == nil && !request.Repository.EncryptionRequired
		if request.Repository.Driver == domain.BackupRepositoryProviderStorage && !providerStorage ||
			request.NativeConfiguration != nil || request.Method != domain.BackupMethodFull ||
			request.Checkpoint != "" || request.BaseCheckpoint != "" {
			return fmt.Errorf("PVE Backup Repository is invalid")
		}
	} else {
		providerStorage := request.Repository.Driver == domain.BackupRepositoryProviderStorage &&
			request.Repository.Storage.ProviderKind() == domain.ProviderKindNativeQEMU &&
			request.Repository.PVEStorage == "" && request.Repository.NativeLocation != nil &&
			request.Repository.NativeLocation.Validate() == nil
		if !request.Repository.EncryptionRequired ||
			request.Repository.Driver == domain.BackupRepositoryProviderStorage && !providerStorage ||
			request.NativeConfiguration == nil ||
			request.NativeConfiguration.validate(false) != nil {
			return fmt.Errorf("Native Backup Repository is invalid")
		}
		if request.Method == domain.BackupMethodIncremental || request.Checkpoint != "" {
			for _, volume := range request.Volumes {
				if volume.Role != "cloud_init" && volume.Format != "qcow2" {
					return fmt.Errorf("Native incremental Backup requires qcow2 Volumes")
				}
			}
		}
	}
	seen := make(map[string]struct{}, len(request.Volumes))
	for _, volume := range request.Volumes {
		kind := domain.ProviderKindNativeQEMU
		if request.Target.PVE != nil {
			kind = domain.ProviderKindPVE
		}
		if !nodeIdentifierPattern.MatchString(volume.VolumeID) ||
			volume.Storage.Validate() != nil || volume.SizeBytes == 0 ||
			!domain.ValidBackupVolumeShape(kind, volume.Role, volume.Format, volume.DeviceIndex) {
			return fmt.Errorf("Backup Volume is invalid")
		}
		if _, exists := seen[volume.VolumeID]; exists {
			return fmt.Errorf("Backup Volume is duplicated")
		}
		seen[volume.VolumeID] = struct{}{}
		if request.Target.PVE != nil {
			if volume.Storage.ProviderKind() != domain.ProviderKindPVE || volume.Format != "pve_managed" ||
				!pveStoragePattern.MatchString(volume.PVEStorage) || volume.NativeLocation != nil ||
				!boundedBackendObjectID(volume.ObjectID) ||
				!strings.HasPrefix(volume.ObjectID, volume.PVEStorage+":") || strings.Contains(volume.ObjectID, "..") {
				return fmt.Errorf("PVE Backup Volume identity is invalid")
			}
		} else if volume.Storage.ProviderKind() != domain.ProviderKindNativeQEMU ||
			volume.PVEStorage != "" || volume.NativeLocation == nil || volume.NativeLocation.Validate() != nil ||
			!validNativeObservedObjectPath(volume.ObjectID) {
			return fmt.Errorf("Native Backup Volume is invalid")
		}
	}
	return nil
}

// AcceptsConsistency reports whether an observed Provider result is permitted
// by this exact immutable policy. It is the only downgrade decision point.
func (request BackupCreateRequest) AcceptsConsistency(actual domain.BackupConsistency) bool {
	if !validBackupConsistencyPolicy(request.DesiredConsistency, request.ConsistencyFailure) {
		return false
	}
	if actual == request.DesiredConsistency {
		return true
	}
	return request.DesiredConsistency == domain.BackupGuestFrozen &&
		request.ConsistencyFailure == domain.BackupConsistencyAllowCrashConsistent &&
		actual == domain.BackupCrashConsistent
}

// MatchesLineage reports whether a Provider echoed the exact immutable chain
// selected by the Manager.
func (request BackupCreateRequest) MatchesLineage(result BackupCreateResult) bool {
	return request.BackupID == result.BackupID && request.Method == result.Method &&
		request.BaseBackupID == result.BaseBackupID && request.ChainRootID == result.ChainRootID &&
		request.ChainDepth == result.ChainDepth && request.Checkpoint == result.Checkpoint
}

func validBackupConsistencyPolicy(consistency domain.BackupConsistency,
	failure domain.BackupConsistencyFailure) bool {
	switch consistency {
	case domain.BackupCrashConsistent:
		return failure == domain.BackupConsistencyFail
	case domain.BackupGuestFrozen:
		return failure == domain.BackupConsistencyFail ||
			failure == domain.BackupConsistencyAllowCrashConsistent
	default:
		return false
	}
}

// Validate checks the immutable, bounded result manifest.
func (result BackupCreateResult) Validate() error {
	if !nodeIdentifierPattern.MatchString(string(result.BackupID)) || !boundedBackendObjectID(result.ObjectID) ||
		!validBackupLineage(result.BackupID, result.Method, result.BaseBackupID,
			result.ChainRootID, result.ChainDepth, result.Checkpoint) ||
		!digestPattern.MatchString(result.Digest) || result.SizeBytes == 0 ||
		(result.Consistency != domain.BackupCrashConsistent && result.Consistency != domain.BackupGuestFrozen) ||
		result.GuestThawFailed && result.Consistency != domain.BackupGuestFrozen ||
		len(result.Volumes) == 0 || len(result.Volumes) > domain.MaximumBackupVolumes {
		return fmt.Errorf("Backup create result is invalid")
	}
	if result.NativeConfiguration != nil && !validNativeBackupConfigurationRef(result.NativeConfiguration) {
		return fmt.Errorf("Backup create Native configuration is invalid")
	}
	seen := make(map[string]struct{}, len(result.Volumes))
	for _, volume := range result.Volumes {
		kind := domain.ProviderKindNativeQEMU
		if volume.Format == "pve_managed" {
			kind = domain.ProviderKindPVE
		}
		if !nodeIdentifierPattern.MatchString(volume.VolumeID) ||
			volume.Storage.Validate() != nil ||
			!domain.ValidBackupVolumeShape(kind, volume.Role, volume.Format, volume.DeviceIndex) || volume.Size == 0 ||
			!digestPattern.MatchString(volume.Digest) || !boundedBackendObjectID(volume.ObjectID) {
			return fmt.Errorf("Backup result Volume is invalid")
		}
		if _, exists := seen[volume.VolumeID]; exists {
			return fmt.Errorf("Backup result Volume is duplicated")
		}
		seen[volume.VolumeID] = struct{}{}
	}
	return nil
}

func validBackupLineage(id domain.BackupID, method domain.BackupMethod, base,
	root domain.BackupID, depth uint32, checkpoint string) bool {
	if checkpoint != "" && (!nodeIdentifierPattern.MatchString(checkpoint) || len(checkpoint) > 128) {
		return false
	}
	backup := domain.Backup{ID: id, Method: method, BaseBackupID: base,
		ChainRootID: root, ChainDepth: depth, Checkpoint: checkpoint}
	return backup.ValidateLineage() == nil
}

// BackupCreateInputDigest binds the repository and exact current Volume set.
func BackupCreateInputDigest(request BackupCreateRequest) (string, error) {
	if !nodeIdentifierPattern.MatchString(string(request.Operation.OperationID)) || request.Operation.BindingGeneration == 0 {
		return "", fmt.Errorf("Backup Operation identity is invalid")
	}
	request.Operation.InputDigest = "sha256:" + strings.Repeat("0", 64)
	request.Repository.ClearSecrets()
	if request.ValidateIntent() != nil {
		return "", fmt.Errorf("Backup create request is invalid")
	}
	return typedOperationDigest(MethodBackupCreate, request)
}

// Validate rejects paths and proves that the immutable manifest shape matches
// the fixed Node profile before a repository object can be removed.
func (request BackupDeleteRequest) Validate() error {
	durable := request
	durable.Repository.ClearSecrets()
	if durable.ValidateIntent() != nil || request.Repository.validateSecrets() != nil {
		return fmt.Errorf("Backup delete request secret is invalid")
	}
	return nil
}

// ValidateIntent validates the durable, secret-free part of a delete request.
func (request BackupDeleteRequest) ValidateIntent() error {
	if request.Operation.Validate() != nil ||
		!nodeIdentifierPattern.MatchString(string(request.BackupID)) ||
		!validBackupLineage(request.BackupID, request.Method, request.BaseBackupID,
			request.ChainRootID, request.ChainDepth, request.Checkpoint) ||
		request.Repository.validateIntent() != nil ||
		!boundedBackendObjectID(request.ObjectID) || !digestPattern.MatchString(request.Digest) ||
		request.SizeBytes == 0 ||
		(request.Consistency != domain.BackupCrashConsistent && request.Consistency != domain.BackupGuestFrozen) ||
		len(request.Volumes) == 0 || len(request.Volumes) > domain.MaximumBackupVolumes {
		return fmt.Errorf("Backup delete request is invalid")
	}
	if request.Profile != domain.NodeProfilePVE && request.Profile != domain.NodeProfileNativeQEMU {
		return fmt.Errorf("Backup delete profile is invalid")
	}
	if request.Repository.Driver == domain.BackupRepositoryProviderStorage {
		switch request.Profile {
		case domain.NodeProfilePVE:
			if request.Repository.Storage.ProviderKind() != domain.ProviderKindPVE ||
				!pveStoragePattern.MatchString(request.Repository.PVEStorage) || request.Repository.NativeLocation != nil ||
				!strings.HasPrefix(request.ObjectID, request.Repository.PVEStorage+":backup/") {
				return fmt.Errorf("PVE Backup delete target is invalid")
			}
		case domain.NodeProfileNativeQEMU:
			if request.Repository.Storage.ProviderKind() != domain.ProviderKindNativeQEMU ||
				!request.Repository.EncryptionRequired || request.Repository.PVEStorage != "" ||
				request.Repository.NativeLocation == nil || request.Repository.NativeLocation.Validate() != nil ||
				!nativeObjectPattern.MatchString(request.ObjectID) ||
				!strings.HasSuffix(request.ObjectID, ".manifest.json") {
				return fmt.Errorf("Native Backup delete target is invalid")
			}
		}
	} else {
		switch request.Repository.Driver {
		case domain.BackupRepositoryObject:
			if !domain.ValidObjectKey(request.ObjectID) || !strings.HasSuffix(request.ObjectID, ".manifest.json") {
				return fmt.Errorf("Object Backup delete target is invalid")
			}
		case domain.BackupRepositoryPBS:
			if !validPBSSnapshot(request.ObjectID) {
				return fmt.Errorf("PBS Backup delete target is invalid")
			}
		default:
			return fmt.Errorf("external Backup delete target is invalid")
		}
	}
	seenVolumes := make(map[string]struct{}, len(request.Volumes))
	seenObjects := make(map[string]struct{}, len(request.Volumes))
	pveArchiveObject := ""
	pveArchiveDigest := ""
	for _, volume := range request.Volumes {
		kind := domain.ProviderKindNativeQEMU
		if request.Profile == domain.NodeProfilePVE {
			kind = domain.ProviderKindPVE
		}
		if !nodeIdentifierPattern.MatchString(volume.VolumeID) ||
			volume.Storage.Validate() != nil || volume.Size == 0 ||
			!digestPattern.MatchString(volume.Digest) || !boundedBackendObjectID(volume.ObjectID) ||
			!domain.ValidBackupVolumeShape(kind, volume.Role, volume.Format, volume.DeviceIndex) {
			return fmt.Errorf("Backup delete Volume is invalid")
		}
		if _, duplicate := seenVolumes[volume.VolumeID]; duplicate {
			return fmt.Errorf("Backup delete Volume is duplicated")
		}
		seenVolumes[volume.VolumeID] = struct{}{}
		if request.Profile == domain.NodeProfilePVE {
			providerRepository := request.Repository.Driver == domain.BackupRepositoryProviderStorage
			validExternalObject := request.Repository.Driver == domain.BackupRepositoryObject &&
				domain.ValidObjectKey(volume.ObjectID) && !strings.HasSuffix(volume.ObjectID, ".manifest.json") ||
				request.Repository.Driver == domain.BackupRepositoryPBS && validPBSArchive(volume.ObjectID)
			if volume.Format != "pve_managed" ||
				providerRepository && (volume.ObjectID != request.ObjectID || volume.Digest != request.Digest) ||
				!providerRepository && (!validExternalObject || volume.ObjectID == request.ObjectID) {
				return fmt.Errorf("PVE Backup delete Volume is invalid")
			}
			if !providerRepository {
				if pveArchiveObject == "" {
					pveArchiveObject = volume.ObjectID
					pveArchiveDigest = volume.Digest
				} else if volume.ObjectID != pveArchiveObject || volume.Digest != pveArchiveDigest {
					return fmt.Errorf("PVE external Backup archive is inconsistent")
				}
			}
		} else {
			validObject := request.Repository.Driver == domain.BackupRepositoryProviderStorage &&
				nativeObjectPattern.MatchString(volume.ObjectID) ||
				request.Repository.Driver == domain.BackupRepositoryObject && domain.ValidObjectKey(volume.ObjectID) ||
				request.Repository.Driver == domain.BackupRepositoryPBS && validPBSArchive(volume.ObjectID)
			if !validObject || request.Repository.Driver == domain.BackupRepositoryObject &&
				strings.HasSuffix(volume.ObjectID, "manifest.json") {
				return fmt.Errorf("Native Backup delete Volume is invalid")
			}
			if _, duplicate := seenObjects[volume.ObjectID]; duplicate {
				return fmt.Errorf("Native Backup delete object is duplicated")
			}
			seenObjects[volume.ObjectID] = struct{}{}
		}
	}
	return nil
}

// Validate accepts only an affirmative absence proof for the requested object.
func (result BackupDeleteResult) Validate() error {
	if !nodeIdentifierPattern.MatchString(string(result.BackupID)) || !result.Deleted {
		return fmt.Errorf("Backup delete result is invalid")
	}
	return nil
}

// BackupDeleteInputDigest binds the complete immutable repository manifest.
func BackupDeleteInputDigest(request BackupDeleteRequest) (string, error) {
	if !nodeIdentifierPattern.MatchString(string(request.Operation.OperationID)) ||
		request.Operation.BindingGeneration == 0 {
		return "", fmt.Errorf("Backup delete Operation identity is invalid")
	}
	request.Operation.InputDigest = "sha256:" + strings.Repeat("0", 64)
	request.Repository.ClearSecrets()
	if request.ValidateIntent() != nil {
		return "", fmt.Errorf("Backup delete request is invalid")
	}
	return typedOperationDigest(MethodBackupDelete, request)
}

// Validate checks the transient secret and the complete immutable manifest.
func (request BackupVerifyRequest) Validate() error {
	durable := request
	durable.Repository.ClearSecrets()
	if durable.ValidateIntent() != nil || request.Repository.validateSecrets() != nil {
		return fmt.Errorf("Backup verify request secret is invalid")
	}
	return nil
}

// ValidateIntent checks the secret-free durable verification request.
func (request BackupVerifyRequest) ValidateIntent() error {
	return request.deleteRequest().ValidateIntent()
}

func (request BackupVerifyRequest) deleteRequest() BackupDeleteRequest {
	return BackupDeleteRequest{Operation: request.Operation, Profile: request.Profile,
		BackupID: request.BackupID, Method: request.Method, BaseBackupID: request.BaseBackupID,
		ChainRootID: request.ChainRootID, ChainDepth: request.ChainDepth,
		Checkpoint: request.Checkpoint, Repository: request.Repository, ObjectID: request.ObjectID,
		Digest: request.Digest, SizeBytes: request.SizeBytes, Consistency: request.Consistency,
		Volumes: request.Volumes}
}

// Validate accepts only terminal repository facts.
func (result BackupVerifyResult) Validate() error {
	if !nodeIdentifierPattern.MatchString(string(result.BackupID)) ||
		result.Health != domain.BackupHealthHealthy && result.Health != domain.BackupHealthCorrupt &&
			result.Health != domain.BackupHealthMissing {
		return fmt.Errorf("Backup verify result is invalid")
	}
	return nil
}

// BackupVerifyInputDigest binds every object identity and checksum without the
// transient repository key.
func BackupVerifyInputDigest(request BackupVerifyRequest) (string, error) {
	if !nodeIdentifierPattern.MatchString(string(request.Operation.OperationID)) ||
		request.Operation.BindingGeneration == 0 {
		return "", fmt.Errorf("Backup verify Operation identity is invalid")
	}
	request.Operation.InputDigest = "sha256:" + strings.Repeat("0", 64)
	request.Repository.ClearSecrets()
	if request.ValidateIntent() != nil {
		return "", fmt.Errorf("Backup verify request is invalid")
	}
	return typedOperationDigest(MethodBackupVerify, request)
}
