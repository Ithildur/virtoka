package domain

import (
	"net/netip"
	"slices"
	"time"
)

// BackendClassification is the reconciliation result for one Provider object.
type BackendClassification string

const (
	BackendBound     BackendClassification = "bound"
	BackendUnclaimed BackendClassification = "unclaimed"
	BackendConflict  BackendClassification = "conflict"
	BackendMissing   BackendClassification = "missing"
	BackendDrift     BackendClassification = "drift"
)

// BackendDriftKind identifies independently actionable observed differences.
// Multiple kinds may coexist; callers must not collapse them into one guessed
// repair action.
type BackendDriftKind string

const (
	BackendDriftPlacement             BackendDriftKind = "placement"
	BackendDriftCanonicalConfig       BackendDriftKind = "canonical_configuration"
	BackendDriftCompatibleConfig      BackendDriftKind = "compatible_configuration"
	BackendDriftUnknownProviderConfig BackendDriftKind = "unknown_provider_configuration"
	BackendDriftStorageObject         BackendDriftKind = "storage_object"
)

// PVEBackendObservation is a bounded local API fact, not a platform Server.
type PVEBackendObservation struct {
	VMID        uint32       `json:"vmid"`
	Type        PVEGuestType `json:"type"`
	Name        string       `json:"name"`
	Power       PowerState   `json:"power"`
	Suspended   bool         `json:"suspended"`
	Template    bool         `json:"template"`
	CPUs        uint32       `json:"cpus"`
	MemoryBytes Bytes        `json:"memory_bytes"`
	DiskBytes   Bytes        `json:"disk_bytes"`
	// ConfigurationDigest is present only in a periodic full configuration
	// audit. Fast inventory snapshots deliberately omit it.
	ConfigurationDigest string `json:"configuration_digest,omitempty"`
}

// NativeDiskObservation is one libvirt-managed block device. ObjectID is a
// storage-volume identity inside an allowlisted pool, never a host path.
type NativeDiskObservation struct {
	VolumeID        string             `json:"volume_id,omitempty"`
	Device          string             `json:"device"`
	Bus             string             `json:"bus"`
	Serial          string             `json:"serial,omitempty"`
	Address         string             `json:"address,omitempty"`
	SourceKind      string             `json:"source_kind"`
	ObjectID        string             `json:"object_id,omitempty"`
	LocationID      StorageLocationID  `json:"location_id,omitempty"`
	ObjectPath      string             `json:"object_path,omitempty"`
	Format          string             `json:"format,omitempty"`
	DriverFormat    string             `json:"driver_format,omitempty"`
	Cache           string             `json:"cache,omitempty"`
	IO              string             `json:"io,omitempty"`
	Discard         bool               `json:"discard"`
	SSD             bool               `json:"ssd"`
	IOThread        bool               `json:"io_thread"`
	ReadOnly        bool               `json:"read_only"`
	QoS             BlockIOPolicy      `json:"qos"`
	CapacityBytes   Bytes              `json:"capacity_bytes"`
	AllocationBytes Bytes              `json:"allocation_bytes"`
	BackingState    VolumeBackingState `json:"backing_state"`
	BackingChain    []VolumeBacking    `json:"backing_chain,omitempty"`
	Bitmaps         []VolumeBitmap     `json:"bitmaps,omitempty"`
	// ProtectedPermissions reports the read-only kernel mode check performed
	// through the pinned StorageLocation descriptor. Inventory never changes
	// permissions while observing an existing VM.
	ProtectedPermissions bool             `json:"protected_permissions"`
	Management           NativeManagement `json:"management"`
}

// NativeMediaObservation is one read-only ISO attached to a managed slot.
type NativeMediaObservation struct {
	Device               string            `json:"device"`
	Bus                  string            `json:"bus"`
	Address              string            `json:"address,omitempty"`
	SourceKind           string            `json:"source_kind"`
	ObjectID             string            `json:"object_id,omitempty"`
	LocationID           StorageLocationID `json:"location_id,omitempty"`
	ObjectPath           string            `json:"object_path,omitempty"`
	Format               string            `json:"format,omitempty"`
	ProtectedPermissions bool              `json:"protected_permissions"`
	Management           NativeManagement  `json:"management"`
}

// NativeMeterPointState reports whether one observed NIC can establish a
// trustworthy accounting baseline without changing its topology.
type NativeMeterPointState string

const (
	NativeMeterPointReady   NativeMeterPointState = "ready"
	NativeMeterPointPending NativeMeterPointState = "pending"
	NativeMeterPointBlocked NativeMeterPointState = "blocked"
)

// NativeMeterPointObservation is a read-only adoption fact. Pending means the
// topology is supported but the stopped Guest has no live tap to calibrate.
type NativeMeterPointObservation struct {
	State         NativeMeterPointState `json:"state"`
	CalibrationID MeterCalibrationID    `json:"calibration_id,omitempty"`
	Reason        string                `json:"reason,omitempty"`
}

// Valid checks the closed set of commercial metering outcomes exposed by
// Native inventory. Provider errors never cross this boundary as reasons.
func (observation NativeMeterPointObservation) Valid() bool {
	switch observation.State {
	case NativeMeterPointReady:
		return observation.CalibrationID.Valid() && observation.Reason == ""
	case NativeMeterPointPending:
		return observation.CalibrationID.Valid() && observation.Reason == "server_stopped"
	case NativeMeterPointBlocked:
		return observation.CalibrationID == "" &&
			(observation.Reason == "unsupported_topology" || observation.Reason == "meter_point_unavailable")
	default:
		return false
	}
}

// VirtFusionIP is an assigned host address with its guest network settings.
// Address retains the host bits. Filter grants are not assignments.
type VirtFusionIP struct {
	Address    netip.Prefix `json:"address"`
	Gateway    netip.Addr   `json:"gateway,omitzero"`
	Delegation netip.Prefix `json:"delegation,omitzero"`
	RoutedIPv6 []netip.Addr `json:"routed_ipv6,omitempty"`
}

// Equal includes guest IPs behind the same transit address.
func (ip VirtFusionIP) Equal(other VirtFusionIP) bool {
	return ip.Address == other.Address && ip.Gateway == other.Gateway && ip.Delegation == other.Delegation &&
		slices.Equal(ip.RoutedIPv6, other.RoutedIPv6)
}

// NativeNICObservation is one libvirt-managed bridge attachment.
type NativeNICObservation struct {
	NICID                  NICID                       `json:"nic_id,omitempty"`
	DeviceIndex            uint8                       `json:"device_index"`
	SourceKind             string                      `json:"source_kind"`
	MAC                    string                      `json:"mac"`
	Bridge                 string                      `json:"bridge,omitempty"`
	Target                 string                      `json:"target,omitempty"`
	Model                  string                      `json:"model"`
	Address                string                      `json:"address,omitempty"`
	VLANID                 *uint16                     `json:"vlan_id,omitzero"`
	Rate                   NICRatePolicy               `json:"rate"`
	FilterDigest           string                      `json:"filter_digest,omitempty"`
	VirtFusionPolicyDigest string                      `json:"virtfusion_policy_digest,omitempty"`
	VirtFusionIPs          []VirtFusionIP              `json:"virtfusion_ips,omitempty"`
	Meter                  NativeMeterPointObservation `json:"meter"`
	Management             NativeManagement            `json:"management"`
}

// NativeMachineObservation is the exact guest-visible machine ABI read from
// persistent libvirt state. Current/max values remain separate.
type NativeMachineObservation struct {
	Architecture string           `json:"architecture"`
	Machine      string           `json:"machine"`
	Management   NativeManagement `json:"management"`
}

// NativeCPUObservation records explicit CPU ABI fields without resolving an
// omitted libvirt value from today's Host defaults.
type NativeCPUObservation struct {
	Mode       string                        `json:"mode,omitempty"`
	Model      string                        `json:"model,omitempty"`
	Features   []NativeCPUFeatureObservation `json:"features,omitempty"`
	Topology   NativeCPUTopologyObservation  `json:"topology"`
	Management NativeManagement              `json:"management"`
}

type NativeCPUFeatureObservation struct {
	Name   string `json:"name"`
	Policy string `json:"policy,omitempty"`
}

type NativeCPUTopologyObservation struct {
	Sockets  uint32 `json:"sockets,omitzero"`
	Dies     uint32 `json:"dies,omitzero"`
	Clusters uint32 `json:"clusters,omitzero"`
	Cores    uint32 `json:"cores,omitzero"`
	Threads  uint32 `json:"threads,omitzero"`
}

type NativeResourceObservation struct {
	VCPUsCurrent       uint32           `json:"vcpus_current"`
	VCPUsMaximum       uint32           `json:"vcpus_maximum"`
	MemoryCurrentBytes Bytes            `json:"memory_current_bytes"`
	MemoryMaximumBytes Bytes            `json:"memory_maximum_bytes"`
	BalloonModel       string           `json:"balloon_model,omitempty"`
	Management         NativeManagement `json:"management"`
}

type NativeFirmwareObservation struct {
	Type       string           `json:"type"`
	SecureBoot bool             `json:"secure_boot"`
	NVRAM      bool             `json:"nvram"`
	TPMModel   string           `json:"tpm_model,omitempty"`
	TPMVersion string           `json:"tpm_version,omitempty"`
	Management NativeManagement `json:"management"`
}

type NativeBootObservation struct {
	Order      []string         `json:"order"`
	Management NativeManagement `json:"management"`
}

type NativeHyperVObservation struct {
	Enabled    bool             `json:"enabled"`
	Features   []string         `json:"features,omitempty"`
	Management NativeManagement `json:"management"`
}

type NativeControllerObservation struct {
	Type       string           `json:"type"`
	Index      uint32           `json:"index"`
	Model      string           `json:"model,omitempty"`
	IOThread   uint32           `json:"io_thread,omitzero"`
	Address    string           `json:"address,omitempty"`
	Management NativeManagement `json:"management"`
}

type NativeConsoleObservation struct {
	Protocol   string           `json:"protocol,omitempty"`
	Loopback   bool             `json:"loopback"`
	Video      string           `json:"video,omitempty"`
	Management NativeManagement `json:"management"`
}

type NativeSecurityObservation struct {
	Isolation    string           `json:"isolation"`
	NICPolicy    string           `json:"nic_policy"`
	ArtifactOnly bool             `json:"artifact_only"`
	Management   NativeManagement `json:"management"`
}

type NativeSourceExpressionState string

const (
	NativeSourceExpressionUnavailable   NativeSourceExpressionState = "source_expression_unavailable"
	NativeSourceExpressionTrustedImport NativeSourceExpressionState = "trusted_import"
	// NativeSourceExpressionPlatformExplicit means the complete desired
	// revision was emitted by the platform. It is never a Provider inventory
	// observation and therefore carries no upstream expression evidence.
	NativeSourceExpressionPlatformExplicit NativeSourceExpressionState = "platform_explicit"
)

// NativeSourceExpressionObservation states whether an independent source
// system proved the pre-libvirt inherit/omission expression. Libvirt itself
// can only prove its persistent and live effective configuration.
type NativeSourceExpressionObservation struct {
	State          NativeSourceExpressionState `json:"state"`
	EvidenceDigest string                      `json:"evidence_digest,omitempty"`
}

// NativeConfigObservation is a typed, read-only projection. It is not a
// desired configuration and cannot be dispatched back to libvirt.
type NativeConfigObservation struct {
	Machine     NativeMachineObservation      `json:"machine"`
	CPU         NativeCPUObservation          `json:"cpu"`
	Resources   NativeResourceObservation     `json:"resources"`
	Firmware    NativeFirmwareObservation     `json:"firmware"`
	Boot        NativeBootObservation         `json:"boot"`
	HyperV      NativeHyperVObservation       `json:"hyper_v"`
	GuestAgent  bool                          `json:"guest_agent"`
	Controllers []NativeControllerObservation `json:"controllers,omitempty"`
	Console     NativeConsoleObservation      `json:"console"`
	Security    NativeSecurityObservation     `json:"security"`
}

// NativeLiveConfigObservation is the running libvirt view kept separate from
// the persistent definition. In particular, TAP targets and hot-plugged
// devices are runtime facts and must never overwrite persistent desired state.
type NativeLiveConfigObservation struct {
	Observed NativeConfigObservation  `json:"observed"`
	Disks    []NativeDiskObservation  `json:"disks"`
	Media    []NativeMediaObservation `json:"media,omitempty"`
	NICs     []NativeNICObservation   `json:"nics"`
}

// NativeBackendObservation is a bounded libvirt fact, not a desired spec.
type NativeBackendObservation struct {
	VirtFusionVersion          uint32                            `json:"virtfusion_version,omitzero"`
	VirtFusionNativeFilters    bool                              `json:"virtfusion_native_filters,omitzero"`
	VirtFusionRulesUnsupported bool                              `json:"virtfusion_rules_unsupported,omitzero"`
	VirtFusionRulesReadable    bool                              `json:"virtfusion_rules_readable,omitzero"`
	DomainUUID                 string                            `json:"domain_uuid"`
	Name                       string                            `json:"name"`
	Title                      string                            `json:"title,omitempty"`
	Description                string                            `json:"description,omitempty"`
	Tags                       []string                          `json:"tags,omitempty"`
	Power                      PowerState                        `json:"power"`
	Suspended                  bool                              `json:"suspended"`
	VCPUs                      uint32                            `json:"vcpus"`
	MemoryBytes                Bytes                             `json:"memory_bytes"`
	Autostart                  bool                              `json:"autostart"`
	ConsoleAvailable           bool                              `json:"console_available"`
	ConfigurationSupported     bool                              `json:"configuration_supported"`
	UnknownProviderConfig      bool                              `json:"unknown_provider_configuration"`
	SourceExpression           NativeSourceExpressionObservation `json:"source_expression"`
	Observed                   NativeConfigObservation           `json:"observed"`
	Live                       *NativeLiveConfigObservation      `json:"live,omitzero"`
	Disks                      []NativeDiskObservation           `json:"disks"`
	Media                      []NativeMediaObservation          `json:"media,omitempty"`
	NICs                       []NativeNICObservation            `json:"nics"`
	Marker                     *OwnershipMarker                  `json:"marker,omitzero"`
	MarkerState                MarkerState                       `json:"marker_state"`
	ConfigurationDigest        string                            `json:"configuration_digest"`
	LiveConfigurationDigest    string                            `json:"live_configuration_digest,omitempty"`
	ArtifactSetDigest          string                            `json:"artifact_set_digest"`
	ProviderDependencyDigest   string                            `json:"provider_dependency_digest"`
}

// BackendInventory is the stored reconciliation projection for an authorized
// technical detail view.
type BackendInventory struct {
	ID                  string                `json:"id"`
	ProviderID          ProviderID            `json:"provider_id"`
	HostID              HostID                `json:"host_id"`
	Kind                ServerKind            `json:"kind"`
	PVE                 *PVEBindingRef        `json:"pve,omitzero"`
	Native              *NativeBindingRef     `json:"native,omitzero"`
	DisplayName         string                `json:"display_name"`
	ServerID            ServerID              `json:"server_id,omitempty"`
	Classification      BackendClassification `json:"classification"`
	DriftKinds          []BackendDriftKind    `json:"drift_kinds,omitempty"`
	ManagementLevel     NativeManagementLevel `json:"management_level,omitempty"`
	ConfigurationDigest string                `json:"configuration_digest,omitempty"`
	ObservedAt          time.Time             `json:"observed_at"`
}
