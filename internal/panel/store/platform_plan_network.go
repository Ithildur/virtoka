package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/Ithildur/virtoka/internal/domain"
)

type provisionNetworkAllocation struct {
	IPv4Addresses uint8
	IPv424Units   uint8
	IPv6          bool
	IPv6Optional  bool
}

type profileNetworkResources struct {
	IPv4                  bool
	AddressAssignmentMode domain.AddressAssignmentMode
	IPv6                  bool
	IPv6PrefixLength      uint8
}

func (tx *PlatformTx) operationNetworkAllocations(ctx context.Context, operation domain.Operation,
	profile domain.ProvisioningProfileSpec) ([]provisionNetworkAllocation, error) {
	revisionID, err := operationSingleResource(operation, domain.ResourceKindPlanRevision)
	if err != nil {
		return nil, err
	}
	var raw string
	if err := tx.rw.QueryRowContext(ctx, `SELECT spec_json FROM plan_revisions WHERE id = ?`,
		revisionID).Scan(&raw); err != nil {
		return nil, err
	}
	var plan domain.PlanSpec
	if json.Unmarshal([]byte(raw), &plan) != nil || plan.Validate() != nil {
		return nil, fmt.Errorf("stored Plan revision is invalid")
	}
	return tx.profileNetworkAllocations(ctx, plan, profile)
}

func (tx *PlatformTx) currentServerPlan(ctx context.Context,
	serverID domain.ServerID) (domain.PlanSpec, error) {
	var raw string
	if err := tx.rw.QueryRowContext(ctx, `SELECT revision.spec_json
		FROM server_entitlements entitlement
		JOIN plan_revisions revision ON revision.id = entitlement.plan_revision_id
		WHERE entitlement.server_id = ? AND entitlement.effective_from <= ?
		  AND (entitlement.effective_until IS NULL OR entitlement.effective_until > ?)`,
		serverID, databaseTime(tx.now), databaseTime(tx.now)).Scan(&raw); err != nil {
		if errorsIsNoRows(err) {
			return domain.PlanSpec{}, fmt.Errorf("%w: current Server entitlement is unavailable", ErrConflict)
		}
		return domain.PlanSpec{}, err
	}
	var plan domain.PlanSpec
	if json.Unmarshal([]byte(raw), &plan) != nil || plan.Validate() != nil {
		return domain.PlanSpec{}, fmt.Errorf("stored Plan revision is invalid")
	}
	return plan, nil
}

// profileNetworkAllocations resolves commercial IP entitlements against the
// concrete pools pinned by a delivery revision.
func (tx *PlatformTx) profileNetworkAllocations(ctx context.Context, plan domain.PlanSpec,
	profile domain.ProvisioningProfileSpec) ([]provisionNetworkAllocation, error) {
	return profileNetworkAllocations(ctx, tx.rw, plan, profile)
}

func profileNetworkAllocations(ctx context.Context, reader sqlQueryer, plan domain.PlanSpec,
	profile domain.ProvisioningProfileSpec) ([]provisionNetworkAllocation, error) {
	resources, err := resolveProfileNetworkResources(ctx, reader, profile)
	if err != nil {
		return nil, err
	}
	return planNetworkAllocations(plan, resources)
}

func resolveProfileNetworkResources(ctx context.Context, reader sqlQueryer,
	profile domain.ProvisioningProfileSpec) ([]profileNetworkResources, error) {
	resources := make([]profileNetworkResources, len(profile.Networks))
	for index, attachment := range profile.Networks {
		item, err := resolveNetworkResources(ctx, reader, index, attachment)
		if err != nil {
			return nil, err
		}
		resources[index] = item
	}
	return resources, nil
}

func resolveNetworkResources(ctx context.Context, reader sqlQueryer, index int,
	attachment domain.NetworkAttachmentSpec) (profileNetworkResources, error) {
	var resources profileNetworkResources
	if attachment.IPv4PrefixID != "" {
		_, assignmentMode, err := addressPrefixContract(ctx, reader, attachment.NetworkID,
			attachment.IPv4PrefixID, 4)
		if err != nil {
			if errors.Is(err, ErrConflict) {
				return resources, fmt.Errorf("%w: NIC %d IPv4 pool is incompatible", ErrConflict, index+1)
			}
			return resources, err
		}
		resources.IPv4 = true
		resources.AddressAssignmentMode = assignmentMode
	}
	if attachment.IPv6PrefixID == "" {
		if attachment.IPv6DelegationPrefixID != "" {
			return resources, fmt.Errorf("%w: NIC %d IPv6 delegation lacks a next-hop pool", ErrConflict, index+1)
		}
		return resources, nil
	}
	length, _, err := addressPrefixContract(ctx, reader, attachment.NetworkID,
		attachment.IPv6PrefixID, 6)
	if err != nil {
		if errors.Is(err, ErrConflict) {
			return resources, fmt.Errorf("%w: NIC %d IPv6 address pool is incompatible", ErrConflict, index+1)
		}
		return resources, err
	}
	if attachment.IPv6DelegationPrefixID != "" {
		length, err = delegatedPrefixLength(ctx, reader, attachment.NetworkID,
			attachment.IPv6DelegationPrefixID)
		if err != nil {
			if errors.Is(err, ErrConflict) {
				return resources, fmt.Errorf("%w: NIC %d IPv6 delegation pool is incompatible", ErrConflict, index+1)
			}
			return resources, err
		}
	}
	resources.IPv6, resources.IPv6PrefixLength = true, length
	return resources, nil
}

func planNetworkAllocations(plan domain.PlanSpec,
	resources []profileNetworkResources) ([]provisionNetworkAllocation, error) {
	allocations := make([]provisionNetworkAllocation, len(resources))
	if len(plan.Networks) != len(resources) {
		return nil, fmt.Errorf("%w: Plan network entitlements do not match the Provisioning Profile NICs", ErrConflict)
	}
	for index, entitlement := range plan.Networks {
		allocation, err := matchNetworkAllocation(index, entitlement, resources[index])
		if err != nil {
			return nil, err
		}
		allocations[index] = allocation
	}
	return allocations, nil
}

func (tx *PlatformTx) networkAllocation(ctx context.Context, index int,
	entitlement domain.NICEntitlement, intent domain.ChangeNICIntent) (provisionNetworkAllocation, error) {
	resources, err := resolveNetworkResources(ctx, tx.rw, index, domain.NetworkAttachmentSpec{
		NetworkID: intent.NetworkID, IPv4PrefixID: intent.IPv4PrefixID,
		IPv6PrefixID: intent.IPv6PrefixID, IPv6DelegationPrefixID: intent.IPv6DelegationPrefixID,
	})
	if err != nil {
		return provisionNetworkAllocation{}, err
	}
	if intent.Change == domain.NICReaddress && resources.IPv6 {
		// Readdress replaces the next hop and keeps the delegated subnet.
		length, err := tx.activeDelegationPrefixLength(ctx, intent.NICID)
		if err != nil {
			return provisionNetworkAllocation{}, err
		}
		if length != 0 {
			resources.IPv6PrefixLength = length
		}
	}
	return matchNetworkAllocation(index, entitlement, resources)
}

func matchNetworkAllocation(index int, entitlement domain.NICEntitlement,
	resources profileNetworkResources) (provisionNetworkAllocation, error) {
	var allocation provisionNetworkAllocation
	if resources.IPv4 {
		switch {
		case entitlement.IPv4Addresses == 0 && entitlement.IPv424Units == 0:
			return allocation, fmt.Errorf("%w: NIC %d has IPv4 resources outside the Plan", ErrConflict, index+1)
		case entitlement.IPv4Addresses != 0 && resources.AddressAssignmentMode != domain.AddressAssignmentIndividual:
			return allocation, fmt.Errorf("%w: NIC %d requires an individual IPv4 pool", ErrConflict, index+1)
		case entitlement.IPv424Units != 0 && resources.AddressAssignmentMode != domain.AddressAssignmentWhole24:
			return allocation, fmt.Errorf("%w: NIC %d requires a whole-/24 IPv4 pool", ErrConflict, index+1)
		}
		allocation.IPv4Addresses = entitlement.IPv4Addresses
		allocation.IPv424Units = entitlement.IPv424Units
	}
	if resources.IPv6 {
		if entitlement.IPv6PrefixLength == 0 || resources.IPv6PrefixLength != entitlement.IPv6PrefixLength {
			return allocation, fmt.Errorf("%w: NIC %d IPv6 prefix length does not match the Plan", ErrConflict, index+1)
		}
		allocation.IPv6, allocation.IPv6Optional = true, entitlement.IPv6Optional
	}
	return allocation, nil
}

func (tx *PlatformTx) activeDelegationPrefixLength(ctx context.Context,
	nicID domain.NICID) (uint8, error) {
	var count, bits int
	if err := tx.rw.QueryRowContext(ctx, `SELECT COUNT(*), COALESCE(MAX(masklen(prefix)), 0)
		FROM prefix_delegations WHERE nic_id = ? AND lifecycle = 'active'`, nicID).Scan(&count, &bits); err != nil {
		return 0, err
	}
	if count > 1 || bits < 0 || bits > 128 {
		return 0, fmt.Errorf("stored NIC IPv6 delegation is invalid")
	}
	return uint8(bits), nil
}

func addressPrefixContract(ctx context.Context, reader sqlQueryer, networkID domain.NetworkID,
	prefixID string, family int) (uint8, domain.AddressAssignmentMode, error) {
	var storedFamily, bits int
	var mode domain.IPAllocationMode
	var assignmentMode domain.AddressAssignmentMode
	if err := reader.QueryRowContext(ctx, `SELECT prefix.family, masklen(prefix.prefix),
		prefix.allocation_mode, prefix.address_assignment_mode FROM network_prefix_options prefix
		JOIN server_networks network ON network.id = prefix.network_id
		WHERE prefix.deleted_at IS NULL AND prefix.id = ? AND prefix.network_id = ?`,
		prefixID, networkID).Scan(&storedFamily, &bits, &mode, &assignmentMode); err != nil {
		if errorsIsNoRows(err) {
			return 0, "", fmt.Errorf("%w: address prefix is unavailable", ErrConflict)
		}
		return 0, "", err
	}
	if storedFamily != family || mode != domain.IPAllocationAddress || bits < 0 ||
		family == 4 && bits > 32 || family == 6 && bits > 128 ||
		assignmentMode != domain.AddressAssignmentIndividual && assignmentMode != domain.AddressAssignmentWhole24 ||
		family != 4 && assignmentMode != domain.AddressAssignmentIndividual {
		return 0, "", fmt.Errorf("stored address prefix is invalid")
	}
	return uint8(bits), assignmentMode, nil
}

func delegatedPrefixLength(ctx context.Context, reader sqlQueryer, networkID domain.NetworkID,
	prefixID string) (uint8, error) {
	var family, bits int
	var mode domain.IPAllocationMode
	if err := reader.QueryRowContext(ctx, `SELECT prefix.family, prefix.delegated_prefix_length,
		prefix.allocation_mode FROM network_prefix_options prefix
		JOIN server_networks network ON network.id = prefix.network_id
		WHERE prefix.deleted_at IS NULL AND prefix.id = ? AND prefix.network_id = ?`,
		prefixID, networkID).Scan(&family, &bits, &mode); err != nil {
		if errorsIsNoRows(err) {
			return 0, fmt.Errorf("%w: delegated prefix is unavailable", ErrConflict)
		}
		return 0, err
	}
	if family != 6 || mode != domain.IPAllocationPrefixDelegation || bits < 1 || bits > 128 {
		return 0, fmt.Errorf("stored delegated prefix is invalid")
	}
	return uint8(bits), nil
}

func (tx *PlatformTx) requireIPGroupsInZone(ctx context.Context,
	zoneID domain.AvailabilityZoneID, prefixIDs ...string) error {
	for _, prefixID := range prefixIDs {
		if prefixID == "" {
			continue
		}
		var available bool
		if err := tx.rw.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM network_prefixes
			WHERE deleted_at IS NULL AND id = ? AND availability_zone_id = ?)`, prefixID, zoneID).Scan(&available); err != nil {
			return err
		}
		if !available {
			return fmt.Errorf("%w: IP group %s is outside the Host availability zone", ErrConflict, prefixID)
		}
	}
	return nil
}

func (tx *PlatformTx) reserveNICIPs(ctx context.Context, operationID domain.OperationID,
	nicID domain.NICID, attachment domain.NetworkAttachmentSpec,
	allocation provisionNetworkAllocation) error {
	if allocation.IPv424Units != 0 {
		if _, err := tx.ReserveIPv4Units(ctx, operationID, nicID,
			attachment.IPv4PrefixID, allocation.IPv424Units); err != nil {
			return err
		}
	}
	if allocation.IPv4Addresses > 0 {
		if err := tx.reserveNextIPs(ctx, operationID, nicID, attachment.IPv4PrefixID, int(allocation.IPv4Addresses)); err != nil {
			return err
		}
	}
	if !allocation.IPv6 {
		return nil
	}
	reserveIPv6 := func() error {
		if err := tx.reserveNextIPs(ctx, operationID, nicID, attachment.IPv6PrefixID, 1); err != nil {
			return err
		}
		if attachment.IPv6DelegationPrefixID != "" {
			if _, err := tx.ReserveNextPrefix(ctx, operationID, nicID,
				attachment.IPv6DelegationPrefixID); err != nil {
				return err
			}
		}
		return nil
	}
	if !allocation.IPv6Optional {
		return reserveIPv6()
	}
	if _, err := tx.rw.ExecContext(ctx, `SAVEPOINT optional_ipv6`); err != nil {
		return err
	}
	if err := reserveIPv6(); err != nil {
		if _, rollbackErr := tx.rw.ExecContext(ctx, `ROLLBACK TO SAVEPOINT optional_ipv6`); rollbackErr != nil {
			return fmt.Errorf("reserve optional IPv6: %v; rollback savepoint: %w", err, rollbackErr)
		}
		if _, releaseErr := tx.rw.ExecContext(ctx, `RELEASE SAVEPOINT optional_ipv6`); releaseErr != nil {
			return releaseErr
		}
		if errors.Is(err, ErrConflict) {
			return nil
		}
		return err
	}
	_, err := tx.rw.ExecContext(ctx, `RELEASE SAVEPOINT optional_ipv6`)
	return err
}

type planNetwork []planNIC

type planNIC struct {
	index, ipv4Count, ipv6Count, ipv6Length int
	blockCount, blockUnits                  int
	delegationCount, delegationLength       int
}

// Aggregate each allocation type separately so blocks and delegations never
// multiply address counts. All candidate plans share the same observation.
func readPlanNetwork(ctx context.Context, queryer sqlReader, serverID domain.ServerID) (planNetwork, error) {
	rows, err := queryer.QueryContext(ctx, `SELECT nic.device_index, ip.v4, ip.v6, ip.length,
		blocks.count, blocks.units, delegated.count, delegated.length
		FROM server_nics nic
		CROSS JOIN LATERAL (
			SELECT COUNT(*) FILTER (WHERE prefix.family = 4) AS v4,
				COUNT(*) FILTER (WHERE prefix.family = 6) AS v6,
				COALESCE(MAX(masklen(prefix.prefix)) FILTER (WHERE prefix.family = 6), 0) AS length
			FROM ip_assignments assignment JOIN network_prefixes prefix ON prefix.id = assignment.prefix_id
			WHERE assignment.nic_id = nic.id AND assignment.lifecycle = 'active' AND prefix.allocation_mode = 'address'
		) ip
		CROSS JOIN LATERAL (
			SELECT COUNT(DISTINCT allocation.id) AS count, COUNT(*) AS units
			FROM ipv4_block_allocations allocation
			JOIN ipv4_block_allocation_units unit ON unit.allocation_id = allocation.id AND unit.released_at IS NULL
			WHERE allocation.nic_id = nic.id AND allocation.lifecycle = 'active'
		) blocks
		CROSS JOIN LATERAL (
			SELECT COUNT(*) AS count, COALESCE(MAX(masklen(prefix)), 0) AS length
			FROM prefix_delegations WHERE nic_id = nic.id AND lifecycle = 'active'
		) delegated
		WHERE nic.server_id = ? AND nic.lifecycle = 'active' ORDER BY nic.device_index`, serverID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	nics := make(planNetwork, 0, 8)
	for rows.Next() {
		var nic planNIC
		if err := rows.Scan(&nic.index, &nic.ipv4Count, &nic.ipv6Count, &nic.ipv6Length,
			&nic.blockCount, &nic.blockUnits, &nic.delegationCount, &nic.delegationLength); err != nil {
			return nil, err
		}
		nics = append(nics, nic)
	}
	return nics, rows.Err()
}

func serverWithinPlanNetwork(ctx context.Context, queryer sqlReader,
	serverID domain.ServerID, plan domain.PlanSpec) (bool, error) {
	nics, err := readPlanNetwork(ctx, queryer, serverID)
	if err != nil {
		return false, err
	}
	return nics.matches(plan.Networks), nil
}

func (nics planNetwork) matches(networks []domain.NICEntitlement) bool {
	if len(nics) != len(networks) {
		return false
	}
	for index, nic := range nics {
		if nic.index != index || !nic.matches(networks[index]) {
			return false
		}
	}
	return true
}

func (nic planNIC) matches(required domain.NICEntitlement) bool {
	if nic.ipv6Count > 1 || nic.delegationCount > 1 || nic.delegationCount != 0 && nic.ipv6Count == 0 {
		return false
	}
	if nic.blockCount != 0 {
		units := int(required.IPv424Units)
		if nic.blockCount != 1 || nic.blockUnits != units || nic.ipv4Count == 0 || nic.ipv4Count > units*253 {
			return false
		}
	} else if nic.ipv4Count != 0 && nic.ipv4Count != int(required.IPv4Addresses) {
		return false
	}
	if nic.ipv6Count == 0 {
		return true
	}
	length := nic.ipv6Length
	if nic.delegationCount != 0 {
		length = nic.delegationLength
	}
	return required.IPv6PrefixLength != 0 && length == int(required.IPv6PrefixLength)
}
