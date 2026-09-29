package store

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/netip"
	"slices"
	"time"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/nodeproto"
)

// ErrPVEMigrationNetwork identifies a missing or ambiguous destination Network.
var ErrPVEMigrationNetwork = fmt.Errorf("%w: target PVE Host needs one Network matching the NIC bridge, VLAN and address families", ErrConflict)

// ErrPVEMigrationIPChange requires consent before assigning replacement addresses.
var ErrPVEMigrationIPChange = fmt.Errorf("%w: target PVE Network needs replacement IP addresses", ErrConflict)

// ErrPVEMigrationIPChangeOffline requires a stopped Guest to apply replacement addresses.
var ErrPVEMigrationIPChangeOffline = fmt.Errorf("%w: PVE migration with replacement IP addresses requires a stopped Guest", ErrConflict)

// ErrPVEMigrationIPChangeUnsupported identifies an unavailable managed guest networking path.
var ErrPVEMigrationIPChangeUnsupported = fmt.Errorf("%w: the target cannot apply managed PVE Guest network changes", ErrConflict)

// ErrNativeMigrationIPChange asks for confirmation before rewriting a Native guest's network.
var ErrNativeMigrationIPChange = fmt.Errorf("%w: target Native Network needs replacement IP addresses", ErrConflict)

func (plan migrationNICPlan) changesAddresses() bool {
	return plan.IPv4PrefixID != "" || plan.IPv6PrefixID != ""
}

type migrationSourceNIC struct {
	id        domain.NICID
	network   domain.NetworkID
	bridge    string
	vlan      sql.NullInt64
	addresses migrationAddressSet
}

type migrationNetworkDemand struct {
	nics []int
	ipv4 int
	ipv6 int
}

func (tx *PlatformTx) migrationSourceNICs(ctx context.Context, current domain.ServerBinding, cross bool) ([]migrationSourceNIC, error) {
	rows, err := tx.rw.QueryContext(ctx, `SELECT nic.id, nic.network_id, placement.bridge_name, placement.vlan_id
		FROM server_nics nic LEFT JOIN nic_placements placement ON placement.nic_id = nic.id
		  AND placement.network_id = nic.network_id AND placement.host_id = ?
		  AND placement.binding_generation = ? AND placement.state IN ('active', 'uncertain')
		WHERE nic.server_id = ? AND nic.lifecycle = 'active' ORDER BY nic.device_index`,
		current.HostID, current.Generation, current.ServerID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var nics []migrationSourceNIC
	for rows.Next() {
		var nic migrationSourceNIC
		var bridge sql.NullString
		if err := rows.Scan(&nic.id, &nic.network, &bridge, &nic.vlan); err != nil {
			return nil, err
		}
		if !cross && !bridge.Valid {
			return nil, fmt.Errorf("%w: current NIC %s has no placement", ErrConflict, nic.id)
		}
		nic.bridge = bridge.String
		nics = append(nics, nic)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	if len(nics) == 0 || cross && len(nics) > 8 {
		return nil, fmt.Errorf("%w: migration NIC set is incomplete", ErrConflict)
	}
	for i := range nics {
		nics[i].addresses, err = tx.migrationSourceAddresses(ctx, nics[i].id, current.Native != nil && !cross)
		if err != nil {
			return nil, err
		}
	}
	return nics, nil
}

func migrationNetworks(nics []migrationSourceNIC) []*migrationNetworkDemand {
	var networks []*migrationNetworkDemand
	byNetwork := make(map[domain.NetworkID]*migrationNetworkDemand)
	for i, nic := range nics {
		addresses := nic.addresses
		group := byNetwork[nic.network]
		if group == nil {
			group = &migrationNetworkDemand{}
			byNetwork[nic.network] = group
			networks = append(networks, group)
		}
		group.nics = append(group.nics, i)
		group.ipv4 += len(addresses.ipv4)
		if addresses.ipv6.IsValid() {
			group.ipv6++
		}
	}
	// Allocate dual-stack networks first and unaddressed networks last.
	// Keep the original device order within each network and in the result.
	families := func(group *migrationNetworkDemand) int {
		if group.ipv4 != 0 && group.ipv6 != 0 {
			return 2
		}
		return min(1, group.ipv4+group.ipv6)
	}
	slices.SortStableFunc(networks, func(a, b *migrationNetworkDemand) int {
		return cmp.Or(cmp.Compare(families(b), families(a)), cmp.Compare(b.ipv4, a.ipv4), cmp.Compare(b.ipv6, a.ipv6))
	})
	return networks
}

// Each source network moves as a unit. Distinct networks cannot collapse
// onto one destination or lose isolation via two aliases of the same bridge.
func (tx *PlatformTx) planPlacementNICs(ctx context.Context, current domain.ServerBinding, target domain.Host,
	allowIPChange bool, freshAfter time.Time) ([]migrationNICPlan, error) {
	native := target.Profile == domain.NodeProfileNativeQEMU
	cross := native != (current.Native != nil)
	nics, err := tx.migrationSourceNICs(ctx, current, cross)
	if err != nil {
		return nil, err
	}
	plans := make([]migrationNICPlan, len(nics))
	for _, group := range migrationNetworks(nics) {
		source := nics[group.nics[0]]
		var candidates []domain.NetworkID
		if cross {
			candidates, err = tx.crossMigrationNetworkCandidates(ctx, target, source.network)
		} else {
			candidates, err = tx.placementNetworks(ctx, current.ProviderID, target, source.network, source.bridge, source.vlan)
		}
		if err != nil {
			return nil, err
		}
		best := 2*len(group.nics) + 1
		bestBridge := false
		var selected []migrationNICPlan
		ambiguous := false
	targets:
		for _, candidate := range candidates {
			placement, err := resolveNetworkPlacement(ctx, tx.rw, candidate, target.ID, native)
			if errors.Is(err, ErrConflict) {
				continue
			}
			if err != nil {
				return nil, err
			}
			if (native || cross) && (placement.ObservedAt.Before(freshAfter) || placement.ObservedAt.After(tx.now.Add(time.Minute))) {
				continue
			}
			var vlan sql.NullInt64
			if placement.VLANID != nil {
				vlan = sql.NullInt64{Int64: int64(*placement.VLANID), Valid: true}
			}
			for i, prior := range plans {
				if prior.DestinationNetwork == candidate || prior.Bridge == placement.Bridge && prior.VLANID == vlan &&
					(nics[i].bridge != source.bridge || nics[i].vlan != source.vlan) {
					continue targets
				}
			}
			next := slices.Clone(plans)
			cost := 0
			for _, index := range group.nics {
				nic := nics[index]
				addresses := nic.addresses
				if !cross {
					addresses, err = tx.replacementAddresses(ctx, nic.id, candidate, target.AvailabilityZoneID, addresses)
					if err != nil {
						return nil, err
					}
					if addresses.delegated && addresses.ipv6.IsValid() {
						continue targets
					}
				}
				plan, err := tx.migrationTargetPrefixes(ctx, candidate, target.AvailabilityZoneID, addresses, next, cross && !allowIPChange)
				if err != nil {
					return nil, err
				}
				if !plan.matchesIPv4() {
					continue targets
				}
				if !plan.matchesIPv6() {
					if !cross || !allowIPChange {
						continue targets
					}
					cost++
				}
				if !cross && plan.IPv4PrefixID != "" {
					cost++
				}
				if !cross && plan.IPv6PrefixID != "" {
					cost++
				}
				plan.NICID, plan.SourceNetworkID = nic.id, nic.network
				plan.Bridge, plan.Revision, plan.VLANID = placement.Bridge, placement.Revision, vlan
				next[index] = plan
			}
			if cross && cost == 0 {
				selected = next
				break
			}
			sameBridge := !cross && placement.Bridge == source.bridge
			if cost < best || cost == best && sameBridge && !bestBridge {
				selected, best, bestBridge, ambiguous = next, cost, sameBridge, false
			} else if !cross && cost == best && sameBridge == bestBridge {
				ambiguous = true
			}
		}
		switch {
		case cross && selected == nil:
			return nil, fmt.Errorf("capability_missing: target Host has no compatible address pool for NIC %s", source.id)
		case !cross && native && (selected == nil || ambiguous || !allowIPChange && best != 0):
			return nil, fmt.Errorf("%w: Native Network %s requires one compatible target Network with usable IP pools", ErrConflict, source.network)
		case selected == nil || ambiguous:
			return nil, fmt.Errorf("%w: no unique match for Network %s on %s", ErrPVEMigrationNetwork, source.network, source.bridge)
		case !cross && best != 0 && !allowIPChange:
			return nil, ErrPVEMigrationIPChange
		}
		plans = selected
	}
	return plans, nil
}

func (tx *PlatformTx) placementNetworks(ctx context.Context, sourceProvider domain.ProviderID, target domain.Host,
	sourceNetwork domain.NetworkID, bridge string, vlan sql.NullInt64) ([]domain.NetworkID, error) {
	rows, err := tx.rw.QueryContext(ctx, `SELECT network.id FROM networks source
		JOIN network_host_bindings binding ON binding.host_id = ? AND (? OR binding.bridge_name = ?)
		JOIN networks network ON network.id = binding.network_id AND network.provider_id = ?
		LEFT JOIN pve_network_inventory inventory ON inventory.provider_id = network.provider_id
		  AND inventory.host_id = binding.host_id AND inventory.interface_name = binding.bridge_name
		WHERE source.id = ? AND source.provider_id = ? AND source.lifecycle = 'active' AND source.migration
		  AND network.lifecycle = 'active' AND network.migration AND network.kind = source.kind
		  AND network.topology = source.topology AND network.vlan_id IS NOT DISTINCT FROM ?
		  AND network.counts_toward_allowance = source.counts_toward_allowance AND network.metering = source.metering
		  AND network.anti_spoofing = source.anti_spoofing AND network.firewall = source.firewall
		  AND network.reverse_dns_provider_id IS NOT DISTINCT FROM source.reverse_dns_provider_id
		  AND (? OR (inventory.active AND inventory.interface_kind = 'bridge'
		  AND ((network.vlan_id IS NULL AND network.topology <> 'vlan_trunk') OR inventory.vlan_aware)))
		ORDER BY network.id`, target.ID, target.Profile == domain.NodeProfileNativeQEMU, bridge, target.ProviderID,
		sourceNetwork, sourceProvider, nullableSQLInt64(vlan), target.Profile == domain.NodeProfileNativeQEMU)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var networks []domain.NetworkID
	for rows.Next() {
		var id domain.NetworkID
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		networks = append(networks, id)
	}
	return networks, rows.Err()
}

func (tx *PlatformTx) replacementAddresses(ctx context.Context, nicID domain.NICID, networkID domain.NetworkID,
	zoneID domain.AvailabilityZoneID, addresses migrationAddressSet) (migrationAddressSet, error) {
	var ipv4, ipv6 bool
	err := tx.rw.QueryRowContext(ctx, `SELECT COALESCE(bool_or(family(assignment.address) = 4), false),
		COALESCE(bool_or(family(assignment.address) = 6), false)
		FROM (SELECT prefix_id, address FROM ip_assignments WHERE nic_id = ? AND lifecycle = 'active'
			UNION ALL SELECT prefix_id, prefix::inet FROM prefix_delegations WHERE nic_id = ? AND lifecycle = 'active') assignment
		  WHERE NOT EXISTS (SELECT 1 FROM network_prefix_options target
		    WHERE target.id = assignment.prefix_id AND target.network_id = ?
		      AND target.availability_zone_id = ? AND target.deleted_at IS NULL)`, nicID, nicID, networkID, zoneID).Scan(&ipv4, &ipv6)
	if !ipv4 {
		addresses.ipv4, addresses.ipv4Units = nil, nil
	}
	if !ipv6 {
		addresses.ipv6 = netip.Prefix{}
	}
	return addresses, err
}

func placementNetworkResources(resources []domain.ResourceRef, nics []migrationNICPlan) []domain.ResourceRef {
	seen := make(map[domain.NetworkID]struct{}, len(nics))
	for _, nic := range nics {
		for _, id := range [...]domain.NetworkID{nic.SourceNetworkID, nic.DestinationNetwork} {
			if _, exists := seen[id]; !exists {
				seen[id] = struct{}{}
				resources = append(resources, domain.ResourceRef{Kind: domain.ResourceKindNetwork, ID: string(id)})
			}
		}
	}
	return resources
}

func (tx *PlatformTx) switchPlacementNetworks(ctx context.Context, intent domain.BindingIntent,
	observed []nodeproto.PVEImportNIC) error {
	operationID := intent.OperationID
	rows, err := tx.rw.QueryContext(ctx, `SELECT nic.id, nic.network_id, target.network_id, nic.device_index,
		nic.mac::text, target.bridge_name, target.vlan_id, nic.firewall_enabled
		FROM server_nics nic JOIN nic_placements target ON target.nic_id = nic.id
		  AND target.operation_id = ? AND target.host_id = ? AND target.binding_generation = ?
		  AND target.state IN ('reserved', 'uncertain')
		JOIN networks network ON network.id = target.network_id AND network.provider_id = ? AND network.lifecycle = 'active'
		JOIN network_host_bindings binding ON binding.network_id = network.id AND binding.host_id = target.host_id
		  AND binding.bridge_name = target.bridge_name
		WHERE nic.server_id = ? AND nic.lifecycle = 'active' ORDER BY nic.device_index`,
		operationID, intent.HostID, intent.Generation, intent.ProviderID, intent.ServerID)
	if err != nil {
		return err
	}
	defer rows.Close()
	type networkSwitch struct {
		nicID domain.NICID
		from  domain.NetworkID
		to    domain.NetworkID
	}
	moves := make([]networkSwitch, 0, len(observed))
	actualNICs := make(map[uint8]nodeproto.PVEImportNIC, len(observed))
	for _, nic := range observed {
		actualNICs[nic.DeviceIndex] = nic
	}
	for rows.Next() {
		var move networkSwitch
		var deviceIndex uint8
		var mac, bridge string
		var vlan *uint16
		var firewall bool
		if err := rows.Scan(&move.nicID, &move.from, &move.to, &deviceIndex, &mac, &bridge, &vlan, &firewall); err != nil {
			return err
		}
		actual, exists := actualNICs[deviceIndex]
		if intent.BackendKind != domain.ServerKindNativeQEMU && (!exists || actual.Firewall != firewall ||
			actual.MAC != mac || actual.Bridge != bridge || !sameOptionalUint16(actual.VLANID, vlan)) {
			return fmt.Errorf("%w: migrated NIC %d differs from its destination placement", ErrConflict, deviceIndex)
		}
		moves = append(moves, move)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if err := rows.Close(); err != nil {
		return err
	}
	if len(moves) == 0 || intent.BackendKind != domain.ServerKindNativeQEMU && len(moves) != len(observed) {
		return fmt.Errorf("%w: migrated NIC set differs from its destination placement", ErrConflict)
	}
	for _, move := range moves {
		if err := tx.movePlacementAddresses(ctx, operationID, move.nicID, move.from, move.to); err != nil {
			return err
		}
		result, err := tx.rw.ExecContext(ctx, `UPDATE server_nics SET network_id = ? WHERE id = ? AND network_id = ?`,
			move.to, move.nicID, move.from)
		if err != nil {
			return dbError(err)
		}
		if err := requireChanged(result); err != nil {
			return fmt.Errorf("%w: migrated NIC changed before switching its Network", ErrConflict)
		}
	}
	return nil
}

func (tx *PlatformTx) movePlacementAddresses(ctx context.Context, operationID domain.OperationID,
	nicID domain.NICID, source, target domain.NetworkID) error {
	var hasReplacement bool
	if err := tx.rw.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM ip_assignments
		WHERE nic_id = ? AND network_id = ? AND reservation_operation_id = ? AND lifecycle = 'reserved')`,
		nicID, target, operationID).Scan(&hasReplacement); err != nil {
		return err
	}
	if hasReplacement {
		if err := tx.ActivateNICReaddress(ctx, operationID, nicID); err != nil {
			return err
		}
	}
	// A shared pool keeps the original assignment, allocation and PTR identities.
	if _, err := tx.rw.ExecContext(ctx, `UPDATE ip_assignments SET network_id = ?
		WHERE nic_id = ? AND network_id = ? AND lifecycle = 'active'`, target, nicID, source); err != nil {
		return dbError(err)
	}
	if _, err := tx.rw.ExecContext(ctx, `UPDATE prefix_delegations SET network_id = ?
		WHERE nic_id = ? AND network_id = ? AND lifecycle = 'active'`, target, nicID, source); err != nil {
		return dbError(err)
	}
	_, err := tx.rw.ExecContext(ctx, `UPDATE ipv4_block_allocations SET network_id = ?
		WHERE nic_id = ? AND network_id = ? AND lifecycle = 'active'`, target, nicID, source)
	return dbError(err)
}
