package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/Ithildur/virtoka/internal/domain"
)

// SetGroupMembershipRole closes the current Membership and appends the next generation.
func (tx *PlatformTx) SetGroupMembershipRole(ctx context.Context, groupID domain.GroupID,
	userID domain.UserID, expectedGeneration uint64, role domain.GroupRole) (domain.GroupMembership, error) {
	if expectedGeneration == 0 || !validGroupRole(role) {
		return domain.GroupMembership{}, fmt.Errorf("%w: Membership role change is invalid", ErrInvalid)
	}
	group, err := tx.GetGroup(ctx, groupID)
	if err != nil {
		return domain.GroupMembership{}, err
	}
	if group.Lifecycle != domain.GroupLifecycleActive {
		return domain.GroupMembership{}, fmt.Errorf("%w: Group is not active", ErrConflict)
	}
	current, err := tx.CurrentGroupMembership(ctx, groupID, userID)
	if err != nil {
		return domain.GroupMembership{}, err
	}
	if current.Generation != expectedGeneration {
		return domain.GroupMembership{}, fmt.Errorf("%w: Membership generation changed", ErrConflict)
	}
	if current.Role == role {
		return current, nil
	}
	if current.Role == domain.GroupRoleOwner && role != domain.GroupRoleOwner {
		available, err := tx.availableGroupOwners(ctx, groupID, userID)
		if err != nil {
			return domain.GroupMembership{}, err
		}
		if available == 0 {
			return domain.GroupMembership{}, fmt.Errorf("%w: last available owner cannot be demoted", ErrConflict)
		}
	}
	if _, err := tx.rw.ExecContext(ctx, `UPDATE server_delegations SET
		effective_until = ?, end_reason = 'membership_generation_changed'
		WHERE grantee_membership_id = ? AND effective_until IS NULL`, databaseTime(tx.now), current.ID); err != nil {
		return domain.GroupMembership{}, dbError(err)
	}
	if _, err := tx.rw.ExecContext(ctx, `UPDATE group_memberships SET
		effective_until = ?, end_reason = 'role_changed'
		WHERE id = ? AND effective_until IS NULL AND generation = ?`,
		databaseTime(tx.now), current.ID, expectedGeneration); err != nil {
		return domain.GroupMembership{}, dbError(err)
	}
	id, err := newID("membership")
	if err != nil {
		return domain.GroupMembership{}, err
	}
	next := current.Generation + 1
	if next == 0 {
		return domain.GroupMembership{}, fmt.Errorf("Membership generation is exhausted")
	}
	if _, err := tx.rw.ExecContext(ctx, `INSERT INTO group_memberships (
		id, group_id, user_id, role, generation, effective_from
	) VALUES (?, ?, ?, ?, ?, ?)`, id, groupID, userID, role, next, databaseTime(tx.now)); err != nil {
		return domain.GroupMembership{}, dbError(err)
	}
	return domain.GroupMembership{ID: id, GroupID: groupID, UserID: userID, Role: role,
		Generation: next, Interval: domain.EffectiveInterval{From: tx.now}}, nil
}

// RemoveGroupMembership closes access and every delegation granted to that
// exact Membership in the same transaction.
func (tx *PlatformTx) RemoveGroupMembership(ctx context.Context, groupID domain.GroupID,
	userID domain.UserID, expectedGeneration uint64, reason string) (domain.GroupMembership, error) {
	if expectedGeneration == 0 || reason == "" {
		return domain.GroupMembership{}, fmt.Errorf("%w: Membership removal is invalid", ErrInvalid)
	}
	group, err := tx.GetGroup(ctx, groupID)
	if err != nil {
		return domain.GroupMembership{}, err
	}
	if group.Lifecycle != domain.GroupLifecycleActive {
		return domain.GroupMembership{}, fmt.Errorf("%w: Group is not active", ErrConflict)
	}
	current, err := tx.CurrentGroupMembership(ctx, groupID, userID)
	if err != nil {
		return domain.GroupMembership{}, err
	}
	if current.Generation != expectedGeneration {
		return domain.GroupMembership{}, fmt.Errorf("%w: Membership generation changed", ErrConflict)
	}
	if current.Role == domain.GroupRoleOwner {
		available, err := tx.availableGroupOwners(ctx, groupID, userID)
		if err != nil {
			return domain.GroupMembership{}, err
		}
		if available == 0 {
			return domain.GroupMembership{}, fmt.Errorf("%w: last available owner cannot leave", ErrConflict)
		}
	}
	if _, err := tx.rw.ExecContext(ctx, `UPDATE server_delegations SET
		effective_until = ?, end_reason = 'membership_ended'
		WHERE (grantee_membership_id = ? OR (group_id = ? AND grantor_user_id = ?))
		  AND effective_until IS NULL`, databaseTime(tx.now), current.ID, groupID, userID); err != nil {
		return domain.GroupMembership{}, dbError(err)
	}
	result, err := tx.rw.ExecContext(ctx, `UPDATE group_memberships SET
		effective_until = ?, end_reason = ?
		WHERE id = ? AND effective_until IS NULL AND generation = ?`,
		databaseTime(tx.now), reason, current.ID, expectedGeneration)
	if err != nil {
		return domain.GroupMembership{}, dbError(err)
	}
	if err := requireChanged(result); err != nil {
		return domain.GroupMembership{}, fmt.Errorf("%w: Membership changed concurrently", ErrConflict)
	}
	ended := tx.now
	current.Interval.Until = &ended
	current.EndReason = reason
	return current, nil
}

func (tx *PlatformTx) availableGroupOwners(ctx context.Context, groupID domain.GroupID, except domain.UserID) (int, error) {
	var count int
	err := tx.rw.QueryRowContext(ctx, `SELECT COUNT(*) FROM group_memberships membership
		JOIN users account ON account.id = membership.user_id
		WHERE membership.group_id = ? AND membership.role = 'owner'
		  AND membership.effective_until IS NULL AND account.lifecycle = 'active'
		  AND membership.user_id <> ?`, groupID, except).Scan(&count)
	return count, err
}

// RestoreGroupOwner is the only transition out of owner_unavailable.
func (tx *PlatformTx) RestoreGroupOwner(ctx context.Context, groupID domain.GroupID,
	userID domain.UserID) (domain.Group, domain.GroupMembership, error) {
	group, err := tx.GetGroup(ctx, groupID)
	if err != nil {
		return domain.Group{}, domain.GroupMembership{}, err
	}
	if group.Lifecycle != domain.GroupLifecycleOwnerUnavailable {
		return domain.Group{}, domain.GroupMembership{}, fmt.Errorf("%w: Group owner is available", ErrConflict)
	}
	user, err := tx.GetPlatformUser(ctx, userID)
	if err != nil {
		return domain.Group{}, domain.GroupMembership{}, err
	}
	if user.Lifecycle != domain.UserLifecycleActive {
		return domain.Group{}, domain.GroupMembership{}, fmt.Errorf("%w: replacement owner is not active", ErrConflict)
	}
	membership, err := tx.CurrentGroupMembership(ctx, groupID, userID)
	if err != nil {
		return domain.Group{}, domain.GroupMembership{}, err
	}
	if membership.Role != domain.GroupRoleOwner {
		if membership.Generation == ^uint64(0) {
			return domain.Group{}, domain.GroupMembership{}, fmt.Errorf("Membership generation is exhausted")
		}
		if _, err := tx.rw.ExecContext(ctx, `UPDATE server_delegations SET
			effective_until = ?, end_reason = 'membership_generation_changed'
			WHERE grantee_membership_id = ? AND effective_until IS NULL`,
			databaseTime(tx.now), membership.ID); err != nil {
			return domain.Group{}, domain.GroupMembership{}, dbError(err)
		}
		if _, err := tx.rw.ExecContext(ctx, `UPDATE group_memberships SET
			effective_until = ?, end_reason = 'owner_restored'
			WHERE id = ? AND effective_until IS NULL`, databaseTime(tx.now), membership.ID); err != nil {
			return domain.Group{}, domain.GroupMembership{}, dbError(err)
		}
		id, err := newID("membership")
		if err != nil {
			return domain.Group{}, domain.GroupMembership{}, err
		}
		membership = domain.GroupMembership{ID: id, GroupID: groupID, UserID: userID,
			Role: domain.GroupRoleOwner, Generation: membership.Generation + 1,
			Interval: domain.EffectiveInterval{From: tx.now}}
		if _, err := tx.rw.ExecContext(ctx, `INSERT INTO group_memberships (
			id, group_id, user_id, role, generation, effective_from
		) VALUES (?, ?, ?, 'owner', ?, ?)`, membership.ID, groupID, userID,
			membership.Generation, databaseTime(tx.now)); err != nil {
			return domain.Group{}, domain.GroupMembership{}, dbError(err)
		}
	}
	result, err := tx.rw.ExecContext(ctx, `UPDATE groups SET lifecycle = 'active', updated_at = ?
		WHERE id = ? AND lifecycle = 'owner_unavailable'`, databaseTime(tx.now), groupID)
	if err != nil {
		return domain.Group{}, domain.GroupMembership{}, dbError(err)
	}
	if err := requireChanged(result); err != nil {
		return domain.Group{}, domain.GroupMembership{}, fmt.Errorf("%w: Group changed concurrently", ErrConflict)
	}
	group, err = tx.GetGroup(ctx, groupID)
	return group, membership, err
}

// CloseGroup closes all Group-derived authorization while preserving history.
func (tx *PlatformTx) CloseGroup(ctx context.Context, groupID domain.GroupID, reason string) (domain.Group, error) {
	if reason == "" {
		return domain.Group{}, fmt.Errorf("%w: Group close reason is required", ErrInvalid)
	}
	result, err := tx.rw.ExecContext(ctx, `UPDATE groups SET lifecycle = 'closing', updated_at = ?
		WHERE id = ? AND lifecycle = 'active'`, databaseTime(tx.now), groupID)
	if err != nil {
		return domain.Group{}, dbError(err)
	}
	if err := requireChanged(result); err != nil {
		return domain.Group{}, fmt.Errorf("%w: Group is not closable", ErrConflict)
	}
	if _, err := tx.rw.ExecContext(ctx, `UPDATE server_delegations SET
		effective_until = ?, end_reason = 'group_closed'
		WHERE group_id = ? AND effective_until IS NULL`, databaseTime(tx.now), groupID); err != nil {
		return domain.Group{}, dbError(err)
	}
	if _, err := tx.rw.ExecContext(ctx, `UPDATE group_memberships SET
		effective_until = ?, end_reason = 'group_closed'
		WHERE group_id = ? AND effective_until IS NULL`, databaseTime(tx.now), groupID); err != nil {
		return domain.Group{}, dbError(err)
	}
	if _, err := tx.rw.ExecContext(ctx, `UPDATE group_invitations SET
		state = CASE WHEN expires_at <= ? THEN 'expired' ELSE 'revoked' END, responded_at = ?
		WHERE group_id = ? AND state = 'pending'`, tx.now, tx.now, groupID); err != nil {
		return domain.Group{}, dbError(err)
	}
	result, err = tx.rw.ExecContext(ctx, `UPDATE groups SET lifecycle = 'closed',
		closed_at = ?, close_reason = ?, updated_at = ?
		WHERE id = ? AND lifecycle = 'closing'`, databaseTime(tx.now), reason, databaseTime(tx.now), groupID)
	if err != nil {
		return domain.Group{}, dbError(err)
	}
	if err := requireChanged(result); err != nil {
		return domain.Group{}, fmt.Errorf("%w: Group close did not commit", ErrConflict)
	}
	return tx.GetGroup(ctx, groupID)
}

// SetServerDelegation replaces one current Membership/Server grant with a new generation.
func (tx *PlatformTx) SetServerDelegation(ctx context.Context, groupID domain.GroupID,
	serverID domain.ServerID, grantor domain.UserID, membershipID string,
	actions []domain.Action) (domain.ServerDelegation, error) {
	normalized, err := domain.NormalizeDelegatedActions(actions)
	if err != nil {
		return domain.ServerDelegation{}, fmt.Errorf("%w: %v", ErrInvalid, err)
	}
	group, err := tx.GetGroup(ctx, groupID)
	if err != nil {
		return domain.ServerDelegation{}, err
	}
	if group.Lifecycle != domain.GroupLifecycleActive {
		return domain.ServerDelegation{}, fmt.Errorf("%w: Group is not active", ErrConflict)
	}
	grantorUser, err := tx.GetPlatformUser(ctx, grantor)
	if err != nil {
		return domain.ServerDelegation{}, err
	}
	if grantorUser.Lifecycle != domain.UserLifecycleActive {
		return domain.ServerDelegation{}, fmt.Errorf("%w: grantor is not active", ErrConflict)
	}
	if _, err := tx.CurrentGroupMembership(ctx, groupID, grantor); err != nil {
		if !errors.Is(err, ErrNotFound) {
			return domain.ServerDelegation{}, err
		}
		return domain.ServerDelegation{}, fmt.Errorf("%w: grantor is not a current Group member", ErrConflict)
	}
	var membership domain.GroupMembership
	var memberLifecycle domain.UserLifecycle
	var from time.Time
	err = tx.rw.QueryRowContext(ctx, `SELECT membership.id, membership.group_id,
		membership.user_id, membership.role, membership.generation, membership.effective_from,
		account.lifecycle FROM group_memberships membership
		JOIN users account ON account.id = membership.user_id
		WHERE membership.id = ? AND membership.effective_until IS NULL`, membershipID).Scan(
		&membership.ID, &membership.GroupID, &membership.UserID, &membership.Role,
		&membership.Generation, &from, &memberLifecycle)
	if errorsIsNoRows(err) {
		return domain.ServerDelegation{}, fmt.Errorf("%w: grantee Membership is unavailable", ErrConflict)
	}
	if err != nil {
		return domain.ServerDelegation{}, err
	}
	if membership.GroupID != groupID || memberLifecycle != domain.UserLifecycleActive {
		return domain.ServerDelegation{}, fmt.Errorf("%w: grantee Membership is unavailable", ErrConflict)
	}
	membership.Interval.From, err = readTime(from)
	if err != nil {
		return domain.ServerDelegation{}, err
	}
	var assignmentID string
	var owner domain.UserID
	if err := tx.rw.QueryRowContext(ctx, `SELECT id, owner_id FROM server_assignments
		WHERE server_id = ? AND effective_from <= ?
		  AND (effective_until IS NULL OR effective_until > ?)`, serverID,
		databaseTime(tx.now), databaseTime(tx.now)).Scan(&assignmentID, &owner); err != nil {
		if errorsIsNoRows(err) {
			return domain.ServerDelegation{}, fmt.Errorf("%w: Server Owner is unavailable", ErrConflict)
		}
		return domain.ServerDelegation{}, err
	}
	if owner != grantor {
		return domain.ServerDelegation{}, fmt.Errorf("%w: only the current Server Owner may delegate", ErrConflict)
	}
	var previous uint64
	if err := tx.rw.QueryRowContext(ctx, `SELECT COALESCE(MAX(generation), 0)
		FROM server_delegations WHERE grantee_membership_id = ? AND server_id = ?`,
		membershipID, serverID).Scan(&previous); err != nil {
		return domain.ServerDelegation{}, err
	}
	if _, err := tx.rw.ExecContext(ctx, `UPDATE server_delegations SET
		effective_until = ?, end_reason = 'replaced'
		WHERE grantee_membership_id = ? AND server_id = ? AND effective_until IS NULL`,
		databaseTime(tx.now), membershipID, serverID); err != nil {
		return domain.ServerDelegation{}, dbError(err)
	}
	raw, err := json.Marshal(normalized)
	if err != nil {
		return domain.ServerDelegation{}, err
	}
	id, err := newID("delegation")
	if err != nil {
		return domain.ServerDelegation{}, err
	}
	generation := previous + 1
	if generation == 0 {
		return domain.ServerDelegation{}, fmt.Errorf("Delegation generation is exhausted")
	}
	if _, err := tx.rw.ExecContext(ctx, `INSERT INTO server_delegations (
		id, group_id, server_id, owner_assignment_id, grantor_user_id,
		grantee_membership_id, membership_generation, generation, actions_json, effective_from
	) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, id, groupID, serverID, assignmentID,
		grantor, membershipID, membership.Generation, generation, string(raw), databaseTime(tx.now)); err != nil {
		return domain.ServerDelegation{}, dbError(err)
	}
	return domain.ServerDelegation{ID: id, GroupID: groupID, ServerID: serverID,
		OwnerAssignmentID: assignmentID, GrantorUserID: grantor,
		GranteeMembershipID: membershipID, MembershipGeneration: membership.Generation,
		Generation: generation, Actions: normalized, Interval: domain.EffectiveInterval{From: tx.now}}, nil
}

// RevokeServerDelegation closes one exact current generation.
func (tx *PlatformTx) RevokeServerDelegation(ctx context.Context, id string,
	grantor domain.UserID, expectedGeneration uint64, reason string) (domain.ServerDelegation, error) {
	if id == "" || grantor == "" || expectedGeneration == 0 || reason == "" {
		return domain.ServerDelegation{}, fmt.Errorf("%w: Delegation revocation is invalid", ErrInvalid)
	}
	delegation, err := scanServerDelegation(tx.rw.QueryRowContext(ctx, serverDelegationSelect+`
		WHERE delegation.id = ? AND delegation.effective_until IS NULL`, id))
	if errorsIsNoRows(err) {
		return domain.ServerDelegation{}, ErrNotFound
	}
	if err != nil {
		return domain.ServerDelegation{}, err
	}
	if delegation.GrantorUserID != grantor || delegation.Generation != expectedGeneration {
		return domain.ServerDelegation{}, fmt.Errorf("%w: Delegation owner or generation changed", ErrConflict)
	}
	group, err := tx.GetGroup(ctx, delegation.GroupID)
	if err != nil {
		return domain.ServerDelegation{}, err
	}
	if group.Lifecycle != domain.GroupLifecycleActive {
		return domain.ServerDelegation{}, fmt.Errorf("%w: Group is not active", ErrConflict)
	}
	if _, err := tx.CurrentGroupMembership(ctx, delegation.GroupID, grantor); err != nil {
		if !errors.Is(err, ErrNotFound) {
			return domain.ServerDelegation{}, err
		}
		return domain.ServerDelegation{}, fmt.Errorf("%w: grantor is not a current Group member", ErrConflict)
	}
	var currentOwner domain.UserID
	if err := tx.rw.QueryRowContext(ctx, `SELECT owner_id FROM server_assignments
		WHERE id = ? AND server_id = ? AND effective_from <= ?
		  AND (effective_until IS NULL OR effective_until > ?)`, delegation.OwnerAssignmentID,
		delegation.ServerID, databaseTime(tx.now), databaseTime(tx.now)).Scan(&currentOwner); err != nil {
		if errorsIsNoRows(err) {
			return domain.ServerDelegation{}, fmt.Errorf("%w: Server Owner assignment changed", ErrConflict)
		}
		return domain.ServerDelegation{}, err
	}
	if currentOwner != grantor {
		return domain.ServerDelegation{}, fmt.Errorf("%w: only the current Server Owner may revoke", ErrConflict)
	}
	result, err := tx.rw.ExecContext(ctx, `UPDATE server_delegations SET
		effective_until = ?, end_reason = ?
		WHERE id = ? AND effective_until IS NULL AND generation = ?`,
		databaseTime(tx.now), reason, id, expectedGeneration)
	if err != nil {
		return domain.ServerDelegation{}, dbError(err)
	}
	if err := requireChanged(result); err != nil {
		return domain.ServerDelegation{}, fmt.Errorf("%w: Delegation changed concurrently", ErrConflict)
	}
	ended := tx.now
	delegation.Interval.Until = &ended
	delegation.EndReason = reason
	return delegation, nil
}

// CurrentServerDelegation returns one active grant for application-level
// authorization. The write path still rechecks generation and Owner inside
// its transaction, so this lookup cannot authorize a stale mutation.
func (s *Platform) CurrentServerDelegation(ctx context.Context,
	id string) (domain.ServerDelegation, error) {
	if id == "" {
		return domain.ServerDelegation{}, ErrNotFound
	}
	delegation, err := scanServerDelegation(s.db.QueryRowContext(ctx, serverDelegationSelect+`
		WHERE delegation.id = ? AND delegation.effective_until IS NULL`, id))
	if errorsIsNoRows(err) {
		return domain.ServerDelegation{}, ErrNotFound
	}
	return delegation, err
}

const serverDelegationColumns = `delegation.id, delegation.group_id,
	delegation.server_id, delegation.owner_assignment_id, delegation.grantor_user_id,
	delegation.grantee_membership_id, delegation.membership_generation,
	delegation.generation, delegation.actions_json, delegation.effective_from,
	delegation.effective_until, delegation.end_reason`

const serverDelegationSelect = `SELECT ` + serverDelegationColumns + ` FROM server_delegations delegation `

const groupDelegationSelect = `SELECT ` + serverDelegationColumns + `,
	server_value.name, grantor.last_name, grantee.last_name FROM server_delegations delegation `

// ListGroupDelegations returns current grants with only the user-facing
// identities required by the collaboration view. Backend placement stays out.
func (s *Platform) ListGroupDelegations(ctx context.Context, groupID domain.GroupID,
	serverID domain.ServerID, role domain.Role, after string, limit int) ([]domain.GroupDelegation, error) {
	if groupID == "" || len(serverID) > 128 || len(after) > 128 || limit < 1 || limit > 200 {
		return nil, fmt.Errorf("%w: Delegation list input is invalid", ErrInvalid)
	}
	stamp := databaseTime(time.Now().UTC())
	rows, err := s.db.QueryContext(ctx, groupDelegationSelect+`
		JOIN groups group_value ON group_value.id = delegation.group_id
		JOIN servers server_value ON server_value.id = delegation.server_id
		JOIN group_memberships grantee_membership ON grantee_membership.id = delegation.grantee_membership_id
		JOIN users grantee ON grantee.id = grantee_membership.user_id
		JOIN users grantor ON grantor.id = delegation.grantor_user_id
		JOIN server_assignments assignment ON assignment.id = delegation.owner_assignment_id
		WHERE delegation.group_id = ? AND delegation.id > ?
		  AND (? OR delegation.server_id NOT IN (`+terminatingServersSQL+`))
		  AND (? = '' OR delegation.server_id = ?)
		  AND delegation.effective_from <= ?
		  AND (delegation.effective_until IS NULL OR delegation.effective_until > ?)
		  AND grantee_membership.effective_from <= ?
		  AND (grantee_membership.effective_until IS NULL OR grantee_membership.effective_until > ?)
		  AND delegation.membership_generation = grantee_membership.generation
		  AND assignment.server_id = delegation.server_id
		  AND assignment.owner_id = delegation.grantor_user_id
		  AND assignment.effective_from <= ?
		  AND (assignment.effective_until IS NULL OR assignment.effective_until > ?)
		  AND group_value.lifecycle IN ('active', 'owner_unavailable')
		  AND grantee.lifecycle = 'active'
		  AND EXISTS (
			SELECT 1 FROM group_memberships grantor_membership
			WHERE grantor_membership.group_id = delegation.group_id
			  AND grantor_membership.user_id = delegation.grantor_user_id
			  AND grantor_membership.effective_from <= ?
			  AND (grantor_membership.effective_until IS NULL OR grantor_membership.effective_until > ?)
		  )
		ORDER BY delegation.id LIMIT ?`, groupID, after, role != domain.RoleUser, serverID, serverID, stamp, stamp, stamp, stamp,
		stamp, stamp, stamp, stamp, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var delegations []domain.GroupDelegation
	for rows.Next() {
		delegation, err := scanGroupDelegation(rows)
		if err != nil {
			return nil, err
		}
		delegations = append(delegations, delegation)
	}
	return delegations, rows.Err()
}

func scanServerDelegation(scanner scanner) (domain.ServerDelegation, error) {
	var delegation domain.ServerDelegation
	var actions string
	var from time.Time
	var until sql.NullTime
	if err := scanner.Scan(&delegation.ID, &delegation.GroupID, &delegation.ServerID,
		&delegation.OwnerAssignmentID, &delegation.GrantorUserID,
		&delegation.GranteeMembershipID, &delegation.MembershipGeneration,
		&delegation.Generation, &actions, &from, &until, &delegation.EndReason); err != nil {
		return domain.ServerDelegation{}, err
	}
	return finishServerDelegation(delegation, actions, from, until)
}

func scanGroupDelegation(scanner scanner) (domain.GroupDelegation, error) {
	var delegation domain.GroupDelegation
	var actions string
	var from time.Time
	var until sql.NullTime
	if err := scanner.Scan(&delegation.ID, &delegation.GroupID, &delegation.ServerID,
		&delegation.OwnerAssignmentID, &delegation.GrantorUserID,
		&delegation.GranteeMembershipID, &delegation.MembershipGeneration,
		&delegation.Generation, &actions, &from, &until, &delegation.EndReason,
		&delegation.ServerName, &delegation.GrantorName, &delegation.GranteeName); err != nil {
		return domain.GroupDelegation{}, err
	}
	parsed, err := finishServerDelegation(delegation.ServerDelegation, actions, from, until)
	if err != nil {
		return domain.GroupDelegation{}, err
	}
	delegation.ServerDelegation = parsed
	return delegation, nil
}

func finishServerDelegation(delegation domain.ServerDelegation, actions string,
	from time.Time, until sql.NullTime) (domain.ServerDelegation, error) {
	if err := json.Unmarshal([]byte(actions), &delegation.Actions); err != nil {
		return domain.ServerDelegation{}, fmt.Errorf("decode Delegation actions: %w", err)
	}
	var err error
	delegation.Interval.From, err = readTime(from)
	if err != nil {
		return domain.ServerDelegation{}, err
	}
	delegation.Interval.Until, err = timePtr(until)
	return delegation, err
}

// CountEffectiveServerDelegationsForOwner returns the exact number of grants
// that an Owner transfer will invalidate without materializing them in one audit payload.
func (tx *PlatformTx) CountEffectiveServerDelegationsForOwner(ctx context.Context,
	serverID domain.ServerID, at time.Time) (uint64, error) {
	if serverID == "" || at.IsZero() {
		return 0, fmt.Errorf("%w: Server and time are required", ErrInvalid)
	}
	stamp := databaseTime(at)
	var count uint64
	err := tx.rw.QueryRowContext(ctx, `SELECT COUNT(*) FROM server_delegations delegation
		JOIN groups group_value ON group_value.id = delegation.group_id
		JOIN group_memberships membership ON membership.id = delegation.grantee_membership_id
		JOIN users grantee ON grantee.id = membership.user_id
		JOIN server_assignments assignment ON assignment.id = delegation.owner_assignment_id
		WHERE delegation.server_id = ?
		  AND delegation.effective_from <= ?
		  AND (delegation.effective_until IS NULL OR delegation.effective_until > ?)
		  AND membership.effective_from <= ?
		  AND (membership.effective_until IS NULL OR membership.effective_until > ?)
		  AND delegation.membership_generation = membership.generation
		  AND assignment.server_id = delegation.server_id
		  AND assignment.owner_id = delegation.grantor_user_id
		  AND assignment.effective_from <= ?
		  AND (assignment.effective_until IS NULL OR assignment.effective_until > ?)
		  AND group_value.lifecycle IN ('active', 'owner_unavailable')
		  AND grantee.lifecycle = 'active'
		  AND EXISTS (
			SELECT 1 FROM group_memberships grantor_membership
			WHERE grantor_membership.group_id = delegation.group_id
			  AND grantor_membership.user_id = delegation.grantor_user_id
			  AND grantor_membership.effective_from <= ?
			  AND (grantor_membership.effective_until IS NULL OR grantor_membership.effective_until > ?)
		  )`, serverID, stamp, stamp, stamp, stamp, stamp, stamp, stamp, stamp).Scan(&count)
	if err != nil {
		return 0, err
	}
	return count, nil
}

// EffectiveServerDelegations returns only grants whose User, Membership,
// Owner assignment, Group, and generations are all current at the same instant.
func (s *Platform) EffectiveServerDelegations(ctx context.Context, serverID domain.ServerID,
	userID domain.UserID, at time.Time) ([]domain.DelegationAccess, error) {
	if serverID == "" || userID == "" || at.IsZero() {
		return nil, fmt.Errorf("%w: Delegation lookup identity is invalid", ErrInvalid)
	}
	stamp := databaseTime(at)
	rows, err := s.db.QueryContext(ctx, `SELECT g.id, g.name, d.id, d.generation,
		member.id, member.generation, d.actions_json
		`+delegationAccessSQL+` AND d.server_id = @server ORDER BY d.id`,
		sql.Named("access_user", userID), sql.Named("access_at", stamp), sql.Named("server", serverID))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var access []domain.DelegationAccess
	for rows.Next() {
		var grant domain.DelegationAccess
		var actions string
		if err := rows.Scan(&grant.GroupID, &grant.GroupName, &grant.DelegationID, &grant.DelegationGeneration,
			&grant.MembershipID, &grant.MembershipGeneration, &actions); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(actions), &grant.Actions); err != nil {
			return nil, fmt.Errorf("decode Delegation actions: %w", err)
		}
		access = append(access, grant)
	}
	return access, rows.Err()
}

func validGroupRole(role domain.GroupRole) bool {
	return role == domain.GroupRoleOwner || role == domain.GroupRoleAdmin || role == domain.GroupRoleMember
}
