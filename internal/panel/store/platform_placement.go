package store

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"time"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/nodeproto"
)

// PVEProvisionReservation is the exact cluster-wide backend allocation that
// must still be absent immediately before the first Provider call.
type PVEProvisionReservation struct {
	ProviderID domain.ProviderID
	HostID     domain.HostID
	GuestType  domain.PVEGuestType
	VMID       uint32
}

// ReconcileNativeProvisionAllocation records a fresh local inventory and
// proves that the operation-owned domain UUID is still absent immediately
// before the first libvirt write.
func (s *Platform) ReconcileNativeProvisionAllocation(ctx context.Context, operationID domain.OperationID, sourceHostID domain.HostID, inventory InventorySnapshot) (domain.Operation, bool, error) {
	var operation domain.Operation
	proceed := false
	err := s.Write(ctx, func(tx *PlatformTx) error {
		current, err := tx.GetOperation(ctx, operationID)
		if err != nil {
			return err
		}
		operation = current
		if current.State.Terminal() {
			return nil
		}
		if current.Type != domain.OperationTypeServerProvision || current.State != domain.OperationStateQueued {
			return fmt.Errorf("%w: queued provision Operation is required", ErrConflict)
		}
		intent, err := tx.getBindingIntent(ctx, operationID)
		if err != nil {
			return err
		}
		if intent.BackendKind != domain.ServerKindNativeQEMU || intent.State != domain.BindingIntentReserved ||
			intent.HostID != sourceHostID || inventory.Profile != domain.NodeProfileNativeQEMU ||
			inventory.Native == nil || inventory.CapturedAt.Before(current.CreatedAt.Add(-time.Minute)) ||
			inventory.CapturedAt.After(tx.now.Add(time.Minute)) {
			return fmt.Errorf("%w: Native allocation observation does not match the reservation", ErrConflict)
		}
		var installationID string
		var maintenance bool
		var lifecycle domain.HostLifecycle
		if err := tx.rw.QueryRowContext(ctx, `SELECT installation_id, maintenance, lifecycle
			FROM hosts WHERE id = ? AND provider_id = ? AND profile = 'native_qemu'`,
			sourceHostID, intent.ProviderID).Scan(&installationID, &maintenance, &lifecycle); err != nil {
			if errorsIsNoRows(err) {
				return fmt.Errorf("%w: Native Host is unavailable", ErrConflict)
			}
			return err
		}
		if maintenance || lifecycle != domain.HostLifecycleEnrolled || installationID == "" {
			return fmt.Errorf("%w: Native Host is not writable", ErrConflict)
		}
		if err := tx.ReconcileNativeInventorySnapshot(ctx, intent.ProviderID, sourceHostID,
			installationID, inventory.CapturedAt, *inventory.Native); err != nil {
			return err
		}
		for _, observed := range inventory.Native.Domains {
			if observed.DomainUUID != intent.NativeDomainUUID {
				continue
			}
			detail, err := json.Marshal(map[string]any{
				"provider_id": intent.ProviderID,
				"host_id":     sourceHostID,
				"domain_uuid": intent.NativeDomainUUID,
			})
			if err != nil {
				return err
			}
			if err := tx.AppendOperationStep(ctx, operationID, "allocation_preflight", "failed", detail); err != nil {
				return err
			}
			if err := tx.releaseProvisioningWithoutBackend(ctx, operationID, "native_uuid_conflict"); err != nil {
				return err
			}
			operation, err = tx.FinishOperation(ctx, operationID, domain.OperationStateQueued, OperationFinish{
				State: domain.OperationStateFailed, Phase: "allocation_conflict",
				ErrorCode: "backend_conflict", ErrorMessage: "reserved Native domain UUID is already occupied",
			})
			return err
		}
		proceed = true
		return nil
	})
	return operation, proceed, err
}

// GetPVEProvisionReservation returns the durable allocation owned by one
// queued provisioning Operation.
func (s *Platform) GetPVEProvisionReservation(ctx context.Context, operationID domain.OperationID) (PVEProvisionReservation, error) {
	var reservation PVEProvisionReservation
	var value string
	var operationState domain.OperationState
	var intentState domain.BindingIntentState
	err := s.db.QueryRowContext(ctx, `SELECT intent.provider_id, intent.host_id,
		intent.pve_guest_type, allocation.value, operation.state, intent.state
		FROM binding_intents intent
		JOIN operations operation ON operation.id = intent.operation_id
		JOIN backend_allocations allocation ON allocation.operation_id = intent.operation_id
			AND allocation.provider_id = intent.provider_id AND allocation.kind = 'pve_vmid'
			AND allocation.state = 'reserved'
		WHERE intent.operation_id = ?`, operationID).Scan(
		&reservation.ProviderID, &reservation.HostID, &reservation.GuestType,
		&value, &operationState, &intentState,
	)
	if errorsIsNoRows(err) {
		return PVEProvisionReservation{}, ErrNotFound
	}
	if err != nil {
		return PVEProvisionReservation{}, err
	}
	vmid, err := strconv.ParseUint(value, 10, 32)
	if err != nil || vmid < 100 || vmid > 999999999 ||
		operationState != domain.OperationStateQueued || intentState != domain.BindingIntentReserved ||
		(reservation.GuestType != domain.PVEGuestTypeQEMU && reservation.GuestType != domain.PVEGuestTypeLXC) {
		return PVEProvisionReservation{}, fmt.Errorf("%w: PVE provisioning reservation is invalid", ErrConflict)
	}
	reservation.VMID = uint32(vmid)
	return reservation, nil
}

// ReconcilePVEProvisionAllocation rejects an externally occupied VMID before
// the Node creates a journal intent. It releases only this Operation's
// platform reservations and never touches the external PVE guest.
func (s *Platform) ReconcilePVEProvisionAllocation(ctx context.Context, operationID domain.OperationID, sourceHostID domain.HostID, located nodeproto.PVEBackendLocateResponse) (domain.Operation, bool, error) {
	var operation domain.Operation
	proceed := false
	err := s.Write(ctx, func(tx *PlatformTx) error {
		current, err := tx.GetOperation(ctx, operationID)
		if err != nil {
			return err
		}
		operation = current
		if current.State.Terminal() {
			return nil
		}
		if current.Type != domain.OperationTypeServerProvision || current.State != domain.OperationStateQueued {
			return fmt.Errorf("%w: queued provision Operation is required", ErrConflict)
		}
		reservation, err := tx.pveProvisionReservation(ctx, operationID)
		if err != nil {
			return err
		}
		if sourceHostID != reservation.HostID || located.Validate() != nil ||
			located.Request.GuestType != reservation.GuestType || located.Request.VMID != reservation.VMID ||
			located.CapturedAt.Before(current.CreatedAt.Add(-time.Minute)) || located.CapturedAt.After(tx.now.Add(time.Minute)) {
			return fmt.Errorf("%w: PVE allocation observation does not match the reservation", ErrConflict)
		}
		if err := tx.requirePVEProbeHost(ctx, sourceHostID, reservation.ProviderID); err != nil {
			return err
		}
		if !located.Exists {
			proceed = true
			return nil
		}
		if err := validatePVEObservations([]domain.PVEBackendObservation{*located.Backend}, false); err != nil {
			return err
		}
		detail, err := json.Marshal(map[string]any{
			"provider_id": reservation.ProviderID,
			"guest_type":  reservation.GuestType,
			"vmid":        reservation.VMID,
			"node_name":   located.NodeName,
		})
		if err != nil {
			return err
		}
		if err := tx.AppendOperationStep(ctx, operationID, "allocation_preflight", "failed", detail); err != nil {
			return err
		}
		if err := tx.releaseProvisioningWithoutBackend(ctx, operationID, "pve_vmid_conflict"); err != nil {
			return err
		}
		operation, err = tx.FinishOperation(ctx, operationID, domain.OperationStateQueued, OperationFinish{
			State: domain.OperationStateFailed, Phase: "allocation_conflict",
			ErrorCode: "backend_conflict", ErrorMessage: "reserved PVE VMID is already occupied",
		})
		return err
	})
	return operation, proceed, err
}

func (tx *PlatformTx) pveProvisionReservation(ctx context.Context, operationID domain.OperationID) (PVEProvisionReservation, error) {
	var reservation PVEProvisionReservation
	var value string
	if err := tx.rw.QueryRowContext(ctx, `SELECT intent.provider_id, intent.host_id,
		intent.pve_guest_type, allocation.value
		FROM binding_intents intent
		JOIN backend_allocations allocation ON allocation.operation_id = intent.operation_id
			AND allocation.provider_id = intent.provider_id AND allocation.kind = 'pve_vmid'
			AND allocation.state = 'reserved'
		WHERE intent.operation_id = ? AND intent.state = 'reserved'`, operationID).Scan(
		&reservation.ProviderID, &reservation.HostID, &reservation.GuestType, &value,
	); err != nil {
		if errorsIsNoRows(err) {
			return PVEProvisionReservation{}, fmt.Errorf("%w: PVE allocation is unavailable", ErrConflict)
		}
		return PVEProvisionReservation{}, err
	}
	vmid, err := strconv.ParseUint(value, 10, 32)
	if err != nil || vmid < 100 || vmid > 999999999 {
		return PVEProvisionReservation{}, fmt.Errorf("stored PVE allocation is invalid")
	}
	reservation.VMID = uint32(vmid)
	return reservation, nil
}

// ReconcilePVEOperationPlacement verifies the current Binding and cluster placement
// immediately before a queued lifecycle dispatch. A changed placement is
// recorded as drift and rejects the already-authorized Operation; an explicit
// rebind or migration must establish the next Binding generation.
func (s *Platform) ReconcilePVEOperationPlacement(ctx context.Context, operationID domain.OperationID, sourceHostID domain.HostID, located nodeproto.PVEBackendLocateResponse) (domain.Operation, bool, error) {
	var operation domain.Operation
	proceed := false
	err := s.Write(ctx, func(tx *PlatformTx) error {
		current, err := tx.GetOperation(ctx, operationID)
		if err != nil {
			return err
		}
		operation = current
		if current.State.Terminal() {
			return nil
		}
		if current.State != domain.OperationStateQueued || !pvePlacementOperation(current.Type) {
			return fmt.Errorf("%w: queued PVE Server Operation is required", ErrConflict)
		}
		serverID, err := singleServerResource(current.Resources)
		if err != nil {
			return err
		}
		binding, err := tx.CurrentBinding(ctx, serverID)
		if err != nil {
			return err
		}
		if binding.PVE == nil {
			proceed = true
			return nil
		}
		if binding.Generation != current.BindingGeneration || sourceHostID != binding.HostID ||
			located.Validate() != nil || located.Request.GuestType != binding.PVE.GuestType ||
			located.Request.VMID != binding.PVE.VMID || located.CapturedAt.Before(binding.BoundAt) ||
			located.CapturedAt.After(tx.now.Add(time.Minute)) {
			return fmt.Errorf("%w: PVE placement observation does not match the current Binding", ErrConflict)
		}
		if err := tx.requirePVEProbeHost(ctx, sourceHostID, binding.ProviderID); err != nil {
			return err
		}
		if !located.Exists {
			if current.Type == domain.OperationTypeServerDestroy {
				operation, err = tx.completeMissingPVEDestroy(ctx, current, binding, located.CapturedAt)
				return err
			}
			return tx.rejectPVEPlacement(ctx, current, binding, nil, domain.BackendMissing,
				"backend_missing", "current PVE backend is absent from cluster inventory", &operation)
		}
		if err := validatePVEObservations([]domain.PVEBackendObservation{*located.Backend}, false); err != nil {
			return err
		}
		target, err := tx.pveHostByNodeName(ctx, binding.ProviderID, located.NodeName)
		if err != nil {
			if errorsIsNoRows(err) {
				return tx.rejectPVEPlacement(ctx, current, binding, located.Backend, domain.BackendConflict,
					"topology_conflict", "PVE backend is placed on an unregistered cluster node", &operation)
			}
			return err
		}
		if target.ProviderID == binding.ProviderID && target.HostID == binding.HostID {
			if err := tx.recordLocatedPVEBackend(ctx, binding, *located.Backend, domain.BackendBound, located.CapturedAt); err != nil {
				return err
			}
			proceed = true
			return nil
		}
		moved, err := tx.rejectMovedPVEPlacement(ctx, current, binding, target,
			*located.Backend, located.CapturedAt)
		if err != nil {
			return err
		}
		operation = moved
		return nil
	})
	return operation, proceed, err
}

func (tx *PlatformTx) requirePVEProbeHost(ctx context.Context, hostID domain.HostID, providerID domain.ProviderID) error {
	var count int
	if err := tx.rw.QueryRowContext(ctx, `SELECT COUNT(*) FROM hosts host
		JOIN pve_host_facts fact ON fact.host_id = host.id AND fact.provider_id = host.provider_id
		WHERE host.id = ? AND host.provider_id = ? AND host.profile = 'pve'
		  AND host.lifecycle = 'enrolled' AND host.maintenance = FALSE AND host.installation_id <> ''`,
		hostID, providerID).Scan(&count); err != nil {
		return err
	}
	if count != 1 {
		return fmt.Errorf("%w: PVE probe Host is not current", ErrConflict)
	}
	return nil
}

type pveHostPlacement struct {
	ProviderID domain.ProviderID
	HostID     domain.HostID
}

func (tx *PlatformTx) pveHostByNodeName(ctx context.Context, sourceProviderID domain.ProviderID,
	nodeName string) (pveHostPlacement, error) {
	var target pveHostPlacement
	err := tx.rw.QueryRowContext(ctx, `SELECT host.provider_id, host.id
		FROM provider_topologies source
		JOIN hosts host ON host.pve_cluster_identity = source.cluster_identity
		  AND host.pve_node_name = ?
		WHERE source.provider_id = ? AND host.lifecycle = 'enrolled'
		  AND host.installation_id <> ''`, nodeName, sourceProviderID).Scan(
		&target.ProviderID, &target.HostID)
	return target, err
}

func (tx *PlatformTx) rejectPVEPlacement(
	ctx context.Context,
	operation domain.Operation,
	binding domain.ServerBinding,
	backend *domain.PVEBackendObservation,
	classification domain.BackendClassification,
	code string,
	message string,
	output *domain.Operation,
) error {
	if backend == nil {
		var inventoryID string
		err := tx.rw.QueryRowContext(ctx, `UPDATE backend_inventory SET classification = 'missing',
			observed_at = ? WHERE provider_id = ? AND host_id = ? AND backend_kind = ? AND backend_ref = ?
			RETURNING id`, databaseTime(tx.now), binding.ProviderID, binding.HostID,
			bindingKind(binding), bindingBackendRef(binding)).Scan(&inventoryID)
		if err != nil && !errorsIsNoRows(err) {
			return err
		}
	} else {
		if err := tx.recordLocatedPVEBackend(ctx, binding, *backend, classification, tx.now); err != nil {
			return err
		}
	}
	if _, err := tx.MarkServerError(ctx, binding.ServerID); err != nil {
		return err
	}
	detail, err := json.Marshal(map[string]any{"error_code": code, "classification": classification})
	if err != nil {
		return err
	}
	if err := tx.AppendOperationStep(ctx, operation.ID, "placement_preflight", "failed", detail); err != nil {
		return err
	}
	finished, err := tx.FinishOperation(ctx, operation.ID, domain.OperationStateQueued, OperationFinish{
		State: domain.OperationStateFailed, Phase: "placement_rejected", ErrorCode: code, ErrorMessage: message,
	})
	if err != nil {
		return err
	}
	*output = finished
	return nil
}

func (tx *PlatformTx) rejectMovedPVEPlacement(
	ctx context.Context,
	operation domain.Operation,
	old domain.ServerBinding,
	target pveHostPlacement,
	backend domain.PVEBackendObservation,
	observedAt time.Time,
) (domain.Operation, error) {
	boundary := observedAt.UTC()
	if boundary.After(tx.now) {
		boundary = tx.now
	}
	if boundary.Before(old.BoundAt) {
		return domain.Operation{}, fmt.Errorf("%w: placement boundary precedes the current Binding", ErrConflict)
	}
	if err := tx.closeOpenMeterSourcesIncomplete(ctx, old.ServerID, boundary,
		"PVE placement changed without a terminal migration counter boundary"); err != nil {
		return domain.Operation{}, err
	}
	if _, err := tx.rw.ExecContext(ctx, `UPDATE resource_reservations SET state = 'uncertain', updated_at = ?
		WHERE server_id = ? AND state = 'allocated'`, databaseTime(tx.now), old.ServerID); err != nil {
		return domain.Operation{}, dbError(err)
	}
	if _, err := tx.rw.ExecContext(ctx, `UPDATE nic_placements SET state = 'uncertain', activated_at = NULL
		WHERE nic_id IN (SELECT id FROM server_nics WHERE server_id = ?)
		  AND binding_generation = ? AND state = 'active'`, old.ServerID, old.Generation); err != nil {
		return domain.Operation{}, dbError(err)
	}
	observedPlacement := old
	observedPlacement.ProviderID = target.ProviderID
	observedPlacement.HostID = target.HostID
	if err := tx.recordLocatedPVEBackend(ctx, observedPlacement, backend, domain.BackendDrift, observedAt); err != nil {
		return domain.Operation{}, err
	}
	if _, err := tx.rw.ExecContext(ctx, `UPDATE observed_servers SET stale = TRUE WHERE server_id = ?`, old.ServerID); err != nil {
		return domain.Operation{}, dbError(err)
	}
	if _, err := tx.MarkServerError(ctx, old.ServerID); err != nil {
		return domain.Operation{}, err
	}
	before, _ := json.Marshal(map[string]any{"host_id": old.HostID, "binding_generation": old.Generation})
	after, _ := json.Marshal(map[string]any{"observed_provider_id": target.ProviderID,
		"observed_host_id": target.HostID, "binding_generation": old.Generation})
	if _, err := tx.appendAudit(ctx, AuditCreate{
		RequestID:   "system:placement:" + string(operation.ID),
		Actor:       domain.PrincipalRef{Kind: domain.PrincipalKindSystem, ID: "placement-reconciler"},
		Action:      "server.binding.placement_drift",
		Resource:    domain.ResourceRef{Kind: domain.ResourceKindServer, ID: string(old.ServerID)},
		OperationID: operation.ID, ProviderID: target.ProviderID, HostID: target.HostID,
		ServerID: old.ServerID, BindingGeneration: old.Generation,
		Before: before, After: after, Result: domain.AuditFailed,
	}); err != nil {
		return domain.Operation{}, err
	}
	if err := tx.AppendOperationStep(ctx, operation.ID, "placement_drift", "failed", after); err != nil {
		return domain.Operation{}, err
	}
	return tx.FinishOperation(ctx, operation.ID, domain.OperationStateQueued, OperationFinish{
		State: domain.OperationStateFailed, Phase: "placement_changed", ErrorCode: "config_changed",
		ErrorMessage: "PVE placement changed outside the platform; a typed rebind or migrate Operation is required",
	})
}

func (tx *PlatformTx) recordLocatedPVEBackend(ctx context.Context, binding domain.ServerBinding, backend domain.PVEBackendObservation, classification domain.BackendClassification, observedAt time.Time) error {
	_, err := tx.upsertPVEBackendInventory(ctx, binding.ProviderID, binding.HostID, observedAt, backend, classification)
	if err != nil {
		return err
	}

	if classification != domain.BackendBound {
		return nil
	}
	return tx.RecordObservedServer(ctx, domain.ObservedServer{
		ServerID: binding.ServerID, BindingGeneration: binding.Generation,
		Power: backend.Power, ObservedAt: observedAt.UTC(),
	}, ObservedResources{
		Name: backend.Name, VCPUs: backend.CPUs,
		MemoryBytes: backend.MemoryBytes,
		DiskBytes:   new(backend.DiskBytes),
	})
}

func (tx *PlatformTx) closeOpenMeterSourcesIncomplete(ctx context.Context, serverID domain.ServerID, boundary time.Time, reason string) error {
	if _, err := tx.rw.ExecContext(ctx, `UPDATE meter_sources SET
		ended_at = ?, end_boundary = 'interface', end_state = 'incomplete', end_reason = ?,
		end_recorded_at = ?
		WHERE server_id = ? AND ended_at IS NULL AND started_at <= ?`,
		databaseTime(boundary), reason, tx.now, serverID, databaseTime(boundary)); err != nil {
		return dbError(err)
	}
	if err := tx.evaluateUsageReadinessIfPresent(ctx, serverID); err != nil {
		return err
	}
	_, err := tx.rw.ExecContext(ctx, `UPDATE usage_cycles SET state = 'closing'
		WHERE server_id = ? AND state = 'ready' AND ends_at >= ?`, serverID, databaseTime(boundary))
	return dbError(err)
}

func pvePlacementOperation(operationType domain.OperationType) bool {
	switch operationType {
	case domain.OperationTypeServerStart, domain.OperationTypeServerShutdown,
		domain.OperationTypeServerPowerOff, domain.OperationTypeServerReboot,
		domain.OperationTypeServerConfigure, domain.OperationTypeServerDestroy:
		return true
	default:
		return false
	}
}
