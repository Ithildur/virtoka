package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"time"

	"github.com/Ithildur/virtoka/internal/domain"
)

// CreateBackupPlan creates an independent Backup Plan and its first valid draft.
func (tx *PlatformTx) CreateBackupPlan(ctx context.Context, name string, policy domain.BackupPolicy, actorID string) (domain.BackupPlan, domain.BackupPlanDraft, error) {
	if err := validateDisplayName(name, "backup plan name"); err != nil {
		return domain.BackupPlan{}, domain.BackupPlanDraft{}, err
	}
	if err := policy.Validate(); err != nil || !policy.Enabled() {
		return domain.BackupPlan{}, domain.BackupPlanDraft{}, fmt.Errorf("%w: backup plan policy is invalid", ErrInvalid)
	}
	if actorID == "" {
		return domain.BackupPlan{}, domain.BackupPlanDraft{}, fmt.Errorf("%w: actor id is required", ErrInvalid)
	}
	id, err := newID("backup-plan")
	if err != nil {
		return domain.BackupPlan{}, domain.BackupPlanDraft{}, err
	}
	raw, err := json.Marshal(policy)
	if err != nil {
		return domain.BackupPlan{}, domain.BackupPlanDraft{}, err
	}
	now := databaseTime(tx.now)
	if _, err := tx.rw.ExecContext(ctx, `INSERT INTO backup_plans (id, name, lifecycle, created_at, updated_at)
		VALUES (?, ?, 'active', ?, ?)`, id, name, now, now); err != nil {
		return domain.BackupPlan{}, domain.BackupPlanDraft{}, dbError(err)
	}
	if _, err := tx.rw.ExecContext(ctx, `INSERT INTO backup_plan_drafts
		(plan_id, policy_json, revision, updated_at, updated_by) VALUES (?, ?, 1, ?, ?)`,
		id, string(raw), now, actorID); err != nil {
		return domain.BackupPlan{}, domain.BackupPlanDraft{}, dbError(err)
	}
	plan := domain.BackupPlan{ID: domain.BackupPlanID(id), Name: name,
		Lifecycle: domain.PlanLifecycleActive, CreatedAt: tx.now, UpdatedAt: tx.now}
	draft := domain.BackupPlanDraft{PlanID: plan.ID, Policy: policy, Revision: 1,
		UpdatedAt: tx.now, UpdatedBy: actorID}
	return plan, draft, nil
}

func (tx *PlatformTx) UpdateBackupPlanDraft(ctx context.Context, planID domain.BackupPlanID,
	expected uint64, policy domain.BackupPolicy, actorID string) (domain.BackupPlanDraft, error) {
	if expected == 0 || actorID == "" || !policy.Enabled() || policy.Validate() != nil {
		return domain.BackupPlanDraft{}, fmt.Errorf("%w: backup plan draft is invalid", ErrInvalid)
	}
	raw, err := json.Marshal(policy)
	if err != nil {
		return domain.BackupPlanDraft{}, err
	}
	result, err := tx.rw.ExecContext(ctx, `UPDATE backup_plan_drafts SET policy_json = ?,
		revision = revision + 1, updated_at = ?, updated_by = ?
		WHERE plan_id = ? AND revision = ? AND EXISTS (
			SELECT 1 FROM backup_plans WHERE id = backup_plan_drafts.plan_id AND lifecycle = 'active'
		)`, string(raw), databaseTime(tx.now), actorID, planID, expected)
	if err != nil {
		return domain.BackupPlanDraft{}, dbError(err)
	}
	if err := requireChanged(result); err != nil {
		return domain.BackupPlanDraft{}, fmt.Errorf("%w: backup plan draft revision changed", ErrConflict)
	}
	return domain.BackupPlanDraft{PlanID: planID, Policy: policy, Revision: expected + 1,
		UpdatedAt: tx.now, UpdatedBy: actorID}, nil
}

func (tx *PlatformTx) PublishBackupPlan(ctx context.Context, planID domain.BackupPlanID,
	expected uint64, actorID string) (domain.BackupPlanRevision, error) {
	if expected == 0 || actorID == "" {
		return domain.BackupPlanRevision{}, fmt.Errorf("%w: draft revision and actor are required", ErrInvalid)
	}
	var raw string
	if err := tx.rw.QueryRowContext(ctx, `SELECT draft.policy_json FROM backup_plan_drafts draft
		JOIN backup_plans plan ON plan.id = draft.plan_id
		WHERE draft.plan_id = ? AND draft.revision = ? AND plan.lifecycle = 'active'`,
		planID, expected).Scan(&raw); err != nil {
		if errorsIsNoRows(err) {
			return domain.BackupPlanRevision{}, fmt.Errorf("%w: backup plan draft changed or plan is retired", ErrConflict)
		}
		return domain.BackupPlanRevision{}, err
	}
	var policy domain.BackupPolicy
	if json.Unmarshal([]byte(raw), &policy) != nil || policy.Validate() != nil || !policy.Enabled() {
		return domain.BackupPlanRevision{}, fmt.Errorf("%w: stored backup plan draft is invalid", ErrInvalid)
	}
	var number uint64
	if err := tx.rw.QueryRowContext(ctx, `SELECT COALESCE(MAX(revision_number), 0) + 1
		FROM backup_plan_revisions WHERE plan_id = ?`, planID).Scan(&number); err != nil {
		return domain.BackupPlanRevision{}, err
	}
	id, err := newID("backup-plan-revision")
	if err != nil {
		return domain.BackupPlanRevision{}, err
	}
	if _, err := tx.rw.ExecContext(ctx, `INSERT INTO backup_plan_revisions
		(id, plan_id, revision_number, source_draft_revision, policy_json, published_at, published_by)
		VALUES (?, ?, ?, ?, ?, ?, ?)`, id, planID, number, expected, raw, databaseTime(tx.now), actorID); err != nil {
		return domain.BackupPlanRevision{}, dbError(err)
	}
	return domain.BackupPlanRevision{ID: domain.BackupPlanRevisionID(id), PlanID: planID,
		Number: number, Policy: policy, PublishedAt: tx.now}, nil
}

func (tx *PlatformTx) RetireBackupPlanRevision(ctx context.Context, id domain.BackupPlanRevisionID,
	actorID, reason string) error {
	if actorID == "" || reason == "" {
		return fmt.Errorf("%w: actor and reason are required", ErrInvalid)
	}
	_, err := tx.rw.ExecContext(ctx, `INSERT INTO backup_plan_revision_retirements
		(revision_id, retired_at, retired_by, reason) VALUES (?, ?, ?, ?)`,
		id, databaseTime(tx.now), actorID, reason)
	return dbError(err)
}

func (s *Platform) ListBackupPlans(ctx context.Context, after domain.BackupPlanID, limit int, search ListSearch) ([]domain.BackupPlan, error) {
	if limit < 1 || limit > 200 {
		return nil, fmt.Errorf("%w: backup plan page size is invalid", ErrInvalid)
	}
	rows, err := s.db.QueryContext(ctx, `SELECT id, name, lifecycle, created_at, updated_at
		FROM backup_plans WHERE id > ? AND (strpos(lower(concat_ws(' ', name, lifecycle)), ?) > 0
		  OR lifecycle IN (SELECT jsonb_array_elements_text(?::jsonb)))
		ORDER BY id LIMIT ?`, after, search.query(), search.valuesJSON(), limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := make([]domain.BackupPlan, 0, limit)
	for rows.Next() {
		item, err := scanBackupPlan(rows)
		if err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return items, rows.Err()
}

func (s *Platform) GetBackupPlan(ctx context.Context, id domain.BackupPlanID) (domain.BackupPlan, error) {
	item, err := scanBackupPlan(s.db.QueryRowContext(ctx, `SELECT id, name, lifecycle, created_at, updated_at
		FROM backup_plans WHERE id = ?`, id))
	if errorsIsNoRows(err) {
		return domain.BackupPlan{}, ErrNotFound
	}
	return item, err
}

func scanBackupPlan(row scanner) (domain.BackupPlan, error) {
	var item domain.BackupPlan
	var created, updated time.Time
	if err := row.Scan(&item.ID, &item.Name, &item.Lifecycle, &created, &updated); err != nil {
		return domain.BackupPlan{}, err
	}
	var err error
	if item.CreatedAt, err = readTime(created); err != nil {
		return domain.BackupPlan{}, err
	}
	item.UpdatedAt, err = readTime(updated)
	return item, err
}

func (s *Platform) GetBackupPlanDraft(ctx context.Context, id domain.BackupPlanID) (domain.BackupPlanDraft, error) {
	var draft domain.BackupPlanDraft
	var raw string
	var updated time.Time
	if err := s.db.QueryRowContext(ctx, `SELECT plan_id, policy_json, revision, updated_at, updated_by
		FROM backup_plan_drafts WHERE plan_id = ?`, id).Scan(&draft.PlanID, &raw,
		&draft.Revision, &updated, &draft.UpdatedBy); err != nil {
		if errorsIsNoRows(err) {
			return domain.BackupPlanDraft{}, ErrNotFound
		}
		return domain.BackupPlanDraft{}, err
	}
	if err := json.Unmarshal([]byte(raw), &draft.Policy); err != nil {
		return domain.BackupPlanDraft{}, fmt.Errorf("decode Backup Plan draft: %w", err)
	}
	var err error
	draft.UpdatedAt, err = readTime(updated)
	return draft, err
}

func (s *Platform) GetBackupPlanRevision(ctx context.Context, id domain.BackupPlanRevisionID) (domain.BackupPlanRevision, error) {
	return getBackupPlanRevision(ctx, s.db, id)
}

const backupPlanRevisionSelect = `SELECT revision.id, revision.plan_id, revision.revision_number,
	revision.policy_json, revision.published_at, retirement.retired_at
	FROM backup_plan_revisions revision
	LEFT JOIN backup_plan_revision_retirements retirement ON retirement.revision_id = revision.id`

func getBackupPlanRevision(ctx context.Context, queryer sqlQueryer, id domain.BackupPlanRevisionID) (domain.BackupPlanRevision, error) {
	return scanBackupPlanRevision(queryer.QueryRowContext(ctx, backupPlanRevisionSelect+" WHERE revision.id = ?", id))
}

func scanBackupPlanRevision(row scanner) (domain.BackupPlanRevision, error) {
	var revision domain.BackupPlanRevision
	var raw []byte
	var publishedAt time.Time
	var retiredAt sql.NullTime
	if err := row.Scan(&revision.ID, &revision.PlanID, &revision.Number, &raw, &publishedAt, &retiredAt); err != nil {
		if errorsIsNoRows(err) {
			return domain.BackupPlanRevision{}, ErrNotFound
		}
		return domain.BackupPlanRevision{}, err
	}
	if err := json.Unmarshal(raw, &revision.Policy); err != nil {
		return domain.BackupPlanRevision{}, err
	}
	var err error
	revision.PublishedAt, err = readTime(publishedAt)
	if err != nil {
		return domain.BackupPlanRevision{}, err
	}
	revision.RetiredAt, err = timePtr(retiredAt)
	return revision, err
}

func (s *Platform) ListBackupPlanRevisions(ctx context.Context, id domain.BackupPlanID,
	after uint64, limit int) ([]domain.BackupPlanRevision, error) {
	if limit < 1 || limit > 200 {
		return nil, fmt.Errorf("%w: backup plan revision page size is invalid", ErrInvalid)
	}
	rows, err := s.db.QueryContext(ctx, backupPlanRevisionSelect+`
		WHERE revision.plan_id = ? AND (? = 0 OR revision.revision_number < ?)
		ORDER BY revision.revision_number DESC LIMIT ?`, id, after, after, limit)
	if err != nil {
		return nil, err
	}
	return collectRows(rows, limit, scanBackupPlanRevision)
}

// AssignBackupPlan replaces only the current server Backup Plan assignment.
func (tx *PlatformTx) AssignBackupPlan(ctx context.Context, serverID domain.ServerID,
	revisionID domain.BackupPlanRevisionID, actorID, reason string) (domain.ServerBackupPlanAssignment, error) {
	if serverID == "" || revisionID == "" || actorID == "" {
		return domain.ServerBackupPlanAssignment{}, fmt.Errorf("%w: Backup Plan assignment is incomplete", ErrInvalid)
	}
	revision, err := getBackupPlanRevision(ctx, tx.rw, revisionID)
	if err != nil {
		return domain.ServerBackupPlanAssignment{}, err
	}
	if revision.RetiredAt != nil {
		return domain.ServerBackupPlanAssignment{}, fmt.Errorf("%w: Backup Plan revision is unavailable", ErrConflict)
	}
	var serverExists bool
	if err := tx.rw.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM servers WHERE id = ?
		AND lifecycle <> 'deleted')`, serverID).Scan(&serverExists); err != nil {
		return domain.ServerBackupPlanAssignment{}, err
	}
	if !serverExists {
		return domain.ServerBackupPlanAssignment{}, ErrNotFound
	}
	if _, err := tx.rw.ExecContext(ctx, `UPDATE server_backup_plan_assignments
		SET effective_until = ? WHERE server_id = ? AND effective_until IS NULL`,
		databaseTime(tx.now), serverID); err != nil {
		return domain.ServerBackupPlanAssignment{}, dbError(err)
	}
	id, err := newID("backup-plan-assignment")
	if err != nil {
		return domain.ServerBackupPlanAssignment{}, err
	}
	if _, err := tx.rw.ExecContext(ctx, `INSERT INTO server_backup_plan_assignments
		(id, server_id, backup_plan_revision_id, effective_from, reason, actor_id)
		VALUES (?, ?, ?, ?, ?, ?)`, id, serverID, revisionID, databaseTime(tx.now), reason, actorID); err != nil {
		return domain.ServerBackupPlanAssignment{}, dbError(err)
	}
	return domain.ServerBackupPlanAssignment{ID: id, ServerID: serverID,
		BackupPlanRevisionID: revisionID, Interval: domain.EffectiveInterval{From: tx.now},
		Reason: reason, ActorID: actorID}, nil
}

func (s *Platform) CurrentBackupPlanAssignment(ctx context.Context, serverID domain.ServerID,
	at time.Time) (domain.ServerBackupPlanAssignment, error) {
	var item domain.ServerBackupPlanAssignment
	var from time.Time
	err := s.db.QueryRowContext(ctx, `SELECT id, server_id, backup_plan_revision_id,
		effective_from, reason, actor_id FROM server_backup_plan_assignments
		WHERE server_id = ? AND effective_from <= ? AND
		(effective_until IS NULL OR effective_until > ?)`, serverID, databaseTime(at), databaseTime(at)).Scan(&item.ID,
		&item.ServerID, &item.BackupPlanRevisionID, &from, &item.Reason, &item.ActorID)
	if errorsIsNoRows(err) {
		return domain.ServerBackupPlanAssignment{}, ErrNotFound
	}
	if err != nil {
		return domain.ServerBackupPlanAssignment{}, err
	}
	item.Interval.From, err = readTime(from)
	return item, err
}
