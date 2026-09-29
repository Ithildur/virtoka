package store

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	randv2 "math/rand/v2"
	"net"
	"net/netip"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/Ithildur/virtoka/internal/domain"
)

var bridgeNamePattern = regexp.MustCompile(`^[A-Za-z0-9_.:-]{1,32}$`)

// NetworkCreate defines one Provider-scoped network domain.
type NetworkCreate struct {
	ProviderID            domain.ProviderID
	Name                  string
	Kind                  domain.NetworkKind
	Topology              domain.NetworkTopology
	VLANID                *uint16
	DNS                   []netip.Addr
	CountsTowardAllowance bool
	Capabilities          domain.NetworkCapabilities
	ReverseDNSProviderID  string
}

// CreateNetwork persists an active network with canonical DNS addresses.
func (tx *PlatformTx) CreateNetwork(ctx context.Context, input NetworkCreate) (domain.Network, error) {
	if err := validateDisplayName(input.Name, "network name"); err != nil {
		return domain.Network{}, err
	}
	if input.Kind != domain.NetworkKindPublic && input.Kind != domain.NetworkKindPrivate &&
		input.Kind != domain.NetworkKindManagement && input.Kind != domain.NetworkKindTransfer {
		return domain.Network{}, fmt.Errorf("%w: network kind is invalid", ErrInvalid)
	}
	if input.Topology != domain.NetworkTopologyBridge && input.Topology != domain.NetworkTopologyRouted &&
		input.Topology != domain.NetworkTopologyVLANTrunk {
		return domain.Network{}, fmt.Errorf("%w: network topology is invalid", ErrInvalid)
	}
	if input.VLANID != nil && (*input.VLANID == 0 || *input.VLANID > 4094) {
		return domain.Network{}, fmt.Errorf("%w: VLAN ID must be between 1 and 4094", ErrInvalid)
	}
	if input.Topology == domain.NetworkTopologyVLANTrunk && input.VLANID != nil {
		return domain.Network{}, fmt.Errorf("%w: VLAN trunk cannot fix one VLAN ID", ErrInvalid)
	}
	if input.CountsTowardAllowance && !input.Capabilities.Metering {
		return domain.Network{}, fmt.Errorf("%w: Network traffic cannot count toward an allowance without metering", ErrInvalid)
	}
	provider, err := tx.GetProvider(ctx, input.ProviderID)
	if err != nil {
		return domain.Network{}, err
	}
	if provider.State != domain.ProviderStateActive {
		return domain.Network{}, fmt.Errorf("%w: Provider is not active", ErrConflict)
	}
	if input.Topology == domain.NetworkTopologyRouted && provider.Kind != domain.ProviderKindNativeQEMU {
		return domain.Network{}, fmt.Errorf("%w: routed Networks require Native", ErrInvalid)
	}
	if input.ReverseDNSProviderID != "" {
		var available bool
		if err := tx.rw.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM reverse_dns_providers
			WHERE id = ? AND lifecycle = 'active')`, input.ReverseDNSProviderID).Scan(&available); err != nil {
			return domain.Network{}, err
		}
		if !available {
			return domain.Network{}, fmt.Errorf("%w: reverse DNS Provider is unavailable", ErrInvalid)
		}
	}
	dns, rawDNS, err := canonicalDNS(input.DNS)
	if err != nil {
		return domain.Network{}, err
	}
	id, err := newID("network")
	if err != nil {
		return domain.Network{}, err
	}
	now := databaseTime(tx.now)
	_, err = tx.rw.ExecContext(ctx, `INSERT INTO networks (
		id, provider_id, name, kind, topology, vlan_id, dns_json, counts_toward_allowance,
		anti_spoofing, firewall, migration, metering, reverse_dns_provider_id,
		lifecycle, created_at, updated_at
	) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 'active', ?, ?)`,
		id, input.ProviderID, input.Name, input.Kind, input.Topology, nullableUint16(input.VLANID), rawDNS,
		input.CountsTowardAllowance, input.Capabilities.AntiSpoofing, input.Capabilities.Firewall,
		input.Capabilities.Migration, input.Capabilities.Metering, nullString(input.ReverseDNSProviderID),
		now, now)
	if err != nil {
		return domain.Network{}, dbError(err)
	}
	return domain.Network{
		ID: domain.NetworkID(id), ProviderID: input.ProviderID, Name: input.Name,
		Kind: input.Kind, Topology: input.Topology, VLANID: input.VLANID, DNS: dns, CountsTowardAllowance: input.CountsTowardAllowance,
		Capabilities: input.Capabilities, ReverseDNSProviderID: input.ReverseDNSProviderID,
		Lifecycle: domain.ResourceLifecycleActive, CreatedAt: tx.now, UpdatedAt: tx.now,
	}, nil
}

// SetIPGroupAvailabilityZone moves an unused pool without leaving cross-zone references.
func (tx *PlatformTx) SetIPGroupAvailabilityZone(ctx context.Context, ipGroupID string,
	zoneID domain.AvailabilityZoneID) (domain.NetworkPrefix, error) {
	if _, err := tx.GetAvailabilityZone(ctx, zoneID); err != nil {
		return domain.NetworkPrefix{}, err
	}
	var locked string
	if err := tx.rw.QueryRowContext(ctx, `SELECT id FROM network_prefixes
		WHERE id = ? AND deleted_at IS NULL FOR UPDATE`, ipGroupID).Scan(&locked); err != nil {
		if errorsIsNoRows(err) {
			return domain.NetworkPrefix{}, ErrNotFound
		}
		return domain.NetworkPrefix{}, err
	}
	prefix, err := tx.GetIPGroup(ctx, ipGroupID)
	if err != nil {
		return domain.NetworkPrefix{}, err
	}
	if prefix.AvailabilityZoneID == zoneID {
		return prefix, nil
	}
	if err := tx.requireUnusedNetworkPrefix(ctx, ipGroupID); err != nil {
		return domain.NetworkPrefix{}, err
	}
	if _, err := tx.rw.ExecContext(ctx, `UPDATE network_prefixes SET availability_zone_id = ?
		WHERE id = ?`, zoneID, ipGroupID); err != nil {
		return domain.NetworkPrefix{}, dbError(err)
	}
	prefix.AvailabilityZoneID = zoneID
	return prefix, nil
}

// SetIPGroupAddressAssignmentMode changes which allocator owns an idle IPv4
// address pool. Prefix locking serializes the change with address reservation.
func (tx *PlatformTx) SetIPGroupAddressAssignmentMode(ctx context.Context, ipGroupID string,
	mode domain.AddressAssignmentMode) (domain.NetworkPrefix, error) {
	if mode != domain.AddressAssignmentIndividual && mode != domain.AddressAssignmentWhole24 {
		return domain.NetworkPrefix{}, fmt.Errorf("%w: IPv4 assignment mode is invalid", ErrInvalid)
	}
	group, err := scanNetworkPrefix(tx.rw.QueryRowContext(ctx, networkPrefixSelect+`
		WHERE deleted_at IS NULL AND id = ? ORDER BY network_id LIMIT 1 FOR UPDATE`, ipGroupID))
	if errorsIsNoRows(err) {
		return domain.NetworkPrefix{}, ErrNotFound
	}
	if err != nil {
		return domain.NetworkPrefix{}, err
	}
	if group.Family != 4 || group.AllocationMode != domain.IPAllocationAddress {
		return domain.NetworkPrefix{}, fmt.Errorf("%w: assignment mode applies only to IPv4 address pools", ErrInvalid)
	}
	if bits := group.Prefix.Bits(); mode == domain.AddressAssignmentWhole24 && (bits < 18 || bits > 24) {
		return domain.NetworkPrefix{}, fmt.Errorf("%w: IPv4 pool must contain one to 64 /24 units", ErrInvalid)
	}
	if group.AddressAssignmentMode == mode {
		return group, nil
	}
	var inUse bool
	if err := tx.rw.QueryRowContext(ctx, `SELECT
		EXISTS (SELECT 1 FROM ip_assignments
			WHERE prefix_id = ? AND lifecycle <> 'released')
		OR EXISTS (SELECT 1 FROM ipv4_block_allocations
			WHERE prefix_id = ? AND lifecycle <> 'released')`, ipGroupID, ipGroupID).Scan(&inUse); err != nil {
		return domain.NetworkPrefix{}, err
	}
	if inUse {
		return domain.NetworkPrefix{}, fmt.Errorf("%w: IP group has current allocations", ErrConflict)
	}
	if _, err := tx.rw.ExecContext(ctx, `UPDATE network_prefixes SET address_assignment_mode = ? WHERE id = ?`,
		mode, ipGroupID); err != nil {
		return domain.NetworkPrefix{}, dbError(err)
	}
	if _, err := tx.rw.ExecContext(ctx, `UPDATE network_ip_reservations SET released_at = ?
		WHERE prefix_id = ? AND created_by = 'system' AND released_at IS NULL`, tx.now, ipGroupID); err != nil {
		return domain.NetworkPrefix{}, dbError(err)
	}
	if err := tx.ensureSystemIPReservations(ctx, ipGroupID); err != nil {
		return domain.NetworkPrefix{}, err
	}
	group.AddressAssignmentMode = mode
	return group, nil
}

const networkPrefixSelect = `SELECT id, network_id, availability_zone_id, family, prefix, masklen(prefix),
	gateway, allocation_mode, address_assignment_mode, delegated_prefix_length, created_at FROM network_prefix_options`

func getNetworkPrefix(ctx context.Context, queryer sqlQueryer, id string, networkID domain.NetworkID) (domain.NetworkPrefix, error) {
	prefix, err := scanNetworkPrefix(queryer.QueryRowContext(ctx, networkPrefixSelect+`
		WHERE deleted_at IS NULL AND id = ? AND (? = '' OR network_id = ?)
		ORDER BY network_id LIMIT 1`, id, networkID, networkID))
	if errorsIsNoRows(err) {
		return domain.NetworkPrefix{}, ErrNotFound
	}
	return prefix, err
}

func scanNetworkPrefix(row scanner) (domain.NetworkPrefix, error) {
	var prefix domain.NetworkPrefix
	var family, bits int
	var prefixRaw, gatewayRaw []byte
	var delegated sql.NullInt64
	var createdAt time.Time
	err := row.Scan(&prefix.ID, &prefix.NetworkID,
		&prefix.AvailabilityZoneID, &family, &prefixRaw, &bits, &gatewayRaw,
		&prefix.AllocationMode, &prefix.AddressAssignmentMode, &delegated, &createdAt)
	if err != nil {
		return domain.NetworkPrefix{}, err
	}
	prefixAddress, ok := parseDBAddress(prefixRaw)
	familyBits := 128
	if family == 4 {
		familyBits = 32
	}
	if !ok || family != 4 && family != 6 || prefixAddress.BitLen() != familyBits ||
		bits < 0 || bits > familyBits {
		return domain.NetworkPrefix{}, fmt.Errorf("stored Network prefix is invalid")
	}
	prefix.Family = uint8(family)
	prefix.Prefix = netip.PrefixFrom(prefixAddress.Unmap(), bits).Masked()
	if len(gatewayRaw) != 0 {
		gateway, valid := parseDBAddress(gatewayRaw)
		if !valid {
			return domain.NetworkPrefix{}, fmt.Errorf("stored Network gateway is invalid")
		}
		prefix.Gateway = gateway.Unmap()
	}
	if delegated.Valid {
		prefix.DelegatedPrefixLength = uint8(delegated.Int64)
	}
	prefix.CreatedAt, err = readTime(createdAt)
	return prefix, err
}

// GetIPGroup returns one IP allocation group inside a write transaction.
func (tx *PlatformTx) GetIPGroup(ctx context.Context, id string) (domain.NetworkPrefix, error) {
	return getNetworkPrefix(ctx, tx.rw, id, "")
}

func (tx *PlatformTx) bindNetworkPrefix(ctx context.Context, networkID domain.NetworkID, prefixID string) error {
	_, err := tx.rw.ExecContext(ctx, `INSERT INTO network_prefix_bindings (prefix_id, network_id)
		VALUES (?, ?) ON CONFLICT (prefix_id, network_id) DO NOTHING`, prefixID, networkID)
	return dbError(err)
}

// ShareNetworkPrefix makes one address pool available on a compatible Network of the same backend kind.
func (tx *PlatformTx) ShareNetworkPrefix(ctx context.Context, networkID domain.NetworkID, prefixID string) (domain.NetworkPrefix, error) {
	pool, err := tx.GetIPGroup(ctx, prefixID)
	if err != nil {
		return domain.NetworkPrefix{}, err
	}
	var compatible, bound bool
	if err := tx.rw.QueryRowContext(ctx, `SELECT EXISTS (
		SELECT 1 FROM network_prefix_options linked
		JOIN networks source ON source.id = linked.network_id
		JOIN providers source_provider ON source_provider.id = source.provider_id
		JOIN networks target ON target.id = ? AND target.lifecycle = 'active'
		JOIN providers target_provider ON target_provider.id = target.provider_id
		WHERE linked.id = ? AND source_provider.kind = target_provider.kind
		  AND source.kind = target.kind AND source.topology = target.topology
		  AND source.vlan_id IS NOT DISTINCT FROM target.vlan_id
		  AND EXISTS (SELECT 1 FROM hosts host WHERE host.provider_id = target.provider_id
		    AND host.availability_zone_id = linked.availability_zone_id AND host.lifecycle = 'enrolled')
	), EXISTS (SELECT 1 FROM network_prefix_options WHERE id = ? AND network_id = ?)`,
		networkID, prefixID, prefixID, networkID).Scan(&compatible, &bound); err != nil {
		return domain.NetworkPrefix{}, err
	}
	if !compatible {
		return domain.NetworkPrefix{}, fmt.Errorf("%w: sharing requires compatible Networks in the pool's availability zone", ErrConflict)
	}
	if !bound {
		if err := tx.requireNonOverlappingNetworkPrefix(ctx, networkID, pool.Prefix); err != nil {
			return domain.NetworkPrefix{}, err
		}
		if err := tx.bindNetworkPrefix(ctx, networkID, prefixID); err != nil {
			return domain.NetworkPrefix{}, err
		}
	}
	pool.NetworkID = networkID
	return pool, nil
}

// AddNetworkPrefix registers an empty address block unless an explicit range is supplied.
func (tx *PlatformTx) AddNetworkPrefix(ctx context.Context, networkID domain.NetworkID,
	zoneID domain.AvailabilityZoneID, assignmentMode domain.AddressAssignmentMode,
	prefix netip.Prefix, gateway, first, last netip.Addr) (domain.NetworkPrefix, error) {
	prefix = prefix.Masked()
	hasRange := first.IsValid() || last.IsValid()
	if !prefix.IsValid() || hasRange && (!first.IsValid() || !last.IsValid() ||
		first.BitLen() != prefix.Addr().BitLen() || last.BitLen() != prefix.Addr().BitLen() ||
		!prefix.Contains(first) || !prefix.Contains(last) || first.Compare(last) > 0) {
		return domain.NetworkPrefix{}, fmt.Errorf("%w: network prefix allocation range is invalid", ErrInvalid)
	}
	if gateway.IsValid() && !domain.ValidIPGateway(prefix, gateway) {
		return domain.NetworkPrefix{}, fmt.Errorf("%w: network gateway is outside its prefix", ErrInvalid)
	}
	if assignmentMode != domain.AddressAssignmentIndividual && assignmentMode != domain.AddressAssignmentWhole24 {
		return domain.NetworkPrefix{}, fmt.Errorf("%w: IPv4 assignment mode is invalid", ErrInvalid)
	}
	if assignmentMode == domain.AddressAssignmentWhole24 &&
		(!prefix.Addr().Is4() || prefix.Bits() < 18 || prefix.Bits() > 24 ||
			gateway.IsValid() || hasRange) {
		return domain.NetworkPrefix{}, fmt.Errorf("%w: whole-/24 pool requires an IPv4 /18 to /24 without custom gateway or range", ErrInvalid)
	}
	var lifecycle domain.ResourceLifecycle
	if err := tx.rw.QueryRowContext(ctx, `SELECT lifecycle FROM networks WHERE id = ?`,
		networkID).Scan(&lifecycle); err != nil {
		if errorsIsNoRows(err) {
			return domain.NetworkPrefix{}, ErrNotFound
		}
		return domain.NetworkPrefix{}, err
	}
	if lifecycle != domain.ResourceLifecycleActive {
		return domain.NetworkPrefix{}, fmt.Errorf("%w: Network is not active", ErrConflict)
	}
	if _, err := tx.GetAvailabilityZone(ctx, zoneID); err != nil {
		return domain.NetworkPrefix{}, err
	}
	if err := tx.requireNonOverlappingNetworkPrefix(ctx, networkID, prefix); err != nil {
		return domain.NetworkPrefix{}, err
	}
	id, err := newID("prefix")
	if err != nil {
		return domain.NetworkPrefix{}, err
	}
	family := 6
	if prefix.Addr().Is4() {
		family = 4
	}
	_, err = tx.rw.ExecContext(ctx, `INSERT INTO network_prefixes (
		id, availability_zone_id, family, prefix, gateway, allocation_mode,
		address_assignment_mode, delegated_prefix_length, created_at
	) VALUES (?, ?, ?, ?, ?, 'address', ?, NULL, ?)`, id, zoneID, family,
		prefix.String(), addrOrNil(gateway), assignmentMode, databaseTime(tx.now))
	if err != nil {
		return domain.NetworkPrefix{}, dbError(err)
	}
	if err := tx.bindNetworkPrefix(ctx, networkID, id); err != nil {
		return domain.NetworkPrefix{}, err
	}
	result := domain.NetworkPrefix{
		ID: id, NetworkID: networkID, AvailabilityZoneID: zoneID,
		Family: uint8(family), Prefix: prefix, Gateway: gateway,
		AllocationMode: domain.IPAllocationAddress, AddressAssignmentMode: assignmentMode,
		Ranges:       []domain.NetworkIPRange{},
		Reservations: []domain.IPReservation{}, CreatedAt: tx.now,
	}
	if !hasRange {
		return result, nil
	}
	rangeValue, err := tx.addNetworkIPRange(ctx, id, prefix, first, last)
	if err != nil {
		return domain.NetworkPrefix{}, err
	}
	if err := tx.ensureSystemIPReservations(ctx, id); err != nil {
		return domain.NetworkPrefix{}, err
	}
	if err := loadNetworkIPReservations(ctx, tx.rw, []string{id}, map[string]*domain.NetworkPrefix{id: &result}); err != nil {
		return domain.NetworkPrefix{}, err
	}
	result.Ranges = append(result.Ranges, rangeValue)
	return result, nil
}

func ipv4UnitAddress(unit netip.Prefix, offset byte) netip.Addr {
	raw := unit.Masked().Addr().As4()
	raw[3] = offset
	return netip.AddrFrom4(raw)
}

func (tx *PlatformTx) addNetworkIPRange(ctx context.Context, prefixID string, prefix netip.Prefix,
	first, last netip.Addr) (domain.NetworkIPRange, error) {
	if !prefix.IsValid() || !first.IsValid() || !last.IsValid() ||
		first.BitLen() != prefix.Addr().BitLen() || last.BitLen() != prefix.Addr().BitLen() ||
		!prefix.Contains(first) || !prefix.Contains(last) || first.Compare(last) > 0 {
		return domain.NetworkIPRange{}, fmt.Errorf("%w: Network IP range is invalid", ErrInvalid)
	}
	var overlaps int
	if err := tx.rw.QueryRowContext(ctx, `SELECT COUNT(*) FROM network_ip_ranges
		WHERE prefix_id = ? AND NOT (last_address < ? OR first_address > ?)`, prefixID,
		first.String(), last.String()).Scan(&overlaps); err != nil {
		return domain.NetworkIPRange{}, err
	}
	if overlaps != 0 {
		return domain.NetworkIPRange{}, fmt.Errorf("%w: Network IP range overlaps an existing range", ErrConflict)
	}
	id, err := newID("ip-range")
	if err != nil {
		return domain.NetworkIPRange{}, err
	}
	_, err = tx.rw.ExecContext(ctx, `INSERT INTO network_ip_ranges (
		id, prefix_id, first_address, last_address, created_at
	) VALUES (?, ?, ?, ?, ?)`, id, prefixID, first.String(), last.String(), databaseTime(tx.now))
	if err != nil {
		return domain.NetworkIPRange{}, dbError(err)
	}
	return domain.NetworkIPRange{ID: id, PrefixID: prefixID, Start: first,
		End: last, CreatedAt: tx.now}, nil
}

// AddNetworkIPRange imports one interval or replaces all ranges with the full address pool.
func (tx *PlatformTx) AddNetworkIPRange(ctx context.Context, networkID domain.NetworkID, prefixID string,
	first, last netip.Addr, all bool) (domain.NetworkIPRange, error) {
	if all && (first.IsValid() || last.IsValid()) {
		return domain.NetworkIPRange{}, fmt.Errorf("%w: full range import does not accept address bounds", ErrInvalid)
	}
	if networkID == "" {
		return domain.NetworkIPRange{}, ErrNotFound
	}
	ipGroup, err := getNetworkPrefix(ctx, tx.rw, prefixID, networkID)
	if err != nil {
		return domain.NetworkIPRange{}, err
	}
	if ipGroup.AllocationMode != domain.IPAllocationAddress {
		return domain.NetworkIPRange{}, fmt.Errorf("%w: address import requires an address pool", ErrInvalid)
	}
	if all {
		// Assignments belong to the pool, so replacing its ranges preserves them.
		if _, err := tx.rw.ExecContext(ctx, `DELETE FROM network_ip_ranges WHERE prefix_id = ?`, prefixID); err != nil {
			return domain.NetworkIPRange{}, err
		}
		first, last = ipGroup.Prefix.Addr(), lastAddress(ipGroup.Prefix)
	}
	item, err := tx.addNetworkIPRange(ctx, prefixID, ipGroup.Prefix, first, last)
	if err != nil {
		return domain.NetworkIPRange{}, err
	}
	if err := tx.ensureSystemIPReservations(ctx, prefixID); err != nil {
		return domain.NetworkIPRange{}, err
	}
	return item, nil
}

// Only imported addresses need reservations. The same defaults apply on
// creation, range import and changes of allocation mode.
func (tx *PlatformTx) ensureSystemIPReservations(ctx context.Context, prefixID string) error {
	_, err := tx.rw.ExecContext(ctx, `WITH defaults AS (
		SELECT host(unit.prefix)::inet + reserved.offset_bytes AS address, reserved.reason
		FROM ipv4_pool_units unit
		CROSS JOIN (VALUES (0, 'network address'), (1, 'gateway'), (255, 'broadcast address')) reserved(offset_bytes, reason)
		WHERE unit.prefix_id = @pool
		UNION ALL
		SELECT reserved.address, reserved.reason FROM network_prefixes p
		CROSS JOIN LATERAL (VALUES
			(host(p.prefix)::inet, 'network address'),
			(host(broadcast(p.prefix))::inet, 'broadcast address'),
			(p.gateway, 'gateway')
		) reserved(address, reason)
		WHERE p.id = @pool AND p.address_assignment_mode = 'individual'
		  AND (reserved.reason = 'gateway' OR (p.family = 4 AND masklen(p.prefix) <= 30))
	)
	INSERT INTO network_ip_reservations (id, prefix_id, first_address, last_address, reason, created_by, created_at)
	SELECT 'ip-reservation_' || gen_random_uuid(), @pool, address, address, reason, 'system', @now
	FROM defaults WHERE EXISTS (SELECT FROM network_ip_ranges r
		WHERE r.prefix_id = @pool AND address BETWEEN r.first_address AND r.last_address)
	ON CONFLICT (prefix_id, first_address, last_address) WHERE released_at IS NULL DO NOTHING`,
		sql.Named("pool", prefixID), sql.Named("now", tx.now))
	return dbError(err)
}

// AddNetworkDelegationPrefix registers one IPv6 block that is divided into
// equal routed child prefixes. Addresses within a child are not allocated independently.
func (tx *PlatformTx) AddNetworkDelegationPrefix(ctx context.Context, networkID domain.NetworkID,
	zoneID domain.AvailabilityZoneID, prefix netip.Prefix, delegatedLength uint8) (domain.NetworkPrefix, error) {
	prefix = prefix.Masked()
	if !prefix.IsValid() || !prefix.Addr().Is6() || prefix.Addr().Is4In6() ||
		int(delegatedLength) <= prefix.Bits() || delegatedLength > 128 {
		return domain.NetworkPrefix{}, fmt.Errorf("%w: IPv6 subnet pool is invalid", ErrInvalid)
	}
	var lifecycle domain.ResourceLifecycle
	var topology domain.NetworkTopology
	var providerKind domain.ProviderKind
	if err := tx.rw.QueryRowContext(ctx, `SELECT network.lifecycle, network.topology, provider.kind
		FROM networks network JOIN providers provider ON provider.id = network.provider_id
		WHERE network.id = ?`, networkID).Scan(&lifecycle, &topology, &providerKind); err != nil {
		if errorsIsNoRows(err) {
			return domain.NetworkPrefix{}, ErrNotFound
		}
		return domain.NetworkPrefix{}, err
	}
	if lifecycle != domain.ResourceLifecycleActive {
		return domain.NetworkPrefix{}, fmt.Errorf("%w: Network is not active", ErrConflict)
	}
	if topology != domain.NetworkTopologyRouted || providerKind != domain.ProviderKindNativeQEMU {
		return domain.NetworkPrefix{}, fmt.Errorf("%w: IPv6 prefix delegation requires a Native routed Network", ErrInvalid)
	}
	if _, err := tx.GetAvailabilityZone(ctx, zoneID); err != nil {
		return domain.NetworkPrefix{}, err
	}
	if err := tx.requireNonOverlappingNetworkPrefix(ctx, networkID, prefix); err != nil {
		return domain.NetworkPrefix{}, err
	}
	id, err := newID("prefix")
	if err != nil {
		return domain.NetworkPrefix{}, err
	}
	_, err = tx.rw.ExecContext(ctx, `INSERT INTO network_prefixes (
		id, availability_zone_id, family, prefix, gateway, allocation_mode,
		delegated_prefix_length, created_at
	) VALUES (?, ?, 6, ?, NULL, 'prefix_delegation', ?, ?)`, id, zoneID,
		prefix.String(), delegatedLength, databaseTime(tx.now))
	if err != nil {
		return domain.NetworkPrefix{}, dbError(err)
	}
	if err := tx.bindNetworkPrefix(ctx, networkID, id); err != nil {
		return domain.NetworkPrefix{}, err
	}
	return domain.NetworkPrefix{ID: id, NetworkID: networkID, AvailabilityZoneID: zoneID,
		Family: 6, Prefix: prefix,
		AllocationMode:        domain.IPAllocationPrefixDelegation,
		AddressAssignmentMode: domain.AddressAssignmentIndividual,
		DelegatedPrefixLength: delegatedLength, Ranges: []domain.NetworkIPRange{},
		Reservations: []domain.IPReservation{}, CreatedAt: tx.now}, nil
}

// ReserveNetworkIPRange excludes an address interval from future allocation.
func (tx *PlatformTx) ReserveNetworkIPRange(ctx context.Context, networkID domain.NetworkID, prefixID string,
	first, last netip.Addr, reason, actor string) (domain.IPReservation, error) {
	if err := tx.requireNetworkPrefix(ctx, networkID, prefixID); err != nil {
		return domain.IPReservation{}, err
	}
	prefix, mode, _, err := tx.networkPrefixContract(ctx, prefixID)
	if err != nil {
		return domain.IPReservation{}, err
	}
	if mode != domain.IPAllocationAddress {
		return domain.IPReservation{}, fmt.Errorf("%w: delegated prefix cannot contain address reservations", ErrInvalid)
	}
	return tx.reserveNetworkIPRange(ctx, prefixID, prefix, first, last, reason, actor)
}

// ReleaseNetworkIPReservation makes one administrator reservation available
// again. Historical identity and reason remain immutable.
func (tx *PlatformTx) ReleaseNetworkIPReservation(ctx context.Context,
	networkID domain.NetworkID, prefixID, reservationID string) (domain.IPReservation, error) {
	if err := tx.requireNetworkPrefix(ctx, networkID, prefixID); err != nil {
		return domain.IPReservation{}, err
	}
	prefix, _, _, err := tx.networkPrefixContract(ctx, prefixID)
	if err != nil {
		return domain.IPReservation{}, err
	}
	var item domain.IPReservation
	var firstRaw, lastRaw []byte
	var createdAt time.Time
	if err := tx.rw.QueryRowContext(ctx, `SELECT id, prefix_id, first_address, last_address, reason,
		created_by, created_at FROM network_ip_reservations
		WHERE id = ? AND prefix_id = ? AND released_at IS NULL`, reservationID, prefixID).Scan(
		&item.ID, &item.PrefixID, &firstRaw, &lastRaw, &item.Reason,
		&item.CreatedBy, &createdAt); err != nil {
		if errorsIsNoRows(err) {
			return domain.IPReservation{}, ErrNotFound
		}
		return domain.IPReservation{}, err
	}
	first, firstOK := parseDBAddress(firstRaw)
	last, lastOK := parseDBAddress(lastRaw)
	if !firstOK || !lastOK || !prefix.Contains(first.Unmap()) || !prefix.Contains(last.Unmap()) {
		return domain.IPReservation{}, fmt.Errorf("stored IP reservation is invalid")
	}
	item.Start, item.End = first.Unmap(), last.Unmap()
	item.CreatedAt, err = readTime(createdAt)
	if err != nil {
		return domain.IPReservation{}, err
	}
	if item.CreatedBy == "system" {
		return domain.IPReservation{}, fmt.Errorf("%w: system IP reservation cannot be released", ErrConflict)
	}
	released := tx.now
	result, err := tx.rw.ExecContext(ctx, `UPDATE network_ip_reservations SET released_at = ?
		WHERE id = ? AND prefix_id = ? AND released_at IS NULL`, databaseTime(released), reservationID, prefixID)
	if err != nil {
		return domain.IPReservation{}, dbError(err)
	}
	if err := requireChanged(result); err != nil {
		return domain.IPReservation{}, fmt.Errorf("%w: IP reservation changed", ErrConflict)
	}
	// An administrator may have reserved a default address before it was imported.
	if item.Start == item.End {
		if err := tx.ensureSystemIPReservations(ctx, prefixID); err != nil {
			return domain.IPReservation{}, err
		}
	}
	item.ReleasedAt = &released
	return item, nil
}

// DeleteNetworkPrefix removes an idle CIDR from allocation while preserving its history.
// The prefix lock serializes deletion with address and delegation reservation.
func (tx *PlatformTx) DeleteNetworkPrefix(ctx context.Context, networkID domain.NetworkID,
	prefixID string) (domain.NetworkPrefix, error) {
	var locked string
	if err := tx.rw.QueryRowContext(ctx, `SELECT id FROM network_prefix_options
		WHERE id = ? AND network_id = ? AND deleted_at IS NULL FOR UPDATE`, prefixID, networkID).Scan(&locked); err != nil {
		if errorsIsNoRows(err) {
			return domain.NetworkPrefix{}, ErrNotFound
		}
		return domain.NetworkPrefix{}, err
	}
	prefix, err := getNetworkPrefix(ctx, tx.rw, prefixID, networkID)
	if err != nil {
		return domain.NetworkPrefix{}, err
	}
	if err := tx.requireUnusedNetworkPrefix(ctx, prefixID); err != nil {
		return domain.NetworkPrefix{}, err
	}
	if _, err := tx.rw.ExecContext(ctx, `UPDATE network_prefixes SET deleted_at = ? WHERE id = ?`, databaseTime(tx.now), prefixID); err != nil {
		return domain.NetworkPrefix{}, dbError(err)
	}
	return prefix, nil
}

func (tx *PlatformTx) requireUnusedNetworkPrefix(ctx context.Context, prefixID string) error {
	var occupied bool
	if err := tx.rw.QueryRowContext(ctx, `SELECT
		EXISTS(SELECT 1 FROM ip_assignments WHERE prefix_id = ? AND lifecycle <> 'released')
		OR EXISTS(SELECT 1 FROM prefix_delegations WHERE prefix_id = ? AND lifecycle <> 'released')
		OR EXISTS(SELECT 1 FROM ipv4_block_allocations WHERE prefix_id = ? AND lifecycle <> 'released')
		OR EXISTS(SELECT 1 FROM provisioning_profile_revision_networks attachment
			JOIN provisioning_profile_revisions revision ON revision.id = attachment.revision_id
			JOIN provisioning_profiles profile ON profile.id = revision.profile_id AND profile.lifecycle = 'active'
			WHERE ? IN (attachment.ipv4_prefix_id, attachment.ipv6_prefix_id, attachment.ipv6_delegation_prefix_id)
			  AND NOT EXISTS(SELECT 1 FROM provisioning_profile_revision_retirements retired WHERE retired.revision_id = revision.id))
		OR EXISTS(SELECT 1 FROM native_hardware_changes
			WHERE superseded_at IS NULL AND applied_at IS NULL
			  AND ? IN (target_json #>> '{nic,ipv4_prefix_id}', target_json #>> '{nic,ipv6_prefix_id}', target_json #>> '{nic,ipv6_delegation_prefix_id}'))`,
		prefixID, prefixID, prefixID, prefixID, prefixID).Scan(&occupied); err != nil {
		return err
	}
	if occupied {
		return fmt.Errorf("%w: CIDR is allocated or referenced by a provisioning profile or pending NIC change", ErrConflict)
	}
	return nil
}

func (tx *PlatformTx) requireNetworkPrefix(ctx context.Context, networkID domain.NetworkID,
	prefixID string) error {
	var exists bool
	if err := tx.rw.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM network_prefix_options
		WHERE id = ? AND network_id = ? AND deleted_at IS NULL)`, prefixID, networkID).Scan(&exists); err != nil {
		return err
	}
	if !exists {
		return ErrNotFound
	}
	return nil
}

func (tx *PlatformTx) requireNonOverlappingNetworkPrefix(ctx context.Context,
	networkID domain.NetworkID, candidate netip.Prefix) error {
	var overlaps bool
	if err := tx.rw.QueryRowContext(ctx, `SELECT EXISTS (
		SELECT FROM network_prefix_options WHERE network_id = ? AND deleted_at IS NULL AND prefix && ?::cidr
	)`, networkID, candidate.String()).Scan(&overlaps); err != nil {
		return err
	}
	if overlaps {
		return fmt.Errorf("%w: Network IP block overlaps an existing block", ErrConflict)
	}
	return nil
}

func (tx *PlatformTx) reserveNetworkIPRange(ctx context.Context, prefixID string,
	prefix netip.Prefix, first, last netip.Addr, reason, actor string) (domain.IPReservation, error) {
	reason = strings.TrimSpace(reason)
	actor = strings.TrimSpace(actor)
	if reason == "" || len(reason) > 240 || actor == "" || !first.IsValid() || !last.IsValid() ||
		first.BitLen() != prefix.Addr().BitLen() || last.BitLen() != prefix.Addr().BitLen() ||
		!prefix.Contains(first) || !prefix.Contains(last) || first.Compare(last) > 0 {
		return domain.IPReservation{}, fmt.Errorf("%w: IP reservation is invalid", ErrInvalid)
	}
	var assigned int
	if err := tx.rw.QueryRowContext(ctx, `SELECT COUNT(*) FROM ip_assignments assignment
		JOIN network_prefixes prefix ON prefix.id = assignment.prefix_id
		WHERE assignment.prefix_id = ? AND assignment.lifecycle <> 'released'
		  AND assignment.address BETWEEN ? AND ?`, prefixID, first.String(), last.String()).Scan(&assigned); err != nil {
		return domain.IPReservation{}, err
	}
	if assigned != 0 {
		return domain.IPReservation{}, fmt.Errorf("%w: IP reservation overlaps an active assignment", ErrConflict)
	}
	id, err := newID("ip-reservation")
	if err != nil {
		return domain.IPReservation{}, err
	}
	_, err = tx.rw.ExecContext(ctx, `INSERT INTO network_ip_reservations (
		id, prefix_id, first_address, last_address, reason, created_by, created_at
	) VALUES (?, ?, ?, ?, ?, ?, ?)`, id, prefixID, first.String(), last.String(),
		reason, actor, databaseTime(tx.now))
	if err != nil {
		return domain.IPReservation{}, dbError(err)
	}
	return domain.IPReservation{ID: id, PrefixID: prefixID, Start: first, End: last,
		Reason: reason, CreatedBy: actor, CreatedAt: tx.now}, nil
}

func (tx *PlatformTx) networkPrefixContract(ctx context.Context,
	prefixID string) (netip.Prefix, domain.IPAllocationMode, uint8, error) {
	var family, bits int
	var raw []byte
	var mode domain.IPAllocationMode
	var delegated sql.NullInt64
	if err := tx.rw.QueryRowContext(ctx, `SELECT family, prefix, masklen(prefix),
		allocation_mode, delegated_prefix_length FROM network_prefixes WHERE deleted_at IS NULL AND id = ?`, prefixID).Scan(
		&family, &raw, &bits, &mode, &delegated); err != nil {
		if errorsIsNoRows(err) {
			return netip.Prefix{}, "", 0, ErrNotFound
		}
		return netip.Prefix{}, "", 0, err
	}
	address, ok := parseDBAddress(raw)
	if !ok || family == 4 && !address.Is4() || family == 6 && !address.Is6() ||
		family != 4 && family != 6 || mode != domain.IPAllocationAddress && mode != domain.IPAllocationPrefixDelegation {
		return netip.Prefix{}, "", 0, fmt.Errorf("stored Network prefix contract is invalid")
	}
	length := uint8(0)
	if delegated.Valid {
		length = uint8(delegated.Int64)
	}
	return netip.PrefixFrom(address.Unmap(), bits).Masked(), mode, length, nil
}

func lastAddress(prefix netip.Prefix) netip.Addr {
	prefix = prefix.Masked()
	raw := prefix.Addr().As16()
	if prefix.Addr().Is4() {
		value := prefix.Addr().As4()
		for bit := prefix.Bits(); bit < 32; bit++ {
			value[bit/8] |= 1 << (7 - uint(bit%8))
		}
		return netip.AddrFrom4(value)
	}
	for bit := prefix.Bits(); bit < 128; bit++ {
		raw[bit/8] |= 1 << (7 - uint(bit%8))
	}
	return netip.AddrFrom16(raw)
}

// BindNetworkHost validates the selected bridge observation and records the mapping.
func (tx *PlatformTx) BindNetworkHost(ctx context.Context, networkID domain.NetworkID, hostID domain.HostID,
	target domain.NetworkHostTarget) (domain.NetworkHostBinding, error) {
	if networkID == "" || hostID <= 0 || target.Revision == "" || !bridgeNamePattern.MatchString(target.BridgeName) {
		return domain.NetworkHostBinding{}, fmt.Errorf("%w: Host bridge name and revision are required", ErrInvalid)
	}
	var profile domain.NodeProfile
	var hostProvider domain.ProviderID
	var topology domain.NetworkTopology
	var capabilities domain.NetworkCapabilities
	var hostCapabilities domain.CapabilitySet
	if err := tx.rw.QueryRowContext(ctx, `SELECT host.profile, host.provider_id,
		network.topology, network.anti_spoofing, network.firewall, network.migration,
		network.metering, host.capabilities
		FROM hosts host JOIN networks network ON network.provider_id = host.provider_id
		WHERE host.id = ? AND network.id = ? AND host.lifecycle = 'enrolled'
		  AND network.lifecycle = 'active'`, hostID, networkID).Scan(
		&profile, &hostProvider, &topology, &capabilities.AntiSpoofing,
		&capabilities.Firewall, &capabilities.Migration, &capabilities.Metering, scanTextArray(&hostCapabilities)); err != nil {
		if errorsIsNoRows(err) {
			return domain.NetworkHostBinding{}, fmt.Errorf("%w: Network or Host is unavailable", ErrConflict)
		}
		return domain.NetworkHostBinding{}, err
	}
	observed, vlanAware, err := currentHostBridgeObservation(ctx, tx.rw, profile, hostProvider, hostID, target.BridgeName)
	if err != nil {
		return domain.NetworkHostBinding{}, err
	}
	if canonicalTime(observed) != target.Revision {
		return domain.NetworkHostBinding{}, fmt.Errorf("%w: Host bridge observation changed; refresh and select again", ErrConflict)
	}
	if hostCapabilities.Validate() != nil {
		return domain.NetworkHostBinding{}, fmt.Errorf("stored Host capabilities are invalid")
	}
	if (capabilities.Firewall || capabilities.AntiSpoofing) && !hostCapabilities.Has(domain.CapabilityNetworkWrite) ||
		capabilities.Metering && !hostCapabilities.Has(domain.CapabilityMeterRead) ||
		capabilities.Migration && !hostCapabilities.Has(domain.CapabilityServerMigrate) {
		return domain.NetworkHostBinding{}, fmt.Errorf("%w: Host cannot satisfy the Network capability contract", ErrConflict)
	}
	if topology == domain.NetworkTopologyVLANTrunk && !vlanAware ||
		topology == domain.NetworkTopologyRouted && profile != domain.NodeProfileNativeQEMU {
		return domain.NetworkHostBinding{}, fmt.Errorf("%w: observed bridge cannot satisfy the Network topology", ErrConflict)
	}
	var inUse bool
	if err := tx.rw.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM network_host_bindings binding
		JOIN nic_placements placement ON placement.host_id = binding.host_id AND placement.network_id = binding.network_id
		WHERE binding.network_id = ? AND binding.host_id = ? AND binding.bridge_name <> ? AND placement.state <> 'released')`,
		networkID, hostID, target.BridgeName).Scan(&inUse); err != nil {
		return domain.NetworkHostBinding{}, err
	}
	if inUse {
		return domain.NetworkHostBinding{}, ErrHostInterfaceInUse
	}
	_, err = tx.rw.ExecContext(ctx, `INSERT INTO network_host_bindings (
		network_id, host_id, bridge_name, target_revision, verified_at
	) VALUES (?, ?, ?, ?, ?)
	ON CONFLICT(network_id, host_id) DO UPDATE SET
		bridge_name = excluded.bridge_name,
		target_revision = excluded.target_revision,
		verified_at = excluded.verified_at`,
		networkID, hostID, target.BridgeName, target.Revision, databaseTime(tx.now))
	if err != nil {
		return domain.NetworkHostBinding{}, dbError(err)
	}
	return domain.NetworkHostBinding{
		NetworkID: networkID, HostID: hostID, Target: target, VerifiedAt: tx.now,
	}, nil
}

// UnbindNetworkHost removes a mapping after all its NIC placements on the Host are released.
func (tx *PlatformTx) UnbindNetworkHost(ctx context.Context, networkID domain.NetworkID, hostID domain.HostID) (domain.NetworkHostBinding, error) {
	binding := domain.NetworkHostBinding{NetworkID: networkID, HostID: hostID}
	var inUse bool
	if err := tx.rw.QueryRowContext(ctx, `SELECT binding.bridge_name, binding.target_revision, binding.verified_at,
		EXISTS (
			SELECT 1 FROM nic_placements placement
			WHERE placement.host_id = binding.host_id AND placement.network_id = binding.network_id
			  AND placement.state <> 'released'
		)
		FROM network_host_bindings binding WHERE binding.network_id = ? AND binding.host_id = ?`,
		networkID, hostID).Scan(&binding.Target.BridgeName, &binding.Target.Revision, &binding.VerifiedAt, &inUse); err != nil {
		if errorsIsNoRows(err) {
			return domain.NetworkHostBinding{}, ErrNotFound
		}
		return domain.NetworkHostBinding{}, err
	}
	if inUse {
		return domain.NetworkHostBinding{}, fmt.Errorf("%w: %s is used by a NIC placement for Network %s",
			ErrHostInterfaceInUse, binding.Target.BridgeName, networkID)
	}
	if _, err := tx.rw.ExecContext(ctx, `DELETE FROM network_host_bindings WHERE network_id = ? AND host_id = ?`, networkID, hostID); err != nil {
		return domain.NetworkHostBinding{}, dbError(err)
	}
	return binding, nil
}

// ReserveServerNIC creates a collision-safe platform MAC under an active Operation lock.
func (tx *PlatformTx) ReserveServerNIC(ctx context.Context, operationID domain.OperationID,
	serverID domain.ServerID, networkID domain.NetworkID, deviceIndex uint8, firewall bool,
	rate domain.NICRatePolicy) (domain.ServerNIC, error) {
	if rate.Validate() != nil {
		return domain.ServerNIC{}, fmt.Errorf("%w: NIC rate policy is invalid", ErrInvalid)
	}
	id, err := newID("nic")
	if err != nil {
		return domain.ServerNIC{}, err
	}
	mac, err := randomMAC()
	if err != nil {
		return domain.ServerNIC{}, err
	}
	return tx.reserveServerNIC(ctx, operationID, serverID, networkID, deviceIndex,
		firewall, rate, domain.NICID(id), mac)
}

func (tx *PlatformTx) reserveServerNIC(ctx context.Context, operationID domain.OperationID,
	serverID domain.ServerID, networkID domain.NetworkID, deviceIndex uint8, firewall bool,
	rate domain.NICRatePolicy, id domain.NICID, mac string) (domain.ServerNIC, error) {
	if err := tx.requireOperationResourceLock(ctx, operationID, domain.ResourceKindServer, string(serverID)); err != nil {
		return domain.ServerNIC{}, err
	}
	var available int
	if err := tx.rw.QueryRowContext(ctx, `SELECT COUNT(*) FROM server_networks network
		JOIN servers server ON server.id = ?
		WHERE network.id = ?
		  AND server.lifecycle IN ('provisioning', 'active')`, serverID, networkID).Scan(&available); err != nil {
		return domain.ServerNIC{}, err
	}
	if available != 1 {
		return domain.ServerNIC{}, fmt.Errorf("%w: Server or Network is unavailable", ErrConflict)
	}
	rawRate, err := encodeNICRatePolicy(rate)
	if err != nil {
		return domain.ServerNIC{}, err
	}
	_, err = tx.rw.ExecContext(ctx, `INSERT INTO server_nics (
			id, server_id, network_id, device_index, mac, firewall_enabled, rate_policy_json,
			lifecycle, reservation_operation_id, created_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, 'reserved', ?, ?)`, id, serverID, networkID,
		deviceIndex, dbMAC(mac), firewall, rawRate, operationID, databaseTime(tx.now))
	if err != nil {
		return domain.ServerNIC{}, dbError(err)
	}
	return domain.ServerNIC{
		ID: id, ServerID: serverID, NetworkID: networkID, DeviceIndex: deviceIndex,
		MAC: mac, FirewallEnabled: firewall, Rate: rate,
		Lifecycle: domain.AllocationReserved, ReservationOperationID: operationID,
		CreatedAt: tx.now,
	}, nil
}

// reserveNICPlacement fixes the Host-local bridge decision for one Binding
// generation. Later topology edits must not change an accepted Operation.
func (tx *PlatformTx) reserveNICPlacement(ctx context.Context, operationID domain.OperationID, nicID domain.NICID, networkID domain.NetworkID, hostID domain.HostID, generation uint64) error {
	if generation == 0 {
		return fmt.Errorf("%w: Binding generation must be positive", ErrInvalid)
	}
	var serverKind domain.ServerKind
	if err := tx.rw.QueryRowContext(ctx, `SELECT server.kind FROM server_nics nic
		JOIN servers server ON server.id = nic.server_id
		WHERE nic.id = ? AND nic.network_id = ? AND nic.reservation_operation_id = ?
		  AND nic.lifecycle = 'reserved'`, nicID, networkID, operationID).Scan(&serverKind); err != nil {
		if errorsIsNoRows(err) {
			return fmt.Errorf("%w: NIC reservation is unavailable", ErrConflict)
		}
		return err
	}
	placement, err := resolveNetworkPlacement(ctx, tx.rw, networkID, hostID,
		serverKind == domain.ServerKindNativeQEMU)
	if err != nil {
		return err
	}
	_, err = tx.rw.ExecContext(ctx, `INSERT INTO nic_placements (
		nic_id, network_id, binding_generation, host_id, bridge_name, vlan_id,
		capability_revision, state, operation_id, created_at
	) VALUES (?, ?, ?, ?, ?, ?, ?, 'reserved', ?, ?)`, nicID, networkID, generation, hostID,
		placement.Bridge, nullableUint16(placement.VLANID), placement.Revision, operationID, databaseTime(tx.now))
	return dbError(err)
}

type networkPlacement struct {
	Bridge     string
	VLANID     *uint16
	Revision   string
	ObservedAt time.Time
}

// resolveNetworkPlacement verifies a stored mapping against the Host's current inventory.
func resolveNetworkPlacement(ctx context.Context, queryer sqlQueryer, networkID domain.NetworkID,
	hostID domain.HostID, requirePersistent bool) (networkPlacement, error) {
	var placement networkPlacement
	var hostProvider domain.ProviderID
	var profile domain.NodeProfile
	var topology domain.NetworkTopology
	if err := queryer.QueryRowContext(ctx, `SELECT host.provider_id, host.profile, network.topology,
		binding.bridge_name, network.vlan_id
		FROM server_networks network
		JOIN network_host_bindings binding ON binding.network_id = network.id AND binding.host_id = ?
		JOIN hosts host ON host.id = binding.host_id AND host.provider_id = network.provider_id
		WHERE network.id = ?
		  AND host.lifecycle = 'enrolled' AND host.maintenance = FALSE`, hostID, networkID).Scan(
		&hostProvider, &profile, &topology,
		&placement.Bridge, &placement.VLANID); err != nil {
		if errorsIsNoRows(err) {
			return networkPlacement{}, fmt.Errorf("%w: Network has no active Host mapping", ErrConflict)
		}
		return networkPlacement{}, err
	}
	if requirePersistent {
		configuration, err := readNetworkConfiguration(queryer.QueryRowContext(ctx, networkConfigurationSelect, hostID))
		if err != nil {
			return networkPlacement{}, err
		}
		if !slices.ContainsFunc(configuration.Configuration.Interfaces, func(spec domain.InterfaceConfiguration) bool {
			return spec.Name == placement.Bridge && spec.Kind == "bridge" && spec.Autostart
		}) {
			return networkPlacement{}, fmt.Errorf("%w: Native bridge must have persistent autostart configuration", ErrConflict)
		}
	}
	observed, vlanAware, err := currentHostBridgeObservation(ctx, queryer, profile, hostProvider, hostID, placement.Bridge)
	if err != nil {
		return networkPlacement{}, err
	}
	if topology == domain.NetworkTopologyVLANTrunk && !vlanAware {
		return networkPlacement{}, fmt.Errorf("%w: observed bridge cannot satisfy the Network topology", ErrConflict)
	}
	placement.Revision = canonicalTime(observed)
	placement.ObservedAt, err = readTime(observed)
	if err != nil {
		return networkPlacement{}, fmt.Errorf("stored Host network observation is invalid")
	}
	return placement, nil
}

func currentHostBridgeObservation(ctx context.Context, queryer sqlQueryer, profile domain.NodeProfile,
	providerID domain.ProviderID, hostID domain.HostID, bridge string) (time.Time, bool, error) {
	var from string
	switch profile {
	case domain.NodeProfilePVE:
		from = `FROM pve_network_inventory WHERE provider_id = ? AND host_id = ? AND interface_name = ?`
	case domain.NodeProfileNativeQEMU:
		from = `FROM native_network_inventory WHERE provider_id = ? AND host_id = ? AND bridge_name = ?`
	default:
		return time.Time{}, false, fmt.Errorf("stored Host profile is invalid")
	}
	var observed time.Time
	var vlanAware, applying bool
	err := queryer.QueryRowContext(ctx, `SELECT observed_at, vlan_aware, EXISTS (
		SELECT 1 FROM host_network_configurations config JOIN operations op ON op.id = config.operation_id
		CROSS JOIN LATERAL jsonb_array_elements(config.draft_json->'changes') AS change(edit)
		WHERE config.host_id = ? AND op.state NOT IN ('succeeded', 'failed', 'cancelled') AND change.edit->>'name' = ?
	) `+from+` AND interface_kind = 'bridge' AND active = TRUE`,
		hostID, bridge, providerID, hostID, bridge).Scan(&observed, &vlanAware, &applying)
	if errorsIsNoRows(err) {
		return time.Time{}, false, fmt.Errorf("%w: Host bridge is unavailable in current inventory", ErrConflict)
	}
	if err == nil && applying {
		return time.Time{}, false, fmt.Errorf("%w: Host bridge has a configuration change in progress", ErrConflict)
	}
	return observed, vlanAware, err
}

// verifiedCurrentNICPlacement preserves one accepted NIC attachment across a
// replacement operation while proving that its concrete bridge still exists.
func verifiedCurrentNICPlacement(ctx context.Context, queryer sqlQueryer, nicID domain.NICID,
	hostID domain.HostID, generation uint64) (networkPlacement, error) {
	var placement networkPlacement
	var providerID domain.ProviderID
	var profile domain.NodeProfile
	var vlan sql.NullInt64
	if err := queryer.QueryRowContext(ctx, `SELECT placement.bridge_name, placement.vlan_id,
		placement.capability_revision, host.provider_id, host.profile
		FROM nic_placements placement JOIN hosts host ON host.id = placement.host_id
		WHERE placement.nic_id = ? AND placement.binding_generation = ? AND placement.host_id = ?
		  AND placement.state = 'active' AND host.lifecycle = 'enrolled' AND host.maintenance = FALSE`,
		nicID, generation, hostID).Scan(&placement.Bridge, &vlan, &placement.Revision,
		&providerID, &profile); err != nil {
		if errorsIsNoRows(err) {
			return networkPlacement{}, fmt.Errorf("%w: current NIC placement is unavailable", ErrConflict)
		}
		return networkPlacement{}, err
	}
	if vlan.Valid {
		value := uint16(vlan.Int64)
		placement.VLANID = &value
	}
	observed, _, err := currentHostBridgeObservation(ctx, queryer, profile, providerID, hostID, placement.Bridge)
	if err != nil {
		return networkPlacement{}, err
	}
	placement.Revision = canonicalTime(observed)
	placement.ObservedAt, err = readTime(observed)
	if err != nil {
		return networkPlacement{}, fmt.Errorf("stored Host network observation is invalid")
	}
	return placement, nil
}

type addressInterval struct {
	first netip.Addr
	last  netip.Addr
}

// ReserveIPv4Units atomically claims complete /24 units and creates the
// ordinary per-address assignments owned by the resulting block allocation.
func (tx *PlatformTx) ReserveIPv4Units(ctx context.Context, operationID domain.OperationID,
	nicID domain.NICID, prefixID string, requested uint8) (domain.IPv4BlockAllocation, error) {
	return tx.reserveIPv4Units(ctx, operationID, nicID, prefixID, requested, "", nil, nil)
}

func (tx *PlatformTx) reserveIPv4Units(ctx context.Context, operationID domain.OperationID,
	nicID domain.NICID, prefixID string, requested uint8, destinationNetwork domain.NetworkID,
	exactUnits, excluded []netip.Prefix) (domain.IPv4BlockAllocation, error) {
	if requested < 1 || requested > 4 {
		return domain.IPv4BlockAllocation{}, fmt.Errorf("%w: IPv4 /24 unit count must be between one and four", ErrInvalid)
	}
	var networkID domain.NetworkID
	var prefixRaw []byte
	var allocationMode domain.IPAllocationMode
	var assignmentMode domain.AddressAssignmentMode
	var err error
	if destinationNetwork == "" {
		err = tx.rw.QueryRowContext(ctx, `SELECT prefix.network_id, prefix.prefix,
			prefix.allocation_mode, prefix.address_assignment_mode
			FROM network_prefix_options prefix
			JOIN server_nics nic ON nic.network_id = prefix.network_id
			WHERE prefix.deleted_at IS NULL AND prefix.id = ? AND prefix.family = 4 AND nic.id = ?
			  AND ((nic.lifecycle = 'reserved' AND nic.reservation_operation_id = ?)
			    OR nic.lifecycle = 'active')
			FOR UPDATE`, prefixID, nicID, operationID).Scan(&networkID, &prefixRaw,
			&allocationMode, &assignmentMode)
	} else {
		err = tx.rw.QueryRowContext(ctx, `SELECT network_id, prefix,
			allocation_mode, address_assignment_mode
			FROM network_prefix_options
			WHERE deleted_at IS NULL AND id = ? AND network_id = ? AND family = 4
			FOR UPDATE`, prefixID, destinationNetwork).Scan(&networkID, &prefixRaw,
			&allocationMode, &assignmentMode)
		if err == nil {
			var sourceActive bool
			err = tx.rw.QueryRowContext(ctx, `SELECT EXISTS (
				SELECT 1 FROM server_nics nic
				JOIN ip_assignments assignment ON assignment.nic_id = nic.id
				JOIN network_prefixes prefix ON prefix.id = assignment.prefix_id
				WHERE nic.id = ? AND nic.lifecycle = 'active'
				  AND assignment.lifecycle = 'active' AND prefix.family = 4
			)`, nicID).Scan(&sourceActive)
			if err == nil && !sourceActive {
				err = sql.ErrNoRows
			}
		}
	}
	if err != nil {
		if errorsIsNoRows(err) {
			return domain.IPv4BlockAllocation{}, fmt.Errorf("%w: NIC and whole-/24 pool reservation do not match", ErrInvalid)
		}
		return domain.IPv4BlockAllocation{}, err
	}
	prefixAddress, valid := parseDBAddress(prefixRaw)
	if !valid || !prefixAddress.Is4() || allocationMode != domain.IPAllocationAddress ||
		assignmentMode != domain.AddressAssignmentWhole24 {
		return domain.IPv4BlockAllocation{}, fmt.Errorf("stored whole-/24 pool is invalid")
	}
	units, err := tx.freeIPv4PoolUnits(ctx, prefixID)
	if err != nil {
		return domain.IPv4BlockAllocation{}, err
	}
	if len(exactUnits) != 0 {
		units = slices.DeleteFunc(units, func(unit netip.Prefix) bool { return !slices.Contains(exactUnits, unit) })
	} else if len(excluded) != 0 {
		units = slices.DeleteFunc(units, func(unit netip.Prefix) bool { return slices.Contains(excluded, unit) })
		randv2.Shuffle(len(units), func(i, j int) { units[i], units[j] = units[j], units[i] })
	}
	if len(units) < int(requested) || len(exactUnits) != 0 && len(units) != int(requested) {
		return domain.IPv4BlockAllocation{}, fmt.Errorf("%w: complete IPv4 /24 units are unavailable", ErrConflict)
	}
	selected := units[:requested]
	slices.SortFunc(selected, func(a, b netip.Prefix) int { return a.Addr().Compare(b.Addr()) })

	allocationID, err := newID("ipv4-block")
	if err != nil {
		return domain.IPv4BlockAllocation{}, err
	}
	_, err = tx.rw.ExecContext(ctx, `INSERT INTO ipv4_block_allocations (
		id, network_id, prefix_id, nic_id, requested_units, lifecycle,
		reservation_operation_id, created_at
	) VALUES (?, ?, ?, ?, ?, 'reserved', ?, ?)`, allocationID, networkID,
		prefixID, nicID, requested, operationID, databaseTime(tx.now))
	if err != nil {
		return domain.IPv4BlockAllocation{}, dbError(err)
	}
	blockUnits := make([]domain.IPv4BlockUnit, len(selected))
	for index, unit := range selected {
		if _, err := tx.rw.ExecContext(ctx, `INSERT INTO ipv4_block_allocation_units (
			allocation_id, prefix_id, unit_prefix
		) VALUES (?, ?, ?)`, allocationID, prefixID, unit.String()); err != nil {
			return domain.IPv4BlockAllocation{}, dbError(err)
		}
		blockUnits[index] = domain.IPv4BlockUnit{Prefix: unit,
			Gateway: ipv4UnitAddress(unit, 1), ActiveAddressCount: 253}
	}
	if err := tx.insertIPv4BlockAssignments(ctx, operationID, nicID, networkID,
		prefixID, allocationID, selected); err != nil {
		return domain.IPv4BlockAllocation{}, err
	}
	addressCount := uint16(requested) * 253
	return domain.IPv4BlockAllocation{
		ID: allocationID, NetworkID: networkID, PrefixID: prefixID, NICID: nicID,
		RequestedUnits: requested, Lifecycle: domain.AllocationReserved,
		ReservationOperationID: operationID, Units: blockUnits,
		OriginalAddressCount: addressCount, ActiveAddressCount: addressCount,
		CreatedAt: tx.now,
	}, nil
}

func (tx *PlatformTx) freeIPv4PoolUnits(ctx context.Context, prefixID string) ([]netip.Prefix, error) {
	rows, err := tx.rw.QueryContext(ctx, `SELECT prefix::text FROM ipv4_pool_units
		WHERE prefix_id = ? AND available ORDER BY prefix`, prefixID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var units []netip.Prefix
	for rows.Next() {
		var raw string
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		unit, err := netip.ParsePrefix(raw)
		if err != nil {
			return nil, err
		}
		units = append(units, unit)
	}
	return units, rows.Err()
}

func (tx *PlatformTx) insertIPv4BlockAssignments(ctx context.Context,
	operationID domain.OperationID, nicID domain.NICID, networkID domain.NetworkID,
	prefixID, allocationID string, units []netip.Prefix) error {
	addresses := make([]string, 0, len(units)*253)
	for _, unit := range units {
		for offset := 2; offset <= 254; offset++ {
			addresses = append(addresses, ipv4UnitAddress(unit, byte(offset)).String())
		}
	}
	return tx.insertIPAssignments(ctx, operationID, nicID, networkID, prefixID, allocationID, addresses)
}

func (tx *PlatformTx) insertIPAssignments(ctx context.Context, operationID domain.OperationID, nicID domain.NICID,
	networkID domain.NetworkID, prefixID, blockID string, addresses []string) error {
	_, err := tx.rw.ExecContext(ctx, `INSERT INTO ip_assignments (
		id, network_id, prefix_id, nic_id, ipv4_block_allocation_id, address, lifecycle,
		reservation_operation_id, created_at
	) SELECT 'ip_' || gen_random_uuid(), ?, ?, ?, ?, address::inet, 'reserved', ?, ?
		FROM unnest(?::text[]) AS addresses(address)`,
		networkID, prefixID, nicID, nullString(blockID), operationID, tx.now, textArray(addresses))
	return dbError(err)
}

func addressStrings(addresses []netip.Addr) []string {
	values := make([]string, len(addresses))
	for i, address := range addresses {
		values[i] = address.Unmap().String()
	}
	return values
}

func (tx *PlatformTx) exactIPsAvailable(ctx context.Context, prefixID string, networkID domain.NetworkID, addresses []string) (bool, error) {
	var available bool
	err := tx.rw.QueryRowContext(ctx, `SELECT NOT EXISTS (
		SELECT FROM unnest(?::inet[]) AS requested(ip)
		WHERE NOT EXISTS (
			SELECT FROM network_ip_ranges r JOIN network_prefixes p ON p.id = r.prefix_id
			WHERE p.id = ? AND p.prefix >>= ip AND ip BETWEEN r.first_address AND r.last_address
		) OR EXISTS (
			SELECT FROM network_ip_reservations WHERE prefix_id = ? AND released_at IS NULL
			  AND ip BETWEEN first_address AND last_address
		) OR EXISTS (
			SELECT FROM ip_assignments WHERE (network_id = ? OR prefix_id = ?) AND address = ip AND lifecycle <> 'released'
		) OR EXISTS (SELECT FROM pending_ptr_addresses WHERE prefix_id = ? AND address = ip)
	)`, textArray(addresses), prefixID, prefixID, networkID, prefixID, prefixID).Scan(&available)
	return available, err
}

// Both import and migration lock the selected pool before reserving addresses.
func (tx *PlatformTx) reserveExactIPs(ctx context.Context, operationID domain.OperationID, nicID domain.NICID,
	networkID domain.NetworkID, prefixID string, addresses []netip.Addr) error {
	values := addressStrings(addresses)
	available, err := tx.exactIPsAvailable(ctx, prefixID, networkID, values)
	if err != nil {
		return err
	}
	if !available {
		return fmt.Errorf("%w: requested IPs are unavailable in pool %s", ErrConflict, prefixID)
	}
	return tx.insertIPAssignments(ctx, operationID, nicID, networkID, prefixID, "", values)
}

// An imported or migrated /24 may have individually released addresses.
func (tx *PlatformTx) retainIPv4BlockAddresses(ctx context.Context, allocationID string, addresses []netip.Addr) error {
	keep := addressStrings(addresses)
	var matched int
	if err := tx.rw.QueryRowContext(ctx, `WITH reserved AS (
			SELECT id, address = ANY(?::inet[]) AS keep FROM ip_assignments
			WHERE ipv4_block_allocation_id = ? AND lifecycle = 'reserved' FOR UPDATE
		), released AS (
			UPDATE ip_assignments SET lifecycle = 'released', released_at = ?
			WHERE id IN (SELECT id FROM reserved WHERE NOT keep)
		)
		SELECT count(*) FROM reserved WHERE keep`, textArray(keep), allocationID, databaseTime(tx.now)).Scan(&matched); err != nil {
		return dbError(err)
	}
	if matched == 0 || matched != len(keep) {
		return fmt.Errorf("%w: IPv4 addresses do not match the reserved /24 units", ErrConflict)
	}
	return nil
}

func (tx *PlatformTx) reserveNextIPs(ctx context.Context, operationID domain.OperationID, nicID domain.NICID, prefixID string, count int) error {
	var networkID domain.NetworkID
	var family int
	var prefixRaw []byte
	var mode domain.IPAllocationMode
	var assignmentMode domain.AddressAssignmentMode
	if err := tx.rw.QueryRowContext(ctx, `SELECT prefix.network_id, prefix.family, prefix.prefix,
		prefix.allocation_mode, prefix.address_assignment_mode
		FROM network_prefix_options prefix
		JOIN server_nics nic ON nic.network_id = prefix.network_id
		WHERE prefix.deleted_at IS NULL AND prefix.id = ? AND nic.id = ? AND nic.lifecycle = 'reserved'
		  AND nic.reservation_operation_id = ?
		FOR UPDATE OF prefix`, prefixID, nicID, operationID).Scan(
		&networkID, &family, &prefixRaw, &mode, &assignmentMode,
	); err != nil {
		if errorsIsNoRows(err) {
			return fmt.Errorf("%w: NIC and Prefix reservation do not match", ErrInvalid)
		}
		return err
	}
	return tx.reserveIPs(ctx, operationID, nicID, prefixID, networkID, family,
		prefixRaw, mode, assignmentMode, ipSequential, nil, count)
}

func (tx *PlatformTx) reserveReplacementIPs(ctx context.Context, operationID domain.OperationID,
	nicID domain.NICID, prefixID string, count int) error {
	var networkID domain.NetworkID
	var family int
	var prefixRaw []byte
	var mode domain.IPAllocationMode
	var assignmentMode domain.AddressAssignmentMode
	err := tx.rw.QueryRowContext(ctx, `SELECT prefix.network_id, prefix.family, prefix.prefix,
		prefix.allocation_mode, prefix.address_assignment_mode
		FROM network_prefix_options prefix
		JOIN server_nics nic ON nic.network_id = prefix.network_id
		WHERE prefix.deleted_at IS NULL AND prefix.id = ? AND nic.id = ? AND nic.lifecycle = 'active'
		FOR UPDATE OF prefix`, prefixID, nicID).Scan(
		&networkID, &family, &prefixRaw, &mode, &assignmentMode)
	if err != nil {
		if errorsIsNoRows(err) {
			return fmt.Errorf("%w: active NIC does not match the selected prefix", ErrInvalid)
		}
		return err
	}
	return tx.reserveIPs(ctx, operationID, nicID, prefixID, networkID, family,
		prefixRaw, mode, assignmentMode, ipRandom, nil, count)
}

func (tx *PlatformTx) reserveIPs(ctx context.Context, operationID domain.OperationID,
	nicID domain.NICID, prefixID string, networkID domain.NetworkID, family int,
	prefixRaw []byte, mode domain.IPAllocationMode,
	assignmentMode domain.AddressAssignmentMode, order ipAllocationOrder,
	excluded []netip.Addr, count int) error {
	prefixAddr, valid := parseDBAddress(prefixRaw)
	if !valid || family == 4 && !prefixAddr.Is4() || family == 6 && !prefixAddr.Is6() ||
		mode != domain.IPAllocationAddress || assignmentMode != domain.AddressAssignmentIndividual {
		return fmt.Errorf("%w: prefix does not allocate individual addresses", ErrInvalid)
	}
	free, err := tx.freePoolAddresses(ctx, prefixID, excluded)
	if err != nil {
		return err
	}
	addresses := make([]string, 0, count)
	for range count {
		address, err := selectIPAddress(free, order)
		if err != nil {
			return err
		}
		addresses = append(addresses, address.String())
		if len(addresses) < count {
			free = availableAddressRanges(free, []addressInterval{{first: address, last: address}})
		}
	}
	return tx.insertIPAssignments(ctx, operationID, nicID, networkID, prefixID, "", addresses)
}

// A child is unavailable until all its PTRs have been removed. UNION counts
// the child once even if several of its addresses are awaiting cleanup.
const unavailableDelegatedPrefixes = `
	SELECT prefix_id, prefix FROM prefix_delegations WHERE lifecycle <> 'released'
	UNION
	SELECT ptr.prefix_id, network(set_masklen(ptr.address, pool.delegated_prefix_length::int))
	FROM pending_ptr_addresses ptr JOIN network_prefixes pool ON pool.id = ptr.prefix_id
	WHERE pool.allocation_mode = 'prefix_delegation'`

// ReserveNextPrefix reserves the first free child without enumerating the pool.
func (tx *PlatformTx) ReserveNextPrefix(ctx context.Context, operationID domain.OperationID,
	nicID domain.NICID, prefixID string) (domain.PrefixDelegation, error) {
	var networkID domain.NetworkID
	var raw []byte
	var parentLength, delegatedLength int
	var mode domain.IPAllocationMode
	if err := tx.rw.QueryRowContext(ctx, `SELECT prefix.network_id, prefix.prefix,
		masklen(prefix.prefix), prefix.allocation_mode, prefix.delegated_prefix_length
		FROM network_prefix_options prefix
		JOIN server_nics nic ON nic.network_id = prefix.network_id
		WHERE prefix.deleted_at IS NULL AND prefix.id = ? AND prefix.family = 6 AND nic.id = ?
		  AND nic.lifecycle = 'reserved' AND nic.reservation_operation_id = ? FOR UPDATE OF prefix`,
		prefixID, nicID, operationID).Scan(&networkID, &raw, &parentLength, &mode,
		&delegatedLength); err != nil {
		if errorsIsNoRows(err) {
			return domain.PrefixDelegation{}, fmt.Errorf("%w: NIC and delegation block do not match", ErrInvalid)
		}
		return domain.PrefixDelegation{}, err
	}
	parentAddress, valid := parseDBAddress(raw)
	if !valid || !parentAddress.Is6() || parentAddress.Is4In6() ||
		mode != domain.IPAllocationPrefixDelegation || delegatedLength <= parentLength || delegatedLength > 128 {
		return domain.PrefixDelegation{}, fmt.Errorf("stored IPv6 delegation block is invalid")
	}
	parent := netip.PrefixFrom(parentAddress, parentLength).Masked()
	blocked, err := readAddressIntervals(ctx, tx.rw, `SELECT prefix, broadcast(prefix)
		FROM (`+unavailableDelegatedPrefixes+`) occupied WHERE prefix_id = ?`, prefixID)
	if err != nil {
		return domain.PrefixDelegation{}, err
	}
	// All occupied intervals are aligned to the pool's fixed child length.
	free := availableAddressRanges([]addressInterval{{first: parent.Addr(), last: lastAddress(parent)}}, blocked)
	if len(free) == 0 {
		return domain.PrefixDelegation{}, fmt.Errorf("%w: IPv6 delegation block is exhausted", ErrConflict)
	}
	candidate := netip.PrefixFrom(free[0].first, delegatedLength)
	return tx.insertPrefixDelegation(ctx, operationID, nicID, networkID, prefixID, candidate)
}

func (tx *PlatformTx) insertPrefixDelegation(ctx context.Context, operationID domain.OperationID, nicID domain.NICID, networkID domain.NetworkID, prefixID string, candidate netip.Prefix) (domain.PrefixDelegation, error) {
	id, err := newID("prefix-delegation")
	if err != nil {
		return domain.PrefixDelegation{}, err
	}
	result, err := tx.rw.ExecContext(ctx, `INSERT INTO prefix_delegations (
		id, network_id, prefix_id, nic_id, prefix, lifecycle, reservation_operation_id, created_at
	) SELECT ?, ?, ?, ?, ?::cidr, 'reserved', ?, ?
	WHERE NOT EXISTS (SELECT FROM (`+unavailableDelegatedPrefixes+`) occupied WHERE prefix_id = ? AND prefix && ?::cidr)`,
		id, networkID, prefixID, nicID, candidate.String(), operationID, databaseTime(tx.now), prefixID, candidate.String())
	if err != nil {
		return domain.PrefixDelegation{}, dbError(err)
	}
	if err := requireChanged(result); err != nil {
		return domain.PrefixDelegation{}, fmt.Errorf("%w: IPv6 prefix %s is unavailable", ErrConflict, candidate)
	}
	return domain.PrefixDelegation{ID: id, NetworkID: networkID, PrefixID: prefixID,
		NICID: nicID, Prefix: candidate, Lifecycle: domain.AllocationReserved,
		ReservationOperationID: operationID, CreatedAt: tx.now}, nil
}

// ActivateNetworkReservation marks a NIC and all its addresses active together.
func (tx *PlatformTx) ActivateNetworkReservation(ctx context.Context, operationID domain.OperationID, nicID domain.NICID) error {
	result, err := tx.rw.ExecContext(ctx, `UPDATE server_nics SET lifecycle = 'active', activated_at = ?
		WHERE id = ? AND reservation_operation_id = ? AND lifecycle = 'reserved'`,
		databaseTime(tx.now), nicID, operationID)
	if err != nil {
		return dbError(err)
	}
	if err := requireChanged(result); err != nil {
		return fmt.Errorf("%w: NIC reservation is unavailable", ErrConflict)
	}
	if _, err := tx.rw.ExecContext(ctx, `UPDATE ip_assignments SET lifecycle = 'active', activated_at = ?
		WHERE nic_id = ? AND reservation_operation_id = ? AND lifecycle = 'reserved'`,
		databaseTime(tx.now), nicID, operationID); err != nil {
		return dbError(err)
	}
	if _, err := tx.rw.ExecContext(ctx, `UPDATE ipv4_block_allocations
		SET lifecycle = 'active', activated_at = ?
		WHERE nic_id = ? AND reservation_operation_id = ? AND lifecycle = 'reserved'`,
		databaseTime(tx.now), nicID, operationID); err != nil {
		return dbError(err)
	}
	if _, err := tx.rw.ExecContext(ctx, `UPDATE prefix_delegations SET lifecycle = 'active', activated_at = ?
		WHERE nic_id = ? AND reservation_operation_id = ? AND lifecycle = 'reserved'`,
		databaseTime(tx.now), nicID, operationID); err != nil {
		return dbError(err)
	}
	placement, err := tx.rw.ExecContext(ctx, `UPDATE nic_placements SET state = 'active', activated_at = ?
		WHERE nic_id = ? AND operation_id = ? AND state = 'reserved'`,
		databaseTime(tx.now), nicID, operationID)
	if err != nil {
		return dbError(err)
	}
	if err := requireChanged(placement); err != nil {
		return fmt.Errorf("%w: NIC placement reservation is unavailable", ErrConflict)
	}
	return nil
}

// ActivateNICReaddress atomically swaps only the address families reserved by
// the Operation. NIC identity, placement and Meter ownership are unchanged.
func (tx *PlatformTx) ActivateNICReaddress(ctx context.Context, operationID domain.OperationID,
	nicID domain.NICID) error {
	var v4, v6 int
	if err := tx.rw.QueryRowContext(ctx, `SELECT count(*) FILTER (WHERE family(address) = 4),
		count(*) FILTER (WHERE family(address) = 6) FROM ip_assignments
		WHERE nic_id = ? AND reservation_operation_id = ? AND lifecycle = 'reserved'`,
		nicID, operationID).Scan(&v4, &v6); err != nil {
		return err
	}
	if v4+v6 == 0 || v6 > 1 {
		return fmt.Errorf("%w: replacement address reservation is unavailable or invalid", ErrConflict)
	}
	if v4 != 0 {
		if err := tx.replaceNICAddressFamily(ctx, operationID, nicID, 4, v4); err != nil {
			return err
		}
	}
	if v6 != 0 {
		return tx.replaceNICAddressFamily(ctx, operationID, nicID, 6, v6)
	}
	return nil
}

// A zero count explicitly clears a family omitted by the migration destination.
func (tx *PlatformTx) replaceNICAddressFamily(ctx context.Context, operationID domain.OperationID,
	nicID domain.NICID, family, count int) error {
	now := databaseTime(tx.now)
	// An imported NIC can receive its first assignment in this family.
	_, err := tx.rw.ExecContext(ctx, `UPDATE ip_assignments SET lifecycle = 'released', released_at = ?
		WHERE id IN (
			SELECT current.id FROM ip_assignments current
			JOIN network_prefixes prefix ON prefix.id = current.prefix_id
			WHERE current.nic_id = ? AND current.lifecycle = 'active' AND prefix.family = ?
			  AND prefix.allocation_mode = 'address'
		)`, now, nicID, family)
	if err != nil {
		return dbError(err)
	}
	activated, err := tx.rw.ExecContext(ctx, `UPDATE ip_assignments assignment
		SET lifecycle = 'active', activated_at = ?, released_at = NULL
		FROM network_prefixes prefix
		WHERE assignment.prefix_id = prefix.id
		  AND assignment.nic_id = ? AND assignment.reservation_operation_id = ?
		  AND assignment.lifecycle = 'reserved' AND prefix.family = ?`,
		now, nicID, operationID, family)
	if err != nil {
		return dbError(err)
	}
	changed, err := activated.RowsAffected()
	if err != nil {
		return err
	}
	if changed != int64(count) {
		return fmt.Errorf("%w: replacement address changed before activation", ErrConflict)
	}
	if family == 4 {
		return tx.replaceNICIPv4Block(ctx, operationID, nicID, now)
	}
	return nil
}

func (tx *PlatformTx) replaceNICIPv4Block(ctx context.Context, operationID domain.OperationID, nicID domain.NICID, now time.Time) error {
	if _, err := tx.rw.ExecContext(ctx, `UPDATE ipv4_block_allocation_units SET released_at = ?
		WHERE allocation_id IN (SELECT id FROM ipv4_block_allocations
			WHERE nic_id = ? AND lifecycle = 'active') AND released_at IS NULL`, now, nicID); err != nil {
		return dbError(err)
	}
	if _, err := tx.rw.ExecContext(ctx, `UPDATE ipv4_block_allocations
		SET lifecycle = 'released', released_at = ?
		WHERE nic_id = ? AND lifecycle = 'active'`, now, nicID); err != nil {
		return dbError(err)
	}
	if _, err := tx.rw.ExecContext(ctx, `UPDATE ipv4_block_allocations
		SET lifecycle = 'active', activated_at = ?
		WHERE nic_id = ? AND reservation_operation_id = ? AND lifecycle = 'reserved'`,
		now, nicID, operationID); err != nil {
		return dbError(err)
	}
	return nil
}

func (tx *PlatformTx) ReleaseNICReaddress(ctx context.Context, operationID domain.OperationID,
	nicID domain.NICID) error {
	result, err := tx.rw.ExecContext(ctx, `UPDATE ip_assignments SET lifecycle = 'released', released_at = ?
		WHERE nic_id = ? AND reservation_operation_id = ? AND lifecycle = 'reserved'`,
		databaseTime(tx.now), nicID, operationID)
	if err != nil {
		return dbError(err)
	}
	if _, err := tx.rw.ExecContext(ctx, `UPDATE ipv4_block_allocation_units SET released_at = ?
		WHERE allocation_id IN (SELECT id FROM ipv4_block_allocations
			WHERE nic_id = ? AND reservation_operation_id = ? AND lifecycle = 'reserved')
		  AND released_at IS NULL`, databaseTime(tx.now), nicID, operationID); err != nil {
		return dbError(err)
	}
	if _, err := tx.rw.ExecContext(ctx, `UPDATE ipv4_block_allocations
		SET lifecycle = 'released', released_at = ?
		WHERE nic_id = ? AND reservation_operation_id = ? AND lifecycle = 'reserved'`,
		databaseTime(tx.now), nicID, operationID); err != nil {
		return dbError(err)
	}
	return requireChanged(result)
}

// ReleaseActiveNICAddress releases one current assignment. A block claim stays
// active until its last assignment is gone.
func (tx *PlatformTx) ReleaseActiveNICAddress(ctx context.Context, nicID domain.NICID,
	assignmentID string) error {
	var discoveredBlock sql.NullString
	if err := tx.rw.QueryRowContext(ctx, `SELECT ipv4_block_allocation_id
		FROM ip_assignments WHERE id = ? AND nic_id = ? AND lifecycle = 'active'`,
		assignmentID, nicID).Scan(&discoveredBlock); err != nil {
		if errorsIsNoRows(err) {
			return fmt.Errorf("%w: active NIC address is unavailable", ErrConflict)
		}
		return err
	}
	if discoveredBlock.Valid {
		var locked string
		if err := tx.rw.QueryRowContext(ctx, `SELECT id FROM ipv4_block_allocations
			WHERE id = ? AND nic_id = ? AND lifecycle = 'active' FOR UPDATE`,
			discoveredBlock.String, nicID).Scan(&locked); err != nil {
			if errorsIsNoRows(err) {
				return fmt.Errorf("%w: active IPv4 block is unavailable", ErrConflict)
			}
			return err
		}
	}
	var blockID sql.NullString
	if err := tx.rw.QueryRowContext(ctx, `SELECT ipv4_block_allocation_id
		FROM ip_assignments WHERE id = ? AND nic_id = ? AND lifecycle = 'active' FOR UPDATE`,
		assignmentID, nicID).Scan(&blockID); err != nil {
		if errorsIsNoRows(err) {
			return fmt.Errorf("%w: active NIC address is unavailable", ErrConflict)
		}
		return err
	}
	if blockID.Valid != discoveredBlock.Valid || blockID.String != discoveredBlock.String {
		return fmt.Errorf("%w: active NIC address changed", ErrConflict)
	}
	now := databaseTime(tx.now)
	result, err := tx.rw.ExecContext(ctx, `UPDATE ip_assignments
		SET lifecycle = 'released', released_at = ?
		WHERE id = ? AND nic_id = ? AND lifecycle = 'active'`, now, assignmentID, nicID)
	if err != nil {
		return dbError(err)
	}
	if err := requireChanged(result); err != nil {
		return fmt.Errorf("%w: active NIC address changed", ErrConflict)
	}
	if !blockID.Valid {
		return nil
	}
	var remaining int
	if err := tx.rw.QueryRowContext(ctx, `SELECT count(*) FROM ip_assignments
		WHERE ipv4_block_allocation_id = ? AND lifecycle = 'active'`,
		blockID.String).Scan(&remaining); err != nil {
		return err
	}
	if remaining != 0 {
		return nil
	}
	return tx.releaseActiveIPv4BlockClaim(ctx, nicID, blockID.String, now)
}

// ReleaseActiveIPv4Block releases one /24 unit, or the whole allocation when unitPrefix is empty.
func (tx *PlatformTx) ReleaseActiveIPv4Block(ctx context.Context, nicID domain.NICID,
	allocationID, unitPrefix string) error {
	var locked string
	if err := tx.rw.QueryRowContext(ctx, `SELECT id FROM ipv4_block_allocations
		WHERE id = ? AND nic_id = ? AND lifecycle = 'active' FOR UPDATE`,
		allocationID, nicID).Scan(&locked); err != nil {
		if errorsIsNoRows(err) {
			return fmt.Errorf("%w: active IPv4 block is unavailable", ErrConflict)
		}
		return err
	}
	if err := tx.requireNICIPv4BlockRelease(ctx, nicID, allocationID, unitPrefix); err != nil {
		return err
	}
	now := databaseTime(tx.now)
	_, err := tx.rw.ExecContext(ctx, `UPDATE ip_assignments
		SET lifecycle = 'released', released_at = ?
		WHERE ipv4_block_allocation_id = ? AND nic_id = ? AND lifecycle = 'active'
		  AND (? = '' OR address <<= NULLIF(?, '')::cidr)`,
		now, allocationID, nicID, unitPrefix, unitPrefix)
	if err != nil {
		return dbError(err)
	}
	if unitPrefix != "" {
		if _, err := tx.rw.ExecContext(ctx, `UPDATE ipv4_block_allocation_units SET released_at = ?
			WHERE allocation_id = ? AND unit_prefix = ?::cidr AND released_at IS NULL`, now, allocationID, unitPrefix); err != nil {
			return dbError(err)
		}
		var remaining bool
		if err := tx.rw.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM ipv4_block_allocation_units
			WHERE allocation_id = ? AND released_at IS NULL)`, allocationID).Scan(&remaining); err != nil {
			return err
		}
		if remaining {
			return nil
		}
	}
	return tx.releaseActiveIPv4BlockClaim(ctx, nicID, allocationID, now)
}

func (tx *PlatformTx) releaseActiveIPv4BlockClaim(ctx context.Context, nicID domain.NICID,
	allocationID string, now time.Time) error {
	if _, err := tx.rw.ExecContext(ctx, `UPDATE ipv4_block_allocation_units SET released_at = ?
		WHERE allocation_id = ? AND released_at IS NULL`, now, allocationID); err != nil {
		return dbError(err)
	}
	result, err := tx.rw.ExecContext(ctx, `UPDATE ipv4_block_allocations
		SET lifecycle = 'released', released_at = ?
		WHERE id = ? AND nic_id = ? AND lifecycle = 'active'`, now, allocationID, nicID)
	if err != nil {
		return dbError(err)
	}
	if err := requireChanged(result); err != nil {
		return fmt.Errorf("%w: active IPv4 block changed", ErrConflict)
	}
	return nil
}

func (tx *PlatformTx) releaseIPv4BlockReservationOperation(ctx context.Context,
	operationID domain.OperationID, now time.Time) error {
	if _, err := tx.rw.ExecContext(ctx, `UPDATE ipv4_block_allocation_units SET released_at = ?
		WHERE allocation_id IN (SELECT id FROM ipv4_block_allocations
			WHERE reservation_operation_id = ? AND lifecycle = 'reserved')
		  AND released_at IS NULL`, now, operationID); err != nil {
		return dbError(err)
	}
	if _, err := tx.rw.ExecContext(ctx, `UPDATE ipv4_block_allocations
		SET lifecycle = 'released', released_at = ?
		WHERE reservation_operation_id = ? AND lifecycle = 'reserved'`, now, operationID); err != nil {
		return dbError(err)
	}
	return nil
}

// ReleaseNetworkReservation releases only resources owned by the named Operation.
func (tx *PlatformTx) ReleaseNetworkReservation(ctx context.Context, operationID domain.OperationID, nicID domain.NICID) error {
	if _, err := tx.rw.ExecContext(ctx, `UPDATE ip_assignments SET lifecycle = 'released', released_at = ?
		WHERE nic_id = ? AND reservation_operation_id = ? AND lifecycle = 'reserved'`,
		databaseTime(tx.now), nicID, operationID); err != nil {
		return dbError(err)
	}
	if _, err := tx.rw.ExecContext(ctx, `UPDATE prefix_delegations SET lifecycle = 'released', released_at = ?
		WHERE nic_id = ? AND reservation_operation_id = ? AND lifecycle = 'reserved'`,
		databaseTime(tx.now), nicID, operationID); err != nil {
		return dbError(err)
	}
	if _, err := tx.rw.ExecContext(ctx, `UPDATE ipv4_block_allocation_units SET released_at = ?
		WHERE allocation_id IN (SELECT id FROM ipv4_block_allocations
			WHERE nic_id = ? AND reservation_operation_id = ? AND lifecycle = 'reserved')
		  AND released_at IS NULL`, databaseTime(tx.now), nicID, operationID); err != nil {
		return dbError(err)
	}
	if _, err := tx.rw.ExecContext(ctx, `UPDATE ipv4_block_allocations
		SET lifecycle = 'released', released_at = ?
		WHERE nic_id = ? AND reservation_operation_id = ? AND lifecycle = 'reserved'`,
		databaseTime(tx.now), nicID, operationID); err != nil {
		return dbError(err)
	}
	result, err := tx.rw.ExecContext(ctx, `UPDATE server_nics SET lifecycle = 'released', released_at = ?
		WHERE id = ? AND reservation_operation_id = ? AND lifecycle = 'reserved'`,
		databaseTime(tx.now), nicID, operationID)
	if err != nil {
		return dbError(err)
	}
	if err := requireChanged(result); err != nil {
		return err
	}
	placement, err := tx.rw.ExecContext(ctx, `UPDATE nic_placements SET state = 'released', released_at = ?
		WHERE nic_id = ? AND operation_id = ? AND state = 'reserved'`,
		databaseTime(tx.now), nicID, operationID)
	if err != nil {
		return dbError(err)
	}
	if err := requireChanged(placement); err != nil {
		return fmt.Errorf("%w: NIC placement reservation is unavailable", ErrConflict)
	}
	return nil
}

func (tx *PlatformTx) requireOperationResourceLock(ctx context.Context, operationID domain.OperationID, kind domain.ResourceKind, id string) error {
	var count int
	if err := tx.rw.QueryRowContext(ctx, `SELECT COUNT(*) FROM operations operation
		JOIN operation_locks lock ON lock.operation_id = operation.id
		WHERE operation.id = ? AND operation.state IN ('queued', 'running', 'cancel_requested')
		  AND lock.resource_kind = ? AND lock.resource_id = ?`,
		operationID, kind, id).Scan(&count); err != nil {
		return err
	}
	if count != 1 {
		return fmt.Errorf("%w: active Operation resource lock is required", ErrConflict)
	}
	return nil
}

func canonicalDNS(addresses []netip.Addr) ([]netip.Addr, string, error) {
	if len(addresses) > 8 {
		return nil, "", fmt.Errorf("%w: at most eight DNS addresses are allowed", ErrInvalid)
	}
	canonical := make([]netip.Addr, 0, len(addresses))
	seen := make(map[netip.Addr]struct{}, len(addresses))
	for _, address := range addresses {
		address = address.Unmap()
		if !address.IsValid() || address.IsUnspecified() || address.IsMulticast() {
			return nil, "", fmt.Errorf("%w: DNS address is invalid", ErrInvalid)
		}
		if _, exists := seen[address]; exists {
			continue
		}
		seen[address] = struct{}{}
		canonical = append(canonical, address)
	}
	slices.SortFunc(canonical, func(a, b netip.Addr) int { return a.Compare(b) })
	stringsList := make([]string, len(canonical))
	for index, address := range canonical {
		stringsList[index] = address.String()
	}
	raw, err := json.Marshal(stringsList)
	return canonical, string(raw), err
}

func nullableUint16(value *uint16) any {
	if value == nil {
		return nil
	}
	return *value
}

func addrOrNil(address netip.Addr) any {
	if !address.IsValid() {
		return nil
	}
	return address.Unmap().String()
}

func randomMAC() (string, error) {
	mac := make([]byte, 6)
	if _, err := rand.Read(mac); err != nil {
		return "", fmt.Errorf("generate MAC: %w", err)
	}
	mac[0] = mac[0]&0xfe | 0x02
	return net.HardwareAddr(mac).String(), nil
}

func isConflict(err error) bool {
	return errors.Is(err, ErrConflict)
}
