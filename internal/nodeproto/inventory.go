package nodeproto

import (
	"fmt"
	"net"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Ithildur/virtoka/internal/domain"
)

// InventoryRequest selects periodically audited or explicitly refreshed
// dimensions. Native status polls omit capacity and storage discovery.
type InventoryRequest struct {
	NativeStatusOnly        bool                  `json:"native_status_only,omitempty"`
	IncludeNetwork          bool                  `json:"include_network"`
	IncludePVEConfiguration bool                  `json:"include_pve_configuration"`
	NativeLocations         []NativeStorageTarget `json:"native_locations,omitempty"`
}

// MetricsRequest has no user-selectable target. A Node reports one bounded
// snapshot of locally visible Provider backends.
type MetricsRequest struct{}

// MetricBackend is the Provider-native identity observed by one Node. The
// Manager owns the mapping from this reference to a platform Server.
type MetricBackend struct {
	PVE    *domain.PVEBindingRef    `json:"pve,omitempty"`
	Native *domain.NativeBindingRef `json:"native,omitempty"`
}

// Validate checks one Provider-native backend reference for the Node profile.
func (backend MetricBackend) Validate(profile domain.NodeProfile) error {
	if (backend.PVE == nil) == (backend.Native == nil) {
		return fmt.Errorf("metric backend must contain one Provider reference")
	}
	if backend.PVE != nil {
		if profile != domain.NodeProfilePVE || backend.PVE.VMID < 100 || backend.PVE.VMID > 999999999 ||
			(backend.PVE.GuestType != domain.PVEGuestTypeQEMU && backend.PVE.GuestType != domain.PVEGuestTypeLXC) {
			return fmt.Errorf("PVE metric backend is invalid")
		}
		return nil
	}
	if profile != domain.NodeProfileNativeQEMU || !nativeUUIDPattern.MatchString(backend.Native.DomainUUID) {
		return fmt.Errorf("Native metric backend is invalid")
	}
	return nil
}

// Key returns a stable in-memory comparison key, not a persisted identity.
func (backend MetricBackend) Key() string {
	if backend.PVE != nil {
		return "pve:" + string(backend.PVE.GuestType) + ":" + strconv.FormatUint(uint64(backend.PVE.VMID), 10)
	}
	if backend.Native != nil {
		return "native:" + backend.Native.DomainUUID
	}
	return ""
}

// ServerMetricObservation carries disposable values for one Provider backend.
// Manager storage verifies the current database Binding before accepting it.
type ServerMetricObservation struct {
	Backend MetricBackend        `json:"backend"`
	Power   domain.PowerState    `json:"power"`
	Values  *domain.MetricValues `json:"values,omitempty"`
}

// MetricsResponse contains typed runtime state and optional normalized graph
// values. It never carries cumulative counts_toward_allowance counters or substitutes for
// Meter records.
type MetricsResponse struct {
	Profile    domain.NodeProfile        `json:"profile"`
	CapturedAt time.Time                 `json:"captured_at"`
	Host       *domain.MetricValues      `json:"host,omitempty"`
	Servers    []ServerMetricObservation `json:"servers"`
}

// Validate rejects ambiguous identities and unbounded snapshots.
func (response MetricsResponse) Validate() error {
	if response.CapturedAt.IsZero() ||
		(response.Profile != domain.NodeProfilePVE && response.Profile != domain.NodeProfileNativeQEMU) ||
		len(response.Servers) > 20_000 {
		return fmt.Errorf("metrics response is invalid")
	}
	if response.Host != nil && response.Host.Validate() != nil {
		return fmt.Errorf("Host metric observation is invalid")
	}
	seen := make(map[string]struct{}, len(response.Servers))
	for _, sample := range response.Servers {
		if sample.Backend.Validate(response.Profile) != nil ||
			(sample.Power != domain.PowerStateRunning && sample.Power != domain.PowerStateStopped &&
				sample.Power != domain.PowerStatePaused && sample.Power != domain.PowerStateUnknown) ||
			sample.Values != nil && sample.Values.Validate() != nil {
			return fmt.Errorf("Server metric observation is invalid")
		}
		key := sample.Backend.Key()
		if _, exists := seen[key]; exists {
			return fmt.Errorf("metrics response contains a duplicate Server")
		}
		seen[key] = struct{}{}
	}
	return nil
}

// InventoryResponse is the discriminated local Provider observation.
type InventoryResponse struct {
	NativeStatus         *NativeStatus                `json:"native_status,omitempty"`
	NetworkConfiguration *domain.NetworkConfiguration `json:"network_configuration,omitzero"`
	Profile              domain.NodeProfile           `json:"profile"`
	CapturedAt           time.Time                    `json:"captured_at"`
	PVE                  *PVEInventory                `json:"pve,omitempty"`
	Native               *NativeInventory             `json:"native,omitempty"`
}

// PVEInventory is the local-node PVE projection. Templates are media and are
// deliberately kept separate from platform Servers.
type PVEInventory struct {
	NodeName              string                         `json:"node_name"`
	Host                  PVEHostObservation             `json:"host"`
	Storages              []PVEStorageObservation        `json:"storages"`
	NetworkIncluded       bool                           `json:"network_included"`
	Networks              []PVENetworkObservation        `json:"networks,omitempty"`
	ConfigurationIncluded bool                           `json:"configuration_included"`
	Guests                []domain.PVEBackendObservation `json:"guests"`
	Templates             []domain.PVEBackendObservation `json:"templates"`
}

// PVEHostObservation contains local node hardware and capacity facts.
type PVEHostObservation struct {
	BootID           string         `json:"boot_id"`
	CPUModel         string         `json:"cpu_model,omitempty"`
	VCPUs            uint32         `json:"vcpus"`
	MemoryTotalBytes domain.Bytes   `json:"memory_total_bytes"`
	MemoryUsedBytes  domain.Bytes   `json:"memory_used_bytes"`
	ZFSARC           *domain.ZFSARC `json:"zfs_arc,omitempty"`
	RootFSTotalBytes domain.Bytes   `json:"rootfs_total_bytes"`
	RootFSUsedBytes  domain.Bytes   `json:"rootfs_used_bytes"`
	UptimeSeconds    uint64         `json:"uptime_seconds"`
}

// PVEStorageObservation is one local API storage status row.
type PVEStorageObservation struct {
	ID             string       `json:"id"`
	Kind           string       `json:"kind"`
	Content        []string     `json:"content"`
	Active         bool         `json:"active"`
	Enabled        bool         `json:"enabled"`
	Shared         bool         `json:"shared"`
	TotalBytes     domain.Bytes `json:"total_bytes"`
	UsedBytes      domain.Bytes `json:"used_bytes"`
	AvailableBytes domain.Bytes `json:"available_bytes"`
}

// PVENetworkObservation exposes the interface facts used for display and placement.
type PVENetworkObservation struct {
	Name        string   `json:"name"`
	Kind        string   `json:"kind"`
	Active      bool     `json:"active"`
	VLANAware   bool     `json:"vlan_aware"`
	BridgePorts []string `json:"bridge_ports"`
	BondSlaves  []string `json:"bond_slaves"`
	VLANParent  string   `json:"vlan_parent,omitempty"`
	IPv4CIDR    string   `json:"ipv4_cidr,omitempty"`
	IPv6CIDR    string   `json:"ipv6_cidr,omitempty"`
}

// NativeStatus reports managed domain power separately from full inventory.
// It cannot attest to disk, live configuration or capacity facts.
type NativeStatus struct {
	HostIdentity string               `json:"host_identity"`
	Domains      []NativeDomainStatus `json:"domains"`
}

// NativeDomainStatus ties power to the exact persistent domain definition.
type NativeDomainStatus struct {
	DomainUUID          string                 `json:"domain_uuid"`
	Marker              domain.OwnershipMarker `json:"marker"`
	ConfigurationDigest string                 `json:"configuration_digest"`
	Power               domain.PowerState      `json:"power"`
}

func (status NativeStatus) validate() error {
	if !nodeIdentifierPattern.MatchString(status.HostIdentity) || len(status.Domains) > 20_000 {
		return fmt.Errorf("Native status is invalid")
	}
	seen := make(map[string]bool, len(status.Domains))
	for _, guest := range status.Domains {
		if !nativeUUIDPattern.MatchString(guest.DomainUUID) || seen[guest.DomainUUID] ||
			guest.Marker.Validate() != nil || !digestPattern.MatchString(guest.ConfigurationDigest) ||
			(guest.Power != domain.PowerStateRunning && guest.Power != domain.PowerStatePaused &&
				guest.Power != domain.PowerStateStopped && guest.Power != domain.PowerStateUnknown) {
			return fmt.Errorf("Native domain status is invalid")
		}
		seen[guest.DomainUUID] = true
	}
	return nil
}

// NativeInventory is a local libvirt projection. It never exposes volume or
// emulator paths.
type NativeInventory struct {
	Host            NativeHostObservation             `json:"host"`
	Storages        []NativeStorageObservation        `json:"storages"`
	NetworkIncluded bool                              `json:"network_included"`
	Networks        []NativeNetworkObservation        `json:"networks,omitempty"`
	Domains         []domain.NativeBackendObservation `json:"domains"`
}

// NativeHostObservation contains placement and confinement facts.
type NativeHostObservation struct {
	BootID           string         `json:"boot_id"`
	HostIdentity     string         `json:"host_identity"`
	VCPUs            uint32         `json:"vcpus"`
	MemoryTotalBytes domain.Bytes   `json:"memory_total_bytes"`
	MemoryUsedBytes  domain.Bytes   `json:"memory_used_bytes"`
	ZFSARC           *domain.ZFSARC `json:"zfs_arc,omitempty"`
	UptimeSeconds    uint64         `json:"uptime_seconds"`
	SecurityDriver   string         `json:"security_driver"`
	KVMAvailable     bool           `json:"kvm_available"`
	CgroupV2         bool           `json:"cgroup_v2"`
	QEMUUser         string         `json:"qemu_user,omitempty"`
	QEMUUserVerified bool           `json:"qemu_user_verified"`
	PrivilegedQEMU   bool           `json:"privileged_qemu"`
}

// NativeStorageObservation reports one configured StorageLocation without
// exposing its administrative root path back through inventory.
type NativeStorageObservation struct {
	LocationID     domain.StorageLocationID `json:"location_id"`
	MountIdentity  string                   `json:"mount_identity"`
	Active         bool                     `json:"active"`
	CapacityBytes  domain.Bytes             `json:"capacity_bytes"`
	UsedBytes      domain.Bytes             `json:"used_bytes"`
	AvailableBytes domain.Bytes             `json:"available_bytes"`
}

// NativeNetworkObservation describes one Linux interface and its link kind.
type NativeNetworkObservation struct {
	Name      string   `json:"name"`
	Active    bool     `json:"active"`
	Kind      string   `json:"kind"`
	Members   []string `json:"members,omitempty"`
	Addresses []string `json:"addresses,omitempty"`
	VLANAware bool     `json:"vlan_aware,omitzero"`
}

// Inventory limits are the wire-level bounds accepted from one Node snapshot.
const (
	MaximumInventoryStorages = 512
	MaximumInventoryNetworks = 1024
)

// Validate checks the bounded, provider-discriminated inventory snapshot.
func (response InventoryResponse) Validate() error {
	if response.NetworkConfiguration != nil && response.NetworkConfiguration.Validate() != nil {
		return fmt.Errorf("persistent network configuration is invalid")
	}
	if response.CapturedAt.IsZero() {
		return fmt.Errorf("inventory capture time is required")
	}
	if response.NativeStatus != nil {
		if response.Profile != domain.NodeProfileNativeQEMU || response.PVE != nil || response.Native != nil || response.NetworkConfiguration != nil {
			return fmt.Errorf("Native status profile is invalid")
		}
		return response.NativeStatus.validate()
	}
	if response.Profile == domain.NodeProfileNativeQEMU {
		if response.PVE != nil || response.Native == nil {
			return fmt.Errorf("Native inventory profile is invalid")
		}
		return validateNativeInventory(*response.Native)
	}
	if response.Profile != domain.NodeProfilePVE || response.PVE == nil || response.Native != nil {
		return fmt.Errorf("PVE inventory profile is invalid")
	}
	inventory := response.PVE
	if !pveGuestNamePattern.MatchString(inventory.NodeName) || !bootIDPattern.MatchString(inventory.Host.BootID) || inventory.Host.VCPUs == 0 ||
		(inventory.Host.CPUModel != "" && !boundedSingleLine(inventory.Host.CPUModel, 256)) ||
		inventory.Host.MemoryTotalBytes == 0 || inventory.Host.MemoryUsedBytes > inventory.Host.MemoryTotalBytes ||
		!validZFSARC(inventory.Host.ZFSARC) ||
		inventory.Host.RootFSUsedBytes > inventory.Host.RootFSTotalBytes ||
		len(inventory.Guests)+len(inventory.Templates) > 20_000 ||
		len(inventory.Storages) > MaximumInventoryStorages || len(inventory.Networks) > MaximumInventoryNetworks {
		return fmt.Errorf("PVE inventory is invalid")
	}
	if !inventory.NetworkIncluded && len(inventory.Networks) != 0 {
		return fmt.Errorf("PVE inventory contains unrequested network facts")
	}
	storageIDs := make(map[string]struct{}, len(inventory.Storages))
	for _, storage := range inventory.Storages {
		if !pveStoragePattern.MatchString(storage.ID) || !pveStorageKindPattern.MatchString(storage.Kind) ||
			storage.UsedBytes > storage.TotalBytes || storage.AvailableBytes > storage.TotalBytes || len(storage.Content) > 32 {
			return fmt.Errorf("PVE storage inventory is invalid")
		}
		if _, exists := storageIDs[storage.ID]; exists {
			return fmt.Errorf("PVE storage inventory contains a duplicate")
		}
		storageIDs[storage.ID] = struct{}{}
		for _, content := range storage.Content {
			if !pveStorageKindPattern.MatchString(content) {
				return fmt.Errorf("PVE storage content is invalid")
			}
		}
	}
	networkIDs := make(map[string]struct{}, len(inventory.Networks))
	for _, network := range inventory.Networks {
		if !pveInterfacePattern.MatchString(network.Name) || !pveNetworkKindPattern.MatchString(network.Kind) ||
			len(network.BridgePorts) > 64 || len(network.BondSlaves) > 64 ||
			network.VLANParent != "" && !pveInterfacePattern.MatchString(network.VLANParent) {
			return fmt.Errorf("PVE network inventory is invalid")
		}
		if _, exists := networkIDs[network.Name]; exists {
			return fmt.Errorf("PVE network inventory contains a duplicate")
		}
		networkIDs[network.Name] = struct{}{}
		for _, name := range append(append([]string{}, network.BridgePorts...), network.BondSlaves...) {
			if !pveInterfacePattern.MatchString(name) {
				return fmt.Errorf("PVE network member is invalid")
			}
		}
		for _, cidr := range []string{network.IPv4CIDR, network.IPv6CIDR} {
			if cidr != "" {
				if _, err := netip.ParsePrefix(cidr); err != nil {
					return fmt.Errorf("PVE network address is invalid")
				}
			}
		}
	}
	backendIDs := make(map[string]struct{}, len(inventory.Guests)+len(inventory.Templates))
	for _, group := range []struct {
		items     []domain.PVEBackendObservation
		templates bool
	}{{inventory.Guests, false}, {inventory.Templates, true}} {
		for _, observed := range group.items {
			if observed.Template != group.templates || observed.VMID < 100 || observed.VMID > 999999999 ||
				(observed.Type != domain.PVEGuestTypeQEMU && observed.Type != domain.PVEGuestTypeLXC) ||
				!pveGuestNamePattern.MatchString(observed.Name) ||
				observed.ConfigurationDigest != "" && !pveConfigDigestPattern.MatchString(observed.ConfigurationDigest) ||
				(!inventory.ConfigurationIncluded || observed.Template) && observed.ConfigurationDigest != "" ||
				inventory.ConfigurationIncluded && !observed.Template &&
					observed.ConfigurationDigest == "" {
				return fmt.Errorf("PVE backend inventory is invalid")
			}
			key := string(observed.Type) + ":" + strconv.FormatUint(uint64(observed.VMID), 10)
			if _, exists := backendIDs[key]; exists {
				return fmt.Errorf("PVE backend inventory contains a duplicate")
			}
			backendIDs[key] = struct{}{}
		}
	}
	return nil
}

func validZFSARC(arc *domain.ZFSARC) bool {
	return arc == nil || arc.MaxBytes > 0
}

func validateNativeInventory(inventory NativeInventory) error {
	host := inventory.Host
	if !bootIDPattern.MatchString(host.BootID) || !nodeIdentifierPattern.MatchString(host.HostIdentity) ||
		host.VCPUs == 0 || host.MemoryTotalBytes == 0 || host.MemoryUsedBytes > host.MemoryTotalBytes ||
		!validZFSARC(host.ZFSARC) ||
		(host.QEMUUser != "" && !boundedSingleLine(host.QEMUUser, 128)) ||
		host.QEMUUserVerified && host.QEMUUser == "" ||
		(host.SecurityDriver != "apparmor" && host.SecurityDriver != "selinux" && host.SecurityDriver != "none") ||
		!host.KVMAvailable || len(inventory.Storages) > MaximumInventoryStorages ||
		len(inventory.Networks) > MaximumInventoryNetworks || len(inventory.Domains) > 20_000 ||
		!inventory.NetworkIncluded && len(inventory.Networks) != 0 {
		return fmt.Errorf("Native inventory is invalid")
	}
	storageIDs := make(map[string]struct{}, len(inventory.Storages))
	for _, storage := range inventory.Storages {
		if !nodeIdentifierPattern.MatchString(string(storage.LocationID)) ||
			!digestPattern.MatchString(storage.MountIdentity) ||
			storage.UsedBytes > storage.CapacityBytes || storage.AvailableBytes > storage.CapacityBytes {
			return fmt.Errorf("Native storage inventory is invalid")
		}
		if _, exists := storageIDs[string(storage.LocationID)]; exists {
			return fmt.Errorf("Native storage inventory contains a duplicate")
		}
		storageIDs[string(storage.LocationID)] = struct{}{}
	}
	networkIDs := make(map[string]struct{}, len(inventory.Networks))
	for _, network := range inventory.Networks {
		if !pveBridgePattern.MatchString(network.Name) ||
			!boundedSingleLine(network.Kind, 32) ||
			len(network.Members) > MaximumInventoryNetworks || len(network.Addresses) > 256 {
			return fmt.Errorf("Native network inventory is invalid")
		}
		for _, member := range network.Members {
			if !pveBridgePattern.MatchString(member) {
				return fmt.Errorf("Native network member is invalid")
			}
		}
		for _, address := range network.Addresses {
			if _, err := netip.ParsePrefix(address); err != nil {
				return fmt.Errorf("Native network address is invalid")
			}
		}
		if _, exists := networkIDs[network.Name]; exists {
			return fmt.Errorf("Native network inventory contains a duplicate")
		}
		networkIDs[network.Name] = struct{}{}
	}
	domainIDs := make(map[string]struct{}, len(inventory.Domains))
	for _, observed := range inventory.Domains {
		if err := validateNativeBackendObservation(observed); err != nil {
			return err
		}
		if _, exists := domainIDs[observed.DomainUUID]; exists {
			return fmt.Errorf("Native domain inventory contains a duplicate")
		}
		domainIDs[observed.DomainUUID] = struct{}{}
	}
	return nil
}

func validateNativeBackendObservation(observed domain.NativeBackendObservation) error {
	live := observed.Power == domain.PowerStateRunning || observed.Power == domain.PowerStatePaused
	if !nativeUUIDPattern.MatchString(observed.DomainUUID) || !pveGuestNamePattern.MatchString(observed.Name) ||
		observed.Title != "" && (len(observed.Title) > 256 || strings.ContainsAny(observed.Title, "\x00\r\n\t")) ||
		len(observed.Description) > 16<<10 || strings.ContainsRune(observed.Description, 0) ||
		len(observed.Tags) > 32 || !slices.IsSorted(observed.Tags) ||
		observed.VCPUs == 0 || observed.MemoryBytes == 0 ||
		!digestPattern.MatchString(observed.ConfigurationDigest) ||
		!digestPattern.MatchString(observed.ArtifactSetDigest) ||
		!digestPattern.MatchString(observed.ProviderDependencyDigest) ||
		observed.UnknownProviderConfig && !observed.Observed.Security.ArtifactOnly ||
		(observed.SourceExpression.State != domain.NativeSourceExpressionUnavailable &&
			observed.SourceExpression.State != domain.NativeSourceExpressionTrustedImport) ||
		(observed.SourceExpression.State == domain.NativeSourceExpressionUnavailable) !=
			(observed.SourceExpression.EvidenceDigest == "") ||
		observed.SourceExpression.EvidenceDigest != "" &&
			!digestPattern.MatchString(observed.SourceExpression.EvidenceDigest) ||
		live != (observed.Live != nil) || live != digestPattern.MatchString(observed.LiveConfigurationDigest) ||
		len(observed.Disks) > 128 || len(observed.Media) > 32 || len(observed.NICs) > 64 ||
		(observed.MarkerState == domain.MarkerStateValid) != (observed.Marker != nil) ||
		observed.Marker != nil && observed.Marker.Validate() != nil {
		return fmt.Errorf("Native domain inventory is invalid")
	}
	for index, tag := range observed.Tags {
		if !validNativeObservedToken(tag, 64) || index > 0 && observed.Tags[index-1] == tag {
			return fmt.Errorf("Native domain tag is invalid")
		}
	}
	if err := validateNativeConfigObservation(observed.Observed); err != nil {
		return err
	}
	if err := validateNativeDeviceObservations(observed.Disks, observed.Media, observed.NICs); err != nil {
		return err
	}
	if observed.Live != nil {
		if err := validateNativeConfigObservation(observed.Live.Observed); err != nil {
			return err
		}
		if err := validateNativeDeviceObservations(observed.Live.Disks, observed.Live.Media,
			observed.Live.NICs); err != nil {
			return err
		}
	}
	return nil
}

func validateNativeDeviceObservations(disks []domain.NativeDiskObservation,
	mediaItems []domain.NativeMediaObservation, nics []domain.NativeNICObservation) error {
	if len(disks) > 128 || len(mediaItems) > 32 || len(nics) > 64 {
		return fmt.Errorf("Native domain device inventory is invalid")
	}
	seenVolumes := make(map[string]struct{}, len(disks))
	for _, disk := range disks {
		if disk.Management.Validate() != nil ||
			disk.VolumeID != "" && !nodeIdentifierPattern.MatchString(disk.VolumeID) ||
			!validNativeObservedToken(disk.SourceKind, 32) ||
			disk.Device != "" && !validNativeObservedToken(disk.Device, 32) ||
			disk.Bus != "" && !validNativeObservedToken(disk.Bus, 32) ||
			disk.Address != "" && !nativeAddressPattern.MatchString(disk.Address) ||
			disk.ObjectID != "" && !nativeObjectPattern.MatchString(disk.ObjectID) ||
			!validNativeObservedStorage(disk.LocationID, disk.ObjectPath) ||
			disk.Format != "" && !validNativeObservedToken(disk.Format, 32) ||
			disk.DriverFormat != "" && !validNativeObservedToken(disk.DriverFormat, 32) ||
			disk.Cache != "" && !validNativeObservedToken(disk.Cache, 32) ||
			disk.IO != "" && !validNativeObservedToken(disk.IO, 32) {
			return fmt.Errorf("Native domain disk inventory is invalid")
		}
		if disk.VolumeID != "" {
			if _, duplicate := seenVolumes[disk.VolumeID]; duplicate {
				return fmt.Errorf("Native domain Volume identity is duplicated")
			}
			seenVolumes[disk.VolumeID] = struct{}{}
		}
		if disk.CapacityBytes == 0 {
			if disk.AllocationBytes != 0 || disk.BackingState != "" ||
				len(disk.BackingChain) != 0 || len(disk.Bitmaps) != 0 {
				return fmt.Errorf("Native domain disk storage facts are invalid")
			}
			continue
		}
		facts := domain.Volume{Storage: domain.StorageRef{LocationID: disk.LocationID},
			SourceKind: domain.VolumeSourceFile, ObjectPath: disk.ObjectPath, Format: disk.Format,
			SizeBytes: disk.CapacityBytes, AllocatedBytes: disk.AllocationBytes,
			BackingState: disk.BackingState, BackingChain: disk.BackingChain, Bitmaps: disk.Bitmaps}
		if facts.ValidateObjectFacts() != nil {
			return fmt.Errorf("Native domain disk storage facts are invalid")
		}
	}
	seenMedia := make(map[string]struct{}, len(mediaItems))
	for _, media := range mediaItems {
		if media.Management.Validate() != nil || media.Device != "" && !validNativeObservedToken(media.Device, 32) ||
			media.Bus != "" && !validNativeObservedToken(media.Bus, 32) ||
			media.Address != "" && !nativeAddressPattern.MatchString(media.Address) ||
			!validNativeObservedToken(media.SourceKind, 32) ||
			media.ObjectID != "" && !nativeObjectPattern.MatchString(media.ObjectID) ||
			!validNativeObservedStorage(media.LocationID, media.ObjectPath) ||
			media.Format != "" && !validNativeObservedToken(media.Format, 32) {
			return fmt.Errorf("Native domain media inventory is invalid")
		}
		key := media.Bus + ":" + media.Device
		if key != ":" {
			if _, exists := seenMedia[key]; exists {
				return fmt.Errorf("Native domain media slot is duplicated")
			}
			seenMedia[key] = struct{}{}
		}
	}
	seenNICIndexes := make(map[uint8]struct{}, len(nics))
	for _, nic := range nics {
		mac, err := net.ParseMAC(nic.MAC)
		validMAC := err == nil && len(mac) == 6 && net.HardwareAddr(mac).String() == nic.MAC
		if nic.Management.Validate() != nil || !validNativeObservedToken(nic.SourceKind, 32) ||
			(!validMAC && nic.Management.Level != domain.NativeManagementPreservedOnly) ||
			nic.Bridge != "" && !pveBridgePattern.MatchString(nic.Bridge) ||
			nic.Target != "" && !pveInterfacePattern.MatchString(nic.Target) ||
			nic.Model != "" && !validNativeObservedToken(nic.Model, 32) ||
			nic.Address != "" && !nativeAddressPattern.MatchString(nic.Address) ||
			nic.VLANID != nil && (*nic.VLANID == 0 || *nic.VLANID > 4094) ||
			nic.FilterDigest != "" && !digestPattern.MatchString(nic.FilterDigest) ||
			nic.VirtFusionPolicyDigest != "" && (!digestPattern.MatchString(nic.VirtFusionPolicyDigest) || !domain.ValidNativeNICTarget(nic.Target)) ||
			nic.Rate.Validate() != nil || !nic.Meter.Valid() {
			return fmt.Errorf("Native domain NIC inventory is invalid")
		}
		if _, exists := seenNICIndexes[nic.DeviceIndex]; exists {
			return fmt.Errorf("Native domain NIC index is duplicated")
		}
		seenNICIndexes[nic.DeviceIndex] = struct{}{}
	}
	return nil
}

func validateNativeConfigObservation(observed domain.NativeConfigObservation) error {
	if observed.Machine.Management.Validate() != nil || observed.CPU.Management.Validate() != nil ||
		observed.Resources.Management.Validate() != nil || observed.Firmware.Management.Validate() != nil ||
		observed.Boot.Management.Validate() != nil || observed.HyperV.Management.Validate() != nil ||
		observed.Console.Management.Validate() != nil || observed.Security.Management.Validate() != nil ||
		observed.Machine.Architecture != "" && !validNativeObservedToken(observed.Machine.Architecture, 32) ||
		observed.Machine.Machine != "" && !validNativeObservedToken(observed.Machine.Machine, 128) ||
		observed.CPU.Mode != "" && !validNativeObservedToken(observed.CPU.Mode, 64) ||
		observed.CPU.Model != "" && !validNativeObservedToken(observed.CPU.Model, 128) ||
		len(observed.CPU.Features) > 128 || observed.Resources.VCPUsCurrent == 0 ||
		observed.Resources.VCPUsMaximum == 0 || observed.Resources.VCPUsCurrent > observed.Resources.VCPUsMaximum ||
		observed.Resources.MemoryCurrentBytes == 0 || observed.Resources.MemoryMaximumBytes == 0 ||
		observed.Resources.MemoryCurrentBytes > observed.Resources.MemoryMaximumBytes ||
		observed.Resources.BalloonModel != "" && !validNativeObservedToken(observed.Resources.BalloonModel, 32) ||
		observed.Firmware.Type != "" && !validNativeObservedToken(observed.Firmware.Type, 32) ||
		observed.Firmware.TPMModel != "" && !validNativeObservedToken(observed.Firmware.TPMModel, 32) ||
		observed.Firmware.TPMVersion != "" && !validNativeObservedToken(observed.Firmware.TPMVersion, 16) ||
		len(observed.Boot.Order) > 16 || len(observed.HyperV.Features) > 128 ||
		len(observed.Controllers) > 64 || observed.Console.Protocol != "" &&
		!validNativeObservedToken(observed.Console.Protocol, 32) ||
		observed.Console.Video != "" && !validNativeObservedToken(observed.Console.Video, 32) ||
		(observed.Security.Isolation != "svirt" && observed.Security.Isolation != "unconfined") ||
		(observed.Security.NICPolicy != "effective_nic_policy" && observed.Security.NICPolicy != "libvirt_nwfilter") {
		return fmt.Errorf("Native observed configuration is invalid")
	}
	for _, feature := range observed.CPU.Features {
		if !validNativeObservedToken(feature.Name, 128) || feature.Policy != "" &&
			!validNativeObservedToken(feature.Policy, 32) {
			return fmt.Errorf("Native observed CPU feature is invalid")
		}
	}
	for _, class := range observed.Boot.Order {
		if !validNativeObservedToken(class, 32) {
			return fmt.Errorf("Native observed boot policy is invalid")
		}
	}
	if !slices.IsSorted(observed.HyperV.Features) {
		return fmt.Errorf("Native observed Hyper-V features are not canonical")
	}
	for _, feature := range observed.HyperV.Features {
		if !nativeFeaturePattern.MatchString(feature) {
			return fmt.Errorf("Native observed Hyper-V feature is invalid")
		}
	}
	for _, controller := range observed.Controllers {
		if controller.Management.Validate() != nil || controller.Type != "" &&
			!validNativeObservedToken(controller.Type, 32) || controller.Model != "" &&
			!validNativeObservedToken(controller.Model, 64) || controller.IOThread > 1024 ||
			controller.IOThread != 0 && (controller.Type != "scsi" || controller.Model != "virtio-scsi") ||
			controller.Address != "" &&
				!nativeAddressPattern.MatchString(controller.Address) {
			return fmt.Errorf("Native observed controller is invalid")
		}
	}
	return nil
}

func validNativeObservedStorage(location domain.StorageLocationID, object string) bool {
	if (location == "") != (object == "") {
		return false
	}
	if location == "" {
		return true
	}
	return nodeIdentifierPattern.MatchString(string(location)) && validNativeObservedObjectPath(object)
}

func validNativeObservedObjectPath(value string) bool {
	if value == "" || len(value) > 1024 || strings.HasPrefix(value, "/") ||
		strings.Contains(value, "//") || strings.ContainsAny(value, "\x00\r\n") {
		return false
	}
	for _, part := range strings.Split(value, "/") {
		if part == "" || part == "." || part == ".." || !nativeObjectPattern.MatchString(part) {
			return false
		}
	}
	return true
}

func validNativeObservedToken(value string, maximum int) bool {
	return value != "" && len(value) <= maximum && nativeObservedTokenPattern.MatchString(value)
}
