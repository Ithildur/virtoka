package store

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/nodeproto"
)

// NativeConfigRollout binds one ordinary configure Operation to the exact
// Host-default pending revision it was created to apply.
type NativeConfigRollout struct {
	Pending     domain.NativeConfigRevisionID
	HostDefault domain.HostDefaultRevisionID
	Continue    domain.Action
}

// NativeConfigRolloutCreate optionally binds a configure Operation to one
// pending revision and a lifecycle action to enqueue after convergence.
type NativeConfigRolloutCreate struct {
	Pending  domain.NativeConfigRevisionID
	Continue domain.Action
}

// NativeConfigRollout returns the optional administrative rollout binding.
func (s *Platform) NativeConfigRollout(ctx context.Context,
	operationID domain.OperationID) (NativeConfigRollout, bool, error) {
	return readNativeConfigRollout(ctx, s.db, operationID)
}

// CreateConfigurationIntent atomically fixes the confirmed Operation and a
// replacement full Host allocation. Capacity checks exclude only this
// Server's existing allocation; concurrent Servers cannot overcommit it.
func (s *Platform) CreateConfigurationIntent(ctx context.Context, input domain.OperationCreate,
	resources domain.ResourceLimits, freshAfter time.Time,
	rollout NativeConfigRolloutCreate) (domain.Operation, bool, error) {
	var operation domain.Operation
	var reused bool
	err := s.Write(ctx, func(tx *PlatformTx) error {
		var err error
		if rollout.Pending != "" {
			operation, reused, err = tx.createConfigurationIntent(ctx, input, resources, freshAfter, rollout)
			return err
		}
		operation, reused, err = tx.submitHardwareChange(ctx, input, &resources, func() (domain.Operation, bool, error) {
			return tx.createConfigurationIntent(ctx, input, resources, freshAfter, rollout)
		})
		return err
	})
	if err != nil {
		return domain.Operation{}, false, err
	}
	return operation, reused, nil
}

func (tx *PlatformTx) createConfigurationIntent(ctx context.Context, input domain.OperationCreate,
	resources domain.ResourceLimits, freshAfter time.Time,
	rollout NativeConfigRolloutCreate) (domain.Operation, bool, error) {
	operation, reused, err := tx.CreateOperation(ctx, input)
	if err != nil {
		return domain.Operation{}, false, err
	}
	if reused {
		return operation, reused, nil
	}
	if operation.Type != domain.OperationTypeServerConfigure {
		return domain.Operation{}, false, fmt.Errorf("%w: configure Operation type is required", ErrInvalid)
	}
	serverID, err := singleServerResource(operation.Resources)
	if err != nil {
		return domain.Operation{}, false, err
	}
	binding, err := tx.CurrentBinding(ctx, serverID)
	if err != nil {
		return domain.Operation{}, false, err
	}
	if binding.Generation != operation.BindingGeneration {
		return domain.Operation{}, false, fmt.Errorf("%w: configuration Binding changed", ErrConflict)
	}
	if binding.Native != nil && rollout.Pending == "" {
		plan, err := tx.currentServerPlan(ctx, serverID)
		if err != nil {
			return domain.Operation{}, false, err
		}
		if !plan.Resources.Contains(resources) {
			return domain.Operation{}, false, fmt.Errorf("%w: configuration exceeds current Plan resources", ErrConflict)
		}
	}
	if rollout.Pending != "" {
		if rollout.Continue != "" && rollout.Continue != domain.ActionServerStart &&
			rollout.Continue != domain.ActionServerReboot {
			return domain.Operation{}, false, fmt.Errorf("%w: Native configuration rollout continuation is invalid", ErrInvalid)
		}
		state, err := tx.nativeConfigState(ctx, serverID)
		if err != nil {
			return domain.Operation{}, false, err
		}
		if state.Pending == nil || state.Pending.ID != rollout.Pending ||
			state.Pending.Source != "host_default" || state.Pending.HostDefault == "" ||
			state.PendingBaseRevision != state.Committed.ID ||
			state.PendingBaseProvider != state.CommittedProviderRev {
			return domain.Operation{}, false, fmt.Errorf("%w: pending Native configuration changed", ErrConflict)
		}
		change, err := nodeproto.DecodePayload[domain.ServerConfigurationChange](operation.Input, 1<<20)
		if err != nil || change.Desired.Native == nil || change.CurrentRevision != state.Committed.Digest ||
			change.CurrentProviderRevision != state.CommittedProviderRev {
			return domain.Operation{}, false, fmt.Errorf("%w: Native configuration rollout intent is invalid", ErrConflict)
		}
		desiredDigest, err := change.Desired.Native.Digest()
		if err != nil || desiredDigest != state.Pending.Digest {
			return domain.Operation{}, false, fmt.Errorf("%w: Native configuration rollout desired state changed", ErrConflict)
		}
		if _, err := tx.rw.ExecContext(ctx, `INSERT INTO native_config_rollouts (
				operation_id, server_id, pending_revision_id, host_default_revision_id,
				continue_action, created_at
			) VALUES (?, ?, ?, ?, ?, ?)`, operation.ID, serverID, rollout.Pending,
			state.Pending.HostDefault, rollout.Continue, databaseTime(tx.now)); err != nil {
			return domain.Operation{}, false, dbError(err)
		}
	}
	// Administrative Host-default rollouts may still run without stopping.
	// Ordinary saved hardware is applied after shutdown and needs only the
	// target allocation.
	if binding.Native != nil && rollout.Pending != "" {
		var allocatedCPU uint32
		var allocatedMemory databaseBytes
		if err := tx.rw.QueryRowContext(ctx, `SELECT COALESCE(MAX(vcpus), 0), COALESCE(MAX(memory_bytes), 0)
				FROM resource_reservations WHERE server_id = ? AND host_id = ? AND state = 'allocated'`,
			serverID, binding.HostID).Scan(&allocatedCPU, &allocatedMemory); err != nil {
			return domain.Operation{}, false, err
		}
		memory, err := readDBBytes(allocatedMemory)
		if err != nil {
			return domain.Operation{}, false, err
		}
		resources.VCPUs = max(resources.VCPUs, allocatedCPU)
		resources.MemoryBytes = max(resources.MemoryBytes, memory)
	}
	_, err = tx.reserveHostResourcesExcept(ctx, operation.ID, binding.ProviderID, binding.HostID,
		serverID, resources, freshAfter, serverID)
	if err != nil {
		return domain.Operation{}, false, err
	}
	return operation, reused, nil
}

// RejectQueuedConfiguration terminates a confirmed plan only while no Node
// dispatch exists. It releases the replacement reservation and preserves the
// old allocation.
func (s *Platform) RejectQueuedConfiguration(ctx context.Context, operationID domain.OperationID, code string) (domain.Operation, error) {
	if code == "" || len(code) > 128 {
		return domain.Operation{}, fmt.Errorf("%w: configuration rejection code is invalid", ErrInvalid)
	}
	var operation domain.Operation
	err := s.Write(ctx, func(tx *PlatformTx) error {
		current, err := tx.GetOperation(ctx, operationID)
		if err != nil {
			return err
		}
		if current.Type != domain.OperationTypeServerConfigure || current.State != domain.OperationStateQueued {
			return fmt.Errorf("%w: queued configuration Operation is required", ErrConflict)
		}
		var dispatches uint64
		if err := tx.rw.QueryRowContext(ctx, `SELECT COUNT(*) FROM operation_dispatches WHERE operation_id = ?`, operationID).Scan(&dispatches); err != nil {
			return err
		}
		if dispatches != 0 {
			return fmt.Errorf("%w: configuration was already dispatched", ErrConflict)
		}
		if err := tx.releaseConfigurationReservation(ctx, operationID); err != nil {
			return err
		}
		rollout, isRollout, err := readNativeConfigRollout(ctx, tx.rw, operationID)
		if err != nil {
			return err
		}
		serverID, err := singleServerResource(current.Resources)
		if err != nil {
			return err
		}
		binding, err := tx.CurrentBinding(ctx, serverID)
		if err != nil {
			return err
		}
		operation, err = tx.FinishOperation(ctx, operationID, domain.OperationStateQueued, OperationFinish{
			State: domain.OperationStateFailed, Phase: "configuration_rejected", ErrorCode: code,
		})
		if err != nil {
			return err
		}
		if isRollout && rollout.Continue != "" {
			_, _, err = tx.createNativeConfigContinuation(ctx, operation, binding, rollout.Continue)
		}
		return err
	})
	return operation, err
}

// ReconcileAndCompletePVEConfiguration confirms the post-write Provider
// revision and typed current config before releasing the Manager lock.
func (s *Platform) ReconcileAndCompletePVEConfiguration(ctx context.Context, operationID domain.OperationID, snapshot nodeproto.PVEConfigurationSnapshot) (domain.Operation, error) {
	var completed domain.Operation
	err := s.Write(ctx, func(tx *PlatformTx) error {
		dispatch, err := getOperationDispatch(ctx, tx.rw, operationID)
		if err != nil {
			return err
		}
		result, err := nodeproto.DecodePayload[nodeproto.PVEConfigureResult](dispatch.NodeResult, 64<<10)
		if err != nil || result.Validate() != nil || snapshot.Validate() != nil {
			return fmt.Errorf("%w: PVE configuration result is invalid", ErrConflict)
		}
		completed, err = tx.completeConfiguration(ctx, operationID, domain.NodeProfilePVE,
			domain.ServerConfigurationValue{PVE: &snapshot.Current}, snapshot.ConfigurationDigest,
			snapshot.CapturedAt, result.ConfigurationDigest)
		return err
	})
	return completed, err
}

// ReconcileAndCompleteNativeConfiguration verifies the exact post-write
// libvirt projection before releasing the Server lock.
func (s *Platform) ReconcileAndCompleteNativeConfiguration(ctx context.Context, operationID domain.OperationID, snapshot nodeproto.NativeConfigurationSnapshot) (domain.Operation, error) {
	var completed domain.Operation
	err := s.Write(ctx, func(tx *PlatformTx) error {
		dispatch, err := getOperationDispatch(ctx, tx.rw, operationID)
		if err != nil {
			return err
		}
		result, err := nodeproto.DecodePayload[nodeproto.NativeConfigureResult](dispatch.NodeResult, 64<<10)
		if err != nil || result.Validate() != nil || snapshot.Validate() != nil {
			return fmt.Errorf("%w: Native configuration result is invalid", ErrConflict)
		}
		completed, err = tx.completeConfiguration(ctx, operationID, domain.NodeProfileNativeQEMU,
			domain.ServerConfigurationValue{Native: &snapshot.Current}, snapshot.ConfigurationDigest,
			snapshot.CapturedAt, result.ConfigurationDigest)
		return err
	})
	return completed, err
}

func (tx *PlatformTx) completeConfiguration(ctx context.Context, operationID domain.OperationID, profile domain.NodeProfile,
	current domain.ServerConfigurationValue, configurationDigest string,
	capturedAt time.Time, resultDigest string) (domain.Operation, error) {
	operation, err := tx.GetOperation(ctx, operationID)
	if err != nil {
		return domain.Operation{}, err
	}
	if operation.Type != domain.OperationTypeServerConfigure ||
		operation.State != domain.OperationStateRunning && operation.State != domain.OperationStateCancelRequested {
		return domain.Operation{}, fmt.Errorf("%w: configure Operation is not awaiting reconciliation", ErrConflict)
	}
	dispatch, err := getOperationDispatch(ctx, tx.rw, operationID)
	if err != nil {
		return domain.Operation{}, err
	}
	if dispatch.Method != nodeproto.MethodServerConfigure || dispatch.State != OperationDispatchAcknowledged ||
		dispatch.NodeState != domain.OperationStateSucceeded || capturedAt.Before(dispatch.CreatedAt.Add(-time.Minute)) ||
		capturedAt.After(tx.now.Add(time.Minute)) || configurationDigest != resultDigest {
		return domain.Operation{}, fmt.Errorf("%w: successful configuration dispatch and fresh Provider state are required", ErrConflict)
	}
	serverID, err := singleServerResource(operation.Resources)
	if err != nil {
		return domain.Operation{}, err
	}
	binding, err := tx.CurrentBinding(ctx, serverID)
	if err != nil {
		return domain.Operation{}, err
	}
	if binding.Generation != operation.BindingGeneration || binding.HostID != dispatch.HostID ||
		profile == domain.NodeProfilePVE && binding.PVE == nil ||
		profile == domain.NodeProfileNativeQEMU && binding.Native == nil {
		return domain.Operation{}, fmt.Errorf("%w: configuration Binding changed", ErrConflict)
	}
	change, err := nodeproto.DecodePayload[domain.ServerConfigurationChange](operation.Input, 1<<20)
	if err != nil || change.Desired.Validate() != nil || change.Desired.Kind() != bindingKind(binding) ||
		current.Validate() != nil || current.Kind() != bindingKind(binding) {
		return domain.Operation{}, fmt.Errorf("stored configuration change is invalid")
	}
	desiredRaw, err := json.Marshal(change.Desired)
	if err != nil {
		return domain.Operation{}, err
	}
	currentRaw, err := json.Marshal(current)
	if err != nil {
		return domain.Operation{}, err
	}
	if string(desiredRaw) != string(currentRaw) {
		return domain.Operation{}, fmt.Errorf("%w: Provider configuration has not converged", ErrConflict)
	}
	var rollout NativeConfigRollout
	var isRollout bool
	if profile == domain.NodeProfileNativeQEMU {
		rollout, isRollout, err = readNativeConfigRollout(ctx, tx.rw, operationID)
		if err != nil {
			return domain.Operation{}, err
		}
		state, err := tx.nativeConfigState(ctx, serverID)
		if err != nil {
			return domain.Operation{}, err
		}
		if state.Committed.Digest != change.CurrentRevision ||
			state.CommittedProviderRev != change.CurrentProviderRevision || change.Desired.Native == nil {
			return domain.Operation{}, fmt.Errorf("%w: Native configuration head changed", ErrConflict)
		}
		source := "configure"
		var hostDefault domain.HostDefaultRevisionID
		if isRollout {
			source, hostDefault = "host_default", rollout.HostDefault
		}
		if _, err := tx.appendNativeConfig(ctx, operation, serverID, binding.Generation,
			source, hostDefault, *change.Desired.Native, resultDigest); err != nil {
			return domain.Operation{}, err
		}
		state, err = tx.nativeConfigState(ctx, serverID)
		if err != nil {
			return domain.Operation{}, err
		}
		if state.Tracking == domain.NativeConfigFollowHostSafe {
			if defaults, defaultErr := readHostDefault(ctx, tx.rw, binding.HostID); defaultErr == nil {
				if _, err := tx.materializeHostDefault(ctx, serverID, defaults, operation.Actor.ID, true); err != nil {
					return domain.Operation{}, err
				}
			} else if !errors.Is(defaultErr, ErrNotFound) {
				return domain.Operation{}, defaultErr
			}
		}
	} else if change.CurrentRevision != change.CurrentProviderRevision {
		return domain.Operation{}, fmt.Errorf("%w: PVE configuration revision differs", ErrConflict)
	}
	if _, err := tx.rw.ExecContext(ctx, `UPDATE servers SET name = ?, updated_at = ?
		WHERE id = ? AND lifecycle = 'active'`, change.Desired.Name(), databaseTime(tx.now), serverID); err != nil {
		return domain.Operation{}, dbError(err)
	}
	if _, err := tx.rw.ExecContext(ctx, `UPDATE observed_servers SET provider_revision = ?
		WHERE server_id = ? AND binding_generation = ?`, configurationDigest,
		serverID, binding.Generation); err != nil {
		return domain.Operation{}, dbError(err)
	}
	if err := tx.allocateConfigurationReservation(ctx, operationID, serverID); err != nil {
		return domain.Operation{}, err
	}
	completed, err := tx.FinishOperation(ctx, operationID, operation.State, OperationFinish{
		State: domain.OperationStateSucceeded, Phase: "provider_configuration_verified",
	})
	if err != nil {
		return domain.Operation{}, err
	}
	if isRollout && rollout.Continue != "" {
		if _, _, err := tx.createNativeConfigContinuation(ctx, completed, binding, rollout.Continue); err != nil {
			return domain.Operation{}, err
		}
	}
	return completed, nil
}

func (tx *PlatformTx) createNativeConfigContinuation(ctx context.Context, parent domain.Operation,
	binding domain.ServerBinding, action domain.Action) (domain.Operation, bool, error) {
	var operationType domain.OperationType
	switch action {
	case domain.ActionServerStart:
		operationType = domain.OperationTypeServerStart
	case domain.ActionServerReboot:
		operationType = domain.OperationTypeServerReboot
	default:
		return domain.Operation{}, false, fmt.Errorf("%w: Native configuration continuation is invalid", ErrInvalid)
	}
	input, err := json.Marshal(map[string]any{"continued_from": parent.ID})
	if err != nil {
		return domain.Operation{}, false, err
	}
	keyHash := sha256.Sum256([]byte("virtoka:native-config-continuation:v1\x00" +
		string(parent.ID) + "\x00" + string(action)))
	server := domain.ResourceRef{Kind: domain.ResourceKindServer, ID: string(binding.ServerID)}
	return tx.CreateOperation(ctx, domain.OperationCreate{
		Type: operationType, Actor: parent.Actor, Input: input,
		BindingGeneration: binding.Generation,
		Resources: []domain.ResourceRef{server,
			{Kind: domain.ResourceKindProvider, ID: string(binding.ProviderID)},
			{Kind: domain.ResourceKindHost, ID: fmt.Sprint(binding.HostID)}},
		Locks:               []domain.OperationLock{{Resource: server, Generation: binding.Generation}},
		CancellationAllowed: true, RetryAllowed: true,
		Idempotency: domain.OperationIdempotency{Method: "POST",
			ResourceScope: "/api/v1/operations/" + string(parent.ID) + "/continuation",
			KeyHash:       keyHash, ExpiresAt: tx.now.Add(7 * 24 * time.Hour)},
		RequestID: "operation:" + string(parent.ID) + ":continuation",
	})
}

func readNativeConfigRollout(ctx context.Context, queryer interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}, operationID domain.OperationID) (NativeConfigRollout, bool, error) {
	var rollout NativeConfigRollout
	err := queryer.QueryRowContext(ctx, `SELECT pending_revision_id, host_default_revision_id, continue_action
		FROM native_config_rollouts WHERE operation_id = ?`, operationID).
		Scan(&rollout.Pending, &rollout.HostDefault, &rollout.Continue)
	if errorsIsNoRows(err) {
		return NativeConfigRollout{}, false, nil
	}
	if err != nil {
		return NativeConfigRollout{}, false, fmt.Errorf("read Native configuration rollout: %w", err)
	}
	if rollout.Pending == "" || rollout.HostDefault == "" ||
		rollout.Continue != "" && rollout.Continue != domain.ActionServerStart && rollout.Continue != domain.ActionServerReboot {
		return NativeConfigRollout{}, false, fmt.Errorf("stored Native configuration rollout is invalid")
	}
	return rollout, true, nil
}

func (tx *PlatformTx) allocateConfigurationReservation(ctx context.Context, operationID domain.OperationID, serverID domain.ServerID) error {
	now := databaseTime(tx.now)
	if _, err := tx.rw.ExecContext(ctx, `UPDATE resource_reservations SET
		state = 'released', updated_at = ?, released_at = ?
		WHERE server_id = ? AND operation_id <> ? AND state = 'allocated'`,
		now, now, serverID, operationID); err != nil {
		return dbError(err)
	}
	result, err := tx.rw.ExecContext(ctx, `UPDATE resource_reservations SET
		state = 'allocated', updated_at = ?
		WHERE operation_id = ? AND server_id = ? AND state IN ('reserved', 'uncertain')`,
		now, operationID, serverID)
	if err != nil {
		return dbError(err)
	}
	if err := requireChanged(result); err != nil {
		return fmt.Errorf("%w: configuration resource reservation is unavailable", ErrConflict)
	}
	return nil
}

func (tx *PlatformTx) releaseConfigurationReservation(ctx context.Context, operationID domain.OperationID) error {
	result, err := tx.rw.ExecContext(ctx, `UPDATE resource_reservations SET
		state = 'released', updated_at = ?, released_at = ?
		WHERE operation_id = ? AND state IN ('reserved', 'uncertain')`,
		databaseTime(tx.now), databaseTime(tx.now), operationID)
	if err != nil {
		return dbError(err)
	}
	if err := requireChanged(result); err != nil {
		return fmt.Errorf("%w: configuration resource reservation is unavailable", ErrConflict)
	}
	return nil
}

func (tx *PlatformTx) markConfigurationReservationUncertain(ctx context.Context, operationID domain.OperationID) error {
	result, err := tx.rw.ExecContext(ctx, `UPDATE resource_reservations SET
		state = 'uncertain', updated_at = ? WHERE operation_id = ? AND state = 'reserved'`,
		databaseTime(tx.now), operationID)
	if err != nil {
		return dbError(err)
	}
	return requireChanged(result)
}
