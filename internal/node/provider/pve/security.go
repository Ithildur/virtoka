package pve

import (
	"context"
	"fmt"
	"maps"
	"net/netip"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/node/provider"
	"github.com/Ithildur/virtoka/internal/nodeproto"
)

var managedIPSetPattern = regexp.MustCompile(`^ipfilter-net([0-7])$`)

type pveFirewallOptions struct {
	Enable    pveBool `json:"enable"`
	MACFilter pveBool `json:"macfilter"`
	IPFilter  pveBool `json:"ipfilter"`
	PolicyIn  string  `json:"policy_in"`
	PolicyOut string  `json:"policy_out"`
}

type pveIPSet struct {
	Name string `json:"name"`
}

type pveIPSetEntry struct {
	CIDR    string  `json:"cidr"`
	NoMatch pveBool `json:"nomatch"`
}

func (driver *Driver) hasIsolationAPI(ctx context.Context, kind domain.PVEGuestType) bool {
	base := "/nodes/" + driver.nodeName + "/" + string(kind) + "/100/firewall"
	sets := base + "/ipset"
	entries := sets + "/ipfilter-net0"
	return driver.schemaAvailable(ctx, "get", "/cluster/firewall/options") &&
		driver.schemaAvailable(ctx, "get", base+"/options") &&
		driver.schemaAvailable(ctx, "set", base+"/options") &&
		driver.schemaAvailable(ctx, "get", sets) && driver.schemaAvailable(ctx, "create", sets) &&
		driver.schemaAvailable(ctx, "get", entries) && driver.schemaAvailable(ctx, "create", entries) &&
		driver.schemaAvailable(ctx, "delete", entries)
}

func (driver *Driver) requireIsolation(ctx context.Context, kind domain.PVEGuestType) error {
	if !driver.hasIsolationAPI(ctx, kind) {
		return provider.ErrCapabilityMissing
	}
	enabled, err := driver.clusterFirewallEnabled(ctx)
	if err != nil {
		return fmt.Errorf("%w: read Datacenter firewall: %v", provider.ErrProviderUnavailable, err)
	}
	if !enabled {
		return provider.ErrCapabilityMissing
	}
	return nil
}

func (driver *Driver) clusterFirewallEnabled(ctx context.Context) (bool, error) {
	raw, err := driver.get(ctx, "/cluster/firewall/options")
	if err != nil {
		return false, err
	}
	var options pveFirewallOptions
	if decodeData(raw, &options) != nil {
		return false, fmt.Errorf("PVE cluster firewall options response is invalid")
	}
	return bool(options.Enable), nil
}

func pveIsolationDesired(nics []nodeproto.PVEProvisionNIC) (map[string][]string, error) {
	if len(nics) > 8 {
		return nil, provider.ErrInvalidTarget
	}
	desired := make(map[string][]string, len(nics))
	for _, nic := range nics {
		if nic.DeviceIndex >= 8 || !nic.Firewall {
			return nil, provider.ErrInvalidTarget
		}
		name := "ipfilter-net" + strconv.Itoa(int(nic.DeviceIndex))
		if _, exists := desired[name]; exists {
			return nil, provider.ErrInvalidTarget
		}
		assigned := make([]netip.Addr, 0, len(nic.AdditionalIPv4)+2)
		addresses := make([]*nodeproto.PVEIPConfig, 0, len(nic.AdditionalIPv4)+2)
		addresses = append(addresses, nic.IPv4)
		for index := range nic.AdditionalIPv4 {
			addresses = append(addresses, &nic.AdditionalIPv4[index])
		}
		addresses = append(addresses, nic.IPv6)
		for _, value := range addresses {
			if value == nil {
				continue
			}
			address, err := netip.ParseAddr(value.Address)
			if err != nil || address.String() != value.Address || address.IsUnspecified() ||
				address.IsLoopback() || address.IsMulticast() {
				return nil, provider.ErrInvalidTarget
			}
			assigned = append(assigned, address.Unmap())
		}
		desired[name] = pveAddressPrefixes(assigned)
		slices.Sort(desired[name])
	}
	return desired, nil
}

func pveAddressPrefixes(addresses []netip.Addr) []string {
	slices.SortFunc(addresses, func(left, right netip.Addr) int {
		return left.Compare(right)
	})
	addresses = slices.Compact(addresses)
	prefixes := make([]netip.Prefix, 0, len(addresses))
	for _, address := range addresses {
		prefix := netip.PrefixFrom(address, address.BitLen())
		for len(prefixes) != 0 {
			last := prefixes[len(prefixes)-1]
			if last.Bits() != prefix.Bits() || prefix.Bits() == 0 {
				break
			}
			parent := netip.PrefixFrom(prefix.Addr(), prefix.Bits()-1).Masked()
			if netip.PrefixFrom(last.Addr(), last.Bits()-1).Masked() != parent {
				break
			}
			prefixes = prefixes[:len(prefixes)-1]
			prefix = parent
		}
		prefixes = append(prefixes, prefix)
	}
	result := make([]string, len(prefixes))
	for index, prefix := range prefixes {
		result[index] = prefix.String()
	}
	return result
}

func (driver *Driver) ensurePVEIsolation(ctx context.Context, base string,
	nics []nodeproto.PVEProvisionNIC) error {
	return driver.syncIsolation(ctx, base, nics, "")
}

// An empty scope replaces all managed sets on a newly provisioned Guest.
// A device change owns only its ipfilter-netN, including when removing it.
func (driver *Driver) syncIsolation(ctx context.Context, base string, nics []nodeproto.PVEProvisionNIC, scope string) error {
	desired, err := pveIsolationDesired(nics)
	if err != nil {
		return err
	}
	if len(nics) != 0 {
		if err := driver.ensurePVEFirewallBaseline(ctx, base); err != nil {
			return err
		}
	}
	sets, err := driver.pveIPSets(ctx, base)
	if err != nil {
		return err
	}
	for _, name := range slices.Sorted(maps.Keys(desired)) {
		if _, exists := sets[name]; exists {
			matches, err := driver.ipSetMatches(ctx, base, name, desired[name])
			if err != nil {
				return err
			}
			if matches {
				continue
			}
			// pvesh splits paths at '/', including the prefix length of a CIDR.
			// Rebuild only the changed reserved set on the stopped Guest.
			if err := driver.deletePVEIPSet(ctx, base, name); err != nil {
				return err
			}
		}
		if _, err := driver.run(ctx, []string{"create", base + "/firewall/ipset", "--name", name, "--output-format", "json"}, nil); err != nil {
			return err
		}
		for _, cidr := range desired[name] {
			if _, err := driver.run(ctx, []string{"create", base + "/firewall/ipset/" + name,
				"--cidr", cidr, "--output-format", "json"}, nil); err != nil {
				return err
			}
		}
	}
	for _, name := range slices.Sorted(maps.Keys(sets)) {
		if !managedIPSetPattern.MatchString(name) || scope != "" && name != scope {
			continue
		}
		if _, wanted := desired[name]; !wanted {
			if err := driver.deletePVEIPSet(ctx, base, name); err != nil {
				return err
			}
		}
	}
	matches, err := driver.isolationMatches(ctx, base, desired, scope)
	if err != nil {
		return err
	}
	if !matches {
		return fmt.Errorf("PVE anti-spoofing readback differs from desired state")
	}
	return nil
}

func (driver *Driver) ensurePVEFirewallBaseline(ctx context.Context, base string) error {
	enabled, err := driver.clusterFirewallEnabled(ctx)
	if err != nil {
		return err
	}
	if !enabled {
		return provider.ErrCapabilityMissing
	}
	options, err := driver.pveFirewallOptions(ctx, base)
	if err != nil {
		return err
	}
	if !bool(options.Enable) || !bool(options.MACFilter) || !bool(options.IPFilter) ||
		options.PolicyIn != "ACCEPT" || options.PolicyOut != "ACCEPT" {
		if _, err := driver.run(ctx, []string{
			"set", base + "/firewall/options",
			"--enable", "1", "--macfilter", "1", "--ipfilter", "1",
			"--policy_in", "ACCEPT", "--policy_out", "ACCEPT",
			"--output-format", "json",
		}, nil); err != nil {
			return err
		}
	}
	return nil
}

func (driver *Driver) ensurePVEIsolationChange(ctx context.Context, base string, request nodeproto.ServerNICChangeRequest) error {
	if request.After == nil {
		return driver.syncIsolation(ctx, base, nil, "ipfilter-net"+strconv.Itoa(int(request.Before.DeviceIndex)))
	}
	return driver.syncIsolation(ctx, base, []nodeproto.PVEProvisionNIC{*request.After}, "ipfilter-net"+strconv.Itoa(int(request.After.DeviceIndex)))
}

func (driver *Driver) deletePVEIPSet(ctx context.Context, base, name string) error {
	_, err := driver.run(ctx, []string{
		"delete", base + "/firewall/ipset/" + name, "--force", "1", "--output-format", "json",
	}, nil)
	return err
}

func (driver *Driver) pveIsolationMatches(ctx context.Context, base string,
	nics []nodeproto.PVEProvisionNIC) (bool, error) {
	desired, err := pveIsolationDesired(nics)
	if err != nil {
		return false, err
	}
	return driver.isolationMatches(ctx, base, desired, "")
}

func (driver *Driver) isolationMatches(ctx context.Context, base string, desired map[string][]string, scope string) (bool, error) {
	if scope != "" && len(desired) == 0 {
		sets, err := driver.pveIPSets(ctx, base)
		_, present := sets[scope]
		return !present, err
	}
	enabled, err := driver.clusterFirewallEnabled(ctx)
	if err != nil || !enabled {
		return false, err
	}
	options, err := driver.pveFirewallOptions(ctx, base)
	if err != nil {
		return false, err
	}
	if !bool(options.Enable) || !bool(options.MACFilter) || !bool(options.IPFilter) ||
		options.PolicyIn != "ACCEPT" || options.PolicyOut != "ACCEPT" {
		return false, nil
	}
	sets, err := driver.pveIPSets(ctx, base)
	if err != nil {
		return false, err
	}
	for name := range sets {
		if managedIPSetPattern.MatchString(name) && (scope == "" || name == scope) {
			if _, exists := desired[name]; !exists {
				return false, nil
			}
		}
	}
	for _, name := range slices.Sorted(maps.Keys(desired)) {
		wanted := desired[name]
		if _, exists := sets[name]; !exists {
			return false, nil
		}
		if matches, err := driver.ipSetMatches(ctx, base, name, wanted); err != nil || !matches {
			return false, err
		}
	}
	return true, nil
}

func (driver *Driver) pveFirewallOptions(ctx context.Context, base string) (pveFirewallOptions, error) {
	raw, err := driver.get(ctx, base+"/firewall/options")
	if err != nil {
		return pveFirewallOptions{}, err
	}
	var options pveFirewallOptions
	if decodeData(raw, &options) != nil ||
		(options.PolicyIn != "" && options.PolicyIn != "ACCEPT" && options.PolicyIn != "DROP" && options.PolicyIn != "REJECT") ||
		(options.PolicyOut != "" && options.PolicyOut != "ACCEPT" && options.PolicyOut != "DROP" && options.PolicyOut != "REJECT") {
		return pveFirewallOptions{}, fmt.Errorf("PVE guest firewall options response is invalid")
	}
	return options, nil
}

func (driver *Driver) pveIPSets(ctx context.Context, base string) (map[string]struct{}, error) {
	raw, err := driver.get(ctx, base+"/firewall/ipset")
	if err != nil {
		return nil, err
	}
	var response []pveIPSet
	if decodeData(raw, &response) != nil || len(response) > 256 {
		return nil, fmt.Errorf("PVE guest IP set response is invalid")
	}
	sets := make(map[string]struct{}, len(response))
	for _, set := range response {
		if set.Name == "" || len(set.Name) > 64 || strings.ContainsAny(set.Name, "\x00\r\n/") {
			return nil, fmt.Errorf("PVE guest IP set identity is invalid")
		}
		if _, exists := sets[set.Name]; exists {
			return nil, fmt.Errorf("PVE guest IP set identity is duplicated")
		}
		sets[set.Name] = struct{}{}
	}
	return sets, nil
}

func (driver *Driver) ipSetMatches(ctx context.Context, base, name string, wanted []string) (bool, error) {
	raw, err := driver.get(ctx, base+"/firewall/ipset/"+name)
	if err != nil {
		return false, err
	}
	var entries []pveIPSetEntry
	if decodeData(raw, &entries) != nil || entries == nil || len(entries) > 1024 {
		return false, fmt.Errorf("PVE guest IP set entries response is invalid")
	}
	actual := make([]string, 0, len(entries))
	for _, entry := range entries {
		if entry.CIDR == "" || len(entry.CIDR) > 128 || strings.ContainsAny(entry.CIDR, "\x00\r\n") {
			return false, fmt.Errorf("PVE guest IP set entry is invalid")
		}
		if bool(entry.NoMatch) {
			return false, nil
		}
		// PVE strips /32 and /128 when storing individual addresses.
		if ip, err := netip.ParseAddr(entry.CIDR); err == nil && ip.Zone() == "" {
			actual = append(actual, netip.PrefixFrom(ip, ip.BitLen()).String())
		} else {
			actual = append(actual, entry.CIDR)
		}
	}
	slices.Sort(actual)
	return slices.Equal(actual, wanted), nil
}
