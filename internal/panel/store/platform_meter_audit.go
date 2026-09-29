package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/Ithildur/virtoka/internal/domain"
)

// ErrMeterLedgerMismatch means retained Node and Panel records have different checksums.
var ErrMeterLedgerMismatch = errors.New("Node and Panel Meter ledgers differ")

const (
	meterLedgerMismatch = "node_panel_ledger_mismatch"
	meterACKGap         = "node_ack_ahead_of_ledger"
)

// RecordMeterAuditFailure reports a mismatch in retained ledger evidence.
func (s *Platform) RecordMeterAuditFailure(ctx context.Context, hostID domain.HostID,
	installationID string, detectedAt time.Time) error {
	return s.RecordMeterIntegrityFailure(ctx, hostID, installationID, detectedAt, meterLedgerMismatch)
}

// RecordMeterACKGap reports a Node ACK whose missing prefix can no longer be replayed.
func (s *Platform) RecordMeterACKGap(ctx context.Context, hostID domain.HostID, installationID string) error {
	return s.RecordMeterIntegrityFailure(ctx, hostID, installationID, time.Now().UTC(), meterACKGap)
}

// CompareUsageRecords compares retained immutable evidence without changing
// records or ACKs. Concurrent ingestion may advance the ACK independently.
func (s *Platform) CompareUsageRecords(ctx context.Context, hostID domain.HostID,
	installationID string, records []domain.UsageRecord) error {
	if hostID <= 0 || installationID == "" || len(records) == 0 || len(records) > maximumUsageBatch {
		return fmt.Errorf("%w: Meter audit identity or size is invalid", ErrInvalid)
	}
	for index, record := range records {
		if record.HostID != hostID || record.InstallationID != installationID ||
			record.Sequence == 0 || record.Sequence > math.MaxInt64 ||
			index > 0 && record.Sequence != records[index-1].Sequence+1 {
			return fmt.Errorf("%w: Meter audit records have invalid stream identities", ErrInvalid)
		}
		checksum, err := record.ExpectedChecksum()
		if err != nil || checksum != record.Checksum {
			return fmt.Errorf("%w: Meter audit record checksum is invalid", ErrInvalid)
		}
	}
	missing, err := compareUsageEvidence(ctx, s.db, records)
	if err != nil {
		return err
	}
	if len(missing) != 0 {
		// Retention may have compacted old rows. Absence alone is not a mismatch.
		return fmt.Errorf("%w: Meter audit evidence is unavailable", ErrNotFound)
	}
	return nil
}

// compareUsageEvidence checks one contiguous stream range and returns missing
// records in sequence order. Only the ingestion transaction may restore them.
func compareUsageEvidence(ctx context.Context, query sqlRowsQueryer, records []domain.UsageRecord) ([]domain.UsageRecord, error) {
	first, last := records[0], records[len(records)-1]
	rows, err := query.QueryContext(ctx, `SELECT sequence, checksum FROM usage_records
		WHERE host_id = ? AND installation_id = ? AND sequence BETWEEN ? AND ?
		UNION ALL SELECT sequence, checksum FROM usage_rejections
		WHERE host_id = ? AND installation_id = ? AND sequence BETWEEN ? AND ?`,
		first.HostID, first.InstallationID, first.Sequence, last.Sequence,
		first.HostID, first.InstallationID, first.Sequence, last.Sequence)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	seen := make([]bool, len(records))
	for rows.Next() {
		var sequence uint64
		var checksum string
		if err := rows.Scan(&sequence, &checksum); err != nil {
			return nil, err
		}
		index := sequence - first.Sequence
		if checksum != records[index].Checksum {
			// Older Node archives carry the original nanosecond checksum.
			record := records[index]
			if !normalizeUsageRecord(&record) || record.Checksum != checksum {
				return nil, fmt.Errorf("%w: sequence %d differs", ErrMeterLedgerMismatch, sequence)
			}
		}
		seen[index] = true
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	var missing []domain.UsageRecord
	for i, present := range seen {
		if !present {
			missing = append(missing, records[i])
		}
	}
	return missing, nil
}

// ResolveMeterAudit ends a Panel audit incident after explicit administrative
// review. Historical loss evidence remains; Node-owned failures cannot be closed here.
func (tx *PlatformTx) ResolveMeterAudit(ctx context.Context, hostID domain.HostID,
	eventID, reason string) (domain.MeterIntegrityEvent, error) {
	if hostID <= 0 || eventID == "" || strings.TrimSpace(reason) != reason || reason == "" ||
		len(reason) > 512 || strings.ContainsAny(reason, "\x00\r\n") {
		return domain.MeterIntegrityEvent{}, fmt.Errorf("%w: Meter audit resolution requires an event and a reason", ErrInvalid)
	}
	event := domain.MeterIntegrityEvent{HostID: hostID, ID: eventID}
	var started, detected time.Time
	var resolved sql.NullTime
	if err := tx.rw.QueryRowContext(ctx, `SELECT installation_id, started_at, reason,
		detected_at, resolved_at, resolution FROM meter_integrity_events
		WHERE id = ? AND host_id = ? FOR UPDATE`, eventID, hostID).Scan(
		&event.InstallationID, &started, &event.Reason, &detected, &resolved, &event.Resolution); err != nil {
		if errorsIsNoRows(err) {
			return domain.MeterIntegrityEvent{}, ErrNotFound
		}
		return domain.MeterIntegrityEvent{}, dbError(err)
	}
	if event.Reason != meterLedgerMismatch || resolved.Valid {
		return domain.MeterIntegrityEvent{}, fmt.Errorf("%w: event is not an unresolved Panel Meter audit", ErrConflict)
	}
	if err := requireCurrentHostInstallation(ctx, tx.rw, hostID, event.InstallationID); err != nil {
		return domain.MeterIntegrityEvent{}, err
	}
	event.StartedAt = started.UTC()
	event.DetectedAt = detected.UTC()
	event.ResolvedAt = new(tx.now)
	event.Resolution = "administrator_review: " + reason
	if _, err := tx.rw.ExecContext(ctx, `UPDATE meter_integrity_events
		SET resolved_at = ?, resolution = ? WHERE id = ?`, databaseTime(tx.now), event.Resolution, eventID); err != nil {
		return domain.MeterIntegrityEvent{}, dbError(err)
	}

	return event, nil
}
