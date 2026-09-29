package control

import (
	"context"
	"fmt"
	"net/netip"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/panel/store"
)

// NetworkPrefixCreate registers one address block and may atomically seed
// its first allocatable range. Additional ranges are explicit later mutations.
type NetworkPrefixCreate struct {
	AvailabilityZoneID    domain.AvailabilityZoneID    `json:"availability_zone_id"`
	Prefix                netip.Prefix                 `json:"prefix"`
	Gateway               netip.Addr                   `json:"gateway"`
	AllocationStart       netip.Addr                   `json:"allocation_start"`
	AllocationEnd         netip.Addr                   `json:"allocation_end"`
	AddressAssignmentMode domain.AddressAssignmentMode `json:"address_assignment_mode"`
}

// NetworkDelegationCreate declares an IPv6 parent block and the exact child
// prefix length handed to one Server NIC.
type NetworkDelegationCreate struct {
	AvailabilityZoneID    domain.AvailabilityZoneID `json:"availability_zone_id"`
	Prefix                netip.Prefix              `json:"prefix"`
	DelegatedPrefixLength uint8                     `json:"delegated_prefix_length"`
}

type NetworkIPRangeCreate struct {
	All   bool       `json:"all,omitzero"`
	Start netip.Addr `json:"start"`
	End   netip.Addr `json:"end"`
}

type NetworkIPReservationCreate struct {
	Start  netip.Addr `json:"start"`
	End    netip.Addr `json:"end"`
	Reason string     `json:"reason"`
}

// NetworkHostBindingCreate maps a Network to one verified Host target.
type NetworkHostBindingCreate struct {
	HostID domain.HostID            `json:"host_id"`
	Target domain.NetworkHostTarget `json:"target"`
}

// NetworkCreate creates one Provider-scoped Network and its initial mappings atomically.
type NetworkCreate struct {
	ProviderID            domain.ProviderID          `json:"provider_id"`
	Name                  string                     `json:"name"`
	Kind                  domain.NetworkKind         `json:"kind"`
	Topology              domain.NetworkTopology     `json:"topology"`
	VLANID                *uint16                    `json:"vlan_id,omitzero"`
	DNS                   []netip.Addr               `json:"dns"`
	CountsTowardAllowance bool                       `json:"counts_toward_allowance"`
	Capabilities          domain.NetworkCapabilities `json:"capabilities"`
	ReverseDNSProviderID  string                     `json:"reverse_dns_provider_id,omitempty"`
	Prefixes              []NetworkPrefixCreate      `json:"prefixes"`
	Delegations           []NetworkDelegationCreate  `json:"delegations"`
	Bindings              []NetworkHostBindingCreate `json:"bindings"`
}

// IPGroupAvailabilityZoneChange moves one unused IP group.
type IPGroupAvailabilityZoneChange struct {
	AvailabilityZoneID domain.AvailabilityZoneID `json:"availability_zone_id"`
}

type IPGroupAddressAssignmentModeChange struct {
	AddressAssignmentMode domain.AddressAssignmentMode `json:"address_assignment_mode"`
}

// NetworkCreated returns the complete initial configuration committed by one command.
type NetworkCreated struct {
	Network    domain.Network              `json:"network"`
	Prefixes   []domain.NetworkPrefix      `json:"prefixes"`
	Bindings   []domain.NetworkHostBinding `json:"bindings"`
	Operations []domain.Operation          `json:"operations,omitempty"`
}

type NetworkPrefixCreated struct {
	Prefix     domain.NetworkPrefix `json:"prefix"`
	Operations []domain.Operation   `json:"operations,omitempty"`
}

// NetworkPrefixDeleted identifies the removed CIDR and any policy rollouts.
type NetworkPrefixDeleted struct {
	Prefix     domain.NetworkPrefix `json:"prefix"`
	Operations []domain.Operation   `json:"operations,omitempty"`
}

// DeleteNetworkPrefix removes an unused CIDR without deleting allocation history.
func (service *ManagementService) DeleteNetworkPrefix(ctx context.Context, actor domain.AuthPrincipal,
	command Command, networkID domain.NetworkID, prefixID string) (NetworkPrefixDeleted, bool, error) {
	if err := requireManagement(actor, "providers:write", domain.RoleAdministrator, domain.RoleOperator); err != nil {
		return NetworkPrefixDeleted{}, false, err
	}
	return runCommand(ctx, service, actor, command, "DELETE", "/api/v1/networks/"+string(networkID)+"/prefixes/"+prefixID, nil, 200,
		func(tx *store.PlatformTx) (NetworkPrefixDeleted, error) {
			prefix, err := tx.DeleteNetworkPrefix(ctx, networkID, prefixID)
			if err != nil {
				return NetworkPrefixDeleted{}, err
			}
			operations, err := tx.CreatePlatformBaselineRollouts(ctx, networkID, prefix.ID+":deleted",
				principalRef(actor), command.RequestID+":baseline")
			if err != nil {
				return NetworkPrefixDeleted{}, err
			}
			result := NetworkPrefixDeleted{Prefix: prefix, Operations: operations}
			if err := auditMutation(ctx, tx, actor, command.RequestID, "network.prefix.delete",
				domain.ResourceRef{Kind: domain.ResourceKindNetwork, ID: string(networkID)}, prefix, nil); err != nil {
				return NetworkPrefixDeleted{}, err
			}
			return result, nil
		})
}

func networkPrefixAssignmentMode(mode domain.AddressAssignmentMode) domain.AddressAssignmentMode {
	if mode == "" {
		return domain.AddressAssignmentIndividual
	}
	return mode
}

// CreateNetwork atomically creates a Network and its explicitly supplied ranges and Host mappings.
func (service *ManagementService) CreateNetwork(ctx context.Context, actor domain.AuthPrincipal,
	command Command, input NetworkCreate) (NetworkCreated, bool, error) {
	if err := requireManagement(actor, "providers:write", domain.RoleAdministrator, domain.RoleOperator); err != nil {
		return NetworkCreated{}, false, err
	}
	if len(input.Prefixes)+len(input.Delegations) > 16 || len(input.Bindings) > 200 {
		return NetworkCreated{}, false, fmt.Errorf("%w: Network configuration exceeds platform limits", store.ErrInvalid)
	}
	return runCommand(ctx, service, actor, command, "POST", "/api/v1/networks", input, 201,
		func(tx *store.PlatformTx) (NetworkCreated, error) {
			network, err := tx.CreateNetwork(ctx, store.NetworkCreate{
				ProviderID: input.ProviderID, Name: input.Name, Kind: input.Kind,
				Topology: input.Topology, VLANID: input.VLANID, DNS: input.DNS,
				CountsTowardAllowance: input.CountsTowardAllowance, Capabilities: input.Capabilities,
				ReverseDNSProviderID: input.ReverseDNSProviderID,
			})
			if err != nil {
				return NetworkCreated{}, err
			}
			result := NetworkCreated{Network: network,
				Prefixes: make([]domain.NetworkPrefix, 0, len(input.Prefixes)),
				Bindings: make([]domain.NetworkHostBinding, 0, len(input.Bindings))}
			for _, prefix := range input.Prefixes {
				created, err := tx.AddNetworkPrefix(ctx, network.ID, prefix.AvailabilityZoneID,
					networkPrefixAssignmentMode(prefix.AddressAssignmentMode), prefix.Prefix, prefix.Gateway,
					prefix.AllocationStart, prefix.AllocationEnd)
				if err != nil {
					return NetworkCreated{}, err
				}
				result.Prefixes = append(result.Prefixes, created)
			}
			for _, delegation := range input.Delegations {
				created, err := tx.AddNetworkDelegationPrefix(ctx, network.ID,
					delegation.AvailabilityZoneID, delegation.Prefix,
					delegation.DelegatedPrefixLength)
				if err != nil {
					return NetworkCreated{}, err
				}
				result.Prefixes = append(result.Prefixes, created)
			}
			for _, binding := range input.Bindings {
				created, err := tx.BindNetworkHost(ctx, network.ID, binding.HostID, binding.Target)
				if err != nil {
					return NetworkCreated{}, err
				}
				result.Bindings = append(result.Bindings, created)
			}
			result.Operations, err = tx.CreatePlatformBaselineRollouts(ctx, network.ID, string(network.ID),
				principalRef(actor), command.RequestID+":baseline")
			if err != nil {
				return NetworkCreated{}, err
			}
			if err := auditMutation(ctx, tx, actor, command.RequestID, "network.create",
				domain.ResourceRef{Kind: domain.ResourceKindNetwork, ID: string(network.ID)}, nil, result); err != nil {
				return NetworkCreated{}, err
			}
			return result, nil
		})
}

// ChangeIPGroupAvailabilityZone moves an unused IP group.
func (service *ManagementService) ChangeIPGroupAvailabilityZone(ctx context.Context,
	actor domain.AuthPrincipal, command Command, ipGroupID string,
	input IPGroupAvailabilityZoneChange) (domain.NetworkPrefix, bool, error) {
	if err := requireManagement(actor, "providers:write", domain.RoleAdministrator, domain.RoleOperator); err != nil {
		return domain.NetworkPrefix{}, false, err
	}
	scope := "/api/v1/ip-groups/" + ipGroupID + "/availability-zone"
	return runCommand(ctx, service, actor, command, "PATCH", scope, input, 200,
		func(tx *store.PlatformTx) (domain.NetworkPrefix, error) {
			before, err := tx.GetIPGroup(ctx, ipGroupID)
			if err != nil {
				return domain.NetworkPrefix{}, err
			}
			ipGroup, err := tx.SetIPGroupAvailabilityZone(ctx, ipGroupID,
				input.AvailabilityZoneID)
			if err != nil {
				return domain.NetworkPrefix{}, err
			}
			if ipGroup.AvailabilityZoneID == before.AvailabilityZoneID {
				return ipGroup, nil
			}
			if err := auditMutation(ctx, tx, actor, command.RequestID, "network.ip_group.availability_zone.change",
				domain.ResourceRef{Kind: domain.ResourceKindNetwork, ID: string(ipGroup.NetworkID)},
				before, ipGroup); err != nil {
				return domain.NetworkPrefix{}, err
			}
			return ipGroup, nil
		})
}

// ChangeIPGroupAddressAssignmentMode switches an idle IPv4 pool between
// individual-address and whole-/24 allocation.
func (service *ManagementService) ChangeIPGroupAddressAssignmentMode(ctx context.Context,
	actor domain.AuthPrincipal, command Command, ipGroupID string,
	input IPGroupAddressAssignmentModeChange) (domain.NetworkPrefix, bool, error) {
	if err := requireManagement(actor, "providers:write", domain.RoleAdministrator, domain.RoleOperator); err != nil {
		return domain.NetworkPrefix{}, false, err
	}
	scope := "/api/v1/ip-groups/" + ipGroupID + "/assignment-mode"
	return runCommand(ctx, service, actor, command, "PATCH", scope, input, 200,
		func(tx *store.PlatformTx) (domain.NetworkPrefix, error) {
			before, err := tx.GetIPGroup(ctx, ipGroupID)
			if err != nil {
				return domain.NetworkPrefix{}, err
			}
			ipGroup, err := tx.SetIPGroupAddressAssignmentMode(ctx, ipGroupID,
				input.AddressAssignmentMode)
			if err != nil {
				return domain.NetworkPrefix{}, err
			}
			if ipGroup.AddressAssignmentMode == before.AddressAssignmentMode {
				return ipGroup, nil
			}
			if err := auditMutation(ctx, tx, actor, command.RequestID,
				"network.ip_group.assignment_mode.change",
				domain.ResourceRef{Kind: domain.ResourceKindNetwork, ID: string(ipGroup.NetworkID)},
				before, ipGroup); err != nil {
				return domain.NetworkPrefix{}, err
			}
			return ipGroup, nil
		})
}

// AddNetworkPrefix adds one allocation domain without rewriting existing assignments.
func (service *ManagementService) AddNetworkPrefix(ctx context.Context, actor domain.AuthPrincipal,
	command Command, networkID domain.NetworkID, input NetworkPrefixCreate) (NetworkPrefixCreated, bool, error) {
	if err := requireManagement(actor, "providers:write", domain.RoleAdministrator, domain.RoleOperator); err != nil {
		return NetworkPrefixCreated{}, false, err
	}
	return runCommand(ctx, service, actor, command, "POST", "/api/v1/networks/"+string(networkID)+"/prefixes", input, 201,
		func(tx *store.PlatformTx) (NetworkPrefixCreated, error) {
			prefix, err := tx.AddNetworkPrefix(ctx, networkID, input.AvailabilityZoneID,
				networkPrefixAssignmentMode(input.AddressAssignmentMode), input.Prefix, input.Gateway,
				input.AllocationStart, input.AllocationEnd)
			if err != nil {
				return NetworkPrefixCreated{}, err
			}
			operations, err := tx.CreatePlatformBaselineRollouts(ctx, networkID, prefix.ID,
				principalRef(actor), command.RequestID+":baseline")
			if err != nil {
				return NetworkPrefixCreated{}, err
			}
			result := NetworkPrefixCreated{Prefix: prefix, Operations: operations}
			if err := auditMutation(ctx, tx, actor, command.RequestID, "network.prefix.add",
				domain.ResourceRef{Kind: domain.ResourceKindNetwork, ID: string(networkID)}, nil, result); err != nil {
				return NetworkPrefixCreated{}, err
			}
			return result, nil
		})
}

// ShareNetworkPrefix binds an existing address pool to another compatible Network.
func (service *ManagementService) ShareNetworkPrefix(ctx context.Context, actor domain.AuthPrincipal,
	command Command, networkID domain.NetworkID, prefixID string) (domain.NetworkPrefix, bool, error) {
	if err := requireManagement(actor, "providers:write", domain.RoleAdministrator, domain.RoleOperator); err != nil {
		return domain.NetworkPrefix{}, false, err
	}
	scope := "/api/v1/networks/" + string(networkID) + "/prefixes/" + prefixID
	return runCommand(ctx, service, actor, command, "PUT", scope, struct{}{}, 200,
		func(tx *store.PlatformTx) (domain.NetworkPrefix, error) {
			pool, err := tx.ShareNetworkPrefix(ctx, networkID, prefixID)
			if err != nil {
				return domain.NetworkPrefix{}, err
			}
			if err := auditMutation(ctx, tx, actor, command.RequestID, "network.prefix.share",
				domain.ResourceRef{Kind: domain.ResourceKindNetwork, ID: string(networkID)}, nil, pool); err != nil {
				return domain.NetworkPrefix{}, err
			}
			return pool, nil
		})
}

// AddNetworkDelegation registers one routed IPv6 allocation block.
func (service *ManagementService) AddNetworkDelegation(ctx context.Context, actor domain.AuthPrincipal,
	command Command, networkID domain.NetworkID, input NetworkDelegationCreate) (NetworkPrefixCreated, bool, error) {
	if err := requireManagement(actor, "providers:write", domain.RoleAdministrator, domain.RoleOperator); err != nil {
		return NetworkPrefixCreated{}, false, err
	}
	scope := "/api/v1/networks/" + string(networkID) + "/delegation-prefixes"
	return runCommand(ctx, service, actor, command, "POST", scope, input, 201,
		func(tx *store.PlatformTx) (NetworkPrefixCreated, error) {
			prefix, err := tx.AddNetworkDelegationPrefix(ctx, networkID,
				input.AvailabilityZoneID, input.Prefix,
				input.DelegatedPrefixLength)
			if err != nil {
				return NetworkPrefixCreated{}, err
			}
			operations, err := tx.CreatePlatformBaselineRollouts(ctx, networkID, prefix.ID,
				principalRef(actor), command.RequestID+":baseline")
			if err != nil {
				return NetworkPrefixCreated{}, err
			}
			result := NetworkPrefixCreated{Prefix: prefix, Operations: operations}
			if err := auditMutation(ctx, tx, actor, command.RequestID, "network.delegation.add",
				domain.ResourceRef{Kind: domain.ResourceKindNetwork, ID: string(networkID)}, nil, result); err != nil {
				return NetworkPrefixCreated{}, err
			}
			return result, nil
		})
}

func (service *ManagementService) AddNetworkIPRange(ctx context.Context, actor domain.AuthPrincipal,
	command Command, networkID domain.NetworkID, prefixID string,
	input NetworkIPRangeCreate) (domain.NetworkIPRange, bool, error) {
	if err := requireManagement(actor, "providers:write", domain.RoleAdministrator, domain.RoleOperator); err != nil {
		return domain.NetworkIPRange{}, false, err
	}
	scope := "/api/v1/networks/" + string(networkID) + "/prefixes/" + prefixID + "/ranges"
	return runCommand(ctx, service, actor, command, "POST", scope, input, 201,
		func(tx *store.PlatformTx) (domain.NetworkIPRange, error) {
			item, err := tx.AddNetworkIPRange(ctx, networkID, prefixID, input.Start, input.End, input.All)
			if err != nil {
				return domain.NetworkIPRange{}, err
			}
			if err := auditMutation(ctx, tx, actor, command.RequestID, "network.ip_range.add",
				domain.ResourceRef{Kind: domain.ResourceKindNetwork, ID: string(networkID)}, nil, item); err != nil {
				return domain.NetworkIPRange{}, err
			}
			return item, nil
		})
}

func (service *ManagementService) ReserveNetworkIPRange(ctx context.Context, actor domain.AuthPrincipal,
	command Command, networkID domain.NetworkID, prefixID string,
	input NetworkIPReservationCreate) (domain.IPReservation, bool, error) {
	if err := requireManagement(actor, "providers:write", domain.RoleAdministrator, domain.RoleOperator); err != nil {
		return domain.IPReservation{}, false, err
	}
	scope := "/api/v1/networks/" + string(networkID) + "/prefixes/" + prefixID + "/reservations"
	return runCommand(ctx, service, actor, command, "POST", scope, input, 201,
		func(tx *store.PlatformTx) (domain.IPReservation, error) {
			item, err := tx.ReserveNetworkIPRange(ctx, networkID, prefixID, input.Start, input.End,
				input.Reason, actor.ID)
			if err != nil {
				return domain.IPReservation{}, err
			}
			if err := auditMutation(ctx, tx, actor, command.RequestID, "network.ip_reservation.create",
				domain.ResourceRef{Kind: domain.ResourceKindNetwork, ID: string(networkID)}, nil, item); err != nil {
				return domain.IPReservation{}, err
			}
			return item, nil
		})
}

func (service *ManagementService) ReleaseNetworkIPReservation(ctx context.Context,
	actor domain.AuthPrincipal, command Command, networkID domain.NetworkID,
	prefixID, reservationID string) (domain.IPReservation, bool, error) {
	if err := requireManagement(actor, "providers:write", domain.RoleAdministrator, domain.RoleOperator); err != nil {
		return domain.IPReservation{}, false, err
	}
	scope := "/api/v1/networks/" + string(networkID) + "/prefixes/" + prefixID +
		"/reservations/" + reservationID
	return runCommand(ctx, service, actor, command, "DELETE", scope, struct{}{}, 200,
		func(tx *store.PlatformTx) (domain.IPReservation, error) {
			item, err := tx.ReleaseNetworkIPReservation(ctx, networkID, prefixID, reservationID)
			if err != nil {
				return domain.IPReservation{}, err
			}
			if err := auditMutation(ctx, tx, actor, command.RequestID, "network.ip_reservation.release",
				domain.ResourceRef{Kind: domain.ResourceKindNetwork, ID: string(networkID)}, nil, item); err != nil {
				return domain.IPReservation{}, err
			}
			return item, nil
		})
}

// BindNetworkHost establishes or replaces the exact bridge mapping for one Host.
func (service *ManagementService) BindNetworkHost(ctx context.Context, actor domain.AuthPrincipal,
	command Command, networkID domain.NetworkID, input NetworkHostBindingCreate) (domain.NetworkHostBinding, bool, error) {
	if err := requireManagement(actor, "providers:write", domain.RoleAdministrator, domain.RoleOperator); err != nil {
		return domain.NetworkHostBinding{}, false, err
	}
	scope := "/api/v1/networks/" + string(networkID) + "/host-bindings/" + fmt.Sprint(input.HostID)
	return runCommand(ctx, service, actor, command, "PUT", scope, input, 200,
		func(tx *store.PlatformTx) (domain.NetworkHostBinding, error) {
			binding, err := tx.BindNetworkHost(ctx, networkID, input.HostID, input.Target)
			if err != nil {
				return domain.NetworkHostBinding{}, err
			}
			if err := auditMutation(ctx, tx, actor, command.RequestID, "network.host.bind",
				domain.ResourceRef{Kind: domain.ResourceKindNetwork, ID: string(networkID)}, nil, binding); err != nil {
				return domain.NetworkHostBinding{}, err
			}
			return binding, nil
		})
}

// UnbindNetworkHost releases one Host mapping without removing the Network.
func (service *ManagementService) UnbindNetworkHost(ctx context.Context, actor domain.AuthPrincipal,
	command Command, networkID domain.NetworkID, hostID domain.HostID) (domain.NetworkHostBinding, bool, error) {
	if err := requireManagement(actor, "providers:write", domain.RoleAdministrator, domain.RoleOperator); err != nil {
		return domain.NetworkHostBinding{}, false, err
	}
	scope := "/api/v1/networks/" + string(networkID) + "/host-bindings/" + fmt.Sprint(hostID)
	return runCommand(ctx, service, actor, command, "DELETE", scope, nil, 200,
		func(tx *store.PlatformTx) (domain.NetworkHostBinding, error) {
			binding, err := tx.UnbindNetworkHost(ctx, networkID, hostID)
			if err != nil {
				return domain.NetworkHostBinding{}, err
			}
			if err := auditMutation(ctx, tx, actor, command.RequestID, "network.host.unbind",
				domain.ResourceRef{Kind: domain.ResourceKindNetwork, ID: string(networkID)}, binding, nil); err != nil {
				return domain.NetworkHostBinding{}, err
			}
			return binding, nil
		})
}
