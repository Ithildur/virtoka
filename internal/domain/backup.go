package domain

import (
	"fmt"
	"time"
)

// BackupRepositoryID identifies one stable, administrator-owned backup target.
type BackupRepositoryID string

// BackupRepositoryRevisionID identifies one immutable repository configuration.
type BackupRepositoryRevisionID string

type BackupRepositoryDriver string

const (
	BackupRepositoryProviderStorage BackupRepositoryDriver = "provider_storage"
	BackupRepositoryObject          BackupRepositoryDriver = "object"
	BackupRepositoryPBS             BackupRepositoryDriver = "pbs"
)

type BackupRepositoryCredentialKind string

const (
	BackupRepositoryCredentialNone      BackupRepositoryCredentialKind = "none"
	BackupRepositoryCredentialDataKey   BackupRepositoryCredentialKind = "data_key"
	BackupRepositoryCredentialPBSToken  BackupRepositoryCredentialKind = "pbs_token"
	BackupRepositoryCredentialPBSAndKey BackupRepositoryCredentialKind = "pbs_token_data_key"
)

// ProviderStorageRepository keeps the existing Host-local PVE StoragePool or
// Native StorageLocation behavior as one explicit repository driver.
type ProviderStorageRepository struct {
	HostID  HostID     `json:"host_id"`
	Storage StorageRef `json:"storage"`
}

// ObjectBackupRepository pins one immutable ObjectEndpointRevision.
type ObjectBackupRepository struct {
	EndpointRevisionID ObjectEndpointRevisionID `json:"endpoint_revision_id"`
}

// PBSRepository is a typed Proxmox Backup Server boundary. It is deliberately
// separate from ObjectEndpoint because PBS is a backup protocol, not a byte store.
type PBSRepository struct {
	Host        string `json:"host"`
	Port        uint16 `json:"port"`
	Datastore   string `json:"datastore"`
	Namespace   string `json:"namespace,omitempty"`
	Fingerprint string `json:"fingerprint"`
}

// BackupRepositorySpec is a closed union. Exactly the selected driver field is present.
type BackupRepositorySpec struct {
	Driver             BackupRepositoryDriver     `json:"driver"`
	EncryptionRequired bool                       `json:"encryption_required"`
	ProviderStorage    *ProviderStorageRepository `json:"provider_storage,omitzero"`
	Object             *ObjectBackupRepository    `json:"object,omitzero"`
	PBS                *PBSRepository             `json:"pbs,omitzero"`
}

// BackupID identifies one immutable backup object record.
type BackupID string

// BackupConsistency records the guarantee achieved by the Provider.
type BackupConsistency string

const (
	BackupCrashConsistent BackupConsistency = "crash_consistent"
	BackupGuestFrozen     BackupConsistency = "guest_frozen"
)

// BackupConsistencyFailure defines the only permitted outcome when a
// guest-frozen backup cannot freeze the guest filesystem.
type BackupConsistencyFailure string

const (
	BackupConsistencyFail                 BackupConsistencyFailure = "fail"
	BackupConsistencyAllowCrashConsistent BackupConsistencyFailure = "allow_crash_consistent"
)

// BackupState is the observed lifecycle of a repository object.
type BackupState string

const (
	BackupStateCreating BackupState = "creating"
	BackupStateReady    BackupState = "ready"
	BackupStateFailed   BackupState = "failed"
	BackupStateMissing  BackupState = "missing"
	BackupStateDeleting BackupState = "deleting"
)

// BackupMethod records how the repository object was produced. A full Backup
// is independently restorable; an incremental Backup retains one explicit
// predecessor chain.
type BackupMethod string

const (
	BackupMethodFull        BackupMethod = "full"
	BackupMethodIncremental BackupMethod = "incremental"
)

// MaximumBackupChainDepth bounds manifest payloads, restore work and retained
// dependency fan-out independently of the configured forced-full interval.
const MaximumBackupChainDepth = 64

// BackupHealth is the latest repository verification result. Object lifecycle
// remains in BackupState; a corrupt object is still a durable Backup fact.
type BackupHealth string

const (
	BackupHealthPending BackupHealth = "pending"
	BackupHealthHealthy BackupHealth = "healthy"
	BackupHealthCorrupt BackupHealth = "corrupt"
	BackupHealthMissing BackupHealth = "missing"
)

// BackupRepository is the stable display identity for immutable revisions.
type BackupRepository struct {
	ID        BackupRepositoryID `json:"id"`
	Name      string             `json:"name"`
	Lifecycle ResourceLifecycle  `json:"lifecycle"`
	CreatedAt time.Time          `json:"created_at"`
	UpdatedAt time.Time          `json:"updated_at"`
}

type BackupRepositoryRevision struct {
	ID                BackupRepositoryRevisionID     `json:"id"`
	RepositoryID      BackupRepositoryID             `json:"repository_id"`
	Number            uint64                         `json:"number"`
	Spec              BackupRepositorySpec           `json:"spec"`
	CredentialKind    BackupRepositoryCredentialKind `json:"credential_kind"`
	CredentialPresent bool                           `json:"credential_present"`
	PublishedAt       time.Time                      `json:"published_at"`
	PublishedBy       string                         `json:"published_by"`
}

type BackupRepositoryView struct {
	BackupRepository
	LatestRevision BackupRepositoryRevision        `json:"latest_revision"`
	ObjectEndpoint *BackupRepositoryObjectEndpoint `json:"object_endpoint,omitzero"`
}

// BackupRepositoryObjectEndpoint describes the pinned revision of an object repository.
type BackupRepositoryObjectEndpoint struct {
	Name           string            `json:"name"`
	RevisionNumber uint64            `json:"revision_number"`
	Lifecycle      ResourceLifecycle `json:"lifecycle"`
}

// BackupVolume is the immutable volume set captured by one backup.
type BackupVolume struct {
	VolumeID    string     `json:"volume_id"`
	Storage     StorageRef `json:"storage"`
	Role        string     `json:"role"`
	Format      string     `json:"format"`
	DeviceIndex uint8      `json:"device_index"`
	Size        Bytes      `json:"size_bytes"`
	Digest      string     `json:"digest"`
	ObjectID    string     `json:"object_id"`
	Bitmap      string     `json:"bitmap,omitempty"`
}

// MaximumBackupVolumes bounds one complete Server backup: one system disk,
// up to 31 data disks, and one Native cloud-init seed.
const MaximumBackupVolumes = 33

// ValidBackupVolumeShape validates the Provider-visible role, format, and
// stable device index captured by a backup. It does not inspect storage or
// object identity, which remain Provider-boundary concerns.
func ValidBackupVolumeShape(kind ProviderKind, role, format string, index uint8) bool {
	switch kind {
	case ProviderKindPVE:
		return format == "pve_managed" && (role == "system" && index == 0 ||
			role == "data" && index >= 1 && index <= 31)
	case ProviderKindNativeQEMU:
		return ((format == "qcow2" || format == "raw") &&
			(role == "system" && index == 0 || role == "data" && index >= 1 && index <= 31)) ||
			(format == "raw" && role == "cloud_init" && index == 32)
	default:
		return false
	}
}

// BackupNativeConfiguration identifies the immutable Native configuration
// captured by a backup. The XML documents required by libvirt remain separate
// Provider artifacts; this value is the platform-owned typed revision index.
type BackupNativeConfiguration struct {
	RevisionID        NativeConfigRevisionID `json:"revision_id"`
	Digest            string                 `json:"digest"`
	ProviderRevision  string                 `json:"provider_revision"`
	ArtifactSetDigest string                 `json:"artifact_set_digest,omitempty"`
}

// Backup is a verified object tied to the exact Server incarnation it captured.
type Backup struct {
	ID                   BackupID                   `json:"id"`
	ServerID             ServerID                   `json:"server_id"`
	BindingGeneration    uint64                     `json:"binding_generation"`
	RepositoryID         BackupRepositoryID         `json:"repository_id"`
	RepositoryRevisionID BackupRepositoryRevisionID `json:"repository_revision_id"`
	ObjectID             string                     `json:"object_id"`
	Digest               string                     `json:"digest"`
	SizeBytes            Bytes                      `json:"size_bytes"`
	Consistency          BackupConsistency          `json:"consistency"`
	Method               BackupMethod               `json:"method"`
	BaseBackupID         BackupID                   `json:"base_backup_id,omitempty"`
	ChainRootID          BackupID                   `json:"chain_root_id"`
	ChainDepth           uint32                     `json:"chain_depth"`
	Checkpoint           string                     `json:"checkpoint,omitempty"`
	Volumes              []BackupVolume             `json:"volumes"`
	NativeConfiguration  *BackupNativeConfiguration `json:"native_configuration,omitzero"`
	State                BackupState                `json:"state"`
	Health               BackupHealth               `json:"health"`
	OperationID          OperationID                `json:"operation_id"`
	CreatedAt            time.Time                  `json:"created_at"`
	VerifiedAt           *time.Time                 `json:"verified_at,omitempty"`
	HealthCheckedAt      *time.Time                 `json:"health_checked_at,omitempty"`
	DeletedAt            *time.Time                 `json:"deleted_at,omitempty"`
}

// ValidateLineage checks the dependency graph carried by one Backup. It does
// not query the referenced object; the store separately proves that a base is
// ready, belongs to the same Server, and precedes the child.
func (backup Backup) ValidateLineage() error {
	if backup.ID == "" || backup.ChainRootID == "" || backup.ChainDepth > MaximumBackupChainDepth {
		return fmt.Errorf("Backup lineage is invalid")
	}
	switch backup.Method {
	case BackupMethodFull:
		if backup.BaseBackupID != "" || backup.ChainRootID != backup.ID ||
			backup.ChainDepth != 0 {
			return fmt.Errorf("standalone Backup lineage is invalid")
		}
	case BackupMethodIncremental:
		if backup.BaseBackupID == "" || backup.BaseBackupID == backup.ID ||
			backup.ChainRootID == backup.ID || backup.ChainDepth == 0 || backup.Checkpoint == "" {
			return fmt.Errorf("incremental Backup lineage is invalid")
		}
	default:
		return fmt.Errorf("Backup method is invalid")
	}
	return nil
}

// CreateBackupIntent selects one allowlisted repository. Consistency is copied
// from the immutable Plan revision rather than accepted from the caller.
type CreateBackupIntent struct {
	RepositoryID       BackupRepositoryID       `json:"repository_id"`
	DesiredConsistency BackupConsistency        `json:"desired_consistency"`
	ConsistencyFailure BackupConsistencyFailure `json:"consistency_failure"`
	Execution          BackupExecutionPolicy    `json:"execution"`
	ForcedFullHours    uint32                   `json:"forced_full_hours,omitzero"`
}

// DeleteBackupIntent identifies one immutable Backup selected by retention.
// Provider object identities are derived from the stored manifest at dispatch.
type DeleteBackupIntent struct {
	BackupID BackupID `json:"backup_id"`
}

// VerifyBackupIntent selects one immutable manifest for a scheduled repository
// health check. Backend objects are always derived from the stored Backup.
type VerifyBackupIntent struct {
	BackupID BackupID `json:"backup_id"`
}

// BackupRestorePolicy specifies how backup contents overwrite the current disks.
type BackupRestorePolicy string

const BackupRestoreReplaceAll BackupRestorePolicy = "replace_all"

// RestoreBackupIntent pins one immutable source and the current stopped target.
// Restore preserves the binding; PVE disks use the selected destination pool.
type RestoreBackupIntent struct {
	BackupID                 BackupID            `json:"backup_id"`
	ExpectedRevision         string              `json:"expected_revision"`
	OverwritePolicy          BackupRestorePolicy `json:"overwrite_policy"`
	StartAfterRestore        bool                `json:"start_after_restore"`
	DestinationStoragePoolID StoragePoolID       `json:"destination_storage_pool_id,omitempty"`
}

// BackupRestoreStorage is an available PVE destination for a complete restore.
type BackupRestoreStorage struct {
	ID   StoragePoolID `json:"id"`
	Name string        `json:"name"`
}
