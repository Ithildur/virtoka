package networkconfig

import (
	"regexp"
	"slices"
	"strings"

	"github.com/vishvananda/netlink"
)

func guestPort(link netlink.Link) bool {
	return link.Type() == "tuntap" || link.Type() == "veth"
}

// ifreload --all selects auto interfaces, not allow-hotplug classes, and
// removes undeclared bridge ports. Include hotplug interfaces and protect
// runtime guest ports only for this reload, preserving the original files.
func reloadFiles(files []file, links []netlink.Link) []file {
	ports := make(map[int][]string)
	bridges := make(map[string]int)
	for _, link := range links {
		if guestPort(link) && link.Attrs().MasterIndex != 0 {
			ports[link.Attrs().MasterIndex] = append(ports[link.Attrs().MasterIndex], regexp.QuoteMeta(link.Attrs().Name))
		}
		if link.Type() == "bridge" {
			bridges[link.Attrs().Name] = link.Attrs().Index
		}
	}
	result := slices.Clone(files)
	for index := range result {
		lines := strings.Split(result[index].Text, "\n")
		var hotplug []string
		for _, line := range lines {
			fields := words(line)
			if len(fields) > 1 && (fields[0] == "allow-hotplug" || fields[0] == "allow-auto") {
				hotplug = append(hotplug, "auto "+strings.Join(fields[1:], " "))
			}
		}
		blocks := stanzas(lines)
		for _, block := range slices.Backward(blocks) {
			members := ports[bridges[block.name]]
			if len(members) == 0 {
				continue
			}
			pattern := "^(" + strings.Join(members, "|") + ")$"
			var body []string
			for _, line := range lines[block.start+1 : block.end] {
				fields := words(line)
				if len(fields) >= 2 && strings.ReplaceAll(fields[0], "_", "-") == "bridge-ports-condone-regex" {
					pattern = "(?:" + fields[1] + ")|(?:" + pattern + ")"
				} else {
					body = append(body, line)
				}
			}
			body = append([]string{"\tbridge-ports-condone-regex " + pattern}, body...)
			lines = slices.Replace(lines, block.start+1, block.end, body...)
		}
		result[index].Text = strings.Join(append(lines, hotplug...), "\n")
	}
	return result
}
