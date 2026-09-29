// Package nicpolicy compiles every canonical NIC policy source into one
// deterministic enforcement fact. It performs no kernel writes.
package nicpolicy

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net"
	"net/netip"
	"slices"
	"strings"

	"github.com/Ithildur/virtoka/internal/domain"
)

// PlatformSecurityPolicy returns the release-owned canonical safety contract.
// Callers still pass it through CanonicalInput; this constructor only prevents
// duplicated flag assembly at storage and test boundaries.
func PlatformSecurityPolicy(ipv4, ipv6, delegations []netip.Prefix) domain.NICSecurityPolicy {
	policy := domain.NICSecurityPolicy{
		Profile: domain.NICSecurityPlatformV1,
		MACMode: domain.NICSecurityAssigned, IPv4Mode: domain.NICSecurityAssigned,
		IPv6Mode: domain.NICSecurityAssigned, ARPMode: domain.NICSecurityAssigned,
		IPv4Prefixes: slices.Clone(ipv4), IPv6Prefixes: append(slices.Clone(ipv6), delegations...),
		RestrictLayer2: true, AllowRARPAnnouncement: true,
		AllowIPv4ZeroSourceUDP: true, AllowIPv6LinkLocalUDP: true, AllowIPv6DAD: true,
		BlockDHCPv4Server: true, BlockDHCPv6Server: true,
		BlockRouterAdvertisement: true, BlockIPv6Redirect: true,
	}
	if len(ipv4) == 0 {
		policy.IPv4Mode, policy.ARPMode = domain.NICSecurityBlocked, domain.NICSecurityBlocked
		policy.AllowIPv4ZeroSourceUDP = false
	}
	if len(ipv6) == 0 {
		policy.IPv6Mode = domain.NICSecurityBlocked
		policy.AllowIPv6LinkLocalUDP, policy.AllowIPv6DAD = false, false
	}
	return policy
}

// Compile applies the fixed composition contract: deny and disconnect are
// unions, non-zero rates use the strictest value, and both byte counters stay
// enabled regardless of allowance direction or enforcement.
func Compile(input domain.NICPolicyInput) (domain.EffectiveNICPolicy, error) {
	canonical, err := CanonicalInput(input)
	if err != nil {
		return domain.EffectiveNICPolicy{}, err
	}
	policy := domain.EffectiveNICPolicy{
		NICID: canonical.NICID, Generation: canonical.Generation, Target: canonical.Target, MAC: canonical.MAC,
		VLANID: canonical.VLANID, IPv4: slices.Clone(canonical.IPv4),
		IPv6:            slices.Clone(canonical.IPv6),
		IPv6Delegations: slices.Clone(canonical.IPv6Delegations),
		PeerIsolation:   canonical.PeerIsolation, Security: canonical.Security,
		MeterIngress: true, MeterEgress: true,
	}
	denies := make(map[string]domain.NICDenyRule, len(canonical.Security.Deny))
	for _, rule := range canonical.Security.Deny {
		denies[ruleIdentity(rule)] = rule
	}
	for _, layer := range canonical.Layers {
		policy.IngressRate = strictestRate(policy.IngressRate, layer.IngressRate)
		policy.EgressRate = strictestRate(policy.EgressRate, layer.EgressRate)
		policy.Disconnected = policy.Disconnected || layer.Disconnect
		for _, rule := range layer.Deny {
			denies[ruleIdentity(rule)] = rule
		}
		if len(layer.Firewall) != 0 || layer.Kind == domain.NICPolicyTenant {
			policy.Firewall = append(policy.Firewall, domain.EffectiveNICFirewall{
				Kind: layer.Kind, Revision: layer.Revision, Rules: slices.Clone(layer.Firewall),
			})
		}
	}
	for _, rule := range denies {
		policy.Deny = append(policy.Deny, rule)
	}
	slices.SortFunc(policy.Deny, compareRule)
	policy.InputDigest, err = digest(struct {
		Version uint32                `json:"version"`
		Input   domain.NICPolicyInput `json:"input"`
	}{Version: 3, Input: canonical})
	if err != nil {
		return domain.EffectiveNICPolicy{}, err
	}
	return withBackendDigests(policy)
}

// WithQuota derives one transient Node-local enforcement layer from the last
// committed base policy. The caller deliberately does not commit this result:
// restart recovery restores the base snapshot before the Meter controller
// reapplies any still-active quota.
func WithQuota(base domain.EffectiveNICPolicy, cycleID string,
	enforcement domain.TrafficEnforcement, rate domain.Bytes) (domain.EffectiveNICPolicy, error) {
	if cycleID == "" || len(cycleID) > 160 {
		return domain.EffectiveNICPolicy{}, fmt.Errorf("quota cycle identity is invalid")
	}
	policy := base
	switch enforcement {
	case domain.TrafficEnforcementRateLimit:
		if rate == 0 {
			return domain.EffectiveNICPolicy{}, fmt.Errorf("quota rate is required")
		}
		limit := domain.NICRate{AverageBPS: rate}
		policy.IngressRate = strictestRate(policy.IngressRate, limit)
		policy.EgressRate = strictestRate(policy.EgressRate, limit)
	case domain.TrafficEnforcementDisconnect:
		policy.Disconnected = true
	default:
		return domain.EffectiveNICPolicy{}, fmt.Errorf("quota enforcement is invalid")
	}
	var err error
	policy.InputDigest, err = digest(struct {
		Version         uint32                    `json:"version"`
		BaseInputDigest string                    `json:"base_input_digest"`
		CycleID         string                    `json:"cycle_id"`
		Enforcement     domain.TrafficEnforcement `json:"enforcement"`
		Rate            domain.Bytes              `json:"rate"`
	}{1, base.InputDigest, cycleID, enforcement, rate})
	if err != nil {
		return domain.EffectiveNICPolicy{}, err
	}
	return withBackendDigests(policy)
}

func withBackendDigests(policy domain.EffectiveNICPolicy) (domain.EffectiveNICPolicy, error) {
	var err error
	policy.NFTablesDigest, err = digest(struct {
		Version         uint32                        `json:"version"`
		NICID           domain.NICID                  `json:"nic_id"`
		Target          string                        `json:"target"`
		MAC             string                        `json:"mac"`
		VLANID          *uint16                       `json:"vlan_id,omitempty"`
		IPv4            []netip.Prefix                `json:"ipv4"`
		IPv6            []netip.Prefix                `json:"ipv6"`
		IPv6Delegations []netip.Prefix                `json:"ipv6_delegations,omitempty"`
		PeerIsolation   bool                          `json:"peer_isolation"`
		Security        domain.NICSecurityPolicy      `json:"security"`
		Deny            []domain.NICDenyRule          `json:"deny"`
		Firewall        []domain.EffectiveNICFirewall `json:"firewall"`
		Disconnected    bool                          `json:"disconnected"`
	}{4, policy.NICID, policy.Target, policy.MAC, policy.VLANID, policy.IPv4, policy.IPv6, policy.IPv6Delegations,
		policy.PeerIsolation, policy.Security, policy.Deny, policy.Firewall, policy.Disconnected})
	if err != nil {
		return domain.EffectiveNICPolicy{}, err
	}
	policy.TCDigest, err = digest(struct {
		Version uint32         `json:"version"`
		NICID   domain.NICID   `json:"nic_id"`
		Target  string         `json:"target"`
		Ingress domain.NICRate `json:"ingress_rate"`
		Egress  domain.NICRate `json:"egress_rate"`
	}{2, policy.NICID, policy.Target, policy.IngressRate, policy.EgressRate})
	return policy, err
}

// CanonicalInput validates and orders the complete policy source without
// modifying the input. Protocol boundaries compare the result with the original
// to reject noncanonical requests.
func CanonicalInput(input domain.NICPolicyInput) (domain.NICPolicyInput, error) {
	mac, err := net.ParseMAC(input.MAC)
	if input.NICID == "" || len(input.NICID) > 160 || input.Generation == 0 ||
		!domain.ValidNativeNICTarget(input.Target) || err != nil || len(mac) != 6 ||
		net.HardwareAddr(mac).String() != input.MAC || input.VLANID != nil && (*input.VLANID == 0 || *input.VLANID > 4094) ||
		len(input.IPv4) > 4*253 || len(input.IPv6) > 64 || len(input.IPv6Delegations) > 1 ||
		len(input.Layers) == 0 || len(input.Layers) > 6 {
		return domain.NICPolicyInput{}, fmt.Errorf("NIC policy identity is invalid")
	}
	input.IPv4, err = canonicalPrefixes(input.IPv4, true)
	if err != nil {
		return domain.NICPolicyInput{}, err
	}
	input.IPv6, err = canonicalPrefixes(input.IPv6, false)
	if err != nil {
		return domain.NICPolicyInput{}, err
	}
	input.IPv6Delegations, err = canonicalPrefixes(input.IPv6Delegations, false)
	if err != nil {
		return domain.NICPolicyInput{}, err
	}
	if len(input.IPv6Delegations) != 0 && len(input.IPv6) == 0 {
		return domain.NICPolicyInput{}, fmt.Errorf("IPv6 delegation requires a routable next-hop address")
	}
	input.Security, err = canonicalSecurity(input.Security)
	if err != nil {
		return domain.NICPolicyInput{}, err
	}
	input.Layers = slices.Clone(input.Layers)
	seenLayer := make(map[domain.NICPolicyLayerKind]struct{}, len(input.Layers))
	for index := range input.Layers {
		layer := &input.Layers[index]
		if !validLayer(layer.Kind) || layer.Revision == "" || len(layer.Revision) > 160 ||
			strings.ContainsAny(layer.Revision, "\x00\r\n") || len(layer.Deny) > 512 ||
			len(layer.Firewall) > domain.MaximumFirewallRules ||
			layer.Kind == domain.NICPolicyTenant && len(layer.Firewall) > domain.MaximumTenantFirewallRules ||
			(domain.NICRatePolicy{Ingress: layer.IngressRate, Egress: layer.EgressRate}).Validate() != nil {
			return domain.NICPolicyInput{}, fmt.Errorf("NIC policy layer is invalid")
		}
		if _, exists := seenLayer[layer.Kind]; exists {
			return domain.NICPolicyInput{}, fmt.Errorf("NIC policy layer is duplicated")
		}
		seenLayer[layer.Kind] = struct{}{}
		layer.Deny, err = canonicalDenyRules(layer.Deny)
		if err != nil {
			return domain.NICPolicyInput{}, err
		}
		if len(layer.Deny) == 0 {
			layer.Deny = nil
		}
		if layer.Kind != domain.NICPolicyPlatform && len(layer.Deny) != 0 {
			return domain.NICPolicyInput{}, fmt.Errorf("deny-only rules are not allowed in this layer")
		}
		if layer.Kind != domain.NICPolicyNetwork && layer.Kind != domain.NICPolicyServer &&
			layer.Kind != domain.NICPolicyTenant && len(layer.Firewall) != 0 {
			return domain.NICPolicyInput{}, fmt.Errorf("ordered firewall rules are not allowed in this layer")
		}
		layer.Firewall, err = CanonicalFirewallRules(layer.Firewall)
		if err != nil {
			return domain.NICPolicyInput{}, err
		}
	}
	slices.SortFunc(input.Layers, func(left, right domain.NICPolicyLayer) int {
		return strings.Compare(string(left.Kind), string(right.Kind))
	})
	return input, nil
}

func canonicalSecurity(policy domain.NICSecurityPolicy) (domain.NICSecurityPolicy, error) {
	if policy.Profile != domain.NICSecurityPlatformV1 && policy.Profile != domain.NICSecurityVirtFusionV1 ||
		policy.Profile == domain.NICSecurityVirtFusionV1 && !validSecurityDigest(policy.EvidenceDigest) ||
		policy.Profile == domain.NICSecurityPlatformV1 && policy.EvidenceDigest != "" ||
		(policy.MACMode != domain.NICSecurityOpen && policy.MACMode != domain.NICSecurityAssigned) ||
		!validFamilySecurityMode(policy.IPv4Mode) || !validFamilySecurityMode(policy.IPv6Mode) ||
		!validFamilySecurityMode(policy.ARPMode) || len(policy.Deny) > 512 {
		return domain.NICSecurityPolicy{}, fmt.Errorf("NIC security policy is invalid")
	}
	var err error
	policy.IPv4Prefixes, err = canonicalPrefixes(policy.IPv4Prefixes, true)
	if err != nil {
		return domain.NICSecurityPolicy{}, err
	}
	policy.IPv6Prefixes, err = canonicalPrefixes(policy.IPv6Prefixes, false)
	if err != nil {
		return domain.NICSecurityPolicy{}, err
	}
	if policy.IPv4Mode == domain.NICSecurityBlocked && len(policy.IPv4Prefixes) != 0 ||
		policy.IPv4Mode == domain.NICSecurityAssigned && len(policy.IPv4Prefixes) == 0 ||
		policy.IPv6Mode == domain.NICSecurityBlocked && len(policy.IPv6Prefixes) != 0 ||
		policy.IPv6Mode == domain.NICSecurityAssigned && len(policy.IPv6Prefixes) == 0 ||
		policy.ARPMode == domain.NICSecurityBlocked && len(policy.IPv4Prefixes) != 0 ||
		policy.ARPMode == domain.NICSecurityAssigned && len(policy.IPv4Prefixes) == 0 ||
		policy.AllowIPv4ZeroSourceUDP && policy.IPv4Mode == domain.NICSecurityBlocked ||
		(policy.AllowIPv6LinkLocalUDP || policy.AllowIPv6DAD) && policy.IPv6Mode == domain.NICSecurityBlocked ||
		policy.AllowRARPAnnouncement && !policy.RestrictLayer2 {
		return domain.NICSecurityPolicy{}, fmt.Errorf("NIC security policy has contradictory family semantics")
	}
	if len(policy.Deny) != 0 {
		policy.Deny, err = canonicalDenyRules(policy.Deny)
		if err != nil {
			return domain.NICSecurityPolicy{}, err
		}
	} else {
		policy.Deny = nil
	}
	return policy, nil
}

func validFamilySecurityMode(mode domain.NICSecurityMode) bool {
	return mode == domain.NICSecurityOpen || mode == domain.NICSecurityAssigned ||
		mode == domain.NICSecurityBlocked
}

func validSecurityDigest(value string) bool {
	if len(value) != len("sha256:")+sha256.Size*2 || !strings.HasPrefix(value, "sha256:") {
		return false
	}
	_, err := hex.DecodeString(strings.TrimPrefix(value, "sha256:"))
	return err == nil
}

func canonicalPrefixes(values []netip.Prefix, ipv4 bool) ([]netip.Prefix, error) {
	values = slices.Clone(values)
	for _, prefix := range values {
		if !prefix.IsValid() || prefix.Addr().Is4() != ipv4 || prefix != prefix.Masked() ||
			prefix.Addr().IsUnspecified() || prefix.Addr().IsMulticast() {
			return nil, fmt.Errorf("NIC policy address prefix is invalid")
		}
	}
	slices.SortFunc(values, func(left, right netip.Prefix) int { return strings.Compare(left.String(), right.String()) })
	values = slices.Compact(values)
	return values, nil
}

func canonicalDenyRules(rules []domain.NICDenyRule) ([]domain.NICDenyRule, error) {
	result := make(map[string]domain.NICDenyRule, len(rules))
	for _, rule := range rules {
		if rule.ExpiresAt != nil {
			return nil, fmt.Errorf("NIC deny expiry must be declared by an emergency block")
		}
		if err := validateMatch(rule.NICRuleMatch); err != nil {
			return nil, err
		}
		result[ruleIdentity(rule)] = rule
	}
	canonical := make([]domain.NICDenyRule, 0, len(result))
	for _, rule := range result {
		canonical = append(canonical, rule)
	}
	slices.SortFunc(canonical, compareRule)
	return canonical, nil
}

// CanonicalEmergencyDeny orders and deduplicates the rules of a timed block.
func CanonicalEmergencyDeny(rules []domain.NICDenyRule) ([]domain.NICDenyRule, error) {
	return canonicalDenyRules(rules)
}

// CanonicalFirewallRules validates a first-match rule list. Priorities must be
// unique so JSON order can never change enforcement semantics.
func CanonicalFirewallRules(rules []domain.NICFirewallRule) ([]domain.NICFirewallRule, error) {
	canonical := slices.Clone(rules)
	priorities := make(map[uint16]struct{}, len(canonical))
	for _, rule := range canonical {
		if rule.Action != domain.NICPolicyAllow && rule.Action != domain.NICPolicyDeny ||
			rule.Priority == 0 || rule.Priority > 4096 {
			return nil, fmt.Errorf("NIC firewall rule is invalid")
		}
		if _, exists := priorities[rule.Priority]; exists {
			return nil, fmt.Errorf("NIC firewall rule priority is duplicated")
		}
		priorities[rule.Priority] = struct{}{}
		if err := validateMatch(rule.NICRuleMatch); err != nil {
			return nil, err
		}
	}
	slices.SortFunc(canonical, func(left, right domain.NICFirewallRule) int {
		return cmp.Compare(left.Priority, right.Priority)
	})
	return canonical, nil
}

func validateMatch(rule domain.NICRuleMatch) error {
	if rule.Direction != domain.NICPolicyIngress && rule.Direction != domain.NICPolicyEgress ||
		(rule.Family != domain.NICPolicyIPv4 && rule.Family != domain.NICPolicyIPv6) ||
		!validProtocol(rule.Protocol) || !validPortRange(rule.SourcePortFrom, rule.SourcePortTo) ||
		!validPortRange(rule.DestinationPortFrom, rule.DestinationPortTo) ||
		(rule.SourcePortFrom != 0 || rule.DestinationPortFrom != 0) &&
			rule.Protocol != domain.NICProtocolTCP && rule.Protocol != domain.NICProtocolUDP {
		return fmt.Errorf("NIC policy match is invalid")
	}
	ipv4 := rule.Family == domain.NICPolicyIPv4
	for _, raw := range []string{rule.SourcePrefix, rule.DestinationPrefix} {
		if raw == "" {
			continue
		}
		prefix, err := netip.ParsePrefix(raw)
		if err != nil || prefix.String() != raw || prefix != prefix.Masked() || prefix.Addr().IsMulticast() {
			return fmt.Errorf("NIC deny prefix is invalid")
		}
		if prefix.Addr().Is4() != ipv4 {
			return fmt.Errorf("NIC policy prefix and family differ")
		}
	}
	if rule.Protocol == domain.NICProtocolICMP && !ipv4 ||
		rule.Protocol == domain.NICProtocolICMPv6 && ipv4 {
		return fmt.Errorf("NIC policy protocol and family differ")
	}
	return nil
}

func validPortRange(from, to uint16) bool {
	return from <= to && (from == 0) == (to == 0)
}

func validLayer(kind domain.NICPolicyLayerKind) bool {
	switch kind {
	case domain.NICPolicyPlatform, domain.NICPolicyNetwork,
		domain.NICPolicyServer, domain.NICPolicyTenant, domain.NICPolicyQuota:
		return true
	default:
		return false
	}
}

func validProtocol(protocol domain.NICPolicyProtocol) bool {
	switch protocol {
	case domain.NICProtocolAny, domain.NICProtocolTCP, domain.NICProtocolUDP,
		domain.NICProtocolICMP, domain.NICProtocolICMPv6:
		return true
	default:
		return false
	}
}

func strictestRate(current, candidate domain.NICRate) domain.NICRate {
	return domain.NICRate{
		AverageBPS: StrictestLimit(current.AverageBPS, candidate.AverageBPS),
		PeakBPS:    StrictestLimit(current.PeakBPS, candidate.PeakBPS),
		BurstBytes: StrictestLimit(current.BurstBytes, candidate.BurstBytes),
	}
}

// StrictestLimit combines two rate or burst limits. Zero means unlimited.
func StrictestLimit(current, candidate domain.Bytes) domain.Bytes {
	if current == 0 || candidate != 0 && candidate < current {
		return candidate
	}
	return current
}

func compareRule(left, right domain.NICDenyRule) int {
	return strings.Compare(ruleIdentity(left), ruleIdentity(right))
}

func ruleIdentity(rule domain.NICDenyRule) string {
	return fmt.Sprintf("%s\x00%s\x00%s\x00%s\x00%s\x00%05d\x00%05d\x00%05d\x00%05d", rule.Direction,
		rule.Family, rule.Protocol, rule.SourcePrefix, rule.DestinationPrefix,
		rule.SourcePortFrom, rule.SourcePortTo, rule.DestinationPortFrom, rule.DestinationPortTo)
}

func digest(value any) (string, error) {
	raw, err := json.Marshal(value)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(raw)
	return "sha256:" + hex.EncodeToString(sum[:]), nil
}
