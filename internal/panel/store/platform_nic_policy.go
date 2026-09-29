package store

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/netip"
	"reflect"
	"slices"
	"time"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/nicpolicy"
	"github.com/Ithildur/virtoka/internal/nodeproto"
)

type nativePolicyNIC struct {
	input           domain.NICPolicyInput
	serverID        domain.ServerID
	networkID       domain.NetworkID
	networkKind     domain.NetworkKind
	firewallEnabled bool
	rate            domain.NICRatePolicy
	security        *domain.NICSecurityPolicy
}

// nativeNICPolicySnapshot assembles every active canonical NIC on one Host.
// A binding transition carries tenant rules for the affected Server, while
// other NICs keep their independently committed revision on this Node.
func (tx *PlatformTx) nativeNICPolicySnapshot(ctx context.Context,
	hostID domain.HostID, pendingOperationID domain.OperationID, tenantServerID domain.ServerID) (uint64, []domain.NICPolicyInput, error) {
	inputs, err := tx.nativeNICPolicyInputsIgnoring(ctx, hostID, pendingOperationID, "", tenantServerID)
	if err != nil {
		return 0, nil, err
	}
	generations, err := tx.issueNICPolicyGenerations(ctx, hostID, 1)
	return generations, inputs, err
}

// nativeNICPolicyTransition returns the allocation baseline and the
// post-change policy with separate success and rollback generations. Applying
// the target to the kernel does not advance durable state; rollback has a later
// generation so either outcome can be committed monotonically.
func (tx *PlatformTx) nativeNICPolicyTransition(ctx context.Context, hostID domain.HostID,
	pendingOperationID domain.OperationID, serverID domain.ServerID) (beforeGeneration uint64, before []domain.NICPolicyInput,
	afterGeneration uint64, after []domain.NICPolicyInput, err error) {
	before, err = tx.nativeNICPolicyInputsIgnoring(ctx, hostID, "", pendingOperationID, serverID)
	if err != nil {
		return 0, nil, 0, nil, err
	}
	after, err = tx.nativeNICPolicyInputsIgnoring(ctx, hostID, pendingOperationID, "", serverID)
	if err != nil {
		return 0, nil, 0, nil, err
	}
	last, err := tx.issueNICPolicyGenerations(ctx, hostID, 2)
	if err != nil {
		return 0, nil, 0, nil, err
	}
	return last, before, last - 1, after, nil
}

func (tx *PlatformTx) nativeNICPolicyInputs(ctx context.Context,
	hostID domain.HostID, pendingOperationID domain.OperationID) ([]domain.NICPolicyInput, error) {
	return tx.nativeNICPolicyInputsIgnoring(ctx, hostID, pendingOperationID, "", "")
}

func (tx *PlatformTx) nativeNICPolicyInputsIgnoring(ctx context.Context,
	hostID domain.HostID, pendingOperationID, ignoredRemoval domain.OperationID, tenantServerID domain.ServerID) ([]domain.NICPolicyInput, error) {
	platformLayer, err := tx.platformNetworkBaseline(ctx, hostID)
	if err != nil {
		return nil, err
	}
	items, err := tx.nativePolicyNICs(ctx, hostID, pendingOperationID)
	if err != nil {
		return nil, err
	}
	if err := tx.applyPendingNICChange(ctx, hostID, pendingOperationID, items); err != nil {
		return nil, err
	}
	for _, item := range items {
		if item.security != nil {
			continue
		}
		item.input.IPv4 = compactAddressPrefixes(item.input.IPv4)
		item.input.IPv6 = compactAddressPrefixes(item.input.IPv6)
		item.input.Security = nicpolicy.PlatformSecurityPolicy(item.input.IPv4, item.input.IPv6, item.input.IPv6Delegations)
	}
	if len(items) > domain.MaximumManagedNICsPerHost {
		return nil, fmt.Errorf("Native Host exceeds the canonical NIC policy limit")
	}
	firewallPolicies, err := tx.activeFirewallPolicies(ctx, hostID, items)
	if err != nil {
		return nil, err
	}
	tenantFirewalls, err := tx.tenantNICFirewallLayers(ctx, items, tenantServerID)
	if err != nil {
		return nil, err
	}
	result := make([]domain.NICPolicyInput, 0, len(items))
	for _, item := range items {
		baseline := platformLayer
		if item.networkKind == domain.NetworkKindManagement || item.networkKind == domain.NetworkKindTransfer {
			baseline.Deny = nil
		}
		networkLayer := domain.NICPolicyLayer{Kind: domain.NICPolicyNetwork, Revision: "firewall/none/v1"}
		serverLayer := domain.NICPolicyLayer{Kind: domain.NICPolicyServer, Revision: "firewall/none/v1",
			IngressRate: item.rate.Ingress, EgressRate: item.rate.Egress}
		if item.firewallEnabled {
			if policy, exists := firewallPolicies[firewallScopeKey(domain.FirewallPolicyNetwork,
				string(item.networkID))]; exists {
				networkLayer.Revision = string(policy.id)
				networkLayer.Firewall = slices.Clone(policy.rules)
			}
			policy, exists := firewallPolicies[firewallScopeKey(domain.FirewallPolicyNIC,
				string(item.input.NICID))]
			if !exists {
				policy, exists = firewallPolicies[firewallScopeKey(domain.FirewallPolicyServer,
					string(item.serverID))]
			}
			if !exists {
				policy, exists = firewallPolicies[firewallScopeKey(domain.FirewallPolicyHost,
					fmt.Sprint(hostID))]
			}
			if exists {
				serverLayer.Revision = string(policy.id)
				serverLayer.Firewall = slices.Clone(policy.rules)
			}
		}
		item.input.Layers = []domain.NICPolicyLayer{
			baseline,
			networkLayer,
			serverLayer,
		}
		if tenant, exists := tenantFirewalls[item.input.NICID]; exists {
			item.input.Layers = append(item.input.Layers, tenant)
		}
		canonical, err := nicpolicy.CanonicalInput(item.input)
		if err != nil {
			return nil, fmt.Errorf("compile stored Native NIC %s: %w", item.input.NICID, err)
		}
		result = append(result, canonical)
	}
	result, err = tx.projectNativeNICRemovals(ctx, hostID, pendingOperationID, ignoredRemoval, result)
	if err != nil {
		return nil, err
	}
	slices.SortFunc(result, func(left, right domain.NICPolicyInput) int {
		if left.NICID < right.NICID {
			return -1
		}
		if left.NICID > right.NICID {
			return 1
		}
		return 0
	})
	return result, nil
}

const maximumProtectedPrefixes = 256

func (tx *PlatformTx) platformNetworkBaseline(ctx context.Context,
	hostID domain.HostID) (domain.NICPolicyLayer, error) {
	rows, err := tx.rw.QueryContext(ctx, `SELECT prefix.id, prefix.family, prefix.prefix, masklen(prefix.prefix)
		FROM hosts host
		JOIN networks network ON network.provider_id = host.provider_id
		  AND network.lifecycle = 'active' AND network.kind IN ('management', 'transfer')
		JOIN network_prefix_options prefix ON prefix.network_id = network.id AND prefix.deleted_at IS NULL
		WHERE host.id = ? ORDER BY prefix.id`, hostID)
	if err != nil {
		return domain.NICPolicyLayer{}, err
	}
	defer rows.Close()
	layer := domain.NICPolicyLayer{Kind: domain.NICPolicyPlatform}
	identities := []any{domain.PlatformNetworkBaselineV1}
	for rows.Next() {
		var id string
		var family, bits int
		var raw []byte
		if err := rows.Scan(&id, &family, &raw, &bits); err != nil {
			return domain.NICPolicyLayer{}, err
		}
		address, valid := parseDBAddress(raw)
		address = address.Unmap()
		if !valid || bits < 0 || bits > address.BitLen() ||
			(family == 4) != address.Is4() || family != 4 && family != 6 {
			return domain.NICPolicyLayer{}, fmt.Errorf("stored protected Network prefix is invalid")
		}
		prefix := netip.PrefixFrom(address, bits).Masked().String()
		policyFamily := domain.NICPolicyIPv6
		if family == 4 {
			policyFamily = domain.NICPolicyIPv4
		}
		layer.Deny = append(layer.Deny,
			domain.NICDenyRule{NICRuleMatch: domain.NICRuleMatch{
				Direction: domain.NICPolicyIngress, Family: policyFamily,
				Protocol: domain.NICProtocolAny, SourcePrefix: prefix,
			}},
			domain.NICDenyRule{NICRuleMatch: domain.NICRuleMatch{
				Direction: domain.NICPolicyEgress, Family: policyFamily,
				Protocol: domain.NICProtocolAny, DestinationPrefix: prefix,
			}},
		)
		identities = append(identities, id, prefix)
		if len(layer.Deny) > maximumProtectedPrefixes*2 {
			return domain.NICPolicyLayer{}, fmt.Errorf("platform Network baseline exceeds Host policy capacity")
		}
	}
	if err := rows.Err(); err != nil {
		return domain.NICPolicyLayer{}, err
	}
	layer.Revision = policyRevision("platform-network-baseline", identities...)
	return layer, nil
}

func (tx *PlatformTx) issueNICPolicyGenerations(ctx context.Context, hostID domain.HostID,
	count uint64) (uint64, error) {
	if count == 0 || count > 3 {
		return 0, fmt.Errorf("NIC policy generation count is invalid")
	}
	var generation uint64
	if err := tx.rw.QueryRowContext(ctx, `INSERT INTO host_nic_policy_sequences (host_id, generation, issued_at)
		VALUES (?, ?, ?) ON CONFLICT(host_id) DO UPDATE SET
		generation = host_nic_policy_sequences.generation + excluded.generation,
		issued_at = excluded.issued_at
		RETURNING host_nic_policy_sequences.generation`, hostID, count, databaseTime(tx.now)).Scan(&generation); err != nil {
		return 0, dbError(err)
	}
	if generation < count {
		return 0, fmt.Errorf("NIC policy generation overflow")
	}
	return generation, nil
}

func (tx *PlatformTx) nativePolicyNICs(ctx context.Context, hostID domain.HostID,
	pendingOperationID domain.OperationID) (map[domain.NICID]*nativePolicyNIC, error) {
	return tx.loadNativePolicyNICs(ctx, hostID, pendingOperationID, "")
}

func (tx *PlatformTx) requireNativeFirewallNIC(ctx context.Context, hostID domain.HostID, nicID domain.NICID) error {
	managed, err := tx.loadNativePolicyNICs(ctx, hostID, "", nicID)
	if err != nil {
		return err
	}
	if managed[nicID] == nil {
		return fmt.Errorf("%w: NIC is unavailable to the Native firewall", ErrConflict)
	}
	return nil
}

// A targeted eligibility check needs only the current NIC's device and
// provider ownership. Snapshot callers also load address assignments.
func (tx *PlatformTx) loadNativePolicyNICs(ctx context.Context, hostID domain.HostID,
	pendingOperationID domain.OperationID, nicID domain.NICID) (map[domain.NICID]*nativePolicyNIC, error) {
	// Imported addresses do not supersede explicit filter exceptions. A later
	// readdress replaces bridge grants, while custom nwfilters remain pinned.
	rows, err := tx.rw.QueryContext(ctx, `WITH policies AS NOT MATERIALIZED (
		SELECT p.* FROM native_nic_security_policies p JOIN server_nics n ON n.id = p.nic_id
		WHERE p.source_operation_id = n.reservation_operation_id OR NOT EXISTS (
			SELECT FROM ip_assignments a WHERE a.nic_id = n.id
			  AND a.reservation_operation_id <> n.reservation_operation_id
			  AND (a.activated_at IS NOT NULL OR (a.lifecycle = 'reserved' AND a.reservation_operation_id = ?))
		)
	)
	SELECT nic.id, nic.server_id, binding.generation,
		nic.mac, nic.rate_policy_json, placement.vlan_id, nic.network_id,
		network.kind, nic.firewall_enabled, revision.config_json,
		security.policy_json, security.filter_ref_digest, security.binding_state
		FROM server_nics nic
		JOIN server_bindings binding ON binding.server_id = nic.server_id
		  AND binding.unbound_at IS NULL AND binding.backend_kind = 'native_qemu'
		JOIN native_config_heads head ON head.server_id = nic.server_id
		JOIN native_config_revisions revision ON revision.id = head.committed_revision_id
		JOIN nic_placements placement ON placement.nic_id = nic.id
		  AND placement.binding_generation = binding.generation AND placement.state = 'active'
		JOIN networks network ON network.id = nic.network_id
		LEFT JOIN policies security ON security.nic_id = nic.id
		WHERE binding.host_id = ? AND nic.lifecycle = 'active' AND (? = '' OR nic.id = ?)
		UNION ALL
		SELECT nic.id, nic.server_id, intent.generation,
		nic.mac, nic.rate_policy_json, placement.vlan_id, placement.network_id,
		network.kind, nic.firewall_enabled, migration.config,
		security.policy_json, security.filter_ref_digest, security.binding_state
		FROM (
			SELECT operation_id, source_result_json -> 'configuration' AS config FROM native_migrations
			UNION ALL SELECT operation_id, plan_json -> 'configuration' FROM live_migration_sessions
			UNION ALL SELECT operation_id, destination_native_config_json FROM cross_provider_migrations
				WHERE destination_native_config_json <> 'null'::jsonb
		) migration
		JOIN binding_intents intent ON intent.operation_id = migration.operation_id
		  AND intent.state = 'reserved' AND intent.backend_kind = 'native_qemu'
		JOIN server_nics nic ON nic.server_id = intent.server_id AND nic.lifecycle = 'active'
		JOIN nic_placements placement ON placement.nic_id = nic.id
		  AND placement.binding_generation = intent.generation AND placement.host_id = intent.host_id
		  AND placement.operation_id = intent.operation_id AND placement.state = 'reserved'
		JOIN networks network ON network.id = placement.network_id
		LEFT JOIN policies security ON security.nic_id = nic.id
		WHERE intent.operation_id = ? AND intent.host_id = ?
		ORDER BY 1`, pendingOperationID, hostID, nicID, nicID, pendingOperationID, hostID)
	if err != nil {
		return nil, err
	}
	items := make(map[domain.NICID]*nativePolicyNIC, 128)
	excluded := make(map[domain.NICID]struct{})
	for rows.Next() {
		var item nativePolicyNIC
		var rawMAC databaseMAC
		var rawRate, rawConfig string
		var vlan sql.NullInt64
		var securityRaw, securityFilter, securityState sql.NullString
		if err := rows.Scan(&item.input.NICID, &item.serverID, &item.input.Generation,
			&rawMAC, &rawRate, &vlan, &item.networkID,
			&item.networkKind, &item.firewallEnabled, &rawConfig,
			&securityRaw, &securityFilter, &securityState); err != nil {
			_ = rows.Close()
			return nil, err
		}
		if item.input.Generation == 0 || items[item.input.NICID] != nil {
			_ = rows.Close()
			return nil, fmt.Errorf("stored Native NIC identity is invalid")
		}
		item.rate, err = decodeNICRatePolicy(rawRate)
		if err != nil {
			_ = rows.Close()
			return nil, err
		}
		var config domain.NativeConfig
		if json.Unmarshal([]byte(rawConfig), &config) != nil || config.Validate() != nil {
			_ = rows.Close()
			return nil, fmt.Errorf("stored Native NIC configuration is invalid")
		}
		configured := slices.IndexFunc(config.NICs, func(nic domain.NativeNICAttachment) bool {
			return nic.NICID == item.input.NICID
		})
		if configured < 0 {
			_ = rows.Close()
			return nil, fmt.Errorf("stored Native NIC target is unavailable")
		}
		filterDigest := config.NICs[configured].FilterDigest
		if securityRaw.Valid != securityFilter.Valid || securityRaw.Valid != securityState.Valid {
			_ = rows.Close()
			return nil, fmt.Errorf("stored Native NIC security policy is incomplete")
		}
		if !domain.ValidNativeNICTarget(config.NICs[configured].Target) || !securityRaw.Valid && filterDigest != "" {
			excluded[item.input.NICID] = struct{}{}
			continue
		}
		if config.NICs[configured].VirtFusionPolicyDigest != "" && !securityRaw.Valid {
			// The verified external bridge filter still owns address grants until takeover.
			item.security = &domain.NICSecurityPolicy{Profile: domain.NICSecurityPlatformV1, MACMode: domain.NICSecurityOpen, IPv4Mode: domain.NICSecurityOpen, IPv6Mode: domain.NICSecurityOpen, ARPMode: domain.NICSecurityOpen}
		}
		if securityRaw.Valid {
			var security domain.NICSecurityPolicy
			if json.Unmarshal([]byte(securityRaw.String), &security) != nil ||
				security.Profile != domain.NICSecurityVirtFusionV1 ||
				filterDigest != "" && (securityState.String != "libvirt" ||
					securityFilter.String != filterDigest) ||
				filterDigest == "" && securityState.String != "nftables" {
				_ = rows.Close()
				return nil, fmt.Errorf("stored Native NIC security policy differs from Provider state")
			}
			item.security = &security
		}
		item.input.Target = config.NICs[configured].Target
		item.input.MAC = rawMAC.String()
		item.input.PeerIsolation = item.networkKind != domain.NetworkKindPrivate
		if vlan.Valid {
			if vlan.Int64 < 1 || vlan.Int64 > 4094 {
				_ = rows.Close()
				return nil, fmt.Errorf("stored Native NIC VLAN is invalid")
			}
			value := uint16(vlan.Int64)
			item.input.VLANID = &value
		}
		items[item.input.NICID] = &item
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return nil, err
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	if nicID != "" {
		return items, nil
	}
	// Routed guest IPs are covered by their delegation. Only the transit IP is a next hop.
	addressRows, err := tx.rw.QueryContext(ctx, `WITH addresses AS NOT MATERIALIZED (
		SELECT a.* FROM ip_assignments a JOIN network_prefixes p ON p.id = a.prefix_id
		WHERE p.allocation_mode = 'address'
	)
	SELECT assignment.nic_id, assignment.address
		FROM addresses assignment
		JOIN server_nics nic ON nic.id = assignment.nic_id AND nic.lifecycle = 'active'
		JOIN server_bindings binding ON binding.server_id = nic.server_id
		  AND binding.unbound_at IS NULL AND binding.backend_kind = 'native_qemu'
		WHERE binding.host_id = ? AND assignment.lifecycle = 'active'
		UNION ALL
		SELECT assignment.nic_id, assignment.address
		FROM binding_intents intent
		JOIN server_nics nic ON nic.server_id = intent.server_id AND nic.lifecycle = 'active'
		JOIN nic_placements placement ON placement.nic_id = nic.id AND placement.operation_id = intent.operation_id
		  AND placement.state = 'reserved'
		JOIN addresses assignment ON assignment.nic_id = nic.id
		JOIN network_prefix_bindings pool ON pool.prefix_id = assignment.prefix_id AND pool.network_id = placement.network_id
		WHERE intent.operation_id = ? AND intent.host_id = ? AND intent.state = 'reserved'
		  AND intent.backend_kind = 'native_qemu'
		  AND (assignment.lifecycle = 'active' OR (assignment.lifecycle = 'reserved'
		    AND assignment.reservation_operation_id = intent.operation_id))
		ORDER BY 1, 2`, hostID, pendingOperationID, hostID)
	if err != nil {
		return nil, err
	}
	for addressRows.Next() {
		var nicID domain.NICID
		var raw []byte
		if err := addressRows.Scan(&nicID, &raw); err != nil {
			_ = addressRows.Close()
			return nil, err
		}
		item, exists := items[nicID]
		address, valid := parseDBAddress(raw)
		if _, ignored := excluded[nicID]; ignored {
			continue
		}
		if !valid {
			_ = addressRows.Close()
			return nil, fmt.Errorf("stored Native NIC %s address is invalid", nicID)
		}
		if !exists {
			_ = addressRows.Close()
			return nil, fmt.Errorf("stored Native NIC %s has no effective policy input", nicID)
		}
		address = address.Unmap()
		prefix := netip.PrefixFrom(address, address.BitLen())
		if address.Is4() {
			item.input.IPv4 = append(item.input.IPv4, prefix)
		} else {
			item.input.IPv6 = append(item.input.IPv6, prefix)
		}
	}
	if err := addressRows.Err(); err != nil {
		_ = addressRows.Close()
		return nil, err
	}
	if err := addressRows.Close(); err != nil {
		return nil, err
	}
	delegationRows, err := tx.rw.QueryContext(ctx, `SELECT delegation.nic_id,
		delegation.prefix, masklen(delegation.prefix)
		FROM prefix_delegations delegation
		JOIN server_nics nic ON nic.id = delegation.nic_id AND nic.lifecycle = 'active'
		JOIN server_bindings binding ON binding.server_id = nic.server_id
		  AND binding.unbound_at IS NULL AND binding.backend_kind = 'native_qemu'
		WHERE binding.host_id = ? AND delegation.lifecycle = 'active'
		UNION ALL
		SELECT delegation.nic_id, delegation.prefix, masklen(delegation.prefix)
		FROM binding_intents intent
		JOIN server_nics nic ON nic.server_id = intent.server_id AND nic.lifecycle = 'active'
		JOIN prefix_delegations delegation ON delegation.nic_id = nic.id AND delegation.lifecycle = 'active'
		WHERE intent.operation_id = ? AND intent.host_id = ? AND intent.state = 'reserved'
		  AND intent.backend_kind = 'native_qemu'
		ORDER BY 1, 2`, hostID, pendingOperationID, hostID)
	if err != nil {
		return nil, err
	}
	for delegationRows.Next() {
		var nicID domain.NICID
		var raw []byte
		var bits int
		if err := delegationRows.Scan(&nicID, &raw, &bits); err != nil {
			_ = delegationRows.Close()
			return nil, err
		}
		item, exists := items[nicID]
		address, valid := parseDBAddress(raw)
		if _, ignored := excluded[nicID]; ignored {
			continue
		}
		if !exists || !valid || !address.Is6() || address.Is4In6() || bits < 1 || bits > 128 {
			_ = delegationRows.Close()
			return nil, fmt.Errorf("stored Native NIC prefix delegation is invalid")
		}
		item.input.IPv6Delegations = append(item.input.IPv6Delegations,
			netip.PrefixFrom(address, bits).Masked())
	}
	if err := delegationRows.Err(); err != nil {
		_ = delegationRows.Close()
		return nil, err
	}
	if err := delegationRows.Close(); err != nil {
		return nil, err
	}
	for _, item := range items {
		if item.security != nil {
			item.input.Security = *item.security
		} else {
			item.input.Security = nicpolicy.PlatformSecurityPolicy(item.input.IPv4, item.input.IPv6, item.input.IPv6Delegations)
		}
	}
	return items, nil
}

func (tx *PlatformTx) applyPendingNICChange(ctx context.Context, hostID domain.HostID,
	operationID domain.OperationID, items map[domain.NICID]*nativePolicyNIC) error {
	if operationID == "" {
		return nil
	}
	operation, err := tx.GetOperation(ctx, operationID)
	if err != nil {
		return err
	}
	if operation.Type != domain.OperationTypeServerNICChange {
		return nil
	}
	intent, err := decodeStoredNICChange(operation.Input)
	if err != nil {
		return err
	}
	if intent.Change.IsRemoval() {
		return nil
	}
	switch intent.Change {
	case domain.NICUpdate:
		item := items[intent.NICID]
		if item == nil {
			return fmt.Errorf("%w: Native NIC update target is absent from the Host policy", ErrConflict)
		}
		item.rate = intent.Rate
		item.firewallEnabled = intent.FirewallEnabled
		return nil
	case domain.NICReaddress:
		item := items[intent.NICID]
		if item == nil || item.security != nil {
			return fmt.Errorf("%w: Native NIC address policy is not canonically writable", ErrConflict)
		}
		rows, err := tx.rw.QueryContext(ctx, `SELECT prefix.family, assignment.address
			FROM ip_assignments assignment
			JOIN network_prefixes prefix ON prefix.id = assignment.prefix_id
			WHERE assignment.nic_id = ? AND assignment.lifecycle = 'reserved'
			  AND assignment.reservation_operation_id = ? ORDER BY prefix.family`,
			intent.NICID, operation.ID)
		if err != nil {
			return err
		}
		defer rows.Close()
		replaced := 0
		replacedFamilies := make(map[int]bool, 2)
		for rows.Next() {
			var family int
			var raw []byte
			if err := rows.Scan(&family, &raw); err != nil {
				return err
			}
			address, valid := parseDBAddress(raw)
			if !valid || family == 4 && !address.Is4() || family == 6 && !address.Is6() {
				return fmt.Errorf("stored Native replacement address is invalid")
			}
			prefix := netip.PrefixFrom(address.Unmap(), address.Unmap().BitLen())
			if family == 4 {
				if !replacedFamilies[family] {
					item.input.IPv4 = nil
				}
				item.input.IPv4 = append(item.input.IPv4, prefix)
			} else if family == 6 {
				if replacedFamilies[family] {
					return fmt.Errorf("stored Native replacement IPv6 address is duplicated")
				}
				item.input.IPv6 = []netip.Prefix{prefix}
			} else {
				return fmt.Errorf("stored Native replacement address family is invalid")
			}
			replacedFamilies[family] = true
			replaced++
		}
		if err := rows.Err(); err != nil {
			return err
		}
		if replaced == 0 {
			return fmt.Errorf("%w: Native NIC replacement reservation is unavailable", ErrConflict)
		}
		item.input.Security = nicpolicy.PlatformSecurityPolicy(item.input.IPv4, item.input.IPv6, item.input.IPv6Delegations)
		return nil
	case domain.NICCreate:
		if items[intent.NICID] != nil {
			return fmt.Errorf("%w: Native NIC create target already exists in the Host policy", ErrConflict)
		}
		item, err := tx.reservedNativePolicyNIC(ctx, hostID, operation, intent.NICID)
		if err != nil {
			return err
		}
		items[intent.NICID] = &item
		return nil
	default:
		return fmt.Errorf("%w: stored Native NIC change is invalid", ErrConflict)
	}
}

func decodeStoredNICChange(raw json.RawMessage) (domain.ChangeNICIntent, error) {
	var intent domain.ChangeNICIntent
	if err := json.Unmarshal(raw, &intent); err != nil || intent.NICID == "" {
		return domain.ChangeNICIntent{}, fmt.Errorf("%w: stored Native NIC change is invalid", ErrConflict)
	}
	return intent, nil
}

func compactAddressPrefixes(prefixes []netip.Prefix) []netip.Prefix {
	slices.SortFunc(prefixes, func(left, right netip.Prefix) int {
		if order := left.Addr().Compare(right.Addr()); order != 0 {
			return order
		}
		return left.Bits() - right.Bits()
	})
	prefixes = slices.Compact(prefixes)
	result := make([]netip.Prefix, 0, len(prefixes))
	for _, prefix := range prefixes {
		if len(result) != 0 && result[len(result)-1].Bits() <= prefix.Bits() && result[len(result)-1].Contains(prefix.Addr()) {
			continue
		}
		for len(result) != 0 {
			last := result[len(result)-1]
			if last.Bits() != prefix.Bits() || prefix.Bits() == 0 {
				break
			}
			parent := netip.PrefixFrom(prefix.Addr(), prefix.Bits()-1).Masked()
			if netip.PrefixFrom(last.Addr(), last.Bits()-1).Masked() != parent {
				break
			}
			result = result[:len(result)-1]
			prefix = parent
		}
		result = append(result, prefix)
	}
	return result
}

func (tx *PlatformTx) reservedNativePolicyNIC(ctx context.Context, hostID domain.HostID,
	operation domain.Operation, nicID domain.NICID) (nativePolicyNIC, error) {
	var item nativePolicyNIC
	var rawMAC databaseMAC
	var rawRate string
	var vlan sql.NullInt64
	err := tx.rw.QueryRowContext(ctx, `SELECT nic.id, nic.server_id, binding.generation,
		nic.mac, nic.rate_policy_json, placement.vlan_id, nic.network_id,
		network.kind, nic.firewall_enabled
		FROM server_nics nic
		JOIN server_bindings binding ON binding.server_id = nic.server_id
		  AND binding.unbound_at IS NULL AND binding.backend_kind = 'native_qemu'
		JOIN nic_placements placement ON placement.nic_id = nic.id
		  AND placement.binding_generation = binding.generation AND placement.state = 'reserved'
		  AND placement.operation_id = ? AND placement.host_id = ?
		JOIN networks network ON network.id = nic.network_id
		WHERE nic.id = ? AND nic.lifecycle = 'reserved' AND nic.reservation_operation_id = ?
		  AND binding.host_id = ?`, operation.ID, hostID, nicID, operation.ID, hostID).Scan(
		&item.input.NICID, &item.serverID, &item.input.Generation, &rawMAC, &rawRate,
		&vlan, &item.networkID, &item.networkKind, &item.firewallEnabled)
	if err != nil {
		if errorsIsNoRows(err) {
			return nativePolicyNIC{}, fmt.Errorf("%w: Native NIC reservation is unavailable", ErrConflict)
		}
		return nativePolicyNIC{}, err
	}
	if item.input.Generation == 0 {
		return nativePolicyNIC{}, fmt.Errorf("%w: stored Native NIC reservation is invalid", ErrConflict)
	}
	item.rate, err = decodeNICRatePolicy(rawRate)
	if err != nil {
		return nativePolicyNIC{}, err
	}
	item.input.Target = domain.NativeNICTarget(item.input.NICID)
	item.input.MAC = rawMAC.String()
	item.input.PeerIsolation = item.networkKind != domain.NetworkKindPrivate
	if vlan.Valid {
		if vlan.Int64 < 1 || vlan.Int64 > 4094 {
			return nativePolicyNIC{}, fmt.Errorf("%w: stored Native NIC VLAN is invalid", ErrConflict)
		}
		value := uint16(vlan.Int64)
		item.input.VLANID = &value
	}
	rows, err := tx.rw.QueryContext(ctx, `SELECT address FROM ip_assignments
		WHERE nic_id = ? AND lifecycle = 'reserved' AND reservation_operation_id = ? ORDER BY address`,
		nicID, operation.ID)
	if err != nil {
		return nativePolicyNIC{}, err
	}
	for rows.Next() {
		var raw []byte
		if err := rows.Scan(&raw); err != nil {
			return nativePolicyNIC{}, err
		}
		address, valid := parseDBAddress(raw)
		if !valid {
			return nativePolicyNIC{}, fmt.Errorf("%w: stored Native NIC address is invalid", ErrConflict)
		}
		address = address.Unmap()
		prefix := netip.PrefixFrom(address, address.BitLen())
		if address.Is4() {
			item.input.IPv4 = append(item.input.IPv4, prefix)
		} else {
			item.input.IPv6 = append(item.input.IPv6, prefix)
		}
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return nativePolicyNIC{}, err
	}
	if err := rows.Close(); err != nil {
		return nativePolicyNIC{}, err
	}
	delegations, err := tx.rw.QueryContext(ctx, `SELECT prefix, masklen(prefix)
		FROM prefix_delegations WHERE nic_id = ? AND lifecycle = 'reserved'
		  AND reservation_operation_id = ? ORDER BY prefix`, nicID, operation.ID)
	if err != nil {
		return nativePolicyNIC{}, err
	}
	for delegations.Next() {
		var raw []byte
		var bits int
		if err := delegations.Scan(&raw, &bits); err != nil {
			_ = delegations.Close()
			return nativePolicyNIC{}, err
		}
		address, valid := parseDBAddress(raw)
		if !valid || !address.Is6() || address.Is4In6() || bits < 1 || bits > 128 {
			_ = delegations.Close()
			return nativePolicyNIC{}, fmt.Errorf("%w: stored Native NIC prefix delegation is invalid", ErrConflict)
		}
		item.input.IPv6Delegations = append(item.input.IPv6Delegations,
			netip.PrefixFrom(address, bits).Masked())
	}
	if err := delegations.Err(); err != nil {
		_ = delegations.Close()
		return nativePolicyNIC{}, err
	}
	if err := delegations.Close(); err != nil {
		return nativePolicyNIC{}, err
	}
	item.input.Security = nicpolicy.PlatformSecurityPolicy(item.input.IPv4, item.input.IPv6, item.input.IPv6Delegations)
	return item, nil
}

type activeEmergencyNICPolicy struct {
	id        domain.EmergencyNetworkBlockID
	scope     domain.EmergencyNetworkScope
	scopeID   string
	deny      []domain.NICDenyRule
	expiresAt time.Time
}

// Resolve ports independently of address ownership, traffic control and tenant rules.
func (tx *PlatformTx) emergencyPolicy(ctx context.Context, host domain.Host) (*nodeproto.EmergencyPolicy, error) {
	blocks, err := tx.activeEmergencyNICPolicies(ctx)
	policy := &nodeproto.EmergencyPolicy{}
	if err != nil || len(blocks) == 0 {
		return policy, err
	}
	rows, err := tx.rw.QueryContext(ctx, `SELECT binding.server_id, binding.pve_guest_type, binding.pve_vmid,
		nic.id, nic.device_index, nic.mac::text, nic.network_id, COALESCE(attachment ->> 'target', '')
		FROM server_bindings binding
		JOIN server_nics nic ON nic.server_id = binding.server_id AND nic.lifecycle = 'active'
		LEFT JOIN native_config_heads head ON head.server_id = binding.server_id
		LEFT JOIN native_config_revisions revision ON revision.id = head.committed_revision_id
		LEFT JOIN LATERAL jsonb_array_elements(revision.config_json -> 'nics') attachment
			ON attachment ->> 'nic_id' = nic.id
		WHERE binding.host_id = ? AND binding.provider_id = ? AND binding.unbound_at IS NULL
		ORDER BY nic.id COLLATE "C"`, host.ID, host.ProviderID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	selected := make([]nodeproto.EmergencyBlock, len(blocks))
	for rows.Next() {
		var port nodeproto.EmergencyPort
		var serverID domain.ServerID
		var networkID domain.NetworkID
		var guest sql.NullString
		var vmid sql.NullInt64
		var index uint8
		var mac string
		if err := rows.Scan(&serverID, &guest, &vmid, &port.NICID, &index, &mac, &networkID, &port.Target); err != nil {
			return nil, err
		}
		if host.Profile == domain.NodeProfilePVE {
			port.Target = domain.PVENICTarget(domain.PVEGuestType(guest.String), uint32(vmid.Int64), index)
			port.MAC = mac
		}
		position := len(policy.Ports)
		for i, block := range blocks {
			if !block.applies(host.ID, host.ProviderID, serverID, networkID, port.NICID) {
				continue
			}
			if !domain.ValidNativeNICTarget(port.Target) {
				selected[i].Missing = true
				continue
			}
			if len(policy.Ports) == position {
				policy.Ports = append(policy.Ports, port)
			}
			selected[i].Ports = append(selected[i].Ports, uint16(position))
		}
	}
	for i, block := range blocks {
		entry := selected[i]
		if entry.Missing || len(entry.Ports) > 0 {
			entry.ID, entry.Deny, entry.ExpiresAt = block.id, block.deny, block.expiresAt
			policy.Blocks = append(policy.Blocks, entry)
		}
	}
	return policy, rows.Err()
}

func (policy activeEmergencyNICPolicy) applies(hostID domain.HostID, providerID domain.ProviderID,
	serverID domain.ServerID, networkID domain.NetworkID, nicID domain.NICID) bool {
	switch policy.scope {
	case domain.EmergencyScopeGlobal:
		return true
	case domain.EmergencyScopeProvider:
		return policy.scopeID == string(providerID)
	case domain.EmergencyScopeHost:
		return policy.scopeID == fmt.Sprint(hostID)
	case domain.EmergencyScopeNetwork:
		return policy.scopeID == string(networkID)
	case domain.EmergencyScopeServer:
		return policy.scopeID == string(serverID)
	case domain.EmergencyScopeNIC:
		return policy.scopeID == string(nicID)
	default:
		return false
	}
}

func (tx *PlatformTx) activeEmergencyNICPolicies(ctx context.Context) ([]activeEmergencyNICPolicy, error) {
	rows, err := tx.rw.QueryContext(ctx, `SELECT block.id, block.scope_kind, block.scope_id,
		block.deny_json, block.expires_at
		FROM emergency_network_blocks block
		LEFT JOIN emergency_network_block_approvals approval ON approval.block_id = block.id
		LEFT JOIN emergency_network_block_revocations revocation ON revocation.block_id = block.id
		WHERE revocation.block_id IS NULL AND block.expires_at > ?
		  AND (block.approval_required = FALSE OR approval.block_id IS NOT NULL)
		ORDER BY block.id`, databaseTime(tx.now))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	policies := make([]activeEmergencyNICPolicy, 0, 16)
	for rows.Next() {
		var policy activeEmergencyNICPolicy
		var raw string
		var expiresAt time.Time
		if err := rows.Scan(&policy.id, &policy.scope, &policy.scopeID, &raw, &expiresAt); err != nil {
			return nil, err
		}
		if json.Unmarshal([]byte(raw), &policy.deny) != nil {
			return nil, fmt.Errorf("stored emergency deny policy is invalid")
		}
		canonical, err := nicpolicy.CanonicalEmergencyDeny(policy.deny)
		if err != nil || !reflect.DeepEqual(canonical, policy.deny) {
			return nil, fmt.Errorf("stored emergency deny policy is not canonical")
		}
		policy.expiresAt, err = readTime(expiresAt)
		if err != nil || !policy.expiresAt.After(tx.now) {
			return nil, fmt.Errorf("stored active emergency expiry is invalid")
		}
		policies = append(policies, policy)
		if len(policies) > 1_024 {
			return nil, fmt.Errorf("active emergency policy exceeds platform capacity")
		}
	}
	return policies, rows.Err()
}

func policyRevision(kind string, identities ...any) string {
	hash := sha256.New()
	for _, identity := range identities {
		_, _ = fmt.Fprint(hash, identity, "\x00")
	}
	return kind + "_" + hex.EncodeToString(hash.Sum(nil)[:12])
}
