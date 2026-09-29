package domain

import (
	"fmt"
	"slices"
)

// TrafficDirection defines which byte counters consume the Plan allowance.
type TrafficDirection string

const (
	TrafficDirectionIngress TrafficDirection = "ingress"
	TrafficDirectionEgress  TrafficDirection = "egress"
	TrafficDirectionBoth    TrafficDirection = "both"
)

// TrafficEnforcement defines the quota action applied after the included
// traffic allowance is exhausted.
type TrafficEnforcement string

const (
	TrafficEnforcementNone       TrafficEnforcement = "none"
	TrafficEnforcementRateLimit  TrafficEnforcement = "rate_limit"
	TrafficEnforcementDisconnect TrafficEnforcement = "disconnect"
)

// TrafficPolicy is the Host-owned traffic counting and overage action contract.
// Allowance, cycle and ordinary bandwidth belong to the Plan.
type TrafficPolicy struct {
	Direction                    TrafficDirection   `json:"direction"`
	WarningThresholdsBasisPoints []uint16           `json:"warning_thresholds_basis_points"`
	Enforcement                  TrafficEnforcement `json:"enforcement"`
	EnforcementRateKbps          uint32             `json:"enforcement_rate_kbps"`
}

// HostTrafficPolicyOverrides stores only Host-owned traffic fields. A nil
// field follows the corresponding value in the current global traffic policy.
type HostTrafficPolicyOverrides struct {
	SchemaVersion                uint32              `json:"schema_version"`
	Direction                    *TrafficDirection   `json:"direction,omitzero"`
	WarningThresholdsBasisPoints *[]uint16           `json:"warning_thresholds_basis_points,omitempty"`
	Enforcement                  *TrafficEnforcement `json:"enforcement,omitzero"`
	EnforcementRateKbps          *uint32             `json:"enforcement_rate_kbps,omitzero"`
}

// Validate rejects malformed override documents. The resolved policy owns the
// cross-field enforcement validation.
func (overrides HostTrafficPolicyOverrides) Validate() error {
	if overrides.SchemaVersion != 1 {
		return fmt.Errorf("Host traffic policy overrides are invalid")
	}
	if overrides.Direction != nil {
		switch *overrides.Direction {
		case TrafficDirectionIngress, TrafficDirectionEgress, TrafficDirectionBoth:
		default:
			return fmt.Errorf("Host traffic direction override is invalid")
		}
	}
	if overrides.WarningThresholdsBasisPoints != nil {
		policy := TrafficPolicy{
			Direction:                    TrafficDirectionEgress,
			WarningThresholdsBasisPoints: *overrides.WarningThresholdsBasisPoints,
			Enforcement:                  TrafficEnforcementNone,
		}
		if policy.Validate() != nil {
			return fmt.Errorf("Host traffic warning overrides are invalid")
		}
	}
	if overrides.Enforcement != nil {
		switch *overrides.Enforcement {
		case TrafficEnforcementNone, TrafficEnforcementRateLimit, TrafficEnforcementDisconnect:
		default:
			return fmt.Errorf("Host traffic enforcement override is invalid")
		}
	}
	if overrides.EnforcementRateKbps != nil && *overrides.EnforcementRateKbps > 100_000_000 {
		return fmt.Errorf("Host traffic rate override is invalid")
	}
	return nil
}

// Resolve overlays explicit Host values onto the current global policy.
func (overrides HostTrafficPolicyOverrides) Resolve(policy TrafficPolicy) TrafficPolicy {
	if overrides.Direction != nil {
		policy.Direction = *overrides.Direction
	}
	if overrides.WarningThresholdsBasisPoints != nil {
		policy.WarningThresholdsBasisPoints = *overrides.WarningThresholdsBasisPoints
	}
	policy.WarningThresholdsBasisPoints = slices.Clone(policy.WarningThresholdsBasisPoints)
	if overrides.Enforcement != nil {
		policy.Enforcement = *overrides.Enforcement
	}
	if policy.Enforcement == TrafficEnforcementRateLimit {
		if overrides.EnforcementRateKbps != nil {
			policy.EnforcementRateKbps = *overrides.EnforcementRateKbps
		}
	} else {
		policy.EnforcementRateKbps = 0
	}
	return policy
}

// Validate rejects ambiguous notification or enforcement contracts.
func (policy TrafficPolicy) Validate() error {
	switch policy.Direction {
	case TrafficDirectionIngress, TrafficDirectionEgress, TrafficDirectionBoth:
	default:
		return fmt.Errorf("traffic direction is invalid")
	}
	if len(policy.WarningThresholdsBasisPoints) > 8 {
		return fmt.Errorf("traffic warning threshold count exceeds 8")
	}
	var previous uint16
	for _, threshold := range policy.WarningThresholdsBasisPoints {
		if threshold == 0 || threshold > 10_000 || threshold <= previous {
			return fmt.Errorf("traffic warning thresholds must be unique, ascending percentages")
		}
		previous = threshold
	}
	switch policy.Enforcement {
	case TrafficEnforcementNone:
		if policy.EnforcementRateKbps != 0 {
			return fmt.Errorf("traffic enforcement rate requires rate_limit enforcement")
		}
	case TrafficEnforcementRateLimit:
		if policy.EnforcementRateKbps == 0 || policy.EnforcementRateKbps > 100_000_000 {
			return fmt.Errorf("traffic rate-limit enforcement requires 1 to 100000000 kbps")
		}
	case TrafficEnforcementDisconnect:
		if policy.EnforcementRateKbps != 0 {
			return fmt.Errorf("traffic disconnect enforcement does not accept a rate")
		}
	default:
		return fmt.Errorf("traffic enforcement is invalid")
	}
	return nil
}

// RateLimitBPS converts the persisted operator-facing kbps value at the Node boundary.
func (policy TrafficPolicy) RateLimitBPS() Bytes {
	return Bytes(uint64(policy.EnforcementRateKbps) * 1_000)
}
