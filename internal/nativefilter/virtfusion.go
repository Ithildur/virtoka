// Package nativefilter converts supported VirtFusion filters to typed Native
// policies during adoption. Provider rules are data and are never executed.
package nativefilter

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"io"
	"net"
	"net/netip"
	"slices"
	"strconv"
	"strings"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/nodeproto"
)

// BridgeGrants are the explicit VF exceptions to Native IPAM filtering.
type BridgeGrants struct {
	Skip       bool
	IPv4, IPv6 []netip.Prefix
	Digest     string
}

// BridgePolicy checks the verified VF artifact. The default subnet and
// link-local bindings must never become independent address grants.
func BridgePolicy(nic domain.NativeNICAttachment, artifacts nodeproto.NativeProviderArtifactSet) (BridgeGrants, error) {
	var whitelist []netip.Prefix
	var renders map[string]struct {
		Source string `json:"source"`
	}
	for _, artifact := range artifacts.Artifacts {
		if artifact.Kind == nodeproto.NativeArtifactVirtFusionPolicy && artifact.Name == nic.Target && artifact.Digest == nic.VirtFusionPolicyDigest {
			whitelist = artifact.VirtFusionWhitelist
			if err := json.Unmarshal(artifact.Data, &renders); err != nil {
				return BridgeGrants{}, domain.ErrVirtFusionNativeFilters
			}
			break
		}
	}
	if len(renders) != 1 {
		return BridgeGrants{}, domain.ErrVirtFusionNativeFilters
	}
	grants := BridgeGrants{Digest: nic.VirtFusionPolicyDigest}
	if marker := renders["skip"].Source; marker == "nft-primary.skip" || marker == "nft-secondary.skip" {
		grants.Skip = true
		return grants, nil
	}
	filter := renders["vf"]
	if err := CheckBridgeIPs(filter.Source, domain.NativeNICObservation{Target: nic.Target, MAC: nic.MAC}, whitelist); err != nil {
		return BridgeGrants{}, err
	}
	for _, prefix := range whitelist {
		if prefix.Addr().Is4() {
			grants.IPv4 = append(grants.IPv4, prefix)
		} else {
			grants.IPv6 = append(grants.IPv6, prefix)
		}
	}
	return grants, nil
}

// CheckBridgeIPs verifies both assignments and exceptions against effective per-MAC grants.
func CheckBridgeIPs(source string, nic domain.NativeNICObservation, whitelist []netip.Prefix) error {
	v4, v6, err := bridgeBindings(source, nic.Target, nic.MAC)
	if err != nil {
		return err
	}
	covered := func(prefix netip.Prefix) bool {
		grants := v6
		if prefix.Addr().Is4() {
			grants = v4
		}
		return slices.ContainsFunc(grants, func(p netip.Prefix) bool {
			return p.Bits() <= prefix.Bits() && p.Contains(prefix.Addr())
		})
	}
	for _, ip := range nic.VirtFusionIPs {
		addr := ip.Address.Addr()
		if !covered(netip.PrefixFrom(addr, addr.BitLen())) || ip.Delegation.IsValid() && !covered(ip.Delegation) {
			return domain.ErrVirtFusionRulesUnavailable
		}
	}
	for _, prefix := range whitelist {
		if !covered(prefix) {
			return domain.ErrVirtFusionRulesUnavailable
		}
	}
	return nil
}

func bridgeBindings(source, target, macAddress string) ([]netip.Prefix, []netip.Prefix, error) {
	var v4, v6 []netip.Prefix
	for line := range strings.SplitSeq(source, "\n") {
		name, values, found := strings.Cut(line, " { ")
		if !found {
			continue
		}
		var prefixes *[]netip.Prefix
		switch name {
		case "add element bridge vf v4_bind_" + target:
			prefixes = &v4
		case "add element bridge vf v6_bind_" + target:
			prefixes = &v6
		default:
			continue
		}
		for entry := range strings.SplitSeq(strings.TrimSuffix(values, " }"), ", ") {
			mac, value, ok := strings.Cut(entry, " . ")
			if !ok || !strings.EqualFold(mac, macAddress) {
				return nil, nil, domain.ErrVirtFusionNativeFilters
			}
			prefix, err := netip.ParsePrefix(value)
			if err != nil {
				addr, err := netip.ParseAddr(value)
				if err != nil {
					return nil, nil, domain.ErrVirtFusionNativeFilters
				}
				prefix = netip.PrefixFrom(addr, addr.BitLen())
			}
			*prefixes = append(*prefixes, prefix)
		}
	}
	// VF binds fe80::/10 to the MAC even when neither family is assigned.
	if len(v4) == 0 && len(v6) == 0 {
		return nil, nil, domain.ErrVirtFusionNativeFilters
	}

	return v4, v6, nil
}

const maximumFilterDocumentBytes = 512 << 10

// Recognition binds one interface MAC and direct filterref digest to a typed
// policy. Missing entries mean that the complete filter graph must remain on
// the protected compatibility path.
type Recognition struct {
	MAC             string
	FilterRefDigest string
	Policy          domain.NICSecurityPolicy
}

type filterRefXML struct {
	Filter     string               `xml:"filter,attr"`
	Parameters []filterParameterXML `xml:"parameter,omitempty"`
}

type filterParameterXML struct {
	Name  string `xml:"name,attr"`
	Value string `xml:"value,attr"`
}

type artifactDomainXML struct {
	Devices struct {
		Interfaces []struct {
			Type string `xml:"type,attr"`
			MAC  struct {
				Address string `xml:"address,attr"`
			} `xml:"mac"`
			Filters []filterRefXML `xml:"filterref"`
		} `xml:"interface"`
	} `xml:"devices"`
}

// Recognize returns only fully understood NICs. Invalid protected artifacts
// fail the read; well-formed but unknown/custom filter graphs are intentionally
// omitted without partial translation.
func Recognize(set nodeproto.NativeProviderArtifactSet) ([]Recognition, error) {
	if set.Validate() != nil {
		return nil, fmt.Errorf("protected Native Provider artifact set is invalid")
	}
	// A validated set has one domain and unique nwfilter names.
	filters := make(map[string]nodeproto.NativeProviderArtifact)
	var domainArtifact *nodeproto.NativeProviderArtifact
	for index := range set.Artifacts {
		artifact := &set.Artifacts[index]
		switch artifact.Kind {
		case "domain":
			domainArtifact = artifact
		case "nwfilter":
			filters[artifact.Name] = *artifact
		}
	}
	var document artifactDomainXML
	decoder := xml.NewDecoder(strings.NewReader(string(domainArtifact.Data)))
	decoder.Strict = true
	if err := decoder.Decode(&document); err != nil {
		return nil, fmt.Errorf("parse protected Native domain artifact: %w", err)
	}
	result := make([]Recognition, 0, len(document.Devices.Interfaces))
	seenMAC := make(map[string]struct{}, len(document.Devices.Interfaces))
	for _, nic := range document.Devices.Interfaces {
		if nic.Type != "bridge" || len(nic.Filters) == 0 {
			continue
		}
		mac, err := net.ParseMAC(nic.MAC.Address)
		if err != nil || len(mac) != 6 || len(nic.Filters) != 1 {
			continue
		}
		macText := net.HardwareAddr(mac).String()
		if _, duplicate := seenMAC[macText]; duplicate {
			return nil, fmt.Errorf("protected Native domain MAC is duplicated")
		}
		seenMAC[macText] = struct{}{}
		policy, recognized, err := recognizeFilter(nic.Filters[0], filters)
		if err != nil {
			return nil, err
		}
		if !recognized {
			continue
		}
		raw, err := xml.Marshal(nic.Filters[0])
		if err != nil {
			return nil, err
		}
		digest := sha256.Sum256(raw)
		result = append(result, Recognition{MAC: macText,
			FilterRefDigest: "sha256:" + hex.EncodeToString(digest[:]), Policy: policy})
	}
	slices.SortFunc(result, func(left, right Recognition) int { return strings.Compare(left.MAC, right.MAC) })
	return result, nil
}

func recognizeFilter(ref filterRefXML, artifacts map[string]nodeproto.NativeProviderArtifact) (
	domain.NICSecurityPolicy, bool, error) {
	parameters, ok := filterParameters(ref.Parameters)
	if !ok {
		return domain.NICSecurityPolicy{}, false, nil
	}
	root, exists := artifacts[ref.Filter]
	if !exists {
		return domain.NICSecurityPolicy{}, false, nil
	}
	document, err := parseFilterDocument(root)
	if err != nil {
		return domain.NICSecurityPolicy{}, false, nil
	}
	policy := domain.NICSecurityPolicy{Profile: domain.NICSecurityVirtFusionV1}
	switch {
	case dynamicVirtFusionName(root.Name):
		deny, recognized := dynamicDenyRules(document)
		if !recognized || len(root.Dependencies) != 0 {
			return domain.NICSecurityPolicy{}, false, nil
		}
		policy.MACMode, policy.IPv4Mode, policy.IPv6Mode, policy.ARPMode =
			domain.NICSecurityOpen, domain.NICSecurityOpen, domain.NICSecurityOpen, domain.NICSecurityOpen
		policy.Deny = deny
	case root.Name == "vf-clean-v4", root.Name == "vf-clean-v4v6",
		root.Name == "vf-ip-4-filters-v1", root.Name == "vf-ip-6-filters-v1",
		root.Name == "vf-ip-all-filters-v1":
		if !knownGraph(root.Name, artifacts) {
			return domain.NICSecurityPolicy{}, false, nil
		}
		policy.RestrictLayer2 = true
		policy.AllowRARPAnnouncement = true
		policy.MACMode = domain.NICSecurityAssigned
		policy.ARPMode = domain.NICSecurityAssigned
		policy.IPv4Mode, policy.IPv6Mode = domain.NICSecurityAssigned, domain.NICSecurityAssigned
		switch root.Name {
		case "vf-clean-v4", "vf-ip-4-filters-v1":
			policy.IPv6Mode = domain.NICSecurityBlocked
		case "vf-ip-6-filters-v1":
			policy.IPv4Mode, policy.ARPMode = domain.NICSecurityBlocked, domain.NICSecurityBlocked
		}
		policy.AllowIPv4ZeroSourceUDP = policy.IPv4Mode == domain.NICSecurityAssigned
		policy.AllowIPv6LinkLocalUDP = policy.IPv6Mode == domain.NICSecurityAssigned
	default:
		return domain.NICSecurityPolicy{}, false, nil
	}

	policy.IPv4Prefixes, policy.IPv6Prefixes, ok = recognizedPrefixes(root.Name, parameters)
	if !ok {
		return domain.NICSecurityPolicy{}, false, nil
	}
	if policy.IPv4Mode == domain.NICSecurityBlocked && len(policy.IPv4Prefixes) != 0 ||
		policy.IPv6Mode == domain.NICSecurityBlocked && len(policy.IPv6Prefixes) != 0 {
		return domain.NICSecurityPolicy{}, false, nil
	}
	evidence, err := policyEvidence(root.Name, parameters, artifacts)
	if err != nil {
		return domain.NICSecurityPolicy{}, false, err
	}
	policy.EvidenceDigest = evidence
	return policy, true, nil
}

func filterParameters(values []filterParameterXML) (map[string]string, bool) {
	result := make(map[string]string, len(values))
	for _, parameter := range values {
		if parameter.Name != "IP" && parameter.Name != "IP_MASK" &&
			parameter.Name != "IPV6" && parameter.Name != "IPV6_MASK" ||
			parameter.Value == "" || len(parameter.Value) > 128 ||
			strings.ContainsAny(parameter.Value, "\x00\r\n") {
			return nil, false
		}
		if _, duplicate := result[parameter.Name]; duplicate {
			return nil, false
		}
		result[parameter.Name] = parameter.Value
	}
	return result, true
}

func recognizedPrefixes(root string, parameters map[string]string) ([]netip.Prefix, []netip.Prefix, bool) {
	v4, v6 := []netip.Prefix(nil), []netip.Prefix(nil)
	if raw := parameters["IP"]; raw != "" {
		bits := 32
		if root == "vf-ip-4-filters-v1" || root == "vf-ip-all-filters-v1" {
			var err error
			bits, err = strconv.Atoi(parameters["IP_MASK"])
			if err != nil || bits < 1 || bits > 32 {
				return nil, nil, false
			}
		}
		address, err := netip.ParseAddr(raw)
		if err != nil || !address.Is4() {
			return nil, nil, false
		}
		v4 = []netip.Prefix{netip.PrefixFrom(address, bits).Masked()}
	}
	if raw := parameters["IPV6"]; raw != "" {
		bits := 128
		if root == "vf-ip-6-filters-v1" || root == "vf-ip-all-filters-v1" {
			var err error
			bits, err = strconv.Atoi(parameters["IPV6_MASK"])
			if err != nil || bits < 1 || bits > 128 {
				return nil, nil, false
			}
		}
		address, err := netip.ParseAddr(raw)
		if err != nil || !address.Is6() || address.Is4In6() {
			return nil, nil, false
		}
		v6 = []netip.Prefix{netip.PrefixFrom(address, bits).Masked()}
	}
	needV4 := root == "vf-clean-v4" || root == "vf-clean-v4v6" ||
		root == "vf-ip-4-filters-v1" || root == "vf-ip-all-filters-v1"
	needV6 := root == "vf-clean-v4v6" || root == "vf-ip-6-filters-v1" ||
		root == "vf-ip-all-filters-v1"
	if needV4 && len(v4) != 1 || needV6 && len(v6) != 1 {
		return nil, nil, false
	}
	return v4, v6, true
}

func dynamicVirtFusionName(name string) bool {
	if !strings.HasPrefix(name, "vf-server-") || len(name) <= len("vf-server-") {
		return false
	}
	for _, character := range strings.TrimPrefix(name, "vf-server-") {
		if character < '0' || character > '9' {
			return false
		}
	}
	return true
}

func dynamicDenyRules(root filterDocument) ([]domain.NICDenyRule, bool) {
	if root.Chain != "root" || root.Priority != "" || len(root.Refs) != 0 ||
		len(root.Rules) == 0 || len(root.Rules) > 64 {
		return nil, false
	}
	denies := make([]domain.NICDenyRule, 0, len(root.Rules)*2)
	seen := make(map[string]struct{}, len(root.Rules))
	for _, rule := range root.Rules {
		if rule.Action != "drop" || rule.Priority != "500" || len(rule.Protocols) != 1 {
			return nil, false
		}
		protocol := rule.Protocols[0]
		if protocol.Name != "tcp" && protocol.Name != "tcp-ipv6" || len(protocol.Attrs) != 1 {
			return nil, false
		}
		port, err := strconv.ParseUint(protocol.Attrs["dstportstart"], 10, 16)
		if err != nil || port == 0 {
			return nil, false
		}
		family := domain.NICPolicyIPv4
		if protocol.Name == "tcp-ipv6" {
			family = domain.NICPolicyIPv6
		}
		directions := []domain.NICPolicyDirection(nil)
		switch rule.Direction {
		case "in":
			directions = []domain.NICPolicyDirection{domain.NICPolicyIngress}
		case "out":
			directions = []domain.NICPolicyDirection{domain.NICPolicyEgress}
		case "inout":
			directions = []domain.NICPolicyDirection{domain.NICPolicyIngress, domain.NICPolicyEgress}
		default:
			return nil, false
		}
		for _, direction := range directions {
			rule := domain.NICDenyRule{NICRuleMatch: domain.NICRuleMatch{
				Direction: direction, Family: family, Protocol: domain.NICProtocolTCP,
				DestinationPortFrom: uint16(port), DestinationPortTo: uint16(port),
			}}
			key := fmt.Sprintf("%s/%s/%d", direction, family, port)
			if _, duplicate := seen[key]; duplicate {
				return nil, false
			}
			seen[key] = struct{}{}
			denies = append(denies, rule)
		}
	}
	slices.SortFunc(denies, compareDeny)
	return denies, true
}

func compareDeny(left, right domain.NICDenyRule) int {
	leftKey := fmt.Sprintf("%s/%s/%s/%05d", left.Direction, left.Family, left.Protocol,
		left.DestinationPortFrom)
	rightKey := fmt.Sprintf("%s/%s/%s/%05d", right.Direction, right.Family, right.Protocol,
		right.DestinationPortFrom)
	return strings.Compare(leftKey, rightKey)
}

type filterDocument struct {
	Chain     string
	Priority  string
	Refs      []string
	Rules     []filterRule
	Signature string
}

type filterRule struct {
	Action    string
	Direction string
	Priority  string
	Protocols []filterProtocol
}

type filterProtocol struct {
	Name  string
	Attrs map[string]string
}

type xmlNode struct {
	Name     string            `json:"name"`
	Attrs    map[string]string `json:"attrs,omitempty"`
	Children []xmlNode         `json:"children,omitempty"`
	Text     string            `json:"text,omitempty"`
}

func parseFilterDocument(artifact nodeproto.NativeProviderArtifact) (filterDocument, error) {
	if artifact.Kind != "nwfilter" || artifact.Name == "" || len(artifact.Data) == 0 ||
		len(artifact.Data) > maximumFilterDocumentBytes {
		return filterDocument{}, fmt.Errorf("protected nwfilter artifact is invalid")
	}
	root, uuidCount, err := parseXMLTree(artifact.Data)
	if err != nil || root.Name != "filter" || root.Attrs["name"] != artifact.Name || uuidCount != 1 {
		return filterDocument{}, fmt.Errorf("protected nwfilter document is invalid")
	}
	if len(root.Attrs) > 3 {
		return filterDocument{}, fmt.Errorf("protected nwfilter attributes are invalid")
	}
	for name := range root.Attrs {
		if name != "name" && name != "chain" && name != "priority" {
			return filterDocument{}, fmt.Errorf("protected nwfilter attribute is unsupported")
		}
	}
	document := filterDocument{Chain: root.Attrs["chain"],
		Priority: root.Attrs["priority"]}
	for _, child := range root.Children {
		switch child.Name {
		case "filterref":
			if len(child.Attrs) != 1 || child.Attrs["filter"] == "" || len(child.Children) != 0 || child.Text != "" {
				return filterDocument{}, fmt.Errorf("protected nwfilter reference is unsupported")
			}
			document.Refs = append(document.Refs, child.Attrs["filter"])
		case "rule":
			rule, ok := parseFilterRule(child)
			if !ok {
				return filterDocument{}, fmt.Errorf("protected nwfilter rule is unsupported")
			}
			document.Rules = append(document.Rules, rule)
		default:
			return filterDocument{}, fmt.Errorf("protected nwfilter element is unsupported")
		}
	}
	raw, err := json.Marshal(root)
	if err != nil {
		return filterDocument{}, err
	}
	document.Signature = string(raw)
	return document, nil
}

func parseFilterRule(node xmlNode) (filterRule, bool) {
	if node.Text != "" || len(node.Attrs) != 3 || node.Attrs["action"] == "" ||
		node.Attrs["direction"] == "" || node.Attrs["priority"] == "" || len(node.Children) > 1 {
		return filterRule{}, false
	}
	rule := filterRule{Action: node.Attrs["action"], Direction: node.Attrs["direction"],
		Priority: node.Attrs["priority"]}
	for _, child := range node.Children {
		if child.Text != "" || len(child.Children) != 0 {
			return filterRule{}, false
		}
		rule.Protocols = append(rule.Protocols, filterProtocol{Name: child.Name, Attrs: child.Attrs})
	}
	return rule, true
}

func parseXMLTree(raw []byte) (xmlNode, int, error) {
	decoder := xml.NewDecoder(strings.NewReader(string(raw)))
	decoder.Strict = true
	for {
		token, err := decoder.Token()
		if err != nil {
			return xmlNode{}, 0, err
		}
		start, ok := token.(xml.StartElement)
		if !ok {
			if characters, ok := token.(xml.CharData); ok && strings.TrimSpace(string(characters)) == "" {
				continue
			}
			return xmlNode{}, 0, fmt.Errorf("unexpected nwfilter XML token")
		}
		root, uuidCount, err := decodeXMLNode(decoder, start, true)
		if err != nil {
			return xmlNode{}, 0, err
		}
		for {
			token, err := decoder.Token()
			if err == io.EOF {
				return root, uuidCount, nil
			}
			if err != nil {
				return xmlNode{}, 0, err
			}
			if characters, ok := token.(xml.CharData); !ok || strings.TrimSpace(string(characters)) != "" {
				return xmlNode{}, 0, fmt.Errorf("trailing nwfilter XML token")
			}
		}
	}
}

func decodeXMLNode(decoder *xml.Decoder, start xml.StartElement, root bool) (xmlNode, int, error) {
	if start.Name.Space != "" {
		return xmlNode{}, 0, fmt.Errorf("nwfilter XML namespaces are unsupported")
	}
	node := xmlNode{Name: start.Name.Local}
	if len(start.Attr) != 0 {
		node.Attrs = make(map[string]string, len(start.Attr))
	}
	for _, attribute := range start.Attr {
		if attribute.Name.Space != "" || attribute.Value == "" || strings.ContainsAny(attribute.Value, "\x00\r\n") {
			return xmlNode{}, 0, fmt.Errorf("nwfilter XML attribute is invalid")
		}
		if _, duplicate := node.Attrs[attribute.Name.Local]; duplicate {
			return xmlNode{}, 0, fmt.Errorf("nwfilter XML attribute is duplicated")
		}
		node.Attrs[attribute.Name.Local] = attribute.Value
	}
	uuidCount := 0
	for {
		token, err := decoder.Token()
		if err != nil {
			return xmlNode{}, 0, err
		}
		switch typed := token.(type) {
		case xml.StartElement:
			child, nestedUUIDs, err := decodeXMLNode(decoder, typed, false)
			if err != nil {
				return xmlNode{}, 0, err
			}
			if root && child.Name == "uuid" {
				if !validUUIDText(child.Text) || len(child.Attrs) != 0 || len(child.Children) != 0 {
					return xmlNode{}, 0, fmt.Errorf("nwfilter UUID is invalid")
				}
				uuidCount++
				continue
			}
			uuidCount += nestedUUIDs
			node.Children = append(node.Children, child)
		case xml.CharData:
			text := strings.TrimSpace(string(typed))
			if text != "" {
				if node.Text != "" {
					return xmlNode{}, 0, fmt.Errorf("nwfilter XML text is fragmented")
				}
				node.Text = text
			}
		case xml.EndElement:
			if typed.Name != start.Name {
				return xmlNode{}, 0, fmt.Errorf("nwfilter XML nesting is invalid")
			}
			return node, uuidCount, nil
		case xml.Comment, xml.Directive, xml.ProcInst:
			return xmlNode{}, 0, fmt.Errorf("nwfilter XML extension is unsupported")
		}
	}
}

func validUUIDText(value string) bool {
	if len(value) != 36 {
		return false
	}
	for index, character := range value {
		if index == 8 || index == 13 || index == 18 || index == 23 {
			if character != '-' {
				return false
			}
			continue
		}
		if !((character >= '0' && character <= '9') || (character >= 'a' && character <= 'f')) {
			return false
		}
	}
	return true
}

func knownGraph(root string, artifacts map[string]nodeproto.NativeProviderArtifact) bool {
	expected := knownFilterDocuments()
	seen := make(map[string]struct{})
	var visit func(string) bool
	visit = func(name string) bool {
		if _, complete := seen[name]; complete {
			return true
		}
		artifact, exists := artifacts[name]
		expectedDocument, known := expected[name]
		if !exists || !known {
			return false
		}
		document, err := parseFilterDocument(artifact)
		dependencies := slices.Clone(document.Refs)
		slices.Sort(dependencies)
		if err != nil || document.Signature != expectedDocument.Signature ||
			!slices.Equal(dependencies, artifact.Dependencies) {
			return false
		}
		seen[name] = struct{}{}
		for _, dependency := range document.Refs {
			if !visit(dependency) {
				return false
			}
		}
		return true
	}
	return visit(root)
}

func policyEvidence(root string, parameters map[string]string,
	artifacts map[string]nodeproto.NativeProviderArtifact) (string, error) {
	type graphFact struct {
		Name   string `json:"name"`
		Digest string `json:"digest"`
	}
	facts := make([]graphFact, 0, len(artifacts))
	seen := make(map[string]struct{})
	queue := []string{root}
	for len(queue) != 0 {
		name := queue[0]
		queue = queue[1:]
		if _, exists := seen[name]; exists {
			continue
		}
		artifact, exists := artifacts[name]
		if !exists {
			return "", fmt.Errorf("recognized nwfilter dependency is absent")
		}
		seen[name] = struct{}{}
		facts = append(facts, graphFact{Name: name, Digest: artifact.Digest})
		queue = append(queue, artifact.Dependencies...)
	}
	slices.SortFunc(facts, func(left, right graphFact) int { return strings.Compare(left.Name, right.Name) })
	raw, err := json.Marshal(struct {
		Version    uint32            `json:"version"`
		Root       string            `json:"root"`
		Parameters map[string]string `json:"parameters"`
		Graph      []graphFact       `json:"graph"`
	}{1, root, parameters, facts})
	if err != nil {
		return "", err
	}
	digest := sha256.Sum256(raw)
	return "sha256:" + hex.EncodeToString(digest[:]), nil
}

func knownFilterDocuments() map[string]filterDocument {
	definitions := map[string]string{
		"vf-clean-v4":                     `<filter name="vf-clean-v4" chain="root"><uuid>00000000-0000-0000-0000-000000000000</uuid><filterref filter="no-mac-spoofing"/><filterref filter="no-ip-spoofing"/><rule action="accept" direction="out" priority="-650"><mac protocolid="ipv4"/></rule><filterref filter="allow-incoming-ipv4"/><filterref filter="no-arp-spoofing"/><rule action="accept" direction="inout" priority="-500"><mac protocolid="arp"/></rule><filterref filter="no-other-l2-traffic"/><filterref filter="qemu-announce-self"/></filter>`,
		"vf-clean-v4v6":                   `<filter name="vf-clean-v4v6" chain="root"><uuid>00000000-0000-0000-0000-000000000000</uuid><filterref filter="no-mac-spoofing"/><filterref filter="no-ip-spoofing"/><filterref filter="no-ipv6-spoofing"/><rule action="accept" direction="out" priority="-650"><mac protocolid="ipv4"/></rule><rule action="accept" direction="out" priority="-750"><mac protocolid="ipv6"/></rule><filterref filter="allow-incoming-ipv4"/><filterref filter="allow-incoming-ipv6"/><filterref filter="no-arp-spoofing"/><rule action="accept" direction="inout" priority="-500"><mac protocolid="arp"/></rule><filterref filter="no-other-l2-traffic"/><filterref filter="qemu-announce-self"/></filter>`,
		"vf-ip-4-filters-v1":              `<filter name="vf-ip-4-filters-v1" chain="root"><uuid>00000000-0000-0000-0000-000000000000</uuid><filterref filter="no-mac-spoofing"/><filterref filter="vf-no-ipv4-spoofing-mask-v1"/><filterref filter="vf-no-ipv6-v1"/><rule action="accept" direction="out" priority="-650"><mac protocolid="ipv4"/></rule><filterref filter="allow-incoming-ipv4"/><filterref filter="vf-no-arp-ipv4-spoofing-mask-v1"/><rule action="accept" direction="inout" priority="-500"><mac protocolid="arp"/></rule><filterref filter="allow-dhcp"/><filterref filter="no-other-l2-traffic"/><filterref filter="qemu-announce-self"/></filter>`,
		"vf-ip-6-filters-v1":              `<filter name="vf-ip-6-filters-v1" chain="root"><uuid>00000000-0000-0000-0000-000000000000</uuid><filterref filter="no-mac-spoofing"/><filterref filter="vf-no-ipv4-v1"/><filterref filter="vf-no-ipv6-spoofing-mask-v1"/><rule action="accept" direction="out" priority="-550"><mac protocolid="ipv6"/></rule><filterref filter="allow-incoming-ipv6"/><filterref filter="no-other-l2-traffic"/><filterref filter="qemu-announce-self"/></filter>`,
		"vf-ip-all-filters-v1":            `<filter name="vf-ip-all-filters-v1" chain="root"><uuid>00000000-0000-0000-0000-000000000000</uuid><filterref filter="no-mac-spoofing"/><filterref filter="vf-no-ipv4-spoofing-mask-v1"/><filterref filter="vf-no-ipv6-spoofing-mask-v1"/><rule action="accept" direction="out" priority="-650"><mac protocolid="ipv4"/></rule><rule action="accept" direction="out" priority="-550"><mac protocolid="ipv6"/></rule><filterref filter="allow-incoming-ipv4"/><filterref filter="allow-incoming-ipv6"/><filterref filter="vf-no-arp-ipv4-spoofing-mask-v1"/><rule action="accept" direction="inout" priority="-500"><mac protocolid="arp"/></rule><filterref filter="allow-dhcp"/><filterref filter="no-other-l2-traffic"/><filterref filter="qemu-announce-self"/></filter>`,
		"no-mac-spoofing":                 `<filter name="no-mac-spoofing" chain="mac" priority="-800"><uuid>00000000-0000-0000-0000-000000000000</uuid><rule action="return" direction="out" priority="500"><mac srcmacaddr="$MAC"/></rule><rule action="drop" direction="out" priority="500"><mac/></rule></filter>`,
		"no-ip-spoofing":                  `<filter name="no-ip-spoofing" chain="ipv4-ip" priority="-710"><uuid>00000000-0000-0000-0000-000000000000</uuid><rule action="return" direction="out" priority="100"><ip srcipaddr="0.0.0.0" protocol="udp"/></rule><rule action="return" direction="out" priority="500"><ip srcipaddr="$IP"/></rule><rule action="drop" direction="out" priority="1000"/></filter>`,
		"no-ipv6-spoofing":                `<filter name="no-ipv6-spoofing" chain="ipv6-ip" priority="-610"><uuid>00000000-0000-0000-0000-000000000000</uuid><rule action="return" direction="out" priority="100"><ipv6 srcipaddr="fe80::" srcipmask="10" protocol="udp"/></rule><rule action="return" direction="out" priority="500"><ipv6 srcipaddr="$IPV6"/></rule><rule action="drop" direction="out" priority="1000"/></filter>`,
		"allow-incoming-ipv4":             `<filter name="allow-incoming-ipv4" chain="ipv4" priority="-700"><uuid>00000000-0000-0000-0000-000000000000</uuid><rule action="accept" direction="in" priority="500"/></filter>`,
		"allow-incoming-ipv6":             `<filter name="allow-incoming-ipv6" chain="ipv6" priority="-600"><uuid>00000000-0000-0000-0000-000000000000</uuid><rule action="accept" direction="in" priority="500"/></filter>`,
		"no-arp-spoofing":                 `<filter name="no-arp-spoofing" chain="root"><uuid>00000000-0000-0000-0000-000000000000</uuid><filterref filter="no-arp-mac-spoofing"/><filterref filter="no-arp-ip-spoofing"/></filter>`,
		"no-arp-mac-spoofing":             `<filter name="no-arp-mac-spoofing" chain="arp-mac" priority="-520"><uuid>00000000-0000-0000-0000-000000000000</uuid><rule action="return" direction="out" priority="350"><arp arpsrcmacaddr="$MAC"/></rule><rule action="drop" direction="out" priority="1000"/></filter>`,
		"no-arp-ip-spoofing":              `<filter name="no-arp-ip-spoofing" chain="arp-ip" priority="-510"><uuid>00000000-0000-0000-0000-000000000000</uuid><rule action="return" direction="out" priority="400"><arp arpsrcipaddr="$IP"/></rule><rule action="drop" direction="out" priority="1000"/></filter>`,
		"vf-no-arp-ipv4-spoofing-mask-v1": `<filter name="vf-no-arp-ipv4-spoofing-mask-v1" chain="arp-ip" priority="-510"><uuid>00000000-0000-0000-0000-000000000000</uuid><rule action="return" direction="out" priority="400"><arp arpsrcipaddr="$IP" arpsrcipmask="$IP_MASK"/></rule><rule action="drop" direction="out" priority="1000"/></filter>`,
		"vf-no-ipv4-spoofing-mask-v1":     `<filter name="vf-no-ipv4-spoofing-mask-v1" chain="ipv4-ip" priority="-710"><uuid>00000000-0000-0000-0000-000000000000</uuid><rule action="return" direction="out" priority="100"><ip srcipaddr="0.0.0.0" protocol="udp"/></rule><rule action="return" direction="out" priority="500"><ip srcipaddr="$IP" srcipmask="$IP_MASK"/></rule><rule action="drop" direction="out" priority="1000"/></filter>`,
		"vf-no-ipv4-v1":                   `<filter name="vf-no-ipv4-v1" chain="ipv4-ip" priority="-710"><uuid>00000000-0000-0000-0000-000000000000</uuid><rule action="drop" direction="out" priority="1000"/><rule action="drop" direction="in" priority="1000"/></filter>`,
		"vf-no-ipv6-spoofing-mask-v1":     `<filter name="vf-no-ipv6-spoofing-mask-v1" chain="ipv6-ip" priority="-610"><uuid>00000000-0000-0000-0000-000000000000</uuid><rule action="return" direction="out" priority="100"><ipv6 srcipaddr="fe80::" srcipmask="10" protocol="udp"/></rule><rule action="return" direction="out" priority="500"><ipv6 srcipaddr="$IPV6" srcipmask="$IPV6_MASK"/></rule><rule action="drop" direction="out" priority="1000"/></filter>`,
		"vf-no-ipv6-v1":                   `<filter name="vf-no-ipv6-v1" chain="ipv6-ip" priority="-610"><uuid>00000000-0000-0000-0000-000000000000</uuid><rule action="drop" direction="out" priority="1000"/><rule action="drop" direction="in" priority="1000"/></filter>`,
		"allow-dhcp":                      `<filter name="allow-dhcp" chain="ipv4" priority="-700"><uuid>00000000-0000-0000-0000-000000000000</uuid><rule action="accept" direction="out" priority="100"><ip srcipaddr="0.0.0.0" dstipaddr="255.255.255.255" protocol="udp" srcportstart="68" dstportstart="67"/></rule><rule action="accept" direction="in" priority="100"><ip protocol="udp" srcportstart="67" dstportstart="68"/></rule></filter>`,
		"no-other-l2-traffic":             `<filter name="no-other-l2-traffic" chain="root"><uuid>00000000-0000-0000-0000-000000000000</uuid><rule action="drop" direction="inout" priority="1000"/></filter>`,
		"qemu-announce-self":              `<filter name="qemu-announce-self" chain="root"><uuid>00000000-0000-0000-0000-000000000000</uuid><rule action="accept" direction="out" priority="500"><mac protocolid="0x835"/></rule><filterref filter="qemu-announce-self-rarp"/><filterref filter="no-other-rarp-traffic"/></filter>`,
		"qemu-announce-self-rarp":         `<filter name="qemu-announce-self-rarp" chain="rarp" priority="-400"><uuid>00000000-0000-0000-0000-000000000000</uuid><rule action="accept" direction="out" priority="500"><rarp srcmacaddr="$MAC" dstmacaddr="ff:ff:ff:ff:ff:ff" opcode="Request_Reverse" arpsrcmacaddr="$MAC" arpdstmacaddr="$MAC" arpsrcipaddr="0.0.0.0" arpdstipaddr="0.0.0.0"/></rule><rule action="accept" direction="in" priority="500"><rarp dstmacaddr="ff:ff:ff:ff:ff:ff" opcode="Request_Reverse" arpsrcmacaddr="$MAC" arpdstmacaddr="$MAC" arpsrcipaddr="0.0.0.0" arpdstipaddr="0.0.0.0"/></rule></filter>`,
		"no-other-rarp-traffic":           `<filter name="no-other-rarp-traffic" chain="rarp" priority="-400"><uuid>00000000-0000-0000-0000-000000000000</uuid><rule action="drop" direction="inout" priority="1000"/></filter>`,
	}
	result := make(map[string]filterDocument, len(definitions))
	for name, raw := range definitions {
		artifact := nodeproto.NativeProviderArtifact{Kind: "nwfilter", Name: name, Data: []byte(raw)}
		parsed, err := parseFilterDocument(artifact)
		if err != nil {
			panic("invalid built-in VirtFusion filter definition: " + name + ": " + err.Error())
		}
		result[name] = parsed
	}
	return result
}
