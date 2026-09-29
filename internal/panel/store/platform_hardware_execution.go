package store

import (
	"context"
	"encoding/json/v2"
	"fmt"
	"slices"

	"github.com/Ithildur/virtoka/internal/domain"
)

// nextHardwareTargetStep derives the next necessary write from current facts.
// It never replays edit history. The caller has already stopped the guest.
func (tx *PlatformTx) nextHardwareTargetStep(ctx context.Context, serverID domain.ServerID, target hardwareTarget) (domain.OperationType, []byte, string, error) {
	encode := func(kind domain.OperationType, key string, input any) (domain.OperationType, []byte, string, error) {
		raw, err := json.Marshal(input)
		return kind, raw, key, err
	}
	if goal := target.Media; goal != nil {
		assignment, current, err := readHardwareMedia(ctx, tx.rw, serverID, goal.Slot)
		if err != nil {
			return "", nil, "", err
		}
		if current == *goal {
			return "", nil, "", nil
		}
		if assignment != "" {
			return encode(domain.OperationTypeServerMediaEject, "eject", domain.EjectMediaIntent{AssignmentID: assignment})
		}
		return encode(domain.OperationTypeServerMediaMount, "mount", domain.MountMediaIntent{ImageRevisionID: goal.ImageRevisionID, Slot: goal.Slot})
	}
	if goal := target.Volume; goal != nil {
		change := domain.ChangeVolumeIntent{VolumeID: goal.VolumeID}
		if goal.VolumeID == "" {
			change.Change, change.Storage, change.SizeBytes = domain.VolumeCreateAttach, goal.Storage, goal.SizeBytes
		} else {
			current, err := readHardwareVolume(ctx, tx.rw, serverID, goal.VolumeID)
			if err != nil {
				return "", nil, "", err
			}
			switch {
			case !goal.Present && current.Attached:
				change.Change = domain.VolumeDetach
			case !goal.Present && current.Present:
				change.Change, change.DeleteMode = domain.VolumeDelete, goal.DeleteMode
			case !goal.Present:
				return "", nil, "", nil
			case !current.Present:
				return "", nil, "", fmt.Errorf("%w: target Volume no longer exists", ErrConflict)
			case goal.SizeBytes > current.SizeBytes:
				return encode(domain.OperationTypeServerVolumeGrow, "grow", domain.GrowVolumeIntent{VolumeID: goal.VolumeID, RequestedSize: goal.SizeBytes})
			case goal.Attached && !current.Attached:
				change.Change = domain.VolumeAttach
			case !goal.Attached && current.Attached:
				change.Change = domain.VolumeDetach
			default:
				return "", nil, "", nil
			}
		}
		return encode(domain.OperationTypeServerVolumeChange, string(change.Change), change)
	}
	if goal := target.NIC; goal != nil {
		change := domain.ChangeNICIntent{NICID: goal.NICID}
		if goal.NICID == "" {
			change = domain.ChangeNICIntent{Change: domain.NICCreate, NetworkID: goal.NetworkID,
				IPv4PrefixID: goal.IPv4PrefixID, IPv6PrefixID: goal.IPv6PrefixID,
				IPv6DelegationPrefixID: goal.IPv6DelegationPrefixID, FirewallEnabled: goal.FirewallEnabled}
		} else {
			current, err := readHardwareNIC(ctx, tx.rw, serverID, goal.NICID)
			if err != nil {
				return "", nil, "", err
			}
			switch {
			case !goal.Present && current.Present:
				change.Change = domain.NICDelete
			case !goal.Present:
				return "", nil, "", nil
			case !current.Present:
				return "", nil, "", fmt.Errorf("%w: target NIC no longer exists", ErrConflict)
			case goal.IPv4PrefixID != "" || goal.IPv6PrefixID != "":
				change.Change, change.IPv4PrefixID, change.IPv6PrefixID = domain.NICReaddress, goal.IPv4PrefixID, goal.IPv6PrefixID
			case goal.FirewallEnabled != current.FirewallEnabled:
				change.Change, change.FirewallEnabled = domain.NICUpdate, goal.FirewallEnabled
			default:
				for _, id := range current.IPv4Blocks {
					if !slices.Contains(goal.IPv4Blocks, id) {
						change.Change, change.IPv4BlockAllocationID = domain.NICIPv4BlockRelease, id
						return encode(domain.OperationTypeServerNICChange, "block/"+id, change)
					}
				}
				if goal.IPv4Units != nil {
					for _, prefix := range current.IPv4Units {
						if slices.Contains(goal.IPv4Units, prefix) {
							continue
						}
						if err := tx.rw.QueryRowContext(ctx, `SELECT allocation.id FROM ipv4_block_allocations allocation
							JOIN ipv4_block_allocation_units unit ON unit.allocation_id = allocation.id
							WHERE allocation.nic_id = ? AND allocation.lifecycle = 'active'
							  AND unit.unit_prefix = ?::cidr AND unit.released_at IS NULL`, goal.NICID, prefix).
							Scan(&change.IPv4BlockAllocationID); err != nil {
							return "", nil, "", err
						}
						change.Change, change.IPv4UnitPrefix = domain.NICIPv4BlockRelease, prefix
						return encode(domain.OperationTypeServerNICChange, "unit/"+prefix, change)
					}
				}
				for _, id := range current.Addresses {
					if !slices.Contains(goal.Addresses, id) {
						change.Change, change.AssignmentID = domain.NICAddressRelease, id
						return encode(domain.OperationTypeServerNICChange, "address/"+id, change)
					}
				}
				return "", nil, "", nil
			}
		}
		return encode(domain.OperationTypeServerNICChange, string(change.Change), change)
	}
	return "", nil, "", fmt.Errorf("%w: hardware target is empty", ErrInvalid)
}

// completeHardwareTargetStep records allocator choices only after the normal
// operation completion has committed the corresponding resource facts.
func (tx *PlatformTx) completeHardwareTargetStep(ctx context.Context, id domain.OperationID, child domain.Operation) error {
	if child.Type == domain.OperationTypeServerConfigure {
		_, err := tx.rw.ExecContext(ctx, `UPDATE native_hardware_changes SET applied_at = ? WHERE id = ?`, databaseTime(tx.now), id)
		return err
	}
	var raw []byte
	if err := tx.rw.QueryRowContext(ctx, `SELECT target_json FROM native_hardware_changes WHERE id = ?`, id).Scan(&raw); err != nil {
		return err
	}
	var target hardwareTarget
	if err := json.Unmarshal(raw, &target); err != nil {
		return err
	}
	serverID, err := singleServerResource(child.Resources)
	if err != nil {
		return err
	}
	if child.Type == domain.OperationTypeServerVolumeChange {
		var input domain.ChangeVolumeIntent
		if err := json.Unmarshal(child.Input, &input); err != nil {
			return err
		}
		if target.Volume == nil {
			return fmt.Errorf("%w: missing disk target", ErrConflict)
		}
		if input.Change == domain.VolumeCreateAttach {
			target.Volume.VolumeID = input.VolumeID
		}
	}
	if child.Type == domain.OperationTypeServerNICChange {
		var input domain.ChangeNICIntent
		if err := json.Unmarshal(child.Input, &input); err != nil {
			return err
		}
		if target.NIC == nil {
			return fmt.Errorf("%w: missing NIC target", ErrConflict)
		}
		if input.Change == domain.NICCreate || input.Change == domain.NICReaddress {
			target.NIC.NICID = input.NICID
			current, err := readHardwareNIC(ctx, tx.rw, serverID, input.NICID)
			if err != nil {
				return err
			}
			if input.Change == domain.NICCreate {
				target.NIC.Addresses, target.NIC.IPv4Blocks = current.Addresses, current.IPv4Blocks
			} else {
				// Keep retained old-family assignments and the new allocator-owned
				// assignments. Explicit removals in the other family stay removed.
				rows, err := tx.rw.QueryContext(ctx, `SELECT id, 'address' FROM ip_assignments WHERE reservation_operation_id = ? AND lifecycle = 'active'
					UNION ALL SELECT id, 'block' FROM ipv4_block_allocations WHERE reservation_operation_id = ? AND lifecycle = 'active'`, child.ID, child.ID)
				if err != nil {
					return err
				}
				for rows.Next() {
					var allocated, kind string
					if err := rows.Scan(&allocated, &kind); err != nil {
						rows.Close()
						return err
					}
					if kind == "address" {
						target.NIC.Addresses = append(target.NIC.Addresses, allocated)
					} else {
						target.NIC.IPv4Blocks = append(target.NIC.IPv4Blocks, allocated)
					}
				}
				err = rows.Err()
				rows.Close()
				if err != nil {
					return err
				}
				target.NIC.Addresses = slices.DeleteFunc(target.NIC.Addresses, func(id string) bool { return !slices.Contains(current.Addresses, id) })
				target.NIC.IPv4Blocks = slices.DeleteFunc(target.NIC.IPv4Blocks, func(id string) bool { return !slices.Contains(current.IPv4Blocks, id) })
				slices.Sort(target.NIC.Addresses)
				slices.Sort(target.NIC.IPv4Blocks)
			}
			if input.IPv4PrefixID != "" {
				target.NIC.IPv4Units = current.IPv4Units
				target.NIC.IPv4PrefixID = ""
			}
			if input.IPv6PrefixID != "" {
				target.NIC.IPv6PrefixID = ""
			}
			target.NIC.IPv6DelegationPrefixID = ""
		}
	}
	raw, err = json.Marshal(target)
	if err != nil {
		return err
	}
	key := ""
	if target.Volume != nil && target.Volume.VolumeID != "" {
		key = "volume/" + target.Volume.VolumeID
	}
	if target.NIC != nil && target.NIC.NICID != "" {
		key = "nic/" + string(target.NIC.NICID)
	}
	kind, _, _, err := tx.nextHardwareTargetStep(ctx, serverID, target)
	if err != nil {
		return err
	}
	var appliedAt any
	if kind == "" {
		appliedAt = databaseTime(tx.now)
	}
	// Completion belongs to the verified child, outside the next step's savepoint.
	// A later rejected target must not make this completed device pending again.
	_, err = tx.rw.ExecContext(ctx, `UPDATE native_hardware_changes SET target_json = ?, applied_at = ?,
		image_copy_id = CASE WHEN ? THEN NULL ELSE image_copy_id END,
		change_key = CASE WHEN ? = '' THEN change_key ELSE ? END WHERE id = ?`, string(raw), appliedAt, kind == "", key, key, id)
	return err
}
