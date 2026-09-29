package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/Ithildur/virtoka/internal/domain"
)

type usageReadinessRecord struct {
	domain.UsageReadiness
	PlanRevisionID domain.PlanRevisionID
	ActorID        string
}

// PrepareUsageActivation records the immutable Plan selected by a create or
// adopt Operation. Usage activation waits until every allowance-counted NIC
// has a Node-verified counter baseline.
func (tx *PlatformTx) PrepareUsageActivation(ctx context.Context, operationID domain.OperationID,
	serverID domain.ServerID, revisionID domain.PlanRevisionID, actorID string) error {
	if operationID == "" || serverID == "" || revisionID == "" || actorID == "" {
		return fmt.Errorf("%w: usage activation identity is invalid", ErrInvalid)
	}
	var pinned int
	if err := tx.rw.QueryRowContext(ctx, `SELECT COUNT(*) FROM operation_resources
		WHERE operation_id = ? AND resource_kind = 'plan_revision' AND resource_id = ?`,
		operationID, revisionID).Scan(&pinned); err != nil {
		return err
	}
	if pinned != 1 {
		return fmt.Errorf("%w: Operation did not pin this Plan revision", ErrConflict)
	}
	record, err := getUsageReadiness(ctx, tx.rw, serverID)
	if errors.Is(err, ErrNotFound) {
		_, err = tx.rw.ExecContext(ctx, `INSERT INTO usage_readiness (
			server_id, state, reason_code, generation, pending_plan_revision_id,
			activation_actor_id, requested_at, evaluated_at
		) VALUES (?, 'blocked', 'activation_pending', 1, ?, ?, ?, ?)`,
			serverID, revisionID, actorID, databaseTime(tx.now), databaseTime(tx.now))
		return dbError(err)
	}
	if err != nil {
		return err
	}
	if record.ActivatedAt != nil {
		return fmt.Errorf("%w: Server usage is already activated", ErrConflict)
	}
	if record.PlanRevisionID != "" &&
		(record.PlanRevisionID != revisionID || record.ActorID != actorID) {
		return fmt.Errorf("%w: pending usage activation differs", ErrConflict)
	}
	if record.PlanRevisionID == revisionID && record.ActorID == actorID {
		return nil
	}
	if _, err := tx.rw.ExecContext(ctx, `DELETE FROM usage_readiness_nics WHERE server_id = ?`, serverID); err != nil {
		return dbError(err)
	}
	_, err = tx.rw.ExecContext(ctx, `UPDATE usage_readiness SET
		state = 'blocked', reason_code = 'activation_pending', generation = generation + 1,
		pending_plan_revision_id = ?, activation_actor_id = ?, requested_at = ?, evaluated_at = ?
		WHERE server_id = ? AND activated_at IS NULL`, revisionID, actorID,
		databaseTime(tx.now), databaseTime(tx.now), serverID)
	return dbError(err)
}

// EvaluateUsageReadiness recomputes one Server from current Binding, NIC and
// MeterSource facts. It also performs the one-time commercial activation.
func (s *Platform) EvaluateUsageReadiness(ctx context.Context,
	serverID domain.ServerID) (domain.UsageReadiness, error) {
	var readiness domain.UsageReadiness
	err := s.Write(ctx, func(tx *PlatformTx) error {
		var err error
		readiness, err = tx.evaluateUsageReadiness(ctx, serverID)
		return err
	})
	return readiness, err
}

func (tx *PlatformTx) evaluateUsageReadiness(ctx context.Context,
	serverID domain.ServerID) (domain.UsageReadiness, error) {
	record, err := getUsageReadiness(ctx, tx.rw, serverID)
	if err != nil {
		return domain.UsageReadiness{}, err
	}
	if record.PlanRevisionID == "" {
		return record.UsageReadiness, nil
	}

	state := domain.UsageReadinessBlocked
	reason := domain.UsageReasonBindingMissing
	nics := []domain.UsageNICReadiness{}
	var bindingGeneration uint64
	if err := tx.rw.QueryRowContext(ctx, `SELECT generation FROM server_bindings
		WHERE server_id = ? AND unbound_at IS NULL`, serverID).Scan(&bindingGeneration); err != nil {
		if !errorsIsNoRows(err) {
			return domain.UsageReadiness{}, err
		}
	} else {
		state = domain.UsageReadinessReady
		reason = ""
		rows, err := tx.rw.QueryContext(ctx, `SELECT nic.id, source.id
			FROM server_nics nic
			JOIN networks network ON network.id = nic.network_id AND network.counts_toward_allowance = TRUE
			LEFT JOIN meter_sources source ON source.nic_id = nic.id
				AND source.server_id = nic.server_id
				AND source.binding_generation = ?
				AND source.counts_toward_allowance = TRUE AND source.ended_at IS NULL
			WHERE nic.server_id = ? AND nic.lifecycle = 'active'
			ORDER BY nic.id`, bindingGeneration, serverID)
		if err != nil {
			return domain.UsageReadiness{}, err
		}
		for rows.Next() {
			var nic domain.UsageNICReadiness
			var source sql.NullString
			if err := rows.Scan(&nic.NICID, &source); err != nil {
				_ = rows.Close()
				return domain.UsageReadiness{}, err
			}
			if source.Valid {
				id := domain.MeterSourceID(source.String)
				nic.MeterSourceID = &id
			} else {
				state = domain.UsageReadinessBlocked
				reason = domain.UsageReasonMeterPending
			}
			nics = append(nics, nic)
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return domain.UsageReadiness{}, err
		}
		if err := rows.Close(); err != nil {
			return domain.UsageReadiness{}, err
		}
	}

	changed := record.State != state || record.Reason != reason ||
		!slices.EqualFunc(record.NICs, nics, sameUsageNIC)
	activatedAt := record.ActivatedAt
	if state == domain.UsageReadinessReady && activatedAt == nil {
		activation, err := tx.activateUsage(ctx, record.PlanRevisionID, record.ActorID, serverID)
		if err != nil {
			return domain.UsageReadiness{}, err
		}
		activatedAt = &activation
		changed = true
	}
	if !changed {
		if _, err := tx.rw.ExecContext(ctx, `UPDATE usage_readiness SET evaluated_at = ?
			WHERE server_id = ?`, databaseTime(tx.now), serverID); err != nil {
			return domain.UsageReadiness{}, dbError(err)
		}
		record.EvaluatedAt = tx.now
		return record.UsageReadiness, nil
	}
	if _, err := tx.rw.ExecContext(ctx, `DELETE FROM usage_readiness_nics WHERE server_id = ?`, serverID); err != nil {
		return domain.UsageReadiness{}, dbError(err)
	}
	newGeneration := record.Generation + 1
	if _, err := tx.rw.ExecContext(ctx, `UPDATE usage_readiness SET state = ?, reason_code = ?,
		generation = ?, activated_at = ?, evaluated_at = ? WHERE server_id = ?`, state, reason,
		newGeneration, dbTimePtr(activatedAt), databaseTime(tx.now), serverID); err != nil {
		return domain.UsageReadiness{}, dbError(err)
	}
	for _, nic := range nics {
		var source any
		if nic.MeterSourceID != nil {
			source = string(*nic.MeterSourceID)
		}
		if _, err := tx.rw.ExecContext(ctx, `INSERT INTO usage_readiness_nics (
			server_id, generation, nic_id, meter_source_id
		) VALUES (?, ?, ?, ?)`, serverID, newGeneration, nic.NICID, source); err != nil {
			return domain.UsageReadiness{}, dbError(err)
		}
	}
	return domain.UsageReadiness{ServerID: serverID, State: state, Reason: reason,
		Generation: newGeneration, NICs: nics, RequestedAt: record.RequestedAt,
		ActivatedAt: activatedAt, EvaluatedAt: tx.now}, nil
}

func (tx *PlatformTx) evaluateUsageReadinessIfPresent(ctx context.Context,
	serverID domain.ServerID) error {
	var exists bool
	if err := tx.rw.QueryRowContext(ctx, `SELECT EXISTS(
		SELECT 1 FROM usage_readiness WHERE server_id = ?)`, serverID).Scan(&exists); err != nil {
		return err
	}
	if !exists {
		return nil
	}
	_, err := tx.evaluateUsageReadiness(ctx, serverID)
	return err
}

func (tx *PlatformTx) activateUsage(ctx context.Context, revisionID domain.PlanRevisionID,
	actorID string, serverID domain.ServerID) (time.Time, error) {
	var createdRaw time.Time
	if err := tx.rw.QueryRowContext(ctx, `SELECT created_at FROM servers WHERE id = ?`,
		serverID).Scan(&createdRaw); err != nil {
		return time.Time{}, err
	}
	activation, err := readTime(createdRaw)
	if err != nil {
		return time.Time{}, err
	}
	if activation.After(tx.now.Add(usageBoundaryWindow)) {
		return time.Time{}, fmt.Errorf("stored Server creation time is invalid")
	}
	var existingRevision domain.PlanRevisionID
	var existingAt time.Time
	err = tx.rw.QueryRowContext(ctx, `SELECT plan_revision_id, effective_from
		FROM server_entitlements WHERE server_id = ? AND effective_until IS NULL`, serverID).
		Scan(&existingRevision, &existingAt)
	switch {
	case err == nil:
		if existingRevision != revisionID {
			return time.Time{}, fmt.Errorf("%w: current Plan differs from usage activation", ErrConflict)
		}
		activation, err = readTime(existingAt)
		if err != nil {
			return time.Time{}, err
		}
	case !errorsIsNoRows(err):
		return time.Time{}, err
	default:
		if _, err := tx.insertInitialEntitlement(ctx, serverID, revisionID, activation, actorID); err != nil {
			return time.Time{}, err
		}
		// Keep the commercial anchor. Usage begins at the first durable
		// baseline per NIC, including any earlier epoch before readiness.
		if _, err := tx.rw.ExecContext(ctx, `UPDATE server_nics nic SET allowance_started_at = first_source.started_at
			FROM (
				SELECT nic_id, MIN(started_at) AS started_at FROM meter_sources
				WHERE server_id = ? AND counts_toward_allowance = TRUE GROUP BY nic_id
			) first_source
			WHERE nic.id = first_source.nic_id AND nic.lifecycle = 'active'
			  AND nic.allowance_started_at IS NULL AND first_source.started_at > nic.activated_at`, serverID); err != nil {
			return time.Time{}, dbError(err)
		}
	}
	var cycles int
	if err := tx.rw.QueryRowContext(ctx, `SELECT COUNT(*) FROM usage_cycles WHERE server_id = ?`,
		serverID).Scan(&cycles); err != nil {
		return time.Time{}, err
	}
	if cycles == 0 {
		// The commercial anchor is Server.created_at. The current time is used
		// only to select the period and the now-current Host policy snapshot.
		if _, err := tx.CreateUsageCycle(ctx, serverID, tx.now); err != nil {
			return time.Time{}, err
		}
	}
	return activation.UTC(), nil
}

func getUsageReadiness(ctx context.Context, queryer sqlReadWriter,
	serverID domain.ServerID) (usageReadinessRecord, error) {
	if serverID == "" {
		return usageReadinessRecord{}, fmt.Errorf("%w: Server ID is required", ErrInvalid)
	}
	var record usageReadinessRecord
	var plan sql.NullString
	var requested, evaluated time.Time
	var activated sql.NullTime
	err := queryer.QueryRowContext(ctx, `SELECT server_id, state, reason_code, generation,
		pending_plan_revision_id, activation_actor_id, requested_at, activated_at, evaluated_at
		FROM usage_readiness WHERE server_id = ?`, serverID).Scan(
		&record.ServerID, &record.State, &record.Reason, &record.Generation,
		&plan, &record.ActorID, &requested, &activated, &evaluated)
	if errorsIsNoRows(err) {
		return usageReadinessRecord{}, ErrNotFound
	}
	if err != nil {
		return usageReadinessRecord{}, err
	}
	if plan.Valid {
		record.PlanRevisionID = domain.PlanRevisionID(plan.String)
	}
	record.RequestedAt, err = readTime(requested)
	if err != nil {
		return usageReadinessRecord{}, err
	}
	record.ActivatedAt, err = timePtr(activated)
	if err != nil {
		return usageReadinessRecord{}, err
	}
	record.EvaluatedAt, err = readTime(evaluated)
	if err != nil {
		return usageReadinessRecord{}, err
	}
	rows, err := queryer.QueryContext(ctx, `SELECT nic_id, meter_source_id
		FROM usage_readiness_nics WHERE server_id = ? AND generation = ? ORDER BY nic_id`,
		serverID, record.Generation)
	if err != nil {
		return usageReadinessRecord{}, err
	}
	defer rows.Close()
	for rows.Next() {
		var nic domain.UsageNICReadiness
		var source sql.NullString
		if err := rows.Scan(&nic.NICID, &source); err != nil {
			return usageReadinessRecord{}, err
		}
		if source.Valid {
			id := domain.MeterSourceID(source.String)
			nic.MeterSourceID = &id
		}
		record.NICs = append(record.NICs, nic)
	}
	return record, rows.Err()
}

func sameUsageNIC(left, right domain.UsageNICReadiness) bool {
	if left.NICID != right.NICID || (left.MeterSourceID == nil) != (right.MeterSourceID == nil) {
		return false
	}
	return left.MeterSourceID == nil || *left.MeterSourceID == *right.MeterSourceID
}
