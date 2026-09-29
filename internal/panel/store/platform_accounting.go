package store

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"time"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/nodeproto"
)

// MeterBoundaryPlan groups one Usage Cycle boundary by the exact Node
// installation that owns its active MeterSource records.
type MeterBoundaryPlan struct {
	CycleID        string
	HostID         domain.HostID
	InstallationID string
	BoundaryAt     time.Time
	SourceIDs      []domain.MeterSourceID
	Quota          nodeproto.MeterQuotaPlan
}

// EnsureUsageCycles catches up a bounded number of Server accounting periods
// from entitlement activation or the prior immutable period boundary.
func (s *Platform) EnsureUsageCycles(ctx context.Context, at time.Time, limit int) (int, error) {
	if at.IsZero() || limit < 1 || limit > 500 {
		return 0, fmt.Errorf("%w: Usage Cycle catch-up input is invalid", ErrInvalid)
	}
	rows, err := s.db.QueryContext(ctx, `WITH candidate AS (
		SELECT server.id,
			COALESCE((SELECT MAX(cycle.scheduled_end_at) FROM usage_cycles cycle WHERE cycle.server_id = server.id),
				(SELECT MIN(entitlement.effective_from) FROM server_entitlements entitlement WHERE entitlement.server_id = server.id)) AS cycle_at
			FROM servers server
			WHERE server.lifecycle IN ('active', 'destroying', 'error')
			  AND EXISTS (SELECT 1 FROM server_entitlements entitlement
				WHERE entitlement.server_id = server.id AND entitlement.effective_from <= ?
				  AND (entitlement.effective_until IS NULL OR entitlement.effective_until > entitlement.effective_from))
			  AND NOT EXISTS (SELECT 1 FROM usage_cycles cycle
				WHERE cycle.server_id = server.id AND cycle.state = 'open')
		)
		SELECT id, cycle_at FROM candidate WHERE cycle_at <= ? ORDER BY id LIMIT ?`,
		databaseTime(at), databaseTime(at), limit)
	if err != nil {
		return 0, err
	}
	type candidate struct {
		serverID domain.ServerID
		at       time.Time
	}
	candidates := make([]candidate, 0, limit)
	for rows.Next() {
		var item candidate
		var raw time.Time
		if err := rows.Scan(&item.serverID, &raw); err != nil {
			_ = rows.Close()
			return 0, err
		}
		item.at, err = readTime(raw)
		if err != nil {
			_ = rows.Close()
			return 0, err
		}
		candidates = append(candidates, item)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return 0, err
	}
	if err := rows.Close(); err != nil {
		return 0, err
	}
	created := 0
	var createErrors []error
	for _, item := range candidates {
		err := s.Write(ctx, func(tx *PlatformTx) error {
			_, err := tx.CreateUsageCycle(ctx, item.serverID, item.at)
			return err
		})
		if errors.Is(err, ErrConflict) {
			continue
		}
		if err != nil {
			createErrors = append(createErrors,
				fmt.Errorf("create Usage Cycle for Server %s: %w", item.serverID, err))
			continue
		}
		created++
	}
	return created, errors.Join(createErrors...)
}

const maximumMeterBoundaryPlanSources = 256

// ClaimMeterBoundaryPlans persists newly discovered source/cycle pairs and
// leases only due, unplanned rows. Successful Node scheduling must be committed
// with MarkMeterBoundaryPlanned; an interrupted claim becomes eligible again.
func (s *Platform) ClaimMeterBoundaryPlans(ctx context.Context, from, through time.Time,
	retryAfter time.Duration, limit int) ([]MeterBoundaryPlan, error) {
	if from.IsZero() || !through.After(from) || retryAfter < 5*time.Second || retryAfter > 10*time.Minute ||
		limit < 1 || limit > 4096 {
		return nil, fmt.Errorf("%w: Meter boundary claim is invalid", ErrInvalid)
	}
	plans := make([]MeterBoundaryPlan, 0)
	err := s.Write(ctx, func(tx *PlatformTx) error {
		now := databaseTime(tx.now)
		if _, err := tx.rw.ExecContext(ctx, `INSERT INTO meter_boundary_plans (
			cycle_id, source_id, boundary_at, next_attempt_at, created_at, updated_at
		) SELECT cycle.id, source.id, cycle.scheduled_end_at, ?, ?, ?
			FROM usage_cycles cycle
			JOIN meter_sources source ON source.server_id = cycle.server_id
				AND source.counts_toward_allowance = TRUE
				AND source.started_at < cycle.scheduled_end_at
				AND (source.ended_at IS NULL OR source.ended_at > cycle.scheduled_end_at)
			WHERE cycle.state = 'open' AND cycle.scheduled_end_at >= ? AND cycle.scheduled_end_at <= ?
			  AND NOT EXISTS (
				SELECT 1 FROM meter_boundary_plans existing
				WHERE existing.cycle_id = cycle.id AND existing.source_id = source.id
			  )
			ORDER BY cycle.scheduled_end_at, cycle.id, source.host_id, source.id LIMIT ?
			ON CONFLICT(cycle_id, source_id) DO NOTHING`,
			now, now, now, databaseTime(from), databaseTime(through), limit); err != nil {
			return dbError(err)
		}
		rows, err := tx.rw.QueryContext(ctx, `SELECT plan.cycle_id, source.host_id,
			source.installation_id, plan.boundary_at, plan.source_id
			FROM meter_boundary_plans plan
			JOIN usage_cycles cycle ON cycle.id = plan.cycle_id AND cycle.state = 'open'
			JOIN meter_sources source ON source.id = plan.source_id
				AND source.counts_toward_allowance = TRUE
				AND source.started_at < plan.boundary_at
				AND (source.ended_at IS NULL OR source.ended_at > plan.boundary_at)
			WHERE plan.planned_at IS NULL AND plan.next_attempt_at <= ?
			  AND plan.boundary_at >= ? AND plan.boundary_at <= ?
			ORDER BY plan.next_attempt_at, plan.boundary_at, plan.cycle_id,
				source.host_id, plan.source_id LIMIT ?`, now, databaseTime(from), databaseTime(through), limit)
		if err != nil {
			return err
		}
		type claimedPlan struct {
			cycleID      string
			hostID       domain.HostID
			installation string
			boundaryAt   time.Time
			sourceID     domain.MeterSourceID
		}
		claimed := make([]claimedPlan, 0, limit)
		for rows.Next() {
			var item claimedPlan
			var boundaryRaw time.Time
			if err := rows.Scan(&item.cycleID, &item.hostID, &item.installation,
				&boundaryRaw, &item.sourceID); err != nil {
				_ = rows.Close()
				return err
			}
			item.boundaryAt, err = readTime(boundaryRaw)
			if err != nil {
				_ = rows.Close()
				return err
			}
			claimed = append(claimed, item)
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return err
		}
		if err := rows.Close(); err != nil {
			return err
		}
		nextAttempt := databaseTime(tx.now.Add(retryAfter))
		for _, item := range claimed {
			result, err := tx.rw.ExecContext(ctx, `UPDATE meter_boundary_plans SET
				next_attempt_at = ?, attempt_count = attempt_count + 1, updated_at = ?
				WHERE cycle_id = ? AND source_id = ? AND planned_at IS NULL
				  AND next_attempt_at <= ?`, nextAttempt, now, item.cycleID, item.sourceID, now)
			if err != nil {
				return dbError(err)
			}
			if err := requireChanged(result); err != nil {
				return fmt.Errorf("%w: Meter boundary claim changed", ErrConflict)
			}
		}
		byKey := make(map[string]int)
		for _, item := range claimed {
			key := fmt.Sprintf("%s\x00%d\x00%s", item.cycleID, item.hostID, item.installation)
			index, exists := byKey[key]
			if !exists || len(plans[index].SourceIDs) == maximumMeterBoundaryPlanSources {
				index = len(plans)
				byKey[key] = index
				plans = append(plans, MeterBoundaryPlan{CycleID: item.cycleID,
					HostID: item.hostID, InstallationID: item.installation, BoundaryAt: item.boundaryAt})
			}
			plans[index].SourceIDs = append(plans[index].SourceIDs, item.sourceID)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	byHost := make(map[domain.HostID][]HostMeterTarget)
	for index := range plans {
		targets, exists := byHost[plans[index].HostID]
		if !exists {
			targets, err = s.ListHostMeterTargets(ctx, plans[index].HostID)
			if err != nil {
				return nil, err
			}
			byHost[plans[index].HostID] = targets
		}
		for _, target := range targets {
			if target.Quota == nil || target.Quota.CycleID != plans[index].CycleID ||
				!target.Quota.EndsAt.Equal(plans[index].BoundaryAt) {
				continue
			}
			plans[index].Quota = *target.Quota
			break
		}
		if plans[index].Quota.Validate() != nil {
			return nil, fmt.Errorf("%w: Meter boundary quota plan is unavailable", ErrConflict)
		}
	}
	return plans, nil
}

// MarkMeterBoundaryPlanned commits the successful idempotent Node scheduling
// acknowledgement for the exact claimed source identities.
func (s *Platform) MarkMeterBoundaryPlanned(ctx context.Context, plan MeterBoundaryPlan) error {
	if plan.CycleID == "" || plan.HostID <= 0 || plan.InstallationID == "" || plan.BoundaryAt.IsZero() ||
		plan.Quota.Validate() != nil || !plan.Quota.EndsAt.Equal(plan.BoundaryAt) ||
		len(plan.SourceIDs) == 0 || len(plan.SourceIDs) > maximumMeterBoundaryPlanSources {
		return fmt.Errorf("%w: Meter boundary completion is invalid", ErrInvalid)
	}
	seen := make(map[domain.MeterSourceID]struct{}, len(plan.SourceIDs))
	for _, sourceID := range plan.SourceIDs {
		if sourceID == "" {
			return fmt.Errorf("%w: Meter boundary source is invalid", ErrInvalid)
		}
		if _, exists := seen[sourceID]; exists {
			return fmt.Errorf("%w: Meter boundary source is duplicated", ErrInvalid)
		}
		seen[sourceID] = struct{}{}
	}
	return s.Write(ctx, func(tx *PlatformTx) error {
		now := databaseTime(tx.now)
		for _, sourceID := range plan.SourceIDs {
			result, err := tx.rw.ExecContext(ctx, `UPDATE meter_boundary_plans SET
				planned_at = ?, updated_at = ?
				WHERE cycle_id = ? AND source_id = ? AND boundary_at = ? AND planned_at IS NULL
				  AND EXISTS (SELECT 1 FROM meter_sources source WHERE source.id = ?
					AND source.host_id = ? AND source.installation_id = ?)`, now, now,
				plan.CycleID, sourceID, databaseTime(plan.BoundaryAt), sourceID,
				plan.HostID, plan.InstallationID)
			if err != nil {
				return dbError(err)
			}
			changed, err := result.RowsAffected()
			if err != nil {
				return err
			}
			if changed == 1 {
				continue
			}
			var completed bool
			if err := tx.rw.QueryRowContext(ctx, `SELECT EXISTS(
				SELECT 1 FROM meter_boundary_plans plan
				JOIN meter_sources source ON source.id = plan.source_id
				WHERE plan.cycle_id = ? AND plan.source_id = ? AND plan.boundary_at = ?
				  AND plan.planned_at IS NOT NULL AND source.host_id = ?
				  AND source.installation_id = ?)`, plan.CycleID, sourceID,
				databaseTime(plan.BoundaryAt), plan.HostID, plan.InstallationID).Scan(&completed); err != nil {
				return err
			}
			if !completed {
				return fmt.Errorf("%w: Meter boundary claim is unavailable", ErrConflict)
			}
		}
		return nil
	})
}

// CloseDueUsageCycles fixes due boundaries immediately. Reconciliation waits
// for the configured evidence delay, while the next open cycle can start at
// the exact boundary.
func (s *Platform) CloseDueUsageCycles(ctx context.Context, through time.Time, limit int) (int, error) {
	if through.IsZero() || limit < 1 || limit > 500 {
		return 0, fmt.Errorf("%w: Usage Cycle close input is invalid", ErrInvalid)
	}
	const due = `SELECT id FROM usage_cycles WHERE state = 'open' AND scheduled_end_at <= ?`
	ready, err := s.hasDueWork(ctx, due, databaseTime(through))
	if err != nil || !ready {
		return 0, err
	}
	var closed int64
	err = s.Write(ctx, func(tx *PlatformTx) error {
		var err error
		closed, err = execRows(ctx, tx.rw, `WITH due AS (`+due+` ORDER BY scheduled_end_at, id LIMIT ?)
			UPDATE usage_cycles cycle SET state = 'closing', ends_at = cycle.scheduled_end_at
			FROM due WHERE cycle.id = due.id AND cycle.state = 'open'`, databaseTime(through), limit)
		return err
	})
	return int(closed), err
}

// usageCycleEvidencePending applies to a usage_cycles row named cycle.
// A caught-up pull after the boundary window confirms that only the recorded
// counters are available. An earlier terminal needs a pull after its closure.
const usageCycleEvidencePending = `EXISTS (
	SELECT 1 FROM meter_sources source
	JOIN hosts host ON host.id = source.host_id AND host.installation_id = source.installation_id
		AND host.lifecycle = 'enrolled'
	LEFT JOIN usage_ack_watermarks watermark ON watermark.host_id = source.host_id
		AND watermark.installation_id = source.installation_id
	CROSS JOIN LATERAL (SELECT cycle.ends_at + (? * INTERVAL '1 second') AS window_end) cutoff
	WHERE source.server_id = cycle.server_id AND source.counts_toward_allowance = TRUE
	  AND source.started_at < cycle.ends_at
	  AND (source.ended_at IS NULL OR source.ended_at > cycle.started_at)
	  AND (source.ended_at IS NULL OR source.end_state = 'incomplete')
	  AND (watermark.replayed_at IS NULL OR watermark.replayed_at < CASE
		WHEN source.ended_at <= cycle.ends_at THEN COALESCE(source.end_recorded_at, source.ended_at)
		ELSE cutoff.window_end END)
	  AND ((source.ended_at IS NOT NULL AND source.ended_at <= cycle.ends_at) OR NOT EXISTS (
			SELECT 1 FROM usage_records record
			WHERE record.source_id = source.id AND record.counter_epoch = source.counter_epoch
			  AND record.observed_at >= cycle.ends_at
			  AND ((record.boundary_at = cycle.ends_at AND record.boundary <> 'source_start')
			    OR record.observed_at >= cutoff.window_end)
	  ))
)`

// ReconcileDueUsageCycles prepares ended cycles after their replayable evidence arrives.
func (s *Platform) ReconcileDueUsageCycles(ctx context.Context, through time.Time,
	limit int) (int, error) {
	if through.IsZero() || limit < 1 || limit > 500 {
		return 0, fmt.Errorf("%w: Usage Cycle reconciliation input is invalid", ErrInvalid)
	}
	rows, err := s.db.QueryContext(ctx, `SELECT cycle.id FROM usage_cycles cycle
		WHERE cycle.state = 'closing' AND cycle.ends_at <= ?
		  AND NOT `+usageCycleEvidencePending+`
		ORDER BY cycle.ends_at, cycle.id LIMIT ?`, databaseTime(through), int64(usageBoundaryWindow/time.Second), limit)
	if err != nil {
		return 0, err
	}
	ids := make([]string, 0, limit)
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			_ = rows.Close()
			return 0, err
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return 0, err
	}
	if err := rows.Close(); err != nil {
		return 0, err
	}
	reconciled := 0
	var reconcileErrors []error
	for _, id := range ids {
		var cycle domain.UsageCycle
		err := s.Write(ctx, func(tx *PlatformTx) error {
			var err error
			cycle, err = tx.reconcileUsageCycle(ctx, id)
			return err
		})
		if errors.Is(err, ErrConflict) || errors.Is(err, ErrNotFound) {
			continue
		}
		if err != nil {
			reconcileErrors = append(reconcileErrors,
				fmt.Errorf("reconcile Usage Cycle %s: %w", id, err))
			continue
		}
		if cycle.State == domain.UsageCycleStateReady {
			reconciled++
		}
	}
	return reconciled, errors.Join(reconcileErrors...)
}

// FinalizeReadyUsageCycles produces one visible, idempotent system Operation
// per immutable settlement. The Operation and line items commit together.
func (s *Platform) FinalizeReadyUsageCycles(ctx context.Context, at time.Time,
	maximumHostAge time.Duration, limit int) (int, error) {
	if at.IsZero() || maximumHostAge < time.Minute || maximumHostAge > time.Hour || limit < 1 || limit > 500 {
		return 0, fmt.Errorf("%w: Usage Cycle finalize limit is invalid", ErrInvalid)
	}
	rows, err := s.db.QueryContext(ctx, `SELECT cycle.id FROM usage_cycles cycle
		WHERE cycle.state = 'ready'
		  AND NOT EXISTS (
			SELECT 1 FROM meter_sources source
			LEFT JOIN host_health health ON health.host_id = source.host_id
			WHERE source.server_id = cycle.server_id AND source.started_at < cycle.ends_at
			  AND source.counts_toward_allowance = TRUE AND source.ended_at IS NULL
			  AND (health.host_id IS NULL OR health.installation_id <> source.installation_id
			    OR health.clock_state <> 'ready' OR health.checked_at < ?)
		  )
		ORDER BY cycle.ends_at, cycle.id LIMIT ?`, databaseTime(at.Add(-maximumHostAge)), limit)
	if err != nil {
		return 0, err
	}
	ids := make([]string, 0, limit)
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			_ = rows.Close()
			return 0, err
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return 0, err
	}
	if err := rows.Close(); err != nil {
		return 0, err
	}
	finalized := 0
	var finalizeErrors []error
	for _, id := range ids {
		didFinalize := false
		err := s.Write(ctx, func(tx *PlatformTx) error {
			cycle, err := tx.getUsageCycle(ctx, id)
			if err != nil {
				return err
			}
			ready, err := tx.usageCycleFinalizationReady(ctx, cycle, at.UTC(), maximumHostAge)
			if err != nil {
				return err
			}
			if !ready {
				return nil
			}
			key := sha256.Sum256([]byte("usage.finalize\x00" + id))
			operation, reused, err := tx.CreateOperation(ctx, domain.OperationCreate{
				Type:  domain.OperationTypeUsageFinalize,
				Actor: domain.PrincipalRef{Kind: domain.PrincipalKindSystem, ID: "usage-scheduler"},
				Input: []byte(fmt.Sprintf(`{"cycle_id":%q}`, id)),
				Resources: []domain.ResourceRef{
					{Kind: domain.ResourceKindServer, ID: string(cycle.ServerID)},
					{Kind: domain.ResourceKindUsageCycle, ID: id},
				},
				Locks: []domain.OperationLock{{Resource: domain.ResourceRef{Kind: domain.ResourceKindUsageCycle, ID: id}}},
				Idempotency: domain.OperationIdempotency{
					Method: "usage.finalize", ResourceScope: "usage_cycle/" + id,
					KeyHash: key, ExpiresAt: tx.now.AddDate(10, 0, 0),
				},
				RequestID: "scheduler:usage-finalize:" + id,
			})
			if err != nil {
				return err
			}
			if reused {
				if operation.State == domain.OperationStateSucceeded {
					didFinalize = true
					return nil
				}
				return fmt.Errorf("%w: Usage finalize Operation is already active", ErrConflict)
			}
			operation, err = tx.StartOperation(ctx, operation.ID, "settling_usage")
			if err != nil {
				return err
			}
			if _, err := tx.finalizeUsageCycle(ctx, cycle, operation.Actor, "scheduler:usage-finalize:"+id); err != nil {
				return err
			}
			_, err = tx.FinishOperation(ctx, operation.ID, domain.OperationStateRunning, OperationFinish{
				State: domain.OperationStateSucceeded, Phase: "usage_finalized",
			})
			didFinalize = err == nil
			return err
		})
		if errors.Is(err, ErrConflict) || errors.Is(err, ErrNotFound) {
			continue
		}
		if err != nil {
			finalizeErrors = append(finalizeErrors,
				fmt.Errorf("finalize Usage Cycle %s: %w", id, err))
			continue
		}
		if didFinalize {
			finalized++
		}
	}
	return finalized, errors.Join(finalizeErrors...)
}

func (tx *PlatformTx) usageCycleFinalizationReady(ctx context.Context, cycle domain.UsageCycle,
	at time.Time, maximumHostAge time.Duration) (bool, error) {
	if cycle.State != domain.UsageCycleStateReady {
		return false, nil
	}
	var blocked bool
	err := tx.rw.QueryRowContext(ctx, `SELECT EXISTS(
		SELECT 1 FROM meter_sources source
		LEFT JOIN host_health health ON health.host_id = source.host_id
		WHERE source.server_id = ? AND source.started_at < ?
		  AND source.counts_toward_allowance = TRUE AND source.ended_at IS NULL
		  AND (health.host_id IS NULL OR health.installation_id <> source.installation_id
		    OR health.clock_state <> 'ready' OR health.checked_at < ?)
	)`, cycle.ServerID, databaseTime(cycle.EndsAt),
		databaseTime(at.Add(-maximumHostAge))).Scan(&blocked)
	return !blocked, err
}
