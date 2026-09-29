package store

import (
	"context"
	"database/sql"
	"fmt"
	"slices"
	"strconv"
	"time"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/nodeproto"
)

// BindingSnapshot indexes the current identities of one Host by backend
// reference (guest type and VMID on PVE, domain UUID on Native).
type BindingSnapshot map[string]observationBinding

type observationBinding struct {
	ID         string
	ServerID   domain.ServerID
	Generation uint64
}

// HostBindings captures current backend identities before a Host observation request.
func (s *Platform) HostBindings(ctx context.Context, hostID domain.HostID) (BindingSnapshot, error) {
	return hostBindings(ctx, s.db, hostID)
}

// RecordMetricSnapshot accepts Server samples only for Bindings that remain
// current since the request began. Rebound or unbound points are skipped.
// TimescaleDB owns aggregate refresh and metric retention.
func (s *Platform) RecordMetricSnapshot(ctx context.Context, providerID domain.ProviderID, hostID domain.HostID,
	installationID string, requestedBindings BindingSnapshot, snapshot nodeproto.MetricsResponse) error {
	if providerID == "" || hostID <= 0 || installationID == "" {
		return fmt.Errorf("%w: metric snapshot identity is invalid", ErrInvalid)
	}
	if err := snapshot.Validate(); err != nil {
		return fmt.Errorf("%w: invalid metric snapshot: %v", ErrInvalid, err)
	}
	return s.WriteTelemetry(ctx, func(tx *PlatformTx) error {
		var profile domain.NodeProfile
		if err := tx.rw.QueryRowContext(ctx, `SELECT profile FROM hosts
			WHERE id = ? AND provider_id = ? AND installation_id = ?
			  AND lifecycle = 'enrolled'`, hostID, providerID, installationID).Scan(&profile); err != nil {
			if errorsIsNoRows(err) {
				return fmt.Errorf("%w: Host metric source is not current", ErrConflict)
			}
			return err
		}
		if profile != snapshot.Profile || snapshot.CapturedAt.Before(tx.now.Add(-10*time.Minute)) ||
			snapshot.CapturedAt.After(tx.now.Add(2*time.Minute)) {
			return fmt.Errorf("%w: metric snapshot profile or clock is invalid", ErrConflict)
		}
		bindings, err := hostBindings(ctx, tx.rw, hostID)
		if err != nil {
			return err
		}
		at := databaseTime(snapshot.CapturedAt)
		powers := make([]any, 0, len(snapshot.Servers))
		samples := make([]any, 0, len(snapshot.Servers)+1)
		if snapshot.Host != nil {
			samples = append(samples, metricSample(providerID, hostID, "", at, *snapshot.Host))
		}
		for _, sample := range snapshot.Servers {
			var key string
			if pve := sample.Backend.PVE; pve != nil {
				key = pveBackendRef(pve.GuestType, pve.VMID)
			} else {
				key = sample.Backend.Native.DomainUUID
			}
			binding, exists := bindings[key]
			if !exists || binding.ID != requestedBindings[key].ID {
				continue
			}
			powers = append(powers, []any{binding.ServerID, binding.Generation, sample.Power, true, at})
			if sample.Values != nil {
				samples = append(samples, metricSample(providerID, hostID, binding.ServerID, at, *sample.Values))
			}
		}
		for batch := range slices.Chunk(powers, telemetryBatchSize) {
			if err := tx.recordMetricPower(ctx, batch); err != nil {
				return err
			}
		}
		for batch := range slices.Chunk(samples, telemetryBatchSize) {
			if err := tx.insertMetricSamples(ctx, batch); err != nil {
				return err
			}
		}
		return nil
	})
}

// Power samples cannot establish or restore inventory freshness.
func (tx *PlatformTx) recordMetricPower(ctx context.Context, batch []any) error {
	_, err := tx.rw.ExecContext(ctx, `INSERT INTO observed_servers (
		server_id, binding_generation, power_state, stale, observed_at
	) VALUES `+rowPlaceholders(batch)+`
	ON CONFLICT(server_id) DO UPDATE SET
		binding_generation = excluded.binding_generation,
		power_state = excluded.power_state,
		stale = observed_servers.stale OR observed_servers.binding_generation <> excluded.binding_generation,
		provider_revision = CASE
			WHEN observed_servers.binding_generation = excluded.binding_generation
			THEN observed_servers.provider_revision ELSE '' END,
		observed_json = CASE
			WHEN observed_servers.binding_generation = excluded.binding_generation
			THEN observed_servers.observed_json ELSE '{}' END,
		inventory_observed_at = CASE
			WHEN observed_servers.binding_generation = excluded.binding_generation
			THEN observed_servers.inventory_observed_at END,
		observed_at = excluded.observed_at
	WHERE observed_servers.binding_generation <> excluded.binding_generation
	   OR observed_servers.observed_at <= excluded.observed_at`, batch...)
	return dbError(err)
}

const currentHostBindingsSQL = `SELECT id, server_id, generation,
		COALESCE(native_domain_uuid, pve_guest_type || ':' || pve_vmid)
		FROM server_bindings WHERE host_id = ? AND unbound_at IS NULL`

func hostBindings(ctx context.Context, query sqlRowsQueryer, hostID domain.HostID) (BindingSnapshot, error) {
	return readHostBindings(query.QueryContext(ctx, currentHostBindingsSQL, hostID))
}

func readHostBindings(rows *sql.Rows, err error) (BindingSnapshot, error) {
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	bindings := make(BindingSnapshot)
	for rows.Next() {
		var binding observationBinding
		var key string
		if err := rows.Scan(&binding.ID, &binding.ServerID, &binding.Generation, &key); err != nil {
			return nil, err
		}
		if key == "" {
			return nil, fmt.Errorf("%w: Host Binding backend is invalid", ErrConflict)
		}
		if _, exists := bindings[key]; exists {
			return nil, fmt.Errorf("%w: Host Binding backend is duplicated", ErrConflict)
		}
		bindings[key] = binding
	}
	return bindings, rows.Err()
}

func metricSample(providerID domain.ProviderID, hostID domain.HostID, serverID domain.ServerID,
	at time.Time, values domain.MetricValues) []any {
	return []any{providerID, hostID, nullServerID(serverID), at,
		values.CPUBasisPoints, dbBytes(values.MemoryUsedBytes), dbBytes(values.DiskUsedBytes),
		dbBytes(domain.Bytes(values.DiskReadBytesPerSecond)), dbBytes(domain.Bytes(values.DiskWriteBytesPerSecond)),
		dbBytes(domain.Bytes(values.DiskReadOperationsPerSecond)), dbBytes(domain.Bytes(values.DiskWriteOperationsPerSecond)),
		dbBytes(domain.Bytes(values.RXBitsPerSecond)), dbBytes(domain.Bytes(values.TXBitsPerSecond))}
}

func (tx *PlatformTx) insertMetricSamples(ctx context.Context, batch []any) error {
	_, err := tx.rw.ExecContext(ctx, `INSERT INTO metric_samples (
		provider_id, host_id, server_id, observed_at, cpu_basis_points,
		memory_used_bytes, disk_used_bytes, disk_read_bytes_per_second, disk_write_bytes_per_second,
		disk_read_operations_per_second, disk_write_operations_per_second,
		rx_bits_per_second, tx_bits_per_second
	) VALUES `+rowPlaceholders(batch)+` ON CONFLICT DO NOTHING`, batch...)
	return dbError(err)
}

// QueryMetricSeries returns a bounded range at exactly one persisted
// resolution. Callers must choose a coarser layer when the point cap is hit.
func (s *Platform) QueryMetricSeries(ctx context.Context, scope domain.MetricScope, resourceID string,
	resolution domain.MetricResolution, from, to time.Time, maximumPoints int) (domain.MetricSeries, error) {
	if (scope != domain.MetricScopeHost && scope != domain.MetricScopeServer) || resourceID == "" ||
		(resolution != domain.MetricResolutionRaw && resolution != domain.MetricResolutionHour && resolution != domain.MetricResolutionDay) ||
		from.IsZero() || to.IsZero() || !from.Before(to) || maximumPoints < 1 || maximumPoints > 2_000 {
		return domain.MetricSeries{}, fmt.Errorf("%w: metric query is invalid", ErrInvalid)
	}
	if resolution == domain.MetricResolutionRaw && to.Sub(from) > 7*24*time.Hour ||
		resolution == domain.MetricResolutionHour && to.Sub(from) > 366*24*time.Hour ||
		resolution == domain.MetricResolutionDay && to.Sub(from) > 10*366*24*time.Hour {
		return domain.MetricSeries{}, fmt.Errorf("%w: metric query range is too large", ErrInvalid)
	}
	series := domain.MetricSeries{Scope: scope, ResourceID: resourceID, Resolution: resolution,
		From: from.UTC(), To: to.UTC()}
	rows, err := s.metricRows(ctx, series, maximumPoints+1)
	if err != nil {
		return series, err
	}
	defer rows.Close()

	// A range can straddle a bucket boundary even when shorter than one bucket.
	capacity := maximumPoints
	switch resolution {
	case domain.MetricResolutionHour:
		capacity = min(capacity, int(to.Sub(from)/time.Hour)+2)
	case domain.MetricResolutionDay:
		capacity = min(capacity, int(to.Sub(from)/(24*time.Hour))+2)
	}
	raw := resolution == domain.MetricResolutionRaw
	point := domain.MetricPoint{Samples: 1}
	fields := []any{&point.ObservedAt}
	if !raw {
		fields = append(fields, &point.Samples)
	}
	fields = appendMetricFields(fields, &point.Average)
	if !raw {
		fields = appendMetricFields(fields, &point.Maximum)
	}

	points := make([]domain.MetricPoint, 0, capacity)
	for rows.Next() {
		if err := rows.Scan(fields...); err != nil {
			return series, err
		}
		if point.Samples == 0 || point.Average.Validate() != nil || !raw && point.Maximum.Validate() != nil {
			return series, fmt.Errorf("stored metric point is invalid")
		}
		if raw {
			point.Maximum = point.Average
		}
		point.ObservedAt, err = readTime(point.ObservedAt)
		if err != nil {
			return series, err
		}
		if len(points) == maximumPoints {
			if raw {
				return series, fmt.Errorf("%w: metric query exceeds the point limit; choose a coarser resolution", ErrInvalid)
			}
			return series, fmt.Errorf("%w: metric query exceeds the point limit", ErrInvalid)
		}
		points = append(points, point)
	}
	if err := rows.Err(); err != nil {
		return series, err
	}
	series.Points = points
	return series, nil
}

func appendMetricFields(fields []any, values *domain.MetricValues) []any {
	return append(fields, &values.CPUBasisPoints, &values.MemoryUsedBytes, &values.DiskUsedBytes,
		&values.DiskReadBytesPerSecond, &values.DiskWriteBytesPerSecond,
		&values.DiskReadOperationsPerSecond, &values.DiskWriteOperationsPerSecond,
		&values.RXBitsPerSecond, &values.TXBitsPerSecond)
}

func (s *Platform) metricRows(ctx context.Context, series domain.MetricSeries, limit int) (*sql.Rows, error) {
	from, to := databaseTime(series.From), databaseTime(series.To)
	if series.Resolution == domain.MetricResolutionRaw {
		const columns = `SELECT observed_at, cpu_basis_points, memory_used_bytes,
			disk_used_bytes, disk_read_bytes_per_second, disk_write_bytes_per_second,
			disk_read_operations_per_second, disk_write_operations_per_second,
			rx_bits_per_second, tx_bits_per_second FROM metric_samples`
		const bounds = ` AND observed_at >= ? AND observed_at < ? ORDER BY observed_at, id LIMIT ?`
		if series.Scope == domain.MetricScopeServer {
			return s.db.QueryContext(ctx, columns+` WHERE server_id = ?`+bounds, series.ResourceID, from, to, limit)
		}
		hostID, err := strconv.ParseInt(series.ResourceID, 10, 64)
		if err != nil || hostID <= 0 {
			return nil, fmt.Errorf("%w: Host metric identity is invalid", ErrInvalid)
		}
		return s.db.QueryContext(ctx, columns+` WHERE host_id = ? AND server_id IS NULL`+bounds, hostID, from, to, limit)
	}

	view := "metric_hourly"
	if series.Resolution == domain.MetricResolutionDay {
		view = "metric_daily"
	}
	// Sums may exceed BIGINT. Divide in NUMERIC before narrowing, truncating
	// fractional averages without rounding them up.
	return s.db.QueryContext(ctx, `SELECT bucket_at, sample_count,
		div(cpu_sum, sample_count)::bigint, div(memory_sum, sample_count)::bigint,
		div(disk_sum, sample_count)::bigint, div(disk_read_sum, sample_count)::bigint,
		div(disk_write_sum, sample_count)::bigint, div(disk_read_ops_sum, sample_count)::bigint,
		div(disk_write_ops_sum, sample_count)::bigint, div(rx_sum, sample_count)::bigint,
		div(tx_sum, sample_count)::bigint,
		cpu_max, memory_max, disk_max, disk_read_max, disk_write_max,
		disk_read_ops_max, disk_write_ops_max, rx_max, tx_max
		FROM `+view+` WHERE scope_kind = ? AND scope_id = ? AND bucket_at >= ? AND bucket_at < ?
		ORDER BY bucket_at LIMIT ?`, series.Scope, series.ResourceID, from, to, limit)
}
