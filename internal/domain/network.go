package domain

import (
	"crypto/sha256"
	"encoding/base32"
	"net/netip"
	"strconv"
	"strings"
	"time"
)

// HostNetworkID identifies the Host's network configuration resource.
type HostNetworkID string

const (
	// MaximumManagedNICsPerHost is the bounded Node policy and Meter surface.
	MaximumManagedNICsPerHost = 1_024
	// MaximumManagedNICsPerBridge stays below the Linux bridge port ceiling and
	// reserves ports for physical uplinks and Provider-owned plumbing.
	MaximumManagedNICsPerBridge = 1_000
)

// HostNetworkChangeIntent records the draft accepted for one Host.
type HostNetworkChangeIntent struct {
	ComponentID      HostNetworkID              `json:"component_id"`
	HostID           HostID                     `json:"host_id"`
	ExpectedRevision uint64                     `json:"expected_revision"`
	Configuration    NetworkConfigurationChange `json:"configuration"`
}

// AppliedHostState records the Host-wide policies last verified by the Node.
type AppliedHostState struct {
	Generation          uint64               `json:"generation"`
	NICPolicyGeneration uint64               `json:"nic_policy_generation"`
	NICPolicies         []EffectiveNICPolicy `json:"nic_policies"`
	NICPolicyDigest     string               `json:"nic_policy_digest"`
	TenantFirewalls     []TenantNICFirewall  `json:"tenant_firewalls,omitempty"`
	CommittedAt         time.Time            `json:"committed_at"`
}

// AppliedHostStateSummary is the bounded policy acknowledgement exposed to the Panel.
type AppliedHostStateSummary struct {
	Generation          uint64    `json:"generation"`
	NICPolicyGeneration uint64    `json:"nic_policy_generation"`
	NICPolicyDigest     string    `json:"nic_policy_digest"`
	NICPolicyCount      uint32    `json:"nic_policy_count"`
	CommittedAt         time.Time `json:"committed_at"`
}

// Summary reports the identity of the committed policy without its payload.
func (state AppliedHostState) Summary() AppliedHostStateSummary {
	return AppliedHostStateSummary{
		Generation: state.Generation, NICPolicyGeneration: state.NICPolicyGeneration,
		NICPolicyDigest: state.NICPolicyDigest, NICPolicyCount: uint32(len(state.NICPolicies)),
		CommittedAt: state.CommittedAt,
	}
}

// NICPolicyLayerKind is one fixed policy source. Order does not grant
// precedence: deny is a union and effective rate is always the strictest.
type NICPolicyLayerKind string

const (
	NICPolicyPlatform NICPolicyLayerKind = "platform"
	NICPolicyNetwork  NICPolicyLayerKind = "network"
	NICPolicyServer   NICPolicyLayerKind = "server"
	NICPolicyTenant   NICPolicyLayerKind = "tenant"
	NICPolicyQuota    NICPolicyLayerKind = "quota"
)

// NICSecurityMode describes one Provider-independent address-family contract.
// Open preserves an adopted policy that did not authenticate that field;
// assigned accepts only the immutable addresses carried by NICPolicyInput;
// blocked rejects the family in both directions.
type NICSecurityMode string

const (
	NICSecurityOpen     NICSecurityMode = "open"
	NICSecurityAssigned NICSecurityMode = "assigned"
	NICSecurityBlocked  NICSecurityMode = "blocked"
)

const (
	NICSecurityPlatformV1   = "platform-network-security/v1"
	NICSecurityVirtFusionV1 = "virtfusion-nwfilter/v1"
)

// NICSecurityPolicy is the closed packet-safety vocabulary understood by the
// Node compiler. Provider filter names and XML remain outside this model.
// Prefixes are the packet identities enforced by the recognized security
// contract. They remain separate from commercial address assignments because
// an adopted Provider policy may intentionally cover a wider subnet.
type NICSecurityPolicy struct {
	Profile                  string          `json:"profile"`
	EvidenceDigest           string          `json:"evidence_digest"`
	MACMode                  NICSecurityMode `json:"mac_mode"`
	IPv4Mode                 NICSecurityMode `json:"ipv4_mode"`
	IPv6Mode                 NICSecurityMode `json:"ipv6_mode"`
	ARPMode                  NICSecurityMode `json:"arp_mode"`
	IPv4Prefixes             []netip.Prefix  `json:"ipv4_prefixes"`
	IPv6Prefixes             []netip.Prefix  `json:"ipv6_prefixes"`
	RestrictLayer2           bool            `json:"restrict_layer2"`
	AllowRARPAnnouncement    bool            `json:"allow_rarp_announcement"`
	AllowIPv4ZeroSourceUDP   bool            `json:"allow_ipv4_zero_source_udp"`
	AllowIPv6LinkLocalUDP    bool            `json:"allow_ipv6_link_local_udp"`
	AllowIPv6DAD             bool            `json:"allow_ipv6_dad"`
	BlockDHCPv4Server        bool            `json:"block_dhcpv4_server"`
	BlockDHCPv6Server        bool            `json:"block_dhcpv6_server"`
	BlockRouterAdvertisement bool            `json:"block_router_advertisement"`
	BlockIPv6Redirect        bool            `json:"block_ipv6_redirect"`
	Deny                     []NICDenyRule   `json:"deny,omitempty"`
}

// PlatformNetworkBaselineV1 identifies the mandatory packet-safety contract
// implemented by the v1 Node compiler. It is release-owned, not a tenant or
// administrator switch.
const PlatformNetworkBaselineV1 = "platform-network-baseline/v1"

type NICPolicyDirection string

const (
	NICPolicyIngress NICPolicyDirection = "ingress"
	NICPolicyEgress  NICPolicyDirection = "egress"
)

type NICPolicyProtocol string

const (
	NICProtocolAny    NICPolicyProtocol = "any"
	NICProtocolTCP    NICPolicyProtocol = "tcp"
	NICProtocolUDP    NICPolicyProtocol = "udp"
	NICProtocolICMP   NICPolicyProtocol = "icmp"
	NICProtocolICMPv6 NICPolicyProtocol = "icmpv6"
)

// NICPolicyFamily makes the packet family explicit even when a rule has no
// address prefix. This avoids silently expanding an administrator rule to the
// other family.
type NICPolicyFamily string

const (
	NICPolicyIPv4 NICPolicyFamily = "ipv4"
	NICPolicyIPv6 NICPolicyFamily = "ipv6"
)

type NICPolicyAction string

const (
	NICPolicyAllow NICPolicyAction = "allow"
	NICPolicyDeny  NICPolicyAction = "deny"
)

// NICRuleMatch is the closed packet vocabulary shared by deny-only platform
// policy and ordered tenant firewall policy. Zero port ranges mean any port.
type NICRuleMatch struct {
	Direction           NICPolicyDirection `json:"direction"`
	Family              NICPolicyFamily    `json:"family"`
	Protocol            NICPolicyProtocol  `json:"protocol"`
	SourcePrefix        string             `json:"source_prefix,omitempty"`
	DestinationPrefix   string             `json:"destination_prefix,omitempty"`
	SourcePortFrom      uint16             `json:"source_port_from,omitzero"`
	SourcePortTo        uint16             `json:"source_port_to,omitzero"`
	DestinationPortFrom uint16             `json:"destination_port_from,omitzero"`
	DestinationPortTo   uint16             `json:"destination_port_to,omitzero"`
}

// NICDenyRule is used by policy layers that can never be overridden by a
// lower layer. An emergency block owns the expiry for all its rules.
type NICDenyRule struct {
	NICRuleMatch
	// ExpiresAt is retained for previously committed Node snapshots.
	ExpiresAt *time.Time `json:"expires_at,omitempty"`
}

const (
	// MaximumFirewallRules bounds one compiled operator layer on a NIC.
	MaximumFirewallRules = 512
	// MaximumTenantFirewallRules counts only the tenant's own rules on one NIC.
	MaximumTenantFirewallRules = 100
)

// NICFirewallRule is evaluated by ascending priority within its layer.
// An allow cannot override platform, emergency, or quota enforcement.
type NICFirewallRule struct {
	NICRuleMatch
	Action   NICPolicyAction `json:"action"`
	Priority uint16          `json:"priority"`
}

// NICPolicyLayer is one already-authorized immutable policy revision.
type NICPolicyLayer struct {
	Kind        NICPolicyLayerKind `json:"kind"`
	Revision    string             `json:"revision"`
	Deny        []NICDenyRule      `json:"deny,omitempty"`
	Firewall    []NICFirewallRule  `json:"firewall,omitempty"`
	IngressRate NICRate            `json:"ingress_rate"`
	EgressRate  NICRate            `json:"egress_rate"`
	Disconnect  bool               `json:"disconnect,omitzero"`
}

// EffectiveNICFirewall retains the Network/Server boundary because allow is
// meaningful only within the immutable revision that contains it.
type EffectiveNICFirewall struct {
	Kind     NICPolicyLayerKind `json:"kind"`
	Revision string             `json:"revision"`
	Rules    []NICFirewallRule  `json:"rules"`
}

// NICPolicyInput is the complete immutable compiler input for one NIC.
type NICPolicyInput struct {
	NICID           NICID             `json:"nic_id"`
	Generation      uint64            `json:"generation"`
	Target          string            `json:"target"`
	MAC             string            `json:"mac"`
	VLANID          *uint16           `json:"vlan_id,omitzero"`
	IPv4            []netip.Prefix    `json:"ipv4"`
	IPv6            []netip.Prefix    `json:"ipv6"`
	IPv6Delegations []netip.Prefix    `json:"ipv6_delegations,omitempty"`
	PeerIsolation   bool              `json:"peer_isolation"`
	Security        NICSecurityPolicy `json:"security"`
	Layers          []NICPolicyLayer  `json:"layers"`
}

// PVENICTarget is the host-side bridge port for a QEMU or LXC network device.
func PVENICTarget(guestType PVEGuestType, vmid uint32, index uint8) string {
	prefix := "tap"
	if guestType == PVEGuestTypeLXC {
		prefix = "veth"
	}
	return prefix + strconv.FormatUint(uint64(vmid), 10) + "i" + strconv.Itoa(int(index))
}

// NativeNICTarget derives the stable Linux TAP name owned by one canonical
// NIC. The opaque NIC ID remains the identity; the shortened hash only obeys
// Linux's 15-byte interface-name limit.
func NativeNICTarget(id NICID) string {
	digest := sha256.Sum256([]byte(id))
	encoded := base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(digest[:])
	return "vp" + strings.ToLower(encoded[:13])
}

// ValidNativeNICTarget reports whether value can identify one Linux TAP at
// the kernel boundary. Canonical NICs use NativeNICTarget; adopted NICs retain
// their existing libvirt target so metering and filtering bind to the real
// interface instead of inventing a second name.
func ValidNativeNICTarget(value string) bool {
	if value == "" || len(value) > 15 || value == "." || value == ".." {
		return false
	}
	for _, character := range value {
		if character >= 'a' && character <= 'z' || character >= 'A' && character <= 'Z' ||
			character >= '0' && character <= '9' || character == '_' || character == '.' || character == '-' {
			continue
		}
		return false
	}
	return true
}

// EffectiveNICPolicy is the single output consumed by nftables, tc and the
// recovery record. Metering is deliberately independent from deny/QoS state.
type EffectiveNICPolicy struct {
	NICID           NICID                  `json:"nic_id"`
	Generation      uint64                 `json:"generation"`
	Target          string                 `json:"target"`
	MAC             string                 `json:"mac"`
	VLANID          *uint16                `json:"vlan_id,omitzero"`
	IPv4            []netip.Prefix         `json:"ipv4"`
	IPv6            []netip.Prefix         `json:"ipv6"`
	IPv6Delegations []netip.Prefix         `json:"ipv6_delegations,omitempty"`
	PeerIsolation   bool                   `json:"peer_isolation"`
	Security        NICSecurityPolicy      `json:"security"`
	Deny            []NICDenyRule          `json:"deny"`
	Firewall        []EffectiveNICFirewall `json:"firewall"`
	IngressRate     NICRate                `json:"ingress_rate"`
	EgressRate      NICRate                `json:"egress_rate"`
	Disconnected    bool                   `json:"disconnected"`
	MeterIngress    bool                   `json:"meter_ingress"`
	MeterEgress     bool                   `json:"meter_egress"`
	InputDigest     string                 `json:"input_digest"`
	NFTablesDigest  string                 `json:"nftables_digest"`
	TCDigest        string                 `json:"tc_digest"`
}

// EmergencyNetworkBlockID identifies one immutable, bounded deny revision.
type EmergencyNetworkBlockID string

// EmergencyNetworkScope is the closed resource vocabulary understood by the
// NIC policy assembler. Global is represented by an empty ScopeID.
type EmergencyNetworkScope string

const (
	EmergencyScopeGlobal   EmergencyNetworkScope = "global"
	EmergencyScopeProvider EmergencyNetworkScope = "provider"
	EmergencyScopeHost     EmergencyNetworkScope = "host"
	EmergencyScopeNetwork  EmergencyNetworkScope = "network"
	EmergencyScopeServer   EmergencyNetworkScope = "server"
	EmergencyScopeNIC      EmergencyNetworkScope = "nic"
)

type EmergencyNetworkBlockState string

const (
	EmergencyBlockPending EmergencyNetworkBlockState = "pending"
	EmergencyBlockActive  EmergencyNetworkBlockState = "active"
	EmergencyBlockExpired EmergencyNetworkBlockState = "expired"
	EmergencyBlockRevoked EmergencyNetworkBlockState = "revoked"
)

// EmergencyNetworkBlock is immutable deny content plus append-only approval
// and revocation facts. State is a read projection, not another state machine.
type EmergencyNetworkBlock struct {
	ID               EmergencyNetworkBlockID    `json:"id"`
	Scope            EmergencyNetworkScope      `json:"scope"`
	ScopeID          string                     `json:"scope_id,omitempty"`
	Deny             []NICDenyRule              `json:"deny"`
	Reason           string                     `json:"reason"`
	ExpiresAt        time.Time                  `json:"expires_at"`
	CreatedBy        PrincipalRef               `json:"created_by"`
	CreatedAt        time.Time                  `json:"created_at"`
	ApprovalRequired bool                       `json:"approval_required"`
	ApprovedBy       *PrincipalRef              `json:"approved_by,omitzero"`
	ApprovedAt       *time.Time                 `json:"approved_at,omitempty"`
	RevokedBy        *PrincipalRef              `json:"revoked_by,omitzero"`
	RevokedAt        *time.Time                 `json:"revoked_at,omitempty"`
	State            EmergencyNetworkBlockState `json:"state"`
}

// EmergencyNetworkEnforcementState reports whether one affected Host has
// durably acknowledged the policy snapshot. It is a read projection over the
// rollout Operation and is not another policy lifecycle.
type EmergencyNetworkEnforcementState string

const (
	EmergencyNetworkEnforcementPending     EmergencyNetworkEnforcementState = "pending"
	EmergencyNetworkEnforcementEnforced    EmergencyNetworkEnforcementState = "enforced"
	EmergencyNetworkEnforcementNotEnforced EmergencyNetworkEnforcementState = "not_enforced"
)

// EmergencyNetworkHostEnforcement is the per-Host rollout fact exposed to
// administrators. Only a succeeded Operation is reported as enforced.
type EmergencyNetworkHostEnforcement struct {
	HostID         HostID                           `json:"host_id"`
	OperationID    OperationID                      `json:"operation_id"`
	State          EmergencyNetworkEnforcementState `json:"state"`
	OperationState OperationState                   `json:"operation_state"`
	ProblemCode    string                           `json:"problem_code,omitempty"`
}

// NICPolicyRolloutIntent explains why one Host receives a fresh full policy
// snapshot. Content is always assembled from current committed revisions at
// dispatch time; the cause is audit identity, not a partial kernel command.
type NICPolicyRolloutIntent struct {
	Cause       string `json:"cause"`
	CauseID     string `json:"cause_id"`
	Transition  string `json:"transition"`
	HostID      HostID `json:"host_id"`
	TenantNICID NICID  `json:"tenant_nic_id,omitempty"`
}

// NetworkKind separates customer traffic from control and data-plane traffic.
type NetworkKind string

const (
	NetworkKindPublic     NetworkKind = "public"
	NetworkKindPrivate    NetworkKind = "private"
	NetworkKindManagement NetworkKind = "management"
	NetworkKindTransfer   NetworkKind = "transfer"
)

// NetworkTopology is the logical delivery contract shared by every Host
// binding. Provider-specific bridge names remain part of NetworkHostTarget.
type NetworkTopology string

const (
	NetworkTopologyBridge    NetworkTopology = "bridge"
	NetworkTopologyRouted    NetworkTopology = "routed"
	NetworkTopologyVLANTrunk NetworkTopology = "vlan_trunk"
)

// NetworkCapabilities are explicit product guarantees, not capabilities
// inferred from successful packet delivery. A Host binding must prove every
// enabled guarantee before it becomes eligible for placement.
type NetworkCapabilities struct {
	AntiSpoofing bool `json:"anti_spoofing"`
	Firewall     bool `json:"firewall"`
	Migration    bool `json:"migration"`
	Metering     bool `json:"metering"`
}

// IPAllocationMode separates individual address pools from routed IPv6
// prefix delegation. One prefix cannot silently serve both allocation modes.
type IPAllocationMode string

const (
	IPAllocationAddress          IPAllocationMode = "address"
	IPAllocationPrefixDelegation IPAllocationMode = "prefix_delegation"
)

// AddressAssignmentMode determines whether an IPv4 address pool is consumed one
// address at a time or as complete /24 units.
type AddressAssignmentMode string

const (
	AddressAssignmentIndividual AddressAssignmentMode = "individual"
	AddressAssignmentWhole24    AddressAssignmentMode = "whole_24"
)

type FirewallPolicyID string
type FirewallPolicyRevisionID string

type FirewallPolicy struct {
	ID        FirewallPolicyID  `json:"id"`
	Name      string            `json:"name"`
	Lifecycle ResourceLifecycle `json:"lifecycle"`
	CreatedAt time.Time         `json:"created_at"`
	UpdatedAt time.Time         `json:"updated_at"`
}

type FirewallPolicyRevision struct {
	ID          FirewallPolicyRevisionID `json:"id"`
	PolicyID    FirewallPolicyID         `json:"policy_id"`
	Number      uint64                   `json:"number"`
	Rules       []NICFirewallRule        `json:"rules"`
	PublishedAt time.Time                `json:"published_at"`
	PublishedBy string                   `json:"published_by"`
}

type FirewallPolicyView struct {
	FirewallPolicy
	LatestRevision *FirewallPolicyRevision `json:"latest_revision,omitzero"`
}

type FirewallPolicyScope string

const (
	FirewallPolicyHost    FirewallPolicyScope = "host"
	FirewallPolicyNetwork FirewallPolicyScope = "network"
	FirewallPolicyServer  FirewallPolicyScope = "server"
	FirewallPolicyNIC     FirewallPolicyScope = "nic"
)

type FirewallPolicyAssignment struct {
	Sequence   uint64                   `json:"sequence"`
	Scope      FirewallPolicyScope      `json:"scope"`
	ScopeID    string                   `json:"scope_id"`
	RevisionID FirewallPolicyRevisionID `json:"revision_id,omitempty"`
	LocalRules []NICFirewallRule        `json:"local_rules,omitempty"`
	AssignedAt time.Time                `json:"assigned_at"`
	AssignedBy string                   `json:"assigned_by"`
}

// NICFirewallRules describes the editable rules and the assignment that supplied them.
type NICFirewallRules struct {
	Sequence uint64            `json:"sequence"`
	Rules    []NICFirewallRule `json:"rules"`
	Enabled  *bool             `json:"enabled,omitzero"`
	Pending  bool              `json:"pending,omitzero"`
}

// TenantNICFirewall is the separately applied rule revision for one Native NIC.
// An empty rule list is an explicit disabled or cleared revision.
type TenantNICFirewall struct {
	NICID    NICID             `json:"nic_id"`
	Sequence uint64            `json:"sequence"`
	Rules    []NICFirewallRule `json:"rules"`
}

// NICFirewallStatus describes the last committed Host policy and its kernel readback.
type NICFirewallStatus struct {
	Generation uint64           `json:"generation"`
	Applied    bool             `json:"applied"`
	Hits       []NICFirewallHit `json:"hits"`
}

// NICFirewallHit is a per-interface packet and byte counter from the current ruleset.
type NICFirewallHit struct {
	Layer    NICPolicyLayerKind `json:"layer,omitempty"`
	Priority uint16             `json:"priority,omitzero"`
	Action   NICPolicyAction    `json:"action"`
	Match    NICRuleMatch       `json:"match"`
	Packets  uint64             `json:"packets,string"`
	Bytes    Bytes              `json:"bytes"`
}

type FirewallPolicyRolloutTarget struct {
	Scope              FirewallPolicyScope      `json:"scope"`
	ScopeID            string                   `json:"scope_id"`
	ExpectedRevisionID FirewallPolicyRevisionID `json:"expected_revision_id"`
}

type FirewallPolicyImpact struct {
	Digest     string                        `json:"digest"`
	RevisionID FirewallPolicyRevisionID      `json:"revision_id"`
	Targets    []FirewallPolicyRolloutTarget `json:"targets"`
	HostIDs    []HostID                      `json:"host_ids"`
}

// ResourceLifecycle is the shared administrative lifecycle for allocatable pools.
type ResourceLifecycle string

const (
	ResourceLifecycleActive   ResourceLifecycle = "active"
	ResourceLifecycleDisabled ResourceLifecycle = "disabled"
	ResourceLifecycleRetired  ResourceLifecycle = "retired"
)

// Network is a Provider-scoped IPAM and attachment domain.
type Network struct {
	ID                    NetworkID           `json:"id"`
	ProviderID            ProviderID          `json:"provider_id"`
	Name                  string              `json:"name"`
	Kind                  NetworkKind         `json:"kind"`
	Topology              NetworkTopology     `json:"topology"`
	VLANID                *uint16             `json:"vlan_id,omitzero"`
	DNS                   []netip.Addr        `json:"dns"`
	CountsTowardAllowance bool                `json:"counts_toward_allowance"`
	Capabilities          NetworkCapabilities `json:"capabilities"`
	ReverseDNSProviderID  string              `json:"reverse_dns_provider_id,omitempty"`
	Lifecycle             ResourceLifecycle   `json:"lifecycle"`
	CreatedAt             time.Time           `json:"created_at"`
	UpdatedAt             time.Time           `json:"updated_at"`
}

// ValidIPGateway accepts on-link gateways, including IPv6 link-local routers.
func ValidIPGateway(prefix netip.Prefix, gateway netip.Addr) bool {
	return prefix.Contains(gateway) || prefix.Addr().Is6() && gateway.Is6() && gateway.Zone() == "" && gateway.IsLinkLocalUnicast()
}

// NetworkPrefix defines an address pool or a routed delegation pool.
// Guest addresses within a delegation belong to that child prefix.
type NetworkPrefix struct {
	ID                    string                `json:"id"`
	NetworkID             NetworkID             `json:"network_id"`
	AvailabilityZoneID    AvailabilityZoneID    `json:"availability_zone_id"`
	Family                uint8                 `json:"family"`
	Prefix                netip.Prefix          `json:"prefix"`
	Gateway               netip.Addr            `json:"gateway"`
	AllocationMode        IPAllocationMode      `json:"allocation_mode"`
	AddressAssignmentMode AddressAssignmentMode `json:"address_assignment_mode"`
	DelegatedPrefixLength uint8                 `json:"delegated_prefix_length,omitzero"`
	Ranges                []NetworkIPRange      `json:"ranges"`
	Reservations          []IPReservation       `json:"reservations"`
	CreatedAt             time.Time             `json:"created_at"`
}

// NetworkIPRange is one bounded address allocator inside a NetworkPrefix.
type NetworkIPRange struct {
	ID        string     `json:"id"`
	PrefixID  string     `json:"prefix_id"`
	Start     netip.Addr `json:"start"`
	End       netip.Addr `json:"end"`
	CreatedAt time.Time  `json:"created_at"`
}

// IPReservation removes an address interval from all allocators without
// pretending it is assigned to a Server NIC.
type IPReservation struct {
	ID         string     `json:"id"`
	PrefixID   string     `json:"prefix_id"`
	Start      netip.Addr `json:"start"`
	End        netip.Addr `json:"end"`
	Reason     string     `json:"reason"`
	CreatedBy  string     `json:"created_by"`
	CreatedAt  time.Time  `json:"created_at"`
	ReleasedAt *time.Time `json:"released_at,omitempty"`
}

// PrefixDelegation is one routed child prefix reserved or activated for a
// Server NIC. It follows the same lifecycle boundary as IPAssignment.
type PrefixDelegation struct {
	ID                     string              `json:"id"`
	NetworkID              NetworkID           `json:"network_id"`
	PrefixID               string              `json:"prefix_id"`
	NICID                  NICID               `json:"nic_id"`
	Prefix                 netip.Prefix        `json:"prefix"`
	Lifecycle              AllocationLifecycle `json:"lifecycle"`
	ReservationOperationID OperationID         `json:"reservation_operation_id"`
	CreatedAt              time.Time           `json:"created_at"`
	ActivatedAt            *time.Time          `json:"activated_at,omitempty"`
	ReleasedAt             *time.Time          `json:"released_at,omitempty"`
}

// NetworkHostTarget identifies the current observed bridge and its inventory revision.
type NetworkHostTarget struct {
	BridgeName string `json:"bridge_name"`
	Revision   string `json:"revision"`
}

// NetworkHostBinding maps a platform Network to one verified Host target.
type NetworkHostBinding struct {
	NetworkID  NetworkID         `json:"network_id"`
	HostID     HostID            `json:"host_id"`
	Target     NetworkHostTarget `json:"target"`
	VerifiedAt time.Time         `json:"verified_at"`
}

// AllocationLifecycle describes a provision-time reservation.
type AllocationLifecycle string

const (
	AllocationReserved AllocationLifecycle = "reserved"
	AllocationActive   AllocationLifecycle = "active"
	AllocationReleased AllocationLifecycle = "released"
)

// ServerNIC is a stable Server-owned network attachment.
type ServerNIC struct {
	ID                     NICID               `json:"id"`
	ServerID               ServerID            `json:"server_id"`
	NetworkID              NetworkID           `json:"network_id"`
	DeviceIndex            uint8               `json:"device_index"`
	MAC                    string              `json:"mac"`
	FirewallEnabled        bool                `json:"firewall_enabled"`
	Rate                   NICRatePolicy       `json:"rate"`
	Lifecycle              AllocationLifecycle `json:"lifecycle"`
	ReservationOperationID OperationID         `json:"reservation_operation_id"`
	CreatedAt              time.Time           `json:"created_at"`
	ActivatedAt            *time.Time          `json:"activated_at,omitempty"`
	ReleasedAt             *time.Time          `json:"released_at,omitempty"`
}

// NICChange identifies one complete runtime NIC transition.
type NICChange string

const (
	NICCreate           NICChange = "create"
	NICUpdate           NICChange = "update"
	NICReaddress        NICChange = "readdress"
	NICAddressRelease   NICChange = "address_release"
	NICIPv4BlockRelease NICChange = "ipv4_block_release"
	NICDelete           NICChange = "delete"
)

// UpdatesGuestNetwork reports whether a change writes boot-time network
// configuration. Removals leave the guest's existing configuration untouched.
func (change NICChange) UpdatesGuestNetwork() bool {
	return change == NICCreate || change == NICReaddress
}

// IsRemoval identifies edits that revoke Host permissions and release Panel ownership
// without rewriting the Guest initialization seed.
func (change NICChange) IsRemoval() bool {
	return change == NICDelete || change == NICAddressRelease || change == NICIPv4BlockRelease
}

// ChangeNICIntent uses platform Network/IPAM identities only. Prefixes create
// a new NIC or replace the matching address family on an existing NIC; the
// NIC ID, MAC and device index remain stable during readdressing. Host bridges,
// VLANs and Provider device strings are resolved from current stored facts.
type ChangeNICIntent struct {
	Change                 NICChange     `json:"change"`
	NICID                  NICID         `json:"nic_id,omitempty"`
	NetworkID              NetworkID     `json:"network_id,omitempty"`
	IPv4PrefixID           string        `json:"ipv4_prefix_id,omitempty"`
	IPv6PrefixID           string        `json:"ipv6_prefix_id,omitempty"`
	IPv6DelegationPrefixID string        `json:"ipv6_delegation_prefix_id,omitempty"`
	AssignmentID           string        `json:"assignment_id,omitempty"`
	IPv4BlockAllocationID  string        `json:"ipv4_block_allocation_id,omitempty"`
	IPv4UnitPrefix         string        `json:"ipv4_unit_prefix,omitempty"`
	FirewallEnabled        bool          `json:"firewall_enabled"`
	Rate                   NICRatePolicy `json:"rate"`
}

// IPAssignment is a reserved or active address owned by one Server NIC.
type IPAssignment struct {
	ID                     string              `json:"id"`
	NetworkID              NetworkID           `json:"network_id"`
	PrefixID               string              `json:"prefix_id"`
	NICID                  NICID               `json:"nic_id"`
	IPv4BlockAllocationID  string              `json:"ipv4_block_allocation_id,omitempty"`
	Address                netip.Addr          `json:"address"`
	Lifecycle              AllocationLifecycle `json:"lifecycle"`
	ReservationOperationID OperationID         `json:"reservation_operation_id"`
	CreatedAt              time.Time           `json:"created_at"`
	ActivatedAt            *time.Time          `json:"activated_at,omitempty"`
	ReleasedAt             *time.Time          `json:"released_at,omitempty"`
}

// IPv4BlockAllocation owns one to four /24 units assigned to a Server NIC.
// Individual IP assignments may be released without releasing these units.
type IPv4BlockAllocation struct {
	ID                     string              `json:"id"`
	NetworkID              NetworkID           `json:"network_id"`
	PrefixID               string              `json:"prefix_id"`
	NICID                  NICID               `json:"nic_id"`
	RequestedUnits         uint8               `json:"requested_units"`
	Lifecycle              AllocationLifecycle `json:"lifecycle"`
	ReservationOperationID OperationID         `json:"reservation_operation_id"`
	Units                  []IPv4BlockUnit     `json:"units"`
	OriginalAddressCount   uint16              `json:"original_address_count"`
	ActiveAddressCount     uint16              `json:"active_address_count"`
	CreatedAt              time.Time           `json:"created_at"`
	ActivatedAt            *time.Time          `json:"activated_at,omitempty"`
	ReleasedAt             *time.Time          `json:"released_at,omitempty"`
}

// IPv4BlockUnit is one claimed /24 and its derived gateway.
type IPv4BlockUnit struct {
	Prefix             netip.Prefix `json:"prefix"`
	Gateway            netip.Addr   `json:"gateway"`
	ActiveAddressCount uint16       `json:"active_address_count"`
}
