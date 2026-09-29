package domain

import "time"

// HardwareChange is a database target waiting for a management start/restart.
// Current hardware and resource ownership remain unchanged until application.
type HardwareChange struct {
	ID            OperationID                `json:"id"`
	Type          OperationType              `json:"type"`
	Changes       []ConfigurationChange      `json:"changes,omitempty"`
	DeviceIndex   *uint8                     `json:"device_index,omitzero"`
	Configuration *ServerConfigurationChange `json:"configuration,omitzero"`
	Volume        *ChangeVolumeIntent        `json:"volume,omitzero"`
	Growth        *GrowVolumeIntent          `json:"growth,omitzero"`
	NIC           *ChangeNICIntent           `json:"nic,omitzero"`
	VolumeTarget  *HardwareVolumeTarget      `json:"volume_target,omitzero"`
	NICTarget     *HardwareNICTarget         `json:"nic_target,omitzero"`
	MediaTarget   *HardwareMediaTarget       `json:"media_target,omitzero"`
	CreatedAt     time.Time                  `json:"created_at"`
	Applying      bool                       `json:"applying"`
}

// HardwareMediaTarget selects the ISO loaded in one optical slot at next start.
// An empty ImageRevisionID means that the slot should be empty.
type HardwareMediaTarget struct {
	Slot            uint8           `json:"slot"`
	ImageRevisionID ImageRevisionID `json:"image_revision_id,omitempty"`
}

// HardwareVolumeTarget is the final state of one disk after management restart.
// An empty VolumeID represents a not-yet-allocated disk.
type HardwareVolumeTarget struct {
	VolumeID   string           `json:"volume_id,omitempty"`
	Storage    StorageRef       `json:"storage"`
	SizeBytes  Bytes            `json:"size_bytes"`
	Present    bool             `json:"present"`
	Attached   bool             `json:"attached"`
	DeleteMode VolumeDeleteMode `json:"delete_mode,omitempty"`
}

// HardwareNICTarget keeps one final NIC policy and address set. Prefix selections
// resolve to concrete assignments during application; saving allocates nothing.
type HardwareNICTarget struct {
	NICID                  NICID     `json:"nic_id,omitempty"`
	NetworkID              NetworkID `json:"network_id"`
	Present                bool      `json:"present"`
	FirewallEnabled        bool      `json:"firewall_enabled"`
	IPv4PrefixID           string    `json:"ipv4_prefix_id,omitempty"`
	IPv6PrefixID           string    `json:"ipv6_prefix_id,omitempty"`
	IPv6DelegationPrefixID string    `json:"ipv6_delegation_prefix_id,omitempty"`
	Addresses              []string  `json:"addresses"`
	IPv4Blocks             []string  `json:"ipv4_blocks"`
	IPv4Units              []string  `json:"ipv4_units"`
}
