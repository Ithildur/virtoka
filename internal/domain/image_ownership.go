package domain

import (
	"fmt"
	"slices"
	"strings"
)

const pveImageMarkerPrefix = "virtoka_image_"

func splitPVETags(raw string) ([]string, bool) {
	if raw == "" {
		return nil, true
	}
	tags := strings.Split(raw, ";")
	if len(tags) > 64 {
		return nil, false
	}
	for _, tag := range tags {
		if tag == "" || strings.TrimSpace(tag) != tag || strings.ContainsAny(tag, ",;") {
			return nil, false
		}
	}
	sorted := slices.Clone(tags)
	slices.Sort(sorted)
	if len(slices.Compact(sorted)) != len(sorted) {
		return nil, false
	}
	return tags, true
}

// PVEImageMarker binds a catalog template to one immutable revision and the
// Operation that created its backend object.
type PVEImageMarker struct {
	RevisionID  ImageRevisionID `json:"revision_id"`
	OperationID OperationID     `json:"operation_id"`
}

func (marker PVEImageMarker) Validate() error {
	if !ownershipIDPattern.MatchString(string(marker.RevisionID)) ||
		!ownershipIDPattern.MatchString(string(marker.OperationID)) {
		return fmt.Errorf("PVE image marker is invalid")
	}
	return nil
}

// ParsePVEImageTags treats partial, duplicate, or unknown reserved tags as an
// ownership conflict rather than guessing which catalog object they mean.
func ParsePVEImageTags(raw string) (*PVEImageMarker, MarkerState) {
	tags, valid := splitPVETags(raw)
	if !valid {
		return nil, MarkerStateConflict
	}
	var revision, operation string
	reserved := 0
	for _, tag := range tags {
		switch {
		case strings.HasPrefix(tag, pveImageMarkerPrefix+"revision_"):
			reserved++
			if revision != "" {
				return nil, MarkerStateConflict
			}
			revision = strings.TrimPrefix(tag, pveImageMarkerPrefix+"revision_")
		case strings.HasPrefix(tag, pveImageMarkerPrefix+"operation_"):
			reserved++
			if operation != "" {
				return nil, MarkerStateConflict
			}
			operation = strings.TrimPrefix(tag, pveImageMarkerPrefix+"operation_")
		case strings.HasPrefix(tag, pveImageMarkerPrefix):
			return nil, MarkerStateConflict
		}
	}
	if reserved == 0 {
		return nil, MarkerStateAbsent
	}
	marker := PVEImageMarker{RevisionID: ImageRevisionID(revision), OperationID: OperationID(operation)}
	if reserved != 2 || marker.Validate() != nil {
		return nil, MarkerStateConflict
	}
	return &marker, MarkerStateValid
}

// SetPVEImageTags preserves ordinary tags while replacing only a valid image
// catalog marker group.
func SetPVEImageTags(raw string, marker PVEImageMarker) (string, error) {
	if marker.Validate() != nil {
		return "", fmt.Errorf("PVE image marker is invalid")
	}
	if _, state := ParsePVEImageTags(raw); state == MarkerStateConflict {
		return "", fmt.Errorf("existing PVE image marker conflicts")
	}
	tags, valid := splitPVETags(raw)
	if !valid {
		return "", fmt.Errorf("PVE tags are malformed")
	}
	ordinary := tags[:0]
	for _, tag := range tags {
		if !strings.HasPrefix(tag, pveImageMarkerPrefix) {
			ordinary = append(ordinary, tag)
		}
	}
	ordinary = append(ordinary,
		pveImageMarkerPrefix+"revision_"+string(marker.RevisionID),
		pveImageMarkerPrefix+"operation_"+string(marker.OperationID),
	)
	if len(ordinary) > 64 {
		return "", fmt.Errorf("PVE tag count exceeds 64")
	}
	return strings.Join(ordinary, ";"), nil
}
