package store

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/nicpolicy"
)

// CreateFirewallPolicy creates a stable display identity and its first
// immutable revision. Later edits publish another revision under the same ID.
func (tx *PlatformTx) CreateFirewallPolicy(ctx context.Context, name string,
	rules []domain.NICFirewallRule, actorID string) (domain.FirewallPolicy,
	domain.FirewallPolicyRevision, error) {
	if err := validateDisplayName(name, "firewall policy name"); err != nil {
		return domain.FirewallPolicy{}, domain.FirewallPolicyRevision{}, err
	}
	if actorID == "" {
		return domain.FirewallPolicy{}, domain.FirewallPolicyRevision{}, fmt.Errorf("%w: actor is required", ErrInvalid)
	}
	canonical, raw, err := canonicalFirewallPolicy(rules)
	if err != nil {
		return domain.FirewallPolicy{}, domain.FirewallPolicyRevision{}, err
	}
	policyID, err := newID("firewall_policy")
	if err != nil {
		return domain.FirewallPolicy{}, domain.FirewallPolicyRevision{}, err
	}
	revisionID, err := newID("firewall_policy_revision")
	if err != nil {
		return domain.FirewallPolicy{}, domain.FirewallPolicyRevision{}, err
	}
	now := databaseTime(tx.now)
	if _, err := tx.rw.ExecContext(ctx, `INSERT INTO firewall_policies (
		id, name, lifecycle, created_at, updated_at
	) VALUES (?, ?, 'active', ?, ?)`, policyID, name, now, now); err != nil {
		return domain.FirewallPolicy{}, domain.FirewallPolicyRevision{}, dbError(err)
	}
	if _, err := tx.rw.ExecContext(ctx, `INSERT INTO firewall_policy_revisions (
		id, policy_id, revision_number, rules_json, published_at, published_by
	) VALUES (?, ?, 1, ?, ?, ?)`, revisionID, policyID, raw, now, actorID); err != nil {
		return domain.FirewallPolicy{}, domain.FirewallPolicyRevision{}, dbError(err)
	}
	return domain.FirewallPolicy{ID: domain.FirewallPolicyID(policyID), Name: name,
			Lifecycle: domain.ResourceLifecycleActive, CreatedAt: tx.now, UpdatedAt: tx.now},
		domain.FirewallPolicyRevision{ID: domain.FirewallPolicyRevisionID(revisionID),
			PolicyID: domain.FirewallPolicyID(policyID), Number: 1, Rules: canonical,
			PublishedAt: tx.now, PublishedBy: actorID}, nil
}

func (tx *PlatformTx) PublishFirewallPolicyRevision(ctx context.Context,
	policyID domain.FirewallPolicyID, rules []domain.NICFirewallRule,
	actorID string) (domain.FirewallPolicyRevision, error) {
	if actorID == "" {
		return domain.FirewallPolicyRevision{}, fmt.Errorf("%w: actor is required", ErrInvalid)
	}
	canonical, raw, err := canonicalFirewallPolicy(rules)
	if err != nil {
		return domain.FirewallPolicyRevision{}, err
	}
	var number uint64
	if err := tx.rw.QueryRowContext(ctx, `SELECT COALESCE(MAX(revision.revision_number), 0) + 1
		FROM firewall_policies policy
		LEFT JOIN firewall_policy_revisions revision ON revision.policy_id = policy.id
		WHERE policy.id = ? AND policy.lifecycle = 'active'`, policyID).Scan(&number); err != nil {
		return domain.FirewallPolicyRevision{}, err
	}
	if number <= 1 {
		return domain.FirewallPolicyRevision{}, fmt.Errorf("%w: FirewallPolicy is unavailable", ErrNotFound)
	}
	id, err := newID("firewall_policy_revision")
	if err != nil {
		return domain.FirewallPolicyRevision{}, err
	}
	if _, err := tx.rw.ExecContext(ctx, `INSERT INTO firewall_policy_revisions (
		id, policy_id, revision_number, rules_json, published_at, published_by
	) VALUES (?, ?, ?, ?, ?, ?)`, id, policyID, number, raw, databaseTime(tx.now), actorID); err != nil {
		return domain.FirewallPolicyRevision{}, dbError(err)
	}
	return domain.FirewallPolicyRevision{ID: domain.FirewallPolicyRevisionID(id), PolicyID: policyID,
		Number: number, Rules: canonical, PublishedAt: tx.now, PublishedBy: actorID}, nil
}

func canonicalFirewallPolicy(rules []domain.NICFirewallRule) ([]domain.NICFirewallRule, string, error) {
	if len(rules) > domain.MaximumFirewallRules {
		return nil, "", fmt.Errorf("%w: firewall policy exceeds platform limits", ErrInvalid)
	}
	canonical, err := nicpolicy.CanonicalFirewallRules(rules)
	if err != nil {
		return nil, "", fmt.Errorf("%w: %v", ErrInvalid, err)
	}
	raw, err := json.Marshal(canonical)
	if err != nil || len(raw) > 256<<10 {
		return nil, "", fmt.Errorf("%w: firewall policy is too large", ErrInvalid)
	}
	return canonical, string(raw), nil
}

type FirewallPolicyAssign struct {
	Scope      domain.FirewallPolicyScope
	ScopeID    string
	RevisionID domain.FirewallPolicyRevisionID
	Actor      domain.PrincipalRef
	RequestID  string
}

type FirewallPolicyAssignResult struct {
	Assignment domain.FirewallPolicyAssignment `json:"assignment"`
	Operations []domain.Operation              `json:"operations"`
}

// CurrentFirewallPolicyAssignment returns the latest append-only assignment
// for one scope. A found assignment with neither a revision nor local rules
// means explicitly cleared; found=false means the scope has never been assigned.
func (s *Platform) CurrentFirewallPolicyAssignment(ctx context.Context,
	scope domain.FirewallPolicyScope, scopeID string) (domain.FirewallPolicyAssignment, bool, error) {
	if (scope != domain.FirewallPolicyHost && scope != domain.FirewallPolicyNetwork && scope != domain.FirewallPolicyServer &&
		scope != domain.FirewallPolicyNIC) || !validOpaqueID(scopeID) {
		return domain.FirewallPolicyAssignment{}, false,
			fmt.Errorf("%w: FirewallPolicy assignment scope is invalid", ErrInvalid)
	}
	var assignment domain.FirewallPolicyAssignment
	var revision, localRules sql.NullString
	var assignedAt time.Time
	err := s.db.QueryRowContext(ctx, `SELECT sequence, revision_id, local_rules_json, assigned_at, assigned_by
		FROM firewall_policy_assignments WHERE scope_kind = ? AND scope_id = ?
		ORDER BY sequence DESC LIMIT 1`, scope, scopeID).Scan(&assignment.Sequence, &revision,
		&localRules, &assignedAt, &assignment.AssignedBy)
	if errorsIsNoRows(err) {
		return domain.FirewallPolicyAssignment{}, false, nil
	}
	if err != nil {
		return domain.FirewallPolicyAssignment{}, false, err
	}
	assignment.Scope = scope
	assignment.ScopeID = scopeID
	assignment.RevisionID = domain.FirewallPolicyRevisionID(revision.String)
	if localRules.Valid {
		assignment.LocalRules, err = decodeAssignedFirewallRules(localRules.String)
		if err != nil {
			return domain.FirewallPolicyAssignment{}, false, err
		}
	}
	assignment.AssignedAt, err = readTime(assignedAt)
	return assignment, true, err
}

type FirewallPolicyRollout struct {
	ImpactDigest string
	PolicyID     domain.FirewallPolicyID
	RevisionID   domain.FirewallPolicyRevisionID
	Targets      []domain.FirewallPolicyRolloutTarget
	Actor        domain.PrincipalRef
	RequestID    string
}

type FirewallPolicyRolloutResult struct {
	RolloutID       string                            `json:"rollout_id"`
	AssignmentCount int                               `json:"assignment_count"`
	HostCount       int                               `json:"host_count"`
	RevisionID      domain.FirewallPolicyRevisionID   `json:"revision_id"`
	Assignments     []domain.FirewallPolicyAssignment `json:"assignments,omitempty"`
	Operations      []domain.Operation                `json:"operations,omitempty"`
}

// AssignFirewallPolicy appends one explicit scope rollout. An empty revision
// clears the scope; existing revisions and assignment history stay immutable.
func (tx *PlatformTx) AssignFirewallPolicy(ctx context.Context,
	input FirewallPolicyAssign) (FirewallPolicyAssignResult, error) {
	if input.Actor.Role != domain.RoleAdministrator || input.Actor.ID == "" || input.RequestID == "" ||
		!validOpaqueID(input.ScopeID) {
		return FirewallPolicyAssignResult{}, fmt.Errorf("%w: firewall assignment identity is invalid", ErrInvalid)
	}
	emergencyScope, err := tx.requireFirewallPolicyScope(ctx, input.Scope, input.ScopeID)
	if err != nil {
		return FirewallPolicyAssignResult{}, err
	}
	if input.RevisionID != "" {
		var count int
		if err := tx.rw.QueryRowContext(ctx, `SELECT COUNT(*) FROM firewall_policy_revisions revision
			JOIN firewall_policies policy ON policy.id = revision.policy_id
			WHERE revision.id = ? AND policy.lifecycle = 'active'`, input.RevisionID).Scan(&count); err != nil {
			return FirewallPolicyAssignResult{}, err
		}
		if count != 1 {
			return FirewallPolicyAssignResult{}, fmt.Errorf("%w: FirewallPolicy revision is unavailable", ErrInvalid)
		}
	}
	var sequence uint64
	err = tx.rw.QueryRowContext(ctx, `INSERT INTO firewall_policy_assignments (
		scope_kind, scope_id, revision_id, assigned_at, assigned_by
	) VALUES (?, ?, ?, ?, ?)
	RETURNING sequence`, input.Scope, input.ScopeID, nullString(string(input.RevisionID)),
		databaseTime(tx.now), input.Actor.ID).Scan(&sequence)
	if err != nil {
		return FirewallPolicyAssignResult{}, dbError(err)
	}
	assignment := domain.FirewallPolicyAssignment{Sequence: sequence, Scope: input.Scope,
		ScopeID: input.ScopeID, RevisionID: input.RevisionID, AssignedAt: tx.now, AssignedBy: input.Actor.ID}
	hosts, err := tx.nativeHostsForNICPolicyScope(ctx, emergencyScope, input.ScopeID)
	if err != nil {
		return FirewallPolicyAssignResult{}, err
	}
	transition := "assign"
	if input.RevisionID == "" {
		transition = "clear"
	}
	operations, err := tx.createNICPolicyRollouts(ctx, hosts, nicPolicyCauseFirewall,
		fmt.Sprintf("assignment:%d", sequence), transition, input.Actor, input.RequestID)
	return FirewallPolicyAssignResult{Assignment: assignment, Operations: operations}, err
}

func (tx *PlatformTx) requireFirewallPolicyScope(ctx context.Context,
	scope domain.FirewallPolicyScope, id string) (domain.EmergencyNetworkScope, error) {
	query := ""
	emergencyScope := domain.EmergencyNetworkScope("")
	switch scope {
	case domain.FirewallPolicyHost:
		query = `SELECT COUNT(*) FROM hosts WHERE CAST(id AS TEXT) = ? AND profile = 'native_qemu'
			AND lifecycle = 'enrolled' AND maintenance = FALSE`
		emergencyScope = domain.EmergencyScopeHost
	case domain.FirewallPolicyNetwork:
		query = `SELECT COUNT(*) FROM networks network
			JOIN providers provider ON provider.id = network.provider_id
			WHERE network.id = ? AND network.lifecycle = 'active' AND provider.kind = 'native_qemu'`
		emergencyScope = domain.EmergencyScopeNetwork
	case domain.FirewallPolicyServer:
		query = `SELECT COUNT(*) FROM servers server WHERE server.id = ? AND server.lifecycle = 'active'
			AND EXISTS (SELECT 1 FROM server_bindings binding WHERE binding.server_id = server.id
				AND binding.unbound_at IS NULL AND binding.backend_kind = 'native_qemu')`
		emergencyScope = domain.EmergencyScopeServer
	case domain.FirewallPolicyNIC:
		query = `SELECT COUNT(*) FROM server_nics nic
			JOIN networks network ON network.id = nic.network_id
			JOIN providers provider ON provider.id = network.provider_id
			WHERE nic.id = ? AND nic.lifecycle = 'active' AND provider.kind = 'native_qemu'
			AND EXISTS (SELECT 1 FROM server_bindings binding WHERE binding.server_id = nic.server_id
				AND binding.unbound_at IS NULL AND binding.backend_kind = 'native_qemu')`
		emergencyScope = domain.EmergencyScopeNIC
	default:
		return "", fmt.Errorf("%w: firewall policy scope is invalid", ErrInvalid)
	}
	var count int
	if err := tx.rw.QueryRowContext(ctx, query, id).Scan(&count); err != nil {
		return "", err
	}
	if count != 1 {
		return "", fmt.Errorf("%w: Native firewall policy scope is unavailable", ErrInvalid)
	}
	return emergencyScope, nil
}

// GetFirewallPolicyImpact returns only active scopes currently assigned to an
// older revision of the same policy. The returned expected revisions form the
// compare-and-swap input for RolloutFirewallPolicyRevision.
func (s *Platform) GetFirewallPolicyImpact(ctx context.Context,
	policyID domain.FirewallPolicyID,
	revisionID domain.FirewallPolicyRevisionID) (domain.FirewallPolicyImpact, error) {
	if err := requireActiveFirewallPolicyRevision(ctx, s.db, policyID, revisionID); err != nil {
		return domain.FirewallPolicyImpact{}, err
	}
	return firewallPolicyImpact(ctx, s.db, policyID, revisionID)
}

func firewallPolicyImpact(ctx context.Context, reader sqlRowsQueryer, policyID domain.FirewallPolicyID,
	revisionID domain.FirewallPolicyRevisionID) (domain.FirewallPolicyImpact, error) {
	targets, err := firewallPolicyImpactTargets(ctx, reader, policyID, revisionID)
	if err != nil {
		return domain.FirewallPolicyImpact{}, err
	}
	hostIDs, err := nativeHostIDsForFirewallPolicyTargets(ctx, reader, targets)
	if err != nil {
		return domain.FirewallPolicyImpact{}, err
	}
	impact := domain.FirewallPolicyImpact{RevisionID: revisionID, Targets: targets, HostIDs: hostIDs}
	raw, err := json.Marshal(impact)
	if err != nil {
		return domain.FirewallPolicyImpact{}, err
	}
	impact.Digest = fmt.Sprintf("sha256:%x", sha256.Sum256(raw))
	return impact, nil
}

// RolloutFirewallPolicyRevision atomically advances the verified scopes
// and queues one current full-policy snapshot per affected Native Host.
func (tx *PlatformTx) RolloutFirewallPolicyRevision(ctx context.Context,
	input FirewallPolicyRollout) (FirewallPolicyRolloutResult, error) {
	if input.Actor.Role != domain.RoleAdministrator || input.Actor.ID == "" || input.RequestID == "" {
		return FirewallPolicyRolloutResult{}, fmt.Errorf("%w: firewall rollout identity is invalid", ErrInvalid)
	}
	if err := requireActiveFirewallPolicyRevision(ctx, tx.rw, input.PolicyID, input.RevisionID); err != nil {
		return FirewallPolicyRolloutResult{}, err
	}
	targets, hostIDs, err := tx.rolloutTargets(ctx, input)
	if err != nil {
		return FirewallPolicyRolloutResult{}, err
	}
	rolloutID, err := newID("firewall_rollout")
	if err != nil {
		return FirewallPolicyRolloutResult{}, err
	}
	raw, err := json.Marshal(targets)
	if err != nil {
		return FirewallPolicyRolloutResult{}, err
	}
	rows, err := tx.rw.QueryContext(ctx, `WITH applied AS (INSERT INTO firewall_policy_assignments
		(scope_kind, scope_id, revision_id, assigned_at, assigned_by, rollout_id)
		SELECT scope, scope_id, ?, ?, ?, ?
		FROM jsonb_to_recordset(?::jsonb) AS target(scope text, scope_id text)
		RETURNING sequence, scope_kind, scope_id)
		SELECT sequence, scope_kind, scope_id FROM applied WHERE ? ORDER BY sequence`,
		input.RevisionID, tx.now, input.Actor.ID, rolloutID, string(raw), input.ImpactDigest == "")
	if err != nil {
		return FirewallPolicyRolloutResult{}, dbError(err)
	}
	result := FirewallPolicyRolloutResult{RevisionID: input.RevisionID, RolloutID: rolloutID, AssignmentCount: len(targets), HostCount: len(hostIDs)}
	for rows.Next() {
		var assignment domain.FirewallPolicyAssignment
		if err := rows.Scan(&assignment.Sequence, &assignment.Scope, &assignment.ScopeID); err != nil {
			rows.Close()
			return FirewallPolicyRolloutResult{}, err
		}
		assignment.RevisionID, assignment.AssignedAt, assignment.AssignedBy = input.RevisionID, tx.now, input.Actor.ID
		result.Assignments = append(result.Assignments, assignment)
	}
	if err := rows.Close(); err != nil {
		return FirewallPolicyRolloutResult{}, err
	}
	if err := rows.Err(); err != nil {
		return FirewallPolicyRolloutResult{}, err
	}
	hosts, err := tx.policyHosts(ctx, hostIDs)
	if err != nil {
		return FirewallPolicyRolloutResult{}, err
	}
	operations, err := tx.createNICPolicyRollouts(ctx, hosts, nicPolicyCauseFirewall,
		rolloutID, "rollout", input.Actor, input.RequestID)
	if err != nil {
		return FirewallPolicyRolloutResult{}, err
	}
	if input.ImpactDigest == "" {
		result.Operations = operations
	}
	return result, nil
}

func (tx *PlatformTx) rolloutTargets(ctx context.Context, input FirewallPolicyRollout) ([]domain.FirewallPolicyRolloutTarget, []domain.HostID, error) {
	if input.ImpactDigest != "" {
		if input.Targets != nil {
			return nil, nil, ErrInvalid
		}
		impact, err := firewallPolicyImpact(ctx, tx.rw, input.PolicyID, input.RevisionID)
		if err != nil {
			return nil, nil, err
		}
		if impact.Digest != input.ImpactDigest || len(impact.Targets) == 0 {
			return nil, nil, fmt.Errorf("%w: firewall rollout impact changed", ErrConflict)
		}
		return impact.Targets, impact.HostIDs, nil
	}
	targets, err := canonicalFirewallPolicyRolloutTargets(input.Targets)
	if err != nil {
		return nil, nil, err
	}
	current, err := currentFirewallPolicyAssignments(ctx, tx.rw, targets)
	if err != nil {
		return nil, nil, err
	}
	for _, target := range targets {
		assignment := current[firewallScopeKey(target.Scope, target.ScopeID)]
		if !assignment.active || assignment.revisionID != target.ExpectedRevisionID || assignment.policyID != input.PolicyID {
			return nil, nil, fmt.Errorf("%w: FirewallPolicy rollout target changed", ErrConflict)
		}
	}
	hosts, err := nativeHostIDsForFirewallPolicyTargets(ctx, tx.rw, targets)
	return targets, hosts, err
}

func requireActiveFirewallPolicyRevision(ctx context.Context, queryer sqlQueryer,
	policyID domain.FirewallPolicyID, revisionID domain.FirewallPolicyRevisionID) error {
	if !validOpaqueID(string(policyID)) || !validOpaqueID(string(revisionID)) {
		return fmt.Errorf("%w: FirewallPolicy revision identity is invalid", ErrInvalid)
	}
	var count int
	if err := queryer.QueryRowContext(ctx, `SELECT COUNT(*)
		FROM firewall_policy_revisions revision
		JOIN firewall_policies policy ON policy.id = revision.policy_id
		WHERE revision.id = ? AND revision.policy_id = ? AND policy.lifecycle = 'active'`,
		revisionID, policyID).Scan(&count); err != nil {
		return err
	}
	if count != 1 {
		return ErrNotFound
	}
	return nil
}

func firewallPolicyImpactTargets(ctx context.Context, queryer sqlRowsQueryer,
	policyID domain.FirewallPolicyID,
	revisionID domain.FirewallPolicyRevisionID) ([]domain.FirewallPolicyRolloutTarget, error) {
	rows, err := queryer.QueryContext(ctx, `WITH latest(scope_kind, scope_id, sequence) AS (
		SELECT scope_kind, scope_id, MAX(sequence)
		FROM firewall_policy_assignments
		GROUP BY scope_kind, scope_id
	)
	SELECT assignment.scope_kind, assignment.scope_id, assignment.revision_id
	FROM latest
	JOIN firewall_policy_assignments assignment ON assignment.sequence = latest.sequence
	JOIN firewall_policy_revisions revision ON revision.id = assignment.revision_id
	WHERE revision.policy_id = ? AND assignment.revision_id <> ?
	  AND CASE assignment.scope_kind
		WHEN 'host' THEN EXISTS (
			SELECT 1 FROM hosts WHERE CAST(id AS TEXT) = assignment.scope_id
			  AND profile = 'native_qemu' AND lifecycle = 'enrolled' AND maintenance = FALSE)
		WHEN 'network' THEN EXISTS (
			SELECT 1 FROM networks WHERE id = assignment.scope_id AND lifecycle = 'active')
		WHEN 'server' THEN EXISTS (
			SELECT 1 FROM servers WHERE id = assignment.scope_id AND lifecycle = 'active')
		WHEN 'nic' THEN EXISTS (
			SELECT 1 FROM server_nics WHERE id = assignment.scope_id AND lifecycle = 'active')
		ELSE FALSE
	  END
	ORDER BY assignment.scope_kind, assignment.scope_id`, policyID, revisionID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	targets := make([]domain.FirewallPolicyRolloutTarget, 0)
	for rows.Next() {
		var target domain.FirewallPolicyRolloutTarget
		if err := rows.Scan(&target.Scope, &target.ScopeID, &target.ExpectedRevisionID); err != nil {
			return nil, err
		}
		targets = append(targets, target)
	}
	return targets, rows.Err()
}

func canonicalFirewallPolicyRolloutTargets(input []domain.FirewallPolicyRolloutTarget) (
	[]domain.FirewallPolicyRolloutTarget, error) {
	if len(input) == 0 || len(input) > 1024 {
		return nil, fmt.Errorf("%w: FirewallPolicy rollout target count is invalid", ErrInvalid)
	}
	targets := slices.Clone(input)
	slices.SortFunc(targets, func(left, right domain.FirewallPolicyRolloutTarget) int {
		return strings.Compare(firewallScopeKey(left.Scope, left.ScopeID),
			firewallScopeKey(right.Scope, right.ScopeID))
	})
	for index, target := range targets {
		if (target.Scope != domain.FirewallPolicyHost && target.Scope != domain.FirewallPolicyNetwork && target.Scope != domain.FirewallPolicyServer &&
			target.Scope != domain.FirewallPolicyNIC) || !validOpaqueID(target.ScopeID) ||
			!validOpaqueID(string(target.ExpectedRevisionID)) {
			return nil, fmt.Errorf("%w: FirewallPolicy rollout target is invalid", ErrInvalid)
		}
		if index > 0 && target.Scope == targets[index-1].Scope && target.ScopeID == targets[index-1].ScopeID {
			return nil, fmt.Errorf("%w: FirewallPolicy rollout target is duplicated", ErrInvalid)
		}
	}
	return targets, nil
}

type currentFirewallAssignment struct {
	revisionID domain.FirewallPolicyRevisionID
	policyID   domain.FirewallPolicyID
	active     bool
}

func currentFirewallPolicyAssignments(ctx context.Context, queryer sqlRowsQueryer,
	targets []domain.FirewallPolicyRolloutTarget) (map[string]currentFirewallAssignment, error) {
	raw, err := json.Marshal(targets)
	if err != nil {
		return nil, err
	}
	rows, err := queryer.QueryContext(ctx, `WITH requested(scope_kind, scope_id) AS (
		SELECT value ->> 'scope', value ->> 'scope_id'
		FROM jsonb_array_elements(?::jsonb) AS requested_value(value)
	), latest(scope_kind, scope_id, sequence) AS (
		SELECT assignment.scope_kind, assignment.scope_id, MAX(assignment.sequence)
		FROM firewall_policy_assignments assignment
		JOIN requested ON requested.scope_kind = assignment.scope_kind
		  AND requested.scope_id = assignment.scope_id
		GROUP BY assignment.scope_kind, assignment.scope_id
	)
	SELECT requested.scope_kind, requested.scope_id, assignment.revision_id, revision.policy_id,
		CASE requested.scope_kind
			WHEN 'host' THEN EXISTS (
				SELECT 1 FROM hosts WHERE CAST(id AS TEXT) = requested.scope_id
				  AND profile = 'native_qemu' AND lifecycle = 'enrolled' AND maintenance = FALSE)
			WHEN 'network' THEN EXISTS (
				SELECT 1 FROM networks WHERE id = requested.scope_id AND lifecycle = 'active')
			WHEN 'server' THEN EXISTS (
				SELECT 1 FROM servers WHERE id = requested.scope_id AND lifecycle = 'active')
			WHEN 'nic' THEN EXISTS (
				SELECT 1 FROM server_nics WHERE id = requested.scope_id AND lifecycle = 'active')
			ELSE FALSE
		END
	FROM requested
	LEFT JOIN latest ON latest.scope_kind = requested.scope_kind AND latest.scope_id = requested.scope_id
	LEFT JOIN firewall_policy_assignments assignment ON assignment.sequence = latest.sequence
	LEFT JOIN firewall_policy_revisions revision ON revision.id = assignment.revision_id
	ORDER BY requested.scope_kind, requested.scope_id`, string(raw))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	current := make(map[string]currentFirewallAssignment, len(targets))
	for rows.Next() {
		var scope domain.FirewallPolicyScope
		var scopeID string
		var revisionID, policyID sql.NullString
		var active bool
		if err := rows.Scan(&scope, &scopeID, &revisionID, &policyID, &active); err != nil {
			return nil, err
		}
		current[firewallScopeKey(scope, scopeID)] = currentFirewallAssignment{
			revisionID: domain.FirewallPolicyRevisionID(revisionID.String),
			policyID:   domain.FirewallPolicyID(policyID.String),
			active:     active,
		}
	}
	return current, rows.Err()
}

func nativeHostIDsForFirewallPolicyTargets(ctx context.Context, queryer sqlRowsQueryer,
	targets []domain.FirewallPolicyRolloutTarget) ([]domain.HostID, error) {
	if len(targets) == 0 {
		return []domain.HostID{}, nil
	}
	raw, err := json.Marshal(targets)
	if err != nil {
		return nil, err
	}
	rows, err := queryer.QueryContext(ctx, `WITH requested(scope_kind, scope_id) AS (
		SELECT value ->> 'scope', value ->> 'scope_id'
		FROM jsonb_array_elements(?::jsonb) AS requested_value(value)
	), affected_servers(server_id) AS (
		SELECT nic.server_id FROM requested
		JOIN server_nics nic ON requested.scope_kind = 'network'
		  AND nic.network_id = requested.scope_id AND nic.lifecycle = 'active'
		UNION
		SELECT server.id FROM requested
		JOIN servers server ON requested.scope_kind = 'server'
		  AND server.id = requested.scope_id AND server.lifecycle = 'active'
		UNION
		SELECT nic.server_id FROM requested
		JOIN server_nics nic ON requested.scope_kind = 'nic'
		  AND nic.id = requested.scope_id AND nic.lifecycle = 'active'
	), affected_hosts(host_id) AS (
		SELECT host.id FROM requested
		JOIN hosts host ON requested.scope_kind = 'host'
		  AND CAST(host.id AS TEXT) = requested.scope_id
		UNION
		SELECT binding.host_id FROM affected_servers affected
		JOIN server_bindings binding ON binding.server_id = affected.server_id
		WHERE binding.unbound_at IS NULL AND binding.backend_kind = 'native_qemu'
	)
	SELECT DISTINCT host.id
	FROM affected_hosts affected
	JOIN hosts host ON host.id = affected.host_id
	WHERE host.profile = 'native_qemu' AND host.lifecycle = 'enrolled' AND host.maintenance = FALSE
	ORDER BY host.id`, string(raw))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	hostIDs := make([]domain.HostID, 0)
	for rows.Next() {
		var hostID domain.HostID
		if err := rows.Scan(&hostID); err != nil {
			return nil, err
		}
		hostIDs = append(hostIDs, hostID)
	}
	return hostIDs, rows.Err()
}

func (s *Platform) GetFirewallPolicyRevision(ctx context.Context,
	id domain.FirewallPolicyRevisionID) (domain.FirewallPolicyRevision, error) {
	return getFirewallPolicyRevision(ctx, s.db, id)
}

func (s *Platform) ListFirewallPolicies(ctx context.Context,
	after domain.FirewallPolicyID, limit int) ([]domain.FirewallPolicyView, error) {
	if limit < 1 || limit > 200 {
		return nil, fmt.Errorf("%w: FirewallPolicy page size is invalid", ErrInvalid)
	}
	rows, err := s.db.QueryContext(ctx, `SELECT policy.id, policy.name, policy.lifecycle,
		policy.created_at, policy.updated_at, revision.id, revision.revision_number,
		revision.rules_json, revision.published_at, revision.published_by
		FROM firewall_policies policy
		LEFT JOIN firewall_policy_revisions revision ON revision.id = (
			SELECT candidate.id FROM firewall_policy_revisions candidate
			WHERE candidate.policy_id = policy.id
			ORDER BY candidate.revision_number DESC LIMIT 1
		)
		WHERE policy.id > ? ORDER BY policy.id LIMIT ?`, after, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := make([]domain.FirewallPolicyView, 0, limit)
	for rows.Next() {
		item, err := scanFirewallPolicyView(rows)
		if err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return items, rows.Err()
}

func (s *Platform) ListFirewallPolicyRevisions(ctx context.Context,
	policyID domain.FirewallPolicyID, after uint64, limit int) ([]domain.FirewallPolicyRevision, error) {
	if limit < 1 || limit > 200 {
		return nil, fmt.Errorf("%w: FirewallPolicy revision page size is invalid", ErrInvalid)
	}
	rows, err := s.db.QueryContext(ctx, `SELECT id, policy_id, revision_number,
		rules_json, published_at, published_by FROM firewall_policy_revisions
		WHERE policy_id = ? AND revision_number > ? ORDER BY revision_number LIMIT ?`,
		policyID, after, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := make([]domain.FirewallPolicyRevision, 0, limit)
	for rows.Next() {
		revision, err := scanFirewallPolicyRevision(rows)
		if err != nil {
			return nil, err
		}
		items = append(items, revision)
	}
	return items, rows.Err()
}

func scanFirewallPolicyView(row scanner) (domain.FirewallPolicyView, error) {
	var view domain.FirewallPolicyView
	var createdAt, updatedAt time.Time
	var revisionID, rawRules, publishedBy sql.NullString
	var publishedAt sql.NullTime
	var number sql.NullInt64
	if err := row.Scan(&view.ID, &view.Name, &view.Lifecycle, &createdAt, &updatedAt,
		&revisionID, &number, &rawRules, &publishedAt, &publishedBy); err != nil {
		return domain.FirewallPolicyView{}, err
	}
	var err error
	view.CreatedAt, err = readTime(createdAt)
	if err != nil {
		return domain.FirewallPolicyView{}, err
	}
	view.UpdatedAt, err = readTime(updatedAt)
	if err != nil {
		return domain.FirewallPolicyView{}, err
	}
	if revisionID.Valid {
		if !number.Valid || !rawRules.Valid || !publishedAt.Valid || !publishedBy.Valid {
			return domain.FirewallPolicyView{}, fmt.Errorf("stored FirewallPolicy latest revision is invalid")
		}
		revision, err := decodeFirewallPolicyRevision(revisionID.String, string(view.ID),
			uint64(number.Int64), rawRules.String, publishedAt.Time, publishedBy.String)
		if err != nil {
			return domain.FirewallPolicyView{}, err
		}
		view.LatestRevision = &revision
	}
	return view, nil
}

func scanFirewallPolicyRevision(row scanner) (domain.FirewallPolicyRevision, error) {
	var id, policyID, raw, publishedBy string
	var publishedAt time.Time
	var number uint64
	if err := row.Scan(&id, &policyID, &number, &raw, &publishedAt, &publishedBy); err != nil {
		return domain.FirewallPolicyRevision{}, err
	}
	return decodeFirewallPolicyRevision(id, policyID, number, raw, publishedAt, publishedBy)
}

func decodeFirewallPolicyRevision(id, policyID string, number uint64, raw string,
	publishedAt time.Time, publishedBy string) (domain.FirewallPolicyRevision, error) {
	revision := domain.FirewallPolicyRevision{ID: domain.FirewallPolicyRevisionID(id),
		PolicyID: domain.FirewallPolicyID(policyID), Number: number, PublishedBy: publishedBy}
	if json.Unmarshal([]byte(raw), &revision.Rules) != nil {
		return domain.FirewallPolicyRevision{}, fmt.Errorf("stored FirewallPolicy revision is invalid")
	}
	canonical, _, err := canonicalFirewallPolicy(revision.Rules)
	if err != nil || !reflect.DeepEqual(canonical, revision.Rules) {
		return domain.FirewallPolicyRevision{}, fmt.Errorf("stored FirewallPolicy revision is not canonical")
	}
	revision.PublishedAt, err = readTime(publishedAt)
	return revision, err
}

func getFirewallPolicyRevision(ctx context.Context, queryer sqlQueryer,
	id domain.FirewallPolicyRevisionID) (domain.FirewallPolicyRevision, error) {
	var revision domain.FirewallPolicyRevision
	var raw string
	var publishedAt time.Time
	if err := queryer.QueryRowContext(ctx, `SELECT id, policy_id, revision_number,
		rules_json, published_at, published_by FROM firewall_policy_revisions WHERE id = ?`, id).Scan(
		&revision.ID, &revision.PolicyID, &revision.Number, &raw, &publishedAt, &revision.PublishedBy); err != nil {
		if errorsIsNoRows(err) {
			return domain.FirewallPolicyRevision{}, ErrNotFound
		}
		return domain.FirewallPolicyRevision{}, err
	}
	if json.Unmarshal([]byte(raw), &revision.Rules) != nil {
		return domain.FirewallPolicyRevision{}, fmt.Errorf("stored FirewallPolicy revision is invalid")
	}
	canonical, _, err := canonicalFirewallPolicy(revision.Rules)
	if err != nil || !reflect.DeepEqual(canonical, revision.Rules) {
		return domain.FirewallPolicyRevision{}, fmt.Errorf("stored FirewallPolicy revision is not canonical")
	}
	revision.PublishedAt, err = readTime(publishedAt)
	return revision, err
}

type activeFirewallRevision struct {
	id    domain.FirewallPolicyRevisionID
	rules []domain.NICFirewallRule
}

type firewallScopeRef struct {
	Scope   domain.FirewallPolicyScope `json:"scope"`
	ScopeID string                     `json:"scope_id"`
}

func firewallScopeKey(scope domain.FirewallPolicyScope, id string) string {
	return string(scope) + "\x00" + id
}

// activeFirewallPolicies reads every Host/Network/Server/NIC assignment needed
// by one Host snapshot in a single bounded query. NIC and Server assignments
// override the Host default; Network policy remains an independent layer.
func (tx *PlatformTx) activeFirewallPolicies(ctx context.Context,
	hostID domain.HostID, items map[domain.NICID]*nativePolicyNIC) (map[string]activeFirewallRevision, error) {
	refs := make([]firewallScopeRef, 0, len(items)*3+1)
	seen := make(map[string]struct{}, len(items)*3+1)
	add := func(scope domain.FirewallPolicyScope, id string) {
		key := firewallScopeKey(scope, id)
		if _, exists := seen[key]; exists {
			return
		}
		seen[key] = struct{}{}
		refs = append(refs, firewallScopeRef{Scope: scope, ScopeID: id})
	}
	add(domain.FirewallPolicyHost, fmt.Sprint(hostID))
	for _, item := range items {
		add(domain.FirewallPolicyNetwork, string(item.networkID))
		add(domain.FirewallPolicyServer, string(item.serverID))
		add(domain.FirewallPolicyNIC, string(item.input.NICID))
	}
	rawRefs, err := json.Marshal(refs)
	if err != nil || len(rawRefs) > 1<<20 {
		return nil, fmt.Errorf("encode Host firewall-policy references")
	}
	rows, err := tx.rw.QueryContext(ctx, `WITH requested(scope_kind, scope_id) AS (
		SELECT value ->> 'scope', value ->> 'scope_id'
		FROM jsonb_array_elements(?::jsonb) AS requested_value(value)
	), latest(scope_kind, scope_id, sequence) AS (
		SELECT assignment.scope_kind, assignment.scope_id, MAX(assignment.sequence)
		FROM firewall_policy_assignments assignment
		JOIN requested ON requested.scope_kind = assignment.scope_kind
		  AND requested.scope_id = assignment.scope_id
		GROUP BY assignment.scope_kind, assignment.scope_id
	)
	SELECT latest.scope_kind, latest.scope_id,
		COALESCE(revision.id, 'nic-firewall/' || assignment.sequence::text),
		COALESCE(assignment.local_rules_json, revision.rules_json)
	FROM latest
	JOIN firewall_policy_assignments assignment ON assignment.sequence = latest.sequence
	LEFT JOIN firewall_policy_revisions revision ON revision.id = assignment.revision_id
	WHERE revision.id IS NOT NULL OR assignment.local_rules_json IS NOT NULL
	ORDER BY latest.scope_kind, latest.scope_id`, string(rawRefs))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := make(map[string]activeFirewallRevision, len(refs))
	for rows.Next() {
		var scope domain.FirewallPolicyScope
		var scopeID, raw string
		var revision activeFirewallRevision
		if err := rows.Scan(&scope, &scopeID, &revision.id, &raw); err != nil {
			return nil, err
		}
		revision.rules, err = decodeAssignedFirewallRules(raw)
		if err != nil {
			return nil, err
		}
		result[firewallScopeKey(scope, scopeID)] = revision
	}
	return result, rows.Err()
}

func decodeAssignedFirewallRules(raw string) ([]domain.NICFirewallRule, error) {
	var rules []domain.NICFirewallRule
	if json.Unmarshal([]byte(raw), &rules) != nil {
		return nil, fmt.Errorf("stored FirewallPolicy assignment is invalid")
	}
	canonical, _, err := canonicalFirewallPolicy(rules)
	if err != nil || !reflect.DeepEqual(canonical, rules) {
		return nil, fmt.Errorf("stored FirewallPolicy assignment is not canonical")
	}
	return rules, nil
}
