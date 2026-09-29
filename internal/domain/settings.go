package domain

import (
	"encoding/json"
	"fmt"
	"time"
)

// SystemSetting is one online-mutable business policy with optimistic
// revision control. Startup configuration never appears in this model.
type SystemSetting struct {
	Key       string          `json:"key"`
	Value     json.RawMessage `json:"value"`
	Revision  uint64          `json:"revision"`
	UpdatedAt time.Time       `json:"updated_at"`
	UpdatedBy string          `json:"updated_by"`
}

// HostKSMPolicy is the effective Host policy plus its optional local override.
// A nil override follows the current global ksm_enabled setting.
type HostKSMPolicy struct {
	Enabled        bool   `json:"enabled"`
	Override       *bool  `json:"override" jsonschema:"nullable"`
	Revision       uint64 `json:"revision"`
	SourceRevision uint64 `json:"source_revision"`
}

// Validate rejects incomplete persisted KSM policy facts.
func (policy HostKSMPolicy) Validate() error {
	if policy.Revision == 0 || policy.SourceRevision == 0 ||
		policy.Override != nil && policy.Enabled != *policy.Override {
		return fmt.Errorf("Host KSM policy is invalid")
	}
	return nil
}

// QEMUDefaults contains provider-independent choices applied when a new QEMU
// delivery profile is started. A Provider adapter translates the same model
// to PVE or libvirt; published profiles retain the resolved exact values.
type QEMUDefaults struct {
	CPUType       string         `json:"cpu_type"`
	MachineFamily string         `json:"machine_family" jsonschema:"enum=q35,enum=i440fx,enum=virt"`
	OnBoot        bool           `json:"on_boot"`
	GuestAgent    bool           `json:"guest_agent"`
	Balloon       bool           `json:"balloon"`
	SystemDisk    QEMUDiskPolicy `json:"system_disk"`
	NetworkQueues uint16         `json:"network_queues"`
}

// LXCVirtualizationDefaults contains LXC creation behavior supported by PVE.
type LXCVirtualizationDefaults struct {
	OnBoot bool `json:"on_boot"`
}

// VirtualizationDefaults is the global creation policy. Host overrides are
// merged into it before a delivery draft is resolved.
type VirtualizationDefaults struct {
	SchemaVersion uint32                    `json:"schema_version"`
	QEMU          QEMUDefaults              `json:"qemu"`
	LXC           LXCVirtualizationDefaults `json:"lxc"`
}

// Validate checks provider-independent syntax. Host capabilities and storage
// qualification are enforced when defaults are resolved for a delivery draft.
func (defaults VirtualizationDefaults) Validate() error {
	if defaults.SchemaVersion != 2 ||
		!ValidCPUType(defaults.QEMU.CPUType) ||
		!ValidQEMUMachineFamily(defaults.QEMU.MachineFamily) ||
		defaults.QEMU.SystemDisk.Validate() != nil ||
		!ValidQEMUQueues(defaults.QEMU.NetworkQueues) {
		return fmt.Errorf("virtualization defaults are invalid")
	}
	return nil
}

// HostQEMUDiskOverrides contains the independently inheritable system-disk
// fields for one Host.
type HostQEMUDiskOverrides struct {
	Bus      *string `json:"bus,omitzero" jsonschema:"enum=virtio,enum=scsi,enum=sata"`
	Cache    *string `json:"cache,omitzero" jsonschema:"enum=none,enum=writeback,enum=writethrough,enum=directsync,enum=unsafe"`
	IO       *string `json:"io,omitzero" jsonschema:"enum=threads,enum=native,enum=io_uring"`
	Discard  *bool   `json:"discard,omitzero"`
	SSD      *bool   `json:"ssd,omitzero"`
	IOThread *bool   `json:"io_thread,omitzero"`
}

// HostQEMUOverrides contains the independently inheritable QEMU defaults.
type HostQEMUOverrides struct {
	CPUType       *string               `json:"cpu_type,omitzero"`
	MachineFamily *string               `json:"machine_family,omitzero" jsonschema:"enum=q35,enum=i440fx,enum=virt"`
	OnBoot        *bool                 `json:"on_boot,omitzero"`
	GuestAgent    *bool                 `json:"guest_agent,omitzero"`
	Balloon       *bool                 `json:"balloon,omitzero"`
	SystemDisk    HostQEMUDiskOverrides `json:"system_disk"`
	NetworkQueues *uint16               `json:"network_queues,omitzero"`
}

// HostVirtualizationOverrides stores only Host-owned values. Nil fields follow
// the corresponding value in the current global virtualization defaults.
type HostVirtualizationOverrides struct {
	SchemaVersion uint32            `json:"schema_version"`
	QEMU          HostQEMUOverrides `json:"qemu"`
	LXC           struct {
		OnBoot *bool `json:"on_boot,omitzero"`
	} `json:"lxc"`
}

// Validate rejects malformed override documents before they are persisted.
// Cross-field and Host-capability validation is performed on the resolved
// effective defaults.
func (overrides HostVirtualizationOverrides) Validate() error {
	if overrides.SchemaVersion != 1 {
		return fmt.Errorf("Host virtualization overrides are invalid")
	}
	if overrides.QEMU.CPUType != nil && !ValidCPUType(*overrides.QEMU.CPUType) ||
		overrides.QEMU.MachineFamily != nil && !ValidQEMUMachineFamily(*overrides.QEMU.MachineFamily) ||
		overrides.QEMU.NetworkQueues != nil && !ValidQEMUQueues(*overrides.QEMU.NetworkQueues) {
		return fmt.Errorf("Host virtualization overrides are invalid")
	}
	return nil
}

// Resolve overlays explicit Host values onto the current global defaults.
func (overrides HostVirtualizationOverrides) Resolve(defaults VirtualizationDefaults) VirtualizationDefaults {
	if overrides.QEMU.CPUType != nil {
		defaults.QEMU.CPUType = *overrides.QEMU.CPUType
	}
	if overrides.QEMU.MachineFamily != nil {
		defaults.QEMU.MachineFamily = *overrides.QEMU.MachineFamily
	}
	if overrides.QEMU.OnBoot != nil {
		defaults.QEMU.OnBoot = *overrides.QEMU.OnBoot
	}
	if overrides.QEMU.GuestAgent != nil {
		defaults.QEMU.GuestAgent = *overrides.QEMU.GuestAgent
	}
	if overrides.QEMU.Balloon != nil {
		defaults.QEMU.Balloon = *overrides.QEMU.Balloon
	}
	if overrides.QEMU.SystemDisk.Bus != nil {
		defaults.QEMU.SystemDisk.Bus = *overrides.QEMU.SystemDisk.Bus
	}
	if overrides.QEMU.SystemDisk.Cache != nil {
		defaults.QEMU.SystemDisk.Cache = *overrides.QEMU.SystemDisk.Cache
	}
	if overrides.QEMU.SystemDisk.IO != nil {
		defaults.QEMU.SystemDisk.IO = *overrides.QEMU.SystemDisk.IO
	}
	if overrides.QEMU.SystemDisk.Discard != nil {
		defaults.QEMU.SystemDisk.Discard = *overrides.QEMU.SystemDisk.Discard
	}
	if overrides.QEMU.SystemDisk.SSD != nil {
		defaults.QEMU.SystemDisk.SSD = *overrides.QEMU.SystemDisk.SSD
	}
	if overrides.QEMU.SystemDisk.IOThread != nil {
		defaults.QEMU.SystemDisk.IOThread = *overrides.QEMU.SystemDisk.IOThread
	}
	if overrides.QEMU.NetworkQueues != nil {
		defaults.QEMU.NetworkQueues = *overrides.QEMU.NetworkQueues
	}
	if overrides.LXC.OnBoot != nil {
		defaults.LXC.OnBoot = *overrides.LXC.OnBoot
	}
	return defaults
}

// VirtualizationOverridesFor returns the minimal explicit difference from the
// supplied global defaults.
func VirtualizationOverridesFor(defaults, effective VirtualizationDefaults) HostVirtualizationOverrides {
	overrides := HostVirtualizationOverrides{SchemaVersion: 1}
	if effective.QEMU.CPUType != defaults.QEMU.CPUType {
		overrides.QEMU.CPUType = new(effective.QEMU.CPUType)
	}
	if effective.QEMU.MachineFamily != defaults.QEMU.MachineFamily {
		overrides.QEMU.MachineFamily = new(effective.QEMU.MachineFamily)
	}
	if effective.QEMU.OnBoot != defaults.QEMU.OnBoot {
		overrides.QEMU.OnBoot = new(effective.QEMU.OnBoot)
	}
	if effective.QEMU.GuestAgent != defaults.QEMU.GuestAgent {
		overrides.QEMU.GuestAgent = new(effective.QEMU.GuestAgent)
	}
	if effective.QEMU.Balloon != defaults.QEMU.Balloon {
		overrides.QEMU.Balloon = new(effective.QEMU.Balloon)
	}
	if effective.QEMU.SystemDisk.Bus != defaults.QEMU.SystemDisk.Bus {
		overrides.QEMU.SystemDisk.Bus = new(effective.QEMU.SystemDisk.Bus)
	}
	if effective.QEMU.SystemDisk.Cache != defaults.QEMU.SystemDisk.Cache {
		overrides.QEMU.SystemDisk.Cache = new(effective.QEMU.SystemDisk.Cache)
	}
	if effective.QEMU.SystemDisk.IO != defaults.QEMU.SystemDisk.IO {
		overrides.QEMU.SystemDisk.IO = new(effective.QEMU.SystemDisk.IO)
	}
	if effective.QEMU.SystemDisk.Discard != defaults.QEMU.SystemDisk.Discard {
		overrides.QEMU.SystemDisk.Discard = new(effective.QEMU.SystemDisk.Discard)
	}
	if effective.QEMU.SystemDisk.SSD != defaults.QEMU.SystemDisk.SSD {
		overrides.QEMU.SystemDisk.SSD = new(effective.QEMU.SystemDisk.SSD)
	}
	if effective.QEMU.SystemDisk.IOThread != defaults.QEMU.SystemDisk.IOThread {
		overrides.QEMU.SystemDisk.IOThread = new(effective.QEMU.SystemDisk.IOThread)
	}
	if effective.QEMU.NetworkQueues != defaults.QEMU.NetworkQueues {
		overrides.QEMU.NetworkQueues = new(effective.QEMU.NetworkQueues)
	}
	if effective.LXC.OnBoot != defaults.LXC.OnBoot {
		overrides.LXC.OnBoot = new(effective.LXC.OnBoot)
	}
	return overrides
}

// PlatformStatus exposes only non-secret process readiness facts.
type PlatformStatus struct {
	Mode                 string         `json:"mode"`
	InstanceID           string         `json:"instance_id"`
	ControllerEpoch      uint64         `json:"controller_epoch"`
	RestoreEpoch         uint64         `json:"restore_epoch"`
	TakeoverRequired     bool           `json:"takeover_required"`
	CredentialKeyVersion uint32         `json:"credential_key_version"`
	ReleaseVersion       string         `json:"release_version"`
	ReleaseDigest        string         `json:"release_digest"`
	Database             DatabaseStatus `json:"database"`
	UpdatedAt            time.Time      `json:"updated_at"`
}

// DatabaseStatus exposes PostgreSQL and TimescaleDB operational facts without
// leaking connection details or credentials.
type DatabaseStatus struct {
	Engine               string `json:"engine"`
	Version              string `json:"version"`
	TimescaleVersion     string `json:"timescale_version"`
	SchemaVersion        int64  `json:"schema_version"`
	SizeBytes            Bytes  `json:"size_bytes"`
	Hypertables          uint32 `json:"hypertables"`
	ContinuousAggregates uint32 `json:"continuous_aggregates"`
	PolicyJobs           uint32 `json:"policy_jobs"`
	FailedJobs           uint32 `json:"failed_jobs"`
	OverdueJobs          uint32 `json:"overdue_jobs"`
	PolicyJobLagSeconds  uint64 `json:"policy_job_lag_seconds"`
	RetentionLagSeconds  uint64 `json:"retention_lag_seconds"`
	ActiveConnections    uint32 `json:"active_connections"`
	MaxConnections       uint32 `json:"max_connections"`
	State                string `json:"state"`
}
