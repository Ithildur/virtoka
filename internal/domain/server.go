package domain

import (
	"encoding/hex"
	"fmt"
	"strings"
	"time"
)

// ServerID identifies a service independently of its backend placement.
type ServerID string

// ServerKind identifies the Provider-specific Server family without exposing its backend locator.
type ServerKind string

const (
	ServerKindPVEQEMU    ServerKind = "pve_qemu"
	ServerKindPVELXC     ServerKind = "pve_lxc"
	ServerKindNativeQEMU ServerKind = "native_qemu"
)

// ProviderKind returns the only Provider kind that can own this Server kind.
func (kind ServerKind) ProviderKind() ProviderKind {
	switch kind {
	case ServerKindPVEQEMU, ServerKindPVELXC:
		return ProviderKindPVE
	case ServerKindNativeQEMU:
		return ProviderKindNativeQEMU
	default:
		return ""
	}
}

// ServerLifecycle describes creation and deletion, independently of power and administrative state.
type ServerLifecycle string

const (
	ServerLifecycleProvisioning ServerLifecycle = "provisioning"
	ServerLifecycleActive       ServerLifecycle = "active"
	ServerLifecycleDestroying   ServerLifecycle = "destroying"
	ServerLifecycleError        ServerLifecycle = "error"
	ServerLifecycleDeleted      ServerLifecycle = "deleted"
)

// AdministrativeState describes platform controls without changing observed power.
type AdministrativeState string

const (
	AdministrativeStateEnabled AdministrativeState = "enabled"
	AdministrativeStateHeld    AdministrativeState = "held"
)

// PowerState is the last state observed from the Provider.
type PowerState string

const (
	PowerStateRunning PowerState = "running"
	PowerStateStopped PowerState = "stopped"
	PowerStatePaused  PowerState = "paused"
	PowerStateUnknown PowerState = "unknown"
)

// ServerCreatedAtSource records who established the commercial workload
// creation time. It does not describe when the platform row was inserted;
// adoption time remains available from its Operation and Audit records.
type ServerCreatedAtSource string

const (
	ServerCreatedAtPlatform               ServerCreatedAtSource = "platform"
	ServerCreatedAtAdministratorConfirmed ServerCreatedAtSource = "administrator_confirmed"
	ServerCreatedAtTrustedImport          ServerCreatedAtSource = "trusted_import"
)

// Server is the Provider-neutral platform resource. Ownership, entitlement and backend location are separate records.
type Server struct {
	ID                  ServerID              `json:"id"`
	Number              int64                 `json:"number"`
	AvailabilityZoneID  AvailabilityZoneID    `json:"availability_zone_id"`
	Name                string                `json:"name"`
	Kind                ServerKind            `json:"kind"`
	Lifecycle           ServerLifecycle       `json:"lifecycle"`
	AdministrativeState AdministrativeState   `json:"administrative_state"`
	Suspended           bool                  `json:"suspended"`
	DestructiveLock     bool                  `json:"destructive_lock"`
	CreatedAtSource     ServerCreatedAtSource `json:"created_at_source"`
	CreatedAt           time.Time             `json:"created_at"`
	UpdatedAt           time.Time             `json:"updated_at"`
	DeletedAt           *time.Time            `json:"deleted_at,omitempty"`
	TombstoneReason     string                `json:"tombstone_reason,omitempty"`
}

// ServerSummary is the backend-neutral list projection. Backend references are
// deliberately absent and remain confined to authorized technical detail.
type ServerSummary struct {
	InstallationPending  bool                  `json:"installation_pending"`
	Server               Server                `json:"server"`
	OwnerID              UserID                `json:"owner_id"`
	OwnerName            string                `json:"owner_name"`
	PlanRevisionID       PlanRevisionID        `json:"plan_revision_id"`
	ProviderID           ProviderID            `json:"provider_id,omitempty"`
	ProviderName         string                `json:"provider_name,omitempty"`
	ProviderProfile      ProviderProfile       `json:"provider_profile,omitempty"`
	HostID               HostID                `json:"host_id,omitzero"`
	HostName             string                `json:"host_name,omitempty"`
	AvailabilityZoneName string                `json:"availability_zone_name"`
	Power                PowerState            `json:"power_state"`
	Stale                bool                  `json:"stale"`
	PrimaryIP            string                `json:"primary_ip,omitempty"`
	Metrics              *MetricValues         `json:"metrics,omitzero"`
	MetricsAt            *time.Time            `json:"metrics_at,omitempty"`
	Access               []ServerSummaryAccess `json:"access,omitempty"`
	Allocation           *ServerAllocation     `json:"allocation,omitempty"`
	Traffic              *ServerTraffic        `json:"traffic,omitempty"`
}

// ServerAllocation reports allocated resources, independently of runtime usage.
// Missing fields mean unknown. Bandwidth is the aggregate configured NIC rate;
// zero in either direction means at least one NIC has no limit in that direction.
type ServerAllocation struct {
	VCPUs       *uint32          `json:"vcpus,omitempty"`
	MemoryBytes *Bytes           `json:"memory_bytes,omitempty"`
	DiskBytes   *Bytes           `json:"disk_bytes,omitempty"`
	Bandwidth   *ServerBandwidth `json:"bandwidth,omitempty"`
}

// ServerBandwidth retains independent guest ingress and egress limits in bits/s.
type ServerBandwidth struct {
	IngressBPS Bytes `json:"ingress_bps"`
	EgressBPS  Bytes `json:"egress_bps"`
}

// ServerTraffic is the current cycle's ledger usage for management lists.
type ServerTraffic struct {
	EndsAt        time.Time `json:"ends_at"`
	CountedBytes  Bytes     `json:"counted_bytes"`
	IncludedBytes Bytes     `json:"included_bytes"`
}

// ServerCredential identifies the current platform-generated guest login.
// It is not the guest's current password after an in-guest password change.
type ServerCredential struct {
	SourceOperationID OperationID            `json:"source_operation_id"`
	ServerID          ServerID               `json:"server_id"`
	OwnerID           UserID                 `json:"-"`
	Purpose           OperationSecretPurpose `json:"purpose"`
	BindingGeneration uint64                 `json:"binding_generation"`
	Username          string                 `json:"username"`
	CreatedAt         time.Time              `json:"created_at"`
	AppliedAt         time.Time              `json:"applied_at"`
}

// ServerSummaryAccess explains why the current user can see a list item.
// Ownership and delegation stay distinct because delegation never changes
// usage attribution or the Server Owner.
type ServerSummaryAccess struct {
	Kind         string   `json:"kind"`
	GroupID      GroupID  `json:"group_id,omitempty"`
	GroupName    string   `json:"group_name,omitempty"`
	MembershipID string   `json:"membership_id,omitempty"`
	DelegationID string   `json:"delegation_id,omitempty"`
	Actions      []Action `json:"actions,omitempty"`
}

// ObservedServer is the latest Provider observation and never replaces Server lifecycle or administrative state.
type ObservedServer struct {
	ServerID          ServerID   `json:"server_id"`
	BindingGeneration uint64     `json:"binding_generation"`
	Power             PowerState `json:"power"`
	Stale             bool       `json:"stale"`
	ProviderRevision  string     `json:"provider_revision,omitempty"`
	ObservedAt        time.Time  `json:"observed_at"`
}

// PVEGuestType is the PVE backend namespace of a bound Server.
type PVEGuestType string

const (
	PVEGuestTypeQEMU PVEGuestType = "qemu"
	PVEGuestTypeLXC  PVEGuestType = "lxc"
)

// PVEBindingRef locates a Server in one PVE Provider.
type PVEBindingRef struct {
	GuestType PVEGuestType `json:"guest_type"`
	VMID      uint32       `json:"vmid"`
}

// NativeBindingRef locates a Server by libvirt domain UUID.
type NativeBindingRef struct {
	DomainUUID string `json:"domain_uuid"`
}

// Validate checks the Native backend locator independently of its platform binding.
func (ref NativeBindingRef) Validate() error {
	if !validUUID(ref.DomainUUID) {
		return fmt.Errorf("native domain UUID is invalid")
	}
	return nil
}

// ServerBinding is one immutable backend incarnation interval.
// Exactly one of PVE and Native is set, according to the owning Provider kind.
type ServerBinding struct {
	ID            string            `json:"id"`
	ServerID      ServerID          `json:"server_id"`
	ProviderID    ProviderID        `json:"provider_id"`
	HostID        HostID            `json:"host_id"`
	Generation    uint64            `json:"generation"`
	IncarnationID string            `json:"incarnation_id"`
	PVE           *PVEBindingRef    `json:"pve,omitzero"`
	Native        *NativeBindingRef `json:"native,omitzero"`
	BoundAt       time.Time         `json:"bound_at"`
	UnboundAt     *time.Time        `json:"unbound_at,omitempty"`
}

// Current reports whether this binding interval is still open.
func (binding ServerBinding) Current() bool {
	return binding.UnboundAt == nil
}

// ValidateFor checks the binding shape and its relationship to a Server kind.
func (binding ServerBinding) ValidateFor(kind ServerKind) error {
	if binding.ID == "" || binding.ServerID == "" || binding.ProviderID == "" {
		return fmt.Errorf("binding platform identities are required")
	}
	if binding.HostID <= 0 {
		return fmt.Errorf("binding host id must be positive")
	}
	if binding.Generation == 0 {
		return fmt.Errorf("binding generation must be positive")
	}
	if binding.IncarnationID == "" {
		return fmt.Errorf("binding incarnation id is required")
	}
	if binding.BoundAt.IsZero() {
		return fmt.Errorf("binding start time is required")
	}
	if binding.UnboundAt != nil && binding.UnboundAt.Before(binding.BoundAt) {
		return fmt.Errorf("binding end time must not precede its start")
	}

	switch {
	case binding.PVE != nil && binding.Native == nil:
		if kind.ProviderKind() != ProviderKindPVE {
			return fmt.Errorf("PVE binding does not match server kind %q", kind)
		}
		if binding.PVE.VMID < 100 || binding.PVE.VMID > 999999999 {
			return fmt.Errorf("PVE VMID must be between 100 and 999999999")
		}
		if kind == ServerKindPVEQEMU && binding.PVE.GuestType != PVEGuestTypeQEMU ||
			kind == ServerKindPVELXC && binding.PVE.GuestType != PVEGuestTypeLXC {
			return fmt.Errorf("PVE guest type does not match server kind %q", kind)
		}
	case binding.PVE == nil && binding.Native != nil:
		if kind != ServerKindNativeQEMU {
			return fmt.Errorf("native binding does not match server kind %q", kind)
		}
		return binding.Native.Validate()
	default:
		return fmt.Errorf("binding must contain exactly one backend reference")
	}
	return nil
}

func validUUID(value string) bool {
	if len(value) != 36 || value[8] != '-' || value[13] != '-' || value[18] != '-' || value[23] != '-' {
		return false
	}
	raw := strings.ReplaceAll(value, "-", "")
	if len(raw) != 32 {
		return false
	}
	_, err := hex.DecodeString(raw)
	return err == nil
}
