package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/netip"
	"strings"
	"time"

	"github.com/Ithildur/virtoka/internal/domain"
)

// ListServerVolumes returns current platform storage facts without leaking
// Provider object IDs or Host paths.
func (s *Platform) ListServerVolumes(ctx context.Context, serverID domain.ServerID) ([]domain.ServerVolume, error) {
	if serverID == "" {
		return nil, fmt.Errorf("%w: Server ID is required", ErrInvalid)
	}
	rows, err := s.db.QueryContext(ctx, `SELECT volume.id, volume.storage_pool_id,
		volume.storage_location_id, COALESCE(pool.name, location.name),
		volume.format, volume.role, volume.device_index, volume.size_bytes, volume.pending_size_bytes, volume.lifecycle,
		volume.binding_generation, volume.created_at, volume.updated_at, location.qualification_json
		FROM volumes volume
		LEFT JOIN storage_pools pool ON pool.id = volume.storage_pool_id
		LEFT JOIN storage_locations location ON location.id = volume.storage_location_id
		WHERE volume.server_id = ? AND volume.lifecycle NOT IN ('released', 'deleted')
		ORDER BY CASE volume.role WHEN 'system' THEN 0 WHEN 'data' THEN 1 WHEN 'cloud_init' THEN 2 ELSE 3 END,
			volume.created_at, volume.id`, serverID)
	if err != nil {
		return nil, fmt.Errorf("list Server Volumes: %w", err)
	}
	defer rows.Close()
	volumes := make([]domain.ServerVolume, 0, 8)
	for rows.Next() {
		var volume domain.ServerVolume
		var poolID, locationID sql.NullString
		var size, pendingSize databaseBytes
		var createdAt, updatedAt time.Time
		var rawQualification sql.NullString
		if err := rows.Scan(&volume.ID, &poolID, &locationID, &volume.StorageName, &volume.Format,
			&volume.Role, &volume.DeviceIndex, &size, &pendingSize, &volume.Lifecycle, &volume.BindingGeneration,
			&createdAt, &updatedAt, &rawQualification); err != nil {
			return nil, err
		}
		volume.Storage, err = scannedStorageRef(poolID, locationID)
		if err != nil {
			return nil, err
		}
		volume.SizeBytes, err = readDBBytes(size)
		if err != nil {
			return nil, err
		}
		if pendingSize.valid {
			pending, pendingErr := readDBBytes(pendingSize)
			if pendingErr != nil {
				return nil, pendingErr
			}
			volume.PendingSizeBytes = &pending
		}
		volume.CreatedAt, err = readTime(createdAt)
		if err != nil {
			return nil, err
		}
		volume.UpdatedAt, err = readTime(updatedAt)
		if err != nil {
			return nil, err
		}
		if volume.Role == "data" && volume.Lifecycle == domain.VolumeLifecycleDetached {
			volume.DeleteModes = []domain.VolumeDeleteMode{domain.VolumeDeleteLogical}
			if rawQualification.Valid {
				var qualification domain.StorageQualification
				if json.Unmarshal([]byte(rawQualification.String), &qualification) != nil || qualification.Validate() != nil {
					return nil, fmt.Errorf("stored StorageLocation qualification is invalid")
				}
				if qualification.Discard {
					volume.DeleteModes = append(volume.DeleteModes, domain.VolumeDeleteDiscard)
				}
			}
		}
		volumes = append(volumes, volume)
	}
	return volumes, rows.Err()
}

// ListServerNICs returns the platform Network/IPAM projection and current
// verified placement. Whole-/24 assignments are represented by block summaries
// here; callers page their individual addresses separately.
func (s *Platform) ListServerNICs(ctx context.Context, serverID domain.ServerID) ([]domain.ServerNICDetail, error) {
	if serverID == "" {
		return nil, fmt.Errorf("%w: Server ID is required", ErrInvalid)
	}
	rows, err := s.db.QueryContext(ctx, `SELECT nic.id, nic.network_id, network.name, network.kind,
		network.vlan_id, nic.device_index, nic.mac, nic.firewall_enabled,
		nic.rate_policy_json, nic.lifecycle, nic.reservation_operation_id,
		nic.created_at, nic.activated_at, nic.released_at,
		placement.host_id, placement.bridge_name
		FROM server_nics nic
		JOIN networks network ON network.id = nic.network_id
		LEFT JOIN server_bindings binding ON binding.server_id = nic.server_id AND binding.unbound_at IS NULL
		LEFT JOIN nic_placements placement ON placement.nic_id = nic.id
			AND placement.binding_generation = binding.generation AND placement.state = 'active'
		WHERE nic.server_id = ? AND nic.lifecycle <> 'released'
		ORDER BY nic.device_index`, serverID)
	if err != nil {
		return nil, fmt.Errorf("list Server NICs: %w", err)
	}
	details := make([]domain.ServerNICDetail, 0, 8)
	byNIC := make(map[domain.NICID]int, 8)
	for rows.Next() {
		var detail domain.ServerNICDetail
		var mac databaseMAC
		var rate string
		var firewall bool
		var vlan sql.NullInt64
		var hostID sql.NullInt64
		var bridge sql.NullString
		var createdAt time.Time
		var activatedAt, releasedAt sql.NullTime
		if err := rows.Scan(&detail.NIC.ID, &detail.NIC.NetworkID, &detail.NetworkName,
			&detail.NetworkKind, &vlan, &detail.NIC.DeviceIndex, &mac, &firewall, &rate,
			&detail.NIC.Lifecycle, &detail.NIC.ReservationOperationID, &createdAt,
			&activatedAt, &releasedAt, &hostID, &bridge); err != nil {
			return nil, err
		}
		detail.NIC.ServerID = serverID
		detail.NIC.MAC = mac.String()
		detail.NIC.FirewallEnabled = firewall
		detail.NIC.Rate, err = decodeNICRatePolicy(rate)
		if err != nil {
			return nil, err
		}
		detail.NIC.CreatedAt, err = readTime(createdAt)
		if err != nil {
			return nil, err
		}
		detail.NIC.ActivatedAt, err = timePtr(activatedAt)
		if err != nil {
			return nil, err
		}
		detail.NIC.ReleasedAt, err = timePtr(releasedAt)
		if err != nil {
			return nil, err
		}
		if vlan.Valid {
			value := uint16(vlan.Int64)
			detail.VLANID = &value
		}
		if hostID.Valid {
			value := domain.HostID(hostID.Int64)
			detail.HostID = &value
			detail.BridgeName = bridge.String
		}
		detail.Addresses = []domain.ServerNICAddress{}
		detail.IPv4Blocks = []domain.IPv4BlockAllocation{}
		detail.Delegations = []domain.PrefixDelegation{}
		byNIC[detail.NIC.ID] = len(details)
		details = append(details, detail)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return nil, err
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	if err := s.loadServerNICAddresses(ctx, serverID, details, byNIC); err != nil {
		return nil, err
	}
	if err := s.loadServerNICBlocks(ctx, serverID, details, byNIC); err != nil {
		return nil, err
	}
	if err := s.loadServerNICDelegations(ctx, serverID, details, byNIC); err != nil {
		return nil, err
	}
	return details, nil
}

// ListServerStorageOptions returns a stable page of storage targets usable by the current Binding.
func (s *Platform) ListServerStorageOptions(ctx context.Context,
	serverID domain.ServerID, after string, limit int) ([]domain.ServerStorageOption, error) {
	if limit < 1 || limit > 200 {
		return nil, fmt.Errorf("%w: Server storage option page size is invalid", ErrInvalid)
	}
	binding, err := s.CurrentBinding(ctx, serverID)
	if err != nil {
		return nil, err
	}
	required := "images"
	if binding.Native != nil {
		rows, err := s.db.QueryContext(ctx, `SELECT id, name FROM storage_locations
			WHERE provider_id = ? AND host_id = ? AND lifecycle = 'active' AND active AND id > ?
			ORDER BY id LIMIT ?`, binding.ProviderID, binding.HostID, after, limit)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		items := make([]domain.ServerStorageOption, 0, limit)
		for rows.Next() {
			var id domain.StorageLocationID
			var name string
			if err := rows.Scan(&id, &name); err != nil {
				return nil, err
			}
			items = append(items, domain.ServerStorageOption{
				Storage: domain.StorageRef{LocationID: id}, Name: name})
		}
		if err := rows.Err(); err != nil {
			return nil, err
		}
		return items, nil
	} else if binding.PVE == nil {
		return nil, fmt.Errorf("%w: current Server Binding is invalid", ErrConflict)
	} else if binding.PVE.GuestType == domain.PVEGuestTypeLXC {
		required = "rootdir"
	}
	rows, err := s.db.QueryContext(ctx, `SELECT id, name FROM storage_pools pool
		WHERE provider_id = ? AND lifecycle = 'active'
		  AND (shared = TRUE OR host_id = ?)
		  AND id > ?
		  AND (? = '' OR ? = ANY(pool.capabilities))
		ORDER BY id LIMIT ?`, binding.ProviderID, binding.HostID, after, required, required, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := make([]domain.ServerStorageOption, 0, limit)
	for rows.Next() {
		var id domain.StoragePoolID
		var name string
		if err := rows.Scan(&id, &name); err != nil {
			return nil, err
		}
		items = append(items, domain.ServerStorageOption{
			Storage: domain.StorageRef{PoolID: id}, Name: name})
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return items, nil
}

// ListServerNetworkOptions returns Networks bound to the current Host, including
// those with no address pools in the Host's availability zone. currentOnly
// restricts readdress-only callers to Networks already attached to this Server.
func (s *Platform) ListServerNetworkOptions(ctx context.Context,
	serverID domain.ServerID, currentOnly bool, after domain.NetworkID,
	limit int) ([]domain.ServerNetworkOption, error) {
	if limit < 1 || limit > 200 {
		return nil, fmt.Errorf("%w: Server Network option page size is invalid", ErrInvalid)
	}
	binding, err := s.CurrentBinding(ctx, serverID)
	if err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, `WITH candidates AS (
		SELECT network.id, network.name, network.kind, network.vlan_id, host.availability_zone_id
		FROM server_networks network
		JOIN network_host_bindings placement ON placement.network_id = network.id
		JOIN hosts host ON host.id = placement.host_id AND host.provider_id = network.provider_id
		WHERE placement.host_id = ? AND network.id > ?
		  AND (? = FALSE OR EXISTS (SELECT 1 FROM server_nics nic
			WHERE nic.server_id = ? AND nic.network_id = network.id AND nic.lifecycle = 'active'))
		ORDER BY network.id LIMIT ?
	)
	SELECT network.id, network.name, network.kind, network.vlan_id, COALESCE(prefix.id, ''), COALESCE(prefix.prefix::text, ''),
		COALESCE(prefix.allocation_mode, ''), COALESCE(prefix.address_assignment_mode, ''), COALESCE(prefix.delegated_prefix_length, 0)
	FROM candidates network
	LEFT JOIN network_prefix_options prefix ON prefix.network_id = network.id
	  AND prefix.availability_zone_id = network.availability_zone_id AND prefix.deleted_at IS NULL
	ORDER BY network.id, prefix.family, prefix.prefix, prefix.id`,
		binding.HostID, after, currentOnly, serverID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := make([]domain.ServerNetworkOption, 0, limit)
	for rows.Next() {
		var network domain.ServerNetworkOption
		var prefix domain.ServerNetworkPrefixOption
		var vlan sql.Null[uint16]
		if err := rows.Scan(&network.ID, &network.Name, &network.Kind, &vlan, &prefix.ID, &prefix.Prefix,
			&prefix.AllocationMode, &prefix.AddressAssignmentMode, &prefix.DelegatedPrefixLength); err != nil {
			return nil, err
		}
		if len(items) == 0 || items[len(items)-1].ID != network.ID {
			if vlan.Valid {
				network.VLANID = new(vlan.V)
			}
			network.Prefixes = []domain.ServerNetworkPrefixOption{}
			items = append(items, network)
		}
		if prefix.ID != "" {
			current := &items[len(items)-1]
			current.Prefixes = append(current.Prefixes, prefix)
		}
	}
	return items, rows.Err()
}

const serverNICAddressSelect = `SELECT assignment.id, assignment.network_id,
		assignment.prefix_id, assignment.nic_id, assignment.ipv4_block_allocation_id,
		assignment.address, assignment.lifecycle, assignment.reservation_operation_id,
		assignment.created_at, assignment.activated_at, assignment.released_at, COALESCE(provider.zone, '')` + reverseDNSAssignmentSource

func (s *Platform) loadServerNICAddresses(ctx context.Context, serverID domain.ServerID,
	details []domain.ServerNICDetail, byNIC map[domain.NICID]int) error {
	rows, err := s.db.QueryContext(ctx, serverNICAddressSelect+`
		WHERE nic.server_id = ? AND assignment.lifecycle <> 'released'
		  AND assignment.ipv4_block_allocation_id IS NULL
		ORDER BY nic.device_index, family(assignment.address), assignment.address`, serverID)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		assignment, err := scanServerNICAddress(rows)
		if err != nil {
			return err
		}
		index, exists := byNIC[assignment.NICID]
		if !exists {
			return fmt.Errorf("stored Server IP assignment is invalid")
		}
		details[index].Addresses = append(details[index].Addresses, assignment)
	}
	return rows.Err()
}

func scanServerNICAddress(row scanner) (domain.ServerNICAddress, error) {
	var item domain.ServerNICAddress
	var block sql.NullString
	var raw []byte
	var zone string
	var createdAt time.Time
	var activatedAt, releasedAt sql.NullTime
	if err := row.Scan(&item.ID, &item.NetworkID, &item.PrefixID, &item.NICID, &block,
		&raw, &item.Lifecycle, &item.ReservationOperationID, &createdAt, &activatedAt,
		&releasedAt, &zone); err != nil {
		return domain.ServerNICAddress{}, err
	}
	address, ok := parseDBAddress(raw)
	if !ok {
		return domain.ServerNICAddress{}, fmt.Errorf("stored Server IP assignment is invalid")
	}
	item.IPv4BlockAllocationID = block.String
	item.Address = address.Unmap()
	item.ReverseDNSAvailable = reverseDNSAddressInZone(item.Address, zone)
	var err error
	item.CreatedAt, err = readTime(createdAt)
	if err == nil {
		item.ActivatedAt, err = timePtr(activatedAt)
	}
	if err == nil {
		item.ReleasedAt, err = timePtr(releasedAt)
	}
	return item, err
}

func (s *Platform) loadServerNICBlocks(ctx context.Context, serverID domain.ServerID,
	details []domain.ServerNICDetail, byNIC map[domain.NICID]int) error {
	rows, err := s.db.QueryContext(ctx, `SELECT allocation.id, allocation.network_id,
		allocation.prefix_id, allocation.nic_id, allocation.requested_units,
		allocation.lifecycle, allocation.reservation_operation_id, allocation.created_at,
		allocation.activated_at, allocation.released_at, unit.unit_prefix,
		masklen(unit.unit_prefix), COUNT(assignment.id)
		FROM ipv4_block_allocations allocation
		JOIN server_nics nic ON nic.id = allocation.nic_id
		JOIN ipv4_block_allocation_units unit ON unit.allocation_id = allocation.id
		  AND unit.released_at IS NULL
		LEFT JOIN ip_assignments assignment
		  ON assignment.ipv4_block_allocation_id = allocation.id
		 AND assignment.lifecycle <> 'released'
		 AND assignment.address <<= unit.unit_prefix
		WHERE nic.server_id = ? AND allocation.lifecycle <> 'released'
		GROUP BY allocation.id, allocation.network_id, allocation.prefix_id,
			allocation.nic_id, allocation.requested_units, allocation.lifecycle,
			allocation.reservation_operation_id, allocation.created_at,
			allocation.activated_at, allocation.released_at,
			unit.unit_prefix, masklen(unit.unit_prefix)
		ORDER BY allocation.nic_id, allocation.id, unit.unit_prefix`, serverID)
	if err != nil {
		return err
	}
	defer rows.Close()
	type blockLocation struct {
		nic   int
		block int
	}
	locations := make(map[string]blockLocation)
	for rows.Next() {
		var id, prefixID string
		var networkID domain.NetworkID
		var nicID domain.NICID
		var requested, bits int
		var lifecycle domain.AllocationLifecycle
		var operationID domain.OperationID
		var createdAt time.Time
		var activatedAt, releasedAt sql.NullTime
		var unitRaw []byte
		var active uint64
		if err := rows.Scan(&id, &networkID, &prefixID, &nicID, &requested,
			&lifecycle, &operationID, &createdAt, &activatedAt, &releasedAt,
			&unitRaw, &bits, &active); err != nil {
			return err
		}
		unitAddress, ok := parseDBAddress(unitRaw)
		nicIndex, exists := byNIC[nicID]
		if !ok || !unitAddress.Is4() || bits != 24 || !exists || requested < 1 || requested > 4 || active > 253 {
			return fmt.Errorf("stored IPv4 block allocation is invalid")
		}
		location, exists := locations[id]
		if !exists {
			block := domain.IPv4BlockAllocation{
				ID: id, NetworkID: networkID, PrefixID: prefixID, NICID: nicID,
				RequestedUnits: uint8(requested), Lifecycle: lifecycle,
				ReservationOperationID: operationID, Units: []domain.IPv4BlockUnit{},
				OriginalAddressCount: uint16(requested) * 253,
			}
			block.CreatedAt, err = readTime(createdAt)
			if err == nil {
				block.ActivatedAt, err = timePtr(activatedAt)
			}
			if err == nil {
				block.ReleasedAt, err = timePtr(releasedAt)
			}
			if err != nil {
				return err
			}
			details[nicIndex].IPv4Blocks = append(details[nicIndex].IPv4Blocks, block)
			location = blockLocation{nic: nicIndex, block: len(details[nicIndex].IPv4Blocks) - 1}
			locations[id] = location
		}
		block := &details[location.nic].IPv4Blocks[location.block]
		unit := netip.PrefixFrom(unitAddress.Unmap(), 24).Masked()
		block.Units = append(block.Units, domain.IPv4BlockUnit{
			Prefix: unit, Gateway: ipv4UnitAddress(unit, 1), ActiveAddressCount: uint16(active),
		})
		block.ActiveAddressCount += uint16(active)
	}
	return rows.Err()
}

func (s *Platform) loadServerNICDelegations(ctx context.Context, serverID domain.ServerID,
	details []domain.ServerNICDetail, byNIC map[domain.NICID]int) error {
	rows, err := s.db.QueryContext(ctx, `SELECT delegation.id, delegation.network_id,
		delegation.prefix_id, delegation.nic_id, delegation.prefix,
		masklen(delegation.prefix), delegation.lifecycle,
		delegation.reservation_operation_id, delegation.created_at,
		delegation.activated_at, delegation.released_at
		FROM prefix_delegations delegation
		JOIN server_nics nic ON nic.id = delegation.nic_id
		WHERE nic.server_id = ? AND delegation.lifecycle <> 'released'
		ORDER BY nic.device_index, delegation.prefix`, serverID)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var item domain.PrefixDelegation
		var raw []byte
		var bits int
		var createdAt time.Time
		var activatedAt, releasedAt sql.NullTime
		if err := rows.Scan(&item.ID, &item.NetworkID, &item.PrefixID, &item.NICID,
			&raw, &bits, &item.Lifecycle, &item.ReservationOperationID,
			&createdAt, &activatedAt, &releasedAt); err != nil {
			return err
		}
		address, ok := parseDBAddress(raw)
		index, exists := byNIC[item.NICID]
		if !ok || !address.Is6() || address.Is4In6() || bits < 0 || bits > 128 || !exists {
			return fmt.Errorf("stored Server prefix delegation is invalid")
		}
		item.Prefix = netip.PrefixFrom(address, bits).Masked()
		item.CreatedAt, err = readTime(createdAt)
		if err == nil {
			item.ActivatedAt, err = timePtr(activatedAt)
		}
		if err == nil {
			item.ReleasedAt, err = timePtr(releasedAt)
		}
		if err != nil {
			return err
		}
		details[index].Delegations = append(details[index].Delegations, item)
	}
	return rows.Err()
}

// ListServerNICAddresses returns one stable address page. Block filtering keeps
// ordinary NIC pages bounded while still allowing direct address lookup.
func (s *Platform) ListServerNICAddresses(ctx context.Context, serverID domain.ServerID,
	nicID domain.NICID, blockID, after, query string, limit int) ([]domain.ServerNICAddress, error) {
	if serverID == "" || nicID == "" || len(blockID) > 160 || limit < 1 || limit > 200 || len(query) > 64 {
		return nil, fmt.Errorf("%w: Server NIC address page is invalid", ErrInvalid)
	}
	if after != "" {
		address, err := netip.ParseAddr(after)
		if err != nil || !address.Is4() && !address.Is6() {
			return nil, fmt.Errorf("%w: Server NIC address cursor is invalid", ErrInvalid)
		}
		after = address.Unmap().String()
	}
	if query != "" {
		if strings.TrimSpace(query) != query || strings.ContainsAny(query, "%_") {
			return nil, fmt.Errorf("%w: Server NIC address query is invalid", ErrInvalid)
		}
	}
	var statement strings.Builder
	statement.WriteString(serverNICAddressSelect + `
		WHERE nic.id = ? AND nic.server_id = ? AND nic.lifecycle <> 'released'
		  AND assignment.lifecycle <> 'released'`)
	arguments := []any{nicID, serverID}
	if blockID != "" {
		statement.WriteString(` AND assignment.ipv4_block_allocation_id = ?`)
		arguments = append(arguments, blockID)
	}
	if after != "" {
		statement.WriteString(` AND assignment.address > CAST(? AS inet)`)
		arguments = append(arguments, after)
	}
	if query != "" {
		statement.WriteString(` AND host(assignment.address) LIKE ?`)
		arguments = append(arguments, query+"%")
	}
	statement.WriteString(` ORDER BY assignment.address LIMIT ?`)
	arguments = append(arguments, limit)
	rows, err := s.db.QueryContext(ctx, statement.String(), arguments...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := make([]domain.ServerNICAddress, 0, limit)
	for rows.Next() {
		item, err := scanServerNICAddress(rows)
		if err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return items, rows.Err()
}

// ListServerMedia returns current catalog ISO assignments without exposing
// Host paths or backend object identities.
func (s *Platform) ListServerMedia(ctx context.Context, serverID domain.ServerID) ([]domain.ServerMediaAssignment, error) {
	if serverID == "" {
		return nil, fmt.Errorf("%w: Server ID is required", ErrInvalid)
	}
	rows, err := s.db.QueryContext(ctx, `SELECT media.id, media.slot, media.state,
		copy.storage_pool_id, copy.storage_location_id, copy.state, media.created_at, media.mounted_at,
		image.id, image.name, image.kind, COALESCE(image.subscription_id, ''), image.enabled,
		image.lifecycle, image.created_at, image.updated_at,
		revision.id, revision.image_id, revision.revision_number, revision.digest,
		revision.size_bytes, revision.format, revision.contract_json,
		revision.created_at, revision.created_by, revision.retired_at
		FROM server_media_assignments media
		JOIN image_copies copy ON copy.id = media.image_copy_id
		JOIN image_revisions revision ON revision.id = copy.revision_id
		JOIN catalog_images image ON image.id = revision.image_id
		WHERE media.server_id = ? AND media.state NOT IN ('ejected', 'failed')
		ORDER BY media.slot, media.created_at`, serverID)
	if err != nil {
		return nil, fmt.Errorf("list Server media: %w", err)
	}
	defer rows.Close()
	items := make([]domain.ServerMediaAssignment, 0, 4)
	for rows.Next() {
		var item domain.ServerMediaAssignment
		var poolID, locationID sql.NullString
		var assignmentCreated, imageCreated, imageUpdated, revisionCreated time.Time
		var mounted sql.NullTime
		var retired sql.NullTime
		var size databaseBytes
		var contract string
		if err := rows.Scan(&item.AssignmentID, &item.Slot, &item.State,
			&poolID, &locationID, &item.CopyState, &assignmentCreated, &mounted,
			&item.Image.ID, &item.Image.Name, &item.Image.Kind, &item.Image.SubscriptionID, &item.Image.Enabled,
			&item.Image.Lifecycle, &imageCreated, &imageUpdated,
			&item.ImageRevision.ID, &item.ImageRevision.ImageID, &item.ImageRevision.Number,
			&item.ImageRevision.Digest, &size, &item.ImageRevision.Format, &contract,
			&revisionCreated, &item.ImageRevision.CreatedBy, &retired); err != nil {
			return nil, err
		}
		item.Storage, err = scannedStorageRef(poolID, locationID)
		if err != nil {
			return nil, err
		}
		item.CreatedAt, err = readTime(assignmentCreated)
		if err != nil {
			return nil, err
		}
		item.MountedAt, err = timePtr(mounted)
		if err != nil {
			return nil, err
		}
		item.Image.CreatedAt, err = readTime(imageCreated)
		if err != nil {
			return nil, err
		}
		item.Image.UpdatedAt, err = readTime(imageUpdated)
		if err != nil {
			return nil, err
		}
		item.ImageRevision.SizeBytes, err = readDBBytes(size)
		if err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(contract), &item.ImageRevision.Contract); err != nil {
			return nil, fmt.Errorf("decode stored Image contract: %w", err)
		}
		if err := item.ImageRevision.Contract.Validate(item.ImageRevision.Format); err != nil {
			return nil, fmt.Errorf("stored Image contract is invalid: %w", err)
		}
		item.ImageRevision.CreatedAt, err = readTime(revisionCreated)
		if err != nil {
			return nil, err
		}
		item.ImageRevision.RetiredAt, err = timePtr(retired)
		if err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return items, rows.Err()
}

// ListServerMediaOptions returns allowed platform ISO revisions. A missing
// Provider copy is materialized lazily when the mount Operation is created.
func (s *Platform) ListServerMediaOptions(ctx context.Context, serverID domain.ServerID,
	planRevisionID domain.PlanRevisionID, after domain.ImageRevisionID,
	limit int) ([]domain.ServerMediaOption, error) {
	if serverID == "" || planRevisionID == "" {
		return nil, fmt.Errorf("%w: Server and Plan revision are required", ErrInvalid)
	}
	if limit < 1 || limit > 200 {
		return nil, fmt.Errorf("%w: Server media option page size is invalid", ErrInvalid)
	}
	rows, err := s.db.QueryContext(ctx, `SELECT image.id, image.name, revision.id,
		revision.revision_number, revision.size_bytes
		FROM server_bindings binding
		JOIN plan_revisions plan_revision ON plan_revision.id = ?
		JOIN image_revisions revision ON revision.retired_at IS NULL
		JOIN catalog_images image ON image.id = revision.image_id
		WHERE binding.server_id = ? AND binding.unbound_at IS NULL
		  AND revision.id > ?
		  AND revision.format = 'iso' AND revision.retired_at IS NULL
		  AND (image.subscription_id IS NULL OR image.current_revision_id = revision.id)
		  AND revision.contract_json ->> 'purpose' = 'install_media'
		  AND image.kind = 'install_media' AND image.lifecycle = 'active' AND image.enabled = TRUE
		  AND EXISTS (SELECT 1 FROM jsonb_array_elements_text(plan_revision.spec_json #> '{media,allowed_image_ids}') AS allowed(value)
		    WHERE allowed.value = image.id)
		  AND (EXISTS (SELECT 1 FROM image_revision_sources source WHERE source.revision_id = revision.id)
		    OR EXISTS (SELECT 1 FROM image_copies copy
		      LEFT JOIN storage_pools pool ON pool.id = copy.storage_pool_id
		      LEFT JOIN storage_locations location ON location.id = copy.storage_location_id
		      WHERE copy.revision_id = revision.id AND copy.state = 'ready' AND (
		        (binding.backend_kind = 'native_qemu' AND copy.backend_kind = 'native_media'
		          AND location.lifecycle = 'active' AND location.provider_id = binding.provider_id
		          AND location.host_id = binding.host_id)
		        OR (binding.backend_kind = 'pve_qemu' AND copy.backend_kind = 'pve_media'
		          AND pool.lifecycle = 'active' AND pool.provider_id = binding.provider_id
		          AND (pool.shared = TRUE OR pool.host_id = binding.host_id)))))
		ORDER BY revision.id LIMIT ?`, planRevisionID, serverID, after, limit)
	if err != nil {
		return nil, fmt.Errorf("list Server media options: %w", err)
	}
	defer rows.Close()
	items := make([]domain.ServerMediaOption, 0, limit)
	for rows.Next() {
		var item domain.ServerMediaOption
		var size databaseBytes
		if err := rows.Scan(&item.ImageID, &item.ImageName, &item.RevisionID,
			&item.Revision, &size); err != nil {
			return nil, err
		}
		item.SizeBytes, err = readDBBytes(size)
		if err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return items, rows.Err()
}
