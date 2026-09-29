// Package meter owns the crash-recoverable Node usage outbox.
package meter

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/nodeproto"
	_ "modernc.org/sqlite"
)

const (
	storeSchemaVersion     = 7
	usageRecordVersion     = 1
	meterDatabaseName      = "meter.sqlite3"
	localHistoryRetention  = 90 * 24 * time.Hour
	maximumBlockRecords    = 5_000
	maximumBlockPlainBytes = 64 << 20
)

var (
	// ErrFull means the hard local outbox limit was reached without overwriting data.
	ErrFull = errors.New("Meter outbox capacity exhausted")
	// ErrConflict means an ACK or immutable record contradicts durable state.
	ErrConflict = errors.New("Meter outbox state conflict")
	// ErrSourceCapacity means the fixed per-Host active NIC limit is reached.
	ErrSourceCapacity = errors.New("Meter active source capacity exhausted")
)

// Status is a detached health snapshot.
type Status struct {
	Records          uint64
	Bytes            uint64
	Acknowledged     uint64
	LatestSequence   uint64
	IntegrityFailed  bool
	IncompleteSince  *time.Time
	IncompleteReason string
	RecoveredSince   *time.Time
	RecoveredReason  string
	RecoveredAt      *time.Time
}

type historySample struct {
	SourceID       domain.MeterSourceID `json:"source_id"`
	CounterEpoch   uint64               `json:"counter_epoch"`
	ObservedAt     time.Time            `json:"observed_at"`
	MonotonicNanos uint64               `json:"monotonic_nanos"`
	IngressBytes   domain.Bytes         `json:"ingress_bytes"`
	EgressBytes    domain.Bytes         `json:"egress_bytes"`
}

// Store is the Node-local Meter SQLite database. Counter collection writes
// only here; Manager connectivity is outside this ownership boundary.
type Store struct {
	mu             sync.Mutex
	installationID string
	db             *sql.DB
	compressor     *gzip.Writer
	records        uint64
	bytes          uint64
	latest         uint64
	ack            uint64
	failure        *integrityFailure
	recovered      *integrityRecovery
	now            func() time.Time
}

type integrityFailure struct {
	Since  time.Time
	Reason string
}

type integrityRecovery struct {
	StartedAt   time.Time
	Reason      string
	RecoveredAt time.Time
}

// Open creates or validates one root-owned Node Meter database.
func Open(root, installationID string) (*Store, error) {
	return open(root, installationID, false)
}

// Initialize prepares the Node Meter store, replacing an incompatible local schema on explicit host initialization.
func Initialize(root, installationID string) error {
	s, err := open(root, installationID, true)
	if err != nil {
		return err
	}
	return s.Close()
}

func open(root, installationID string, resetIncompatible bool) (*Store, error) {
	if !validStoreIdentity(root, installationID) {
		return nil, fmt.Errorf("Meter store configuration is invalid")
	}
	if err := secureDirectory(root); err != nil {
		return nil, err
	}
	path := filepath.Join(root, meterDatabaseName)
	database, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, fmt.Errorf("open Meter database: %w", err)
	}
	database.SetMaxOpenConns(1)
	database.SetMaxIdleConns(1)
	store := &Store{installationID: installationID, db: database, now: time.Now}
	err = store.initialize(resetIncompatible)
	if err == nil && !resetIncompatible {
		err = store.loadState(false)
	}
	if err != nil {
		_ = database.Close()
		return nil, err
	}
	if err := os.Chmod(path, 0o600); err != nil {
		_ = database.Close()
		return nil, fmt.Errorf("secure Meter database: %w", err)
	}
	return store, nil
}

// Close releases the local SQLite handle.
func (store *Store) Close() error {
	if store == nil || store.db == nil {
		return nil
	}
	return store.db.Close()
}

// Inspect validates an existing database without creating or modifying Node state.
func Inspect(root, installationID string) error {
	if !validStoreIdentity(root, installationID) {
		return fmt.Errorf("Meter store configuration is invalid")
	}
	if err := inspectPrivateDirectory(root); err != nil {
		return err
	}
	path := filepath.Join(root, meterDatabaseName)
	if err := inspectPrivateFile(path); err != nil {
		return err
	}
	database, err := sql.Open("sqlite", "file:"+path+"?mode=ro")
	if err != nil {
		return fmt.Errorf("open Meter database read-only: %w", err)
	}
	database.SetMaxOpenConns(1)
	defer database.Close()
	if _, err := database.Exec(`PRAGMA query_only = ON; PRAGMA busy_timeout = 5000`); err != nil {
		return fmt.Errorf("configure Meter inspection: %w", err)
	}
	store := &Store{installationID: installationID, db: database, now: time.Now}
	if err := store.loadState(true); err != nil {
		return err
	}
	if _, err := store.loadSourcesLocked(); err != nil {
		return err
	}
	if _, err := store.loadQuotasLocked(); err != nil {
		return err
	}
	return nil
}

func validStoreIdentity(root, installationID string) bool {
	return filepath.IsAbs(root) && !strings.ContainsAny(root, "\x00?") && safeID(installationID)
}

func (store *Store) initialize(resetIncompatible bool) error {
	ctx := context.Background()
	if _, err := store.db.ExecContext(ctx, `PRAGMA busy_timeout = 5000; PRAGMA foreign_keys = ON; PRAGMA synchronous = FULL`); err != nil {
		return fmt.Errorf("configure Meter database: %w", err)
	}
	var journalMode string
	if err := store.db.QueryRowContext(ctx, `PRAGMA journal_mode = WAL`).Scan(&journalMode); err != nil {
		return fmt.Errorf("enable Meter WAL: %w", err)
	}
	if !strings.EqualFold(journalMode, "wal") {
		return fmt.Errorf("enable Meter WAL: SQLite selected %q", journalMode)
	}
	tx, err := store.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var found bool
	if err := tx.QueryRow(`SELECT EXISTS (SELECT 1 FROM sqlite_schema WHERE type='table' AND name='meter_meta')`).Scan(&found); err != nil {
		return err
	}
	if found {
		var version int
		var installationID string
		if err := tx.QueryRow(`SELECT schema_version, installation_id FROM meter_meta WHERE singleton=1`).Scan(&version, &installationID); err != nil {
			return err
		}
		if version == storeSchemaVersion {
			if installationID != store.installationID {
				return fmt.Errorf("Meter database belongs to another installation")
			}
			return nil
		}
		if !resetIncompatible {
			return fmt.Errorf("unsupported Meter database version %d; run virtoka-node-cli init", version)
		}
		if _, err := tx.Exec(`DROP TABLE meter_meta; DROP TABLE IF EXISTS meter_records;
			DROP TABLE IF EXISTS meter_record_archives; DROP TABLE IF EXISTS meter_record_blocks;
			DROP TABLE IF EXISTS meter_sources; DROP TABLE IF EXISTS meter_source_archives;
			DROP TABLE IF EXISTS meter_history; DROP TABLE IF EXISTS meter_quotas; DROP TABLE IF EXISTS meter_epochs;`); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, `
		CREATE TABLE IF NOT EXISTS meter_meta (
			singleton INTEGER PRIMARY KEY CHECK (singleton = 1),
			schema_version INTEGER NOT NULL,
			installation_id TEXT NOT NULL,
			latest_sequence INTEGER NOT NULL,
			acknowledged_sequence INTEGER NOT NULL,
			record_count INTEGER NOT NULL,
			record_bytes INTEGER NOT NULL,
			incomplete_since TEXT,
			incomplete_reason TEXT,
			last_recovery_started_at TEXT,
			last_recovery_reason TEXT,
			last_recovered_at TEXT,
			CHECK (latest_sequence >= acknowledged_sequence),
			CHECK (record_count >= 0 AND record_bytes >= 0),
			CHECK ((incomplete_since IS NULL) = (incomplete_reason IS NULL)),
			CHECK ((last_recovery_started_at IS NULL) = (last_recovery_reason IS NULL)
			  AND (last_recovery_started_at IS NULL) = (last_recovered_at IS NULL))
		);
		CREATE TABLE IF NOT EXISTS meter_record_blocks (
			first_sequence INTEGER PRIMARY KEY CHECK (first_sequence > 0),
			last_sequence INTEGER NOT NULL CHECK (last_sequence >= first_sequence),
			first_observed_at TEXT NOT NULL,
			last_observed_at TEXT NOT NULL,
			record_count INTEGER NOT NULL CHECK (record_count > 0 AND record_count <= 5000),
			encoded_size INTEGER NOT NULL CHECK (encoded_size > 0),
			checksum TEXT NOT NULL,
			payload BLOB NOT NULL,
			UNIQUE (last_sequence),
			CHECK (record_count = last_sequence - first_sequence + 1),
			CHECK (last_observed_at >= first_observed_at)
		);
		CREATE INDEX IF NOT EXISTS meter_record_blocks_time
			ON meter_record_blocks(last_observed_at, last_sequence);
			CREATE TABLE IF NOT EXISTS meter_sources (
				source_id TEXT PRIMARY KEY,
				checksum TEXT NOT NULL,
				payload BLOB NOT NULL
			);
			CREATE TABLE IF NOT EXISTS meter_source_archives (
				source_id TEXT PRIMARY KEY,
				ended_at TEXT NOT NULL,
				checksum TEXT NOT NULL,
				payload BLOB NOT NULL
			);
			CREATE INDEX IF NOT EXISTS meter_source_archives_time
				ON meter_source_archives(ended_at, source_id);
			CREATE TABLE IF NOT EXISTS meter_history (
				id INTEGER PRIMARY KEY AUTOINCREMENT,
				captured_at TEXT NOT NULL,
				sample_count INTEGER NOT NULL CHECK (sample_count > 0),
				encoded_size INTEGER NOT NULL CHECK (encoded_size > 0),
				checksum TEXT NOT NULL,
				payload BLOB NOT NULL
			);
			CREATE INDEX IF NOT EXISTS meter_history_time
				ON meter_history(captured_at, id);
			CREATE TABLE IF NOT EXISTS meter_quotas (
				quota_id TEXT PRIMARY KEY,
				checksum TEXT NOT NULL,
				payload BLOB NOT NULL
			);
		CREATE TABLE IF NOT EXISTS meter_epochs (
			server_id TEXT NOT NULL,
			nic_id TEXT NOT NULL,
			last_epoch INTEGER NOT NULL CHECK (last_epoch > 0),
			PRIMARY KEY (server_id, nic_id)
		);
		INSERT INTO meter_meta (
			singleton, schema_version, installation_id, latest_sequence,
			acknowledged_sequence, record_count, record_bytes
		) VALUES (1, ?, ?, 0, 0, 0, 0)
		ON CONFLICT(singleton) DO NOTHING
	`, storeSchemaVersion, store.installationID); err != nil {
		return fmt.Errorf("initialize Meter database: %w", err)
	}
	return tx.Commit()
}

func (store *Store) loadState(checkIntegrity bool) error {
	if checkIntegrity {
		var result string
		if err := store.db.QueryRow(`PRAGMA quick_check(1)`).Scan(&result); err != nil {
			return fmt.Errorf("check Meter database integrity: %w", err)
		}
		if result != "ok" {
			return fmt.Errorf("Meter database integrity check failed")
		}
	}
	var (
		version         uint32
		installationID  string
		latest          int64
		ack             int64
		records         int64
		encodedBytes    int64
		incompleteSince sql.NullString
		failureReason   sql.NullString
		recoveredSince  sql.NullString
		recoveredReason sql.NullString
		recoveredAt     sql.NullString
	)
	if err := store.db.QueryRow(`
		SELECT schema_version, installation_id, latest_sequence,
		       acknowledged_sequence, record_count, record_bytes,
		       incomplete_since, incomplete_reason,
		       last_recovery_started_at, last_recovery_reason, last_recovered_at
		FROM meter_meta WHERE singleton = 1
	`).Scan(&version, &installationID, &latest, &ack, &records, &encodedBytes,
		&incompleteSince, &failureReason, &recoveredSince, &recoveredReason,
		&recoveredAt); err != nil {
		return fmt.Errorf("read Meter state: %w", err)
	}
	if version != storeSchemaVersion || installationID != store.installationID ||
		latest < 0 || ack < 0 || records < 0 || encodedBytes < 0 || uint64(encodedBytes) > uint64(domain.MeterStoreMaximumBytes) {
		return fmt.Errorf("Meter database state is incompatible")
	}
	var pendingBytes int64
	if err := store.db.QueryRow(`SELECT COALESCE(SUM(encoded_size), 0) FROM meter_record_blocks WHERE last_sequence > ?`, ack).Scan(&pendingBytes); err != nil {
		return err
	}
	if records != latest-ack || pendingBytes != encodedBytes {
		return fmt.Errorf("Meter backlog metadata does not match retained blocks")
	}
	store.latest = uint64(latest)
	store.ack = uint64(ack)
	store.records = uint64(records)
	store.bytes = uint64(encodedBytes)
	if err := store.validateBlockIndex(); err != nil {
		return err
	}
	if checkIntegrity {
		if err := store.validateHistory(0); err != nil {
			return err
		}
	} else if err := store.validateHistory(1); err != nil {
		return err
	}
	if incompleteSince.Valid {
		since, err := time.Parse(time.RFC3339Nano, incompleteSince.String)
		if err != nil || !failureReason.Valid || !safeReason(failureReason.String) {
			return fmt.Errorf("Meter database integrity state is invalid")
		}
		store.failure = &integrityFailure{Since: since.UTC(), Reason: failureReason.String}
	} else if failureReason.Valid {
		return fmt.Errorf("Meter database integrity state is invalid")
	}
	if recoveredSince.Valid || recoveredReason.Valid || recoveredAt.Valid {
		if !recoveredSince.Valid || !recoveredReason.Valid || !recoveredAt.Valid ||
			!safeReason(recoveredReason.String) {
			return fmt.Errorf("Meter database recovery state is invalid")
		}
		started, err := time.Parse(time.RFC3339Nano, recoveredSince.String)
		if err != nil {
			return fmt.Errorf("Meter database recovery state is invalid")
		}
		ended, err := time.Parse(time.RFC3339Nano, recoveredAt.String)
		if err != nil || ended.Before(started) {
			return fmt.Errorf("Meter database recovery state is invalid")
		}
		store.recovered = &integrityRecovery{StartedAt: started.UTC(),
			Reason: recoveredReason.String, RecoveredAt: ended.UTC()}
	}
	return nil
}

func (store *Store) validateBlockIndex() error {
	rows, err := store.db.Query(`SELECT first_sequence, last_sequence
		FROM meter_record_blocks ORDER BY first_sequence`)
	if err != nil {
		return fmt.Errorf("read Meter journal index: %w", err)
	}
	defer rows.Close()
	var previous uint64
	for rows.Next() {
		var first, last uint64
		if err := rows.Scan(&first, &last); err != nil {
			return err
		}
		if first == 0 || last < first || last > store.latest || previous != 0 && first != previous+1 || previous == 0 && first > store.ack+1 {
			return fmt.Errorf("Meter journal sequence index is invalid")
		}
		previous = last
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if (previous != 0 || store.records != 0) && previous != store.latest {
		return fmt.Errorf("Meter journal is missing its last records")
	}
	return nil
}

// appendBatch commits one sampling interval and its source checkpoints in one
// transaction. This is the normal high-cardinality collector path.
func (store *Store) appendBatch(records []domain.UsageRecord, sources []sourceRecord) ([]domain.UsageRecord, error) {
	store.mu.Lock()
	defer store.mu.Unlock()
	if len(records) == 0 {
		if len(sources) == 0 {
			return nil, nil
		}
		return nil, store.saveSourceCheckpointsLocked(sources)
	}
	return store.appendRecordsLocked(records, func([]domain.UsageRecord) []sourceRecord {
		return sources
	})
}

// appendSource atomically commits one observation and the source state derived
// from its persistence-owned sequence. The source is never visible in a phase
// that requires an outbox record which can be acknowledged independently.
func (store *Store) appendSource(
	record domain.UsageRecord,
	build func(domain.UsageRecord) sourceRecord,
) (domain.UsageRecord, sourceRecord, error) {
	store.mu.Lock()
	defer store.mu.Unlock()
	var source sourceRecord
	records, err := store.appendRecordsLocked([]domain.UsageRecord{record}, func(prepared []domain.UsageRecord) []sourceRecord {
		source = build(prepared[0])
		return []sourceRecord{source}
	})
	if err != nil {
		return domain.UsageRecord{}, sourceRecord{}, err
	}
	return records[0], source, nil
}

func (store *Store) appendRecordsLocked(
	records []domain.UsageRecord,
	buildSources func([]domain.UsageRecord) []sourceRecord,
) ([]domain.UsageRecord, error) {
	if uint64(len(records)) > uint64(math.MaxInt64)-store.latest {
		return nil, fmt.Errorf("Meter sequence is exhausted")
	}
	prepared := make([]domain.UsageRecord, len(records))
	for index := range records {
		record := records[index]
		if record.HostID != 0 || record.InstallationID != "" || record.Sequence != 0 || record.Checksum != "" {
			return nil, fmt.Errorf("Meter collector supplied persistence-owned fields")
		}
		record.InstallationID = store.installationID
		record.Sequence = store.latest + uint64(index) + 1
		record.RecordVersion = usageRecordVersion
		if err := validateRecordFields(record, store.installationID); err != nil {
			return nil, err
		}
		checksum, err := record.ExpectedChecksum()
		if err != nil {
			return nil, err
		}
		record.Checksum = checksum
		prepared[index] = record
	}
	sources := buildSources(prepared)
	tx, err := store.db.Begin()
	if err != nil {
		return nil, fmt.Errorf("begin Meter append: %w", err)
	}
	defer tx.Rollback()
	var addedBytes uint64
	for block := range slices.Chunk(prepared, maximumBlockRecords) {
		payload, err := store.encodeBlockLocked(block)
		if err != nil {
			return nil, err
		}
		addedBytes += uint64(len(payload))
		if addedBytes > uint64(domain.MeterStoreMaximumBytes)-store.bytes {
			if err := tx.Rollback(); err != nil {
				return nil, err
			}
			if err := store.markIncompleteLocked("meter_store_capacity_exhausted"); err != nil {
				return nil, err
			}
			return nil, ErrFull
		}
		first, last := block[0].ObservedAt, block[0].ObservedAt
		for _, record := range block[1:] {
			if record.ObservedAt.Before(first) {
				first = record.ObservedAt
			}
			if record.ObservedAt.After(last) {
				last = record.ObservedAt
			}
		}
		if _, err := tx.Exec(`INSERT INTO meter_record_blocks (first_sequence, last_sequence,
			first_observed_at, last_observed_at, record_count, encoded_size, checksum, payload)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?)`, block[0].Sequence, block[len(block)-1].Sequence,
			databaseTime(first), databaseTime(last), len(block), len(payload), digestBytes(payload), payload); err != nil {
			return nil, fmt.Errorf("append Meter record block: %w", err)
		}
	}
	if err := upsertSources(tx, sources); err != nil {
		return nil, err
	}
	if err := store.appendHistoryLocked(tx, sources); err != nil {
		return nil, err
	}
	if err := store.pruneLocalHistory(tx, store.now().UTC().Add(-localHistoryRetention)); err != nil {
		return nil, err
	}
	latest := prepared[len(prepared)-1].Sequence
	result, err := tx.Exec(`
		UPDATE meter_meta
		SET latest_sequence = ?, record_count = record_count + ?, record_bytes = record_bytes + ?
		WHERE singleton = 1 AND latest_sequence = ?
	`, latest, len(prepared), addedBytes, store.latest)
	if err != nil {
		return nil, fmt.Errorf("advance Meter sequence: %w", err)
	}
	if changed, err := result.RowsAffected(); err != nil || changed != 1 {
		return nil, fmt.Errorf("Meter sequence changed concurrently")
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("commit Meter append: %w", err)
	}
	store.latest = latest
	store.records += uint64(len(prepared))
	store.bytes += addedBytes
	return prepared, nil
}

// Pull returns the exact encoded ledger batch checked against the byte limit
// and metadata from the same snapshot, without deleting any records.
// A request behind the local ACK is served from the retained archive, which
// makes a Panel restore a replay instead of an integrity incident.
func (store *Store) Pull(after uint64, maximumRecords uint32, maximumBytes uint64) ([]byte, nodeproto.MeterPullResponse, error) {
	if after > math.MaxInt64 || maximumRecords == 0 || maximumRecords > 5_000 || maximumBytes < 1024 || maximumBytes > 64<<20 {
		return nil, nodeproto.MeterPullResponse{}, fmt.Errorf("Meter pull bounds are invalid")
	}
	batch, status, err := store.readLedger(after, int(maximumRecords))
	if err != nil {
		return nil, nodeproto.MeterPullResponse{}, err
	}
	for {
		raw, err := json.Marshal(batch)
		if err != nil {
			return nil, nodeproto.MeterPullResponse{}, err
		}
		if uint64(len(raw)) <= maximumBytes {
			return raw, status.pullMetadata(store.installationID, batch), nil
		}
		keep := int(uint64(len(batch.Records)) * maximumBytes / uint64(len(raw)))
		if keep < 1 {
			return nil, nodeproto.MeterPullResponse{}, fmt.Errorf("Meter pull bound cannot contain one ledger fact")
		}
		batch.Records = batch.Records[:keep]
		// Facts are ordered by first appearance, so a record prefix also
		// needs only a prefix of the facts already read from SQLite.
		count := 0
		for _, record := range batch.Records {
			if count < len(batch.Sources) && record.SourceID == batch.Sources[count].SourceID {
				count++
			}
		}
		batch.Sources = batch.Sources[:count]
	}
}

func (store *Store) readLedger(after uint64, limit int) (nodeproto.MeterLedgerBatch, Status, error) {
	store.mu.Lock()
	defer store.mu.Unlock()
	records, err := store.loadRecordBlocksLocked(after, limit)
	if err != nil {
		return nodeproto.MeterLedgerBatch{}, Status{}, err
	}
	sources, err := store.sourceFactsLocked(records)
	if err != nil {
		return nodeproto.MeterLedgerBatch{}, Status{}, err
	}
	return nodeproto.MeterLedgerBatch{Sources: sources, Records: records}, store.statusLocked(), nil
}

func (status Status) pullMetadata(installationID string, batch nodeproto.MeterLedgerBatch) nodeproto.MeterPullResponse {
	metadata := nodeproto.MeterPullResponse{
		InstallationID:    installationID,
		SourceCount:       uint32(len(batch.Sources)),
		RecordCount:       uint32(len(batch.Records)),
		LocalAcknowledged: status.Acknowledged, LatestSequence: status.LatestSequence,
		IntegrityFailed: status.IntegrityFailed, IncompleteSince: status.IncompleteSince,
		IncompleteReason: status.IncompleteReason,
		RecoveredSince:   status.RecoveredSince, RecoveredReason: status.RecoveredReason,
		RecoveredAt: status.RecoveredAt,
	}
	if len(batch.Records) != 0 {
		metadata.FirstSequence = batch.Records[0].Sequence
		metadata.LastSequence = batch.Records[len(batch.Records)-1].Sequence
	}
	return metadata
}

func (store *Store) loadRecordBlocksLocked(after uint64, limit int) ([]domain.UsageRecord, error) {
	if after >= store.latest {
		return []domain.UsageRecord{}, nil
	}
	rows, err := store.db.Query(`SELECT first_sequence, last_sequence, record_count,
		checksum, payload FROM meter_record_blocks
		WHERE last_sequence > ? ORDER BY last_sequence`, after)
	if err != nil {
		return nil, fmt.Errorf("read Meter record blocks: %w", err)
	}
	defer rows.Close()
	records := make([]domain.UsageRecord, 0, min(uint64(limit), store.latest-after))
	for len(records) < limit && rows.Next() {
		var first, last uint64
		var count int
		var checksum string
		var payload []byte
		if err := rows.Scan(&first, &last, &count, &checksum, &payload); err != nil {
			return nil, err
		}
		if checksum != digestBytes(payload) {
			return nil, fmt.Errorf("Meter record block checksum does not match")
		}
		archived, err := decodeRecordBlock(payload)
		if err != nil || len(archived) != count || len(archived) == 0 ||
			archived[0].Sequence != first || archived[len(archived)-1].Sequence != last {
			return nil, fmt.Errorf("Meter record block is invalid")
		}
		for index, record := range archived {
			if validateRecord(record, store.installationID) != nil ||
				index > 0 && record.Sequence != archived[index-1].Sequence+1 {
				return nil, fmt.Errorf("Meter record block contains invalid evidence")
			}
			if record.Sequence <= after {
				continue
			}
			records = append(records, record)
			if len(records) == limit {
				break
			}
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return records, nil
}

func (store *Store) sourceFactsLocked(records []domain.UsageRecord) ([]nodeproto.MeterSourceState, error) {
	// Preserve first appearance in the ledger regardless of SQLite row order.
	var ordered []domain.MeterSourceID
	positions := make(map[domain.MeterSourceID]int)
	for _, record := range records {
		if _, exists := positions[record.SourceID]; exists {
			continue
		}
		positions[record.SourceID] = len(ordered)
		ordered = append(ordered, record.SourceID)
	}
	facts := make([]nodeproto.MeterSourceState, len(ordered))
	const queryBatch = 400
	for ids := range slices.Chunk(ordered, queryBatch) {
		marks := strings.TrimSuffix(strings.Repeat("?,", len(ids)), ",")
		args := make([]any, 0, len(ids)*2)
		for _, id := range ids {
			args = append(args, id)
		}
		args = append(args, args...)
		rows, err := store.db.Query(`SELECT source_id, checksum, payload FROM meter_sources
			WHERE source_id IN (`+marks+`)
			UNION ALL
			SELECT source_id, checksum, payload FROM meter_source_archives
			WHERE source_id IN (`+marks+`)`, args...)
		if err != nil {
			return nil, fmt.Errorf("read Meter source history: %w", err)
		}
		for rows.Next() {
			var id domain.MeterSourceID
			var checksum string
			var payload []byte
			if err := rows.Scan(&id, &checksum, &payload); err != nil {
				_ = rows.Close()
				return nil, err
			}
			var source sourceRecord
			if checksum != digestBytes(payload) || strictJSON(payload, &source) != nil ||
				validateSourceRecord(source) != nil || source.SourceID != id {
				_ = rows.Close()
				return nil, fmt.Errorf("Meter source archive is invalid")
			}
			index := positions[id]
			if facts[index].SourceID != "" {
				_ = rows.Close()
				return nil, fmt.Errorf("Meter source history is duplicated")
			}
			facts[index] = source.protocol()
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return nil, fmt.Errorf("iterate Meter source history: %w", err)
		}
		if err := rows.Close(); err != nil {
			return nil, err
		}
	}
	for i := range facts {
		if facts[i].SourceID == "" {
			return nil, fmt.Errorf("Meter record source history is unavailable")
		}
	}
	return facts, nil
}

// Ledger and history blocks share a compressor under store.mu. Each block
// is an independent gzip stream with its own checksum.
func (store *Store) encodeBlockLocked(block any) ([]byte, error) {
	raw, err := json.Marshal(block)
	if err != nil {
		return nil, err
	}
	var compressed bytes.Buffer
	if store.compressor == nil {
		store.compressor, err = gzip.NewWriterLevel(&compressed, gzip.BestSpeed)
		if err != nil {
			return nil, err
		}
	} else {
		store.compressor.Reset(&compressed)
	}
	if _, err := store.compressor.Write(raw); err != nil {
		_ = store.compressor.Close()
		return nil, err
	}
	if err := store.compressor.Close(); err != nil {
		return nil, err
	}
	return compressed.Bytes(), nil
}

func decodeRecordBlock(payload []byte) ([]domain.UsageRecord, error) {
	reader, err := gzip.NewReader(bytes.NewReader(payload))
	if err != nil {
		return nil, err
	}
	defer reader.Close()
	raw, err := io.ReadAll(io.LimitReader(reader, maximumBlockPlainBytes+1))
	if err != nil || len(raw) > maximumBlockPlainBytes {
		return nil, fmt.Errorf("Meter record block exceeds its bound")
	}
	var records []domain.UsageRecord
	if strictJSON(raw, &records) != nil {
		return nil, fmt.Errorf("Meter record block JSON is invalid")
	}
	return records, nil
}

// Acknowledge advances the contiguous watermark; journal payloads stay in place.
func (store *Store) Acknowledge(sequence uint64) (uint64, error) {
	store.mu.Lock()
	defer store.mu.Unlock()
	if sequence <= store.ack {
		return store.ack, nil
	}
	if sequence > store.latest || sequence > math.MaxInt64 {
		return store.ack, ErrConflict
	}
	tx, err := store.db.Begin()
	if err != nil {
		return store.ack, fmt.Errorf("begin Meter acknowledgement: %w", err)
	}
	defer tx.Rollback()
	removedRecords := sequence - store.ack
	var removedBytes uint64
	// A partially acknowledged block still occupies its full backlog capacity.
	if err := tx.QueryRow(`SELECT COALESCE(SUM(encoded_size),0) FROM meter_record_blocks
		WHERE last_sequence > ? AND last_sequence <= ?`, store.ack, sequence).Scan(&removedBytes); err != nil {
		return store.ack, err
	}
	result, err := tx.Exec(`
		UPDATE meter_meta
		SET acknowledged_sequence = ?, record_count = record_count - ?, record_bytes = record_bytes - ?
		WHERE singleton = 1 AND acknowledged_sequence = ?
	`, sequence, removedRecords, removedBytes, store.ack)
	if err != nil {
		return store.ack, fmt.Errorf("persist Meter acknowledgement: %w", err)
	}
	if changed, err := result.RowsAffected(); err != nil || changed != 1 {
		return store.ack, ErrConflict
	}
	if err := store.pruneLocalHistory(tx, store.now().UTC().Add(-localHistoryRetention)); err != nil {
		return store.ack, err
	}
	if err := tx.Commit(); err != nil {
		return store.ack, fmt.Errorf("commit Meter acknowledgement: %w", err)
	}
	store.ack = sequence
	store.records -= removedRecords
	store.bytes -= removedBytes
	return store.ack, nil
}

func (store *Store) pruneLocalHistory(tx *sql.Tx, cutoff time.Time) error {
	stamp := databaseTime(cutoff)
	limit := uint64(domain.MeterStoreMaximumBytes) * 2
	if err := pruneRecordBlocks(tx, stamp, limit); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM meter_history WHERE captured_at < ?`, stamp); err != nil {
		return fmt.Errorf("prune local Meter history: %w", err)
	}
	if err := pruneEncodedHistory(tx, "meter_history", "id", "captured_at, id", limit); err != nil {
		return err
	}
	// Retained compressed blocks may span the cutoff. Their oldest record and
	// the unacknowledged outbox both constrain when source identities can expire.
	if _, err := tx.Exec(`DELETE FROM meter_source_archives
		WHERE ended_at < ?
		AND ended_at < COALESCE((SELECT MIN(first_observed_at) FROM meter_record_blocks), ?)`, stamp, stamp); err != nil {
		return fmt.Errorf("prune local Meter source history: %w", err)
	}
	return nil
}

func pruneRecordBlocks(tx *sql.Tx, cutoff string, limit uint64) error {
	// Different sources can be sampled before acquiring the collector lock.
	// Wall-clock order is not sequence order; expire only a contiguous prefix.
	var firstRetained sql.NullInt64
	if err := tx.QueryRow(`SELECT MIN(first_sequence) FROM meter_record_blocks
		WHERE last_observed_at >= ?`, cutoff).Scan(&firstRetained); err != nil {
		return fmt.Errorf("read Meter archive retention boundary: %w", err)
	}
	if _, err := tx.Exec(`DELETE FROM meter_record_blocks
		WHERE last_sequence <= (SELECT acknowledged_sequence FROM meter_meta WHERE singleton=1)
		AND (? IS NULL OR first_sequence < ?)`, firstRetained, firstRetained); err != nil {
		return fmt.Errorf("prune Meter record blocks: %w", err)
	}
	return pruneEncodedHistory(tx, "meter_record_blocks", "first_sequence", "first_sequence", limit)
}

func pruneEncodedHistory(tx *sql.Tx, table, key, order string, limit uint64) error {
	eligible := ""
	if table == "meter_record_blocks" {
		eligible = " WHERE last_sequence <= (SELECT acknowledged_sequence FROM meter_meta WHERE singleton=1)"
	}
	var total uint64
	if err := tx.QueryRow(`SELECT COALESCE(SUM(encoded_size), 0) FROM ` + table + eligible).Scan(&total); err != nil {
		return fmt.Errorf("measure local Meter history: %w", err)
	}
	for total > limit {
		var id int64
		var size uint64
		if err := tx.QueryRow(`SELECT `+key+`, encoded_size FROM `+table+eligible+` ORDER BY `+order+` LIMIT 1`).Scan(&id, &size); err != nil {
			return fmt.Errorf("select local Meter history for pruning: %w", err)
		}
		if _, err := tx.Exec(`DELETE FROM `+table+` WHERE `+key+` = ?`, id); err != nil {
			return fmt.Errorf("prune local Meter history by capacity: %w", err)
		}
		if size > total {
			return fmt.Errorf("local Meter history size is invalid")
		}
		total -= size
	}
	return nil
}

func (store *Store) resolveIncomplete(expectedLatest uint64, startedAt time.Time,
	reason string, recoveredAt time.Time) error {
	store.mu.Lock()
	defer store.mu.Unlock()
	startedAt = startedAt.UTC()
	recoveredAt = recoveredAt.UTC()
	if expectedLatest > math.MaxInt64 || startedAt.IsZero() || recoveredAt.Before(startedAt) ||
		!safeReason(reason) || store.ack != expectedLatest || store.latest != expectedLatest {
		return ErrConflict
	}
	if store.failure == nil {
		if store.recovered != nil && store.recovered.StartedAt.Equal(startedAt) &&
			store.recovered.Reason == reason {
			return nil
		}
		return ErrConflict
	}
	if !store.failure.Since.Equal(startedAt) || store.failure.Reason != reason {
		return ErrConflict
	}
	result, err := store.db.Exec(`UPDATE meter_meta SET
		incomplete_since = NULL, incomplete_reason = NULL,
		last_recovery_started_at = ?, last_recovery_reason = ?, last_recovered_at = ?
		WHERE singleton = 1 AND latest_sequence = ? AND acknowledged_sequence = ?
		  AND incomplete_since = ? AND incomplete_reason = ?`,
		databaseTime(startedAt), reason, databaseTime(recoveredAt),
		expectedLatest, expectedLatest, databaseTime(startedAt), reason)
	if err != nil {
		return fmt.Errorf("persist Meter integrity recovery: %w", err)
	}
	changed, err := result.RowsAffected()
	if err != nil || changed != 1 {
		return ErrConflict
	}
	store.failure = nil
	store.recovered = &integrityRecovery{StartedAt: startedAt, Reason: reason,
		RecoveredAt: recoveredAt}
	return nil
}

// Status returns current backlog and sticky integrity evidence.
func (store *Store) Status() Status {
	store.mu.Lock()
	defer store.mu.Unlock()
	return store.statusLocked()
}

func (store *Store) loadSources() ([]sourceRecord, error) {
	store.mu.Lock()
	defer store.mu.Unlock()
	return store.loadSourcesLocked()
}

func (store *Store) loadSourcesLocked() ([]sourceRecord, error) {
	rows, err := store.db.Query(`SELECT checksum, payload FROM meter_sources ORDER BY source_id`)
	if err != nil {
		return nil, fmt.Errorf("read Meter sources: %w", err)
	}
	defer rows.Close()
	sources := make([]sourceRecord, 0)
	for rows.Next() {
		var checksum string
		var raw []byte
		if err := rows.Scan(&checksum, &raw); err != nil {
			return nil, err
		}
		if checksum != digestBytes(raw) {
			return nil, fmt.Errorf("Meter source checksum does not match")
		}
		var source sourceRecord
		if strictJSON(raw, &source) != nil || validateSourceRecord(source) != nil {
			return nil, fmt.Errorf("Meter source state is invalid")
		}
		sources = append(sources, source)
		if len(sources) > maximumSourceHistory {
			return nil, fmt.Errorf("Meter source history limit is exceeded")
		}
	}
	return sources, rows.Err()
}

// allocateCounterEpoch reserves a never-reused counter incarnation for one
// Server NIC. Source checkpoints are reclaimable; this high-water mark is not.
func (store *Store) allocateCounterEpoch(serverID domain.ServerID, nicID domain.NICID) (uint64, error) {
	if !safeID(string(serverID)) || !safeID(string(nicID)) {
		return 0, fmt.Errorf("Meter counter identity is invalid")
	}
	store.mu.Lock()
	defer store.mu.Unlock()
	tx, err := store.db.Begin()
	if err != nil {
		return 0, fmt.Errorf("begin Meter counter allocation: %w", err)
	}
	defer tx.Rollback()
	var current int64
	err = tx.QueryRow(`SELECT last_epoch FROM meter_epochs WHERE server_id = ? AND nic_id = ?`,
		serverID, nicID).Scan(&current)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		current = 0
	case err != nil:
		return 0, fmt.Errorf("read Meter counter epoch: %w", err)
	case current <= 0:
		return 0, fmt.Errorf("Meter counter epoch is invalid")
	}
	if current == math.MaxInt64 {
		return 0, fmt.Errorf("Meter counter epoch is exhausted")
	}
	next := current + 1
	if current == 0 {
		_, err = tx.Exec(`INSERT INTO meter_epochs(server_id, nic_id, last_epoch) VALUES (?, ?, ?)`,
			serverID, nicID, next)
	} else {
		var result sql.Result
		result, err = tx.Exec(`UPDATE meter_epochs SET last_epoch = ?
			WHERE server_id = ? AND nic_id = ? AND last_epoch = ?`, next, serverID, nicID, current)
		if err == nil {
			var changed int64
			changed, err = result.RowsAffected()
			if err == nil && changed != 1 {
				err = ErrConflict
			}
		}
	}
	if err != nil {
		return 0, fmt.Errorf("persist Meter counter epoch: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return 0, fmt.Errorf("commit Meter counter epoch: %w", err)
	}
	return uint64(next), nil
}

func (store *Store) saveSources(sources []sourceRecord) error {
	store.mu.Lock()
	defer store.mu.Unlock()
	return store.saveSourcesLocked(sources)
}

func (store *Store) saveSourcesLocked(sources []sourceRecord) error {
	tx, err := store.db.Begin()
	if err != nil {
		return fmt.Errorf("begin Meter source update: %w", err)
	}
	defer tx.Rollback()
	if err := upsertSources(tx, sources); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit Meter source update: %w", err)
	}
	return nil
}

func (store *Store) saveSourceCheckpointsLocked(sources []sourceRecord) error {
	tx, err := store.db.Begin()
	if err != nil {
		return fmt.Errorf("begin Meter checkpoint update: %w", err)
	}
	defer tx.Rollback()
	if err := upsertSources(tx, sources); err != nil {
		return err
	}
	if err := store.appendHistoryLocked(tx, sources); err != nil {
		return err
	}
	if err := store.pruneLocalHistory(tx, store.now().UTC().Add(-localHistoryRetention)); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit Meter checkpoint update: %w", err)
	}
	return nil
}

func (store *Store) appendHistoryLocked(tx *sql.Tx, sources []sourceRecord) error {
	if len(sources) == 0 {
		return nil
	}
	samples := make([]historySample, 0, len(sources))
	var capturedAt time.Time
	seen := make(map[domain.MeterSourceID]struct{}, len(sources))
	for _, source := range sources {
		if source.LastObservedAt.IsZero() || source.LastMonotonic == 0 {
			continue
		}
		if _, duplicate := seen[source.SourceID]; duplicate {
			return fmt.Errorf("Meter history contains a duplicate source")
		}
		seen[source.SourceID] = struct{}{}
		observed := source.LastObservedAt.UTC()
		if observed.After(capturedAt) {
			capturedAt = observed
		}
		samples = append(samples, historySample{
			SourceID: source.SourceID, CounterEpoch: source.CounterEpoch,
			ObservedAt: observed, MonotonicNanos: source.LastMonotonic,
			IngressBytes: source.LastIngressBytes, EgressBytes: source.LastEgressBytes,
		})
	}
	if len(samples) == 0 {
		return nil
	}
	payload, err := store.encodeBlockLocked(samples)
	if err != nil {
		return err
	}
	if _, err := tx.Exec(`INSERT INTO meter_history (
		captured_at, sample_count, encoded_size, checksum, payload
	) VALUES (?, ?, ?, ?, ?)`, databaseTime(capturedAt), len(samples),
		len(payload), digestBytes(payload), payload); err != nil {
		return fmt.Errorf("persist Meter fine history: %w", err)
	}
	return nil
}

func decodeHistory(payload []byte, expected int) ([]historySample, error) {
	reader, err := gzip.NewReader(bytes.NewReader(payload))
	if err != nil {
		return nil, fmt.Errorf("open Meter history payload: %w", err)
	}
	raw, readErr := io.ReadAll(io.LimitReader(reader, maximumBlockPlainBytes+1))
	closeErr := reader.Close()
	if readErr != nil || closeErr != nil {
		return nil, errors.Join(readErr, closeErr)
	}
	if len(raw) > maximumBlockPlainBytes {
		return nil, fmt.Errorf("Meter history payload is oversized")
	}
	var samples []historySample
	if strictJSON(raw, &samples) != nil || len(samples) != expected || len(samples) == 0 {
		return nil, fmt.Errorf("Meter history payload is invalid")
	}
	seen := make(map[domain.MeterSourceID]struct{}, len(samples))
	for _, sample := range samples {
		if !safeID(string(sample.SourceID)) || sample.CounterEpoch == 0 || sample.ObservedAt.IsZero() ||
			sample.MonotonicNanos == 0 {
			return nil, fmt.Errorf("Meter history sample is invalid")
		}
		if _, duplicate := seen[sample.SourceID]; duplicate {
			return nil, fmt.Errorf("Meter history source is duplicated")
		}
		seen[sample.SourceID] = struct{}{}
	}
	return samples, nil
}

type historyBlock struct {
	id          uint64
	capturedAt  string
	sampleCount int
	encodedSize int
	checksum    string
	payload     []byte
}

func (store *Store) validateHistory(limit int) error {
	query := `SELECT id, captured_at, sample_count, encoded_size, checksum, payload
		FROM meter_history ORDER BY id`
	if limit > 0 {
		query = `SELECT id, captured_at, sample_count, encoded_size, checksum, payload
			FROM meter_history ORDER BY id DESC LIMIT ?`
	}
	var rows *sql.Rows
	var err error
	if limit > 0 {
		rows, err = store.db.Query(query, limit)
	} else {
		rows, err = store.db.Query(query)
	}
	if err != nil {
		return fmt.Errorf("read Meter history integrity rows: %w", err)
	}
	defer rows.Close()
	lastBySource := make(map[domain.MeterSourceID]historySample)
	var previousID int64
	for rows.Next() {
		var id int64
		var capturedRaw, checksum string
		var count, encodedSize int
		var payload []byte
		if err := rows.Scan(&id, &capturedRaw, &count, &encodedSize, &checksum, &payload); err != nil {
			return err
		}
		captured, err := time.Parse(time.RFC3339Nano, capturedRaw)
		if err != nil || id <= 0 || count <= 0 || encodedSize != len(payload) || checksum != digestBytes(payload) {
			return fmt.Errorf("Meter history row is invalid")
		}
		samples, err := decodeHistory(payload, count)
		if err != nil {
			return err
		}
		var latest time.Time
		for _, sample := range samples {
			if sample.ObservedAt.After(captured) {
				return fmt.Errorf("Meter history capture time is invalid")
			}
			if sample.ObservedAt.After(latest) {
				latest = sample.ObservedAt
			}
			if previous, exists := lastBySource[sample.SourceID]; exists && limit == 0 &&
				(sample.CounterEpoch != previous.CounterEpoch || !sample.ObservedAt.After(previous.ObservedAt) ||
					sample.MonotonicNanos <= previous.MonotonicNanos || sample.IngressBytes < previous.IngressBytes ||
					sample.EgressBytes < previous.EgressBytes) {
				return fmt.Errorf("Meter history source is not monotonic")
			}
			lastBySource[sample.SourceID] = sample
		}
		if !latest.Equal(captured.UTC()) || limit == 0 && previousID != 0 && id <= previousID {
			return fmt.Errorf("Meter history order is invalid")
		}
		previousID = id
	}
	return rows.Err()
}

// ListHistory reads validated fine-grained samples without changing retention
// or transmission ACK state.
func (store *Store) ListHistory(request nodeproto.MeterHistoryListRequest) (nodeproto.MeterHistoryListResponse, error) {
	if request.Validate() != nil || request.InstallationID != store.installationID {
		return nodeproto.MeterHistoryListResponse{}, fmt.Errorf("Meter history query is invalid")
	}
	rows, err := store.db.Query(`SELECT id, captured_at, sample_count, encoded_size, checksum, payload
		FROM meter_history WHERE id > ? AND captured_at >= ? AND captured_at <= ?
		ORDER BY id LIMIT ?`, request.AfterCursor, databaseTime(request.From),
		databaseTime(request.Through), int(request.Limit)+1)
	if err != nil {
		return nodeproto.MeterHistoryListResponse{}, fmt.Errorf("read Meter history: %w", err)
	}
	blocks := make([]historyBlock, 0, int(request.Limit))
	hasMore := false
	for rows.Next() {
		var block historyBlock
		if err := rows.Scan(&block.id, &block.capturedAt, &block.sampleCount,
			&block.encodedSize, &block.checksum, &block.payload); err != nil {
			_ = rows.Close()
			return nodeproto.MeterHistoryListResponse{}, err
		}
		if len(blocks) == int(request.Limit) {
			hasMore = true
			break
		}
		blocks = append(blocks, block)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return nodeproto.MeterHistoryListResponse{}, err
	}
	if err := rows.Close(); err != nil {
		return nodeproto.MeterHistoryListResponse{}, err
	}

	response := nodeproto.MeterHistoryListResponse{
		InstallationID: store.installationID, SourceID: request.SourceID,
		Samples: make([]nodeproto.MeterHistorySample, 0, request.Limit),
	}
	var cursor uint64
	for _, block := range blocks {
		cursor = block.id
		captured, parseErr := time.Parse(time.RFC3339Nano, block.capturedAt)
		if parseErr != nil || block.sampleCount <= 0 || block.encodedSize != len(block.payload) ||
			block.checksum != digestBytes(block.payload) {
			return nodeproto.MeterHistoryListResponse{}, fmt.Errorf("Meter history row is invalid")
		}
		samples, err := decodeHistory(block.payload, block.sampleCount)
		if err != nil {
			return nodeproto.MeterHistoryListResponse{}, err
		}
		for _, sample := range samples {
			if sample.ObservedAt.After(captured) {
				return nodeproto.MeterHistoryListResponse{}, fmt.Errorf("Meter history capture time is invalid")
			}
			if sample.SourceID == request.SourceID {
				response.Samples = append(response.Samples, nodeproto.MeterHistorySample{
					CounterEpoch: sample.CounterEpoch, ObservedAt: sample.ObservedAt.UTC(),
					MonotonicNanos: sample.MonotonicNanos, IngressBytes: sample.IngressBytes,
					EgressBytes: sample.EgressBytes,
				})
			}
		}
	}
	if hasMore {
		response.NextCursor = cursor
	}
	if response.Validate() != nil {
		return nodeproto.MeterHistoryListResponse{}, fmt.Errorf("Meter history result is invalid")
	}
	return response, nil
}

func (store *Store) deleteSources(sourceIDs []domain.MeterSourceID) error {
	store.mu.Lock()
	defer store.mu.Unlock()
	tx, err := store.db.Begin()
	if err != nil {
		return fmt.Errorf("begin Meter source acknowledgement: %w", err)
	}
	defer tx.Rollback()
	for _, sourceID := range sourceIDs {
		var checksum string
		var payload []byte
		if err := tx.QueryRow(`SELECT checksum, payload FROM meter_sources WHERE source_id = ?`,
			sourceID).Scan(&checksum, &payload); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				continue
			}
			return fmt.Errorf("read acknowledged Meter source: %w", err)
		}
		var source sourceRecord
		if checksum != digestBytes(payload) || strictJSON(payload, &source) != nil ||
			validateSourceRecord(source) != nil || source.Phase != sourceEnded || source.EndedAt == nil {
			return fmt.Errorf("acknowledged Meter source is invalid")
		}
		if _, err := tx.Exec(`INSERT INTO meter_source_archives (
			source_id, ended_at, checksum, payload
		) VALUES (?, ?, ?, ?)
		ON CONFLICT(source_id) DO NOTHING`, sourceID,
			databaseTime(*source.EndedAt), checksum, payload); err != nil {
			return fmt.Errorf("archive acknowledged Meter source: %w", err)
		}
		if _, err := tx.Exec(`DELETE FROM meter_sources WHERE source_id = ?`, sourceID); err != nil {
			return fmt.Errorf("acknowledge Meter source: %w", err)
		}
	}
	if err := store.pruneLocalHistory(tx, store.now().UTC().Add(-localHistoryRetention)); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit Meter source acknowledgement: %w", err)
	}
	return nil
}

func upsertSources(tx *sql.Tx, sources []sourceRecord) error {
	for index := range sources {
		if err := validateSourceRecord(sources[index]); err != nil {
			return err
		}
		raw, err := json.Marshal(sources[index])
		if err != nil {
			return err
		}
		checksum := digestBytes(raw)
		if _, err := tx.Exec(`
			INSERT INTO meter_sources(source_id, checksum, payload) VALUES (?, ?, ?)
			ON CONFLICT(source_id) DO UPDATE SET checksum = excluded.checksum, payload = excluded.payload
			WHERE meter_sources.checksum <> excluded.checksum
		`, sources[index].SourceID, checksum, raw); err != nil {
			return fmt.Errorf("persist Meter source: %w", err)
		}
	}
	return nil
}

func (store *Store) loadQuotas() ([]quotaRecord, error) {
	store.mu.Lock()
	defer store.mu.Unlock()
	return store.loadQuotasLocked()
}

func (store *Store) loadQuotasLocked() ([]quotaRecord, error) {
	rows, err := store.db.Query(`SELECT quota_id, checksum, payload FROM meter_quotas ORDER BY quota_id`)
	if err != nil {
		return nil, fmt.Errorf("read Meter quota records: %w", err)
	}
	defer rows.Close()
	quotas := make([]quotaRecord, 0)
	for rows.Next() {
		var id, checksum string
		var raw []byte
		if err := rows.Scan(&id, &checksum, &raw); err != nil {
			return nil, err
		}
		if digestBytes(raw) != checksum {
			return nil, fmt.Errorf("Meter quota checksum is invalid")
		}
		var quota quotaRecord
		if strictJSON(raw, &quota) != nil || quota.id() != id || validateQuotaRecord(quota) != nil {
			return nil, fmt.Errorf("Meter quota record is invalid")
		}
		quotas = append(quotas, quota)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return quotas, nil
}

func (store *Store) saveQuotas(quotas []quotaRecord) error {
	store.mu.Lock()
	defer store.mu.Unlock()
	if len(quotas) == 0 {
		return nil
	}
	tx, err := store.db.Begin()
	if err != nil {
		return fmt.Errorf("begin Meter quota persistence: %w", err)
	}
	defer tx.Rollback()
	for _, quota := range quotas {
		if err := validateQuotaRecord(quota); err != nil {
			return err
		}
		raw, err := json.Marshal(quota)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(`
			INSERT INTO meter_quotas(quota_id, checksum, payload) VALUES (?, ?, ?)
			ON CONFLICT(quota_id) DO UPDATE SET checksum = excluded.checksum, payload = excluded.payload
			WHERE meter_quotas.checksum <> excluded.checksum
		`, quota.id(), digestBytes(raw), raw); err != nil {
			return fmt.Errorf("persist Meter quota: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit Meter quota persistence: %w", err)
	}
	return nil
}

func (store *Store) deleteQuotas(ids []string) error {
	store.mu.Lock()
	defer store.mu.Unlock()
	if len(ids) == 0 {
		return nil
	}
	tx, err := store.db.Begin()
	if err != nil {
		return fmt.Errorf("begin Meter quota pruning: %w", err)
	}
	defer tx.Rollback()
	for _, id := range ids {
		if id == "" {
			return fmt.Errorf("Meter quota pruning identity is invalid")
		}
		if _, err := tx.Exec(`DELETE FROM meter_quotas WHERE quota_id = ?`, id); err != nil {
			return fmt.Errorf("prune Meter quota: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit Meter quota pruning: %w", err)
	}
	return nil
}

func (store *Store) statusLocked() Status {
	status := Status{
		Records: store.records, Bytes: store.bytes,
		Acknowledged: store.ack, LatestSequence: store.latest,
	}
	if store.failure != nil {
		since := store.failure.Since
		status.IntegrityFailed = true
		status.IncompleteSince = &since
		status.IncompleteReason = store.failure.Reason
	}
	if store.recovered != nil {
		started := store.recovered.StartedAt
		recovered := store.recovered.RecoveredAt
		status.RecoveredSince = &started
		status.RecoveredReason = store.recovered.Reason
		status.RecoveredAt = &recovered
	}
	return status
}

func (store *Store) markIncompleteLocked(reason string) error {
	if !safeReason(reason) {
		return fmt.Errorf("Meter integrity reason is invalid")
	}
	if store.failure != nil {
		return nil
	}
	since := meterTime(store.now())
	result, err := store.db.Exec(`
		UPDATE meter_meta SET incomplete_since = ?, incomplete_reason = ?
		WHERE singleton = 1 AND incomplete_since IS NULL
	`, databaseTime(since), reason)
	if err != nil {
		return fmt.Errorf("persist Meter integrity failure: %w", err)
	}
	changed, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if changed == 1 {
		store.failure = &integrityFailure{Since: since, Reason: reason}
	}
	return nil
}

// databaseTime preserves chronological order in SQLite TEXT comparisons.
// RFC3339Nano drops trailing zeroes and is not lexicographically sortable.
func databaseTime(value time.Time) string {
	return value.UTC().Format("2006-01-02T15:04:05.000000000Z")
}

func validateRecordFields(record domain.UsageRecord, installationID string) error {
	if record.HostID != 0 || record.InstallationID != installationID || record.Sequence == 0 ||
		record.SourceID == "" || record.CounterEpoch == 0 || record.ObservedAt.IsZero() ||
		record.RecordVersion != usageRecordVersion {
		return fmt.Errorf("Meter record identity is invalid")
	}
	if record.Boundary == domain.CounterBoundaryNone && record.BoundaryAt != nil ||
		record.Boundary != domain.CounterBoundaryNone && record.BoundaryAt == nil {
		return fmt.Errorf("Meter record boundary is invalid")
	}
	return nil
}

func validateRecord(record domain.UsageRecord, installationID string) error {
	if err := validateRecordFields(record, installationID); err != nil {
		return err
	}
	expected, err := record.ExpectedChecksum()
	if err != nil || expected != record.Checksum {
		return fmt.Errorf("Meter record checksum is invalid")
	}
	return nil
}

func secureDirectory(path string) error {
	if err := os.MkdirAll(path, 0o700); err != nil {
		return err
	}
	if _, err := ownedDirectoryMode(path); err != nil {
		return err
	}
	return os.Chmod(path, 0o700)
}

func inspectPrivateDirectory(path string) error {
	mode, err := ownedDirectoryMode(path)
	if err != nil {
		return err
	}
	if mode.Perm()&0o077 != 0 {
		return fmt.Errorf("Meter store must be a private directory")
	}
	return nil
}

func ownedDirectoryMode(path string) (os.FileMode, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return 0, err
	}
	mode := info.Mode()
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok || !mode.IsDir() || mode&os.ModeSymlink != 0 || stat.Uid != 0 {
		return 0, fmt.Errorf("Meter store must be a root-owned real directory")
	}
	return mode, nil
}

func inspectPrivateFile(path string) error {
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok || !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 || stat.Uid != 0 || info.Mode().Perm()&0o077 != 0 {
		return fmt.Errorf("Meter database must be a root-owned private regular file")
	}
	return nil
}

func strictJSON(raw []byte, output any) error {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(output); err != nil {
		return err
	}
	if err := decoder.Decode(&struct{}{}); err != io.EOF {
		return fmt.Errorf("JSON contains trailing data")
	}
	return nil
}

func digestBytes(value []byte) string {
	sum := sha256.Sum256(value)
	return fmt.Sprintf("sha256:%x", sum)
}

func safeID(value string) bool {
	if len(value) == 0 || len(value) > 160 {
		return false
	}
	for _, character := range value {
		if character != '_' && character != '-' && (character < '0' || character > '9') &&
			(character < 'A' || character > 'Z') && (character < 'a' || character > 'z') {
			return false
		}
	}
	return true
}

func safeReason(value string) bool {
	return value != "" && len(value) <= 128 && !strings.ContainsAny(value, "\x00\r\n")
}
