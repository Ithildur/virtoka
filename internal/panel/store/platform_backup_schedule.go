package store

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"time"

	"github.com/Ithildur/virtoka/internal/domain"
)

// ServerBackupScheduleChange appends one explicit customer schedule revision.
// Authorization facts are fixed by the caller and rechecked in this transaction.
type ServerBackupScheduleChange struct {
	ServerID         domain.ServerID
	ExpectedRevision uint64
	ExpectedOwner    domain.UserID
	ExpectedPlan     domain.BackupPlanRevisionID
	Enabled          bool
	RepositoryID     domain.BackupRepositoryID
	IntervalHours    uint32
	StartMinuteUTC   uint16
	ActorID          string
}

type backupScheduleFacts struct {
	planRevisionID domain.BackupPlanRevisionID
	policy         domain.BackupPolicy
	effectiveFrom  time.Time
	hostID         domain.HostID
	revision       uint64
}

// GetServerBackupSchedule returns an explicit selection when it belongs to the
// current Plan revision; otherwise it deterministically materializes the Plan
// default without writing hidden per-Server state.
func (s *Platform) GetServerBackupSchedule(ctx context.Context, serverID domain.ServerID,
	at time.Time) (domain.ServerBackupSchedule, error) {
	schedule, err := s.serverBackupSchedule(ctx, serverID, at)
	if err == nil {
		schedule.Delivery, err = backupScheduleDelivery(ctx, s.db, schedule)
	}
	return schedule, err
}

func (s *Platform) serverBackupSchedule(ctx context.Context, serverID domain.ServerID,
	at time.Time) (domain.ServerBackupSchedule, error) {
	if serverID == "" || at.IsZero() {
		return domain.ServerBackupSchedule{}, fmt.Errorf("%w: Server and current time are required", ErrInvalid)
	}
	facts, err := readBackupScheduleFacts(ctx, s.db, serverID, at)
	if err != nil {
		return domain.ServerBackupSchedule{}, err
	}
	if facts.revision != 0 {
		explicit, err := readExplicitBackupSchedule(ctx, s.db, serverID, facts.revision)
		if err != nil {
			return domain.ServerBackupSchedule{}, err
		}
		if explicit.BackupPlanRevisionID == facts.planRevisionID {
			if explicit.Enabled {
				available, err := backupRepositoryAvailableOnHost(ctx, s.db,
					explicit.RepositoryID, facts.hostID)
				if err != nil {
					return domain.ServerBackupSchedule{}, err
				}
				if !available {
					explicit.BlockedReason = "repository_unavailable"
				}
			}
			return explicit, nil
		}
	}
	return defaultServerBackupSchedule(ctx, s.db, serverID, facts)
}

// SetServerBackupSchedule appends one optimistic revision. A disabled revision
// explicitly suppresses the current Plan default; it is not represented by a
// magic interval or a deleted row.
func (tx *PlatformTx) SetServerBackupSchedule(ctx context.Context,
	input ServerBackupScheduleChange) (domain.ServerBackupSchedule, error) {
	if input.ServerID == "" || input.ExpectedOwner == "" || input.ExpectedPlan == "" || input.ActorID == "" {
		return domain.ServerBackupSchedule{}, fmt.Errorf("%w: Backup schedule authorization is incomplete", ErrInvalid)
	}
	facts, err := readBackupScheduleFactsForOwner(ctx, tx.rw, input.ServerID, tx.now,
		input.ExpectedOwner, input.ExpectedPlan)
	if err != nil {
		return domain.ServerBackupSchedule{}, err
	}
	if facts.revision != input.ExpectedRevision {
		return domain.ServerBackupSchedule{}, fmt.Errorf("%w: Backup schedule revision changed", ErrConflict)
	}
	schedule := facts.policy.Schedule
	if !facts.policy.Enabled() || schedule.WindowDurationMinutes == 0 {
		return domain.ServerBackupSchedule{}, fmt.Errorf("%w: current Backup Plan has no execution window", ErrConflict)
	}
	if input.Enabled {
		if input.RepositoryID == "" || !schedule.AllowsInterval(input.IntervalHours) ||
			!backupWindowContains(schedule.WindowStartMinuteUTC,
				schedule.WindowDurationMinutes, input.StartMinuteUTC) {
			return domain.ServerBackupSchedule{}, fmt.Errorf("%w: Backup schedule is outside Plan bounds", ErrInvalid)
		}
		available, err := backupRepositoryAvailableOnHost(ctx, tx.rw, input.RepositoryID, facts.hostID)
		if err != nil {
			return domain.ServerBackupSchedule{}, err
		}
		if !available {
			return domain.ServerBackupSchedule{}, fmt.Errorf("%w: Backup Repository is unavailable on the current Host", ErrConflict)
		}
	} else if input.RepositoryID != "" || input.IntervalHours != 0 || input.StartMinuteUTC != 0 {
		return domain.ServerBackupSchedule{}, fmt.Errorf("%w: disabled Backup schedule must not carry execution fields", ErrInvalid)
	}
	revision := facts.revision + 1
	var repository any
	var anchor any
	if input.Enabled {
		repository = input.RepositoryID
		anchor = databaseTime(nextBackupAnchor(tx.now, input.StartMinuteUTC))
	}
	_, err = tx.rw.ExecContext(ctx, `INSERT INTO server_backup_schedule_revisions (
		server_id, revision, backup_plan_revision_id, repository_id, enabled, interval_hours,
		start_minute_utc, anchor_at, updated_at, updated_by
	) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, input.ServerID, revision,
		facts.planRevisionID, repository, input.Enabled, input.IntervalHours,
		input.StartMinuteUTC, anchor, databaseTime(tx.now), input.ActorID)
	if err != nil {
		return domain.ServerBackupSchedule{}, dbError(err)
	}
	updated, err := readExplicitBackupSchedule(ctx, tx.rw, input.ServerID, revision)
	if err == nil {
		updated.Delivery, err = backupScheduleDelivery(ctx, tx.rw, updated)
	}
	return updated, err
}

func readBackupScheduleFacts(ctx context.Context, queryer sqlQueryer, serverID domain.ServerID,
	at time.Time) (backupScheduleFacts, error) {
	return readBackupScheduleFactsForOwner(ctx, queryer, serverID, at, "", "")
}

func readBackupScheduleFactsForOwner(ctx context.Context, queryer sqlQueryer, serverID domain.ServerID,
	at time.Time, owner domain.UserID, planID domain.BackupPlanRevisionID) (backupScheduleFacts, error) {
	var facts backupScheduleFacts
	var raw string
	var effective time.Time
	err := queryer.QueryRowContext(ctx, `SELECT assignment_plan.backup_plan_revision_id, revision.policy_json,
		assignment_plan.effective_from, binding.host_id,
		COALESCE((SELECT MAX(schedule.revision) FROM server_backup_schedule_revisions schedule
		 WHERE schedule.server_id = server.id), 0)
		FROM servers server
		JOIN server_bindings binding ON binding.server_id = server.id AND binding.unbound_at IS NULL
		JOIN server_backup_plan_assignments assignment_plan ON assignment_plan.server_id = server.id
		 AND assignment_plan.effective_from <= ?
		 AND (assignment_plan.effective_until IS NULL OR assignment_plan.effective_until > ?)
		JOIN backup_plan_revisions revision ON revision.id = assignment_plan.backup_plan_revision_id
		JOIN server_assignments assignment ON assignment.server_id = server.id
		 AND assignment.effective_from <= ?
		 AND (assignment.effective_until IS NULL OR assignment.effective_until > ?)
		WHERE server.id = ? AND server.lifecycle = 'active'
		 AND (? = '' OR assignment.owner_id = ?)
		 AND (? = '' OR assignment_plan.backup_plan_revision_id = ?)`, databaseTime(at), databaseTime(at),
		databaseTime(at), databaseTime(at), serverID, owner, owner, planID, planID).Scan(
		&facts.planRevisionID, &raw, &effective, &facts.hostID, &facts.revision)
	if errorsIsNoRows(err) {
		return backupScheduleFacts{}, fmt.Errorf("%w: Server Backup schedule facts changed", ErrConflict)
	}
	if err != nil {
		return backupScheduleFacts{}, err
	}
	var policy domain.BackupPolicy
	if json.Unmarshal([]byte(raw), &policy) != nil || policy.Validate() != nil {
		return backupScheduleFacts{}, fmt.Errorf("stored Backup Plan revision is invalid")
	}
	facts.policy = policy
	facts.effectiveFrom, err = readTime(effective)
	return facts, err
}

func readExplicitBackupSchedule(ctx context.Context, queryer sqlQueryer, serverID domain.ServerID,
	revision uint64) (domain.ServerBackupSchedule, error) {
	var item domain.ServerBackupSchedule
	var repository sql.NullString
	var anchor sql.NullTime
	var updated time.Time
	err := queryer.QueryRowContext(ctx, `SELECT server_id, backup_plan_revision_id, repository_id,
		enabled, interval_hours, start_minute_utc, anchor_at, revision, updated_at, updated_by
		FROM server_backup_schedule_revisions WHERE server_id = ? AND revision = ?`,
		serverID, revision).Scan(&item.ServerID, &item.BackupPlanRevisionID, &repository,
		&item.Enabled, &item.IntervalHours, &item.StartMinuteUTC, &anchor,
		&item.Revision, &updated, &item.UpdatedBy)
	if errorsIsNoRows(err) {
		return domain.ServerBackupSchedule{}, ErrNotFound
	}
	if err != nil {
		return domain.ServerBackupSchedule{}, err
	}
	item.Source = domain.BackupScheduleCustomer
	if repository.Valid {
		item.RepositoryID = domain.BackupRepositoryID(repository.String)
	}
	if anchor.Valid {
		item.AnchorAt, err = readTime(anchor.Time)
		if err != nil {
			return domain.ServerBackupSchedule{}, err
		}
	}
	item.UpdatedAt, err = readTime(updated)
	return item, err
}

func defaultServerBackupSchedule(ctx context.Context, queryer sqlQueryer, serverID domain.ServerID,
	facts backupScheduleFacts) (domain.ServerBackupSchedule, error) {
	schedule := facts.policy.Schedule
	item := domain.ServerBackupSchedule{ServerID: serverID, BackupPlanRevisionID: facts.planRevisionID,
		Enabled: schedule.DefaultIntervalHours != 0, IntervalHours: schedule.DefaultIntervalHours,
		Revision: facts.revision, Source: domain.BackupSchedulePlanDefault,
		UpdatedAt: facts.effectiveFrom, UpdatedBy: "backup-plan"}
	if !item.Enabled {
		return item, nil
	}
	item.StartMinuteUTC = deterministicBackupMinute(serverID,
		schedule.WindowStartMinuteUTC, schedule.WindowDurationMinutes)
	item.AnchorAt = nextBackupAnchor(facts.effectiveFrom, item.StartMinuteUTC)
	id, err := backupRepositoryForHost(ctx, queryer, facts.hostID, "")
	if err != nil {
		return domain.ServerBackupSchedule{}, err
	}
	if id == "" {
		item.BlockedReason = "repository_unavailable"
	} else {
		item.RepositoryID = id
	}
	return item, nil
}

func backupRepositoryAvailableOnHost(ctx context.Context, queryer sqlQueryer,
	repositoryID domain.BackupRepositoryID, hostID domain.HostID) (bool, error) {
	if repositoryID == "" {
		return false, fmt.Errorf("Backup Repository is required")
	}
	id, err := backupRepositoryForHost(ctx, queryer, hostID, repositoryID)
	return id != "", err
}

// An empty ID selects the first available repository in stable ID order.
func backupRepositoryForHost(ctx context.Context, queryer sqlQueryer, hostID domain.HostID,
	onlyID domain.BackupRepositoryID) (domain.BackupRepositoryID, error) {
	if hostID <= 0 {
		return "", fmt.Errorf("Backup Host is invalid")
	}
	var id domain.BackupRepositoryID
	var driver, raw sql.NullString
	err := queryer.QueryRowContext(ctx, `SELECT repository.id, endpoint_revision.driver, endpoint_revision.spec_json`+
		backupRepositoryFrom+`
		JOIN hosts selected_host ON selected_host.id = ? AND selected_host.lifecycle = 'enrolled'
		WHERE (? = '' OR repository.id = ?) AND `+backupRepositoryAvailable+`
		ORDER BY repository.id LIMIT 1`, hostID, onlyID, onlyID).Scan(&id, &driver, &raw)
	if errorsIsNoRows(err) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	if driver.Valid {
		var spec domain.ObjectEndpointSpec
		if err := decodeStoredObjectEndpointSpec(raw.String, &spec); err != nil ||
			spec.Driver != domain.ObjectEndpointDriver(driver.String) {
			return "", fmt.Errorf("stored ObjectEndpoint revision is invalid")
		}
	}
	return id, nil
}

func backupWindowContains(start, duration, minute uint16) bool {
	if duration == 0 || duration > 24*60 || start >= 24*60 || minute >= 24*60 {
		return false
	}
	offset := (uint32(minute) + 24*60 - uint32(start)) % (24 * 60)
	return offset < uint32(duration)
}

func deterministicBackupMinute(serverID domain.ServerID, start, duration uint16) uint16 {
	if duration == 0 {
		return start
	}
	digest := sha256.Sum256([]byte("virtoka:backup-window:v1\x00" + string(serverID)))
	offset := binary.BigEndian.Uint16(digest[:2]) % duration
	return uint16((uint32(start) + uint32(offset)) % (24 * 60))
}

func nextBackupAnchor(from time.Time, minute uint16) time.Time {
	from = from.UTC()
	anchor := time.Date(from.Year(), from.Month(), from.Day(), int(minute)/60,
		int(minute)%60, 0, 0, time.UTC)
	if anchor.Before(from) {
		anchor = anchor.Add(24 * time.Hour)
	}
	return anchor
}
