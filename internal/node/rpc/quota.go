package rpc

import (
	"context"
	"fmt"
	"maps"
	"slices"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/nicpolicy"
	"github.com/Ithildur/virtoka/internal/node/meter"
	nodestate "github.com/Ithildur/virtoka/internal/node/state"
	"github.com/Ithildur/virtoka/internal/nodeproto"
)

// ApplyUsageQuota is the local data-plane boundary used by the Meter
// controller. Panel connectivity and Panel Operations are not involved.
func (server *Server) ApplyUsageQuota(ctx context.Context, plan nodeproto.MeterQuotaPlan,
	enforce bool) error {
	if len(plan.NICs) != 0 && plan.ValidateExecution() != nil {
		return fmt.Errorf("Node quota plan is invalid")
	}
	switch server.state.Identity().Profile {
	case domain.NodeProfilePVE:
		return server.applyPVEUsageQuota(ctx, plan, enforce)
	case domain.NodeProfileNativeQEMU:
		return server.applyNativeUsageQuota(ctx, plan, enforce)
	default:
		return fmt.Errorf("Node profile cannot enforce usage quotas")
	}
}

func (server *Server) applyPVEUsageQuota(ctx context.Context, plan nodeproto.MeterQuotaPlan,
	enforce bool) error {
	if plan.Target.PVE == nil {
		return fmt.Errorf("PVE quota target is invalid")
	}
	driver, ok := server.driver.(usageEnforcementDriver)
	if !ok {
		return fmt.Errorf("PVE quota driver is unavailable")
	}
	server.policyMu.Lock()
	defer server.policyMu.Unlock()
	if server.collector != nil {
		plan = server.collector.QuotaExecutionPlan(plan)
	}
	if len(plan.NICs) == 0 {
		return nil
	}
	effect := nodeproto.UsageEnforcementRelease
	if enforce {
		effect = nodeproto.UsageEnforcementApply
	}
	request := nodeproto.UsageEnforcementRequest{
		Target: plan.Target, BindingGeneration: plan.BindingGeneration,
		CycleID: plan.CycleID, Effect: effect, Enforcement: plan.Policy.Enforcement,
	}
	quotaRate := plan.Policy.RateLimitBPS()
	for _, planned := range plan.NICs {
		nic := nodeproto.UsageEnforcementNIC{
			NICID: planned.NICID, DeviceIndex: planned.DeviceIndex, MAC: planned.MAC,
			RateLimitBPS: planned.BaseRateLimitBPS,
		}
		if enforce {
			switch plan.Policy.Enforcement {
			case domain.TrafficEnforcementRateLimit:
				nic.RateLimitBPS = nicpolicy.StrictestLimit(nic.RateLimitBPS, quotaRate)
			case domain.TrafficEnforcementDisconnect:
				nic.Disconnected = true
			default:
				return fmt.Errorf("PVE quota enforcement is invalid")
			}
		}
		request.NICs = append(request.NICs, nic)
	}
	result, applyErr := driver.ApplyUsageEnforcement(ctx, request)
	if applyErr != nil {
		// The Driver verifies successful writes. A failed response can still hide a committed change.
		if inspected, matches, inspectErr := driver.InspectUsageEnforcement(ctx, request); inspectErr == nil && matches && inspected.Matches(request) {
			return nil
		}
		return fmt.Errorf("apply local PVE quota: %w", applyErr)
	}
	if !result.Matches(request) {
		return fmt.Errorf("apply local PVE quota returned an invalid result")
	}
	return nil
}

// PVE stores the effective rate in netN. Keep the durable operation at its
// base rate so releasing a quota restores the original NIC policy.
func (server *Server) effectivePVEChange(request nodeproto.ServerNICChangeRequest) nodeproto.ServerNICChangeRequest {
	if server.collector == nil {
		return request
	}
	for _, plan := range server.collector.EnforcedQuotaPlans() {
		if !plan.Target.Equal(request.Target) || plan.BindingGeneration != request.Operation.BindingGeneration ||
			plan.Policy.Enforcement != domain.TrafficEnforcementRateLimit {
			continue
		}
		limit := plan.Policy.RateLimitBPS()
		apply := func(nic *nodeproto.PVEProvisionNIC) *nodeproto.PVEProvisionNIC {
			if nic == nil {
				return nil
			}
			effective := *nic
			rate := nicpolicy.StrictestLimit(nic.Rate.Ingress.AverageBPS, limit)
			effective.Rate.Ingress.AverageBPS, effective.Rate.Egress.AverageBPS = rate, rate
			return &effective
		}
		request.Before, request.After = apply(request.Before), apply(request.After)
	}
	return request
}

func quotaPolicyMutation(method nodeproto.Method) bool {
	return method == nodeproto.MethodNICPolicyApply || method == nodeproto.MethodServerNICChange
}

func (server *Server) refreshQuotaPolicy(operation nodestate.Operation) error {
	if server.collector == nil || operation.State != domain.OperationStateSucceeded || !quotaPolicyMutation(operation.Method) {
		return nil
	}
	server.policyMu.Lock()
	defer server.policyMu.Unlock()
	if operation.Method == nodeproto.MethodServerNICChange {
		request, err := nodeproto.DecodePayload[nodeproto.ServerNICChangeRequest](operation.Intent, 8<<20)
		if err != nil {
			return err
		}
		if err := server.collector.UpdateQuotaNIC(request, operation.UpdatedAt); err != nil {
			return err
		}
	}
	server.collector.RefreshQuotas()
	return nil
}

func (server *Server) applyNativeUsageQuota(ctx context.Context, plan nodeproto.MeterQuotaPlan,
	enforce bool) error {
	if plan.Target.Native == nil {
		return fmt.Errorf("Native quota target is invalid")
	}
	driver, ok := server.driver.(nicPolicyDriver)
	if !ok {
		return fmt.Errorf("Native NIC policy driver is unavailable")
	}
	server.policyMu.Lock()
	defer server.policyMu.Unlock()
	if server.collector != nil {
		plan = server.collector.QuotaExecutionPlan(plan)
	}
	base, err := server.state.QuotaBasePolicies()
	if err != nil {
		return fmt.Errorf("%w: %v", meter.ErrQuotaBaseUnavailable, err)
	}
	desired := server.nativeQuotaPlans()
	key := nativeQuotaKey(plan)
	if enforce {
		desired[key] = plan
	} else {
		delete(desired, key)
	}
	policies, err := compileNativeQuotaPolicies(base, desired)
	if err != nil {
		return err
	}
	matches, err := driver.InspectNICPolicies(ctx, policies)
	if err == nil && matches {
		server.recordNativeQuotaAction(desired, key, enforce)
		return nil
	}
	if err := driver.ApplyNICPolicies(ctx, policies); err != nil {
		return err
	}
	matches, err = driver.InspectNICPolicies(ctx, policies)
	if err != nil {
		return err
	}
	if !matches {
		return fmt.Errorf("Native quota policy readback differs")
	}
	server.recordNativeQuotaAction(desired, key, enforce)
	return nil
}

func (server *Server) recordNativeQuotaAction(plans map[string]nodeproto.MeterQuotaPlan, key string, enforce bool) {
	server.nativeQuotas = plans
	if enforce {
		delete(server.nativeQuotaReleases, key)
		return
	}
	if server.nativeQuotaReleases == nil {
		server.nativeQuotaReleases = make(map[string]struct{})
	}
	server.nativeQuotaReleases[key] = struct{}{}
}

func nativeQuotaKey(plan nodeproto.MeterQuotaPlan) string {
	return fmt.Sprintf("%s/%d", plan.CycleID, plan.BindingGeneration)
}

// The caller holds policyMu. The collector journal supplies restrictions
// before their first replay; the map also includes successful pending commits.
func (server *Server) nativeQuotaPlans() map[string]nodeproto.MeterQuotaPlan {
	plans := make(map[string]nodeproto.MeterQuotaPlan, len(server.nativeQuotas))
	durable := make(map[string]bool)
	for key, plan := range server.nativeQuotas {
		if server.collector != nil {
			plan = server.collector.QuotaExecutionPlan(plan)
		}
		plans[key] = plan
	}
	if server.collector != nil {
		for _, plan := range server.collector.EnforcedQuotaPlans() {
			key := nativeQuotaKey(plan)
			plans[key] = plan
			durable[key] = true
		}
	}
	for key := range server.nativeQuotaReleases {
		if !durable[key] {
			delete(server.nativeQuotaReleases, key)
		}
		// Provider success wins over the collector's previous durable fact
		// until finishQuotaAction commits it. Reclaim the marker immediately
		// once that acknowledgement is visible.
		delete(plans, key)
	}
	return plans
}

// restoredNICPolicies overlays durable quota decisions on the committed Panel
// policy before any onboot or recovered guest can run.
func (server *Server) restoredNICPolicies(state domain.AppliedHostStateSummary) ([]domain.EffectiveNICPolicy, error) {
	server.policyMu.Lock()
	defer server.policyMu.Unlock()
	return server.restoredNICPoliciesLocked(state)
}

func (server *Server) restoredNICPoliciesLocked(state domain.AppliedHostStateSummary) ([]domain.EffectiveNICPolicy, error) {
	current, exists := server.state.AppliedHostSummary()
	if !exists || current.NICPolicyGeneration != state.NICPolicyGeneration || current.NICPolicyDigest != state.NICPolicyDigest {
		return nil, fmt.Errorf("NIC policy changed during recovery")
	}
	base, err := server.state.QuotaBasePolicies()
	if err != nil {
		return nil, err
	}
	return compileNativeQuotaPolicies(base, server.nativeQuotaPlans())
}

func compileNativeQuotaPolicies(base []domain.EffectiveNICPolicy,
	quotas map[string]nodeproto.MeterQuotaPlan) ([]domain.EffectiveNICPolicy, error) {
	if len(quotas) == 0 {
		return base, nil
	}
	policies := slices.Clone(base)
	byNIC := make(map[domain.NICID]int, len(policies))
	for index := range policies {
		byNIC[policies[index].NICID] = index
	}
	for _, key := range slices.Sorted(maps.Keys(quotas)) {
		plan := quotas[key]
		for _, planned := range plan.NICs {
			index, exists := byNIC[planned.NICID]
			if !exists {
				// The committed base owns NIC existence. Deleted endpoints do not
				// prevent other NICs from receiving or releasing their restriction.
				continue
			}
			if policies[index].MAC != planned.MAC {
				return nil, fmt.Errorf("Native quota NIC ownership changed")
			}
			policy, err := nicpolicy.WithQuota(policies[index], plan.CycleID,
				plan.Policy.Enforcement, plan.Policy.RateLimitBPS())
			if err != nil {
				return nil, fmt.Errorf("compile Native quota policy: %w", err)
			}
			policies[index] = policy
		}
	}
	return policies, nil
}
