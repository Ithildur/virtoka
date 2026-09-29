package store

import (
	"context"
	"database/sql"
	"fmt"

	"github.com/Ithildur/virtoka/internal/domain"
)

// NICFirewallRules reads the latest NIC override. Inherited rules are not part of this draft.
func (s *Platform) NICFirewallRules(ctx context.Context, nicID domain.NICID) (domain.NICFirewallRules, error) {
	return nicFirewallRules(ctx, s.db, nicID)
}

func nicFirewallRules(ctx context.Context, queryer sqlQueryer, nicID domain.NICID) (domain.NICFirewallRules, error) {
	current := domain.NICFirewallRules{Rules: []domain.NICFirewallRule{}}
	var raw sql.NullString
	err := queryer.QueryRowContext(ctx, `SELECT COALESCE(assignment.sequence, 0),
		COALESCE(assignment.local_rules_json, revision.rules_json)
		FROM server_nics nic
		JOIN server_bindings binding ON binding.server_id = nic.server_id AND binding.unbound_at IS NULL
		  AND binding.backend_kind = 'native_qemu'
		LEFT JOIN LATERAL (
			SELECT sequence, revision_id, local_rules_json FROM firewall_policy_assignments
			WHERE scope_kind = 'nic' AND scope_id = nic.id ORDER BY sequence DESC LIMIT 1
		) assignment ON TRUE
		LEFT JOIN firewall_policy_revisions revision ON revision.id = assignment.revision_id
		WHERE nic.id = ? AND nic.lifecycle = 'active'`, nicID).Scan(&current.Sequence, &raw)
	if errorsIsNoRows(err) {
		return domain.NICFirewallRules{}, ErrNotFound
	}
	if err != nil {
		return domain.NICFirewallRules{}, err
	}
	if raw.Valid {
		current.Rules, err = decodeAssignedFirewallRules(raw.String)
		if current.Rules == nil {
			current.Rules = []domain.NICFirewallRule{}
		}
	}
	return current, err
}

// NICFirewallApplyResult carries the saved snapshot and its pending Host operation.
type NICFirewallApplyResult struct {
	Firewall  domain.NICFirewallRules `json:"firewall"`
	Operation domain.Operation        `json:"operation"`
}

// ApplyNICFirewallRules saves a snapshot and queues its rollout in the same transaction.
func (tx *PlatformTx) ApplyNICFirewallRules(ctx context.Context, nicID domain.NICID, expectedSequence uint64,
	rules []domain.NICFirewallRule, actor domain.PrincipalRef, requestID string) (NICFirewallApplyResult, error) {
	if actor.Role != domain.RoleAdministrator || actor.ID == "" || requestID == "" || !validOpaqueID(string(nicID)) {
		return NICFirewallApplyResult{}, fmt.Errorf("%w: firewall assignment identity is invalid", ErrInvalid)
	}
	current, err := nicFirewallRules(ctx, tx.rw, nicID)
	if err != nil {
		return NICFirewallApplyResult{}, err
	}
	if current.Sequence != expectedSequence {
		return NICFirewallApplyResult{}, fmt.Errorf("%w: NIC firewall assignment changed", ErrConflict)
	}
	canonical, raw, err := canonicalFirewallPolicy(rules)
	if err != nil {
		return NICFirewallApplyResult{}, err
	}
	hosts, err := tx.nativeHostsForNICPolicyScope(ctx, domain.EmergencyScopeNIC, string(nicID))
	if err != nil {
		return NICFirewallApplyResult{}, err
	}
	if len(hosts) != 1 {
		return NICFirewallApplyResult{}, fmt.Errorf("%w: Native Host is unavailable for firewall changes", ErrConflict)
	}
	if err := tx.requireNativeFirewallNIC(ctx, hosts[0].ID, nicID); err != nil {
		return NICFirewallApplyResult{}, err
	}
	var savedRules any
	transition := "clear"
	if len(canonical) > 0 {
		savedRules = raw
		transition = "assign"
	} else {
		canonical = []domain.NICFirewallRule{}
	}
	var sequence uint64
	if err := tx.rw.QueryRowContext(ctx, `INSERT INTO firewall_policy_assignments (
		scope_kind, scope_id, local_rules_json, assigned_at, assigned_by
	) VALUES ('nic', ?, ?, ?, ?) RETURNING sequence`, nicID, savedRules, databaseTime(tx.now), actor.ID).Scan(&sequence); err != nil {
		return NICFirewallApplyResult{}, dbError(err)
	}
	operations, err := tx.createNICPolicyRollouts(ctx, hosts, nicPolicyCauseFirewall,
		fmt.Sprintf("assignment:%d", sequence), transition, actor, requestID)
	if err != nil {
		return NICFirewallApplyResult{}, err
	}
	return NICFirewallApplyResult{
		Firewall:  domain.NICFirewallRules{Sequence: sequence, Rules: canonical},
		Operation: operations[0],
	}, nil
}
