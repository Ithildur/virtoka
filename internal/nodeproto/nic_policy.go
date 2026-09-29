package nodeproto

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net"
	"reflect"
	"strings"
	"time"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/nicpolicy"
)

// NICFirewallStatusRequest identifies one NIC of the current owned Native Binding.
type NICFirewallStatusRequest struct {
	Target            ServerTarget `json:"target"`
	BindingGeneration uint64       `json:"binding_generation"`
	NICID             domain.NICID `json:"nic_id"`
}

func (request NICFirewallStatusRequest) Validate() error {
	if request.Target.Validate() != nil || request.Target.Native == nil || request.BindingGeneration == 0 ||
		!nodeIdentifierPattern.MatchString(string(request.NICID)) {
		return fmt.Errorf("invalid NIC firewall status target")
	}
	return nil
}

// NICPolicySnapshot is the complete canonical NIC-policy fact for one Host.
// It can be applied by a dedicated policy Operation or as the precondition of
// a Native lifecycle Operation; neither path accepts incremental mutations.
type NICPolicySnapshot struct {
	HostID         domain.HostID           `json:"host_id"`
	InstallationID string                  `json:"installation_id"`
	Generation     uint64                  `json:"generation"`
	Revision       string                  `json:"revision"`
	Policies       []domain.NICPolicyInput `json:"policies"`
}

// Validate requires canonical, stable ordering before privileged execution.
func (snapshot NICPolicySnapshot) Validate() error {
	if snapshot.HostID <= 0 || snapshot.Generation == 0 ||
		!nodeIdentifierPattern.MatchString(snapshot.InstallationID) ||
		!nodeIdentifierPattern.MatchString(snapshot.Revision) ||
		len(snapshot.Policies) > domain.MaximumManagedNICsPerHost {
		return fmt.Errorf("NIC policy Operation identity is invalid")
	}
	for index, input := range snapshot.Policies {
		canonical, err := nicpolicy.CanonicalInput(input)
		if err != nil || !reflect.DeepEqual(canonical, input) ||
			index > 0 && snapshot.Policies[index-1].NICID >= input.NICID {
			return fmt.Errorf("NIC policy input is not canonical")
		}
	}
	return nil
}

// Compile produces the only effective snapshot accepted by a Native Driver.
func (snapshot NICPolicySnapshot) Compile() ([]domain.EffectiveNICPolicy, error) {
	if snapshot.Validate() != nil {
		return nil, fmt.Errorf("NIC policy request is invalid")
	}
	result := make([]domain.EffectiveNICPolicy, 0, len(snapshot.Policies))
	for _, input := range snapshot.Policies {
		policy, err := nicpolicy.Compile(input)
		if err != nil {
			return nil, err
		}
		result = append(result, policy)
	}
	return result, nil
}

func validNICPolicyTransition(before, after NICPolicySnapshot, change domain.NICChange,
	nicID domain.NICID) bool {
	if before.Validate() != nil || after.Validate() != nil || nicID == "" ||
		before.HostID != after.HostID || before.InstallationID != after.InstallationID ||
		after.Generation == ^uint64(0) || before.Generation != after.Generation+1 ||
		before.Revision == after.Revision {
		return false
	}
	previous, desired := before.Policies, after.Policies
	beforeHas, afterHas := false, false
	// Valid snapshots are sorted by NIC ID; only the affected NIC may differ.
	for len(previous) != 0 || len(desired) != 0 {
		if len(previous) != 0 && previous[0].NICID == nicID {
			beforeHas = true
			previous = previous[1:]
			continue
		}
		if len(desired) != 0 && desired[0].NICID == nicID {
			afterHas = true
			desired = desired[1:]
			continue
		}
		if len(previous) == 0 || len(desired) == 0 || !reflect.DeepEqual(previous[0], desired[0]) {
			return false
		}
		previous, desired = previous[1:], desired[1:]
	}
	switch change {
	case domain.NICCreate:
		return !beforeHas && afterHas
	case domain.NICUpdate, domain.NICReaddress, domain.NICAddressRelease, domain.NICIPv4BlockRelease:
		return beforeHas && afterHas
	case domain.NICDelete:
		return beforeHas && !afterHas
	default:
		return false
	}
}

// EmergencyPolicy stores each block once, with indexes into a host's port list.
type EmergencyPolicy struct {
	Ports  []EmergencyPort  `json:"ports"`
	Blocks []EmergencyBlock `json:"blocks"`
}

// EmergencyPort uses the guest MAC on PVE, where VMIDs can be reused.
type EmergencyPort struct {
	NICID  domain.NICID `json:"nic_id"`
	Target string       `json:"target"`
	MAC    string       `json:"mac,omitempty"`
}

// EmergencyBlock covers the resolved ports even when another TAP is unknown.
type EmergencyBlock struct {
	ID        domain.EmergencyNetworkBlockID `json:"id"`
	ExpiresAt time.Time                      `json:"expires_at"`
	Deny      []domain.NICDenyRule           `json:"deny"`
	Ports     []uint16                       `json:"ports"`
	Missing   bool                           `json:"missing,omitempty"`
}

func (policy EmergencyPolicy) valid() bool {
	if len(policy.Ports) > domain.MaximumManagedNICsPerHost || len(policy.Blocks) > 1024 {
		return false
	}
	for i, port := range policy.Ports {
		if !nodeIdentifierPattern.MatchString(string(port.NICID)) || !domain.ValidNativeNICTarget(port.Target) ||
			i > 0 && policy.Ports[i-1].NICID >= port.NICID {
			return false
		}
		if port.MAC != "" {
			mac, err := net.ParseMAC(port.MAC)
			if err != nil || len(mac) != 6 || mac.String() != port.MAC {
				return false
			}
		}
	}
	total := 0
	for _, block := range policy.Blocks {
		total += len(block.Deny)
		if block.ID == "" || block.ExpiresAt.IsZero() || len(block.Deny) == 0 || len(block.Deny) > 512 || total > 4096 {
			return false
		}
		canonical, err := nicpolicy.CanonicalEmergencyDeny(block.Deny)
		if err != nil || !reflect.DeepEqual(canonical, block.Deny) {
			return false
		}
		for i, index := range block.Ports {
			if int(index) >= len(policy.Ports) || i > 0 && block.Ports[i-1] >= index {
				return false
			}
		}
	}
	return true
}

// NICPolicyApplyRequest applies a Host snapshot or one owned Native NIC's tenant firewall.
type NICPolicyApplyRequest struct {
	Operation OperationMeta `json:"operation"`
	NICPolicySnapshot
	Tenant       *domain.TenantNICFirewall `json:"tenant,omitzero"`
	TenantTarget *ServerTarget             `json:"tenant_target,omitzero"`
	Emergency    *EmergencyPolicy          `json:"emergency,omitzero"`
	OperatorOnly bool                      `json:"operator_only,omitzero"`
}

// Validate binds a valid Operation identity to one complete snapshot.
func (request NICPolicyApplyRequest) Validate() error {
	if request.Emergency != nil {
		if request.Tenant != nil || request.TenantTarget != nil || request.OperatorOnly || len(request.Policies) != 0 ||
			request.Operation.Validate() != nil || request.Operation.BindingGeneration != request.Generation || !request.Emergency.valid() {
			return fmt.Errorf("invalid emergency policy request")
		}
		return request.NICPolicySnapshot.Validate()
	}
	if request.Tenant != nil {
		tenant := request.Tenant
		canonical, err := nicpolicy.CanonicalFirewallRules(tenant.Rules)
		if request.OperatorOnly || request.TenantTarget == nil || request.TenantTarget.Validate() != nil || request.TenantTarget.Native == nil ||
			len(request.Policies) != 0 || request.Operation.Validate() != nil ||
			request.NICPolicySnapshot.Validate() != nil || tenant.Sequence != request.Generation ||
			!nodeIdentifierPattern.MatchString(string(tenant.NICID)) || len(tenant.Rules) > domain.MaximumTenantFirewallRules ||
			err != nil || !reflect.DeepEqual(canonical, tenant.Rules) {
			return fmt.Errorf("tenant NIC policy request is invalid")
		}
		return nil
	}
	if request.TenantTarget != nil {
		return fmt.Errorf("unexpected tenant policy target")
	}
	if request.Operation.Validate() != nil {
		return fmt.Errorf("NIC policy Operation identity is invalid")
	}
	if request.OperatorOnly {
		for _, policy := range request.Policies {
			for _, layer := range policy.Layers {
				if layer.Kind == domain.NICPolicyTenant {
					return fmt.Errorf("operator NIC policy contains tenant rules")
				}
			}
		}
	}
	return request.NICPolicySnapshot.Validate()
}

// Compile produces the only effective snapshot accepted by a Native Driver.
func (request NICPolicyApplyRequest) Compile() ([]domain.EffectiveNICPolicy, error) {
	if request.Emergency != nil {
		return nil, fmt.Errorf("independent firewall snapshot does not compile to Native kernel policy")
	}
	return request.NICPolicySnapshot.Compile()
}

// NICPolicyApplyResult is the exact read-back snapshot acknowledged by Node.
type NICPolicyApplyResult struct {
	HostID         domain.HostID `json:"host_id"`
	Revision       string        `json:"revision"`
	PolicyCount    uint32        `json:"policy_count"`
	SnapshotDigest string        `json:"snapshot_digest"`
	Applied        bool          `json:"applied"`
}

// Matches rejects widened or partial policy results.
func (result NICPolicyApplyResult) Matches(request NICPolicyApplyRequest) bool {
	if request.Tenant != nil || request.Emergency != nil {
		count := 1
		if request.Emergency != nil {
			count = len(request.Emergency.Ports)
		}
		digest, err := NICPolicyApplyInputDigest(request)
		return err == nil && result.Applied && result.HostID == request.HostID && result.Revision == request.Revision &&
			result.PolicyCount == uint32(count) && result.SnapshotDigest == digest
	}
	expected, err := request.Compile()
	digest, digestErr := NICPolicySnapshotDigest(expected)
	return err == nil && result.Applied && result.HostID == request.HostID &&
		result.Revision == request.Revision && result.PolicyCount == uint32(len(expected)) &&
		digestErr == nil && result.SnapshotDigest == digest
}

// NICPolicySnapshotDigest identifies one complete effective Host snapshot.
func NICPolicySnapshotDigest(policies []domain.EffectiveNICPolicy) (string, error) {
	raw, err := json.Marshal(struct {
		Version  uint32                      `json:"version"`
		Policies []domain.EffectiveNICPolicy `json:"policies"`
	}{Version: 2, Policies: policies})
	if err != nil {
		return "", err
	}
	digest := sha256.Sum256(raw)
	return "sha256:" + hex.EncodeToString(digest[:]), nil
}

// NICPolicyApplyInputDigest binds every layer and policy generation.
func NICPolicyApplyInputDigest(request NICPolicyApplyRequest) (string, error) {
	request.Operation.InputDigest = "sha256:" + strings.Repeat("0", 64)
	if request.Validate() != nil {
		return "", fmt.Errorf("NIC policy request is invalid")
	}
	return typedOperationDigest(MethodNICPolicyApply, request)
}
