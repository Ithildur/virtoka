package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/nodeproto"
)

// PrepareNICPolicyDispatch assembles the latest complete Host policy at the
// delivery boundary. Multiple emergency transitions may queue; the monotonic
// generation makes any late older delivery harmless.
func (s *Platform) PrepareNICPolicyDispatch(ctx context.Context,
	operationID domain.OperationID) (OperationDispatch, error) {
	var dispatch OperationDispatch
	err := s.Write(ctx, func(tx *PlatformTx) error {
		var err error
		dispatch, err = tx.prepareNICPolicyDispatch(ctx, operationID)
		return err
	})
	return dispatch, err
}

func (tx *PlatformTx) prepareNICPolicyDispatch(ctx context.Context,
	operationID domain.OperationID) (OperationDispatch, error) {
	if existing, err := getOperationDispatch(ctx, tx.rw, operationID); err == nil {
		return existing, nil
	} else if !errors.Is(err, ErrNotFound) {
		return OperationDispatch{}, err
	}
	operation, err := tx.GetOperation(ctx, operationID)
	if err != nil {
		return OperationDispatch{}, err
	}
	var intent domain.NICPolicyRolloutIntent
	if operation.Type != domain.OperationTypeHostNICPolicyApply || operation.State != domain.OperationStateQueued ||
		json.Unmarshal(operation.Input, &intent) != nil || !validNICPolicyRolloutIntent(intent) {
		return OperationDispatch{}, fmt.Errorf("%w: queued Host NIC-policy Operation is required", ErrConflict)
	}
	host, err := tx.GetHost(ctx, intent.HostID)
	if err != nil {
		return OperationDispatch{}, err
	}
	providerValue, err := tx.GetProvider(ctx, host.ProviderID)
	if err != nil {
		return OperationDispatch{}, err
	}
	// PVE emergency drops use the Node bridge table independently of Datacenter firewall.
	pveEmergency := host.Profile == domain.NodeProfilePVE && intent.Cause == nicPolicyCauseEmergency
	if (host.Profile != domain.NodeProfileNativeQEMU && host.Profile != domain.NodeProfilePVE) || host.Lifecycle != domain.HostLifecycleEnrolled ||
		host.Maintenance || host.InstallationID == "" ||
		(host.Profile == domain.NodeProfilePVE) != (providerValue.Kind == domain.ProviderKindPVE) ||
		providerValue.State != domain.ProviderStateActive ||
		!pveEmergency && (!host.Capabilities.Has(domain.CapabilityNetworkWrite) ||
			!providerValue.Capabilities.Has(domain.CapabilityNetworkWrite)) {
		return OperationDispatch{}, fmt.Errorf("%w: Host NIC policy is not writable", ErrConflict)
	}
	var emergency *nodeproto.EmergencyPolicy
	var generation uint64
	var policies []domain.NICPolicyInput
	var tenant *domain.TenantNICFirewall
	var tenantTarget *nodeproto.ServerTarget
	var bindingGeneration uint64
	if nicID := intent.TenantNICID; nicID != "" {
		serverID, err := singleServerResource(operation.Resources)
		if err != nil {
			return OperationDispatch{}, err
		}
		binding, err := tx.CurrentBinding(ctx, serverID)
		if err != nil {
			return OperationDispatch{}, err
		}
		if binding.Native == nil || binding.HostID != host.ID || host.Profile != domain.NodeProfileNativeQEMU {
			return OperationDispatch{}, fmt.Errorf("%w: tenant firewall binding changed", ErrConflict)
		}
		current, err := tenantNICFirewall(ctx, tx.rw, tx.now, serverID, nicID, "")
		if err != nil {
			return OperationDispatch{}, err
		}
		tenant = &domain.TenantNICFirewall{NICID: nicID, Sequence: current.Sequence}
		if *current.Enabled && len(current.Rules) != 0 {
			tenant.Rules = current.Rules
		}
		tenantTarget = &nodeproto.ServerTarget{ServerID: serverID, IncarnationID: binding.IncarnationID, Native: binding.Native}
		generation, bindingGeneration = tenant.Sequence, binding.Generation
	} else if intent.Cause == nicPolicyCauseEmergency {
		emergency, err = tx.emergencyPolicy(ctx, host)
		if err == nil {
			generation, err = tx.issueNICPolicyGenerations(ctx, host.ID, 1)
		}
	} else if host.Profile == domain.NodeProfilePVE {
		return OperationDispatch{}, fmt.Errorf("%w: PVE only supports emergency Host rules", ErrConflict)
	} else {
		generation, policies, err = tx.nativeNICPolicySnapshot(ctx, host.ID, "", "")
	}
	if err != nil {
		return OperationDispatch{}, err
	}
	if tenant == nil {
		bindingGeneration = generation
	}
	request := nodeproto.NICPolicyApplyRequest{
		Tenant: tenant, TenantTarget: tenantTarget,
		Emergency:    emergency,
		OperatorOnly: emergency == nil && tenant == nil,
		Operation:    nodeproto.OperationMeta{OperationID: operation.ID, BindingGeneration: bindingGeneration},
		NICPolicySnapshot: nodeproto.NICPolicySnapshot{
			HostID: host.ID, InstallationID: host.InstallationID, Generation: generation,
			Revision: policyRevision("nic-policy-rollout", intent.Cause, intent.CauseID,
				intent.Transition, generation),
			Policies: policies,
		},
	}
	digest, err := nodeproto.NICPolicyApplyInputDigest(request)
	if err != nil {
		return OperationDispatch{}, err
	}
	request.Operation.InputDigest = digest
	payload, err := json.Marshal(request)
	if err != nil || len(payload) > nodeproto.MaximumNICPolicyPayload {
		return OperationDispatch{}, fmt.Errorf("encode Host NIC-policy dispatch")
	}
	if _, err := tx.rw.ExecContext(ctx, `INSERT INTO operation_dispatches (
		operation_id, host_id, installation_id, protocol, method, payload_json,
		input_digest, state, created_at
	) VALUES (?, ?, ?, ?, ?, ?, ?, 'prepared', ?)`, operation.ID, host.ID,
		host.InstallationID, nodeproto.ProtocolBusinessV1, nodeproto.MethodNICPolicyApply,
		string(payload), digest, databaseTime(tx.now)); err != nil {
		return OperationDispatch{}, dbError(err)
	}
	return getOperationDispatch(ctx, tx.rw, operation.ID)
}

// CompleteNICPolicyApply closes the Manager Operation only after Node readback
// and durable AppliedHostState commit have both succeeded.
func (s *Platform) CompleteNICPolicyApply(ctx context.Context,
	dispatch OperationDispatch) (domain.Operation, error) {
	var operation domain.Operation
	err := s.Write(ctx, func(tx *PlatformTx) error {
		current, err := getOperationDispatch(ctx, tx.rw, dispatch.OperationID)
		if err != nil {
			return err
		}
		operation, err = tx.GetOperation(ctx, dispatch.OperationID)
		if err != nil {
			return err
		}
		request, requestErr := nodeproto.DecodePayload[nodeproto.NICPolicyApplyRequest](current.Payload, nodeproto.MaximumNICPolicyPayload)
		result, resultErr := nodeproto.DecodePayload[nodeproto.NICPolicyApplyResult](current.NodeResult, 64<<10)
		if operation.Type != domain.OperationTypeHostNICPolicyApply || current.Method != nodeproto.MethodNICPolicyApply ||
			current.State != OperationDispatchAcknowledged || current.NodeState != domain.OperationStateSucceeded ||
			requestErr != nil || request.Validate() != nil || resultErr != nil || !result.Matches(request) {
			return fmt.Errorf("%w: Host NIC-policy Operation is not ready to complete", ErrConflict)
		}
		// The migration pins the last pre-upgrade generation. Only a newer
		// confirmed full snapshot can prove that historical grants were revoked.
		if request.Tenant != nil {
			updated, err := tx.rw.ExecContext(ctx, `UPDATE tenant_nic_firewall
				SET applied_sequence = GREATEST(applied_sequence, ?) WHERE nic_id = ? AND sequence >= ?`,
				request.Tenant.Sequence, request.Tenant.NICID, request.Tenant.Sequence)
			if err != nil {
				return err
			}
			if err := requireChanged(updated); err != nil {
				return err
			}
		}
		operation, err = tx.FinishOperation(ctx, operation.ID, operation.State, OperationFinish{
			State: domain.OperationStateSucceeded, Phase: "kernel_succeeded",
			ProviderTaskRef: current.ProviderTaskRef,
		})
		return err
	})
	return operation, err
}
