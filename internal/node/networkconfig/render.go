package networkconfig

import (
	"fmt"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/Ithildur/virtoka/internal/domain"
)

type option struct {
	name, family string
}

type setting struct {
	option
	values []string
}

func settings(spec domain.InterfaceConfiguration) []setting {
	address4 := setting{option: option{"address", "inet"}}
	address6 := setting{option: option{"address", "inet6"}}
	for _, address := range spec.Addresses {
		if addressFamily(address) == "inet6" {
			address6.values = append(address6.values, address)
		} else {
			address4.values = append(address4.values, address)
		}
	}
	result := []setting{address4, address6}
	add := func(name, family, value string) {
		entry := setting{option: option{name, family}}
		if value != "" {
			entry.values = []string{value}
		}
		result = append(result, entry)
	}
	add("gateway", "inet", spec.Gateway4)
	add("gateway", "inet6", spec.Gateway6)
	var mtu string
	if spec.MTU != 0 {
		mtu = strconv.FormatUint(uint64(spec.MTU), 10)
	}
	add("mtu", "", mtu)
	switch spec.Kind {
	case "bridge":
		members := strings.Join(spec.Members, " ")
		if members == "" {
			members = "none"
		}
		add("bridge-ports", "", members)
		var vlanAware string
		if spec.VLANAware {
			vlanAware = "yes"
		}
		add("bridge-vlan-aware", "", vlanAware)
	case "bond":
		add("bond-slaves", "", strings.Join(spec.Members, " "))
		add("bond-mode", "", spec.BondMode)
	case "vlan":
		add("vlan-raw-device", "", spec.VLANParent)
		add("vlan-id", "", strconv.Itoa(int(spec.VLANID)))
	}
	return result
}

func changedSettings(previous, next []setting) []setting {
	var edits []setting
	for _, entry := range next {
		index := slices.IndexFunc(previous, func(prior setting) bool { return prior.option == entry.option })
		if index < 0 || !slices.Equal(previous[index].values, entry.values) {
			edits = append(edits, entry)
		}
	}
	return edits
}

func lineOption(fields []string, family string) option {
	name := optionName(fields[0])
	if name != "address" && name != "gateway" {
		return option{name: name}
	}
	if family == "" {
		family = addressFamily(fields[1])
	}
	return option{name, family}
}

func method(spec domain.InterfaceConfiguration, family string) string {
	if family == "inet6" {
		return spec.IPv6Method
	}
	return spec.IPv4Method
}

func shorthand(entries []setting, spec domain.InterfaceConfiguration) bool {
	for _, family := range []string{"inet", "inet6"} {
		inferred := "manual"
		if slices.ContainsFunc(entries, func(entry setting) bool {
			return entry.family == family && len(entry.values) != 0
		}) {
			inferred = "static"
		}
		if method(spec, family) != inferred {
			return false
		}
	}
	return true
}

func ifaceHeader(spec domain.InterfaceConfiguration, family string) string {
	return "iface " + spec.Name + " " + family + " " + method(spec, family)
}

// ifupdown2 requires comments to be on their own lines.
func rewriteLine(output []string, original, replacement string) []string {
	if body, comment, ok := strings.Cut(original, "#"); ok {
		indent := len(body) - len(strings.TrimLeft(body, " \t"))
		output = append(output, body[:indent]+"#"+comment)
	}
	if replacement != "" {
		output = append(output, replacement)
	}
	return output
}

func editStanza(lines []string, block stanza, spec domain.InterfaceConfiguration, edits []setting, split bool) []string {
	if len(edits) == 0 && !split && (block.family == "" || block.method == method(spec, block.family)) {
		return lines
	}
	header := []string{lines[0]}
	if split {
		header = rewriteLine(nil, lines[0], ifaceHeader(spec, "inet"))
	} else if block.family != "" && block.method != method(spec, block.family) {
		header = rewriteLine(nil, lines[0], ifaceHeader(spec, block.family))
	}
	pending := make(map[option][]string, len(edits))
	for _, entry := range edits {
		pending[entry.option] = entry.values
	}
	body := make([]string, 0, len(lines)-1)
	for _, line := range lines[1:] {
		fields := words(line)
		if len(fields) >= 2 {
			key := lineOption(fields, block.family)
			if values, changed := pending[key]; changed {
				var replacement string
				if len(values) != 0 {
					end := strings.Index(line, fields[0]) + len(fields[0])
					rest := line[end:]
					separator := len(rest) - len(strings.TrimLeft(rest, " \t"))
					replacement = line[:end+separator] + values[0]
					pending[key] = values[1:]
				}
				body = rewriteLine(body, line, replacement)
				continue
			}
		}
		body = append(body, line)
	}
	end := len(body)
	for end > 0 && len(words(body[end-1])) == 0 {
		end--
	}
	var added []string
	for _, entry := range edits {
		for _, value := range pending[entry.option] {
			added = append(added, "\t"+entry.name+" "+value)
		}
	}
	tail := body[end:]
	body = body[:end]

	headerLen := len(header)
	result := append(header, body...)
	result = append(result, added...)
	addressEdit := slices.ContainsFunc(edits, func(entry setting) bool { return entry.name == "address" })
	if !addressEdit && !split {
		return append(result, tail...)
	}
	body = result[headerLen:]

	// A netmask is shared by the bare addresses in its stanza.
	bare := make(map[string]bool, 2)
	for _, line := range body {
		fields := words(line)
		if len(fields) > 1 && optionName(fields[0]) == "address" && !strings.Contains(fields[1], "/") {
			bare[addressFamily(fields[1])] = true
		}
	}
	result = result[:headerLen]
	var inet6 []string
	for _, line := range body {
		fields := words(line)
		if len(fields) > 1 {
			key := lineOption(fields, block.family)
			if key.name == "netmask" {
				switch {
				case !split && len(bare) != 0, split && bare["inet"] && !bare["inet6"]:
				case split && bare["inet6"]:
					inet6 = append(inet6, line)
					if !bare["inet"] {
						continue
					}
				default:
					result = rewriteLine(result, line, "")
					continue
				}
			} else if split && key.family == "inet6" {
				inet6 = append(inet6, line)
				continue
			}
		}
		result = append(result, line)
	}
	if split && spec.IPv6Method != "manual" {
		result = append(result, ifaceHeader(spec, "inet6"))
		result = append(result, inet6...)
	}
	return append(result, tail...)
}

func render(files []file, root string, change domain.NetworkConfigurationChange, previous map[string]domain.InterfaceConfiguration) ([]file, error) {
	result := slices.Clone(files)
	for _, item := range change.Changes {
		if err := renderInterface(result, root, item, previous[item.Name]); err != nil {
			return nil, err
		}
	}
	return result, nil
}

func renderInterface(files []file, root string, item domain.InterfaceChange, previous domain.InterfaceConfiguration) error {
	var entries, edits []setting
	if item.Spec != nil {
		entries = settings(*item.Spec)
		edits = changedSettings(settings(previous), entries)
	}
	var main, autostart bool
	seen := make(map[string]bool, 2)
	present := make(map[option]bool)
	lines := make([][]string, len(files))
	type location struct {
		stanza
		options map[option]bool
	}
	blocks := make([][]location, len(files))
	for index, file := range files {
		lines[index] = strings.Split(file.Text, "\n")
		for _, block := range stanzas(lines[index]) {
			if block.name != item.Name {
				continue
			}
			if block.family != "" && block.family != "inet" && block.family != "inet6" {
				return fmt.Errorf("unsupported address family for %s", item.Name)
			}
			local := make(map[option]bool)
			for _, line := range lines[index][block.start+1 : block.end] {
				if fields := words(line); len(fields) > 1 {
					key := lineOption(fields, block.family)
					local[key], present[key] = true, true
				}
			}
			blocks[index] = append(blocks[index], location{block, local})
		}
	}
	for index := range files {
		var output []string
		next := 0
		for line := 0; line < len(lines[index]); {
			if next < len(blocks[index]) && blocks[index][next].start == line {
				block := blocks[index][next]
				if item.Spec != nil {
					var patch []setting
					for _, entry := range edits {
						if entry.family != "" && (block.family == "" || entry.family == block.family) ||
							entry.family == "" && (block.options[entry.option] || !main && !present[entry.option]) {
							patch = append(patch, entry)
						}
					}
					output = append(output, editStanza(lines[index][line:block.end], block.stanza, *item.Spec, patch,
						block.family == "" && !shorthand(entries, *item.Spec))...)
				}
				main = true
				if block.family == "" {
					seen["inet"], seen["inet6"] = true, true
				} else {
					seen[block.family] = true
				}
				line = block.end
				next++
				continue
			}
			raw := lines[index][line]
			fields := words(raw)
			if len(fields) > 1 && slices.Contains(fields[1:], item.Name) {
				auto := startsAutomatically(fields[0])
				if auto && item.Spec != nil && item.Spec.Autostart {
					autostart = true
				} else if auto || item.Spec == nil && strings.HasPrefix(fields[0], "allow-") {
					names := slices.DeleteFunc(fields[1:], func(name string) bool { return name == item.Name })
					var replacement string
					if len(names) != 0 {
						replacement = fields[0] + " " + strings.Join(names, " ")
					}
					output = rewriteLine(output, raw, replacement)
					line++
					continue
				}
			}
			output = append(output, raw)
			line++
		}
		files[index].Text = strings.Join(output, "\n")
	}
	if item.Spec == nil {
		return nil
	}
	var added []string
	if item.Spec.Autostart && !autostart {
		added = append(added, "auto "+item.Name)
	}
	for _, family := range []string{"inet", "inet6"} {
		if seen[family] || method(*item.Spec, family) == "manual" && (main || family == "inet6") {
			continue
		}
		added = append(added, ifaceHeader(*item.Spec, family))
		for _, entry := range entries {
			if entry.family == family || entry.family == "" && !main && family == "inet" {
				for _, value := range entry.values {
					added = append(added, "\t"+entry.name+" "+value)
				}
			}
		}
	}
	if len(added) == 0 {
		return nil
	}
	rootIndex := slices.IndexFunc(files, func(file file) bool { return file.Path == filepath.Join(root, "interfaces") })
	if rootIndex < 0 {
		return fmt.Errorf("root interfaces file is absent")
	}
	rootText := files[rootIndex].Text
	newlines := len(rootText) - len(strings.TrimRight(rootText, "\n"))
	files[rootIndex].Text = rootText + strings.Repeat("\n", max(0, 2-newlines)) + strings.Join(added, "\n") + "\n"
	return nil
}

// flattened removes include directives so syntax validation sees only the
// complete candidate, never a mixture of candidate and installed fragments.
func flattened(files []file) string {
	var output strings.Builder
	for _, file := range files {
		for _, line := range strings.Split(file.Text, "\n") {
			fields := words(line)
			if len(fields) > 0 && (fields[0] == "source" || fields[0] == "source-directory") {
				continue
			}
			output.WriteString(line)
			output.WriteByte('\n')
		}
	}
	return output.String()
}
