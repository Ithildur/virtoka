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

// completeMissingPVEDestroy is the explicit retirement path for a PVE backend
// that inventory already proves was deleted outside the platform. Ordinary
// inventory never calls it and therefore never releases ownership or usage
// facts by itself.
func (tx *PlatformTx) completeMissingPVEDestroy(ctx context.Context, operation domain.Operation,
	binding domain.ServerBinding, observedAt time.Time) (domain.Operation, error) {
	if operation.Type != domain.OperationTypeServerDestroy || operation.State != domain.OperationStateQueued ||
		binding.PVE == nil || operation.BindingGeneration != binding.Generation ||
		observedAt.IsZero() || observedAt.Before(binding.BoundAt) || observedAt.After(tx.now.Add(time.Minute)) {
		return domain.Operation{}, fmt.Errorf("%w: missing PVE backend retirement evidence is invalid", ErrConflict)
	}
	if _, err := tx.StartOperation(ctx, operation.ID, "external_absence_verified"); err != nil {
		return domain.Operation{}, err
	}
	var openMeters int
	if err := tx.rw.QueryRowContext(ctx, `SELECT COUNT(*) FROM meter_sources
		WHERE server_id = ? AND binding_generation = ? AND ended_at IS NULL`,
		binding.ServerID, binding.Generation).Scan(&openMeters); err != nil {
		return domain.Operation{}, err
	}
	if openMeters != 0 {
		if err := tx.closeOpenMeterSourcesIncomplete(ctx, binding.ServerID, observedAt,
			"PVE backend was deleted outside the platform before a terminal counter boundary"); err != nil {
			return domain.Operation{}, err
		}
	}
	if err := tx.closeDestroyUsage(ctx, binding.ServerID); err != nil {
		return domain.Operation{}, err
	}
	if err := tx.releaseDestroyedServerResources(ctx, binding); err != nil {
		return domain.Operation{}, err
	}
	if err := tx.CloseCurrentBinding(ctx, binding.ServerID, binding.Generation,
		binding.IncarnationID, tx.now); err != nil {
		return domain.Operation{}, err
	}
	if _, err := tx.ConfirmServerDeleted(ctx, binding.ServerID, "externally_deleted_provider_confirmed_absent"); err != nil {
		return domain.Operation{}, err
	}
	if err := tx.retireMissingBackendInventory(ctx, binding); err != nil {
		return domain.Operation{}, err
	}
	detail, err := json.Marshal(map[string]any{
		"outcome": "provider_confirmed_absent", "observed_at": observedAt.UTC(),
	})
	if err != nil {
		return domain.Operation{}, err
	}
	if err := tx.AppendOperationStep(ctx, operation.ID, "external_absence_verified", "succeeded", detail); err != nil {
		return domain.Operation{}, err
	}
	before, _ := json.Marshal(map[string]any{"host_id": binding.HostID,
		"binding_generation": binding.Generation, "backend_ref": bindingBackendRef(binding)})
	if _, err := tx.appendAudit(ctx, AuditCreate{
		RequestID: "operation:" + string(operation.ID), Actor: operation.Actor,
		Action:      "server.retire_missing_backend",
		Resource:    domain.ResourceRef{Kind: domain.ResourceKindServer, ID: string(binding.ServerID)},
		OperationID: operation.ID, ProviderID: binding.ProviderID, HostID: binding.HostID,
		ServerID: binding.ServerID, BindingGeneration: binding.Generation,
		Before: before, After: detail, Result: domain.AuditSucceeded,
	}); err != nil {
		return domain.Operation{}, err
	}
	return tx.FinishOperation(ctx, operation.ID, domain.OperationStateRunning, OperationFinish{
		State: domain.OperationStateSucceeded, Phase: "provider_confirmed_absent",
	})
}

func (tx *PlatformTx) retireMissingBackendInventory(ctx context.Context, binding domain.ServerBinding) error {
	var inventoryID string
	err := tx.rw.QueryRowContext(ctx, `SELECT id FROM backend_inventory
		WHERE provider_id = ? AND host_id = ? AND backend_kind = ? AND backend_ref = ?`, binding.ProviderID,
		binding.HostID, bindingKind(binding), bindingBackendRef(binding)).Scan(&inventoryID)
	if errorsIsNoRows(err) {
		return nil
	}
	if err != nil {
		return err
	}
	_, err = tx.rw.ExecContext(ctx, `DELETE FROM backend_inventory WHERE id = ?`, inventoryID)
	return dbError(err)
}

// ReconcileAndCompleteDestroy closes platform ownership only after a fresh
// local inventory proves that the exact bound backend no longer exists.
// Meter sources must already contain and acknowledge their terminal boundary;
// deletion never silently discards an unfinished counts_toward_allowance interval.
func (s *Platform) ReconcileAndCompleteDestroy(ctx context.Context, operationID domain.OperationID, inventory InventorySnapshot) (domain.Operation, error) {
	var completed domain.Operation
	err := s.Write(ctx, func(tx *PlatformTx) error {
		operation, err := tx.GetOperation(ctx, operationID)
		if err != nil {
			return err
		}
		if operation.Type != domain.OperationTypeServerDestroy ||
			operation.State != domain.OperationStateRunning && operation.State != domain.OperationStateCancelRequested {
			return fmt.Errorf("%w: destroy Operation is not awaiting inventory", ErrConflict)
		}
		dispatch, err := getOperationDispatch(ctx, tx.rw, operationID)
		if err != nil {
			return err
		}
		if dispatch.Method != nodeproto.MethodServerDestroy || dispatch.State != OperationDispatchAcknowledged ||
			dispatch.NodeState != domain.OperationStateSucceeded || inventory.CapturedAt.IsZero() ||
			inventory.CapturedAt.Before(dispatch.CreatedAt.Add(-time.Minute)) ||
			inventory.CapturedAt.After(tx.now.Add(time.Minute)) {
			return fmt.Errorf("%w: successful destroy dispatch and fresh inventory are required", ErrConflict)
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
			return fmt.Errorf("%w: destroy Binding changed", ErrConflict)
		}
		if binding.PVE != nil {
			if inventory.Profile != domain.NodeProfilePVE || inventory.PVE == nil {
				return fmt.Errorf("%w: destroy inventory profile differs from Binding", ErrConflict)
			}
			for _, guest := range inventory.PVE.Guests {
				if guest.Type == binding.PVE.GuestType && guest.VMID == binding.PVE.VMID {
					return fmt.Errorf("%w: destroyed PVE backend is still present", ErrConflict)
				}
			}
			for _, template := range inventory.PVE.Templates {
				if template.Type == binding.PVE.GuestType && template.VMID == binding.PVE.VMID {
					return fmt.Errorf("%w: destroyed PVE backend identity is still present as a template", ErrConflict)
				}
			}
		} else if binding.Native != nil {
			if inventory.Profile != domain.NodeProfileNativeQEMU || inventory.Native == nil {
				return fmt.Errorf("%w: destroy inventory profile differs from Binding", ErrConflict)
			}
			for _, observed := range inventory.Native.Domains {
				if observed.DomainUUID == binding.Native.DomainUUID {
					return fmt.Errorf("%w: destroyed Native backend is still present", ErrConflict)
				}
			}
		} else {
			return fmt.Errorf("stored destroy Binding has no backend identity")
		}
		if err := tx.reconcileBindingInventory(ctx, binding, dispatch, inventory); err != nil {
			return err
		}
		var openMeters int
		if err := tx.rw.QueryRowContext(ctx, `SELECT COUNT(*) FROM meter_sources
			WHERE server_id = ? AND binding_generation = ? AND ended_at IS NULL`,
			serverID, binding.Generation).Scan(&openMeters); err != nil {
			return err
		}
		if openMeters != 0 {
			return fmt.Errorf("%w: terminal Meter boundary is required before destroy completion", ErrConflict)
		}
		if err := tx.closeDestroyUsage(ctx, serverID); err != nil {
			return err
		}
		if err := tx.releaseDestroyedServerResources(ctx, binding); err != nil {
			return err
		}
		if err := tx.CloseCurrentBinding(ctx, serverID, binding.Generation, binding.IncarnationID, tx.now); err != nil {
			return err
		}
		if _, err := tx.ConfirmServerDeleted(ctx, serverID, "provider_confirmed_destroy"); err != nil {
			return err
		}
		completed, err = tx.FinishOperation(ctx, operationID, operation.State, OperationFinish{
			State: domain.OperationStateSucceeded, Phase: "provider_confirmed_absent",
			ProviderTaskRef: dispatch.ProviderTaskRef,
		})
		return err
	})
	return completed, err
}

func (tx *PlatformTx) closeDestroyUsage(ctx context.Context, serverID domain.ServerID) error {
	rows, err := tx.rw.QueryContext(ctx, `SELECT id, started_at, scheduled_end_at FROM usage_cycles
		WHERE server_id = ? AND state = 'open' ORDER BY started_at`, serverID)
	if err != nil {
		return err
	}
	type openCycle struct {
		id        string
		startedAt time.Time
		endAt     time.Time
	}
	var cycles []openCycle
	for rows.Next() {
		var cycle openCycle
		var startedRaw, scheduledRaw time.Time
		if err := rows.Scan(&cycle.id, &startedRaw, &scheduledRaw); err != nil {
			_ = rows.Close()
			return err
		}
		cycle.startedAt, err = readTime(startedRaw)
		if err == nil {
			cycle.endAt, err = readTime(scheduledRaw)
		}
		if err != nil {
			_ = rows.Close()
			return err
		}
		cycles = append(cycles, cycle)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return err
	}
	if err := rows.Close(); err != nil {
		return err
	}
	for _, cycle := range cycles {
		if cycle.endAt.Before(tx.now) {
			return fmt.Errorf("%w: overdue Usage Cycle must be finalized before destroy completion", ErrConflict)
		}
		endedAt := tx.now
		if !endedAt.After(cycle.startedAt) {
			return fmt.Errorf("%w: destroy cannot close a zero-length Usage Cycle", ErrConflict)
		}
		if _, err := tx.CloseUsageCycle(ctx, cycle.id, endedAt); err != nil {
			return err
		}
	}
	return nil
}

func (tx *PlatformTx) releaseDestroyedServerResources(ctx context.Context, binding domain.ServerBinding) error {
	now := databaseTime(tx.now)
	serverID := binding.ServerID
	if err := tx.supersedeServerCredentials(ctx, serverID, binding.Generation, ""); err != nil {
		return err
	}
	if _, err := tx.rw.ExecContext(ctx, `DELETE FROM volume_image_refs
		WHERE volume_id IN (SELECT id FROM volumes WHERE server_id = ? AND binding_generation = ?)`,
		serverID, binding.Generation); err != nil {
		return dbError(err)
	}
	if _, err := tx.rw.ExecContext(ctx, `UPDATE volumes SET lifecycle = 'deleted', deleted_at = ?, updated_at = ?
		WHERE server_id = ? AND binding_generation = ? AND lifecycle IN ('active', 'detached', 'uncertain')`,
		now, now, serverID, binding.Generation); err != nil {
		return dbError(err)
	}
	if _, err := tx.rw.ExecContext(ctx, `UPDATE ip_assignments SET lifecycle = 'released', released_at = ?
		WHERE nic_id IN (SELECT id FROM server_nics WHERE server_id = ?)
		  AND lifecycle IN ('reserved', 'active')`, now, serverID); err != nil {
		return dbError(err)
	}
	if _, err := tx.rw.ExecContext(ctx, `UPDATE ipv4_block_allocation_units SET released_at = ?
		WHERE allocation_id IN (SELECT allocation.id FROM ipv4_block_allocations allocation
			JOIN server_nics nic ON nic.id = allocation.nic_id
			WHERE nic.server_id = ? AND allocation.lifecycle IN ('reserved', 'active'))
		  AND released_at IS NULL`, now, serverID); err != nil {
		return dbError(err)
	}
	if _, err := tx.rw.ExecContext(ctx, `UPDATE ipv4_block_allocations allocation
		SET lifecycle = 'released', released_at = ?
		FROM server_nics nic
		WHERE allocation.nic_id = nic.id AND nic.server_id = ?
		  AND allocation.lifecycle IN ('reserved', 'active')`, now, serverID); err != nil {
		return dbError(err)
	}
	if _, err := tx.rw.ExecContext(ctx, `UPDATE prefix_delegations SET lifecycle = 'released', released_at = ?
		WHERE nic_id IN (SELECT id FROM server_nics WHERE server_id = ?)
		  AND lifecycle IN ('reserved', 'active')`, now, serverID); err != nil {
		return dbError(err)
	}
	if _, err := tx.rw.ExecContext(ctx, `UPDATE nic_placements SET state = 'released', released_at = ?
		WHERE nic_id IN (SELECT id FROM server_nics WHERE server_id = ?)
		  AND state IN ('reserved', 'active', 'uncertain')`, now, serverID); err != nil {
		return dbError(err)
	}
	if _, err := tx.rw.ExecContext(ctx, `UPDATE server_nics SET lifecycle = 'released', released_at = ?
		WHERE server_id = ? AND lifecycle IN ('reserved', 'active')`, now, serverID); err != nil {
		return dbError(err)
	}
	if _, err := tx.rw.ExecContext(ctx, `UPDATE resource_reservations SET state = 'released', updated_at = ?, released_at = ?
		WHERE server_id = ? AND state IN ('reserved', 'allocated', 'uncertain')`, now, now, serverID); err != nil {
		return dbError(err)
	}
	if binding.PVE != nil {
		scope, err := pveClusterScope(ctx, tx.rw, binding.ProviderID)
		if err != nil {
			return err
		}
		if _, err := tx.rw.ExecContext(ctx, `UPDATE backend_allocations SET state = 'released', updated_at = ?, released_at = ?
			WHERE scope_key = ? AND kind = 'pve_vmid' AND value = ? AND state IN ('reserved', 'bound', 'uncertain')`,
			now, now, scope, strconv.FormatUint(uint64(binding.PVE.VMID), 10)); err != nil {
			return dbError(err)
		}
	}
	if binding.Native != nil {
		if _, err := tx.rw.ExecContext(ctx, `UPDATE backend_allocations SET state = 'released', updated_at = ?, released_at = ?
			WHERE scope_key = ? AND kind = 'native_domain_uuid' AND value = ? AND state IN ('reserved', 'bound', 'uncertain')`,
			now, now, binding.ProviderID, binding.Native.DomainUUID); err != nil {
			return dbError(err)
		}
	}
	if _, err := tx.rw.ExecContext(ctx, `UPDATE binding_intents SET state = 'released', updated_at = ?, released_at = ?
		WHERE binding_id = ? AND state IN ('bound', 'uncertain')`, now, now, binding.ID); err != nil {
		return dbError(err)
	}
	if err := tx.closeServerAssignments(ctx, serverID); err != nil {
		return err
	}
	if _, err := tx.rw.ExecContext(ctx, `UPDATE server_entitlements
		SET effective_until = GREATEST(effective_from, ?),
		    cancelled_at = CASE WHEN effective_from >= ? THEN ?::timestamptz END
		WHERE server_id = ? AND cancelled_at IS NULL
		  AND (effective_until IS NULL OR effective_until > ?)`, now, now, now, serverID, now); err != nil {
		return dbError(err)
	}
	if _, err := tx.rw.ExecContext(ctx, `UPDATE observed_servers SET stale = TRUE WHERE server_id = ?`, serverID); err != nil {
		return dbError(err)
	}
	return nil
}
