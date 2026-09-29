package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"time"

	"github.com/Ithildur/virtoka/internal/domain"
)

// GetUsageCycle returns one traffic usage aggregate.
func (s *Platform) GetUsageCycle(ctx context.Context, id string) (domain.UsageCycle, error) {
	return getUsageCycle(ctx, s.db, id)
}

// GetUsageCycleDetail returns a consistent snapshot of the cycle and all its
// immutable lines and append-only adjustments, without expanding raw counters.
func (s *Platform) GetUsageCycleDetail(ctx context.Context, id string) (domain.UsageCycleDetail, error) {
	tx, err := s.db.begin(ctx, &sql.TxOptions{ReadOnly: true, Isolation: sql.LevelRepeatableRead})
	if err != nil {
		return domain.UsageCycleDetail{}, err
	}
	defer rollback(tx)
	cycle, err := getUsageCycle(ctx, tx, id)
	if err != nil {
		return domain.UsageCycleDetail{}, err
	}
	lines, err := listUsageLineItems(ctx, tx, id)
	if err != nil {
		return domain.UsageCycleDetail{}, err
	}
	adjustments, err := listUsageAdjustments(ctx, tx, id)
	if err != nil {
		return domain.UsageCycleDetail{}, err
	}
	if err := tx.Commit(); err != nil {
		return domain.UsageCycleDetail{}, err
	}
	return domain.UsageCycleDetail{Cycle: cycle, LineItems: lines, Adjustments: adjustments}, nil
}

// GetUsageCycleEvidence returns a bounded operator evidence slice. Detailed
// raw reads are intentionally limited to one day; older ranges use immutable
// daily rollups plus the retained exact lifecycle and cycle boundaries.
func (s *Platform) GetUsageCycleEvidence(ctx context.Context, id, resolution string,
	from, through time.Time) (domain.UsageCycleEvidence, error) {
	cycle, err := getUsageCycle(ctx, s.db, id)
	if err != nil {
		return domain.UsageCycleEvidence{}, err
	}
	from, through = from.UTC(), through.UTC()
	maximumRange := 370 * 24 * time.Hour
	if resolution == "raw" {
		maximumRange = 24 * time.Hour
	}
	if (resolution != "raw" && resolution != "day") || from.IsZero() ||
		!through.After(from) || through.Sub(from) > maximumRange || from.Before(cycle.StartedAt) ||
		through.After(cycle.EndsAt.Add(usageBoundaryWindow)) {
		return domain.UsageCycleEvidence{}, fmt.Errorf("%w: Usage evidence range is invalid", ErrInvalid)
	}
	evidence := domain.UsageCycleEvidence{CycleID: id, Resolution: resolution,
		From: from, Through: through, Raw: []domain.UsageRecordEvidence{},
		Rollups: []domain.UsageRollupEvidence{}, Intervals: []domain.UsageIntervalEvidence{},
		Boundaries: []domain.UsageRecordEvidence{}}
	if resolution == "raw" {
		evidence.Raw, err = listUsageEvidenceRecords(ctx, s.db, cycle.ServerID,
			from, through, false, 5_000)
		return evidence, err
	}
	intervalRows, err := s.db.QueryContext(ctx, `SELECT nic.device_index, host.name,
		interval.started_at, interval.ended_at, interval.ingress_bytes, interval.egress_bytes,
		interval.first_sequence, interval.last_sequence, interval.completeness
		FROM usage_intervals interval
		JOIN meter_sources source ON source.id = interval.source_id
		JOIN server_nics nic ON nic.id = source.nic_id
		JOIN hosts host ON host.id = source.host_id
		WHERE interval.cycle_id = ? AND interval.started_at >= ? AND interval.ended_at <= ?
		ORDER BY interval.started_at, nic.device_index, interval.source_id LIMIT 4097`,
		cycle.ID, databaseTime(from), databaseTime(through))
	if err != nil {
		return domain.UsageCycleEvidence{}, err
	}
	for intervalRows.Next() {
		if len(evidence.Intervals) == 4_096 {
			_ = intervalRows.Close()
			return domain.UsageCycleEvidence{}, fmt.Errorf("%w: Usage evidence range is too large", ErrInvalid)
		}
		var item domain.UsageIntervalEvidence
		var started, ended time.Time
		var ingressRaw, egressRaw databaseBytes
		if err := intervalRows.Scan(&item.NICIndex, &item.HostName, &started, &ended,
			&ingressRaw, &egressRaw, &item.FirstSequence, &item.LastSequence,
			&item.Completeness); err != nil {
			_ = intervalRows.Close()
			return domain.UsageCycleEvidence{}, err
		}
		if item.StartedAt, err = readTime(started); err != nil {
			_ = intervalRows.Close()
			return domain.UsageCycleEvidence{}, err
		}
		if item.EndedAt, err = readTime(ended); err != nil {
			_ = intervalRows.Close()
			return domain.UsageCycleEvidence{}, err
		}
		if item.IngressBytes, err = readDBBytes(ingressRaw); err != nil {
			_ = intervalRows.Close()
			return domain.UsageCycleEvidence{}, err
		}
		if item.EgressBytes, err = readDBBytes(egressRaw); err != nil {
			_ = intervalRows.Close()
			return domain.UsageCycleEvidence{}, err
		}
		evidence.Intervals = append(evidence.Intervals, item)
	}
	if err := intervalRows.Err(); err != nil {
		_ = intervalRows.Close()
		return domain.UsageCycleEvidence{}, err
	}
	if err := intervalRows.Close(); err != nil {
		return domain.UsageCycleEvidence{}, err
	}
	dayStart := from.Truncate(24 * time.Hour)
	if !from.Equal(dayStart) {
		dayStart = dayStart.Add(24 * time.Hour)
	}
	dayEnd := through.Truncate(24 * time.Hour)
	if dayEnd.After(dayStart) {
		rows, err := s.db.QueryContext(ctx, `SELECT rollup.source_id, source.nic_id, nic.device_index,
		source.host_id, host.name,
		rollup.bucket_at, rollup.ingress_bytes, rollup.egress_bytes,
		rollup.first_sequence, rollup.last_sequence, rollup.completeness, rollup.checksum
		FROM usage_rollups rollup
		JOIN meter_sources source ON source.id = rollup.source_id
		JOIN server_nics nic ON nic.id = source.nic_id
		JOIN hosts host ON host.id = source.host_id
		WHERE source.server_id = ? AND source.counts_toward_allowance = TRUE
		  AND rollup.resolution = 'day' AND rollup.bucket_at >= ? AND rollup.bucket_at < ?
		ORDER BY rollup.bucket_at, rollup.source_id LIMIT 5001`, cycle.ServerID,
			databaseTime(dayStart), databaseTime(dayEnd))
		if err != nil {
			return domain.UsageCycleEvidence{}, err
		}
		for rows.Next() {
			if len(evidence.Rollups) == 5_000 {
				_ = rows.Close()
				return domain.UsageCycleEvidence{}, fmt.Errorf("%w: Usage evidence range is too large", ErrInvalid)
			}
			var item domain.UsageRollupEvidence
			var bucket time.Time
			var ingressRaw, egressRaw databaseBytes
			if err := rows.Scan(&item.SourceID, &item.NICID, &item.NICIndex,
				&item.HostID, &item.HostName, &bucket,
				&ingressRaw, &egressRaw, &item.FirstSequence, &item.LastSequence,
				&item.Completeness, &item.Checksum); err != nil {
				_ = rows.Close()
				return domain.UsageCycleEvidence{}, err
			}
			item.Resolution = "day"
			if item.BucketAt, err = readTime(bucket); err != nil {
				_ = rows.Close()
				return domain.UsageCycleEvidence{}, err
			}
			if item.IngressBytes, err = readDBBytes(ingressRaw); err != nil {
				_ = rows.Close()
				return domain.UsageCycleEvidence{}, err
			}
			if item.EgressBytes, err = readDBBytes(egressRaw); err != nil {
				_ = rows.Close()
				return domain.UsageCycleEvidence{}, err
			}
			if item.Checksum != usageRollupChecksum(item.SourceID, item.Resolution,
				item.BucketAt, item.IngressBytes, item.EgressBytes, item.FirstSequence,
				item.LastSequence, item.Completeness) {
				_ = rows.Close()
				return domain.UsageCycleEvidence{}, fmt.Errorf("stored Usage rollup checksum does not match")
			}
			evidence.Rollups = append(evidence.Rollups, item)
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return domain.UsageCycleEvidence{}, err
		}
		if err := rows.Close(); err != nil {
			return domain.UsageCycleEvidence{}, err
		}
	}
	evidence.Boundaries, err = listUsageEvidenceRecords(ctx, s.db, cycle.ServerID,
		from, through, true, 4_096)
	return evidence, err
}

func listUsageEvidenceRecords(ctx context.Context, queryer sqlRowsQueryer,
	serverID domain.ServerID, from, through time.Time, boundariesOnly bool,
	limit int) ([]domain.UsageRecordEvidence, error) {
	boundaryClause := ""
	if boundariesOnly {
		boundaryClause = " AND record.boundary <> ''"
	}
	rows, err := queryer.QueryContext(ctx, `SELECT record.host_id, record.installation_id,
		record.sequence, record.source_id, record.counter_epoch, record.observed_at,
		record.monotonic_nanos, record.ingress_bytes, record.egress_bytes,
		record.boundary, record.boundary_at, record.record_version, record.checksum,
		nic.device_index, host.name
		FROM usage_records record
		JOIN meter_sources source ON source.id = record.source_id
		JOIN server_nics nic ON nic.id = source.nic_id
		JOIN hosts host ON host.id = source.host_id
		WHERE source.server_id = ? AND source.counts_toward_allowance = TRUE
		  AND record.observed_at >= ? AND record.observed_at < ?`+boundaryClause+`
		ORDER BY record.observed_at, record.host_id, record.installation_id, record.sequence
		LIMIT ?`, serverID, databaseTime(from), databaseTime(through), limit+1)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	records := make([]domain.UsageRecordEvidence, 0, limit)
	for rows.Next() {
		if len(records) == limit {
			return nil, fmt.Errorf("%w: Usage evidence range is too large", ErrInvalid)
		}
		record, err := scanUsageRecordEvidence(rows)
		if err != nil {
			return nil, err
		}
		expected, err := record.UsageRecord.ExpectedChecksum()
		if err != nil || expected != record.Checksum {
			return nil, fmt.Errorf("stored Usage record checksum does not match")
		}
		records = append(records, record)
	}
	return records, rows.Err()
}

func listUsageLineItems(ctx context.Context, queryer sqlRowsQueryer, cycleID string) ([]domain.UsageLineItem, error) {
	rows, err := queryer.QueryContext(ctx, `SELECT id, cycle_id, kind, quantity_sign,
		quantity_bytes, COALESCE(adjustment_id, ''), created_at
		FROM usage_line_items WHERE cycle_id = ? ORDER BY created_at, id`, cycleID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := make([]domain.UsageLineItem, 0)
	for rows.Next() {
		var item domain.UsageLineItem
		var sign int
		var quantity databaseBytes
		var createdAt time.Time
		if err := rows.Scan(&item.ID, &item.CycleID, &item.Kind, &sign, &quantity,
			&item.AdjustmentID, &createdAt); err != nil {
			return nil, err
		}
		item.Quantity, err = scanSignedBytes(sign, quantity)
		if err != nil {
			return nil, err
		}
		item.CreatedAt, err = readTime(createdAt)
		if err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return items, rows.Err()
}

func listUsageAdjustments(ctx context.Context, queryer sqlRowsQueryer, cycleID string) ([]domain.UsageAdjustment, error) {
	rows, err := queryer.QueryContext(ctx, `SELECT id, cycle_id, referenced_host_id,
		referenced_installation_id, referenced_sequence, ingress_bytes_sign, ingress_bytes_magnitude,
		egress_bytes_sign, egress_bytes_magnitude, actor_kind, actor_id,
		reason, created_at FROM usage_adjustments WHERE cycle_id = ? ORDER BY created_at, id`, cycleID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := make([]domain.UsageAdjustment, 0)
	for rows.Next() {
		var item domain.UsageAdjustment
		var refHost, refSequence sql.NullInt64
		var refInstallation sql.NullString
		var ingressSign, egressSign int
		var ingressRaw, egressRaw databaseBytes
		var createdAt time.Time
		if err := rows.Scan(&item.ID, &item.CycleID, &refHost, &refInstallation,
			&refSequence, &ingressSign, &ingressRaw, &egressSign, &egressRaw,
			&item.Actor.Kind, &item.Actor.ID, &item.Reason, &createdAt); err != nil {
			return nil, err
		}
		if refHost.Valid || refInstallation.Valid || refSequence.Valid {
			if !refHost.Valid || !refInstallation.Valid || !refSequence.Valid || refHost.Int64 <= 0 || refSequence.Int64 <= 0 {
				return nil, fmt.Errorf("stored Usage adjustment reference is invalid")
			}
			item.ReferencedRecord = &domain.UsageRecordRef{HostID: domain.HostID(refHost.Int64),
				InstallationID: refInstallation.String, Sequence: uint64(refSequence.Int64)}
		}
		item.IngressBytesDelta, err = scanSignedBytes(ingressSign, ingressRaw)
		if err != nil {
			return nil, err
		}
		item.EgressBytesDelta, err = scanSignedBytes(egressSign, egressRaw)
		if err != nil {
			return nil, err
		}
		item.CreatedAt, err = readTime(createdAt)
		if err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return items, rows.Err()
}

func (tx *PlatformTx) getUsageCycle(ctx context.Context, id string) (domain.UsageCycle, error) {
	return getUsageCycle(ctx, tx.rw, id)
}

// Only loss in a counted source's part of this cycle affects its completeness.
const usageCycleIncomplete = `EXISTS (
	SELECT 1 FROM meter_sources source
	WHERE source.server_id = cycle.server_id AND source.counts_toward_allowance
	  AND source.started_at < cycle.ends_at AND (source.ended_at IS NULL OR source.ended_at > cycle.started_at)
	  AND (
		(source.end_state = 'incomplete' AND source.ended_at <= cycle.ends_at)
		OR EXISTS (
			SELECT 1 FROM usage_rejections rejection
			WHERE rejection.source_id = source.id AND rejection.observed_at >= cycle.started_at
				AND rejection.observed_at < cycle.ends_at
		)
		OR EXISTS (
			SELECT 1 FROM usage_gaps gap
			WHERE gap.host_id = source.host_id AND gap.installation_id = source.installation_id
				AND gap.resolved_at IS NULL
				AND (gap.observed_after IS NULL OR gap.observed_after < LEAST(source.ended_at, cycle.ends_at))
				AND gap.observed_before > GREATEST(source.started_at, cycle.started_at)
		)
	  )
)`

const usageCycleSelect = `SELECT
	cycle.id, cycle.server_id, cycle.owner_id, cycle.plan_revision_id, cycle.entitlement_id,
	cycle.policy_host_id, cycle.traffic_policy_revision,
	cycle.started_at, cycle.scheduled_end_at, cycle.ends_at, cycle.cycle_months, cycle.direction,
	cycle.state, cycle.ingress_bytes, cycle.egress_bytes,
	cycle.counted_bytes, cycle.included_bytes, cycle.warning_thresholds_json, cycle.enforcement,
	cycle.enforcement_rate_kbps, cycle.overage_bytes,
	cycle.quota_binding_generation, cycle.quota_counted_bytes, cycle.quota_reached_thresholds_json,
	cycle.quota_active_sources, cycle.quota_enforced, cycle.quota_observed_at, cycle.quota_applied_at,
	cycle.quota_error_code, cycle.finalized_at,
	server.name, owner.last_name, plan.name, revision.revision_number, policy_host.name
	FROM usage_cycles cycle`

const usageCycleDetails = `
	JOIN servers server ON server.id = cycle.server_id
	JOIN users owner ON owner.id = cycle.owner_id
	JOIN plan_revisions revision ON revision.id = cycle.plan_revision_id
	JOIN plans plan ON plan.id = revision.plan_id
	JOIN hosts policy_host ON policy_host.id = cycle.policy_host_id`

func getUsageCycle(ctx context.Context, queryer sqlQueryer, id string) (domain.UsageCycle, error) {
	cycle, err := scanUsageCycle(queryer.QueryRowContext(ctx, usageCycleSelect+usageCycleDetails+` WHERE cycle.id = ?`, id))
	if errorsIsNoRows(err) {
		return domain.UsageCycle{}, ErrNotFound
	}
	return cycle, err
}

func scanUsageCycle(source scanner) (domain.UsageCycle, error) {
	var cycle domain.UsageCycle
	var startedAt, scheduledEndAt, endsAt time.Time
	var ingressRaw, egressRaw, countedRaw, includedRaw, overageRaw, quotaCountedRaw databaseBytes
	var warningThresholdsRaw, quotaThresholdsRaw string
	var quotaObservedAt, quotaAppliedAt, finalizedAt sql.NullTime
	if err := source.Scan(
		&cycle.ID, &cycle.ServerID, &cycle.OwnerID, &cycle.PlanRevisionID,
		&cycle.EntitlementID, &cycle.TrafficPolicyHostID, &cycle.TrafficPolicyRevision,
		&startedAt, &scheduledEndAt, &endsAt,
		&cycle.CycleMonths, &cycle.Direction, &cycle.State,
		&ingressRaw, &egressRaw, &countedRaw, &includedRaw,
		&warningThresholdsRaw, &cycle.Enforcement, &cycle.EnforcementRateKbps, &overageRaw,
		&cycle.QuotaBindingGeneration, &quotaCountedRaw, &quotaThresholdsRaw,
		&cycle.QuotaActiveSources, &cycle.QuotaEnforced, &quotaObservedAt, &quotaAppliedAt,
		&cycle.QuotaErrorCode, &finalizedAt, &cycle.ServerName, &cycle.OwnerName,
		&cycle.PlanName, &cycle.PlanRevisionNumber, &cycle.TrafficPolicyHostName,
	); err != nil {
		return domain.UsageCycle{}, err
	}
	var err error
	cycle.StartedAt, err = readTime(startedAt)
	if err != nil {
		return domain.UsageCycle{}, err
	}
	cycle.ScheduledEndAt, err = readTime(scheduledEndAt)
	if err != nil {
		return domain.UsageCycle{}, err
	}
	cycle.EndsAt, err = readTime(endsAt)
	if err != nil {
		return domain.UsageCycle{}, err
	}
	cycle.IngressBytes, err = readDBBytes(ingressRaw)
	if err != nil {
		return domain.UsageCycle{}, err
	}
	cycle.EgressBytes, err = readDBBytes(egressRaw)
	if err != nil {
		return domain.UsageCycle{}, err
	}
	cycle.CountedBytes, err = readDBBytes(countedRaw)
	if err != nil {
		return domain.UsageCycle{}, err
	}
	cycle.IncludedBytes, err = readDBBytes(includedRaw)
	if err != nil {
		return domain.UsageCycle{}, err
	}
	cycle.OverageBytes, err = readDBBytes(overageRaw)
	if err != nil {
		return domain.UsageCycle{}, err
	}
	cycle.QuotaCountedBytes, err = readDBBytes(quotaCountedRaw)
	if err != nil {
		return domain.UsageCycle{}, err
	}
	if err := json.Unmarshal([]byte(quotaThresholdsRaw), &cycle.QuotaReachedThresholds); err != nil {
		return domain.UsageCycle{}, fmt.Errorf("stored Usage Cycle quota thresholds are invalid")
	}
	if err := json.Unmarshal([]byte(warningThresholdsRaw), &cycle.WarningThresholdsBasisPoints); err != nil {
		return domain.UsageCycle{}, fmt.Errorf("stored Usage Cycle warning thresholds are invalid")
	}
	policy := domain.TrafficPolicy{
		Direction: cycle.Direction, WarningThresholdsBasisPoints: cycle.WarningThresholdsBasisPoints,
		Enforcement: cycle.Enforcement, EnforcementRateKbps: cycle.EnforcementRateKbps,
	}
	if cycle.CycleMonths == 0 || policy.Validate() != nil {
		return domain.UsageCycle{}, fmt.Errorf("stored Usage Cycle policy is invalid")
	}
	cycle.QuotaObservedAt, err = timePtr(quotaObservedAt)
	if err != nil {
		return domain.UsageCycle{}, err
	}
	cycle.QuotaAppliedAt, err = timePtr(quotaAppliedAt)
	if err != nil {
		return domain.UsageCycle{}, err
	}
	cycle.FinalizedAt, err = timePtr(finalizedAt)
	return cycle, err
}

func scanUsageRecordEvidence(scanner scanner) (domain.UsageRecordEvidence, error) {
	var evidence domain.UsageRecordEvidence
	record, err := scanUsageRecord(scanner, &evidence.NICIndex, &evidence.HostName)
	if err != nil {
		return domain.UsageRecordEvidence{}, err
	}
	evidence.UsageRecord = record
	return evidence, nil
}

func scanUsageRecord(scanner scanner, trailing ...any) (domain.UsageRecord, error) {
	var record domain.UsageRecord
	var observed time.Time
	var monotonicRaw, ingressRaw, egressRaw databaseBytes
	var boundaryAt sql.NullTime
	destinations := []any{
		&record.HostID, &record.InstallationID, &record.Sequence, &record.SourceID,
		&record.CounterEpoch, &observed, &monotonicRaw, &ingressRaw, &egressRaw,
		&record.Boundary, &boundaryAt, &record.RecordVersion, &record.Checksum,
	}
	destinations = append(destinations, trailing...)
	if err := scanner.Scan(destinations...); err != nil {
		return domain.UsageRecord{}, err
	}
	var err error
	record.ObservedAt, err = readTime(observed)
	if err != nil {
		return domain.UsageRecord{}, err
	}
	monotonic, err := readDBBytes(monotonicRaw)
	if err != nil {
		return domain.UsageRecord{}, err
	}
	record.MonotonicNanos = uint64(monotonic)
	record.IngressBytes, err = readDBBytes(ingressRaw)
	if err != nil {
		return domain.UsageRecord{}, err
	}
	record.EgressBytes, err = readDBBytes(egressRaw)
	if err != nil {
		return domain.UsageRecord{}, err
	}
	record.BoundaryAt, err = timePtr(boundaryAt)
	return record, err
}
