package release

import (
	"time"

	"github.com/Ithildur/virtoka/internal/domain"
)

// TrustRecord is one immutable release signing-key transition.
type TrustRecord struct {
	Sequence         uint64    `json:"sequence"`
	PublicKey        []byte    `json:"public_key"`
	SignedBySequence uint64    `json:"signed_by_sequence,omitempty"`
	Signature        []byte    `json:"signature,omitempty"`
	ActivatedAt      time.Time `json:"activated_at"`
}

// Imported is one immutable, verified release manifest.
type Imported struct {
	SignedManifest
	ImportedAt time.Time `json:"imported_at"`
}

// UpdatePhase is the durable Panel update cursor.
type UpdatePhase string

const (
	UpdatePreflight       UpdatePhase = "preflight"
	UpdateDraining        UpdatePhase = "draining"
	UpdatePanelStaging    UpdatePhase = "panel_staging"
	UpdateSchemaMigration UpdatePhase = "schema_migration"
	UpdateCommitting      UpdatePhase = "committing"
	UpdateComplete        UpdatePhase = "complete"
	UpdateIncomplete      UpdatePhase = "update_incomplete"
)

// UpdateOutcome records whether the Panel candidate committed or was aborted
// before the Panel switch boundary.
type UpdateOutcome string

const (
	UpdateOutcomePending   UpdateOutcome = "pending"
	UpdateOutcomeCommitted UpdateOutcome = "committed"
	UpdateOutcomeAborted   UpdateOutcome = "aborted"
)

// UpdateHostState is one post-Panel Node delivery state.
type UpdateHostState string

const (
	UpdateHostQueued    UpdateHostState = "queued"
	UpdateHostRunning   UpdateHostState = "running"
	UpdateHostSucceeded UpdateHostState = "succeeded"
	UpdateHostFailed    UpdateHostState = "failed"
	UpdateHostSkipped   UpdateHostState = "skipped"
)

// UpdateTransaction is one Panel release transition and its asynchronous Node deliveries.
type UpdateTransaction struct {
	ID               string              `json:"id"`
	CandidateVersion string              `json:"candidate_version"`
	CandidateDigest  string              `json:"candidate_digest"`
	PreviousVersion  string              `json:"previous_version"`
	Phase            UpdatePhase         `json:"phase"`
	ResumePhase      UpdatePhase         `json:"resume_phase,omitempty"`
	Outcome          UpdateOutcome       `json:"outcome"`
	Actor            domain.PrincipalRef `json:"actor"`
	StartedAt        time.Time           `json:"started_at"`
	UpdatedAt        time.Time           `json:"updated_at"`
	FinishedAt       *time.Time          `json:"finished_at,omitempty"`
	Hosts            []UpdateHost        `json:"hosts"`
}

// UpdateHost is one bounded Node delivery job created with the Panel transaction.
type UpdateHost struct {
	HostID        int64           `json:"host_id"`
	OldDigest     string          `json:"old_digest"`
	State         UpdateHostState `json:"state"`
	AttemptCount  int             `json:"attempt_count"`
	NextAttemptAt time.Time       `json:"next_attempt_at"`
	LastAttemptAt *time.Time      `json:"last_attempt_at,omitempty"`
	FinishedAt    *time.Time      `json:"finished_at,omitempty"`
	LastError     string          `json:"last_error,omitempty"`
}
