package domain

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"
)

// ProvisioningProfileID is the stable identity of a provisioning template.
type ProvisioningProfileID string

// ProvisioningProfileRevisionID identifies one immutable published profile revision.
type ProvisioningProfileRevisionID string

// ImageRevisionID identifies immutable catalog content.
type ImageRevisionID string

// NetworkID identifies a platform Network/IPAM domain.
type NetworkID string

// StoragePoolID identifies a stable PVE inventory storage reference.
type StoragePoolID string

// StorageLocationID identifies one Host-local Native storage root verified by
// the Node. It is deliberately distinct from a PVE storage ID.
type StorageLocationID string

// NativeCloudInitVolumeSize is fixed platform overhead for the NoCloud seed.
// It is not a customer data-disk entitlement and cannot be configured per profile.
const NativeCloudInitVolumeSize Bytes = 4 << 20

// PVEMigrationTagPrefix reserves backend receipts from ordinary machine tags.
const PVEMigrationTagPrefix = "virtoka_migration_"

// CPUTypePortableV2AES is the product CPU ABI shared by PVE and Native QEMU.
// Provider adapters compile it to their local spelling and feature policy.
const CPUTypePortableV2AES = "portable-v2-aes"

// ProvisioningProfileLifecycle describes whether a profile accepts new revisions or assignments.
type ProvisioningProfileLifecycle string

const (
	ProvisioningProfileLifecycleActive  ProvisioningProfileLifecycle = "active"
	ProvisioningProfileLifecycleRetired ProvisioningProfileLifecycle = "retired"
)

// ProvisioningProfile is a stable provisioning template identity.
type ProvisioningProfile struct {
	ID        ProvisioningProfileID        `json:"id"`
	Name      string                       `json:"name"`
	Lifecycle ProvisioningProfileLifecycle `json:"lifecycle"`
	CreatedAt time.Time                    `json:"created_at"`
	UpdatedAt time.Time                    `json:"updated_at"`
}

// ProvisioningProfileDraft is mutable through optimistic revision checks.
type ProvisioningProfileDraft struct {
	ProfileID ProvisioningProfileID   `json:"profile_id"`
	Spec      ProvisioningProfileSpec `json:"spec"`
	Revision  uint64                  `json:"revision"`
	UpdatedAt time.Time               `json:"updated_at"`
	UpdatedBy string                  `json:"updated_by"`
}

// QEMUSpec contains semantics shared by PVE and Native QEMU.
type QEMUSpec struct {
	Description string   `json:"description,omitempty"`
	Tags        []string `json:"tags,omitempty"`
	VCPUs       uint32   `json:"vcpus"`
	MemoryBytes Bytes    `json:"memory_bytes"`
	CPUType     string   `json:"cpu_type"`
	OnBoot      bool     `json:"on_boot"`
	GuestAgent  bool     `json:"guest_agent"`
}

// QEMUHardwarePolicy fixes the provider-independent virtual hardware selected
// by a delivery profile. Native additionally pins an exact machine ABI.
type QEMUHardwarePolicy struct {
	MachineFamily string         `json:"machine_family" jsonschema:"enum=q35,enum=i440fx,enum=virt"`
	Balloon       bool           `json:"balloon"`
	SystemDisk    QEMUDiskPolicy `json:"system_disk"`
}

// Validate checks common QEMU syntax. Provider and Host capabilities are
// checked when a profile is resolved and again before dispatch.
func (policy QEMUHardwarePolicy) Validate() error {
	if !ValidQEMUMachineFamily(policy.MachineFamily) || policy.SystemDisk.Validate() != nil {
		return fmt.Errorf("QEMU hardware policy is invalid")
	}
	return nil
}

// PVEQEMUSpec contains QEMU configuration materialized by the PVE adapter.
type PVEQEMUSpec struct {
	QEMU     QEMUSpec            `json:"qemu"`
	Hardware *QEMUHardwarePolicy `json:"hardware,omitzero"`
}

// PVELXCSpec contains LXC configuration without pretending it is QEMU.
type PVELXCSpec struct {
	Description string   `json:"description,omitempty"`
	Tags        []string `json:"tags,omitempty"`
	Cores       uint32   `json:"cores"`
	MemoryBytes Bytes    `json:"memory_bytes"`
	SwapBytes   Bytes    `json:"swap_bytes"`
	OnBoot      bool     `json:"on_boot"`
}

// NativeQEMUSpec contains Native-only QEMU configuration.
type NativeQEMUSpec struct {
	QEMU         QEMUSpec           `json:"qemu"`
	Architecture string             `json:"architecture"`
	Machine      string             `json:"machine"`
	Hardware     QEMUHardwarePolicy `json:"hardware"`
	BootOrder    []NativeBootDevice `json:"boot_order"`
}

// QEMUDiskPolicy is the common system-disk attachment contract. Backend
// storage identity and image format deliberately remain in the storage model.
type QEMUDiskPolicy struct {
	Bus      string `json:"bus" jsonschema:"enum=virtio,enum=scsi,enum=sata"`
	Cache    string `json:"cache" jsonschema:"enum=none,enum=writeback,enum=writethrough,enum=directsync,enum=unsafe"`
	IO       string `json:"io" jsonschema:"enum=threads,enum=native,enum=io_uring"`
	Discard  bool   `json:"discard"`
	SSD      bool   `json:"ssd"`
	IOThread bool   `json:"io_thread"`
}

// Validate accepts the deliberately small intersection supported by PVE and
// managed libvirt hosts. Capability checks narrow it further per Host.
func (policy QEMUDiskPolicy) Validate() error {
	if policy.Bus != "virtio" && policy.Bus != "scsi" && policy.Bus != "sata" {
		return fmt.Errorf("QEMU disk bus is invalid")
	}
	if policy.SSD && policy.Bus == "virtio" {
		return fmt.Errorf("QEMU SSD emulation requires SCSI or SATA")
	}
	if policy.IOThread && policy.Bus != "virtio" && policy.Bus != "scsi" {
		return fmt.Errorf("QEMU disk I/O thread requires virtio or SCSI")
	}
	return policy.IOPolicy().Validate()
}

// IOPolicy projects the storage behavior used by Native qualification and
// runtime volume operations.
func (policy QEMUDiskPolicy) IOPolicy() NativeDiskPolicy {
	return NativeDiskPolicy{Cache: policy.Cache, IO: policy.IO, Discard: policy.Discard}
}

// NativeDiskPolicy fixes the QEMU file-cache and asynchronous I/O contract
// selected from a qualified StorageLocation. Performance is not inferred from
// the engine name; the immutable Profile records the administrator's choice.
type NativeDiskPolicy struct {
	Cache   string `json:"cache" jsonschema:"enum=none,enum=writeback,enum=writethrough,enum=directsync,enum=unsafe"`
	IO      string `json:"io" jsonschema:"enum=threads,enum=native,enum=io_uring"`
	Discard bool   `json:"discard"`
}

// Validate accepts only QEMU combinations with defined cache/direct-I/O
// semantics. StorageLocation support is checked separately when publishing.
func (policy NativeDiskPolicy) Validate() error {
	if policy.IO == "" {
		return fmt.Errorf("native disk I/O engine is required")
	}
	return policy.ValidateExisting()
}

// ValidateExisting preserves an omitted libvirt I/O engine on existing disks.
func (policy NativeDiskPolicy) ValidateExisting() error {
	switch policy.Cache {
	case "none", "writeback", "writethrough", "directsync", "unsafe":
	default:
		return fmt.Errorf("native disk cache policy is invalid")
	}
	switch policy.IO {
	case "", "threads", "io_uring":
	case "native":
		if policy.Cache != "none" && policy.Cache != "directsync" {
			return fmt.Errorf("native I/O requires direct cache mode")
		}
	default:
		return fmt.Errorf("native disk I/O engine is invalid")
	}
	return nil
}

// NativeBootDevice is one allowlisted firmware boot class.
type NativeBootDevice string

const (
	NativeBootSystemDisk NativeBootDevice = "system_disk"
	NativeBootMedia      NativeBootDevice = "media"
	NativeBootNetwork    NativeBootDevice = "network"
)

// DataDiskSpec is one blank operation-owned data Volume in the profile's pool.
type DataDiskSpec struct {
	SizeBytes Bytes         `json:"size_bytes"`
	QoS       BlockIOPolicy `json:"qos"`
}

// ServerSpec is the typed PVE source-of-truth configuration. Native runtime
// configuration uses NativeConfig and never enters this projection.
type ServerSpec struct {
	Kind    ServerKind   `json:"kind"`
	Name    string       `json:"name"`
	PVEQEMU *PVEQEMUSpec `json:"pve_qemu,omitzero"`
	PVELXC  *PVELXCSpec  `json:"pve_lxc,omitzero"`
}

// Validate checks one typed desired Server configuration independently of
// provisioning resources such as image, storage, or network attachments.
func (spec ServerSpec) Validate() error {
	if err := ValidateServerName(spec.Name); err != nil {
		return err
	}
	if spec.Kind != ServerKindPVEQEMU && spec.Kind != ServerKindPVELXC {
		return fmt.Errorf("PVE server kind is invalid")
	}
	return spec.Template().Validate()
}

// ServerTemplate is reusable delivery configuration. Instance identity is
// deliberately supplied by ProvisionServerIntent, never frozen in a Profile.
type ServerTemplate struct {
	Kind       ServerKind      `json:"kind"`
	PVEQEMU    *PVEQEMUSpec    `json:"pve_qemu,omitzero"`
	PVELXC     *PVELXCSpec     `json:"pve_lxc,omitzero"`
	NativeQEMU *NativeQEMUSpec `json:"native_qemu,omitzero"`
}

// Validate checks one typed reusable machine template.
func (template ServerTemplate) Validate() error {
	bodies := 0
	if template.PVEQEMU != nil {
		bodies++
	}
	if template.PVELXC != nil {
		bodies++
	}
	if template.NativeQEMU != nil {
		bodies++
	}
	if bodies != 1 ||
		template.Kind == ServerKindPVEQEMU && template.PVEQEMU == nil ||
		template.Kind == ServerKindPVELXC && template.PVELXC == nil ||
		template.Kind == ServerKindNativeQEMU && template.NativeQEMU == nil {
		return fmt.Errorf("server template must contain exactly one matching body")
	}
	switch template.Kind {
	case ServerKindPVEQEMU:
		if err := validateQEMU(template.PVEQEMU.QEMU); err != nil {
			return err
		}
		if template.PVEQEMU.Hardware != nil {
			return template.PVEQEMU.Hardware.Validate()
		}
		return nil
	case ServerKindPVELXC:
		container := template.PVELXC
		if container.Cores == 0 || container.Cores > 1024 ||
			container.MemoryBytes < 16<<20 || container.MemoryBytes > 1<<50 || uint64(container.MemoryBytes)%(1<<20) != 0 ||
			container.SwapBytes > 1<<50 || uint64(container.SwapBytes)%(1<<20) != 0 {
			return fmt.Errorf("LXC cores and memory must be positive")
		}
		return validateDescriptionAndTags(container.Description, container.Tags)
	case ServerKindNativeQEMU:
		if err := validateQEMU(template.NativeQEMU.QEMU); err != nil {
			return err
		}
		if err := template.NativeQEMU.Hardware.Validate(); err != nil {
			return err
		}
		if !ValidNativeMachine(template.NativeQEMU.Architecture, template.NativeQEMU.Machine) {
			return fmt.Errorf("native machine ABI is not allowed")
		}
		if len(template.NativeQEMU.BootOrder) == 0 || len(template.NativeQEMU.BootOrder) > 2 {
			return fmt.Errorf("native boot policy is invalid")
		}
		for index, device := range template.NativeQEMU.BootOrder {
			if device != NativeBootSystemDisk && device != NativeBootMedia {
				return fmt.Errorf("native boot device is not allowed")
			}
			if index > 0 && template.NativeQEMU.BootOrder[index-1] == device {
				return fmt.Errorf("native boot device is duplicated")
			}
		}
		if !slices.Contains(template.NativeQEMU.BootOrder, NativeBootSystemDisk) {
			return fmt.Errorf("native boot order must include the system disk")
		}
		return nil
	default:
		return fmt.Errorf("server kind is invalid")
	}
}

// Template removes per-Server identity from a complete desired configuration.
func (spec ServerSpec) Template() ServerTemplate {
	return ServerTemplate{Kind: spec.Kind, PVEQEMU: spec.PVEQEMU, PVELXC: spec.PVELXC}
}

// PVESpec combines a reusable PVE template with a concrete Server name.
// Native profiles materialize NativeConfig through their dedicated builder.
func (template ServerTemplate) PVESpec(name string) (ServerSpec, error) {
	if template.Kind != ServerKindPVEQEMU && template.Kind != ServerKindPVELXC {
		return ServerSpec{}, fmt.Errorf("Native template cannot produce a PVE configuration")
	}
	spec := ServerSpec{Kind: template.Kind, Name: name, PVEQEMU: template.PVEQEMU,
		PVELXC: template.PVELXC}
	if err := spec.Validate(); err != nil {
		return ServerSpec{}, err
	}
	return spec, nil
}

// ProvisioningProfileSpec describes how to deliver a Server, not its commercial entitlement.
type ProvisioningProfileSpec struct {
	ProviderKind    ProviderKind            `json:"provider_kind"`
	Server          ServerTemplate          `json:"server"`
	ImageRevision   ImageRevisionID         `json:"image_revision_id"`
	Networks        []NetworkAttachmentSpec `json:"networks"`
	StoragePool     StoragePoolID           `json:"storage_pool_id,omitempty"`
	StorageLocation StorageLocationID       `json:"storage_location_id,omitempty"`
	SystemDiskSize  Bytes                   `json:"system_disk_size"`
	SystemDiskQoS   BlockIOPolicy           `json:"system_disk_qos"`
	DataDisks       []DataDiskSpec          `json:"data_disks,omitempty"`
}

// StorageRef returns the Provider-discriminated storage selected by this
// validated Profile revision.
func (spec ProvisioningProfileSpec) StorageRef() StorageRef {
	return StorageRef{PoolID: spec.StoragePool, LocationID: spec.StorageLocation}
}

// NetworkAttachmentSpec fixes IPAM and policy decisions in an immutable
// delivery revision instead of making provisioning rediscover them.
type NetworkAttachmentSpec struct {
	NetworkID              NetworkID     `json:"network_id"`
	IPv4PrefixID           string        `json:"ipv4_prefix_id,omitempty"`
	IPv6PrefixID           string        `json:"ipv6_prefix_id,omitempty"`
	IPv6DelegationPrefixID string        `json:"ipv6_delegation_prefix_id,omitempty"`
	Firewall               bool          `json:"firewall"`
	Rate                   NICRatePolicy `json:"rate"`
}

// WithinQoS checks actual immutable delivery settings against the Plan's
// administrative ceilings. It does not reinterpret physical entitlements.
func (spec ProvisioningProfileSpec) WithinQoS(limits QoSLimits) bool {
	if !spec.SystemDiskQoS.Within(limits.BlockIO) {
		return false
	}
	for _, attachment := range spec.Networks {
		if !attachment.Rate.Within(limits.NIC) {
			return false
		}
	}
	for _, disk := range spec.DataDisks {
		if !disk.QoS.Within(limits.BlockIO) {
			return false
		}
	}
	return true
}

// Resources returns the placement request for a validated profile. Validation
// bounds the sum to sixteen disks of at most 1 PiB and requires a matching body.
// Plan limits are checked against this value before any backend call.
func (spec ProvisioningProfileSpec) Resources() ResourceLimits {
	storage := spec.SystemDiskSize
	for _, disk := range spec.DataDisks {
		storage += disk.SizeBytes
	}
	resources := ResourceLimits{
		StorageBytes: storage,
		NICs:         uint16(len(spec.Networks)),
	}
	switch spec.Server.Kind {
	case ServerKindPVEQEMU:
		resources.VCPUs = spec.Server.PVEQEMU.QEMU.VCPUs
		resources.MemoryBytes = spec.Server.PVEQEMU.QEMU.MemoryBytes
	case ServerKindPVELXC:
		resources.VCPUs = spec.Server.PVELXC.Cores
		resources.MemoryBytes = spec.Server.PVELXC.MemoryBytes
	case ServerKindNativeQEMU:
		resources.VCPUs = spec.Server.NativeQEMU.QEMU.VCPUs
		resources.MemoryBytes = spec.Server.NativeQEMU.QEMU.MemoryBytes
	}
	return resources
}

// Validate checks the discriminated Provider delivery contract.
func (spec ProvisioningProfileSpec) Validate() error {
	if err := spec.ValidateDelivery(); err != nil {
		return err
	}
	seen := make(map[NetworkID]bool, len(spec.Networks))
	for _, nic := range spec.Networks {
		if seen[nic.NetworkID] {
			return fmt.Errorf("network IDs must be non-empty and unique")
		}
		seen[nic.NetworkID] = true
	}
	return nil
}

// ValidateDelivery validates the resolved guest layout. Existing NICs may share a network.
func (spec ProvisioningProfileSpec) ValidateDelivery() error {
	if spec.ProviderKind != ProviderKindPVE && spec.ProviderKind != ProviderKindNativeQEMU {
		return fmt.Errorf("provider kind is invalid")
	}
	if spec.Server.Kind.ProviderKind() != spec.ProviderKind {
		return fmt.Errorf("server kind does not match provider kind")
	}
	if err := spec.Server.Validate(); err != nil {
		return err
	}
	if spec.ImageRevision == "" || spec.SystemDiskSize == 0 {
		return fmt.Errorf("image revision and system disk size are required")
	}
	if err := spec.SystemDiskQoS.Validate(); err != nil {
		return err
	}
	if spec.Server.Kind == ServerKindPVEQEMU && spec.Server.PVEQEMU.Hardware == nil {
		return fmt.Errorf("PVE QEMU profile hardware policy is required")
	}
	if spec.ProviderKind == ProviderKindPVE && (spec.StoragePool == "" || spec.StorageLocation != "") {
		return fmt.Errorf("PVE profile requires exactly one storage pool")
	}
	if spec.ProviderKind == ProviderKindNativeQEMU && (spec.StorageLocation == "" || spec.StoragePool != "") {
		return fmt.Errorf("Native profile requires exactly one storage location")
	}
	if len(spec.Networks) == 0 || len(spec.Networks) > 8 {
		return fmt.Errorf("one to eight networks are required")
	}
	if len(spec.DataDisks) > 15 || spec.ProviderKind == ProviderKindPVE && len(spec.DataDisks) != 0 {
		return fmt.Errorf("data disk layout is unsupported")
	}
	totalStorage := uint64(spec.SystemDiskSize)
	for _, disk := range spec.DataDisks {
		if disk.SizeBytes < 1<<20 || disk.SizeBytes > 1<<50 || uint64(disk.SizeBytes)%(1<<20) != 0 ||
			^uint64(0)-totalStorage < uint64(disk.SizeBytes) || disk.QoS.Validate() != nil {
			return fmt.Errorf("data disk size is invalid")
		}
		totalStorage += uint64(disk.SizeBytes)
	}
	for _, attachment := range spec.Networks {
		if attachment.NetworkID == "" || len(attachment.IPv4PrefixID) > 160 ||
			len(attachment.IPv6PrefixID) > 160 || len(attachment.IPv6DelegationPrefixID) > 160 ||
			attachment.Rate.Validate() != nil {
			return fmt.Errorf("network attachment is invalid")
		}
		if attachment.IPv6DelegationPrefixID != "" &&
			(attachment.IPv6PrefixID == "" || spec.ProviderKind != ProviderKindNativeQEMU) {
			return fmt.Errorf("IPv6 prefix delegation requires a Native IPv6 next-hop address")
		}
		if rate, ok := attachment.Rate.SymmetricAverage(); spec.ProviderKind == ProviderKindPVE &&
			(!ok || uint64(rate)%1_000 != 0) {
			return fmt.Errorf("PVE network rate must be a symmetric whole decimal kbps value")
		}
	}
	if spec.SystemDiskSize > 1<<50 || uint64(spec.SystemDiskSize)%(1<<20) != 0 {
		return fmt.Errorf("system disk size must be MiB-aligned and at most 1 PiB")
	}
	if spec.Server.Kind == ServerKindPVELXC && spec.SystemDiskQoS != (BlockIOPolicy{}) {
		return fmt.Errorf("PVE LXC system disk QoS is unsupported")
	}
	if spec.Server.Kind == ServerKindPVEQEMU &&
		(uint64(spec.SystemDiskQoS.ReadBPS)%(128<<10) != 0 ||
			uint64(spec.SystemDiskQoS.WriteBPS)%(128<<10) != 0) {
		return fmt.Errorf("PVE QEMU system disk bandwidth must be 128 KiB/s-aligned")
	}
	return nil
}

func validateQEMU(spec QEMUSpec) error {
	if spec.VCPUs == 0 || spec.VCPUs > 1024 || spec.MemoryBytes < 16<<20 ||
		spec.MemoryBytes > 1<<50 || uint64(spec.MemoryBytes)%(1<<20) != 0 || !ValidCPUType(spec.CPUType) {
		return fmt.Errorf("QEMU vCPU and memory must be positive")
	}
	return validateDescriptionAndTags(spec.Description, spec.Tags)
}

func validateDescriptionAndTags(description string, tags []string) error {
	if len(description) > 1024 || strings.ContainsAny(description, "\x00\r") {
		return fmt.Errorf("machine description is invalid")
	}
	if len(tags) > 32 {
		return fmt.Errorf("at most 32 tags are allowed")
	}
	seen := make(map[string]struct{}, len(tags))
	for _, tag := range tags {
		if !machineTagPattern.MatchString(tag) || strings.HasPrefix(tag, PVEMigrationTagPrefix) {
			return fmt.Errorf("tag is invalid")
		}
		if _, exists := seen[tag]; exists {
			return fmt.Errorf("tag is duplicated")
		}
		seen[tag] = struct{}{}
	}
	return nil
}

// ValidateServerName checks the shared backend-safe Server identity accepted at provisioning.
func ValidateServerName(name string) error {
	if !machineNamePattern.MatchString(name) {
		return fmt.Errorf("machine name is invalid")
	}
	return nil
}

var (
	machineNamePattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9.-]{0,62}$`)
	machineTagPattern  = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,63}$`)
	cpuTypePattern     = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.+-]{0,127}$`)
)

// ValidCPUType checks the PVE/QEMU CPU type vocabulary shared by PVE and
// Native profiles. Provider probes decide which valid names are available.
func ValidCPUType(value string) bool {
	return cpuTypePattern.MatchString(value)
}

// ValidQEMUMachineFamily accepts user-facing machine families rather than
// leaking Provider-specific exact ABI names into global defaults.
func ValidQEMUMachineFamily(value string) bool {
	return value == "q35" || value == "i440fx" || value == "virt"
}

// ValidQEMUQueues keeps multiqueue defaults portable and bounded. Zero means
// Provider default; explicit values are powers of two through 64.
func ValidQEMUQueues(value uint16) bool {
	return value == 0 || value <= 64 && value&(value-1) == 0
}

// ProvisioningProfileRevision is an immutable published delivery specification.
type ProvisioningProfileRevision struct {
	ID          ProvisioningProfileRevisionID `json:"id"`
	ProfileID   ProvisioningProfileID         `json:"profile_id"`
	Number      uint64                        `json:"number"`
	Spec        ProvisioningProfileSpec       `json:"spec"`
	PublishedAt time.Time                     `json:"published_at"`
	RetiredAt   *time.Time                    `json:"retired_at,omitempty"`
}
