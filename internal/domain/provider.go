package domain

import (
	"errors"
	"time"
)

// ErrVirtFusionNativeFilters marks a VF policy that the operation cannot preserve.
var ErrVirtFusionNativeFilters = errors.New("The operation cannot preserve this VirtFusion network policy.")

// ErrVirtFusionRulesUnavailable marks a VF policy whose persisted or effective rules cannot be verified.
var ErrVirtFusionRulesUnavailable = errors.New("The effective VirtFusion network policy could not be verified.")

// VirtFusionImportVersionError reports the detected hypervisor version when it
// cannot be used for adoption. The major version occupies the millions place
// of the release number in the hypervisor configuration.
type VirtFusionImportVersionError uint32

func (version VirtFusionImportVersionError) Error() string {
	switch {
	case version == 0:
		return "VirtFusion version could not be detected. Adoption requires VirtFusion 8.x."
	case version < 8_000_000:
		return "VirtFusion version is too old to adopt. Upgrade the hypervisor to VirtFusion 8.x."
	default:
		return "VirtFusion version is unsupported. Adoption requires VirtFusion 8.x."
	}
}

// Code identifies the compatibility decision independently of the error text.
func (version VirtFusionImportVersionError) Code() string {
	switch {
	case version == 0:
		return "virtfusion_version_unknown"
	case version < 8_000_000:
		return "virtfusion_version_too_old"
	default:
		return "virtfusion_version_unsupported"
	}
}

// CheckVirtFusionImportVersion accepts the detected version of a VF 8 hypervisor.
func CheckVirtFusionImportVersion(version uint32) error {
	if version < 8_000_000 || version >= 9_000_000 {
		return VirtFusionImportVersionError(version)
	}
	return nil
}

// VirtFusionImportErrorCode identifies expected rejections before ownership changes.
func VirtFusionImportErrorCode(err error) string {
	if version, ok := errors.AsType[VirtFusionImportVersionError](err); ok {
		return version.Code()
	}
	switch {
	case errors.Is(err, ErrVirtFusionNativeFilters):
		return "virtfusion_native_filters"
	case errors.Is(err, ErrVirtFusionRulesUnavailable):
		return "virtfusion_rules_unavailable"
	default:
		return ""
	}
}

// ProviderID is the stable platform identity of a Provider.
type ProviderID string

// ProviderKind identifies the Provider control implementation.
type ProviderKind string

const (
	ProviderKindPVE        ProviderKind = "pve"
	ProviderKindNativeQEMU ProviderKind = "native_qemu"
)

// ProviderProfile fixes who owns configuration for one Provider. Native QEMU
// and VirtFusion share the same Node Driver, but only VirtFusion makes the
// external configuration authority restorable after takeover.
type ProviderProfile string

const (
	ProviderProfilePVE        ProviderProfile = "pve"
	ProviderProfileNativeQEMU ProviderProfile = "native_qemu"
	ProviderProfileVirtFusion ProviderProfile = "virtfusion"
)

// ProviderKind returns the shared control implementation for this profile.
func (profile ProviderProfile) ProviderKind() ProviderKind {
	return profile.NodeProfile().ProviderKind()
}

// NodeProfile returns the privileged Driver surface required by this profile.
func (profile ProviderProfile) NodeProfile() NodeProfile {
	switch profile {
	case ProviderProfilePVE:
		return NodeProfilePVE
	case ProviderProfileNativeQEMU, ProviderProfileVirtFusion:
		return NodeProfileNativeQEMU
	default:
		return ""
	}
}

// ProviderState is the administrative lifecycle of a Provider.
type ProviderState string

const (
	ProviderStateActive   ProviderState = "active"
	ProviderStateDisabled ProviderState = "disabled"
	ProviderStateDraining ProviderState = "draining"
	ProviderStateRemoved  ProviderState = "removed"
	ProviderStateConflict ProviderState = "conflict"
)

// Provider is one PVE control domain or native QEMU compute pool.
type Provider struct {
	ID           ProviderID      `json:"id"`
	Kind         ProviderKind    `json:"kind"`
	Profile      ProviderProfile `json:"profile"`
	Name         string          `json:"name"`
	State        ProviderState   `json:"state"`
	Capabilities CapabilitySet   `json:"capabilities"`
	CreatedAt    time.Time       `json:"created_at"`
	UpdatedAt    time.Time       `json:"updated_at"`
	LastSyncedAt *time.Time      `json:"last_synced_at,omitempty"`
}
