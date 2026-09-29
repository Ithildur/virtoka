package nodeproto

import (
	"fmt"
	"strings"

	"github.com/Ithildur/virtoka/internal/domain"
)

// BackupRestoreVolumeTarget binds one immutable backup object to a current
// platform Volume. Provider paths and arbitrary storage arguments
// never cross this contract. ObjectID identifies the current destination;
// PVE may replace it during restore, while Native writes the same object.
type BackupRestoreVolumeTarget struct {
	VolumeID       string               `json:"volume_id"`
	SourceVolumeID string               `json:"source_volume_id"`
	SourceStorage  domain.StorageRef    `json:"source_storage"`
	Storage        domain.StorageRef    `json:"storage"`
	Role           string               `json:"role"`
	Format         string               `json:"format"`
	DeviceIndex    uint8                `json:"device_index"`
	SizeBytes      domain.Bytes         `json:"size_bytes"`
	SourceObject   string               `json:"source_object"`
	SourceDigest   string               `json:"source_digest"`
	PVEStorage     string               `json:"pve_storage,omitempty"`
	NativeLocation *NativeStorageTarget `json:"native_location,omitempty"`
	ObjectID       string               `json:"object_id,omitempty"`
}

// BackupRestoreSource is one immutable Native chain member preceding the
// selected Backup. Dependencies are ordered from the full root to the direct
// base and all use the selected repository revision.
type BackupRestoreSource struct {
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
	Volumes             []domain.BackupVolume             `json:"volumes"`
	NativeConfiguration *domain.BackupNativeConfiguration `json:"native_configuration"`
}

// BackupRestoreRequest fixes the immutable source and stopped current target
// whose complete disk set will be overwritten.
type BackupRestoreRequest struct {
	Operation                         OperationMeta               `json:"operation"`
	CurrentTarget                     ServerTarget                `json:"current_target"`
	CurrentGeneration                 uint64                      `json:"current_generation"`
	ExpectedRevision                  string                      `json:"expected_revision"`
	BackupID                          domain.BackupID             `json:"backup_id"`
	Method                            domain.BackupMethod         `json:"method"`
	BaseBackupID                      domain.BackupID             `json:"base_backup_id,omitempty"`
	ChainRootID                       domain.BackupID             `json:"chain_root_id"`
	ChainDepth                        uint32                      `json:"chain_depth"`
	Checkpoint                        string                      `json:"checkpoint,omitempty"`
	Repository                        BackupRepositoryTarget      `json:"repository"`
	BackupObjectID                    string                      `json:"backup_object_id"`
	BackupDigest                      string                      `json:"backup_digest"`
	BackupSizeBytes                   domain.Bytes                `json:"backup_size_bytes"`
	Consistency                       domain.BackupConsistency    `json:"consistency"`
	Dependencies                      []BackupRestoreSource       `json:"dependencies,omitempty"`
	Volumes                           []BackupRestoreVolumeTarget `json:"volumes"`
	StartAfterRestore                 bool                        `json:"start_after_restore"`
	NativePolicy                      *NICPolicySnapshot          `json:"native_policy,omitempty"`
	CurrentNativeVolumes              []NativeManagedVolumeTarget `json:"current_native_volumes,omitempty"`
	CurrentNativeConfiguration        *NativeBackupConfiguration  `json:"current_native_configuration,omitempty"`
	BackupNativeConfiguration         *NativeBackupConfiguration  `json:"backup_native_configuration,omitempty"`
	RestoredNativeConfiguration       *domain.NativeConfig        `json:"restored_native_configuration,omitempty"`
	RestoredNativeConfigurationDigest string                      `json:"restored_native_configuration_digest,omitempty"`
}

// NativeRestoreConfiguration derives the exact post-restore typed revision.
// Disk layout must match the backup. Network, hardware, ownership and media
// remain the current VM configuration rather than reverting platform policy.
func NativeRestoreConfiguration(current, backup domain.NativeConfig,
	volumes []BackupRestoreVolumeTarget) (domain.NativeConfig, error) {
	if current.Validate() != nil || backup.Validate() != nil || len(volumes) != len(current.Disks) || len(volumes) != len(backup.Disks) {
		return domain.NativeConfig{}, fmt.Errorf("Native restore disk layout differs")
	}
	for _, volume := range volumes {
		currentMatch, backupMatch := false, false
		for _, disk := range current.Disks {
			if disk.VolumeID == volume.VolumeID && disk.Role == volume.Role && disk.DeviceIndex == volume.DeviceIndex && disk.Format == volume.Format {
				currentMatch = true
			}
		}
		for _, disk := range backup.Disks {
			if disk.VolumeID == volume.SourceVolumeID && disk.Role == volume.Role && disk.DeviceIndex == volume.DeviceIndex && disk.Format == volume.Format {
				backupMatch = true
			}
		}
		if !currentMatch || !backupMatch {
			return domain.NativeConfig{}, fmt.Errorf("Native restore disk mapping differs")
		}
	}
	return current, nil
}

// BackupRestoreVolumeResult is the restored Provider object for a current Volume.
type BackupRestoreVolumeResult struct {
	VolumeID string `json:"volume_id"`
	ObjectID string `json:"object_id"`
}

// BackupRestoreResult is the verified current target after restore.
type BackupRestoreResult struct {
	BackupID            domain.BackupID             `json:"backup_id"`
	Target              ServerTarget                `json:"target"`
	Volumes             []BackupRestoreVolumeResult `json:"volumes"`
	ConfigurationDigest string                      `json:"configuration_digest"`
	Power               domain.PowerState           `json:"power"`
}

// Validate binds restore to the current Server and owned disk set, with
// immutable backup sources and the repository's required execution secrets.
func (request BackupRestoreRequest) Validate() error {
	durable := request
	durable.Repository.ClearSecrets()
	if durable.ValidateIntent() != nil || request.Repository.validateSecrets() != nil {
		return fmt.Errorf("Backup restore request secret is invalid")
	}
	return nil
}

// ValidateIntent validates the durable, secret-free part of a restore request.
func (request BackupRestoreRequest) ValidateIntent() error {
	if request.Operation.Validate() != nil || request.CurrentTarget.Validate() != nil ||
		request.CurrentGeneration == 0 ||
		request.Operation.BindingGeneration != request.CurrentGeneration ||
		!nodeIdentifierPattern.MatchString(string(request.BackupID)) ||
		!validBackupLineage(request.BackupID, request.Method, request.BaseBackupID,
			request.ChainRootID, request.ChainDepth, request.Checkpoint) ||
		request.Repository.validateIntent() != nil ||
		!boundedBackendObjectID(request.BackupObjectID) || !digestPattern.MatchString(request.BackupDigest) ||
		request.BackupSizeBytes == 0 ||
		(request.Consistency != domain.BackupCrashConsistent && request.Consistency != domain.BackupGuestFrozen) ||
		len(request.Volumes) == 0 || len(request.Volumes) > domain.MaximumBackupVolumes {
		return fmt.Errorf("Backup restore request is invalid")
	}
	pveTarget := request.CurrentTarget.PVE != nil
	nativeTarget := request.CurrentTarget.Native != nil
	if pveTarget {
		providerRepository := request.Repository.Driver == domain.BackupRepositoryProviderStorage
		objectRepository := request.Repository.Driver == domain.BackupRepositoryObject
		pbsRepository := request.Repository.Driver == domain.BackupRepositoryPBS
		if request.Method != domain.BackupMethodFull || len(request.Dependencies) != 0 ||
			!pveConfigDigestPattern.MatchString(request.ExpectedRevision) ||
			providerRepository && (request.Repository.Storage.ProviderKind() != domain.ProviderKindPVE ||
				!pveStoragePattern.MatchString(request.Repository.PVEStorage) || request.Repository.NativeLocation != nil ||
				!strings.HasPrefix(request.BackupObjectID, request.Repository.PVEStorage+":backup/")) ||
			objectRepository && (!domain.ValidObjectKey(request.BackupObjectID) ||
				!strings.HasSuffix(request.BackupObjectID, ".manifest.json")) ||
			pbsRepository && !validPBSSnapshot(request.BackupObjectID) ||
			len(request.CurrentNativeVolumes) != 0 || request.NativePolicy != nil ||
			request.CurrentNativeConfiguration != nil || request.BackupNativeConfiguration != nil ||
			request.RestoredNativeConfiguration != nil || request.RestoredNativeConfigurationDigest != "" {
			return fmt.Errorf("PVE Backup restore target is invalid")
		}
	} else {
		providerRepository := request.Repository.Driver == domain.BackupRepositoryProviderStorage
		objectRepository := request.Repository.Driver == domain.BackupRepositoryObject
		pbsRepository := request.Repository.Driver == domain.BackupRepositoryPBS
		if !digestPattern.MatchString(request.ExpectedRevision) ||
			!request.Repository.EncryptionRequired ||
			providerRepository && (request.Repository.Storage.ProviderKind() != domain.ProviderKindNativeQEMU ||
				request.Repository.PVEStorage != "" || request.Repository.NativeLocation == nil ||
				request.Repository.NativeLocation.Validate() != nil ||
				!nativeObjectPattern.MatchString(request.BackupObjectID) ||
				!strings.HasSuffix(request.BackupObjectID, ".manifest.json")) ||
			objectRepository && (!domain.ValidObjectKey(request.BackupObjectID) ||
				!strings.HasSuffix(request.BackupObjectID, ".manifest.json")) ||
			pbsRepository && !validPBSSnapshot(request.BackupObjectID) ||
			ValidateNativeManagedVolumes(request.CurrentNativeVolumes) != nil ||
			request.CurrentNativeConfiguration == nil || request.CurrentNativeConfiguration.validate(false) != nil ||
			!request.CurrentNativeConfiguration.Configuration.CanReplaceDefinition() ||
			request.BackupNativeConfiguration == nil || request.BackupNativeConfiguration.validate(true) != nil ||
			request.RestoredNativeConfiguration == nil || request.RestoredNativeConfiguration.Validate() != nil ||
			!digestPattern.MatchString(request.RestoredNativeConfigurationDigest) ||
			request.CurrentNativeConfiguration.ProviderRevision != request.ExpectedRevision ||
			request.StartAfterRestore != (request.NativePolicy != nil) ||
			request.NativePolicy != nil && request.NativePolicy.Validate() != nil {
			return fmt.Errorf("Native Backup restore target is invalid")
		}
		replacement, err := NativeRestoreConfiguration(
			request.CurrentNativeConfiguration.Configuration,
			request.BackupNativeConfiguration.Configuration, request.Volumes)
		if err != nil {
			return fmt.Errorf("Native Backup restore configuration is invalid")
		}
		digest, err := replacement.Digest()
		actualDigest, actualErr := request.RestoredNativeConfiguration.Digest()
		if err != nil || actualErr != nil || digest != request.RestoredNativeConfigurationDigest ||
			digest != actualDigest {
			return fmt.Errorf("Native Backup restored configuration differs")
		}
		if len(request.Volumes) != len(request.CurrentNativeVolumes) {
			return fmt.Errorf("Native restore must overwrite the current disk set")
		}
		for _, target := range request.Volumes {
			matched := false
			for _, current := range request.CurrentNativeVolumes {
				if target.VolumeID == current.VolumeID && target.ObjectID == current.ObjectPath &&
					target.NativeLocation != nil && *target.NativeLocation == current.Location &&
					target.Role == current.Role && target.DeviceIndex == current.DeviceIndex && target.Format == current.Format {
					matched = true
					break
				}
			}
			if !matched {
				return fmt.Errorf("Native restore target is not a current owned disk")
			}
		}
	}
	if err := validateBackupRestoreChain(request, nativeTarget); err != nil {
		return err
	}
	seenVolumes := make(map[string]struct{}, len(request.Volumes))
	seenSourceVolumes := make(map[string]struct{}, len(request.Volumes))
	seenSources := make(map[string]struct{}, len(request.Volumes))
	seenTargets := make(map[string]struct{}, len(request.Volumes))
	pveStorage := ""
	pveArchiveObject := ""
	pveArchiveDigest := ""
	for _, volume := range request.Volumes {
		kind := domain.ProviderKindNativeQEMU
		if pveTarget {
			kind = domain.ProviderKindPVE
		}
		if !nodeIdentifierPattern.MatchString(volume.VolumeID) ||
			!nodeIdentifierPattern.MatchString(volume.SourceVolumeID) ||
			volume.SourceStorage.Validate() != nil || volume.Storage.Validate() != nil || volume.SizeBytes == 0 ||
			!digestPattern.MatchString(volume.SourceDigest) || !boundedBackendObjectID(volume.SourceObject) ||
			!domain.ValidBackupVolumeShape(kind, volume.Role, volume.Format, volume.DeviceIndex) {
			return fmt.Errorf("Backup restore Volume is invalid")
		}
		if _, duplicate := seenVolumes[volume.VolumeID]; duplicate {
			return fmt.Errorf("Backup restore Volume is duplicated")
		}
		seenVolumes[volume.VolumeID] = struct{}{}
		if _, duplicate := seenSourceVolumes[volume.SourceVolumeID]; duplicate {
			return fmt.Errorf("Backup source Volume is duplicated")
		}
		seenSourceVolumes[volume.SourceVolumeID] = struct{}{}
		if pveTarget {
			providerRepository := request.Repository.Driver == domain.BackupRepositoryProviderStorage
			validSource := providerRepository && volume.SourceObject == request.BackupObjectID &&
				volume.SourceDigest == request.BackupDigest ||
				request.Repository.Driver == domain.BackupRepositoryObject &&
					domain.ValidObjectKey(volume.SourceObject) &&
					!strings.HasSuffix(volume.SourceObject, ".manifest.json") &&
					volume.SourceObject != request.BackupObjectID ||
				request.Repository.Driver == domain.BackupRepositoryPBS && validPBSArchive(volume.SourceObject)
			if volume.SourceStorage.ProviderKind() != domain.ProviderKindPVE ||
				volume.Storage.ProviderKind() != domain.ProviderKindPVE || volume.Format != "pve_managed" ||
				!validSource || !pveStoragePattern.MatchString(volume.PVEStorage) ||
				volume.NativeLocation != nil || !validPVECurrentVolumeID(volume.ObjectID) {
				return fmt.Errorf("PVE Backup restore Volume is invalid")
			}
			if _, duplicate := seenTargets[volume.ObjectID]; duplicate {
				return fmt.Errorf("PVE Backup target Volume is duplicated")
			}
			seenTargets[volume.ObjectID] = struct{}{}
			if !providerRepository {
				if pveArchiveObject == "" {
					pveArchiveObject = volume.SourceObject
					pveArchiveDigest = volume.SourceDigest
				} else if volume.SourceObject != pveArchiveObject || volume.SourceDigest != pveArchiveDigest {
					return fmt.Errorf("PVE external Backup archive is inconsistent")
				}
			}
			if pveStorage == "" {
				pveStorage = volume.PVEStorage
			} else if volume.PVEStorage != pveStorage {
				return fmt.Errorf("PVE restore requires one typed destination storage")
			}
		} else {
			providerRepository := request.Repository.Driver == domain.BackupRepositoryProviderStorage
			validSource := providerRepository && nativeObjectPattern.MatchString(volume.SourceObject) ||
				request.Repository.Driver == domain.BackupRepositoryObject && domain.ValidObjectKey(volume.SourceObject) ||
				request.Repository.Driver == domain.BackupRepositoryPBS && validPBSArchive(volume.SourceObject)
			if volume.SourceStorage.ProviderKind() != domain.ProviderKindNativeQEMU ||
				volume.Storage.ProviderKind() != domain.ProviderKindNativeQEMU ||
				volume.PVEStorage != "" || volume.NativeLocation == nil ||
				volume.NativeLocation.Validate() != nil ||
				!validSource || !validNativeObservedObjectPath(volume.ObjectID) ||
				volume.SourceObject == volume.ObjectID {
				return fmt.Errorf("Native Backup restore Volume is invalid")
			}
			if _, duplicate := seenSources[volume.SourceObject]; duplicate {
				return fmt.Errorf("Native Backup source Volume is duplicated")
			}
			if _, duplicate := seenTargets[volume.ObjectID]; duplicate {
				return fmt.Errorf("Native Backup target Volume is duplicated")
			}
			seenSources[volume.SourceObject] = struct{}{}
			seenTargets[volume.ObjectID] = struct{}{}
		}
	}
	return nil
}

func validateBackupRestoreChain(request BackupRestoreRequest, native bool) error {
	if request.Method == domain.BackupMethodFull {
		if len(request.Dependencies) != 0 {
			return fmt.Errorf("full Backup restore cannot carry dependencies")
		}
		return nil
	}
	if !native || request.Method != domain.BackupMethodIncremental || request.ChainDepth == 0 ||
		len(request.Dependencies) != int(request.ChainDepth) || request.Checkpoint == "" {
		return fmt.Errorf("Backup restore dependency chain is invalid")
	}
	expectedVolumes := make(map[string]BackupRestoreVolumeTarget, len(request.Volumes))
	for _, volume := range request.Volumes {
		expectedVolumes[volume.SourceVolumeID] = volume
	}
	seen := make(map[domain.BackupID]struct{}, len(request.Dependencies)+1)
	rootID := request.ChainRootID
	previousID := domain.BackupID("")
	for index, source := range request.Dependencies {
		if _, duplicate := seen[source.BackupID]; duplicate || source.BackupID == request.BackupID ||
			source.ChainDepth != uint32(index) || source.ChainRootID != rootID ||
			source.Checkpoint == "" || source.NativeConfiguration == nil ||
			!validNativeBackupConfigurationRef(source.NativeConfiguration) ||
			!validBackupLineage(source.BackupID, source.Method, source.BaseBackupID,
				source.ChainRootID, source.ChainDepth, source.Checkpoint) ||
			!validRestoreBackupObject(request.Repository, source.ObjectID, true) ||
			!digestPattern.MatchString(source.Digest) || source.SizeBytes == 0 ||
			(source.Consistency != domain.BackupCrashConsistent &&
				source.Consistency != domain.BackupGuestFrozen) ||
			len(source.Volumes) != len(expectedVolumes) {
			return fmt.Errorf("Backup restore dependency is invalid")
		}
		if index == 0 {
			if source.Method != domain.BackupMethodFull || source.BackupID != rootID {
				return fmt.Errorf("Backup restore root is invalid")
			}
		} else if source.Method != domain.BackupMethodIncremental || source.BaseBackupID != previousID {
			return fmt.Errorf("Backup restore dependency order is invalid")
		}
		seen[source.BackupID] = struct{}{}
		previousID = source.BackupID
		volumeIDs := make(map[string]struct{}, len(source.Volumes))
		for _, volume := range source.Volumes {
			expected, exists := expectedVolumes[volume.VolumeID]
			if !exists || volume.Storage != expected.SourceStorage || volume.Role != expected.Role ||
				volume.Format != expected.Format || volume.DeviceIndex != expected.DeviceIndex ||
				volume.Size != expected.SizeBytes ||
				!digestPattern.MatchString(volume.Digest) ||
				!validRestoreBackupObject(request.Repository, volume.ObjectID, false) ||
				volume.Role != "cloud_init" && volume.Bitmap != source.Checkpoint ||
				volume.Role == "cloud_init" && volume.Bitmap != "" {
				return fmt.Errorf("Backup restore dependency Volume is invalid")
			}
			if _, duplicate := volumeIDs[volume.VolumeID]; duplicate {
				return fmt.Errorf("Backup restore dependency Volume is duplicated")
			}
			volumeIDs[volume.VolumeID] = struct{}{}
		}
	}
	if previousID != request.BaseBackupID {
		return fmt.Errorf("Backup restore direct base is invalid")
	}
	return nil
}

func validRestoreBackupObject(repository BackupRepositoryTarget, objectID string, manifest bool) bool {
	switch repository.Driver {
	case domain.BackupRepositoryProviderStorage:
		return nativeObjectPattern.MatchString(objectID) &&
			(!manifest || strings.HasSuffix(objectID, ".manifest.json"))
	case domain.BackupRepositoryObject:
		return domain.ValidObjectKey(objectID) &&
			(!manifest || strings.HasSuffix(objectID, ".manifest.json"))
	case domain.BackupRepositoryPBS:
		if manifest {
			return validPBSSnapshot(objectID)
		}
		return validPBSArchive(objectID)
	default:
		return false
	}
}

// Validate checks one bounded Provider readback after restore.
func (result BackupRestoreResult) Validate() error {
	if !nodeIdentifierPattern.MatchString(string(result.BackupID)) || result.Target.Validate() != nil ||
		len(result.Volumes) == 0 || len(result.Volumes) > domain.MaximumBackupVolumes ||
		(result.Power != domain.PowerStateStopped && result.Power != domain.PowerStateRunning) {
		return fmt.Errorf("Backup restore result is invalid")
	}
	if result.Target.PVE != nil {
		if !pveConfigDigestPattern.MatchString(result.ConfigurationDigest) {
			return fmt.Errorf("PVE Backup restore result is invalid")
		}
	} else {
		if !digestPattern.MatchString(result.ConfigurationDigest) {
			return fmt.Errorf("Native Backup restore result is invalid")
		}
	}
	seenVolumes := make(map[string]struct{}, len(result.Volumes))
	seenObjects := make(map[string]struct{}, len(result.Volumes))
	for _, volume := range result.Volumes {
		validObject := result.Target.PVE != nil && pveVolumeIDPattern.MatchString(volume.ObjectID) ||
			result.Target.Native != nil && validNativeObservedObjectPath(volume.ObjectID)
		if !nodeIdentifierPattern.MatchString(volume.VolumeID) || !validObject || strings.Contains(volume.ObjectID, "..") {
			return fmt.Errorf("Backup restore result Volume is invalid")
		}
		if _, duplicate := seenVolumes[volume.VolumeID]; duplicate {
			return fmt.Errorf("Backup restore result Volume is duplicated")
		}
		if _, duplicate := seenObjects[volume.ObjectID]; duplicate {
			return fmt.Errorf("Backup restore result object is duplicated")
		}
		seenVolumes[volume.VolumeID] = struct{}{}
		seenObjects[volume.ObjectID] = struct{}{}
	}
	return nil
}

// Matches binds a restore readback to the accepted target and Volume identities.
// PVE replaces objects within the selected storage; Native overwrites each object.
func (result BackupRestoreResult) Matches(request BackupRestoreRequest) bool {
	if result.BackupID != request.BackupID || result.Target.ServerID != request.CurrentTarget.ServerID ||
		result.Target.IncarnationID != request.CurrentTarget.IncarnationID ||
		(result.Target.PVE == nil) != (request.CurrentTarget.PVE == nil) ||
		(result.Target.Native == nil) != (request.CurrentTarget.Native == nil) ||
		len(result.Volumes) != len(request.Volumes) {
		return false
	}
	if result.Target.PVE != nil && *result.Target.PVE != *request.CurrentTarget.PVE ||
		result.Target.Native != nil && *result.Target.Native != *request.CurrentTarget.Native {
		return false
	}
	byID := make(map[string]string, len(result.Volumes))
	for _, volume := range result.Volumes {
		if _, duplicate := byID[volume.VolumeID]; duplicate {
			return false
		}
		byID[volume.VolumeID] = volume.ObjectID
	}
	for _, target := range request.Volumes {
		objectID, exists := byID[target.VolumeID]
		if !exists || request.CurrentTarget.Native != nil && objectID != target.ObjectID ||
			request.CurrentTarget.PVE != nil && !strings.HasPrefix(objectID, target.PVEStorage+":") {
			return false
		}
	}
	return true
}

// BackupRestoreInputDigest binds the backup source, current revision and exact target disks.
func BackupRestoreInputDigest(request BackupRestoreRequest) (string, error) {
	if !nodeIdentifierPattern.MatchString(string(request.Operation.OperationID)) ||
		request.Operation.BindingGeneration == 0 {
		return "", fmt.Errorf("Backup restore Operation identity is invalid")
	}
	request.Operation.InputDigest = "sha256:" + strings.Repeat("0", 64)
	request.Repository.ClearSecrets()
	if request.ValidateIntent() != nil {
		return "", fmt.Errorf("Backup restore request is invalid")
	}
	return typedOperationDigest(MethodBackupRestore, request)
}
