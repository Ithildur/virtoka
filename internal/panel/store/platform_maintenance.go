package store

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Ithildur/virtoka/internal/domain"
)

const maintenanceSelect = `SELECT id, revision, state, spec_json, created_at, updated_at, started_at, finished_at FROM maintenances`

// ValidateMaintenance canonicalizes a bounded notice and its explicit scope.
func ValidateMaintenance(spec domain.MaintenanceSpec) (domain.MaintenanceSpec, error) {
	spec.Kind = cmp.Or(spec.Kind, "maintenance")
	spec.ReadPolicy = cmp.Or(spec.ReadPolicy, "remember")
	if !slices.Contains([]string{"maintenance", "general", "abuse"}, spec.Kind) ||
		!slices.Contains([]string{"remember", "always"}, spec.ReadPolicy) {
		return spec, fmt.Errorf("%w: notice kind or read policy is invalid", ErrInvalid)
	}
	spec.Title, spec.Content, spec.Impact = strings.TrimSpace(spec.Title), strings.TrimSpace(spec.Content), strings.TrimSpace(spec.Impact)
	for _, field := range []struct {
		text  string
		limit int
	}{{spec.Title, 160}, {spec.Content, 4000}} {
		if field.text == "" || len(field.text) > field.limit || !utf8.ValidString(field.text) || strings.ContainsRune(field.text, 0) {
			return spec, fmt.Errorf("%w: maintenance title, content or impact is invalid", ErrInvalid)
		}
	}
	if len(spec.Impact) > 500 || !utf8.ValidString(spec.Impact) || strings.ContainsRune(spec.Impact, 0) || spec.Kind == "maintenance" && spec.Impact == "" {
		return spec, fmt.Errorf("%w: notice impact is invalid", ErrInvalid)
	}
	if strings.ContainsAny(spec.Title, "\r\n") {
		return spec, fmt.Errorf("%w: maintenance title must be one line", ErrInvalid)
	}
	if spec.Kind == "maintenance" && (spec.StartsAt.IsZero() || !spec.EndsAt.After(spec.StartsAt) || spec.EndsAt.Sub(spec.StartsAt) > 366*24*time.Hour) {
		return spec, fmt.Errorf("%w: maintenance time window is invalid", ErrInvalid)
	}
	if spec.Kind != "maintenance" && (!spec.StartsAt.IsZero() || !spec.EndsAt.IsZero()) {
		return spec, fmt.Errorf("%w: only maintenance has a scheduled window", ErrInvalid)
	}
	if (len(spec.HostIDs) == 0) == (len(spec.ServerIDs) == 0) || len(spec.HostIDs)+len(spec.ServerIDs) > 200 {
		return spec, fmt.Errorf("%w: choose between 1 and 200 Hosts or Servers", ErrInvalid)
	}
	spec.HostIDs = slices.Sorted(slices.Values(spec.HostIDs))
	spec.ServerIDs = slices.Sorted(slices.Values(spec.ServerIDs))
	for i, id := range spec.HostIDs {
		if id <= 0 || i > 0 && spec.HostIDs[i-1] == id {
			return spec, ErrInvalid
		}
	}
	for i, id := range spec.ServerIDs {
		if id == "" || len(id) > 128 || i > 0 && spec.ServerIDs[i-1] == id {
			return spec, ErrInvalid
		}
	}
	spec.StartsAt, spec.EndsAt = spec.StartsAt.UTC(), spec.EndsAt.UTC()
	return spec, nil
}

func scanMaintenance(row scanner, extra ...any) (domain.Maintenance, error) {
	var notice domain.Maintenance
	var spec string
	var started, finished sql.NullTime
	fields := []any{&notice.ID, &notice.Revision, &notice.State, &spec, &notice.CreatedAt, &notice.UpdatedAt, &started, &finished}
	err := row.Scan(append(fields, extra...)...)
	if errorsIsNoRows(err) {
		return notice, ErrNotFound
	}
	if err != nil {
		return notice, err
	}
	if err := json.Unmarshal([]byte(spec), &notice.MaintenanceSpec); err != nil {
		return notice, err
	}
	if started.Valid {
		notice.StartedAt = new(started.Time)
	}
	if finished.Valid {
		notice.FinishedAt = new(finished.Time)
	}
	return notice, nil
}

// GetMaintenance reads a notice. Transport must enforce management or Server access.
func (s *Platform) GetMaintenance(ctx context.Context, id string) (domain.Maintenance, error) {
	return scanMaintenance(s.db.QueryRowContext(ctx, maintenanceSelect+` WHERE id = ?`, id))
}

// ListMaintenances returns a bounded stable management page.
func (s *Platform) ListMaintenances(ctx context.Context, after, state string, limit int) ([]domain.Maintenance, error) {
	if limit < 1 || limit > 200 || !slices.Contains([]string{"", "draft", "published", "in_progress", "completed", "cancelled"}, state) {
		return nil, ErrInvalid
	}
	rows, err := s.db.QueryContext(ctx, maintenanceSelect+` WHERE id > ? AND (? = '' OR state = ?) ORDER BY id LIMIT ?`, after, state, state, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	notices := make([]domain.Maintenance, 0)
	for rows.Next() {
		notice, err := scanMaintenance(rows)
		if err != nil {
			return nil, err
		}
		notices = append(notices, notice)
	}
	return notices, rows.Err()
}

// PreviewMaintenance resolves stable service identity, current placement and Owners.
func (s *Platform) PreviewMaintenance(ctx context.Context, spec domain.MaintenanceSpec) ([]domain.MaintenanceServer, error) {
	canonical, err := ValidateMaintenance(spec)
	if err != nil {
		return nil, err
	}
	if err := validateNoticeScope(ctx, s.db, canonical); err != nil {
		return nil, err
	}
	return s.noticeServers(ctx, canonical, nil)
}

// CreateMaintenance saves an unpublished draft inside its command transaction.
func (tx *PlatformTx) CreateMaintenance(ctx context.Context, spec domain.MaintenanceSpec, actor domain.PrincipalRef) (domain.Maintenance, error) {
	spec, err := ValidateMaintenance(spec)
	if err != nil {
		return domain.Maintenance{}, err
	}
	if err := validateNoticeScope(ctx, tx.rw, spec); err != nil {
		return domain.Maintenance{}, err
	}
	id, err := newID("maintenance")
	if err != nil {
		return domain.Maintenance{}, err
	}
	notice := domain.Maintenance{ID: id, Revision: 1, State: "draft", MaintenanceSpec: spec, CreatedAt: tx.now, UpdatedAt: tx.now}
	raw, _ := json.Marshal(spec)
	_, err = tx.rw.ExecContext(ctx, `INSERT INTO maintenances (id, revision, state, spec_json, created_at, updated_at, checked_at)
	VALUES (?, 1, 'draft', ?, ?, ?, ?)`, id, string(raw), databaseTime(tx.now), databaseTime(tx.now), databaseTime(tx.now))
	if err != nil {
		return notice, dbError(err)
	}
	return notice, tx.appendMaintenanceRevision(ctx, notice, "create", actor)
}

// ChangeMaintenance conditionally publishes or changes one exact revision.
func (tx *PlatformTx) ChangeMaintenance(ctx context.Context, id string, expected uint64, action string,
	spec *domain.MaintenanceSpec, actor domain.PrincipalRef) (domain.Maintenance, error) {
	notice, err := scanMaintenance(tx.rw.QueryRowContext(ctx, maintenanceSelect+` WHERE id = ? FOR UPDATE`, id))
	if err != nil {
		return notice, err
	}
	if notice.Revision != expected || notice.State == "completed" || notice.State == "cancelled" {
		return notice, ErrConflict
	}
	kind := "maintenance.updated"
	switch action {
	case "update":
		if spec == nil {
			return notice, ErrInvalid
		}
		previous := notice.MaintenanceSpec
		notice.MaintenanceSpec, err = ValidateMaintenance(*spec)
		if err != nil {
			return notice, err
		}
		if notice.State != "draft" && (notice.Kind != previous.Kind ||
			previous.Kind == "abuse" && (!slices.Equal(previous.HostIDs, notice.HostIDs) || !slices.Equal(previous.ServerIDs, notice.ServerIDs))) {
			return notice, fmt.Errorf("%w: published notice kind and abuse audience are immutable", ErrConflict)
		}
		if err := validateNoticeScope(ctx, tx.rw, notice.MaintenanceSpec); err != nil {
			return notice, err
		}
	case "publish":
		if notice.State != "draft" || notice.Kind == "maintenance" && !notice.EndsAt.After(tx.now) {
			return notice, ErrConflict
		}
		var count int
		if err := tx.rw.QueryRowContext(ctx, `SELECT count(*) FROM maintenances WHERE state IN ('published','in_progress')`).Scan(&count); err != nil {
			return notice, err
		}
		if count >= 200 {
			return notice, fmt.Errorf("%w: at most 200 active maintenance notices", ErrInvalid)
		}
		notice.State, kind = "published", "maintenance.published"
		if notice.Kind == "abuse" {
			if err := tx.captureNoticeRecipients(ctx, notice.ID); err != nil {
				return notice, err
			}
		}
	case "start":
		if notice.State != "published" || notice.Kind != "maintenance" {
			return notice, ErrConflict
		}
		notice.State, notice.StartedAt = "in_progress", new(tx.now)
	case "complete":
		if notice.State != "in_progress" && !(notice.Kind != "maintenance" && notice.State == "published") {
			return notice, ErrConflict
		}
		notice.State, notice.FinishedAt, kind = "completed", new(tx.now), "maintenance.completed"
	case "cancel":
		if notice.State == "draft" {
			kind = ""
		}
		notice.State, notice.FinishedAt = "cancelled", new(tx.now)
		if kind != "" {
			kind = "maintenance.cancelled"
		}
	default:
		return notice, ErrInvalid
	}
	if spec != nil && action != "update" {
		return notice, ErrInvalid
	}
	notice.Revision++
	notice.UpdatedAt = tx.now
	raw, _ := json.Marshal(notice.MaintenanceSpec)
	_, err = tx.rw.ExecContext(ctx, `UPDATE maintenances SET revision = ?, state = ?, spec_json = ?, updated_at = ?, started_at = ?, finished_at = ? WHERE id = ?`,
		notice.Revision, notice.State, string(raw), databaseTime(tx.now), notice.StartedAt, notice.FinishedAt, id)
	if err != nil {
		return notice, dbError(err)
	}
	if err := tx.appendMaintenanceRevision(ctx, notice, action, actor); err != nil {
		return notice, err
	}
	if notice.State == "draft" || kind == "" {
		return notice, nil
	}
	return notice, tx.reconcileMaintenance(ctx, notice, kind)
}

func (tx *PlatformTx) appendMaintenanceRevision(ctx context.Context, notice domain.Maintenance, action string, actor domain.PrincipalRef) error {
	raw, err := json.Marshal(domain.MaintenanceRevision{Maintenance: notice, Action: action, Actor: actor})
	if err != nil {
		return err
	}
	_, err = tx.rw.ExecContext(ctx, `INSERT INTO maintenance_revisions (maintenance_id, revision, snapshot_json) VALUES (?, ?, ?)`, notice.ID, notice.Revision, string(raw))
	return dbError(err)
}

func (tx *PlatformTx) reconcileMaintenance(ctx context.Context, notice domain.Maintenance, kind string) error {
	// Read the old projection and enqueue changes in the same snapshot as the merge.
	// A content revision notifies every current owner, even if placement is unchanged.
	event := cmp.Or(kind, "maintenance.updated")
	removed := "maintenance.released"
	if kind == "maintenance.cancelled" || kind == "maintenance.completed" {
		removed = kind
	}
	if notice.Kind != "maintenance" {
		event = strings.Replace(event, "maintenance.", "notice.", 1)
		removed = strings.Replace(removed, "maintenance.", "notice.", 1)
	}
	_, err := tx.rw.ExecContext(ctx, `WITH audience AS (
		SELECT a.server_id, a.owner_id FROM maintenances m
		CROSS JOIN LATERAL notice_audience(m.spec_json, CASE WHEN m.spec_json->>'kind' = 'abuse' THEN m.id END) a
		WHERE m.id = @id
	), prior AS (
		SELECT server_id, owner_id FROM maintenance_affected WHERE maintenance_id = @id
	), changes AS (
		SELECT server_id, a.owner_id
		FROM audience a FULL JOIN prior p USING (server_id)
		WHERE a.owner_id IS DISTINCT FROM p.owner_id
	), previous AS (
		SELECT owner_id, array_agg(server_id ORDER BY server_id) AS servers
		FROM prior GROUP BY owner_id
	), present AS (
		SELECT owner_id, array_agg(server_id ORDER BY server_id) AS servers
		FROM audience GROUP BY owner_id
	), notifications AS (
		INSERT INTO maintenance_notifications
			(id, maintenance_id, revision, user_id, event_id, kind, server_ids_json, created_at)
		SELECT 'maintenance_mail_' || gen_random_uuid(), @id, @revision, owner_id,
			'event_' || gen_random_uuid(),
			CASE WHEN present.servers IS NULL THEN @removed ELSE @event END,
			to_jsonb(COALESCE(present.servers, previous.servers)), @now
		FROM present FULL JOIN previous USING (owner_id)
		WHERE @changed OR present.servers IS DISTINCT FROM previous.servers
		RETURNING id, maintenance_id, revision, event_id, kind, created_at
	), events AS (
		INSERT INTO outbox_events
			(id, kind, aggregate_kind, aggregate_id, payload_json, state, next_attempt_at, created_at)
		SELECT event_id, kind, 'maintenance_notification', id,
			jsonb_build_object('maintenance_id', maintenance_id, 'revision', revision),
			'pending', created_at, created_at
		FROM notifications
	)
	MERGE INTO maintenance_affected m
	USING changes c ON m.maintenance_id = @id AND m.server_id = c.server_id
	WHEN MATCHED AND c.owner_id IS NULL THEN DELETE
	WHEN MATCHED THEN UPDATE SET owner_id = c.owner_id
	WHEN NOT MATCHED THEN INSERT (maintenance_id, server_id, owner_id) VALUES (@id, c.server_id, c.owner_id)`,
		sql.Named("id", notice.ID), sql.Named("revision", notice.Revision), sql.Named("now", tx.now),
		sql.Named("changed", kind != ""), sql.Named("event", event), sql.Named("removed", removed))
	if err != nil {
		return dbError(err)
	}
	_, err = tx.rw.ExecContext(ctx, `UPDATE maintenances SET checked_at = ? WHERE id = ?`, tx.now, notice.ID)
	return err
}

// ReconcileMaintenances updates bounded active scopes before notification delivery.
func (s *Platform) ReconcileMaintenances(ctx context.Context, limit int) error {
	if limit < 1 || limit > 200 {
		return ErrInvalid
	}
	rows, err := s.db.QueryContext(ctx, `SELECT id FROM maintenances WHERE state IN ('published','in_progress') ORDER BY checked_at, id LIMIT ?`, limit)
	if err != nil {
		return err
	}
	ids := make([]string, 0)
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return err
		}
		ids = append(ids, id)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return err
	}
	var failures error
	for _, id := range ids {
		err := s.Write(ctx, func(tx *PlatformTx) error {
			notice, err := scanMaintenance(tx.rw.QueryRowContext(ctx, maintenanceSelect+` WHERE id = ? FOR UPDATE`, id))
			if err != nil {
				return err
			}
			if notice.State != "published" && notice.State != "in_progress" {
				return nil
			}
			return tx.reconcileMaintenance(ctx, notice, "")
		})
		failures = errors.Join(failures, err)
	}
	return failures
}

// ListMaintenanceRevisions returns an immutable, bounded history page.
func (s *Platform) ListMaintenanceRevisions(ctx context.Context, id string, after uint64, limit int) ([]domain.MaintenanceRevision, error) {
	if limit < 1 || limit > 200 {
		return nil, ErrInvalid
	}
	rows, err := s.db.QueryContext(ctx, `SELECT snapshot_json FROM maintenance_revisions WHERE maintenance_id = ? AND revision > ? ORDER BY revision LIMIT ?`, id, after, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := make([]domain.MaintenanceRevision, 0)
	for rows.Next() {
		var raw string
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		var revision domain.MaintenanceRevision
		if err := json.Unmarshal([]byte(raw), &revision); err != nil {
			return nil, err
		}
		items = append(items, revision)
	}
	return items, rows.Err()
}

const maintenanceDeliveryState = `COALESCE(delivery.state,
	CASE WHEN event.id IS NULL THEN 'unavailable' WHEN event.state = 'pending' THEN 'pending' ELSE 'not_sent' END)`

const maintenanceDeliveryFrom = `FROM maintenance_notifications notification
	LEFT JOIN outbox_events event ON event.id = notification.event_id
	LEFT JOIN mail_deliveries delivery ON delivery.event_id = notification.event_id`

// HasPendingMaintenanceDeliveries checks all mail for a notice, including unprocessed outbox events.
func (s *Platform) HasPendingMaintenanceDeliveries(ctx context.Context, id string) (bool, error) {
	var pending bool
	err := s.db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 `+maintenanceDeliveryFrom+`
		WHERE notification.maintenance_id = ? AND `+maintenanceDeliveryState+` IN ('pending', 'delivering'))`, id).Scan(&pending)
	return pending, err
}

// ListMaintenanceDeliveries reports actual mail outcomes, including disabled mail.
func (s *Platform) ListMaintenanceDeliveries(ctx context.Context, id, after string, limit int) ([]domain.MaintenanceDelivery, error) {
	if limit < 1 || limit > 200 {
		return nil, ErrInvalid
	}
	rows, err := s.db.QueryContext(ctx, `SELECT notification.id, notification.revision, notification.user_id, account.last_name, notification.kind,
	`+maintenanceDeliveryState+`, COALESCE(delivery.last_error_code, ''), notification.created_at `+maintenanceDeliveryFrom+`
	JOIN users account ON account.id = notification.user_id
	WHERE notification.maintenance_id = ? AND notification.id > ? ORDER BY notification.id LIMIT ?`, id, after, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := make([]domain.MaintenanceDelivery, 0)
	for rows.Next() {
		var item domain.MaintenanceDelivery
		if err := rows.Scan(&item.ID, &item.Revision, &item.UserID, &item.UserName, &item.Kind, &item.State, &item.ErrorCode, &item.CreatedAt); err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return items, rows.Err()
}
