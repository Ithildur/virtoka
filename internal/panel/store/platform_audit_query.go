package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"time"

	"github.com/Ithildur/virtoka/internal/domain"
)

// ListAuditEvents returns append-only events newest first.
func (s *Platform) ListAuditEvents(ctx context.Context, after ListCursor, limit int, search ListSearch) ([]domain.AuditEvent, error) {
	if limit < 1 || limit > 200 {
		return nil, fmt.Errorf("%w: audit page size must be between 1 and 200", ErrInvalid)
	}
	return s.listAuditEvents(ctx, "", after, limit, search)
}

// ListServerAuditEvents returns only events durably bound to one Server.
func (s *Platform) ListServerAuditEvents(ctx context.Context, serverID domain.ServerID, after ListCursor, limit int) ([]domain.AuditEvent, error) {
	if serverID == "" || limit < 1 || limit > 200 {
		return nil, fmt.Errorf("%w: Server audit query is invalid", ErrInvalid)
	}
	return s.listAuditEvents(ctx, serverID, after, limit, ListSearch{})
}

func (s *Platform) listAuditEvents(ctx context.Context, serverID domain.ServerID, after ListCursor, limit int, search ListSearch) ([]domain.AuditEvent, error) {
	afterAt, afterID, err := listCursorValues(after)
	if err != nil {
		return nil, err
	}
	query := `SELECT event.id, event.request_id, event.actor_kind, event.actor_id, event.actor_role,
		event.action, event.resource_kind, event.resource_id, event.operation_id, event.provider_id,
		event.host_id, event.server_id, event.binding_generation, event.owner_id, event.group_id,
		event.membership_id, event.membership_generation, event.delegation_id, event.delegation_generation,
		event.before_json, event.after_json, event.result, event.created_at,
		COALESCE(actor.last_name, event.actor_id), COALESCE(actor.email, ''),
		COALESCE(event.impersonated_user_id, ''), COALESCE(target.last_name, '')
		FROM audit_events event
		LEFT JOIN users actor ON actor.id = event.actor_id
		LEFT JOIN users target ON target.id = event.impersonated_user_id
		WHERE (?::timestamptz IS NULL OR (event.created_at, event.id) < (?, ?))`
	args := []any{afterAt, afterAt, afterID}
	if serverID != "" {
		query += " AND event.server_id = ?"
		args = append(args, serverID)
	}
	if q := search.query(); q != "" {
		query += ` AND (strpos(lower(concat_ws(' ', event.action, COALESCE(actor.last_name, event.actor_id),
			actor.email, event.impersonated_user_id, target.last_name, target.email, event.resource_kind, event.result)), ?) > 0
			OR jsonb_exists_any(?::jsonb, ARRAY[event.action, event.resource_kind, event.result]))`
		args = append(args, q, search.valuesJSON())
	}
	rows, err := s.db.QueryContext(ctx, query+" ORDER BY event.created_at DESC, event.id DESC LIMIT ?", append(args, limit)...)
	if err != nil {
		return nil, fmt.Errorf("list Audit events: %w", err)
	}
	defer rows.Close()
	events := make([]domain.AuditEvent, 0, limit)
	for rows.Next() {
		event, err := scanAuditEvent(rows)
		if err != nil {
			return nil, err
		}
		events = append(events, event)
	}
	return events, rows.Err()
}

// ListOperationSteps returns the bounded append-only execution trace.
func (s *Platform) ListOperationSteps(ctx context.Context, operationID domain.OperationID, after uint64, limit int) ([]domain.OperationStep, error) {
	if operationID == "" || limit < 1 || limit > 500 {
		return nil, fmt.Errorf("%w: Operation and page size between 1 and 500 are required", ErrInvalid)
	}
	rows, err := s.db.QueryContext(ctx, `SELECT operation_id, sequence, phase, state,
		detail_json, created_at FROM operation_steps
		WHERE operation_id = ? AND sequence > ? ORDER BY sequence LIMIT ?`, operationID, after, limit)
	if err != nil {
		return nil, fmt.Errorf("list Operation steps: %w", err)
	}
	defer rows.Close()
	steps := make([]domain.OperationStep, 0, limit)
	for rows.Next() {
		var step domain.OperationStep
		var detail string
		var createdAt time.Time
		if err := rows.Scan(&step.OperationID, &step.Sequence, &step.Phase, &step.State, &detail, &createdAt); err != nil {
			return nil, err
		}
		step.Detail = json.RawMessage(detail)
		var err error
		step.CreatedAt, err = readTime(createdAt)
		if err != nil {
			return nil, err
		}
		steps = append(steps, step)
	}
	return steps, rows.Err()
}

func scanAuditEvent(scanner scanner) (domain.AuditEvent, error) {
	var event domain.AuditEvent
	var operationID, providerID, serverID, ownerID, groupID, membershipID, delegationID sql.NullString
	var hostID sql.NullInt64
	var before, after string
	var createdAt time.Time
	if err := scanner.Scan(&event.ID, &event.RequestID, &event.Actor.Kind, &event.Actor.ID,
		&event.Actor.Role, &event.Action, &event.Resource.Kind, &event.Resource.ID,
		&operationID, &providerID, &hostID, &serverID, &event.BindingGeneration,
		&ownerID, &groupID, &membershipID, &event.MembershipGeneration,
		&delegationID, &event.DelegationGeneration,
		&before, &after, &event.Result, &createdAt, &event.ActorDisplayName, &event.ActorEmail,
		&event.ImpersonatedUserID, &event.ImpersonatedUserName); err != nil {
		return domain.AuditEvent{}, err
	}
	if operationID.Valid {
		event.OperationID = domain.OperationID(operationID.String)
	}
	if providerID.Valid {
		event.ProviderID = domain.ProviderID(providerID.String)
	}
	if hostID.Valid {
		event.HostID = domain.HostID(hostID.Int64)
	}
	if serverID.Valid {
		event.ServerID = domain.ServerID(serverID.String)
	}
	if ownerID.Valid {
		event.OwnerID = domain.UserID(ownerID.String)
	}
	if groupID.Valid {
		event.GroupID = domain.GroupID(groupID.String)
	}
	if membershipID.Valid {
		event.MembershipID = membershipID.String
	}
	if delegationID.Valid {
		event.DelegationID = delegationID.String
	}
	event.Before, event.After = json.RawMessage(before), json.RawMessage(after)
	var err error
	event.CreatedAt, err = readTime(createdAt)
	return event, err
}
