package native

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/nicpolicy"
	"github.com/Ithildur/virtoka/internal/node/provider"
	"github.com/google/nftables"
	"github.com/google/nftables/expr"
)

const tenantFirewallTable = "virtoka_tenant"

func tenantNFTPlan(policies []domain.EffectiveNICPolicy) (nftPolicyPlan, error) {
	table := &nftables.Table{Name: tenantFirewallTable, Family: nftables.TableFamilyBridge}
	plan := nftPolicyPlan{table: table}
	// The operator uses priority -10 at these hooks. Tenant rules may further
	// restrict a packet that reached here, but cannot override an earlier drop.
	priority := nftables.ChainPriority(-9)
	accept := nftables.ChainPolicyAccept
	for _, direction := range []struct {
		name            string
		hook            *nftables.ChainHook
		key             expr.MetaKey
		policyDirection domain.NICPolicyDirection
	}{
		{"ingress", nftables.ChainHookPostrouting, expr.MetaKeyOIFNAME, domain.NICPolicyIngress},
		{"egress", nftables.ChainHookPrerouting, expr.MetaKeyIIFNAME, domain.NICPolicyEgress},
	} {
		base := &nftables.Chain{Name: direction.name, Table: table, Type: nftables.ChainTypeFilter,
			Hooknum: direction.hook, Priority: &priority, Policy: &accept}
		dispatch := firewallDispatch(table, base, direction.key)
		plan.chains = append(plan.chains, base)
		plan.rules = append(plan.rules, dispatch.rule)
		set := nftSetPlan{set: dispatch.set}
		for _, policy := range policies {
			tenant := nicpolicy.TenantFirewall(policy)
			chain := &nftables.Chain{Table: table, Name: direction.name + "_" + domain.NativeNICTarget(policy.NICID)}
			var rules []nftRulePlan
			for _, rule := range tenant.Rules {
				if rule.Direction != direction.policyDirection {
					continue
				}
				verdict := expr.VerdictDrop
				if rule.Action == domain.NICPolicyAllow {
					verdict = expr.VerdictReturn
				}
				entry, err := renderPolicyRule(rule.NICRuleMatch, nil, chain, direction.key, verdict,
					"tenant", firewallRuleKey(domain.NICPolicyTenant, rule))
				if err != nil {
					return nftPolicyPlan{}, err
				}
				rules = append(rules, entry)
			}
			if len(rules) == 0 {
				continue
			}
			plan.chains = append(plan.chains, chain)
			plan.rules = append(plan.rules, rules...)
			set.elements = append(set.elements, nftables.SetElement{Key: nftIFName(policy.Target),
				VerdictData: &expr.Verdict{Kind: expr.VerdictJump, Chain: chain.Name}})
		}
		plan.sets = append(plan.sets, set)
	}
	return plan, nil
}

func inspectTenantNFTFirewall(policies []domain.EffectiveNICPolicy) (bool, error) {
	plan, err := tenantNFTPlan(policies)
	if err != nil {
		return false, err
	}
	return inspectNFTPolicyPlan(plan)
}

func syncTenantNFTFirewall(ctx context.Context, policies []domain.EffectiveNICPolicy) error {
	plan, err := tenantNFTPlan(policies)
	if err != nil {
		return err
	}
	return applyNFTChanges(ctx, plan)
}

// ApplyTenantFirewall changes only the owned NIC's chains and dispatch entries.
func (kernel *linuxHostKernel) ApplyTenantFirewall(ctx context.Context, policy domain.EffectiveNICPolicy) error {
	kernel.mu.Lock()
	defer kernel.mu.Unlock()
	plan, err := tenantNFTPlan([]domain.EffectiveNICPolicy{policy})
	if err != nil {
		return err
	}
	connection, err := newNFTWriteConnection()
	if err != nil {
		return err
	}
	_, exists, err := findNFTTable(connection, tenantFirewallTable, plan.table.Family)
	if err != nil {
		return err
	}
	if !exists {
		if err := applyNFTPolicyPlan(ctx, plan); err != nil {
			return err
		}
	} else if err := applyTenantNFTScope(ctx, connection, plan, policy); err != nil {
		return err
	}
	if _, matches, err := readFirewallScope(connection, plan, policy); err != nil || !matches {
		return errors.Join(provider.ErrWriteUncertain, err, fmt.Errorf("tenant firewall readback differs"))
	}
	return nil
}

func applyTenantNFTScope(ctx context.Context, connection *nftables.Conn,
	plan nftPolicyPlan, policy domain.EffectiveNICPolicy) error {
	for _, expected := range plan.sets {
		if err := ctx.Err(); err != nil {
			return err
		}
		actual, err := connection.GetSetByName(plan.table, expected.set.Name)
		if err != nil {
			return err
		}
		key := nftIFName(policy.Target)
		binding, err := firewallBinding(actual, key)
		if err != nil {
			return err
		}
		direction := strings.TrimSuffix(expected.set.Name, "_dispatch")
		chain := &nftables.Chain{Table: plan.table, Name: direction + "_" + domain.NativeNICTarget(policy.NICID)}
		actualRules, err := connection.GetRules(plan.table, chain)
		if err != nil {
			return err
		}
		desired := nftChainRules(plan.rules, chain.Name)
		if len(desired) == 0 {
			if binding != nil {
				if err := connection.SetDeleteElements(actual, []nftables.SetElement{{Key: key}}); err != nil {
					return err
				}
			}
			if len(actualRules) != 0 || binding != nil && binding.Chain == chain.Name {
				connection.FlushChain(chain)
				connection.DelChain(chain)
			}
			continue
		}
		if !sameNFTRules(actualRules, desired) {
			connection.AddChain(chain)
			connection.FlushChain(chain)
			for _, rule := range desired {
				connection.AddRule(&nftables.Rule{Table: plan.table, Chain: chain, Exprs: rule.exprs, UserData: []byte(rule.id)})
			}
		}
		if binding == nil || *binding != *expected.elements[0].VerdictData {
			if binding != nil {
				if err := connection.SetDeleteElements(actual, []nftables.SetElement{{Key: key}}); err != nil {
					return err
				}
			}
			if err := connection.SetAddElements(actual, expected.elements); err != nil {
				return err
			}
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return connection.Flush()
}
