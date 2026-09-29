package networkinterfaces

import (
	"net/http"
	"time"

	"github.com/Ithildur/EiluneKit/http/routes"
	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/panel/control"
	"github.com/Ithildur/virtoka/internal/panel/httpboundary"
	"github.com/Ithildur/virtoka/internal/panel/httpresource"
	"github.com/Ithildur/virtoka/internal/panel/routing"
	"github.com/Ithildur/virtoka/internal/panel/store"
)

// serverNICView is the product-facing network attachment. QoS, placement
// policy inputs, reservation operations, and Provider identifiers belong to
// the management configuration boundary and never enter the user API.
type serverNICView struct {
	NIC            serverNIC             `json:"nic"`
	NetworkName    string                `json:"network_name"`
	NetworkKind    domain.NetworkKind    `json:"network_kind"`
	VLANID         *uint16               `json:"vlan_id,omitzero"`
	Addresses      []serverNICAddress    `json:"addresses"`
	IPv4Blocks     []serverNICIPv4Block  `json:"ipv4_blocks"`
	Delegations    []serverNICDelegation `json:"delegations"`
	HostID         *domain.HostID        `json:"host_id,omitzero"`
	BridgeName     string                `json:"bridge_name,omitempty"`
	AllowedActions []domain.Action       `json:"allowed_actions"`
}

type serverNIC struct {
	ID              domain.NICID               `json:"id"`
	NetworkID       domain.NetworkID           `json:"network_id"`
	DeviceIndex     uint8                      `json:"device_index"`
	MAC             string                     `json:"mac"`
	FirewallEnabled bool                       `json:"firewall_enabled"`
	Lifecycle       domain.AllocationLifecycle `json:"lifecycle"`
	CreatedAt       time.Time                  `json:"created_at"`
	ActivatedAt     *time.Time                 `json:"activated_at,omitempty"`
}

type serverNICAddress struct {
	ID                    string                     `json:"id"`
	IPv4BlockAllocationID string                     `json:"ipv4_block_allocation_id,omitempty"`
	Address               string                     `json:"address"`
	Lifecycle             domain.AllocationLifecycle `json:"lifecycle"`
	ReverseDNSAvailable   bool                       `json:"reverse_dns_available"`
}

type serverNICIPv4Block struct {
	ID                   string                     `json:"id"`
	RequestedUnits       uint8                      `json:"requested_units"`
	Units                []serverNICIPv4BlockUnit   `json:"units"`
	OriginalAddressCount uint16                     `json:"original_address_count"`
	ActiveAddressCount   uint16                     `json:"active_address_count"`
	Lifecycle            domain.AllocationLifecycle `json:"lifecycle"`
}

type serverNICIPv4BlockUnit struct {
	Prefix             string `json:"prefix"`
	Gateway            string `json:"gateway"`
	ActiveAddressCount uint16 `json:"active_address_count"`
}

type serverNICDelegation struct {
	ID        string                     `json:"id"`
	Prefix    string                     `json:"prefix"`
	Lifecycle domain.AllocationLifecycle `json:"lifecycle"`
}

type serverProductNICView struct {
	NIC struct {
		ID          domain.NICID               `json:"id"`
		NetworkID   domain.NetworkID           `json:"network_id,omitzero"`
		DeviceIndex uint8                      `json:"device_index"`
		Lifecycle   domain.AllocationLifecycle `json:"lifecycle"`
	} `json:"nic"`
	NetworkName    string                `json:"network_name"`
	NetworkKind    domain.NetworkKind    `json:"network_kind"`
	Addresses      []serverNICAddress    `json:"addresses"`
	IPv4Blocks     []serverNICIPv4Block  `json:"ipv4_blocks"`
	Delegations    []serverNICDelegation `json:"delegations"`
	AllowedActions []domain.Action       `json:"allowed_actions"`
}

type nicCreateInput struct {
	NetworkID              domain.NetworkID `json:"network_id"`
	IPv4PrefixID           string           `json:"ipv4_prefix_id,omitempty"`
	IPv6PrefixID           string           `json:"ipv6_prefix_id,omitempty"`
	IPv6DelegationPrefixID string           `json:"ipv6_delegation_prefix_id,omitempty"`
	Firewall               bool             `json:"firewall"`
}

type nicUpdateInput struct {
	Firewall bool `json:"firewall"`
}

type nicReaddressInput struct {
	IPv4PrefixID string `json:"ipv4_prefix_id"`
	IPv6PrefixID string `json:"ipv6_prefix_id"`
}

type listServerNICsResponse = routing.Either[httpresource.ResourcePage[serverNICView], httpresource.ResourcePage[serverProductNICView]]

func listServerNICsRoute(r *routes.Blueprint, h *handler) {
	r.Get("", "", h.listServerNICsHandler,
		routing.JSON[listServerNICsResponse](200),
	)
}

func (server *handler) listServerNICsHandler(w http.ResponseWriter, request *http.Request) {
	summary, actions, err := server.AuthorizeServerWithActions(request)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	items, err := server.Responder.Store.ListServerNICs(request.Context(), summary.Server.ID)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	access, err := server.NativeResourceAccess(request, summary)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	activeNICs := 0
	for _, item := range items {
		if item.NIC.Lifecycle == domain.AllocationActive {
			activeNICs++
		}
	}
	itemActions := make([][]domain.Action, len(items))
	for index, item := range items {
		for _, action := range actions {
			if action == domain.ActionServerFirewall && item.NIC.Lifecycle == domain.AllocationActive {
				itemActions[index] = append(itemActions[index], action)
				continue
			}
			if action == domain.ActionServerNICDelete && access == nil && activeNICs <= 1 {
				continue
			}
			if nicActionAllowed(action, item.NIC.ID, access) {
				itemActions[index] = append(itemActions[index], action)
			}
		}
	}
	pageActions := make([]domain.Action, 0, 3)
	if httpboundary.HasAction(actions, domain.ActionServerNICCreate) && (access == nil || access.NICCreate) {
		pageActions = append(pageActions, domain.ActionServerNICCreate)
	}
	for _, actions := range itemActions {
		for _, action := range actions {
			if !httpboundary.HasAction(pageActions, action) {
				pageActions = append(pageActions, action)
			}
		}
	}
	if httpboundary.Principal(request).Role == domain.RoleUser {
		views := make([]serverProductNICView, len(items))
		for index, item := range items {
			views[index] = newServerProductNICView(item)
			views[index].AllowedActions = itemActions[index]
			if httpboundary.HasAction(itemActions[index], domain.ActionServerNICReaddress) {
				views[index].NIC.NetworkID = item.NIC.NetworkID
			}
		}
		httpboundary.WriteJSON(w, http.StatusOK, httpresource.ResourcePage[serverProductNICView]{Items: views, AllowedActions: pageActions})
		return
	}
	views := make([]serverNICView, len(items))
	for index, item := range items {
		views[index] = newServerNICView(item)
		views[index].AllowedActions = itemActions[index]
	}
	httpboundary.WriteJSON(w, http.StatusOK, httpresource.ResourcePage[serverNICView]{Items: views, AllowedActions: pageActions})
}

func listServerNICAddressesRoute(r *routes.Blueprint, h *handler) {
	r.Get("/{nicID}/addresses", "", h.listServerNICAddressesHandler,
		routing.JSON[httpboundary.Page[serverNICAddress]](200),
		routing.Query("cursor", "ipv4_block_allocation_id", "limit", "query"),
	)
}

func (server *handler) listServerNICAddressesHandler(w http.ResponseWriter, request *http.Request) {
	serverID, err := server.AuthorizeServerRead(request)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	after, limit, err := httpboundary.Pagination(request, 50, 200)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	blockID := request.URL.Query().Get("ipv4_block_allocation_id")
	query := request.URL.Query().Get("query")
	if len(blockID) > 160 {
		server.WriteError(w, request, store.ErrInvalid)
		return
	}
	items, err := server.Responder.Store.ListServerNICAddresses(request.Context(), serverID,
		domain.NICID(request.PathValue("nicID")), blockID, after, query, limit)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	next := ""
	if len(items) == limit {
		next = items[len(items)-1].Address.String()
	}
	httpboundary.WriteJSON(w, http.StatusOK, httpboundary.Page[serverNICAddress]{Items: serverNICAddresses(items), NextCursor: next})
}

func newServerProductNICView(detail domain.ServerNICDetail) serverProductNICView {
	view := serverProductNICView{NetworkName: detail.NetworkName, NetworkKind: detail.NetworkKind,
		Addresses:   serverNICAddresses(detail.Addresses),
		IPv4Blocks:  serverNICIPv4Blocks(detail.IPv4Blocks),
		Delegations: make([]serverNICDelegation, len(detail.Delegations))}
	view.NIC.ID = detail.NIC.ID
	view.NIC.DeviceIndex = detail.NIC.DeviceIndex
	view.NIC.Lifecycle = detail.NIC.Lifecycle
	for index, delegation := range detail.Delegations {
		view.Delegations[index] = serverNICDelegation{ID: delegation.ID,
			Prefix: delegation.Prefix.String(), Lifecycle: delegation.Lifecycle}
	}
	return view
}

func newServerNICView(detail domain.ServerNICDetail) serverNICView {
	view := serverNICView{NIC: serverNIC{
		ID: detail.NIC.ID, NetworkID: detail.NIC.NetworkID,
		DeviceIndex: detail.NIC.DeviceIndex, MAC: detail.NIC.MAC,
		FirewallEnabled: detail.NIC.FirewallEnabled, Lifecycle: detail.NIC.Lifecycle,
		CreatedAt: detail.NIC.CreatedAt, ActivatedAt: detail.NIC.ActivatedAt,
	}, NetworkName: detail.NetworkName, NetworkKind: detail.NetworkKind, VLANID: detail.VLANID,
		Addresses:   serverNICAddresses(detail.Addresses),
		IPv4Blocks:  serverNICIPv4Blocks(detail.IPv4Blocks),
		Delegations: make([]serverNICDelegation, len(detail.Delegations))}
	for index, delegation := range detail.Delegations {
		view.Delegations[index] = serverNICDelegation{ID: delegation.ID,
			Prefix: delegation.Prefix.String(), Lifecycle: delegation.Lifecycle}
	}
	view.HostID, view.BridgeName = detail.HostID, detail.BridgeName
	return view
}

func serverNICAddresses(items []domain.ServerNICAddress) []serverNICAddress {
	views := make([]serverNICAddress, len(items))
	for index, item := range items {
		views[index] = serverNICAddress{
			ID: item.ID, IPv4BlockAllocationID: item.IPv4BlockAllocationID,
			Address: item.Address.String(), Lifecycle: item.Lifecycle, ReverseDNSAvailable: item.ReverseDNSAvailable,
		}
	}
	return views
}

func serverNICIPv4Blocks(blocks []domain.IPv4BlockAllocation) []serverNICIPv4Block {
	views := make([]serverNICIPv4Block, len(blocks))
	for index, block := range blocks {
		views[index] = serverNICIPv4Block{
			ID: block.ID, RequestedUnits: block.RequestedUnits,
			Units:                make([]serverNICIPv4BlockUnit, len(block.Units)),
			OriginalAddressCount: block.OriginalAddressCount,
			ActiveAddressCount:   block.ActiveAddressCount, Lifecycle: block.Lifecycle,
		}
		for unitIndex, unit := range block.Units {
			views[index].Units[unitIndex] = serverNICIPv4BlockUnit{
				Prefix: unit.Prefix.String(), Gateway: unit.Gateway.String(),
				ActiveAddressCount: unit.ActiveAddressCount,
			}
		}
	}
	return views
}

func createServerNICRoute(r *routes.Blueprint, h *handler) {
	r.Post("", "", h.createServerNICHandler,
		routing.Body[nicCreateInput](),
		routing.JSON[httpresource.OperationSubmission](200, 202),
		routing.Idempotency(),
	)
}

func (server *handler) createServerNICHandler(w http.ResponseWriter, request *http.Request) {
	var input nicCreateInput
	if err := httpboundary.DecodeJSON(request, &input); err != nil {
		server.WriteError(w, request, err)
		return
	}
	server.changeServerNIC(w, request, control.NICChangeRequest{Change: domain.NICCreate,
		NetworkID: input.NetworkID, IPv4PrefixID: input.IPv4PrefixID, IPv6PrefixID: input.IPv6PrefixID,
		IPv6DelegationPrefixID: input.IPv6DelegationPrefixID, Firewall: input.Firewall})
}

func updateServerNICRoute(r *routes.Blueprint, h *handler) {
	r.Patch("/{nicID}", "", h.updateServerNICHandler,
		routing.Body[nicUpdateInput](),
		routing.JSON[httpresource.OperationSubmission](200, 202),
		routing.Idempotency(),
	)
}

func (server *handler) updateServerNICHandler(w http.ResponseWriter, request *http.Request) {
	var input nicUpdateInput
	if err := httpboundary.DecodeJSON(request, &input); err != nil {
		server.WriteError(w, request, err)
		return
	}
	server.changeServerNIC(w, request, control.NICChangeRequest{Change: domain.NICUpdate,
		NICID: domain.NICID(request.PathValue("nicID")), Firewall: input.Firewall})
}

func readdressServerNICRoute(r *routes.Blueprint, h *handler) {
	r.Post("/{nicID}/address-reassignments", "", h.readdressServerNICHandler,
		routing.Body[nicReaddressInput](),
		routing.JSON[httpresource.OperationSubmission](200, 202),
		routing.Idempotency(),
	)
}

func (server *handler) readdressServerNICHandler(w http.ResponseWriter, request *http.Request) {
	var input nicReaddressInput
	if err := httpboundary.DecodeJSON(request, &input); err != nil {
		server.WriteError(w, request, err)
		return
	}
	server.changeServerNIC(w, request, control.NICChangeRequest{Change: domain.NICReaddress,
		NICID: domain.NICID(request.PathValue("nicID")), IPv4PrefixID: input.IPv4PrefixID,
		IPv6PrefixID: input.IPv6PrefixID})
}

func deleteServerNICAddressRoute(r *routes.Blueprint, h *handler) {
	r.Delete("/{nicID}/addresses/{assignmentID}", "", h.deleteServerNICAddressHandler, routing.JSON[httpresource.OperationSubmission](200, 202), routing.Idempotency())
}

func (server *handler) deleteServerNICAddressHandler(w http.ResponseWriter, request *http.Request) {
	server.changeServerNIC(w, request, control.NICChangeRequest{
		Change: domain.NICAddressRelease, NICID: domain.NICID(request.PathValue("nicID")),
		AssignmentID: request.PathValue("assignmentID"),
	})
}

type deleteServerNICIPv4BlockInput struct {
	Prefix string `json:"prefix,omitempty"`
}

func deleteServerNICIPv4BlockRoute(r *routes.Blueprint, h *handler) {
	r.Delete("/{nicID}/ipv4-blocks/{allocationID}", "", h.deleteServerNICIPv4BlockHandler, routes.JSONBody(routes.SchemaOf[deleteServerNICIPv4BlockInput](""), false), routing.JSON[httpresource.OperationSubmission](200, 202), routing.Idempotency())
}

func (server *handler) deleteServerNICIPv4BlockHandler(w http.ResponseWriter, request *http.Request) {
	var input deleteServerNICIPv4BlockInput
	if request.ContentLength != 0 {
		if err := httpboundary.DecodeJSON(request, &input); err != nil {
			server.WriteError(w, request, err)
			return
		}
	}
	server.changeServerNIC(w, request, control.NICChangeRequest{
		Change: domain.NICIPv4BlockRelease, NICID: domain.NICID(request.PathValue("nicID")),
		IPv4BlockAllocationID: request.PathValue("allocationID"),
		IPv4UnitPrefix:        input.Prefix,
	})
}

func deleteServerNICRoute(r *routes.Blueprint, h *handler) {
	r.Delete("/{nicID}", "", h.deleteServerNICHandler, routing.JSON[httpresource.OperationSubmission](200, 202), routing.Idempotency())
}

func (server *handler) deleteServerNICHandler(w http.ResponseWriter, request *http.Request) {
	server.changeServerNIC(w, request, control.NICChangeRequest{Change: domain.NICDelete,
		NICID: domain.NICID(request.PathValue("nicID"))})
}

func (server *handler) changeServerNIC(w http.ResponseWriter, request *http.Request,
	input control.NICChangeRequest) {
	if err := httpboundary.RequireScope(request, "servers:write"); err != nil {
		server.WriteError(w, request, err)
		return
	}
	key, err := httpboundary.IdempotencyKey(request)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	input.ServerID = domain.ServerID(request.PathValue("serverID"))
	input.IdempotencyKey, input.RequestID = key, httpboundary.RequestID(request.Context())
	operation, reused, err := server.servers.SubmitNICChange(request.Context(), httpboundary.Principal(request), input)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	httpresource.WriteOperationSubmission(w, request, operation, reused)
}

func nicActionAllowed(action domain.Action, id domain.NICID, access *store.NativeResourceAccess) bool {
	if access == nil {
		return action == domain.ActionServerNICUpdate || action == domain.ActionServerNICReaddress ||
			action == domain.ActionServerNICDelete
	}
	item := access.NICs[id]
	return action == domain.ActionServerNICUpdate && item.Update ||
		action == domain.ActionServerNICReaddress && item.Update ||
		action == domain.ActionServerNICDelete && item.Delete
}
