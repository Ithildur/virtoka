package pve

import (
	"fmt"
	"strings"

	"github.com/Ithildur/virtoka/internal/node/provider"
)

func (driver *Driver) lxcTimezone(zone string) (string, error) {
	switch zone {
	case "", "UTC":
		return zone, nil
	case "Etc/UTC", "Etc/GMT":
		return "UTC", nil
	}
	// PVE accepts UTC and the names in zone.tab. Resolve IANA aliases with
	// the local tzdata even when Debian omits their compiled zoneinfo files.
	table, err := driver.readFile("/usr/share/zoneinfo/zone.tab")
	if err != nil {
		return "", fmt.Errorf("%w: read PVE timezone table: %v", provider.ErrProviderUnavailable, err)
	}
	zones := string(table)
	if listedTimezone(zones, zone) {
		return zone, nil
	}
	links, err := driver.readFile("/usr/share/zoneinfo/tzdata.zi")
	if err != nil {
		return "", fmt.Errorf("%w: read PVE timezone aliases: %v", provider.ErrProviderUnavailable, err)
	}
	for line := range strings.SplitSeq(string(links), "\n") {
		if !strings.HasPrefix(line, "L ") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 3 || fields[2] != zone {
			continue
		}
		canonical := fields[1]
		if canonical == "Etc/UTC" || canonical == "Etc/GMT" || canonical == "UTC" {
			return "UTC", nil
		}
		if listedTimezone(zones, canonical) {
			return canonical, nil
		}
		break
	}
	return "", provider.ErrGuestTimezoneUnsupported
}

func listedTimezone(table, zone string) bool {
	for line := range strings.SplitSeq(table, "\n") {
		if strings.HasPrefix(line, "#") {
			continue
		}
		fields := strings.SplitN(line, "\t", 4)
		if len(fields) >= 3 && fields[2] == zone {
			return true
		}
	}
	return false
}
