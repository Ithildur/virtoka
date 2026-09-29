package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/nicpolicy"
)

const (
	maximumEmergencyBlockLifetime = 30 * 24 * time.Hour
	maximumEmergencyDenyRules     = 4_096
)

// EmergencyNetworkBlockCreate is one administrator-confirmed bounded deny.
// Confirmation text is checked by the application service and is never
// persisted as policy content.
type EmergencyNetworkBlockCreate struct {
	Scope     domain.EmergencyNetworkScope
	ScopeID   string
	Deny      []domain.NICDenyRule
	Reason    string
	ExpiresAt time.Time
	Actor     domain.PrincipalRef
	RequestID string
}

// EmergencyNetworkBlockResult includes only the durable per-Host rollouts
// created by this transition. A pending dual-control block has none.
type EmergencyNetworkBlockResult struct {
	Block      domain.EmergencyNetworkBlock `json:"block"`
	Operations []domain.Operation           `json:"operations"`
}

// EmergencyNetworkBlockView combines immutable policy content with the
// current per-Host rollout projection.
type EmergencyNetworkBlockView struct {
	domain.EmergencyNetworkBlock
	Enforcement []domain.EmergencyNetworkHostEnforcement `json:"enforcement,omitempty"`
}

func (tx *PlatformTx) CreateEmergencyNetworkBlock(ctx context.Context,
	input EmergencyNetworkBlockCreate) (EmergencyNetworkBlockResult, error) {
	if input.Actor.Role != domain.RoleAdministrator ||
		(input.Actor.Kind != domain.PrincipalKindUser && input.Actor.Kind != domain.PrincipalKindAPIToken) ||
		input.Actor.ID == "" || input.RequestID == "" {
		return EmergencyNetworkBlockResult{}, fmt.Errorf("%w: administrator browser identity is required", ErrInvalid)
	}
	reason := strings.TrimSpace(input.Reason)
	if reason == "" || len(reason) > 1024 || !utf8.ValidString(reason) || strings.ContainsRune(reason, 0) {
		return EmergencyNetworkBlockResult{}, fmt.Errorf("%w: emergency block reason is invalid", ErrInvalid)
	}
	expiresAt := input.ExpiresAt.UTC()
	if !expiresAt.After(tx.now.Add(30*time.Second)) || expiresAt.After(tx.now.Add(maximumEmergencyBlockLifetime)) {
		return EmergencyNetworkBlockResult{}, fmt.Errorf("%w: emergency block expiry must be between 30 seconds and 30 days", ErrInvalid)
	}
	deny, err := nicpolicy.CanonicalEmergencyDeny(input.Deny)
	if err != nil || len(deny) == 0 || len(deny) > 512 {
		return EmergencyNetworkBlockResult{}, fmt.Errorf("%w: emergency deny policy is invalid", ErrInvalid)
	}
	if err := tx.validateEmergencyScope(ctx, input.Scope, input.ScopeID); err != nil {
		return EmergencyNetworkBlockResult{}, err
	}
	rawDeny, err := json.Marshal(deny)
	if err != nil || len(rawDeny) > 64<<10 {
		return EmergencyNetworkBlockResult{}, fmt.Errorf("%w: emergency deny policy is too large", ErrInvalid)
	}
	dualControl, err := tx.emergencyDualControl(ctx)
	if err != nil {
		return EmergencyNetworkBlockResult{}, err
	}
	activeAdmins, err := tx.activeAdministratorCount(ctx)
	if err != nil {
		return EmergencyNetworkBlockResult{}, err
	}
	approvalRequired := input.Actor.Kind != domain.PrincipalKindAPIToken && input.Scope == domain.EmergencyScopeGlobal && dualControl && activeAdmins >= 2
	if !approvalRequired {
		if err := tx.validateEmergencyActivation(ctx, domain.EmergencyNetworkBlock{
			Scope: input.Scope, ScopeID: input.ScopeID, Deny: deny,
		}); err != nil {
			return EmergencyNetworkBlockResult{}, err
		}
	}
	id, err := newID("emergency-block")
	if err != nil {
		return EmergencyNetworkBlockResult{}, err
	}
	if _, err := tx.rw.ExecContext(ctx, `INSERT INTO emergency_network_blocks (
		id, scope_kind, scope_id, deny_json, reason, expires_at,
		creator_kind, creator_id, creator_role, approval_required, created_at
	) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, id, input.Scope, input.ScopeID,
		string(rawDeny), reason, databaseTime(expiresAt), input.Actor.Kind, input.Actor.ID,
		input.Actor.Role, approvalRequired, databaseTime(tx.now)); err != nil {
		return EmergencyNetworkBlockResult{}, dbError(err)
	}
	block, err := getEmergencyNetworkBlock(ctx, tx.rw, domain.EmergencyNetworkBlockID(id), tx.now)
	if err != nil {
		return EmergencyNetworkBlockResult{}, err
	}
	result := EmergencyNetworkBlockResult{Block: block}
	if !approvalRequired {
		result.Operations, err = tx.createEmergencyPolicyRollouts(ctx, block.ID, "activate", input.Actor, input.RequestID)
	}
	return result, err
}

func (tx *PlatformTx) ApproveEmergencyNetworkBlock(ctx context.Context, id domain.EmergencyNetworkBlockID,
	actor domain.PrincipalRef, requestID string) (EmergencyNetworkBlockResult, error) {
	if actor.Role != domain.RoleAdministrator ||
		(actor.Kind != domain.PrincipalKindUser && actor.Kind != domain.PrincipalKindAPIToken) ||
		actor.ID == "" || requestID == "" {
		return EmergencyNetworkBlockResult{}, fmt.Errorf("%w: administrator browser identity is required", ErrInvalid)
	}
	block, err := getEmergencyNetworkBlock(ctx, tx.rw, id, tx.now)
	if err != nil {
		return EmergencyNetworkBlockResult{}, err
	}
	if !block.ApprovalRequired || block.State != domain.EmergencyBlockPending ||
		block.CreatedBy.Kind == actor.Kind && block.CreatedBy.ID == actor.ID {
		return EmergencyNetworkBlockResult{}, fmt.Errorf("%w: block is not awaiting a distinct administrator", ErrConflict)
	}
	if err := tx.validateEmergencyActivation(ctx, block); err != nil {
		return EmergencyNetworkBlockResult{}, err
	}
	if _, err := tx.rw.ExecContext(ctx, `INSERT INTO emergency_network_block_approvals (
		block_id, approver_kind, approver_id, approver_role, approved_at
	) VALUES (?, ?, ?, ?, ?)`, id, actor.Kind, actor.ID, actor.Role, databaseTime(tx.now)); err != nil {
		return EmergencyNetworkBlockResult{}, dbError(err)
	}
	block, err = getEmergencyNetworkBlock(ctx, tx.rw, id, tx.now)
	if err != nil {
		return EmergencyNetworkBlockResult{}, err
	}
	operations, err := tx.createEmergencyPolicyRollouts(ctx, id, "approve", actor, requestID)
	return EmergencyNetworkBlockResult{Block: block, Operations: operations}, err
}

func (tx *PlatformTx) RevokeEmergencyNetworkBlock(ctx context.Context, id domain.EmergencyNetworkBlockID,
	actor domain.PrincipalRef, reason, requestID string) (EmergencyNetworkBlockResult, error) {
	reason = strings.TrimSpace(reason)
	if actor.Role != domain.RoleAdministrator ||
		(actor.Kind != domain.PrincipalKindUser && actor.Kind != domain.PrincipalKindAPIToken) ||
		actor.ID == "" || requestID == "" || reason == "" || len(reason) > 1024 ||
		!utf8.ValidString(reason) || strings.ContainsRune(reason, 0) {
		return EmergencyNetworkBlockResult{}, fmt.Errorf("%w: emergency revocation is invalid", ErrInvalid)
	}
	block, err := getEmergencyNetworkBlock(ctx, tx.rw, id, tx.now)
	if err != nil {
		return EmergencyNetworkBlockResult{}, err
	}
	if block.State == domain.EmergencyBlockRevoked || block.State == domain.EmergencyBlockExpired {
		return EmergencyNetworkBlockResult{}, fmt.Errorf("%w: emergency block is no longer active", ErrConflict)
	}
	wasActive := block.State == domain.EmergencyBlockActive
	if _, err := tx.rw.ExecContext(ctx, `INSERT INTO emergency_network_block_revocations (
		block_id, actor_kind, actor_id, actor_role, reason, revoked_at
	) VALUES (?, ?, ?, ?, ?, ?)`, id, actor.Kind, actor.ID, actor.Role, reason, databaseTime(tx.now)); err != nil {
		return EmergencyNetworkBlockResult{}, dbError(err)
	}
	block, err = getEmergencyNetworkBlock(ctx, tx.rw, id, tx.now)
	if err != nil {
		return EmergencyNetworkBlockResult{}, err
	}
	result := EmergencyNetworkBlockResult{Block: block}
	if wasActive {
		result.Operations, err = tx.createEmergencyPolicyRollouts(ctx, id, "revoke", actor, requestID)
	}
	return result, err
}

func (s *Platform) GetEmergencyNetworkBlock(ctx context.Context,
	id domain.EmergencyNetworkBlockID) (EmergencyNetworkBlockView, error) {
	now := time.Now().UTC()
	block, err := getEmergencyNetworkBlock(ctx, s.db, id, now)
	if err != nil {
		return EmergencyNetworkBlockView{}, err
	}
	return emergencyNetworkBlockView(ctx, s.db, block, now)
}

func (s *Platform) ListEmergencyNetworkBlocks(ctx context.Context, after domain.EmergencyNetworkBlockID,
	limit int) ([]EmergencyNetworkBlockView, error) {
	if limit < 1 || limit > 200 {
		return nil, fmt.Errorf("%w: emergency block page size is invalid", ErrInvalid)
	}
	rows, err := s.db.QueryContext(ctx, emergencyNetworkBlockSelect+`
		WHERE block.id > ? ORDER BY block.id LIMIT ?`, after, limit)
	if err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	blocks := make([]domain.EmergencyNetworkBlock, 0, limit)
	for rows.Next() {
		block, err := scanEmergencyNetworkBlock(rows, now)
		if err != nil {
			rows.Close()
			return nil, err
		}
		blocks = append(blocks, block)
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	items := make([]EmergencyNetworkBlockView, 0, len(blocks))
	for _, block := range blocks {
		view, err := emergencyNetworkBlockView(ctx, s.db, block, now)
		if err != nil {
			return nil, err
		}
		items = append(items, view)
	}
	return items, nil
}

func emergencyNetworkBlockView(ctx context.Context, queryer sqlRowsQueryer,
	block domain.EmergencyNetworkBlock, now time.Time) (EmergencyNetworkBlockView, error) {
	view := EmergencyNetworkBlockView{EmergencyNetworkBlock: block}
	if block.State != domain.EmergencyBlockActive {
		return view, nil
	}
	hosts, args, err := nicPolicyHostQuery(block.Scope, block.ScopeID, true)
	if err != nil {
		return EmergencyNetworkBlockView{}, err
	}
	activeSince := block.CreatedAt
	if block.ApprovedAt != nil {
		activeSince = *block.ApprovedAt
	}
	// Every successful dispatch confirms all included blocks. A pending or
	// failed operation concerns only its own block or a port refresh.
	rows, err := queryer.QueryContext(ctx, `SELECT DISTINCT ON (host.id) host.id,
		operation.id, operation.state, operation.error_code, health.control_state, health.checked_at,
		COALESCE(dispatch.payload_json -> 'emergency' -> 'blocks' @>
			jsonb_build_array(jsonb_build_object('id', ?::text, 'missing', true)), false)
		FROM (`+hosts+`) host
		JOIN operations operation ON operation.input_json ->> 'host_id' = host.id::text
		LEFT JOIN host_health health ON health.host_id = host.id
		LEFT JOIN operation_dispatches dispatch ON dispatch.operation_id = operation.id AND operation.state = 'succeeded'
		WHERE operation.type = ? AND COALESCE(dispatch.created_at, operation.created_at) >= ?
		  AND operation.input_json ->> 'cause' = 'emergency_network_block'
		  AND CASE WHEN operation.state = 'succeeded'
		    THEN dispatch.payload_json -> 'emergency' -> 'blocks' @> jsonb_build_array(jsonb_build_object('id', ?::text))
		    ELSE operation.input_json ->> 'cause_id' = ? OR operation.input_json ->> 'transition' = 'refresh'
		  END
		ORDER BY host.id, COALESCE(dispatch.created_at, operation.created_at) DESC,
		  (dispatch.payload_json ->> 'generation')::bigint DESC, operation.id DESC`,
		append(append([]any{block.ID}, args...), domain.OperationTypeHostNICPolicyApply, activeSince, block.ID, block.ID)...)
	if err != nil {
		return EmergencyNetworkBlockView{}, err
	}
	defer rows.Close()
	for rows.Next() {
		var enforcement domain.EmergencyNetworkHostEnforcement
		var errorCode string
		var control sql.NullString
		var checkedAt sql.NullTime
		var missing bool
		if err := rows.Scan(&enforcement.HostID, &enforcement.OperationID,
			&enforcement.OperationState, &errorCode, &control, &checkedAt, &missing); err != nil {
			return EmergencyNetworkBlockView{}, err
		}
		switch enforcement.OperationState {
		case domain.OperationStateSucceeded:
			enforcement.State = domain.EmergencyNetworkEnforcementEnforced
			if missing {
				enforcement.State = domain.EmergencyNetworkEnforcementNotEnforced
				enforcement.ProblemCode = "nic_target_unavailable"
			}
		case domain.OperationStateQueued, domain.OperationStateRunning, domain.OperationStateCancelRequested:
			healthFresh := false
			if control.Valid && control.String == string(domain.HealthReady) && checkedAt.Valid {
				checked, parseErr := readTime(checkedAt.Time)
				healthFresh = parseErr == nil && !checked.Before(now.Add(-maximumHostHealthAge))
			}
			if healthFresh {
				enforcement.State = domain.EmergencyNetworkEnforcementPending
			} else {
				enforcement.State = domain.EmergencyNetworkEnforcementNotEnforced
				enforcement.ProblemCode = "host_unreachable"
			}
		case domain.OperationStateFailed, domain.OperationStateCancelled, domain.OperationStateUncertain:
			enforcement.State = domain.EmergencyNetworkEnforcementNotEnforced
			enforcement.ProblemCode = errorCode
		default:
			return EmergencyNetworkBlockView{}, fmt.Errorf("stored emergency rollout state is invalid")
		}
		view.Enforcement = append(view.Enforcement, enforcement)
	}
	return view, rows.Err()
}

const emergencyNetworkBlockSelect = `SELECT block.id, block.scope_kind, block.scope_id,
	block.deny_json, block.reason, block.expires_at,
	block.creator_kind, block.creator_id, block.creator_role, block.approval_required, block.created_at,
	approval.approver_kind, approval.approver_id, approval.approver_role, approval.approved_at,
	revocation.actor_kind, revocation.actor_id, revocation.actor_role, revocation.revoked_at
	FROM emergency_network_blocks block
	LEFT JOIN emergency_network_block_approvals approval ON approval.block_id = block.id
	LEFT JOIN emergency_network_block_revocations revocation ON revocation.block_id = block.id `

func getEmergencyNetworkBlock(ctx context.Context, queryer sqlQueryer,
	id domain.EmergencyNetworkBlockID, now time.Time) (domain.EmergencyNetworkBlock, error) {
	if !validOpaqueID(string(id)) {
		return domain.EmergencyNetworkBlock{}, fmt.Errorf("%w: emergency block identity is invalid", ErrInvalid)
	}
	block, err := scanEmergencyNetworkBlock(queryer.QueryRowContext(ctx,
		emergencyNetworkBlockSelect+`WHERE block.id = ?`, id), now)
	if errorsIsNoRows(err) {
		return domain.EmergencyNetworkBlock{}, ErrNotFound
	}
	return block, err
}

func scanEmergencyNetworkBlock(row scanner, now time.Time) (domain.EmergencyNetworkBlock, error) {
	var block domain.EmergencyNetworkBlock
	var deny string
	var expiresAt, createdAt time.Time
	var approvalRequired bool
	var approverKind, approverID, approverRole sql.NullString
	var approvedAt sql.NullTime
	var revokerKind, revokerID, revokerRole sql.NullString
	var revokedAt sql.NullTime
	if err := row.Scan(&block.ID, &block.Scope, &block.ScopeID, &deny, &block.Reason, &expiresAt,
		&block.CreatedBy.Kind, &block.CreatedBy.ID, &block.CreatedBy.Role, &approvalRequired, &createdAt,
		&approverKind, &approverID, &approverRole, &approvedAt,
		&revokerKind, &revokerID, &revokerRole, &revokedAt); err != nil {
		return domain.EmergencyNetworkBlock{}, err
	}
	if json.Unmarshal([]byte(deny), &block.Deny) != nil {
		return domain.EmergencyNetworkBlock{}, fmt.Errorf("stored emergency deny policy is invalid")
	}
	canonical, err := nicpolicy.CanonicalEmergencyDeny(block.Deny)
	if err != nil || !reflect.DeepEqual(canonical, block.Deny) {
		return domain.EmergencyNetworkBlock{}, fmt.Errorf("stored emergency deny policy is not canonical")
	}
	block.ApprovalRequired = approvalRequired
	block.ExpiresAt, err = readTime(expiresAt)
	if err != nil {
		return domain.EmergencyNetworkBlock{}, err
	}
	block.CreatedAt, err = readTime(createdAt)
	if err != nil || !block.ExpiresAt.After(block.CreatedAt) {
		return domain.EmergencyNetworkBlock{}, fmt.Errorf("stored emergency block time is invalid")
	}
	if approverID.Valid {
		actor := domain.PrincipalRef{Kind: domain.PrincipalKind(approverKind.String), ID: approverID.String,
			Role: domain.Role(approverRole.String)}
		at, parseErr := readTime(approvedAt.Time)
		if parseErr != nil {
			return domain.EmergencyNetworkBlock{}, parseErr
		}
		block.ApprovedBy, block.ApprovedAt = &actor, &at
	}
	if revokerID.Valid {
		actor := domain.PrincipalRef{Kind: domain.PrincipalKind(revokerKind.String), ID: revokerID.String,
			Role: domain.Role(revokerRole.String)}
		at, parseErr := readTime(revokedAt.Time)
		if parseErr != nil {
			return domain.EmergencyNetworkBlock{}, parseErr
		}
		block.RevokedBy, block.RevokedAt = &actor, &at
	}
	switch {
	case block.RevokedAt != nil:
		block.State = domain.EmergencyBlockRevoked
	case !block.ExpiresAt.After(now):
		block.State = domain.EmergencyBlockExpired
	case block.ApprovalRequired && block.ApprovedAt == nil:
		block.State = domain.EmergencyBlockPending
	default:
		block.State = domain.EmergencyBlockActive
	}
	return block, nil
}

func (tx *PlatformTx) validateEmergencyScope(ctx context.Context, kind domain.EmergencyNetworkScope, id string) error {
	if kind == domain.EmergencyScopeGlobal {
		if id == "" {
			return nil
		}
		return fmt.Errorf("%w: global emergency scope has no ID", ErrInvalid)
	}
	if id == "" {
		return fmt.Errorf("%w: emergency scope ID is required", ErrInvalid)
	}
	var query string
	var argument any = id
	switch kind {
	case domain.EmergencyScopeProvider:
		query = `SELECT EXISTS(SELECT 1 FROM providers WHERE id = ? AND state <> 'removed')`
	case domain.EmergencyScopeHost:
		hostID, err := strconv.ParseInt(id, 10, 64)
		if err != nil || hostID <= 0 || strconv.FormatInt(hostID, 10) != id {
			return fmt.Errorf("%w: emergency Host scope is invalid", ErrInvalid)
		}
		argument = hostID
		query = `SELECT EXISTS(SELECT 1 FROM hosts WHERE id = ? AND lifecycle <> 'removed')`
	case domain.EmergencyScopeNetwork:
		query = `SELECT EXISTS(SELECT 1 FROM networks WHERE id = ? AND lifecycle <> 'retired')`
	case domain.EmergencyScopeServer:
		query = `SELECT EXISTS(SELECT 1 FROM servers WHERE id = ? AND lifecycle <> 'deleted')`
	case domain.EmergencyScopeNIC:
		query = `SELECT EXISTS(SELECT 1 FROM server_nics WHERE id = ? AND lifecycle = 'active')`
	default:
		return fmt.Errorf("%w: emergency scope is invalid", ErrInvalid)
	}
	var exists bool
	if err := tx.rw.QueryRowContext(ctx, query, argument).Scan(&exists); err != nil {
		return err
	}
	if !exists {
		return ErrNotFound
	}
	return nil
}

func (tx *PlatformTx) emergencyDualControl(ctx context.Context) (bool, error) {
	var raw string
	if err := tx.rw.QueryRowContext(ctx, `SELECT value_json FROM system_settings
		WHERE key = 'emergency_dual_control'`).Scan(&raw); err != nil {
		return false, err
	}
	var enabled bool
	if json.Unmarshal([]byte(raw), &enabled) != nil {
		return false, fmt.Errorf("stored emergency dual-control setting is invalid")
	}
	return enabled, nil
}

func (tx *PlatformTx) activeAdministratorCount(ctx context.Context) (uint64, error) {
	var count uint64
	err := tx.rw.QueryRowContext(ctx, `SELECT COUNT(*) FROM users
		WHERE lifecycle = 'active' AND role = 'administrator'`).Scan(&count)
	return count, err
}

func (tx *PlatformTx) validateEmergencyActivation(ctx context.Context,
	block domain.EmergencyNetworkBlock) error {
	active, err := tx.activeEmergencyNICPolicies(ctx)
	if err != nil {
		return err
	}
	ruleCount := len(block.Deny)
	for _, policy := range active {
		ruleCount += len(policy.deny)
	}
	if len(active) >= 1024 || ruleCount > maximumEmergencyDenyRules {
		return fmt.Errorf("%w: active emergency deny policy exceeds platform capacity", ErrConflict)
	}
	hosts, err := tx.nicPolicyHosts(ctx, block.Scope, block.ScopeID, true)
	if err != nil {
		return err
	}
	for _, host := range hosts {
		health, err := getHostHealth(ctx, tx.rw, host.ID)
		if err != nil {
			if errorsIsNoRows(err) || errors.Is(err, ErrNotFound) {
				return fmt.Errorf("%w: affected Host clock health is unavailable", ErrConflict)
			}
			return err
		}
		if health.InstallationID != host.InstallationID || health.Clock != domain.HealthReady ||
			health.CheckedAt.Before(tx.now.Add(-maximumHostHealthAge)) {
			return fmt.Errorf("%w: affected Host clock is not ready", ErrConflict)
		}
	}
	return nil
}

func (tx *PlatformTx) createEmergencyPolicyRollouts(ctx context.Context, blockID domain.EmergencyNetworkBlockID,
	transition string, actor domain.PrincipalRef, requestID string) ([]domain.Operation, error) {
	if transition != "activate" && transition != "approve" && transition != "revoke" {
		return nil, fmt.Errorf("%w: emergency transition is invalid", ErrInvalid)
	}
	block, err := getEmergencyNetworkBlock(ctx, tx.rw, blockID, tx.now)
	if err != nil {
		return nil, err
	}
	hosts, err := tx.nicPolicyHosts(ctx, block.Scope, block.ScopeID, true)
	if err != nil {
		return nil, err
	}
	return tx.createNICPolicyRollouts(ctx, hosts, nicPolicyCauseEmergency,
		string(blockID), transition, actor, requestID)
}

// Refresh both ends of a move, including the host that just lost a port.
func (tx *PlatformTx) refreshEmergencyBlocks(ctx context.Context, hostID domain.HostID) error {
	// A host returning from maintenance may have missed a revocation. Until
	// the original deadline, it can still need an empty replacement snapshot.
	host := domain.Host{ID: hostID}
	err := tx.rw.QueryRowContext(ctx, `SELECT provider_id FROM hosts
		WHERE id = ? AND lifecycle = 'enrolled' AND NOT maintenance
		AND EXISTS (SELECT 1 FROM emergency_network_blocks b
			LEFT JOIN emergency_network_block_approvals a ON a.block_id = b.id
			WHERE b.expires_at > ? AND (NOT b.approval_required OR a.block_id IS NOT NULL)
			  AND (b.scope_kind = 'global'
			    OR (b.scope_kind = 'provider' AND b.scope_id = hosts.provider_id)
			    OR (b.scope_kind = 'host' AND b.scope_id = hosts.id::text)
			    OR EXISTS (SELECT 1 FROM server_bindings sb JOIN server_nics n ON n.server_id = sb.server_id
					WHERE sb.host_id = hosts.id AND (sb.unbound_at IS NULL OR sb.unbound_at >= b.created_at)
					  AND ((b.scope_kind = 'server' AND b.scope_id = sb.server_id)
					    OR (b.scope_kind = 'network' AND b.scope_id = n.network_id)
					    OR (b.scope_kind = 'nic' AND b.scope_id = n.id)))))`,
		hostID, tx.now).Scan(&host.ProviderID)
	if errorsIsNoRows(err) {
		return nil
	}
	if err != nil {
		return err
	}
	id := policyRevision("ports", hostID, tx.now)
	_, err = tx.createNICPolicyRollouts(ctx, []domain.Host{host}, nicPolicyCauseEmergency, id, "refresh",
		domain.PrincipalRef{Kind: domain.PrincipalKindSystem, ID: "network-policy"}, id)
	return err
}

func (tx *PlatformTx) nativeHostsForNICPolicyScope(ctx context.Context,
	scope domain.EmergencyNetworkScope, scopeID string) ([]domain.Host, error) {
	return tx.nicPolicyHosts(ctx, scope, scopeID, false)
}

func (tx *PlatformTx) nicPolicyHosts(ctx context.Context, scope domain.EmergencyNetworkScope,
	scopeID string, includePVE bool) ([]domain.Host, error) {
	query, args, err := nicPolicyHostQuery(scope, scopeID, includePVE)
	if err != nil {
		return nil, err
	}
	rows, err := tx.rw.QueryContext(ctx, query+" ORDER BY host.id", args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var hosts []domain.Host
	for rows.Next() {
		var host domain.Host
		if err := rows.Scan(&host.ID, &host.ProviderID, &host.InstallationID); err != nil {
			return nil, err
		}
		hosts = append(hosts, host)
	}
	return hosts, rows.Err()
}

func nicPolicyHostQuery(scope domain.EmergencyNetworkScope, scopeID string, includePVE bool) (string, []any, error) {
	query := `SELECT DISTINCT host.id, host.provider_id, host.installation_id FROM server_bindings binding
		JOIN server_nics nic ON nic.server_id = binding.server_id AND nic.lifecycle = 'active'
		JOIN hosts host ON host.id = binding.host_id
		WHERE binding.unbound_at IS NULL AND host.lifecycle = 'enrolled' AND NOT host.maintenance`
	if !includePVE {
		query += " AND binding.backend_kind = 'native_qemu'"
	}
	switch scope {
	case domain.EmergencyScopeProvider:
		query += " AND binding.provider_id = ?"
	case domain.EmergencyScopeHost:
		query += " AND binding.host_id = ?"
	case domain.EmergencyScopeNetwork:
		query += " AND nic.network_id = ?"
	case domain.EmergencyScopeServer:
		query += " AND binding.server_id = ?"
	case domain.EmergencyScopeNIC:
		query += " AND nic.id = ?"
	case domain.EmergencyScopeGlobal:
		return query, nil, nil
	default:
		return "", nil, fmt.Errorf("stored emergency scope is invalid")
	}
	return query, []any{scopeID}, nil
}
