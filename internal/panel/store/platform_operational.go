package store

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"github.com/Ithildur/virtoka/internal/domain"
)

// OperationalSnapshot is the bounded, read-only state exported to deployment
// monitoring. It is not part of the product HTTP or domain contract.
type OperationalSnapshot struct {
	Operations    []OperationalOperation
	OperationAges []OperationalOperationAge
	Schedulers    []OperationalScheduler
	Hosts         []OperationalHost
	Outbox        []OperationalOutbox
}

// OperationalOperation is one active Operation count series.
type OperationalOperation struct {
	State string
	Type  string
	Count int64
}

// OperationalOperationAge is the oldest active Operation age for one state.
type OperationalOperationAge struct {
	State      string
	AgeSeconds float64
}

// OperationalScheduler reports how far a periodic worker is overdue.
type OperationalScheduler struct {
	Worker     string
	LagSeconds float64
}

// OperationalHost contains the current per-Host control and Meter facts.
type OperationalHost struct {
	ID                 domain.HostID
	InstallationID     string
	MeterObserved      bool
	MeterBacklogBytes  domain.Bytes
	MeterACKObserved   bool
	MeterACKLagSeconds float64
}

// OperationalOutbox is the current backlog for one fixed delivery channel.
type OperationalOutbox struct {
	Channel          string
	Pending          int64
	OldestAgeSeconds float64
}

// OperationalMetrics reads aggregates that already exist in durable platform
// state. A scrape never creates business state or advances a watermark.
func (s *Platform) OperationalMetrics(ctx context.Context, at time.Time) (OperationalSnapshot, error) {
	if at.IsZero() {
		return OperationalSnapshot{}, fmt.Errorf("%w: operational metrics time is invalid", ErrInvalid)
	}
	at = databaseTime(at)
	operations, ages, err := s.operationalOperations(ctx, at)
	if err != nil {
		return OperationalSnapshot{}, err
	}
	schedulers, err := s.operationalSchedulers(ctx, at)
	if err != nil {
		return OperationalSnapshot{}, err
	}
	hosts, err := s.operationalHosts(ctx, at)
	if err != nil {
		return OperationalSnapshot{}, err
	}
	outbox, err := s.operationalOutbox(ctx, at)
	if err != nil {
		return OperationalSnapshot{}, err
	}
	return OperationalSnapshot{
		Operations: operations, OperationAges: ages, Schedulers: schedulers,
		Hosts: hosts, Outbox: outbox,
	}, nil
}

func (s *Platform) operationalOperations(ctx context.Context, at time.Time) ([]OperationalOperation, []OperationalOperationAge, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT state, type, COUNT(*),
		GREATEST(0, EXTRACT(EPOCH FROM (? - MIN(COALESCE(started_at, created_at)))))
		FROM operations operation WHERE `+activeOperationSQL+`
		GROUP BY GROUPING SETS ((state, type), (state))
		ORDER BY state, type`, at)
	if err != nil {
		return nil, nil, fmt.Errorf("read active Operations: %w", err)
	}
	defer rows.Close()
	operations := make([]OperationalOperation, 0)
	ages := make([]OperationalOperationAge, 0)
	for rows.Next() {
		var metric OperationalOperation
		var operationType *string
		var age float64
		if err := rows.Scan(&metric.State, &operationType, &metric.Count, &age); err != nil {
			return nil, nil, fmt.Errorf("scan active Operation: %w", err)
		}
		if operationType == nil {
			ages = append(ages, OperationalOperationAge{State: metric.State, AgeSeconds: age})
			continue
		}
		metric.Type = *operationType
		operations = append(operations, metric)
	}
	if err := rows.Err(); err != nil {
		return nil, nil, fmt.Errorf("read active Operations: %w", err)
	}
	return operations, ages, nil
}

// RecordSchedulerWatermark records the next expected run of a periodic worker.
func (s *Platform) RecordSchedulerWatermark(ctx context.Context, worker string, next time.Time) error {
	return s.Write(ctx, func(tx *PlatformTx) error {
		_, err := tx.rw.ExecContext(ctx, `INSERT INTO scheduler_watermarks (domain, next_run_at)
			VALUES (?, ?) ON CONFLICT (domain) DO UPDATE SET next_run_at = excluded.next_run_at`,
			worker, databaseTime(next))
		return dbError(err)
	})
}

func (s *Platform) operationalSchedulers(ctx context.Context, at time.Time) ([]OperationalScheduler, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT domain, GREATEST(0, EXTRACT(EPOCH FROM (? - next_run_at)))
		FROM scheduler_watermarks ORDER BY domain`, at)
	if err != nil {
		return nil, fmt.Errorf("read scheduler lag: %w", err)
	}
	return collectRows(rows, 4, func(row scanner) (OperationalScheduler, error) {
		var metric OperationalScheduler
		err := row.Scan(&metric.Worker, &metric.LagSeconds)
		return metric, err
	})
}

func (s *Platform) operationalHosts(ctx context.Context, at time.Time) ([]OperationalHost, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT host.id, host.installation_id, health.host_id IS NOT NULL,
		COALESCE(health.meter_backlog_bytes, 0),
		CASE WHEN ack.updated_at IS NULL THEN NULL
			ELSE GREATEST(0, EXTRACT(EPOCH FROM (? - ack.updated_at))) END
	FROM hosts host
	LEFT JOIN host_health health ON health.host_id = host.id
		AND health.installation_id = host.installation_id
	LEFT JOIN usage_ack_watermarks ack ON ack.host_id = host.id
		AND ack.installation_id = host.installation_id
	WHERE host.lifecycle = 'enrolled' ORDER BY host.id`, at)
	if err != nil {
		return nil, fmt.Errorf("read Host operational metrics: %w", err)
	}
	return collectRows(rows, 0, func(row scanner) (OperationalHost, error) {
		var metric OperationalHost
		var backlog databaseBytes
		var ackLag sql.NullFloat64
		if err := row.Scan(&metric.ID, &metric.InstallationID, &metric.MeterObserved, &backlog, &ackLag); err != nil {
			return OperationalHost{}, fmt.Errorf("scan Host operational metrics: %w", err)
		}
		metric.MeterACKObserved = ackLag.Valid
		metric.MeterACKLagSeconds = ackLag.Float64
		value, err := readDBBytes(backlog)
		metric.MeterBacklogBytes = value
		return metric, err
	})
}

func (s *Platform) operationalOutbox(ctx context.Context, at time.Time) ([]OperationalOutbox, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT channel, pending, GREATEST(0, EXTRACT(EPOCH FROM (? - oldest)))
	FROM (
		SELECT 'event' AS channel, count(*) AS pending, min(created_at) AS oldest
			FROM outbox_events WHERE state = 'pending'
		UNION ALL
		SELECT 'webhook', count(*), min(event.created_at) FROM webhook_deliveries delivery
			JOIN outbox_events event ON event.id = delivery.event_id
			WHERE delivery.state IN ('pending', 'delivering')
		UNION ALL
		SELECT 'mail', count(*), min(event.created_at) FROM mail_deliveries delivery
			JOIN outbox_events event ON event.id = delivery.event_id
			WHERE delivery.state IN ('pending', 'delivering')
	) AS backlog ORDER BY channel`, at)
	if err != nil {
		return nil, fmt.Errorf("read Outbox operational metrics: %w", err)
	}
	return collectRows(rows, 3, func(row scanner) (OperationalOutbox, error) {
		var metric OperationalOutbox
		err := row.Scan(&metric.Channel, &metric.Pending, &metric.OldestAgeSeconds)
		return metric, err
	})
}
