package store

import (
	"context"
	"fmt"
	"sync/atomic"
	"time"

	"github.com/Ithildur/virtoka/internal/credential"
	"github.com/Ithildur/virtoka/internal/domain"
	"gorm.io/gorm"
)

// Platform is the application fact store. PostgreSQL connection and schema
// lifecycles remain owned by the process entrypoint.
type Platform struct {
	db              *postgresDB
	keyring         *credential.Keyring
	instanceID      string
	controllerEpoch uint64
	writeGate       chan struct{}
	telemetryGate   chan struct{}
	appearance      atomic.Pointer[Appearance]
}

// InitializePlatform writes the initial application facts into an already
// migrated, otherwise empty PostgreSQL database. The transaction is retryable.
func InitializePlatform(ctx context.Context, orm *gorm.DB, keyring *credential.Keyring) error {
	if keyring == nil || keyring.ActiveVersion() == 0 {
		return fmt.Errorf("credential keyring is required")
	}
	db, err := newPostgresDB(orm)
	if err != nil {
		return err
	}
	var initialized bool
	if err := db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM platform_state)`).Scan(&initialized); err != nil {
		return fmt.Errorf("inspect platform state: %w", err)
	}
	if initialized {
		return fmt.Errorf("%w: platform is already initialized", ErrConflict)
	}
	instanceID, err := newID("panel")
	if err != nil {
		return err
	}
	tx, err := db.begin(ctx)
	if err != nil {
		return fmt.Errorf("begin platform initialization: %w", err)
	}
	defer rollback(tx)

	now := databaseTime(time.Now().UTC())
	if _, err := tx.ExecContext(ctx, `INSERT INTO availability_zones (
		id, name, default_zone, created_at, updated_at
	) VALUES (?, 'Default', TRUE, ?, ?)`, domain.DefaultAvailabilityZoneID, now, now); err != nil {
		return fmt.Errorf("initialize default Availability zone: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO platform_state (
		singleton, mode, instance_id, controller_epoch, restore_epoch, takeover_required, credential_key_version,
		updated_at
	) VALUES (1, 'starting', ?, 1, 0, FALSE, ?, ?)`, instanceID, keyring.ActiveVersion(), now); err != nil {
		return fmt.Errorf("initialize platform state: %w", err)
	}
	defaults := []struct {
		key   string
		value string
	}{
		{"accent_rgb", `[0,107,234]`},
		{"panel_timezone", `"UTC"`},
		{"site_name", `"Virtoka"`},
		{"site_logo", `""`},
		{"site_favicon", `""`},
		{"emergency_dual_control", `false`},
		{"ksm_enabled", `true`},
		{"remote_vnc_enabled", `true`},
		{"operation_retention_days", `30`},
		{"usage_raw_retention_days", `35`},
		{"usage_cycle_retention_days", `2555`},
		{"notification_retention_days", `90`},
		{"traffic_policy_defaults", `{"direction":"egress","warning_thresholds_basis_points":[8000,9500],"enforcement":"rate_limit","enforcement_rate_kbps":100}`},
		{"virtualization_defaults", `{"schema_version":2,"qemu":{"cpu_type":"portable-v2-aes","machine_family":"q35","on_boot":true,"guest_agent":true,"balloon":true,"system_disk":{"bus":"scsi","cache":"none","io":"io_uring","discard":true,"ssd":true,"io_thread":true},"network_queues":0},"lxc":{"on_boot":true}}`},
	}
	for _, setting := range defaults {
		if _, err := tx.ExecContext(ctx, `INSERT INTO system_settings
			(key, value_json, revision, updated_at, updated_by) VALUES (?, ?::jsonb, 1, ?, 'system')`,
			setting.key, setting.value, now); err != nil {
			return fmt.Errorf("initialize system setting %s: %w", setting.key, err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit platform initialization: %w", err)
	}
	return nil
}

// OpenPlatform opens a serving Store and claims the next controller epoch.
func OpenPlatform(ctx context.Context, orm *gorm.DB, keyring *credential.Keyring) (*Platform, error) {
	return openPlatform(ctx, orm, keyring, true)
}

// OpenPlatformTool opens a Store without changing controller state.
func OpenPlatformTool(ctx context.Context, orm *gorm.DB, keyring *credential.Keyring) (*Platform, error) {
	return openPlatform(ctx, orm, keyring, false)
}

func openPlatform(ctx context.Context, orm *gorm.DB, keyring *credential.Keyring, claimController bool) (*Platform, error) {
	if keyring == nil || keyring.ActiveVersion() == 0 {
		return nil, fmt.Errorf("credential keyring is required")
	}
	db, err := newPostgresDB(orm)
	if err != nil {
		return nil, err
	}
	store := &Platform{db: db, keyring: keyring, writeGate: make(chan struct{}, 1), telemetryGate: make(chan struct{}, 1)}
	if claimController {
		err = store.claimControllerEpoch(ctx)
	} else {
		err = store.loadControllerEpoch(ctx)
	}
	if err != nil {
		return nil, err
	}
	return store, nil
}

func (s *Platform) loadControllerEpoch(ctx context.Context) error {
	var keyVersion uint32
	if err := s.db.QueryRowContext(ctx, `SELECT instance_id, controller_epoch, credential_key_version
		FROM platform_state WHERE singleton = 1`).Scan(&s.instanceID, &s.controllerEpoch, &keyVersion); err != nil {
		if errorsIsNoRows(err) {
			return fmt.Errorf("%w: platform is not initialized", ErrInvalid)
		}
		return fmt.Errorf("read platform state: %w", err)
	}
	if s.instanceID == "" || s.controllerEpoch == 0 || !s.keyring.HasVersion(keyVersion) {
		return fmt.Errorf("%w: platform controller or credential state is invalid", ErrInvalid)
	}
	return nil
}

func (s *Platform) claimControllerEpoch(ctx context.Context) error {
	tx, err := s.db.begin(ctx)
	if err != nil {
		return fmt.Errorf("begin platform startup transaction: %w", err)
	}
	defer rollback(tx)

	var instanceID string
	var keyVersion uint32
	var epoch uint64
	if err := tx.QueryRowContext(ctx,
		`SELECT instance_id, credential_key_version, controller_epoch
		 FROM platform_state WHERE singleton = 1 FOR UPDATE`,
	).Scan(&instanceID, &keyVersion, &epoch); err != nil {
		if errorsIsNoRows(err) {
			return fmt.Errorf("%w: platform is not initialized", ErrInvalid)
		}
		return fmt.Errorf("read platform state: %w", err)
	}
	if instanceID == "" || !s.keyring.HasVersion(keyVersion) {
		return fmt.Errorf("%w: credential key version %d required by database is unavailable", ErrInvalid, keyVersion)
	}
	if epoch == ^uint64(0) {
		return fmt.Errorf("controller epoch is exhausted")
	}
	epoch++
	if _, err := tx.ExecContext(ctx, `UPDATE platform_state
		SET mode = CASE WHEN mode IN ('maintenance', 'update_incomplete') THEN mode WHEN EXISTS (
			SELECT 1 FROM credential_key_rotations WHERE outcome = 'pending'
		) THEN 'maintenance' ELSE 'starting' END,
		controller_epoch = ?, updated_at = ?
		WHERE singleton = 1`, epoch, databaseTime(time.Now().UTC())); err != nil {
		return fmt.Errorf("claim controller epoch: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit controller epoch: %w", err)
	}
	s.instanceID = instanceID
	s.controllerEpoch = epoch
	return nil
}

// InstanceID identifies one Panel database lineage across ordinary restarts.
func (s *Platform) InstanceID() string {
	return s.instanceID
}

// ControllerEpoch monotonically distinguishes Panel process runs.
func (s *Platform) ControllerEpoch() uint64 {
	return s.controllerEpoch
}
