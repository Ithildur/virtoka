package store

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/Ithildur/virtoka/internal/domain"
)

// ProvisioningServerCreate establishes platform identity and Owner before backend work.
type ProvisioningServerCreate struct {
	Name                   string
	Kind                   domain.ServerKind
	AvailabilityZoneID     domain.AvailabilityZoneID
	OwnerID                domain.UserID
	ActorID                string
	CreatedAt              time.Time
	CreatedAtSource        domain.ServerCreatedAtSource
	allowGeneratedHostname bool
}

// CreateProvisioningServer creates identity and initial Owner in one transaction.
func (tx *PlatformTx) CreateProvisioningServer(ctx context.Context, input ProvisioningServerCreate) (domain.Server, domain.ServerAssignment, error) {
	if input.allowGeneratedHostname {
		if input.Name != "" && !validProvisioningHostname(input.Name) {
			return domain.Server{}, domain.ServerAssignment{}, fmt.Errorf("%w: Server name must be a valid hostname", ErrInvalid)
		}
	} else if input.Name == "" || len(input.Name) > 63 {
		return domain.Server{}, domain.ServerAssignment{}, fmt.Errorf("%w: Server name is required", ErrInvalid)
	}
	if input.Kind.ProviderKind() == "" {
		return domain.Server{}, domain.ServerAssignment{}, fmt.Errorf("%w: server kind is invalid", ErrInvalid)
	}
	if input.OwnerID == "" || input.ActorID == "" {
		return domain.Server{}, domain.ServerAssignment{}, fmt.Errorf("%w: Owner and actor are required", ErrInvalid)
	}
	if input.AvailabilityZoneID == "" {
		input.AvailabilityZoneID = domain.DefaultAvailabilityZoneID
	}
	if _, err := tx.GetAvailabilityZone(ctx, input.AvailabilityZoneID); err != nil {
		return domain.Server{}, domain.ServerAssignment{}, err
	}
	if input.CreatedAtSource == "" {
		input.CreatedAtSource = domain.ServerCreatedAtPlatform
	}
	if input.CreatedAt.IsZero() {
		if input.CreatedAtSource != domain.ServerCreatedAtPlatform {
			return domain.Server{}, domain.ServerAssignment{}, fmt.Errorf("%w: imported Server creation time is required", ErrInvalid)
		}
		input.CreatedAt = tx.now
	}
	input.CreatedAt = input.CreatedAt.UTC()
	if input.CreatedAt.After(tx.now.Add(time.Minute)) ||
		(input.CreatedAtSource != domain.ServerCreatedAtPlatform &&
			input.CreatedAtSource != domain.ServerCreatedAtAdministratorConfirmed &&
			input.CreatedAtSource != domain.ServerCreatedAtTrustedImport) {
		return domain.Server{}, domain.ServerAssignment{}, fmt.Errorf("%w: Server creation time source is invalid", ErrInvalid)
	}
	owner, err := tx.GetPlatformUser(ctx, input.OwnerID)
	if err != nil {
		return domain.Server{}, domain.ServerAssignment{}, err
	}
	if owner.Lifecycle != domain.UserLifecycleActive {
		return domain.Server{}, domain.ServerAssignment{}, fmt.Errorf("%w: Owner is not active", ErrConflict)
	}
	serverID, err := newID("server")
	if err != nil {
		return domain.Server{}, domain.ServerAssignment{}, err
	}
	if input.Name == "" {
		digest := sha256.Sum256([]byte(canonicalTime(tx.now) + serverID))
		input.Name = "host" + hex.EncodeToString(digest[:5])
	}
	assignmentID, err := newID("assignment")
	if err != nil {
		return domain.Server{}, domain.ServerAssignment{}, err
	}
	now := databaseTime(tx.now)
	var number int64
	if err := tx.rw.QueryRowContext(ctx, `INSERT INTO servers (
		id, availability_zone_id, name, kind, lifecycle, administrative_state,
		created_at_source, created_at, updated_at
	) VALUES (?, ?, ?, ?, 'provisioning', 'enabled', ?, ?, ?) RETURNING number`, serverID, input.AvailabilityZoneID, input.Name, input.Kind,
		input.CreatedAtSource, databaseTime(input.CreatedAt), now).Scan(&number); err != nil {
		return domain.Server{}, domain.ServerAssignment{}, dbError(err)
	}
	if _, err := tx.rw.ExecContext(ctx, `INSERT INTO server_assignments (
		id, server_id, owner_id, effective_from, actor_id
	) VALUES (?, ?, ?, ?, ?)`, assignmentID, serverID, input.OwnerID, now, input.ActorID); err != nil {
		return domain.Server{}, domain.ServerAssignment{}, dbError(err)
	}
	if _, err := tx.rw.ExecContext(ctx, `INSERT INTO usage_readiness (
		server_id, state, reason_code, generation, requested_at, evaluated_at
	) VALUES (?, 'blocked', 'activation_pending', 1, ?, ?)`, serverID, now, now); err != nil {
		return domain.Server{}, domain.ServerAssignment{}, dbError(err)
	}
	return domain.Server{
		ID: domain.ServerID(serverID), Number: number, AvailabilityZoneID: input.AvailabilityZoneID, Name: input.Name, Kind: input.Kind,
		Lifecycle:           domain.ServerLifecycleProvisioning,
		AdministrativeState: domain.AdministrativeStateEnabled,
		CreatedAtSource:     input.CreatedAtSource,
		CreatedAt:           input.CreatedAt, UpdatedAt: tx.now,
	}, domain.ServerAssignment{
		ID: assignmentID, ServerID: domain.ServerID(serverID), OwnerID: input.OwnerID,
		Interval: domain.EffectiveInterval{From: tx.now}, ActorID: input.ActorID,
	}, nil
}

func validProvisioningHostname(name string) bool {
	if domain.ValidateServerName(name) != nil {
		return false
	}
	for label := range strings.SplitSeq(name, ".") {
		if label == "" || label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
	}
	return true
}

// GetServer reads one Provider-neutral Server.
func (s *Platform) GetServer(ctx context.Context, id domain.ServerID) (domain.Server, error) {
	return getPlatformServer(ctx, s.db, id)
}

// GetServer reads one Server in a transaction.
func (tx *PlatformTx) GetServer(ctx context.Context, id domain.ServerID) (domain.Server, error) {
	return getPlatformServer(ctx, tx.rw, id)
}

const serverSelect = `SELECT
	id, number, availability_zone_id, name, kind, lifecycle, administrative_state, suspended, destructive_lock, created_at_source,
	created_at, updated_at, deleted_at, tombstone_reason
	FROM servers WHERE id = ?`

func getPlatformServer(ctx context.Context, queryer sqlQueryer, id domain.ServerID) (domain.Server, error) {
	return scanServer(queryer.QueryRowContext(ctx, serverSelect, id))
}

func scanServer(row scanner) (domain.Server, error) {
	var server domain.Server
	var createdAt, updatedAt time.Time
	var deletedAt sql.NullTime
	if err := row.Scan(
		&server.ID, &server.Number, &server.AvailabilityZoneID, &server.Name, &server.Kind, &server.Lifecycle, &server.AdministrativeState,
		&server.Suspended, &server.DestructiveLock, &server.CreatedAtSource,
		&createdAt, &updatedAt, &deletedAt, &server.TombstoneReason,
	); err != nil {
		if errorsIsNoRows(err) {
			return domain.Server{}, ErrNotFound
		}
		return domain.Server{}, fmt.Errorf("read server: %w", err)
	}
	var err error
	server.CreatedAt, err = readTime(createdAt)
	if err != nil {
		return domain.Server{}, err
	}
	server.UpdatedAt, err = readTime(updatedAt)
	if err != nil {
		return domain.Server{}, err
	}
	server.DeletedAt, err = timePtr(deletedAt)
	return server, err
}

// SetServerDestructiveLock changes the local protection bit only while the
// Owner and entitlement revision used for authorization remain current.
func (tx *PlatformTx) SetServerDestructiveLock(ctx context.Context, id domain.ServerID, enabled bool,
	expectedOwner domain.UserID, expectedPlan domain.PlanRevisionID) (domain.Server, error) {
	if id == "" || expectedOwner == "" || expectedPlan == "" {
		return domain.Server{}, fmt.Errorf("%w: Server authorization revision is required", ErrInvalid)
	}
	now := databaseTime(tx.now)
	result, err := tx.rw.ExecContext(ctx, `UPDATE servers SET destructive_lock = ?, updated_at = ?
		WHERE id = ? AND lifecycle = 'active'
		  AND EXISTS (SELECT 1 FROM server_assignments assignment
		    WHERE assignment.server_id = servers.id AND assignment.owner_id = ?
		      AND assignment.effective_from <= ?
		      AND (assignment.effective_until IS NULL OR assignment.effective_until > ?))
		  AND EXISTS (SELECT 1 FROM server_entitlements entitlement
		    WHERE entitlement.server_id = servers.id AND entitlement.plan_revision_id = ?
		      AND entitlement.effective_from <= ?
		      AND (entitlement.effective_until IS NULL OR entitlement.effective_until > ?))`,
		enabled, now, id, expectedOwner, now, now, expectedPlan, now, now)
	if err != nil {
		return domain.Server{}, dbError(err)
	}
	if err := requireChanged(result); err != nil {
		return domain.Server{}, fmt.Errorf("%w: Server authorization changed", ErrConflict)
	}
	return tx.GetServer(ctx, id)
}

// ActivateServer exposes a provisioned Server only after Binding, Owner, and
// entitlement facts all exist at the activation instant.
func (tx *PlatformTx) ActivateServer(ctx context.Context, id domain.ServerID) (domain.Server, error) {
	now := databaseTime(tx.now)
	result, err := tx.rw.ExecContext(ctx, `UPDATE servers SET lifecycle = 'active', updated_at = ?
		WHERE id = ? AND lifecycle IN ('provisioning', 'error')
		  AND EXISTS (SELECT 1 FROM server_bindings WHERE server_id = servers.id AND unbound_at IS NULL)
		  AND EXISTS (SELECT 1 FROM server_assignments WHERE server_id = servers.id
		    AND effective_from <= ? AND (effective_until IS NULL OR effective_until > ?))
		  AND EXISTS (SELECT 1 FROM usage_readiness readiness WHERE readiness.server_id = servers.id
		    AND readiness.pending_plan_revision_id IS NOT NULL)`,
		now, id, now, now)
	if err != nil {
		return domain.Server{}, dbError(err)
	}
	if err := requireChanged(result); err != nil {
		return domain.Server{}, fmt.Errorf("%w: Server activation prerequisites are incomplete", ErrConflict)
	}
	return tx.GetServer(ctx, id)
}

// MarkServerError preserves every ownership and reservation fact after a
// provision, reconcile, or destroy failure.
func (tx *PlatformTx) MarkServerError(ctx context.Context, id domain.ServerID) (domain.Server, error) {
	result, err := tx.rw.ExecContext(ctx, `UPDATE servers SET lifecycle = 'error', updated_at = ?
		WHERE id = ? AND lifecycle IN ('provisioning', 'active', 'destroying')`, databaseTime(tx.now), id)
	if err != nil {
		return domain.Server{}, dbError(err)
	}
	if err := requireChanged(result); err != nil {
		return domain.Server{}, fmt.Errorf("%w: Server cannot enter error state", ErrConflict)
	}
	return tx.GetServer(ctx, id)
}

// BeginServerDestroy blocks new ordinary writes while retaining current
// Binding, Owner, entitlement, IP, and Volume facts for the destroy Operation.
func (tx *PlatformTx) BeginServerDestroy(ctx context.Context, id domain.ServerID) (domain.Server, error) {
	result, err := tx.rw.ExecContext(ctx, `UPDATE servers SET lifecycle = 'destroying', updated_at = ?
		WHERE id = ? AND lifecycle IN ('active', 'error')`, databaseTime(tx.now), id)
	if err != nil {
		return domain.Server{}, dbError(err)
	}
	if err := requireChanged(result); err != nil {
		return domain.Server{}, fmt.Errorf("%w: Server cannot begin destroy", ErrConflict)
	}
	return tx.GetServer(ctx, id)
}

// AbortServerDestroy restores an active lifecycle only when a queued destroy
// was cancelled or rejected before Node recorded any Provider side effect.
func (tx *PlatformTx) AbortServerDestroy(ctx context.Context, id domain.ServerID) (domain.Server, error) {
	result, err := tx.rw.ExecContext(ctx, `UPDATE servers SET lifecycle = 'active', updated_at = ?
		WHERE id = ? AND lifecycle = 'destroying'`, databaseTime(tx.now), id)
	if err != nil {
		return domain.Server{}, dbError(err)
	}
	if err := requireChanged(result); err != nil {
		return domain.Server{}, fmt.Errorf("%w: Server destroy is not abortable", ErrConflict)
	}
	return tx.GetServer(ctx, id)
}

// ConfirmServerDeleted creates the tombstone only after Provider-confirmed
// cleanup has already closed the Binding and released every owned resource.
func (tx *PlatformTx) ConfirmServerDeleted(ctx context.Context, id domain.ServerID, reason string) (domain.Server, error) {
	if reason == "" {
		return domain.Server{}, fmt.Errorf("%w: tombstone reason is required", ErrInvalid)
	}
	result, err := tx.rw.ExecContext(ctx, `UPDATE servers SET
		lifecycle = 'deleted', deleted_at = ?, tombstone_reason = ?, updated_at = ?
		WHERE id = ? AND lifecycle IN ('provisioning', 'destroying', 'error')
		  AND NOT EXISTS (SELECT 1 FROM server_bindings WHERE server_id = servers.id AND unbound_at IS NULL)
		  AND NOT EXISTS (SELECT 1 FROM server_nics WHERE server_id = servers.id AND lifecycle <> 'released')
		  AND NOT EXISTS (SELECT 1 FROM volumes WHERE server_id = servers.id AND lifecycle NOT IN ('released', 'deleted'))`,
		databaseTime(tx.now), reason, databaseTime(tx.now), id)
	if err != nil {
		return domain.Server{}, dbError(err)
	}
	if err := requireChanged(result); err != nil {
		return domain.Server{}, fmt.Errorf("%w: Server still owns a backend or reserved resource", ErrConflict)
	}
	return tx.GetServer(ctx, id)
}

func (tx *PlatformTx) closeServerAssignments(ctx context.Context, serverID domain.ServerID) error {
	now := databaseTime(tx.now)
	_, err := tx.rw.ExecContext(ctx, `UPDATE server_assignments
		SET effective_until = GREATEST(effective_from, ?),
		    cancelled_at = CASE WHEN effective_from >= ? THEN ?::timestamptz END
		WHERE server_id = ? AND cancelled_at IS NULL
		  AND (effective_until IS NULL OR effective_until > ?)`, now, now, now, serverID, now)
	return dbError(err)
}

// SetServerAdministrativeState changes platform authorization without faking power state.
func (tx *PlatformTx) SetServerAdministrativeState(ctx context.Context, id domain.ServerID, state domain.AdministrativeState) (domain.Server, error) {
	if state != domain.AdministrativeStateEnabled && state != domain.AdministrativeStateHeld {
		return domain.Server{}, fmt.Errorf("%w: administrative state is invalid", ErrInvalid)
	}
	result, err := tx.rw.ExecContext(ctx, `UPDATE servers SET administrative_state = ?, updated_at = ?
		WHERE id = ? AND lifecycle <> 'deleted'`, state, databaseTime(tx.now), id)
	if err != nil {
		return domain.Server{}, dbError(err)
	}
	if err := requireChanged(result); err != nil {
		return domain.Server{}, err
	}
	return tx.GetServer(ctx, id)
}

// TransferServerOwner immediately transfers an idle Server and its current usage period.
func (tx *PlatformTx) TransferServerOwner(ctx context.Context, serverID domain.ServerID, ownerID domain.UserID, actorID string, reason string) (domain.ServerAssignment, error) {
	if actorID == "" || reason == "" {
		return domain.ServerAssignment{}, fmt.Errorf("%w: Owner change actor and reason are required", ErrInvalid)
	}
	if err := tx.requireServerScheduleChange(ctx, serverID); err != nil {
		return domain.ServerAssignment{}, err
	}
	var busy bool
	if err := tx.rw.QueryRowContext(ctx, `SELECT EXISTS (
		SELECT 1 FROM operation_resources resource JOIN operations operation ON operation.id = resource.operation_id
		WHERE resource.resource_kind = 'server' AND resource.resource_id = ?
		AND operation.state NOT IN ('succeeded', 'failed', 'cancelled'))`, serverID).Scan(&busy); err != nil {
		return domain.ServerAssignment{}, err
	}
	if busy {
		return domain.ServerAssignment{}, fmt.Errorf("%w: Server has an unfinished operation", ErrConflict)
	}
	owner, err := tx.GetPlatformUser(ctx, ownerID)
	if err != nil {
		return domain.ServerAssignment{}, err
	}
	if owner.Lifecycle != domain.UserLifecycleActive {
		return domain.ServerAssignment{}, fmt.Errorf("%w: new Owner is not active", ErrConflict)
	}
	boundaryText := databaseTime(tx.now)
	result, err := tx.rw.ExecContext(ctx, `UPDATE server_assignments SET effective_until = ?
		WHERE server_id = ? AND effective_until IS NULL AND effective_from < ? AND owner_id <> ?`, boundaryText, serverID, boundaryText, ownerID)
	if err != nil {
		return domain.ServerAssignment{}, dbError(err)
	}
	if err := requireChanged(result); err != nil {
		return domain.ServerAssignment{}, fmt.Errorf("%w: current Owner assignment is unavailable", ErrConflict)
	}
	id, err := newID("assignment")
	if err != nil {
		return domain.ServerAssignment{}, err
	}
	if _, err := tx.rw.ExecContext(ctx, `INSERT INTO server_assignments (
		id, server_id, owner_id, effective_from, reason, actor_id
		) VALUES (?, ?, ?, ?, ?, ?)`, id, serverID, ownerID, boundaryText, reason, actorID); err != nil {
		return domain.ServerAssignment{}, dbError(err)
	}
	if _, err := tx.rw.ExecContext(ctx, `UPDATE usage_cycles SET owner_id = ?
		WHERE server_id = ? AND started_at <= ? AND ends_at > ? AND state <> 'finalized'`,
		ownerID, serverID, boundaryText, boundaryText); err != nil {
		return domain.ServerAssignment{}, dbError(err)
	}
	binding, err := tx.CurrentBinding(ctx, serverID)
	if err != nil && !errors.Is(err, ErrNotFound) {
		return domain.ServerAssignment{}, err
	}
	if err == nil {
		if err := tx.supersedeServerCredentials(ctx, serverID, binding.Generation, ""); err != nil {
			return domain.ServerAssignment{}, err
		}
	}
	return domain.ServerAssignment{
		ID: id, ServerID: serverID, OwnerID: ownerID,
		Interval: domain.EffectiveInterval{From: tx.now}, Reason: reason, ActorID: actorID,
	}, nil
}

func (tx *PlatformTx) insertInitialEntitlement(ctx context.Context, serverID domain.ServerID, revisionID domain.PlanRevisionID, activatedAt time.Time, actorID string) (domain.ServerEntitlement, error) {
	if serverID == "" || revisionID == "" || activatedAt.IsZero() || actorID == "" {
		return domain.ServerEntitlement{}, fmt.Errorf("%w: initial entitlement fields are required", ErrInvalid)
	}
	id, err := newID("entitlement")
	if err != nil {
		return domain.ServerEntitlement{}, err
	}
	activation := databaseTime(activatedAt)
	if _, err := tx.rw.ExecContext(ctx, `INSERT INTO server_entitlements (
		id, server_id, plan_revision_id, cycle_anchor_utc, effective_from, actor_id
	) VALUES (?, ?, ?, ?, ?, ?)`, id, serverID, revisionID, activation, activation, actorID); err != nil {
		return domain.ServerEntitlement{}, dbError(err)
	}
	return domain.ServerEntitlement{
		ID: id, ServerID: serverID, PlanRevisionID: revisionID,
		CycleAnchorUTC: activatedAt.UTC(), Interval: domain.EffectiveInterval{From: activatedAt.UTC()}, ActorID: actorID,
	}, nil
}

// ChangeEntitlement applies the new allowance to the open cycle without clearing consumed bytes.
func (tx *PlatformTx) ChangeEntitlement(ctx context.Context, serverID domain.ServerID, revisionID domain.PlanRevisionID, actorID string, reason string) (domain.ServerEntitlement, error) {
	if actorID == "" || reason == "" {
		return domain.ServerEntitlement{}, fmt.Errorf("%w: Plan change actor and reason are required", ErrInvalid)
	}
	if err := tx.requireServerScheduleChange(ctx, serverID); err != nil {
		return domain.ServerEntitlement{}, err
	}
	revision, err := tx.planRevisionAvailable(ctx, revisionID)
	if err != nil {
		return domain.ServerEntitlement{}, err
	}
	server, err := tx.GetServer(ctx, serverID)
	if err != nil {
		return domain.ServerEntitlement{}, err
	}
	if err := requirePlanZone(revision.Spec, server.AvailabilityZoneID); err != nil {
		return domain.ServerEntitlement{}, err
	}
	var observedJSON string
	if err := tx.rw.QueryRowContext(ctx, `SELECT observed_json FROM observed_servers
		WHERE server_id = ? AND stale = FALSE`, serverID).Scan(&observedJSON); err != nil {
		if errorsIsNoRows(err) {
			return domain.ServerEntitlement{}, fmt.Errorf("%w: fresh Server resources are required for a Plan change", ErrConflict)
		}
		return domain.ServerEntitlement{}, err
	}
	resources, err := currentServerResources(ctx, tx.rw, serverID, observedJSON)
	if err != nil {
		return domain.ServerEntitlement{}, err
	}
	if resources.StorageBytes > revision.Spec.Resources.StorageBytes || resources.NICs > revision.Spec.Resources.NICs {
		return domain.ServerEntitlement{}, fmt.Errorf("%w: target Plan does not contain current disks and NICs", ErrConflict)
	}
	qos, err := readServerQoS(ctx, tx.rw, serverID)
	if err != nil {
		return domain.ServerEntitlement{}, err
	}
	if !qos.Within(revision.Spec.QoS) {
		return domain.ServerEntitlement{}, fmt.Errorf("%w: target Plan does not contain current Server QoS", ErrConflict)
	}
	compatible, err := serverWithinPlanNetwork(ctx, tx.rw, serverID, revision.Spec)
	if err != nil {
		return domain.ServerEntitlement{}, err
	}
	if !compatible {
		return domain.ServerEntitlement{}, fmt.Errorf("%w: target Plan does not match current Server IP resources", ErrConflict)
	}
	var locked bool
	if err := tx.rw.QueryRowContext(ctx, `SELECT EXISTS(
		SELECT 1 FROM operation_locks WHERE resource_kind = 'server' AND resource_id = ?
	)`, serverID).Scan(&locked); err != nil {
		return domain.ServerEntitlement{}, err
	}
	if locked {
		return domain.ServerEntitlement{}, fmt.Errorf("%w: Server has an active Operation", ErrConflict)
	}
	var cycleID string
	var nextCycle time.Time
	err = tx.rw.QueryRowContext(ctx, `SELECT id, scheduled_end_at FROM usage_cycles
		WHERE server_id = ? AND state = 'open' AND started_at <= ? AND ends_at > ? FOR UPDATE`,
		serverID, tx.now, tx.now).Scan(&cycleID, &nextCycle)
	if errorsIsNoRows(err) {
		cycle, err := tx.CreateUsageCycle(ctx, serverID, tx.now)
		if err != nil {
			return domain.ServerEntitlement{}, err
		}
		if !cycle.EndsAt.After(tx.now) {
			return domain.ServerEntitlement{}, fmt.Errorf("%w: current usage period is not open", ErrConflict)
		}
		cycleID, nextCycle = cycle.ID, cycle.ScheduledEndAt
	} else if err != nil {
		return domain.ServerEntitlement{}, err
	}
	boundary := tx.now
	result, err := tx.rw.ExecContext(ctx, `UPDATE server_entitlements SET effective_until = GREATEST(effective_from, ?),
		cancelled_at = CASE WHEN effective_from >= ? THEN ?::timestamptz END
		WHERE server_id = ? AND cancelled_at IS NULL AND (effective_until IS NULL OR effective_until > ?)`,
		boundary, boundary, boundary, serverID, boundary)
	if err != nil {
		return domain.ServerEntitlement{}, dbError(err)
	}
	if err := requireChanged(result); err != nil {
		return domain.ServerEntitlement{}, fmt.Errorf("%w: current Plan entitlement is unavailable", ErrConflict)
	}
	id, err := newID("entitlement")
	if err != nil {
		return domain.ServerEntitlement{}, err
	}
	if _, err := tx.rw.ExecContext(ctx, `INSERT INTO server_entitlements (
		id, server_id, plan_revision_id, cycle_anchor_utc, effective_from, reason, actor_id
	) VALUES (?, ?, ?, ?, ?, ?, ?)`, id, serverID, revisionID, nextCycle, boundary, reason, actorID); err != nil {
		return domain.ServerEntitlement{}, dbError(err)
	}
	allowance := dbBytes(revision.Spec.Traffic.IncludedBytes)
	if _, err := tx.rw.ExecContext(ctx, `UPDATE usage_cycles SET included_bytes = ?,
		overage_bytes = CASE WHEN ?::bigint = 0 THEN 0 ELSE GREATEST(0, counted_bytes - ?) END
		WHERE id = ?`, allowance, allowance, allowance, cycleID); err != nil {
		return domain.ServerEntitlement{}, dbError(err)
	}
	return domain.ServerEntitlement{
		ID: id, ServerID: serverID, PlanRevisionID: revisionID,
		CycleAnchorUTC: nextCycle, Interval: domain.EffectiveInterval{From: boundary},
		Reason: reason, ActorID: actorID,
	}, nil
}

func (tx *PlatformTx) requireServerScheduleChange(ctx context.Context, serverID domain.ServerID) error {
	server, err := tx.GetServer(ctx, serverID)
	if err != nil {
		return err
	}
	if server.Lifecycle == domain.ServerLifecycleDestroying || server.Lifecycle == domain.ServerLifecycleDeleted {
		return fmt.Errorf("%w: Server is being deleted or already deleted", ErrConflict)
	}
	return nil
}

// BindingClaim proves a typed Operation observed the exact Provider backend
// before establishing a platform Binding.
type BindingClaim struct {
	OperationID domain.OperationID
	InventoryID string
	Binding     domain.ServerBinding
}

// BindServerFromInventory is the sole production path that claims a backend.
// Ordinary inventory refresh never calls it.
func (tx *PlatformTx) BindServerFromInventory(ctx context.Context, claim BindingClaim) (domain.ServerBinding, error) {
	binding := claim.Binding
	if claim.OperationID == "" || claim.InventoryID == "" {
		return domain.ServerBinding{}, fmt.Errorf("%w: Binding claim Operation and inventory are required", ErrInvalid)
	}
	var backendKind domain.ServerKind
	var backendRef string
	var markerServer string
	var markerGeneration uint64
	var markerIncarnation string
	var classification domain.BackendClassification
	var observedRaw time.Time
	if err := tx.rw.QueryRowContext(ctx, `SELECT
		backend_kind, backend_ref, marker_server_id, marker_generation,
		marker_incarnation_id, classification, observed_at
		FROM backend_inventory WHERE id = ? AND provider_id = ? AND host_id = ? AND template = FALSE`,
		claim.InventoryID, binding.ProviderID, binding.HostID).Scan(
		&backendKind, &backendRef, &markerServer, &markerGeneration,
		&markerIncarnation, &classification, &observedRaw,
	); err != nil {
		if errorsIsNoRows(err) {
			return domain.ServerBinding{}, fmt.Errorf("%w: backend inventory claim is unavailable", ErrConflict)
		}
		return domain.ServerBinding{}, err
	}
	observedAt, err := readTime(observedRaw)
	if err != nil {
		return domain.ServerBinding{}, err
	}
	markerMatches := markerServer == "" && markerGeneration == 0 && markerIncarnation == ""
	if binding.Native != nil {
		markerMatches = markerServer == string(binding.ServerID) && markerGeneration == binding.Generation &&
			markerIncarnation == binding.IncarnationID
	}
	if classification != domain.BackendUnclaimed || tx.now.Sub(observedAt) > 5*time.Minute || observedAt.After(tx.now.Add(time.Minute)) ||
		backendKind != bindingKind(binding) || backendRef != bindingBackendRef(binding) ||
		!markerMatches {
		return domain.ServerBinding{}, fmt.Errorf("%w: backend inventory fact changed", ErrConflict)
	}
	var operationType domain.OperationType
	var operationState domain.OperationState
	var lockedGeneration uint64
	if err := tx.rw.QueryRowContext(ctx, `SELECT operation.type, operation.state, lock.generation
		FROM operations operation
		JOIN operation_locks lock ON lock.operation_id = operation.id
		WHERE operation.id = ? AND lock.resource_kind = 'server' AND lock.resource_id = ?`,
		claim.OperationID, binding.ServerID).Scan(&operationType, &operationState, &lockedGeneration); err != nil {
		if errorsIsNoRows(err) {
			return domain.ServerBinding{}, fmt.Errorf("%w: Binding Operation does not own the Server lock", ErrConflict)
		}
		return domain.ServerBinding{}, err
	}
	if (operationType != domain.OperationTypeServerProvision && operationType != domain.OperationTypeServerImport &&
		operationType != domain.OperationTypeServerReinstall && operationType != domain.OperationTypeServerMigrate &&
		operationType != domain.OperationTypeServerRebind &&
		operationType != domain.OperationTypeBackupRestore) ||
		(operationState != domain.OperationStateQueued && operationState != domain.OperationStateRunning &&
			operationState != domain.OperationStateUncertain) ||
		lockedGeneration != binding.Generation {
		return domain.ServerBinding{}, fmt.Errorf("%w: Operation cannot establish this Binding generation", ErrConflict)
	}
	inserted, err := tx.insertServerBinding(ctx, binding)
	if err != nil {
		return domain.ServerBinding{}, err
	}
	if _, err := tx.rw.ExecContext(ctx, `UPDATE backend_inventory SET classification = 'bound'
		WHERE id = ? AND classification = 'unclaimed'`, claim.InventoryID); err != nil {
		return domain.ServerBinding{}, err
	}
	// Placement changes preserve Guest access; a new Binding does not replace
	// the password retained for the same Server and Owner.
	if operationType == domain.OperationTypeServerMigrate || operationType == domain.OperationTypeServerRebind {
		if _, err := tx.rw.ExecContext(ctx, `UPDATE guest_credentials SET binding_generation = ?
			WHERE server_id = ? AND binding_generation = ? AND state NOT IN ('expired', 'superseded')`,
			binding.Generation, binding.ServerID, binding.Generation-1); err != nil {
			return domain.ServerBinding{}, dbError(err)
		}
	}
	return inserted, nil
}

func (tx *PlatformTx) insertServerBinding(ctx context.Context, binding domain.ServerBinding) (domain.ServerBinding, error) {
	server, err := tx.GetServer(ctx, binding.ServerID)
	if err != nil {
		return domain.ServerBinding{}, err
	}
	if err := binding.ValidateFor(server.Kind); err != nil {
		return domain.ServerBinding{}, fmt.Errorf("%w: %v", ErrInvalid, err)
	}
	var backendKind domain.ServerKind = server.Kind
	var guestType any
	var vmid any
	var domainUUID any
	if binding.PVE != nil {
		guestType = binding.PVE.GuestType
		vmid = binding.PVE.VMID
	} else {
		domainUUID = binding.Native.DomainUUID
	}
	_, err = tx.rw.ExecContext(ctx, `INSERT INTO server_bindings (
		id, server_id, provider_id, host_id, generation, incarnation_id,
		backend_kind, pve_guest_type, pve_vmid, native_domain_uuid, bound_at, unbound_at
	) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		binding.ID, binding.ServerID, binding.ProviderID, binding.HostID, binding.Generation,
		binding.IncarnationID, backendKind, guestType, vmid, domainUUID,
		databaseTime(binding.BoundAt), dbTimePtr(binding.UnboundAt))
	if err != nil {
		return domain.ServerBinding{}, dbError(err)
	}
	if _, err := tx.rw.ExecContext(ctx, `UPDATE servers SET
		availability_zone_id = (SELECT availability_zone_id FROM hosts WHERE id = ?), updated_at = ?
		WHERE id = ?`, binding.HostID, databaseTime(tx.now), binding.ServerID); err != nil {
		return domain.ServerBinding{}, dbError(err)
	}
	if err := tx.refreshEmergencyBlocks(ctx, binding.HostID); err != nil {
		return domain.ServerBinding{}, err
	}
	return binding, nil
}

func bindingKind(binding domain.ServerBinding) domain.ServerKind {
	if binding.PVE != nil {
		if binding.PVE.GuestType == domain.PVEGuestTypeQEMU {
			return domain.ServerKindPVEQEMU
		}
		return domain.ServerKindPVELXC
	}
	return domain.ServerKindNativeQEMU
}

func bindingBackendRef(binding domain.ServerBinding) string {
	if binding.PVE != nil {
		return pveBackendRef(binding.PVE.GuestType, binding.PVE.VMID)
	}
	if binding.Native != nil {
		return binding.Native.DomainUUID
	}
	return ""
}

// CloseCurrentBinding preserves history only for the exact backend incarnation
// that a Provider result confirmed absent or moved.
func (tx *PlatformTx) CloseCurrentBinding(ctx context.Context, serverID domain.ServerID, generation uint64, incarnationID string, endedAt time.Time) error {
	if incarnationID == "" || endedAt.IsZero() {
		return fmt.Errorf("%w: Binding incarnation and end time are required", ErrInvalid)
	}
	var hostID domain.HostID
	err := tx.rw.QueryRowContext(ctx, `UPDATE server_bindings SET unbound_at = ?
		WHERE server_id = ? AND generation = ? AND incarnation_id = ?
		  AND unbound_at IS NULL AND bound_at <= ?
		RETURNING host_id`,
		databaseTime(endedAt), serverID, generation, incarnationID, databaseTime(endedAt)).Scan(&hostID)
	if errorsIsNoRows(err) {
		return fmt.Errorf("%w: current Binding generation changed", ErrConflict)
	}
	if err != nil {
		return dbError(err)
	}
	if err := tx.refreshEmergencyBlocks(ctx, hostID); err != nil {
		return err
	}
	// The intent owns only the open Binding. Preserve binding_id on release so
	// historical operations still identify the exact generation they created.
	if _, err := tx.rw.ExecContext(ctx, `UPDATE binding_intents SET state = 'released',
		updated_at = ?, released_at = ? WHERE state = 'bound' AND binding_id IN (
			SELECT id FROM server_bindings WHERE server_id = ? AND generation = ?
			  AND incarnation_id = ?
		)`, databaseTime(endedAt), databaseTime(endedAt), serverID, generation,
		incarnationID); err != nil {
		return dbError(err)
	}
	return nil
}

func bindingGeneration(ctx context.Context, queryer sqlQueryer,
	serverID domain.ServerID, generation uint64) (domain.ServerBinding, error) {
	binding, err := scanBinding(queryer.QueryRowContext(ctx, `SELECT
		id, server_id, provider_id, host_id, generation, incarnation_id,
		backend_kind, pve_guest_type, pve_vmid, native_domain_uuid, bound_at, unbound_at
		FROM server_bindings WHERE server_id = ? AND generation = ?`, serverID, generation))
	if errorsIsNoRows(err) {
		return domain.ServerBinding{}, ErrNotFound
	}
	if err != nil {
		return domain.ServerBinding{}, fmt.Errorf("read Binding generation: %w", err)
	}
	return binding, nil
}

// CurrentBinding returns the sole open backend Binding.
func (s *Platform) CurrentBinding(ctx context.Context, serverID domain.ServerID) (domain.ServerBinding, error) {
	return currentBinding(ctx, s.db, serverID)
}

// CurrentBinding returns the sole open Binding inside a transaction.
func (tx *PlatformTx) CurrentBinding(ctx context.Context, serverID domain.ServerID) (domain.ServerBinding, error) {
	return currentBinding(ctx, tx.rw, serverID)
}

func currentBinding(ctx context.Context, queryer sqlQueryer, serverID domain.ServerID) (domain.ServerBinding, error) {
	binding, err := scanBinding(queryer.QueryRowContext(ctx, `SELECT
		id, server_id, provider_id, host_id, generation, incarnation_id,
		backend_kind, pve_guest_type, pve_vmid, native_domain_uuid, bound_at, unbound_at
		FROM server_bindings WHERE server_id = ? AND unbound_at IS NULL`, serverID))
	if errorsIsNoRows(err) {
		return domain.ServerBinding{}, ErrNotFound
	}
	if err != nil {
		return domain.ServerBinding{}, fmt.Errorf("read current Binding: %w", err)
	}
	return binding, nil
}

func scanBinding(scanner scanner) (domain.ServerBinding, error) {
	var binding domain.ServerBinding
	var backendKind domain.ServerKind
	var guestType sql.NullString
	var vmid sql.NullInt64
	var domainUUID sql.NullString
	var boundAt time.Time
	var unboundAt sql.NullTime
	if err := scanner.Scan(
		&binding.ID, &binding.ServerID, &binding.ProviderID, &binding.HostID,
		&binding.Generation, &binding.IncarnationID, &backendKind,
		&guestType, &vmid, &domainUUID, &boundAt, &unboundAt,
	); err != nil {
		return domain.ServerBinding{}, err
	}
	if guestType.Valid && vmid.Valid {
		binding.PVE = &domain.PVEBindingRef{GuestType: domain.PVEGuestType(guestType.String), VMID: uint32(vmid.Int64)}
	} else if domainUUID.Valid {
		binding.Native = &domain.NativeBindingRef{DomainUUID: domainUUID.String}
	} else {
		return domain.ServerBinding{}, fmt.Errorf("Binding has no backend reference")
	}
	var err error
	binding.BoundAt, err = readTime(boundAt)
	if err != nil {
		return domain.ServerBinding{}, err
	}
	binding.UnboundAt, err = timePtr(unboundAt)
	return binding, err
}

func (tx *PlatformTx) planRevisionAvailable(ctx context.Context, id domain.PlanRevisionID) (domain.PlanRevision, error) {
	var revision domain.PlanRevision
	var raw string
	var publishedAt time.Time
	if err := tx.rw.QueryRowContext(ctx, `SELECT
		revision.id, revision.plan_id, revision.revision_number, revision.spec_json, revision.published_at
		FROM plan_revisions revision
		JOIN plans plan ON plan.id = revision.plan_id AND plan.lifecycle = 'active'
		LEFT JOIN plan_revision_retirements retirement ON retirement.revision_id = revision.id
		WHERE revision.id = ? AND retirement.revision_id IS NULL`, id).Scan(
		&revision.ID, &revision.PlanID, &revision.Number, &raw, &publishedAt,
	); err != nil {
		if errorsIsNoRows(err) {
			return domain.PlanRevision{}, fmt.Errorf("%w: Plan revision is unavailable", ErrInvalid)
		}
		return domain.PlanRevision{}, err
	}
	if err := json.Unmarshal([]byte(raw), &revision.Spec); err != nil {
		return domain.PlanRevision{}, fmt.Errorf("decode Plan revision: %w", err)
	}
	var err error
	revision.PublishedAt, err = readTime(publishedAt)
	if err != nil {
		return domain.PlanRevision{}, err
	}
	return revision, nil
}
