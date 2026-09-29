package domain

import "time"

// TerminationGracePhase identifies the five-minute withdrawal period on billing terminations.
const TerminationGracePhase = "termination_grace"

// TerminationGracePeriod is the withdrawal interval used by Direct Provisioning.
const TerminationGracePeriod = 5 * time.Minute

// TerminationDue reports whether the withdrawal period has elapsed.
func (op Operation) TerminationDue(now time.Time) bool {
	return op.Phase != TerminationGracePhase || !now.Before(op.CreatedAt.Add(TerminationGracePeriod))
}

// LifecycleStopPolicy authorizes a forced power-off after shutdown times out or when suspending a billing service.
type LifecycleStopPolicy struct {
	ForceStop bool `json:"force_stop,omitzero"`
}
