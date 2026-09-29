package domain

import "time"

// AvailabilityZoneID identifies one flat placement and network boundary.
type AvailabilityZoneID string

// DefaultAvailabilityZoneID is used when no explicit zone is selected.
const DefaultAvailabilityZoneID AvailabilityZoneID = "availability_zone_default"

// AvailabilityZone groups Hosts, Servers, and IP groups that can be placed together.
type AvailabilityZone struct {
	ID             AvailabilityZoneID `json:"id"`
	Number         int64              `json:"number"`
	Name           string             `json:"name"`
	Default        bool               `json:"default"`
	HostCount      uint32             `json:"host_count"`
	ServerCount    uint32             `json:"server_count"`
	IPv4GroupCount uint32             `json:"ipv4_group_count"`
	IPv6GroupCount uint32             `json:"ipv6_group_count"`
	CreatedAt      time.Time          `json:"created_at"`
	UpdatedAt      time.Time          `json:"updated_at"`
}
