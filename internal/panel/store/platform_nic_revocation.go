package store

import (
	"context"
	"encoding/json/v2"
	"net/netip"
	"slices"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/nicpolicy"
)

// Every later Host snapshot includes accepted removals, even before IPAM is
// released. Otherwise a concurrent higher generation could restore old grants.
// A removal's own rollback snapshot excludes only that operation.
func (tx *PlatformTx) projectNativeNICRemovals(ctx context.Context, hostID domain.HostID,
	pending, ignored domain.OperationID, policies []domain.NICPolicyInput) ([]domain.NICPolicyInput, error) {
	rows, err := tx.rw.QueryContext(ctx, `SELECT operation.id, operation.input_json
		FROM operations operation
		JOIN server_nics nic ON nic.id = operation.input_json->>'nic_id'
		JOIN server_bindings binding ON binding.server_id = nic.server_id AND binding.unbound_at IS NULL
		WHERE operation.type = 'server.nic.change' AND operation.state NOT IN ('succeeded','failed','cancelled')
		  AND binding.host_id = ? AND operation.binding_generation = binding.generation
		  AND operation.id <> ? AND (operation.input_json->>'change' IN ('delete','address_release','ipv4_block_release')
		    OR operation.id = ?) ORDER BY operation.id`, hostID, ignored, pending)
	if err != nil {
		return nil, err
	}
	type change struct {
		id     domain.OperationID
		intent domain.ChangeNICIntent
	}
	var changes []change
	for rows.Next() {
		var item change
		var raw []byte
		if err := rows.Scan(&item.id, &raw); err != nil {
			rows.Close()
			return nil, err
		}
		if err := json.Unmarshal(raw, &item.intent); err != nil {
			rows.Close()
			return nil, err
		}
		if item.intent.Change.IsRemoval() || item.intent.Change == domain.NICReaddress {
			changes = append(changes, item)
		}
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return nil, err
	}
	for _, change := range changes {
		index := slices.IndexFunc(policies, func(policy domain.NICPolicyInput) bool { return policy.NICID == change.intent.NICID })
		if index < 0 {
			continue
		}
		if change.intent.Change == domain.NICDelete {
			policies = slices.Delete(policies, index, index+1)
			continue
		}
		policy := &policies[index]
		_, after, err := tx.nicChangeRuntimeStates(ctx, change.intent, policy.Generation, change.id)
		if err != nil {
			return nil, err
		}
		addresses := slices.Clone(after.AdditionalIPv4)
		if after.IPv4 != nil {
			addresses = append(addresses, *after.IPv4)
		}
		if after.IPv6 != nil {
			addresses = append(addresses, *after.IPv6)
		}
		policy.IPv4, policy.IPv6 = nil, nil
		for _, address := range addresses {
			ip, err := netip.ParseAddr(address.Address)
			if err != nil {
				return nil, err
			}
			prefix := netip.PrefixFrom(ip, ip.BitLen())
			if ip.Is4() {
				policy.IPv4 = append(policy.IPv4, prefix)
			} else {
				policy.IPv6 = append(policy.IPv6, prefix)
			}
		}
		policy.IPv4 = compactAddressPrefixes(policy.IPv4)
		policy.Security = nicpolicy.PlatformSecurityPolicy(policy.IPv4, policy.IPv6, policy.IPv6Delegations)
		*policy, err = nicpolicy.CanonicalInput(*policy)
		if err != nil {
			return nil, err
		}
	}
	return policies, nil
}
