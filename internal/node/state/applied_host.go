package state

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/nicpolicy"
	"github.com/Ithildur/virtoka/internal/nodeproto"
)

// EmergencyPolicy reads the Host bridge rules independently of Native NIC policy.
func (store *Store) EmergencyPolicy() (*nodeproto.NICPolicyApplyRequest, error) {
	var request nodeproto.NICPolicyApplyRequest
	if err := readEnvelope(filepath.Join(store.root, "emergency.json"), &request); errors.Is(err, os.ErrNotExist) {
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	digest, err := nodeproto.NICPolicyApplyInputDigest(request)
	if request.Emergency == nil || request.InstallationID != store.Identity().InstallationID || err != nil || digest != request.Operation.InputDigest {
		return nil, fmt.Errorf("invalid emergency firewall snapshot")
	}
	return &request, nil
}

// CommitEmergencyPolicy keeps the generation even for an empty revocation.
func (store *Store) CommitEmergencyPolicy(request nodeproto.NICPolicyApplyRequest) error {
	return store.writeEnvelope(filepath.Join(store.root, "emergency.json"), request)
}

type appliedHostEnvelope struct {
	SchemaVersion uint32 `json:"schema_version"`
	NICPolicySlot uint8  `json:"nic_policy_slot,omitzero"`
	State         struct {
		domain.AppliedHostState
		// readEnvelope rejects unknown fields in previously persisted manifests.
		LegacyGeneration uint64 `json:"pve_isolation_generation,omitempty"`
		LegacyDigest     string `json:"pve_isolation_digest,omitempty"`
	} `json:"state"`
}

// ErrQuotaBaseUnavailable means no Host policy has been committed yet.
var ErrQuotaBaseUnavailable = errors.New("committed NIC base policy is unavailable")

// SuccessfulNICChanges supplies the durable order used to catch quota endpoint
// metadata up after a crash between Provider confirmation and quota persistence.
func (store *Store) SuccessfulNICChanges() []Operation {
	store.mu.Lock()
	defer store.mu.Unlock()
	var operations []Operation
	for _, operation := range store.journal {
		if operation.Method == nodeproto.MethodServerNICChange && operation.State == domain.OperationStateSucceeded {
			operations = append(operations, cloneOperation(operation))
		}
	}
	slices.SortFunc(operations, func(left, right Operation) int {
		if order := left.UpdatedAt.Compare(right.UpdatedAt); order != 0 {
			return order
		}
		return strings.Compare(string(left.ID), string(right.ID))
	})
	return operations
}

// AppliedHostState returns a detached copy of the last committed Host policy.
func (store *Store) AppliedHostState() (domain.AppliedHostState, bool) {
	store.mu.Lock()
	defer store.mu.Unlock()
	if store.appliedHost == nil {
		return domain.AppliedHostState{}, false
	}
	state := *store.appliedHost
	state.NICPolicies = cloneNICPolicies(state.NICPolicies)
	state.TenantFirewalls = cloneTenantFirewalls(state.TenantFirewalls)
	return state, true
}

// QuotaBasePolicies returns the committed Panel policy. Local quota effects
// are composed for kernel application and never written back into this base.
func (store *Store) QuotaBasePolicies() ([]domain.EffectiveNICPolicy, error) {
	store.mu.Lock()
	defer store.mu.Unlock()
	if store.appliedHost == nil {
		return nil, fmt.Errorf("%w: no committed NIC policy", ErrQuotaBaseUnavailable)
	}
	state := store.appliedHost
	return cloneNICPolicies(nicpolicy.WithTenantFirewalls(state.NICPolicies, state.TenantFirewalls)), nil
}

// AppliedHostSummary reads the committed revision without copying policy payloads.
func (store *Store) AppliedHostSummary() (domain.AppliedHostStateSummary, bool) {
	store.mu.Lock()
	defer store.mu.Unlock()
	if store.appliedHost == nil {
		return domain.AppliedHostStateSummary{}, false
	}
	return store.appliedHost.Summary(), true
}

// TenantFirewalls returns the independent revisions for the next Host snapshot.
func (store *Store) TenantFirewalls() []domain.TenantNICFirewall {
	store.mu.Lock()
	defer store.mu.Unlock()
	if store.appliedHost == nil {
		return nil
	}
	return cloneTenantFirewalls(store.appliedHost.TenantFirewalls)
}

func compareTenant(tenant domain.TenantNICFirewall, id domain.NICID) int {
	return strings.Compare(string(tenant.NICID), string(id))
}

// AppliedNICPolicy reads one NIC and its tenant revision from the same commit.
// A tenant update can precede the first Host snapshot containing the NIC.
func (store *Store) AppliedNICPolicy(id domain.NICID) (policy domain.EffectiveNICPolicy, tenant domain.TenantNICFirewall, generation uint64) {
	store.mu.Lock()
	defer store.mu.Unlock()
	state := store.appliedHost
	if state == nil {
		return policy, tenant, 0
	}
	if i, ok := slices.BinarySearchFunc(state.NICPolicies, id, func(p domain.EffectiveNICPolicy, id domain.NICID) int {
		return strings.Compare(string(p.NICID), string(id))
	}); ok {
		policy = cloneNICPolicy(state.NICPolicies[i])
	}
	if i, ok := slices.BinarySearchFunc(state.TenantFirewalls, id, compareTenant); ok {
		tenant = state.TenantFirewalls[i]
		tenant.Rules = slices.Clone(tenant.Rules)
	}
	return policy, tenant, state.NICPolicyGeneration
}

// CommitNICPolicies persists the complete compiled Panel policy after kernel
// readback. The caller applies local quotas separately; quota effects must not
// become part of this base snapshot.
func (store *Store) CommitNICPolicies(generation uint64, policies []domain.EffectiveNICPolicy) (string, error) {
	if generation == 0 {
		return "", fmt.Errorf("NIC policy generation is required")
	}
	policies = cloneNICPolicies(policies)
	slices.SortFunc(policies, func(left, right domain.EffectiveNICPolicy) int {
		return strings.Compare(string(left.NICID), string(right.NICID))
	})
	if err := validateNICPolicies(policies); err != nil {
		return "", err
	}
	digest, err := nodeproto.NICPolicySnapshotDigest(policies)
	if err != nil {
		return "", err
	}
	store.mu.Lock()
	defer store.mu.Unlock()
	if current := store.appliedHost; current != nil && generation <= current.NICPolicyGeneration {
		if generation == current.NICPolicyGeneration && digest == current.NICPolicyDigest {
			return digest, nil
		}
		return "", fmt.Errorf("NIC policy generation is stale")
	}
	state := store.nextAppliedHostState()
	// Keep newer per-NIC updates, including explicit clears. NICs absent from
	// this complete snapshot no longer belong to the Host.
	previous := state.TenantFirewalls
	state.TenantFirewalls = nil
	for _, policy := range policies {
		tenant := nicpolicy.TenantFirewall(policy)
		if i, ok := slices.BinarySearchFunc(previous, policy.NICID, compareTenant); ok && previous[i].Sequence > tenant.Sequence {
			tenant = previous[i]
		}
		if tenant.Sequence != 0 {
			if err := validateTenantFirewall(tenant); err != nil {
				return "", err
			}
			state.TenantFirewalls = append(state.TenantFirewalls, tenant)
		}
	}
	state.NICPolicyGeneration = generation
	state.NICPolicies = policies
	state.NICPolicyDigest = digest
	if err := store.commitAppliedHostState(state); err != nil {
		return "", err
	}
	return digest, nil
}

// CommitTenantFirewall records one verified NIC revision without advancing the Host snapshot.
func (store *Store) CommitTenantFirewall(tenant domain.TenantNICFirewall) error {
	if err := validateTenantFirewall(tenant); err != nil {
		return err
	}
	store.mu.Lock()
	defer store.mu.Unlock()
	state := store.nextAppliedHostState()
	state.TenantFirewalls = slices.Clone(state.TenantFirewalls)
	tenant.Rules = slices.Clone(tenant.Rules)
	index, found := slices.BinarySearchFunc(state.TenantFirewalls, tenant.NICID, compareTenant)
	if found {
		if tenant.Sequence < state.TenantFirewalls[index].Sequence {
			return fmt.Errorf("tenant firewall revision is stale")
		}
		state.TenantFirewalls[index] = tenant
	} else {
		state.TenantFirewalls = slices.Insert(state.TenantFirewalls, index, tenant)
	}
	return store.commitAppliedHostState(state)
}

func (store *Store) nextAppliedHostState() domain.AppliedHostState {
	state := domain.AppliedHostState{}
	if store.appliedHost != nil {
		// Published slices are immutable. Writers replace the slices they edit.
		state = *store.appliedHost
	} else {
		state.NICPolicyDigest, _ = nodeproto.NICPolicySnapshotDigest(nil)
	}
	state.Generation++
	state.CommittedAt = store.now().UTC()
	return state
}

func (store *Store) commitAppliedHostState(state domain.AppliedHostState) error {
	if state.Generation == 0 || state.CommittedAt.IsZero() {
		return fmt.Errorf("applied Host state header is invalid")
	}
	envelope := appliedHostEnvelope{SchemaVersion: schemaVersion, NICPolicySlot: store.nicPolicySlot}
	envelope.State.AppliedHostState = state
	if state.NICPolicyGeneration != 0 {
		// Sync the inactive slot first. Only the atomic manifest replacement
		// publishes the new base and tenant revisions together.
		if store.nicPolicySlot == 0 || state.NICPolicyDigest != store.appliedHost.NICPolicyDigest {
			envelope.NICPolicySlot = 1
			if store.nicPolicySlot == 1 {
				envelope.NICPolicySlot = 2
			}
			if err := store.writeEnvelope(store.nicPolicyPath(envelope.NICPolicySlot), state.NICPolicies); err != nil {
				return fmt.Errorf("persist NIC policy base: %w", err)
			}
		}
		envelope.State.NICPolicies = nil
	}
	if err := store.writeEnvelope(store.appliedHostPath(), envelope); err != nil {
		return fmt.Errorf("persist applied Host state: %w", err)
	}
	store.nicPolicySlot = envelope.NICPolicySlot
	store.appliedHost = &state
	return nil
}

func (store *Store) loadAppliedHostState() error {
	var envelope appliedHostEnvelope
	if err := readEnvelope(store.appliedHostPath(), &envelope); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return fmt.Errorf("read applied Host state: %w", err)
	}
	if envelope.SchemaVersion != schemaVersion {
		return fmt.Errorf("applied Host state schema is incompatible")
	}
	if slot := envelope.NICPolicySlot; slot != 0 {
		if slot > 2 || envelope.State.NICPolicyGeneration == 0 || envelope.State.NICPolicies != nil {
			return fmt.Errorf("applied Host NIC policy reference is invalid")
		}
		if err := readEnvelope(store.nicPolicyPath(slot), &envelope.State.NICPolicies); err != nil {
			return fmt.Errorf("read NIC policy base: %w", err)
		}
	}
	if err := validateAppliedHostState(envelope.State.AppliedHostState); err != nil {
		return fmt.Errorf("applied Host state is invalid: %w", err)
	}
	store.nicPolicySlot = envelope.NICPolicySlot
	store.appliedHost = &envelope.State.AppliedHostState
	return nil
}

func (store *Store) appliedHostPath() string { return filepath.Join(store.root, "applied-host.json") }

func (store *Store) nicPolicyPath(slot uint8) string {
	return filepath.Join(store.root, fmt.Sprintf("applied-nics-%d.json", slot))
}

func validateTenantFirewall(tenant domain.TenantNICFirewall) error {
	if tenant.NICID == "" || tenant.Sequence == 0 || len(tenant.Rules) > domain.MaximumTenantFirewallRules {
		return fmt.Errorf("applied tenant firewall identity is invalid")
	}
	return nil
}

// On disk every field is untrusted. In memory each writer validates only
// the revision it replaces and reuses the immutable remainder.
func validateAppliedHostState(state domain.AppliedHostState) error {
	if state.Generation == 0 || state.CommittedAt.IsZero() {
		return fmt.Errorf("applied Host state header is invalid")
	}
	if len(state.NICPolicies) != 0 && state.NICPolicyGeneration == 0 {
		return fmt.Errorf("applied NIC policy generation is missing")
	}
	if err := validateNICPolicies(state.NICPolicies); err != nil {
		return err
	}
	for index, tenant := range state.TenantFirewalls {
		if err := validateTenantFirewall(tenant); err != nil {
			return err
		}
		if index > 0 && state.TenantFirewalls[index-1].NICID >= tenant.NICID {
			return fmt.Errorf("applied tenant firewalls must be ordered by unique NIC ID")
		}
	}
	for _, policy := range state.NICPolicies {
		if bundled := nicpolicy.TenantFirewall(policy); bundled.Sequence != 0 {
			i, ok := slices.BinarySearchFunc(state.TenantFirewalls, policy.NICID, compareTenant)
			if !ok || state.TenantFirewalls[i].Sequence < bundled.Sequence {
				return fmt.Errorf("missing or stale tenant firewall revision for NIC %s", policy.NICID)
			}
		}
	}
	policyDigest, err := nodeproto.NICPolicySnapshotDigest(state.NICPolicies)
	if err != nil || policyDigest != state.NICPolicyDigest {
		return fmt.Errorf("applied NIC policy digest differs")
	}
	return nil
}

func validateNICPolicies(policies []domain.EffectiveNICPolicy) error {
	for index, policy := range policies {
		if policy.NICID == "" || policy.Generation == 0 || policy.Target == "" || policy.MAC == "" ||
			!policy.MeterIngress || !policy.MeterEgress ||
			!validDigest(policy.InputDigest) || !validDigest(policy.NFTablesDigest) ||
			!validDigest(policy.TCDigest) || index > 0 && policies[index-1].NICID >= policy.NICID {
			return fmt.Errorf("applied NIC policy is invalid")
		}
	}
	return nil
}

func cloneNICPolicies(policies []domain.EffectiveNICPolicy) []domain.EffectiveNICPolicy {
	result := slices.Clone(policies)
	for i := range result {
		result[i] = cloneNICPolicy(result[i])
	}
	return result
}

func cloneNICPolicy(policy domain.EffectiveNICPolicy) domain.EffectiveNICPolicy {
	if policy.VLANID != nil {
		policy.VLANID = new(*policy.VLANID)
	}
	policy.IPv4 = slices.Clone(policy.IPv4)
	policy.IPv6 = slices.Clone(policy.IPv6)
	policy.IPv6Delegations = slices.Clone(policy.IPv6Delegations)
	policy.Security.IPv4Prefixes = slices.Clone(policy.Security.IPv4Prefixes)
	policy.Security.IPv6Prefixes = slices.Clone(policy.Security.IPv6Prefixes)
	policy.Security.Deny = cloneDenyRules(policy.Security.Deny)
	policy.Deny = cloneDenyRules(policy.Deny)
	policy.Firewall = slices.Clone(policy.Firewall)
	for i, layer := range policy.Firewall {
		policy.Firewall[i].Rules = slices.Clone(layer.Rules)
	}
	return policy
}

func cloneDenyRules(rules []domain.NICDenyRule) []domain.NICDenyRule {
	result := slices.Clone(rules)
	for i, rule := range result {
		if rule.ExpiresAt != nil {
			result[i].ExpiresAt = new(*rule.ExpiresAt)
		}
	}
	return result
}

func cloneTenantFirewalls(tenants []domain.TenantNICFirewall) []domain.TenantNICFirewall {
	result := slices.Clone(tenants)
	for index := range result {
		result[index].Rules = slices.Clone(result[index].Rules)
	}
	return result
}
