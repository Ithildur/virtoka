package store

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"fmt"
	"slices"
	"time"

	"github.com/Ithildur/virtoka/internal/domain"
)

const (
	usageDaysPerBatch                = 128
	maximumUsageDaysPerRetentionPass = 1024
	usageCyclesPerBatch              = 25
)

// RunRetention removes only application-owned expired detail and usage facts
// proven safe to compact. Timescale policies own metric retention.
func (s *Platform) RunRetention(ctx context.Context) error {
	settings, err := s.retentionSettings(ctx)
	if err != nil {
		return err
	}
	cutoff := time.Now().UTC().AddDate(0, 0, -int(settings.usageRawDays)).Truncate(24 * time.Hour)
	if err := s.compactUsage(ctx, cutoff); err != nil {
		return err
	}
	err = s.Write(ctx, func(tx *PlatformTx) error {
		chunks, err := tx.dropSafeUsageChunks(ctx, cutoff)
		if err != nil {
			return err
		}
		if chunks > 0 {
			return tx.auditUsageRollups(ctx, nil, 0, chunks)
		}
		return nil
	})
	if err != nil {
		return err
	}
	cycleCutoff := time.Now().UTC().AddDate(0, 0, -int(settings.usageCycleDays))
	for more := true; more; {
		err := s.Write(ctx, func(tx *PlatformTx) error {
			usageCycles, err := tx.purgeExpiredUsageCycles(ctx, cycleCutoff)
			if err != nil {
				return err
			}
			more = len(usageCycles.Cycles) == usageCyclesPerBatch
			if len(usageCycles.Cycles) == 0 {
				return nil
			}
			requestID, err := newID("retention")
			if err != nil {
				return err
			}
			before, err := json.Marshal(map[string]any{"cycles": usageCycles.Cycles})
			if err != nil {
				return err
			}
			after, err := json.Marshal(map[string]any{
				"deleted_cycles":         len(usageCycles.Cycles),
				"deleted_cycle_sources":  usageCycles.Sources,
				"deleted_boundary_plans": usageCycles.BoundaryPlans,
				"deleted_intervals":      usageCycles.Intervals,
				"deleted_line_items":     usageCycles.LineItems,
				"deleted_adjustments":    usageCycles.Adjustments,
			})
			if err != nil {
				return err
			}
			_, err = tx.AppendAudit(ctx, AuditCreate{
				RequestID: requestID,
				Actor:     domain.PrincipalRef{Kind: domain.PrincipalKindSystem, ID: "retention"},
				Action:    "usage.retention.purge_cycles",
				Resource:  domain.ResourceRef{Kind: domain.ResourceKindUsageLedger, ID: "global"},
				Before:    before,
				After:     after,
				Result:    domain.AuditSucceeded,
			})
			return err
		})
		if err != nil {
			return err
		}
	}
	err = s.Write(ctx, func(tx *PlatformTx) error {
		if _, err := tx.rw.ExecContext(ctx, `DELETE FROM usage_rollups
			WHERE resolution = 'hour' AND bucket_at < ?`, hourlyUsageCutoff(tx.now)); err != nil {
			return err
		}
		// Daily rollups mark compacted UTC days and back retained billing intervals.
		if _, err := tx.rw.ExecContext(ctx, `DELETE FROM usage_rollups
			WHERE resolution = 'day' AND bucket_at < ?
			  AND bucket_at < COALESCE((SELECT date_trunc('day', min(observed_at), 'UTC') FROM usage_records), 'infinity')
			  AND NOT EXISTS (
				SELECT 1 FROM usage_intervals interval
				WHERE interval.source_id = usage_rollups.source_id
				  AND interval.first_sequence <= usage_rollups.last_sequence
				  AND interval.last_sequence >= usage_rollups.first_sequence
			)`, tx.now.Truncate(24*time.Hour).AddDate(-7, 0, 0)); err != nil {
			return err
		}
		if _, err := tx.rw.ExecContext(ctx, `DELETE FROM usage_counter_anchors
			WHERE source_id IN (SELECT id FROM meter_sources WHERE ended_at IS NOT NULL)
			  AND NOT EXISTS (
				SELECT 1 FROM usage_records record
				WHERE record.source_id = usage_counter_anchors.source_id
			  )`); err != nil {
			return err
		}
		if _, err := tx.rw.ExecContext(ctx, `WITH expired AS (
			UPDATE operations SET history_expired_at = ?
			WHERE history_expired_at IS NULL AND state IN ('succeeded', 'failed', 'cancelled')
			  AND finished_at < ?
			RETURNING id
		) DELETE FROM operation_steps USING expired WHERE operation_id = expired.id`,
			tx.now, tx.now.AddDate(0, 0, -int(settings.operationDays))); err != nil {
			return err
		}
		if _, err := tx.rw.ExecContext(ctx, `DELETE FROM web_sessions WHERE expires_at <= ?`, tx.now); err != nil {
			return err
		}
		if _, err := tx.rw.ExecContext(ctx, `DELETE FROM idempotency_records
			WHERE expires_at <= ? AND operation_id IN (
				SELECT id FROM operations WHERE state IN ('succeeded', 'failed', 'cancelled')
			)`, databaseTime(tx.now)); err != nil {
			return err
		}
		if _, err := tx.rw.ExecContext(ctx, `DELETE FROM command_receipts
			WHERE expires_at <= ?`, databaseTime(tx.now)); err != nil {
			return err
		}
		if err := tx.expireOperationSecrets(ctx); err != nil {
			return err
		}
		notificationCutoff := databaseTime(tx.now.AddDate(0, 0, -int(settings.notificationDays)))
		_, err := tx.rw.ExecContext(ctx, `DELETE FROM outbox_events
			WHERE state IN ('delivered', 'failed') AND created_at < ?`, notificationCutoff)
		return err
	})
	if err != nil {
		return err
	}
	return s.pruneServerCredentials(ctx)
}

// Find the backlog once, outside the writer. Each batch commits its anchors,
// rollups and audit together before admitting the next business transaction.
func (s *Platform) compactUsage(ctx context.Context, cutoff time.Time) error {
	rows, err := s.db.QueryContext(ctx, `SELECT source_id, day FROM (
		SELECT DISTINCT source_id, date_trunc('day', observed_at, 'UTC') AS day
		FROM usage_records WHERE observed_at < ?
	) candidate
	WHERE NOT EXISTS (
		SELECT 1 FROM usage_rollups u WHERE u.source_id = candidate.source_id
			AND u.resolution = 'day' AND u.bucket_at = candidate.day
	)
	ORDER BY day, source_id LIMIT ?`, cutoff, maximumUsageDaysPerRetentionPass)
	if err != nil {
		return err
	}
	defer rows.Close()
	var days []usageDayCandidate
	for rows.Next() {
		var d usageDayCandidate
		if err := rows.Scan(&d.sourceID, &d.day); err != nil {
			return err
		}
		days = append(days, d)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for batch := range slices.Chunk(days, usageDaysPerBatch) {
		err := s.Write(ctx, func(tx *PlatformTx) error {
			facts, err := tx.rollupUsage(ctx, batch)
			if err != nil {
				return err
			}
			var hours int64
			for _, fact := range facts {
				hours += fact.HourlyRollups
			}
			return tx.auditUsageRollups(ctx, facts, hours, 0)
		})
		if err != nil {
			return err
		}
	}
	return nil
}

func (tx *PlatformTx) auditUsageRollups(ctx context.Context, facts []usageRetentionFact, hours, chunks int64) error {
	requestID, err := newID("retention")
	if err != nil {
		return err
	}
	raw, err := json.Marshal(facts)
	if err != nil {
		return err
	}
	digest := sha256.Sum256(raw)
	var first, last *usageRetentionFact
	if len(facts) != 0 {
		first, last = &facts[0], &facts[len(facts)-1]
	}
	after, err := json.Marshal(map[string]any{
		"source_days": len(facts), "first": first, "last": last,
		"facts_digest": fmt.Sprintf("sha256:%x", digest), "dropped_chunks": chunks,
		"hourly_rollups": hours,
		"daily_rollups":  len(facts),
	})
	if err != nil {
		return err
	}
	_, err = tx.AppendAudit(ctx, AuditCreate{
		RequestID: requestID,
		Actor:     domain.PrincipalRef{Kind: domain.PrincipalKindSystem, ID: "retention"},
		Action:    "usage.retention.rollup",
		Resource:  domain.ResourceRef{Kind: domain.ResourceKindUsageLedger, ID: "global"},
		After:     after,
		Result:    domain.AuditSucceeded,
	})
	return err
}

type retentionSettings struct {
	operationDays    uint64
	notificationDays uint64
	usageRawDays     uint64
	usageCycleDays   uint64
}

func (s *Platform) retentionSettings(ctx context.Context) (retentionSettings, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT key, value_json FROM system_settings WHERE key IN (
		'operation_retention_days', 'notification_retention_days',
		'usage_raw_retention_days', 'usage_cycle_retention_days'
	)`)
	if err != nil {
		return retentionSettings{}, err
	}
	defer rows.Close()
	values := make(map[string]uint64, 4)
	for rows.Next() {
		var key, raw string
		var value uint64
		if err := rows.Scan(&key, &raw); err != nil {
			return retentionSettings{}, err
		}
		if err := json.Unmarshal([]byte(raw), &value); err != nil || !validSettingValue(key, value) {
			return retentionSettings{}, fmt.Errorf("stored retention setting %q is invalid", key)
		}
		values[key] = value
	}
	if err := rows.Err(); err != nil {
		return retentionSettings{}, err
	}
	if len(values) != 4 {
		return retentionSettings{}, fmt.Errorf("retention settings are incomplete")
	}
	return retentionSettings{
		operationDays:    values["operation_retention_days"],
		notificationDays: values["notification_retention_days"],
		usageRawDays:     values["usage_raw_retention_days"],
		usageCycleDays:   values["usage_cycle_retention_days"],
	}, nil
}

type usageCounterPoint struct {
	sequence   uint64
	observedAt time.Time
	monotonic  domain.Bytes
	ingress    domain.Bytes
	egress     domain.Bytes
	boundary   domain.CounterBoundary
}

type usageDayCandidate struct {
	sourceID domain.MeterSourceID
	day      time.Time
}

type usageRetentionFact struct {
	SourceID      domain.MeterSourceID     `json:"source_id"`
	Day           string                   `json:"day"`
	FirstSequence uint64                   `json:"first_sequence"`
	LastSequence  uint64                   `json:"last_sequence"`
	IngressBytes  domain.Bytes             `json:"ingress_bytes"`
	EgressBytes   domain.Bytes             `json:"egress_bytes"`
	Completeness  domain.UsageCompleteness `json:"completeness"`
	HourlyRollups int64                    `json:"hourly_rollups"`
}

type usageCycleRetentionFact struct {
	ID            string          `json:"id"`
	ServerID      domain.ServerID `json:"server_id"`
	StartedAt     time.Time       `json:"started_at"`
	EndedAt       time.Time       `json:"ended_at"`
	IngressBytes  domain.Bytes    `json:"ingress_bytes"`
	EgressBytes   domain.Bytes    `json:"egress_bytes"`
	CountedBytes  domain.Bytes    `json:"counted_bytes"`
	IncludedBytes domain.Bytes    `json:"included_bytes"`
	OverageBytes  domain.Bytes    `json:"overage_bytes"`
	LineItems     int64           `json:"line_items"`
	Adjustments   int64           `json:"adjustments"`
}

type usageCycleRetentionBatch struct {
	Cycles        []usageCycleRetentionFact
	Sources       int64
	BoundaryPlans int64
	Intervals     int64
	LineItems     int64
	Adjustments   int64
}

func (tx *PlatformTx) purgeExpiredUsageCycles(ctx context.Context, cutoff time.Time) (usageCycleRetentionBatch, error) {
	rows, err := tx.rw.QueryContext(ctx, `SELECT cycle.id, cycle.server_id, cycle.started_at, cycle.ends_at,
		cycle.ingress_bytes, cycle.egress_bytes, cycle.counted_bytes, cycle.included_bytes,
		cycle.overage_bytes,
		(SELECT COUNT(*) FROM usage_line_items line WHERE line.cycle_id = cycle.id),
		(SELECT COUNT(*) FROM usage_adjustments adjustment WHERE adjustment.cycle_id = cycle.id)
		FROM usage_cycles cycle
		WHERE cycle.state = 'finalized' AND cycle.finalized_at < ?
		  AND NOT EXISTS (
			SELECT 1 FROM usage_intervals interval
			JOIN usage_records record ON record.source_id = interval.source_id
			  AND record.sequence >= interval.first_sequence AND record.sequence <= interval.last_sequence
			WHERE interval.cycle_id = cycle.id
		  )
		ORDER BY cycle.finalized_at, cycle.id LIMIT ?`, databaseTime(cutoff), usageCyclesPerBatch)
	if err != nil {
		return usageCycleRetentionBatch{}, err
	}
	batch := usageCycleRetentionBatch{Cycles: make([]usageCycleRetentionFact, 0)}
	for rows.Next() {
		var fact usageCycleRetentionFact
		var ingress, egress, counted, included, overage databaseBytes
		if err := rows.Scan(&fact.ID, &fact.ServerID, &fact.StartedAt, &fact.EndedAt,
			&ingress, &egress, &counted, &included, &overage,
			&fact.LineItems, &fact.Adjustments); err != nil {
			_ = rows.Close()
			return usageCycleRetentionBatch{}, err
		}
		targets := []*domain.Bytes{
			&fact.IngressBytes, &fact.EgressBytes, &fact.CountedBytes,
			&fact.IncludedBytes, &fact.OverageBytes,
		}
		for index, raw := range []databaseBytes{ingress, egress, counted, included, overage} {
			value, err := readDBBytes(raw)
			if err != nil {
				_ = rows.Close()
				return usageCycleRetentionBatch{}, err
			}
			*targets[index] = value
		}
		batch.Cycles = append(batch.Cycles, fact)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return usageCycleRetentionBatch{}, err
	}
	if err := rows.Close(); err != nil {
		return usageCycleRetentionBatch{}, err
	}
	if len(batch.Cycles) == 0 {
		return batch, nil
	}
	ids := make([]string, len(batch.Cycles))
	for i, fact := range batch.Cycles {
		ids[i] = fact.ID
	}
	for _, deletion := range []struct {
		query string
		count *int64
	}{
		{`DELETE FROM meter_boundary_plans WHERE cycle_id IN ?`, &batch.BoundaryPlans},
		{`DELETE FROM usage_cycle_sources WHERE cycle_id IN ?`, &batch.Sources},
		{`DELETE FROM usage_line_items WHERE cycle_id IN ?`, &batch.LineItems},
		{`DELETE FROM usage_adjustments WHERE cycle_id IN ?`, &batch.Adjustments},
		{`DELETE FROM usage_intervals WHERE cycle_id IN ?`, &batch.Intervals},
	} {
		if *deletion.count, err = execRows(ctx, tx.rw, deletion.query, ids); err != nil {
			return usageCycleRetentionBatch{}, err
		}
	}
	deleted, err := execRows(ctx, tx.rw, `DELETE FROM usage_cycles WHERE id IN ? AND state = 'finalized'`, ids)
	if err != nil {
		return usageCycleRetentionBatch{}, err
	}
	if deleted != int64(len(ids)) {
		return usageCycleRetentionBatch{}, fmt.Errorf("finalized Usage Cycle changed during retention")
	}
	return batch, nil
}

func hourlyUsageCutoff(now time.Time) time.Time {
	return now.Truncate(time.Hour).AddDate(0, 0, -90)
}

// Process the oldest source days first. The previous pass's anchor seeds lag
// for each source, including when a batch ends between two of its days.
func (tx *PlatformTx) rollupUsage(ctx context.Context, candidates []usageDayCandidate) ([]usageRetentionFact, error) {
	days := make([]any, len(candidates), len(candidates)+4)
	for i, d := range candidates {
		days[i] = []any{d.sourceID, canonicalTime(d.day)}
	}
	start, end := candidates[0].day, candidates[len(candidates)-1].day.Add(24*time.Hour)
	rows, err := tx.rw.QueryContext(ctx, `WITH days AS (
		SELECT source_id, bucket::timestamptz AS day
		FROM (VALUES `+rowPlaceholders(days)+`) AS input(source_id, bucket)
	), samples AS (
		SELECT d.day, r.source_id, r.sequence, r.observed_at, r.monotonic_nanos,
			r.ingress_bytes, r.egress_bytes, r.boundary
		FROM days d JOIN usage_records r ON r.source_id = d.source_id
			AND r.observed_at >= d.day AND r.observed_at < d.day + interval '24 hours'
		WHERE r.observed_at >= ? AND r.observed_at < ?
	), anchors AS (
		INSERT INTO usage_counter_anchors (source_id, sequence, observed_at, monotonic_nanos,
			ingress_bytes, egress_bytes, boundary, updated_at)
		SELECT DISTINCT ON (source_id) source_id, sequence, observed_at, monotonic_nanos,
			ingress_bytes, egress_bytes, boundary, ?
		FROM samples ORDER BY source_id, observed_at DESC, sequence DESC
		ON CONFLICT (source_id) DO UPDATE SET
			sequence = excluded.sequence, observed_at = excluded.observed_at,
			monotonic_nanos = excluded.monotonic_nanos, ingress_bytes = excluded.ingress_bytes,
			egress_bytes = excluded.egress_bytes, boundary = excluded.boundary, updated_at = excluded.updated_at
		WHERE excluded.observed_at > usage_counter_anchors.observed_at
	), deltas AS (
		SELECT s.source_id, s.day, date_trunc('hour', s.observed_at, 'UTC') AS hour, s.sequence,
			s.ingress_bytes - lag(s.ingress_bytes, 1, a.ingress_bytes) OVER series AS ingress,
			s.egress_bytes - lag(s.egress_bytes, 1, a.egress_bytes) OVER series AS egress,
			COALESCE(s.observed_at > lag(s.observed_at, 1, a.observed_at) OVER series
				AND s.monotonic_nanos > lag(s.monotonic_nanos, 1, a.monotonic_nanos) OVER series,
				s.boundary = 'source_start') AS valid
		FROM samples s LEFT JOIN usage_counter_anchors a ON a.source_id = s.source_id
		WINDOW series AS (PARTITION BY s.source_id ORDER BY s.observed_at, s.sequence)
	), buckets AS (
		SELECT source_id, day, hour, min(sequence) AS first_seq, max(sequence) AS last_seq,
			COALESCE(sum(ingress), 0)::bigint AS ingress, COALESCE(sum(egress), 0)::bigint AS egress,
			bool_and(valid) AND COALESCE(min(ingress) >= 0 AND min(egress) >= 0, true) AS valid
		FROM deltas GROUP BY source_id, day, ROLLUP(hour)
	)
	SELECT b.source_id, b.day, b.hour, b.first_seq, b.last_seq, b.ingress, b.egress, b.valid,
		CASE WHEN m.end_state = 'incomplete' THEN m.ended_at END
	FROM buckets b JOIN meter_sources m ON m.id = b.source_id
	WHERE b.hour IS NULL OR b.hour >= ?
	ORDER BY b.day, b.source_id, b.hour NULLS LAST`, append(days, start, end, tx.now, hourlyUsageCutoff(tx.now))...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var facts []usageRetentionFact
	var values []any
	var hours int64
	for rows.Next() {
		var fact usageRetentionFact
		var day time.Time
		var hour, incompleteAt sql.NullTime
		var ingress, egress int64
		var valid bool
		if err := rows.Scan(&fact.SourceID, &day, &hour, &fact.FirstSequence, &fact.LastSequence,
			&ingress, &egress, &valid, &incompleteAt); err != nil {
			return nil, err
		}
		if !valid {
			return nil, fmt.Errorf("usage source %s has a missing baseline or regressed counter", fact.SourceID)
		}
		fact.IngressBytes, fact.EgressBytes = domain.Bytes(ingress), domain.Bytes(egress)
		resolution, bucket, duration := "day", day.UTC(), 24*time.Hour
		if hour.Valid {
			resolution, bucket, duration = "hour", hour.Time.UTC(), time.Hour
			hours++
		}
		fact.Completeness = usageBucketCompleteness(incompleteAt.Time, bucket, duration)
		checksum := usageRollupChecksum(fact.SourceID, resolution, bucket, fact.IngressBytes,
			fact.EgressBytes, fact.FirstSequence, fact.LastSequence, fact.Completeness)
		values = append(values, []any{fact.SourceID, resolution, bucket, dbBytes(fact.IngressBytes),
			dbBytes(fact.EgressBytes), fact.FirstSequence, fact.LastSequence, fact.Completeness, checksum, tx.now})
		if !hour.Valid {
			fact.Day, fact.HourlyRollups = bucket.Format(time.DateOnly), hours
			facts = append(facts, fact)
			hours = 0
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(facts) != len(candidates) {
		return nil, fmt.Errorf("usage retention candidate disappeared")
	}
	for batch := range slices.Chunk(values, telemetryBatchSize) {
		if _, err := tx.rw.ExecContext(ctx, `INSERT INTO usage_rollups (
			source_id, resolution, bucket_at, ingress_bytes, egress_bytes,
			first_sequence, last_sequence, completeness, checksum, created_at
		) VALUES `+rowPlaceholders(batch), batch...); err != nil {
			return nil, dbError(err)
		}
	}
	return facts, nil
}

// dropSafeUsageChunks advances one global physical watermark. A chunk is
// eligible only after every source/day has an application checksum rollup and
// no open cycle or incomplete source still needs a record in that hour.
func (tx *PlatformTx) dropSafeUsageChunks(ctx context.Context, cutoff time.Time) (int64, error) {
	var unsafe sql.NullTime
	if err := tx.rw.QueryRowContext(ctx, `SELECT MIN(record.observed_at)
		FROM usage_records record
		WHERE record.observed_at < ? AND (
			NOT EXISTS (
				SELECT 1 FROM usage_rollups rollup
				WHERE rollup.source_id = record.source_id AND rollup.resolution = 'day'
				  AND rollup.bucket_at = date_trunc('day', record.observed_at, 'UTC')
			)
			OR (record.boundary <> '' AND EXISTS (
				SELECT 1 FROM meter_sources source
				JOIN usage_cycles cycle ON cycle.server_id = source.server_id
				WHERE source.id = record.source_id AND source.counts_toward_allowance AND cycle.state <> 'finalized'
				  AND record.boundary_at >= cycle.started_at
				  AND record.boundary_at <= cycle.scheduled_end_at
			))
			OR EXISTS (
				SELECT 1 FROM usage_cycle_sources projection
				JOIN usage_cycles cycle ON cycle.id = projection.cycle_id
				WHERE cycle.state <> 'finalized' AND projection.source_id = record.source_id
				  AND record.sequence IN (projection.first_sequence, projection.last_sequence)
			)
			OR EXISTS (
				SELECT 1 FROM meter_sources source
				JOIN usage_cycles cycle ON cycle.server_id = source.server_id
				JOIN usage_counter_anchors anchor ON anchor.source_id = source.id
				WHERE source.id = record.source_id AND source.end_state = 'incomplete'
				  AND source.counts_toward_allowance AND cycle.state <> 'finalized'
				  AND source.ended_at > cycle.started_at AND source.ended_at <= cycle.ends_at
				  AND record.sequence = anchor.sequence
			)
		)`, databaseTime(cutoff)).Scan(&unsafe); err != nil {
		return 0, err
	}
	watermark := cutoff
	if unsafe.Valid && unsafe.Time.Before(watermark) {
		watermark = unsafe.Time.UTC().Truncate(time.Hour)
	}
	var chunks int64
	err := tx.rw.QueryRowContext(ctx, `SELECT count(*) FROM drop_usage_chunks_before(?::timestamptz)`, watermark).Scan(&chunks)
	return chunks, err
}

func usageBucketCompleteness(incompleteAt, bucket time.Time,
	duration time.Duration) domain.UsageCompleteness {
	if incompleteAt.After(bucket) && !incompleteAt.After(bucket.Add(duration)) {
		return domain.UsageCompletenessIncomplete
	}
	return domain.UsageCompletenessComplete
}

func usageRollupChecksum(sourceID domain.MeterSourceID, resolution string, bucket time.Time,
	ingress, egress domain.Bytes, firstSequence, lastSequence uint64,
	completeness domain.UsageCompleteness) string {
	payload := fmt.Sprintf("%s\x00%s\x00%s\x00%d\x00%d\x00%d\x00%d\x00%s", sourceID, resolution,
		canonicalTime(bucket), ingress, egress, firstSequence, lastSequence, completeness)
	digest := sha256.Sum256([]byte(payload))
	return fmt.Sprintf("sha256:%x", digest)
}

func (tx *PlatformTx) usageCountersBefore(ctx context.Context, ids []domain.MeterSourceID, sequence uint64) (map[domain.MeterSourceID]usageCounterPoint, error) {
	heads, err := scanUsageCounters(tx.rw.QueryContext(ctx, `SELECT source_id, sequence, observed_at, monotonic_nanos,
		ingress_bytes, egress_bytes, boundary FROM usage_counter_heads WHERE source_id IN ?`, ids))
	if err != nil {
		return nil, err
	}
	// Only a repair inside retained history needs an earlier counter.
	for _, head := range heads {
		if head.sequence >= sequence {
			return tx.historicalUsageCounters(ctx, ids, sequence)
		}
	}
	return heads, nil
}

func (tx *PlatformTx) historicalUsageCounters(ctx context.Context, ids []domain.MeterSourceID, sequence uint64) (map[domain.MeterSourceID]usageCounterPoint, error) {
	return scanUsageCounters(tx.rw.QueryContext(ctx, `SELECT source.id, previous.*
		FROM meter_sources source
		CROSS JOIN LATERAL (
			(SELECT sequence, observed_at, monotonic_nanos, ingress_bytes, egress_bytes, boundary
			 FROM usage_records WHERE source_id = source.id AND sequence < ? ORDER BY sequence DESC LIMIT 1)
			UNION ALL
			SELECT sequence, observed_at, monotonic_nanos, ingress_bytes, egress_bytes, boundary
			FROM usage_counter_anchors WHERE source_id = source.id AND sequence < ?
			ORDER BY sequence DESC LIMIT 1
		) previous
		WHERE source.id IN ?`, sequence, sequence, ids))
}

func scanUsageCounters(rows *sql.Rows, err error) (map[domain.MeterSourceID]usageCounterPoint, error) {
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	previous := make(map[domain.MeterSourceID]usageCounterPoint)
	for rows.Next() {
		var id domain.MeterSourceID
		var point usageCounterPoint
		if err := rows.Scan(&id, &point.sequence, &point.observedAt, &point.monotonic,
			&point.ingress, &point.egress, &point.boundary); err != nil {
			return nil, err
		}
		previous[id] = point
	}
	return previous, rows.Err()
}

func execRows(ctx context.Context, executor sqlExecer, statement string, args ...any) (int64, error) {
	result, err := executor.ExecContext(ctx, statement, args...)
	if err != nil {
		return 0, dbError(err)
	}
	return result.RowsAffected()
}
