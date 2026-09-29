package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Ithildur/virtoka/internal/domain"
)

// GroupInvitationCreate targets one normalized email.
type GroupInvitationCreate struct {
	GroupID       domain.GroupID
	InviterUserID domain.UserID
	InviteeEmail  string
	ExpiresAt     time.Time
}

// GroupInvitationResponse is the factual result of accepting or rejecting an invitation.
type GroupInvitationResponse struct {
	Invitation domain.GroupInvitation  `json:"invitation"`
	Membership *domain.GroupMembership `json:"membership,omitzero"`
}

// CreateGroup creates the Group and its first owner Membership atomically.
func (tx *PlatformTx) CreateGroup(ctx context.Context, creator domain.UserID, name string) (domain.Group, domain.GroupMembership, error) {
	name = strings.TrimSpace(name)
	if creator == "" || name == "" || utf8.RuneCountInString(name) > 80 {
		return domain.Group{}, domain.GroupMembership{}, fmt.Errorf("%w: Group creator and bounded name are required", ErrInvalid)
	}
	user, err := tx.GetPlatformUser(ctx, creator)
	if err != nil {
		return domain.Group{}, domain.GroupMembership{}, err
	}
	if user.Lifecycle != domain.UserLifecycleActive {
		return domain.Group{}, domain.GroupMembership{}, fmt.Errorf("%w: Group creator is not active", ErrConflict)
	}
	groupID, err := newID("group")
	if err != nil {
		return domain.Group{}, domain.GroupMembership{}, err
	}
	membershipID, err := newID("membership")
	if err != nil {
		return domain.Group{}, domain.GroupMembership{}, err
	}
	now := databaseTime(tx.now)
	if _, err := tx.rw.ExecContext(ctx, `INSERT INTO groups (
		id, creator_user_id, name, lifecycle, created_at, updated_at
	) VALUES (?, ?, ?, 'active', ?, ?)`, groupID, creator, name, now, now); err != nil {
		return domain.Group{}, domain.GroupMembership{}, dbError(err)
	}
	if _, err := tx.rw.ExecContext(ctx, `INSERT INTO group_memberships (
		id, group_id, user_id, role, generation, effective_from
	) VALUES (?, ?, ?, 'owner', 1, ?)`, membershipID, groupID, creator, now); err != nil {
		return domain.Group{}, domain.GroupMembership{}, dbError(err)
	}
	group := domain.Group{ID: domain.GroupID(groupID), CreatorUserID: creator, Name: name,
		Lifecycle: domain.GroupLifecycleActive, CreatedAt: tx.now, UpdatedAt: tx.now}
	membership := domain.GroupMembership{ID: membershipID, GroupID: group.ID, UserID: creator,
		Role: domain.GroupRoleOwner, Generation: 1, Interval: domain.EffectiveInterval{From: tx.now}}
	return group, membership, nil
}

// GetGroup reads one Group without implying that the caller may access it.
func (s *Platform) GetGroup(ctx context.Context, id domain.GroupID) (domain.Group, error) {
	return getGroup(ctx, s.db, id)
}

// GetGroup reads one Group inside the current write transaction.
func (tx *PlatformTx) GetGroup(ctx context.Context, id domain.GroupID) (domain.Group, error) {
	return getGroup(ctx, tx.rw, id)
}

func getGroup(ctx context.Context, queryer sqlQueryer, id domain.GroupID) (domain.Group, error) {
	var group domain.Group
	var createdAt, updatedAt time.Time
	var closedAt sql.NullTime
	err := queryer.QueryRowContext(ctx, `SELECT id, creator_user_id, name, lifecycle,
		created_at, updated_at, closed_at, close_reason FROM groups WHERE id = ?`, id).Scan(
		&group.ID, &group.CreatorUserID, &group.Name, &group.Lifecycle,
		&createdAt, &updatedAt, &closedAt, &group.CloseReason)
	if errorsIsNoRows(err) {
		return domain.Group{}, ErrNotFound
	}
	if err != nil {
		return domain.Group{}, err
	}
	group.CreatedAt, err = readTime(createdAt)
	if err != nil {
		return domain.Group{}, err
	}
	group.UpdatedAt, err = readTime(updatedAt)
	if err != nil {
		return domain.Group{}, err
	}
	group.ClosedAt, err = timePtr(closedAt)
	return group, err
}

// GroupFilter limits groups by current membership and visible search fields.
// An empty UserID selects the administrative view.
type GroupFilter struct {
	ListSearch
	UserID domain.UserID
}

// ListGroups applies membership and search before pagination.
func (s *Platform) ListGroups(ctx context.Context, filter GroupFilter, after domain.GroupID, limit int) ([]domain.Group, error) {
	if limit < 1 || limit > 200 {
		return nil, fmt.Errorf("%w: Group list input is invalid", ErrInvalid)
	}
	rows, err := s.db.QueryContext(ctx, `SELECT group_value.id, group_value.creator_user_id,
		group_value.name, group_value.lifecycle, group_value.created_at, group_value.updated_at,
		group_value.closed_at, group_value.close_reason
		FROM groups group_value
		WHERE (? = '' OR EXISTS (SELECT 1 FROM group_memberships membership
		  WHERE membership.group_id = group_value.id AND membership.user_id = ?
		    AND membership.effective_until IS NULL))
		  AND (strpos(lower(concat_ws(' ', group_value.name, group_value.id, group_value.lifecycle)), ?) > 0
		    OR group_value.lifecycle IN (SELECT jsonb_array_elements_text(?::jsonb)))
		  AND group_value.id > ? ORDER BY group_value.id LIMIT ?`, filter.UserID, filter.UserID,
		filter.query(), filter.valuesJSON(), after, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanGroups(rows, limit)
}

func scanGroups(rows *sql.Rows, limit int) ([]domain.Group, error) {
	groups := make([]domain.Group, 0, limit)
	for rows.Next() {
		var group domain.Group
		var createdAt, updatedAt time.Time
		var closedAt sql.NullTime
		if err := rows.Scan(&group.ID, &group.CreatorUserID, &group.Name, &group.Lifecycle,
			&createdAt, &updatedAt, &closedAt, &group.CloseReason); err != nil {
			return nil, err
		}
		var err error
		group.CreatedAt, err = readTime(createdAt)
		if err != nil {
			return nil, err
		}
		group.UpdatedAt, err = readTime(updatedAt)
		if err != nil {
			return nil, err
		}
		group.ClosedAt, err = timePtr(closedAt)
		if err != nil {
			return nil, err
		}
		groups = append(groups, group)
	}
	return groups, rows.Err()
}

// CurrentGroupMembership returns the current immutable interval for one User.
func (s *Platform) CurrentGroupMembership(ctx context.Context, groupID domain.GroupID, userID domain.UserID) (domain.GroupMembership, error) {
	return currentGroupMembership(ctx, s.db, groupID, userID)
}

// CurrentGroupMembership returns the current interval inside a write transaction.
func (tx *PlatformTx) CurrentGroupMembership(ctx context.Context, groupID domain.GroupID, userID domain.UserID) (domain.GroupMembership, error) {
	return currentGroupMembership(ctx, tx.rw, groupID, userID)
}

func currentGroupMembership(ctx context.Context, queryer sqlQueryer, groupID domain.GroupID, userID domain.UserID) (domain.GroupMembership, error) {
	membership, err := scanGroupMembership(queryer.QueryRowContext(ctx, `SELECT id, group_id,
		user_id, role, generation, effective_from, effective_until, end_reason
		FROM group_memberships WHERE group_id = ? AND user_id = ? AND effective_until IS NULL`, groupID, userID))
	if errorsIsNoRows(err) {
		return domain.GroupMembership{}, ErrNotFound
	}
	return membership, err
}

// ListGroupMemberships returns current Memberships and their authorization generations.
func (s *Platform) ListGroupMemberships(ctx context.Context, groupID domain.GroupID,
	after string, limit int) ([]domain.GroupMember, error) {
	if groupID == "" || len(after) > 128 || limit < 1 || limit > 200 {
		return nil, fmt.Errorf("%w: Membership list input is invalid", ErrInvalid)
	}
	rows, err := s.db.QueryContext(ctx, `SELECT membership.id, membership.group_id,
		membership.user_id, membership.role, membership.generation,
		membership.effective_from, membership.effective_until, membership.end_reason,
		account.last_name, account.lifecycle FROM group_memberships membership
		JOIN users account ON account.id = membership.user_id
		WHERE membership.group_id = ? AND membership.effective_until IS NULL
		  AND membership.id > ? ORDER BY membership.id LIMIT ?`,
		groupID, after, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	members := make([]domain.GroupMember, 0, limit)
	for rows.Next() {
		var member domain.GroupMember
		var from time.Time
		var until sql.NullTime
		if err := rows.Scan(&member.Membership.ID, &member.Membership.GroupID,
			&member.Membership.UserID, &member.Membership.Role, &member.Membership.Generation,
			&from, &until, &member.Membership.EndReason, &member.LastName, &member.Lifecycle); err != nil {
			return nil, err
		}
		var err error
		member.Membership.Interval.From, err = readTime(from)
		if err != nil {
			return nil, err
		}
		member.Membership.Interval.Until, err = timePtr(until)
		if err != nil {
			return nil, err
		}
		members = append(members, member)
	}
	return members, rows.Err()
}

func scanGroupMembership(scanner scanner) (domain.GroupMembership, error) {
	var membership domain.GroupMembership
	var from time.Time
	var until sql.NullTime
	if err := scanner.Scan(&membership.ID, &membership.GroupID, &membership.UserID,
		&membership.Role, &membership.Generation, &from, &until, &membership.EndReason); err != nil {
		return domain.GroupMembership{}, err
	}
	var err error
	membership.Interval.From, err = readTime(from)
	if err != nil {
		return domain.GroupMembership{}, err
	}
	membership.Interval.Until, err = timePtr(until)
	return membership, err
}

// RenameGroup updates only the display name of an active Group.
func (tx *PlatformTx) RenameGroup(ctx context.Context, groupID domain.GroupID, name string) (domain.Group, error) {
	name = strings.TrimSpace(name)
	if name == "" || utf8.RuneCountInString(name) > 80 {
		return domain.Group{}, fmt.Errorf("%w: Group name is invalid", ErrInvalid)
	}
	result, err := tx.rw.ExecContext(ctx, `UPDATE groups SET name = ?, updated_at = ?
		WHERE id = ? AND lifecycle = 'active'`, name, databaseTime(tx.now), groupID)
	if err != nil {
		return domain.Group{}, dbError(err)
	}
	if err := requireChanged(result); err != nil {
		return domain.Group{}, fmt.Errorf("%w: Group is not active", ErrConflict)
	}
	return tx.GetGroup(ctx, groupID)
}

// CreateGroupInvitation creates one target-bound invitation. Acceptance still
// requires the matching active authenticated User.
func (tx *PlatformTx) CreateGroupInvitation(ctx context.Context, input GroupInvitationCreate) (domain.GroupInvitation, error) {
	if input.GroupID == "" || input.InviterUserID == "" {
		return domain.GroupInvitation{}, fmt.Errorf("%w: Group invitation identity is required", ErrInvalid)
	}
	expiresAt := input.ExpiresAt.UTC()
	if input.ExpiresAt.IsZero() || !expiresAt.After(tx.now) || expiresAt.After(tx.now.Add(30*24*time.Hour)) {
		return domain.GroupInvitation{}, fmt.Errorf("%w: Group invitation expiry is invalid", ErrInvalid)
	}
	input.InviteeEmail = normalizeGroupEmail(input.InviteeEmail)
	if !validGroupEmail(input.InviteeEmail) {
		return domain.GroupInvitation{}, fmt.Errorf("%w: invitation email is invalid", ErrInvalid)
	}
	group, err := tx.GetGroup(ctx, input.GroupID)
	if err != nil {
		return domain.GroupInvitation{}, err
	}
	if group.Lifecycle != domain.GroupLifecycleActive {
		return domain.GroupInvitation{}, fmt.Errorf("%w: Group is not active", ErrConflict)
	}
	var inviteeID domain.UserID
	err = tx.rw.QueryRowContext(ctx, `SELECT id FROM users WHERE email = ? AND lifecycle = 'active'`, input.InviteeEmail).Scan(&inviteeID)
	if errorsIsNoRows(err) {
		return domain.GroupInvitation{}, fmt.Errorf("%w: invitee must be a registered active User", ErrInvalid)
	}
	if err != nil {
		return domain.GroupInvitation{}, err
	}
	var current int
	err = tx.rw.QueryRowContext(ctx, `SELECT COUNT(*) FROM group_memberships membership
			WHERE membership.group_id = ? AND membership.user_id = ? AND membership.effective_until IS NULL`, input.GroupID, inviteeID).Scan(&current)
	if err != nil {
		return domain.GroupInvitation{}, err
	}
	if current != 0 {
		return domain.GroupInvitation{}, fmt.Errorf("%w: invitee is already a Group member", ErrConflict)
	}
	now := databaseTime(tx.now)
	_, err = tx.rw.ExecContext(ctx, `UPDATE group_invitations SET state = 'expired', responded_at = ?
			WHERE group_id = ? AND invitee_user_id = ? AND state = 'pending' AND expires_at <= ?`, now, input.GroupID, inviteeID, now)
	if err != nil {
		return domain.GroupInvitation{}, dbError(err)
	}
	id, err := newID("invitation")
	if err != nil {
		return domain.GroupInvitation{}, err
	}
	_, err = tx.rw.ExecContext(ctx, `INSERT INTO group_invitations (
		id, group_id, invitee_email, invitee_user_id, inviter_user_id,
		state, expires_at, created_at
	) VALUES (?, ?, ?, ?, ?, 'pending', ?, ?)`, id, input.GroupID,
		input.InviteeEmail, inviteeID, input.InviterUserID, databaseTime(expiresAt), now)
	if err != nil {
		return domain.GroupInvitation{}, dbError(err)
	}
	payload, err := json.Marshal(map[string]any{"group_name": group.Name, "invitee_email": input.InviteeEmail})
	if err != nil {
		return domain.GroupInvitation{}, err
	}
	if _, err := tx.appendOutbox(ctx, "group.invitation.created", "group_invitation", id, payload); err != nil {
		return domain.GroupInvitation{}, err
	}
	return domain.GroupInvitation{ID: id, GroupID: input.GroupID, GroupName: group.Name, InviteeEmail: input.InviteeEmail, InviteeUserID: inviteeID,
		InviterUserID: input.InviterUserID,
		State:         domain.GroupInvitationPending, ExpiresAt: expiresAt, CreatedAt: tx.now}, nil
}

// ListPendingGroupInvitations returns only invitations the active User can accept.
func (s *Platform) ListPendingGroupInvitations(ctx context.Context, user domain.User,
	after string, limit int) ([]domain.GroupInvitation, error) {
	if user.ID == "" || user.Lifecycle != domain.UserLifecycleActive || len(after) > 128 || limit < 1 || limit > 200 {
		return nil, fmt.Errorf("%w: active User is required", ErrInvalid)
	}
	rows, err := s.db.QueryContext(ctx, `SELECT invitation.id, invitation.group_id, group_record.name,
		invitation.invitee_email, COALESCE(invitation.invitee_user_id, ''), invitation.inviter_user_id, invitation.state, invitation.expires_at,
		invitation.created_at, invitation.responded_at
		FROM group_invitations invitation JOIN groups group_record ON group_record.id = invitation.group_id
		WHERE invitation.state = 'pending' AND invitation.expires_at > ?
		  AND invitation.invitee_user_id = ? AND invitation.id > ? ORDER BY invitation.id LIMIT ?`, databaseTime(time.Now().UTC()), user.ID, after, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var invitations []domain.GroupInvitation
	for rows.Next() {
		invitation, err := scanGroupInvitation(rows)
		if err != nil {
			return nil, err
		}
		invitations = append(invitations, invitation)
	}
	return invitations, rows.Err()
}

// RespondGroupInvitation accepts or rejects one target-bound invitation.
func (tx *PlatformTx) RespondGroupInvitation(ctx context.Context, invitationID string, user domain.UserID, accept bool) (GroupInvitationResponse, error) {
	if invitationID == "" || user == "" {
		return GroupInvitationResponse{}, fmt.Errorf("%w: invitation and User are required", ErrInvalid)
	}
	principal, err := tx.GetPlatformUser(ctx, user)
	if err != nil {
		return GroupInvitationResponse{}, err
	}
	if principal.Lifecycle != domain.UserLifecycleActive {
		return GroupInvitationResponse{}, fmt.Errorf("%w: invitee is not active", ErrConflict)
	}
	invitation, err := scanGroupInvitation(tx.rw.QueryRowContext(ctx, `SELECT invitation.id,
		invitation.group_id, group_record.name, invitation.invitee_email, COALESCE(invitation.invitee_user_id, ''), invitation.inviter_user_id,
		invitation.state, invitation.expires_at, invitation.created_at, invitation.responded_at
		FROM group_invitations invitation JOIN groups group_record ON group_record.id = invitation.group_id
		WHERE invitation.id = ?`, invitationID))
	if errorsIsNoRows(err) {
		return GroupInvitationResponse{}, ErrNotFound
	}
	if err != nil {
		return GroupInvitationResponse{}, err
	}
	if invitation.State != domain.GroupInvitationPending {
		return GroupInvitationResponse{}, fmt.Errorf("%w: invitation is no longer pending", ErrConflict)
	}
	if invitation.InviteeUserID != user {
		return GroupInvitationResponse{}, fmt.Errorf("%w: invitation target differs from User", ErrConflict)
	}
	state := domain.GroupInvitationRejected
	if !invitation.ExpiresAt.After(tx.now) {
		state = domain.GroupInvitationExpired
	} else if accept {
		state = domain.GroupInvitationAccepted
	}
	if err := tx.finishGroupInvitation(ctx, &invitation, state); err != nil {
		return GroupInvitationResponse{}, err
	}
	response := GroupInvitationResponse{Invitation: invitation}
	if state != domain.GroupInvitationAccepted {
		return response, nil
	}
	var previous uint64
	if err := tx.rw.QueryRowContext(ctx, `SELECT COALESCE(MAX(generation), 0)
		FROM group_memberships WHERE group_id = ? AND user_id = ?`, invitation.GroupID, user).Scan(&previous); err != nil {
		return GroupInvitationResponse{}, err
	}
	membershipID, err := newID("membership")
	if err != nil {
		return GroupInvitationResponse{}, err
	}
	if _, err := tx.rw.ExecContext(ctx, `INSERT INTO group_memberships (
		id, group_id, user_id, role, generation, effective_from
	) VALUES (?, ?, ?, 'member', ?, ?)`, membershipID, invitation.GroupID, user,
		previous+1, databaseTime(tx.now)); err != nil {
		return GroupInvitationResponse{}, dbError(err)
	}
	membership := domain.GroupMembership{ID: membershipID, GroupID: invitation.GroupID,
		UserID: user, Role: domain.GroupRoleMember, Generation: previous + 1,
		Interval: domain.EffectiveInterval{From: tx.now}}
	response.Membership = &membership
	return response, nil
}

// RevokeGroupInvitation closes one pending invitation without deleting its audit history.
func (tx *PlatformTx) RevokeGroupInvitation(ctx context.Context, groupID domain.GroupID, invitationID string) (domain.GroupInvitation, error) {
	if groupID == "" || invitationID == "" {
		return domain.GroupInvitation{}, fmt.Errorf("%w: Group and invitation are required", ErrInvalid)
	}
	invitation, err := scanGroupInvitation(tx.rw.QueryRowContext(ctx, `SELECT invitation.id,
		invitation.group_id, group_record.name, invitation.invitee_email, COALESCE(invitation.invitee_user_id, ''), invitation.inviter_user_id,
		invitation.state, invitation.expires_at, invitation.created_at, invitation.responded_at
		FROM group_invitations invitation JOIN groups group_record ON group_record.id = invitation.group_id
		WHERE invitation.id = ? AND invitation.group_id = ?`, invitationID, groupID))
	if errorsIsNoRows(err) {
		return domain.GroupInvitation{}, ErrNotFound
	}
	if err != nil {
		return domain.GroupInvitation{}, err
	}
	if !invitation.ExpiresAt.After(tx.now) {
		return domain.GroupInvitation{}, fmt.Errorf("%w: invitation has expired", ErrConflict)
	}
	if err := tx.finishGroupInvitation(ctx, &invitation, domain.GroupInvitationRevoked); err != nil {
		return domain.GroupInvitation{}, err
	}
	return invitation, nil
}

func (tx *PlatformTx) finishGroupInvitation(ctx context.Context, invitation *domain.GroupInvitation, state domain.GroupInvitationState) error {
	result, err := tx.rw.ExecContext(ctx, `UPDATE group_invitations i SET state = ?, responded_at = ?
		FROM groups g WHERE i.id = ? AND i.state = 'pending' AND g.id = i.group_id
		  AND (g.lifecycle = 'active' OR ?)`, state, tx.now, invitation.ID, state == domain.GroupInvitationExpired)
	if err != nil {
		return dbError(err)
	}
	if err := requireChanged(result); err != nil {
		return fmt.Errorf("%w: invitation is no longer pending or Group is inactive", ErrConflict)
	}
	invitation.State = state
	responded := tx.now
	invitation.RespondedAt = &responded
	return nil
}

func scanGroupInvitation(scanner scanner) (domain.GroupInvitation, error) {
	var invitation domain.GroupInvitation
	var expiresAt, createdAt time.Time
	var respondedAt sql.NullTime
	if err := scanner.Scan(&invitation.ID, &invitation.GroupID, &invitation.GroupName,
		&invitation.InviteeEmail, &invitation.InviteeUserID, &invitation.InviterUserID, &invitation.State,
		&expiresAt, &createdAt, &respondedAt); err != nil {
		return domain.GroupInvitation{}, err
	}
	var err error
	invitation.ExpiresAt, err = readTime(expiresAt)
	if err != nil {
		return domain.GroupInvitation{}, err
	}
	invitation.CreatedAt, err = readTime(createdAt)
	if err != nil {
		return domain.GroupInvitation{}, err
	}
	invitation.RespondedAt, err = timePtr(respondedAt)
	return invitation, err
}

// ListGroupInvitations returns bounded invitation history for Group managers.
func (s *Platform) ListGroupInvitations(ctx context.Context, groupID domain.GroupID,
	after string, limit int) ([]domain.GroupInvitation, error) {
	if groupID == "" || limit < 1 || limit > 200 {
		return nil, fmt.Errorf("%w: invitation list input is invalid", ErrInvalid)
	}
	rows, err := s.db.QueryContext(ctx, `SELECT invitation.id, invitation.group_id, group_record.name,
		invitation.invitee_email, COALESCE(invitation.invitee_user_id, ''), invitation.inviter_user_id,
		CASE WHEN invitation.state = 'pending' AND invitation.expires_at <= now() THEN 'expired' ELSE invitation.state END,
		invitation.expires_at, invitation.created_at, invitation.responded_at
		FROM group_invitations invitation JOIN groups group_record ON group_record.id = invitation.group_id
		WHERE invitation.group_id = ? AND invitation.id > ? ORDER BY invitation.id LIMIT ?`,
		groupID, after, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	invitations := make([]domain.GroupInvitation, 0, limit)
	for rows.Next() {
		invitation, err := scanGroupInvitation(rows)
		if err != nil {
			return nil, err
		}
		invitations = append(invitations, invitation)
	}
	return invitations, rows.Err()
}

func normalizeGroupEmail(value string) string {
	return strings.ToLower(strings.TrimSpace(value))
}

func validGroupEmail(value string) bool {
	if value == "" || len(value) > 254 || strings.Count(value, "@") != 1 || strings.ContainsAny(value, "\r\n") {
		return false
	}
	local, host, _ := strings.Cut(value, "@")
	return local != "" && host != ""
}
