package native

import (
	"bytes"
	"context"
	"slices"
	"strings"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/nicpolicy"
	"github.com/Ithildur/virtoka/internal/node/provider"
	"github.com/Ithildur/virtoka/internal/nodeproto"
	"github.com/google/nftables"
	"github.com/google/nftables/expr"
)

// NICFirewallStatus reads counters only for a NIC owned by the requested Binding.
func (driver *Driver) NICFirewallStatus(ctx context.Context, request nodeproto.NICFirewallStatusRequest,
	policy *domain.EffectiveNICPolicy, emergency *nodeproto.EmergencyPolicy) (domain.NICFirewallStatus, error) {
	status := domain.NICFirewallStatus{Hits: []domain.NICFirewallHit{}}
	err := driver.backend.Do(ctx, func(session Session) error {
		_, config, err := managedDomain(session, request.Target, request.BindingGeneration)
		if err != nil {
			return err
		}
		if !slices.ContainsFunc(config.Ownership.NICs, func(nic ownershipNICXML) bool { return nic.NICID == string(request.NICID) }) {
			return provider.ErrInvalidTarget
		}
		return nil
	})
	if err != nil {
		return status, err
	}
	if policy == nil || policy.NICID != request.NICID {
		return status, nil
	}
	table := &nftables.Table{Name: nicPolicyTable, Family: nftables.TableFamilyBridge}
	operator := nftPolicyPlan{table: table}
	if err := appendOperatorFirewall(&operator, []domain.EffectiveNICPolicy{*policy},
		&nftables.Chain{Table: table, Name: "filter_ingress"},
		&nftables.Chain{Table: table, Name: "filter_egress"}, driver.now().UTC()); err != nil {
		return status, err
	}
	tenant, err := tenantNFTPlan([]domain.EffectiveNICPolicy{*policy})
	if err != nil {
		return status, err
	}
	rules := make(map[string]domain.NICFirewallHit)
	for _, rule := range policy.Deny {
		rules[nftPolicyRuleID("deny", denyRuleKey(rule))] = domain.NICFirewallHit{
			Action: domain.NICPolicyDeny, Match: rule.NICRuleMatch}
	}
	for _, layer := range policy.Firewall {
		prefix := "firewall"
		if layer.Kind == domain.NICPolicyTenant {
			prefix = "tenant"
		}
		for _, rule := range layer.Rules {
			rules[nftPolicyRuleID(prefix, firewallRuleKey(layer.Kind, rule))] = domain.NICFirewallHit{
				Layer: layer.Kind, Priority: rule.Priority, Action: rule.Action, Match: rule.NICRuleMatch}
		}
	}
	connection, err := nftables.New()
	if err != nil {
		return status, err
	}
	var hits []domain.NICFirewallHit
	for _, plan := range []nftPolicyPlan{operator, tenant} {
		_, exists, err := findNFTTable(connection, plan.table.Name, plan.table.Family)
		if err != nil {
			return status, err
		}
		if !exists {
			if plan.table.Name == tenantFirewallTable && len(nicpolicy.TenantFirewall(*policy).Rules) == 0 {
				continue
			}
			return status, nil
		}
		installed, matches, err := readFirewallScope(connection, plan, *policy)
		if err != nil || !matches {
			return status, err
		}
		for _, entry := range installed {
			id, expirySet, _ := strings.Cut(string(entry.UserData), "/")
			hit, found := rules[id]
			if !found {
				continue
			}
			if expirySet == "" {
				for _, expression := range entry.Exprs {
					if counter, ok := expression.(*expr.Counter); ok {
						hit.Packets, hit.Bytes = counter.Packets, domain.Bytes(counter.Bytes)
						hits = append(hits, hit)
						break
					}
				}
				continue
			}
			if err := readTimedHit(connection, plan.table, expirySet, policy.Target, hit, &hits); err != nil {
				return status, err
			}
		}
	}
	if emergency != nil {
		if err := driver.readEmergencyHits(connection, *emergency, *policy, &hits); err != nil {
			return status, err
		}
	}
	status.Hits = append(status.Hits, hits...)
	status.Applied = true
	return status, nil
}

func (driver *Driver) readEmergencyHits(connection *nftables.Conn, emergency nodeproto.EmergencyPolicy, policy domain.EffectiveNICPolicy, hits *[]domain.NICFirewallHit) error {
	index := slices.IndexFunc(emergency.Ports, func(port nodeproto.EmergencyPort) bool {
		return port.NICID == policy.NICID && port.Target == policy.Target
	})
	if index < 0 {
		return nil
	}
	table := &nftables.Table{Name: emergencyTable, Family: nftables.TableFamilyBridge}
	now := driver.now()
	for _, block := range emergency.Blocks {
		if !block.ExpiresAt.After(now) || !slices.Contains(block.Ports, uint16(index)) {
			continue
		}
		for _, deny := range block.Deny {
			hit := domain.NICFirewallHit{Match: deny.NICRuleMatch, Action: domain.NICPolicyDeny}
			if err := readTimedHit(connection, table, emergencyCounterName(block, deny), policy.Target, hit, hits); err != nil {
				return err
			}
		}
	}
	return nil
}

func readTimedHit(connection *nftables.Conn, table *nftables.Table, name, target string, hit domain.NICFirewallHit, hits *[]domain.NICFirewallHit) error {
	set, err := connection.GetSetByName(table, name)
	if err != nil {
		return err
	}
	elements, err := connection.GetSetElements(set)
	if err != nil {
		return err
	}
	key := nftIFName(target)
	for _, element := range elements {
		if bytes.Equal(element.Key, key) && element.Counter != nil {
			hit.Packets, hit.Bytes = element.Counter.Packets, domain.Bytes(element.Counter.Bytes)
			*hits = append(*hits, hit)
			return nil
		}
	}
	// A dynamic counter is absent until the first matching packet.
	if set.Dynamic {
		*hits = append(*hits, hit)
	}
	return nil
}
