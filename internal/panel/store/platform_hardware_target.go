package store

import (
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"slices"

	"github.com/Ithildur/virtoka/internal/domain"
)

type hardwareTarget struct {
	Volume *domain.HardwareVolumeTarget `json:"volume,omitempty"`
	NIC    *domain.HardwareNICTarget    `json:"nic,omitempty"`
	Media  *domain.HardwareMediaTarget  `json:"media,omitempty"`
}

func readHardwareVolume(ctx context.Context, reader sqlReader, serverID domain.ServerID, id string) (domain.HardwareVolumeTarget, error) {
	var value domain.HardwareVolumeTarget
	var size databaseBytes
	var lifecycle domain.VolumeLifecycle
	if err := reader.QueryRowContext(ctx, `SELECT id, storage_location_id, size_bytes, lifecycle FROM volumes
		WHERE id = ? AND server_id = ? AND storage_location_id IS NOT NULL`, id, serverID).
		Scan(&value.VolumeID, &value.Storage.LocationID, &size, &lifecycle); err != nil {
		if errorsIsNoRows(err) {
			return value, ErrNotFound
		}
		return value, err
	}
	value.Present = lifecycle != domain.VolumeLifecycleDeleted && lifecycle != domain.VolumeLifecycleReleased
	value.Attached = lifecycle == domain.VolumeLifecycleActive
	var err error
	value.SizeBytes, err = readDBBytes(size)
	return value, err
}

func readHardwareNIC(ctx context.Context, reader sqlReader, serverID domain.ServerID, id domain.NICID) (domain.HardwareNICTarget, error) {
	value := domain.HardwareNICTarget{Addresses: []string{}, IPv4Blocks: []string{}, IPv4Units: []string{}}
	var lifecycle domain.AllocationLifecycle
	if err := reader.QueryRowContext(ctx, `SELECT id, network_id, firewall_enabled, lifecycle FROM server_nics
		WHERE id = ? AND server_id = ?`, id, serverID).
		Scan(&value.NICID, &value.NetworkID, &value.FirewallEnabled, &lifecycle); err != nil {
		if errorsIsNoRows(err) {
			return value, ErrNotFound
		}
		return value, err
	}
	value.Present = lifecycle == domain.AllocationActive || lifecycle == domain.AllocationReserved
	rows, err := reader.QueryContext(ctx, `SELECT id, 'address' FROM ip_assignments WHERE nic_id = ? AND lifecycle = 'active'
		UNION ALL SELECT id, 'block' FROM ipv4_block_allocations WHERE nic_id = ? AND lifecycle = 'active'
		UNION ALL SELECT unit.unit_prefix::text, 'unit' FROM ipv4_block_allocation_units unit
		JOIN ipv4_block_allocations allocation ON allocation.id = unit.allocation_id
		WHERE allocation.nic_id = ? AND allocation.lifecycle = 'active' AND unit.released_at IS NULL
		ORDER BY 1`, id, id, id)
	if err != nil {
		return value, err
	}
	defer rows.Close()
	for rows.Next() {
		var id, kind string
		if err := rows.Scan(&id, &kind); err != nil {
			return value, err
		}
		if kind == "address" {
			value.Addresses = append(value.Addresses, id)
		} else if kind == "block" {
			value.IPv4Blocks = append(value.IPv4Blocks, id)
		} else {
			value.IPv4Units = append(value.IPv4Units, id)
		}
	}
	return value, rows.Err()
}

func (tx *PlatformTx) savedHardwareTarget(ctx context.Context, serverID domain.ServerID, key string) (hardwareTarget, bool, error) {
	var raw []byte
	err := tx.rw.QueryRowContext(ctx, `SELECT target_json FROM native_hardware_changes WHERE server_id = ? AND change_key = ?
		AND superseded_at IS NULL AND applied_at IS NULL`, serverID, key).Scan(&raw)
	if errorsIsNoRows(err) {
		return hardwareTarget{}, false, nil
	}
	if err != nil {
		return hardwareTarget{}, false, err
	}
	var target hardwareTarget
	if err := json.Unmarshal(raw, &target); err != nil {
		return target, false, err
	}
	return target, true, nil
}

// prepareHardwareTarget replaces only the fields named by the edit. The
// immutable Operation remains an audit of caller input, not an execution plan.
func (tx *PlatformTx) prepareHardwareTarget(ctx context.Context, serverID domain.ServerID, key string,
	input domain.OperationCreate) (hardwareTarget, bool, error) {
	if input.Type == domain.OperationTypeServerConfigure {
		return hardwareTarget{}, true, nil
	}
	target, found, err := tx.savedHardwareTarget(ctx, serverID, key)
	if err != nil {
		return target, false, err
	}
	switch input.Type {
	case domain.OperationTypeServerMediaMount, domain.OperationTypeServerMediaEject:
		goal, err := tx.hardwareMediaTarget(ctx, serverID, input)
		if err != nil {
			return target, false, err
		}
		_, current, err := readHardwareMedia(ctx, tx.rw, serverID, goal.Slot)
		return hardwareTarget{Media: &goal}, goal != current, err
	case domain.OperationTypeServerVolumeChange, domain.OperationTypeServerVolumeGrow:
		var change domain.ChangeVolumeIntent
		var growth domain.GrowVolumeIntent
		if input.Type == domain.OperationTypeServerVolumeGrow {
			err = json.Unmarshal(input.Input, &growth)
			change.VolumeID = growth.VolumeID
		} else {
			err = json.Unmarshal(input.Input, &change)
		}
		if err != nil {
			return target, false, err
		}
		var current domain.HardwareVolumeTarget
		if change.VolumeID != "" {
			current, err = readHardwareVolume(ctx, tx.rw, serverID, change.VolumeID)
			if err != nil {
				return target, false, err
			}
		}
		if !found {
			target.Volume = new(current)
		}
		if target.Volume == nil {
			return target, false, fmt.Errorf("%w: saved disk target has the wrong kind", ErrConflict)
		}
		if input.Type == domain.OperationTypeServerVolumeGrow {
			target.Volume.SizeBytes = growth.RequestedSize
		} else {
			switch change.Change {
			case domain.VolumeCreateAttach:
				*target.Volume = domain.HardwareVolumeTarget{Storage: change.Storage, SizeBytes: change.SizeBytes, Present: true, Attached: true}
			case domain.VolumeAttach, domain.VolumeDetach:
				target.Volume.Present, target.Volume.DeleteMode = true, ""
				target.Volume.Attached = change.Change == domain.VolumeAttach
			case domain.VolumeDelete:
				*target.Volume = current
				target.Volume.Present, target.Volume.Attached, target.Volume.DeleteMode = false, false, change.DeleteMode
			default:
				return target, false, ErrInvalid
			}
		}
		return target, *target.Volume != current, nil
	case domain.OperationTypeServerNICChange:
		var change domain.ChangeNICIntent
		if err := json.Unmarshal(input.Input, &change); err != nil {
			return target, false, err
		}
		current := domain.HardwareNICTarget{Addresses: []string{}, IPv4Blocks: []string{}}
		if change.NICID != "" {
			current, err = readHardwareNIC(ctx, tx.rw, serverID, change.NICID)
			if err != nil {
				return target, false, err
			}
		}
		if !found {
			target.NIC = new(current)
			target.NIC.Addresses, target.NIC.IPv4Blocks = slices.Clone(current.Addresses), slices.Clone(current.IPv4Blocks)
		}
		if target.NIC == nil {
			return target, false, fmt.Errorf("%w: saved NIC target has the wrong kind", ErrConflict)
		}
		// Targets saved before unit-level removal retain all remaining units.
		if target.NIC.IPv4Units == nil {
			target.NIC.IPv4Units = slices.Clone(current.IPv4Units)
		}
		switch change.Change {
		case domain.NICCreate:
			*target.NIC = domain.HardwareNICTarget{NetworkID: change.NetworkID, Present: true, FirewallEnabled: change.FirewallEnabled || input.Actor.Role == domain.RoleUser,
				IPv4PrefixID: change.IPv4PrefixID, IPv6PrefixID: change.IPv6PrefixID, IPv6DelegationPrefixID: change.IPv6DelegationPrefixID,
				Addresses: []string{}, IPv4Blocks: []string{}}
		case domain.NICUpdate:
			target.NIC.FirewallEnabled = change.FirewallEnabled
		case domain.NICReaddress:
			if change.IPv4PrefixID != "" {
				target.NIC.IPv4PrefixID = change.IPv4PrefixID
			}
			if change.IPv6PrefixID != "" {
				target.NIC.IPv6PrefixID = change.IPv6PrefixID
			}
		case domain.NICAddressRelease:
			target.NIC.Addresses = slices.DeleteFunc(target.NIC.Addresses, func(id string) bool { return id == change.AssignmentID })
		case domain.NICIPv4BlockRelease:
			if change.IPv4UnitPrefix == "" {
				target.NIC.IPv4Blocks = slices.DeleteFunc(target.NIC.IPv4Blocks, func(id string) bool { return id == change.IPv4BlockAllocationID })
			} else {
				target.NIC.IPv4Units = slices.DeleteFunc(slices.Clone(target.NIC.IPv4Units), func(prefix string) bool { return prefix == change.IPv4UnitPrefix })
			}
		case domain.NICDelete:
			*target.NIC = current
			target.NIC.Present = false
		default:
			return target, false, ErrInvalid
		}
		keep := target.NIC.Present != current.Present || target.NIC.FirewallEnabled != current.FirewallEnabled ||
			target.NIC.IPv4PrefixID != "" || target.NIC.IPv6PrefixID != "" || target.NIC.IPv6DelegationPrefixID != "" ||
			!slices.Equal(target.NIC.Addresses, current.Addresses) || !slices.Equal(target.NIC.IPv4Blocks, current.IPv4Blocks) ||
			!slices.Equal(target.NIC.IPv4Units, current.IPv4Units)
		return target, keep, nil
	default:
		return target, false, errors.New("unsupported hardware target")
	}
}
