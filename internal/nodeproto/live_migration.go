package nodeproto

import (
	"fmt"
	"slices"
	"time"

	"github.com/Ithildur/virtoka/internal/domain"
)

// LiveMigrationVolume maps one stable platform Volume identity between two
// independent Host-qualified storage roots.
type LiveMigrationVolume struct {
	VolumeID    string                   `json:"volume_id"`
	Role        string                   `json:"role"`
	DeviceIndex uint8                    `json:"device_index"`
	Format      string                   `json:"format"`
	SizeBytes   domain.Bytes             `json:"size_bytes"`
	Source      NativeDataTransferObject `json:"source"`
	Destination NativeDataTransferObject `json:"destination"`
}

func (volume LiveMigrationVolume) Validate() error {
	if !nodeIdentifierPattern.MatchString(volume.VolumeID) ||
		(volume.Role != "system" && volume.Role != "data" && volume.Role != "cloud_init") ||
		(volume.Format != "qcow2" && volume.Format != "raw") || volume.SizeBytes == 0 ||
		volume.Role == "cloud_init" && (volume.Format != "raw" || volume.SizeBytes != domain.NativeCloudInitVolumeSize) ||
		volume.Source.Validate() != nil || volume.Destination.Validate() != nil ||
		volume.Source.Kind != NativeDataTransferVolume || volume.Destination.Kind != NativeDataTransferVolume ||
		volume.Source.Location.LocationID == volume.Destination.Location.LocationID ||
		volume.Source.ObjectPath != volume.Destination.ObjectPath ||
		volume.Source.Location.MountIdentity == volume.Destination.Location.MountIdentity {
		return fmt.Errorf("Live migration Volume mapping is invalid")
	}
	return nil
}

// LiveMigrationPhaseOperations fixes one Node journal identity per libvirt
// protocol phase. Reusing one Operation ID across methods would make retries
// ambiguous and is therefore rejected at the protocol boundary.
type LiveMigrationPhaseOperations struct {
	ArtifactStage      domain.OperationID `json:"artifact_stage"`
	SourceBegin        domain.OperationID `json:"source_begin"`
	DestinationPrepare domain.OperationID `json:"destination_prepare"`
	SourcePerform      domain.OperationID `json:"source_perform"`
	DestinationFinish  domain.OperationID `json:"destination_finish"`
	SourceConfirm      domain.OperationID `json:"source_confirm"`
	PolicyApply        domain.OperationID `json:"policy_apply"`
	DestinationResume  domain.OperationID `json:"destination_resume"`
}

func (operations LiveMigrationPhaseOperations) Validate(parent domain.OperationID) error {
	values := [...]domain.OperationID{operations.ArtifactStage, operations.SourceBegin,
		operations.DestinationPrepare, operations.SourcePerform, operations.DestinationFinish,
		operations.SourceConfirm, operations.PolicyApply, operations.DestinationResume,
	}
	for index, value := range values {
		if !nodeIdentifierPattern.MatchString(string(value)) || value == parent {
			return fmt.Errorf("Live migration phase Operation is invalid")
		}
		if slices.Contains(values[:index], value) {
			return fmt.Errorf("Live migration phase Operation is duplicated")
		}
	}
	return nil
}

// Operation returns the immutable endpoint journal identity for one method.
func (operations LiveMigrationPhaseOperations) Operation(method Method) (domain.OperationID, bool) {
	switch method {
	case MethodLiveMigrationArtifactStage:
		return operations.ArtifactStage, true
	case MethodLiveMigrationSourceBegin:
		return operations.SourceBegin, true
	case MethodLiveMigrationDestinationPrepare:
		return operations.DestinationPrepare, true
	case MethodLiveMigrationSourcePerform:
		return operations.SourcePerform, true
	case MethodLiveMigrationDestinationFinish:
		return operations.DestinationFinish, true
	case MethodLiveMigrationSourceConfirm:
		return operations.SourceConfirm, true
	case MethodLiveMigrationDestinationResume:
		return operations.DestinationResume, true
	default:
		return "", false
	}
}

// LiveMigrationPlan is the complete immutable two-Host contract. Libvirt XML,
// phase cookies, private keys, and listener addresses stay at Node boundaries.
type LiveMigrationPlan struct {
	SessionID                 domain.LiveMigrationSessionID `json:"session_id"`
	OperationID               domain.OperationID            `json:"operation_id"`
	Mode                      domain.MigrationMode          `json:"mode"`
	SourceHostID              domain.HostID                 `json:"source_host_id"`
	DestinationHostID         domain.HostID                 `json:"destination_host_id"`
	Target                    ServerTarget                  `json:"target"`
	SourceGeneration          uint64                        `json:"source_generation"`
	DestinationGeneration     uint64                        `json:"destination_generation"`
	ExpectedRevision          string                        `json:"expected_revision"`
	ABIDigest                 string                        `json:"abi_digest"`
	ProviderArtifactSetDigest string                        `json:"provider_artifact_set_digest"`
	Configuration             domain.NativeConfig           `json:"configuration"`
	Volumes                   []LiveMigrationVolume         `json:"volumes"`
	NICs                      []NativeProvisionNIC          `json:"nics"`
	Media                     []NativeMigrationMedia        `json:"media,omitempty"`
	Operations                LiveMigrationPhaseOperations  `json:"operations"`
	ExpiresAt                 time.Time                     `json:"expires_at"`
}

// CloudInit returns the read-only volume copied before libvirt starts disk mirroring.
func (plan LiveMigrationPlan) CloudInit() (LiveMigrationVolume, bool) {
	for _, volume := range plan.Volumes {
		if volume.Role == "cloud_init" {
			return volume, true
		}
	}
	return LiveMigrationVolume{}, false
}

func (plan LiveMigrationPlan) Validate() error {
	if !nodeIdentifierPattern.MatchString(string(plan.SessionID)) ||
		!nodeIdentifierPattern.MatchString(string(plan.OperationID)) ||
		plan.Mode != domain.MigrationHybrid ||
		plan.SourceHostID <= 0 || plan.DestinationHostID <= 0 ||
		plan.SourceHostID == plan.DestinationHostID || plan.Target.Validate() != nil ||
		plan.Target.Native == nil || plan.SourceGeneration == 0 ||
		plan.DestinationGeneration != plan.SourceGeneration+1 ||
		!digestPattern.MatchString(plan.ExpectedRevision) ||
		!digestPattern.MatchString(plan.ABIDigest) ||
		!digestPattern.MatchString(plan.ProviderArtifactSetDigest) ||
		plan.Configuration.Validate() != nil || len(plan.Volumes) == 0 || len(plan.Volumes) > 33 ||
		validateNativeProvisionNICs(plan.NICs) != nil ||
		validateMigrationConfigNICs(plan.Configuration, plan.NICs) != nil ||
		validateMigrationMedia(plan.Configuration, plan.Media) != nil ||
		plan.Operations.Validate(plan.OperationID) != nil || plan.ExpiresAt.IsZero() {
		return fmt.Errorf("Live migration plan is invalid")
	}
	abiDigest, err := plan.Configuration.MigrationABIDigest()
	if err != nil || abiDigest != plan.ABIDigest {
		return fmt.Errorf("Live migration ABI digest is invalid")
	}
	attachments := make(map[string]domain.NativeDiskAttachment, len(plan.Configuration.Disks))
	for _, attachment := range plan.Configuration.Disks {
		attachments[attachment.VolumeID] = attachment
	}
	for index, volume := range plan.Volumes {
		if volume.Validate() != nil || index > 0 && liveMigrationVolumeOrder(plan.Volumes[index-1], volume) >= 0 {
			return fmt.Errorf("Live migration Volume set is invalid")
		}
		attachment, exists := attachments[volume.VolumeID]
		if !exists || attachment.Role != volume.Role || attachment.DeviceIndex != volume.DeviceIndex ||
			attachment.Format != volume.Format || attachment.ReadOnly != (volume.Role == "cloud_init") {
			return fmt.Errorf("Live migration Volume differs from configuration")
		}
	}
	if len(plan.Volumes) != len(attachments) {
		return fmt.Errorf("Live migration Volume set is incomplete")
	}
	return nil
}

func liveMigrationVolumeOrder(left, right LiveMigrationVolume) int {
	if left.Role != right.Role {
		order := func(role string) int {
			switch role {
			case "system":
				return 0
			case "data":
				return 1
			default:
				return 2
			}
		}
		return order(left.Role) - order(right.Role)
	}
	return int(left.DeviceIndex) - int(right.DeviceIndex)
}
