package domain

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"
)

// NativeNormalizationPlanID identifies one immutable conversion proposal for
// an exact Native configuration and Host fact set.
type NativeNormalizationPlanID string

// NativeNormalizationConverter names a conversion implemented in code. It is
// deliberately not a configurable rule or Provider option.
type NativeNormalizationConverter string

const (
	NativeNormalizeConsoleProxy    NativeNormalizationConverter = "console_proxy"
	NativeNormalizeStableNICTarget NativeNormalizationConverter = "stable_nic_target"
	NativeNormalizeNICSecurity     NativeNormalizationConverter = "nic_security_policy"
	NativeNormalizeDiskPolicy      NativeNormalizationConverter = "disk_policy"
	NativeNormalizeImageFormat     NativeNormalizationConverter = "image_format"
	NativeTakeoverConfiguration    NativeNormalizationConverter = "configuration_takeover"
)

// NativeNormalizationMode distinguishes an ordinary bounded conversion from
// transferring configuration authority to the Panel.
type NativeNormalizationMode string

const (
	NativeNormalizationConvert  NativeNormalizationMode = "normalize"
	NativeNormalizationTakeover NativeNormalizationMode = "takeover"
)

// NativeNormalizationDowntime is the strongest runtime boundary required by
// every conversion in one plan.
type NativeNormalizationDowntime string

const (
	NativeNormalizationOnline    NativeNormalizationDowntime = "none"
	NativeNormalizationCleanStop NativeNormalizationDowntime = "clean_stop"
)

// NativeNormalizationEvidenceKind is a fixed proof understood by a concrete
// converter. Evidence is descriptive input to a plan, never executable data.
type NativeNormalizationEvidenceKind string

const (
	NativeEvidenceProviderConfig NativeNormalizationEvidenceKind = "provider_config_exact"
	NativeEvidenceHostCapability NativeNormalizationEvidenceKind = "host_capability_exact"
	NativeEvidenceConsoleLocal   NativeNormalizationEvidenceKind = "console_loopback_verified"
	NativeEvidenceDynamicTarget  NativeNormalizationEvidenceKind = "dynamic_nic_target_verified"
	NativeEvidenceNICSecurity    NativeNormalizationEvidenceKind = "nic_security_policy_exact"
	NativeEvidenceStorage        NativeNormalizationEvidenceKind = "storage_qualification_exact"
	NativeEvidenceVolume         NativeNormalizationEvidenceKind = "volume_manifest_exact"
)

// NativeNormalizationSelection contains only administrator-selected
// conversions. An empty selection still discovers fixed conversions whose
// target is unambiguous, such as Console proxying and stable NIC targets.
type NativeNormalizationSelection struct {
	Mode        NativeNormalizationMode `json:"mode,omitempty"`
	DiskPolicy  *NativeDiskPolicy       `json:"disk_policy,omitzero"`
	ImageFormat string                  `json:"image_format,omitempty"`
}

// Validate rejects inferred or incomplete disk policies at the API boundary.
func (selection NativeNormalizationSelection) Validate() error {
	mode := selection.Mode
	if mode == "" {
		mode = NativeNormalizationConvert
	}
	if mode != NativeNormalizationConvert && mode != NativeNormalizationTakeover {
		return fmt.Errorf("Native normalization mode is invalid")
	}
	if mode != NativeNormalizationConvert && (selection.DiskPolicy != nil || selection.ImageFormat != "") {
		return fmt.Errorf("Native authority change cannot include optional conversions")
	}
	if selection.DiskPolicy != nil && selection.DiskPolicy.Validate() != nil {
		return fmt.Errorf("Native normalization disk policy is invalid")
	}
	if selection.ImageFormat != "" && selection.ImageFormat != "qcow2" && selection.ImageFormat != "raw" {
		return fmt.Errorf("Native normalization image format is invalid")
	}
	return nil
}

// NativeNormalizationEvidence binds a proof to the digest of the fact that
// was inspected. Subject is a typed platform component name, not a path.
type NativeNormalizationEvidence struct {
	Kind    NativeNormalizationEvidenceKind `json:"kind"`
	Subject string                          `json:"subject"`
	Digest  string                          `json:"digest"`
}

// NativeNormalizationChange records the bounded component changed by one
// fixed converter. The full typed before/after configurations remain the
// authoritative values.
type NativeNormalizationChange struct {
	Converter   NativeNormalizationConverter  `json:"converter"`
	Subject     string                        `json:"subject"`
	Evidence    []NativeNormalizationEvidence `json:"evidence"`
	DiskPolicy  *NativeDiskPolicy             `json:"disk_policy,omitzero"`
	ImageFormat string                        `json:"image_format,omitempty"`
}

// NativeNormalizationVolume fixes one source object and its single replacement.
// The manifest digest covers object identity and virtual content shape, not the
// format-specific file bytes; Node proves logical byte equality with qemu-img.
type NativeNormalizationVolume struct {
	VolumeID         string            `json:"volume_id"`
	LocationID       StorageLocationID `json:"location_id"`
	SourceObjectPath string            `json:"source_object_path"`
	SourceFormat     string            `json:"source_format"`
	TargetObjectPath string            `json:"target_object_path"`
	TargetFormat     string            `json:"target_format"`
	VirtualBytes     Bytes             `json:"virtual_bytes"`
	ManifestDigest   string            `json:"manifest_digest"`
}

type nativeNormalizationVolumeDigestInput struct {
	VolumeID         string            `json:"volume_id"`
	LocationID       StorageLocationID `json:"location_id"`
	SourceObjectPath string            `json:"source_object_path"`
	SourceFormat     string            `json:"source_format"`
	TargetObjectPath string            `json:"target_object_path"`
	TargetFormat     string            `json:"target_format"`
	VirtualBytes     Bytes             `json:"virtual_bytes"`
}

// Digest returns the canonical manifest identity for one offline conversion.
func (volume NativeNormalizationVolume) Digest() (string, error) {
	if !nativeConfigTokenPattern.MatchString(volume.VolumeID) || volume.LocationID == "" ||
		!validVolumeObjectPath(volume.SourceObjectPath) || !validVolumeObjectPath(volume.TargetObjectPath) ||
		volume.SourceObjectPath == volume.TargetObjectPath || volume.VirtualBytes == 0 ||
		(volume.SourceFormat != "qcow2" && volume.SourceFormat != "raw") ||
		(volume.TargetFormat != "qcow2" && volume.TargetFormat != "raw") ||
		volume.SourceFormat == volume.TargetFormat {
		return "", fmt.Errorf("Native normalization Volume manifest is invalid")
	}
	raw, err := json.Marshal(nativeNormalizationVolumeDigestInput{
		VolumeID: volume.VolumeID, LocationID: volume.LocationID,
		SourceObjectPath: volume.SourceObjectPath, SourceFormat: volume.SourceFormat,
		TargetObjectPath: volume.TargetObjectPath, TargetFormat: volume.TargetFormat,
		VirtualBytes: volume.VirtualBytes,
	})
	if err != nil {
		return "", err
	}
	digest := sha256.Sum256(raw)
	return "sha256:" + hex.EncodeToString(digest[:]), nil
}

// Validate checks both the manifest shape and its stored digest.
func (volume NativeNormalizationVolume) Validate() error {
	digest, err := volume.Digest()
	if err != nil || digest != volume.ManifestDigest {
		return fmt.Errorf("Native normalization Volume manifest differs")
	}
	return nil
}

// NativeNormalizationValidation states how the data plane is proved after a
// conversion. Provider readback is sufficient for metadata-only changes.
type NativeNormalizationValidation string

const (
	NativeNormalizationProviderReadback NativeNormalizationValidation = "provider_readback"
	NativeNormalizationVolumeDigest     NativeNormalizationValidation = "volume_digest"
)

// NativeNormalizationRollback fixes the last committed typed revision and,
// when present, the original Provider artifact digest. ArtifactSetDigest is optional for conversions that never mutate it.
type NativeNormalizationRollback struct {
	ConfigRevisionID  NativeConfigRevisionID `json:"config_revision_id"`
	ConfigDigest      string                 `json:"config_digest"`
	ProviderDigest    string                 `json:"provider_digest"`
	ArtifactSetDigest string                 `json:"artifact_set_digest,omitempty"`
}

// NativeNormalizationPlanState tracks confirmation only. The linked durable
// Operation owns execution failure and uncertainty.
type NativeNormalizationPlanState string

const (
	NativeNormalizationPrepared  NativeNormalizationPlanState = "prepared"
	NativeNormalizationSubmitted NativeNormalizationPlanState = "submitted"
	NativeNormalizationApplied   NativeNormalizationPlanState = "applied"
	NativeNormalizationExpired   NativeNormalizationPlanState = "expired"
)

// NativeNormalizationPlan is one immutable, evidence-bound conversion plan.
// Provider-native XML is intentionally absent and remains inside the Driver.
type NativeNormalizationPlan struct {
	ID                   NativeNormalizationPlanID     `json:"id"`
	ServerID             ServerID                      `json:"server_id"`
	HostID               HostID                        `json:"host_id"`
	BindingGeneration    uint64                        `json:"binding_generation"`
	BaseRevisionID       NativeConfigRevisionID        `json:"base_revision_id"`
	BaseConfigDigest     string                        `json:"base_config_digest"`
	BaseProviderDigest   string                        `json:"base_provider_digest"`
	HostCapabilityDigest string                        `json:"host_capability_digest"`
	Mode                 NativeNormalizationMode       `json:"mode"`
	Before               NativeConfig                  `json:"before"`
	After                NativeConfig                  `json:"after"`
	Changes              []NativeNormalizationChange   `json:"changes"`
	Volumes              []NativeNormalizationVolume   `json:"volumes,omitempty"`
	RequiredDowntime     NativeNormalizationDowntime   `json:"required_downtime"`
	Validation           NativeNormalizationValidation `json:"validation"`
	MeterBoundary        bool                          `json:"meter_boundary"`
	Rollback             NativeNormalizationRollback   `json:"rollback"`
	Digest               string                        `json:"digest"`
	State                NativeNormalizationPlanState  `json:"state"`
	OperationID          OperationID                   `json:"operation_id,omitempty"`
	CreatedAt            time.Time                     `json:"created_at"`
	ExpiresAt            time.Time                     `json:"expires_at"`
	CreatedBy            string                        `json:"created_by"`
}

// NativeNormalizationIntent is the small immutable Operation input. The
// complete plan remains in the normalization table and is addressed by both
// identity and digest.
type NativeNormalizationIntent struct {
	PlanID     NativeNormalizationPlanID `json:"plan_id"`
	PlanDigest string                    `json:"plan_digest"`
}

type nativeNormalizationDigestInput struct {
	ServerID             ServerID                      `json:"server_id"`
	HostID               HostID                        `json:"host_id"`
	BindingGeneration    uint64                        `json:"binding_generation"`
	BaseRevisionID       NativeConfigRevisionID        `json:"base_revision_id"`
	BaseConfigDigest     string                        `json:"base_config_digest"`
	BaseProviderDigest   string                        `json:"base_provider_digest"`
	HostCapabilityDigest string                        `json:"host_capability_digest"`
	Mode                 NativeNormalizationMode       `json:"mode"`
	Before               NativeConfig                  `json:"before"`
	After                NativeConfig                  `json:"after"`
	Changes              []NativeNormalizationChange   `json:"changes"`
	Volumes              []NativeNormalizationVolume   `json:"volumes,omitempty"`
	RequiredDowntime     NativeNormalizationDowntime   `json:"required_downtime"`
	Validation           NativeNormalizationValidation `json:"validation"`
	MeterBoundary        bool                          `json:"meter_boundary"`
	Rollback             NativeNormalizationRollback   `json:"rollback"`
}

// PlanDigest returns the canonical identity of the immutable proposal. IDs,
// lifecycle state, actor, and timestamps do not change conversion semantics.
func (plan NativeNormalizationPlan) PlanDigest() (string, error) {
	if err := plan.validateContent(); err != nil {
		return "", err
	}
	raw, err := json.Marshal(nativeNormalizationDigestInput{
		ServerID: plan.ServerID, HostID: plan.HostID, BindingGeneration: plan.BindingGeneration,
		BaseRevisionID: plan.BaseRevisionID, BaseConfigDigest: plan.BaseConfigDigest,
		BaseProviderDigest: plan.BaseProviderDigest, HostCapabilityDigest: plan.HostCapabilityDigest,
		Mode:   plan.Mode,
		Before: plan.Before, After: plan.After, Changes: plan.Changes, Volumes: plan.Volumes,
		RequiredDowntime: plan.RequiredDowntime, Validation: plan.Validation,
		MeterBoundary: plan.MeterBoundary, Rollback: plan.Rollback,
	})
	if err != nil {
		return "", err
	}
	digest := sha256.Sum256(raw)
	return "sha256:" + hex.EncodeToString(digest[:]), nil
}

// Validate checks persisted/API plan metadata and the fixed converter
// contract. A converter may only modify fields explicitly accepted here.
func (plan NativeNormalizationPlan) Validate() error {
	if plan.ID == "" || plan.CreatedBy == "" || plan.CreatedAt.IsZero() ||
		!plan.ExpiresAt.After(plan.CreatedAt) || plan.ExpiresAt.Sub(plan.CreatedAt) > time.Hour ||
		!validNativeDigest(plan.Digest) {
		return fmt.Errorf("Native normalization plan metadata is invalid")
	}
	switch plan.State {
	case NativeNormalizationPrepared, NativeNormalizationExpired:
		if plan.OperationID != "" {
			return fmt.Errorf("Native normalization plan Operation is invalid")
		}
	case NativeNormalizationSubmitted, NativeNormalizationApplied:
		if plan.OperationID == "" {
			return fmt.Errorf("Native normalization plan Operation is missing")
		}
	default:
		return fmt.Errorf("Native normalization plan state is invalid")
	}
	digest, err := plan.PlanDigest()
	if err != nil || digest != plan.Digest {
		return fmt.Errorf("Native normalization plan digest differs")
	}
	return nil
}

func (plan NativeNormalizationPlan) validateContent() error {
	if plan.ServerID == "" || plan.HostID <= 0 || plan.BindingGeneration == 0 ||
		plan.BaseRevisionID == "" || !validNativeDigest(plan.BaseConfigDigest) ||
		!validNativeDigest(plan.BaseProviderDigest) || !validNativeDigest(plan.HostCapabilityDigest) ||
		plan.Before.Validate() != nil || plan.After.Validate() != nil || len(plan.Changes) == 0 ||
		len(plan.Changes) > 96 || len(plan.Volumes) > 32 || plan.Rollback.ConfigRevisionID != plan.BaseRevisionID ||
		plan.Rollback.ConfigDigest != plan.BaseConfigDigest ||
		plan.Rollback.ProviderDigest != plan.BaseProviderDigest ||
		plan.Rollback.ArtifactSetDigest != "" && !validNativeDigest(plan.Rollback.ArtifactSetDigest) {
		return fmt.Errorf("Native normalization plan content is invalid")
	}
	mode := plan.Mode
	switch mode {
	case NativeNormalizationConvert:
	case NativeNormalizationTakeover:
		if !plan.After.CanReplaceDefinition() {
			return fmt.Errorf("Native takeover plan is invalid")
		}
	default:
		return fmt.Errorf("Native normalization mode is invalid")
	}
	if plan.RequiredDowntime != NativeNormalizationOnline &&
		plan.RequiredDowntime != NativeNormalizationCleanStop {
		return fmt.Errorf("Native normalization downtime is invalid")
	}
	if plan.Validation != NativeNormalizationProviderReadback &&
		plan.Validation != NativeNormalizationVolumeDigest {
		return fmt.Errorf("Native normalization validation is invalid")
	}
	if (len(plan.Volumes) == 0) != (plan.Validation == NativeNormalizationProviderReadback) {
		return fmt.Errorf("Native normalization Volume validation is inconsistent")
	}
	if !slices.IsSortedFunc(plan.Volumes, func(left, right NativeNormalizationVolume) int {
		return strings.Compare(left.VolumeID, right.VolumeID)
	}) {
		return fmt.Errorf("Native normalization Volumes are not canonical")
	}
	for index, volume := range plan.Volumes {
		if volume.Validate() != nil {
			return fmt.Errorf("Native normalization Volume is invalid")
		}
		if index > 0 && plan.Volumes[index-1].VolumeID == volume.VolumeID {
			return fmt.Errorf("Native normalization Volume is duplicated")
		}
	}
	if plan.BeforeDigestDiffers() {
		return fmt.Errorf("Native normalization base digest differs")
	}
	expected := plan.Before.Clone()
	for _, change := range plan.Changes {
		if err := applyNormalizationChange(&expected, change, plan); err != nil {
			return err
		}
	}
	if mode == NativeNormalizationTakeover && !slices.ContainsFunc(plan.Changes,
		func(change NativeNormalizationChange) bool { return change.Converter == NativeTakeoverConfiguration }) {
		return fmt.Errorf("Native takeover conversion is absent")
	}
	for _, volume := range plan.Volumes {
		if !slices.ContainsFunc(plan.Changes, func(change NativeNormalizationChange) bool {
			return change.Converter == NativeNormalizeImageFormat && change.Subject == volume.VolumeID
		}) {
			return fmt.Errorf("Native normalization Volume has no converter")
		}
	}
	if !nativeConfigsEqual(expected, plan.After) {
		return fmt.Errorf("Native normalization changes do not produce the planned result")
	}
	return nil
}

// BeforeDigestDiffers reports whether the plan's base typed revision changed.
func (plan NativeNormalizationPlan) BeforeDigestDiffers() bool {
	digest, err := plan.Before.Digest()
	return err != nil || digest != plan.BaseConfigDigest
}

// ProviderExpected returns the typed configuration a fresh Provider read must
// produce. Metadata-only converters intentionally remain absent from this
// projection; converters that modify libvirt persistent state must appear.
func (plan NativeNormalizationPlan) ProviderExpected() (NativeConfig, error) {
	if err := plan.validateContent(); err != nil {
		return NativeConfig{}, err
	}
	expected := plan.Before.Clone()
	for _, change := range plan.Changes {
		if change.Converter == NativeTakeoverConfiguration && plan.Before.HasVirtFusionPolicies() {
			expected.Console = plan.After.Console
			expected.Security = plan.After.Security
		}
		if change.Converter == NativeNormalizeConsoleProxy || change.Converter == NativeTakeoverConfiguration {
			continue
		}
		if err := applyNormalizationChange(&expected, change, plan); err != nil {
			return NativeConfig{}, err
		}
	}
	if err := expected.Validate(); err != nil {
		return NativeConfig{}, err
	}
	return expected, nil
}

func applyNormalizationChange(config *NativeConfig, change NativeNormalizationChange,
	plan NativeNormalizationPlan) error {
	if change.Subject == "" || len(change.Evidence) == 0 ||
		!slices.IsSortedFunc(change.Evidence, func(left, right NativeNormalizationEvidence) int {
			if left.Kind < right.Kind {
				return -1
			}
			if left.Kind > right.Kind {
				return 1
			}
			if left.Subject < right.Subject {
				return -1
			}
			if left.Subject > right.Subject {
				return 1
			}
			return 0
		}) {
		return fmt.Errorf("Native normalization evidence is invalid")
	}
	seen := make(map[NativeNormalizationEvidenceKind]NativeNormalizationEvidence, len(change.Evidence))
	for _, evidence := range change.Evidence {
		if evidence.Subject == "" || !validNativeDigest(evidence.Digest) {
			return fmt.Errorf("Native normalization evidence is invalid")
		}
		if _, duplicate := seen[evidence.Kind]; duplicate {
			return fmt.Errorf("Native normalization evidence is invalid")
		}
		seen[evidence.Kind] = evidence
	}
	switch change.Converter {
	case NativeNormalizeConsoleProxy:
		if change.DiskPolicy != nil || change.ImageFormat != "" {
			return fmt.Errorf("Native Console normalization target is invalid")
		}
		if change.Subject != "console" || config.Console.Protocol != "vnc" ||
			config.Console.Access != "provider_loopback" ||
			(plan.Validation != NativeNormalizationProviderReadback && plan.Validation != NativeNormalizationVolumeDigest) ||
			seen[NativeEvidenceProviderConfig].Kind == "" || seen[NativeEvidenceHostCapability].Kind == "" ||
			seen[NativeEvidenceConsoleLocal].Kind == "" {
			return fmt.Errorf("Native Console normalization evidence is incomplete")
		}
		for _, evidence := range change.Evidence {
			switch evidence.Kind {
			case NativeEvidenceProviderConfig, NativeEvidenceConsoleLocal:
				if evidence.Digest != plan.BaseProviderDigest {
					return fmt.Errorf("Native Console normalization Provider evidence differs")
				}
			case NativeEvidenceHostCapability:
				if evidence.Digest != plan.HostCapabilityDigest {
					return fmt.Errorf("Native Console normalization Host evidence differs")
				}
			default:
				return fmt.Errorf("Native Console normalization evidence is unsupported")
			}
		}
		config.Console.Access = "panel_proxy"
	case NativeTakeoverConfiguration:
		if change.Subject != "server" || change.DiskPolicy != nil || change.ImageFormat != "" ||
			plan.Mode != NativeNormalizationTakeover ||
			seen[NativeEvidenceProviderConfig].Subject != "server" ||
			seen[NativeEvidenceProviderConfig].Digest != plan.BaseProviderDigest ||
			seen[NativeEvidenceHostCapability].Subject != "host" ||
			seen[NativeEvidenceHostCapability].Digest != plan.HostCapabilityDigest || len(seen) != 2 {
			return fmt.Errorf("Native configuration takeover evidence is invalid")
		}
		canonical, err := config.WithPlatformAuthority(plan.Before)
		if err != nil {
			return err
		}
		*config = canonical
	case NativeNormalizeStableNICTarget:
		if change.DiskPolicy != nil || change.ImageFormat != "" {
			return fmt.Errorf("Native NIC target normalization target is invalid")
		}
		if plan.RequiredDowntime != NativeNormalizationCleanStop ||
			(plan.Validation != NativeNormalizationProviderReadback && plan.Validation != NativeNormalizationVolumeDigest) || !plan.MeterBoundary ||
			seen[NativeEvidenceProviderConfig].Kind == "" || seen[NativeEvidenceHostCapability].Kind == "" ||
			seen[NativeEvidenceDynamicTarget].Kind == "" {
			return fmt.Errorf("Native NIC target normalization evidence is incomplete")
		}
		for _, evidence := range change.Evidence {
			switch evidence.Kind {
			case NativeEvidenceProviderConfig, NativeEvidenceDynamicTarget:
				if evidence.Digest != plan.BaseProviderDigest {
					return fmt.Errorf("Native NIC target Provider evidence differs")
				}
			case NativeEvidenceHostCapability:
				if evidence.Digest != plan.HostCapabilityDigest {
					return fmt.Errorf("Native NIC target Host evidence differs")
				}
			default:
				return fmt.Errorf("Native NIC target evidence is unsupported")
			}
		}
		index := slices.IndexFunc(config.NICs, func(nic NativeNICAttachment) bool {
			return string(nic.NICID) == change.Subject
		})
		if index < 0 || !config.NICs[index].CanNormalizeStableTarget(plan.Mode) {
			return fmt.Errorf("Native NIC target is not safely normalizable")
		}
		config.NICs[index].Target = NativeNICTarget(config.NICs[index].NICID)
		config.NICs[index].VirtFusionPolicyDigest = ""
		config.NICs[index].Management = NativeManagement{Level: NativeManagementCanonical}
	case NativeNormalizeNICSecurity:
		if change.DiskPolicy != nil || change.ImageFormat != "" ||
			(plan.Validation != NativeNormalizationProviderReadback && plan.Validation != NativeNormalizationVolumeDigest) ||
			seen[NativeEvidenceProviderConfig].Kind == "" || seen[NativeEvidenceHostCapability].Kind == "" ||
			seen[NativeEvidenceNICSecurity].Kind == "" {
			return fmt.Errorf("Native NIC security normalization evidence is incomplete")
		}
		for _, evidence := range change.Evidence {
			switch evidence.Kind {
			case NativeEvidenceProviderConfig:
				if evidence.Subject != "server" || evidence.Digest != plan.BaseProviderDigest {
					return fmt.Errorf("Native NIC security Provider evidence differs")
				}
			case NativeEvidenceHostCapability:
				if evidence.Subject != "host" || evidence.Digest != plan.HostCapabilityDigest {
					return fmt.Errorf("Native NIC security Host evidence differs")
				}
			case NativeEvidenceNICSecurity:
				if evidence.Subject != change.Subject {
					return fmt.Errorf("Native NIC security policy evidence differs")
				}
			default:
				return fmt.Errorf("Native NIC security evidence is unsupported")
			}
		}
		index := slices.IndexFunc(config.NICs, func(nic NativeNICAttachment) bool {
			return string(nic.NICID) == change.Subject
		})
		if index < 0 || config.NICs[index].FilterDigest == "" ||
			config.NICs[index].Management != (NativeManagement{Level: NativeManagementCompatible,
				Reason: "existing_nic_policy"}) {
			return fmt.Errorf("Native NIC security policy is not safely normalizable")
		}
		config.NICs[index].FilterDigest = ""
		config.NICs[index].Management = NativeManagement{Level: NativeManagementCanonical}
		if !slices.ContainsFunc(config.NICs, func(nic NativeNICAttachment) bool {
			return nic.FilterDigest != ""
		}) {
			config.Security.Isolation = "svirt_required"
			config.Security.NICPolicy = "effective_nic_policy"
		}
	case NativeNormalizeDiskPolicy:
		if change.DiskPolicy == nil || change.ImageFormat != "" {
			return fmt.Errorf("Native disk policy normalization target is invalid")
		}
		if plan.RequiredDowntime != NativeNormalizationCleanStop ||
			(plan.Validation != NativeNormalizationProviderReadback && plan.Validation != NativeNormalizationVolumeDigest) ||
			seen[NativeEvidenceProviderConfig].Kind == "" || seen[NativeEvidenceHostCapability].Kind == "" ||
			seen[NativeEvidenceStorage].Kind == "" {
			return fmt.Errorf("Native disk policy normalization evidence is incomplete")
		}
		for _, evidence := range change.Evidence {
			switch evidence.Kind {
			case NativeEvidenceProviderConfig:
				if evidence.Digest != plan.BaseProviderDigest || evidence.Subject != "server" {
					return fmt.Errorf("Native disk policy Provider evidence differs")
				}
			case NativeEvidenceHostCapability:
				if evidence.Digest != plan.HostCapabilityDigest || evidence.Subject != "host" {
					return fmt.Errorf("Native disk policy Host evidence differs")
				}
			case NativeEvidenceStorage:
				// The Store binds this opaque StorageLocation identity to the
				// exact current Volume and qualification digest at every gate.
			default:
				return fmt.Errorf("Native disk policy evidence is unsupported")
			}
		}
		index := slices.IndexFunc(config.Disks, func(disk NativeDiskAttachment) bool {
			return disk.VolumeID == change.Subject
		})
		if index < 0 || config.Disks[index].Role != "system" && config.Disks[index].Role != "data" ||
			config.Disks[index].Management.Level == NativeManagementPreservedOnly {
			return fmt.Errorf("Native disk policy is not safely normalizable")
		}
		policy := *change.DiskPolicy
		if policy.Validate() != nil ||
			config.Disks[index].Cache == policy.Cache && config.Disks[index].IO == policy.IO &&
				config.Disks[index].Discard == policy.Discard {
			return fmt.Errorf("Native disk policy normalization is empty")
		}
		config.Disks[index].Cache, config.Disks[index].IO, config.Disks[index].Discard =
			policy.Cache, policy.IO, policy.Discard
	case NativeNormalizeImageFormat:
		if change.DiskPolicy != nil || change.ImageFormat != "qcow2" && change.ImageFormat != "raw" ||
			plan.RequiredDowntime != NativeNormalizationCleanStop ||
			plan.Validation != NativeNormalizationVolumeDigest ||
			seen[NativeEvidenceProviderConfig].Kind == "" || seen[NativeEvidenceHostCapability].Kind == "" ||
			seen[NativeEvidenceStorage].Kind == "" || seen[NativeEvidenceVolume].Kind == "" {
			return fmt.Errorf("Native image format normalization evidence is incomplete")
		}
		volumeIndex := slices.IndexFunc(plan.Volumes, func(volume NativeNormalizationVolume) bool {
			return volume.VolumeID == change.Subject
		})
		diskIndex := slices.IndexFunc(config.Disks, func(disk NativeDiskAttachment) bool {
			return disk.VolumeID == change.Subject
		})
		if volumeIndex < 0 || diskIndex < 0 || config.Disks[diskIndex].Role != "system" && config.Disks[diskIndex].Role != "data" ||
			config.Disks[diskIndex].Format != plan.Volumes[volumeIndex].SourceFormat ||
			change.ImageFormat != plan.Volumes[volumeIndex].TargetFormat {
			return fmt.Errorf("Native image format normalization target differs")
		}
		for _, evidence := range change.Evidence {
			switch evidence.Kind {
			case NativeEvidenceProviderConfig:
				if evidence.Subject != "server" || evidence.Digest != plan.BaseProviderDigest {
					return fmt.Errorf("Native image format Provider evidence differs")
				}
			case NativeEvidenceHostCapability:
				if evidence.Subject != "host" || evidence.Digest != plan.HostCapabilityDigest {
					return fmt.Errorf("Native image format Host evidence differs")
				}
			case NativeEvidenceStorage:
				if evidence.Subject != string(plan.Volumes[volumeIndex].LocationID) {
					return fmt.Errorf("Native image format Storage evidence differs")
				}
			case NativeEvidenceVolume:
				if evidence.Subject != change.Subject || evidence.Digest != plan.Volumes[volumeIndex].ManifestDigest {
					return fmt.Errorf("Native image format Volume evidence differs")
				}
			default:
				return fmt.Errorf("Native image format evidence is unsupported")
			}
		}
		config.Disks[diskIndex].Format = change.ImageFormat
	default:
		return fmt.Errorf("Native normalization converter is unsupported")
	}
	return nil
}

// CanNormalizeStableTarget allows detaching a VF bridge policy only during
// irreversible takeover, after its replacement has been prepared.
func (nic NativeNICAttachment) CanNormalizeStableTarget(mode NativeNormalizationMode) bool {
	if nic.NICID == "" || !ValidNativeNICModel(nic.Model) || nic.Bridge == "" || nic.Target == "" ||
		nic.Target == NativeNICTarget(nic.NICID) || nic.FilterDigest != "" || nic.VirtFusionPolicyDigest != "" && mode != NativeNormalizationTakeover ||
		!ValidNativeNICTarget(nic.Target) ||
		(nic.Management.Level != NativeManagementCanonical &&
			nic.Management != (NativeManagement{Level: NativeManagementCompatible, Reason: "existing_nic_policy"})) {
		return false
	}
	return true
}

func nativeConfigsEqual(left, right NativeConfig) bool {
	leftRaw, leftErr := json.Marshal(left)
	rightRaw, rightErr := json.Marshal(right)
	return leftErr == nil && rightErr == nil && string(leftRaw) == string(rightRaw)
}
