package domain

import (
	"encoding/json/v2"
	"fmt"
	"net/netip"
	"regexp"
	"slices"
	"strings"
)

var interfaceConfigName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.:-]{0,14}$`)

// InterfaceConfiguration is the editable portion of an existing ifupdown
// stanza. Unrepresented options remain owned by the original configuration.
type InterfaceConfiguration struct {
	Name       string   `json:"name"`
	Kind       string   `json:"kind"`
	Autostart  bool     `json:"autostart"`
	IPv4Method string   `json:"ipv4_method"`
	IPv6Method string   `json:"ipv6_method"`
	Addresses  []string `json:"addresses"`
	Gateway4   string   `json:"gateway4,omitempty"`
	Gateway6   string   `json:"gateway6,omitempty"`
	MTU        uint32   `json:"mtu,omitzero"`
	Members    []string `json:"members"`
	VLANAware  bool     `json:"vlan_aware"`
	BondMode   string   `json:"bond_mode,omitempty"`
	VLANParent string   `json:"vlan_parent,omitempty"`
	VLANID     uint16   `json:"vlan_id,omitzero"`
}

// Validate rejects commands, invalid addresses and mixed interface shapes.
func (spec InterfaceConfiguration) Validate() error {
	if spec.Name == "lo" || !interfaceConfigName.MatchString(spec.Name) ||
		!slices.Contains([]string{"eth", "bridge", "bond", "vlan"}, spec.Kind) ||
		!slices.Contains([]string{"manual", "static", "dhcp"}, spec.IPv4Method) ||
		!slices.Contains([]string{"manual", "static", "auto", "dhcp"}, spec.IPv6Method) ||
		len(spec.Addresses) > 64 || len(spec.Members) > 128 || spec.MTU != 0 && (spec.MTU < 576 || spec.MTU > 65535) {
		return fmt.Errorf("interface configuration is invalid")
	}
	seen := make(map[string]bool)
	for _, raw := range spec.Addresses {
		prefix, err := netip.ParsePrefix(raw)
		if err != nil || prefix.String() != raw || !prefix.Addr().IsGlobalUnicast() || seen[raw] {
			return fmt.Errorf("interface address is invalid")
		}
		if prefix.Addr().Is4() && spec.IPv4Method != "static" || prefix.Addr().Is6() && spec.IPv6Method != "static" {
			return fmt.Errorf("static addresses require static configuration")
		}
		seen[raw] = true
	}
	for _, family := range []struct {
		gateway, method string
		ipv4            bool
	}{{spec.Gateway4, spec.IPv4Method, true}, {spec.Gateway6, spec.IPv6Method, false}} {
		if family.gateway == "" {
			continue
		}
		ip, err := netip.ParseAddr(family.gateway)
		if err != nil || ip.Is4() != family.ipv4 || ip.IsUnspecified() || ip.IsMulticast() || ip.IsLoopback() || family.method != "static" {
			return fmt.Errorf("interface gateway is invalid")
		}
	}
	clear(seen)
	for _, member := range spec.Members {
		if !interfaceConfigName.MatchString(member) || member == spec.Name || seen[member] {
			return fmt.Errorf("interface member is invalid")
		}
		seen[member] = true
	}
	if spec.Kind != "bridge" && spec.VLANAware || spec.Kind != "bridge" && spec.Kind != "bond" && len(spec.Members) != 0 {
		return fmt.Errorf("interface contains bridge or bond options")
	}
	if spec.Kind == "bond" {
		if !slices.Contains([]string{"balance-rr", "active-backup", "balance-xor", "broadcast", "802.3ad", "balance-tlb", "balance-alb"}, spec.BondMode) {
			return fmt.Errorf("bond mode is invalid")
		}
	} else if spec.BondMode != "" {
		return fmt.Errorf("interface contains bond options")
	}
	if spec.Kind == "vlan" {
		if !interfaceConfigName.MatchString(spec.VLANParent) || spec.VLANParent == spec.Name || spec.VLANID == 0 || spec.VLANID > 4094 {
			return fmt.Errorf("VLAN configuration is invalid")
		}
	} else if spec.VLANParent != "" || spec.VLANID != 0 {
		return fmt.Errorf("interface contains VLAN options")
	}
	return nil
}

// NetworkConfiguration is a snapshot of the actual persistent Host settings.
type NetworkConfiguration struct {
	Revision   string                   `json:"revision"`
	Interfaces []InterfaceConfiguration `json:"interfaces"`
	CanApply   bool                     `json:"can_apply"`
	Problem    string                   `json:"problem,omitempty"`
}

// Validate checks a bounded observation without conflating unsupported
// configuration sources with an empty editable configuration.
func (configuration NetworkConfiguration) Validate() error {
	if raw, err := json.Marshal(configuration); err != nil || len(raw) > 512<<10 {
		return fmt.Errorf("network configuration exceeds the 512 KiB snapshot limit")
	}
	if configuration.Revision == "" {
		if configuration.CanApply || len(configuration.Interfaces) != 0 || configuration.Problem == "" {
			return fmt.Errorf("network configuration is unavailable")
		}
		return nil
	}
	if len(configuration.Revision) != 71 || !strings.HasPrefix(configuration.Revision, "sha256:") || len(configuration.Interfaces) > 1024 {
		return fmt.Errorf("network configuration snapshot is invalid")
	}
	seen := make(map[string]bool)
	for _, spec := range configuration.Interfaces {
		if spec.Validate() != nil || seen[spec.Name] {
			return fmt.Errorf("network configuration interface is invalid")
		}
		seen[spec.Name] = true
	}
	return nil
}

// InterfaceConfigurationEqual compares the editable value, not its source file.
func InterfaceConfigurationEqual(a, b InterfaceConfiguration) bool {
	a4, a6 := interfaceAddresses(a.Addresses)
	b4, b6 := interfaceAddresses(b.Addresses)
	return a.Name == b.Name && a.Kind == b.Kind && a.Autostart == b.Autostart &&
		a.IPv4Method == b.IPv4Method && a.IPv6Method == b.IPv6Method &&
		slices.Equal(a4, b4) && slices.Equal(a6, b6) && a.Gateway4 == b.Gateway4 && a.Gateway6 == b.Gateway6 &&
		a.MTU == b.MTU && slices.Equal(a.Members, b.Members) && a.VLANAware == b.VLANAware &&
		a.BondMode == b.BondMode && a.VLANParent == b.VLANParent && a.VLANID == b.VLANID
}

// ifupdown stores address families in separate stanzas. Order within each
// family is retained because it can determine the primary source address.
func interfaceAddresses(addresses []string) (ipv4, ipv6 []string) {
	for _, address := range addresses {
		if strings.Contains(address, ":") {
			ipv6 = append(ipv6, address)
		} else {
			ipv4 = append(ipv4, address)
		}
	}
	return ipv4, ipv6
}

// InterfaceChange stages an edit or a deletion without changing the Host.
type InterfaceChange struct {
	Name string                  `json:"name"`
	Spec *InterfaceConfiguration `json:"spec,omitzero"`
}

// NetworkConfigurationChange applies one complete draft against its base file
// revision, with one reload and one connectivity confirmation.
type NetworkConfigurationChange struct {
	BaseRevision string            `json:"base_revision"`
	Changes      []InterfaceChange `json:"changes"`
}

// Matches checks each edited interface against the applied observation.
func (change NetworkConfigurationChange) Matches(configuration NetworkConfiguration) bool {
	for _, edit := range change.Changes {
		index := slices.IndexFunc(configuration.Interfaces, func(spec InterfaceConfiguration) bool { return spec.Name == edit.Name })
		if edit.Spec == nil {
			if index >= 0 {
				return false
			}
		} else if index < 0 || !InterfaceConfigurationEqual(*edit.Spec, configuration.Interfaces[index]) {
			return false
		}
	}
	return true
}

// Validate bounds the typed draft independently of any command executor.
func (change NetworkConfigurationChange) Validate() error {
	if raw, err := json.Marshal(change); err != nil || len(raw) > 32<<10 {
		return fmt.Errorf("network configuration exceeds the 32 KiB draft limit")
	}
	if !strings.HasPrefix(change.BaseRevision, "sha256:") || len(change.BaseRevision) != 71 || len(change.Changes) == 0 || len(change.Changes) > 128 {
		return fmt.Errorf("network configuration revision or change count is invalid")
	}
	seen := make(map[string]bool)
	for _, item := range change.Changes {
		if !interfaceConfigName.MatchString(item.Name) || seen[item.Name] || item.Spec != nil && (item.Spec.Name != item.Name || item.Spec.Validate() != nil) {
			return fmt.Errorf("network configuration change is invalid")
		}
		seen[item.Name] = true
	}
	return nil
}
