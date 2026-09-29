package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"slices"
	"time"

	"github.com/Ithildur/virtoka/internal/domain"
)

// CreatePreallocation commits the Owner's install target and its capacity and addresses.
func (tx *PlatformTx) CreatePreallocation(ctx context.Context, input domain.ProvisionServerIntent,
	actor domain.PrincipalRef, requestID string, idempotency domain.OperationIdempotency, freshAfter time.Time) (domain.Server, error) {
	if input.ImageID != "" || input.ProviderID != "" || input.Timezone != "" ||
		len(input.SSHKeyIDs) != 0 || input.HostID <= 0 {
		return domain.Server{}, fmt.Errorf("%w: invalid preallocation selection", ErrInvalid)
	}
	var locked domain.HostID
	if err := tx.rw.QueryRowContext(ctx, `SELECT id FROM hosts WHERE id = ? FOR UPDATE`, input.HostID).Scan(&locked); err != nil {
		if errorsIsNoRows(err) {
			return domain.Server{}, ErrNotFound
		}
		return domain.Server{}, dbError(err)
	}
	host, err := tx.GetHost(ctx, input.HostID)
	if err != nil {
		return domain.Server{}, err
	}
	if err := tx.requireProvisionCapabilities(ctx, host); err != nil {
		return domain.Server{}, err
	}
	if err := tx.requireHostProvisionReady(ctx, host.ID, freshAfter); err != nil {
		return domain.Server{}, err
	}
	plan, err := tx.planRevisionAvailable(ctx, input.PlanRevisionID)
	if err != nil {
		return domain.Server{}, err
	}
	storage := domain.StorageRef{PoolID: input.StoragePool, LocationID: input.StorageLocation}
	placement := input
	placement.ProviderID, placement.AvailabilityZoneID = host.ProviderID, host.AvailabilityZoneID
	spec, err := tx.preallocationDelivery(ctx, host, placement, plan.Spec)
	if err != nil {
		return domain.Server{}, err
	}
	networks, err := tx.profileNetworkAllocations(ctx, plan.Spec, spec)
	if err != nil {
		return domain.Server{}, err
	}
	storageBytes := provisionStorageBytes(spec)
	if err := tx.requireStorageCapacity(ctx, storage, storageBytes); err != nil {
		return domain.Server{}, err
	}
	server, _, err := tx.CreateProvisioningServer(ctx, ProvisioningServerCreate{
		Name: input.Name, Kind: input.ServerKind, AvailabilityZoneID: host.AvailabilityZoneID, OwnerID: input.OwnerID, ActorID: actor.ID,
		allowGeneratedHostname: true,
	})
	if err != nil {
		return domain.Server{}, err
	}
	placement.Name = server.Name
	raw, err := json.Marshal(placement)
	if err != nil {
		return domain.Server{}, err
	}
	reservation, reused, err := tx.CreateOperation(ctx, domain.OperationCreate{
		Type: domain.OperationTypeServerPreallocate, Actor: actor, Input: raw,
		Resources:   provisioningResources(placement, server.ID, spec, nil),
		Locks:       []domain.OperationLock{{Resource: domain.ResourceRef{Kind: domain.ResourceKindServer, ID: string(server.ID)}}},
		Idempotency: idempotency, RequestID: requestID,
	})
	if err != nil {
		return domain.Server{}, err
	}
	if reused {
		return domain.Server{}, fmt.Errorf("%w: reservation already exists", ErrConflict)
	}
	if err := tx.reserveProvisioningResources(ctx, reservation.ID, server.ID, placement, spec, networks, freshAfter); err != nil {
		return domain.Server{}, err
	}
	_, err = tx.rw.ExecContext(ctx, `INSERT INTO server_preallocations
		(server_id, host_id, plan_revision_id, selection_json, storage_pool_id, storage_location_id, storage_bytes, reservation_operation_id, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`, server.ID, host.ID, plan.ID, string(raw), nullStoragePoolID(storage.PoolID),
		nullStorageLocationID(storage.LocationID), dbBytes(storageBytes), reservation.ID, databaseTime(tx.now))
	if err != nil {
		return domain.Server{}, err
	}
	if err := tx.startLocalOperation(ctx, reservation.ID, "resources_reserved"); err != nil {
		return domain.Server{}, err
	}
	_, err = tx.FinishOperation(ctx, reservation.ID, domain.OperationStateRunning,
		OperationFinish{State: domain.OperationStateSucceeded, Phase: "resources_reserved"})
	return server, err
}

func (tx *PlatformTx) preallocationDelivery(ctx context.Context, host domain.Host, intent domain.ProvisionServerIntent,
	plan domain.PlanSpec) (domain.ProvisioningProfileSpec, error) {
	if len(plan.SystemImages.AllowedImageIDs) == 0 {
		return domain.ProvisioningProfileSpec{}, fmt.Errorf("%w: Plan offers no installation images", ErrConflict)
	}
	if err := requirePlanZone(plan, host.AvailabilityZoneID); err != nil {
		return domain.ProvisioningProfileSpec{}, err
	}
	base, machines, err := installationBase(ctx, tx.rw, host, intent, plan)
	if err != nil {
		return base, err
	}
	if !plan.Resources.Contains(base.Resources()) || !base.WithinQoS(plan.QoS) {
		return base, fmt.Errorf("%w: Plan does not contain selected resources", ErrConflict)
	}
	// Stop at the first compatible batch without loading the entire catalog.
	for ids := range slices.Chunk(plan.SystemImages.AllowedImageIDs, 16) {
		candidates, err := installationCandidates(ctx, tx.rw, ids, intent, base)
		if err != nil {
			return base, err
		}
		for _, candidate := range candidates {
			if validateInstallationGuest(base.Server, machines, candidate.copy.Guest) != nil {
				continue
			}
			spec, err := tx.pinInstallationImage(ctx, base, candidate.id)
			if err != nil {
				return spec, err
			}
			_, err = tx.profilePlacement(ctx, spec, host.ID)
			return spec, err
		}
	}
	return base, fmt.Errorf("%w: Plan has no usable installation image on this Host", ErrConflict)
}

// Preallocation returns the frozen installation selection for an existing Server.
func (s *Platform) Preallocation(ctx context.Context, serverID domain.ServerID) (domain.ProvisionServerIntent, error) {
	var input domain.ProvisionServerIntent
	var raw string
	if err := s.db.QueryRowContext(ctx, `SELECT selection_json FROM server_preallocations WHERE server_id = ? AND operation_id IS NULL`, serverID).Scan(&raw); err != nil {
		if errorsIsNoRows(err) {
			return input, ErrNotFound
		}
		return input, err
	}
	if err := json.Unmarshal([]byte(raw), &input); err != nil {
		return input, err
	}
	return input, nil
}

// PreallocationImages returns the choices available for the frozen target.
func (s *Platform) PreallocationImages(ctx context.Context, serverID domain.ServerID) (ReinstallImages, error) {
	input, err := s.Preallocation(ctx, serverID)
	if err != nil {
		return ReinstallImages{}, err
	}
	storageID := string(input.StoragePool)
	if input.StorageLocation != "" {
		storageID = string(input.StorageLocation)
	}
	items, err := s.installationImages(ctx, input.HostID, input.ServerKind, input.PlanRevisionID, storageID, true)
	if err != nil {
		return ReinstallImages{}, err
	}
	host, err := s.GetHost(ctx, input.HostID)
	if err != nil {
		return ReinstallImages{}, err
	}
	return ReinstallImages{Items: items, DefaultTimezone: host.GuestTimezone}, nil
}

// InstallPreallocation gives the first-install operation the existing reservation.
func (s *Platform) InstallPreallocation(ctx context.Context, serverID domain.ServerID, ownerID domain.UserID, selected domain.InstallServerIntent, input ProvisioningIntentCreate) (ProvisioningIntentResult, error) {
	var result ProvisioningIntentResult
	err := s.Write(ctx, func(tx *PlatformTx) error {
		var raw string
		var operationID sql.NullString
		var reservationID domain.OperationID
		var owner domain.UserID
		var lifecycle domain.ServerLifecycle
		var administrative domain.AdministrativeState
		var suspended bool
		err := tx.rw.QueryRowContext(ctx, `SELECT pending.selection_json, pending.operation_id, pending.reservation_operation_id,
			assignment.owner_id, server.lifecycle, server.administrative_state, server.suspended
			FROM server_preallocations pending JOIN servers server ON server.id = pending.server_id
			JOIN server_assignments assignment ON assignment.server_id = server.id AND assignment.effective_from <= ? AND (assignment.effective_until IS NULL OR assignment.effective_until > ?)
			WHERE server.id = ? FOR UPDATE OF pending, server`, databaseTime(tx.now), databaseTime(tx.now), serverID).
			Scan(&raw, &operationID, &reservationID, &owner, &lifecycle, &administrative, &suspended)
		if err != nil {
			if errorsIsNoRows(err) {
				return ErrNotFound
			}
			return err
		}
		if owner != ownerID || ownerID == "" {
			return fmt.Errorf("%w: current Owner is required", ErrConflict)
		}
		if !operationID.Valid && (lifecycle != domain.ServerLifecycleProvisioning || administrative != domain.AdministrativeStateEnabled || suspended) {
			return fmt.Errorf("%w: Server cannot accept installation", ErrConflict)
		}
		if selected.ImageID == "" {
			return fmt.Errorf("%w: installation image is required", ErrInvalid)
		}
		if err := json.Unmarshal([]byte(raw), &input.Intent); err != nil {
			return err
		}
		input.Intent.OwnerID, input.Intent.ImageID, input.Intent.Timezone, input.Intent.SSHKeyIDs = owner, selected.ImageID, selected.Timezone, selected.SSHKeyIDs
		input.existingServerID = serverID
		input.reservationOperationID = reservationID
		input.requireReplay = operationID.Valid
		result, err = tx.createProvisioningIntent(ctx, input)
		if err != nil {
			return err
		}
		if operationID.Valid && (!result.Reused || string(result.Operation.ID) != operationID.String) {
			return fmt.Errorf("%w: installation has already been submitted", ErrConflict)
		}
		return nil
	})
	return result, err
}

func (tx *PlatformTx) beginPreallocationInstall(ctx context.Context, operationID, reservationID domain.OperationID,
	serverID domain.ServerID, intent domain.ProvisionServerIntent, spec domain.ProvisioningProfileSpec) error {
	result, err := tx.rw.ExecContext(ctx, `UPDATE server_preallocations SET operation_id = ?
		WHERE server_id = ? AND reservation_operation_id = ? AND operation_id IS NULL
		  AND storage_pool_id IS NOT DISTINCT FROM ? AND storage_location_id IS NOT DISTINCT FROM ? AND storage_bytes = ?`,
		operationID, serverID, reservationID, nullStoragePoolID(spec.StoragePool), nullStorageLocationID(spec.StorageLocation),
		dbBytes(provisionStorageBytes(spec)))
	if err != nil {
		return dbError(err)
	}
	if err := requireChanged(result); err != nil {
		return fmt.Errorf("%w: installation storage does not match the pending reservation", ErrConflict)
	}
	if err := tx.transferPreallocationResources(ctx, reservationID, operationID); err != nil {
		return err
	}
	// The install pins the current bridge mapping while retaining the reserved NIC and addresses.
	for index, attachment := range spec.Networks {
		placement, err := resolveNetworkPlacement(ctx, tx.rw, attachment.NetworkID, intent.HostID, intent.ServerKind == domain.ServerKindNativeQEMU)
		if err != nil {
			return err
		}
		result, err := tx.rw.ExecContext(ctx, `UPDATE nic_placements placement
			SET bridge_name = ?, vlan_id = ?, capability_revision = ?
			FROM server_nics nic WHERE nic.id = placement.nic_id AND nic.device_index = ?
			  AND placement.operation_id = ? AND placement.state = 'reserved'`, placement.Bridge,
			nullableUint16(placement.VLANID), placement.Revision, index, operationID)
		if err != nil {
			return dbError(err)
		}
		if err := requireChanged(result); err != nil {
			return err
		}
	}
	return nil
}

func (tx *PlatformTx) transferPreallocationResources(ctx context.Context, from, to domain.OperationID) error {
	for _, update := range []struct {
		query    string
		required bool
	}{
		{`UPDATE resource_reservations SET operation_id = ? WHERE operation_id = ? AND state = 'reserved'`, true},
		{`UPDATE server_nics SET reservation_operation_id = ? WHERE reservation_operation_id = ? AND lifecycle = 'reserved'`, true},
		{`UPDATE nic_placements SET operation_id = ? WHERE operation_id = ? AND state = 'reserved'`, true},
		{`UPDATE ip_assignments SET reservation_operation_id = ? WHERE reservation_operation_id = ? AND lifecycle = 'reserved'`, false},
		{`UPDATE ipv4_block_allocations SET reservation_operation_id = ? WHERE reservation_operation_id = ? AND lifecycle = 'reserved'`, false},
		{`UPDATE prefix_delegations SET reservation_operation_id = ? WHERE reservation_operation_id = ? AND lifecycle = 'reserved'`, false},
	} {
		result, err := tx.rw.ExecContext(ctx, update.query, to, from)
		if err != nil {
			return dbError(err)
		}
		if update.required {
			if err := requireChanged(result); err != nil {
				return fmt.Errorf("%w: pending instance reservation is missing", ErrConflict)
			}
		}
	}
	return nil
}

// ChangePreallocationPlan resizes the existing reservation and keeps its server, NICs and addresses.
func (tx *PlatformTx) ChangePreallocationPlan(ctx context.Context, id domain.ServerID, revisionID domain.PlanRevisionID) (time.Time, error) {
	var raw string
	var reservation domain.OperationID
	var previousSize databaseBytes
	err := tx.rw.QueryRowContext(ctx, `SELECT p.selection_json,p.reservation_operation_id,p.storage_bytes
		FROM server_preallocations p JOIN servers s ON s.id=p.server_id
		WHERE p.server_id=? AND p.operation_id IS NULL AND s.lifecycle='provisioning'
		AND s.administrative_state='enabled' AND NOT s.suspended FOR UPDATE OF p,s`, id).Scan(&raw, &reservation, &previousSize)
	if errorsIsNoRows(err) {
		return time.Time{}, ErrConflict
	}
	if err != nil {
		return time.Time{}, err
	}
	var intent domain.ProvisionServerIntent
	if err := json.Unmarshal([]byte(raw), &intent); err != nil {
		return time.Time{}, err
	}
	old, err := getPlanRevision(ctx, tx.rw, intent.PlanRevisionID)
	if err != nil {
		return time.Time{}, err
	}
	next, err := tx.planRevisionAvailable(ctx, revisionID)
	if err != nil {
		return time.Time{}, err
	}
	if !slices.Equal(old.Spec.Networks, next.Spec.Networks) {
		return time.Time{}, fmt.Errorf("%w: target plan changes reserved IP assignments", ErrConflict)
	}
	host, err := tx.GetHost(ctx, intent.HostID)
	if err != nil {
		return time.Time{}, err
	}
	if err := tx.requireHostProvisionReady(ctx, host.ID, tx.now.Add(-2*time.Minute)); err != nil {
		return time.Time{}, err
	}
	intent.PlanRevisionID = revisionID
	spec, err := tx.preallocationDelivery(ctx, host, intent, next.Spec)
	if err != nil {
		return time.Time{}, err
	}
	res := spec.Resources()
	fits, err := tx.hostFitsResourcesExcept(ctx, host.ID, res, id)
	if err != nil {
		return time.Time{}, err
	}
	if !fits {
		return time.Time{}, fmt.Errorf("%w: insufficient host capacity", ErrConflict)
	}
	size, err := readDBBytes(previousSize)
	if err != nil {
		return time.Time{}, err
	}
	storageBytes := provisionStorageBytes(spec)
	if storageBytes > size {
		if err := tx.requireStorageCapacity(ctx, spec.StorageRef(), storageBytes-size); err != nil {
			return time.Time{}, err
		}
	}
	selection, err := json.Marshal(intent)
	if err != nil {
		return time.Time{}, err
	}
	result, err := tx.rw.ExecContext(ctx, `UPDATE resource_reservations SET vcpus=?, memory_bytes=?, storage_bytes=?, updated_at=?
		WHERE operation_id=? AND server_id=? AND state='reserved'`, res.VCPUs, dbBytes(res.MemoryBytes), dbBytes(res.StorageBytes), tx.now, reservation, id)
	if err != nil {
		return time.Time{}, dbError(err)
	}
	if err := requireChanged(result); err != nil {
		return time.Time{}, err
	}
	rate, err := json.Marshal(next.Spec.QoS.NIC)
	if err != nil {
		return time.Time{}, err
	}
	if _, err = tx.rw.ExecContext(ctx, `UPDATE server_nics SET rate_policy_json=? WHERE server_id=? AND lifecycle='reserved'`, string(rate), id); err != nil {
		return time.Time{}, dbError(err)
	}
	_, err = tx.rw.ExecContext(ctx, `UPDATE server_preallocations SET plan_revision_id=?, selection_json=?, storage_bytes=? WHERE server_id=?`,
		revisionID, string(selection), dbBytes(storageBytes), id)
	return tx.now, dbError(err)
}

// SuspendPreallocation controls whether the Owner may start the first installation.
func (tx *PlatformTx) SuspendPreallocation(ctx context.Context, id domain.ServerID, suspended bool) error {
	result, err := tx.rw.ExecContext(ctx, `UPDATE servers SET suspended = ?, updated_at = ? WHERE id = ?
		AND lifecycle = 'provisioning' AND administrative_state = 'enabled' AND suspended <> ?
		AND EXISTS (SELECT 1 FROM server_preallocations WHERE server_id = ? AND operation_id IS NULL)`, suspended, tx.now, id, suspended, id)
	if err != nil {
		return dbError(err)
	}
	return requireChanged(result)
}

// FinishReservationTermination releases an unbuilt service after the cancellation window.
func (s *Platform) FinishReservationTermination(ctx context.Context, op domain.Operation) (domain.Operation, error) {
	id, err := singleServerResource(op.Resources)
	if err != nil {
		return op, err
	}
	err = s.Write(ctx, func(tx *PlatformTx) error {
		if _, err := tx.StartOperation(ctx, op.ID, "release_reservation"); err != nil {
			return err
		}
		if _, err := tx.cancelPreallocation(ctx, id, op.ID); err != nil {
			return err
		}
		var err error
		op, err = tx.FinishOperation(ctx, op.ID, domain.OperationStateRunning, OperationFinish{State: domain.OperationStateSucceeded, Phase: "reservation_released"})
		return err
	})
	return op, err
}

// CancelPreallocation releases the reservation and tombstones the uninstalled Server.
func (tx *PlatformTx) CancelPreallocation(ctx context.Context, serverID domain.ServerID) (domain.Server, error) {
	return tx.cancelPreallocation(ctx, serverID, "")
}

func (tx *PlatformTx) cancelPreallocation(ctx context.Context, serverID domain.ServerID, termination domain.OperationID) (domain.Server, error) {
	var reservationID domain.OperationID
	if err := tx.rw.QueryRowContext(ctx, `DELETE FROM server_preallocations p USING servers s
		WHERE p.server_id = ? AND p.operation_id IS NULL AND s.id = p.server_id
		  AND (s.administrative_state = 'enabled' OR ?)
		  AND NOT EXISTS (
			SELECT 1 FROM operation_locks WHERE resource_kind='server' AND resource_id=p.server_id AND operation_id<>?
		  ) RETURNING p.reservation_operation_id`, serverID, termination != "", termination).Scan(&reservationID); err != nil {
		if errorsIsNoRows(err) {
			return domain.Server{}, fmt.Errorf("%w: Server preallocation cannot be cancelled", ErrConflict)
		}
		return domain.Server{}, dbError(err)
	}
	if err := tx.releaseProvisioningResources(ctx, reservationID); err != nil {
		return domain.Server{}, err
	}
	server, err := tx.ConfirmServerDeleted(ctx, serverID, "installation_cancelled")
	if err != nil {
		return domain.Server{}, err
	}
	return server, tx.closeServerAssignments(ctx, serverID)
}
