package store

import (
	"context"
	"encoding/json/v2"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/Ithildur/virtoka/internal/domain"
)

type usageCycleProjection struct {
	cycleID           string
	startedAt, endsAt time.Time
	state             domain.UsageCycleState
	direction         domain.TrafficDirection
	included          domain.Bytes
	totals            cycleTotals
	changed           bool
	sources           map[domain.MeterSourceID]*usageCycleSource
}

type cycleTotals struct {
	ID      string       `json:"id"`
	Ingress domain.Bytes `json:"ingress"`
	Egress  domain.Bytes `json:"egress"`
	Counted domain.Bytes `json:"counted"`
	Overage domain.Bytes `json:"overage"`
}

type usageCycleSource struct {
	startedAt                       time.Time
	endedAt                         *time.Time
	firstSequence, lastSequence     uint64
	baselineIngress, baselineEgress domain.Bytes
	lastIngress, lastEgress         domain.Bytes
	lastObserved                    time.Time
	state                           string
	changed                         bool
}

// Load each affected cycle and cursor once. Several NICs can feed a single
// cycle, and a single pull can contain multiple samples per NIC.
func (tx *PlatformTx) projectUsageRecords(ctx context.Context, sources map[domain.MeterSourceID]domain.MeterSource, records []domain.UsageRecord) error {
	var servers []domain.ServerID
	var ids []domain.MeterSourceID
	for _, source := range sources {
		if source.CountsTowardAllowance {
			servers = append(servers, source.ServerID)
			ids = append(ids, source.ID)
		}
	}
	if len(records) == 0 || len(servers) == 0 {
		return nil
	}
	rows, err := tx.rw.QueryContext(ctx, `SELECT id, server_id, started_at, ends_at, state,
		direction, included_bytes, ingress_bytes, egress_bytes FROM usage_cycles
		WHERE server_id IN ? AND state IN ('open', 'closing', 'ready')`, servers)
	if err != nil {
		return err
	}
	defer rows.Close()
	cycles := make(map[string]*usageCycleProjection)
	byServer := make(map[domain.ServerID][]*usageCycleProjection)
	for rows.Next() {
		var cycle usageCycleProjection
		var serverID domain.ServerID
		if err := rows.Scan(&cycle.cycleID, &serverID, &cycle.startedAt, &cycle.endsAt, &cycle.state,
			&cycle.direction, &cycle.included, &cycle.totals.Ingress, &cycle.totals.Egress); err != nil {
			return err
		}
		cycle.sources = make(map[domain.MeterSourceID]*usageCycleSource)
		cycles[cycle.cycleID] = &cycle
		byServer[serverID] = append(byServer[serverID], &cycle)
	}
	if err := rows.Err(); err != nil || len(cycles) == 0 {
		return err
	}
	if err := tx.loadUsageCursors(ctx, cycles, ids); err != nil {
		return err
	}
	for _, record := range records {
		source := sources[record.SourceID]
		if !source.CountsTowardAllowance {
			continue
		}
		for _, cycle := range byServer[source.ServerID] {
			if err := cycle.apply(source, record); err != nil {
				return err
			}
		}
	}
	return tx.saveUsageProjections(ctx, cycles)
}

func (tx *PlatformTx) loadUsageCursors(ctx context.Context, cycles map[string]*usageCycleProjection, ids []domain.MeterSourceID) error {
	rows, err := tx.rw.QueryContext(ctx, `SELECT cycle_id, source_id, started_at, first_sequence, last_sequence,
		baseline_ingress_bytes, baseline_egress_bytes, last_ingress_bytes, last_egress_bytes,
		state FROM usage_cycle_sources
		WHERE cycle_id IN ? AND source_id IN ?`, slices.Collect(maps.Keys(cycles)), ids)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var cycleID string
		var id domain.MeterSourceID
		var cursor usageCycleSource
		if err := rows.Scan(&cycleID, &id, &cursor.startedAt, &cursor.firstSequence, &cursor.lastSequence,
			&cursor.baselineIngress, &cursor.baselineEgress, &cursor.lastIngress, &cursor.lastEgress,
			&cursor.state); err != nil {
			return err
		}
		cycles[cycleID].sources[id] = &cursor
	}
	return rows.Err()
}

func (cycle *usageCycleProjection) apply(source domain.MeterSource, record domain.UsageRecord) error {
	start := cycle.startedAt
	if source.StartedAt.After(start) {
		start = source.StartedAt
	}
	if record.ObservedAt.Before(start) || record.ObservedAt.After(cycle.endsAt) && !usageRecordClosesAt(record, cycle.endsAt) {
		return nil
	}
	cursor := cycle.sources[source.ID]
	if cursor == nil {
		if !usageRecordStartsAt(record, start) {
			if !record.ObservedAt.Before(cycle.endsAt) {
				return nil
			}
			start = record.ObservedAt
		}
		cursor = &usageCycleSource{startedAt: start, firstSequence: record.Sequence,
			baselineIngress: record.IngressBytes, baselineEgress: record.EgressBytes}
		cycle.sources[source.ID] = cursor
	} else {
		if cursor.state != "active" || record.Sequence <= cursor.lastSequence {
			return nil
		}
		if record.IngressBytes < cursor.lastIngress || record.EgressBytes < cursor.lastEgress {
			return fmt.Errorf("%w: Usage Cycle source counter moved backward", ErrConflict)
		}
		if cycle.state == domain.UsageCycleStateOpen || cycle.state == domain.UsageCycleStateClosing {
			var err error
			cycle.totals.Ingress, err = addBytes(cycle.totals.Ingress, record.IngressBytes-cursor.lastIngress)
			if err != nil {
				return err
			}
			cycle.totals.Egress, err = addBytes(cycle.totals.Egress, record.EgressBytes-cursor.lastEgress)
			if err != nil {
				return err
			}
			cycle.changed = true
		}
	}
	cursor.lastSequence = record.Sequence
	cursor.lastIngress, cursor.lastEgress = record.IngressBytes, record.EgressBytes
	cursor.lastObserved = record.ObservedAt
	cursor.state, cursor.endedAt = usageProjectionTerminal(record, cycle.endsAt)
	cursor.changed = true
	return nil
}

func (tx *PlatformTx) saveUsageProjections(ctx context.Context, cycles map[string]*usageCycleProjection) error {
	var cursors []any
	var totals []cycleTotals
	for _, cycle := range cycles {
		for id, cursor := range cycle.sources {
			if !cursor.changed {
				continue
			}
			cursors = append(cursors, []any{cycle.cycleID, id, databaseTime(cursor.startedAt), dbTimePtr(cursor.endedAt),
				cursor.firstSequence, cursor.lastSequence, dbBytes(cursor.baselineIngress), dbBytes(cursor.baselineEgress),
				dbBytes(cursor.lastIngress), dbBytes(cursor.lastEgress),
				dbBytes(cursor.lastIngress - cursor.baselineIngress), dbBytes(cursor.lastEgress - cursor.baselineEgress),
				databaseTime(cursor.lastObserved), cursor.state, databaseTime(tx.now)})
		}
		if cycle.changed {
			total := cycle.totals
			total.ID = cycle.cycleID
			var err error
			total.Counted, total.Overage, err = domain.CalculateTrafficUsage(total.Ingress, total.Egress, cycle.included, cycle.direction)
			if err != nil {
				return err
			}
			totals = append(totals, total)
		}
	}
	for batch := range slices.Chunk(cursors, telemetryBatchSize) {
		_, err := tx.rw.ExecContext(ctx, `INSERT INTO usage_cycle_sources (
			cycle_id, source_id, started_at, ended_at, first_sequence, last_sequence,
			baseline_ingress_bytes, baseline_egress_bytes, last_ingress_bytes, last_egress_bytes,
			ingress_bytes, egress_bytes, last_observed_at, state, updated_at
		) VALUES `+rowPlaceholders(batch)+`
		ON CONFLICT(cycle_id, source_id) DO UPDATE SET
			ended_at = excluded.ended_at, last_sequence = excluded.last_sequence,
			last_ingress_bytes = excluded.last_ingress_bytes, last_egress_bytes = excluded.last_egress_bytes,
			ingress_bytes = excluded.ingress_bytes, egress_bytes = excluded.egress_bytes,
			last_observed_at = excluded.last_observed_at, state = excluded.state, updated_at = excluded.updated_at`, batch...)
		if err != nil {
			return dbError(err)
		}
	}
	if len(totals) == 0 {
		return nil
	}
	raw, err := json.Marshal(totals)
	if err != nil {
		return err
	}
	_, err = tx.rw.ExecContext(ctx, `UPDATE usage_cycles SET ingress_bytes = t.ingress,
		egress_bytes = t.egress, counted_bytes = t.counted, overage_bytes = t.overage
		FROM jsonb_to_recordset(?::jsonb) AS t(id text, ingress bigint, egress bigint, counted bigint, overage bigint)
		WHERE usage_cycles.id = t.id`, string(raw))
	return dbError(err)
}

func usageRecordStartsAt(record domain.UsageRecord, at time.Time) bool {
	if record.BoundaryAt == nil || !record.BoundaryAt.Equal(at) {
		return false
	}
	return record.Boundary == domain.CounterBoundarySourceStart ||
		record.Boundary == domain.CounterBoundaryCycle
}

func usageRecordClosesAt(record domain.UsageRecord, at time.Time) bool {
	if record.BoundaryAt == nil || !record.BoundaryAt.Equal(at) {
		return false
	}
	return record.Boundary == domain.CounterBoundaryCycle || terminalCounterBoundary(record.Boundary)
}

func usageProjectionTerminal(record domain.UsageRecord, cycleEnd time.Time) (string, *time.Time) {
	if record.BoundaryAt == nil {
		return "active", nil
	}
	if (record.Boundary == domain.CounterBoundaryCycle && record.BoundaryAt.Equal(cycleEnd)) ||
		(terminalCounterBoundary(record.Boundary) && !record.BoundaryAt.After(cycleEnd)) {
		ended := record.BoundaryAt.UTC()
		return "complete", &ended
	}
	return "active", nil
}

// seedUsageCycleProjection replays already committed coarse evidence when a
// cycle is created after its first observations were ingested.
func (tx *PlatformTx) seedUsageCycleProjection(ctx context.Context, serverID domain.ServerID,
	cycle usageCycleProjection) error {
	rows, err := tx.rw.QueryContext(ctx, `SELECT record.host_id, record.installation_id,
		record.sequence, record.source_id, record.counter_epoch, record.observed_at,
		record.monotonic_nanos, record.ingress_bytes, record.egress_bytes,
		record.boundary, record.boundary_at, record.record_version, record.checksum
		FROM usage_records record
		JOIN meter_sources source ON source.id = record.source_id
		WHERE source.server_id = ? AND source.counts_toward_allowance = TRUE
		  AND record.observed_at >= ? AND record.observed_at <= ?
		ORDER BY record.source_id, record.observed_at, record.sequence`,
		serverID, databaseTime(cycle.startedAt),
		databaseTime(cycle.endsAt.Add(usageBoundaryWindow)))
	if err != nil {
		return err
	}
	records := make([]domain.UsageRecord, 0)
	for rows.Next() {
		record, err := scanUsageRecord(rows)
		if err != nil {
			_ = rows.Close()
			return err
		}
		records = append(records, record)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return err
	}
	if err := rows.Close(); err != nil {
		return err
	}
	cycle.sources = make(map[domain.MeterSourceID]*usageCycleSource)
	var source domain.MeterSource
	for _, record := range records {
		if source.ID != record.SourceID {
			var found bool
			source, found, err = meterSource(ctx, tx.rw, record.SourceID)
			if err != nil {
				return err
			}
			if !found {
				return fmt.Errorf("stored Usage record has no MeterSource")
			}
		}
		if err := cycle.apply(source, record); err != nil {
			return err
		}
	}
	return tx.saveUsageProjections(ctx, map[string]*usageCycleProjection{cycle.cycleID: &cycle})
}
