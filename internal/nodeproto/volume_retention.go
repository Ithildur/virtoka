package nodeproto

import (
	"crypto/sha256"
	"encoding/json/v2"
	"fmt"
	"time"

	"github.com/Ithildur/virtoka/internal/domain"
)

// VolumeRetention records a verified existing disk without claiming that its
// contents are intact or that the original create/delete operation succeeded.
type VolumeRetention struct {
	Object              NativeVolumeFact        `json:"object"`
	DeviceIndex         uint8                   `json:"device_index"`
	Change              domain.VolumeChange     `json:"change"`
	DeleteMode          domain.VolumeDeleteMode `json:"delete_mode,omitempty"`
	ConfigurationDigest string                  `json:"configuration_digest"`
	EvidenceDigest      string                  `json:"evidence_digest"`
	CapturedAt          time.Time               `json:"captured_at"`
}

// Matches binds retained capacity to the exact original dispatch and unchanged
// persistent configuration. Only create+attach and delete have this exit.
func (review VolumeRetention) Matches(request ServerVolumeChangeRequest) bool {
	return request.Validate() == nil && request.Target.Native != nil &&
		(request.Change == domain.VolumeCreateAttach || request.Change == domain.VolumeDelete) &&
		review.Object.Validate() == nil && review.Object.VolumeID == request.VolumeID &&
		review.Object.LocationID == request.NativeLocation.LocationID && review.Object.ObjectPath == request.ObjectID &&
		review.Object.Format == request.Format && review.Object.VirtualBytes == request.SizeBytes &&
		review.DeviceIndex == request.DeviceIndex && review.Change == request.Change && review.DeleteMode == request.DeleteMode &&
		review.ConfigurationDigest == request.ExpectedProviderDigest && !review.CapturedAt.IsZero() &&
		digestPattern.MatchString(review.EvidenceDigest)
}

// Digest excludes capture time so approval can be compared with a fresh probe.
func (review VolumeRetention) Digest(inputDigest string) (string, error) {
	review.CapturedAt, review.EvidenceDigest = time.Time{}, ""
	raw, err := json.Marshal(struct {
		InputDigest string          `json:"input_digest"`
		Review      VolumeRetention `json:"review"`
	}{inputDigest, review})
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("sha256:%x", sha256.Sum256(raw)), nil
}
