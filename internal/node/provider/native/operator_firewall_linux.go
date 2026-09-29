package native

import (
	"context"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/nicpolicy"
	"github.com/google/nftables"
	"github.com/google/nftables/expr"
	"golang.org/x/sys/unix"
)

func appendOperatorFirewall(plan *nftPolicyPlan, policies []domain.EffectiveNICPolicy,
	ingress, egress *nftables.Chain, now time.Time) error {
	type direction struct {
		base  *nftables.Chain
		scope domain.NICPolicyDirection
		key   expr.MetaKey
	}
	for _, direction := range []direction{
		{ingress, domain.NICPolicyIngress, expr.MetaKeyOIFNAME},
		{egress, domain.NICPolicyEgress, expr.MetaKeyIIFNAME},
	} {
		dispatch := firewallDispatch(plan.table, direction.base, direction.key)
		plan.rules = append(plan.rules, dispatch.rule)
		var bindings []nftables.SetElement
		for _, policy := range policies {
			chain := &nftables.Chain{Table: plan.table, Name: direction.base.Name + "_" + domain.NativeNICTarget(policy.NICID)}
			start := len(plan.rules)
			if err := appendOperatorNICRules(plan, chain, policy, direction.scope, direction.key, now); err != nil {
				return err
			}
			if len(plan.rules) != start {
				plan.chains = append(plan.chains, chain)
				bindings = append(bindings, nftables.SetElement{Key: nftIFName(policy.Target),
					VerdictData: &expr.Verdict{Kind: expr.VerdictJump, Chain: chain.Name}})
			}
		}
		plan.sets = append(plan.sets, nftSetPlan{dispatch.set, bindings})
	}
	return nil
}

func appendOperatorNICRules(plan *nftPolicyPlan, chain *nftables.Chain, policy domain.EffectiveNICPolicy,
	direction domain.NICPolicyDirection, interfaceKey expr.MetaKey, now time.Time) error {
	appendRule := func(chain *nftables.Chain, match domain.NICRuleMatch, expiry *time.Time,
		verdict expr.VerdictKind, prefix, key string) error {
		var set *nftables.Set
		if expiry != nil {
			// Changing the deadline changes the rule's identity. Reloads of
			// other NICs leave this NIC's kernel countdown and counter intact.
			id := nftPolicyRuleID("expiry", chain.Name+"\x00"+prefix+"\x00"+key+"\x00"+expiry.Format(time.RFC3339Nano))
			set = &nftables.Set{Table: plan.table, Name: strings.Replace(id, ":", "_", 1), KeyType: nftables.TypeIFName,
				HasTimeout: true, Counter: true}
			var elements []nftables.SetElement
			if ttl := expiry.Sub(now); ttl >= time.Millisecond {
				elements = []nftables.SetElement{{Key: nftIFName(policy.Target), Timeout: ttl}}
			}
			plan.sets = append(plan.sets, nftSetPlan{set, elements})
		}
		rule, err := renderPolicyRule(match, set, chain, interfaceKey, verdict, prefix, key)
		if err != nil {
			return err
		}
		if set != nil {
			rule.id += "/" + set.Name
		}
		plan.rules = append(plan.rules, rule)
		return nil
	}
	for _, rule := range policy.Deny {
		if rule.Direction == direction {
			if err := appendRule(chain, rule.NICRuleMatch, rule.ExpiresAt, expr.VerdictDrop, "deny", denyRuleKey(rule)); err != nil {
				return err
			}
		}
	}
	count := len(policy.Deny)
	for _, layer := range policy.Firewall {
		switch layer.Kind {
		case domain.NICPolicyTenant:
			continue
		case domain.NICPolicyNetwork, domain.NICPolicyServer:
		default:
			return fmt.Errorf("invalid effective NIC firewall")
		}
		canonical, err := nicpolicy.CanonicalFirewallRules(layer.Rules)
		if err != nil || layer.Revision == "" || !reflect.DeepEqual(canonical, layer.Rules) {
			return fmt.Errorf("invalid effective NIC firewall")
		}
		count += len(layer.Rules)
		layerChain := &nftables.Chain{Table: plan.table, Name: chain.Name + "_" + string(layer.Kind)}
		start := len(plan.rules)
		for _, rule := range layer.Rules {
			if rule.Direction != direction {
				continue
			}
			verdict := expr.VerdictDrop
			if rule.Action == domain.NICPolicyAllow {
				verdict = expr.VerdictReturn
			}
			if err := appendRule(layerChain, rule.NICRuleMatch, nil, verdict, "firewall",
				firewallRuleKey(layer.Kind, rule)); err != nil {
				return err
			}
		}
		if len(plan.rules) != start {
			// An allow returns from its own layer. Later operator layers
			// and the independent tenant hook can still reject the packet.
			plan.chains = append(plan.chains, layerChain)
			plan.rules = append(plan.rules, nftRulePlan{chain,
				[]expr.Any{&expr.Verdict{Kind: expr.VerdictJump, Chain: layerChain.Name}},
				"layer:" + string(layer.Kind)})
		}
	}
	if count > nicPolicyMaxRulesPerNIC {
		return fmt.Errorf("NIC %s firewall exceeds capacity", policy.NICID)
	}
	return nil
}

type nftFirewallDispatch struct {
	set  *nftables.Set
	rule nftRulePlan
}

func firewallDispatch(table *nftables.Table, chain *nftables.Chain, key expr.MetaKey) nftFirewallDispatch {
	set := &nftables.Set{Table: table, Name: chain.Name + "_dispatch", KeyType: nftables.TypeIFName,
		DataType: nftables.TypeVerdict, IsMap: true}
	return nftFirewallDispatch{set, nftRulePlan{chain, []expr.Any{
		&expr.Meta{Key: key, Register: 1},
		&expr.Lookup{SourceRegister: 1, DestRegister: unix.NFT_REG_VERDICT, IsDestRegSet: true, SetName: set.Name},
	}, "dispatch:" + chain.Name}}
}

// applyNFTChanges builds one atomic delta for the owned table. Chains,
// counters and dispatch entries that still match are left in place.
func applyNFTChanges(ctx context.Context, plan nftPolicyPlan) error {
	connection, err := newNFTWriteConnection()
	if err != nil {
		return err
	}
	table, exists, err := findNFTTable(connection, plan.table.Name, plan.table.Family)
	if err != nil {
		return err
	}
	if !exists {
		return applyNFTPolicyPlan(ctx, plan)
	}
	chains, err := connection.ListChainsOfTableFamily(table.Family)
	if err != nil {
		return err
	}
	sets, err := connection.GetSets(table)
	if err != nil {
		return err
	}
	actualChains := make(map[string]*nftables.Chain)
	for _, chain := range chains {
		if chain.Table.Name == table.Name {
			actualChains[chain.Name] = chain
		}
	}
	actualSets := make(map[string]*nftables.Set, len(sets))
	for _, set := range sets {
		actualSets[set.Name] = set
	}
	rulesByChain := make(map[string][]nftRulePlan, len(plan.chains))
	for _, rule := range plan.rules {
		rulesByChain[rule.chain.Name] = append(rulesByChain[rule.chain.Name], rule)
	}
	var changedRules []nftRulePlan
	for _, expected := range plan.chains {
		if err := ctx.Err(); err != nil {
			return err
		}
		desired := rulesByChain[expected.Name]
		actual := actualChains[expected.Name]
		delete(actualChains, expected.Name)
		if actual != nil {
			rules, err := connection.GetRules(table, actual)
			if err != nil {
				return err
			}
			if sameNFTRules(rules, desired) {
				continue
			}
			connection.FlushChain(actual)
		} else {
			connection.AddChain(expected)
		}
		changedRules = append(changedRules, desired...)
	}
	for _, obsolete := range actualChains {
		connection.FlushChain(obsolete)
	}
	for _, expected := range plan.sets {
		if err := ctx.Err(); err != nil {
			return err
		}
		actual := actualSets[expected.set.Name]
		delete(actualSets, expected.set.Name)
		if actual == nil {
			if err := queueNFTSet(connection, expected); err != nil {
				return err
			}
		} else if expected.set.Dynamic {
			// Counters are populated by matching packets, not a policy refresh.
			continue
		} else if err := updateNFTSet(connection, actual, expected.elements); err != nil {
			return err
		}
	}
	for _, obsolete := range actualSets {
		connection.DelSet(obsolete)
	}
	for _, obsolete := range actualChains {
		connection.DelChain(obsolete)
	}
	for _, rule := range changedRules {
		connection.AddRule(&nftables.Rule{Table: table, Chain: rule.chain, Exprs: rule.exprs, UserData: []byte(rule.id)})
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return connection.Flush()
}

func sameNFTRules(actual []*nftables.Rule, expected []nftRulePlan) bool {
	return slices.EqualFunc(actual, expected, func(actual *nftables.Rule, expected nftRulePlan) bool {
		return string(actual.UserData) == expected.id
	})
}

type nftElementKey struct {
	start, end  string
	intervalEnd bool
}

func elementKey(element nftables.SetElement) nftElementKey {
	return nftElementKey{string(element.Key), string(element.KeyEnd), element.IntervalEnd}
}

func updateNFTSet(connection *nftables.Conn, set *nftables.Set, expected []nftables.SetElement) error {
	actual, err := connection.GetSetElements(set)
	if err != nil {
		return err
	}
	byKey := make(map[nftElementKey]nftables.SetElement, len(actual))
	for _, element := range actual {
		byKey[elementKey(element)] = element
	}
	var remove, add []nftables.SetElement
	for _, element := range expected {
		key := elementKey(element)
		previous, exists := byKey[key]
		delete(byKey, key)
		if exists && (!set.IsMap || firewallDispatchMatches(previous, element.VerdictData)) {
			continue
		}
		if exists {
			remove = append(remove, nftables.SetElement{Key: previous.Key, KeyEnd: previous.KeyEnd, IntervalEnd: previous.IntervalEnd})
		}
		add = append(add, element)
	}
	for _, element := range byKey {
		remove = append(remove, nftables.SetElement{Key: element.Key, KeyEnd: element.KeyEnd, IntervalEnd: element.IntervalEnd})
	}
	for batch := range slices.Chunk(remove, nicPolicySetElementBatch) {
		if err := connection.SetDeleteElements(set, batch); err != nil {
			return err
		}
	}
	for batch := range slices.Chunk(add, nicPolicySetElementBatch) {
		if err := connection.SetAddElements(set, batch); err != nil {
			return err
		}
	}
	return nil
}
