package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"math/bits"
	"net"
	"slices"
	"strings"
	"time"

	"github.com/Ithildur/virtoka/internal/domain"
)

const (
	maximumUsageBatch   = 5_000
	usageBoundaryWindow = 2 * time.Minute
	usageEvidenceMaxAge = 7 * time.Minute
	meterSourcePending  = "meter source registration is pending"
)

// MeterSourceCreate binds a verified host counter to one active Server NIC incarnation.
type MeterSourceCreate struct {
	ID                domain.MeterSourceID
	ServerID          domain.ServerID
	NICID             domain.NICID
	BindingGeneration uint64
	HostBootID        string
	NetworkNamespace  string
	InterfaceIndex    uint32
	InterfaceMAC      string
	CounterEpoch      uint64
	CalibrationID     domain.MeterCalibrationID
	DiagnosticName    string
	StartedAt         time.Time
}

// UsageIngestResult is the durable contiguous prefix acknowledged to a Node.
type UsageIngestResult struct {
	AcknowledgedSequence uint64           `json:"acknowledged_sequence"`
	Accepted             int              `json:"accepted"`
	Recovered            int              `json:"recovered"`
	Duplicates           int              `json:"duplicates"`
	Rejected             int              `json:"rejected"`
	Gap                  *domain.UsageGap `json:"gap,omitzero"`
}

// CreateMeterSource derives Provider, Host, installation, MAC, and allowance inclusion
// from current platform facts instead of trusting a Node payload.
func (tx *PlatformTx) CreateMeterSource(ctx context.Context, input MeterSourceCreate) (domain.MeterSource, error) {
	if input.ServerID == "" || input.NICID == "" || input.BindingGeneration == 0 ||
		input.HostBootID == "" || len(input.HostBootID) > 128 ||
		input.NetworkNamespace == "" || len(input.NetworkNamespace) > 256 ||
		input.InterfaceIndex == 0 || input.CounterEpoch == 0 || input.StartedAt.IsZero() ||
		!input.CalibrationID.Valid() || len(input.DiagnosticName) > 128 {
		return domain.MeterSource{}, fmt.Errorf("%w: MeterSource identity is invalid", ErrInvalid)
	}
	interfaceMAC, err := net.ParseMAC(input.InterfaceMAC)
	if err != nil || len(interfaceMAC) != 6 {
		return domain.MeterSource{}, fmt.Errorf("%w: MeterSource interface MAC is invalid", ErrInvalid)
	}
	var source domain.MeterSource
	var storedMAC databaseMAC
	var boundAt time.Time
	if err := tx.rw.QueryRowContext(ctx, `SELECT
		binding.provider_id, binding.host_id, host.installation_id,
		nic.mac, network.counts_toward_allowance, binding.bound_at
		FROM server_bindings binding
		JOIN hosts host ON host.id = binding.host_id AND host.provider_id = binding.provider_id
		JOIN server_nics nic ON nic.id = ? AND nic.server_id = binding.server_id
		JOIN networks network ON network.id = nic.network_id
		WHERE binding.server_id = ? AND binding.generation = ? AND binding.unbound_at IS NULL
		  AND host.lifecycle = 'enrolled' AND host.installation_id <> ''
		  AND nic.lifecycle = 'active'`, input.NICID, input.ServerID, input.BindingGeneration).Scan(
		&source.ProviderID, &source.HostID, &source.InstallationID,
		&storedMAC, &source.CountsTowardAllowance, &boundAt,
	); err != nil {
		if errorsIsNoRows(err) {
			return domain.MeterSource{}, fmt.Errorf("%w: active Binding, Host, or NIC is unavailable", ErrInvalid)
		}
		return domain.MeterSource{}, err
	}
	bindingStarted, err := readTime(boundAt)
	if err != nil {
		return domain.MeterSource{}, err
	}
	source.StartedAt = databaseTime(input.StartedAt)
	if source.StartedAt.Before(bindingStarted) || source.StartedAt.After(tx.now.Add(usageBoundaryWindow)) {
		return domain.MeterSource{}, fmt.Errorf("%w: MeterSource start is outside its Binding", ErrInvalid)
	}
	id := string(input.ID)
	if id == "" {
		id, err = newID("meter-source")
		if err != nil {
			return domain.MeterSource{}, err
		}
	} else if !validOpaqueID(id) {
		return domain.MeterSource{}, fmt.Errorf("%w: MeterSource ID is invalid", ErrInvalid)
	}
	_, err = tx.rw.ExecContext(ctx, `INSERT INTO meter_sources (
		id, server_id, nic_id, provider_id, host_id, binding_generation,
		installation_id, host_boot_id, network_namespace, interface_index,
		nic_mac, interface_mac, counter_epoch, counts_toward_allowance, calibration_id, diagnostic_name, started_at
	) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, id,
		input.ServerID, input.NICID, source.ProviderID, source.HostID,
		input.BindingGeneration, source.InstallationID, input.HostBootID,
		input.NetworkNamespace, input.InterfaceIndex, dbMAC(storedMAC.String()),
		dbMAC(net.HardwareAddr(interfaceMAC).String()),
		input.CounterEpoch, source.CountsTowardAllowance, input.CalibrationID, input.DiagnosticName,
		source.StartedAt)
	if err != nil {
		return domain.MeterSource{}, dbError(err)
	}
	source.ID = domain.MeterSourceID(id)
	source.ServerID = input.ServerID
	source.NICID = input.NICID
	source.BindingGeneration = input.BindingGeneration
	source.HostBootID = input.HostBootID
	source.NetworkNamespace = input.NetworkNamespace
	source.InterfaceIndex = input.InterfaceIndex
	source.NICMAC = storedMAC.String()
	source.InterfaceMAC = net.HardwareAddr(interfaceMAC).String()
	source.CounterEpoch = input.CounterEpoch
	source.CalibrationID = input.CalibrationID
	source.DiagnosticName = input.DiagnosticName
	return source, nil
}

const meterTerminalRejected = "meter_terminal_counter_rejected"

func (tx *PlatformTx) closeMeterSource(ctx context.Context, source domain.MeterSource,
	sequence uint64, endedAt time.Time, boundary domain.CounterBoundary) (bool, error) {
	changed, err := execRows(ctx, tx.rw, `UPDATE meter_sources SET
		ended_at = ?, end_boundary = ?, end_state = 'complete', end_recorded_at = ?
		WHERE id = ? AND ended_at IS NULL AND started_at < ?
		  AND EXISTS (
			SELECT 1 FROM usage_records record
			WHERE record.source_id = meter_sources.id AND record.sequence = ?
			  AND record.boundary_at = ? AND record.boundary = ?
		  )`, endedAt, boundary, tx.now, source.ID, endedAt, sequence, endedAt, boundary)
	if err != nil {
		return false, err
	}
	if changed != 0 {
		return true, tx.evaluateUsageReadinessIfPresent(ctx, source.ServerID)
	}

	// A rejected terminal is durable and will not be replayed. A missing one can still arrive.
	var rejected bool
	if err := tx.rw.QueryRowContext(ctx, `SELECT EXISTS (
		SELECT 1 FROM usage_rejections WHERE host_id = ? AND installation_id = ?
		  AND sequence = ? AND source_id = ? AND observed_at = ?
	)`, source.HostID, source.InstallationID, sequence, source.ID, endedAt).Scan(&rejected); err != nil || !rejected {
		return false, err
	}
	return true, tx.abandonMeterSource(ctx, source.HostID, source.InstallationID, source.ID,
		endedAt, boundary, meterTerminalRejected)
}

// AbandonMeterSource closes one counter series with source-scoped loss
// evidence. It never fabricates a terminal counter or poisons unrelated
// Servers on the same Host.
func (s *Platform) AbandonMeterSource(ctx context.Context, hostID domain.HostID,
	installationID string, id domain.MeterSourceID, endedAt time.Time,
	boundary domain.CounterBoundary, reason string) error {
	return s.Write(ctx, func(tx *PlatformTx) error {
		return tx.abandonMeterSource(ctx, hostID, installationID, id, endedAt, boundary, reason)
	})
}

func (tx *PlatformTx) abandonMeterSource(ctx context.Context, hostID domain.HostID,
	installationID string, id domain.MeterSourceID, endedAt time.Time,
	boundary domain.CounterBoundary, reason string) error {
	if hostID <= 0 || installationID == "" || id == "" || endedAt.IsZero() ||
		!terminalCounterBoundary(boundary) || reason == "" || len(reason) > 128 ||
		strings.ContainsAny(reason, "\x00\r\n") {
		return fmt.Errorf("%w: incomplete MeterSource evidence is invalid", ErrInvalid)
	}
	result, err := tx.rw.ExecContext(ctx, `UPDATE meter_sources
		SET ended_at = ?, end_boundary = ?, end_state = 'incomplete', end_reason = ?,
		    end_recorded_at = ?
		WHERE id = ? AND host_id = ? AND installation_id = ? AND ended_at IS NULL
		  AND started_at <= ?`, databaseTime(endedAt), boundary, reason, tx.now, id, hostID,
		installationID, databaseTime(endedAt))
	if err != nil {
		return dbError(err)
	}
	if err := requireChanged(result); err != nil {
		var state string
		queryErr := tx.rw.QueryRowContext(ctx, `SELECT end_state FROM meter_sources
			WHERE id = ? AND host_id = ? AND installation_id = ?`, id, hostID, installationID).Scan(&state)
		if queryErr != nil && !errorsIsNoRows(queryErr) {
			return queryErr
		}
		if queryErr == nil && state == "incomplete" {
			return nil
		}
		return fmt.Errorf("%w: MeterSource is unavailable for incomplete closure", ErrConflict)
	}
	if _, err := tx.rw.ExecContext(ctx, `UPDATE usage_cycle_sources
		SET ended_at = ?, state = 'incomplete', incomplete_reason = ?, updated_at = ?
		WHERE source_id = ? AND state = 'active' AND started_at <= ?`,
		databaseTime(endedAt), reason, databaseTime(tx.now), id, databaseTime(endedAt)); err != nil {
		return dbError(err)
	}
	var serverID domain.ServerID
	if err := tx.rw.QueryRowContext(ctx, `SELECT server_id FROM meter_sources WHERE id = ?`, id).Scan(&serverID); err != nil {
		return err
	}
	return tx.evaluateUsageReadinessIfPresent(ctx, serverID)
}

// CompleteMeterReplay records the pull start time after the Node's entire
// sequence prefix is durable, allowing ended cycles to settle from known counters.
func (s *Platform) CompleteMeterReplay(ctx context.Context, hostID domain.HostID,
	installationID string, pullStartedAt time.Time) error {
	return s.Write(ctx, func(tx *PlatformTx) error {
		_, err := tx.rw.ExecContext(ctx, `INSERT INTO usage_ack_watermarks (
			host_id, installation_id, contiguous_sequence, updated_at, replayed_at
		) VALUES (?, ?, 0, ?, ?)
		ON CONFLICT(host_id, installation_id) DO UPDATE
		SET replayed_at = GREATEST(usage_ack_watermarks.replayed_at, excluded.replayed_at)`,
			hostID, installationID, databaseTime(tx.now), databaseTime(pullStartedAt))
		return dbError(err)
	})
}

// IngestUsageBatch atomically stores records and advances only the verified
// contiguous ACK prefix. A missing prefix is committed as a Gap and not ACKed.
func (s *Platform) IngestUsageBatch(ctx context.Context, hostID domain.HostID, installationID string, records []domain.UsageRecord) (UsageIngestResult, error) {
	if hostID <= 0 || installationID == "" || len(records) > maximumUsageBatch {
		return UsageIngestResult{}, fmt.Errorf("%w: usage batch identity or size is invalid", ErrInvalid)
	}
	if len(records) == 0 {
		ack, err := currentUsageACK(ctx, s.db, hostID, installationID)
		return UsageIngestResult{AcknowledgedSequence: ack}, err
	}
	var output UsageIngestResult
	err := s.WriteTelemetry(ctx, func(tx *PlatformTx) error {
		ack, err := currentUsageACK(ctx, tx.rw, hostID, installationID)
		if err != nil {
			return err
		}
		output.AcknowledgedSequence = ack
		replayed := 0
		for index, record := range records {
			if record.HostID != hostID || record.InstallationID != installationID ||
				record.Sequence == 0 || record.Sequence > math.MaxInt64 {
				return fmt.Errorf("%w: usage record %d has the wrong stream identity", ErrInvalid, index)
			}
			if index > 0 && record.Sequence != records[index-1].Sequence+1 {
				return fmt.Errorf("%w: usage batch is not sequence-contiguous", ErrInvalid)
			}
			if record.Sequence <= ack {
				replayed++
			}
		}
		var recoveredSequences []uint64
		if replayed > 0 {
			recoveredSequences, err = tx.recoverUsageRecords(ctx, records[:replayed])
			if err != nil {
				return err
			}
			output.Recovered = len(recoveredSequences)
			output.Duplicates = replayed - output.Recovered
		}

		fresh := records[replayed:]
		if len(fresh) > 0 && fresh[0].Sequence > ack+1 {
			observedAfter, err := tx.previousGlobalUsageTime(ctx, hostID, installationID, ack+1)
			if err != nil {
				return err
			}
			gap, err := tx.recordUsageGap(ctx, hostID, installationID, ack+1,
				fresh[0].Sequence-1, "Node Meter outbox sequence is missing",
				observedAfter, &fresh[0].ObservedAt)
			if err != nil {
				return err
			}
			output.Gap = &gap
			return nil
		}
		if err := tx.ingestUsageRecords(ctx, fresh, &output); err != nil {
			return err
		}
		newACK := output.AcknowledgedSequence
		if newACK > ack {
			if _, err := tx.rw.ExecContext(ctx, `INSERT INTO usage_ack_watermarks (
				host_id, installation_id, contiguous_sequence, updated_at
			) VALUES (?, ?, ?, ?)
			ON CONFLICT(host_id, installation_id) DO UPDATE SET
				contiguous_sequence = excluded.contiguous_sequence,
				updated_at = excluded.updated_at`, hostID, installationID, newACK, databaseTime(tx.now)); err != nil {
				return dbError(err)
			}
			if _, err := tx.rw.ExecContext(ctx, `UPDATE usage_gaps SET
				resolved_at = ?, resolution = 'missing records recovered'
				WHERE host_id = ? AND installation_id = ? AND resolved_at IS NULL
				  AND last_missing_sequence <= ?`, databaseTime(tx.now), hostID, installationID, newACK); err != nil {
				return dbError(err)
			}
		}
		if len(recoveredSequences) != 0 {
			requestID, err := newID("usage-recovery")
			if err != nil {
				return err
			}
			after, err := json.Marshal(map[string]any{
				"host_id": hostID, "installation_id": installationID,
				"sequences": recoveredSequences,
			})
			if err != nil {
				return err
			}
			if _, err := tx.AppendAudit(ctx, AuditCreate{
				RequestID: requestID,
				Actor:     domain.PrincipalRef{Kind: domain.PrincipalKindSystem, ID: "meter-replay"},
				Action:    "usage.ledger.recover",
				Resource: domain.ResourceRef{Kind: domain.ResourceKindUsageLedger,
					ID: fmt.Sprintf("%d:%s", hostID, installationID)},
				After: after, Result: domain.AuditSucceeded,
			}); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return UsageIngestResult{}, err
	}
	return output, nil
}

func (tx *PlatformTx) recoverUsageRecords(ctx context.Context, records []domain.UsageRecord) ([]uint64, error) {
	missing, err := compareUsageEvidence(ctx, tx.rw, records)
	if errors.Is(err, ErrMeterLedgerMismatch) {
		return nil, fmt.Errorf("%w: retransmitted usage record differs from the ledger: %v", ErrConflict, err)
	}
	if err != nil {
		return nil, err
	}
	var recovered []uint64
	for _, record := range missing {
		// Compaction retains the durable ACK and replaces raw evidence with rollups.
		var compacted bool
		if err := tx.rw.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM usage_rollups
			WHERE source_id = ? AND first_sequence <= ? AND last_sequence >= ?)`,
			record.SourceID, record.Sequence, record.Sequence).Scan(&compacted); err != nil {
			return nil, err
		}
		if compacted {
			continue
		}
		var repair UsageIngestResult
		if err := tx.ingestUsageRecords(ctx, []domain.UsageRecord{record}, &repair); err != nil {
			return nil, err
		}
		if repair.Accepted != 1 {
			return nil, fmt.Errorf("%w: acknowledged Node usage evidence cannot be restored", ErrConflict)
		}
		recovered = append(recovered, record.Sequence)
	}
	return recovered, nil
}

// ingestUsageRecords validates in stream order. Only accepted records advance
// a source counter. A pending source stops the entire Host prefix.
func (tx *PlatformTx) ingestUsageRecords(ctx context.Context, records []domain.UsageRecord, output *UsageIngestResult) error {
	if len(records) == 0 {
		return nil
	}
	ids := make([]domain.MeterSourceID, len(records))
	days := make([]time.Time, len(records))
	for i, record := range records {
		ids[i] = record.SourceID
		days[i] = record.ObservedAt.UTC().Truncate(24 * time.Hour)
	}
	sources, err := meterSourcesByID(ctx, tx.rw, ids)
	if err != nil {
		return err
	}
	previous, err := tx.usageCountersBefore(ctx, ids, records[0].Sequence)
	if err != nil {
		return err
	}
	compacted, err := tx.compactedUsageDays(ctx, ids, days)
	if err != nil {
		return err
	}
	accepted := make([]domain.UsageRecord, 0, len(records))
	for i, record := range records {
		id := record.SourceID
		reason := tx.validateUsageRecord(sources[id], &record, previous[id], compacted[usageDayCandidate{id, days[i]}])
		if reason == meterSourcePending {
			break
		}
		if reason != "" {
			if err := tx.rejectUsageRecord(ctx, records[i], reason); err != nil {
				return err
			}
			output.Rejected++
		} else {
			previous[id] = usageCounterPoint{sequence: record.Sequence, observedAt: record.ObservedAt,
				monotonic: domain.Bytes(record.MonotonicNanos), ingress: record.IngressBytes, egress: record.EgressBytes, boundary: record.Boundary}
			accepted = append(accepted, record)
		}
		output.AcknowledgedSequence = record.Sequence
	}
	output.Accepted = len(accepted)
	if err := tx.insertUsageRecords(ctx, accepted); err != nil {
		return err
	}
	return tx.projectUsageRecords(ctx, sources, accepted)
}

func (tx *PlatformTx) insertUsageRecords(ctx context.Context, accepted []domain.UsageRecord) error {
	for batch := range slices.Chunk(accepted, telemetryBatchSize) {
		values := make([]any, len(batch))
		for i, record := range batch {
			values[i] = []any{record.HostID, record.InstallationID, record.Sequence, record.SourceID,
				record.CounterEpoch, record.ObservedAt, dbBytes(domain.Bytes(record.MonotonicNanos)),
				dbBytes(record.IngressBytes), dbBytes(record.EgressBytes), record.Boundary,
				record.BoundaryAt, record.RecordVersion, record.Checksum}
		}
		if _, err := tx.rw.ExecContext(ctx, `WITH inserted AS (
			INSERT INTO usage_records (
				host_id, installation_id, sequence, source_id, counter_epoch,
				observed_at, monotonic_nanos, ingress_bytes, egress_bytes, boundary,
				boundary_at, record_version, checksum
			) VALUES `+rowPlaceholders(values)+`
			RETURNING source_id, sequence, observed_at, monotonic_nanos, ingress_bytes, egress_bytes, boundary
		)
		INSERT INTO usage_counter_heads (
			source_id, sequence, observed_at, monotonic_nanos, ingress_bytes, egress_bytes, boundary
		)
		SELECT DISTINCT ON (source_id) * FROM inserted ORDER BY source_id, sequence DESC
		ON CONFLICT (source_id) DO UPDATE SET
			sequence = excluded.sequence, observed_at = excluded.observed_at,
			monotonic_nanos = excluded.monotonic_nanos, ingress_bytes = excluded.ingress_bytes,
			egress_bytes = excluded.egress_bytes, boundary = excluded.boundary
		WHERE usage_counter_heads.sequence < excluded.sequence`, values...); err != nil {
			return dbError(err)
		}
	}
	return nil
}

func (tx *PlatformTx) compactedUsageDays(ctx context.Context, ids []domain.MeterSourceID, days []time.Time) (map[usageDayCandidate]bool, error) {
	rows, err := tx.rw.QueryContext(ctx, `SELECT source_id, bucket_at FROM usage_rollups
		WHERE resolution = 'day' AND source_id IN ? AND bucket_at BETWEEN ? AND ?`,
		ids, slices.MinFunc(days, time.Time.Compare), slices.MaxFunc(days, time.Time.Compare))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	compacted := make(map[usageDayCandidate]bool)
	for rows.Next() {
		var key usageDayCandidate
		if err := rows.Scan(&key.sourceID, &key.day); err != nil {
			return nil, err
		}
		key.day = key.day.UTC()
		compacted[key] = true
	}
	return compacted, rows.Err()
}

func (tx *PlatformTx) rejectUsageRecord(ctx context.Context, record domain.UsageRecord, reason string) error {
	reason = strings.TrimSpace(reason)
	if reason == "" {
		reason = "usage record violates the Meter protocol"
	}
	if len(reason) > 512 {
		reason = reason[:512]
	}
	if _, err := tx.rw.ExecContext(ctx, `INSERT INTO usage_rejections (
		host_id, installation_id, sequence, source_id, observed_at, reason, checksum, detected_at
	) VALUES (?, ?, ?, ?, ?, ?, ?, ?)
	ON CONFLICT(host_id, installation_id, sequence) DO NOTHING`, record.HostID,
		record.InstallationID, record.Sequence, record.SourceID, databaseTime(record.ObservedAt),
		reason, record.Checksum, databaseTime(tx.now)); err != nil {
		return dbError(err)
	}
	return nil
}

// Verify the original Node evidence before converting older nanosecond samples.
// The stored checksum must be reproducible from the TIMESTAMPTZ values alone.
func normalizeUsageRecord(record *domain.UsageRecord) bool {
	expected, err := record.ExpectedChecksum()
	if err != nil || record.Checksum != expected {
		return false
	}
	observed := databaseTime(record.ObservedAt)
	if observed.Equal(record.ObservedAt) &&
		(record.BoundaryAt == nil || databaseTime(*record.BoundaryAt).Equal(*record.BoundaryAt)) {
		return true
	}
	record.ObservedAt = observed
	if record.BoundaryAt != nil {
		record.BoundaryAt = new(databaseTime(*record.BoundaryAt))
	}
	record.Checksum, err = record.ExpectedChecksum()
	return err == nil
}

func (tx *PlatformTx) validateUsageRecord(source domain.MeterSource, record *domain.UsageRecord, previous usageCounterPoint, compacted bool) string {
	const invalid = "usage record violates the Meter protocol"
	if !normalizeUsageRecord(record) {
		return invalid
	}
	if record.ObservedAt.IsZero() || record.ObservedAt.After(tx.now.Add(usageBoundaryWindow)) {
		return "node clock is outside the accepted window"
	}
	if compacted {
		return "usage record arrived after its accounting day was compacted"
	}
	if !validCounterBoundary(record.Boundary) ||
		(record.Boundary == domain.CounterBoundaryNone) != (record.BoundaryAt == nil) {
		return invalid
	}
	if record.BoundaryAt != nil {
		boundary := record.BoundaryAt.UTC()
		if boundary.After(record.ObservedAt.UTC()) || record.ObservedAt.UTC().Sub(boundary) > usageBoundaryWindow {
			return "counter boundary was sampled outside the accepted window"
		}
	}
	if source.ID == "" {
		return meterSourcePending
	}
	if source.HostID != record.HostID || source.InstallationID != record.InstallationID ||
		source.CounterEpoch != record.CounterEpoch || record.ObservedAt.Before(source.StartedAt) ||
		source.EndedAt != nil && record.ObservedAt.After(source.EndedAt.Add(usageBoundaryWindow)) {
		return "usage record does not match its MeterSource incarnation"
	}
	if previous.sequence == 0 {
		if record.Boundary != domain.CounterBoundarySourceStart || record.BoundaryAt == nil || !record.BoundaryAt.Equal(source.StartedAt) {
			return "MeterSource is missing its source_start baseline"
		}
	} else if terminalCounterBoundary(previous.boundary) {
		return "record follows a terminal counter boundary"
	} else if record.MonotonicNanos <= uint64(previous.monotonic) || !record.ObservedAt.After(previous.observedAt) {
		return "usage time is not monotonic"
	} else if record.IngressBytes < previous.ingress || record.EgressBytes < previous.egress {
		return "counter decreased without a new epoch"
	}
	return ""
}

func currentUsageACK(ctx context.Context, q sqlQueryer, hostID domain.HostID, installationID string) (uint64, error) {
	if err := requireCurrentHostInstallation(ctx, q, hostID, installationID); err != nil {
		return 0, err
	}
	return usageACK(ctx, q, hostID, installationID)
}

func usageACK(ctx context.Context, q sqlQueryer, hostID domain.HostID, installationID string) (uint64, error) {
	var ack uint64
	err := q.QueryRowContext(ctx, `SELECT contiguous_sequence FROM usage_ack_watermarks
		WHERE host_id = ? AND installation_id = ?`, hostID, installationID).Scan(&ack)
	if errorsIsNoRows(err) {
		return 0, nil
	}
	return ack, err
}

// UsageAcknowledgedSequence returns the central durable contiguous prefix for
// one exact Node installation.
func (s *Platform) UsageAcknowledgedSequence(ctx context.Context, hostID domain.HostID, installationID string) (uint64, error) {
	if hostID <= 0 || installationID == "" {
		return 0, fmt.Errorf("%w: usage stream identity is invalid", ErrInvalid)
	}
	return usageACK(ctx, s.db, hostID, installationID)
}

// RecordMeterIntegrityFailure records an integrity event and its notification together.
func (s *Platform) RecordMeterIntegrityFailure(ctx context.Context, hostID domain.HostID, installationID string, startedAt time.Time, reason string) error {
	if hostID <= 0 || installationID == "" || startedAt.IsZero() || reason == "" ||
		len(reason) > 128 || strings.ContainsAny(reason, "\x00\r\n") {
		return fmt.Errorf("%w: Meter integrity evidence is invalid", ErrInvalid)
	}
	startedAt = databaseTime(startedAt)
	return s.Write(ctx, func(tx *PlatformTx) error {
		if err := requireCurrentHostInstallation(ctx, tx.rw, hostID, installationID); err != nil {
			return err
		}
		// Panel detections have no stable start time. Node failures retain their exact intervals.
		if reason == meterLedgerMismatch || reason == meterACKGap {
			var open bool
			if err := tx.rw.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM meter_integrity_events
				WHERE host_id = ? AND installation_id = ? AND reason = ?
				AND resolved_at IS NULL)`, hostID, installationID, reason).Scan(&open); err != nil {
				return err
			}
			if open {
				return nil
			}
		}
		return tx.recordMeterIntegrityFailure(ctx, hostID, installationID, startedAt, reason)
	})
}

func (tx *PlatformTx) recordMeterIntegrityFailure(ctx context.Context, hostID domain.HostID, installationID string, startedAt time.Time, reason string) error {
	id, err := newID("meter-integrity")
	if err != nil {
		return err
	}
	inserted, err := tx.rw.ExecContext(ctx, `INSERT INTO meter_integrity_events (
			id, host_id, installation_id, started_at, reason, detected_at
		) VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT(host_id, installation_id, started_at, reason) DO NOTHING`,
		id, hostID, installationID, startedAt, reason, tx.now)
	if err != nil {
		return dbError(err)
	}
	if changed, err := inserted.RowsAffected(); err != nil || changed == 0 {
		return err
	}
	details, err := json.Marshal(map[string]any{
		"host_id": hostID, "installation_id": installationID,
		"started_at": startedAt, "reason": reason,
	})
	if err != nil {
		return err
	}
	_, err = tx.appendOutbox(ctx, "meter.integrity_failed", "host", fmt.Sprint(hostID), details)
	return err
}

// ResolveMeterIntegrityFailure closes one exact loss interval after the Node
// acknowledged prefix was drained and its active source epochs were rotated.
// The historical interval remains queryable and continues to mark only cycles
// it actually overlaps.
func (s *Platform) ResolveMeterIntegrityFailure(ctx context.Context,
	hostID domain.HostID, installationID string, startedAt time.Time, reason string,
	recoveredAt time.Time) error {
	if hostID <= 0 || installationID == "" || startedAt.IsZero() ||
		recoveredAt.Before(startedAt) || reason == "" || len(reason) > 128 ||
		strings.ContainsAny(reason, "\x00\r\n") {
		return fmt.Errorf("%w: Meter integrity recovery evidence is invalid", ErrInvalid)
	}
	startedAt, recoveredAt = databaseTime(startedAt), databaseTime(recoveredAt)
	return s.Write(ctx, func(tx *PlatformTx) error {
		if err := requireCurrentHostInstallation(ctx, tx.rw, hostID, installationID); err != nil {
			return err
		}
		id, err := newID("meter-integrity")
		if err != nil {
			return err
		}
		// The Manager may have been offline for the complete failure interval.
		// Persist the closed interval from the Node recovery marker before
		// updating an event that an earlier pull already observed.
		if _, err := tx.rw.ExecContext(ctx, `INSERT INTO meter_integrity_events (
			id, host_id, installation_id, started_at, reason, detected_at,
			resolved_at, resolution
		) VALUES (?, ?, ?, ?, ?, ?, ?, 'source_epoch_rotated_after_ack')
		ON CONFLICT(host_id, installation_id, started_at, reason) DO NOTHING`,
			id, hostID, installationID, startedAt, reason, tx.now, recoveredAt); err != nil {
			return dbError(err)
		}
		if _, err := tx.rw.ExecContext(ctx, `UPDATE meter_integrity_events SET
			resolved_at = ?, resolution = 'source_epoch_rotated_after_ack'
			WHERE host_id = ? AND installation_id = ? AND started_at = ?
			  AND reason = ? AND resolved_at IS NULL`, recoveredAt, hostID,
			installationID, startedAt, reason); err != nil {
			return dbError(err)
		}
		var storedRaw time.Time
		var resolution string
		if err := tx.rw.QueryRowContext(ctx, `SELECT resolved_at, resolution
			FROM meter_integrity_events WHERE host_id = ? AND installation_id = ?
			  AND started_at = ? AND reason = ?`, hostID, installationID,
			startedAt, reason).Scan(&storedRaw, &resolution); err != nil {
			return err
		}
		storedAt, err := readTime(storedRaw)
		if err != nil {
			return err
		}
		if !storedAt.Equal(recoveredAt) ||
			resolution != "source_epoch_rotated_after_ack" {
			return fmt.Errorf("%w: Meter integrity recovery differs", ErrConflict)
		}
		return nil
	})
}

func requireCurrentHostInstallation(ctx context.Context, q sqlQueryer, hostID domain.HostID, installationID string) error {
	var count int
	if err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM hosts
		WHERE id = ? AND installation_id = ? AND lifecycle = 'enrolled'`,
		hostID, installationID).Scan(&count); err != nil {
		return err
	}
	if count != 1 {
		return fmt.Errorf("%w: Host installation is not current", ErrConflict)
	}
	return nil
}

func (tx *PlatformTx) recordUsageGap(ctx context.Context, hostID domain.HostID, installationID string, first, last uint64, reason string, after, before *time.Time) (domain.UsageGap, error) {
	if first == 0 || last < first || last > math.MaxInt64 || reason == "" || len(reason) > 512 {
		return domain.UsageGap{}, fmt.Errorf("%w: usage gap is invalid", ErrInvalid)
	}
	id, err := newID("usage-gap")
	if err != nil {
		return domain.UsageGap{}, err
	}
	_, err = tx.rw.ExecContext(ctx, `INSERT INTO usage_gaps (
		id, host_id, installation_id, first_missing_sequence, last_missing_sequence,
		observed_after, observed_before, reason, detected_at
	) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
	ON CONFLICT(host_id, installation_id, first_missing_sequence) DO UPDATE SET
		last_missing_sequence = GREATEST(usage_gaps.last_missing_sequence, excluded.last_missing_sequence),
		observed_before = COALESCE(usage_gaps.observed_before, excluded.observed_before),
		reason = excluded.reason`, id, hostID, installationID, first, last,
		dbTimePtr(after), dbTimePtr(before), reason, databaseTime(tx.now))
	if err != nil {
		return domain.UsageGap{}, dbError(err)
	}
	return domain.UsageGap{
		ID: id, HostID: hostID, InstallationID: installationID,
		FirstMissingSequence: first, LastMissingSequence: last,
		ObservedAfter: after, ObservedBefore: before, Reason: reason, DetectedAt: tx.now,
	}, nil
}

func (tx *PlatformTx) previousGlobalUsageTime(ctx context.Context, hostID domain.HostID,
	installationID string, sequence uint64) (*time.Time, error) {
	var raw time.Time
	err := tx.rw.QueryRowContext(ctx, `SELECT observed_at FROM (
		SELECT record.sequence, record.observed_at FROM usage_records record
		WHERE record.host_id = ? AND record.installation_id = ? AND record.sequence < ?
		UNION ALL
		SELECT anchor.sequence, anchor.observed_at FROM usage_counter_anchors anchor
		JOIN meter_sources source ON source.id = anchor.source_id
		WHERE source.host_id = ? AND source.installation_id = ? AND anchor.sequence < ?
	) ORDER BY sequence DESC LIMIT 1`, hostID, installationID, sequence,
		hostID, installationID, sequence).Scan(&raw)
	if errorsIsNoRows(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	value, err := readTime(raw)
	if err != nil {
		return nil, err
	}
	return &value, nil
}

func validCounterBoundary(boundary domain.CounterBoundary) bool {
	switch boundary {
	case domain.CounterBoundaryNone, domain.CounterBoundarySourceStart,
		domain.CounterBoundaryCycle, domain.CounterBoundaryInterface,
		domain.CounterBoundaryServerStop, domain.CounterBoundaryMigration,
		domain.CounterBoundaryHostRestart, domain.CounterBoundaryNodeUpdate:
		return true
	default:
		return false
	}
}

func terminalCounterBoundary(boundary domain.CounterBoundary) bool {
	switch boundary {
	case domain.CounterBoundaryInterface, domain.CounterBoundaryServerStop,
		domain.CounterBoundaryMigration, domain.CounterBoundaryHostRestart,
		domain.CounterBoundaryNodeUpdate:
		return true
	default:
		return false
	}
}

func scanSignedBytes(sign int, raw databaseBytes) (domain.SignedBytes, error) {
	magnitude, err := readDBBytes(raw)
	if err != nil {
		return domain.SignedBytes{}, err
	}
	if sign < -1 || sign > 1 || sign == 0 && magnitude != 0 || sign != 0 && magnitude == 0 {
		return domain.SignedBytes{}, fmt.Errorf("stored signed byte quantity is invalid")
	}
	return domain.SignedBytes{Negative: sign < 0, Magnitude: magnitude}, nil
}

func applySignedBytes(value domain.Bytes, delta domain.SignedBytes) (domain.Bytes, error) {
	if delta.Negative {
		if delta.Magnitude > value {
			return 0, fmt.Errorf("byte quantity underflows")
		}
		return value - delta.Magnitude, nil
	}
	return addBytes(value, delta.Magnitude)
}

func addBytes(left, right domain.Bytes) (domain.Bytes, error) {
	value, carry := bits.Add64(uint64(left), uint64(right), 0)
	if carry != 0 {
		return 0, fmt.Errorf("byte quantity overflows uint64")
	}
	return domain.Bytes(value), nil
}
