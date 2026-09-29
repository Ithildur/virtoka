package store

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/Ithildur/virtoka/internal/domain"
)

type impersonationAuditKey struct{}

// WithImpersonationAudit preserves the administrator behind customer-scoped actions.
func WithImpersonationAudit(ctx context.Context, principal domain.AuthPrincipal) context.Context {
	return context.WithValue(ctx, impersonationAuditKey{}, principal)
}

// AuditCreate contains a redacted append-only security/domain event.
type AuditCreate struct {
	RequestID            string
	Actor                domain.PrincipalRef
	Action               string
	Resource             domain.ResourceRef
	OperationID          domain.OperationID
	ProviderID           domain.ProviderID
	HostID               domain.HostID
	ServerID             domain.ServerID
	BindingGeneration    uint64
	OwnerID              domain.UserID
	GroupID              domain.GroupID
	MembershipID         string
	MembershipGeneration uint64
	DelegationID         string
	DelegationGeneration uint64
	Before               json.RawMessage
	After                json.RawMessage
	Result               domain.AuditResult
}

func (tx *PlatformTx) appendAudit(ctx context.Context, input AuditCreate) (domain.AuditEvent, error) {
	if input.RequestID == "" || input.Action == "" || input.Resource.ID == "" || input.Actor.ID == "" {
		return domain.AuditEvent{}, fmt.Errorf("%w: Audit identity is incomplete", ErrInvalid)
	}
	if err := tx.enrichAuditContext(ctx, &input); err != nil {
		return domain.AuditEvent{}, err
	}
	if (input.MembershipID == "") != (input.MembershipGeneration == 0) ||
		(input.DelegationID == "") != (input.DelegationGeneration == 0) {
		return domain.AuditEvent{}, fmt.Errorf("%w: Audit authorization generation is incomplete", ErrInvalid)
	}
	switch input.Result {
	case domain.AuditAccepted, domain.AuditSucceeded, domain.AuditFailed, domain.AuditDenied, domain.AuditResolved:
	default:
		return domain.AuditEvent{}, fmt.Errorf("%w: Audit result is invalid", ErrInvalid)
	}
	before := input.Before
	if len(before) == 0 {
		before = json.RawMessage(`{}`)
	}
	after := input.After
	if len(after) == 0 {
		after = json.RawMessage(`{}`)
	}
	canonicalBefore, err := canonicalJSON(before, 32*1024)
	if err != nil {
		return domain.AuditEvent{}, fmt.Errorf("%w: Audit before value is invalid", ErrInvalid)
	}
	canonicalAfter, err := canonicalJSON(after, 32*1024)
	if err != nil {
		return domain.AuditEvent{}, fmt.Errorf("%w: Audit after value is invalid", ErrInvalid)
	}
	id, err := newID("audit")
	if err != nil {
		return domain.AuditEvent{}, err
	}
	var targetID domain.UserID
	if principal, ok := ctx.Value(impersonationAuditKey{}).(domain.AuthPrincipal); ok &&
		input.Actor.Kind == domain.PrincipalKindUser && input.Actor.ID == principal.ID {
		targetID = domain.UserID(principal.ID)
		input.Actor = domain.PrincipalRef{Kind: domain.PrincipalKindUser, ID: principal.ImpersonatorID, Role: domain.RoleAdministrator}
	}
	_, err = tx.rw.ExecContext(ctx, `INSERT INTO audit_events (
		id, request_id, actor_kind, actor_id, actor_role, impersonated_user_id, action,
		resource_kind, resource_id, operation_id, provider_id, host_id,
		server_id, binding_generation, owner_id, group_id, membership_id,
		membership_generation, delegation_id, delegation_generation,
		before_json, after_json, result, created_at
	) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		id, input.RequestID, input.Actor.Kind, input.Actor.ID, input.Actor.Role, nullString(string(targetID)),
		input.Action, input.Resource.Kind, input.Resource.ID, nullOperationID(input.OperationID),
		nullProviderID(input.ProviderID), nullHostID(input.HostID), nullServerID(input.ServerID),
		input.BindingGeneration, nullString(string(input.OwnerID)), nullString(string(input.GroupID)), nullString(input.MembershipID),
		input.MembershipGeneration, nullString(input.DelegationID), input.DelegationGeneration,
		string(canonicalBefore), string(canonicalAfter), input.Result, databaseTime(tx.now))
	if err != nil {
		return domain.AuditEvent{}, dbError(err)
	}
	return domain.AuditEvent{
		ID: id, RequestID: input.RequestID, Actor: input.Actor, ImpersonatedUserID: targetID, Action: input.Action,
		Resource: input.Resource, OperationID: input.OperationID, ProviderID: input.ProviderID,
		HostID: input.HostID, ServerID: input.ServerID, BindingGeneration: input.BindingGeneration,
		OwnerID: input.OwnerID, GroupID: input.GroupID, MembershipID: input.MembershipID,
		MembershipGeneration: input.MembershipGeneration, DelegationID: input.DelegationID,
		DelegationGeneration: input.DelegationGeneration,
		Before:               canonicalBefore, After: canonicalAfter, Result: input.Result, CreatedAt: tx.now,
	}, nil
}

func (tx *PlatformTx) enrichAuditContext(ctx context.Context, input *AuditCreate) error {
	if input.GroupID == "" && input.Resource.Kind == domain.ResourceKindGroup {
		input.GroupID = domain.GroupID(input.Resource.ID)
	}
	if input.ServerID == "" && input.Resource.Kind == domain.ResourceKindServer {
		err := tx.rw.QueryRowContext(ctx, `SELECT id FROM servers WHERE id = ?`, input.Resource.ID).Scan(&input.ServerID)
		if err != nil && !errorsIsNoRows(err) {
			return err
		}
	}
	if input.Resource.Kind == domain.ResourceKindGroupMembership {
		var groupID domain.GroupID
		var generation uint64
		err := tx.rw.QueryRowContext(ctx, `SELECT group_id, generation FROM group_memberships WHERE id = ?`,
			input.Resource.ID).Scan(&groupID, &generation)
		if err != nil && !errorsIsNoRows(err) {
			return err
		}
		if err == nil {
			input.GroupID, input.MembershipID, input.MembershipGeneration = groupID, input.Resource.ID, generation
		}
	}
	if input.Resource.Kind == domain.ResourceKindServerDelegation {
		var groupID domain.GroupID
		var serverID domain.ServerID
		var ownerID domain.UserID
		var membershipID string
		var membershipGeneration, delegationGeneration uint64
		err := tx.rw.QueryRowContext(ctx, `SELECT group_id, server_id, grantor_user_id,
			grantee_membership_id, membership_generation, generation
			FROM server_delegations WHERE id = ?`, input.Resource.ID).Scan(
			&groupID, &serverID, &ownerID, &membershipID, &membershipGeneration, &delegationGeneration)
		if err != nil && !errorsIsNoRows(err) {
			return err
		}
		if err == nil {
			input.GroupID, input.ServerID, input.OwnerID = groupID, serverID, ownerID
			input.MembershipID, input.MembershipGeneration = membershipID, membershipGeneration
			input.DelegationID, input.DelegationGeneration = input.Resource.ID, delegationGeneration
		}
	}
	if input.ServerID == "" {
		serverID, err := tx.auditResourceServer(ctx, input.Resource)
		if err != nil {
			return err
		}
		input.ServerID = serverID
	}
	if input.ServerID == "" && input.OperationID != "" {
		err := tx.rw.QueryRowContext(ctx, `SELECT resource.resource_id FROM operation_resources resource
			JOIN servers server ON server.id = resource.resource_id
			WHERE resource.operation_id = ? AND resource.resource_kind = 'server'
			ORDER BY resource.resource_id LIMIT 1`,
			input.OperationID).Scan(&input.ServerID)
		if err != nil && !errorsIsNoRows(err) {
			return err
		}
	}
	if input.ServerID == "" {
		return nil
	}
	if input.OwnerID == "" {
		err := tx.rw.QueryRowContext(ctx, `SELECT assignment.owner_id FROM server_assignments assignment
			JOIN users account ON account.id = assignment.owner_id
			WHERE assignment.server_id = ? AND assignment.effective_from <= ?
			  AND (assignment.effective_until IS NULL OR assignment.effective_until > ?)
			ORDER BY assignment.effective_from DESC LIMIT 1`, input.ServerID, databaseTime(tx.now), databaseTime(tx.now)).Scan(&input.OwnerID)
		if err != nil && !errorsIsNoRows(err) {
			return err
		}
	}
	if input.BindingGeneration == 0 {
		err := tx.rw.QueryRowContext(ctx, `SELECT generation, provider_id, host_id FROM server_bindings
			WHERE server_id = ? AND unbound_at IS NULL`, input.ServerID).Scan(
			&input.BindingGeneration, &input.ProviderID, &input.HostID)
		if err != nil && !errorsIsNoRows(err) {
			return err
		}
	}
	return nil
}

func (tx *PlatformTx) auditResourceServer(ctx context.Context, resource domain.ResourceRef) (domain.ServerID, error) {
	var query string
	switch resource.Kind {
	case domain.ResourceKindVolume:
		query = `SELECT server_id FROM volumes WHERE id = ?`
	case domain.ResourceKindNetworkInterface:
		query = `SELECT server_id FROM server_nics WHERE id = ?`
	case domain.ResourceKindMediaAssignment:
		query = `SELECT server_id FROM server_media_assignments WHERE id = ?`
	case domain.ResourceKindBackup:
		query = `SELECT server_id FROM backups WHERE id = ?`
	default:
		return "", nil
	}
	var serverID domain.ServerID
	err := tx.rw.QueryRowContext(ctx, query, resource.ID).Scan(&serverID)
	if errorsIsNoRows(err) {
		return "", nil
	}
	return serverID, err
}

// AppendAudit writes one redacted append-only event inside the caller's transaction.
func (tx *PlatformTx) AppendAudit(ctx context.Context, input AuditCreate) (domain.AuditEvent, error) {
	return tx.appendAudit(ctx, input)
}

func (tx *PlatformTx) appendOutbox(ctx context.Context, kind string, aggregateKind string, aggregateID string, payload json.RawMessage) (string, error) {
	if kind == "" || aggregateKind == "" || aggregateID == "" {
		return "", fmt.Errorf("%w: Outbox identity is incomplete", ErrInvalid)
	}
	canonical, err := canonicalJSON(payload, 32*1024)
	if err != nil {
		return "", fmt.Errorf("%w: Outbox payload is invalid", ErrInvalid)
	}
	id, err := newID("event")
	if err != nil {
		return "", err
	}
	_, err = tx.rw.ExecContext(ctx, `INSERT INTO outbox_events (
		id, kind, aggregate_kind, aggregate_id, payload_json, state,
		next_attempt_at, created_at
	) VALUES (?, ?, ?, ?, ?, 'pending', ?, ?)`,
		id, kind, aggregateKind, aggregateID, string(canonical), databaseTime(tx.now), databaseTime(tx.now))
	if err != nil {
		return "", dbError(err)
	}
	return id, nil
}

func nullProviderID(id domain.ProviderID) any {
	if id == "" {
		return nil
	}
	return id
}

func nullHostID(id domain.HostID) any {
	if id == 0 {
		return nil
	}
	return id
}

func nullServerID(id domain.ServerID) any {
	if id == "" {
		return nil
	}
	return id
}
