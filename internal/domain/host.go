package domain

import (
	"fmt"
	"math"
	"time"
)

// HostID is the database-assigned platform identity of a compute Host.
type HostID int64

// ControllerLease is the non-secret Manager fact for one Node-held runtime
// lease. The bearer token exists only in the Manager process memory.
type ControllerLease struct {
	HostID          HostID    `json:"host_id"`
	InstallationID  string    `json:"installation_id"`
	PanelInstanceID string    `json:"panel_instance_id"`
	ControllerEpoch uint64    `json:"controller_epoch"`
	LeaseID         string    `json:"lease_id"`
	IssuedAt        time.Time `json:"issued_at"`
	ExpiresAt       time.Time `json:"expires_at"`
	LastVerifiedAt  time.Time `json:"last_verified_at"`
}

// NodeProfile fixes the privileged Driver surface installed on a Host.
type NodeProfile string

const (
	NodeProfilePVE        NodeProfile = "pve"
	NodeProfileNativeQEMU NodeProfile = "native_qemu"
)

// ProviderKind returns the only Provider kind this profile can control.
func (profile NodeProfile) ProviderKind() ProviderKind {
	switch profile {
	case NodeProfilePVE:
		return ProviderKindPVE
	case NodeProfileNativeQEMU:
		return ProviderKindNativeQEMU
	default:
		return ""
	}
}

// HostLifecycle describes enrollment and removal of a Host.
type HostLifecycle string

const (
	HostLifecyclePending  HostLifecycle = "pending"
	HostLifecycleEnrolled HostLifecycle = "enrolled"
	HostLifecycleRemoved  HostLifecycle = "removed"
)

// HostKeyState makes first trust and later address/key changes explicit.
type HostKeyState string

const (
	HostKeyUnprobed            HostKeyState = "unprobed"
	HostKeyPendingConfirmation HostKeyState = "pending_confirmation"
	HostKeyConfirmed           HostKeyState = "confirmed"
	HostKeyChangePending       HostKeyState = "change_pending"
)

// SSHAddress is a structured SSH endpoint without command or URL semantics.
type SSHAddress struct {
	Host string `json:"host"`
	Port uint16 `json:"port"`
}

// ValidGuestTimezone reports whether a value names an explicit IANA timezone.
func ValidGuestTimezone(zone string) bool {
	if zone == "" || zone == "Local" || len(zone) > 64 {
		return false
	}
	_, err := time.LoadLocation(zone)
	return err == nil
}

// Host is one enrolled or pending compute node.
type Host struct {
	ID                   HostID             `json:"id"`
	ProviderID           ProviderID         `json:"provider_id"`
	AvailabilityZoneID   AvailabilityZoneID `json:"availability_zone_id"`
	AvailabilityZoneName string             `json:"availability_zone_name"`
	Name                 string             `json:"name"`
	GuestTimezone        string             `json:"guest_timezone"`
	SSHAddress           string             `json:"ssh_address"`
	SSHPort              uint16             `json:"ssh_port"`
	DataPlaneAddress     string             `json:"-"`
	SSHHostKey           string             `json:"-"`
	HostKeyFingerprint   string             `json:"host_key_fingerprint"`
	HostKeyState         HostKeyState       `json:"host_key_state"`
	PendingSSHAddress    *SSHAddress        `json:"pending_ssh_address,omitzero"`
	PendingFingerprint   string             `json:"pending_host_key_fingerprint,omitempty"`
	InstallationID       string             `json:"installation_id,omitempty"`
	OperatingSystem      string             `json:"operating_system,omitempty"`
	Architecture         string             `json:"architecture,omitempty"`
	PVEClusterIdentity   string             `json:"-"`
	PVENodeName          string             `json:"-"`
	Profile              NodeProfile        `json:"profile"`
	ProviderProfile      ProviderProfile    `json:"provider_profile"`
	Lifecycle            HostLifecycle      `json:"lifecycle"`
	Enabled              bool               `json:"enabled"`
	Maintenance          bool               `json:"maintenance"`
	// Connected is an ephemeral delivery fact populated from the live Node
	// control registry. It is never persisted as Host configuration.
	Connected              bool               `json:"connected"`
	KSM                    HostKSMPolicy      `json:"ksm"`
	CapacityLimits         HostCapacityLimits `json:"capacity_limits"`
	CapacityPolicyRevision uint64             `json:"capacity_policy_revision"`
	// VirtualizationDefaults is the effective creation template. Only fields in
	// VirtualizationOverrides stop following their global counterpart.
	VirtualizationDefaults               VirtualizationDefaults      `json:"virtualization_defaults"`
	VirtualizationOverrides              HostVirtualizationOverrides `json:"virtualization_overrides"`
	VirtualizationDefaultsRevision       uint64                      `json:"virtualization_defaults_revision"`
	VirtualizationDefaultsSourceRevision uint64                      `json:"virtualization_defaults_source_revision"`
	// TrafficPolicy is the effective network accounting contract.
	TrafficPolicy               TrafficPolicy              `json:"traffic_policy"`
	TrafficPolicyOverrides      HostTrafficPolicyOverrides `json:"traffic_policy_overrides"`
	TrafficPolicyRevision       uint64                     `json:"traffic_policy_revision"`
	TrafficPolicySourceRevision uint64                     `json:"traffic_policy_source_revision"`
	Version                     string                     `json:"version,omitempty"`
	ReleaseDigest               string                     `json:"release_digest,omitempty"`
	Capabilities                CapabilitySet              `json:"capabilities"`
	RepositorySupport           RepositorySupport          `json:"repository_support"`
	AddressVerifiedAt           *time.Time                 `json:"address_verified_at,omitempty"`
	LastSeenAt                  *time.Time                 `json:"last_seen_at,omitempty"`
	CreatedAt                   time.Time                  `json:"created_at"`
	UpdatedAt                   time.Time                  `json:"updated_at"`
}

// HostIdentityState describes one Manager-to-Host SSH identity.
type HostIdentityState string

const (
	HostIdentityPending  HostIdentityState = "pending"
	HostIdentityActive   HostIdentityState = "active"
	HostIdentityRetiring HostIdentityState = "retiring"
	HostIdentityRevoked  HostIdentityState = "revoked"
)

// HostIdentity stores public identity metadata and encrypted private key material.
type HostIdentity struct {
	ID                   string            `json:"id"`
	HostID               HostID            `json:"host_id"`
	PublicKey            string            `json:"public_key"`
	PrivateKeyCiphertext []byte            `json:"-"`
	CipherVersion        uint32            `json:"cipher_version"`
	Generation           uint32            `json:"generation"`
	KeyVersion           uint32            `json:"key_version"`
	State                HostIdentityState `json:"state"`
	CreatedAt            time.Time         `json:"created_at"`
	ActivatedAt          *time.Time        `json:"activated_at,omitempty"`
	RevokedAt            *time.Time        `json:"revoked_at,omitempty"`
}

// HostControlIdentityState is the revocable mTLS identity lifecycle for the
// Node-initiated gRPC connection. Private keys exist only on the Node.
type HostControlIdentityState string

const (
	HostControlIdentityPending HostControlIdentityState = "pending"
	HostControlIdentityActive  HostControlIdentityState = "active"
	HostControlIdentityRevoked HostControlIdentityState = "revoked"
)

type HostControlIdentity struct {
	ID             string                   `json:"id"`
	HostID         HostID                   `json:"host_id"`
	Fingerprint    string                   `json:"fingerprint"`
	KeyFingerprint string                   `json:"key_fingerprint"`
	Serial         string                   `json:"serial"`
	Certificate    []byte                   `json:"-"`
	State          HostControlIdentityState `json:"state"`
	ExpiresAt      time.Time                `json:"expires_at"`
	CreatedAt      time.Time                `json:"created_at"`
	ActivatedAt    *time.Time               `json:"activated_at,omitempty"`
	RevokedAt      *time.Time               `json:"revoked_at,omitempty"`
}

// HostIdentityRotationIntent fixes both public identities for one crash-safe
// key transition. Private material never enters an Operation.
type HostIdentityRotationIntent struct {
	HostID              HostID `json:"host_id"`
	PreviousIdentityID  string `json:"previous_identity_id"`
	CandidateIdentityID string `json:"candidate_identity_id"`
	PreviousPublicKey   string `json:"previous_public_key"`
	CandidatePublicKey  string `json:"candidate_public_key"`
}

// HostCapacityLimits caps the total resources reserved on one Host. A zero
// field leaves that resource uncapped by this policy.
type HostCapacityLimits struct {
	VCPUs        uint32 `json:"vcpus"`
	MemoryBytes  Bytes  `json:"memory_bytes"`
	StorageBytes Bytes  `json:"storage_bytes"`
}

// Validate keeps byte limits representable by PostgreSQL BIGINT.
func (limits HostCapacityLimits) Validate() error {
	if uint64(limits.MemoryBytes) > math.MaxInt64 || uint64(limits.StorageBytes) > math.MaxInt64 {
		return fmt.Errorf("Host capacity limits exceed the supported byte range")
	}
	return nil
}

// HostCapacity is the latest Node-observed physical capacity. Placement limits
// remain Panel-owned Host policy and are evaluated against reservations.
type HostCapacity struct {
	HostID              HostID    `json:"host_id"`
	InstallationID      string    `json:"installation_id"`
	BootID              string    `json:"boot_id"`
	PhysicalVCPUs       uint32    `json:"physical_vcpus"`
	PhysicalMemoryBytes Bytes     `json:"physical_memory_bytes"`
	ZFSARC              *ZFSARC   `json:"zfs_arc,omitzero"`
	SourceRevision      string    `json:"source_revision"`
	ObservedAt          time.Time `json:"observed_at"`
}

// ZFSARC is the current host ARC footprint and effective runtime ceiling.
type ZFSARC struct {
	SizeBytes Bytes `json:"size_bytes"`
	MaxBytes  Bytes `json:"max_bytes"`
}

// HealthState is one independently observed Host control boundary.
type HealthState string

const (
	HealthUnknown        HealthState = "unknown"
	HealthReady          HealthState = "ready"
	HealthUnreachable    HealthState = "unreachable"
	HealthMismatch       HealthState = "mismatch"
	HealthFailed         HealthState = "failed"
	HealthBacklogged     HealthState = "backlogged"
	HealthUnsynchronized HealthState = "unsynchronized"
)

// HostHealth preserves layer-specific failures instead of collapsing them
// into a generic remote-unreachable flag.
type HostHealth struct {
	HostID            HostID                   `json:"host_id"`
	InstallationID    string                   `json:"installation_id"`
	Control           HealthState              `json:"control"`
	Daemon            HealthState              `json:"daemon"`
	Driver            HealthState              `json:"driver"`
	Meter             HealthState              `json:"meter"`
	Clock             HealthState              `json:"clock"`
	ProblemCode       string                   `json:"problem_code,omitempty"`
	ClockOffsetMillis int64                    `json:"clock_offset_millis"`
	FreeStateBytes    Bytes                    `json:"free_state_bytes"`
	MeterBacklogBytes Bytes                    `json:"meter_backlog_bytes"`
	LoadAverage       *LoadAverage             `json:"load_average,omitzero"`
	KSM               HostKSMStatus            `json:"ksm"`
	AppliedHostState  *AppliedHostStateSummary `json:"applied_host_state,omitzero"`
	CheckedAt         time.Time                `json:"checked_at"`
}

// LoadAverage is the current Linux scheduler load over the standard windows.
type LoadAverage struct {
	OneMinute      float64 `json:"one_minute"`
	FiveMinutes    float64 `json:"five_minutes"`
	FifteenMinutes float64 `json:"fifteen_minutes"`
}

// Validate rejects values that cannot come from the Linux load average.
func (average LoadAverage) Validate() error {
	for _, value := range []float64{average.OneMinute, average.FiveMinutes, average.FifteenMinutes} {
		if value < 0 || math.IsNaN(value) || math.IsInf(value, 0) {
			return fmt.Errorf("Host load average is invalid")
		}
	}
	return nil
}

// HostKSMStatus is the observed host service policy and current kernel scan
// state. ksmtuned may pause scanning while its persistent policy remains on.
type HostKSMStatus struct {
	Supported   bool   `json:"supported"`
	Enabled     bool   `json:"enabled"`
	Running     bool   `json:"running"`
	ProblemCode string `json:"problem_code,omitempty"`
}

// Validate rejects contradictory or unbounded observations.
func (status HostKSMStatus) Validate() error {
	if len(status.ProblemCode) > 128 ||
		!status.Supported && (status.Enabled || status.Running) {
		return fmt.Errorf("Host KSM status is invalid")
	}
	return nil
}
