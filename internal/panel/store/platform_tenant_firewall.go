package store

import (
	"context"
	"encoding/json/v2"
	"fmt"
	"time"

	"github.com/Ithildur/virtoka/internal/domain"
)

// TenantNICFirewall reads the current owner's edit buffer for one active Native NIC.
func (s *Platform) TenantNICFirewall(ctx context.Context, serverID domain.ServerID, nicID domain.NICID, ownerID domain.UserID) (domain.NICFirewallRules, error) {
	if ownerID == "" {
		return domain.NICFirewallRules{}, ErrInvalid
	}
	return tenantNICFirewall(ctx, s.db, time.Now().UTC(), serverID, nicID, ownerID)
}

// ManagedTenantNICFirewall reads the tenant layer through the management boundary.
func (s *Platform) ManagedTenantNICFirewall(ctx context.Context, serverID domain.ServerID, nicID domain.NICID) (domain.NICFirewallRules, error) {
	return tenantNICFirewall(ctx, s.db, time.Now().UTC(), serverID, nicID, "")
}

func tenantNICFirewall(ctx context.Context, queryer sqlQueryer, at time.Time, serverID domain.ServerID,
	nicID domain.NICID, ownerID domain.UserID) (domain.NICFirewallRules, error) {
	var current domain.NICFirewallRules
	var raw string
	var enabled bool
	err := queryer.QueryRowContext(ctx, `SELECT COALESCE(rules.sequence, 0), COALESCE(rules.rules_json, '[]'::jsonb),
		COALESCE(rules.enabled, TRUE), COALESCE(rules.applied_sequence < rules.sequence, FALSE)
		FROM server_nics nic JOIN servers server ON server.id = nic.server_id
		JOIN server_bindings binding ON binding.server_id = server.id AND binding.unbound_at IS NULL
		LEFT JOIN tenant_nic_firewall rules ON rules.nic_id = nic.id
		WHERE nic.server_id = ? AND nic.id = ? AND nic.lifecycle = 'active'
		  AND server.lifecycle = 'active' AND binding.backend_kind = 'native_qemu'
		  AND (? = '' OR (server.administrative_state = 'enabled' AND EXISTS (
			SELECT 1 FROM server_assignments owner
			JOIN server_entitlements entitlement ON entitlement.server_id = owner.server_id
			JOIN plan_revisions revision ON revision.id = entitlement.plan_revision_id
			WHERE owner.server_id = server.id AND owner.owner_id = ?
			  AND owner.effective_from <= ? AND (owner.effective_until IS NULL OR owner.effective_until > ?)
			  AND entitlement.effective_from <= ? AND (entitlement.effective_until IS NULL OR entitlement.effective_until > ?)
			  AND revision.spec_json @> '{"self_service":{"firewall":true}}'
		  )))`, serverID, nicID, ownerID, ownerID, at, at, at, at).Scan(&current.Sequence, &raw, &enabled, &current.Pending)
	if errorsIsNoRows(err) {
		return current, ErrNotFound
	}
	if err != nil {
		return current, err
	}
	current.Rules, err = decodeAssignedFirewallRules(raw)
	current.Enabled = &enabled
	if current.Rules == nil {
		current.Rules = []domain.NICFirewallRule{}
	}
	return current, err
}

// ApplyTenantNICFirewall replaces only this NIC's tenant layer and queues its apply.
func (s *Platform) ApplyTenantNICFirewall(ctx context.Context, serverID domain.ServerID, nicID domain.NICID,
	ownerID domain.UserID, expected uint64, rules []domain.NICFirewallRule, enabled *bool, actor domain.PrincipalRef, requestID string) (NICFirewallApplyResult, error) {
	owner := actor.Role == domain.RoleUser && ownerID != ""
	administrator := actor.Role == domain.RoleAdministrator && ownerID == "" && rules != nil && len(rules) == 0 && enabled == nil
	if (!owner && !administrator) || actor.ID == "" || requestID == "" || len(rules) > domain.MaximumTenantFirewallRules {
		return NICFirewallApplyResult{}, ErrInvalid
	}
	var result NICFirewallApplyResult
	err := s.Write(ctx, func(tx *PlatformTx) error {
		current, err := tenantNICFirewall(ctx, tx.rw, tx.now, serverID, nicID, ownerID)
		if err != nil {
			return err
		}
		if current.Sequence != expected {
			return fmt.Errorf("%w: tenant firewall changed", ErrConflict)
		}
		desired := rules
		if desired == nil && enabled != nil {
			desired = current.Rules
		}
		canonical, raw, err := canonicalFirewallPolicy(desired)
		if err != nil {
			return err
		}
		if canonical == nil {
			canonical, raw = []domain.NICFirewallRule{}, "[]"
		}
		var locked bool
		if err := tx.rw.QueryRowContext(ctx, `SELECT EXISTS (
			SELECT 1 FROM operation_locks lock JOIN operations operation ON operation.id = lock.operation_id
			WHERE lock.resource_kind = 'server' AND lock.resource_id = ?
			  AND operation.state NOT IN ('succeeded', 'failed', 'cancelled')
		)`, serverID).Scan(&locked); err != nil {
			return err
		}
		if locked {
			return ErrConflict
		}
		hosts, err := tx.nativeHostsForNICPolicyScope(ctx, domain.EmergencyScopeNIC, string(nicID))
		if err != nil {
			return err
		}
		if len(hosts) != 1 {
			return ErrConflict
		}
		if err := tx.requireNativeFirewallNIC(ctx, hosts[0].ID, nicID); err != nil {
			return err
		}
		active := *current.Enabled
		if enabled != nil {
			active = *enabled
		}
		if _, err = tx.rw.ExecContext(ctx, `INSERT INTO tenant_nic_firewall (nic_id, sequence, rules_json, enabled)
			VALUES (?, 1, ?, ?) ON CONFLICT (nic_id) DO UPDATE
			SET sequence = tenant_nic_firewall.sequence + 1, rules_json = EXCLUDED.rules_json, enabled = EXCLUDED.enabled`, nicID, raw, active); err != nil {
			return dbError(err)
		}
		sequence := current.Sequence + 1
		operations, err := tx.createNICPolicyRolloutsScoped(ctx, hosts, nicPolicyCauseFirewall,
			fmt.Sprintf("tenant:%s:%d", nicID, sequence), "assign", actor, requestID, nicID,
			domain.ResourceRef{Kind: domain.ResourceKindServer, ID: string(serverID)})
		if err != nil {
			return err
		}
		result = NICFirewallApplyResult{Firewall: domain.NICFirewallRules{Sequence: sequence, Rules: canonical, Enabled: &active, Pending: true}, Operation: operations[0]}
		return nil
	})
	return result, err
}

func (tx *PlatformTx) tenantNICFirewallLayers(ctx context.Context, items map[domain.NICID]*nativePolicyNIC, serverID domain.ServerID) (map[domain.NICID]domain.NICPolicyLayer, error) {
	if serverID == "" {
		return nil, nil
	}
	var scoped []domain.NICID
	for id, item := range items {
		if item.serverID == serverID {
			scoped = append(scoped, id)
		}
	}
	if len(scoped) == 0 {
		return nil, nil
	}
	ids, err := json.Marshal(scoped)
	if err != nil {
		return nil, err
	}
	rows, err := tx.rw.QueryContext(ctx, `SELECT nic_id, sequence, CASE WHEN enabled THEN rules_json ELSE '[]'::jsonb END
		FROM tenant_nic_firewall WHERE nic_id IN (SELECT jsonb_array_elements_text(?::jsonb))`, string(ids))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	layers := map[domain.NICID]domain.NICPolicyLayer{}
	for rows.Next() {
		var id domain.NICID
		var sequence uint64
		var raw string
		if err := rows.Scan(&id, &sequence, &raw); err != nil {
			return nil, err
		}
		rules, err := decodeAssignedFirewallRules(raw)
		if err != nil {
			return nil, err
		}
		layers[id] = domain.NICPolicyLayer{Kind: domain.NICPolicyTenant, Revision: fmt.Sprintf("tenant:%s:%d", id, sequence), Firewall: rules}
	}
	return layers, rows.Err()
}
