package domain

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// NativeConfigRevisionID identifies one immutable Native desired-state fact.
type NativeConfigRevisionID string

// HostDefaultRevisionID identifies one immutable safe operational default for
// a Native Host. Defaults never act as runtime inheritance pointers.
type HostDefaultRevisionID string

// NativeManagementLevel states how much of one imported or canonical field is
// safely managed. Compatibility is a property of the field or attachment, not
// a second Driver mode.
type NativeManagementLevel string

const (
	NativeManagementCanonical     NativeManagementLevel = "canonical"
	NativeManagementCompatible    NativeManagementLevel = "compatible"
	NativeManagementPreservedOnly NativeManagementLevel = "preserved_only"
)

// NativeManagement records the reason only when a field is not canonical.
type NativeManagement struct {
	Level  NativeManagementLevel `json:"level"`
	Reason string                `json:"reason,omitempty"`
}

// NativeConfigTrackingPolicy controls whether safe Host defaults may generate
// a pending complete revision. It is never a live inheritance pointer.
type NativeConfigTrackingPolicy string

const (
	NativeConfigPinned         NativeConfigTrackingPolicy = "pinned"
	NativeConfigFollowHostSafe NativeConfigTrackingPolicy = "follow_host_safe"
)

// NativeConfigDriftState compares the committed Provider digest with the last
// inventory observation without treating an offline Host as configuration
// drift.
type NativeConfigDriftState string

const (
	NativeConfigDriftUnobserved NativeConfigDriftState = "unobserved"
	NativeConfigDriftStale      NativeConfigDriftState = "stale"
	NativeConfigDriftInSync     NativeConfigDriftState = "in_sync"
	NativeConfigDriftDetected   NativeConfigDriftState = "drifted"
)

// NativeConfigurationAuthority names the system allowed to replace the
// persistent Provider definition. Runtime operations remain available in both
// modes.
type NativeConfigurationAuthority string

const (
	NativeConfigurationProvider NativeConfigurationAuthority = "provider"
	NativeConfigurationPanel    NativeConfigurationAuthority = "panel"
)

// HostSafeDefaults contains only settings that do not alter customer
// resources, guest ABI, network reachability, QoS, backup, or usage accounting.
// SchemaVersion keeps the digest contract explicit as the narrow set evolves.
type HostSafeDefaults struct {
	SchemaVersion uint32 `json:"schema_version"`
	OnBoot        bool   `json:"on_boot"`
}

// Validate rejects unknown schema revisions. A boolean has no invalid value;
// keeping this method still makes publication and digest boundaries explicit.
func (defaults HostSafeDefaults) Validate() error {
	if defaults.SchemaVersion != 1 {
		return fmt.Errorf("Host safe defaults are invalid")
	}
	return nil
}

// Digest returns the canonical identity of one Host defaults revision.
func (defaults HostSafeDefaults) Digest() (string, error) {
	if err := defaults.Validate(); err != nil {
		return "", err
	}
	raw, err := json.Marshal(defaults)
	if err != nil {
		return "", err
	}
	digest := sha256.Sum256(raw)
	return "sha256:" + hex.EncodeToString(digest[:]), nil
}

// HostDefaultRevision is an immutable publication. Publishing creates full
// per-Server pending NativeConfig revisions; Servers never point here at run
// time to resolve an inherited value.
type HostDefaultRevision struct {
	ID        HostDefaultRevisionID `json:"id"`
	HostID    HostID                `json:"host_id"`
	Number    uint64                `json:"number"`
	Defaults  HostSafeDefaults      `json:"defaults"`
	Digest    string                `json:"digest"`
	CreatedAt time.Time             `json:"created_at"`
	CreatedBy string                `json:"created_by"`
}

// HostDefaultPublication reports the bounded effect of one publication.
type HostDefaultPublication struct {
	Revision  HostDefaultRevision `json:"revision"`
	Following uint64              `json:"following"`
	Pending   uint64              `json:"pending"`
}

// HostDefaultState is the administrative projection for one Native Host.
type HostDefaultState struct {
	Current       *HostDefaultRevision      `json:"current,omitzero"`
	Following     uint64                    `json:"following"`
	Pending       uint64                    `json:"pending"`
	Failed        uint64                    `json:"failed"`
	Uncertain     uint64                    `json:"uncertain"`
	RolloutIssues []HostDefaultRolloutIssue `json:"rollout_issues"`
}

// HostDefaultRolloutIssue is the latest unresolved rollout attempt for one
// current pending revision. Historical attempts remain in Operation/Audit.
type HostDefaultRolloutIssue struct {
	ServerID    ServerID       `json:"server_id"`
	ServerName  string         `json:"server_name"`
	OperationID OperationID    `json:"operation_id"`
	State       OperationState `json:"state"`
	Phase       string         `json:"phase"`
	ErrorCode   string         `json:"error_code,omitempty"`
	OccurredAt  time.Time      `json:"occurred_at"`
}

// NativeMachineABI fixes guest-visible machine identity.
type NativeMachineABI struct {
	Architecture string           `json:"architecture"`
	Machine      string           `json:"machine"`
	Management   NativeManagement `json:"management"`
}

// NativeCPUProfile fixes the CPU ABI exposed to the Guest.
type NativeCPUProfile struct {
	Mode       string             `json:"mode"`
	Model      string             `json:"model,omitempty"`
	Features   []NativeCPUFeature `json:"features,omitempty"`
	Topology   NativeCPUTopology  `json:"topology"`
	Management NativeManagement   `json:"management"`
}

// CPUType returns the single Provider-neutral PVE/QEMU CPU type name. The
// libvirt mode spelling is confined to the Native codec boundary.
func (cpu NativeCPUProfile) CPUType() (string, bool) {
	switch cpu.Mode {
	case "host-passthrough":
		return "host", cpu.Model == ""
	case "maximum":
		return "max", cpu.Model == ""
	case "custom":
		return cpu.Model, ValidCPUType(cpu.Model)
	default:
		return "", false
	}
}

// NativeCPUFeature preserves one explicit libvirt CPU feature policy.
type NativeCPUFeature struct {
	Name   string `json:"name"`
	Policy string `json:"policy,omitempty"`
}

// PortableV2AESCPUFeatures returns the exact custom CPU feature contract used
// when a Provider has no native spelling for CPUTypePortableV2AES.
func PortableV2AESCPUFeatures() []NativeCPUFeature {
	return []NativeCPUFeature{
		{Name: "aes", Policy: "require"},
		{Name: "pni", Policy: "require"},
		{Name: "popcnt", Policy: "require"},
		{Name: "sse4.1", Policy: "require"},
		{Name: "sse4.2", Policy: "require"},
		{Name: "ssse3", Policy: "require"},
	}
}

// NativeCPUTopology is empty when the Provider configuration omitted an
// explicit topology. Omission remains a fact and is never resolved from Host
// defaults during adoption.
type NativeCPUTopology struct {
	Sockets  uint32 `json:"sockets,omitzero"`
	Dies     uint32 `json:"dies,omitzero"`
	Clusters uint32 `json:"clusters,omitzero"`
	Cores    uint32 `json:"cores,omitzero"`
	Threads  uint32 `json:"threads,omitzero"`
}

// NativeResourceEnvelope contains physical resources visible to the customer.
type NativeResourceEnvelope struct {
	VCPUs              uint32           `json:"vcpus"`
	VCPUsMaximum       uint32           `json:"vcpus_maximum"`
	MemoryBytes        Bytes            `json:"memory_bytes"`
	MemoryMaximumBytes Bytes            `json:"memory_maximum_bytes"`
	Management         NativeManagement `json:"management"`
}

// NativeFirmwarePolicy fixes firmware and persistent security-device ABI.
type NativeFirmwarePolicy struct {
	Type       string           `json:"type"`
	SecureBoot bool             `json:"secure_boot"`
	NVRAM      bool             `json:"nvram"`
	TPMModel   string           `json:"tpm_model,omitempty"`
	TPMVersion string           `json:"tpm_version,omitempty"`
	Management NativeManagement `json:"management"`
}

// CanRetainTPM prevents a reinstall from orphaning the existing TPM state.
func (firmware NativeFirmwarePolicy) CanRetainTPM(target GuestFirmwareContract) bool {
	return firmware.TPMModel == "" || firmware.TPMModel == target.TPMModel && firmware.TPMVersion == target.TPMVersion
}

// NativeBootPolicy is a small ordered list of boot classes.
type NativeBootPolicy struct {
	Order      []NativeBootDevice `json:"order"`
	Management NativeManagement   `json:"management"`
}

// NativeBalloonPolicy is explicit even when disabled; absence must not inherit
// a Host or libvirt default.
type NativeBalloonPolicy struct {
	Enabled         bool             `json:"enabled"`
	MinimumBytes    Bytes            `json:"minimum_bytes,omitzero"`
	TargetingPolicy string           `json:"targeting_policy"`
	Management      NativeManagement `json:"management"`
}

// NativeGuestAgentPolicy controls the typed QEMU Guest Agent channel.
type NativeGuestAgentPolicy struct {
	Enabled    bool             `json:"enabled"`
	Management NativeManagement `json:"management"`
}

// NativeOSInitPolicy selects one supported first-boot metadata protocol.
type NativeOSInitPolicy struct {
	Kind       string           `json:"kind"`
	DataSource string           `json:"data_source"`
	Management NativeManagement `json:"management"`
}

// NativeHyperVPolicy pins the existing Windows enlightenments. New images
// select their features from the catalog allowlist.
type NativeHyperVPolicy struct {
	Enabled    bool             `json:"enabled"`
	Features   []string         `json:"features,omitempty"`
	Management NativeManagement `json:"management"`
}

// NativeConsolePolicy routes graphics through the Panel; the backend listener stays on loopback.
type NativeConsolePolicy struct {
	Protocol   string           `json:"protocol"`
	Access     string           `json:"access"`
	Video      string           `json:"video"`
	Management NativeManagement `json:"management"`
}

// NativeSecurityPolicy fixes the baseline isolation and NIC enforcement path.
type NativeSecurityPolicy struct {
	Isolation  string           `json:"isolation"`
	NICPolicy  string           `json:"nic_policy"`
	Management NativeManagement `json:"management"`
}

// NativeController preserves an explicitly configured guest-visible device
// controller. It is not an arbitrary libvirt device bag.
type NativeController struct {
	Type       string           `json:"type"`
	Index      uint32           `json:"index"`
	Model      string           `json:"model,omitempty"`
	IOThread   uint32           `json:"io_thread,omitzero"`
	Address    string           `json:"address,omitempty"`
	Management NativeManagement `json:"management"`
}

// BlockIOPolicy is a Provider-neutral per-disk ceiling. Zero values are
// unlimited and therefore exceed any non-zero commercial maximum.
type BlockIOPolicy struct {
	ReadBPS   Bytes  `json:"read_bps,omitzero"`
	WriteBPS  Bytes  `json:"write_bps,omitzero"`
	ReadIOPS  uint64 `json:"read_iops,omitzero"`
	WriteIOPS uint64 `json:"write_iops,omitzero"`
}

// Within reports whether an actual policy is bounded by the commercial
// maximum. A zero maximum means the Plan does not impose that limit.
func (policy BlockIOPolicy) Within(maximum BlockIOPolicy) bool {
	return qosValueWithin(policy.ReadBPS, maximum.ReadBPS) &&
		qosValueWithin(policy.WriteBPS, maximum.WriteBPS) &&
		qosUintWithin(policy.ReadIOPS, maximum.ReadIOPS) &&
		qosUintWithin(policy.WriteIOPS, maximum.WriteIOPS)
}

// Validate bounds the exact QEMU block throttle contract. Zero means that the
// corresponding direction is unlimited; it is never reused as a meter value.
func (policy BlockIOPolicy) Validate() error {
	if policy.ReadBPS > 100_000_000_000 || policy.WriteBPS > 100_000_000_000 ||
		policy.ReadIOPS > 10_000_000 || policy.WriteIOPS > 10_000_000 {
		return fmt.Errorf("block I/O policy exceeds the supported bound")
	}
	return nil
}

// NICRate is one guest-facing traffic direction. Rates use bits/second;
// burst is bytes, matching the kernel traffic-control contract.
type NICRate struct {
	AverageBPS Bytes `json:"average_bps,omitzero"`
	PeakBPS    Bytes `json:"peak_bps,omitzero"`
	BurstBytes Bytes `json:"burst_bytes,omitzero"`
}

func (rate NICRate) validate() error {
	if rate.AverageBPS > 100_000_000_000 || rate.PeakBPS > 100_000_000_000 ||
		rate.BurstBytes > Bytes(^uint32(0)) || rate.AverageBPS == 0 && (rate.PeakBPS != 0 || rate.BurstBytes != 0) ||
		rate.PeakBPS != 0 && rate.PeakBPS < rate.AverageBPS ||
		uint64(rate.AverageBPS)%8 != 0 || uint64(rate.PeakBPS)%8 != 0 {
		return fmt.Errorf("Native NIC rate is invalid")
	}
	return nil
}

// NICRatePolicy keeps guest ingress and egress independent from
// anti-spoofing, quota enforcement, and traffic counters. Queues is the exact
// libvirt multiqueue value; zero means the Provider default was observed.
type NICRatePolicy struct {
	Ingress NICRate `json:"ingress"`
	Egress  NICRate `json:"egress"`
	Queues  uint16  `json:"queues,omitzero"`
}

func (policy NICRatePolicy) Validate() error {
	if policy.Queues > 256 || policy.Ingress.validate() != nil || policy.Egress.validate() != nil {
		return fmt.Errorf("Native NIC rate policy is invalid")
	}
	return nil
}

// Within reports whether every configured direction and queue count stays
// inside the Plan maximum. Zero actual values mean unlimited/provider default.
func (policy NICRatePolicy) Within(maximum NICRatePolicy) bool {
	return policy.Ingress.within(maximum.Ingress) && policy.Egress.within(maximum.Egress) &&
		qosUintWithin(uint64(policy.Queues), uint64(maximum.Queues))
}

func (rate NICRate) within(maximum NICRate) bool {
	return qosValueWithin(rate.AverageBPS, maximum.AverageBPS) &&
		qosValueWithin(rate.PeakBPS, maximum.PeakBPS) &&
		qosValueWithin(rate.BurstBytes, maximum.BurstBytes)
}

// SymmetricAverage returns the only rate shape PVE's current typed boundary
// accepts. Native uses the complete policy through EffectiveNICPolicy.
func (policy NICRatePolicy) SymmetricAverage() (Bytes, bool) {
	emptyExtras := policy.Ingress.PeakBPS == 0 && policy.Ingress.BurstBytes == 0 &&
		policy.Egress.PeakBPS == 0 && policy.Egress.BurstBytes == 0
	return policy.Ingress.AverageBPS,
		emptyExtras && policy.Ingress.AverageBPS == policy.Egress.AverageBPS
}

func qosValueWithin(actual, maximum Bytes) bool {
	return maximum == 0 || actual != 0 && actual <= maximum
}

func qosUintWithin(actual, maximum uint64) bool {
	return maximum == 0 || actual != 0 && actual <= maximum
}

// NativeDiskAttachment is one stable platform Volume attachment. Host paths
// are deliberately absent and resolved only at the Provider boundary.
type NativeDiskAttachment struct {
	VolumeID    string           `json:"volume_id"`
	Role        string           `json:"role"`
	DeviceIndex uint8            `json:"device_index"`
	Serial      string           `json:"serial,omitempty"`
	Format      string           `json:"format"`
	Bus         string           `json:"bus"`
	Target      string           `json:"target"`
	Address     string           `json:"address,omitempty"`
	Cache       string           `json:"cache"`
	IO          string           `json:"io"`
	Discard     bool             `json:"discard"`
	SSD         bool             `json:"ssd"`
	IOThread    bool             `json:"io_thread"`
	ReadOnly    bool             `json:"read_only"`
	QoS         BlockIOPolicy    `json:"qos"`
	Management  NativeManagement `json:"management"`
}

// Validate checks one typed disk attachment without requiring the rest of a
// domain layout. Aggregate uniqueness and role counts remain NativeConfig
// invariants.
func (disk NativeDiskAttachment) Validate() error {
	if !nativeConfigTokenPattern.MatchString(disk.VolumeID) ||
		disk.Serial != "" && !nativeConfigTokenPattern.MatchString(disk.Serial) ||
		(disk.Target != "" && !nativeConfigTokenPattern.MatchString(disk.Target) ||
			disk.Target == "" && disk.Management.Level == NativeManagementCanonical) ||
		disk.Management.Validate() != nil ||
		(disk.Format != "qcow2" && disk.Format != "raw" &&
			!(disk.Format == "" && disk.Management.Level == NativeManagementPreservedOnly)) ||
		(disk.Bus != "" && !nativeConfigTokenPattern.MatchString(disk.Bus) ||
			disk.Bus == "" && disk.Management.Level == NativeManagementCanonical) ||
		disk.Address != "" && !nativeConfigAddressPattern.MatchString(disk.Address) ||
		(disk.Cache == "" && disk.Management.Level == NativeManagementCanonical ||
			disk.Cache != "" && !nativeConfigTokenPattern.MatchString(disk.Cache)) ||
		disk.IO != "" && !nativeConfigTokenPattern.MatchString(disk.IO) ||
		disk.SSD && disk.Bus != "scsi" && disk.Bus != "sata" ||
		disk.IOThread && disk.Bus != "virtio" && disk.Bus != "scsi" ||
		disk.QoS.Validate() != nil {
		return fmt.Errorf("Native disk attachment is invalid")
	}
	switch disk.Role {
	case "system", "data":
	case "cloud_init":
		if !disk.ReadOnly {
			return fmt.Errorf("Native cloud-init attachment must be read-only")
		}
	default:
		return fmt.Errorf("Native disk role is invalid")
	}
	return nil
}

// NativeMediaAttachment preserves existing virtual media without pretending
// it is an immutable catalog assignment. Catalog media uses the separate
// MediaAssignment model after an explicit mount.
type NativeMediaAttachment struct {
	Device     string            `json:"device"`
	Bus        string            `json:"bus"`
	Address    string            `json:"address,omitempty"`
	SourceKind string            `json:"source_kind"`
	LocationID StorageLocationID `json:"location_id,omitempty"`
	ObjectPath string            `json:"object_path,omitempty"`
	Format     string            `json:"format,omitempty"`
	Management NativeManagement  `json:"management"`
}

// Validate checks one typed media attachment independently of slot
// uniqueness in the complete NativeConfig.
func (attachment NativeMediaAttachment) Validate() error {
	if attachment.Management.Validate() != nil ||
		attachment.Device != "" && !nativeConfigTokenPattern.MatchString(attachment.Device) ||
		attachment.Bus != "" && !nativeConfigTokenPattern.MatchString(attachment.Bus) ||
		attachment.Address != "" && !nativeConfigAddressPattern.MatchString(attachment.Address) ||
		!nativeConfigTokenPattern.MatchString(attachment.SourceKind) ||
		attachment.Format != "" && !nativeConfigTokenPattern.MatchString(attachment.Format) ||
		(attachment.LocationID == "") != (attachment.ObjectPath == "") ||
		attachment.LocationID != "" && (!nativeConfigTokenPattern.MatchString(string(attachment.LocationID)) ||
			!validNativeObjectPath(attachment.ObjectPath)) {
		return fmt.Errorf("Native media attachment is invalid")
	}
	return nil
}

// NativeNICAttachment is one stable platform NIC attachment. Bridge topology
// remains typed; firewall rules themselves live in EffectiveNICPolicy.
type NativeNICAttachment struct {
	NICID                  NICID            `json:"nic_id"`
	DeviceIndex            uint8            `json:"device_index"`
	MAC                    string           `json:"mac"`
	Bridge                 string           `json:"bridge"`
	VLANID                 *uint16          `json:"vlan_id,omitzero"`
	Model                  string           `json:"model"`
	Target                 string           `json:"target"`
	Address                string           `json:"address,omitempty"`
	Rate                   NICRatePolicy    `json:"rate"`
	FilterDigest           string           `json:"filter_digest,omitempty"`
	VirtFusionPolicyDigest string           `json:"virtfusion_policy_digest,omitempty"`
	Management             NativeManagement `json:"management"`
}

// Validate checks one typed NIC attachment independently of aggregate
// identity, MAC, target, and device-index uniqueness.
func (nic NativeNICAttachment) Validate() error {
	mac, err := net.ParseMAC(nic.MAC)
	if err != nil || len(mac) != 6 || net.HardwareAddr(mac).String() != nic.MAC ||
		nic.NICID == "" ||
		(nic.Bridge != "" && !nativeConfigTokenPattern.MatchString(nic.Bridge) ||
			nic.Bridge == "" && nic.Management.Level == NativeManagementCanonical) ||
		(nic.Target != "" && !nativeConfigTokenPattern.MatchString(nic.Target) ||
			nic.Target == "" && nic.Management.Level == NativeManagementCanonical) ||
		(nic.Model != "" && !nativeConfigTokenPattern.MatchString(nic.Model) ||
			nic.Model == "" && nic.Management.Level == NativeManagementCanonical) ||
		nic.Management.Level == NativeManagementCanonical && !ValidNativeNICModel(nic.Model) ||
		nic.Address != "" && !nativeConfigAddressPattern.MatchString(nic.Address) ||
		nic.VLANID != nil && (*nic.VLANID == 0 || *nic.VLANID > 4094) ||
		nic.Rate.Validate() != nil ||
		nic.FilterDigest != "" && !validNativeDigest(nic.FilterDigest) ||
		nic.VirtFusionPolicyDigest != "" && (!validNativeDigest(nic.VirtFusionPolicyDigest) || !ValidNativeNICTarget(nic.Target)) ||
		nic.Management.Validate() != nil {
		return fmt.Errorf("Native NIC attachment is invalid")
	}
	return nil
}

// NativeUnknownConfig points at a protected Provider artifact set without placing
// XML, QEMU argv, hooks, paths, or arbitrary options in the business model.
type NativeUnknownConfig struct {
	ArtifactSetDigest string           `json:"artifact_set_digest"`
	Management        NativeManagement `json:"management"`
}

// NativeConfig is the complete typed desired state for one Native QEMU
// incarnation. SchemaVersion changes only with an explicit protocol/schema
// change; revisions carry ordinary configuration changes.
type NativeConfig struct {
	SchemaVersion uint32                  `json:"schema_version"`
	Name          string                  `json:"name"`
	Description   string                  `json:"description,omitempty"`
	Tags          []string                `json:"tags,omitempty"`
	OnBoot        bool                    `json:"on_boot"`
	Machine       NativeMachineABI        `json:"machine"`
	CPU           NativeCPUProfile        `json:"cpu"`
	Resources     NativeResourceEnvelope  `json:"resources"`
	Firmware      NativeFirmwarePolicy    `json:"firmware"`
	Boot          NativeBootPolicy        `json:"boot"`
	Balloon       NativeBalloonPolicy     `json:"balloon"`
	GuestAgent    NativeGuestAgentPolicy  `json:"guest_agent"`
	OSInit        NativeOSInitPolicy      `json:"os_init"`
	HyperV        NativeHyperVPolicy      `json:"hyper_v"`
	Controllers   []NativeController      `json:"controllers,omitempty"`
	Console       NativeConsolePolicy     `json:"console"`
	Security      NativeSecurityPolicy    `json:"security"`
	Disks         []NativeDiskAttachment  `json:"disks"`
	Media         []NativeMediaAttachment `json:"media,omitempty"`
	NICs          []NativeNICAttachment   `json:"nics"`
	Unknown       *NativeUnknownConfig    `json:"unknown,omitzero"`
}

// Clone returns an independently editable configuration, including device
// slices and optional values owned by their attachments.
func (config NativeConfig) Clone() NativeConfig {
	config.Tags = slices.Clone(config.Tags)
	config.CPU.Features = slices.Clone(config.CPU.Features)
	config.Boot.Order = slices.Clone(config.Boot.Order)
	config.HyperV.Features = slices.Clone(config.HyperV.Features)
	config.Controllers = slices.Clone(config.Controllers)
	config.Disks = slices.Clone(config.Disks)
	config.Media = slices.Clone(config.Media)
	config.NICs = slices.Clone(config.NICs)
	for index := range config.NICs {
		if config.NICs[index].VLANID != nil {
			config.NICs[index].VLANID = new(*config.NICs[index].VLANID)
		}
	}
	if config.Unknown != nil {
		config.Unknown = new(*config.Unknown)
	}
	return config
}

// DiskPolicy returns the current system-disk I/O contract. Runtime data-disk
// additions use this exact policy so a routine attachment never normalizes an
// adopted or otherwise explicitly configured VM.
func (config NativeConfig) DiskPolicy() (NativeDiskPolicy, error) {
	for _, disk := range config.Disks {
		if disk.Role != "system" {
			continue
		}
		policy := NativeDiskPolicy{Cache: disk.Cache, IO: disk.IO, Discard: disk.Discard}
		if policy.ValidateExisting() != nil {
			return NativeDiskPolicy{}, fmt.Errorf("Native system disk policy is invalid")
		}
		return policy, nil
	}
	return NativeDiskPolicy{}, fmt.Errorf("Native system disk is absent")
}

// NewDataDiskAttachment derives one data-disk attachment from the current
// guest-visible disk contract. It never changes bus or I/O policy as a side
// effect of adding storage to an adopted Server.
func (config NativeConfig) NewDataDiskAttachment(volumeID string, deviceIndex uint8,
	format string) (NativeDiskAttachment, error) {
	if config.Validate() != nil || !nativeConfigTokenPattern.MatchString(volumeID) ||
		deviceIndex == 0 || deviceIndex > 31 || format != "qcow2" && format != "raw" {
		return NativeDiskAttachment{}, fmt.Errorf("Native data-disk identity is invalid")
	}
	var system *NativeDiskAttachment
	for index := range config.Disks {
		if config.Disks[index].Role == "system" {
			system = &config.Disks[index]
			break
		}
	}
	if system == nil || system.Management.Level == NativeManagementPreservedOnly {
		return NativeDiskAttachment{}, fmt.Errorf("Native system-disk policy is not manageable")
	}
	prefix, limit, ok := nativeDiskBusTargets(system.Bus)
	if !ok {
		return NativeDiskAttachment{}, fmt.Errorf("Native system-disk bus is not supported for attachment")
	}
	policy := NativeDiskPolicy{Cache: system.Cache, IO: system.IO, Discard: system.Discard}
	if policy.ValidateExisting() != nil {
		return NativeDiskAttachment{}, fmt.Errorf("Native system-disk I/O policy is invalid")
	}
	used := make(map[string]struct{}, len(config.Disks)+len(config.Media))
	for _, disk := range config.Disks {
		used[disk.Target] = struct{}{}
	}
	for _, media := range config.Media {
		used[media.Device] = struct{}{}
	}
	target := ""
	for offset := range limit {
		ordinal := (int(deviceIndex) + offset) % limit
		candidate := nativeDiskTarget(prefix, ordinal)
		if _, exists := used[candidate]; !exists {
			target = candidate
			break
		}
	}
	if target == "" {
		return NativeDiskAttachment{}, fmt.Errorf("Native disk bus has no free target")
	}
	attachment := NativeDiskAttachment{VolumeID: volumeID, Role: "data", DeviceIndex: deviceIndex,
		Serial: volumeID, Format: format, Bus: system.Bus, Target: target,
		Cache: policy.Cache, IO: policy.IO, Discard: policy.Discard, SSD: system.SSD, IOThread: system.IOThread,
		QoS: system.QoS, Management: system.Management}
	// libvirt places a disk without a drive address on controller zero.
	if attachment.Bus == "scsi" && attachment.Management.Level == NativeManagementCanonical {
		if controller := virtioSCSIController(config.Controllers, 0); controller != nil {
			attachment.IOThread = controller.IOThread != 0
		}
	}
	if _, err := config.WithDiskAttachment(attachment, true); err != nil {
		return NativeDiskAttachment{}, err
	}
	return attachment, nil
}

func virtioSCSIController(controllers []NativeController, index uint32) *NativeController {
	for i, controller := range controllers {
		if controller.Type == "scsi" && controller.Index == index && controller.Model == "virtio-scsi" &&
			controller.Management.Level == NativeManagementCanonical {
			return &controllers[i]
		}
	}
	return nil
}

// WithDiskAttachment returns a complete immutable desired configuration with
// exactly one data-disk attachment added or removed.
func (config NativeConfig) WithDiskAttachment(attachment NativeDiskAttachment,
	present bool) (NativeConfig, error) {
	if config.Validate() != nil || attachment.Role != "data" {
		return NativeConfig{}, fmt.Errorf("Native data-disk attachment is invalid")
	}
	disks := slices.Clone(config.Disks)
	index := slices.IndexFunc(disks, func(current NativeDiskAttachment) bool {
		return current.VolumeID == attachment.VolumeID
	})
	if present {
		if index >= 0 {
			if !reflect.DeepEqual(disks[index], attachment) {
				return NativeConfig{}, fmt.Errorf("Native data-disk attachment conflicts")
			}
			return config, nil
		}
		disks = append(disks, attachment)
	} else {
		if index < 0 || !reflect.DeepEqual(disks[index], attachment) {
			return NativeConfig{}, fmt.Errorf("Native data-disk attachment changed")
		}
		disks = slices.Delete(disks, index, index+1)
	}
	slices.SortFunc(disks, func(left, right NativeDiskAttachment) int {
		return int(left.DeviceIndex) - int(right.DeviceIndex)
	})
	updated := config
	updated.Disks = disks
	if updated.Validate() != nil {
		return NativeConfig{}, fmt.Errorf("Native data-disk configuration is invalid")
	}
	return updated, nil
}

// NewNICAttachment follows the existing manageable NIC model while assigning
// a stable platform tap target. Network placement remains an explicit input.
func (config NativeConfig) NewNICAttachment(id NICID, deviceIndex uint8, mac, bridge string,
	vlanID *uint16, rate NICRatePolicy) (NativeNICAttachment, error) {
	if config.Validate() != nil || id == "" || deviceIndex >= 8 {
		return NativeNICAttachment{}, fmt.Errorf("Native NIC identity is invalid")
	}
	baseline := config.manageableNIC()
	if baseline == nil {
		return NativeNICAttachment{}, fmt.Errorf("Native NIC model is not manageable")
	}
	management := NativeManagement{Level: NativeManagementCompatible, Reason: "existing_nic_model"}
	if baseline.Management.Level == NativeManagementCanonical {
		management = NativeManagement{Level: NativeManagementCanonical}
	}
	attachment := NativeNICAttachment{NICID: id, DeviceIndex: deviceIndex, MAC: mac,
		Bridge: bridge, VLANID: vlanID, Model: baseline.Model, Target: NativeNICTarget(id),
		Rate: rate, Management: management}
	if _, err := config.WithNICAttachment(attachment, true); err != nil {
		return NativeNICAttachment{}, err
	}
	return attachment, nil
}

// CanAddNIC reports whether one device index can inherit the current manageable
// NIC model. Network placement is deliberately not part of this capability.
func (config NativeConfig) CanAddNIC(deviceIndex uint8) bool {
	if config.Validate() != nil || deviceIndex >= 8 || config.manageableNIC() == nil {
		return false
	}
	return !slices.ContainsFunc(config.NICs, func(nic NativeNICAttachment) bool {
		return nic.DeviceIndex == deviceIndex
	})
}

// ValidNativeNICModel identifies bridge adapters that can retain their guest ABI.
func ValidNativeNICModel(model string) bool {
	switch model {
	case "virtio", "virtio-transitional", "virtio-non-transitional", "e1000", "e1000e", "rtl8139":
		return true
	}
	return false
}

func (config NativeConfig) manageableNIC() *NativeNICAttachment {
	for index := range config.NICs {
		nic := &config.NICs[index]
		if nic.Management.Level != NativeManagementPreservedOnly {
			if ValidNativeNICModel(nic.Model) {
				return nic
			}
			return nil
		}
	}
	return nil
}

// WithNICAttachment returns a complete immutable desired configuration with
// one exact NIC attachment added, replaced, or removed.
func (config NativeConfig) WithNICAttachment(attachment NativeNICAttachment,
	present bool) (NativeConfig, error) {
	if config.Validate() != nil || attachment.NICID == "" {
		return NativeConfig{}, fmt.Errorf("Native NIC attachment is invalid")
	}
	nics := slices.Clone(config.NICs)
	index := slices.IndexFunc(nics, func(current NativeNICAttachment) bool {
		return current.NICID == attachment.NICID
	})
	if present {
		if index >= 0 {
			nics[index] = attachment
		} else {
			nics = append(nics, attachment)
		}
	} else {
		if index < 0 || !reflect.DeepEqual(nics[index], attachment) {
			return NativeConfig{}, fmt.Errorf("Native NIC attachment changed")
		}
		nics = slices.Delete(nics, index, index+1)
	}
	slices.SortFunc(nics, func(left, right NativeNICAttachment) int {
		return int(left.DeviceIndex) - int(right.DeviceIndex)
	})
	updated := config
	updated.NICs = nics
	if updated.Validate() != nil {
		return NativeConfig{}, fmt.Errorf("Native NIC configuration is invalid")
	}
	return updated, nil
}

// NewMediaAttachment fixes one platform ISO to the canonical SATA media slot.
// An existing SATA attachment is the capability evidence; libvirt is not
// asked to invent a controller for an incompatible imported machine.
func (config NativeConfig) NewMediaAttachment(slot uint8, locationID StorageLocationID,
	objectPath string) (NativeMediaAttachment, error) {
	if config.Validate() != nil || slot > 3 || locationID == "" || !validNativeObjectPath(objectPath) {
		return NativeMediaAttachment{}, fmt.Errorf("Native media source is invalid")
	}
	sata := false
	for _, disk := range config.Disks {
		sata = sata || disk.Bus == "sata"
	}
	for _, controller := range config.Controllers {
		sata = sata || controller.Type == "sata"
	}
	if !sata {
		return NativeMediaAttachment{}, fmt.Errorf("Native SATA media capability is unavailable")
	}
	device := nativeDiskTarget("sd", int(slot)+1)
	for _, disk := range config.Disks {
		if disk.Target == device {
			return NativeMediaAttachment{}, fmt.Errorf("Native media target is occupied")
		}
	}
	for _, media := range config.Media {
		if media.Device == device {
			return NativeMediaAttachment{}, fmt.Errorf("Native media target is occupied")
		}
	}
	attachment := NativeMediaAttachment{Device: device, Bus: "sata", SourceKind: "file",
		LocationID: locationID, ObjectPath: objectPath, Format: "raw",
		Management: NativeManagement{Level: NativeManagementCanonical}}
	if _, err := config.WithMediaAttachment(attachment, true); err != nil {
		return NativeMediaAttachment{}, err
	}
	return attachment, nil
}

// WithMediaAttachment returns a complete immutable desired configuration with
// one exact catalog-media attachment added or removed.
func (config NativeConfig) WithMediaAttachment(attachment NativeMediaAttachment,
	present bool) (NativeConfig, error) {
	if config.Validate() != nil || attachment.Device == "" {
		return NativeConfig{}, fmt.Errorf("Native media attachment is invalid")
	}
	media := slices.Clone(config.Media)
	index := slices.IndexFunc(media, func(current NativeMediaAttachment) bool {
		return current.Device == attachment.Device
	})
	if present {
		if index >= 0 {
			if !reflect.DeepEqual(media[index], attachment) {
				return NativeConfig{}, fmt.Errorf("Native media attachment conflicts")
			}
			return config, nil
		}
		media = append(media, attachment)
	} else {
		if index < 0 || !reflect.DeepEqual(media[index], attachment) {
			return NativeConfig{}, fmt.Errorf("Native media attachment changed")
		}
		media = slices.Delete(media, index, index+1)
	}
	slices.SortFunc(media, func(left, right NativeMediaAttachment) int {
		return strings.Compare(left.Bus+":"+left.Device+":"+left.Address,
			right.Bus+":"+right.Device+":"+right.Address)
	})
	updated := config
	updated.Media = media
	if updated.Validate() != nil {
		return NativeConfig{}, fmt.Errorf("Native media configuration is invalid")
	}
	return updated, nil
}

func nativeDiskBusTargets(bus string) (prefix string, limit int, ok bool) {
	switch bus {
	case "virtio":
		return "vd", 32, true
	case "scsi", "sata":
		return "sd", 32, true
	case "ide":
		return "hd", 4, true
	default:
		return "", 0, false
	}
}

// NativeDiskTarget returns the deterministic libvirt target name for a typed
// bus ordinal, including ordinals beyond z.
func NativeDiskTarget(bus string, ordinal uint8) (string, bool) {
	prefix, limit, ok := nativeDiskBusTargets(bus)
	if !ok || int(ordinal) >= limit {
		return "", false
	}
	return nativeDiskTarget(prefix, int(ordinal)), true
}

// NativeCloudInitDiskTarget returns the architecture-compatible read-only
// initialization slot. The high fixed ordinal leaves system/data disks
// contiguous from index zero and keeps later data-disk additions stable.
func NativeCloudInitDiskTarget(architecture, systemBus string, dataDisks int) (string, string, bool) {
	if dataDisks < 0 || dataDisks > 15 {
		return "", "", false
	}
	if architecture == "x86_64" {
		return "sata", "sdz", true
	}
	if architecture != "aarch64" {
		return "", "", false
	}
	if _, _, ok := nativeDiskBusTargets(systemBus); !ok {
		return "", "", false
	}
	return "virtio", "vdz", true
}

func nativeDiskTarget(prefix string, ordinal int) string {
	suffix := ""
	for {
		suffix = string(rune('a'+ordinal%26)) + suffix
		if ordinal < 26 {
			return prefix + suffix
		}
		ordinal = ordinal/26 - 1
	}
}

// NativeConfigRevision is immutable. Current and pending selection live in a
// separate head row so publishing does not mutate historical content.
type NativeConfigRevision struct {
	ID                NativeConfigRevisionID            `json:"id"`
	ServerID          ServerID                          `json:"server_id"`
	Number            uint64                            `json:"number"`
	BindingGeneration uint64                            `json:"binding_generation"`
	Source            string                            `json:"source"`
	SourceExpression  NativeSourceExpressionObservation `json:"source_expression"`
	Config            NativeConfig                      `json:"config"`
	Digest            string                            `json:"digest"`
	HostDefault       HostDefaultRevisionID             `json:"host_default_revision_id,omitempty"`
	CreatedAt         time.Time                         `json:"created_at"`
	CreatedBy         string                            `json:"created_by"`
}

// ValidForRevision keeps source-expression evidence separate from the
// platform revision source. An adopted revision may preserve independently
// trusted evidence or state that libvirt could not prove the original
// expression. Every platform-emitted revision is a complete explicit value.
func (expression NativeSourceExpressionObservation) ValidForRevision(source string) bool {
	switch source {
	case "adopt":
		return expression.State == NativeSourceExpressionUnavailable && expression.EvidenceDigest == "" ||
			expression.State == NativeSourceExpressionTrustedImport && validNativeDigest(expression.EvidenceDigest)
	case "provision", "configure", "host_default", "normalization", "runtime_resource",
		"reinstall", "restore", "migration":
		return expression.State == NativeSourceExpressionPlatformExplicit && expression.EvidenceDigest == ""
	default:
		return false
	}
}

// NativeConfigState separates immutable desired revisions from the mutable
// Provider observation and optional pending selection.
type NativeConfigState struct {
	Committed              NativeConfigRevision         `json:"committed"`
	CommittedProviderRev   string                       `json:"committed_provider_revision"`
	Pending                *NativeConfigRevision        `json:"pending,omitzero"`
	PendingBaseRevision    NativeConfigRevisionID       `json:"pending_base_revision_id,omitempty"`
	PendingBaseProvider    string                       `json:"pending_base_provider_revision,omitempty"`
	Tracking               NativeConfigTrackingPolicy   `json:"tracking_policy"`
	ObservedProviderRev    string                       `json:"observed_provider_revision,omitempty"`
	ObservedAt             *time.Time                   `json:"observed_at,omitempty"`
	Drift                  NativeConfigDriftState       `json:"drift"`
	ConfigurationAuthority NativeConfigurationAuthority `json:"configuration_authority"`
	UpdatedAt              time.Time                    `json:"updated_at"`
}

var (
	nativeConfigTokenPattern   = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.:+-]{0,127}$`)
	nativeConfigAddressPattern = regexp.MustCompile(`^[A-Za-z0-9_.+-]+(?::[A-Za-z]+=[A-Za-z0-9_.+-]+)*$`)
)

// Validate checks a bounded complete Native configuration and canonical list
// order. It deliberately does not infer missing Provider defaults.
func (config NativeConfig) Validate() error {
	if config.SchemaVersion != 1 || ValidateServerName(config.Name) != nil ||
		validateDescriptionAndTags(config.Description, config.Tags) != nil ||
		config.Resources.VCPUs == 0 || config.Resources.VCPUsMaximum < config.Resources.VCPUs ||
		config.Resources.VCPUsMaximum > 1024 || config.Resources.MemoryBytes < 16<<20 ||
		config.Resources.MemoryMaximumBytes < config.Resources.MemoryBytes ||
		config.Resources.MemoryMaximumBytes > 1<<50 ||
		uint64(config.Resources.MemoryBytes)%(1<<20) != 0 ||
		uint64(config.Resources.MemoryMaximumBytes)%(1<<20) != 0 ||
		config.Resources.Management.Validate() != nil ||
		config.Machine.validate() != nil || config.CPU.validate(config.Resources.VCPUsMaximum) != nil ||
		config.Firmware.validate() != nil || config.Boot.validate() != nil ||
		config.Balloon.validate(config.Resources.MemoryMaximumBytes) != nil ||
		config.GuestAgent.Management.Validate() != nil ||
		config.OSInit.validate() != nil || config.HyperV.validate() != nil ||
		config.Console.validate() != nil || config.Security.validate() != nil ||
		len(config.Controllers) > 64 || len(config.Disks) == 0 || len(config.Disks) > 33 ||
		len(config.Media) > 32 || len(config.NICs) == 0 || len(config.NICs) > 8 {
		return fmt.Errorf("Native configuration is invalid")
	}
	if !slices.IsSorted(config.Tags) || !nativeCPUFeaturesSorted(config.CPU.Features) ||
		!slices.IsSorted(config.HyperV.Features) {
		return fmt.Errorf("Native configuration sets are not canonical")
	}
	if err := validateNativeControllers(config.Controllers); err != nil {
		return err
	}
	if err := validateNativeDisks(config.Disks); err != nil {
		return err
	}
	if err := validateCanonicalVirtioSCSI(config.Controllers, config.Disks); err != nil {
		return err
	}
	if config.OSInit.Management.Level == NativeManagementCanonical &&
		config.OSInit.Kind == "linux_cloud_init" && countNativeDiskRole(config.Disks, "cloud_init") != 1 {
		return fmt.Errorf("Native cloud-init attachment is missing")
	}
	if err := validateNativeNICs(config.NICs); err != nil {
		return err
	}
	if err := validateNativeMedia(config.Media); err != nil {
		return err
	}
	if config.Unknown != nil {
		if !strings.HasPrefix(config.Unknown.ArtifactSetDigest, "sha256:") ||
			len(config.Unknown.ArtifactSetDigest) != 71 ||
			config.Unknown.Management.Level != NativeManagementPreservedOnly ||
			config.Unknown.Management.Validate() != nil {
			return fmt.Errorf("Native unknown configuration artifact is invalid")
		}
	}
	return nil
}

func validateCanonicalVirtioSCSI(controllers []NativeController, disks []NativeDiskAttachment) error {
	for _, disk := range disks {
		if disk.Management.Level != NativeManagementCanonical || disk.Role == "cloud_init" || disk.Bus != "scsi" {
			continue
		}
		var index uint32
		if _, suffix, ok := strings.Cut(disk.Address, ":controller="); ok {
			value, _, _ := strings.Cut(suffix, ":")
			n, err := strconv.ParseUint(value, 0, 32)
			if err != nil {
				return fmt.Errorf("Native SCSI controller index is invalid")
			}
			index = uint32(n)
		}
		controller := virtioSCSIController(controllers, index)
		if controller == nil || disk.IOThread != (controller.IOThread != 0) {
			return fmt.Errorf("Native VirtIO SCSI disk and controller IOThread policy differ")
		}
	}
	return nil
}

// Digest returns the canonical JSON identity of one validated Native config.
func (config NativeConfig) Digest() (string, error) {
	if err := config.Validate(); err != nil {
		return "", err
	}
	raw, err := json.Marshal(config)
	if err != nil {
		return "", err
	}
	digest := sha256.Sum256(raw)
	return "sha256:" + hex.EncodeToString(digest[:]), nil
}

// ValidateChangeFrom limits the generic configuration Operation to fields the
// Native Provider can replace as one domain definition today. Disks, NICs,
// QoS, security, initialization, compatibility evidence, and guest ABI fields
// with dedicated workflows cannot hitchhike through this endpoint.
func (config NativeConfig) ValidateChangeFrom(current NativeConfig) error {
	if config.Validate() != nil || current.Validate() != nil ||
		config.SchemaVersion != current.SchemaVersion || config.Machine != current.Machine ||
		config.Resources.Management != current.Resources.Management ||
		!reflect.DeepEqual(config.CPU, current.CPU) ||
		config.Firmware != current.Firmware ||
		config.Boot.Management != current.Boot.Management ||
		config.Balloon != current.Balloon || config.GuestAgent.Management != current.GuestAgent.Management ||
		config.OSInit != current.OSInit || !reflect.DeepEqual(config.HyperV, current.HyperV) ||
		!reflect.DeepEqual(config.Controllers, current.Controllers) || config.Console != current.Console ||
		config.Security != current.Security ||
		!reflect.DeepEqual(config.Disks, current.Disks) || !reflect.DeepEqual(config.NICs, current.NICs) ||
		!reflect.DeepEqual(config.Media, current.Media) ||
		!reflect.DeepEqual(config.Unknown, current.Unknown) {
		return fmt.Errorf("Native configuration change requires a dedicated workflow")
	}
	return nil
}

// HasVirtFusionPolicies reports whether this definition is bound to its VF Host network rules.
func (config NativeConfig) HasVirtFusionPolicies() bool {
	return slices.ContainsFunc(config.NICs, func(nic NativeNICAttachment) bool {
		return nic.VirtFusionPolicyDigest != ""
	})
}

// CanReplaceDefinition reports whether the complete persistent libvirt
// definition is owned by the platform codec. Compatible and preserved
// components remain usable through their target-specific workflows, but they
// must never be rewritten as a side effect of a generic configuration change.
func (config NativeConfig) CanReplaceDefinition() bool {
	if config.Validate() != nil || config.Unknown != nil || config.HasVirtFusionPolicies() ||
		config.Machine.Management.Level != NativeManagementCanonical ||
		config.CPU.Management.Level != NativeManagementCanonical ||
		config.Resources.Management.Level != NativeManagementCanonical ||
		config.Firmware.Management.Level != NativeManagementCanonical ||
		config.Boot.Management.Level != NativeManagementCanonical ||
		config.Balloon.Management.Level != NativeManagementCanonical ||
		config.GuestAgent.Management.Level != NativeManagementCanonical ||
		config.OSInit.Management.Level != NativeManagementCanonical ||
		config.HyperV.Management.Level != NativeManagementCanonical ||
		config.Console.Management.Level != NativeManagementCanonical ||
		config.Security.Management.Level != NativeManagementCanonical {
		return false
	}
	for _, controller := range config.Controllers {
		if controller.Management.Level != NativeManagementCanonical {
			return false
		}
	}
	for _, disk := range config.Disks {
		if disk.Management.Level != NativeManagementCanonical {
			return false
		}
	}
	for _, media := range config.Media {
		if media.Management.Level != NativeManagementCanonical {
			return false
		}
	}
	for _, nic := range config.NICs {
		if nic.Management.Level != NativeManagementCanonical {
			return false
		}
	}
	return true
}

// WithPlatformAuthority adopts a fully represented configuration after its
// device conversions. VF handoff also moves VNC and confinement to Native.
func (config NativeConfig) WithPlatformAuthority(before NativeConfig) (NativeConfig, error) {
	if config.Validate() != nil || config.Unknown != nil || config.HasVirtFusionPolicies() {
		return NativeConfig{}, fmt.Errorf("Native Provider configuration is not fully represented")
	}
	canonical := config.Clone()
	management := NativeManagement{Level: NativeManagementCanonical}
	canonical.Machine.Management = management
	canonical.CPU.Management = management
	canonical.Resources.Management = management
	canonical.Firmware.Management = management
	canonical.Boot.Management = management
	canonical.Balloon.Management = management
	canonical.GuestAgent.Management = management
	canonical.OSInit.Management = management
	canonical.HyperV.Management = management
	canonical.HyperV.Features = EnabledHyperVFeatures(canonical.HyperV.Features)
	if before.HasVirtFusionPolicies() {
		canonical.Console.Access = "panel_proxy"
		canonical.Security.Isolation = "svirt_required"
	}
	canonical.Console.Management = management
	canonical.Security.Management = management
	for index := range canonical.Controllers {
		canonical.Controllers[index].Management = management
	}
	for index := range canonical.Disks {
		canonical.Disks[index].Management = management
	}
	for index := range canonical.Media {
		canonical.Media[index].Management = management
	}
	for index := range canonical.NICs {
		canonical.NICs[index].Management = management
	}
	if canonical.Validate() != nil {
		return NativeConfig{}, fmt.Errorf("Native Provider configuration cannot be managed safely")
	}
	return canonical, nil
}

// Validate checks the management level and its compatibility reason.
func (management NativeManagement) Validate() error {
	switch management.Level {
	case NativeManagementCanonical:
		if management.Reason != "" {
			return fmt.Errorf("canonical Native configuration cannot have a compatibility reason")
		}
	case NativeManagementCompatible, NativeManagementPreservedOnly:
		if !nativeConfigTokenPattern.MatchString(management.Reason) {
			return fmt.Errorf("Native compatibility reason is invalid")
		}
	default:
		return fmt.Errorf("Native management level is invalid")
	}
	return nil
}

func (machine NativeMachineABI) validate() error {
	if machine.Management.Validate() != nil {
		return fmt.Errorf("Native machine ABI is invalid")
	}
	// A running definition pins its existing ABI. Only new placements select
	// a machine from the provisioning catalogue.
	if machine.Management.Level == NativeManagementCanonical &&
		(machine.Architecture != "x86_64" && machine.Architecture != "aarch64" || machine.Machine == "") ||
		machine.Architecture != "" && !nativeConfigTokenPattern.MatchString(machine.Architecture) ||
		machine.Machine != "" && !nativeConfigTokenPattern.MatchString(machine.Machine) {
		return fmt.Errorf("Native machine ABI is invalid")
	}
	return nil
}

func (cpu NativeCPUProfile) validate(maximum uint32) error {
	if cpu.Management.Validate() != nil || len(cpu.Features) > 128 {
		return fmt.Errorf("Native CPU profile is invalid")
	}
	switch cpu.Mode {
	case "host-model":
		if cpu.Model != "" && !nativeConfigTokenPattern.MatchString(cpu.Model) {
			return fmt.Errorf("Native host-model CPU is invalid")
		}
	case "host-passthrough", "maximum":
		if cpu.Model != "" {
			return fmt.Errorf("Native host CPU mode cannot fix a model")
		}
	case "custom":
		if !nativeConfigTokenPattern.MatchString(cpu.Model) ||
			cpu.Management.Level == NativeManagementCanonical && !nativeCPUFeaturesSorted(cpu.Features) {
			return fmt.Errorf("Native custom CPU model is invalid")
		}
	default:
		if cpu.Management.Level == NativeManagementCanonical || cpu.Mode != "" && !nativeConfigTokenPattern.MatchString(cpu.Mode) ||
			cpu.Model != "" && !nativeConfigTokenPattern.MatchString(cpu.Model) {
			return fmt.Errorf("Native CPU mode is invalid")
		}
	}
	for _, feature := range cpu.Features {
		if !nativeConfigTokenPattern.MatchString(feature.Name) ||
			feature.Policy != "" && !nativeConfigTokenPattern.MatchString(feature.Policy) ||
			cpu.Management.Level == NativeManagementCanonical &&
				(feature.Policy != "require" && feature.Policy != "disable") {
			return fmt.Errorf("Native CPU feature is invalid")
		}
	}
	return cpu.Topology.validate(maximum)
}

// CompareNativeCPUFeatures orders imported and read-back libvirt CPU features.
func CompareNativeCPUFeatures(left, right NativeCPUFeature) int {
	if order := strings.Compare(left.Name, right.Name); order != 0 {
		return order
	}
	return strings.Compare(left.Policy, right.Policy)
}

func nativeCPUFeaturesSorted(features []NativeCPUFeature) bool {
	for index := 1; index < len(features); index++ {
		if CompareNativeCPUFeatures(features[index-1], features[index]) >= 0 {
			return false
		}
	}
	return true
}

func (topology NativeCPUTopology) validate(maximum uint32) error {
	if topology == (NativeCPUTopology{}) {
		return nil
	}
	if topology.Sockets == 0 || topology.Cores == 0 || topology.Threads == 0 {
		return fmt.Errorf("Native CPU topology is incomplete")
	}
	dies, clusters := topology.Dies, topology.Clusters
	if dies == 0 {
		dies = 1
	}
	if clusters == 0 {
		clusters = 1
	}
	product := uint64(topology.Sockets) * uint64(dies) * uint64(clusters) *
		uint64(topology.Cores) * uint64(topology.Threads)
	if product == 0 || product > 1024 || product != uint64(maximum) {
		return fmt.Errorf("Native CPU topology does not match the maximum vCPU count")
	}
	return nil
}

func (firmware NativeFirmwarePolicy) validate() error {
	if firmware.Management.Validate() != nil ||
		firmware.Type != "" && !nativeConfigTokenPattern.MatchString(firmware.Type) ||
		firmware.Management.Level == NativeManagementCanonical && firmware.Type == "" ||
		firmware.Management.Level == NativeManagementCanonical && firmware.Type != "bios" && firmware.Type != "uefi" ||
		firmware.Type == "bios" && firmware.SecureBoot ||
		firmware.TPMModel != "" && !nativeConfigTokenPattern.MatchString(firmware.TPMModel) ||
		firmware.TPMVersion != "" && !nativeConfigTokenPattern.MatchString(firmware.TPMVersion) ||
		firmware.Management.Level == NativeManagementCanonical && firmware.TPMModel != "" &&
			firmware.TPMModel != "tpm-tis" && firmware.TPMModel != "tpm-crb" ||
		firmware.Management.Level == NativeManagementCanonical && firmware.TPMVersion != "" &&
			firmware.TPMVersion != "1.2" && firmware.TPMVersion != "2.0" {
		return fmt.Errorf("Native firmware policy is invalid")
	}
	return nil
}

func (boot NativeBootPolicy) validate() error {
	if boot.Management.Validate() != nil || len(boot.Order) > 16 ||
		len(boot.Order) == 0 && boot.Management.Level == NativeManagementCanonical ||
		boot.Management.Level == NativeManagementCanonical && len(boot.Order) > 3 {
		return fmt.Errorf("Native boot policy is invalid")
	}
	seen := make(map[NativeBootDevice]struct{}, len(boot.Order))
	for _, device := range boot.Order {
		if boot.Management.Level == NativeManagementCanonical &&
			device != NativeBootSystemDisk && device != NativeBootMedia && device != NativeBootNetwork ||
			boot.Management.Level != NativeManagementCanonical && !nativeConfigTokenPattern.MatchString(string(device)) {
			return fmt.Errorf("Native boot device is invalid")
		}
		if _, exists := seen[device]; exists {
			return fmt.Errorf("Native boot device is duplicated")
		}
		seen[device] = struct{}{}
	}
	if _, exists := seen[NativeBootSystemDisk]; !exists && boot.Management.Level == NativeManagementCanonical {
		return fmt.Errorf("Native boot policy omits the system disk")
	}
	return nil
}

func (policy NativeBalloonPolicy) validate(memory Bytes) error {
	if policy.TargetingPolicy != "disabled" && policy.TargetingPolicy != "fixed_minimum" ||
		policy.Management.Validate() != nil || policy.Enabled != (policy.TargetingPolicy == "fixed_minimum") ||
		!policy.Enabled && policy.MinimumBytes != 0 || policy.Enabled &&
		(policy.MinimumBytes < 16<<20 || policy.MinimumBytes > memory || uint64(policy.MinimumBytes)%(1<<20) != 0) {
		return fmt.Errorf("Native balloon policy is invalid")
	}
	return nil
}

func (policy NativeOSInitPolicy) validate() error {
	if policy.Management.Validate() != nil {
		return fmt.Errorf("Native OS initialization management is invalid")
	}
	if policy.Kind == "linux_cloud_init" && policy.DataSource == "nocloud" ||
		policy.Kind == "windows_config_drive" && policy.DataSource == "config_drive_v2" ||
		policy.Kind == "none" && policy.DataSource == "none" {
		return nil
	}
	if policy.Management.Level != NativeManagementCanonical &&
		nativeConfigTokenPattern.MatchString(policy.Kind) && nativeConfigTokenPattern.MatchString(policy.DataSource) {
		return nil
	}
	return fmt.Errorf("Native OS initialization policy is invalid")
}

func (policy NativeHyperVPolicy) validate() error {
	if policy.Management.Validate() != nil || len(policy.Features) > 64 || !policy.Enabled && len(policy.Features) != 0 {
		return fmt.Errorf("Native Hyper-V policy is invalid")
	}
	return validateTokens(policy.Features)
}

// EnabledHyperVFeatures projects libvirt's name:state observations onto the
// sorted feature names used by the managed configuration.
func EnabledHyperVFeatures(features []string) []string {
	var enabled []string
	for _, feature := range features {
		name, state, specified := strings.Cut(feature, ":")
		if !specified || state == "on" {
			enabled = append(enabled, name)
		}
	}
	slices.Sort(enabled)
	return enabled
}

func validateNativeControllers(controllers []NativeController) error {
	for index, controller := range controllers {
		if controller.Management.Validate() != nil || controller.Type == "" ||
			!nativeConfigTokenPattern.MatchString(controller.Type) ||
			controller.Model != "" && !nativeConfigTokenPattern.MatchString(controller.Model) ||
			controller.IOThread > 1024 || controller.IOThread != 0 &&
			(controller.Type != "scsi" || controller.Model != "virtio-scsi") ||
			controller.Address != "" && !nativeConfigAddressPattern.MatchString(controller.Address) {
			return fmt.Errorf("Native controller is invalid")
		}
		if index > 0 && compareNativeController(controllers[index-1], controller) >= 0 {
			return fmt.Errorf("Native controllers are not canonical")
		}
		if index > 0 && controllers[index-1].Type == controller.Type && controllers[index-1].Index == controller.Index {
			return fmt.Errorf("Native controller is duplicated")
		}
	}
	return nil
}

func compareNativeController(left, right NativeController) int {
	if compared := strings.Compare(left.Type, right.Type); compared != 0 {
		return compared
	}
	if left.Index < right.Index {
		return -1
	}
	if left.Index > right.Index {
		return 1
	}
	return strings.Compare(left.Address, right.Address)
}

func validateNativeDisks(disks []NativeDiskAttachment) error {
	seenID, seenTarget := make(map[string]struct{}, len(disks)), make(map[string]struct{}, len(disks))
	system, cloudInit := 0, 0
	for index, disk := range disks {
		if disk.Validate() != nil || index > 0 && disks[index-1].DeviceIndex >= disk.DeviceIndex {
			return fmt.Errorf("Native disk attachment is invalid")
		}
		switch disk.Role {
		case "system":
			system++
		case "data":
		case "cloud_init":
			cloudInit++
		}
		if _, exists := seenID[disk.VolumeID]; exists {
			return fmt.Errorf("Native Volume is duplicated")
		}
		if disk.Target != "" {
			if _, exists := seenTarget[disk.Target]; exists {
				return fmt.Errorf("Native disk target is duplicated")
			}
			seenTarget[disk.Target] = struct{}{}
		}
		seenID[disk.VolumeID] = struct{}{}
	}
	if system != 1 || cloudInit > 1 {
		return fmt.Errorf("Native system disk layout is invalid")
	}
	return nil
}

func countNativeDiskRole(disks []NativeDiskAttachment, role string) int {
	count := 0
	for _, disk := range disks {
		if disk.Role == role {
			count++
		}
	}
	return count
}

func validateNativeNICs(nics []NativeNICAttachment) error {
	seenID, seenMAC, seenTarget := make(map[NICID]struct{}, len(nics)),
		make(map[string]struct{}, len(nics)), make(map[string]struct{}, len(nics))
	for index, nic := range nics {
		if nic.Validate() != nil || index > 0 && nics[index-1].DeviceIndex >= nic.DeviceIndex {
			return fmt.Errorf("Native NIC attachment is invalid")
		}
		if _, exists := seenID[nic.NICID]; exists {
			return fmt.Errorf("Native NIC identity is duplicated")
		}
		if _, exists := seenMAC[nic.MAC]; exists {
			return fmt.Errorf("Native NIC MAC is duplicated")
		}
		if nic.Target != "" {
			if _, exists := seenTarget[nic.Target]; exists {
				return fmt.Errorf("Native NIC target is duplicated")
			}
			seenTarget[nic.Target] = struct{}{}
		}
		seenID[nic.NICID], seenMAC[nic.MAC] = struct{}{}, struct{}{}
	}
	return nil
}

func validateNativeMedia(media []NativeMediaAttachment) error {
	for index, attachment := range media {
		if attachment.Validate() != nil {
			return fmt.Errorf("Native media attachment is invalid")
		}
		key := attachment.Bus + ":" + attachment.Device + ":" + attachment.Address
		if index > 0 {
			previous := media[index-1]
			previousKey := previous.Bus + ":" + previous.Device + ":" + previous.Address
			if previousKey >= key {
				return fmt.Errorf("Native media attachments are not canonical")
			}
		}
	}
	return nil
}

func validNativeObjectPath(value string) bool {
	if value == "" || len(value) > 1024 || strings.HasPrefix(value, "/") ||
		strings.Contains(value, "//") || strings.ContainsAny(value, "\x00\r\n") {
		return false
	}
	for part := range strings.SplitSeq(value, "/") {
		if part == "" || part == "." || part == ".." || !nativeConfigTokenPattern.MatchString(part) {
			return false
		}
	}
	return true
}

func validNativeDigest(value string) bool {
	return strings.HasPrefix(value, "sha256:") && len(value) == 71
}

func (policy NativeConsolePolicy) validate() error {
	if policy.Management.Validate() != nil ||
		policy.Protocol != "" && !nativeConfigTokenPattern.MatchString(policy.Protocol) ||
		policy.Access != "" && !nativeConfigTokenPattern.MatchString(policy.Access) ||
		policy.Video != "" && !nativeConfigTokenPattern.MatchString(policy.Video) ||
		policy.Management.Level == NativeManagementCanonical &&
			(policy.Protocol != "vnc" || policy.Access != "panel_proxy" || policy.Video != "virtio" && policy.Video != "vga") {
		return fmt.Errorf("Native Console policy is invalid")
	}
	return nil
}

func (policy NativeSecurityPolicy) validate() error {
	if policy.Management.Validate() != nil || !nativeConfigTokenPattern.MatchString(policy.Isolation) ||
		!nativeConfigTokenPattern.MatchString(policy.NICPolicy) ||
		policy.Management.Level == NativeManagementCanonical &&
			(policy.Isolation != "svirt_required" || policy.NICPolicy != "effective_nic_policy") {
		return fmt.Errorf("Native security policy is invalid")
	}
	return nil
}

func validateTokens(values []string) error {
	for index, value := range values {
		if !nativeConfigTokenPattern.MatchString(value) || index > 0 && values[index-1] >= value {
			return fmt.Errorf("Native configuration token set is invalid")
		}
	}
	return nil
}
