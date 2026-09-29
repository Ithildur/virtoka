package store

import (
	"context"
	"encoding/json/v2"
	"fmt"
	"slices"
	"strings"

	"github.com/Ithildur/virtoka/internal/domain"
)

func describeHardwareTarget(ctx context.Context, reader sqlReader, serverID domain.ServerID, change *domain.HardwareChange) error {
	add := func(field string, before, after any) {
		change.Changes = append(change.Changes, domain.ConfigurationChange{Field: field, Before: before, After: after, Effect: domain.ConfigurationEffectRebootRequired})
	}
	if goal := change.MediaTarget; goal != nil {
		change.DeviceIndex = new(goal.Slot)
		_, current, err := readHardwareMedia(ctx, reader, serverID, goal.Slot)
		if err != nil {
			return err
		}
		name := func(revision domain.ImageRevisionID) (string, error) {
			if revision == "" {
				return "", nil
			}
			var label string
			err := reader.QueryRowContext(ctx, `SELECT COALESCE((SELECT image.name || ' #' || revision.revision_number::text FROM image_revisions revision
				JOIN catalog_images image ON image.id = revision.image_id WHERE revision.id = ?), ?)`, revision, revision).Scan(&label)
			return label, err
		}
		before, err := name(current.ImageRevisionID)
		if err != nil {
			return err
		}
		after, err := name(goal.ImageRevisionID)
		if err != nil {
			return err
		}
		add("media.image", before, after)
	}
	if goal := change.VolumeTarget; goal != nil && goal.VolumeID != "" {
		current, err := readHardwareVolume(ctx, reader, serverID, goal.VolumeID)
		if err != nil {
			return err
		}
		if !goal.Present {
			add("volume.present", true, false)
			return nil
		}
		if goal.SizeBytes != current.SizeBytes {
			add("volume.size_bytes", current.SizeBytes, goal.SizeBytes)
		}
		if goal.Attached != current.Attached {
			add("volume.attached", current.Attached, goal.Attached)
		}
	}
	if goal := change.NICTarget; goal != nil && goal.NICID != "" {
		current, err := readHardwareNIC(ctx, reader, serverID, goal.NICID)
		if err != nil {
			return err
		}
		if !goal.Present {
			add("nic.present", true, false)
			return nil
		}
		if goal.FirewallEnabled != current.FirewallEnabled {
			add("nic.firewall", current.FirewallEnabled, goal.FirewallEnabled)
		}
		for _, family := range []struct {
			field, prefix string
			number        int
		}{{"nic.ipv4", goal.IPv4PrefixID, 4}, {"nic.ipv6", goal.IPv6PrefixID, 6}} {
			if family.prefix == "" {
				continue
			}
			var prefix string
			// An unavailable selection must remain visible and discardable.
			if err := reader.QueryRowContext(ctx, `SELECT COALESCE((SELECT prefix::text FROM network_prefix_options WHERE id = ? AND network_id = ? AND family = ?), ?)`, family.prefix, goal.NetworkID, family.number, family.prefix).Scan(&prefix); err != nil {
				return err
			}
			var addresses string
			if err := reader.QueryRowContext(ctx, `SELECT COALESCE(string_agg(host(a.address), ', ' ORDER BY a.address), '')
				FROM ip_assignments a JOIN network_prefixes p ON p.id = a.prefix_id
				WHERE a.nic_id = ? AND a.lifecycle = 'active' AND p.family = ? AND p.allocation_mode = 'address'`, goal.NICID, family.number).Scan(&addresses); err != nil {
				return err
			}
			add(family.field, addresses, prefix)
		}
		for _, id := range current.IPv4Blocks {
			if slices.Contains(goal.IPv4Blocks, id) {
				continue
			}
			var units string
			if err := reader.QueryRowContext(ctx, `SELECT string_agg(unit_prefix::text, ', ' ORDER BY unit_prefix) FROM ipv4_block_allocation_units WHERE allocation_id = ?`, id).Scan(&units); err != nil {
				return err
			}
			add("block/"+id, units, nil)
		}
		if goal.IPv4Units != nil && slices.Equal(goal.IPv4Blocks, current.IPv4Blocks) {
			for _, prefix := range current.IPv4Units {
				if !slices.Contains(goal.IPv4Units, prefix) {
					add("unit/"+prefix, prefix, nil)
				}
			}
		}
		for _, id := range current.Addresses {
			if slices.Contains(goal.Addresses, id) {
				continue
			}
			var address string
			if err := reader.QueryRowContext(ctx, `SELECT host(address) FROM ip_assignments WHERE id = ?`, id).Scan(&address); err != nil {
				return err
			}
			add("address/"+id, address, nil)
		}
	}
	return nil
}

func (tx *PlatformTx) discardHardwareDeviceField(ctx context.Context, serverID domain.ServerID, id domain.OperationID, field string, actor domain.PrincipalRef, requestID string) (bool, error) {
	var raw []byte
	if err := tx.rw.QueryRowContext(ctx, `SELECT target_json FROM native_hardware_changes WHERE id = ? AND server_id = ?
		AND application_id IS NULL AND superseded_at IS NULL AND applied_at IS NULL`, id, serverID).Scan(&raw); err != nil {
		if errorsIsNoRows(err) {
			return false, fmt.Errorf("%w: hardware target is no longer editable", ErrConflict)
		}
		return false, err
	}
	var target hardwareTarget
	if err := json.Unmarshal(raw, &target); err != nil {
		return false, err
	}
	if target.Media != nil && field == "media.image" {
		return false, nil
	}
	if goal := target.Volume; goal != nil && goal.VolumeID != "" {
		current, err := readHardwareVolume(ctx, tx.rw, serverID, goal.VolumeID)
		if err != nil {
			return false, err
		}
		switch field {
		case "volume.present":
			goal.Present, goal.Attached, goal.DeleteMode = current.Present, current.Attached, ""
		case "volume.size_bytes":
			goal.SizeBytes = current.SizeBytes
		case "volume.attached":
			goal.Attached = current.Attached
		default:
			return false, ErrInvalid
		}
	} else if goal := target.NIC; goal != nil && goal.NICID != "" {
		current, err := readHardwareNIC(ctx, tx.rw, serverID, goal.NICID)
		if err != nil {
			return false, err
		}
		switch {
		case field == "nic.present":
			goal.Present = current.Present
		case field == "nic.firewall":
			goal.FirewallEnabled = current.FirewallEnabled
		case field == "nic.ipv4":
			goal.IPv4PrefixID = ""
		case field == "nic.ipv6":
			goal.IPv6PrefixID = ""
		case strings.HasPrefix(field, "address/"):
			id := strings.TrimPrefix(field, "address/")
			if !slices.Contains(current.Addresses, id) || slices.Contains(goal.Addresses, id) {
				return false, ErrInvalid
			}
			goal.Addresses = append(goal.Addresses, id)
			slices.Sort(goal.Addresses)
		case strings.HasPrefix(field, "unit/"):
			prefix := strings.TrimPrefix(field, "unit/")
			if goal.IPv4Units == nil || !slices.Contains(current.IPv4Units, prefix) || slices.Contains(goal.IPv4Units, prefix) {
				return false, ErrInvalid
			}
			goal.IPv4Units = append(goal.IPv4Units, prefix)
			slices.Sort(goal.IPv4Units)
		case strings.HasPrefix(field, "block/"):
			id := strings.TrimPrefix(field, "block/")
			if !slices.Contains(current.IPv4Blocks, id) || slices.Contains(goal.IPv4Blocks, id) {
				return false, ErrInvalid
			}
			goal.IPv4Blocks = append(goal.IPv4Blocks, id)
			slices.Sort(goal.IPv4Blocks)
		default:
			return false, ErrInvalid
		}
	} else {
		return false, ErrInvalid
	}
	remaining := domain.HardwareChange{VolumeTarget: target.Volume, NICTarget: target.NIC}
	if err := describeHardwareTarget(ctx, tx.rw, serverID, &remaining); err != nil {
		return false, err
	}
	if len(remaining.Changes) == 0 {
		return false, nil
	}
	raw, err := json.Marshal(target)
	if err != nil {
		return false, err
	}
	if _, err := tx.rw.ExecContext(ctx, `UPDATE native_hardware_changes SET target_json = ? WHERE id = ?`, string(raw), id); err != nil {
		return false, err
	}
	_, err = tx.AppendAudit(ctx, AuditCreate{RequestID: requestID, Actor: actor, Action: "server.hardware.discard",
		Resource: domain.ResourceRef{Kind: domain.ResourceKindServer, ID: string(serverID)}, Result: domain.AuditSucceeded})
	return true, err
}
