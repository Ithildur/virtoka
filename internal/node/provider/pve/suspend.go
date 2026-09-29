package pve

import (
	"context"
	"encoding/json/v2"
	"slices"
	"strings"

	"github.com/Ithildur/virtoka/internal/node/provider"
)

const suspendedTag = "virtoka-suspended"
const suspendedOnBootTag = "virtoka-suspended-onboot"

// setSuspended keeps the reboot policy with the guest configuration. The
// saved onboot choice is restored only by an explicit unsuspend operation.
func (driver *Driver) setSuspended(ctx context.Context, base string, suspended bool) error {
	config, err := driver.readGuestConfig(ctx, base+"/config")
	if err != nil {
		return err
	}
	var rawTags string
	if raw := config.Fields["tags"]; len(raw) != 0 && json.Unmarshal(raw, &rawTags) != nil {
		return provider.ErrConfigChanged
	}
	tags := strings.FieldsFunc(rawTags, func(r rune) bool { return r == ';' })
	wasSuspended := slices.Contains(tags, suspendedTag)
	onBoot, valid := config.boolField("onboot")
	if !valid {
		return provider.ErrConfigChanged
	}
	restoreOnBoot := slices.Contains(tags, suspendedOnBootTag)
	if suspended {
		if !wasSuspended {
			tags = append(tags, suspendedTag)
			if onBoot {
				tags = append(tags, suspendedOnBootTag)
			}
		}
		onBoot = false
	} else {
		if !wasSuspended {
			return nil
		}
		tags = slices.DeleteFunc(tags, func(tag string) bool { return tag == suspendedTag || tag == suspendedOnBootTag })
		onBoot = restoreOnBoot
	}
	slices.Sort(tags)
	arguments := []string{"set", base + "/config", "--digest", config.Digest, "--onboot", "0", "--tags", strings.Join(tags, ";"), "--output-format", "json"}
	if onBoot {
		arguments[5] = "1"
	}
	_, err = driver.run(ctx, arguments, nil)
	return err
}
