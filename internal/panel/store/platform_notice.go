package store

import (
	"context"
	"encoding/json/v2"
	"fmt"

	"github.com/Ithildur/virtoka/internal/domain"
)

func validateNoticeScope(ctx context.Context, q sqlQueryer, spec domain.MaintenanceSpec) error {
	var count int
	var err error
	if len(spec.HostIDs) > 0 {
		err = q.QueryRowContext(ctx, `SELECT count(*) FROM hosts WHERE id IN ?`, spec.HostIDs).Scan(&count)
	} else {
		err = q.QueryRowContext(ctx, `SELECT count(*) FROM servers WHERE id IN ?`, spec.ServerIDs).Scan(&count)
	}
	if err != nil {
		return err
	}
	if count != len(spec.HostIDs)+len(spec.ServerIDs) {
		return fmt.Errorf("%w: maintenance scope contains unavailable resources", ErrInvalid)
	}
	return nil
}

func (tx *PlatformTx) captureNoticeRecipients(ctx context.Context, id string) error {
	_, err := tx.rw.ExecContext(ctx, `INSERT INTO notice_recipients (maintenance_id, server_id, owner_id)
		SELECT m.id, a.server_id, a.owner_id FROM maintenances m
		CROSS JOIN LATERAL notice_audience(m.spec_json) a WHERE m.id = ?`, id)
	return dbError(err)
}

// NoticeAudience reports the currently effective audience for a stored notice.
func (s *Platform) NoticeAudience(ctx context.Context, id string) ([]domain.MaintenanceServer, error) {
	notice, err := s.GetMaintenance(ctx, id)
	if err != nil {
		return nil, err
	}
	var frozenID *string
	if notice.Kind == "abuse" && notice.State != "draft" {
		frozenID = &notice.ID
	}
	return s.noticeServers(ctx, notice.MaintenanceSpec, frozenID)
}

func (s *Platform) noticeServers(ctx context.Context, spec domain.MaintenanceSpec, frozenID *string) ([]domain.MaintenanceServer, error) {
	raw, err := json.Marshal(spec)
	if err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT server.id, server.name, a.owner_id, owner.last_name
		FROM notice_audience(?::jsonb, ?) a
		JOIN servers server ON server.id = a.server_id
		JOIN users owner ON owner.id = a.owner_id ORDER BY server.id`, string(raw), frozenID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := make([]domain.MaintenanceServer, 0)
	for rows.Next() {
		var item domain.MaintenanceServer
		if err := rows.Scan(&item.ServerID, &item.Name, &item.OwnerID, &item.OwnerName); err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return items, rows.Err()
}

// Start with the requested servers, so a personal inbox never expands a whole host.
const noticeServersForRead = `SELECT a.server_id, a.owner_id, b.host_id, s.name
	FROM server_assignments a
	JOIN servers s ON s.id = a.server_id AND s.lifecycle <> 'deleted'
	LEFT JOIN server_bindings b ON b.server_id = a.server_id AND b.unbound_at IS NULL
	WHERE a.effective_from <= now() AND (a.effective_until IS NULL OR a.effective_until > now())`

const noticeMatches = `CASE WHEN m.spec_json->>'kind' = 'abuse' THEN EXISTS (
		SELECT 1 FROM notice_recipients r WHERE r.maintenance_id = m.id
			AND r.server_id = requested.server_id AND r.owner_id = requested.owner_id
	) ELSE jsonb_exists(m.spec_json->'server_ids', requested.server_id)
		OR (m.spec_json->'host_ids') @> to_jsonb(requested.host_id) END`

// ListOwnerNotices returns each active notice once without exposing its scope.
func (s *Platform) ListOwnerNotices(ctx context.Context, owner domain.UserID) ([]domain.Maintenance, error) {
	rows, err := s.db.QueryContext(ctx, `WITH requested AS MATERIALIZED (`+noticeServersForRead+` AND a.owner_id = ?
		AND a.server_id NOT IN (`+terminatingServersSQL+`))
		`+maintenanceSelect+` m WHERE m.state IN ('published','in_progress')
			AND EXISTS (SELECT 1 FROM requested WHERE `+noticeMatches+`) ORDER BY m.id`, owner)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := make([]domain.Maintenance, 0)
	for rows.Next() {
		notice, err := scanMaintenance(rows)
		if err != nil {
			return nil, err
		}
		notice.HostIDs, notice.ServerIDs = nil, nil
		items = append(items, notice)
	}
	return items, rows.Err()
}

// ListServerMaintenances resolves current membership without waiting for the notification worker.
func (s *Platform) ListServerMaintenances(ctx context.Context, ids []domain.ServerID) (map[domain.ServerID][]domain.Maintenance, error) {
	if len(ids) > 200 {
		return nil, ErrInvalid
	}
	result := make(map[domain.ServerID][]domain.Maintenance, len(ids))
	for _, id := range ids {
		result[id] = []domain.Maintenance{}
	}
	rows, err := s.db.QueryContext(ctx, `WITH requested AS MATERIALIZED (`+noticeServersForRead+` AND a.server_id = ANY(?::text[]))
		SELECT m.id, m.revision, m.state, m.spec_json, m.created_at, m.updated_at, m.started_at, m.finished_at,
			array_agg(requested.server_id)
		FROM maintenances m JOIN requested ON `+noticeMatches+`
		WHERE m.state IN ('published','in_progress') GROUP BY m.id ORDER BY m.id`, textArray(ids))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var matched []domain.ServerID
		notice, err := scanMaintenance(rows, scanTextArray(&matched))
		if err != nil {
			return nil, err
		}
		notice.HostIDs, notice.ServerIDs = nil, nil
		for _, id := range matched {
			result[id] = append(result[id], notice)
		}
	}
	return result, rows.Err()
}
