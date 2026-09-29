package nodeproto

import (
	"time"

	"github.com/Ithildur/virtoka/internal/domain"
)

// DeletionReview is read-only evidence for an administrative resolution. The
// outcome is proposed by the Node; confirmation cannot choose an arbitrary state.
type DeletionReview struct {
	EvidenceDigest string                `json:"evidence_digest"`
	CapturedAt     time.Time             `json:"captured_at"`
	Outcome        domain.OperationState `json:"outcome,omitempty"`
	Observation    LifecycleObservation  `json:"observation"`
	ObjectID       string                `json:"object_id,omitempty"`
	Storage        string                `json:"storage,omitempty"`
	Scope          string                `json:"scope"`
}
