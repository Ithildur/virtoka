package nicpolicy

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/Ithildur/virtoka/internal/domain"
)

// TenantFirewall returns the tenant layer included in a binding snapshot.
func TenantFirewall(policy domain.EffectiveNICPolicy) domain.TenantNICFirewall {
	for _, layer := range policy.Firewall {
		if layer.Kind == domain.NICPolicyTenant {
			sequence, _ := strconv.ParseUint(strings.TrimPrefix(layer.Revision, "tenant:"+string(policy.NICID)+":"), 10, 64)
			return domain.TenantNICFirewall{NICID: policy.NICID, Sequence: sequence, Rules: layer.Rules}
		}
	}
	return domain.TenantNICFirewall{NICID: policy.NICID}
}

// WithTenantFirewall selects a separately applied revision without changing the Host snapshot identity.
func WithTenantFirewall(policy domain.EffectiveNICPolicy, tenant domain.TenantNICFirewall) domain.EffectiveNICPolicy {
	if tenant.Sequence == 0 || tenant.Sequence < TenantFirewall(policy).Sequence {
		return policy
	}
	policy.Firewall = slices.DeleteFunc(slices.Clone(policy.Firewall), func(layer domain.EffectiveNICFirewall) bool {
		return layer.Kind == domain.NICPolicyTenant
	})
	if len(tenant.Rules) != 0 {
		policy.Firewall = append(policy.Firewall, domain.EffectiveNICFirewall{Kind: domain.NICPolicyTenant,
			Revision: fmt.Sprintf("tenant:%s:%d", tenant.NICID, tenant.Sequence), Rules: tenant.Rules})
	}
	return policy
}

// WithTenantFirewalls overlays two snapshots ordered by NIC ID. A binding
// snapshot can carry a newer tenant revision than the one already installed.
func WithTenantFirewalls(policies []domain.EffectiveNICPolicy, tenants []domain.TenantNICFirewall) []domain.EffectiveNICPolicy {
	if len(tenants) == 0 {
		return policies
	}
	result := slices.Clone(policies)
	for i := range result {
		id := result[i].NICID
		for len(tenants) > 0 && tenants[0].NICID < id {
			tenants = tenants[1:]
		}
		if len(tenants) == 0 {
			break
		}
		if tenants[0].NICID == id {
			result[i] = WithTenantFirewall(result[i], tenants[0])
		}
	}
	return result
}
