package domain

import "time"

// BackupPlanID is the stable identity of an independently assignable Backup Plan.
type BackupPlanID string

// BackupPlanRevisionID identifies one immutable published Backup Plan revision.
type BackupPlanRevisionID string

// BackupPlan is a stable backup product identity.
type BackupPlan struct {
	ID        BackupPlanID  `json:"id"`
	Name      string        `json:"name"`
	Lifecycle PlanLifecycle `json:"lifecycle"`
	CreatedAt time.Time     `json:"created_at"`
	UpdatedAt time.Time     `json:"updated_at"`
}

// BackupPlanDraft is mutable through optimistic revision checks.
type BackupPlanDraft struct {
	PlanID    BackupPlanID `json:"plan_id"`
	Policy    BackupPolicy `json:"policy"`
	Revision  uint64       `json:"revision"`
	UpdatedAt time.Time    `json:"updated_at"`
	UpdatedBy string       `json:"updated_by"`
}

// BackupPlanRevision is one immutable execution and retention contract.
type BackupPlanRevision struct {
	ID          BackupPlanRevisionID `json:"id"`
	PlanID      BackupPlanID         `json:"plan_id"`
	Number      uint64               `json:"number"`
	Policy      BackupPolicy         `json:"policy"`
	PublishedAt time.Time            `json:"published_at"`
	RetiredAt   *time.Time           `json:"retired_at,omitempty"`
}

// ServerBackupPlanAssignment binds a Backup Plan revision independently from
// the server's commercial package.
type ServerBackupPlanAssignment struct {
	ID                   string               `json:"id"`
	ServerID             ServerID             `json:"server_id"`
	BackupPlanRevisionID BackupPlanRevisionID `json:"backup_plan_revision_id"`
	Interval             EffectiveInterval    `json:"interval"`
	Reason               string               `json:"reason,omitempty"`
	ActorID              string               `json:"actor_id"`
}

// DefaultBackupPolicy is a safe, valid starting draft for a new Backup Plan.
func DefaultBackupPolicy() BackupPolicy {
	return BackupPolicy{
		Access: BackupAccessPolicy{View: true, Create: true, Delete: true},
		Schedule: BackupSchedulePolicy{DefaultIntervalHours: 24,
			WindowDurationMinutes: 240, HealthCheckIntervalHours: 168},
		Retention: BackupRetentionPolicy{MaxObjects: 14, MaxBytes: 500 << 30,
			KeepLast: 2, MaxAgeHours: 24 * 90, KeepDaily: 7, KeepWeekly: 4, KeepMonthly: 1},
		Execution:   BackupExecutionPolicy{MaxConcurrentPerHost: 2},
		Consistency: BackupCrashConsistent, ConsistencyFailure: BackupConsistencyFail,
	}
}
