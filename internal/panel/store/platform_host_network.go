package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/nodeproto"
)

// ErrHostInterfaceInUse identifies a conflicting Network binding or NIC placement.
var ErrHostInterfaceInUse = fmt.Errorf("%w: Host interface is in use", ErrConflict)

func (tx *PlatformTx) requireSafeHostInterfaceChange(ctx context.Context, hostID domain.HostID, before []domain.InterfaceConfiguration, edit domain.InterfaceChange) error {
	disabling := edit.Spec == nil
	disablingVLAN := false
	if edit.Spec != nil && edit.Spec.Kind == "bridge" {
		if index := slices.IndexFunc(before, func(spec domain.InterfaceConfiguration) bool { return spec.Name == edit.Name }); index >= 0 {
			disabling = before[index].Autostart && !edit.Spec.Autostart
			disablingVLAN = before[index].VLANAware && !edit.Spec.VLANAware
		}
	}
	if !disabling && !disablingVLAN {
		return nil
	}
	var dependency string
	if err := tx.rw.QueryRowContext(ctx, `SELECT CASE
		WHEN EXISTS (
			SELECT 1 FROM network_host_bindings binding JOIN networks network ON network.id = binding.network_id
			WHERE binding.host_id = ? AND binding.bridge_name = ?
			  AND (? OR network.topology = 'vlan_trunk' OR network.vlan_id IS NOT NULL)
		)
			THEN 'a platform Network binding'
		WHEN EXISTS (
			SELECT 1 FROM nic_placements placement
			JOIN networks network ON network.id = placement.network_id
			WHERE placement.host_id = ? AND placement.bridge_name = ? AND placement.state <> 'released'
			  AND (? OR network.topology = 'vlan_trunk' OR placement.vlan_id IS NOT NULL)
		)
			THEN 'a Server NIC placement'
		ELSE '' END`, hostID, edit.Name, disabling, hostID, edit.Name, disabling).Scan(&dependency); err != nil {
		return err
	}
	if dependency != "" {
		return fmt.Errorf("%w: %s is used by %s", ErrHostInterfaceInUse, edit.Name, dependency)
	}
	return nil
}

// PrepareHostNetworkDispatch derives the complete typed request from locked
// Manager facts and the current Host installation.
func (s *Platform) PrepareHostNetworkDispatch(ctx context.Context,
	operationID domain.OperationID) (OperationDispatch, error) {
	var dispatch OperationDispatch
	err := s.Write(ctx, func(tx *PlatformTx) error {
		var err error
		dispatch, err = tx.prepareHostNetworkDispatch(ctx, operationID)
		return err
	})
	return dispatch, err
}

func (tx *PlatformTx) prepareHostNetworkDispatch(ctx context.Context,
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
	var intent domain.HostNetworkChangeIntent
	if operation.Type != domain.OperationTypeHostNetworkApply || operation.State != domain.OperationStateQueued ||
		json.Unmarshal(operation.Input, &intent) != nil || intent.ComponentID == "" || intent.HostID <= 0 ||
		operation.BindingGeneration != intent.ExpectedRevision+1 {
		return OperationDispatch{}, fmt.Errorf("%w: queued Host network Operation is required", ErrConflict)
	}
	host, err := tx.GetHost(ctx, intent.HostID)
	if err != nil {
		return OperationDispatch{}, err
	}
	providerValue, err := tx.GetProvider(ctx, host.ProviderID)
	if err != nil {
		return OperationDispatch{}, err
	}
	if (host.Profile != domain.NodeProfilePVE && host.Profile != domain.NodeProfileNativeQEMU) ||
		host.Profile.ProviderKind() != providerValue.Kind || host.Lifecycle != domain.HostLifecycleEnrolled || host.Maintenance ||
		host.InstallationID == "" ||
		providerValue.State != domain.ProviderStateActive ||
		!host.Capabilities.Has(domain.CapabilityNetworkWrite) ||
		!providerValue.Capabilities.Has(domain.CapabilityNetworkWrite) {
		return OperationDispatch{}, fmt.Errorf("%w: Host network is not writable", ErrConflict)
	}
	request := nodeproto.HostNetworkApplyRequest{
		Operation:   nodeproto.OperationMeta{OperationID: operation.ID, BindingGeneration: operation.BindingGeneration},
		ComponentID: intent.ComponentID, HostID: intent.HostID, InstallationID: host.InstallationID,
		ExpectedRevision: intent.ExpectedRevision, Configuration: intent.Configuration,
	}
	digest, err := nodeproto.HostNetworkApplyInputDigest(request)
	if err != nil {
		return OperationDispatch{}, err
	}
	request.Operation.InputDigest = digest
	payload, err := json.Marshal(request)
	if err != nil {
		return OperationDispatch{}, err
	}
	_, err = tx.rw.ExecContext(ctx, `INSERT INTO operation_dispatches (
		operation_id, host_id, installation_id, protocol, method, payload_json,
		input_digest, state, created_at
	) VALUES (?, ?, ?, ?, ?, ?, ?, 'prepared', ?)`, operation.ID, host.ID,
		host.InstallationID, nodeproto.ProtocolBusinessV1, nodeproto.MethodHostNetworkApply,
		string(payload), digest, databaseTime(tx.now))
	if err != nil {
		return OperationDispatch{}, dbError(err)
	}
	return getOperationDispatch(ctx, tx.rw, operation.ID)
}

// CompleteHostNetworkApply publishes only the exact Provider-verified revision.
func (s *Platform) CompleteHostNetworkApply(ctx context.Context,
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
		request, requestErr := nodeproto.DecodePayload[nodeproto.HostNetworkApplyRequest](current.Payload, 1<<20)
		result, resultErr := nodeproto.DecodePayload[nodeproto.HostNetworkApplyResult](current.NodeResult, 1<<20)
		if operation.Type != domain.OperationTypeHostNetworkApply || current.Method != nodeproto.MethodHostNetworkApply ||
			current.State != OperationDispatchAcknowledged || current.NodeState != domain.OperationStateSucceeded ||
			requestErr != nil || resultErr != nil || !result.Matches(request) {
			return fmt.Errorf("%w: Host network Operation is not ready to complete", ErrConflict)
		}
		if err := tx.RecordNetworkConfiguration(ctx, request.HostID, result.Configuration, tx.now); err != nil {
			return err
		}
		changedInterfaces := make([]string, 0, len(request.Configuration.Changes))
		for _, edit := range request.Configuration.Changes {
			changedInterfaces = append(changedInterfaces, edit.Name)
		}
		if _, err := tx.rw.ExecContext(ctx, `WITH changed_pve AS (
			DELETE FROM pve_network_inventory WHERE host_id = ? AND interface_name IN ?
		), changed_native AS (
			DELETE FROM native_network_inventory WHERE host_id = ? AND bridge_name IN ?
		), refresh_pve AS (
			UPDATE pve_host_facts SET network_observed_at = NULL WHERE host_id = ?
		) UPDATE native_host_facts SET network_observed_at = NULL WHERE host_id = ?`,
			request.HostID, changedInterfaces, request.HostID, changedInterfaces, request.HostID, request.HostID); err != nil {
			return dbError(err)
		}
		changed, err := tx.rw.ExecContext(ctx, `UPDATE host_network_configurations SET draft_json = NULL,
			revision = revision + 1, operation_id = NULL WHERE host_id = ? AND revision = ? AND operation_id = ?`,
			request.HostID, request.ExpectedRevision, operation.ID)
		if err != nil {
			return err
		}
		if err := requireChanged(changed); err != nil {
			return err
		}
		operation, err = tx.FinishOperation(ctx, operation.ID, operation.State, OperationFinish{
			State: domain.OperationStateSucceeded, Phase: "provider_succeeded",
		})
		return err
	})
	return operation, err
}
