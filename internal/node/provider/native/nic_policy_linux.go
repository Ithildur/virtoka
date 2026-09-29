package native

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"net"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/node/provider"
	"github.com/google/nftables"
	"github.com/google/nftables/binaryutil"
	"github.com/google/nftables/expr"
	mdnetlink "github.com/mdlayher/netlink"
	"github.com/vishvananda/netlink"
	"golang.org/x/sys/unix"
)

const (
	nicPolicyTable            = "virtoka"
	nicPolicyMarker           = "virtoka:nic-policy:"
	nicPolicyRootHandle       = 0x7a000000
	nicPolicyFilterPriority   = 0x7a00
	nicPolicyConcatRegister   = 2
	nicPolicySetElementBatch  = 128
	nicPolicyNetlinkBuffer    = 16 << 20
	nicPolicyMaxRulesPerNIC   = 8_192
	nicDelegatedRouteProtocol = netlink.RouteProtocol(187)
)

type linuxHostKernel struct {
	mu sync.Mutex
}

func isLinkNotFound(err error) bool {
	var notFound netlink.LinkNotFoundError
	return errors.As(err, &notFound)
}

type nftSetPlan struct {
	set      *nftables.Set
	elements []nftables.SetElement
}

type nftRulePlan struct {
	chain *nftables.Chain
	exprs []expr.Any
	id    string
}

type nftPolicyPlan struct {
	table  *nftables.Table
	chains []*nftables.Chain
	sets   []nftSetPlan
	rules  []nftRulePlan
}

func (kernel *linuxHostKernel) ApplyNICPolicies(ctx context.Context, policies []domain.EffectiveNICPolicy) error {
	kernel.mu.Lock()
	defer kernel.mu.Unlock()
	if err := kernel.applyOperatorNICPolicies(ctx, policies); err != nil {
		return err
	}
	if err := syncTenantNFTFirewall(ctx, policies); err != nil {
		return errors.Join(provider.ErrWriteUncertain, err)
	}
	return nil
}

func (kernel *linuxHostKernel) ApplyOperatorNICPolicies(ctx context.Context, policies []domain.EffectiveNICPolicy) error {
	kernel.mu.Lock()
	defer kernel.mu.Unlock()
	return kernel.applyOperatorNICPolicies(ctx, policies)
}

func (kernel *linuxHostKernel) applyOperatorNICPolicies(ctx context.Context, policies []domain.EffectiveNICPolicy) error {
	plan, err := buildNFTPolicyPlan(policies, time.Now().UTC())
	if err != nil {
		return provider.ErrInvalidTarget
	}
	oldTargets, err := readManagedPolicyTargets()
	if err != nil {
		return err
	}
	targets := make(map[string]domain.EffectiveNICPolicy, len(oldTargets)+len(policies))
	for _, target := range oldTargets {
		targets[target] = domain.EffectiveNICPolicy{Target: target}
	}
	for _, policy := range policies {
		targets[policy.Target] = policy
	}
	before, err := snapshotTC(targets)
	if err != nil {
		return err
	}
	for target, state := range before {
		if tcStateMatches(state, targets[target]) {
			delete(targets, target)
			delete(before, target)
		}
	}
	beforeRoutes, err := managedDelegatedRoutes()
	if err != nil {
		return err
	}
	if err := applyTC(ctx, targets); err != nil {
		if rollbackErr := restoreTC(before); rollbackErr != nil {
			return errors.Join(provider.ErrWriteUncertain, err,
				fmt.Errorf("restore traffic control: %w", rollbackErr))
		}
		return err
	}
	if err := syncDelegatedRoutes(ctx, policies); err != nil {
		tcRollbackErr := restoreTC(before)
		routeRollbackErr := restoreDelegatedRoutes(beforeRoutes)
		if tcRollbackErr != nil || routeRollbackErr != nil {
			return errors.Join(provider.ErrWriteUncertain, err, routeRollbackErr, tcRollbackErr)
		}
		return err
	}
	if err := applyNFTChanges(ctx, plan); err != nil {
		routeRollbackErr := restoreDelegatedRoutes(beforeRoutes)
		tcRollbackErr := restoreTC(before)
		if routeRollbackErr != nil || tcRollbackErr != nil {
			return errors.Join(provider.ErrWriteUncertain, err, routeRollbackErr, tcRollbackErr)
		}
		return err
	}
	return nil
}

func (kernel *linuxHostKernel) InspectNICPolicies(ctx context.Context,
	policies []domain.EffectiveNICPolicy) (bool, error) {
	kernel.mu.Lock()
	defer kernel.mu.Unlock()
	if matches, err := inspectOperatorNICPolicies(ctx, policies); err != nil || !matches {
		return matches, err
	}
	return inspectTenantNFTFirewall(policies)
}

func (kernel *linuxHostKernel) InspectOperatorNICPolicies(ctx context.Context, policies []domain.EffectiveNICPolicy) (bool, error) {
	kernel.mu.Lock()
	defer kernel.mu.Unlock()
	return inspectOperatorNICPolicies(ctx, policies)
}

func (kernel *linuxHostKernel) AttachNICPolicies(ctx context.Context,
	policies []domain.EffectiveNICPolicy) error {
	kernel.mu.Lock()
	defer kernel.mu.Unlock()
	for {
		allPresent := true
		for _, policy := range policies {
			if _, err := netlink.LinkByName(policy.Target); isLinkNotFound(err) {
				allPresent = false
				break
			} else if err != nil {
				return fmt.Errorf("resolve started Native NIC target: %w", err)
			}
		}
		if allPresent {
			break
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("Native NIC target did not appear: %w", ctx.Err())
		case <-time.After(100 * time.Millisecond):
		}
	}
	if err := applyTC(ctx, policyMap(policies)); err != nil {
		return err
	}
	if err := attachDelegatedRoutes(ctx, policies); err != nil {
		return err
	}
	for _, policy := range policies {
		state, err := readTargetTC(policy.Target)
		if err != nil {
			return err
		}
		if !state.present || !tcStateMatches(state, policy) {
			return fmt.Errorf("Native NIC traffic-control readback differs")
		}
	}
	matches, err := inspectDelegatedRoutes(policies, false)
	if err != nil {
		return err
	}
	if !matches {
		return fmt.Errorf("Native NIC delegated-route readback differs")
	}
	return nil
}

func policyMap(policies []domain.EffectiveNICPolicy) map[string]domain.EffectiveNICPolicy {
	result := make(map[string]domain.EffectiveNICPolicy, len(policies))
	for _, policy := range policies {
		result[policy.Target] = policy
	}
	return result
}

func syncDelegatedRoutes(ctx context.Context, policies []domain.EffectiveNICPolicy) error {
	desired, err := desiredDelegatedRoutes(policies, false)
	if err != nil {
		return err
	}
	actual, err := managedDelegatedRoutes()
	if err != nil {
		return err
	}
	for index := range actual {
		if err := ctx.Err(); err != nil {
			return err
		}
		route := &actual[index]
		key := delegatedRouteKey(*route)
		if _, keep := desired[key]; keep {
			delete(desired, key)
			continue
		}
		if err := netlink.RouteDel(route); err != nil {
			return fmt.Errorf("remove Native delegated route: %w", err)
		}
	}
	for _, route := range desired {
		if err := ctx.Err(); err != nil {
			return err
		}
		route := route
		if err := netlink.RouteReplace(&route); err != nil {
			return fmt.Errorf("configure Native delegated route: %w", err)
		}
	}
	return nil
}

func attachDelegatedRoutes(ctx context.Context, policies []domain.EffectiveNICPolicy) error {
	desired, err := desiredDelegatedRoutes(policies, true)
	if err != nil {
		return err
	}
	for _, route := range desired {
		if err := ctx.Err(); err != nil {
			return err
		}
		route := route
		if err := netlink.RouteReplace(&route); err != nil {
			return fmt.Errorf("attach Native delegated route: %w", err)
		}
	}
	return nil
}

func inspectDelegatedRoutes(policies []domain.EffectiveNICPolicy, exact bool) (bool, error) {
	desired, err := desiredDelegatedRoutes(policies, false)
	if err != nil {
		return false, err
	}
	actual, err := managedDelegatedRoutes()
	if err != nil {
		return false, err
	}
	if exact && len(actual) != len(desired) {
		return false, nil
	}
	for _, route := range actual {
		delete(desired, delegatedRouteKey(route))
	}
	return len(desired) == 0, nil
}

func desiredDelegatedRoutes(policies []domain.EffectiveNICPolicy,
	requireTarget bool) (map[string]netlink.Route, error) {
	routes := make(map[string]netlink.Route)
	for _, policy := range policies {
		if len(policy.IPv6Delegations) == 0 {
			continue
		}
		if len(policy.IPv6Delegations) > 1 {
			return nil, provider.ErrInvalidTarget
		}
		var nextHop netip.Addr
		for _, prefix := range policy.IPv6 {
			if prefix.IsValid() && prefix.Addr().Is6() && !prefix.Addr().Is4In6() && prefix.Bits() == 128 {
				nextHop = prefix.Addr()
				break
			}
		}
		if !nextHop.IsValid() || nextHop.IsUnspecified() || nextHop.IsMulticast() {
			return nil, provider.ErrInvalidTarget
		}
		target, err := netlink.LinkByName(policy.Target)
		if isLinkNotFound(err) && !requireTarget {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("resolve Native delegated-route target: %w", err)
		}
		if target.Attrs().MasterIndex <= 0 {
			return nil, fmt.Errorf("%w: Native delegated-route target has no bridge", provider.ErrConfigChanged)
		}
		bridge, err := netlink.LinkByIndex(target.Attrs().MasterIndex)
		if err != nil || bridge.Type() != "bridge" {
			if err != nil {
				return nil, fmt.Errorf("resolve Native delegated-route bridge: %w", err)
			}
			return nil, fmt.Errorf("%w: Native delegated-route master is not a bridge", provider.ErrConfigChanged)
		}
		for _, prefix := range policy.IPv6Delegations {
			if !prefix.IsValid() || !prefix.Addr().Is6() || prefix.Addr().Is4In6() ||
				prefix.Bits() <= 0 {
				return nil, provider.ErrInvalidTarget
			}
			route := netlink.Route{LinkIndex: bridge.Attrs().Index, Dst: prefixIPNet(prefix),
				Gw: net.IP(nextHop.AsSlice()), Protocol: nicDelegatedRouteProtocol,
				Table: unix.RT_TABLE_MAIN, Scope: netlink.SCOPE_UNIVERSE}
			key := delegatedRouteKey(route)
			if _, duplicate := routes[key]; duplicate {
				return nil, provider.ErrInvalidTarget
			}
			routes[key] = route
		}
	}
	return routes, nil
}

func managedDelegatedRoutes() ([]netlink.Route, error) {
	routes, err := netlink.RouteListFiltered(netlink.FAMILY_V6,
		&netlink.Route{Protocol: nicDelegatedRouteProtocol}, netlink.RT_FILTER_PROTOCOL)
	if err != nil {
		return nil, fmt.Errorf("read Native delegated routes: %w", err)
	}
	return routes, nil
}

func restoreDelegatedRoutes(before []netlink.Route) error {
	current, err := managedDelegatedRoutes()
	if err != nil {
		return err
	}
	for index := range current {
		if err := netlink.RouteDel(&current[index]); err != nil {
			return fmt.Errorf("remove changed Native delegated route: %w", err)
		}
	}
	for index := range before {
		if err := netlink.RouteReplace(&before[index]); err != nil {
			return fmt.Errorf("restore Native delegated route: %w", err)
		}
	}
	return nil
}

func prefixIPNet(prefix netip.Prefix) *net.IPNet {
	prefix = prefix.Masked()
	return &net.IPNet{IP: net.IP(prefix.Addr().AsSlice()), Mask: net.CIDRMask(prefix.Bits(), 128)}
}

func delegatedRouteKey(route netlink.Route) string {
	destination := ""
	if route.Dst != nil {
		destination = route.Dst.String()
	}
	return fmt.Sprintf("%d\x00%s\x00%s", route.LinkIndex, destination, route.Gw.String())
}

func inspectOperatorNICPolicies(ctx context.Context, policies []domain.EffectiveNICPolicy) (bool, error) {
	plan, err := buildNFTPolicyPlan(policies, time.Now().UTC())
	if err != nil {
		return false, provider.ErrInvalidTarget
	}
	if err := ctx.Err(); err != nil {
		return false, err
	}
	matches, err := inspectNFTPolicyPlan(plan)
	if err != nil || !matches {
		return matches, err
	}
	matches, err = inspectDelegatedRoutes(policies, true)
	if err != nil || !matches {
		return matches, err
	}
	for _, policy := range policies {
		matches, err := inspectTargetTC(policy)
		if err != nil || !matches {
			return matches, err
		}
	}
	return true, nil
}

func (kernel *linuxHostKernel) Restore(ctx context.Context, state domain.AppliedHostState) error {
	kernel.mu.Lock()
	defer kernel.mu.Unlock()
	if err := syncTenantNFTFirewall(ctx, state.NICPolicies); err != nil {
		return err
	}
	if err := kernel.applyOperatorNICPolicies(ctx, state.NICPolicies); err != nil {
		return err
	}
	matches, err := inspectOperatorNICPolicies(ctx, state.NICPolicies)
	if err != nil {
		return err
	}
	if !matches {
		return fmt.Errorf("restored Native NIC policy differs from committed state")
	}
	if matches, err = inspectTenantNFTFirewall(state.NICPolicies); err != nil || !matches {
		return errors.Join(err, fmt.Errorf("restored tenant firewall differs from committed state"))
	}
	return nil
}

func buildNFTPolicyPlan(policies []domain.EffectiveNICPolicy, now time.Time) (nftPolicyPlan, error) {
	if len(policies) > domain.MaximumManagedNICsPerHost {
		return nftPolicyPlan{}, fmt.Errorf("too many NIC policies")
	}
	table := &nftables.Table{Name: nicPolicyTable, Family: nftables.TableFamilyBridge}
	accept := nftables.ChainPolicyAccept
	priority := nftables.ChainPriority(-10)
	forward := &nftables.Chain{Name: "forward", Table: table, Type: nftables.ChainTypeFilter,
		Hooknum: nftables.ChainHookForward, Priority: &priority, Policy: &accept}
	prerouting := &nftables.Chain{Name: "prerouting", Table: table, Type: nftables.ChainTypeFilter,
		Hooknum: nftables.ChainHookPrerouting, Priority: &priority, Policy: &accept}
	postrouting := &nftables.Chain{Name: "postrouting", Table: table, Type: nftables.ChainTypeFilter,
		Hooknum: nftables.ChainHookPostrouting, Priority: &priority, Policy: &accept}
	fromGuest := &nftables.Chain{Name: "from_guest", Table: table}
	fromIPv4 := &nftables.Chain{Name: "from_ipv4", Table: table}
	fromIPv6 := &nftables.Chain{Name: "from_ipv6", Table: table}
	fromARP := &nftables.Chain{Name: "from_arp", Table: table}
	fromRARP := &nftables.Chain{Name: "from_rarp", Table: table}
	toGuest := &nftables.Chain{Name: "to_guest", Table: table}
	toRARP := &nftables.Chain{Name: "to_rarp", Table: table}
	filterIngress := &nftables.Chain{Name: "filter_ingress", Table: table}
	filterEgress := &nftables.Chain{Name: "filter_egress", Table: table}
	plan := nftPolicyPlan{table: table,
		chains: []*nftables.Chain{forward, prerouting, postrouting, fromGuest, fromIPv4, fromIPv6, fromARP, fromRARP, toGuest, toRARP,
			filterIngress, filterEgress}}

	managed := &nftables.Set{Table: table, Name: "managed_ifaces", KeyType: nftables.TypeIFName}
	isolated := &nftables.Set{Table: table, Name: "isolated_ifaces", KeyType: nftables.TypeIFName}
	blocked := &nftables.Set{Table: table, Name: "blocked_ifaces", KeyType: nftables.TypeIFName}
	allowedMAC := &nftables.Set{Table: table, Name: "allowed_macs", Concatenation: true,
		KeyType: nftables.MustConcatSetType(nftables.TypeIFName, nftables.TypeEtherAddr)}
	allowedIPv4 := &nftables.Set{Table: table, Name: "allowed_ipv4", Concatenation: true, Interval: true,
		KeyType: nftables.MustConcatSetType(nftables.TypeIFName, nftables.TypeIPAddr)}
	allowedIPv6 := &nftables.Set{Table: table, Name: "allowed_ipv6", Concatenation: true, Interval: true,
		KeyType: nftables.MustConcatSetType(nftables.TypeIFName, nftables.TypeIP6Addr)}
	modeSet := func(name string) nftSetPlan {
		return nftSetPlan{set: &nftables.Set{Table: table, Name: name, KeyType: nftables.TypeIFName}}
	}
	strictMAC, strictL2 := modeSet("strict_mac"), modeSet("strict_l2")
	strictIPv4, blockedIPv4 := modeSet("strict_ipv4"), modeSet("blocked_ipv4")
	strictIPv6, blockedIPv6 := modeSet("strict_ipv6"), modeSet("blocked_ipv6")
	strictARP, blockedARP := modeSet("strict_arp"), modeSet("blocked_arp")
	allowRARP := modeSet("allow_rarp")
	allowIPv4ZeroUDP := modeSet("allow_v4_zero_udp")
	allowIPv6LinkUDP := modeSet("allow_v6_link_udp")
	allowIPv6DAD := modeSet("allow_v6_dad")
	blockDHCPv4 := modeSet("block_dhcp4")
	blockDHCPv6 := modeSet("block_dhcp6")
	blockRA := modeSet("block_ra")
	blockRedirect := modeSet("block_redirect")
	managedPlan := nftSetPlan{set: managed}
	isolatedPlan := nftSetPlan{set: isolated}
	blockedPlan := nftSetPlan{set: blocked}
	macPlan := nftSetPlan{set: allowedMAC}
	v4Plan := nftSetPlan{set: allowedIPv4}
	v6Plan := nftSetPlan{set: allowedIPv6}

	seenTarget := make(map[string]struct{}, len(policies))
	for index, policy := range policies {
		if err := validateEffectiveNICPolicy(policy); err != nil ||
			index > 0 && policies[index-1].NICID >= policy.NICID {
			return nftPolicyPlan{}, fmt.Errorf("invalid effective NIC policy")
		}
		if _, exists := seenTarget[policy.Target]; exists {
			return nftPolicyPlan{}, fmt.Errorf("duplicate NIC target")
		}
		seenTarget[policy.Target] = struct{}{}
		managedPlan.elements = append(managedPlan.elements, nftables.SetElement{Key: nftIFName(policy.Target)})
		if policy.PeerIsolation {
			isolatedPlan.elements = append(isolatedPlan.elements, nftables.SetElement{Key: nftIFName(policy.Target)})
		}
		if policy.Disconnected {
			blockedPlan.elements = append(blockedPlan.elements, nftables.SetElement{Key: nftIFName(policy.Target)})
		}
		macBytes, err := parsePolicyMAC(policy.MAC)
		if err != nil {
			return nftPolicyPlan{}, err
		}
		macPlan.elements = append(macPlan.elements, nftables.SetElement{Key: concatNFT(nftIFName(policy.Target), padNFT(macBytes))})
		if policy.Security.MACMode == domain.NICSecurityAssigned {
			strictMAC.elements = append(strictMAC.elements, nftables.SetElement{Key: nftIFName(policy.Target)})
		}
		if policy.Security.RestrictLayer2 {
			strictL2.elements = append(strictL2.elements, nftables.SetElement{Key: nftIFName(policy.Target)})
		}
		appendMode := func(mode domain.NICSecurityMode, strict, blocked *nftSetPlan) {
			if mode == domain.NICSecurityAssigned {
				strict.elements = append(strict.elements, nftables.SetElement{Key: nftIFName(policy.Target)})
			} else if mode == domain.NICSecurityBlocked {
				blocked.elements = append(blocked.elements, nftables.SetElement{Key: nftIFName(policy.Target)})
			}
		}
		appendMode(policy.Security.IPv4Mode, &strictIPv4, &blockedIPv4)
		appendMode(policy.Security.IPv6Mode, &strictIPv6, &blockedIPv6)
		appendMode(policy.Security.ARPMode, &strictARP, &blockedARP)
		for _, prefix := range policy.Security.IPv4Prefixes {
			v4Plan.elements = append(v4Plan.elements, nftPrefixElement(policy.Target, prefix))
		}
		for _, prefix := range policy.Security.IPv6Prefixes {
			v6Plan.elements = append(v6Plan.elements, nftPrefixElement(policy.Target, prefix))
		}
		appendFlag := func(enabled bool, plan *nftSetPlan) {
			if enabled {
				plan.elements = append(plan.elements, nftables.SetElement{Key: nftIFName(policy.Target)})
			}
		}
		appendFlag(policy.Security.AllowRARPAnnouncement, &allowRARP)
		appendFlag(policy.Security.AllowIPv4ZeroSourceUDP, &allowIPv4ZeroUDP)
		appendFlag(policy.Security.AllowIPv6LinkLocalUDP, &allowIPv6LinkUDP)
		appendFlag(policy.Security.AllowIPv6DAD, &allowIPv6DAD)
		appendFlag(policy.Security.BlockDHCPv4Server, &blockDHCPv4)
		appendFlag(policy.Security.BlockDHCPv6Server, &blockDHCPv6)
		appendFlag(policy.Security.BlockRouterAdvertisement, &blockRA)
		appendFlag(policy.Security.BlockIPv6Redirect, &blockRedirect)
	}
	plan.sets = append(plan.sets, managedPlan, isolatedPlan, blockedPlan, macPlan, v4Plan, v6Plan,
		strictMAC, strictL2, strictIPv4, blockedIPv4, strictIPv6, blockedIPv6,
		strictARP, blockedARP, allowRARP, allowIPv4ZeroUDP, allowIPv6LinkUDP,
		allowIPv6DAD, blockDHCPv4, blockDHCPv6, blockRA, blockRedirect)
	plan.rules = append(plan.rules,
		nftRulePlan{forward, []expr.Any{&expr.Verdict{Kind: expr.VerdictContinue}}, nicPolicyMarker + "base"},
		nftRulePlan{forward, interfacePairLookup(isolated.Name, managed.Name,
			expr.MetaKeyIIFNAME, expr.MetaKeyOIFNAME, expr.VerdictDrop), "base:isolate-from"},
		nftRulePlan{forward, interfacePairLookup(managed.Name, isolated.Name,
			expr.MetaKeyIIFNAME, expr.MetaKeyOIFNAME, expr.VerdictDrop), "base:isolate-to"},
		nftRulePlan{prerouting, interfaceLookup(managed.Name, expr.MetaKeyIIFNAME, expr.VerdictJump, fromGuest.Name), "base:from"},
		nftRulePlan{postrouting, interfaceLookup(managed.Name, expr.MetaKeyOIFNAME, expr.VerdictJump, toGuest.Name), "base:to"},
		nftRulePlan{fromGuest, interfaceLookup(blocked.Name, expr.MetaKeyIIFNAME, expr.VerdictDrop, ""), "from:blocked"},
		nftRulePlan{fromGuest, strictConcatMACLookup(strictMAC.set.Name, allowedMAC.Name), "from:mac"},
		nftRulePlan{fromGuest, etherTypeGoto(unix.ETH_P_IP, fromIPv4.Name), "from:ipv4"},
		nftRulePlan{fromGuest, etherTypeGoto(unix.ETH_P_IPV6, fromIPv6.Name), "from:ipv6"},
		nftRulePlan{fromGuest, etherTypeGoto(unix.ETH_P_ARP, fromARP.Name), "from:arp"},
		nftRulePlan{fromGuest, etherTypeGoto(unix.ETH_P_RARP, fromRARP.Name), "from:rarp"},
		nftRulePlan{fromGuest, interfaceLookup(strictL2.set.Name, expr.MetaKeyIIFNAME, expr.VerdictDrop, ""), "from:unknown-strict"},
		nftRulePlan{fromGuest, []expr.Any{&expr.Verdict{Kind: expr.VerdictReturn}}, "from:unknown-open"},
		nftRulePlan{fromIPv4, interfaceLookup(blockedIPv4.set.Name, expr.MetaKeyIIFNAME, expr.VerdictDrop, ""), "from4:blocked"},
		nftRulePlan{fromIPv4, dhcpv4ClientReturn(allowIPv4ZeroUDP.set.Name), "from4:zero-udp"},
		nftRulePlan{fromIPv4, strictConcatIPLookup(strictIPv4.set.Name, allowedIPv4.Name, true), "from4:source"},
		nftRulePlan{fromIPv4, gatedUDPSourcePortDrop(blockDHCPv4.set.Name, expr.MetaKeyIIFNAME, 67), "from4:dhcp-server"},
		nftRulePlan{fromIPv4, []expr.Any{&expr.Verdict{Kind: expr.VerdictGoto, Chain: filterEgress.Name}}, "from4:policy"},
		nftRulePlan{fromIPv6, interfaceLookup(blockedIPv6.set.Name, expr.MetaKeyIIFNAME, expr.VerdictDrop, ""), "from6:blocked"},
		nftRulePlan{fromIPv6, gatedICMPv6TypeDrop(blockRA.set.Name, 134), "from6:router-advertisement"},
		nftRulePlan{fromIPv6, gatedICMPv6TypeDrop(blockRedirect.set.Name, 137), "from6:redirect"},
		nftRulePlan{fromIPv6, gatedUDPSourcePortDrop(blockDHCPv6.set.Name, expr.MetaKeyIIFNAME, 547), "from6:dhcp-server"},
		nftRulePlan{fromIPv6, ipv6LinkLocalUDPReturn(allowIPv6LinkUDP.set.Name), "from6:link-local-udp"},
		nftRulePlan{fromIPv6, ipv6DADReturn(allowIPv6DAD.set.Name), "from6:dad"},
		nftRulePlan{fromIPv6, strictConcatIPLookup(strictIPv6.set.Name, allowedIPv6.Name, false), "from6:source"},
		nftRulePlan{fromIPv6, []expr.Any{&expr.Verdict{Kind: expr.VerdictGoto, Chain: filterEgress.Name}}, "from6:policy"},
		nftRulePlan{fromARP, interfaceLookup(blockedARP.set.Name, expr.MetaKeyIIFNAME, expr.VerdictDrop, ""), "arp:blocked"},
		nftRulePlan{fromARP, strictConcatARPMACLookup(strictARP.set.Name, allowedMAC.Name), "arp:sender-mac"},
		nftRulePlan{fromARP, strictConcatARPIPv4Lookup(strictARP.set.Name, allowedIPv4.Name), "arp:sender-ip"},
		nftRulePlan{fromARP, []expr.Any{&expr.Verdict{Kind: expr.VerdictReturn}}, "arp:return"},
		nftRulePlan{fromRARP, rarpSelfReturn(allowRARP.set.Name, allowedMAC.Name, expr.MetaKeyIIFNAME, true), "rarp:self"},
		nftRulePlan{fromRARP, interfaceLookup(strictL2.set.Name, expr.MetaKeyIIFNAME, expr.VerdictDrop, ""), "rarp:strict"},
		nftRulePlan{fromRARP, []expr.Any{&expr.Verdict{Kind: expr.VerdictReturn}}, "rarp:open"},
		nftRulePlan{toGuest, interfaceLookup(blocked.Name, expr.MetaKeyOIFNAME, expr.VerdictDrop, ""), "to:blocked"},
		nftRulePlan{toGuest, interfaceEtherTypeDrop(blockedIPv4.set.Name, expr.MetaKeyOIFNAME, unix.ETH_P_IP), "to:ipv4-blocked"},
		nftRulePlan{toGuest, interfaceEtherTypeDrop(blockedIPv6.set.Name, expr.MetaKeyOIFNAME, unix.ETH_P_IPV6), "to:ipv6-blocked"},
		nftRulePlan{toGuest, interfaceEtherTypeDrop(blockedARP.set.Name, expr.MetaKeyOIFNAME, unix.ETH_P_ARP), "to:arp-blocked"},
		nftRulePlan{toGuest, etherTypeGoto(unix.ETH_P_IP, filterIngress.Name), "to:ipv4"},
		nftRulePlan{toGuest, etherTypeGoto(unix.ETH_P_IPV6, filterIngress.Name), "to:ipv6"},
		nftRulePlan{toGuest, []expr.Any{&expr.Meta{Key: expr.MetaKeyPROTOCOL, Register: 1},
			&expr.Cmp{Op: expr.CmpOpEq, Register: 1, Data: binaryutil.BigEndian.PutUint16(unix.ETH_P_ARP)},
			&expr.Verdict{Kind: expr.VerdictReturn}}, "to:arp"},
		nftRulePlan{toGuest, etherTypeGoto(unix.ETH_P_RARP, toRARP.Name), "to:rarp"},
		nftRulePlan{toGuest, interfaceLookup(strictL2.set.Name, expr.MetaKeyOIFNAME, expr.VerdictDrop, ""), "to:unknown-strict"},
		nftRulePlan{toGuest, []expr.Any{&expr.Verdict{Kind: expr.VerdictReturn}}, "to:unknown-open"},
		nftRulePlan{toRARP, rarpSelfReturn(allowRARP.set.Name, allowedMAC.Name, expr.MetaKeyOIFNAME, false), "to-rarp:self"},
		nftRulePlan{toRARP, interfaceLookup(strictL2.set.Name, expr.MetaKeyOIFNAME, expr.VerdictDrop, ""), "to-rarp:strict"},
		nftRulePlan{toRARP, []expr.Any{&expr.Verdict{Kind: expr.VerdictReturn}}, "to-rarp:open"},
	)
	err := appendOperatorFirewall(&plan, policies, filterIngress, filterEgress, now)
	return plan, err
}

func applyNFTPolicyPlan(ctx context.Context, plan nftPolicyPlan) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	connection, err := newNFTWriteConnection()
	if err != nil {
		return fmt.Errorf("open nftables netlink: %w", err)
	}
	tables, err := connection.ListTablesOfFamily(plan.table.Family)
	if err != nil {
		return fmt.Errorf("list nftables tables: %w", err)
	}
	for _, table := range tables {
		if table.Name == plan.table.Name {
			connection.DelTable(table)
		}
	}
	connection.AddTable(plan.table)
	for _, chain := range plan.chains {
		connection.AddChain(chain)
	}
	for _, setPlan := range plan.sets {
		if err := queueNFTSet(connection, setPlan); err != nil {
			return fmt.Errorf("build nftables set %s: %w", setPlan.set.Name, err)
		}
	}
	for _, rule := range plan.rules {
		connection.AddRule(&nftables.Rule{Table: plan.table, Chain: rule.chain,
			Exprs: rule.exprs, UserData: []byte(rule.id)})
	}
	if err := connection.Flush(); err != nil {
		return fmt.Errorf("apply atomic nftables policy: %w", err)
	}
	return nil
}

func newNFTWriteConnection() (*nftables.Conn, error) {
	return nftables.New(nftables.WithSockOptions(func(connection *mdnetlink.Conn) error {
		raw, err := connection.SyscallConn()
		if err != nil {
			return err
		}
		var optionErr error
		if err := raw.Control(func(fd uintptr) {
			optionErr = unix.SetsockoptInt(int(fd), unix.SOL_SOCKET, unix.SO_SNDBUFFORCE,
				nicPolicyNetlinkBuffer)
			if optionErr == nil {
				optionErr = unix.SetsockoptInt(int(fd), unix.SOL_SOCKET, unix.SO_RCVBUFFORCE,
					nicPolicyNetlinkBuffer)
			}
		}); err != nil {
			return err
		}
		return optionErr
	}))
}

func queueNFTSet(connection *nftables.Conn, plan nftSetPlan) error {
	if err := connection.AddSet(plan.set, nil); err != nil {
		return err
	}
	for start := 0; start < len(plan.elements); start += nicPolicySetElementBatch {
		end := min(start+nicPolicySetElementBatch, len(plan.elements))
		if err := connection.SetAddElements(plan.set, plan.elements[start:end]); err != nil {
			return err
		}
	}
	return nil
}

func inspectNFTPolicyPlan(plan nftPolicyPlan) (bool, error) {
	connection, err := nftables.New()
	if err != nil {
		return false, err
	}
	table, exists, err := findNFTTable(connection, plan.table.Name, plan.table.Family)
	if err != nil {
		return false, err
	}
	if !exists {
		return false, nil
	}
	chains, err := connection.ListChains()
	if err != nil {
		return false, err
	}
	actualChains := make(map[string]*nftables.Chain)
	for _, chain := range chains {
		if chain.Table != nil && chain.Table.Name == plan.table.Name && chain.Table.Family == plan.table.Family {
			actualChains[chain.Name] = chain
		}
	}
	if len(actualChains) != len(plan.chains) {
		return false, nil
	}
	expectedRules := make(map[string][]string, len(plan.chains))
	for _, rule := range plan.rules {
		expectedRules[rule.chain.Name] = append(expectedRules[rule.chain.Name], rule.id)
	}
	for _, expected := range plan.chains {
		chain := actualChains[expected.Name]
		if chain == nil || chain.Type != expected.Type || !sameNFTValue(chain.Hooknum, expected.Hooknum) ||
			!sameNFTValue(chain.Priority, expected.Priority) || !sameNFTValue(chain.Policy, expected.Policy) {
			return false, nil
		}
		rules, err := connection.GetRules(table, chain)
		if err != nil {
			return false, err
		}
		ids := expectedRules[expected.Name]
		if len(rules) != len(ids) {
			return false, nil
		}
		for index, rule := range rules {
			if string(rule.UserData) != ids[index] {
				return false, nil
			}
		}
	}
	sets, err := connection.GetSets(table)
	if err != nil || len(sets) != len(plan.sets) {
		return false, err
	}
	actualSets := make(map[string]*nftables.Set, len(sets))
	for _, set := range sets {
		actualSets[set.Name] = set
	}
	for _, expected := range plan.sets {
		actual, exists := actualSets[expected.set.Name]
		if !exists || actual.Dynamic != expected.set.Dynamic {
			return false, nil
		}
		if expected.set.Dynamic {
			continue
		}
		elements, err := connection.GetSetElements(actual)
		if err != nil || !equalNFTElements(elements, expected.elements) {
			return false, err
		}
		if expected.set.IsMap {
			byKey := make(map[string]nftables.SetElement, len(elements))
			for _, element := range elements {
				byKey[string(element.Key)] = element
			}
			for _, element := range expected.elements {
				if !firewallDispatchMatches(byKey[string(element.Key)], element.VerdictData) {
					return false, nil
				}
			}
		}
		if expected.set.Counter && slices.ContainsFunc(elements, func(element nftables.SetElement) bool {
			return element.Counter == nil
		}) {
			return false, nil
		}
	}
	return true, nil
}

func sameNFTValue[T comparable](left, right *T) bool {
	if left == nil || right == nil {
		return left == right
	}
	return *left == *right
}

func findNFTTable(connection *nftables.Conn, name string,
	family nftables.TableFamily) (*nftables.Table, bool, error) {
	tables, err := connection.ListTablesOfFamily(family)
	if err != nil {
		return nil, false, err
	}
	for _, table := range tables {
		if table.Name == name {
			return table, true, nil
		}
	}
	return nil, false, nil
}

func readManagedPolicyTargets() ([]string, error) {
	connection, err := nftables.New()
	if err != nil {
		return nil, err
	}
	table, exists, err := findNFTTable(connection, nicPolicyTable, nftables.TableFamilyBridge)
	if err != nil {
		return nil, err
	}
	if !exists {
		return nil, nil
	}
	sets, err := connection.GetSets(table)
	if err != nil {
		return nil, err
	}
	var set *nftables.Set
	for _, candidate := range sets {
		if candidate.Name == "managed_ifaces" {
			set = candidate
			break
		}
	}
	if set == nil {
		return nil, nil
	}
	elements, err := connection.GetSetElements(set)
	if err != nil {
		return nil, err
	}
	targets := make([]string, 0, len(elements))
	for _, element := range elements {
		name := strings.TrimRight(string(element.Key), "\x00")
		if !domain.ValidNativeNICTarget(name) {
			return nil, fmt.Errorf("managed nftables target is invalid")
		}
		targets = append(targets, name)
	}
	slices.Sort(targets)
	return slices.Compact(targets), nil
}

func equalNFTElements(left, right []nftables.SetElement) bool {
	keys := func(elements []nftables.SetElement) []string {
		result := make([]string, 0, len(elements))
		for _, element := range elements {
			result = append(result, hex.EncodeToString(element.Key)+":"+hex.EncodeToString(element.KeyEnd)+
				fmt.Sprintf(":%t", element.IntervalEnd))
		}
		slices.Sort(result)
		return result
	}
	return slices.Equal(keys(left), keys(right))
}

func validateEffectiveNICPolicy(policy domain.EffectiveNICPolicy) error {
	if policy.NICID == "" || policy.Generation == 0 || !domain.ValidNativeNICTarget(policy.Target) ||
		!policy.MeterIngress || !policy.MeterEgress ||
		!strings.HasPrefix(policy.InputDigest, "sha256:") || !strings.HasPrefix(policy.NFTablesDigest, "sha256:") ||
		!strings.HasPrefix(policy.TCDigest, "sha256:") ||
		(domain.NICRatePolicy{Ingress: policy.IngressRate, Egress: policy.EgressRate}).Validate() != nil {
		return fmt.Errorf("invalid effective NIC policy")
	}
	return nil
}

func nftIFName(name string) []byte {
	value := make([]byte, 16)
	copy(value, name)
	return value
}

func padNFT(value []byte) []byte {
	length := (len(value) + 3) &^ 3
	result := make([]byte, length)
	copy(result, value)
	return result
}

func concatNFT(values ...[]byte) []byte { return bytes.Join(values, nil) }

func parsePolicyMAC(value string) ([]byte, error) {
	parts := strings.Split(value, ":")
	if len(parts) != 6 {
		return nil, fmt.Errorf("invalid NIC MAC")
	}
	result := make([]byte, 6)
	for index, part := range parts {
		decoded, err := hex.DecodeString(part)
		if err != nil || len(decoded) != 1 {
			return nil, fmt.Errorf("invalid NIC MAC")
		}
		result[index] = decoded[0]
	}
	return result, nil
}

func nftPrefixElement(target string, prefix netip.Prefix) nftables.SetElement {
	start := prefix.Masked().Addr().AsSlice()
	end := slices.Clone(start)
	bits := prefix.Bits()
	for index := bits; index < len(end)*8; index++ {
		end[index/8] |= 1 << (7 - uint(index%8))
	}
	key := concatNFT(nftIFName(target), start)
	if bytes.Equal(start, end) {
		return nftables.SetElement{Key: key}
	}
	return nftables.SetElement{Key: key, KeyEnd: concatNFT(nftIFName(target), end)}
}

func interfaceLookup(set string, key expr.MetaKey, verdict expr.VerdictKind, chain string) []expr.Any {
	return []expr.Any{&expr.Meta{Key: key, Register: 1}, &expr.Lookup{SourceRegister: 1, SetName: set},
		&expr.Verdict{Kind: verdict, Chain: chain}}
}

func interfacePairLookup(firstSet, secondSet string, firstKey, secondKey expr.MetaKey,
	verdict expr.VerdictKind) []expr.Any {
	return []expr.Any{
		&expr.Meta{Key: firstKey, Register: 1},
		&expr.Lookup{SourceRegister: 1, SetName: firstSet},
		&expr.Meta{Key: secondKey, Register: 1},
		&expr.Lookup{SourceRegister: 1, SetName: secondSet},
		&expr.Verdict{Kind: verdict},
	}
}

func strictConcatMACLookup(strict, allowed string) []expr.Any {
	return []expr.Any{&expr.Meta{Key: expr.MetaKeyIIFNAME, Register: 1},
		&expr.Lookup{SourceRegister: 1, SetName: strict},
		&expr.Meta{Key: expr.MetaKeyIIFNAME, Register: 1},
		&expr.Payload{OperationType: expr.PayloadLoad, DestRegister: nicPolicyConcatRegister,
			Base: expr.PayloadBaseLLHeader, Offset: 6, Len: 6},
		&expr.Lookup{SourceRegister: 1, SetName: allowed, Invert: true},
		&expr.Verdict{Kind: expr.VerdictDrop}}
}

func strictConcatIPLookup(strict, allowed string, ipv4 bool) []expr.Any {
	length, offset := uint32(16), uint32(8)
	if ipv4 {
		length, offset = 4, 12
	}
	return []expr.Any{&expr.Meta{Key: expr.MetaKeyIIFNAME, Register: 1},
		&expr.Lookup{SourceRegister: 1, SetName: strict},
		&expr.Meta{Key: expr.MetaKeyIIFNAME, Register: 1},
		&expr.Payload{OperationType: expr.PayloadLoad, DestRegister: nicPolicyConcatRegister,
			Base: expr.PayloadBaseNetworkHeader, Offset: offset, Len: length},
		&expr.Lookup{SourceRegister: 1, SetName: allowed, Invert: true}, &expr.Verdict{Kind: expr.VerdictDrop}}
}

func strictConcatARPIPv4Lookup(strict, allowed string) []expr.Any {
	return []expr.Any{&expr.Meta{Key: expr.MetaKeyIIFNAME, Register: 1},
		&expr.Lookup{SourceRegister: 1, SetName: strict},
		&expr.Meta{Key: expr.MetaKeyIIFNAME, Register: 1},
		&expr.Payload{OperationType: expr.PayloadLoad, DestRegister: nicPolicyConcatRegister,
			Base: expr.PayloadBaseNetworkHeader, Offset: 14, Len: 4},
		&expr.Lookup{SourceRegister: 1, SetName: allowed, Invert: true}, &expr.Verdict{Kind: expr.VerdictDrop}}
}

func strictConcatARPMACLookup(strict, allowed string) []expr.Any {
	return []expr.Any{&expr.Meta{Key: expr.MetaKeyIIFNAME, Register: 1},
		&expr.Lookup{SourceRegister: 1, SetName: strict},
		&expr.Meta{Key: expr.MetaKeyIIFNAME, Register: 1},
		&expr.Payload{OperationType: expr.PayloadLoad, DestRegister: nicPolicyConcatRegister,
			Base: expr.PayloadBaseNetworkHeader, Offset: 8, Len: 6},
		&expr.Lookup{SourceRegister: 1, SetName: allowed, Invert: true}, &expr.Verdict{Kind: expr.VerdictDrop}}
}

func etherTypeGoto(protocol uint16, chain string) []expr.Any {
	return []expr.Any{&expr.Meta{Key: expr.MetaKeyPROTOCOL, Register: 1},
		&expr.Cmp{Op: expr.CmpOpEq, Register: 1, Data: binaryutil.BigEndian.PutUint16(protocol)},
		&expr.Verdict{Kind: expr.VerdictGoto, Chain: chain}}
}

func dhcpv4ClientReturn(allowed string) []expr.Any {
	return []expr.Any{&expr.Meta{Key: expr.MetaKeyIIFNAME, Register: 1},
		&expr.Lookup{SourceRegister: 1, SetName: allowed},
		&expr.Meta{Key: expr.MetaKeyL4PROTO, Register: 1},
		&expr.Cmp{Op: expr.CmpOpEq, Register: 1, Data: []byte{unix.IPPROTO_UDP}},
		&expr.Payload{OperationType: expr.PayloadLoad, DestRegister: 1,
			Base: expr.PayloadBaseNetworkHeader, Offset: 12, Len: 4},
		&expr.Cmp{Op: expr.CmpOpEq, Register: 1, Data: []byte{0, 0, 0, 0}},
		&expr.Payload{OperationType: expr.PayloadLoad, DestRegister: 1,
			Base: expr.PayloadBaseNetworkHeader, Offset: 16, Len: 4},
		&expr.Cmp{Op: expr.CmpOpEq, Register: 1, Data: []byte{255, 255, 255, 255}},
		&expr.Payload{OperationType: expr.PayloadLoad, DestRegister: 1,
			Base: expr.PayloadBaseTransportHeader, Offset: 0, Len: 4},
		&expr.Cmp{Op: expr.CmpOpEq, Register: 1, Data: []byte{0, 68, 0, 67}},
		&expr.Verdict{Kind: expr.VerdictReturn},
	}
}

func gatedUDPSourcePortDrop(targets string, key expr.MetaKey, port uint16) []expr.Any {
	return []expr.Any{&expr.Meta{Key: key, Register: 1},
		&expr.Lookup{SourceRegister: 1, SetName: targets},
		&expr.Meta{Key: expr.MetaKeyL4PROTO, Register: 1},
		&expr.Cmp{Op: expr.CmpOpEq, Register: 1, Data: []byte{unix.IPPROTO_UDP}},
		&expr.Payload{OperationType: expr.PayloadLoad, DestRegister: 1,
			Base: expr.PayloadBaseTransportHeader, Offset: 0, Len: 2},
		&expr.Cmp{Op: expr.CmpOpEq, Register: 1, Data: binaryutil.BigEndian.PutUint16(port)},
		&expr.Verdict{Kind: expr.VerdictDrop},
	}
}

func gatedICMPv6TypeDrop(targets string, messageType byte) []expr.Any {
	return []expr.Any{&expr.Meta{Key: expr.MetaKeyIIFNAME, Register: 1},
		&expr.Lookup{SourceRegister: 1, SetName: targets},
		&expr.Meta{Key: expr.MetaKeyL4PROTO, Register: 1},
		&expr.Cmp{Op: expr.CmpOpEq, Register: 1, Data: []byte{unix.IPPROTO_ICMPV6}},
		&expr.Payload{OperationType: expr.PayloadLoad, DestRegister: 1,
			Base: expr.PayloadBaseTransportHeader, Offset: 0, Len: 1},
		&expr.Cmp{Op: expr.CmpOpEq, Register: 1, Data: []byte{messageType}},
		&expr.Verdict{Kind: expr.VerdictDrop},
	}
}

func ipv6LinkLocalUDPReturn(targets string) []expr.Any {
	return []expr.Any{&expr.Meta{Key: expr.MetaKeyIIFNAME, Register: 1},
		&expr.Lookup{SourceRegister: 1, SetName: targets},
		&expr.Meta{Key: expr.MetaKeyL4PROTO, Register: 1},
		&expr.Cmp{Op: expr.CmpOpEq, Register: 1, Data: []byte{unix.IPPROTO_UDP}},
		&expr.Payload{OperationType: expr.PayloadLoad, DestRegister: 1,
			Base: expr.PayloadBaseNetworkHeader, Offset: 8, Len: 16},
		&expr.Bitwise{SourceRegister: 1, DestRegister: 1, Len: 16,
			Mask: []byte{0xff, 0xc0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0}, Xor: make([]byte, 16)},
		&expr.Cmp{Op: expr.CmpOpEq, Register: 1, Data: []byte{0xfe, 0x80, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0}},
		&expr.Verdict{Kind: expr.VerdictGoto, Chain: "filter_egress"}}
}

func ipv6DADReturn(targets string) []expr.Any {
	return []expr.Any{&expr.Meta{Key: expr.MetaKeyIIFNAME, Register: 1},
		&expr.Lookup{SourceRegister: 1, SetName: targets},
		&expr.Meta{Key: expr.MetaKeyL4PROTO, Register: 1},
		&expr.Cmp{Op: expr.CmpOpEq, Register: 1, Data: []byte{unix.IPPROTO_ICMPV6}},
		&expr.Payload{OperationType: expr.PayloadLoad, DestRegister: 1,
			Base: expr.PayloadBaseNetworkHeader, Offset: 8, Len: 16},
		&expr.Cmp{Op: expr.CmpOpEq, Register: 1, Data: make([]byte, 16)},
		&expr.Payload{OperationType: expr.PayloadLoad, DestRegister: 1,
			Base: expr.PayloadBaseTransportHeader, Offset: 0, Len: 1},
		&expr.Cmp{Op: expr.CmpOpEq, Register: 1, Data: []byte{135}},
		&expr.Verdict{Kind: expr.VerdictGoto, Chain: "filter_egress"}}
}

func interfaceEtherTypeDrop(set string, key expr.MetaKey, protocol uint16) []expr.Any {
	return []expr.Any{&expr.Meta{Key: key, Register: 1},
		&expr.Lookup{SourceRegister: 1, SetName: set},
		&expr.Meta{Key: expr.MetaKeyPROTOCOL, Register: 1},
		&expr.Cmp{Op: expr.CmpOpEq, Register: 1, Data: binaryutil.BigEndian.PutUint16(protocol)},
		&expr.Verdict{Kind: expr.VerdictDrop}}
}

func rarpSelfReturn(targets, allowedMAC string, key expr.MetaKey, outbound bool) []expr.Any {
	expressions := []expr.Any{&expr.Meta{Key: key, Register: 1},
		&expr.Lookup{SourceRegister: 1, SetName: targets}}
	appendMACLookup := func(base expr.PayloadBase, offset uint32) {
		expressions = append(expressions, &expr.Meta{Key: key, Register: 1},
			&expr.Payload{OperationType: expr.PayloadLoad, DestRegister: nicPolicyConcatRegister,
				Base: base, Offset: offset, Len: 6},
			&expr.Lookup{SourceRegister: 1, SetName: allowedMAC})
	}
	if outbound {
		appendMACLookup(expr.PayloadBaseLLHeader, 6)
	}
	expressions = append(expressions,
		&expr.Payload{OperationType: expr.PayloadLoad, DestRegister: 1,
			Base: expr.PayloadBaseLLHeader, Offset: 0, Len: 6},
		&expr.Cmp{Op: expr.CmpOpEq, Register: 1, Data: []byte{0xff, 0xff, 0xff, 0xff, 0xff, 0xff}},
		&expr.Payload{OperationType: expr.PayloadLoad, DestRegister: 1,
			Base: expr.PayloadBaseNetworkHeader, Offset: 0, Len: 8},
		&expr.Cmp{Op: expr.CmpOpEq, Register: 1,
			Data: []byte{0, 1, 8, 0, 6, 4, 0, 3}})
	appendMACLookup(expr.PayloadBaseNetworkHeader, 8)
	expressions = append(expressions,
		&expr.Payload{OperationType: expr.PayloadLoad, DestRegister: 1,
			Base: expr.PayloadBaseNetworkHeader, Offset: 14, Len: 4},
		&expr.Cmp{Op: expr.CmpOpEq, Register: 1, Data: []byte{0, 0, 0, 0}})
	appendMACLookup(expr.PayloadBaseNetworkHeader, 18)
	expressions = append(expressions,
		&expr.Payload{OperationType: expr.PayloadLoad, DestRegister: 1,
			Base: expr.PayloadBaseNetworkHeader, Offset: 24, Len: 4},
		&expr.Cmp{Op: expr.CmpOpEq, Register: 1, Data: []byte{0, 0, 0, 0}},
		&expr.Verdict{Kind: expr.VerdictReturn})
	return expressions
}

func denyRuleKey(rule domain.NICDenyRule) string {
	return policyMatchKey(rule.NICRuleMatch)
}

func firewallRuleKey(kind domain.NICPolicyLayerKind, rule domain.NICFirewallRule) string {
	return fmt.Sprintf("%s\x00%05d\x00%s\x00%s", kind, rule.Priority, rule.Action,
		policyMatchKey(rule.NICRuleMatch))
}

func renderPolicyRule(match domain.NICRuleMatch, set *nftables.Set, chain *nftables.Chain,
	metaKey expr.MetaKey, verdict expr.VerdictKind, prefix, key string, beforeVerdict ...expr.Any) (nftRulePlan, error) {
	ipv4 := match.Family == domain.NICPolicyIPv4
	var expressions []expr.Any
	etherType := uint16(unix.ETH_P_IPV6)
	if ipv4 {
		etherType = unix.ETH_P_IP
	}
	expressions = append(expressions, &expr.Meta{Key: expr.MetaKeyPROTOCOL, Register: 1},
		&expr.Cmp{Op: expr.CmpOpEq, Register: 1, Data: binaryutil.BigEndian.PutUint16(etherType)})
	if protocol := policyProtocolNumber(match.Protocol); protocol != 0 {
		expressions = append(expressions, &expr.Meta{Key: expr.MetaKeyL4PROTO, Register: 1},
			&expr.Cmp{Op: expr.CmpOpEq, Register: 1, Data: []byte{protocol}})
	}
	for _, field := range []struct {
		raw      string
		v4Offset uint32
		v6Offset uint32
	}{{match.SourcePrefix, 12, 8}, {match.DestinationPrefix, 16, 24}} {
		if field.raw == "" {
			continue
		}
		parsed, err := netip.ParsePrefix(field.raw)
		if err != nil || parsed.Addr().Is4() != ipv4 {
			return nftRulePlan{}, fmt.Errorf("invalid NIC policy prefix")
		}
		offset, length := field.v6Offset, uint32(16)
		if ipv4 {
			offset, length = field.v4Offset, 4
		}
		expressions = append(expressions,
			&expr.Payload{OperationType: expr.PayloadLoad, DestRegister: 1,
				Base: expr.PayloadBaseNetworkHeader, Offset: offset, Len: length},
			&expr.Bitwise{SourceRegister: 1, DestRegister: 1, Len: length,
				Mask: prefixMask(parsed), Xor: make([]byte, length)},
			&expr.Cmp{Op: expr.CmpOpEq, Register: 1, Data: parsed.Masked().Addr().AsSlice()})
	}
	for _, port := range []struct {
		from   uint16
		to     uint16
		offset uint32
	}{{match.SourcePortFrom, match.SourcePortTo, 0},
		{match.DestinationPortFrom, match.DestinationPortTo, 2}} {
		if port.from == 0 {
			continue
		}
		expressions = append(expressions, &expr.Payload{OperationType: expr.PayloadLoad,
			DestRegister: 1, Base: expr.PayloadBaseTransportHeader, Offset: port.offset, Len: 2})
		if port.from == port.to {
			expressions = append(expressions, &expr.Cmp{Op: expr.CmpOpEq, Register: 1,
				Data: binaryutil.BigEndian.PutUint16(port.from)})
		} else {
			expressions = append(expressions, &expr.Range{Op: expr.CmpOpEq, Register: 1,
				FromData: binaryutil.BigEndian.PutUint16(port.from),
				ToData:   binaryutil.BigEndian.PutUint16(port.to)})
		}
	}
	// Count only packets that match the whole rule and its target interface.
	if set != nil {
		expressions = append(expressions, &expr.Meta{Key: metaKey, Register: 1})
		if set.Concatenation {
			offset := uint32(0)
			if metaKey == expr.MetaKeyIIFNAME {
				offset = 6
			}
			expressions = append(expressions, &expr.Payload{OperationType: expr.PayloadLoad, Base: expr.PayloadBaseLLHeader, DestRegister: nicPolicyConcatRegister, Offset: offset, Len: 6})
		}
		expressions = append(expressions, &expr.Lookup{SourceRegister: 1, SetName: set.Name})
	} else {
		expressions = append(expressions, &expr.Counter{})
	}
	expressions = append(expressions, beforeVerdict...)
	expressions = append(expressions, &expr.Verdict{Kind: verdict})
	return nftRulePlan{chain: chain, exprs: expressions,
		id: nftPolicyRuleID(prefix, key)}, nil
}

func nftPolicyRuleID(prefix, key string) string {
	sum := sha256.Sum256([]byte(key))
	return prefix + ":" + hex.EncodeToString(sum[:8])
}

func policyMatchKey(match domain.NICRuleMatch) string {
	return fmt.Sprintf("%s\x00%s\x00%s\x00%s\x00%s\x00%05d\x00%05d\x00%05d\x00%05d",
		match.Direction, match.Family, match.Protocol, match.SourcePrefix, match.DestinationPrefix,
		match.SourcePortFrom, match.SourcePortTo, match.DestinationPortFrom, match.DestinationPortTo)
}

func policyProtocolNumber(protocol domain.NICPolicyProtocol) byte {
	switch protocol {
	case domain.NICProtocolTCP:
		return unix.IPPROTO_TCP
	case domain.NICProtocolUDP:
		return unix.IPPROTO_UDP
	case domain.NICProtocolICMP:
		return unix.IPPROTO_ICMP
	case domain.NICProtocolICMPv6:
		return unix.IPPROTO_ICMPV6
	default:
		return 0
	}
}

func prefixMask(prefix netip.Prefix) []byte {
	length := 16
	if prefix.Addr().Is4() {
		length = 4
	}
	mask := make([]byte, length)
	for index := 0; index < prefix.Bits(); index++ {
		mask[index/8] |= 1 << (7 - uint(index%8))
	}
	return mask
}

type tcState struct {
	present       bool
	ingress       domain.NICRate
	ingressBuffer uint32
	egress        domain.NICRate
}

func snapshotTC(policies map[string]domain.EffectiveNICPolicy) (map[string]tcState, error) {
	result := make(map[string]tcState, len(policies))
	for target := range policies {
		state, err := readTargetTC(target)
		if err != nil {
			return nil, err
		}
		result[target] = state
	}
	return result, nil
}

func applyTC(ctx context.Context, policies map[string]domain.EffectiveNICPolicy) error {
	targets := make([]string, 0, len(policies))
	for target := range policies {
		targets = append(targets, target)
	}
	slices.Sort(targets)
	for _, target := range targets {
		if err := ctx.Err(); err != nil {
			return err
		}
		policy := policies[target]
		if err := setTargetTC(target, policy.IngressRate, policy.EgressRate); err != nil {
			return fmt.Errorf("apply NIC traffic control to %s: %w", target, err)
		}
	}
	return nil
}

func restoreTC(states map[string]tcState) error {
	targets := make([]string, 0, len(states))
	for target := range states {
		targets = append(targets, target)
	}
	slices.Sort(targets)
	for _, target := range targets {
		state := states[target]
		if !state.present {
			state.ingress, state.egress = domain.NICRate{}, domain.NICRate{}
		}
		if err := setTargetTC(target, state.ingress, state.egress); err != nil {
			return err
		}
	}
	return nil
}

func setTargetTC(target string, ingress, egress domain.NICRate) error {
	link, err := netlink.LinkByName(target)
	if isLinkNotFound(err) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("resolve NIC target for traffic control: %w", err)
	}
	ingressSpec, err := nativeTCSpec(ingress, false)
	if err != nil {
		return err
	}
	egressSpec, err := nativeTCSpec(egress, true)
	if err != nil {
		return err
	}
	qdiscs, err := netlink.QdiscList(link)
	if err != nil {
		return fmt.Errorf("list NIC traffic control: %w", err)
	}
	var ownedRoot netlink.Qdisc
	for _, qdisc := range qdiscs {
		if qdisc.Attrs().Parent != netlink.HANDLE_ROOT {
			continue
		}
		if qdisc.Attrs().Handle == nicPolicyRootHandle {
			ownedRoot = qdisc
			continue
		}
		if err := validateDefaultRootQdisc(qdisc, ingressSpec.rate != 0); err != nil {
			return err
		}
	}
	if ingressSpec.rate == 0 {
		if ownedRoot != nil {
			if err := netlink.QdiscDel(ownedRoot); err != nil {
				return fmt.Errorf("remove NIC ingress shaping: %w", err)
			}
		}
	} else {
		qdisc := &netlink.Tbf{QdiscAttrs: netlink.QdiscAttrs{LinkIndex: link.Attrs().Index,
			Handle: nicPolicyRootHandle, Parent: netlink.HANDLE_ROOT}, Rate: ingressSpec.rate,
			Buffer: netlink.Xmittime(ingressSpec.rate, ingressSpec.burst),
			Limit:  saturatingDouble(ingressSpec.burst), Peakrate: ingressSpec.peak}
		if ingressSpec.peak != 0 {
			qdisc.Minburst = uint32(max(link.Attrs().MTU, 576))
		}
		if err := netlink.QdiscReplace(qdisc); err != nil {
			return fmt.Errorf("apply NIC ingress shaping: %w", err)
		}
	}
	if err := setIngressPolice(link, egressSpec); err != nil {
		return err
	}
	return nil
}

func validateDefaultRootQdisc(qdisc netlink.Qdisc, shaping bool) error {
	// Linux installs a handle-zero qdisc when a TAP appears. It is kernel
	// default state, not an operator-owned traffic policy, and TBF may replace
	// it. A non-zero handle remains external configuration that we must not
	// silently destroy.
	if qdisc.Attrs().Handle != 0 {
		return fmt.Errorf("%w: unmanaged root qdisc %s has handle %#x",
			provider.ErrConfigChanged, qdisc.Type(), qdisc.Attrs().Handle)
	}
	switch qdisc.Type() {
	case "noqueue", "pfifo_fast", "fq", "fq_codel":
		return nil
	case "mq":
		if shaping {
			return provider.ErrCapabilityMissing
		}
		return nil
	default:
		return fmt.Errorf("%w: unmanaged handle-zero root qdisc %s",
			provider.ErrConfigChanged, qdisc.Type())
	}
}

func setIngressPolice(link netlink.Link, spec tcSpec) error {
	qdiscs, err := netlink.QdiscList(link)
	if err != nil {
		return err
	}
	var ingress bool
	for _, qdisc := range qdiscs {
		if _, ok := qdisc.(*netlink.Ingress); ok {
			ingress = true
			break
		}
	}
	if !ingress && spec.rate != 0 {
		qdisc := &netlink.Ingress{QdiscAttrs: netlink.QdiscAttrs{LinkIndex: link.Attrs().Index,
			Handle: netlink.MakeHandle(0xffff, 0), Parent: netlink.HANDLE_INGRESS}}
		if err := netlink.QdiscAdd(qdisc); err != nil {
			return fmt.Errorf("create NIC egress policer: %w", err)
		}
	}
	filters, err := netlink.FilterList(link, netlink.MakeHandle(0xffff, 0))
	if err != nil {
		return fmt.Errorf("list NIC egress policer: %w", err)
	}
	var owned *netlink.U32
	for _, filter := range filters {
		if filter.Attrs().Priority != nicPolicyFilterPriority {
			continue
		}
		u32, _, err := managedPoliceFilter(filter)
		if err != nil || owned != nil {
			return provider.ErrConfigChanged
		}
		owned = u32
	}
	if spec.rate == 0 {
		if owned != nil {
			if err := netlink.FilterDel(owned); err != nil {
				return fmt.Errorf("remove NIC egress policer: %w", err)
			}
		}
		return nil
	}
	police := netlink.NewPoliceAction()
	police.Rate = uint32(spec.rate)
	police.PeakRate = uint32(spec.peak)
	police.Burst = spec.burst
	police.Mtu = 64 << 10
	police.ExceedAction = netlink.TC_POLICE_SHOT
	police.NotExceedAction = netlink.TC_POLICE_OK
	var handle uint32
	if owned != nil {
		handle = owned.Attrs().Handle
	}
	filter := &netlink.U32{FilterAttrs: netlink.FilterAttrs{LinkIndex: link.Attrs().Index,
		Handle: handle, Parent: netlink.MakeHandle(0xffff, 0), Priority: nicPolicyFilterPriority,
		Protocol: unix.ETH_P_ALL},
		Actions: []netlink.Action{police}}
	if err := netlink.FilterReplace(filter); err != nil {
		return fmt.Errorf("apply NIC egress policer: %w", err)
	}
	return nil
}

func readTargetTC(target string) (tcState, error) {
	link, err := netlink.LinkByName(target)
	if isLinkNotFound(err) {
		return tcState{}, nil
	}
	if err != nil {
		return tcState{}, err
	}
	state := tcState{present: true}
	qdiscs, err := netlink.QdiscList(link)
	if err != nil {
		return tcState{}, err
	}
	for _, qdisc := range qdiscs {
		if qdisc.Attrs().Parent == netlink.HANDLE_ROOT && qdisc.Attrs().Handle == nicPolicyRootHandle {
			tbf, ok := qdisc.(*netlink.Tbf)
			if !ok || tbf.Rate > math.MaxUint64/8 || tbf.Peakrate > math.MaxUint64/8 {
				return tcState{}, provider.ErrConfigChanged
			}
			state.ingress = domain.NICRate{
				AverageBPS: domain.Bytes(tbf.Rate * 8),
				PeakBPS:    domain.Bytes(tbf.Peakrate * 8),
				BurstBytes: domain.Bytes(netlink.Xmitsize(tbf.Rate, tbf.Buffer)),
			}
			state.ingressBuffer = tbf.Buffer
		}
	}
	filters, err := netlink.FilterList(link, netlink.MakeHandle(0xffff, 0))
	if err != nil {
		return tcState{}, err
	}
	for _, filter := range filters {
		if filter.Attrs().Priority != nicPolicyFilterPriority {
			continue
		}
		if state.egress != (domain.NICRate{}) {
			return tcState{}, provider.ErrConfigChanged
		}
		_, policeState, err := managedPoliceFilter(filter)
		if err != nil {
			return tcState{}, err
		}
		state.egress = domain.NICRate{
			AverageBPS: domain.Bytes(uint64(policeState.Rate) * 8),
			PeakBPS:    domain.Bytes(uint64(policeState.PeakRate) * 8),
			BurstBytes: domain.Bytes(policeState.Burst),
		}
	}
	return state, nil
}

func managedPoliceFilter(filter netlink.Filter) (*netlink.U32, *netlink.PoliceAction, error) {
	u32, ok := filter.(*netlink.U32)
	if !ok || filter.Attrs().Protocol != unix.ETH_P_ALL || len(u32.Actions) != 1 {
		return nil, nil, provider.ErrConfigChanged
	}
	police, ok := u32.Actions[0].(*netlink.PoliceAction)
	if !ok || police.Rate == 0 || police.ExceedAction != netlink.TC_POLICE_SHOT ||
		police.NotExceedAction != netlink.TC_POLICE_OK {
		return nil, nil, provider.ErrConfigChanged
	}
	return u32, police, nil
}

func inspectTargetTC(policy domain.EffectiveNICPolicy) (bool, error) {
	state, err := readTargetTC(policy.Target)
	if err != nil {
		return false, err
	}
	if !state.present {
		return true, nil
	}
	return tcStateMatches(state, policy), nil
}

type tcSpec struct {
	rate  uint64
	peak  uint64
	burst uint32
}

func nativeTCSpec(rate domain.NICRate, police bool) (tcSpec, error) {
	if (domain.NICRatePolicy{Ingress: rate}).Validate() != nil {
		return tcSpec{}, provider.ErrInvalidTarget
	}
	average, err := tcRate(rate.AverageBPS, police)
	if err != nil {
		return tcSpec{}, err
	}
	peak, err := tcRate(rate.PeakBPS, police)
	if err != nil {
		return tcSpec{}, err
	}
	if average == 0 {
		return tcSpec{}, nil
	}
	burst := uint64(rate.BurstBytes)
	if burst == 0 {
		burst = uint64(tcBurst(average))
	}
	if burst > math.MaxUint32 {
		return tcSpec{}, provider.ErrCapabilityMissing
	}
	return tcSpec{rate: average, peak: peak, burst: uint32(burst)}, nil
}

func tcStateMatches(state tcState, policy domain.EffectiveNICPolicy) bool {
	ingress, err := nativeTCSpec(policy.IngressRate, false)
	if err != nil {
		return false
	}
	egress, err := nativeTCSpec(policy.EgressRate, true)
	if err != nil {
		return false
	}
	ingressMatches := state.ingress == (domain.NICRate{}) && state.ingressBuffer == 0
	if ingress.rate != 0 {
		ingressMatches = state.ingress.AverageBPS == domain.Bytes(ingress.rate*8) &&
			state.ingress.PeakBPS == domain.Bytes(ingress.peak*8) &&
			state.ingressBuffer == netlink.Xmittime(ingress.rate, ingress.burst)
	}
	expectedEgress := tcSpecRate(egress)
	if egress.rate != 0 {
		expectedEgress.BurstBytes = domain.Bytes(netlink.Xmitsize(egress.rate,
			netlink.Xmittime(egress.rate, egress.burst)))
	}
	return ingressMatches && state.egress == expectedEgress
}

func tcSpecRate(spec tcSpec) domain.NICRate {
	return domain.NICRate{AverageBPS: domain.Bytes(spec.rate * 8), PeakBPS: domain.Bytes(spec.peak * 8),
		BurstBytes: domain.Bytes(spec.burst)}
}

func tcRate(bits domain.Bytes, police bool) (uint64, error) {
	if bits == 0 {
		return 0, nil
	}
	if uint64(bits)%8 != 0 {
		return 0, provider.ErrInvalidTarget
	}
	bytesPerSecond := uint64(bits) / 8
	if bytesPerSecond == 0 || police && bytesPerSecond > math.MaxUint32 {
		return 0, provider.ErrCapabilityMissing
	}
	return bytesPerSecond, nil
}

func tcBurst(rate uint64) uint32 {
	burst := rate / 100
	if burst < 64<<10 {
		burst = 64 << 10
	}
	if burst > math.MaxUint32/2 {
		burst = math.MaxUint32 / 2
	}
	return uint32(burst)
}

func saturatingDouble(value uint32) uint32 {
	if value > math.MaxUint32/2 {
		return math.MaxUint32
	}
	return value * 2
}
