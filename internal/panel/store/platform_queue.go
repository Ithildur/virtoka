package store

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"github.com/Ithildur/virtoka/internal/domain"
)

// ListQueueEvents returns every retained outbox event, including terminal
// delivery states, newest first.
func (s *Platform) ListQueueEvents(ctx context.Context, after ListCursor, limit int, search ListSearch) ([]domain.QueueEvent, error) {
	if limit < 1 || limit > 200 {
		return nil, fmt.Errorf("%w: queue event page size must be between 1 and 200", ErrInvalid)
	}
	afterAt, afterID, err := listCursorValues(after)
	if err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT event.id, event.kind, event.aggregate_kind,
		event.aggregate_id, event.state, event.created_at, event.delivered_at
		FROM outbox_events event
		WHERE (CAST(@after_at AS timestamptz) IS NULL OR (event.created_at, event.id) < (@after_at, @after_id))
		  AND (@q = '' OR strpos(lower(concat_ws(' ', event.id, event.kind, event.aggregate_kind, event.aggregate_id, event.state)), @q) > 0
		    OR jsonb_exists_any(CAST(@matches AS jsonb), ARRAY[event.kind, event.aggregate_kind, event.state]))
		ORDER BY event.created_at DESC, event.id DESC LIMIT @limit`,
		sql.Named("after_at", afterAt), sql.Named("after_id", afterID), sql.Named("limit", limit),
		sql.Named("q", search.query()), sql.Named("matches", search.valuesJSON()))
	if err != nil {
		return nil, fmt.Errorf("list Queue events: %w", err)
	}
	defer rows.Close()
	events := make([]domain.QueueEvent, 0, limit)
	for rows.Next() {
		var event domain.QueueEvent
		var createdAt time.Time
		var deliveredAt sql.NullTime
		if err := rows.Scan(&event.ID, &event.Kind, &event.AggregateKind, &event.AggregateID,
			&event.State, &createdAt, &deliveredAt); err != nil {
			return nil, err
		}
		event.CreatedAt, err = readTime(createdAt)
		if err != nil {
			return nil, err
		}
		event.DeliveredAt, err = timePtr(deliveredAt)
		if err != nil {
			return nil, err
		}
		events = append(events, event)
	}
	return events, rows.Err()
}
