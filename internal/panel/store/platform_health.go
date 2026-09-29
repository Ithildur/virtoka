package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"time"

	"github.com/Ithildur/virtoka/internal/domain"
)

const maximumHostHealthAge = 2 * time.Minute

// RecordHostHealth replaces the layered health fact for the exact enrolled
// installation. Successful inventory reconciliation separately clears stale
// Server observations; health alone never makes cached Provider facts fresh.
func (tx *PlatformTx) RecordHostHealth(ctx context.Context, health domain.HostHealth) error {
	if err := validateHostHealth(health); err != nil {
		return err
	}
	var installationID string
	if err := tx.rw.QueryRowContext(ctx, `SELECT installation_id FROM hosts
		WHERE id = ? AND lifecycle = 'enrolled'`, health.HostID).Scan(&installationID); err != nil {
		if errorsIsNoRows(err) {
			return fmt.Errorf("%w: Host is not enrolled", ErrConflict)
		}
		return err
	}
	if installationID != health.InstallationID {
		return fmt.Errorf("%w: Host installation identity changed", ErrConflict)
	}
	health.CheckedAt = tx.now
	applied, err := json.Marshal(health.AppliedHostState)
	if err != nil {
		return fmt.Errorf("encode applied Host state health: %w", err)
	}
	var load1m, load5m, load15m any
	if average := health.LoadAverage; average != nil {
		load1m = average.OneMinute
		load5m = average.FiveMinutes
		load15m = average.FifteenMinutes
	}
	_, err = tx.rw.ExecContext(ctx, `INSERT INTO host_health (
		host_id, installation_id, control_state,
		daemon_state, driver_state, meter_state, clock_state, problem_code,
		clock_offset_millis, free_state_bytes, meter_backlog_bytes,
		load_average_1m, load_average_5m, load_average_15m,
		ksm_supported, ksm_enabled, ksm_running, ksm_problem_code,
		applied_host_state_json, checked_at
	) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	ON CONFLICT(host_id) DO UPDATE SET
		installation_id = excluded.installation_id,
		control_state = excluded.control_state,
		daemon_state = excluded.daemon_state,
		driver_state = excluded.driver_state,
		meter_state = excluded.meter_state,
		clock_state = excluded.clock_state,
		problem_code = excluded.problem_code,
		clock_offset_millis = excluded.clock_offset_millis,
		free_state_bytes = excluded.free_state_bytes,
		meter_backlog_bytes = excluded.meter_backlog_bytes,
		load_average_1m = excluded.load_average_1m,
		load_average_5m = excluded.load_average_5m,
		load_average_15m = excluded.load_average_15m,
		ksm_supported = excluded.ksm_supported,
		ksm_enabled = excluded.ksm_enabled,
		ksm_running = excluded.ksm_running,
		ksm_problem_code = excluded.ksm_problem_code,
		applied_host_state_json = excluded.applied_host_state_json,
		checked_at = excluded.checked_at`,
		health.HostID, health.InstallationID, health.Control,
		health.Daemon, health.Driver, health.Meter, health.Clock,
		health.ProblemCode, health.ClockOffsetMillis, dbBytes(health.FreeStateBytes),
		dbBytes(health.MeterBacklogBytes), load1m, load5m, load15m,
		health.KSM.Supported, health.KSM.Enabled,
		health.KSM.Running, health.KSM.ProblemCode, string(applied), databaseTime(health.CheckedAt))
	if err != nil {
		return dbError(err)
	}
	return nil
}

// MarkHostObservationsStale invalidates all current Servers placed on a Host.
// It preserves their last observed power/configuration for diagnostics.
func (tx *PlatformTx) MarkHostObservationsStale(ctx context.Context, hostID domain.HostID) error {
	if hostID <= 0 {
		return fmt.Errorf("%w: Host ID must be positive", ErrInvalid)
	}
	_, err := tx.rw.ExecContext(ctx, `UPDATE observed_servers SET stale = TRUE
		WHERE server_id IN (
			SELECT server_id FROM server_bindings
			WHERE host_id = ? AND unbound_at IS NULL
		)`, hostID)
	return err
}

// GetHostHealth returns the latest layered Host observation.
func (s *Platform) GetHostHealth(ctx context.Context, hostID domain.HostID) (domain.HostHealth, error) {
	return getHostHealth(ctx, s.db, hostID)
}

func getHostHealth(ctx context.Context, queryer sqlQueryer, hostID domain.HostID) (domain.HostHealth, error) {
	var health domain.HostHealth
	var freeRaw, backlogRaw databaseBytes
	var load1m, load5m, load15m sql.NullFloat64
	var appliedRaw string
	var checkedAt time.Time
	err := queryer.QueryRowContext(ctx, `SELECT host_id, installation_id, control_state,
		daemon_state, driver_state, meter_state,
		clock_state, problem_code, clock_offset_millis, free_state_bytes,
		meter_backlog_bytes, load_average_1m, load_average_5m, load_average_15m,
		ksm_supported, ksm_enabled, ksm_running, ksm_problem_code,
		applied_host_state_json, checked_at FROM host_health WHERE host_id = ?`, hostID).Scan(
		&health.HostID, &health.InstallationID, &health.Control,
		&health.Daemon, &health.Driver, &health.Meter, &health.Clock,
		&health.ProblemCode, &health.ClockOffsetMillis, &freeRaw, &backlogRaw,
		&load1m, &load5m, &load15m,
		&health.KSM.Supported, &health.KSM.Enabled, &health.KSM.Running, &health.KSM.ProblemCode,
		&appliedRaw, &checkedAt)
	if errorsIsNoRows(err) {
		return domain.HostHealth{}, ErrNotFound
	}
	if err != nil {
		return domain.HostHealth{}, err
	}
	free, err := readDBBytes(freeRaw)
	if err != nil {
		return domain.HostHealth{}, err
	}
	backlog, err := readDBBytes(backlogRaw)
	if err != nil {
		return domain.HostHealth{}, err
	}
	health.FreeStateBytes = free
	health.MeterBacklogBytes = backlog
	if load1m.Valid || load5m.Valid || load15m.Valid {
		if !load1m.Valid || !load5m.Valid || !load15m.Valid {
			return domain.HostHealth{}, fmt.Errorf("stored Host load average is incomplete")
		}
		health.LoadAverage = new(domain.LoadAverage{
			OneMinute: load1m.Float64, FiveMinutes: load5m.Float64, FifteenMinutes: load15m.Float64,
		})
	}
	if err := json.Unmarshal([]byte(appliedRaw), &health.AppliedHostState); err != nil {
		return domain.HostHealth{}, fmt.Errorf("stored applied Host state health is invalid")
	}
	health.CheckedAt, err = readTime(checkedAt)
	if err != nil {
		return domain.HostHealth{}, err
	}
	if err := validateHostHealth(health); err != nil {
		return domain.HostHealth{}, fmt.Errorf("stored Host health is invalid: %w", err)
	}
	return health, nil
}

func validateHostHealth(health domain.HostHealth) error {
	if health.HostID <= 0 || health.InstallationID == "" || len(health.InstallationID) > 160 ||
		len(health.ProblemCode) > 128 || health.CheckedAt.IsZero() || health.KSM.Validate() != nil ||
		health.LoadAverage != nil && health.LoadAverage.Validate() != nil {
		return fmt.Errorf("%w: Host health identity is invalid", ErrInvalid)
	}
	if summary := health.AppliedHostState; summary != nil &&
		(summary.Generation == 0 || summary.CommittedAt.IsZero() ||
			summary.NICPolicyGeneration == 0 || !sha256DigestPattern.MatchString(summary.NICPolicyDigest)) {
		return fmt.Errorf("%w: applied Host state health is invalid", ErrInvalid)
	}
	for _, state := range []domain.HealthState{
		health.Control, health.Daemon,
		health.Driver, health.Meter, health.Clock,
	} {
		if !validHealthState(state) {
			return fmt.Errorf("%w: Host health state is invalid", ErrInvalid)
		}
	}
	return nil
}

func validHealthState(state domain.HealthState) bool {
	switch state {
	case domain.HealthUnknown, domain.HealthReady, domain.HealthUnreachable,
		domain.HealthMismatch, domain.HealthFailed, domain.HealthBacklogged,
		domain.HealthUnsynchronized:
		return true
	default:
		return false
	}
}

// HostNetworkSnapshot returns the Panel revision and whether inventory needs a refresh.
func (s *Platform) HostNetworkSnapshot(ctx context.Context, host domain.Host, before time.Time) (uint64, bool, error) {
	var facts string
	switch host.Profile {
	case domain.NodeProfilePVE:
		facts = "pve_host_facts"
	case domain.NodeProfileNativeQEMU:
		facts = "native_host_facts"
	default:
		return 0, false, fmt.Errorf("%w: Host profile is invalid", ErrInvalid)
	}
	var revision uint64
	var captured sql.NullTime
	if err := s.db.QueryRowContext(ctx, `SELECT COALESCE(config.revision, 0), facts.network_observed_at
		FROM hosts host LEFT JOIN host_network_configurations config ON config.host_id = host.id
		LEFT JOIN `+facts+` facts ON facts.host_id = host.id WHERE host.id = ?`,
		host.ID).Scan(&revision, &captured); err != nil {
		return 0, false, err
	}
	return revision, !captured.Valid || !captured.Time.After(before), nil
}

// HostNetworkSnapshotCurrent guards the commit against edits made during collection.
func (tx *PlatformTx) HostNetworkSnapshotCurrent(ctx context.Context, hostID domain.HostID, revision uint64) (bool, error) {
	var current bool
	err := tx.rw.QueryRowContext(ctx, `SELECT COALESCE((
		SELECT revision FROM host_network_configurations WHERE host_id = ?
	), 0) = ?`, hostID, revision).Scan(&current)
	return current, err
}
