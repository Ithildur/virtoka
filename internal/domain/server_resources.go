package domain

import "time"

// ServerVolume is the public platform storage projection. Backend object IDs,
// ownership markers, and Host paths remain inside the Provider boundary.
type ServerVolume struct {
	ID                string             `json:"id"`
	Storage           StorageRef         `json:"storage"`
	StorageName       string             `json:"storage_name"`
	Format            string             `json:"format"`
	Role              string             `json:"role"`
	DeviceIndex       uint8              `json:"device_index"`
	SizeBytes         Bytes              `json:"size_bytes"`
	PendingSizeBytes  *Bytes             `json:"pending_size_bytes,omitzero"`
	Lifecycle         VolumeLifecycle    `json:"lifecycle"`
	BindingGeneration uint64             `json:"binding_generation"`
	CreatedAt         time.Time          `json:"created_at"`
	UpdatedAt         time.Time          `json:"updated_at"`
	DeleteModes       []VolumeDeleteMode `json:"delete_modes,omitempty"`
}

// ServerNICDetail is the internal platform network projection used to build
// caller-specific transport views. It contains no raw Provider network
// configuration, but still carries administrative policy and placement facts.
type ServerNICDetail struct {
	NIC         ServerNIC             `json:"nic"`
	NetworkName string                `json:"network_name"`
	NetworkKind NetworkKind           `json:"network_kind"`
	VLANID      *uint16               `json:"vlan_id,omitzero"`
	Addresses   []ServerNICAddress    `json:"addresses"`
	IPv4Blocks  []IPv4BlockAllocation `json:"ipv4_blocks"`
	Delegations []PrefixDelegation    `json:"delegations"`
	HostID      *HostID               `json:"host_id,omitzero"`
	BridgeName  string                `json:"bridge_name,omitempty"`
}

// ServerNICAddress includes the assignment's eligibility for a PTR record.
type ServerNICAddress struct {
	IPAssignment
	ReverseDNSAvailable bool `json:"reverse_dns_available"`
}

// ServerMediaAssignment identifies immutable catalog ISO content assigned to
// one current virtual media slot. Provider paths remain hidden.
type ServerMediaAssignment struct {
	AssignmentID  string               `json:"assignment_id"`
	Slot          uint8                `json:"slot"`
	State         MediaAssignmentState `json:"state"`
	Image         CatalogImage         `json:"image"`
	ImageRevision ImageRevision        `json:"image_revision"`
	CopyState     string               `json:"copy_state"`
	Storage       StorageRef           `json:"storage"`
	CreatedAt     time.Time            `json:"created_at"`
	MountedAt     *time.Time           `json:"mounted_at,omitempty"`
}

// ServerMediaOption is one immutable ISO revision with a verified copy on the
// Server's current Host. Provider object identities remain private.
type ServerMediaOption struct {
	ImageID    string          `json:"image_id"`
	ImageName  string          `json:"image_name"`
	RevisionID ImageRevisionID `json:"revision_id"`
	Revision   uint64          `json:"revision"`
	SizeBytes  Bytes           `json:"size_bytes"`
}

// ServerStorageOption is one Provider-discriminated storage target eligible
// for a new data Volume.
type ServerStorageOption struct {
	Storage StorageRef `json:"storage"`
	Name    string     `json:"name"`
}

// ServerNetworkOption is one current-Host Network and its allocatable Prefixes.
type ServerNetworkOption struct {
	ID       NetworkID                   `json:"id"`
	Name     string                      `json:"name"`
	Kind     NetworkKind                 `json:"kind"`
	VLANID   *uint16                     `json:"vlan_id,omitzero"`
	Prefixes []ServerNetworkPrefixOption `json:"prefixes"`
}

// ServerNetworkPrefixOption describes a selectable IP allocation group.
type ServerNetworkPrefixOption struct {
	ID                    string                `json:"id"`
	Prefix                string                `json:"prefix"`
	AllocationMode        IPAllocationMode      `json:"allocation_mode"`
	AddressAssignmentMode AddressAssignmentMode `json:"address_assignment_mode"`
	DelegatedPrefixLength uint8                 `json:"delegated_prefix_length,omitzero"`
}
