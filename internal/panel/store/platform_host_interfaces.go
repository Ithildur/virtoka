package store

import (
	"context"
	"encoding/json/v2"
	"fmt"
	"slices"
	"strings"

	"github.com/Ithildur/virtoka/internal/domain"
)

// HostNetworkInterface describes an interface observed in Node inventory.
type HostNetworkInterface struct {
	Name      string   `json:"name"`
	Kind      string   `json:"kind"`
	Active    bool     `json:"active"`
	Members   []string `json:"members"`
	Addresses []string `json:"addresses"`
	VLANAware bool     `json:"vlan_aware"`
}

// ListHostNetworkInterfaces returns interfaces observed on the Host.
func (s *Platform) ListHostNetworkInterfaces(ctx context.Context, hostID domain.HostID) ([]HostNetworkInterface, error) {
	host, err := s.GetHost(ctx, hostID)
	if err != nil {
		return nil, err
	}
	items := []HostNetworkInterface{}
	switch host.Profile {
	case domain.NodeProfilePVE:
		rows, err := s.db.QueryContext(ctx, `SELECT interface_name, interface_kind, active,
			vlan_aware, bridge_ports_json, bond_slaves_json, vlan_parent, ipv4_cidr, ipv6_cidr
			FROM pve_network_inventory WHERE host_id = ?`, hostID)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		for rows.Next() {
			item := HostNetworkInterface{Members: []string{}, Addresses: []string{}}
			var ports, slaves, parent, ipv4, ipv6 string
			if err := rows.Scan(&item.Name, &item.Kind, &item.Active, &item.VLANAware, &ports, &slaves, &parent, &ipv4, &ipv6); err != nil {
				return nil, err
			}
			var bridgePorts, bondSlaves []string
			if err := json.Unmarshal([]byte(ports), &bridgePorts); err != nil {
				return nil, fmt.Errorf("decode observed bridge ports: %w", err)
			}
			if err := json.Unmarshal([]byte(slaves), &bondSlaves); err != nil {
				return nil, fmt.Errorf("decode observed bond members: %w", err)
			}
			item.Members = append(item.Members, bridgePorts...)
			item.Members = append(item.Members, bondSlaves...)
			if parent != "" {
				item.Members = append(item.Members, parent)
			}
			for _, address := range []string{ipv4, ipv6} {
				if address != "" {
					item.Addresses = append(item.Addresses, address)
				}
			}
			items = append(items, item)
		}
		if err := rows.Err(); err != nil {
			return nil, err
		}
	case domain.NodeProfileNativeQEMU:
		rows, err := s.db.QueryContext(ctx, `SELECT bridge_name, interface_kind, active, members_json,
			addresses_json, vlan_aware FROM native_network_inventory WHERE host_id = ?`, hostID)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		for rows.Next() {
			var item HostNetworkInterface
			var members, addresses string
			if err := rows.Scan(&item.Name, &item.Kind, &item.Active, &members, &addresses, &item.VLANAware); err != nil {
				return nil, err
			}
			if err := json.Unmarshal([]byte(members), &item.Members); err != nil {
				return nil, fmt.Errorf("decode observed interface members: %w", err)
			}
			if err := json.Unmarshal([]byte(addresses), &item.Addresses); err != nil {
				return nil, fmt.Errorf("decode observed interface addresses: %w", err)
			}
			items = append(items, item)
		}
		if err := rows.Err(); err != nil {
			return nil, err
		}
	}
	slices.SortFunc(items, func(a, b HostNetworkInterface) int { return strings.Compare(a.Name, b.Name) })
	return items, nil
}

// HostNetworkMapping identifies a business Network's attachment on this Host.
type HostNetworkMapping struct {
	NetworkID domain.NetworkID       `json:"network_id"`
	Name      string                 `json:"name"`
	Kind      domain.NetworkKind     `json:"kind"`
	Topology  domain.NetworkTopology `json:"topology"`
	VLANID    *uint16                `json:"vlan_id,omitzero"`
	Bridge    string                 `json:"bridge"`
}

// ListHostNetworkMappings returns only mappings on the selected Host.
func (s *Platform) ListHostNetworkMappings(ctx context.Context, hostID domain.HostID) ([]HostNetworkMapping, error) {
	if _, err := s.GetHost(ctx, hostID); err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT network.id, network.name, network.kind,
		network.topology, network.vlan_id, binding.bridge_name FROM network_host_bindings binding
		JOIN networks network ON network.id = binding.network_id
		WHERE binding.host_id = ? AND network.lifecycle = 'active' ORDER BY network.name, network.id`, hostID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []HostNetworkMapping{}
	for rows.Next() {
		var item HostNetworkMapping
		if err := rows.Scan(&item.NetworkID, &item.Name, &item.Kind, &item.Topology, &item.VLANID, &item.Bridge); err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return items, rows.Err()
}
