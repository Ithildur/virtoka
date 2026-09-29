// Package networkconfig edits existing ifupdown configuration without touching
// runtime networking until a complete configuration is explicitly applied.
package networkconfig

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/vishvananda/netlink"
)

type file struct {
	Path string `json:"path"`
	Text string `json:"text"`
	Mode uint32 `json:"mode"`
}

type stanza struct {
	start, end           int
	name, family, method string
}

var sourceDirectoryName = regexp.MustCompile(`^[a-zA-Z0-9_-]+$`)

func words(line string) []string {
	line, _, _ = strings.Cut(line, "#")
	return strings.Fields(line)
}

func optionName(name string) string {
	return strings.ReplaceAll(name, "_", "-")
}

func addressFamily(address string) string {
	if strings.Contains(address, ":") {
		return "inet6"
	}
	return "inet"
}

func startsAutomatically(directive string) bool {
	return directive == "auto" || directive == "allow-auto" || directive == "allow-hotplug"
}

func stanzas(lines []string) []stanza {
	var result []stanza
	for index, line := range lines {
		fields := words(line)
		if len(fields) == 0 {
			continue
		}
		if strings.HasPrefix(fields[0], "allow-") || slices.Contains([]string{"iface", "vlan", "auto", "source", "source-directory", "mapping"}, fields[0]) {
			if len(result) != 0 && result[len(result)-1].end == len(lines) {
				result[len(result)-1].end = index
			}
		}
		if fields[0] == "iface" && len(fields) >= 2 {
			block := stanza{start: index, end: len(lines), name: fields[1]}
			if len(fields) >= 3 {
				block.family, block.method = fields[2], "static"
			}
			if len(fields) >= 4 {
				block.method = fields[3]
			}
			result = append(result, block)
		}
	}
	return result
}

func (manager *Manager) readFiles() ([]file, error) {
	root := filepath.Join(manager.configRoot, "interfaces")
	seen := map[string]bool{}
	var files []file
	var read func(string) error
	read = func(path string) error {
		path = filepath.Clean(path)
		rel, err := filepath.Rel(manager.configRoot, path)
		if err != nil || rel == ".." || strings.HasPrefix(rel, "../") {
			return fmt.Errorf("network include is outside the configuration directory")
		}
		if seen[path] {
			return nil
		}
		parent, err := filepath.EvalSymlinks(filepath.Dir(path))
		if err != nil || parent != filepath.Dir(path) {
			return fmt.Errorf("network configuration directory contains a symbolic link")
		}
		if len(seen) >= 64 {
			return fmt.Errorf("too many network configuration files")
		}
		seen[path] = true
		info, err := os.Lstat(path)
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() || info.Size() > 256<<10 {
			return fmt.Errorf("network configuration file is not a bounded regular file")
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		files = append(files, file{Path: path, Text: string(raw), Mode: uint32(info.Mode().Perm())})
		for _, line := range strings.Split(string(raw), "\n") {
			fields := words(line)
			if len(fields) < 2 || fields[0] != "source" && fields[0] != "source-directory" {
				continue
			}
			for _, pattern := range fields[1:] {
				if !filepath.IsAbs(pattern) {
					pattern = filepath.Join(manager.configRoot, pattern)
				}
				if fields[0] == "source-directory" {
					pattern = filepath.Join(pattern, "*")
				}
				paths, err := filepath.Glob(pattern)
				if err != nil {
					return err
				}
				for _, included := range paths {
					if fields[0] == "source-directory" && !sourceDirectoryName.MatchString(filepath.Base(included)) {
						continue
					}
					if err := read(included); err != nil {
						return err
					}
				}
			}
		}
		return nil
	}
	if err := read(root); err != nil {
		return nil, err
	}
	slices.SortFunc(files, func(a, b file) int { return strings.Compare(a.Path, b.Path) })
	return files, nil
}

func revision(files []file) string {
	hash := sha256.New()
	for _, file := range files {
		fmt.Fprintf(hash, "%s\x00%d\x00%s\x00", file.Path, file.Mode, file.Text)
	}
	return "sha256:" + hex.EncodeToString(hash.Sum(nil))
}

func emptyInterface(name, kind string) domain.InterfaceConfiguration {
	return domain.InterfaceConfiguration{Name: name, Kind: kind, IPv4Method: "manual", IPv6Method: "manual", Addresses: []string{}, Members: []string{}}
}

func parse(files []file) (map[string]domain.InterfaceConfiguration, error) {
	interfaces := make(map[string]domain.InterfaceConfiguration)
	auto := make(map[string]bool)
	seen := make(map[string]bool)
	for _, file := range files {
		lines := strings.Split(file.Text, "\n")
		for _, line := range lines {
			fields := words(line)
			if len(fields) > 1 && startsAutomatically(fields[0]) {
				for _, name := range fields[1:] {
					auto[name] = true
				}
			}
		}
		for _, block := range stanzas(lines) {
			if block.name == "lo" || block.method == "loopback" || block.family != "" && block.family != "inet" && block.family != "inet6" {
				continue
			}
			for _, family := range []string{"inet", "inet6"} {
				if block.family != "" && block.family != family {
					continue
				}
				key := block.name + ":" + family
				if seen[key] {
					return nil, fmt.Errorf("multiple %s stanzas for %s require consolidation", family, block.name)
				}
				seen[key] = true
			}
			spec, exists := interfaces[block.name]
			if !exists {
				spec = emptyInterface(block.name, "eth")
			}
			if block.family == "inet" {
				spec.IPv4Method = block.method
			} else if block.family == "inet6" {
				spec.IPv6Method = block.method
			}
			var addresses []string
			var mask string
			for _, line := range lines[block.start+1 : block.end] {
				fields := words(line)
				if len(fields) < 2 {
					continue
				}
				key := optionName(fields[0])
				if block.family == "" && (key == "address" || key == "gateway") {
					if addressFamily(fields[1]) == "inet6" {
						spec.IPv6Method = "static"
					} else {
						spec.IPv4Method = "static"
					}
				}
				switch key {
				case "address":
					addresses = append(addresses, fields[1])
				case "netmask":
					mask = fields[1]
				case "gateway":
					if block.family == "inet" || block.family == "" && addressFamily(fields[1]) == "inet" {
						spec.Gateway4 = fields[1]
					} else {
						spec.Gateway6 = fields[1]
					}
				case "mtu":
					n, err := strconv.ParseUint(fields[1], 10, 32)
					if err != nil {
						return nil, err
					}
					spec.MTU = uint32(n)
				case "bridge-ports":
					spec.Kind = "bridge"
					spec.Members = slices.Clone(fields[1:])
					if slices.Equal(spec.Members, []string{"none"}) {
						spec.Members = []string{}
					}
				case "bridge-vlan-aware":
					switch fields[1] {
					case "yes", "on", "1":
						spec.VLANAware = true
					case "no", "off", "0":
						spec.VLANAware = false
					default:
						return nil, fmt.Errorf("invalid bridge-vlan-aware %q on %s", fields[1], block.name)
					}
				case "bond-slaves":
					spec.Kind = "bond"
					spec.Members = slices.Clone(fields[1:])
				case "bond-mode":
					spec.Kind = "bond"
					spec.BondMode = fields[1]
				case "vlan-raw-device":
					spec.Kind = "vlan"
					spec.VLANParent = fields[1]
				case "vlan-id":
					n, err := strconv.ParseUint(fields[1], 10, 16)
					if err != nil {
						return nil, err
					}
					spec.Kind = "vlan"
					spec.VLANID = uint16(n)
				}
			}
			for _, address := range addresses {
				if !strings.Contains(address, "/") && mask != "" {
					bits, err := strconv.Atoi(mask)
					if err != nil {
						var width int
						bits, width = net.IPMask(net.ParseIP(mask).To4()).Size()
						if width == 0 {
							return nil, fmt.Errorf("invalid netmask %q on %s", mask, block.name)
						}
					}
					address += "/" + strconv.Itoa(bits)
				}
				spec.Addresses = append(spec.Addresses, address)
			}
			if spec.Kind == "bond" && spec.BondMode == "" {
				spec.BondMode = "balance-rr"
			}
			if spec.Kind == "vlan" && spec.VLANID == 0 {
				_, suffix, ok := strings.CutLast(spec.Name, ".")
				if ok {
					n, _ := strconv.ParseUint(suffix, 10, 16)
					spec.VLANID = uint16(n)
				}
			}
			interfaces[spec.Name] = spec
		}
	}
	for name, spec := range interfaces {
		spec.Autostart = auto[name]
		interfaces[name] = spec
	}
	return interfaces, nil
}

func (manager *Manager) snapshot(files []file) (domain.NetworkConfiguration, error) {
	interfaces, err := parse(files)
	if err != nil {
		return domain.NetworkConfiguration{}, err
	}
	return manager.observe(revision(files), interfaces)
}

func (manager *Manager) observe(revision string, interfaces map[string]domain.InterfaceConfiguration) (domain.NetworkConfiguration, error) {
	links, err := manager.links()
	if err != nil {
		return domain.NetworkConfiguration{}, err
	}
	for _, link := range links {
		if guestPort(link) {
			delete(interfaces, link.Attrs().Name)
			continue
		}
		kind := link.Type()
		if kind == "device" {
			kind = "eth"
		}
		if !slices.Contains([]string{"eth", "bridge", "bond", "vlan"}, kind) || link.Attrs().Flags&net.FlagLoopback != 0 {
			continue
		}
		name := link.Attrs().Name
		spec, exists := interfaces[name]
		// Virtual links without an ifupdown stanza may belong to a guest or
		// another network service; their runtime presence is not a file config.
		if !exists && kind != "eth" {
			continue
		}
		if !exists {
			spec = emptyInterface(name, kind)
		}
		if !exists || spec.Kind == "eth" && kind != "eth" {
			spec.Kind = kind
			if bond, ok := link.(*netlink.Bond); ok {
				spec.BondMode = bond.Mode.String()
			}
			if vlan, ok := link.(*netlink.Vlan); ok {
				spec.VLANID = uint16(vlan.VlanId)
				for _, parent := range links {
					if parent.Attrs().Index == vlan.ParentIndex {
						spec.VLANParent = parent.Attrs().Name
					}
				}
			}
			interfaces[name] = spec
		}
	}
	result := domain.NetworkConfiguration{Revision: revision, Interfaces: []domain.InterfaceConfiguration{}, CanApply: manager.reloadAvailable()}
	if !result.CanApply {
		result.Problem = "ifupdown2_required"
	}
	for _, spec := range interfaces {
		if err := spec.Validate(); err != nil {
			return domain.NetworkConfiguration{}, fmt.Errorf("%s: %w", spec.Name, err)
		}
		result.Interfaces = append(result.Interfaces, spec)
	}
	slices.SortFunc(result.Interfaces, func(a, b domain.InterfaceConfiguration) int { return strings.Compare(a.Name, b.Name) })
	return result, result.Validate()
}

// Snapshot reads persistent settings, including unconfigured physical links.
func (manager *Manager) Snapshot() (domain.NetworkConfiguration, error) {
	manager.mu.Lock()
	defer manager.mu.Unlock()
	files, err := manager.readFiles()
	if errors.Is(err, os.ErrNotExist) {
		return domain.NetworkConfiguration{Interfaces: []domain.InterfaceConfiguration{}, Problem: "ifupdown_configuration_missing"}, nil
	}
	if err != nil {
		return domain.NetworkConfiguration{}, err
	}
	return manager.snapshot(files)
}
