package store

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json/v2"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/nodeproto"
)

// submitHardwareChange keeps Native edits in the database. Other Providers
// retain their existing execution contract. Resource allocation happens only
// when the management start/restart applies the saved target.
func (tx *PlatformTx) submitHardwareChange(ctx context.Context, input domain.OperationCreate,
	resources *domain.ResourceLimits, execute func() (domain.Operation, bool, error)) (domain.Operation, bool, error) {
	serverID, err := singleServerResource(input.Resources)
	if err != nil {
		return domain.Operation{}, false, err
	}
	binding, err := tx.CurrentBinding(ctx, serverID)
	if err != nil {
		return domain.Operation{}, false, err
	}
	if binding.Native == nil {
		return execute()
	}
	return tx.saveHardwareChange(ctx, input, binding, resources)
}

func (tx *PlatformTx) saveHardwareChange(ctx context.Context, input domain.OperationCreate,
	binding domain.ServerBinding, resources *domain.ResourceLimits) (domain.Operation, bool, error) {
	serverID := binding.ServerID
	if binding.Generation != input.BindingGeneration {
		return domain.Operation{}, false, fmt.Errorf("%w: hardware Binding changed", ErrConflict)
	}
	key, err := tx.hardwareChangeKey(ctx, binding, input)
	if err != nil {
		return domain.Operation{}, false, err
	}
	target, keep, err := tx.prepareHardwareTarget(ctx, serverID, key, input)
	if err != nil {
		return domain.Operation{}, false, err
	}
	input.CancellationAllowed, input.RetryAllowed = false, false
	input.Locks = []domain.OperationLock{{Resource: domain.ResourceRef{Kind: domain.ResourceKindServer, ID: string(serverID)}, Generation: binding.Generation}}
	operation, reused, err := tx.CreateOperation(ctx, input)
	if err != nil || reused {
		return operation, reused, err
	}
	if input.Type == domain.OperationTypeServerConfigure {
		var change domain.ServerConfigurationChange
		if err := json.Unmarshal(input.Input, &change); err != nil {
			return domain.Operation{}, false, err
		}
		state, err := tx.nativeConfigState(ctx, serverID)
		if err != nil {
			return domain.Operation{}, false, err
		}
		if state.Committed.Digest != change.CurrentRevision || state.CommittedProviderRev != change.CurrentProviderRevision {
			return domain.Operation{}, false, fmt.Errorf("%w: configuration base changed", ErrConflict)
		}
		digest, err := nodeproto.NativeConfigurationPlanDigest(nodeproto.ServerTarget{ServerID: serverID,
			IncarnationID: binding.IncarnationID, Native: binding.Native}, change.CurrentRevision,
			change.CurrentProviderRevision, state.Committed.Config, *change.Desired.Native)
		if err != nil || digest != change.PlanDigest {
			return domain.Operation{}, false, fmt.Errorf("%w: configuration plan changed", ErrConflict)
		}
		plan, err := tx.currentServerPlan(ctx, serverID)
		if err != nil {
			return domain.Operation{}, false, err
		}
		if resources == nil || !plan.Resources.Contains(*resources) {
			return domain.Operation{}, false, fmt.Errorf("%w: configuration exceeds Plan resources", ErrConflict)
		}
		var pendingID domain.OperationID
		err = tx.rw.QueryRowContext(ctx, `SELECT id FROM native_hardware_changes WHERE server_id = ?
			AND change_key = 'configuration' AND superseded_at IS NULL AND applied_at IS NULL`, serverID).Scan(&pendingID)
		if err != nil && !errorsIsNoRows(err) {
			return domain.Operation{}, false, err
		}
		if pendingID != change.ExpectedPending {
			return domain.Operation{}, false, fmt.Errorf("%w: saved configuration changed", ErrConflict)
		}
	}
	if key == "" {
		key = string(operation.ID) // Each newly requested device is a distinct target.
	}
	if _, err := tx.rw.ExecContext(ctx, `UPDATE native_hardware_changes SET superseded_at = ?
		WHERE server_id = ? AND change_key = ? AND superseded_at IS NULL AND applied_at IS NULL
		  AND application_id IS NULL`, databaseTime(tx.now), serverID, key); err != nil {
		return domain.Operation{}, false, dbError(err)
	}
	if keep {
		if resources == nil {
			resources = &domain.ResourceLimits{}
		}
		targetJSON, err := json.Marshal(target)
		if err != nil {
			return domain.Operation{}, false, err
		}
		if _, err := tx.rw.ExecContext(ctx, `INSERT INTO native_hardware_changes
			(id, server_id, binding_generation, change_key, vcpus, memory_bytes, storage_bytes, nics, target_json, created_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, operation.ID, serverID, binding.Generation, key,
			resources.VCPUs, dbBytes(resources.MemoryBytes), dbBytes(resources.StorageBytes), resources.NICs,
			string(targetJSON), databaseTime(tx.now)); err != nil {
			return domain.Operation{}, false, dbError(err)
		}
	}
	if err := tx.startLocalOperation(ctx, operation.ID, "configuration_saved"); err != nil {
		return domain.Operation{}, false, err
	}
	operation, err = tx.FinishOperation(ctx, operation.ID, domain.OperationStateRunning,
		OperationFinish{State: domain.OperationStateSucceeded, Phase: "configuration_saved"})
	return operation, false, err
}

func (tx *PlatformTx) hardwareChangeKey(ctx context.Context, binding domain.ServerBinding,
	input domain.OperationCreate) (string, error) {
	serverID := binding.ServerID
	state, err := tx.nativeConfigState(ctx, serverID)
	if err != nil {
		return "", err
	}
	if state.Committed.BindingGeneration != input.BindingGeneration {
		return "", fmt.Errorf("%w: Native configuration Binding changed", ErrConflict)
	}
	var volume domain.Volume
	switch input.Type {
	case domain.OperationTypeServerConfigure:
		var change domain.ServerConfigurationChange
		if err := json.Unmarshal(input.Input, &change); err != nil || change.Desired.Native == nil || change.Desired.Validate() != nil {
			return "", fmt.Errorf("%w: Native configuration target is invalid", ErrInvalid)
		}
		return "configuration", nil
	case domain.OperationTypeServerMediaMount, domain.OperationTypeServerMediaEject:
		if _, _, _, err := tx.requireMutationTarget(ctx, serverID, input.BindingGeneration, domain.CapabilityMediaWrite); err != nil {
			return "", err
		}
		goal, err := tx.hardwareMediaTarget(ctx, serverID, input)
		if err != nil {
			return "", err
		}
		if attachment, exists := nativeMediaAttachment(state.Committed.Config, goal.Slot); exists && attachment.Management.Level == domain.NativeManagementPreservedOnly {
			return "", fmt.Errorf("%w: Native media attachment is not writable", ErrConflict)
		}
		return fmt.Sprintf("media/%d", goal.Slot), nil
	case domain.OperationTypeServerVolumeChange:
		var change domain.ChangeVolumeIntent
		if err := json.Unmarshal(input.Input, &change); err != nil {
			return "", ErrInvalid
		}
		if change.Change == domain.VolumeCreateAttach {
			binding, _, providerValue, err := tx.requireMutationTarget(ctx, serverID, input.BindingGeneration, domain.CapabilityStorageWrite)
			if err != nil {
				return "", err
			}
			if err := tx.validRuntimeVolumeStorage(ctx, change.Storage, providerValue, binding); err != nil {
				return "", err
			}
			device, err := tx.nextDataVolumeDevice(ctx, serverID)
			if err != nil {
				return "", err
			}
			if _, err := state.Committed.Config.NewDataDiskAttachment("volume_target", device, "qcow2"); err != nil {
				return "", fmt.Errorf("%w: %v", ErrConflict, err)
			}
			return "", nil
		}
		volume, err = tx.getVolume(ctx, change.VolumeID)
		if err != nil {
			return "", err
		}
		if volume.ServerID != serverID || volume.Role != "data" || volume.BindingGeneration != input.BindingGeneration || volume.PendingSizeBytes != nil {
			return "", ErrConflict
		}
		if (change.Change == domain.VolumeAttach || change.Change == domain.VolumeDetach) &&
			volume.Lifecycle != domain.VolumeLifecycleDetached && volume.Lifecycle != domain.VolumeLifecycleActive ||
			change.Change == domain.VolumeDelete && volume.Lifecycle != domain.VolumeLifecycleDetached {
			return "", fmt.Errorf("%w: data Volume lifecycle does not allow the transition", ErrConflict)
		}
		if change.Change == domain.VolumeDelete {
			if err := tx.requireVolumeDeleteMode(ctx, volume, change.DeleteMode); err != nil {
				return "", err
			}
		}
		alreadyAttached := change.Change == domain.VolumeAttach && volume.Lifecycle == domain.VolumeLifecycleActive
		alreadyDetached := change.Change == domain.VolumeDetach && volume.Lifecycle == domain.VolumeLifecycleDetached
		if !alreadyAttached && !alreadyDetached {
			if _, err := tx.nativeVolumeChangeAttachment(ctx, state.Committed.Config, change.Change, volume); err != nil {
				return "", err
			}
		}
	case domain.OperationTypeServerVolumeGrow:
		var change domain.GrowVolumeIntent
		if err := json.Unmarshal(input.Input, &change); err != nil {
			return "", ErrInvalid
		}
		volume, err = tx.getVolume(ctx, change.VolumeID)
		if err != nil {
			return "", err
		}
		if volume.Lifecycle != domain.VolumeLifecycleActive || volume.BindingGeneration != input.BindingGeneration ||
			volume.PendingSizeBytes != nil || change.RequestedSize < volume.SizeBytes {
			return "", fmt.Errorf("%w: Volume cannot be expanded from the current revision", ErrConflict)
		}
	case domain.OperationTypeServerNICChange:
		var change domain.ChangeNICIntent
		if err := json.Unmarshal(input.Input, &change); err != nil {
			return "", ErrInvalid
		}
		if err := tx.checkNativeNetworkChange(ctx, state.Committed.Config, change); err != nil {
			return "", err
		}
		if change.Change == domain.NICCreate {
			return "", requireServerNetwork(ctx, tx.rw, binding.ProviderID, binding.HostID, change.NetworkID)
		}
		var owner domain.ServerID
		if err := tx.rw.QueryRowContext(ctx, `SELECT server_id FROM server_nics WHERE id = ? AND lifecycle = 'active'`, change.NICID).Scan(&owner); err != nil {
			return "", err
		}
		if owner != serverID {
			return "", ErrNotFound
		}
		attachment, exists := nativeNICAttachment(state.Committed.Config, change.NICID)
		if !exists || attachment.Management.Level == domain.NativeManagementPreservedOnly {
			return "", fmt.Errorf("%w: Native NIC is not writable", ErrConflict)
		}
		if attachment.VirtFusionPolicyDigest != "" && (change.Change.UpdatesGuestNetwork() || change.Change.IsRemoval()) {
			return "", domain.ErrVirtFusionNativeFilters
		}
		if change.Change == domain.NICDelete {
			var remaining int
			if err := tx.rw.QueryRowContext(ctx, `SELECT
				(SELECT COUNT(*) FROM server_nics WHERE server_id = ? AND lifecycle = 'active') +
				COALESCE(SUM(CASE WHEN target_json #>> '{nic,present}' = 'false' THEN -1
				  WHEN COALESCE(target_json #>> '{nic,nic_id}', '') = '' THEN 1 ELSE 0 END), 0) - 1
				FROM native_hardware_changes WHERE server_id = ? AND target_json -> 'nic' IS NOT NULL
				AND COALESCE(target_json #>> '{nic,nic_id}', '') <> ?
				AND superseded_at IS NULL AND applied_at IS NULL`, serverID, serverID, change.NICID).Scan(&remaining); err != nil {
				return "", err
			}
			if remaining < 1 {
				return "", fmt.Errorf("%w: Native Server must retain at least one managed NIC", ErrConflict)
			}
		}
		if change.Change == domain.NICAddressRelease {
			if err := tx.requireNICAddressRelease(ctx, change.NICID, change.AssignmentID); err != nil {
				return "", err
			}
		}
		if change.Change == domain.NICIPv4BlockRelease {
			if err := tx.requireNICIPv4BlockRelease(ctx, change.NICID, change.IPv4BlockAllocationID, change.IPv4UnitPrefix); err != nil {
				return "", err
			}
		}
		return "nic/" + string(change.NICID), nil
	default:
		return "", fmt.Errorf("%w: unsupported hardware change", ErrInvalid)
	}
	if volume.ServerID != serverID {
		return "", ErrNotFound
	}
	return "volume/" + volume.ID, nil
}

// PendingHardwareChanges returns targets, never an assertion about live devices.
func (s *Platform) PendingHardwareChanges(ctx context.Context, serverID domain.ServerID) ([]domain.HardwareChange, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT change.id, operation.type, operation.input_json,
		change.created_at, change.application_id IS NOT NULL, COALESCE(volume.device_index, nic.device_index), change.target_json
		FROM native_hardware_changes change JOIN operations operation ON operation.id = change.id
		LEFT JOIN volumes volume ON volume.id = change.target_json #>> '{volume,volume_id}' AND volume.server_id = change.server_id
		LEFT JOIN server_nics nic ON nic.id = change.target_json #>> '{nic,nic_id}' AND nic.server_id = change.server_id
		WHERE change.server_id = ? AND change.superseded_at IS NULL AND change.applied_at IS NULL
		ORDER BY change.created_at, change.id`, serverID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	changes := []domain.HardwareChange{}
	for rows.Next() {
		var change domain.HardwareChange
		var raw, targetJSON []byte
		var device sql.NullInt64
		if err := rows.Scan(&change.ID, &change.Type, &raw, &change.CreatedAt, &change.Applying, &device, &targetJSON); err != nil {
			return nil, err
		}
		if device.Valid {
			change.DeviceIndex = new(uint8(device.Int64))
		}
		switch change.Type {
		case domain.OperationTypeServerConfigure:
			change.Configuration = new(domain.ServerConfigurationChange)
			err = json.Unmarshal(raw, change.Configuration)
		case domain.OperationTypeServerVolumeChange:
			change.Volume = new(domain.ChangeVolumeIntent)
			err = json.Unmarshal(raw, change.Volume)
		case domain.OperationTypeServerVolumeGrow:
			change.Growth = new(domain.GrowVolumeIntent)
			err = json.Unmarshal(raw, change.Growth)
		case domain.OperationTypeServerNICChange:
			change.NIC = new(domain.ChangeNICIntent)
			err = json.Unmarshal(raw, change.NIC)
		}
		if err != nil {
			return nil, err
		}
		var target hardwareTarget
		if err := json.Unmarshal(targetJSON, &target); err != nil {
			return nil, err
		}
		change.VolumeTarget, change.NICTarget, change.MediaTarget = target.Volume, target.NIC, target.Media
		changes = append(changes, change)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	for index := range changes {
		if err := describeHardwareTarget(ctx, s.db, serverID, &changes[index]); err != nil {
			return nil, err
		}
	}
	return changes, nil
}

// DiscardHardwareChange removes a database target without touching a Provider.
func (s *Platform) DiscardHardwareChange(ctx context.Context, serverID domain.ServerID, id domain.OperationID,
	field string, expectedOwner domain.UserID, actor domain.PrincipalRef, requestID string) error {
	return s.Write(ctx, func(tx *PlatformTx) error {
		if expectedOwner != "" {
			owner, err := tx.currentServerOwner(ctx, serverID)
			if err != nil {
				return err
			}
			if owner != expectedOwner {
				return fmt.Errorf("%w: Server Owner changed during authorization", ErrConflict)
			}
		}
		if field != "" {
			remaining, err := tx.discardHardwareField(ctx, serverID, id, field, actor, requestID)
			if err != nil || remaining {
				return err
			}
		}
		result, err := tx.rw.ExecContext(ctx, `UPDATE native_hardware_changes SET superseded_at = ?
			WHERE id = ? AND server_id = ? AND application_id IS NULL AND superseded_at IS NULL AND applied_at IS NULL`, databaseTime(tx.now), id, serverID)
		if err != nil {
			return dbError(err)
		}
		if err := requireChanged(result); err != nil {
			return fmt.Errorf("%w: hardware target is no longer editable", ErrConflict)
		}
		_, err = tx.AppendAudit(ctx, AuditCreate{RequestID: requestID, Actor: actor,
			Action: "server.hardware.discard", Resource: domain.ResourceRef{Kind: domain.ResourceKindServer, ID: string(serverID)}, Result: domain.AuditSucceeded})
		return err
	})
}

// A field discard replaces the immutable saved intent while preserving its
// other target values. The pending ID is the optimistic concurrency boundary.
func (tx *PlatformTx) discardHardwareField(ctx context.Context, serverID domain.ServerID, id domain.OperationID,
	field string, actor domain.PrincipalRef, requestID string) (bool, error) {
	if field == "media.image" || strings.HasPrefix(field, "volume.") || strings.HasPrefix(field, "nic.") || strings.HasPrefix(field, "address/") || strings.HasPrefix(field, "block/") || strings.HasPrefix(field, "unit/") {
		return tx.discardHardwareDeviceField(ctx, serverID, id, field, actor, requestID)
	}
	var resources domain.ResourceLimits
	err := tx.rw.QueryRowContext(ctx, `SELECT storage_bytes, nics FROM native_hardware_changes
		WHERE id = ? AND server_id = ? AND change_key = 'configuration'
		AND application_id IS NULL AND superseded_at IS NULL AND applied_at IS NULL`, id, serverID).Scan(&resources.StorageBytes, &resources.NICs)
	if errorsIsNoRows(err) {
		return false, fmt.Errorf("%w: saved configuration is no longer editable", ErrConflict)
	}
	if err != nil {
		return false, err
	}
	saved, err := tx.GetOperation(ctx, id)
	if err != nil {
		return false, err
	}
	var change domain.ServerConfigurationChange
	if err := json.Unmarshal(saved.Input, &change); err != nil {
		return false, err
	}
	state, err := tx.nativeConfigState(ctx, serverID)
	if err != nil {
		return false, err
	}
	if change.Desired.Native == nil || change.CurrentRevision != state.Committed.Digest || change.CurrentProviderRevision != state.CommittedProviderRev {
		return false, fmt.Errorf("%w: configuration base changed", ErrConflict)
	}
	current, desired := state.Committed.Config, change.Desired.Native
	switch field {
	case "name":
		desired.Name = current.Name
	case "description":
		desired.Description = current.Description
	case "tags":
		desired.Tags = current.Tags
	case "vcpus":
		desired.Resources.VCPUs, desired.Resources.VCPUsMaximum = current.Resources.VCPUs, current.Resources.VCPUsMaximum
	case "memory_bytes":
		desired.Resources.MemoryBytes, desired.Resources.MemoryMaximumBytes = current.Resources.MemoryBytes, current.Resources.MemoryMaximumBytes
	case "boot_order":
		desired.Boot.Order = current.Boot.Order
	case "on_boot":
		desired.OnBoot = current.OnBoot
	case "guest_agent":
		desired.GuestAgent.Enabled = current.GuestAgent.Enabled
	default:
		return false, fmt.Errorf("%w: configuration field is not editable", ErrInvalid)
	}
	digest, err := desired.Digest()
	if err != nil {
		return false, err
	}
	if digest == state.Committed.Digest {
		return false, nil
	}
	binding, err := tx.CurrentBinding(ctx, serverID)
	if err != nil {
		return false, err
	}
	change.PlanDigest, err = nodeproto.NativeConfigurationPlanDigest(nodeproto.ServerTarget{ServerID: serverID,
		IncarnationID: binding.IncarnationID, Native: binding.Native}, change.CurrentRevision, change.CurrentProviderRevision, current, *desired)
	if err != nil {
		return false, err
	}
	change.ExpectedPending = id
	raw, err := json.Marshal(change)
	if err != nil {
		return false, err
	}
	resources.VCPUs, resources.MemoryBytes = desired.Resources.VCPUs, desired.Resources.MemoryBytes
	create := domain.OperationCreate{Type: domain.OperationTypeServerConfigure, Actor: actor, Input: raw,
		BindingGeneration: binding.Generation, Resources: saved.Resources, RequestID: requestID,
		Idempotency: domain.OperationIdempotency{Method: "DELETE",
			ResourceScope: "/api/v1/servers/" + string(serverID) + "/hardware-changes/" + string(id) + "?field=" + field,
			KeyHash:       sha256.Sum256([]byte(string(id) + "/" + field)), ExpiresAt: tx.now.Add(7 * 24 * time.Hour)}}
	_, _, err = tx.saveHardwareChange(ctx, create, binding, &resources)
	return true, err
}

func (tx *PlatformTx) hasSavedHardware(ctx context.Context, kind domain.OperationType, resources []domain.ResourceRef) (bool, error) {
	if kind != domain.OperationTypeServerStart && kind != domain.OperationTypeServerReboot && kind != domain.OperationTypeServerReinstall {
		return false, nil
	}
	serverID, err := singleServerResource(resources)
	if err != nil {
		return false, err
	}
	var pending bool
	err = tx.rw.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM native_hardware_changes
		WHERE server_id = ? AND superseded_at IS NULL AND applied_at IS NULL AND application_id IS NULL)`, serverID).Scan(&pending)
	return pending, err
}

// beginHardwareApplication gives the first execution child ownership of the
// Server lock. The coordinator and child are committed together.
func (tx *PlatformTx) beginHardwareApplication(ctx context.Context, operation domain.Operation) (domain.Operation, error) {
	serverID, err := singleServerResource(operation.Resources)
	if err != nil {
		return domain.Operation{}, err
	}
	binding, err := tx.CurrentBinding(ctx, serverID)
	if err != nil {
		return domain.Operation{}, err
	}
	generation := operation.BindingGeneration
	if operation.Type == domain.OperationTypeServerReinstall {
		generation-- // Reinstall applies current hardware before replacing the incarnation.
	}
	if binding.Native == nil || binding.Generation != generation {
		return domain.Operation{}, fmt.Errorf("%w: saved hardware Binding changed", ErrConflict)
	}
	var stale bool
	if err := tx.rw.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM native_hardware_changes
		WHERE server_id = ? AND superseded_at IS NULL AND applied_at IS NULL AND binding_generation <> ?)`, serverID, binding.Generation).Scan(&stale); err != nil {
		return domain.Operation{}, err
	}
	if stale {
		return domain.Operation{}, fmt.Errorf("%w: saved hardware belongs to a previous Binding", ErrConflict)
	}
	if _, err := tx.rw.ExecContext(ctx, `INSERT INTO native_hardware_applications (operation_id, server_id, phase)
		VALUES (?, ?, 'stopping')`, operation.ID, serverID); err != nil {
		return domain.Operation{}, dbError(err)
	}
	if _, err := tx.rw.ExecContext(ctx, `UPDATE native_hardware_changes SET application_id = ?
		WHERE server_id = ? AND superseded_at IS NULL AND applied_at IS NULL AND application_id IS NULL`, operation.ID, serverID); err != nil {
		return domain.Operation{}, dbError(err)
	}
	if err := tx.startLocalOperation(ctx, operation.ID, "hardware_stopping"); err != nil {
		return domain.Operation{}, err
	}
	child, _, err := tx.CreateOperation(ctx, tx.hardwareStepCreate(operation, binding, domain.OperationTypeServerShutdown, "stop", []byte(`{}`)))
	if err != nil {
		return domain.Operation{}, err
	}
	if _, err := tx.rw.ExecContext(ctx, `INSERT INTO native_hardware_steps (operation_id, application_id) VALUES (?, ?)`, child.ID, operation.ID); err != nil {
		return domain.Operation{}, dbError(err)
	}
	if err := tx.recordHardwareStep(ctx, operation.ID, child, "started"); err != nil {
		return domain.Operation{}, err
	}
	return tx.GetOperation(ctx, operation.ID)
}

func (tx *PlatformTx) recordHardwareStep(ctx context.Context, parent domain.OperationID, child domain.Operation, state string) error {
	detail, err := json.Marshal(map[string]string{"operation_id": string(child.ID), "error_code": child.ErrorCode})
	if err != nil {
		return err
	}
	return tx.AppendOperationStep(ctx, parent, string(child.Type), state, detail)
}

func (tx *PlatformTx) hardwareStepCreate(parent domain.Operation, binding domain.ServerBinding, kind domain.OperationType,
	key string, input []byte) domain.OperationCreate {
	server := domain.ResourceRef{Kind: domain.ResourceKindServer, ID: string(binding.ServerID)}
	return domain.OperationCreate{Type: kind, Actor: parent.Actor, Input: input, BindingGeneration: binding.Generation,
		Resources: []domain.ResourceRef{server, {Kind: domain.ResourceKindProvider, ID: string(binding.ProviderID)},
			{Kind: domain.ResourceKindHost, ID: fmt.Sprint(binding.HostID)}},
		Locks: []domain.OperationLock{{Resource: server, Generation: binding.Generation}},
		Idempotency: domain.OperationIdempotency{Method: "POST", ResourceScope: "/internal/hardware/" + string(parent.ID) + "/" + key,
			KeyHash: sha256.Sum256([]byte(string(parent.ID) + "/" + key)), ExpiresAt: tx.now.Add(7 * 24 * time.Hour)},
		RequestID: "hardware:" + string(parent.ID) + ":" + key}
}

// HardwareApplication reports orchestration operations that have no Node RPC
// of their own. Their existing child operations use the normal dispatcher.
func (s *Platform) HardwareApplication(ctx context.Context, id domain.OperationID) (bool, error) {
	var exists bool
	err := s.db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM native_hardware_applications WHERE operation_id = ?)`, id).Scan(&exists)
	return exists, err
}

func (tx *PlatformTx) advanceHardwareApplication(ctx context.Context, child domain.Operation) error {
	var parentID domain.OperationID
	var changeID sql.NullString
	var phase string
	err := tx.rw.QueryRowContext(ctx, `SELECT step.application_id, step.change_id, application.phase
		FROM native_hardware_steps step JOIN native_hardware_applications application ON application.operation_id = step.application_id
		WHERE step.operation_id = ?`, child.ID).Scan(&parentID, &changeID, &phase)
	if errorsIsNoRows(err) {
		return nil
	}
	if err != nil {
		return err
	}
	parent, err := tx.GetOperation(ctx, parentID)
	if err != nil || parent.State.Terminal() {
		return err
	}
	stepState := string(child.State)
	if child.State == domain.OperationStateCancelled {
		stepState = "failed"
	}
	if err := tx.recordHardwareStep(ctx, parentID, child, stepState); err != nil {
		return err
	}
	if child.State != domain.OperationStateSucceeded {
		if child.State == domain.OperationStateUncertain {
			// The child owns the uncertain write and its resolution. The parent
			// has no Provider dispatch that could be resolved independently.
			_, err = tx.rw.ExecContext(ctx, `UPDATE operations SET phase = 'hardware_application_uncertain' WHERE id = ?`, parentID)
			return err
		}
		return tx.failHardwareApplication(ctx, parent, "hardware_application_failed", child.ErrorCode)
	}
	if changeID.Valid {
		if err := tx.completeHardwareTargetStep(ctx, domain.OperationID(changeID.String), child); err != nil {
			return err
		}
	}
	if phase == "starting" || phase == "reinstalling" {
		if _, err := tx.rw.ExecContext(ctx, `UPDATE native_hardware_applications SET phase = 'finished' WHERE operation_id = ?`, parentID); err != nil {
			return err
		}
		finishedPhase := "hardware_applied"
		if phase == "reinstalling" {
			finishedPhase = "complete"
		}
		_, err = tx.FinishOperation(ctx, parentID, parent.State, OperationFinish{State: domain.OperationStateSucceeded, Phase: finishedPhase})
		return err
	}
	// A rejected next step must not undo the already verified preceding step.
	// The savepoint only contains preparation; it never crosses a Node write.
	if _, err := tx.rw.ExecContext(ctx, `SAVEPOINT hardware_next_step`); err != nil {
		return err
	}
	err = tx.createNextHardwareStep(ctx, parent)
	if err != nil {
		if _, rollbackErr := tx.rw.ExecContext(ctx, `ROLLBACK TO SAVEPOINT hardware_next_step`); rollbackErr != nil {
			return errors.Join(err, rollbackErr)
		}
		if err := tx.failHardwareApplication(ctx, parent, "hardware_application_rejected", err.Error()); err != nil {
			return err
		}
	}
	_, err = tx.rw.ExecContext(ctx, `RELEASE SAVEPOINT hardware_next_step`)
	return err
}

func (tx *PlatformTx) failHardwareApplication(ctx context.Context, parent domain.Operation, code, message string) error {
	if parent.Type == domain.OperationTypeServerReinstall {
		if err := tx.eraseHardwareReinstallPassword(ctx, parent); err != nil {
			return err
		}
	}
	if _, err := tx.rw.ExecContext(ctx, `UPDATE native_hardware_changes SET application_id = NULL, image_copy_id = NULL
		WHERE application_id = ? AND applied_at IS NULL`, parent.ID); err != nil {
		return err
	}
	if _, err := tx.rw.ExecContext(ctx, `UPDATE native_hardware_applications SET phase = 'finished' WHERE operation_id = ?`, parent.ID); err != nil {
		return err
	}
	// Error codes survive into the public task; unbounded database diagnostics do not.
	if len(message) > 2048 {
		message = message[:2048]
	}
	_, err := tx.FinishOperation(ctx, parent.ID, parent.State, OperationFinish{State: domain.OperationStateFailed,
		Phase: code, ErrorCode: code, ErrorMessage: message})
	return err
}

func (tx *PlatformTx) createNextHardwareStep(ctx context.Context, parent domain.Operation) error {
	serverID, err := singleServerResource(parent.Resources)
	if err != nil {
		return err
	}
	binding, err := tx.CurrentBinding(ctx, serverID)
	if err != nil {
		return err
	}
	generation := parent.BindingGeneration
	if parent.Type == domain.OperationTypeServerReinstall {
		generation--
	}
	if binding.Generation != generation || binding.Native == nil {
		return fmt.Errorf("%w: hardware application Binding changed", ErrConflict)
	}
	var changeID domain.OperationID
	var kind domain.OperationType
	var raw, targetJSON []byte
	var resources domain.ResourceLimits
	var mediaCopy string
	var stepKey string
	for {
		err = tx.rw.QueryRowContext(ctx, `SELECT change.id, operation.type, operation.input_json, change.vcpus,
			change.memory_bytes, change.storage_bytes, change.nics, change.target_json, COALESCE(change.image_copy_id, '')
		FROM native_hardware_changes change JOIN operations operation ON operation.id = change.id
		WHERE change.application_id = ? AND change.applied_at IS NULL AND change.superseded_at IS NULL
		ORDER BY CASE WHEN operation.type = 'server.configure' THEN 0
		  WHEN change.target_json #>> '{nic,present}' = 'false' THEN 2
		  ELSE 1 END, change.created_at, change.id LIMIT 1`, parent.ID).
			Scan(&changeID, &kind, &raw, &resources.VCPUs, &resources.MemoryBytes,
				&resources.StorageBytes, &resources.NICs, &targetJSON, &mediaCopy)
		if err != nil || kind == domain.OperationTypeServerConfigure {
			stepKey = string(changeID)
			break
		}
		var target hardwareTarget
		if err := json.Unmarshal(targetJSON, &target); err != nil {
			return err
		}
		kind, raw, stepKey, err = tx.nextHardwareTargetStep(ctx, serverID, target)
		if err != nil {
			return err
		}
		if kind != "" {
			stepKey = string(changeID) + "/" + stepKey
			break
		}
		if _, err := tx.rw.ExecContext(ctx, `UPDATE native_hardware_changes SET applied_at = ?, image_copy_id = NULL WHERE id = ?`, databaseTime(tx.now), changeID); err != nil {
			return err
		}
		changeID = ""
	}
	phase := "applying"
	var child domain.Operation
	if errorsIsNoRows(err) {
		if parent.Type == domain.OperationTypeServerReinstall {
			phase = "reinstalling"
			child, err = tx.createHardwareReinstall(ctx, parent, binding)
		} else {
			phase = "starting"
			child, _, err = tx.CreateOperation(ctx, tx.hardwareStepCreate(parent, binding, domain.OperationTypeServerStart, "start", []byte(`{}`)))
		}
	} else if err == nil {
		create := tx.hardwareStepCreate(parent, binding, kind, stepKey, raw)
		saved, savedErr := tx.GetOperation(ctx, changeID)
		if savedErr != nil {
			return savedErr
		}
		for _, resource := range saved.Resources {
			if kind == domain.OperationTypeServerConfigure && resource.Kind != domain.ResourceKindServer && resource.Kind != domain.ResourceKindProvider && resource.Kind != domain.ResourceKindHost {
				create.Resources = append(create.Resources, resource)
				create.Locks = append(create.Locks, domain.OperationLock{Resource: resource, Generation: binding.Generation})
			}
		}
		// A merged target can require a different operation than its last edit.
		// Lock the concrete device selected by the derived execution step.
		var identity struct {
			VolumeID        string `json:"volume_id"`
			NICID           string `json:"nic_id"`
			ImageRevisionID string `json:"image_revision_id"`
			AssignmentID    string `json:"assignment_id"`
		}
		if err := json.Unmarshal(raw, &identity); err != nil {
			return err
		}
		for _, resource := range []domain.ResourceRef{{Kind: domain.ResourceKindVolume, ID: identity.VolumeID}, {Kind: domain.ResourceKindNetworkInterface, ID: identity.NICID}, {Kind: domain.ResourceKindImageRevision, ID: identity.ImageRevisionID}, {Kind: domain.ResourceKindMediaAssignment, ID: identity.AssignmentID}} {
			if resource.ID != "" && !slices.Contains(create.Resources, resource) {
				create.Resources = append(create.Resources, resource)
				if resource.Kind != domain.ResourceKindImageRevision {
					create.Locks = append(create.Locks, domain.OperationLock{Resource: resource, Generation: binding.Generation})
				}
			}
		}
		switch kind {
		case domain.OperationTypeServerMediaMount:
			var input domain.MountMediaIntent
			if err = json.Unmarshal(raw, &input); err == nil {
				child, _, err = tx.createMediaMountIntent(ctx, create, input.ImageRevisionID, input.Slot, mediaCopy)
			}
		case domain.OperationTypeServerMediaEject:
			var input domain.EjectMediaIntent
			if err = json.Unmarshal(raw, &input); err == nil {
				child, _, err = tx.createMediaEjectIntent(ctx, create, input.AssignmentID)
			}
		case domain.OperationTypeServerVolumeChange:
			var input domain.ChangeVolumeIntent
			if err = json.Unmarshal(raw, &input); err == nil {
				child, _, err = tx.createVolumeChangeIntent(ctx, create, input)
			}
		case domain.OperationTypeServerVolumeGrow:
			var input domain.GrowVolumeIntent
			if err = json.Unmarshal(raw, &input); err == nil {
				child, _, err = tx.createVolumeGrowthIntent(ctx, create, input.VolumeID, input.RequestedSize)
			}
		case domain.OperationTypeServerNICChange:
			var input domain.ChangeNICIntent
			if err = json.Unmarshal(raw, &input); err == nil {
				child, _, err = tx.createNICChangeIntent(ctx, create, input)
			}
		case domain.OperationTypeServerConfigure:
			child, _, err = tx.createConfigurationIntent(ctx, create, resources, tx.now.Add(-2*time.Minute), NativeConfigRolloutCreate{})
		default:
			err = fmt.Errorf("unsupported stored hardware change")
		}
	}
	if err != nil {
		return err
	}
	if _, err := tx.rw.ExecContext(ctx, `INSERT INTO native_hardware_steps (operation_id, application_id, change_id)
		VALUES (?, ?, ?)`, child.ID, parent.ID, nullOperationID(changeID)); err != nil {
		return dbError(err)
	}
	if err := tx.recordHardwareStep(ctx, parent.ID, child, "started"); err != nil {
		return err
	}
	if _, err := tx.rw.ExecContext(ctx, `UPDATE native_hardware_applications SET phase = ? WHERE operation_id = ?`, phase, parent.ID); err != nil {
		return err
	}
	_, err = tx.rw.ExecContext(ctx, `UPDATE operations SET phase = ? WHERE id = ?`, "hardware_"+phase, parent.ID)
	return err
}
