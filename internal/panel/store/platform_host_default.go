package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/Ithildur/virtoka/internal/domain"
)

// HostDefaultState returns the administrative safe-default projection for one
// Native Host. It never expands defaults at read or run time.
func (s *Platform) HostDefaultState(ctx context.Context, hostID domain.HostID) (domain.HostDefaultState, error) {
	if hostID <= 0 {
		return domain.HostDefaultState{}, fmt.Errorf("%w: Host ID is required", ErrInvalid)
	}
	host, err := s.GetHost(ctx, hostID)
	if err != nil {
		return domain.HostDefaultState{}, err
	}
	if host.Profile != domain.NodeProfileNativeQEMU {
		return domain.HostDefaultState{}, fmt.Errorf("%w: Host defaults require a Native Host", ErrInvalid)
	}
	var result domain.HostDefaultState
	current, err := readHostDefault(ctx, s.db, hostID)
	if err == nil {
		result.Current = &current
	} else if !errors.Is(err, ErrNotFound) {
		return domain.HostDefaultState{}, err
	}
	if err := s.db.QueryRowContext(ctx, `SELECT
		COUNT(*),
		COALESCE(SUM(CASE WHEN head.pending_revision_id IS NOT NULL THEN 1 ELSE 0 END), 0)
		FROM native_config_heads head
		JOIN server_bindings binding ON binding.server_id = head.server_id
			AND binding.unbound_at IS NULL AND binding.backend_kind = 'native_qemu'
		WHERE binding.host_id = ? AND head.tracking_policy = 'follow_host_safe'`, hostID).
		Scan(&result.Following, &result.Pending); err != nil {
		return domain.HostDefaultState{}, fmt.Errorf("read Host default impact: %w", err)
	}
	const latestRollouts = `WITH latest AS (
		SELECT rollout.server_id, rollout.operation_id, operation.state, operation.phase,
			operation.error_code,
			COALESCE(operation.finished_at, operation.started_at, operation.created_at) AS occurred_at,
			ROW_NUMBER() OVER (
				PARTITION BY rollout.server_id, rollout.pending_revision_id
				ORDER BY operation.created_at DESC, operation.id DESC
			) AS position
		FROM native_config_rollouts rollout
		JOIN host_default_revisions revision ON revision.id = rollout.host_default_revision_id
		JOIN native_config_heads head ON head.server_id = rollout.server_id
			AND head.pending_revision_id = rollout.pending_revision_id
		JOIN operations operation ON operation.id = rollout.operation_id
		WHERE revision.host_id = ?
	)`
	if err := s.db.QueryRowContext(ctx, latestRollouts+` SELECT
		COALESCE(SUM(CASE WHEN position = 1 AND state = 'failed' THEN 1 ELSE 0 END), 0),
		COALESCE(SUM(CASE WHEN position = 1 AND state = 'uncertain' THEN 1 ELSE 0 END), 0)
		FROM latest`, hostID).Scan(&result.Failed, &result.Uncertain); err != nil {
		return domain.HostDefaultState{}, fmt.Errorf("read Host default rollout state: %w", err)
	}
	rows, err := s.db.QueryContext(ctx, latestRollouts+` SELECT
		server_id, COALESCE((SELECT name FROM servers WHERE id = latest.server_id), ''),
		operation_id, state, phase, error_code, occurred_at
		FROM latest WHERE position = 1 AND state IN ('failed', 'uncertain')
		ORDER BY CASE state WHEN 'uncertain' THEN 0 ELSE 1 END, occurred_at DESC, operation_id
		LIMIT 20`, hostID)
	if err != nil {
		return domain.HostDefaultState{}, fmt.Errorf("list Host default rollout issues: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var issue domain.HostDefaultRolloutIssue
		var occurredAt time.Time
		if err := rows.Scan(&issue.ServerID, &issue.ServerName, &issue.OperationID, &issue.State, &issue.Phase,
			&issue.ErrorCode, &occurredAt); err != nil {
			return domain.HostDefaultState{}, fmt.Errorf("scan Host default rollout issue: %w", err)
		}
		issue.OccurredAt, err = readTime(occurredAt)
		if err != nil {
			return domain.HostDefaultState{}, err
		}
		result.RolloutIssues = append(result.RolloutIssues, issue)
	}
	if err := rows.Err(); err != nil {
		return domain.HostDefaultState{}, fmt.Errorf("list Host default rollout issues: %w", err)
	}
	return result, nil
}

// PublishHostDefault fixes a new immutable Host revision and materializes a
// complete pending NativeConfig revision for every current follower.
func (tx *PlatformTx) PublishHostDefault(ctx context.Context, hostID domain.HostID,
	expected uint64, defaults domain.HostSafeDefaults, actorID string) (domain.HostDefaultPublication, error) {
	if hostID <= 0 || actorID == "" || defaults.Validate() != nil {
		return domain.HostDefaultPublication{}, fmt.Errorf("%w: Host default publication is invalid", ErrInvalid)
	}
	host, err := tx.GetHost(ctx, hostID)
	if err != nil {
		return domain.HostDefaultPublication{}, err
	}
	if host.Profile != domain.NodeProfileNativeQEMU || host.Lifecycle == domain.HostLifecycleRemoved {
		return domain.HostDefaultPublication{}, fmt.Errorf("%w: Host defaults require a current Native Host", ErrConflict)
	}
	current, currentErr := readHostDefault(ctx, tx.rw, hostID)
	if currentErr != nil && !errors.Is(currentErr, ErrNotFound) {
		return domain.HostDefaultPublication{}, currentErr
	}
	if errors.Is(currentErr, ErrNotFound) && expected != 0 || currentErr == nil && current.Number != expected {
		return domain.HostDefaultPublication{}, fmt.Errorf("%w: Host default revision changed", ErrConflict)
	}
	digest, err := defaults.Digest()
	if err != nil {
		return domain.HostDefaultPublication{}, err
	}
	if currentErr == nil && current.Digest == digest {
		return domain.HostDefaultPublication{}, fmt.Errorf("%w: Host defaults contain no change", ErrInvalid)
	}
	number := uint64(1)
	if currentErr == nil {
		if current.Number == ^uint64(0) {
			return domain.HostDefaultPublication{}, fmt.Errorf("Host default revision overflow")
		}
		number = current.Number + 1
	}
	id, err := newID("host_default")
	if err != nil {
		return domain.HostDefaultPublication{}, err
	}
	raw, err := json.Marshal(defaults)
	if err != nil || len(raw) > 4096 {
		return domain.HostDefaultPublication{}, fmt.Errorf("%w: Host defaults exceed storage limit", ErrInvalid)
	}
	if _, err := tx.rw.ExecContext(ctx, `INSERT INTO host_default_revisions (
		id, host_id, revision, defaults_json, digest, created_at, created_by
	) VALUES (?, ?, ?, ?, ?, ?, ?)`, id, hostID, number, string(raw), digest,
		databaseTime(tx.now), actorID); err != nil {
		return domain.HostDefaultPublication{}, dbError(err)
	}
	if errors.Is(currentErr, ErrNotFound) {
		if _, err := tx.rw.ExecContext(ctx, `INSERT INTO host_default_heads (
			host_id, committed_revision_id, updated_at
		) VALUES (?, ?, ?)`, hostID, id, databaseTime(tx.now)); err != nil {
			return domain.HostDefaultPublication{}, dbError(err)
		}
	} else {
		result, err := tx.rw.ExecContext(ctx, `UPDATE host_default_heads SET
			committed_revision_id = ?, updated_at = ?
			WHERE host_id = ? AND committed_revision_id = ?`, id, databaseTime(tx.now), hostID, current.ID)
		if err != nil {
			return domain.HostDefaultPublication{}, dbError(err)
		}
		if err := requireChanged(result); err != nil {
			return domain.HostDefaultPublication{}, fmt.Errorf("%w: Host default head changed", ErrConflict)
		}
	}
	revision := domain.HostDefaultRevision{ID: domain.HostDefaultRevisionID(id), HostID: hostID,
		Number: number, Defaults: defaults, Digest: digest, CreatedAt: tx.now, CreatedBy: actorID}
	rows, err := tx.rw.QueryContext(ctx, `SELECT head.server_id
		FROM native_config_heads head
		JOIN server_bindings binding ON binding.server_id = head.server_id
			AND binding.unbound_at IS NULL AND binding.backend_kind = 'native_qemu'
		WHERE binding.host_id = ? AND head.tracking_policy = 'follow_host_safe'
		ORDER BY head.server_id`, hostID)
	if err != nil {
		return domain.HostDefaultPublication{}, err
	}
	serverIDs := make([]domain.ServerID, 0, 64)
	for rows.Next() {
		var serverID domain.ServerID
		if err := rows.Scan(&serverID); err != nil {
			rows.Close()
			return domain.HostDefaultPublication{}, err
		}
		serverIDs = append(serverIDs, serverID)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return domain.HostDefaultPublication{}, err
	}
	if err := rows.Close(); err != nil {
		return domain.HostDefaultPublication{}, err
	}
	publication := domain.HostDefaultPublication{Revision: revision, Following: uint64(len(serverIDs))}
	for _, serverID := range serverIDs {
		pending, err := tx.materializeHostDefault(ctx, serverID, revision, actorID, true)
		if err != nil {
			return domain.HostDefaultPublication{}, err
		}
		if pending {
			publication.Pending++
		}
	}
	return publication, nil
}

// SetNativeConfigTracking changes only the pending-generation policy. Pinned
// clears a Host-default pending selection; following materializes the latest
// current Host defaults immediately when they differ.
func (tx *PlatformTx) SetNativeConfigTracking(ctx context.Context, serverID domain.ServerID,
	expectedDigest string, policy domain.NativeConfigTrackingPolicy, actorID string) (domain.NativeConfigState, error) {
	if serverID == "" || !validDigest(expectedDigest) || actorID == "" ||
		policy != domain.NativeConfigPinned && policy != domain.NativeConfigFollowHostSafe {
		return domain.NativeConfigState{}, fmt.Errorf("%w: Native tracking change is invalid", ErrInvalid)
	}
	binding, err := tx.CurrentBinding(ctx, serverID)
	if err != nil {
		return domain.NativeConfigState{}, err
	}
	if binding.Native == nil {
		return domain.NativeConfigState{}, fmt.Errorf("%w: Native tracking requires a Native Server", ErrInvalid)
	}
	state, err := tx.nativeConfigState(ctx, serverID)
	if err != nil {
		return domain.NativeConfigState{}, err
	}
	if state.Committed.Digest != expectedDigest || state.Committed.BindingGeneration != binding.Generation {
		return domain.NativeConfigState{}, fmt.Errorf("%w: Native configuration revision changed", ErrConflict)
	}
	if !state.Committed.Config.CanReplaceDefinition() {
		return domain.NativeConfigState{}, fmt.Errorf("%w: Native configuration is not managed by Panel", ErrConflict)
	}
	result, err := tx.rw.ExecContext(ctx, `UPDATE native_config_heads SET tracking_policy = ?, updated_at = ?
		WHERE server_id = ? AND committed_revision_id = ?`, policy, databaseTime(tx.now), serverID, state.Committed.ID)
	if err != nil {
		return domain.NativeConfigState{}, dbError(err)
	}
	if err := requireChanged(result); err != nil {
		return domain.NativeConfigState{}, fmt.Errorf("%w: Native configuration head changed", ErrConflict)
	}
	if policy == domain.NativeConfigPinned {
		if state.Pending != nil && state.Pending.Source == "host_default" {
			if err := tx.clearNativePending(ctx, serverID, state.Committed.ID); err != nil {
				return domain.NativeConfigState{}, err
			}
		}
	} else if defaults, err := readHostDefault(ctx, tx.rw, binding.HostID); err == nil {
		if _, err := tx.materializeHostDefault(ctx, serverID, defaults, actorID, false); err != nil {
			return domain.NativeConfigState{}, err
		}
	} else if !errors.Is(err, ErrNotFound) {
		return domain.NativeConfigState{}, err
	}
	return tx.nativeConfigState(ctx, serverID)
}

func (tx *PlatformTx) materializeHostDefault(ctx context.Context, serverID domain.ServerID,
	defaults domain.HostDefaultRevision, actorID string, requireFollowing bool) (bool, error) {
	state, err := tx.nativeConfigState(ctx, serverID)
	if err != nil {
		return false, err
	}
	if requireFollowing && state.Tracking != domain.NativeConfigFollowHostSafe {
		return false, fmt.Errorf("%w: Native configuration no longer follows Host defaults", ErrConflict)
	}
	if !state.Committed.Config.CanReplaceDefinition() {
		return false, fmt.Errorf("%w: Native configuration is not managed by Panel", ErrConflict)
	}
	if state.Pending != nil && state.Pending.Source != "host_default" {
		return false, fmt.Errorf("%w: Native configuration already has a different pending change", ErrConflict)
	}
	desired := state.Committed.Config
	desired.OnBoot = defaults.Defaults.OnBoot
	digest, err := desired.Digest()
	if err != nil {
		return false, err
	}
	if digest == state.Committed.Digest {
		if state.Pending != nil {
			return false, tx.clearNativePending(ctx, serverID, state.Committed.ID)
		}
		return false, nil
	}
	var number uint64
	if err := tx.rw.QueryRowContext(ctx, `SELECT COALESCE(MAX(revision), 0) + 1
		FROM native_config_revisions WHERE server_id = ?`, serverID).Scan(&number); err != nil {
		return false, fmt.Errorf("read next Native configuration revision: %w", err)
	}
	if number == 0 {
		return false, fmt.Errorf("next Native configuration revision is invalid")
	}
	id, err := newID("native_config")
	if err != nil {
		return false, err
	}
	raw, err := json.Marshal(desired)
	if err != nil || len(raw) > 1<<20 {
		return false, fmt.Errorf("%w: Native configuration exceeds storage limit", ErrInvalid)
	}
	if _, err := tx.rw.ExecContext(ctx, `INSERT INTO native_config_revisions (
		id, server_id, revision, binding_generation, source, source_expression_state,
		source_expression_evidence_digest, config_json, digest,
		host_default_revision_id, created_at, created_by
	) VALUES (?, ?, ?, ?, 'host_default', 'platform_explicit', '', ?, ?, ?, ?, ?)`, id, serverID, number,
		state.Committed.BindingGeneration, string(raw), digest, defaults.ID, databaseTime(tx.now), actorID); err != nil {
		return false, dbError(err)
	}
	result, err := tx.rw.ExecContext(ctx, `UPDATE native_config_heads SET
		pending_revision_id = ?, pending_base_revision_id = ?, pending_base_provider_digest = ?, updated_at = ?
		WHERE server_id = ? AND committed_revision_id = ? AND committed_provider_digest = ?`, id,
		state.Committed.ID, state.CommittedProviderRev, databaseTime(tx.now), serverID,
		state.Committed.ID, state.CommittedProviderRev)
	if err != nil {
		return false, dbError(err)
	}
	if err := requireChanged(result); err != nil {
		return false, fmt.Errorf("%w: Native configuration head changed", ErrConflict)
	}
	return true, nil
}

func (tx *PlatformTx) clearNativePending(ctx context.Context, serverID domain.ServerID,
	committedID domain.NativeConfigRevisionID) error {
	result, err := tx.rw.ExecContext(ctx, `UPDATE native_config_heads SET
		pending_revision_id = NULL, pending_base_revision_id = NULL,
		pending_base_provider_digest = NULL, updated_at = ?
		WHERE server_id = ? AND committed_revision_id = ?`, databaseTime(tx.now), serverID, committedID)
	if err != nil {
		return dbError(err)
	}
	if err := requireChanged(result); err != nil {
		return fmt.Errorf("%w: Native configuration head changed", ErrConflict)
	}
	return nil
}

func readHostDefault(ctx context.Context, queryer interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}, hostID domain.HostID) (domain.HostDefaultRevision, error) {
	var revision domain.HostDefaultRevision
	var raw string
	var created time.Time
	err := queryer.QueryRowContext(ctx, `SELECT revision.id, revision.host_id, revision.revision,
		revision.defaults_json, revision.digest, revision.created_at, revision.created_by
		FROM host_default_heads head
		JOIN host_default_revisions revision ON revision.host_id = head.host_id
			AND revision.id = head.committed_revision_id
		WHERE head.host_id = ?`, hostID).Scan(&revision.ID, &revision.HostID, &revision.Number,
		&raw, &revision.Digest, &created, &revision.CreatedBy)
	if err != nil {
		if errorsIsNoRows(err) {
			return domain.HostDefaultRevision{}, ErrNotFound
		}
		return domain.HostDefaultRevision{}, fmt.Errorf("read HostDefaultRevision: %w", err)
	}
	revision.CreatedAt, err = readTime(created)
	if err != nil || json.Unmarshal([]byte(raw), &revision.Defaults) != nil ||
		revision.Defaults.Validate() != nil || revision.Number == 0 || !validDigest(revision.Digest) {
		return domain.HostDefaultRevision{}, fmt.Errorf("stored HostDefaultRevision is invalid")
	}
	digest, err := revision.Defaults.Digest()
	if err != nil || digest != revision.Digest {
		return domain.HostDefaultRevision{}, fmt.Errorf("stored HostDefaultRevision digest differs")
	}
	return revision, nil
}
