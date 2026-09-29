package domain

import (
	"fmt"
	"regexp"
)

// OwnershipMarker is the platform identity stored in Native libvirt metadata.
type OwnershipMarker struct {
	ServerID      ServerID `json:"server_id"`
	Generation    uint64   `json:"generation"`
	IncarnationID string   `json:"incarnation_id"`
}

// MarkerState classifies optional Provider metadata without guessing identity.
type MarkerState string

const (
	MarkerStateAbsent   MarkerState = "absent"
	MarkerStateValid    MarkerState = "valid"
	MarkerStateConflict MarkerState = "conflict"
)

// Validate checks the stable marker identity.
func (marker OwnershipMarker) Validate() error {
	if !ownershipIDPattern.MatchString(string(marker.ServerID)) || marker.Generation == 0 ||
		!ownershipIDPattern.MatchString(marker.IncarnationID) {
		return fmt.Errorf("ownership marker identity or generation is invalid")
	}
	return nil
}

var ownershipIDPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,160}$`)
