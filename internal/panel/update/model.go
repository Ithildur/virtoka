// Package update owns Panel-initiated, root-executed signed release jobs.
package update

import (
	"errors"
	"time"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/version"
)

var (
	ErrRunning             = errors.New("a Panel update is already running")
	ErrAlreadyCurrent      = errors.New("the Panel is already at the selected version")
	ErrIdempotencyConflict = errors.New("the Panel update idempotency key belongs to another request")
	ErrUnavailable         = errors.New("the Panel update executor is unavailable")
)

// State is the durable job outcome.
type State string

const (
	StateIdle       State = "idle"
	StateQueued     State = "queued"
	StateRunning    State = "running"
	StateCompleted  State = "completed"
	StateFailed     State = "failed"
	StateIncomplete State = "incomplete"
)

// Phase identifies the last durable update boundary.
type Phase string

const (
	PhaseQueued            Phase = "queued"
	PhaseResolving         Phase = "resolving"
	PhaseDownloading       Phase = "downloading"
	PhaseVerifying         Phase = "verifying"
	PhasePlatformPreparing Phase = "platform_preparing"
	PhasePanelPreparing    Phase = "panel_preparing"
	PhasePanelSwitching    Phase = "panel_switching"
	PhaseSchemaMigrating   Phase = "schema_migrating"
	PhasePanelStarting     Phase = "panel_starting"
	PhaseCommitting        Phase = "committing"
	PhaseCleaning          Phase = "cleaning"
	PhaseDone              Phase = "done"
)

// Check is the release discovery view presented by the Panel.
type Check struct {
	CurrentVersion     string          `json:"current_version"`
	CurrentChannel     version.Channel `json:"current_channel"`
	LatestVersion      string          `json:"latest_version"`
	TargetChannel      version.Channel `json:"target_channel"`
	BundledNodeVersion string          `json:"bundled_node_version"`
	UpdateAvailable    bool            `json:"update_available"`
}

// Status is the bounded durable state read by the browser after Panel restarts.
type Status struct {
	ID                     string          `json:"id,omitempty"`
	State                  State           `json:"state"`
	Phase                  Phase           `json:"phase,omitempty"`
	Channel                version.Channel `json:"channel,omitempty"`
	TargetVersion          string          `json:"target_version,omitempty"`
	ExpectedCurrentVersion string          `json:"expected_current_version,omitempty"`
	CandidateDigest        string          `json:"candidate_digest,omitempty"`
	UpdateID               string          `json:"update_id,omitempty"`
	Error                  string          `json:"error,omitempty"`
	LogTail                string          `json:"log_tail,omitempty"`
	StartedAt              time.Time       `json:"started_at,omitempty"`
	FinishedAt             time.Time       `json:"finished_at,omitempty"`
}

// QueueInput fixes the exact release selected from a previous Check response.
type QueueInput struct {
	Channel                version.Channel     `json:"channel"`
	TargetVersion          string              `json:"target_version"`
	ExpectedCurrentVersion string              `json:"expected_current_version"`
	IdempotencyKey         string              `json:"-"`
	Actor                  domain.PrincipalRef `json:"-"`
}

type request struct {
	Format                 string              `json:"format"`
	ID                     string              `json:"id"`
	Action                 string              `json:"action"`
	IdempotencyKey         string              `json:"idempotency_key"`
	Channel                version.Channel     `json:"channel"`
	TargetVersion          string              `json:"target_version"`
	ExpectedCurrentVersion string              `json:"expected_current_version"`
	Actor                  domain.PrincipalRef `json:"actor"`
	RequestedBy            domain.PrincipalRef `json:"requested_by"`
	RequestedAt            time.Time           `json:"requested_at"`
}

type transaction struct {
	Format          string              `json:"format"`
	JobID           string              `json:"job_id"`
	Phase           Phase               `json:"phase"`
	BundleRoot      string              `json:"bundle_root,omitempty"`
	Actor           domain.PrincipalRef `json:"actor"`
	PreviousSlot    string              `json:"previous_slot,omitempty"`
	CandidateSlot   string              `json:"candidate_slot,omitempty"`
	RetiredSlot     string              `json:"retired_slot,omitempty"`
	UpdateID        string              `json:"update_id,omitempty"`
	CandidateDigest string              `json:"candidate_digest,omitempty"`
}

func validUpdateActor(actor domain.PrincipalRef) bool {
	return (actor.Kind == domain.PrincipalKindUser || actor.Kind == domain.PrincipalKindAPIToken) &&
		actor.ID != "" && actor.Role == domain.RoleAdministrator
}
