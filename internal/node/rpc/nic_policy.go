package rpc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/nicpolicy"
	"github.com/Ithildur/virtoka/internal/node/provider"
	nodestate "github.com/Ithildur/virtoka/internal/node/state"
	"github.com/Ithildur/virtoka/internal/nodeproto"
)

var errNICPolicyStale = errors.New("NIC policy generation is stale")
var errNICPolicyClock = errors.New("NIC policy requires a synchronized clock")

func (server *Server) nicFirewallStatus(ctx context.Context, payload []byte) (any, *nodeproto.Error) {
	request, err := nodeproto.DecodePayload[nodeproto.NICFirewallStatusRequest](payload, 64<<10)
	if err != nil || request.Validate() != nil {
		return nil, invalidPayload()
	}
	driver, ok := server.driver.(interface {
		NICFirewallStatus(context.Context, nodeproto.NICFirewallStatusRequest, *domain.EffectiveNICPolicy, *nodeproto.EmergencyPolicy) (domain.NICFirewallStatus, error)
	})
	if !ok {
		return nil, &nodeproto.Error{Code: "capability_missing", Message: "Native firewall readback is unavailable"}
	}
	server.policyMu.Lock()
	defer server.policyMu.Unlock()
	base, tenant, generation := server.state.AppliedNICPolicy(request.NICID)
	var policy *domain.EffectiveNICPolicy
	if base.NICID != "" {
		policy = new(nicpolicy.WithTenantFirewall(base, tenant))
	}
	snapshot, err := server.state.EmergencyPolicy()
	if err != nil {
		return nil, internalFailure()
	}
	var emergency *nodeproto.EmergencyPolicy
	if snapshot != nil {
		emergency = snapshot.Emergency
	}
	status, err := driver.NICFirewallStatus(ctx, request, policy, emergency)
	if err != nil {
		return nil, &nodeproto.Error{Code: "provider_unavailable", Message: "Native firewall readback failed"}
	}
	status.Generation = generation
	return status, nil
}

// nicPolicyResource serializes every local writer of the one Host-wide
// nftables/tc snapshot. Policy generation is data, not part of the lock key.
func nicPolicyResource() nodestate.Resource {
	return nodestate.Resource{Kind: domain.ResourceKindNICPolicy, ID: "host"}
}

func (server *Server) applyNICPolicies(ctx context.Context, frame nodeproto.Frame) (any, *nodeproto.Error) {
	request, err := nodeproto.DecodePayload[nodeproto.NICPolicyApplyRequest](frame.Payload, nodeproto.MaximumNICPolicyPayload)
	if err != nil || request.Validate() != nil || frame.Header.OperationID != string(request.Operation.OperationID) {
		return nil, invalidPayload()
	}
	digest, err := nodeproto.NICPolicyApplyInputDigest(request)
	if err != nil || digest != request.Operation.InputDigest {
		return nil, &nodeproto.Error{Code: "input_digest_mismatch", Message: "Operation input digest does not match typed input"}
	}
	identity := server.state.Identity()
	driver, ok := server.driver.(nicPolicyDriver)
	if request.Emergency == nil && (!ok || identity.Profile == domain.NodeProfilePVE) || request.InstallationID != identity.InstallationID {
		return nil, &nodeproto.Error{Code: "capability_missing", Message: "canonical NIC policy is unavailable"}
	}
	intent, err := json.Marshal(request)
	if err != nil {
		return nil, internalFailure()
	}
	resources := []nodestate.Resource{{Kind: domain.ResourceKindHost, ID: fmt.Sprint(request.HostID)}, nicPolicyResource()}
	if request.Tenant != nil {
		resources = []nodestate.Resource{{Kind: domain.ResourceKindNICPolicy, ID: "tenant:" + string(request.Tenant.NICID)}}
	}
	operation, reused, err := server.state.BeginOperation(nodestate.Operation{
		ID: request.Operation.OperationID, InputDigest: request.Operation.InputDigest,
		Method: frame.Header.Method, BindingGeneration: request.Operation.BindingGeneration,
		Intent: intent, Resources: resources,
	})
	if err != nil {
		if errors.Is(err, nodestate.ErrConflict) {
			return nil, &nodeproto.Error{Code: "operation_conflict", Message: "Operation identity or local resource lock conflicts"}
		}
		return nil, internalFailure()
	}
	if reused {
		return operationStatus(operation), nil
	}
	result, err := server.applyNICPolicyRequest(ctx, request, driver)
	if err != nil {
		state, phase, code := domain.OperationStateUncertain, "kernel_write_uncertain", "nic_policy_uncertain"
		if !errors.Is(err, provider.ErrWriteUncertain) && (errors.Is(err, errNICPolicyStale) || errors.Is(err, errNICPolicyClock) || errors.Is(err, provider.ErrInvalidTarget) || errors.Is(err, provider.ErrConfigChanged) ||
			errors.Is(err, provider.ErrOwnershipConflict) || errors.Is(err, provider.ErrCapabilityMissing)) {
			state, phase, code = domain.OperationStateFailed, "kernel_rejected", "nic_policy_invalid"
			if errors.Is(err, errNICPolicyStale) {
				code = "config_changed"
			} else if errors.Is(err, errNICPolicyClock) {
				code = "clock_unsynchronized"
			} else if errors.Is(err, provider.ErrCapabilityMissing) {
				code = "capability_missing"
			}
		}
		operation, err = server.state.FinishOperation(operation.ID, state, phase, code)
		if err != nil {
			return nil, internalFailure()
		}
		return operationStatus(operation), nil
	}
	if !result.Matches(request) {
		return nil, internalFailure()
	}
	raw, err := json.Marshal(result)
	if err != nil {
		return nil, internalFailure()
	}
	operation, err = server.state.FinishOperationWithResult(operation.ID, domain.OperationStateSucceeded,
		"kernel_succeeded", "", raw)
	if err != nil {
		return nil, internalFailure()
	}
	return operationStatus(operation), nil
}

func (server *Server) reconcileNICPolicies(ctx context.Context, operation nodestate.Operation) {
	request, err := nodeproto.DecodePayload[nodeproto.NICPolicyApplyRequest](operation.Intent, nodeproto.MaximumNICPolicyPayload)
	driver, ok := server.driver.(nicPolicyDriver)
	digest, digestErr := nodeproto.NICPolicyApplyInputDigest(request)
	if err != nil || digestErr != nil || request.Validate() != nil ||
		request.Operation.OperationID != operation.ID || digest != operation.InputDigest ||
		request.Emergency == nil && (!ok || server.state.Identity().Profile == domain.NodeProfilePVE) {
		server.persistOperationOutcome(operation, domain.OperationStateUncertain,
			"nic_policy_reconcile_unavailable", "nic_policy_uncertain")
		return
	}
	result, err := server.applyNICPolicyRequest(ctx, request, driver)
	if err != nil {
		if request.Tenant != nil && (errors.Is(err, errNICPolicyStale) || errors.Is(err, provider.ErrInvalidTarget) ||
			errors.Is(err, provider.ErrOwnershipConflict) || errors.Is(err, provider.ErrCapabilityMissing)) {
			server.persistOperationOutcome(operation, domain.OperationStateFailed, "kernel_rejected", "nic_policy_invalid")
		}
		return
	}
	raw, err := json.Marshal(result)
	if err == nil && result.Matches(request) {
		server.persistReconciledResult(operation, domain.OperationStateSucceeded,
			"kernel_succeeded", "", raw)
	}
}

func (server *Server) applyNICPolicyRequest(ctx context.Context, request nodeproto.NICPolicyApplyRequest,
	driver nicPolicyDriver) (nodeproto.NICPolicyApplyResult, error) {
	result := nodeproto.NICPolicyApplyResult{HostID: request.HostID, Revision: request.Revision, Applied: true}
	if request.Emergency != nil {
		server.policyMu.Lock()
		defer server.policyMu.Unlock()
		previous, err := server.state.EmergencyPolicy()
		if err != nil {
			return result, err
		}
		if previous != nil && (previous.Generation > request.Generation || previous.Generation == request.Generation && previous.Operation.InputDigest != request.Operation.InputDigest) {
			return result, errNICPolicyStale
		}
		if err := server.applyEmergencyPolicy(ctx, *request.Emergency); err != nil {
			return result, err
		}
		result.PolicyCount, result.SnapshotDigest = uint32(len(request.Emergency.Ports)), request.Operation.InputDigest
		return result, server.state.CommitEmergencyPolicy(request)
	}
	if request.Tenant != nil {
		if err := server.applyTenantFirewall(ctx, request); err != nil {
			return result, err
		}
		result.PolicyCount, result.SnapshotDigest = 1, request.Operation.InputDigest
		return result, nil
	}
	policies, err := request.Compile()
	if err != nil {
		return result, provider.ErrInvalidTarget
	}
	if request.OperatorOnly {
		operator, ok := server.driver.(operatorNICPolicy)
		if !ok {
			return result, provider.ErrCapabilityMissing
		}
		driver = operatorNICPolicyDriver{operator}
	}
	result.SnapshotDigest, err = server.applyNICPolicySnapshot(ctx, request.NICPolicySnapshot, policies, driver)
	result.PolicyCount = uint32(len(policies))
	return result, err
}

func (server *Server) applyEmergencyPolicy(ctx context.Context, policy nodeproto.EmergencyPolicy) error {
	driver, ok := server.driver.(interface {
		ApplyEmergencyPolicy(context.Context, nodeproto.EmergencyPolicy, domain.NodeProfile) error
	})
	if !ok {
		return provider.ErrCapabilityMissing
	}
	if len(policy.Ports) > 0 {
		if synchronized, _ := clockHealth(); !synchronized {
			return errNICPolicyClock
		}
	}
	return driver.ApplyEmergencyPolicy(ctx, policy, server.state.Identity().Profile)
}

type operatorNICPolicy interface {
	ApplyOperatorNICPolicies(context.Context, []domain.EffectiveNICPolicy) error
	InspectOperatorNICPolicies(context.Context, []domain.EffectiveNICPolicy) (bool, error)
}

type operatorNICPolicyDriver struct{ operatorNICPolicy }

func (driver operatorNICPolicyDriver) ApplyNICPolicies(ctx context.Context, policies []domain.EffectiveNICPolicy) error {
	return driver.ApplyOperatorNICPolicies(ctx, policies)
}

func (driver operatorNICPolicyDriver) InspectNICPolicies(ctx context.Context, policies []domain.EffectiveNICPolicy) (bool, error) {
	return driver.InspectOperatorNICPolicies(ctx, policies)
}

func (server *Server) applyTenantFirewall(ctx context.Context, request nodeproto.NICPolicyApplyRequest) error {
	driver, ok := server.driver.(interface {
		ApplyTenantFirewall(context.Context, nodeproto.NICFirewallStatusRequest, domain.EffectiveNICPolicy) error
	})
	if !ok {
		return provider.ErrCapabilityMissing
	}
	server.policyMu.Lock()
	defer server.policyMu.Unlock()
	tenant := *request.Tenant
	policy, current, _ := server.state.AppliedNICPolicy(tenant.NICID)
	policy.NICID = tenant.NICID
	if tenant.Sequence < current.Sequence || tenant.Sequence == current.Sequence && !slices.Equal(tenant.Rules, current.Rules) {
		return errNICPolicyStale
	}
	target := nodeproto.NICFirewallStatusRequest{Target: *request.TenantTarget,
		NICID: tenant.NICID, BindingGeneration: request.Operation.BindingGeneration}
	if err := driver.ApplyTenantFirewall(ctx, target, nicpolicy.WithTenantFirewall(policy, tenant)); err != nil {
		return err
	}
	return server.state.CommitTenantFirewall(tenant)
}

func (server *Server) compileNICPolicies(policies []domain.EffectiveNICPolicy) ([]domain.EffectiveNICPolicy, error) {

	effective := nicpolicy.WithTenantFirewalls(policies, server.state.TenantFirewalls())
	return compileNativeQuotaPolicies(effective, server.nativeQuotaPlans())
}

func (server *Server) applyNICPolicySnapshot(ctx context.Context, snapshot nodeproto.NICPolicySnapshot,
	policies []domain.EffectiveNICPolicy, driver nicPolicyDriver) (string, error) {
	server.policyMu.Lock()
	defer server.policyMu.Unlock()
	if err := server.applyNICPolicyKernelLocked(ctx, snapshot, policies, driver); err != nil {
		return "", err
	}
	return server.state.CommitNICPolicies(snapshot.Generation, policies)
}

// inspectNICPolicySnapshot checks the requested policy with the current local
// quota overlay. A running Guest alone does not prove a policy-bound start.
func (server *Server) inspectNICPolicySnapshot(ctx context.Context, snapshot nodeproto.NICPolicySnapshot) (bool, error) {
	driver, ok := server.driver.(nicPolicyDriver)
	if !ok {
		return false, provider.ErrCapabilityMissing
	}
	policies, err := snapshot.Compile()
	if err != nil {
		return false, err
	}
	server.policyMu.Lock()
	defer server.policyMu.Unlock()
	effective, err := server.compileNICPolicies(policies)
	if err != nil {
		return false, err
	}
	return driver.InspectNICPolicies(ctx, effective)
}

// applyNICPolicyKernelLocked stages one complete fail-closed kernel snapshot.
// The caller owns policyMu and decides when the durable AppliedHostState may
// advance; NIC additions prepare policy before writing the guest device.
func (server *Server) applyNICPolicyKernelLocked(ctx context.Context, snapshot nodeproto.NICPolicySnapshot,
	policies []domain.EffectiveNICPolicy, driver nicPolicyDriver) error {
	current, exists := server.state.AppliedHostSummary()
	if snapshot.Generation < current.NICPolicyGeneration {
		return errNICPolicyStale
	}
	if snapshot.Generation == current.NICPolicyGeneration {
		digest, err := nodeproto.NICPolicySnapshotDigest(policies)
		if err != nil || !exists || current.NICPolicyDigest != digest {
			return errNICPolicyStale
		}
		effective, err := server.compileNICPolicies(policies)
		if err != nil {
			return err
		}
		matches, err := driver.InspectNICPolicies(ctx, effective)
		if err == nil && matches {
			return nil
		}
	}
	if policyHasExpiry(policies) {
		synchronized, _ := clockHealth()
		if !synchronized {
			return errNICPolicyClock
		}
	}
	effective, err := server.compileNICPolicies(policies)
	if err != nil {
		return err
	}
	if err := driver.ApplyNICPolicies(ctx, effective); err != nil {
		return err
	}
	matches, err := driver.InspectNICPolicies(ctx, effective)
	if err != nil {
		return err
	}
	if !matches {
		return fmt.Errorf("NIC policy readback differs")
	}
	return nil
}

func policyHasExpiry(policies []domain.EffectiveNICPolicy) bool {
	for _, policy := range policies {
		for _, rule := range policy.Deny {
			if rule.ExpiresAt != nil {
				return true
			}
		}
	}
	return false
}
