package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"time"

	"github.com/Ithildur/virtoka/internal/domain"
)

// CreateUsageCycle snapshots Owner, Plan entitlement, and the Host traffic
// policy that was effective at the cycle boundary.
func (tx *PlatformTx) CreateUsageCycle(ctx context.Context, serverID domain.ServerID, at time.Time) (domain.UsageCycle, error) {
	if serverID == "" || at.IsZero() {
		return domain.UsageCycle{}, fmt.Errorf("%w: Server and cycle time are required", ErrInvalid)
	}
	var previousEnd sql.NullTime
	if err := tx.rw.QueryRowContext(ctx, `SELECT MAX(scheduled_end_at) FROM usage_cycles
		WHERE server_id = ?`, serverID).Scan(&previousEnd); err != nil {
		return domain.UsageCycle{}, err
	}
	entitlementAt := at
	var start time.Time
	if previousEnd.Valid {
		var err error
		start, err = readTime(previousEnd.Time)
		if err != nil {
			return domain.UsageCycle{}, err
		}
		if start.After(at) {
			return domain.UsageCycle{}, fmt.Errorf("%w: Usage Cycle boundary moved backward", ErrConflict)
		}
		entitlementAt = start
	}
	var entitlementID string
	var revisionID domain.PlanRevisionID
	var anchorRaw, entitlementFrom time.Time
	var planSpecRaw string
	var entitlementUntil sql.NullTime
	err := tx.rw.QueryRowContext(ctx, `SELECT entitlement.id, entitlement.plan_revision_id,
		entitlement.cycle_anchor_utc, entitlement.effective_from, entitlement.effective_until,
		revision.spec_json
		FROM server_entitlements entitlement
		JOIN servers server ON server.id = entitlement.server_id
		JOIN plan_revisions revision ON revision.id = entitlement.plan_revision_id
		WHERE entitlement.server_id = ? AND entitlement.effective_from <= ?
		  AND (entitlement.effective_until IS NULL OR entitlement.effective_until > ?)
		  AND server.lifecycle IN ('active', 'destroying', 'error')`,
		serverID, databaseTime(entitlementAt), databaseTime(entitlementAt)).Scan(
		&entitlementID, &revisionID, &anchorRaw, &entitlementFrom, &entitlementUntil, &planSpecRaw,
	)
	if err != nil {
		if errorsIsNoRows(err) {
			return domain.UsageCycle{}, fmt.Errorf("%w: active Server entitlement is unavailable", ErrInvalid)
		}
		return domain.UsageCycle{}, err
	}
	var planSpec domain.PlanSpec
	if json.Unmarshal([]byte(planSpecRaw), &planSpec) != nil || planSpec.Validate() != nil {
		return domain.UsageCycle{}, fmt.Errorf("stored Plan revision is invalid")
	}
	anchor, err := readTime(anchorRaw)
	if err != nil {
		return domain.UsageCycle{}, err
	}
	policyHostID, policyRevision, policy, err := readTrafficPolicyAt(ctx, tx.rw, serverID, entitlementAt)
	if err != nil {
		return domain.UsageCycle{}, err
	}
	var scheduledEnd time.Time
	if previousEnd.Valid {
		periodStart, periodEnd, periodErr := domain.UsagePeriodContaining(
			anchor, planSpec.Traffic.CycleMonths, start)
		if periodErr != nil {
			return domain.UsageCycle{}, fmt.Errorf("derive usage period: %w", periodErr)
		}
		if !periodStart.Equal(start) {
			return domain.UsageCycle{}, fmt.Errorf("%w: previous Usage Cycle is not aligned to its entitlement anchor", ErrConflict)
		}
		scheduledEnd = periodEnd
	} else {
		start, scheduledEnd, err = domain.UsagePeriodContaining(anchor, planSpec.Traffic.CycleMonths, at)
		if err != nil {
			return domain.UsageCycle{}, fmt.Errorf("derive usage period: %w", err)
		}
	}
	from, err := readTime(entitlementFrom)
	if err != nil {
		return domain.UsageCycle{}, err
	}
	if start.Before(from) {
		start = from
	}
	until, err := timePtr(entitlementUntil)
	if err != nil {
		return domain.UsageCycle{}, err
	}
	if until != nil && until.Before(scheduledEnd) {
		scheduledEnd = *until
	}
	var ownerID domain.UserID
	// A transfer carries the whole period. Delayed accounting therefore uses
	// the last Owner in that period, including transfers after its start.
	if err := tx.rw.QueryRowContext(ctx, `SELECT owner_id FROM server_assignments
		WHERE server_id = ? AND cancelled_at IS NULL AND effective_from < ? AND effective_from <= ?
		  AND (effective_until IS NULL OR effective_until > ?)
		ORDER BY effective_from DESC LIMIT 1`,
		serverID, databaseTime(scheduledEnd), databaseTime(tx.now), databaseTime(start)).Scan(&ownerID); err != nil {
		if errorsIsNoRows(err) {
			return domain.UsageCycle{}, fmt.Errorf("%w: Owner assignment is unavailable at cycle boundary", ErrInvalid)
		}
		return domain.UsageCycle{}, err
	}
	start, scheduledEnd = databaseTime(start), databaseTime(scheduledEnd)
	if !scheduledEnd.After(start) {
		return domain.UsageCycle{}, fmt.Errorf("%w: Usage Cycle has no positive interval", ErrInvalid)
	}
	id, err := newID("usage-cycle")
	if err != nil {
		return domain.UsageCycle{}, err
	}
	zero := dbBytes(0)
	warningThresholds, err := json.Marshal(policy.WarningThresholdsBasisPoints)
	if err != nil {
		return domain.UsageCycle{}, err
	}
	_, err = tx.rw.ExecContext(ctx, `INSERT INTO usage_cycles (
		id, server_id, owner_id, plan_revision_id, entitlement_id,
		policy_host_id, traffic_policy_revision,
		started_at, scheduled_end_at, ends_at, cycle_months, direction,
		state, ingress_bytes, egress_bytes, counted_bytes, included_bytes,
		warning_thresholds_json, enforcement, enforcement_rate_kbps, overage_bytes
	) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 'open', ?, ?, ?, ?, ?, ?, ?, ?)`,
		id, serverID, ownerID, revisionID, entitlementID, policyHostID, policyRevision,
		start, scheduledEnd, scheduledEnd, planSpec.Traffic.CycleMonths,
		policy.Direction, zero, zero, zero, dbBytes(planSpec.Traffic.IncludedBytes),
		string(warningThresholds), policy.Enforcement, policy.EnforcementRateKbps, zero)
	if err != nil {
		return domain.UsageCycle{}, dbError(err)
	}
	if err := tx.seedUsageCycleProjection(ctx, serverID, usageCycleProjection{
		cycleID: id, startedAt: start, endsAt: scheduledEnd,
		state: domain.UsageCycleStateOpen, direction: policy.Direction, included: planSpec.Traffic.IncludedBytes,
	}); err != nil {
		return domain.UsageCycle{}, err
	}
	return tx.getUsageCycle(ctx, id)
}

func readTrafficPolicyAt(ctx context.Context, queryer sqlQueryer, serverID domain.ServerID,
	at time.Time) (domain.HostID, uint64, domain.TrafficPolicy, error) {
	var hostID domain.HostID
	var raw string
	var revision uint64
	err := queryer.QueryRowContext(ctx, `SELECT binding.host_id, policy.policy_json, policy.revision
		FROM server_bindings binding
		JOIN host_traffic_policy_revisions policy ON policy.host_id = binding.host_id
		WHERE binding.server_id = ? AND binding.bound_at <= ?
		  AND (binding.unbound_at IS NULL OR binding.unbound_at > ?)
		  AND policy.effective_at <= ?
		ORDER BY binding.generation DESC, policy.effective_at DESC, policy.revision DESC LIMIT 1`,
		serverID, databaseTime(at), databaseTime(at), databaseTime(at)).Scan(
		&hostID, &raw, &revision)
	if err != nil {
		if errorsIsNoRows(err) {
			return 0, 0, domain.TrafficPolicy{}, fmt.Errorf("%w: Host traffic policy is unavailable at cycle boundary", ErrInvalid)
		}
		return 0, 0, domain.TrafficPolicy{}, err
	}
	var policy domain.TrafficPolicy
	if revision == 0 || json.Unmarshal([]byte(raw), &policy) != nil || policy.Validate() != nil {
		return 0, 0, domain.TrafficPolicy{}, fmt.Errorf("stored Host traffic policy is invalid")
	}
	return hostID, revision, policy, nil
}

// CloseUsageCycle fixes the actual end and reconciles available evidence.
func (tx *PlatformTx) CloseUsageCycle(ctx context.Context, id string, endedAt time.Time) (domain.UsageCycle, error) {
	cycle, err := tx.getUsageCycle(ctx, id)
	if err != nil {
		return domain.UsageCycle{}, err
	}
	if cycle.State != domain.UsageCycleStateOpen || !endedAt.After(cycle.StartedAt) ||
		endedAt.After(cycle.ScheduledEndAt) || endedAt.After(tx.now.Add(usageBoundaryWindow)) {
		return domain.UsageCycle{}, fmt.Errorf("%w: Usage Cycle cannot close at this boundary", ErrConflict)
	}
	result, err := tx.rw.ExecContext(ctx, `UPDATE usage_cycles SET state = 'closing', ends_at = ?
		WHERE id = ? AND state = 'open'`, databaseTime(endedAt), id)
	if err != nil {
		return domain.UsageCycle{}, dbError(err)
	}
	if err := requireChanged(result); err != nil {
		return domain.UsageCycle{}, fmt.Errorf("%w: Usage Cycle state changed", ErrConflict)
	}
	return tx.reconcileUsageCycle(ctx, id)
}

func (tx *PlatformTx) reconcileUsageCycle(ctx context.Context, id string) (domain.UsageCycle, error) {
	cycle, err := tx.getUsageCycle(ctx, id)
	if err != nil {
		return domain.UsageCycle{}, err
	}
	if cycle.State != domain.UsageCycleStateClosing {
		return domain.UsageCycle{}, fmt.Errorf("%w: Usage Cycle is not reconcilable", ErrConflict)
	}
	if cycle.EndsAt.After(tx.now) {
		return cycle, nil
	}
	var pending bool
	if err := tx.rw.QueryRowContext(ctx, `SELECT `+usageCycleEvidencePending+`
		FROM usage_cycles cycle WHERE cycle.id = ?`,
		int64(usageBoundaryWindow/time.Second), id).Scan(&pending); err != nil {
		return domain.UsageCycle{}, err
	}
	if pending {
		return cycle, nil
	}
	ingress, egress, err := tx.aggregateUsageCycle(ctx, cycle)
	if err != nil {
		return domain.UsageCycle{}, err
	}
	rows, err := tx.rw.QueryContext(ctx, `SELECT
		ingress_bytes_sign, ingress_bytes_magnitude, egress_bytes_sign, egress_bytes_magnitude
		FROM usage_adjustments WHERE cycle_id = ? ORDER BY created_at, id`, id)
	if err != nil {
		return domain.UsageCycle{}, err
	}
	defer rows.Close()
	for rows.Next() {
		var ingressSign, egressSign int
		var ingressRaw, egressRaw databaseBytes
		if err := rows.Scan(&ingressSign, &ingressRaw, &egressSign, &egressRaw); err != nil {
			return domain.UsageCycle{}, err
		}
		ingressDelta, err := scanSignedBytes(ingressSign, ingressRaw)
		if err != nil {
			return domain.UsageCycle{}, err
		}
		egressDelta, err := scanSignedBytes(egressSign, egressRaw)
		if err != nil {
			return domain.UsageCycle{}, err
		}
		ingress, err = applySignedBytes(ingress, ingressDelta)
		if err != nil {
			return domain.UsageCycle{}, fmt.Errorf("%w: ingress adjustment: %v", ErrInvalid, err)
		}
		egress, err = applySignedBytes(egress, egressDelta)
		if err != nil {
			return domain.UsageCycle{}, fmt.Errorf("%w: egress adjustment: %v", ErrInvalid, err)
		}
	}
	if err := rows.Err(); err != nil {
		return domain.UsageCycle{}, err
	}
	counted, overage, err := domain.CalculateTrafficUsage(
		ingress, egress, cycle.IncludedBytes, cycle.Direction,
	)
	if err != nil {
		return domain.UsageCycle{}, err
	}
	_, err = tx.rw.ExecContext(ctx, `UPDATE usage_cycles SET
		state = 'ready', ingress_bytes = ?, egress_bytes = ?,
		counted_bytes = ?, overage_bytes = ?
		WHERE id = ? AND state = 'closing'`,
		dbBytes(ingress), dbBytes(egress), dbBytes(counted), dbBytes(overage), id)
	if err != nil {
		return domain.UsageCycle{}, dbError(err)
	}
	return tx.getUsageCycle(ctx, id)
}

func (tx *PlatformTx) aggregateUsageCycle(ctx context.Context, cycle domain.UsageCycle) (domain.Bytes, domain.Bytes, error) {
	// Reconciliation uses every source belonging to the service, including retired bindings.
	if _, err := tx.rw.ExecContext(ctx, `DELETE FROM usage_intervals WHERE cycle_id = ?`, cycle.ID); err != nil {
		return 0, 0, dbError(err)
	}
	rows, err := tx.rw.QueryContext(ctx, meterSourceSelect+`
		WHERE server_id = ? AND counts_toward_allowance = TRUE AND started_at < ?
		  AND (ended_at IS NULL OR ended_at > ?)
		ORDER BY started_at, id`, cycle.ServerID, databaseTime(cycle.EndsAt), databaseTime(cycle.StartedAt))
	if err != nil {
		return 0, 0, err
	}
	defer rows.Close()

	var sources []domain.MeterSource
	lastByNIC := make(map[domain.NICID]domain.MeterSource)
	overlappingNICs := make(map[domain.NICID]struct{})
	for rows.Next() {
		source, err := scanMeterSource(rows)
		if err != nil {
			return 0, 0, err
		}
		if previous, ok := lastByNIC[source.NICID]; ok &&
			(previous.EndedAt == nil || source.StartedAt.Before(*previous.EndedAt)) {
			overlappingNICs[source.NICID] = struct{}{}
		}
		lastByNIC[source.NICID] = source
		sources = append(sources, source)
	}
	if err := rows.Err(); err != nil {
		return 0, 0, err
	}

	var totalIngress, totalEgress domain.Bytes
	for _, source := range sources {
		if _, overlaps := overlappingNICs[source.NICID]; overlaps {
			continue
		}
		start := cycle.StartedAt
		if source.StartedAt.After(start) {
			start = source.StartedAt
		}
		end := cycle.EndsAt
		if source.EndedAt != nil && source.EndedAt.Before(end) {
			end = *source.EndedAt
		}
		aggregate, err := tx.aggregateMeterSource(ctx, source.ID, start, end)
		if err != nil {
			return 0, 0, err
		}
		if aggregate.firstSequence == 0 {
			continue
		}
		if _, err := tx.rw.ExecContext(ctx, `INSERT INTO usage_intervals (
			id, cycle_id, source_id, started_at, ended_at, first_sequence,
			last_sequence, ingress_bytes, egress_bytes, completeness, created_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, 'complete', ?)`,
			fmt.Sprintf("%s:%s:%d:%d", cycle.ID, source.ID, aggregate.firstSequence, aggregate.lastSequence),
			cycle.ID, source.ID, databaseTime(aggregate.startedAt), databaseTime(aggregate.endedAt),
			aggregate.firstSequence, aggregate.lastSequence, dbBytes(aggregate.ingress),
			dbBytes(aggregate.egress), databaseTime(tx.now)); err != nil {
			return 0, 0, dbError(err)
		}
		totalIngress, err = addBytes(totalIngress, aggregate.ingress)
		if err != nil {
			return 0, 0, err
		}
		totalEgress, err = addBytes(totalEgress, aggregate.egress)
		if err != nil {
			return 0, 0, err
		}
	}
	return totalIngress, totalEgress, nil
}

type meterAggregate struct {
	ingress       domain.Bytes
	egress        domain.Bytes
	firstSequence uint64
	lastSequence  uint64
	startedAt     time.Time
	endedAt       time.Time
}

func (tx *PlatformTx) aggregateMeterSource(ctx context.Context, sourceID domain.MeterSourceID, start, end time.Time) (meterAggregate, error) {
	rows, err := tx.rw.QueryContext(ctx, `SELECT
		host_id, installation_id, sequence, source_id, counter_epoch,
		observed_at, monotonic_nanos, ingress_bytes, egress_bytes, boundary,
		boundary_at, record_version, checksum
		FROM usage_records WHERE source_id = ? AND observed_at >= ? AND observed_at <= ?
		ORDER BY sequence`, sourceID, databaseTime(start), databaseTime(end.Add(usageBoundaryWindow)))
	if err != nil {
		return meterAggregate{}, err
	}
	defer rows.Close()

	// Prefer exact cycle boundaries. Otherwise use the first and last observed counters inside the interval.
	var first, last domain.UsageRecord
	var startedAt, endedAt time.Time
	for rows.Next() {
		record, err := scanUsageRecord(rows)
		if err != nil {
			return meterAggregate{}, err
		}
		if first.Sequence == 0 && record.ObservedAt.Before(end) {
			first, startedAt = record, record.ObservedAt
		}
		if record.BoundaryAt != nil {
			if record.BoundaryAt.Equal(start) &&
				(record.Boundary == domain.CounterBoundarySourceStart || record.Boundary == domain.CounterBoundaryCycle) {
				first, startedAt = record, start
			}
			if record.BoundaryAt.Equal(end) &&
				(record.Boundary == domain.CounterBoundaryCycle || terminalCounterBoundary(record.Boundary)) {
				last, endedAt = record, end
				break
			}
		}
		if !record.ObservedAt.After(end) {
			last, endedAt = record, record.ObservedAt
		}
	}
	if err := rows.Err(); err != nil {
		return meterAggregate{}, err
	}
	if first.Sequence == 0 || last.Sequence <= first.Sequence || !endedAt.After(startedAt) {
		return meterAggregate{}, nil
	}
	return meterAggregate{
		ingress: last.IngressBytes - first.IngressBytes, egress: last.EgressBytes - first.EgressBytes,
		firstSequence: first.Sequence, lastSequence: last.Sequence, startedAt: startedAt, endedAt: endedAt,
	}, nil
}

func (tx *PlatformTx) finalizeUsageCycle(ctx context.Context, cycle domain.UsageCycle,
	actor domain.PrincipalRef, requestID string) (domain.UsageCycle, error) {
	cycleID := cycle.ID
	var existing int
	if err := tx.rw.QueryRowContext(ctx, `SELECT COUNT(*) FROM usage_line_items WHERE cycle_id = ?`, cycleID).Scan(&existing); err != nil {
		return domain.UsageCycle{}, err
	}
	if existing != 0 {
		return domain.UsageCycle{}, fmt.Errorf("%w: Usage Cycle already has usage lines", ErrConflict)
	}
	included := cycle.CountedBytes
	if cycle.IncludedBytes != 0 {
		included = min(cycle.CountedBytes, cycle.IncludedBytes)
	}
	if included > 0 {
		if err := tx.insertUsageLine(ctx, cycleID, "included", included); err != nil {
			return domain.UsageCycle{}, err
		}
	}
	if cycle.OverageBytes > 0 {
		if err := tx.insertUsageLine(ctx, cycleID, "overage", cycle.OverageBytes); err != nil {
			return domain.UsageCycle{}, err
		}
	}
	result, err := tx.rw.ExecContext(ctx, `UPDATE usage_cycles SET state = 'finalized', finalized_at = ?
		WHERE id = ? AND state = 'ready'`, tx.now, cycleID)
	if err != nil {
		return domain.UsageCycle{}, dbError(err)
	}
	if err := requireChanged(result); err != nil {
		return domain.UsageCycle{}, fmt.Errorf("%w: Usage Cycle state changed", ErrConflict)
	}
	finalized, err := tx.getUsageCycle(ctx, cycleID)
	if err != nil {
		return domain.UsageCycle{}, err
	}
	after, err := json.Marshal(map[string]any{
		"state": finalized.State, "counted_bytes": finalized.CountedBytes,
		"overage_bytes": finalized.OverageBytes,
	})
	if err != nil {
		return domain.UsageCycle{}, err
	}
	if _, err := tx.appendAudit(ctx, AuditCreate{
		RequestID: requestID, Actor: actor, Action: "usage.finalize",
		Resource: domain.ResourceRef{Kind: domain.ResourceKindUsageCycle, ID: cycleID},
		ServerID: cycle.ServerID, After: after, Result: domain.AuditSucceeded,
	}); err != nil {
		return domain.UsageCycle{}, err
	}
	if _, err := tx.appendOutbox(ctx, "usage.finalized", "usage_cycle", cycleID, after); err != nil {
		return domain.UsageCycle{}, err
	}

	return finalized, nil
}

func (tx *PlatformTx) insertUsageLine(ctx context.Context, cycleID, kind string, quantity domain.Bytes) error {
	id, err := newID("usage-line")
	if err != nil {
		return err
	}
	_, err = tx.rw.ExecContext(ctx, `INSERT INTO usage_line_items (
		id, cycle_id, kind, quantity_bytes, created_at
	) VALUES (?, ?, ?, ?, ?)`, id, cycleID, kind, dbBytes(quantity), databaseTime(tx.now))
	return dbError(err)
}
