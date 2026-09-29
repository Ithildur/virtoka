package native

import (
	"context"
	"crypto/sha256"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/node/provider"
	"github.com/Ithildur/virtoka/internal/nodeproto"
	"github.com/google/nftables"
	"github.com/google/nftables/expr"
	"golang.org/x/sys/unix"
)

const emergencyTable = "virtoka_emergency"

var pveBridgePort = regexp.MustCompile(`^(tap|veth)[1-9][0-9]{2,8}i[0-7]$`)

// EmergencyFirewall owns only the temporary bridge table on both Node profiles.
type EmergencyFirewall struct{}

// ApplyEmergencyPolicy replaces the port membership and rules in one transaction.
func (EmergencyFirewall) ApplyEmergencyPolicy(ctx context.Context, policy nodeproto.EmergencyPolicy, profile domain.NodeProfile) error {
	plan, err := emergencyPlan(policy, profile, time.Now().UTC())
	if err != nil {
		return err
	}
	if err := applyNFTChanges(ctx, plan); err != nil {
		return err
	}
	matches, err := inspectNFTPolicyPlan(plan)
	if err != nil {
		return err
	}
	if !matches {
		return fmt.Errorf("emergency firewall readback differs")
	}
	return nil
}

func emergencyCounterName(block nodeproto.EmergencyBlock, rule domain.NICDenyRule) string {
	return strings.Replace(nftPolicyRuleID("hits", string(block.ID)+"\x00"+denyRuleKey(rule)), ":", "_", 1)
}

func emergencyPlan(policy nodeproto.EmergencyPolicy, profile domain.NodeProfile, now time.Time) (nftPolicyPlan, error) {
	pve := profile == domain.NodeProfilePVE
	keys := make([][]byte, len(policy.Ports))
	for i, port := range policy.Ports {
		keys[i] = nftIFName(port.Target)
		if pve {
			// VMIDs can be reused. Match the guest MAC along with the bridge port.
			mac, err := parsePolicyMAC(port.MAC)
			if err != nil || !pveBridgePort.MatchString(port.Target) {
				return nftPolicyPlan{}, provider.ErrInvalidTarget
			}
			keys[i] = concatNFT(keys[i], padNFT(mac))
		} else if port.MAC != "" {
			return nftPolicyPlan{}, provider.ErrInvalidTarget
		}
	}
	table := &nftables.Table{Name: emergencyTable, Family: nftables.TableFamilyBridge}
	accept := nftables.ChainPolicyAccept
	priority := nftables.ChainPriority(-11)
	ingress := &nftables.Chain{Name: "ingress", Table: table, Type: nftables.ChainTypeFilter,
		Hooknum: nftables.ChainHookPostrouting, Priority: &priority, Policy: &accept}
	egress := &nftables.Chain{Name: "egress", Table: table, Type: nftables.ChainTypeFilter,
		Hooknum: nftables.ChainHookPrerouting, Priority: &priority, Policy: &accept}
	plan := nftPolicyPlan{table: table, chains: []*nftables.Chain{ingress, egress}}
	// Membership, lifetime and counters change independently. Identical scopes
	// share a port set even when their deadlines differ.
	ports := make(map[string]*nftables.Set)
	// One 128-bit key expires the entire block, including both directions.
	active := nftSetPlan{set: &nftables.Set{Table: table, Name: "active", KeyType: nftables.TypeInteger, HasTimeout: true}}
	active.set.KeyType.Bytes = 16
	for _, block := range policy.Blocks {
		ttl := block.ExpiresAt.Sub(now)
		if ttl < time.Millisecond || len(block.Ports) == 0 {
			continue
		}
		id := sha256.Sum256([]byte(block.ID))
		active.elements = append(active.elements, nftables.SetElement{Key: id[:16], Timeout: ttl})
		scope := fmt.Sprint(block.Ports)
		set := ports[scope]
		if set == nil {
			name := strings.Replace(nftPolicyRuleID("ports", scope), ":", "_", 1)
			set = &nftables.Set{Table: table, Name: name, KeyType: nftables.TypeIFName}
			if pve {
				set.Concatenation = true
				set.KeyType = nftables.MustConcatSetType(nftables.TypeIFName, nftables.TypeEtherAddr)
			}
			elements := make([]nftables.SetElement, len(block.Ports))
			for i, index := range block.Ports {
				elements[i].Key = keys[index]
			}
			plan.sets = append(plan.sets, nftSetPlan{set, elements})
			ports[scope] = set
		}
		for _, deny := range block.Deny {
			chain, key := ingress, expr.MetaKeyOIFNAME
			if deny.Direction == domain.NICPolicyEgress {
				chain, key = egress, expr.MetaKeyIIFNAME
			}
			// The port lookup leaves the interface name in register 1. Only
			// Native exposes per-port counters, allocated on the first hit.
			checks := []expr.Any{
				&expr.Immediate{Register: 2, Data: id[:16]},
				&expr.Lookup{SourceRegister: 2, SetName: active.set.Name},
			}
			if !pve {
				hits := &nftables.Set{Table: table, Name: emergencyCounterName(block, deny),
					KeyType: nftables.TypeIFName, Dynamic: true, Counter: true, Size: domain.MaximumManagedNICsPerHost}
				plan.sets = append(plan.sets, nftSetPlan{set: hits})
				checks = append(checks, &expr.Dynset{SrcRegKey: 1, SetName: hits.Name,
					Operation: unix.NFT_DYNSET_OP_UPDATE, Exprs: []expr.Any{&expr.Counter{}}})
			}
			rule, err := renderPolicyRule(deny.NICRuleMatch, set, chain, key, expr.VerdictDrop,
				"deny", string(block.ID)+"\x00"+denyRuleKey(deny), checks...)
			if err != nil {
				return nftPolicyPlan{}, err
			}
			rule.id += "/" + set.Name
			plan.rules = append(plan.rules, rule)
		}
	}
	plan.sets = append(plan.sets, active)
	return plan, nil
}
