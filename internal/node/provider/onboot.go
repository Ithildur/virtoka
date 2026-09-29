package provider

import "github.com/Ithildur/virtoka/internal/domain"

// OnBootGuest pins a startup candidate to its persistent domain incarnation.
// ReadError records a domain that could not be inspected without blocking peers.
type OnBootGuest struct {
	UUID      string                 `json:"uuid"`
	Marker    domain.OwnershipMarker `json:"marker"`
	ReadError string                 `json:"read_error,omitempty"`
}
