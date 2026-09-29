package store

import (
	"context"
	"database/sql"
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"fmt"
	"slices"
	"time"

	"github.com/Ithildur/virtoka/internal/domain"
)

var settingKeys = []string{
	"accent_rgb",
	"panel_timezone",
	"site_name",
	"site_logo",
	"site_favicon",
	"usage_cycle_retention_days",
	"emergency_dual_control",
	"ksm_enabled",
	"remote_vnc_enabled",
	"notification_retention_days",
	"operation_retention_days", "usage_raw_retention_days",
	"traffic_policy_defaults",
	"virtualization_defaults",
}

func parseAccentRGB(raw []byte) ([3]int, error) {
	var channels []*int
	if err := jsonv2.Unmarshal(raw, &channels); err != nil || len(channels) != 3 {
		return [3]int{}, fmt.Errorf("accent RGB requires three integers between 0 and 255")
	}
	var color [3]int
	for index, channel := range channels {
		if channel == nil || *channel < 0 || *channel > 255 {
			return [3]int{}, fmt.Errorf("accent RGB requires three integers between 0 and 255")
		}
		color[index] = *channel
	}
	return color, nil
}

// CheckWriteReady checks the mode, credential key and update journal in one snapshot.
func (s *Platform) CheckWriteReady(ctx context.Context) error {
	var mode string
	var keyVersion uint32
	var updating bool
	if err := s.db.QueryRowContext(ctx, `SELECT mode, credential_key_version,
		EXISTS (SELECT 1 FROM update_transactions WHERE phase <> 'complete')
		FROM platform_state WHERE singleton = 1`).Scan(&mode, &keyVersion, &updating); err != nil {
		return fmt.Errorf("read platform write state: %w", err)
	}
	if mode != "ready" {
		return fmt.Errorf("%w: platform mode is %s", ErrMaintenance, mode)
	}
	if keyVersion != s.keyring.ActiveVersion() {
		return fmt.Errorf("%w: platform credential key version is not active", ErrMaintenance)
	}
	if updating {
		return fmt.Errorf("release update journal is active")
	}
	return nil
}

// PlatformStatus returns readiness and release facts without startup paths or secrets.
func (s *Platform) PlatformStatus(ctx context.Context) (domain.PlatformStatus, error) {
	var status domain.PlatformStatus
	var updatedAt time.Time
	err := s.db.QueryRowContext(ctx, `SELECT mode, instance_id, controller_epoch,
		restore_epoch, takeover_required,
		credential_key_version, release_version, release_digest, updated_at
		FROM platform_state WHERE singleton = 1`).Scan(
		&status.Mode, &status.InstanceID, &status.ControllerEpoch,
		&status.RestoreEpoch, &status.TakeoverRequired,
		&status.CredentialKeyVersion, &status.ReleaseVersion, &status.ReleaseDigest, &updatedAt,
	)
	if err != nil {
		return domain.PlatformStatus{}, fmt.Errorf("read platform status: %w", err)
	}
	status.Database, err = s.DatabaseStatus(ctx)
	if err != nil {
		return domain.PlatformStatus{}, err
	}
	status.UpdatedAt, err = readTime(updatedAt)
	return status, err
}

// ListSystemSettings returns the complete small allowlisted policy set.
func (s *Platform) ListSystemSettings(ctx context.Context) ([]domain.SystemSetting, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT key, value_json, revision, updated_at, updated_by
		FROM system_settings ORDER BY key`)
	if err != nil {
		return nil, fmt.Errorf("list system settings: %w", err)
	}
	defer rows.Close()
	settings := make([]domain.SystemSetting, 0, len(settingKeys))
	for rows.Next() {
		var setting domain.SystemSetting
		var value string
		var updatedAt time.Time
		if err := rows.Scan(&setting.Key, &value, &setting.Revision, &updatedAt, &setting.UpdatedBy); err != nil {
			return nil, err
		}
		setting.Value = json.RawMessage(value)
		setting.UpdatedAt, err = readTime(updatedAt)
		if err != nil {
			return nil, err
		}
		settings = append(settings, setting)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(settings) != len(settingKeys) {
		return nil, fmt.Errorf("system settings are incomplete")
	}
	return settings, nil
}

// UpdateSystemSetting applies one allowlisted policy value with exact revision.
func (tx *PlatformTx) UpdateSystemSetting(ctx context.Context, key string, expected uint64, value json.RawMessage, actorID string) (domain.SystemSetting, error) {
	if !slices.Contains(settingKeys, key) || expected == 0 || actorID == "" {
		return domain.SystemSetting{}, fmt.Errorf("%w: system setting identity is invalid", ErrInvalid)
	}
	canonical, err := canonicalSettingValue(key, value)
	if err != nil {
		return domain.SystemSetting{}, fmt.Errorf("%w: system setting value is invalid", ErrInvalid)
	}
	result, err := tx.rw.ExecContext(ctx, `UPDATE system_settings SET
		value_json = ?, revision = revision + 1, updated_at = ?, updated_by = ?
		WHERE key = ? AND revision = ?`, string(canonical), databaseTime(tx.now), actorID, key, expected)
	if err != nil {
		return domain.SystemSetting{}, dbError(err)
	}
	if err := requireChanged(result); err != nil {
		return domain.SystemSetting{}, fmt.Errorf("%w: system setting revision changed", ErrConflict)
	}
	if err := tx.applyGlobalHostSetting(ctx, key, canonical, expected+1, actorID); err != nil {
		return domain.SystemSetting{}, err
	}
	switch key {
	case "accent_rgb", "site_name", "site_logo", "site_favicon", "panel_timezone":
		tx.appearanceChanged = true
	}
	return domain.SystemSetting{Key: key, Value: canonical, Revision: expected + 1, UpdatedAt: tx.now, UpdatedBy: actorID}, nil
}

func (tx *PlatformTx) applyGlobalHostSetting(ctx context.Context, key string, raw []byte, revision uint64, actorID string) error {
	switch key {
	case "virtualization_defaults":
		var defaults domain.VirtualizationDefaults
		if json.Unmarshal(raw, &defaults) != nil {
			return fmt.Errorf("decode global virtualization defaults")
		}
		return tx.applyGlobalVirtualizationDefaults(ctx, defaults, revision)
	case "traffic_policy_defaults":
		var policy domain.TrafficPolicy
		if json.Unmarshal(raw, &policy) != nil {
			return fmt.Errorf("decode global traffic policy")
		}
		return tx.applyGlobalTrafficPolicy(ctx, policy, revision, actorID)
	case "ksm_enabled":
		var enabled bool
		if json.Unmarshal(raw, &enabled) != nil {
			return fmt.Errorf("decode global KSM policy")
		}
		return tx.applyGlobalKSMPolicy(ctx, enabled, revision)
	default:
		return nil
	}
}

func (tx *PlatformTx) applyGlobalKSMPolicy(ctx context.Context, enabled bool, revision uint64) error {
	_, err := tx.rw.ExecContext(ctx, `UPDATE hosts SET
		ksm_revision = ksm_revision + CASE
			WHEN ksm_enabled <> COALESCE(ksm_override, ?) THEN 1 ELSE 0 END,
		ksm_enabled = COALESCE(ksm_override, ?), ksm_source_revision = ?, updated_at = ?
		WHERE lifecycle IN ('pending', 'enrolled')`, enabled, enabled, revision, databaseTime(tx.now))
	return dbError(err)
}

func (tx *PlatformTx) activeHostsForPolicyUpdate(ctx context.Context) ([]domain.Host, error) {
	rows, err := tx.rw.QueryContext(ctx, hostSelect+` WHERE lifecycle IN ('pending', 'enrolled') ORDER BY id FOR UPDATE`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	hosts := make([]domain.Host, 0)
	for rows.Next() {
		host, err := scanPlatformHost(rows)
		if err != nil {
			return nil, err
		}
		hosts = append(hosts, host)
	}
	return hosts, rows.Err()
}

func (tx *PlatformTx) applyGlobalVirtualizationDefaults(ctx context.Context, defaults domain.VirtualizationDefaults, revision uint64) error {
	hosts, err := tx.activeHostsForPolicyUpdate(ctx)
	if err != nil {
		return err
	}
	for _, host := range hosts {
		effective := host.VirtualizationOverrides.Resolve(defaults)
		if effective.Validate() != nil {
			return fmt.Errorf("%w: Host %q resolves invalid virtualization defaults", ErrConflict, host.Name)
		}
		if host.Lifecycle == domain.HostLifecycleEnrolled {
			if err := validateHostVirtualizationDefaults(ctx, tx.rw, host, effective); err != nil {
				return fmt.Errorf("%w: Host %q cannot follow the new virtualization defaults: %v", ErrConflict, host.Name, err)
			}
		}
		if effective == host.VirtualizationDefaults {
			if _, err := tx.rw.ExecContext(ctx, `UPDATE hosts SET virtualization_defaults_source_revision = ? WHERE id = ?`, revision, host.ID); err != nil {
				return dbError(err)
			}
			continue
		}
		raw, err := json.Marshal(effective)
		if err != nil {
			return err
		}
		if _, err := tx.rw.ExecContext(ctx, `UPDATE hosts SET
			virtualization_defaults_json = ?, virtualization_defaults_source_revision = ?,
			virtualization_defaults_revision = virtualization_defaults_revision + 1,
			updated_at = ? WHERE id = ?`, string(raw), revision, databaseTime(tx.now), host.ID); err != nil {
			return dbError(err)
		}
	}
	return nil
}

func (tx *PlatformTx) applyGlobalTrafficPolicy(ctx context.Context, defaults domain.TrafficPolicy, revision uint64, actorID string) error {
	hosts, err := tx.activeHostsForPolicyUpdate(ctx)
	if err != nil {
		return err
	}
	for _, host := range hosts {
		effective := host.TrafficPolicyOverrides.Resolve(defaults)
		if effective.Validate() != nil {
			return fmt.Errorf("%w: Host %q resolves an invalid traffic policy", ErrConflict, host.Name)
		}
		if sameTrafficPolicy(effective, host.TrafficPolicy) {
			if _, err := tx.rw.ExecContext(ctx, `UPDATE hosts SET traffic_policy_source_revision = ? WHERE id = ?`, revision, host.ID); err != nil {
				return dbError(err)
			}
			continue
		}
		effectiveRaw, err := json.Marshal(effective)
		if err != nil {
			return err
		}
		if _, err := tx.rw.ExecContext(ctx, `UPDATE hosts SET
			traffic_policy_json = ?, traffic_policy_source_revision = ?,
			traffic_policy_revision = traffic_policy_revision + 1, updated_at = ? WHERE id = ?`,
			string(effectiveRaw), revision, databaseTime(tx.now), host.ID); err != nil {
			return dbError(err)
		}
		if _, err := tx.rw.ExecContext(ctx, `INSERT INTO host_traffic_policy_revisions (
			host_id, revision, policy_json, effective_at, created_by
		) VALUES (?, ?, ?, ?, ?)`, host.ID, host.TrafficPolicyRevision+1,
			string(effectiveRaw), databaseTime(tx.now), actorID); err != nil {
			return dbError(err)
		}
	}
	return nil
}

func sameTrafficPolicy(left, right domain.TrafficPolicy) bool {
	return left.Direction == right.Direction &&
		slices.Equal(left.WarningThresholdsBasisPoints, right.WarningThresholdsBasisPoints) &&
		left.Enforcement == right.Enforcement &&
		left.EnforcementRateKbps == right.EnforcementRateKbps
}

// GlobalVirtualizationDefaults returns the current creation policy and revision.
func (tx *PlatformTx) GlobalVirtualizationDefaults(ctx context.Context) (domain.VirtualizationDefaults, uint64, error) {
	return readGlobalVirtualizationDefaults(ctx, tx.rw)
}

func readGlobalVirtualizationDefaults(ctx context.Context, queryer interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}) (domain.VirtualizationDefaults, uint64, error) {
	var raw string
	var revision uint64
	if err := queryer.QueryRowContext(ctx, `SELECT value_json, revision
		FROM system_settings WHERE key = 'virtualization_defaults'`).Scan(&raw, &revision); err != nil {
		return domain.VirtualizationDefaults{}, 0, fmt.Errorf("read global virtualization defaults: %w", err)
	}
	var defaults domain.VirtualizationDefaults
	if json.Unmarshal([]byte(raw), &defaults) != nil || defaults.Validate() != nil || revision == 0 {
		return domain.VirtualizationDefaults{}, 0, fmt.Errorf("stored global virtualization defaults are invalid")
	}
	return defaults, revision, nil
}

// GlobalTrafficPolicy returns the current network accounting policy and revision.
func (tx *PlatformTx) GlobalTrafficPolicy(ctx context.Context) (domain.TrafficPolicy, uint64, error) {
	var raw string
	var revision uint64
	if err := tx.rw.QueryRowContext(ctx, `SELECT value_json, revision
		FROM system_settings WHERE key = 'traffic_policy_defaults'`).Scan(&raw, &revision); err != nil {
		return domain.TrafficPolicy{}, 0, fmt.Errorf("read global traffic policy: %w", err)
	}
	var policy domain.TrafficPolicy
	if json.Unmarshal([]byte(raw), &policy) != nil || policy.Validate() != nil || revision == 0 {
		return domain.TrafficPolicy{}, 0, fmt.Errorf("stored global traffic policy is invalid")
	}
	return policy, revision, nil
}

// GlobalKSMEnabled returns the current Host KSM default and revision.
func (tx *PlatformTx) GlobalKSMEnabled(ctx context.Context) (bool, uint64, error) {
	var raw string
	var enabled bool
	var revision uint64
	if err := tx.rw.QueryRowContext(ctx, `SELECT value_json, revision
		FROM system_settings WHERE key = 'ksm_enabled'`).Scan(&raw, &revision); err != nil {
		return false, 0, fmt.Errorf("read global KSM policy: %w", err)
	}
	if json.Unmarshal([]byte(raw), &enabled) != nil || revision == 0 {
		return false, 0, fmt.Errorf("stored global KSM policy is invalid")
	}
	return enabled, revision, nil
}

func canonicalSettingValue(key string, value json.RawMessage) ([]byte, error) {
	if key == "panel_timezone" {
		var zone string
		if err := jsonv2.Unmarshal(value, &zone); err != nil || zone == "" || zone == "Local" {
			return nil, fmt.Errorf("invalid IANA timezone")
		}
		if _, err := time.LoadLocation(zone); err != nil {
			return nil, fmt.Errorf("invalid IANA timezone")
		}
		return jsonv2.Marshal(zone)
	}
	if key == "site_name" || key == "site_logo" || key == "site_favicon" {
		return canonicalBrandingValue(key, value)
	}
	limit := 64
	if key == "traffic_policy_defaults" || key == "virtualization_defaults" {
		limit = 2048
	}
	canonical, err := canonicalJSON(value, limit)
	if err != nil {
		return nil, err
	}
	if key == "accent_rgb" {
		color, err := parseAccentRGB(canonical)
		if err != nil {
			return nil, err
		}
		return jsonv2.Marshal(color)
	}
	if key == "emergency_dual_control" || key == "ksm_enabled" || key == "remote_vnc_enabled" {
		if string(canonical) != "true" && string(canonical) != "false" {
			return nil, fmt.Errorf("setting requires a boolean")
		}
		return canonical, nil
	}
	if key == "virtualization_defaults" {
		var defaults domain.VirtualizationDefaults
		if err := jsonv2.Unmarshal(canonical, &defaults, jsonv2.RejectUnknownMembers(true)); err != nil || defaults.Validate() != nil {
			return nil, fmt.Errorf("global virtualization defaults are invalid")
		}
		return json.Marshal(defaults)
	}
	if key == "traffic_policy_defaults" {
		var policy domain.TrafficPolicy
		if err := jsonv2.Unmarshal(canonical, &policy, jsonv2.RejectUnknownMembers(true)); err != nil || policy.Validate() != nil {
			return nil, fmt.Errorf("global traffic policy is invalid")
		}
		return json.Marshal(policy)
	}
	var number uint64
	if err := json.Unmarshal(canonical, &number); err != nil || number == 0 || !validSettingValue(key, number) {
		return nil, fmt.Errorf("value is outside its supported range")
	}
	return canonical, nil
}

func validSettingValue(key string, value uint64) bool {
	switch key {
	case "usage_cycle_retention_days":
		return value >= 365 && value <= 36500
	case "operation_retention_days", "notification_retention_days":
		return value >= 7 && value <= 3650
	case "usage_raw_retention_days":
		return value >= 35 && value <= 365
	default:
		return false
	}
}
