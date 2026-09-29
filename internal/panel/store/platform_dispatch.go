package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"strconv"
	"strings"
	"time"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/nodeproto"
)

// OperationDispatchState describes transport acknowledgement separately from
// the Node journal's Operation state.
type OperationDispatchState string

const (
	OperationDispatchPrepared     OperationDispatchState = "prepared"
	OperationDispatchSending      OperationDispatchState = "sending"
	OperationDispatchAcknowledged OperationDispatchState = "acknowledged"
	OperationDispatchRejected     OperationDispatchState = "rejected"
	OperationDispatchUncertain    OperationDispatchState = "uncertain"
	OperationDispatchAbsent       OperationDispatchState = "absent"
)

// OperationDispatch is the immutable Node request plus its monotonic delivery
// and Node-journal observations.
type OperationDispatch struct {
	OperationID     domain.OperationID     `json:"operation_id"`
	HostID          domain.HostID          `json:"host_id"`
	InstallationID  string                 `json:"installation_id"`
	Protocol        nodeproto.Protocol     `json:"protocol"`
	Method          nodeproto.Method       `json:"method"`
	Payload         json.RawMessage        `json:"payload"`
	InputDigest     string                 `json:"input_digest"`
	State           OperationDispatchState `json:"state"`
	AttemptCount    uint32                 `json:"attempt_count"`
	NodeState       domain.OperationState  `json:"node_state,omitempty"`
	ProviderTaskRef string                 `json:"provider_task_ref,omitempty"`
	ErrorCode       string                 `json:"error_code,omitempty"`
	NodeResult      json.RawMessage        `json:"node_result,omitempty"`
	CreatedAt       time.Time              `json:"created_at"`
	LastAttemptAt   *time.Time             `json:"last_attempt_at,omitempty"`
	AcknowledgedAt  *time.Time             `json:"acknowledged_at,omitempty"`
}

// GetOperationDispatch reads the exact Node request selected for an Operation.
func (s *Platform) GetOperationDispatch(ctx context.Context, operationID domain.OperationID) (OperationDispatch, error) {
	return getOperationDispatch(ctx, s.db, operationID)
}

// PrepareProvisionDispatch pins the Node request to the reserved Binding intent.
func (s *Platform) PrepareProvisionDispatch(ctx context.Context, operationID domain.OperationID) (OperationDispatch, error) {
	var dispatch OperationDispatch
	err := s.Write(ctx, func(tx *PlatformTx) error {
		var err error
		dispatch, err = tx.prepareProvisionDispatch(ctx, operationID)
		return err
	})
	return dispatch, err
}

func (tx *PlatformTx) prepareProvisionDispatch(ctx context.Context, operationID domain.OperationID) (OperationDispatch, error) {
	if operationID == "" {
		return OperationDispatch{}, fmt.Errorf("%w: Operation ID is required", ErrInvalid)
	}
	operation, err := tx.GetOperation(ctx, operationID)
	if err != nil {
		return OperationDispatch{}, err
	}
	if operation.Type != domain.OperationTypeServerProvision || operation.State != domain.OperationStateQueued {
		return OperationDispatch{}, fmt.Errorf("%w: queued provision Operation is required", ErrConflict)
	}
	intent, err := tx.getBindingIntent(ctx, operationID)
	if err != nil {
		return OperationDispatch{}, err
	}
	kind := intent.BackendKind.ProviderKind()
	if intent.State != domain.BindingIntentReserved || kind == "" {
		return OperationDispatch{}, fmt.Errorf("%w: reserved provision Binding intent is required", ErrConflict)
	}
	if dispatch, err := getOperationDispatch(ctx, tx.rw, operationID); err == nil {
		return dispatch, nil
	} else if !errors.Is(err, ErrNotFound) {
		return OperationDispatch{}, err
	}
	host, err := tx.GetHost(ctx, intent.HostID)
	if err != nil {
		return OperationDispatch{}, err
	}
	provider, err := tx.GetProvider(ctx, intent.ProviderID)
	if err != nil {
		return OperationDispatch{}, err
	}
	if host.ProviderID != intent.ProviderID || host.Profile.ProviderKind() != kind ||
		host.Lifecycle != domain.HostLifecycleEnrolled || host.Maintenance || host.InstallationID == "" ||
		provider.Kind != kind || provider.State != domain.ProviderStateActive ||
		!host.Capabilities.Has(domain.CapabilityServerProvision) ||
		!provider.Capabilities.Has(domain.CapabilityServerProvision) {
		return OperationDispatch{}, fmt.Errorf("%w: target Host cannot provision Servers", ErrConflict)
	}
	profile, err := tx.operationDelivery(ctx, operation, kind, intent.BackendKind)
	if err != nil {
		return OperationDispatch{}, err
	}
	timezone, err := operationTimezone(operation)
	if err != nil {
		return OperationDispatch{}, err
	}
	payload, digest, err := tx.provisionDispatchPayload(ctx, operation, intent, profile, timezone)
	if err != nil {
		return OperationDispatch{}, err
	}
	_, err = tx.rw.ExecContext(ctx, `INSERT INTO operation_dispatches (
		operation_id, host_id, installation_id, protocol, method, payload_json,
		input_digest, state, created_at
	) VALUES (?, ?, ?, ?, ?, ?, ?, 'prepared', ?)`, operation.ID, intent.HostID,
		host.InstallationID, nodeproto.ProtocolBusinessV1, nodeproto.MethodServerProvision,
		string(payload), digest, databaseTime(tx.now))
	if err != nil {
		return OperationDispatch{}, dbError(err)
	}
	return getOperationDispatch(ctx, tx.rw, operation.ID)
}

func (tx *PlatformTx) provisionDispatchPayload(ctx context.Context, operation domain.Operation, intent domain.BindingIntent,
	profile domain.ProvisioningProfileSpec, timezone string) ([]byte, string, error) {
	if intent.BackendKind == domain.ServerKindNativeQEMU {
		request, err := tx.buildNativeProvisionRequest(ctx, operation, intent, profile)
		if err != nil {
			return nil, "", err
		}
		request.Timezone = timezone
		return buildDispatchPayload(&request, &request.Operation, nodeproto.NativeProvisionInputDigest)
	}
	request, err := tx.buildPVEProvisionRequest(ctx, operation, intent, profile)
	if err != nil {
		return nil, "", err
	}
	request.Timezone = timezone
	return buildDispatchPayload(&request, &request.Operation, nodeproto.PVEProvisionInputDigest)
}

// PrepareLifecycleDispatch fixes one current Binding into a typed Node request.
// Placement or generation changes after this point are conflicts, never an
// invitation to retarget an already-authorized Operation.
func (s *Platform) PrepareLifecycleDispatch(ctx context.Context, operationID domain.OperationID) (OperationDispatch, error) {
	var dispatch OperationDispatch
	err := s.Write(ctx, func(tx *PlatformTx) error {
		var err error
		dispatch, err = tx.prepareLifecycleDispatch(ctx, operationID)
		return err
	})
	return dispatch, err
}

func (tx *PlatformTx) prepareLifecycleDispatch(ctx context.Context, operationID domain.OperationID) (OperationDispatch, error) {
	if dispatch, err := getOperationDispatch(ctx, tx.rw, operationID); err == nil {
		return dispatch, nil
	} else if !errors.Is(err, ErrNotFound) {
		return OperationDispatch{}, err
	}
	operation, err := tx.GetOperation(ctx, operationID)
	if err != nil {
		return OperationDispatch{}, err
	}
	method, capability, err := lifecycleDispatchMethod(operation.Type)
	if err != nil {
		return OperationDispatch{}, err
	}
	if operation.State != domain.OperationStateQueued {
		return OperationDispatch{}, fmt.Errorf("%w: queued lifecycle Operation is required", ErrConflict)
	}
	serverID, err := singleServerResource(operation.Resources)
	if err != nil {
		return OperationDispatch{}, err
	}
	binding, err := tx.CurrentBinding(ctx, serverID)
	if err != nil {
		return OperationDispatch{}, err
	}
	if binding.Generation != operation.BindingGeneration {
		return OperationDispatch{}, fmt.Errorf("%w: Operation Binding generation changed", ErrConflict)
	}
	host, err := tx.GetHost(ctx, binding.HostID)
	if err != nil {
		return OperationDispatch{}, err
	}
	provider, err := tx.GetProvider(ctx, binding.ProviderID)
	if err != nil {
		return OperationDispatch{}, err
	}
	if host.ProviderID != binding.ProviderID || host.Lifecycle != domain.HostLifecycleEnrolled ||
		host.Maintenance || host.InstallationID == "" || provider.State != domain.ProviderStateActive ||
		!host.Capabilities.Has(capability) || !provider.Capabilities.Has(capability) {
		return OperationDispatch{}, fmt.Errorf("%w: current Provider or Host cannot execute lifecycle action", ErrConflict)
	}
	target := nodeproto.ServerTarget{
		ServerID: serverID, IncarnationID: binding.IncarnationID,
		PVE: binding.PVE, Native: binding.Native,
	}
	request := nodeproto.LifecycleRequest{
		Operation: nodeproto.OperationMeta{OperationID: operation.ID, BindingGeneration: binding.Generation},
		Target:    target,
	}
	if method == nodeproto.MethodServerShutdown || method == nodeproto.MethodServerSuspend {
		var intent domain.LifecycleStopPolicy
		if err := json.Unmarshal(operation.Input, &intent); err != nil {
			return OperationDispatch{}, fmt.Errorf("decode lifecycle stop policy: %w", err)
		}
		request.ForceStop = intent.ForceStop
	}
	if binding.Native != nil && method == nodeproto.MethodServerDestroy {
		request.NativeDestroyVolumes, err = tx.nativeManagedVolumes(ctx, binding.ServerID, binding.Generation, true)
		if err != nil {
			return OperationDispatch{}, err
		}
	}
	if binding.Native != nil && (method == nodeproto.MethodServerStart || method == nodeproto.MethodServerReboot) {
		if !host.Capabilities.Has(domain.CapabilityNetworkWrite) ||
			!provider.Capabilities.Has(domain.CapabilityNetworkWrite) {
			return OperationDispatch{}, fmt.Errorf("%w: Native Host cannot apply canonical NIC policy", ErrConflict)
		}
		generation, policies, err := tx.nativeNICPolicySnapshot(ctx, binding.HostID, "", binding.ServerID)
		if err != nil {
			return OperationDispatch{}, fmt.Errorf("assemble Native lifecycle NIC policy: %w", err)
		}
		if len(policies) == 0 {
			return OperationDispatch{}, fmt.Errorf("%w: Native Host has no active canonical NIC", ErrConflict)
		}
		request.NativePolicy = &nodeproto.NICPolicySnapshot{
			HostID: binding.HostID, InstallationID: host.InstallationID,
			Generation: generation, Revision: "lifecycle_" + string(operation.ID), Policies: policies,
		}
	}
	digest, err := nodeproto.LifecycleInputDigest(method, request)
	if err != nil {
		return OperationDispatch{}, fmt.Errorf("build lifecycle input digest: %w", err)
	}
	request.Operation.InputDigest = digest
	payload, err := json.Marshal(request)
	if err != nil {
		return OperationDispatch{}, err
	}
	if len(payload) > 8<<20 {
		return OperationDispatch{}, fmt.Errorf("encode lifecycle dispatch: payload exceeds protocol limit")
	}
	_, err = tx.rw.ExecContext(ctx, `INSERT INTO operation_dispatches (
		operation_id, host_id, installation_id, protocol, method, payload_json,
		input_digest, state, created_at
	) VALUES (?, ?, ?, ?, ?, ?, ?, 'prepared', ?)`, operation.ID, binding.HostID,
		host.InstallationID, nodeproto.ProtocolBusinessV1, method, string(payload), digest, databaseTime(tx.now))
	if err != nil {
		return OperationDispatch{}, dbError(err)
	}
	return getOperationDispatch(ctx, tx.rw, operation.ID)
}

func (tx *PlatformTx) nativeManagedVolumes(ctx context.Context, serverID domain.ServerID,
	generation uint64, includeDetached bool) ([]nodeproto.NativeManagedVolumeTarget, error) {
	rows, err := tx.rw.QueryContext(ctx, `SELECT volume.id, volume.ownership_marker, volume.role, volume.device_index,
		volume.object_path, volume.format, location.id, location.root_path, location.mount_identity,
		EXISTS (SELECT 1 FROM native_import_volumes imported WHERE imported.volume_id = volume.id)
		FROM volumes volume JOIN storage_locations location ON location.id = volume.storage_location_id
		WHERE volume.server_id = ? AND volume.binding_generation = ?
		  AND (volume.lifecycle = 'active' OR (? AND volume.lifecycle = 'detached'))
		ORDER BY CASE volume.role WHEN 'system' THEN 0 WHEN 'data' THEN 1 ELSE 2 END,
		  volume.device_index, volume.id`, serverID, generation, includeDetached)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var volumes []nodeproto.NativeManagedVolumeTarget
	for rows.Next() {
		var volume nodeproto.NativeManagedVolumeTarget
		var imported bool
		if err := rows.Scan(&volume.VolumeID, &volume.OwnershipToken, &volume.Role, &volume.DeviceIndex,
			&volume.ObjectPath, &volume.Format, &volume.Location.LocationID,
			&volume.Location.RootPath, &volume.Location.MountIdentity, &imported); err != nil {
			return nil, err
		}
		if !imported && volume.Validate() != nil {
			return nil, fmt.Errorf("%w: stored Native Volume target is invalid", ErrConflict)
		}
		volumes = append(volumes, volume)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	if nodeproto.ValidateNativeManagedVolumes(volumes) != nil {
		return nil, fmt.Errorf("%w: complete Native Volume set is unavailable", ErrConflict)
	}
	return volumes, nil
}

// PrepareConfigureDispatch fixes one confirmed change plan into an exact
// Binding and typed Provider request. It never accepts a raw backend field.
func (s *Platform) PrepareConfigureDispatch(ctx context.Context, operationID domain.OperationID) (OperationDispatch, error) {
	var dispatch OperationDispatch
	err := s.Write(ctx, func(tx *PlatformTx) error {
		var err error
		dispatch, err = tx.prepareConfigureDispatch(ctx, operationID)
		return err
	})
	return dispatch, err
}

func (tx *PlatformTx) prepareConfigureDispatch(ctx context.Context, operationID domain.OperationID) (OperationDispatch, error) {
	if dispatch, err := getOperationDispatch(ctx, tx.rw, operationID); err == nil {
		return dispatch, nil
	} else if !errors.Is(err, ErrNotFound) {
		return OperationDispatch{}, err
	}
	operation, err := tx.GetOperation(ctx, operationID)
	if err != nil {
		return OperationDispatch{}, err
	}
	if operation.Type != domain.OperationTypeServerConfigure || operation.State != domain.OperationStateQueued {
		return OperationDispatch{}, fmt.Errorf("%w: queued configure Operation is required", ErrConflict)
	}
	serverID, err := singleServerResource(operation.Resources)
	if err != nil {
		return OperationDispatch{}, err
	}
	binding, err := tx.CurrentBinding(ctx, serverID)
	if err != nil {
		return OperationDispatch{}, err
	}
	if binding.Generation != operation.BindingGeneration || (binding.PVE == nil) == (binding.Native == nil) {
		return OperationDispatch{}, fmt.Errorf("%w: Binding changed after configuration confirmation", ErrConflict)
	}
	host, err := tx.GetHost(ctx, binding.HostID)
	if err != nil {
		return OperationDispatch{}, err
	}
	provider, err := tx.GetProvider(ctx, binding.ProviderID)
	if err != nil {
		return OperationDispatch{}, err
	}
	if host.ProviderID != binding.ProviderID || host.Profile.ProviderKind() != provider.Kind ||
		host.Lifecycle != domain.HostLifecycleEnrolled || host.Maintenance || host.InstallationID == "" ||
		provider.State != domain.ProviderStateActive || !host.Capabilities.Has(domain.CapabilityServerConfigure) ||
		!provider.Capabilities.Has(domain.CapabilityServerConfigure) {
		return OperationDispatch{}, fmt.Errorf("%w: current Provider or Host cannot configure this Server", ErrConflict)
	}
	change, err := nodeproto.DecodePayload[domain.ServerConfigurationChange](operation.Input, 1<<20)
	if err != nil || change.Desired.Validate() != nil || change.Desired.Kind().ProviderKind() != provider.Kind ||
		change.Desired.Kind() != bindingKind(binding) {
		return OperationDispatch{}, fmt.Errorf("%w: stored configuration change is invalid", ErrInvalid)
	}
	if rollout, ok, err := readNativeConfigRollout(ctx, tx.rw, operation.ID); err != nil {
		return OperationDispatch{}, err
	} else if ok {
		state, stateErr := tx.nativeConfigState(ctx, serverID)
		if stateErr != nil {
			return OperationDispatch{}, stateErr
		}
		if state.Pending == nil || state.Pending.ID != rollout.Pending ||
			state.Pending.HostDefault != rollout.HostDefault ||
			state.PendingBaseRevision != state.Committed.ID ||
			state.PendingBaseProvider != state.CommittedProviderRev {
			return OperationDispatch{}, fmt.Errorf("%w: Native configuration rollout changed", ErrConflict)
		}
	}
	target := nodeproto.ServerTarget{
		ServerID: serverID, IncarnationID: binding.IncarnationID, PVE: binding.PVE, Native: binding.Native,
	}
	meta := nodeproto.OperationMeta{OperationID: operation.ID, BindingGeneration: binding.Generation}
	payload, digest, err := tx.configurationDispatchPayload(ctx, target, meta, change)
	if err != nil {
		return OperationDispatch{}, err
	}
	_, err = tx.rw.ExecContext(ctx, `INSERT INTO operation_dispatches (
		operation_id, host_id, installation_id, protocol, method, payload_json,
		input_digest, state, created_at
	) VALUES (?, ?, ?, ?, ?, ?, ?, 'prepared', ?)`, operation.ID, binding.HostID,
		host.InstallationID, nodeproto.ProtocolBusinessV1, nodeproto.MethodServerConfigure,
		string(payload), digest, databaseTime(tx.now))
	if err != nil {
		return OperationDispatch{}, dbError(err)
	}
	return getOperationDispatch(ctx, tx.rw, operation.ID)
}

func (tx *PlatformTx) configurationDispatchPayload(ctx context.Context,
	target nodeproto.ServerTarget, meta nodeproto.OperationMeta,
	change domain.ServerConfigurationChange) ([]byte, string, error) {
	if target.Native != nil {
		state, currentErr := tx.nativeConfigState(ctx, target.ServerID)
		if currentErr != nil {
			return nil, "", currentErr
		}
		current := state.Committed
		if current.BindingGeneration != meta.BindingGeneration ||
			current.Digest != change.CurrentRevision || state.CommittedProviderRev != change.CurrentProviderRevision ||
			change.Desired.Native == nil {
			return nil, "", fmt.Errorf("%w: confirmed Native configuration no longer matches current revision", ErrConflict)
		}
		planDigest, planErr := nodeproto.NativeConfigurationPlanDigest(target,
			change.CurrentRevision, change.CurrentProviderRevision, current.Config, *change.Desired.Native)
		if planErr != nil || planDigest != change.PlanDigest {
			return nil, "", fmt.Errorf("%w: confirmed Native configuration plan does not match current Binding", ErrConflict)
		}
		request := nodeproto.NativeConfigureRequest{Operation: meta, Target: target,
			ExpectedConfigDigest:   change.CurrentRevision,
			ExpectedProviderDigest: change.CurrentProviderRevision,
			PlanDigest:             change.PlanDigest, Current: current.Config, Desired: *change.Desired.Native}
		payload, digest, err := buildDispatchPayload(&request, &request.Operation, nodeproto.NativeConfigureInputDigest)
		if err != nil {
			return nil, "", fmt.Errorf("encode Native configure dispatch: %w", err)
		}
		return payload, digest, nil
	}
	if change.Desired.PVE == nil || change.CurrentRevision != change.CurrentProviderRevision {
		return nil, "", fmt.Errorf("%w: confirmed PVE configuration body is invalid", ErrConflict)
	}
	planDigest, planErr := nodeproto.PVEConfigurationPlanDigest(target, change.CurrentRevision, *change.Desired.PVE)
	if planErr != nil || planDigest != change.PlanDigest {
		return nil, "", fmt.Errorf("%w: confirmed PVE configuration plan does not match current Binding", ErrConflict)
	}
	request := nodeproto.PVEConfigureRequest{Operation: meta, Target: target,
		ExpectedDigest: change.CurrentRevision, PlanDigest: change.PlanDigest, Desired: *change.Desired.PVE}
	payload, digest, err := buildDispatchPayload(&request, &request.Operation, nodeproto.PVEConfigureInputDigest)
	if err != nil {
		return nil, "", fmt.Errorf("encode PVE configure dispatch: %w", err)
	}
	return payload, digest, nil
}

func lifecycleDispatchMethod(operation domain.OperationType) (nodeproto.Method, domain.Capability, error) {
	switch operation {
	case domain.OperationTypeServerStart:
		return nodeproto.MethodServerStart, domain.CapabilityServerStart, nil
	case domain.OperationTypeServerSuspend:
		return nodeproto.MethodServerSuspend, domain.CapabilityServerSuspend, nil
	case domain.OperationTypeServerUnsuspend:
		return nodeproto.MethodServerUnsuspend, domain.CapabilityServerUnsuspend, nil
	case domain.OperationTypeServerShutdown:
		return nodeproto.MethodServerShutdown, domain.CapabilityServerShutdown, nil
	case domain.OperationTypeServerPowerOff:
		return nodeproto.MethodServerPowerOff, domain.CapabilityServerPowerOff, nil
	case domain.OperationTypeServerReboot:
		return nodeproto.MethodServerReboot, domain.CapabilityServerReboot, nil
	case domain.OperationTypeServerDestroy:
		return nodeproto.MethodServerDestroy, domain.CapabilityServerDestroy, nil
	default:
		return "", "", fmt.Errorf("%w: Operation has no lifecycle dispatch", ErrInvalid)
	}
}

func operationGuestSSHAccess(operation domain.Operation) (*domain.GuestSSHAccess, error) {
	var input struct {
		SSHAccess *domain.GuestSSHAccess `json:"ssh_access"`
	}
	if err := json.Unmarshal(operation.Input, &input); err != nil {
		return nil, fmt.Errorf("stored Operation SSH access is invalid")
	}
	if input.SSHAccess != nil && input.SSHAccess.Validate() != nil {
		return nil, fmt.Errorf("stored Operation SSH access is invalid")
	}
	return input.SSHAccess, nil
}

func operationInitialCredential(operation domain.Operation) (*nodeproto.InitialCredential, error) {
	var input struct {
		InitialCredential *struct {
			Username string `json:"username"`
		} `json:"initial_credential"`
	}
	if err := json.Unmarshal(operation.Input, &input); err != nil {
		return nil, fmt.Errorf("stored Operation initial credential is invalid")
	}
	if input.InitialCredential == nil {
		return nil, nil
	}
	return &nodeproto.InitialCredential{Username: input.InitialCredential.Username}, nil
}

func operationReinstallSelection(operation domain.Operation) (reinstallOperationInput, error) {
	var input reinstallOperationInput
	if operation.Type != domain.OperationTypeServerReinstall || json.Unmarshal(operation.Input, &input) != nil ||
		input.ImageID == "" {
		return reinstallOperationInput{}, fmt.Errorf("stored reinstall selection is invalid")
	}
	return input, nil
}

func (tx *PlatformTx) buildPVEReinstallReplacement(ctx context.Context, operation domain.Operation,
	intent domain.BindingIntent, profile domain.ProvisioningProfileSpec) (nodeproto.PVEReinstallReplacement, error) {
	provision, err := tx.buildPVEProvisionRequest(ctx, operation, intent, profile)
	if err != nil {
		return nodeproto.PVEReinstallReplacement{}, err
	}
	current, err := readPVEReinstallCurrent(ctx, tx.rw, intent.ServerID, intent.Generation-1)
	if err != nil {
		return nodeproto.PVEReinstallReplacement{}, err
	}
	var replacementSystemID string
	if err := tx.rw.QueryRowContext(ctx, `SELECT id FROM volumes
		WHERE operation_id = ? AND server_id = ? AND role = 'system' AND lifecycle = 'reserved'`,
		operation.ID, intent.ServerID).Scan(&replacementSystemID); err != nil {
		if errorsIsNoRows(err) {
			return nodeproto.PVEReinstallReplacement{}, fmt.Errorf("%w: replacement PVE system Volume is unavailable", ErrConflict)
		}
		return nodeproto.PVEReinstallReplacement{}, err
	}
	selection, err := operationReinstallSelection(operation)
	if err != nil {
		return nodeproto.PVEReinstallReplacement{}, err
	}
	replacementIDs := make(map[uint8]string)
	if selection.FormatAllDisks {
		rows, err := tx.rw.QueryContext(ctx, `SELECT device_index, id FROM volumes
			WHERE operation_id = ? AND server_id = ? AND role = 'data' AND lifecycle = 'reserved'
			ORDER BY device_index`, operation.ID, intent.ServerID)
		if err != nil {
			return nodeproto.PVEReinstallReplacement{}, err
		}
		for rows.Next() {
			var index uint8
			var id string
			if err := rows.Scan(&index, &id); err != nil {
				_ = rows.Close()
				return nodeproto.PVEReinstallReplacement{}, err
			}
			replacementIDs[index] = id
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return nodeproto.PVEReinstallReplacement{}, err
		}
		if err := rows.Close(); err != nil {
			return nodeproto.PVEReinstallReplacement{}, err
		}
	}
	data := make([]nodeproto.PVEReinstallDisk, 0, len(current.Data))
	for _, disk := range current.Data {
		if disk.Lifecycle != domain.VolumeLifecycleActive {
			continue
		}
		item := nodeproto.PVEReinstallDisk{CurrentVolumeID: disk.ID,
			DeviceIndex: disk.DeviceIndex, Storage: disk.StorageBackend,
			ObjectID: disk.ObjectID, SizeBytes: disk.Size}
		if selection.FormatAllDisks {
			item.ReplacementVolumeID = replacementIDs[disk.DeviceIndex]
			delete(replacementIDs, disk.DeviceIndex)
		}
		data = append(data, item)
	}
	if len(replacementIDs) != 0 {
		return nodeproto.PVEReinstallReplacement{}, fmt.Errorf("%w: replacement PVE data Volume set differs", ErrConflict)
	}
	return nodeproto.PVEReinstallReplacement{
		Operation: provision.Operation, Target: provision.Target, Source: provision.Source,
		SystemDisk: nodeproto.PVEReinstallDisk{CurrentVolumeID: current.System.ID,
			ReplacementVolumeID: replacementSystemID, Storage: current.System.StorageBackend,
			ObjectID: current.System.ObjectID, SizeBytes: current.System.Size},
		DataDisks: data, OS: provision.OS, Access: provision.Access,
		InitialCredential: provision.InitialCredential, NICs: provision.NICs,
	}, nil
}

func (tx *PlatformTx) buildPVEProvisionRequest(ctx context.Context, operation domain.Operation, intent domain.BindingIntent, profile domain.ProvisioningProfileSpec) (nodeproto.PVEProvisionRequest, error) {
	server, err := tx.GetServer(ctx, intent.ServerID)
	if err != nil {
		return nodeproto.PVEProvisionRequest{}, err
	}
	if server.Kind != intent.BackendKind || domain.ValidateServerName(server.Name) != nil {
		return nodeproto.PVEProvisionRequest{}, fmt.Errorf("%w: target Server identity is invalid", ErrConflict)
	}
	var serverSpec domain.ServerSpec
	if operation.Type != domain.OperationTypeServerReinstall {
		serverSpec, err = profile.Server.PVESpec(server.Name)
		if err != nil {
			return nodeproto.PVEProvisionRequest{}, fmt.Errorf("%w: stored PVE Profile is invalid", ErrConflict)
		}
	}
	image, err := provisioningImageContract(ctx, tx.rw, profile.ImageRevision)
	if err != nil {
		return nodeproto.PVEProvisionRequest{}, err
	}
	access, err := operationGuestSSHAccess(operation)
	if err != nil {
		return nodeproto.PVEProvisionRequest{}, err
	}
	credential, err := operationInitialCredential(operation)
	if err != nil {
		return nodeproto.PVEProvisionRequest{}, err
	}
	var vmid uint64
	if operation.Type == domain.OperationTypeServerReinstall {
		binding, err := tx.CurrentBinding(ctx, intent.ServerID)
		if err != nil {
			return nodeproto.PVEProvisionRequest{}, err
		}
		if binding.PVE == nil || binding.ProviderID != intent.ProviderID || binding.HostID != intent.HostID ||
			binding.Generation == ^uint64(0) || binding.Generation+1 != intent.Generation ||
			binding.PVE.GuestType != intent.PVEGuestType {
			return nodeproto.PVEProvisionRequest{}, fmt.Errorf("%w: current PVE Binding differs from reinstall intent", ErrConflict)
		}
		vmid = uint64(binding.PVE.VMID)
	} else {
		var allocation string
		if err := tx.rw.QueryRowContext(ctx, `SELECT value FROM backend_allocations
			WHERE operation_id = ? AND provider_id = ? AND kind = 'pve_vmid' AND state = 'reserved'`,
			operation.ID, intent.ProviderID).Scan(&allocation); err != nil {
			if errorsIsNoRows(err) {
				return nodeproto.PVEProvisionRequest{}, fmt.Errorf("%w: reserved PVE VMID is required", ErrConflict)
			}
			return nodeproto.PVEProvisionRequest{}, err
		}
		parsed, err := strconv.ParseUint(allocation, 10, 32)
		if err != nil || parsed < 100 || parsed > 999999999 {
			return nodeproto.PVEProvisionRequest{}, fmt.Errorf("stored PVE VMID allocation is invalid")
		}
		vmid = parsed
	}
	var sourceType domain.PVEGuestType
	var sourceVMID uint32
	var sourceDisk, storageID string
	if err := tx.rw.QueryRowContext(ctx, `SELECT copy.pve_guest_type, copy.pve_template_vmid,
		copy.pve_system_disk, pool.backend_identity
		FROM image_copies copy
		JOIN storage_pools pool ON pool.id = copy.storage_pool_id
		WHERE copy.revision_id = ? AND copy.storage_pool_id = ? AND copy.backend_kind = 'pve_template'
		  AND copy.state = 'ready' AND pool.provider_id = ?
		  AND pool.lifecycle = 'active'`, profile.ImageRevision, profile.StoragePool,
		intent.ProviderID).Scan(&sourceType, &sourceVMID, &sourceDisk, &storageID); err != nil {
		if errorsIsNoRows(err) {
			return nodeproto.PVEProvisionRequest{}, fmt.Errorf("%w: pinned PVE template copy is unavailable", ErrConflict)
		}
		return nodeproto.PVEProvisionRequest{}, err
	}
	if sourceType != intent.PVEGuestType {
		return nodeproto.PVEProvisionRequest{}, fmt.Errorf("%w: template and target guest types differ", ErrConflict)
	}
	var diskSizeRaw databaseBytes
	query := `SELECT size_bytes FROM volumes
		WHERE operation_id = ? AND server_id = ? AND role = 'system' AND lifecycle = 'reserved'`
	arguments := []any{operation.ID, intent.ServerID}
	if operation.Type != domain.OperationTypeServerReinstall {
		query += ` AND storage_pool_id = ?`
		arguments = append(arguments, profile.StoragePool)
	}
	if err := tx.rw.QueryRowContext(ctx, query, arguments...).Scan(&diskSizeRaw); err != nil {
		if errorsIsNoRows(err) {
			return nodeproto.PVEProvisionRequest{}, fmt.Errorf("%w: reserved system Volume is unavailable", ErrConflict)
		}
		return nodeproto.PVEProvisionRequest{}, err
	}
	diskSize, err := readDBBytes(diskSizeRaw)
	if err != nil {
		return nodeproto.PVEProvisionRequest{}, err
	}
	networkAllocations, err := tx.operationNetworkAllocations(ctx, operation, profile)
	if err != nil {
		return nodeproto.PVEProvisionRequest{}, err
	}
	nics := make([]nodeproto.PVEProvisionNIC, 0, len(profile.Networks))
	for index, attachment := range profile.Networks {
		nic, err := tx.loadPVEProvisionNIC(ctx, operation.ID, intent, uint8(index), attachment,
			networkAllocations[index], operation.Type == domain.OperationTypeServerReinstall)
		if err != nil {
			return nodeproto.PVEProvisionRequest{}, err
		}
		nics = append(nics, nic)
	}
	request := nodeproto.PVEProvisionRequest{
		Operation: nodeproto.OperationMeta{OperationID: operation.ID, BindingGeneration: intent.Generation},
		Target: nodeproto.ServerTarget{
			ServerID: intent.ServerID, IncarnationID: intent.IncarnationID,
			PVE: &domain.PVEBindingRef{GuestType: intent.PVEGuestType, VMID: uint32(vmid)},
		},
		Source: nodeproto.PVEProvisionSource{
			GuestType: sourceType, VMID: sourceVMID, SystemDisk: sourceDisk, Storage: storageID,
		},
		SystemDiskBytes:   diskSize,
		OS:                image,
		Access:            access,
		InitialCredential: credential,
		NICs:              nics,
	}
	if operation.Type == domain.OperationTypeServerReinstall {
		return request, nil
	}
	switch intent.BackendKind {
	case domain.ServerKindPVEQEMU:
		spec := serverSpec.PVEQEMU.QEMU
		if serverSpec.PVEQEMU.Hardware == nil {
			return nodeproto.PVEProvisionRequest{}, fmt.Errorf("stored PVE QEMU hardware policy is absent")
		}
		request.Name, request.Description, request.Tags = serverSpec.Name, spec.Description, spec.Tags
		request.VCPUs, request.MemoryBytes, request.CPUType = spec.VCPUs, spec.MemoryBytes, spec.CPUType
		request.OnBoot, request.GuestAgent = spec.OnBoot, spec.GuestAgent
		request.SystemDiskQoS = profile.SystemDiskQoS
		hardware := *serverSpec.PVEQEMU.Hardware
		request.Hardware = &hardware
	case domain.ServerKindPVELXC:
		spec := serverSpec.PVELXC
		request.Name, request.Description, request.Tags = serverSpec.Name, spec.Description, spec.Tags
		request.VCPUs, request.MemoryBytes = spec.Cores, spec.MemoryBytes
		request.SwapBytes = spec.SwapBytes
		request.OnBoot = spec.OnBoot
	default:
		return nodeproto.PVEProvisionRequest{}, fmt.Errorf("stored PVE Server kind is invalid")
	}
	return request, nil
}

type nativeProvisionAssets struct {
	Source          nodeproto.NativeProvisionSource
	Image           domain.GuestImageContract
	SystemVolume    nodeproto.NativeProvisionVolume
	CloudInitVolume nodeproto.NativeProvisionVolume
	NICs            []nodeproto.NativeProvisionNIC
}

func (tx *PlatformTx) loadNativeProvisionAssets(ctx context.Context, operation domain.Operation,
	intent domain.BindingIntent, profile domain.ProvisioningProfileSpec,
	systemQoS domain.BlockIOPolicy) (nativeProvisionAssets, error) {
	var sourceObject, sourceFormat, contractRaw, rootPath, mountIdentity string
	var volumeID, ownershipToken, systemObject, volumeFormat string
	var diskSizeRaw databaseBytes
	err := tx.rw.QueryRowContext(ctx, `SELECT copy.native_object_path, revision.format, revision.contract_json,
		location.root_path, location.mount_identity, volume.id, volume.ownership_marker,
		volume.object_path, volume.format, volume.size_bytes
		FROM volumes volume
		JOIN volume_image_refs ref ON ref.volume_id = volume.id
		JOIN image_copies copy ON copy.id = ref.image_copy_id
		JOIN image_revisions revision ON revision.id = copy.revision_id
		JOIN storage_locations location ON location.id = volume.storage_location_id
		  AND location.id = copy.storage_location_id
		WHERE volume.operation_id = ? AND volume.server_id = ? AND volume.role = 'system'
		  AND volume.lifecycle = 'reserved' AND copy.revision_id = ?
		  AND copy.backend_kind = 'native_base' AND copy.state = 'ready'
		  AND location.id = ? AND location.provider_id = ? AND location.host_id = ?
		  AND location.lifecycle = 'active'`, operation.ID,
		intent.ServerID, profile.ImageRevision, profile.StorageLocation, intent.ProviderID,
		intent.HostID).Scan(&sourceObject, &sourceFormat, &contractRaw, &rootPath, &mountIdentity,
		&volumeID, &ownershipToken, &systemObject, &volumeFormat, &diskSizeRaw)
	if err != nil {
		if errorsIsNoRows(err) {
			return nativeProvisionAssets{}, fmt.Errorf("%w: pinned Native image and Volume reservation are unavailable", ErrConflict)
		}
		return nativeProvisionAssets{}, err
	}
	var imageContract domain.ImageContract
	if json.Unmarshal([]byte(contractRaw), &imageContract) != nil || imageContract.Validate(sourceFormat) != nil ||
		imageContract.Purpose != domain.ImagePurposeProvisioning || imageContract.Guest == nil {
		return nativeProvisionAssets{}, fmt.Errorf("%w: pinned Native image contract is invalid", ErrConflict)
	}
	diskSize, err := readDBBytes(diskSizeRaw)
	if err != nil {
		return nativeProvisionAssets{}, err
	}
	if volumeFormat != "qcow2" && volumeFormat != "raw" {
		return nativeProvisionAssets{}, fmt.Errorf("stored Native system Volume format is invalid")
	}
	var cloudInitID, cloudInitMarker, cloudInitObject, cloudInitFormat string
	var cloudInitSizeRaw databaseBytes
	if err := tx.rw.QueryRowContext(ctx, `SELECT volume.id, volume.ownership_marker,
		volume.object_path, volume.format, volume.size_bytes
		FROM volumes volume
		JOIN storage_locations location ON location.id = volume.storage_location_id
		WHERE volume.operation_id = ? AND volume.server_id = ? AND volume.role = 'cloud_init'
		  AND volume.lifecycle = 'reserved' AND location.id = ? AND location.provider_id = ?
		  AND location.host_id = ? AND location.lifecycle = 'active'`,
		operation.ID, intent.ServerID, profile.StorageLocation, intent.ProviderID, intent.HostID).Scan(
		&cloudInitID, &cloudInitMarker, &cloudInitObject, &cloudInitFormat, &cloudInitSizeRaw); err != nil {
		if errorsIsNoRows(err) {
			return nativeProvisionAssets{}, fmt.Errorf("%w: Native cloud-init Volume reservation is unavailable", ErrConflict)
		}
		return nativeProvisionAssets{}, err
	}
	cloudInitSize, err := readDBBytes(cloudInitSizeRaw)
	if err != nil {
		return nativeProvisionAssets{}, err
	}
	if cloudInitFormat != "raw" || cloudInitSize != domain.NativeCloudInitVolumeSize {
		return nativeProvisionAssets{}, fmt.Errorf("stored Native cloud-init Volume is invalid")
	}
	networkAllocations, err := tx.operationNetworkAllocations(ctx, operation, profile)
	if err != nil {
		return nativeProvisionAssets{}, err
	}
	nics := make([]nodeproto.NativeProvisionNIC, 0, len(profile.Networks))
	for index, attachment := range profile.Networks {
		pveNIC, err := tx.loadPVEProvisionNIC(ctx, operation.ID, intent, uint8(index), attachment,
			networkAllocations[index], operation.Type == domain.OperationTypeServerReinstall)
		if err != nil {
			return nativeProvisionAssets{}, err
		}
		nics = append(nics, nodeproto.NativeProvisionNIC(pveNIC))
	}
	location := nodeproto.NativeStorageTarget{LocationID: profile.StorageLocation,
		RootPath: rootPath, MountIdentity: mountIdentity}
	return nativeProvisionAssets{
		Source: nodeproto.NativeProvisionSource{Location: location, ObjectPath: sourceObject, Format: sourceFormat},
		Image:  *imageContract.Guest,
		SystemVolume: nodeproto.NativeProvisionVolume{VolumeID: volumeID,
			ObjectPath: systemObject, OwnershipToken: ownershipToken, Location: location,
			Format: volumeFormat, SizeBytes: diskSize, QoS: systemQoS},
		CloudInitVolume: nodeproto.NativeProvisionVolume{VolumeID: cloudInitID,
			ObjectPath: cloudInitObject, OwnershipToken: cloudInitMarker, Location: location,
			Format: cloudInitFormat, SizeBytes: cloudInitSize},
		NICs: nics,
	}, nil
}

func (tx *PlatformTx) loadNativeProvisionDataVolumes(ctx context.Context, operation domain.Operation,
	intent domain.BindingIntent, location nodeproto.NativeStorageTarget,
	dataDisks []domain.DataDiskSpec) ([]nodeproto.NativeProvisionVolume, error) {
	reinstall := operation.Type == domain.OperationTypeServerReinstall
	preserve := false
	if reinstall {
		selection, err := operationReinstallSelection(operation)
		if err != nil {
			return nil, err
		}
		preserve = !selection.FormatAllDisks
	}
	rows, err := tx.rw.QueryContext(ctx, `SELECT volume.id, volume.ownership_marker,
		volume.object_path, volume.format, volume.size_bytes, volume.device_index,
		location.id, location.root_path, location.mount_identity
		FROM volumes volume
		JOIN storage_locations location ON location.id = volume.storage_location_id
		WHERE volume.server_id = ? AND volume.role = 'data'
		  AND ((? AND volume.lifecycle = 'active' AND volume.binding_generation = ?)
		    OR (NOT ? AND volume.lifecycle = 'reserved' AND volume.operation_id = ?))
		  AND location.provider_id = ? AND location.host_id = ? AND location.lifecycle = 'active'
		ORDER BY volume.device_index`, intent.ServerID, preserve, intent.Generation-1, preserve,
		operation.ID, intent.ProviderID, intent.HostID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	volumes := make([]nodeproto.NativeProvisionVolume, 0, len(dataDisks))
	for rows.Next() {
		var volume nodeproto.NativeProvisionVolume
		var sizeRaw databaseBytes
		var deviceIndex uint8
		if err := rows.Scan(&volume.VolumeID, &volume.OwnershipToken, &volume.ObjectPath,
			&volume.Format, &sizeRaw, &deviceIndex, &volume.Location.LocationID, &volume.Location.RootPath, &volume.Location.MountIdentity); err != nil {
			return nil, err
		}
		volume.SizeBytes, err = readDBBytes(sizeRaw)
		if err != nil {
			return nil, err
		}
		if len(volumes) >= len(dataDisks) || !reinstall && (volume.Location != location ||
			volume.Format != "qcow2" || int(deviceIndex) != len(volumes)+1) {
			return nil, fmt.Errorf("stored Native data Volume is invalid")
		}
		if volume.SizeBytes != dataDisks[len(volumes)].SizeBytes {
			return nil, fmt.Errorf("%w: Native data Volume size differs from the operation", ErrConflict)
		}
		if reinstall {
			volume.DeviceIndex = deviceIndex
		}
		volume.QoS = dataDisks[len(volumes)].QoS
		volumes = append(volumes, volume)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(volumes) != len(dataDisks) {
		return nil, fmt.Errorf("%w: Native data Volume reservations differ from the operation", ErrConflict)
	}
	return volumes, nil
}

func (tx *PlatformTx) buildNativeProvisionRequest(ctx context.Context, operation domain.Operation,
	intent domain.BindingIntent, profile domain.ProvisioningProfileSpec) (nodeproto.NativeProvisionRequest, error) {
	if profile.Server.NativeQEMU == nil || intent.BackendKind != domain.ServerKindNativeQEMU {
		return nodeproto.NativeProvisionRequest{}, fmt.Errorf("stored Native Server kind is invalid")
	}
	server, err := tx.GetServer(ctx, intent.ServerID)
	if err != nil {
		return nodeproto.NativeProvisionRequest{}, err
	}
	if server.Kind != intent.BackendKind || domain.ValidateServerName(server.Name) != nil {
		return nodeproto.NativeProvisionRequest{}, fmt.Errorf("%w: target Server identity is invalid", ErrConflict)
	}
	spec := profile.Server.NativeQEMU
	assets, err := tx.loadNativeProvisionAssets(ctx, operation, intent, profile,
		profile.SystemDiskQoS)
	if err != nil {
		return nodeproto.NativeProvisionRequest{}, err
	}
	dataVolumes, err := tx.loadNativeProvisionDataVolumes(ctx, operation, intent,
		assets.SystemVolume.Location, profile.DataDisks)
	if err != nil {
		return nodeproto.NativeProvisionRequest{}, err
	}
	if supported, err := nativeHostSupportsProfile(ctx, tx.rw, intent.HostID, *spec, assets.Image.Firmware); err != nil {
		return nodeproto.NativeProvisionRequest{}, err
	} else if !supported {
		return nodeproto.NativeProvisionRequest{}, fmt.Errorf("%w: target Host no longer supports the Native machine ABI", ErrConflict)
	}
	access, err := operationGuestSSHAccess(operation)
	if err != nil {
		return nodeproto.NativeProvisionRequest{}, err
	}
	credential, err := operationInitialCredential(operation)
	if err != nil {
		return nodeproto.NativeProvisionRequest{}, err
	}
	return nodeproto.NativeProvisionRequest{
		Operation: nodeproto.OperationMeta{OperationID: operation.ID, BindingGeneration: intent.Generation},
		Target: nodeproto.ServerTarget{ServerID: intent.ServerID, IncarnationID: intent.IncarnationID,
			Native: &domain.NativeBindingRef{DomainUUID: intent.NativeDomainUUID}},
		Source: assets.Source, SystemVolume: assets.SystemVolume,
		DataVolumes: dataVolumes, CloudInitVolume: assets.CloudInitVolume,
		Name: server.Name, Description: spec.QEMU.Description, Tags: spec.QEMU.Tags,
		Architecture: spec.Architecture, Machine: spec.Machine,
		VCPUs: spec.QEMU.VCPUs, MemoryBytes: spec.QEMU.MemoryBytes, CPUType: spec.QEMU.CPUType,
		OS: assets.Image, Access: access, InitialCredential: credential,
		OnBoot: spec.QEMU.OnBoot, GuestAgent: spec.QEMU.GuestAgent,
		Hardware:  spec.Hardware,
		BootOrder: spec.BootOrder,
		NICs:      assets.NICs,
	}, nil
}

func (tx *PlatformTx) loadPVEProvisionNIC(ctx context.Context, operationID domain.OperationID,
	intent domain.BindingIntent, deviceIndex uint8, attachment domain.NetworkAttachmentSpec,
	allocation provisionNetworkAllocation, active bool) (nodeproto.PVEProvisionNIC, error) {
	var nicID domain.NICID
	var rawMAC databaseMAC
	var rawRate string
	var firewall bool
	var bridge string
	var vlan sql.NullInt64
	nicLifecycle := "reserved"
	reservationOperation := operationID
	if active {
		nicLifecycle = "active"
		reservationOperation = ""
	}
	if err := tx.rw.QueryRowContext(ctx, `SELECT nic.id, nic.mac, nic.firewall_enabled,
		nic.rate_policy_json, placement.bridge_name, placement.vlan_id
		FROM server_nics nic
		JOIN nic_placements placement ON placement.nic_id = nic.id
		  AND placement.binding_generation = ? AND placement.operation_id = ?
		WHERE nic.server_id = ? AND nic.device_index = ? AND nic.network_id = ?
		  AND (? = '' OR nic.reservation_operation_id = ?) AND nic.lifecycle = ?
		  AND placement.host_id = ? AND placement.state = 'reserved'`, intent.Generation,
		operationID, intent.ServerID, deviceIndex, attachment.NetworkID, reservationOperation,
		reservationOperation, nicLifecycle, intent.HostID).Scan(
		&nicID, &rawMAC, &firewall, &rawRate, &bridge, &vlan,
	); err != nil {
		if errorsIsNoRows(err) {
			return nodeproto.PVEProvisionNIC{}, fmt.Errorf("%w: reserved NIC placement is unavailable", ErrConflict)
		}
		return nodeproto.PVEProvisionNIC{}, err
	}
	rate, err := decodeNICRatePolicy(rawRate)
	if err != nil {
		return nodeproto.PVEProvisionNIC{}, err
	}
	nic := nodeproto.PVEProvisionNIC{
		NICID: nicID, DeviceIndex: deviceIndex,
		MAC: rawMAC.String(), Bridge: bridge,
		Firewall: firewall, Rate: rate,
	}
	if vlan.Valid {
		value := uint16(vlan.Int64)
		nic.VLANID = &value
	}
	addresses, err := readNICIPConfigs(ctx, tx.rw, nicID, attachment.NetworkID, nicLifecycle, reservationOperation)
	if err != nil {
		return nodeproto.PVEProvisionNIC{}, err
	}
	if addresses.ipv4 != nil && addresses.ipv4PrefixID != attachment.IPv4PrefixID ||
		addresses.ipv6 != nil && addresses.ipv6PrefixID != attachment.IPv6PrefixID {
		return nodeproto.PVEProvisionNIC{}, fmt.Errorf("stored NIC address reservation differs from Profile")
	}
	addresses.apply(&nic)
	ipv4Count := len(nic.AdditionalIPv4)
	if nic.IPv4 != nil {
		ipv4Count++
	}
	expectedBlocks := 0
	if allocation.IPv424Units != 0 {
		expectedBlocks = 1
	}
	expectedIPv4 := int(allocation.IPv4Addresses) + int(allocation.IPv424Units)*253
	ipv4Complete := ipv4Count == expectedIPv4
	if active && allocation.IPv424Units != 0 {
		ipv4Complete = ipv4Count > 0 && ipv4Count <= expectedIPv4
	}
	blockComplete := len(nic.IPv4Blocks) == expectedBlocks
	if blockComplete && expectedBlocks == 1 {
		blockComplete = len(nic.IPv4Blocks[0].Units) == int(allocation.IPv424Units)
	}
	if !ipv4Complete || !blockComplete ||
		allocation.IPv6 && nic.IPv6 == nil && !allocation.IPv6Optional ||
		!allocation.IPv6 && nic.IPv6 != nil {
		return nodeproto.PVEProvisionNIC{}, fmt.Errorf("stored NIC address reservation is incomplete")
	}
	return nic, nil
}

func loadNICIPv4Blocks(ctx context.Context, queryer sqlRowsQueryer, nicID domain.NICID,
	lifecycle, operationID string) ([]nodeproto.IPv4Block, error) {
	rows, err := queryer.QueryContext(ctx, `SELECT allocation.id, unit.unit_prefix,
		masklen(unit.unit_prefix)
		FROM ipv4_block_allocations allocation
		JOIN ipv4_block_allocation_units unit ON unit.allocation_id = allocation.id
		  AND unit.released_at IS NULL
		WHERE allocation.nic_id = ? AND allocation.lifecycle = ?
		  AND (? = '' OR allocation.reservation_operation_id = ?)
		ORDER BY allocation.id, unit.unit_prefix`, nicID, lifecycle, operationID, operationID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	blocks := make([]nodeproto.IPv4Block, 0, 1)
	for rows.Next() {
		var id string
		var raw []byte
		var bits int
		if err := rows.Scan(&id, &raw, &bits); err != nil {
			return nil, err
		}
		address, ok := parseDBAddress(raw)
		if !ok || !address.Is4() || bits != 24 {
			return nil, fmt.Errorf("stored IPv4 block unit is invalid")
		}
		if len(blocks) == 0 || blocks[len(blocks)-1].AllocationID != id {
			blocks = append(blocks, nodeproto.IPv4Block{AllocationID: id})
		}
		unit := netip.PrefixFrom(address.Unmap(), 24).Masked()
		block := &blocks[len(blocks)-1]
		block.Units = append(block.Units, nodeproto.IPv4BlockUnit{
			Prefix: unit.String(), Gateway: unit.Addr().Next().String(),
		})
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(blocks) > 1 {
		return nil, fmt.Errorf("stored NIC has multiple current IPv4 block allocations")
	}
	return blocks, nil
}

func assignmentIPConfig(family, prefixLength int, gatewayRaw, addressRaw []byte,
	whole24 bool) (nodeproto.PVEIPConfig, error) {
	if !whole24 {
		return pveIPConfig(family, prefixLength, gatewayRaw, addressRaw)
	}
	address, ok := parseDBAddress(addressRaw)
	if !ok || family != 4 || !address.Is4() {
		return nodeproto.PVEIPConfig{}, fmt.Errorf("stored IPv4 block assignment is invalid")
	}
	address = address.Unmap()
	unit := netip.PrefixFrom(address, 24).Masked()
	return nodeproto.PVEIPConfig{Address: address.String(), PrefixLength: 24,
		Gateway: unit.Addr().Next().String()}, nil
}

func pveIPConfig(family, prefixLength int, gatewayRaw, addressRaw []byte) (nodeproto.PVEIPConfig, error) {
	address, ok := parseDBAddress(addressRaw)
	if !ok || family == 4 && !address.Is4() || family == 6 && !address.Is6() ||
		family == 4 && (prefixLength < 0 || prefixLength > 32) ||
		family == 6 && (prefixLength < 0 || prefixLength > 128) {
		return nodeproto.PVEIPConfig{}, fmt.Errorf("stored IP assignment is invalid")
	}
	config := nodeproto.PVEIPConfig{Address: address.Unmap().String(), PrefixLength: uint8(prefixLength)}
	if len(gatewayRaw) != 0 {
		gateway, ok := parseDBAddress(gatewayRaw)
		if !ok || family == 4 && !gateway.Is4() || family == 6 && !gateway.Is6() {
			return nodeproto.PVEIPConfig{}, fmt.Errorf("stored IP gateway is invalid")
		}
		config.Gateway = gateway.Unmap().String()
	}
	return config, nil
}

func getOperationDispatch(ctx context.Context, queryer sqlQueryer, operationID domain.OperationID) (OperationDispatch, error) {
	var dispatch OperationDispatch
	var payload, nodeResult string
	var createdAt time.Time
	var lastAttempt, acknowledged sql.NullTime
	if err := queryer.QueryRowContext(ctx, `SELECT operation_id, host_id, installation_id,
		protocol, method, payload_json, input_digest, state, attempt_count, node_state,
		provider_task_ref, error_code, node_result_json, created_at, last_attempt_at, acknowledged_at
		FROM operation_dispatches WHERE operation_id = ?`, operationID).Scan(
		&dispatch.OperationID, &dispatch.HostID, &dispatch.InstallationID,
		&dispatch.Protocol, &dispatch.Method, &payload, &dispatch.InputDigest,
		&dispatch.State, &dispatch.AttemptCount, &dispatch.NodeState,
		&dispatch.ProviderTaskRef, &dispatch.ErrorCode, &nodeResult, &createdAt, &lastAttempt,
		&acknowledged,
	); err != nil {
		if errorsIsNoRows(err) {
			return OperationDispatch{}, ErrNotFound
		}
		return OperationDispatch{}, err
	}
	dispatch.Payload = json.RawMessage(payload)
	var err error
	if nodeResult != "null" {
		// JSONB readback changes whitespace and key order. Terminal replay
		// compares the same canonical representation as incoming results.
		dispatch.NodeResult, err = canonicalJSON([]byte(nodeResult), 1<<20)
		if err != nil {
			return OperationDispatch{}, fmt.Errorf("stored Node result is invalid: %w", err)
		}
	}
	dispatch.CreatedAt, err = readTime(createdAt)
	if err != nil {
		return OperationDispatch{}, err
	}
	dispatch.LastAttemptAt, err = timePtr(lastAttempt)
	if err != nil {
		return OperationDispatch{}, err
	}
	dispatch.AcknowledgedAt, err = timePtr(acknowledged)
	return dispatch, err
}

// BeginOperationDispatch moves the immutable request into one concrete send
// attempt and starts the Manager Operation in the same transaction.
func (s *Platform) BeginOperationDispatch(ctx context.Context, operationID domain.OperationID) (OperationDispatch, error) {
	var dispatch OperationDispatch
	err := s.Write(ctx, func(tx *PlatformTx) error {
		operation, err := tx.GetOperation(ctx, operationID)
		if err != nil {
			return err
		}
		if operation.State != domain.OperationStateQueued && operation.State != domain.OperationStateRunning && operation.State != domain.OperationStateUncertain {
			return fmt.Errorf("%w: Operation cannot be dispatched", ErrConflict)
		}
		delivery, err := getOperationDispatch(ctx, tx.rw, operationID)
		if err != nil {
			return err
		}
		var locked int64
		if err := tx.rw.QueryRowContext(ctx, `SELECT id FROM hosts WHERE id = ? FOR UPDATE`, delivery.HostID).Scan(&locked); err != nil {
			return dbError(err)
		}
		if operation.State == domain.OperationStateQueued {
			host, err := tx.GetHost(ctx, delivery.HostID)
			if err != nil {
				return err
			}
			if host.Maintenance {
				return fmt.Errorf("%w: Host is in maintenance", ErrConflict)
			}
			if _, err := tx.StartOperation(ctx, operationID, "dispatching"); err != nil {
				return err
			}
		}
		result, err := tx.rw.ExecContext(ctx, `UPDATE operation_dispatches SET
			state = 'sending', attempt_count = attempt_count + 1, last_attempt_at = ?, error_code = ''
			WHERE operation_id = ? AND state IN ('prepared', 'uncertain')`, databaseTime(tx.now), operationID)
		if err != nil {
			return dbError(err)
		}
		if err := requireChanged(result); err != nil {
			return fmt.Errorf("%w: dispatch is not ready for a send attempt", ErrConflict)
		}
		dispatch, err = getOperationDispatch(ctx, tx.rw, operationID)
		return err
	})
	return dispatch, err
}

// MarkOperationDispatchUncertain records only transport uncertainty. It keeps
// the Manager Operation and its locks active until Node journal reconciliation.
func (s *Platform) MarkOperationDispatchUncertain(ctx context.Context, operationID domain.OperationID, code string) (OperationDispatch, error) {
	if code == "" || len(code) > 128 {
		return OperationDispatch{}, fmt.Errorf("%w: bounded transport error code is required", ErrInvalid)
	}
	var dispatch OperationDispatch
	err := s.Write(ctx, func(tx *PlatformTx) error {
		result, err := tx.rw.ExecContext(ctx, `UPDATE operation_dispatches SET state = 'uncertain', error_code = ?
			WHERE operation_id = ? AND state = 'sending'`, code, operationID)
		if err != nil {
			return dbError(err)
		}
		if err := requireChanged(result); err != nil {
			return fmt.Errorf("%w: dispatch is not currently sending", ErrConflict)
		}
		if err := tx.RecordOperationProgress(ctx, operationID, "dispatch_uncertain", ""); err != nil {
			return err
		}
		if err := tx.finishGuestCredential(ctx, operationID, "uncertain"); err != nil {
			return err
		}
		dispatch, err = getOperationDispatch(ctx, tx.rw, operationID)
		return err
	})
	return dispatch, err
}

// MarkOperationDispatchAbsent records a positive operation_not_found result
// from the exact installation that owns the dispatch. It never resends the
// stored write automatically and keeps every resource lock in place.
func (s *Platform) MarkOperationDispatchAbsent(ctx context.Context, operationID domain.OperationID) (OperationDispatch, error) {
	var dispatch OperationDispatch
	err := s.Write(ctx, func(tx *PlatformTx) error {
		current, err := getOperationDispatch(ctx, tx.rw, operationID)
		if err != nil {
			return err
		}
		if current.State == OperationDispatchAbsent {
			dispatch = current
			return nil
		}
		if current.State != OperationDispatchUncertain {
			return fmt.Errorf("%w: dispatch is not awaiting absence confirmation", ErrConflict)
		}
		var installationID string
		if err := tx.rw.QueryRowContext(ctx, `SELECT installation_id FROM hosts WHERE id = ?`, current.HostID).Scan(&installationID); err != nil {
			return err
		}
		if installationID != current.InstallationID {
			return fmt.Errorf("%w: Host installation changed before absence confirmation", ErrOperationUncertain)
		}
		result, err := tx.rw.ExecContext(ctx, `UPDATE operation_dispatches SET
			state = 'absent', error_code = 'node_operation_absent', acknowledged_at = ?
			WHERE operation_id = ? AND state = 'uncertain'`, databaseTime(tx.now), operationID)
		if err != nil {
			return dbError(err)
		}
		if err := requireChanged(result); err != nil {
			return fmt.Errorf("%w: dispatch absence state changed", ErrConflict)
		}
		operation, err := tx.GetOperation(ctx, operationID)
		if err != nil {
			return err
		}
		if operation.State == domain.OperationStateRunning || operation.State == domain.OperationStateCancelRequested || operation.State == domain.OperationStateUncertain {
			if _, err := tx.FinishOperation(ctx, operationID, operation.State, OperationFinish{
				State: domain.OperationStateUncertain, Phase: "node_operation_absent",
				ProviderTaskRef: operation.ProviderTaskRef, ErrorCode: "node_operation_absent",
			}); err != nil {
				return err
			}
		}
		if err := tx.AppendOperationStep(ctx, operationID, "node_reconcile", "uncertain", json.RawMessage(`{"error_code":"node_operation_absent"}`)); err != nil {
			return err
		}
		dispatch, err = getOperationDispatch(ctx, tx.rw, operationID)
		return err
	})
	return dispatch, err
}

// ConfirmOperationNotExecuted is the only manual path from a positively
// absent Node intent. It releases only resources that were still in their
// pre-provider state, then makes the immutable source Operation failed so a
// fresh retry can be authorized.
func (tx *PlatformTx) ConfirmOperationNotExecuted(ctx context.Context, operationID domain.OperationID) (domain.Operation, error) {
	dispatch, err := getOperationDispatch(ctx, tx.rw, operationID)
	if err != nil {
		return domain.Operation{}, err
	}
	operation, err := tx.GetOperation(ctx, operationID)
	if err != nil {
		return domain.Operation{}, err
	}
	if dispatch.State != OperationDispatchAbsent || dispatch.ErrorCode != "node_operation_absent" ||
		dispatch.AcknowledgedAt == nil || operation.State != domain.OperationStateUncertain {
		return domain.Operation{}, ErrOperationUncertain
	}
	var installationID string
	if err := tx.rw.QueryRowContext(ctx, `SELECT installation_id FROM hosts WHERE id = ?`, dispatch.HostID).Scan(&installationID); err != nil {
		return domain.Operation{}, err
	}
	if installationID != dispatch.InstallationID {
		return domain.Operation{}, ErrOperationUncertain
	}
	if err := tx.releaseUnexecutedDispatch(ctx, operation, dispatch, "confirmed_not_executed"); err != nil {
		return domain.Operation{}, err
	}
	result, err := tx.rw.ExecContext(ctx, `UPDATE operation_dispatches SET
		state = 'rejected', error_code = 'confirmed_not_executed'
		WHERE operation_id = ? AND state = 'absent'`, operationID)
	if err != nil {
		return domain.Operation{}, dbError(err)
	}
	if err := requireChanged(result); err != nil {
		return domain.Operation{}, err
	}
	if err := tx.AppendOperationStep(ctx, operationID, "manual_resolution", "resolved", json.RawMessage(`{"outcome":"not_executed"}`)); err != nil {
		return domain.Operation{}, err
	}
	return tx.FinishOperation(ctx, operationID, domain.OperationStateUncertain, OperationFinish{
		State: domain.OperationStateFailed, Phase: "confirmed_not_executed", Reviewed: true,
		ProviderTaskRef: operation.ProviderTaskRef, ErrorCode: "confirmed_not_executed",
	})
}

func (tx *PlatformTx) releaseUnexecutedDispatch(ctx context.Context, op domain.Operation, dispatch OperationDispatch, reason string) error {
	if op.Type == domain.OperationTypeServerDestroy {
		serverID, err := singleServerResource(op.Resources)
		if err != nil {
			return err
		}
		_, err = tx.AbortServerDestroy(ctx, serverID)
		return err
	}
	return tx.releaseFailedDispatch(ctx, op, dispatch, reason, "")
}

// Release only after the caller has classified the dispatch outcome.
func (tx *PlatformTx) releaseFailedDispatch(ctx context.Context, op domain.Operation, dispatch OperationDispatch, reason, nodeError string) error {
	switch dispatch.Method {
	case nodeproto.MethodServerProvision:
		return tx.releaseProvisioningWithoutBackend(ctx, op.ID, "provision_"+reason)
	case nodeproto.MethodServerImport:
		return tx.releaseProvisioningWithoutBackend(ctx, op.ID, "import_"+reason)
	case nodeproto.MethodServerReinstall:
		return tx.releaseRejectedReinstall(ctx, op.ID)
	case nodeproto.MethodServerMigrate, nodeproto.MethodServerRebind:
		return tx.releaseRejectedBindingIntent(ctx, op.ID)
	case nodeproto.MethodServerConfigure:
		return tx.releaseConfigurationReservation(ctx, op.ID)
	case nodeproto.MethodServerRescue:
		return tx.releaseFailedRescue(ctx, op)
	case nodeproto.MethodServerPasswordReset:
		if nodeError == "password_reset_unconfirmed" {
			if err := tx.supersedePasswordResetCredential(ctx, op); err != nil {
				return err
			}
		}
		return tx.discardInputOperationSecret(ctx, op, domain.OperationSecretPasswordReset)
	case nodeproto.MethodImageImport:
		return tx.failImageImport(ctx, op)
	case nodeproto.MethodImageDelete:
		return tx.failImageDelete(ctx, op.ID)
	case nodeproto.MethodBackupCreate, nodeproto.MethodBackupDelete, nodeproto.MethodBackupVerify, nodeproto.MethodBackupRestore:
		if err := tx.discardBackupRepositorySecret(ctx, op, dispatch.Method, dispatch.Payload); err != nil {
			return err
		}
		switch dispatch.Method {
		case nodeproto.MethodBackupCreate:
			backup, err := tx.backupByOperation(ctx, op.ID)
			if err != nil {
				return err
			}
			return tx.failBackupCreate(ctx, op.ID, backup.ID, nodeError)
		case nodeproto.MethodBackupDelete:
			return tx.failBackupDelete(ctx, op.ID)
		}
	default:
		if isResourceMutation(op.Type) {
			return tx.releaseResourceMutation(ctx, op)
		}
	}
	return nil
}

// RejectOperationDispatch records a protocol-level rejection that proves the
// Node did not create a journal intent or call the Provider.
func (s *Platform) RejectOperationDispatch(ctx context.Context, operationID domain.OperationID, code string) (OperationDispatch, error) {
	if code == "" || len(code) > 128 {
		return OperationDispatch{}, fmt.Errorf("%w: bounded rejection code is required", ErrInvalid)
	}
	var dispatch OperationDispatch
	err := s.Write(ctx, func(tx *PlatformTx) error {
		current, err := getOperationDispatch(ctx, tx.rw, operationID)
		if err != nil {
			return err
		}
		if current.State == OperationDispatchRejected {
			if current.ErrorCode != code {
				return fmt.Errorf("%w: dispatch rejection differs", ErrConflict)
			}
			dispatch = current
			return nil
		}
		if current.State != OperationDispatchSending && current.State != OperationDispatchUncertain {
			return fmt.Errorf("%w: dispatch is not awaiting a rejection", ErrConflict)
		}
		operation, err := tx.GetOperation(ctx, operationID)
		if err != nil {
			return err
		}
		if operation.State != domain.OperationStateRunning && operation.State != domain.OperationStateCancelRequested &&
			operation.State != domain.OperationStateUncertain {
			return fmt.Errorf("%w: Manager Operation cannot be rejected", ErrConflict)
		}
		if err := tx.releaseUnexecutedDispatch(ctx, operation, current, "rejected"); err != nil {
			return err
		}
		result, err := tx.rw.ExecContext(ctx, `UPDATE operation_dispatches SET
			state = 'rejected', error_code = ?, acknowledged_at = ?
			WHERE operation_id = ? AND state IN ('sending', 'uncertain')`, code, databaseTime(tx.now), operationID)
		if err != nil {
			return dbError(err)
		}
		if err := requireChanged(result); err != nil {
			return fmt.Errorf("%w: dispatch state changed", ErrConflict)
		}
		if _, err := tx.FinishOperation(ctx, operationID, operation.State, OperationFinish{
			State: domain.OperationStateFailed, Phase: "node_rejected", ErrorCode: code,
		}); err != nil {
			return err
		}
		dispatch, err = getOperationDispatch(ctx, tx.rw, operationID)
		return err
	})
	return dispatch, err
}

// AcknowledgeOperationDispatch records a validated Node journal fact. A
// provision succeeds at the Manager only after a later inventory claim.
func (s *Platform) AcknowledgeOperationDispatch(ctx context.Context, operationID domain.OperationID, status nodeproto.OperationStatus) (OperationDispatch, error) {
	return s.acknowledgeOperationDispatch(ctx, operationID, status, nil)
}

func (s *Platform) acknowledgeOperationDispatch(ctx context.Context, operationID domain.OperationID, status nodeproto.OperationStatus, inventory *InventorySnapshot) (OperationDispatch, error) {
	var dispatch OperationDispatch
	err := s.Write(ctx, func(tx *PlatformTx) error {
		if status.State == domain.OperationStateFailed && status.ErrorCode == "execution_result_unknown" {
			if inventory == nil || status.Phase != "execution_stopped" {
				return fmt.Errorf("%w: lifecycle resolution requires current inventory", ErrConflict)
			}
		}
		if inventory != nil {
			if err := tx.recordLifecycleObservation(ctx, operationID, *inventory); err != nil {
				return err
			}
		}
		current, err := getOperationDispatch(ctx, tx.rw, operationID)
		if err != nil {
			return err
		}
		if status.OperationID != operationID || status.InputDigest != current.InputDigest ||
			!validNodeOperationState(status.State) || len(status.ProviderTaskRef) > 512 ||
			len(status.ErrorCode) > 128 || !safeNodeStatusPhase(status.Phase) {
			return fmt.Errorf("%w: Node Operation result does not match dispatch", ErrConflict)
		}
		nodeResult, err := validateDispatchNodeResult(current, status.State, status.Result)
		if status.RetainedVolume != nil || status.ErrorCode == "volume_retained" {
			nodeResult, err = validateVolumeRetention(current, status)
		}
		if err != nil {
			return err
		}
		same := current.State == OperationDispatchAcknowledged && current.NodeState == status.State &&
			current.ProviderTaskRef == status.ProviderTaskRef && current.ErrorCode == status.ErrorCode &&
			string(current.NodeResult) == string(nodeResult)
		dispatch = current
		if current.State == OperationDispatchAcknowledged && current.NodeState.Terminal() {
			if !same {
				return fmt.Errorf("%w: terminal Node Operation result differs", ErrConflict)
			}
			return nil
		}
		if !same {
			storedNodeResult := "null"
			if len(nodeResult) != 0 {
				storedNodeResult = string(nodeResult)
			}
			result, err := tx.rw.ExecContext(ctx, `UPDATE operation_dispatches SET
				state = 'acknowledged', node_state = ?, provider_task_ref = ?, error_code = ?,
				node_result_json = ?, acknowledged_at = COALESCE(acknowledged_at, ?)
				WHERE operation_id = ? AND state IN ('sending', 'uncertain', 'acknowledged')`,
				status.State, status.ProviderTaskRef, status.ErrorCode, storedNodeResult,
				tx.now, operationID)
			if err != nil {
				return dbError(err)
			}
			if err := requireChanged(result); err != nil {
				return fmt.Errorf("%w: dispatch acknowledgement conflicts with current state", ErrConflict)
			}
			if err := tx.deliverGuestCredential(ctx, operationID); err != nil {
				return err
			}

			if (current.Method == nodeproto.MethodServerProvision || current.Method == nodeproto.MethodImageImport) &&
				(status.State == domain.OperationStateRunning || status.State == domain.OperationStateSucceeded ||
					status.State == domain.OperationStateFailed || status.State == domain.OperationStateCancelled) {
				if err := tx.releasePVEAllocator(ctx, operationID); err != nil {
					return err
				}
			}
			dispatch, err = getOperationDispatch(ctx, tx.rw, operationID)
			if err != nil {
				return err
			}
		}
		operation, err := tx.GetOperation(ctx, operationID)
		if err != nil {
			return err
		}
		if status.State == domain.OperationStateSucceeded && operation.State == domain.OperationStateUncertain {
			// Provider success resolves execution uncertainty. The Operation still
			// owns its locks while the ordinary resource/inventory commit finishes.
			changed, err := tx.rw.ExecContext(ctx, `UPDATE operations SET state = 'running', error_code = '', error_message = ''
				WHERE id = ? AND state = 'uncertain'`, operationID)
			if err != nil {
				return dbError(err)
			}
			if err := requireChanged(changed); err != nil {
				return err
			}
			operation.State = domain.OperationStateRunning
			operation.ErrorCode, operation.ErrorMessage = "", ""
		}
		switch status.State {
		case domain.OperationStateQueued, domain.OperationStateRunning, domain.OperationStateCancelRequested:
			phase := "node_" + status.Phase
			if operation.Phase != phase || operation.ProviderTaskRef != status.ProviderTaskRef {
				return tx.RecordOperationProgress(ctx, operationID, phase, status.ProviderTaskRef)
			}
		case domain.OperationStateSucceeded:
			if current.Method == nodeproto.MethodServerProvision ||
				current.Method == nodeproto.MethodServerReinstall ||
				current.Method == nodeproto.MethodServerRescue {
				if err := tx.completeGuestCredential(ctx, operation); err != nil {
					return err
				}
			}
			if current.Method == nodeproto.MethodServerPasswordReset {
				if operation.State != domain.OperationStateRunning && operation.State != domain.OperationStateUncertain {
					return fmt.Errorf("%w: password reset cannot resolve Manager state %s", ErrConflict, operation.State)
				}
				if err := tx.applyInputOperationSecret(ctx, operation, domain.OperationSecretPasswordReset); err != nil {
					return err
				}
				if err := tx.supersedePasswordResetCredential(ctx, operation); err != nil {
					return err
				}
				phase := "provider_succeeded"
				var applied nodeproto.PasswordResetResult
				if err := json.Unmarshal(nodeResult, &applied); err != nil || applied.Validate() != nil {
					return fmt.Errorf("%w: password reset application result is invalid", ErrConflict)
				}
				if applied.Application == "next_boot" {
					phase = "pending_reboot"
				}
				if _, err := tx.FinishOperation(ctx, operationID, operation.State, OperationFinish{
					State: domain.OperationStateSucceeded, Phase: phase,
					ProviderTaskRef: status.ProviderTaskRef,
				}); err != nil {
					return err
				}
			} else if operation.Type == domain.OperationTypeServerRebind || isResourceMutation(operation.Type) ||
				operation.Type == domain.OperationTypeBackupCreate || operation.Type == domain.OperationTypeBackupVerify ||
				operation.Type == domain.OperationTypeBackupDelete ||
				operation.Type == domain.OperationTypeImageImport || operation.Type == domain.OperationTypeImageDelete ||
				operation.Type == domain.OperationTypeHostNetworkApply || operation.Type == domain.OperationTypeHostNICPolicyApply {
				if err := tx.RecordOperationProgress(ctx, operationID, "awaiting_resource_commit", status.ProviderTaskRef); err != nil {
					return err
				}
			} else if err := tx.RecordOperationProgress(ctx, operationID, "awaiting_inventory", status.ProviderTaskRef); err != nil {
				return err
			}
		case domain.OperationStateUncertain:
			phase := operation.Phase
			if status.Deletion != nil || strings.HasPrefix(status.Phase, "deletion_") {
				phase = status.Phase
			}
			if operation.State == domain.OperationStateRunning || operation.State == domain.OperationStateCancelRequested {
				if !strings.HasPrefix(status.Phase, "deletion_") {
					phase = "node_uncertain"
				}
				if err := tx.finishGuestCredential(ctx, operationID, "uncertain"); err != nil {
					return err
				}
				if current.Method == nodeproto.MethodServerReinstall {
					if err := tx.markReinstallUncertain(ctx, operationID); err != nil {
						return err
					}
				} else if current.Method == nodeproto.MethodServerMigrate || current.Method == nodeproto.MethodServerRebind {
					if err := tx.markBindingIntentUncertain(ctx, operationID); err != nil {
						return err
					}
				} else if current.Method == nodeproto.MethodServerConfigure {
					if err := tx.markConfigurationReservationUncertain(ctx, operationID); err != nil {
						return err
					}
				} else if isResourceMutation(operation.Type) {
					if err := tx.markResourceMutationUncertain(ctx, operation); err != nil {
						return err
					}
				} else if operation.Type == domain.OperationTypeImageImport {
					if err := tx.markImageImportUncertain(ctx, operation); err != nil {
						return err
					}
				}
			}
			code := status.ErrorCode
			if code == "" {
				code = "node_operation_uncertain"
			}
			if operation.State == domain.OperationStateRunning || operation.State == domain.OperationStateCancelRequested ||
				operation.State == domain.OperationStateUncertain &&
					(operation.ErrorCode != code || operation.ProviderTaskRef != status.ProviderTaskRef || operation.Phase != phase) {
				if _, err := tx.FinishOperation(ctx, operationID, operation.State, OperationFinish{
					State: domain.OperationStateUncertain, Phase: phase,
					ProviderTaskRef: status.ProviderTaskRef, ErrorCode: code,
				}); err != nil {
					return err
				}
			}
		case domain.OperationStateFailed:
			if operation.State != domain.OperationStateRunning && operation.State != domain.OperationStateCancelRequested &&
				operation.State != domain.OperationStateUncertain {
				return fmt.Errorf("%w: failed Node result cannot resolve Manager state %s", ErrConflict, operation.State)
			}
			if status.ErrorCode == "volume_retained" {
				if err := tx.retainUnattachedVolume(ctx, operation, current, *status.RetainedVolume); err != nil {
					return err
				}
			} else if current.Method == nodeproto.MethodServerDestroy && status.Phase == "destroy_not_started" {
				if err := tx.releaseUnexecutedDispatch(ctx, operation, current, "rejected"); err != nil {
					return err
				}
			} else if operation.Type == domain.OperationTypeServerDestroy {
				serverID, err := singleServerResource(operation.Resources)
				if err != nil {
					return err
				}
				if _, err := tx.MarkServerError(ctx, serverID); err != nil {
					return err
				}
			} else {
				if current.Method == nodeproto.MethodServerMigrate && status.Phase != "provider_rejected" {
					return fmt.Errorf("%w: accepted PVE migration failure must be uncertain", ErrConflict)
				}
				if err := tx.releaseFailedDispatch(ctx, operation, current, "rejected", status.ErrorCode); err != nil {
					return err
				}
			}
			code := status.ErrorCode
			if code == "" {
				code = "node_operation_failed"
			}
			phase := "node_rejected"
			if status.Phase == "execution_stopped" && code == "execution_result_unknown" {
				phase = "execution_stopped"
			}
			if code == "volume_retained" {
				phase = "volume_retained"
			}
			finished, err := tx.FinishOperation(ctx, operationID, operation.State, OperationFinish{
				State: domain.OperationStateFailed, Phase: phase,
				ProviderTaskRef: status.ProviderTaskRef, ErrorCode: code,
				Reviewed: code == "volume_retained" || status.Phase == "deletion_confirmed" && code == "deletion_incomplete_confirmed",
			})
			if err != nil {
				return err
			}
			if current.Method == nodeproto.MethodServerConfigure && status.Phase == "provider_rejected" {
				rollout, ok, err := readNativeConfigRollout(ctx, tx.rw, operationID)
				if err != nil {
					return err
				}
				if ok && rollout.Continue != "" {
					serverID, err := singleServerResource(finished.Resources)
					if err != nil {
						return err
					}
					binding, err := tx.CurrentBinding(ctx, serverID)
					if err != nil {
						return err
					}
					if _, _, err := tx.createNativeConfigContinuation(ctx, finished, binding, rollout.Continue); err != nil {
						return err
					}
				}
			}
		case domain.OperationStateCancelled:
			if current.Method == nodeproto.MethodServerProvision {
				if operation.State != domain.OperationStateCancelRequested {
					return fmt.Errorf("%w: Node cancellation was not requested by Manager", ErrConflict)
				}
				if _, err := tx.FinishOperation(ctx, operationID, operation.State, OperationFinish{
					State: domain.OperationStateUncertain, Phase: "provision_cancel_reconcile",
					ProviderTaskRef: status.ProviderTaskRef, ErrorCode: "provision_cancel_requires_reconciliation",
				}); err != nil {
					return err
				}
				break
			}
			if operation.State != domain.OperationStateCancelRequested {
				return fmt.Errorf("%w: Node cancellation was not requested by Manager", ErrConflict)
			}
			if _, err := tx.FinishOperation(ctx, operationID, operation.State, OperationFinish{
				State: domain.OperationStateCancelled, Phase: "provider_cancelled",
				ProviderTaskRef: status.ProviderTaskRef,
			}); err != nil {
				return err
			}
		}
		return nil
	})
	return dispatch, err
}

// ReconcileAndCompleteLifecycle commits current backend observations alongside
// the Node's completed action, without requiring that a transient power state persist.
func (s *Platform) ReconcileAndCompleteLifecycle(ctx context.Context, operationID domain.OperationID, inventory InventorySnapshot) (domain.Operation, error) {
	var completed domain.Operation
	err := s.Write(ctx, func(tx *PlatformTx) error {
		operation, err := tx.GetOperation(ctx, operationID)
		if err != nil {
			return err
		}
		switch operation.Type {
		case domain.OperationTypeServerStart, domain.OperationTypeServerReboot, domain.OperationTypeServerUnsuspend,
			domain.OperationTypeServerSuspend, domain.OperationTypeServerShutdown, domain.OperationTypeServerPowerOff:
		default:
			return fmt.Errorf("%w: Operation is not a completed lifecycle action", ErrInvalid)
		}
		if operation.State != domain.OperationStateRunning && operation.State != domain.OperationStateCancelRequested {
			return fmt.Errorf("%w: lifecycle Operation is not awaiting inventory", ErrConflict)
		}
		dispatch, err := getOperationDispatch(ctx, tx.rw, operationID)
		if err != nil {
			return err
		}
		if dispatch.State != OperationDispatchAcknowledged || dispatch.NodeState != domain.OperationStateSucceeded ||
			inventory.CapturedAt.IsZero() || inventory.CapturedAt.Before(dispatch.CreatedAt.Add(-time.Minute)) ||
			inventory.CapturedAt.After(tx.now.Add(time.Minute)) {
			return fmt.Errorf("%w: successful lifecycle dispatch and fresh inventory are required", ErrConflict)
		}
		serverID, err := singleServerResource(operation.Resources)
		if err != nil {
			return err
		}
		binding, err := tx.CurrentBinding(ctx, serverID)
		if err != nil {
			return err
		}
		if binding.Generation != operation.BindingGeneration || binding.HostID != dispatch.HostID {
			return fmt.Errorf("%w: lifecycle Binding changed", ErrConflict)
		}
		if operation.Type == domain.OperationTypeServerSuspend || operation.Type == domain.OperationTypeServerUnsuspend {
			if err := tx.acceptSuspensionObservation(ctx, binding, inventory); err != nil {
				return err
			}
		}
		if err := tx.reconcileBindingInventory(ctx, binding, dispatch, inventory); err != nil {
			return err
		}
		var power domain.PowerState
		var generation uint64
		var stale bool
		if err := tx.rw.QueryRowContext(ctx, `SELECT power_state, binding_generation, stale
			FROM observed_servers WHERE server_id = ?`, serverID).Scan(&power, &generation, &stale); err != nil {
			return err
		}
		if generation != binding.Generation || stale || power == domain.PowerStateUnknown {
			return fmt.Errorf("%w: current Provider observation is required", ErrConflict)
		}
		// The Node owns execution completion. Later Guest or out-of-band power
		// changes update current observation without reopening the finished action.
		completed, err = tx.FinishOperation(ctx, operationID, operation.State, OperationFinish{
			State: domain.OperationStateSucceeded, Phase: "provider_succeeded",
			ProviderTaskRef: dispatch.ProviderTaskRef,
		})
		return err
	})
	return completed, err
}

func (tx *PlatformTx) reconcileBindingInventory(ctx context.Context, binding domain.ServerBinding,
	dispatch OperationDispatch, inventory InventorySnapshot) error {
	if binding.PVE != nil {
		if inventory.Profile != domain.NodeProfilePVE || inventory.PVE == nil || inventory.Native != nil {
			return fmt.Errorf("%w: PVE Binding received non-PVE inventory", ErrConflict)
		}
		return tx.ReconcilePVEInventorySnapshot(ctx, binding.ProviderID, binding.HostID,
			dispatch.InstallationID, inventory.CapturedAt, *inventory.PVE, inventory.Bindings)
	}
	if binding.Native != nil {
		if inventory.Profile != domain.NodeProfileNativeQEMU || inventory.Native == nil || inventory.PVE != nil {
			return fmt.Errorf("%w: Native Binding received non-Native inventory", ErrConflict)
		}
		return tx.ReconcileNativeInventorySnapshot(ctx, binding.ProviderID, binding.HostID,
			dispatch.InstallationID, inventory.CapturedAt, *inventory.Native)
	}
	return fmt.Errorf("stored Binding has no backend identity")
}

func validNodeOperationState(state domain.OperationState) bool {
	switch state {
	case domain.OperationStateQueued, domain.OperationStateRunning, domain.OperationStateCancelRequested, domain.OperationStateSucceeded,
		domain.OperationStateFailed, domain.OperationStateCancelled, domain.OperationStateUncertain:
		return true
	default:
		return false
	}
}

func validateDispatchNodeResult(dispatch OperationDispatch, state domain.OperationState, raw json.RawMessage) (json.RawMessage, error) {
	if state != domain.OperationStateSucceeded {
		if len(raw) != 0 {
			return nil, fmt.Errorf("%w: non-success Node result must be empty", ErrConflict)
		}
		return nil, nil
	}
	if dispatch.Method == nodeproto.MethodServerPasswordReset {
		canonical, err := canonicalJSON(raw, 4096)
		if err != nil {
			return nil, fmt.Errorf("%w: password reset application result is invalid", ErrConflict)
		}
		var applied nodeproto.PasswordResetResult
		if json.Unmarshal(canonical, &applied) != nil || applied.Validate() != nil {
			return nil, fmt.Errorf("%w: password reset application result is invalid", ErrConflict)
		}
		return canonical, nil
	}
	if dispatch.Method != nodeproto.MethodServerProvision && dispatch.Method != nodeproto.MethodServerImport &&
		dispatch.Method != nodeproto.MethodServerReinstall && dispatch.Method != nodeproto.MethodServerMigrate &&
		dispatch.Method != nodeproto.MethodServerRescue &&
		dispatch.Method != nodeproto.MethodServerRebind &&
		dispatch.Method != nodeproto.MethodServerConfigure && dispatch.Method != nodeproto.MethodServerNormalize &&
		dispatch.Method != nodeproto.MethodServerVolumeGrow &&
		dispatch.Method != nodeproto.MethodServerVolumeChange && dispatch.Method != nodeproto.MethodServerNICChange &&
		dispatch.Method != nodeproto.MethodServerMediaMount && dispatch.Method != nodeproto.MethodServerMediaEject {
		if dispatch.Method == nodeproto.MethodImageImport {
			canonical, err := canonicalJSON(raw, 64<<10)
			if err != nil {
				return nil, fmt.Errorf("%w: Node Image import result is invalid", ErrConflict)
			}
			request, requestErr := nodeproto.DecodePayload[nodeproto.ImageImportRequest](dispatch.Payload, 1<<20)
			result, resultErr := nodeproto.DecodePayload[nodeproto.ImageImportResult](canonical, 64<<10)
			if requestErr != nil || request.ValidateIntent() != nil || resultErr != nil || !result.Matches(request) {
				return nil, fmt.Errorf("%w: Node Image import result differs from dispatch", ErrConflict)
			}
			return canonical, nil
		}
		if dispatch.Method == nodeproto.MethodImageDelete {
			canonical, err := canonicalJSON(raw, 64<<10)
			if err != nil {
				return nil, fmt.Errorf("%w: Node Image delete result is invalid", ErrConflict)
			}
			request, requestErr := nodeproto.DecodePayload[nodeproto.ImageDeleteRequest](dispatch.Payload, 1<<20)
			result, resultErr := nodeproto.DecodePayload[nodeproto.ImageDeleteResult](canonical, 64<<10)
			if requestErr != nil || request.Validate() != nil || resultErr != nil || result.Validate() != nil ||
				result.CopyID != request.CopyID {
				return nil, fmt.Errorf("%w: Node Image delete result differs from dispatch", ErrConflict)
			}
			return canonical, nil
		}
		if dispatch.Method == nodeproto.MethodHostNetworkApply {
			canonical, err := canonicalJSON(raw, 1<<20)
			if err != nil {
				return nil, fmt.Errorf("%w: Node Host network result is invalid", ErrConflict)
			}
			request, requestErr := nodeproto.DecodePayload[nodeproto.HostNetworkApplyRequest](dispatch.Payload, 1<<20)
			result, resultErr := nodeproto.DecodePayload[nodeproto.HostNetworkApplyResult](canonical, 1<<20)
			if requestErr != nil || request.Validate() != nil || resultErr != nil || !result.Matches(request) {
				return nil, fmt.Errorf("%w: Node Host network result differs from dispatch", ErrConflict)
			}
			return canonical, nil
		}
		if dispatch.Method == nodeproto.MethodNICPolicyApply {
			canonical, err := canonicalJSON(raw, 64<<10)
			if err != nil {
				return nil, fmt.Errorf("%w: Node NIC policy result is invalid", ErrConflict)
			}
			request, requestErr := nodeproto.DecodePayload[nodeproto.NICPolicyApplyRequest](dispatch.Payload, nodeproto.MaximumNICPolicyPayload)
			result, resultErr := nodeproto.DecodePayload[nodeproto.NICPolicyApplyResult](canonical, 64<<10)
			if requestErr != nil || request.Validate() != nil || resultErr != nil || !result.Matches(request) {
				return nil, fmt.Errorf("%w: Node NIC policy result differs from dispatch", ErrConflict)
			}
			return canonical, nil
		}
		if dispatch.Method == nodeproto.MethodBackupCreate {
			return validateBackupDispatchResult(dispatch, raw)
		}
		if dispatch.Method == nodeproto.MethodBackupVerify {
			return validateBackupVerifyDispatchResult(dispatch, raw)
		}
		if dispatch.Method == nodeproto.MethodBackupDelete {
			return validateBackupDeleteDispatchResult(dispatch, raw)
		}
		if dispatch.Method == nodeproto.MethodBackupRestore {
			return validateBackupRestoreDispatchResult(dispatch, raw)
		}
		if len(raw) != 0 {
			return nil, fmt.Errorf("%w: Node method returned an unsupported result", ErrConflict)
		}
		return nil, nil
	}
	canonical, err := canonicalJSON(raw, 64<<10)
	if err != nil {
		return nil, fmt.Errorf("%w: Node provision result is invalid", ErrConflict)
	}
	if dispatch.Method == nodeproto.MethodServerVolumeGrow {
		request, requestErr := nodeproto.DecodePayload[nodeproto.ServerVolumeGrowRequest](dispatch.Payload, 1<<20)
		result, resultErr := nodeproto.DecodePayload[nodeproto.ServerVolumeGrowResult](canonical, 64<<10)
		nativeFactExpected := requestErr == nil && request.Target.Native != nil
		if requestErr != nil || request.Validate() != nil || resultErr != nil || result.Validate() != nil ||
			result.VolumeID != request.VolumeID || result.ObjectID != request.ObjectID ||
			result.SizeBytes != request.RequestedSize || (result.NativeObject != nil) != nativeFactExpected {
			return nil, fmt.Errorf("%w: Node Server Volume growth result is invalid", ErrConflict)
		}
		return canonical, nil
	}
	if dispatch.Method == nodeproto.MethodServerRescue {
		request, requestErr := nodeproto.DecodePayload[nodeproto.NativeRescueRequest](dispatch.Payload, 1<<20)
		result, resultErr := nodeproto.DecodePayload[nodeproto.NativeRescueResult](canonical, 64<<10)
		if requestErr != nil || request.ValidateIntent() != nil || resultErr != nil || !result.Matches(request) {
			return nil, fmt.Errorf("%w: Node rescue result differs from dispatch", ErrConflict)
		}
		return canonical, nil
	}
	if dispatch.Method == nodeproto.MethodServerNormalize {
		request, requestErr := nodeproto.DecodePayload[nodeproto.NativeNormalizationRequest](dispatch.Payload,
			nodeproto.MaximumServerNormalizePayload)
		result, resultErr := nodeproto.DecodePayload[nodeproto.NativeNormalizationResult](canonical, 64<<10)
		if requestErr != nil || resultErr != nil || !result.Matches(request) {
			return nil, fmt.Errorf("%w: Node Native normalization result is invalid", ErrConflict)
		}
		return canonical, nil
	}
	if dispatch.Method == nodeproto.MethodServerVolumeChange {
		request, requestErr := nodeproto.DecodePayload[nodeproto.ServerVolumeChangeRequest](dispatch.Payload, 1<<20)
		result, resultErr := nodeproto.DecodePayload[nodeproto.ServerVolumeChangeResult](canonical, 64<<10)
		nativeFactExpected := requestErr == nil && request.Target.Native != nil && request.Change != domain.VolumeDelete
		if requestErr != nil || request.Validate() != nil || resultErr != nil || result.Validate() != nil ||
			result.VolumeID != request.VolumeID || result.Change != request.Change ||
			result.DeviceIndex != request.DeviceIndex || result.SizeBytes != request.SizeBytes ||
			(result.NativeObject != nil) != nativeFactExpected {
			return nil, fmt.Errorf("%w: Node Server Volume result differs from dispatch", ErrConflict)
		}
		return canonical, nil
	}
	if dispatch.Method == nodeproto.MethodServerNICChange {
		request, requestErr := nodeproto.DecodePayload[nodeproto.ServerNICChangeRequest](dispatch.Payload, 1<<20)
		result, resultErr := nodeproto.DecodePayload[nodeproto.ServerNICChangeResult](canonical, 64<<10)
		identity := request.After
		if identity == nil {
			identity = request.Before
		}
		if requestErr != nil || request.Validate() != nil || resultErr != nil || result.Validate() != nil ||
			identity == nil || result.NICID != identity.NICID || result.Change != request.Change {
			return nil, fmt.Errorf("%w: Node Server NIC result differs from dispatch", ErrConflict)
		}
		return canonical, nil
	}
	if dispatch.Method == nodeproto.MethodServerMediaMount || dispatch.Method == nodeproto.MethodServerMediaEject {
		var envelope struct {
			Target nodeproto.ServerTarget `json:"target"`
		}
		if err := json.Unmarshal(dispatch.Payload, &envelope); err != nil || envelope.Target.Validate() != nil {
			return nil, fmt.Errorf("%w: media target is invalid", ErrConflict)
		}
		if envelope.Target.PVE != nil {
			result, resultErr := nodeproto.DecodePayload[nodeproto.PVEMediaResult](canonical, 64<<10)
			if resultErr != nil || result.Validate() != nil {
				return nil, fmt.Errorf("%w: Node PVE media result is invalid", ErrConflict)
			}
			if dispatch.Method == nodeproto.MethodServerMediaMount {
				request, requestErr := nodeproto.DecodePayload[nodeproto.PVEMediaMountRequest](dispatch.Payload, 1<<20)
				if requestErr != nil || request.Validate() != nil || !result.Mounted ||
					result.AssignmentID != request.Source.AssignmentID || result.Slot != request.Slot ||
					result.VolumeID != request.Source.VolumeID {
					return nil, fmt.Errorf("%w: Node PVE media mount result differs from dispatch", ErrConflict)
				}
			} else {
				request, requestErr := nodeproto.DecodePayload[nodeproto.PVEMediaEjectRequest](dispatch.Payload, 1<<20)
				if requestErr != nil || request.Validate() != nil || result.Mounted ||
					result.AssignmentID != request.AssignmentID || result.Slot != request.Slot {
					return nil, fmt.Errorf("%w: Node PVE media eject result differs from dispatch", ErrConflict)
				}
			}
			return canonical, nil
		}
		result, resultErr := nodeproto.DecodePayload[nodeproto.NativeMediaResult](canonical, 64<<10)
		if resultErr != nil || result.Validate() != nil {
			return nil, fmt.Errorf("%w: Node Native media result is invalid", ErrConflict)
		}
		if dispatch.Method == nodeproto.MethodServerMediaMount {
			request, requestErr := nodeproto.DecodePayload[nodeproto.NativeMediaMountRequest](dispatch.Payload, 1<<20)
			if requestErr != nil || request.Validate() != nil || !result.Mounted ||
				result.AssignmentID != request.Source.AssignmentID || result.Slot != request.Slot ||
				result.ObjectID != request.Source.ObjectID {
				return nil, fmt.Errorf("%w: Node Native media mount result differs from dispatch", ErrConflict)
			}
		} else {
			request, requestErr := nodeproto.DecodePayload[nodeproto.NativeMediaEjectRequest](dispatch.Payload, 1<<20)
			if requestErr != nil || request.Validate() != nil || result.Mounted ||
				result.AssignmentID != request.AssignmentID || result.Slot != request.Slot {
				return nil, fmt.Errorf("%w: Node Native media eject result differs from dispatch", ErrConflict)
			}
		}
		return canonical, nil
	}
	if dispatch.Method == nodeproto.MethodServerReinstall {
		request, err := nodeproto.DecodePayload[nodeproto.ServerReinstallRequest](dispatch.Payload, 1<<20)
		result, resultErr := nodeproto.DecodePayload[nodeproto.ServerReinstallResult](canonical, 64<<10)
		if err != nil || request.ValidateIntent() != nil || resultErr != nil || result.Validate() != nil ||
			request.PVE != nil != (result.PVE != nil) || request.Native != nil != (result.Native != nil) ||
			result.StartError != "" && (request.PVE == nil || !request.PVE.Start) {
			return nil, fmt.Errorf("%w: Node reinstall result is invalid", ErrConflict)
		}
		if result.Native != nil && (request.Native == nil ||
			result.Native.DomainUUID != request.Native.Target.Native.DomainUUID ||
			result.Native.SystemVolume.VolumeID != request.Native.SystemVolume.VolumeID ||
			result.Native.SystemVolume.ObjectPath != request.Native.SystemVolume.ObjectPath) {
			return nil, fmt.Errorf("%w: Node Native reinstall result differs from dispatch", ErrConflict)
		}
		return canonical, nil
	}
	if dispatch.Method == nodeproto.MethodServerMigrate {
		request, requestErr := nodeproto.DecodePayload[nodeproto.PVEMigrateRequest](dispatch.Payload, 1<<20)
		result, resultErr := nodeproto.DecodePayload[nodeproto.PVEMigrateResult](canonical, 64<<10)
		if requestErr != nil || request.Validate() != nil || resultErr != nil || result.Validate() != nil ||
			result.Inspection.NodeName != request.TargetNode ||
			result.Inspection.Request.GuestType != request.CurrentTarget.PVE.GuestType ||
			result.Inspection.Request.VMID != request.CurrentTarget.PVE.VMID {
			return nil, fmt.Errorf("%w: Node PVE migration result is invalid", ErrConflict)
		}
		return canonical, nil
	}
	if dispatch.Method == nodeproto.MethodServerRebind {
		request, requestErr := nodeproto.DecodePayload[nodeproto.PVERebindRequest](dispatch.Payload, 1<<20)
		result, resultErr := nodeproto.DecodePayload[nodeproto.PVERebindResult](canonical, 1<<20)
		if requestErr != nil || request.Validate() != nil || resultErr != nil || !result.Matches(request) {
			return nil, fmt.Errorf("%w: Node PVE rebind result is invalid", ErrConflict)
		}
		return canonical, nil
	}
	var envelope struct {
		Operation nodeproto.OperationMeta `json:"operation"`
		Target    nodeproto.ServerTarget  `json:"target"`
	}
	if err := json.Unmarshal(dispatch.Payload, &envelope); err != nil || envelope.Target.Validate() != nil ||
		envelope.Operation.Validate() != nil {
		return nil, fmt.Errorf("stored Node dispatch target is invalid")
	}
	if dispatch.Method == nodeproto.MethodServerProvision {
		if envelope.Target.Native != nil {
			result, err := nodeproto.DecodePayload[nodeproto.NativeProvisionResult](canonical, 64<<10)
			if err != nil || result.Validate() != nil {
				return nil, fmt.Errorf("%w: Node Native provision result is invalid", ErrConflict)
			}
		} else {
			result, err := nodeproto.DecodePayload[nodeproto.PVEProvisionResult](canonical, 64<<10)
			if err != nil || result.Validate() != nil {
				return nil, fmt.Errorf("%w: Node PVE provision result is invalid", ErrConflict)
			}
		}
	} else if dispatch.Method == nodeproto.MethodServerImport {
		if envelope.Target.Native != nil {
			request, requestErr := nodeproto.DecodePayload[nodeproto.NativeImportRequest](dispatch.Payload, 1<<20)
			result, resultErr := nodeproto.DecodePayload[nodeproto.NativeImportResult](canonical, 64<<10)
			if requestErr != nil || request.Validate() != nil || resultErr != nil || result.Validate() != nil ||
				result.PreviousConfigurationDigest != request.ExpectedDigest ||
				result.Observation.ConfigurationDigest == request.ExpectedDigest ||
				!nativeImportResultMatches(request, result.Observation) {
				return nil, fmt.Errorf("%w: Node Native import result is invalid", ErrConflict)
			}
		} else {
			request, requestErr := nodeproto.DecodePayload[nodeproto.PVEImportRequest](dispatch.Payload, 1<<20)
			result, resultErr := nodeproto.DecodePayload[nodeproto.PVEImportResult](canonical, 64<<10)
			if requestErr != nil || request.Validate() != nil || resultErr != nil || result.Validate() != nil ||
				result.Inspection.ConfigurationDigest != request.ExpectedDigest ||
				result.Inspection.Request.GuestType != request.Target.PVE.GuestType ||
				result.Inspection.Request.VMID != request.Target.PVE.VMID {
				return nil, fmt.Errorf("%w: Node PVE import result is invalid", ErrConflict)
			}
		}
	} else if envelope.Target.Native != nil {
		result, err := nodeproto.DecodePayload[nodeproto.NativeConfigureResult](canonical, 64<<10)
		if err != nil || result.Validate() != nil {
			return nil, fmt.Errorf("%w: Node Native configuration result is invalid", ErrConflict)
		}
	} else {
		result, err := nodeproto.DecodePayload[nodeproto.PVEConfigureResult](canonical, 64<<10)
		if err != nil || result.Validate() != nil {
			return nil, fmt.Errorf("%w: Node PVE configuration result is invalid", ErrConflict)
		}
	}
	return canonical, nil
}

func validateBackupDispatchResult(dispatch OperationDispatch, raw json.RawMessage) (json.RawMessage, error) {
	canonical, err := canonicalJSON(raw, 64<<10)
	if err != nil {
		return nil, fmt.Errorf("%w: Node Backup result is invalid", ErrConflict)
	}
	request, requestErr := nodeproto.DecodePayload[nodeproto.BackupCreateRequest](dispatch.Payload, 3<<20)
	result, resultErr := nodeproto.DecodePayload[nodeproto.BackupCreateResult](canonical, 64<<10)
	if requestErr != nil || request.ValidateIntent() != nil || resultErr != nil || result.Validate() != nil ||
		!request.MatchesLineage(result) || !request.AcceptsConsistency(result.Consistency) ||
		!sameBackupVolumeResult(request.Volumes, result.Volumes) {
		return nil, fmt.Errorf("%w: Node Backup result differs from dispatch", ErrConflict)
	}
	return canonical, nil
}

func validateBackupVerifyDispatchResult(dispatch OperationDispatch, raw json.RawMessage) (json.RawMessage, error) {
	canonical, err := canonicalJSON(raw, 64<<10)
	if err != nil {
		return nil, fmt.Errorf("%w: Node Backup verify result is invalid", ErrConflict)
	}
	request, requestErr := nodeproto.DecodePayload[nodeproto.BackupVerifyRequest](dispatch.Payload, 1<<20)
	result, resultErr := nodeproto.DecodePayload[nodeproto.BackupVerifyResult](canonical, 64<<10)
	if requestErr != nil || request.ValidateIntent() != nil || resultErr != nil || result.Validate() != nil ||
		result.BackupID != request.BackupID {
		return nil, fmt.Errorf("%w: Node Backup verify result differs from dispatch", ErrConflict)
	}
	return canonical, nil
}

func validateBackupDeleteDispatchResult(dispatch OperationDispatch, raw json.RawMessage) (json.RawMessage, error) {
	canonical, err := canonicalJSON(raw, 64<<10)
	if err != nil {
		return nil, fmt.Errorf("%w: Node Backup delete result is invalid", ErrConflict)
	}
	request, requestErr := nodeproto.DecodePayload[nodeproto.BackupDeleteRequest](dispatch.Payload, 1<<20)
	result, resultErr := nodeproto.DecodePayload[nodeproto.BackupDeleteResult](canonical, 64<<10)
	if requestErr != nil || request.ValidateIntent() != nil || resultErr != nil || result.Validate() != nil ||
		result.BackupID != request.BackupID {
		return nil, fmt.Errorf("%w: Node Backup delete result differs from dispatch", ErrConflict)
	}
	return canonical, nil
}

func validateBackupRestoreDispatchResult(dispatch OperationDispatch, raw json.RawMessage) (json.RawMessage, error) {
	canonical, err := canonicalJSON(raw, 64<<10)
	if err != nil {
		return nil, fmt.Errorf("%w: Node Backup restore result is invalid", ErrConflict)
	}
	request, requestErr := nodeproto.DecodePayload[nodeproto.BackupRestoreRequest](dispatch.Payload, 3<<20)
	result, resultErr := nodeproto.DecodePayload[nodeproto.BackupRestoreResult](canonical, 64<<10)
	if requestErr != nil || request.ValidateIntent() != nil || resultErr != nil || result.Validate() != nil ||
		!result.Matches(request) {
		return nil, fmt.Errorf("%w: Node Backup restore result differs from dispatch", ErrConflict)
	}
	return canonical, nil
}

func safeNodeStatusPhase(phase string) bool {
	if len(phase) == 0 || len(phase) > 64 || phase[0] < 'a' || phase[0] > 'z' {
		return false
	}
	for index := 1; index < len(phase); index++ {
		character := phase[index]
		if character != '_' && (character < 'a' || character > 'z') &&
			(character < '0' || character > '9') {
			return false
		}
	}
	return true
}

func (tx *PlatformTx) releaseProvisioningWithoutBackend(ctx context.Context, operationID domain.OperationID, tombstoneReason string) error {
	if tombstoneReason == "" || len(tombstoneReason) > 128 {
		return fmt.Errorf("%w: provisioning tombstone reason is invalid", ErrInvalid)
	}
	intent, err := tx.getBindingIntent(ctx, operationID)
	if err != nil {
		return err
	}
	if intent.State != domain.BindingIntentReserved {
		return fmt.Errorf("%w: Binding intent is not releasable", ErrConflict)
	}
	if err := tx.releasePVEAllocator(ctx, operationID); err != nil {
		return err
	}
	var reservationID domain.OperationID
	err = tx.rw.QueryRowContext(ctx, `SELECT reservation_operation_id FROM server_preallocations
		WHERE server_id = ? AND operation_id = ?`, intent.ServerID, operationID).Scan(&reservationID)
	if err != nil && !errorsIsNoRows(err) {
		return err
	}
	if reservationID != "" {
		if err := tx.transferPreallocationResources(ctx, operationID, reservationID); err != nil {
			return err
		}
	} else if err := tx.releaseProvisioningResources(ctx, operationID); err != nil {
		return err
	}
	now := databaseTime(tx.now)
	if _, err := tx.rw.ExecContext(ctx, `UPDATE backend_allocations SET state = 'released', updated_at = ?, released_at = ?
		WHERE operation_id = ? AND state = 'reserved'`, now, now, operationID); err != nil {
		return dbError(err)
	}
	result, err := tx.rw.ExecContext(ctx, `UPDATE binding_intents SET state = 'released', updated_at = ?, released_at = ?
		WHERE operation_id = ? AND state = 'reserved'`, now, now, operationID)
	if err != nil {
		return dbError(err)
	}
	if err := requireChanged(result); err != nil {
		return fmt.Errorf("%w: Binding intent is unavailable", ErrConflict)
	}
	if err := tx.releaseProvisioningVolumes(ctx, operationID); err != nil {
		return err
	}
	if err := tx.expirePendingGuestCredential(ctx, operationID); err != nil {
		return err
	}
	if reservationID != "" {
		_, err := tx.rw.ExecContext(ctx, `UPDATE server_preallocations SET operation_id = NULL WHERE server_id = ? AND operation_id = ?`, intent.ServerID, operationID)
		return dbError(err)
	}
	assignment, err := tx.rw.ExecContext(ctx, `UPDATE server_assignments SET effective_until = ?
		WHERE server_id = ? AND effective_until IS NULL AND effective_from < ?`, now, intent.ServerID, now)
	if err != nil {
		return dbError(err)
	}
	if err := requireChanged(assignment); err != nil {
		return fmt.Errorf("%w: initial Owner assignment is unavailable", ErrConflict)
	}
	if _, err := tx.rw.ExecContext(ctx, `UPDATE native_import_candidates
		SET state = 'rejected', updated_at = ? WHERE operation_id = ? AND state = 'adopting'`,
		now, operationID); err != nil {
		return dbError(err)
	}
	_, err = tx.ConfirmServerDeleted(ctx, intent.ServerID, tombstoneReason)
	return err
}

func (tx *PlatformTx) releaseProvisioningResources(ctx context.Context, operationID domain.OperationID) error {
	now := databaseTime(tx.now)
	if _, err := tx.rw.ExecContext(ctx, `UPDATE ip_assignments SET lifecycle = 'released', released_at = ?
		WHERE reservation_operation_id = ? AND lifecycle = 'reserved'`, now, operationID); err != nil {
		return dbError(err)
	}
	if err := tx.releaseIPv4BlockReservationOperation(ctx, operationID, now); err != nil {
		return err
	}
	if _, err := tx.rw.ExecContext(ctx, `UPDATE prefix_delegations SET lifecycle = 'released', released_at = ?
		WHERE reservation_operation_id = ? AND lifecycle = 'reserved'`, now, operationID); err != nil {
		return dbError(err)
	}
	for _, update := range []struct {
		query string
		args  []any
		name  string
	}{
		{`UPDATE nic_placements SET state = 'released', released_at = ?
		  WHERE operation_id = ? AND state = 'reserved'`, []any{now, operationID}, "NIC placement"},
		{`UPDATE server_nics SET lifecycle = 'released', released_at = ?
		  WHERE reservation_operation_id = ? AND lifecycle = 'reserved'`, []any{now, operationID}, "NIC"},
		{`UPDATE resource_reservations SET state = 'released', updated_at = ?, released_at = ?
		  WHERE operation_id = ? AND state = 'reserved'`, []any{now, now, operationID}, "compute reservation"},
	} {
		result, err := tx.rw.ExecContext(ctx, update.query, update.args...)
		if err != nil {
			return dbError(err)
		}
		if err := requireChanged(result); err != nil {
			return fmt.Errorf("%w: %s is unavailable", ErrConflict, update.name)
		}
	}
	return nil
}

func (tx *PlatformTx) releaseProvisioningVolumes(ctx context.Context, operationID domain.OperationID) error {
	now := databaseTime(tx.now)
	if _, err := tx.rw.ExecContext(ctx, `DELETE FROM volume_image_refs ref USING volumes volume
		WHERE ref.volume_id = volume.id AND volume.operation_id = ? AND volume.lifecycle = 'reserved'`, operationID); err != nil {
		return dbError(err)
	}
	volume, err := tx.rw.ExecContext(ctx, `UPDATE volumes SET lifecycle = 'released', deleted_at = ?, updated_at = ?
		WHERE operation_id = ? AND lifecycle = 'reserved'`, now, now, operationID)
	if err != nil {
		return dbError(err)
	}
	if err := requireChanged(volume); err != nil {
		return fmt.Errorf("%w: Volume reservation is unavailable", ErrConflict)
	}
	return nil
}
