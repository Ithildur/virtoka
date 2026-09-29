package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strconv"
	"time"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/nodeproto"
)

// RejectPVEVMIDAllocation terminates queued work when the purpose-owned PVE
// range is exhausted before any Provider mutation. All reservations and
// transient input secrets owned by the Operation are released atomically.
func (s *Platform) RejectPVEVMIDAllocation(ctx context.Context,
	operationID domain.OperationID) (domain.Operation, error) {
	var operation domain.Operation
	err := s.Write(ctx, func(tx *PlatformTx) error {
		var err error
		operation, err = tx.GetOperation(ctx, operationID)
		if err != nil {
			return err
		}
		if operation.State != domain.OperationStateQueued {
			return fmt.Errorf("%w: queued PVE allocation Operation is required", ErrConflict)
		}
		switch operation.Type {
		case domain.OperationTypeServerProvision:
			if err := tx.releaseProvisioningWithoutBackend(ctx, operationID, "pve_vmid_exhausted"); err != nil {
				return err
			}
		case domain.OperationTypeImageImport:
			if err := tx.failImageImport(ctx, operation); err != nil {
				return err
			}
		case domain.OperationTypeServerMigrate:
			if _, err := loadCrossMigrationPlan(ctx, tx.rw, operationID); err != nil {
				return fmt.Errorf("%w: migration does not allocate a PVE VMID", ErrInvalid)
			}
			if err := tx.releaseCrossMigrationWithoutBackend(ctx, operationID,
				"pve_vmid_exhausted"); err != nil {
				return err
			}
		default:
			return fmt.Errorf("%w: Operation does not allocate a PVE VMID", ErrInvalid)
		}
		if err := tx.AppendOperationStep(ctx, operationID, "allocation_preflight", "failed",
			json.RawMessage(`{"error_code":"capacity_exceeded"}`)); err != nil {
			return err
		}
		operation, err = tx.FinishOperation(ctx, operationID, domain.OperationStateQueued, OperationFinish{
			State: domain.OperationStateFailed, Phase: "allocation_exhausted",
			ErrorCode: "capacity_exceeded", ErrorMessage: "PVE VMID range is exhausted",
		})
		return err
	})
	return operation, err
}

// AcquirePVEAllocator serializes the short interval in which one Manager
// selects and durably records a purpose-bound VMID. Existing local
// reservations are sent to the Node as exclusions; the lease is not held for
// a potentially long Provider operation or cross-Provider disk transfer.
func (s *Platform) AcquirePVEAllocator(ctx context.Context, operationID domain.OperationID) (bool, error) {
	var acquired bool
	err := s.Write(ctx, func(tx *PlatformTx) error {
		providerID, state, err := tx.pveAllocatorOperation(ctx, operationID)
		if err != nil {
			return err
		}
		if state != domain.OperationStateQueued {
			return fmt.Errorf("%w: PVE allocator requires a queued Operation", ErrConflict)
		}
		scope, err := pveClusterScope(ctx, tx.rw, providerID)
		if err != nil {
			return err
		}
		if _, err := tx.rw.ExecContext(ctx, `INSERT INTO pve_allocator_leases (
			scope_key, operation_id, acquired_at
		) VALUES (?, ?, ?) ON CONFLICT(scope_key) DO NOTHING`,
			scope, operationID, databaseTime(tx.now)); err != nil {
			return dbError(err)
		}
		var holder domain.OperationID
		if err := tx.rw.QueryRowContext(ctx, `SELECT operation_id FROM pve_allocator_leases
			WHERE scope_key = ?`, scope).Scan(&holder); err != nil {
			return err
		}
		acquired = holder == operationID
		return nil
	})
	return acquired, err
}

// PVEVMIDExclusions returns local reservations that have not materialized in
// PVE inventory yet. The caller must own the cluster allocator lease so the
// selection and subsequent reservation form one serialized decision.
func (s *Platform) PVEVMIDExclusions(ctx context.Context, operationID domain.OperationID,
	purpose nodeproto.PVEVMIDPurpose) ([]uint32, error) {
	minimum, maximum, valid := purpose.Bounds()
	if operationID == "" || !valid {
		return nil, fmt.Errorf("%w: PVE VMID exclusion request is invalid", ErrInvalid)
	}
	rows, err := s.db.QueryContext(ctx, `SELECT allocation.value
		FROM pve_allocator_leases lease
		JOIN backend_allocations allocation ON allocation.scope_key = lease.scope_key
		WHERE lease.operation_id = ?
		  AND allocation.kind = 'pve_vmid' AND allocation.operation_id <> ?
		  AND allocation.state IN ('reserved', 'uncertain')
		  AND CAST(allocation.value AS BIGINT) BETWEEN ? AND ?
		ORDER BY CAST(allocation.value AS BIGINT)
		LIMIT 4097`, operationID, operationID, minimum, maximum)
	if err != nil {
		return nil, dbError(err)
	}
	defer rows.Close()
	excluded := make([]uint32, 0)
	for rows.Next() {
		var raw string
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		value, err := strconv.ParseUint(raw, 10, 32)
		if err != nil || value < uint64(minimum) || value > uint64(maximum) {
			return nil, fmt.Errorf("stored PVE VMID allocation is invalid")
		}
		excluded = append(excluded, uint32(value))
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(excluded) > 4096 {
		return nil, fmt.Errorf("%w: too many pending PVE VMID reservations", ErrConflict)
	}
	return excluded, nil
}

// ReleasePVEAllocator releases only the lease owned by this Operation.
func (s *Platform) ReleasePVEAllocator(ctx context.Context, operationID domain.OperationID) error {
	return s.Write(ctx, func(tx *PlatformTx) error {
		return tx.releasePVEAllocator(ctx, operationID)
	})
}

func (tx *PlatformTx) releasePVEAllocator(ctx context.Context, operationID domain.OperationID) error {
	_, err := tx.rw.ExecContext(ctx, `DELETE FROM pve_allocator_leases
		WHERE operation_id = ?`, operationID)
	return dbError(err)
}

func (tx *PlatformTx) pveAllocatorOperation(ctx context.Context, operationID domain.OperationID) (domain.ProviderID, domain.OperationState, error) {
	var providerID domain.ProviderID
	var state domain.OperationState
	err := tx.rw.QueryRowContext(ctx, `SELECT intent.provider_id, operation.state
		FROM binding_intents intent JOIN operations operation ON operation.id = intent.operation_id
		WHERE intent.operation_id = ? AND intent.backend_kind IN ('pve_qemu', 'pve_lxc')`,
		operationID).Scan(&providerID, &state)
	if err == nil {
		return providerID, state, nil
	}
	if !errorsIsNoRows(err) {
		return "", "", err
	}
	err = tx.rw.QueryRowContext(ctx, `SELECT resource.resource_id, operation.state
		FROM operations operation JOIN operation_resources resource ON resource.operation_id = operation.id
		WHERE operation.id = ? AND operation.type = 'image.import'
		  AND resource.resource_kind = 'provider'`, operationID).Scan(&providerID, &state)
	if errorsIsNoRows(err) {
		return "", "", fmt.Errorf("%w: PVE allocator Operation is unavailable", ErrConflict)
	}
	return providerID, state, err
}

func (tx *PlatformTx) insertBindingIntent(ctx context.Context, intent domain.BindingIntent) error {
	if intent.OperationID == "" || intent.ServerID == "" || intent.ProviderID == "" || intent.HostID <= 0 ||
		intent.Generation == 0 || intent.IncarnationID == "" || intent.State != domain.BindingIntentReserved {
		return fmt.Errorf("%w: Binding intent fields are invalid", ErrInvalid)
	}
	if intent.BackendKind == domain.ServerKindPVEQEMU && intent.PVEGuestType != domain.PVEGuestTypeQEMU ||
		intent.BackendKind == domain.ServerKindPVELXC && intent.PVEGuestType != domain.PVEGuestTypeLXC ||
		intent.BackendKind == domain.ServerKindNativeQEMU && !validUUIDText(intent.NativeDomainUUID) {
		return fmt.Errorf("%w: Binding intent backend identity is invalid", ErrInvalid)
	}
	retainedNative, err := tx.retainsNativeBackendIdentity(ctx, intent)
	if err != nil {
		return err
	}
	_, err = tx.rw.ExecContext(ctx, `INSERT INTO binding_intents (
		operation_id, server_id, provider_id, host_id, generation,
		incarnation_id, backend_kind, pve_guest_type, native_domain_uuid,
		state, created_at, updated_at
	) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, 'reserved', ?, ?)`,
		intent.OperationID, intent.ServerID, intent.ProviderID, intent.HostID,
		intent.Generation, intent.IncarnationID, intent.BackendKind,
		nullPVEGuestType(intent.PVEGuestType), nullString(intent.NativeDomainUUID),
		databaseTime(tx.now), databaseTime(tx.now))
	if err != nil {
		return dbError(err)
	}
	if intent.NativeDomainUUID != "" && !retainedNative {
		if _, err := tx.insertBackendAllocation(ctx, intent.OperationID, intent.ProviderID,
			"native_domain_uuid", intent.NativeDomainUUID); err != nil {
			return err
		}
	}
	return nil
}

// retainsNativeBackendIdentity proves the operations that advance a Binding
// while keeping the current libvirt domain UUID.
func (tx *PlatformTx) retainsNativeBackendIdentity(ctx context.Context,
	intent domain.BindingIntent) (bool, error) {
	if intent.BackendKind != domain.ServerKindNativeQEMU || intent.NativeDomainUUID == "" {
		return false, nil
	}
	var retained bool
	err := tx.rw.QueryRowContext(ctx, `SELECT EXISTS (
		SELECT 1 FROM operations operation
		JOIN server_bindings current ON current.server_id = ? AND current.unbound_at IS NULL
		WHERE operation.id = ? AND current.provider_id = ?
		  AND current.generation + 1 = ? AND current.backend_kind = 'native_qemu'
		  AND current.native_domain_uuid = ? AND (
		    (operation.type = 'server.migrate' AND operation.input_json ->> 'mode' IN ('cold', 'hybrid')
		      AND current.host_id <> ? AND (operation.input_json ->> 'mode' = 'cold' OR current.incarnation_id = ?))
		    OR
		    (operation.type = 'server.reinstall' AND current.host_id = ?
		      AND current.incarnation_id <> ?)
		  )
	)`, intent.ServerID, intent.OperationID, intent.ProviderID,
		intent.Generation, intent.NativeDomainUUID, intent.HostID, intent.IncarnationID,
		intent.HostID, intent.IncarnationID).Scan(&retained)
	return retained, err
}

// ReservePVEVMID records the exact VMID selected from fresh PVE inventory and a
// next-id assertion. The Driver still rejects an external race.
func (tx *PlatformTx) ReservePVEVMID(ctx context.Context, operationID domain.OperationID, vmid uint32) (string, error) {
	if vmid < 100 || vmid > 999999999 {
		return "", fmt.Errorf("%w: PVE VMID is outside the supported range", ErrInvalid)
	}
	providerID, operationState, err := tx.pveAllocatorOperation(ctx, operationID)
	if err != nil {
		return "", err
	}
	if operationState != domain.OperationStateQueued {
		return "", fmt.Errorf("%w: PVE Operation no longer accepts an allocation", ErrConflict)
	}
	var bindingState domain.BindingIntentState
	if err := tx.rw.QueryRowContext(ctx, `SELECT state FROM binding_intents WHERE operation_id = ?`,
		operationID).Scan(&bindingState); err == nil && bindingState != domain.BindingIntentReserved {
		return "", fmt.Errorf("%w: PVE Binding intent no longer accepts an allocation", ErrConflict)
	} else if err != nil && !errorsIsNoRows(err) {
		return "", err
	}
	value := strconv.FormatUint(uint64(vmid), 10)
	allocationID, err := tx.insertBackendAllocation(ctx, operationID, providerID, "pve_vmid", value)
	if err != nil {
		return "", err
	}
	if err := tx.releasePVEAllocator(ctx, operationID); err != nil {
		return "", err
	}
	return allocationID, nil
}

// ReservePVEVMID persists a Node-selected PVE allocation in one write.
func (s *Platform) ReservePVEVMID(ctx context.Context, operationID domain.OperationID, vmid uint32) (string, error) {
	var allocationID string
	err := s.Write(ctx, func(tx *PlatformTx) error {
		var err error
		allocationID, err = tx.ReservePVEVMID(ctx, operationID, vmid)
		return err
	})
	return allocationID, err
}

// ReservedPVEVMID returns the exact not-yet-bound allocator decision.
func (s *Platform) ReservedPVEVMID(ctx context.Context, operationID domain.OperationID) (uint32, bool, error) {
	return reservedPVEVMID(ctx, s.db, operationID)
}

func (tx *PlatformTx) reservedPVEVMID(ctx context.Context, operationID domain.OperationID) (uint32, bool, error) {
	return reservedPVEVMID(ctx, tx.rw, operationID)
}

func reservedPVEVMID(ctx context.Context, queryer sqlQueryer, operationID domain.OperationID) (uint32, bool, error) {
	var value string
	err := queryer.QueryRowContext(ctx, `SELECT value FROM backend_allocations
		WHERE operation_id = ? AND kind = 'pve_vmid' AND state = 'reserved'`, operationID).Scan(&value)
	if errorsIsNoRows(err) {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, err
	}
	parsed, err := strconv.ParseUint(value, 10, 32)
	if err != nil || parsed < 100 || parsed > 999999999 {
		return 0, false, fmt.Errorf("stored PVE VMID allocation is invalid")
	}
	return uint32(parsed), true, nil
}

func (tx *PlatformTx) insertBackendAllocation(ctx context.Context, operationID domain.OperationID, providerID domain.ProviderID, kind, value string) (string, error) {
	if operationID == "" || providerID == "" || value == "" ||
		kind != "pve_vmid" && kind != "native_domain_uuid" {
		return "", fmt.Errorf("%w: backend allocation fields are invalid", ErrInvalid)
	}
	id, err := newID("backend-allocation")
	if err != nil {
		return "", err
	}
	now := databaseTime(tx.now)
	_, err = tx.rw.ExecContext(ctx, `INSERT INTO backend_allocations (
		id, operation_id, provider_id, kind, value, state, created_at, updated_at
	) VALUES (?, ?, ?, ?, ?, 'reserved', ?, ?)`, id, operationID, providerID, kind, value, now, now)
	if err != nil {
		return "", dbError(err)
	}
	return id, nil
}

func (tx *PlatformTx) getBindingIntent(ctx context.Context, operationID domain.OperationID) (domain.BindingIntent, error) {
	return getBindingIntent(ctx, tx.rw, operationID)
}

func getBindingIntent(ctx context.Context, queryer sqlQueryer, operationID domain.OperationID) (domain.BindingIntent, error) {
	var intent domain.BindingIntent
	var pveType, nativeUUID, bindingID sql.NullString
	var createdAt, updatedAt time.Time
	var releasedAt sql.NullTime
	if err := queryer.QueryRowContext(ctx, `SELECT
		operation_id, server_id, provider_id, host_id, generation,
		incarnation_id, backend_kind, pve_guest_type, native_domain_uuid,
		state, binding_id, created_at, updated_at, released_at
		FROM binding_intents WHERE operation_id = ?`, operationID).Scan(
		&intent.OperationID, &intent.ServerID, &intent.ProviderID, &intent.HostID,
		&intent.Generation, &intent.IncarnationID, &intent.BackendKind, &pveType,
		&nativeUUID, &intent.State, &bindingID, &createdAt, &updatedAt, &releasedAt,
	); err != nil {
		if errorsIsNoRows(err) {
			return domain.BindingIntent{}, ErrNotFound
		}
		return domain.BindingIntent{}, err
	}
	if pveType.Valid {
		intent.PVEGuestType = domain.PVEGuestType(pveType.String)
	}
	if nativeUUID.Valid {
		intent.NativeDomainUUID = nativeUUID.String
	}
	if bindingID.Valid {
		intent.BindingID = bindingID.String
	}
	var err error
	intent.CreatedAt, err = readTime(createdAt)
	if err != nil {
		return domain.BindingIntent{}, err
	}
	intent.UpdatedAt, err = readTime(updatedAt)
	if err != nil {
		return domain.BindingIntent{}, err
	}
	intent.ReleasedAt, err = timePtr(releasedAt)
	return intent, err
}

// ProvisioningTarget identifies the Provider boundary selected by one queued
// provisioning intent. Callers use Kind only to choose the typed Driver flow;
// backend identities remain private to the request builder.
type ProvisioningTarget struct {
	Kind       domain.ServerKind
	ProviderID domain.ProviderID
	HostID     domain.HostID
}

// ProvisioningTarget returns the immutable target of a queued provisioning
// Operation without exposing the private Binding intent as an application API.
func (s *Platform) ProvisioningTarget(ctx context.Context, operationID domain.OperationID) (ProvisioningTarget, error) {
	var target ProvisioningTarget
	var operationState domain.OperationState
	var intentState domain.BindingIntentState
	err := s.db.QueryRowContext(ctx, `SELECT intent.backend_kind, intent.provider_id,
		intent.host_id, operation.state, intent.state
		FROM binding_intents intent
		JOIN operations operation ON operation.id = intent.operation_id
		WHERE intent.operation_id = ? AND operation.type = ?`, operationID,
		domain.OperationTypeServerProvision).Scan(
		&target.Kind, &target.ProviderID, &target.HostID, &operationState, &intentState,
	)
	if errorsIsNoRows(err) {
		return ProvisioningTarget{}, ErrNotFound
	}
	if err != nil {
		return ProvisioningTarget{}, err
	}
	if operationState != domain.OperationStateQueued || intentState != domain.BindingIntentReserved ||
		(target.Kind != domain.ServerKindPVEQEMU && target.Kind != domain.ServerKindPVELXC &&
			target.Kind != domain.ServerKindNativeQEMU) {
		return ProvisioningTarget{}, fmt.Errorf("%w: queued provisioning target is unavailable", ErrConflict)
	}
	return target, nil
}

func nullPVEGuestType(value domain.PVEGuestType) any {
	if value == "" {
		return nil
	}
	return value
}

func validUUIDText(value string) bool {
	if len(value) != 36 || value[8] != '-' || value[13] != '-' || value[18] != '-' || value[23] != '-' {
		return false
	}
	for index, character := range value {
		if index == 8 || index == 13 || index == 18 || index == 23 {
			continue
		}
		if character < '0' || character > '9' && character < 'a' || character > 'f' {
			return false
		}
	}
	return true
}
