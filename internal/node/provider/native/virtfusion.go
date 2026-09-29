package native

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/nativefilter"
	"github.com/Ithildur/virtoka/internal/nodeproto"
)

const virtFusionConfig = "/opt/virtfusion/app/hypervisor/config/app.php"
const virtFusionServerDirectory = "/home/vf-data/server"

var virtFusionVersion = regexp.MustCompile(`(?m)^\s*'version'\s*=>\s*'([0-9]{7,9})'\s*,`)

func readVirtFusionVersion(path string) uint32 {
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() > 32<<10 {
		return 0
	}
	file, err := os.Open(path)
	if err != nil {
		return 0
	}
	defer file.Close()
	config, err := io.ReadAll(io.LimitReader(file, 32<<10))
	if err != nil {
		return 0
	}
	match := virtFusionVersion.FindAllSubmatch(config, 2)
	if len(match) != 1 {
		return 0
	}
	version, _ := strconv.ParseUint(string(match[0][1]), 10, 32)
	return uint32(version)
}

const maximumVirtFusionPolicyBytes = 512 << 10

// virtFusionPolicies binds VF's persisted render and the effective kernel
// rules to the original TAP. VF continues to own these tables and to load them
// on host boot. Node never rewrites a VF table.
func virtFusionPolicies(directory, uuid string, targets []string, observed []domain.NativeNICObservation,
	readTable func(string) (virtFusionNFTTable, error)) (map[string]nodeproto.NativeProviderArtifact, error) {
	root, err := os.OpenRoot(directory)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", domain.ErrVirtFusionRulesUnavailable, err)
	}
	defer root.Close()
	file, err := root.Open(".")
	if err != nil {
		return nil, fmt.Errorf("%w: %w", domain.ErrVirtFusionRulesUnavailable, err)
	}
	defer file.Close()
	entries, err := file.Readdirnames(257)
	if err != nil && !errors.Is(err, io.EOF) || len(entries) > 256 {
		return nil, domain.ErrVirtFusionRulesUnavailable
	}
	type renderFile struct{ name, table, header string }
	var renders []renderFile
	for _, entry := range entries {
		switch {
		case strings.HasPrefix(entry, "nativeNetworkFilter-") && strings.HasSuffix(entry, ".json"):
			return nil, domain.ErrVirtFusionNativeFilters
		case strings.HasPrefix(entry, "nft-") && strings.HasSuffix(entry, ".want"):
			applied := strings.TrimSuffix(entry, ".want") + ".nft"
			if !slices.Contains(entries, applied) {
				return nil, domain.ErrVirtFusionRulesUnavailable
			}
		case strings.HasPrefix(entry, "nft-") && strings.HasSuffix(entry, ".nft"):
			renders = append(renders, renderFile{entry, "vf", "# vf native filter v2, interface "})
		case strings.HasPrefix(entry, "fw-") && strings.HasSuffix(entry, ".nft"):
			renders = append(renders, renderFile{entry, "vffw", "# vffw firewall, interface "})
		}
	}
	slices.SortFunc(renders, func(a, b renderFile) int { return strings.Compare(a.name, b.name) })
	type renderEvidence struct {
		Source string              `json:"source"`
		Kernel []virtFusionNFTBody `json:"kernel"`
	}
	byTap := make(map[string]map[string]renderEvidence)
	for _, render := range renders {
		raw, err := readVirtFusionRender(root, render.name)
		if err != nil {
			return nil, fmt.Errorf("%w: %w", domain.ErrVirtFusionRulesUnavailable, err)
		}
		header, _, _ := strings.Cut(raw, "\n")
		value, ok := strings.CutPrefix(header, render.header)
		tap, server, found := strings.Cut(value, ", server ")
		if !ok || !found || server != uuid || !domain.ValidNativeNICTarget(tap) || !slices.Contains(targets, tap) ||
			strings.Contains(raw, "\n# vf-port ") {
			return nil, domain.ErrVirtFusionNativeFilters
		}
		if render.table == "vf" {
			wanted := strings.TrimSuffix(render.name, ".nft") + ".want"
			if slices.Contains(entries, wanted) {
				desired, err := readVirtFusionRender(root, wanted)
				if err != nil || desired != raw {
					return nil, domain.ErrVirtFusionRulesUnavailable
				}
			}
		}
		table, err := readTable(render.table)
		if err != nil {
			return nil, fmt.Errorf("%w: %w", domain.ErrVirtFusionRulesUnavailable, err)
		}
		kernel, err := table.scope(render.table, tap, raw)
		if err != nil {
			return nil, fmt.Errorf("%w: %s %s: %w", domain.ErrVirtFusionRulesUnavailable, render.table, tap, err)
		}
		if byTap[tap] == nil {
			byTap[tap] = make(map[string]renderEvidence)
		}
		if _, duplicate := byTap[tap][render.table]; duplicate {
			return nil, domain.ErrVirtFusionNativeFilters
		}
		byTap[tap][render.table] = renderEvidence{Source: raw, Kernel: kernel}
	}
	// VF merges subnet defaults and explicit exceptions into the same nft sets.
	// The recovery manifest binds the exceptions separately so existing TAP digests stay stable.
	var server virtFusionServer
	raw, err := readVirtFusionRender(root, "server.json")
	if err != nil || json.Unmarshal([]byte(raw), &server) != nil || server.UUID != uuid {
		return nil, domain.ErrVirtFusionRulesUnavailable
	}
	if observed != nil {
		if err := server.observeIPs(observed); err != nil {
			return nil, err
		}
	}
	whitelists := make(map[string][]netip.Prefix)
	for _, device := range slices.Concat(server.Network.Primary, server.Network.Secondary) {
		if _, ok := byTap[device.Tag]["vf"]; !ok {
			continue
		}
		for _, entry := range device.Whitelist {
			bits, err := strconv.Atoi(strings.Trim(string(entry.Mask), `"`))
			prefix := netip.PrefixFrom(entry.IP, bits)
			if err != nil || !prefix.IsValid() {
				return nil, domain.ErrVirtFusionRulesUnavailable
			}
			whitelists[device.Tag] = append(whitelists[device.Tag], prefix.Masked())
		}
	}
	for _, nic := range observed {
		if filter, ok := byTap[nic.Target]["vf"]; ok {
			if err := nativefilter.CheckBridgeIPs(filter.Source, nic, whitelists[nic.Target]); err != nil {
				return nil, err
			}
		}
	}
	for _, role := range []string{"primary", "secondary"} {
		name := "nft-" + role + ".skip"
		if !slices.Contains(entries, name) || slices.Contains(entries, "nft-"+role+".want") {
			continue
		}
		devices := server.Network.Primary
		if role == "secondary" {
			devices = server.Network.Secondary
		}
		if len(devices) == 0 || !slices.Contains(targets, devices[0].Tag) {
			return nil, domain.ErrVirtFusionRulesUnavailable
		}
		tap := devices[0].Tag
		if marker, err := readVirtFusionRender(root, name); err != nil || marker != "" {
			return nil, domain.ErrVirtFusionRulesUnavailable
		}
		if _, exists := byTap[tap]["vf"]; exists {
			return nil, domain.ErrVirtFusionRulesUnavailable
		}
		if byTap[tap] == nil {
			// A vffw artifact already marks this port as externally filtered.
			byTap[tap] = map[string]renderEvidence{"skip": {Source: name}}
		}
	}
	policies := make(map[string]nodeproto.NativeProviderArtifact, len(byTap))
	for tap, evidence := range byTap {
		raw, err := json.Marshal(evidence, json.Deterministic(true))
		if err != nil || len(raw) > maximumVirtFusionPolicyBytes {
			return nil, domain.ErrVirtFusionNativeFilters
		}
		policies[tap] = nodeproto.NativeProviderArtifact{Kind: nodeproto.NativeArtifactVirtFusionPolicy, Name: tap,
			MediaType: "application/vnd.virtfusion.nic-policy+json", FormatVersion: 1,
			Digest: fmt.Sprintf("sha256:%x", sha256.Sum256(raw)), Data: raw, VirtFusionWhitelist: whitelists[tap]}
	}
	return policies, nil
}

// Decode only the networking fields. The rest of server.json can contain credentials.
type virtFusionServer struct {
	UUID    string `json:"uuid"`
	Network struct {
		Primary   []virtFusionInterface `json:"interfaces"`
		Secondary []virtFusionInterface `json:"secondaryInterfaces"`
	} `json:"network"`
}

type virtFusionInterface struct {
	Tag       string `json:"tag"`
	MAC       string `json:"mac"`
	IPv4ToMAC string `json:"ipv4ToMac"`
	Whitelist []struct {
		IP   netip.Addr     `json:"ip"`
		Mask jsontext.Value `json:"mask"`
	} `json:"ipWhitelist"`
	IPv4 []struct {
		Address netip.Addr `json:"address"`
		Gateway netip.Addr `json:"gateway"`
		Netmask netip.Addr `json:"netmask"`
	} `json:"ipv4"`
	IPv6 []struct {
		Addresses []struct {
			Address netip.Addr `json:"address"`
			Enabled bool       `json:"enabled"`
		} `json:"addressesDetailed"`
		Subnet  netip.Addr     `json:"subnet"`
		CIDR    jsontext.Value `json:"cidr"`
		Gateway netip.Addr     `json:"gateway"`
		Route   jsontext.Value `json:"routeNet"`
	} `json:"ipv6"`
}

func (server virtFusionServer) observeIPs(nics []domain.NativeNICObservation) error {
	devices := slices.Concat(server.Network.Primary, server.Network.Secondary)
	if len(devices) != len(nics) {
		return domain.ErrVirtFusionRulesUnavailable
	}
	for i := range nics {
		nic := &nics[i]
		index := slices.IndexFunc(devices, func(device virtFusionInterface) bool {
			return device.Tag == nic.Target && strings.EqualFold(cmp.Or(device.IPv4ToMAC, device.MAC), nic.MAC)
		})
		if index < 0 {
			return domain.ErrVirtFusionRulesUnavailable
		}
		device := devices[index]
		devices = slices.Delete(devices, index, index+1)
		for _, ip := range device.IPv4 {
			bits, width := net.IPMask(ip.Netmask.AsSlice()).Size()
			if !ip.Address.Is4() || width != 32 || ip.Gateway.IsValid() && !ip.Gateway.Is4() {
				return domain.ErrVirtFusionRulesUnavailable
			}
			nic.VirtFusionIPs = append(nic.VirtFusionIPs, domain.VirtFusionIP{Address: netip.PrefixFrom(ip.Address, bits), Gateway: ip.Gateway})
		}
		for _, network := range device.IPv6 {
			bits, err := strconv.Atoi(strings.Trim(string(network.CIDR), `"`))
			subnet := netip.PrefixFrom(network.Subnet, bits)
			if err != nil || !subnet.IsValid() || !network.Subnet.Is6() || network.Subnet.Is4In6() {
				return domain.ErrVirtFusionRulesUnavailable
			}
			var addresses []netip.Addr
			for _, ip := range network.Addresses {
				if !ip.Enabled {
					continue
				}
				if !subnet.Contains(ip.Address) {
					return domain.ErrVirtFusionRulesUnavailable
				}
				addresses = append(addresses, ip.Address)
			}
			if network.Route.Kind() == '{' {
				ip, err := virtFusionRoute(network.Route, subnet.Masked())
				if err != nil {
					return err
				}
				ip.RoutedIPv6 = addresses
				nic.VirtFusionIPs = append(nic.VirtFusionIPs, ip)
				continue
			}
			for _, addr := range addresses {
				nic.VirtFusionIPs = append(nic.VirtFusionIPs, domain.VirtFusionIP{Address: netip.PrefixFrom(addr, bits), Gateway: network.Gateway})
			}
		}
	}
	return nil
}

// VF routes a delegated subnet through a separately addressed transit link.
func virtFusionRoute(raw jsontext.Value, delegation netip.Prefix) (domain.VirtFusionIP, error) {
	var route struct {
		Address netip.Addr     `json:"address"`
		First   netip.Addr     `json:"addr1"`
		Second  netip.Addr     `json:"addr2"`
		CIDR    jsontext.Value `json:"cidr"`
		Block   struct {
			Gateway   netip.Addr     `json:"gateway"`
			CIDR      jsontext.Value `json:"cidr"`
			UseSource bool           `json:"cidrToSrc"`
			Mode      int            `json:"oneTwoSixType"`
		} `json:"block"`
	}
	if json.Unmarshal(raw, &route) != nil {
		return domain.VirtFusionIP{}, domain.ErrVirtFusionRulesUnavailable
	}
	addr, gateway := route.Address, route.Block.Gateway
	if strings.Trim(string(route.CIDR), `"`) == "126" && route.Block.Mode == 1 {
		addr, gateway = route.Second, route.First
	}
	if route.Block.UseSource {
		route.CIDR = route.Block.CIDR
	}
	bits, err := strconv.Atoi(strings.Trim(string(route.CIDR), `"`))
	prefix := netip.PrefixFrom(addr, bits)
	if err != nil || !prefix.IsValid() || !addr.Is6() || addr.Is4In6() {
		return domain.VirtFusionIP{}, domain.ErrVirtFusionRulesUnavailable
	}
	return domain.VirtFusionIP{Address: prefix, Gateway: gateway, Delegation: delegation}, nil
}

func virtFusionServerPath(uuid string) string {
	return filepath.Join(virtFusionServerDirectory, uuid)
}

func readVirtFusionRender(root *os.Root, name string) (string, error) {
	file, err := root.Open(name)
	if err != nil {
		return "", err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() || info.Size() > maximumVirtFusionPolicyBytes {
		return "", domain.ErrVirtFusionNativeFilters
	}
	raw, err := io.ReadAll(io.LimitReader(file, maximumVirtFusionPolicyBytes+1))
	if err == nil && len(raw) > maximumVirtFusionPolicyBytes {
		err = domain.ErrVirtFusionNativeFilters
	}
	return string(raw), err
}

type virtFusionNFTBody map[string]jsontext.Value

type virtFusionNFTTable struct {
	chains map[string]virtFusionNFTBody
	sets   map[string]virtFusionNFTBody
	maps   map[string]virtFusionNFTBody
	rules  map[string][]virtFusionNFTBody
}

// VF's renderer emits declarative per-TAP chains and sets. Reading the
// kernel objects captures rule order and complete expressions, without
// including unrelated interfaces, kernel handles or live counters.
func readVirtFusionNFTTable(ctx context.Context, name string) (virtFusionNFTTable, error) {
	output, err := exec.CommandContext(ctx, "nft", "-snj", "list", "table", "bridge", name).Output()
	if err != nil {
		return virtFusionNFTTable{}, fmt.Errorf("read bridge table %s: %w", name, err)
	}
	var dump struct {
		Objects []map[string]virtFusionNFTBody `json:"nftables"`
	}
	if err := json.Unmarshal(output, &dump); err != nil {
		return virtFusionNFTTable{}, err
	}
	result := virtFusionNFTTable{chains: make(map[string]virtFusionNFTBody), sets: make(map[string]virtFusionNFTBody),
		maps: make(map[string]virtFusionNFTBody), rules: make(map[string][]virtFusionNFTBody)}
	for _, entry := range dump.Objects {
		for kind, body := range entry {
			delete(body, "handle")
			var name string
			_ = json.Unmarshal(body["name"], &name)
			switch kind {
			case "chain":
				result.chains[name] = body
			case "map":
				result.maps[name] = body
			case "set":
				var flags []string
				_ = json.Unmarshal(body["flags"], &flags)
				if slices.Contains(flags, "dynamic") {
					delete(body, "elem")
				}
				result.sets[name] = body
			case "rule":
				_ = json.Unmarshal(body["chain"], &name)
				result.rules[name] = append(result.rules[name], body)
			}
		}
	}
	return result, nil
}

func (table virtFusionNFTTable) scope(name, tap, render string) ([]virtFusionNFTBody, error) {
	in, out, priority := "in_", "out_", "-200"
	if name == "vffw" {
		in, out, priority = "from_", "to_", "-190"
	}
	result := make([]virtFusionNFTBody, 0)
	for _, hook := range []struct{ chain, hook, iface, target string }{
		{"in", "prerouting", "iifname", in + tap},
		{"out", "postrouting", "oifname", out + tap},
	} {
		chain := table.chains[hook.chain]
		rules := table.rules[hook.chain]
		dispatch := hook.chain + "_dispatch"
		want := fmt.Sprintf(`[{"vmap":{"key":{"meta":{"key":%q}},"data":"@%s"}}]`, hook.iface, dispatch)
		if string(chain["hook"]) != strconv.Quote(hook.hook) || string(chain["policy"]) != `"accept"` ||
			string(chain["prio"]) != priority || len(rules) != 1 || compactVirtFusionJSON(rules[0]["expr"]) != want {
			return nil, fmt.Errorf("VF base chain %s differs", hook.chain)
		}
		var elements [][]jsontext.Value
		if err := json.Unmarshal(table.maps[dispatch]["elem"], &elements); err != nil {
			return nil, fmt.Errorf("VF dispatch %s is missing: %w", dispatch, err)
		}
		index := slices.IndexFunc(elements, func(element []jsontext.Value) bool {
			return len(element) == 2 && string(element[0]) == strconv.Quote(tap)
		})
		if index < 0 || compactVirtFusionJSON(elements[index][1]) != fmt.Sprintf(`{"jump":{"target":%q}}`, hook.target) ||
			table.chains[hook.target] == nil {
			return nil, fmt.Errorf("VF dispatch %s does not bind the TAP", dispatch)
		}
		result = append(result, chain, rules[0])
	}
	chains := make(map[string][]string)
	var sets []string
	for line := range strings.SplitSeq(render, "\n") {
		if fields := strings.Fields(line); len(fields) >= 5 && fields[0] == "add" && fields[2] == "bridge" && fields[3] == name {
			switch fields[1] {
			case "chain":
				if len(fields) == 5 {
					chains[fields[4]] = nil
				}
			case "rule":
				if earlier, known := chains[fields[4]]; known {
					_, comment, _ := strings.Cut(line, " comment ")
					chains[fields[4]] = append(earlier, comment)
				}
			case "set":
				sets = append(sets, fields[4])
			}
		}
	}
	for _, chain := range slices.Sorted(maps.Keys(chains)) {
		rules := table.rules[chain]
		if table.chains[chain] == nil || len(rules) != len(chains[chain]) {
			return nil, fmt.Errorf("VF chain %s is incomplete", chain)
		}
		for i, comment := range chains[chain] {
			if string(rules[i]["comment"]) != comment {
				return nil, fmt.Errorf("VF chain %s rule %d differs", chain, i+1)
			}
		}
		result = append(result, table.chains[chain])
		result = append(result, rules...)
	}
	for _, set := range sets {
		if table.sets[set] == nil {
			return nil, fmt.Errorf("VF set %s is missing", set)
		}
		result = append(result, table.sets[set])
	}
	return result, nil
}

func compactVirtFusionJSON(value jsontext.Value) string {
	return string(bytes.ReplaceAll(value, []byte(" "), nil))
}

func virtFusionNFTReader(ctx context.Context) func(string) (virtFusionNFTTable, error) {
	type result struct {
		table virtFusionNFTTable
		err   error
	}
	tables := make(map[string]result, 2)
	return func(name string) (virtFusionNFTTable, error) {
		cached, exists := tables[name]
		if !exists {
			cached.table, cached.err = readVirtFusionNFTTable(ctx, name)
			tables[name] = cached
		}
		return cached.table, cached.err
	}
}

func observeVirtFusionPolicies(observation *domain.NativeBackendObservation,
	readTable func(string) (virtFusionNFTTable, error)) error {
	targets := make([]string, 0, len(observation.NICs))
	for _, nic := range observation.NICs {
		if nic.SourceKind == "bridge" {
			targets = append(targets, nic.Target)
		}
	}
	policies, err := virtFusionPolicies(virtFusionServerPath(observation.DomainUUID), observation.DomainUUID, targets, observation.NICs, readTable)
	if err != nil {
		return err
	}
	for index := range observation.NICs {
		nic := &observation.NICs[index]
		nic.VirtFusionPolicyDigest = policies[nic.Target].Digest
		if nic.VirtFusionPolicyDigest != "" && observation.Live != nil {
			index := slices.IndexFunc(observation.Live.NICs, func(live domain.NativeNICObservation) bool {
				return live.MAC == nic.MAC && live.Target == nic.Target && live.Bridge == nic.Bridge
			})
			if index < 0 {
				return domain.ErrVirtFusionRulesUnavailable
			}
			observation.Live.NICs[index].VirtFusionPolicyDigest = nic.VirtFusionPolicyDigest
		}
	}
	return nil
}

func managedVirtFusionPolicies(ctx context.Context, config domainConfig) ([]nodeproto.NativeProviderArtifact, error) {
	expected := make(map[string]string)
	for _, owned := range config.Ownership.NICs {
		if owned.VirtFusionPolicyDigest == "" {
			continue
		}
		index := slices.IndexFunc(config.ObservedNICs, func(nic observedDomainNIC) bool {
			return nic.MAC == owned.MAC && nic.SourceKind == "bridge"
		})
		if index < 0 {
			return nil, domain.ErrVirtFusionRulesUnavailable
		}
		expected[config.ObservedNICs[index].Target] = owned.VirtFusionPolicyDigest
	}
	if len(expected) == 0 {
		return nil, nil
	}
	if err := domain.CheckVirtFusionImportVersion(readVirtFusionVersion(virtFusionConfig)); err != nil {
		return nil, err
	}
	policies, err := virtFusionPolicies(virtFusionServerPath(config.UUID), config.UUID,
		slices.Collect(maps.Keys(expected)), nil, virtFusionNFTReader(ctx))
	if err != nil {
		return nil, err
	}
	artifacts := make([]nodeproto.NativeProviderArtifact, 0, len(expected))
	for tap, digest := range expected {
		if policies[tap].Digest != digest {
			return nil, fmt.Errorf("%w: effective policy changed for TAP %s", domain.ErrVirtFusionRulesUnavailable, tap)
		}
		artifacts = append(artifacts, policies[tap])
	}
	return artifacts, nil
}

func verifyManagedVirtFusionPolicies(ctx context.Context, config domainConfig) error {
	_, err := managedVirtFusionPolicies(ctx, config)
	return err
}
