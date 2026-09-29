package store

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/nodeproto"
)

type backupPolicyCandidate struct {
	binding              domain.ServerBinding
	native               *nodeproto.NativeBackupConfiguration
	incremental          bool
	installationID       string
	planRevisionID       domain.BackupPlanRevisionID
	repositoryRevisionID domain.BackupRepositoryRevisionID
	repositoryID         domain.BackupRepositoryID
	policy               domain.BackupPolicy
	intervalHours        uint32
	anchorAt             time.Time
	scheduleRevision     uint64
}

// ScheduleBackupRetention selects older verified Backups that
// exceed the current immutable Backup Plan limits. The limit applies after
// policy evaluation, and the newest ready Backup is never deleted.
func (s *Platform) ScheduleBackupRetention(ctx context.Context, at time.Time, remaining int) error {
	if at.IsZero() || remaining < 1 || remaining > 500 {
		return fmt.Errorf("%w: Backup retention scheduler input is invalid", ErrInvalid)
	}
	return s.Write(ctx, func(tx *PlatformTx) error {
		rows, err := tx.rw.QueryContext(ctx, `WITH ready AS (
			SELECT server_id, count(*) AS objects, sum(size_bytes) AS bytes, min(created_at) AS oldest
			FROM backups
			WHERE state = 'ready'
			GROUP BY server_id
			HAVING count(*) > 1
		)
		SELECT server.id, revision.policy_json
		FROM servers server
		JOIN ready ON ready.server_id = server.id
		JOIN server_backup_plan_assignments assignment ON assignment.server_id = server.id
		  AND assignment.effective_from <= @at
		  AND (assignment.effective_until IS NULL OR assignment.effective_until > @at)
		JOIN backup_plan_revisions revision ON revision.id = assignment.backup_plan_revision_id
		CROSS JOIN LATERAL jsonb_to_record(revision.policy_json -> 'retention')
			AS policy(max_objects integer, max_bytes bigint, max_age_hours integer)
		WHERE server.lifecycle = 'active' AND server.administrative_state <> 'held'
		  AND (ready.objects > policy.max_objects
		    OR ready.bytes > policy.max_bytes
		    OR (policy.max_age_hours > 0 AND ready.oldest + policy.max_age_hours * interval '1 hour' < @at))
		ORDER BY server.id`, sql.Named("at", databaseTime(at)))
		if err != nil {
			return err
		}
		type policyServer struct {
			id     domain.ServerID
			policy domain.BackupPolicy
		}
		servers := make([]policyServer, 0)
		for rows.Next() {
			var item policyServer
			var raw string
			if err := rows.Scan(&item.id, &raw); err != nil {
				rows.Close()
				return err
			}
			if json.Unmarshal([]byte(raw), &item.policy) != nil || item.policy.Validate() != nil {
				rows.Close()
				return fmt.Errorf("stored Backup Plan revision is invalid")
			}
			if item.policy.Enabled() {
				servers = append(servers, item)
			}
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return err
		}
		if err := rows.Close(); err != nil {
			return err
		}
		for _, server := range servers {
			backups, err := tx.readyBackupsNewestFirst(ctx, server.id)
			if err != nil {
				return err
			}
			locked, err := tx.lockedBackups(ctx, server.id)
			if err != nil {
				return err
			}
			retention := server.policy.Retention
			keep, err := selectRetainedBackups(backups, locked, retention, at)
			if errors.Is(err, errBackupChainUnavailable) {
				// A missing dependency leaves this Server's chain untouched;
				// it must not roll back retention for unrelated Servers.
				continue
			}
			if err != nil {
				return err
			}

			for _, backup := range backups {
				if _, retained := keep[backup.ID]; retained {
					continue
				}
				operation, reused, err := tx.createBackupDeleteIntent(ctx, BackupDeleteCreate{
					ServerID: backup.ServerID,
					BackupID: backup.ID,
					Actor:    domain.PrincipalRef{Kind: domain.PrincipalKindSystem, ID: "backup-retention"},
					RequestID: "scheduler:backup-retention:" + string(backup.ID) + ":" +
						at.UTC().Truncate(24*time.Hour).Format("2006-01-02"),
					Idempotency: retentionIdempotency(at, backup.ID),
				})
				if err != nil {
					if errors.Is(err, ErrConflict) || errors.Is(err, ErrCapacity) {
						continue
					}
					return err
				}
				if reused {
					continue
				}
				detail, _ := json.Marshal(map[string]any{
					"backup_id": backup.ID, "max_objects": retention.MaxObjects,
					"max_bytes": retention.MaxBytes, "max_age_hours": retention.MaxAgeHours,
				})
				if err := tx.AppendOperationStep(ctx, operation.ID, "retention_scheduled", "succeeded", detail); err != nil {
					return err
				}
				remaining--
				if remaining == 0 {
					return nil
				}
			}
		}
		return nil
	})
}

func (tx *PlatformTx) lockedBackups(ctx context.Context, serverID domain.ServerID) (map[domain.BackupID]struct{}, error) {
	rows, err := tx.rw.QueryContext(ctx, `SELECT lock.resource_id FROM operation_locks lock
		JOIN backups backup ON backup.id = lock.resource_id
		WHERE lock.resource_kind = 'backup' AND backup.server_id = ?`, serverID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	locked := make(map[domain.BackupID]struct{})
	for rows.Next() {
		var id domain.BackupID
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		locked[id] = struct{}{}
	}
	return locked, rows.Err()
}

func selectRetainedBackups(backups []domain.Backup, locked map[domain.BackupID]struct{},
	policy domain.BackupRetentionPolicy, at time.Time) (map[domain.BackupID]struct{}, error) {
	byID := make(map[domain.BackupID]*domain.Backup, len(backups))
	for i := range backups {
		backup := &backups[i]
		if backup.State != domain.BackupStateReady || backup.ValidateLineage() != nil {
			return nil, fmt.Errorf("retention received an invalid ready Backup")
		}
		if _, duplicate := byID[backup.ID]; duplicate {
			return nil, fmt.Errorf("retention received a duplicate Backup")
		}
		byID[backup.ID] = backup
	}
	required := make(map[domain.BackupID]struct{}, len(backups))
	for index := 0; index < len(backups) && uint32(index) < policy.KeepLast; index++ {
		required[backups[index].ID] = struct{}{}
	}
	if len(backups) != 0 {
		required[backups[0].ID] = struct{}{}
	}
	for id := range locked {
		if _, exists := byID[id]; exists {
			required[id] = struct{}{}
		}
	}
	protectRetentionBuckets(backups, required, int(policy.KeepDaily), func(value time.Time) string {
		return value.UTC().Format("2006-01-02")
	})
	protectRetentionBuckets(backups, required, int(policy.KeepWeekly), func(value time.Time) string {
		year, week := value.UTC().ISOWeek()
		return fmt.Sprintf("%04d-%02d", year, week)
	})
	protectRetentionBuckets(backups, required, int(policy.KeepMonthly), func(value time.Time) string {
		return value.UTC().Format("2006-01")
	})
	protectRetentionBuckets(backups, required, int(policy.KeepYearly), func(value time.Time) string {
		return value.UTC().Format("2006")
	})
	keep := make(map[domain.BackupID]struct{}, len(backups))
	var retainedBytes domain.Bytes
	var chain []domain.BackupID
	retain := func(backup *domain.Backup, mandatory bool) error {
		chain = chain[:0]
		total := retainedBytes
		for {
			if _, exists := keep[backup.ID]; exists {
				break
			}
			if ^uint64(0)-uint64(total) < uint64(backup.SizeBytes) {
				return fmt.Errorf("stored Backup sizes cannot be accounted")
			}
			total += backup.SizeBytes
			chain = append(chain, backup.ID)
			if backup.BaseBackupID == "" {
				break
			}
			base, exists := byID[backup.BaseBackupID]
			if !exists {
				return errBackupChainUnavailable
			}
			// Strictly decreasing creation times also exclude cycles.
			if !base.CreatedAt.Before(backup.CreatedAt) {
				return fmt.Errorf("retained Backup base is unavailable")
			}
			backup = base
		}
		if !mandatory && (len(keep)+len(chain) > int(policy.MaxObjects) || total > policy.MaxBytes) {
			return nil
		}
		for _, id := range chain {
			keep[id] = struct{}{}
		}
		retainedBytes = total
		return nil
	}
	for id := range required {
		if err := retain(byID[id], true); err != nil {
			return nil, err
		}
	}

	var oldestAllowed time.Time
	if policy.MaxAgeHours != 0 {
		oldestAllowed = at.UTC().Add(-time.Duration(policy.MaxAgeHours) * time.Hour)
	}
	for i := range backups {
		backup := &backups[i]
		if !oldestAllowed.IsZero() && backup.CreatedAt.Before(oldestAllowed) {
			continue
		}
		if err := retain(backup, false); err != nil {
			return nil, err
		}
	}
	return keep, nil
}

func protectRetentionBuckets(backups []domain.Backup, keep map[domain.BackupID]struct{},
	limit int, bucket func(time.Time) string) {
	if limit == 0 {
		return
	}
	seen := make(map[string]struct{}, limit)
	for _, backup := range backups {
		key := bucket(backup.CreatedAt)
		if _, exists := seen[key]; exists {
			continue
		}
		seen[key] = struct{}{}
		keep[backup.ID] = struct{}{}
		if len(seen) == limit {
			return
		}
	}
}

func (tx *PlatformTx) readyBackupsNewestFirst(ctx context.Context,
	serverID domain.ServerID) ([]domain.Backup, error) {
	rows, err := tx.rw.QueryContext(ctx, `SELECT `+backupSelectColumns+` FROM backups backup
		JOIN backup_repository_revisions revision ON revision.id = backup.repository_revision_id
		WHERE backup.server_id = ? AND backup.state = 'ready'
		ORDER BY backup.created_at DESC, backup.id DESC`, serverID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := make([]domain.Backup, 0, 16)
	for rows.Next() {
		item, err := scanBackup(rows)
		if err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return items, rows.Err()
}

// ScheduleDueBackups creates a bounded batch of idempotent backup Operations.
// The limit applies after eligibility checks so unavailable low-ID Servers cannot
// starve later Servers. Missed intervals are not replayed as a downtime burst.
func (s *Platform) ScheduleDueBackups(ctx context.Context, at time.Time, remaining int) error {
	if at.IsZero() || remaining < 1 || remaining > 500 {
		return fmt.Errorf("%w: Backup policy scheduler input is invalid", ErrInvalid)
	}
	candidates, err := backupPolicyCandidates(ctx, s.db, at, nil, false)
	if err != nil {
		return err
	}
	for _, candidate := range candidates {
		if at.Before(candidate.anchorAt) {
			continue
		}
		scheduled := false
		err := s.Write(ctx, func(tx *PlatformTx) error {
			current, err := backupPolicyCandidates(ctx, tx.rw, at, []domain.ServerID{candidate.binding.ServerID}, false)
			if err != nil {
				return err
			}
			if len(current) == 0 {
				return nil
			}
			candidate = current[0]
			interval := time.Duration(candidate.intervalHours) * time.Hour
			if at.Before(candidate.anchorAt) {
				return nil
			}
			slot := candidate.anchorAt.Add(time.Duration(at.Sub(candidate.anchorAt)/interval) * interval)
			var alreadyScheduled bool
			if err := tx.rw.QueryRowContext(ctx, `SELECT EXISTS(
				SELECT 1 FROM backups WHERE server_id = ? AND created_at >= ?
				  AND state IN ('creating', 'ready')
			)`, candidate.binding.ServerID, databaseTime(slot)).Scan(&alreadyScheduled); err != nil {
				return err
			}
			if alreadyScheduled {
				return nil
			}
			intent := domain.CreateBackupIntent{RepositoryID: candidate.repositoryID,
				DesiredConsistency: candidate.policy.Consistency,
				ConsistencyFailure: candidate.policy.ConsistencyFailure,
				Execution:          candidate.policy.Execution,
				ForcedFullHours:    candidate.policy.Schedule.ForcedFullIntervalHours}
			input, err := json.Marshal(intent)
			if err != nil {
				return err
			}
			key := sha256.Sum256([]byte("backup.policy\x00" + string(candidate.binding.ServerID) + "\x00" + slot.Format(time.RFC3339Nano)))
			serverResource := domain.ResourceRef{Kind: domain.ResourceKindServer, ID: string(candidate.binding.ServerID)}
			operation, reused, err := tx.createBackupIntent(ctx, domain.OperationCreate{
				Type:  domain.OperationTypeBackupCreate,
				Actor: domain.PrincipalRef{Kind: domain.PrincipalKindSystem, ID: "backup-policy"},
				Input: input, BindingGeneration: candidate.binding.Generation,
				Resources: []domain.ResourceRef{
					serverResource,
					{Kind: domain.ResourceKindProvider, ID: string(candidate.binding.ProviderID)},
					{Kind: domain.ResourceKindHost, ID: strconv.FormatInt(int64(candidate.binding.HostID), 10)},
				},
				Locks:               []domain.OperationLock{{Resource: serverResource, Generation: candidate.binding.Generation}},
				CancellationAllowed: false, RetryAllowed: true,
				Idempotency: domain.OperationIdempotency{
					Method: "backup.policy", ResourceScope: "server/" + string(candidate.binding.ServerID),
					KeyHash: key, ExpiresAt: slot.Add(interval).Add(7 * 24 * time.Hour),
				},
				RequestID: "scheduler:backup-policy:" + string(candidate.binding.ServerID) + ":" + slot.Format(time.RFC3339),
			}, intent)
			if err != nil {
				return err
			}
			if !reused {
				scheduled = true
				detail, _ := json.Marshal(map[string]any{
					"policy_slot": slot, "interval_hours": candidate.intervalHours,
					"repository_id": candidate.repositoryID,
				})
				if err := tx.AppendOperationStep(ctx, operation.ID, "policy_scheduled", "succeeded", detail); err != nil {
					return err
				}
			}
			return nil
		})
		if errors.Is(err, ErrCapacity) || errors.Is(err, ErrConflict) {
			continue
		}
		if err != nil {
			return err
		}
		if scheduled {
			remaining--
			if remaining == 0 {
				break
			}
		}
	}
	return nil
}

// Read the newest customer override before checking its Plan. A superseded
// Plan's older override must never become active again.
func backupPolicyCandidates(ctx context.Context, reader sqlReader, at time.Time, ids []domain.ServerID, local bool) ([]backupPolicyCandidate, error) {
	scope := `'schedule.local' = ANY(selected_host.capabilities)`
	if !local {
		// Delegation survives disconnection, disabled schedules and capability changes.
		scope = `observed.stale = FALSE AND observed.power_state IN ('running', 'paused', 'stopped')
		  AND NOT EXISTS (SELECT 1 FROM operation_locks lock
			WHERE lock.resource_kind = 'server' AND lock.resource_id = server.id)
		  AND NOT EXISTS (SELECT 1 FROM node_schedule_revisions delegated
			WHERE delegated.schedule_id = 'backup_' || server.id)`
	}
	if ids != nil {
		scope += " AND server.id = ANY(@ids)"
	}
	rows, err := reader.QueryContext(ctx, `SELECT server.id, binding.provider_id, binding.host_id,
		binding.generation, binding.incarnation_id, binding.pve_guest_type, binding.pve_vmid, binding.native_domain_uuid,
		selected_host.installation_id, assignment.effective_from, plan.id, plan.policy_json,
		COALESCE(schedule.revision, 0), CASE WHEN schedule.backup_plan_revision_id = plan.id THEN schedule.anchor_at END,
		schedule.interval_hours, target.id, target.revision_id,
		config.id, config.digest, head.committed_provider_digest, config.config_json,
		CASE WHEN config.id IS NOT NULL THEN `+nativeIncrementalEligible+` ELSE FALSE END
	FROM servers server
	JOIN server_bindings binding ON binding.server_id = server.id AND binding.unbound_at IS NULL
	JOIN server_backup_plan_assignments assignment ON assignment.server_id = server.id
	  AND assignment.effective_from <= @at AND (assignment.effective_until IS NULL OR assignment.effective_until > @at)
	JOIN backup_plan_revisions plan ON plan.id = assignment.backup_plan_revision_id
	JOIN providers provider ON provider.id = binding.provider_id AND provider.state = 'active'
	JOIN hosts selected_host ON selected_host.id = binding.host_id AND selected_host.provider_id = provider.id
	  AND selected_host.lifecycle = 'enrolled' AND NOT selected_host.maintenance AND selected_host.installation_id <> ''
	LEFT JOIN observed_servers observed ON observed.server_id = server.id AND observed.binding_generation = binding.generation
	LEFT JOIN native_config_heads head ON @local AND head.server_id = binding.server_id AND binding.backend_kind = 'native_qemu'
	LEFT JOIN native_config_revisions config ON config.id = head.committed_revision_id
	  AND config.server_id = binding.server_id AND config.binding_generation = binding.generation
	LEFT JOIN LATERAL (
		SELECT revision, backup_plan_revision_id, enabled, anchor_at, interval_hours, repository_id
		FROM server_backup_schedule_revisions WHERE server_id = server.id ORDER BY revision DESC LIMIT 1
	) schedule ON TRUE
	JOIN LATERAL (
		SELECT repository.id, revision.id AS revision_id`+backupRepositoryFrom+`
		WHERE (schedule.backup_plan_revision_id IS DISTINCT FROM plan.id OR repository.id = schedule.repository_id)
		  AND `+backupRepositoryAvailable+`
		ORDER BY repository.id LIMIT 1
	) target ON TRUE
	WHERE server.lifecycle = 'active' AND server.administrative_state = 'enabled' AND NOT server.suspended
	  AND 'backup.create' = ANY(provider.capabilities) AND 'backup.create' = ANY(selected_host.capabilities)
	  AND (schedule.backup_plan_revision_id IS DISTINCT FROM plan.id OR schedule.enabled)
	  AND `+scope+`
	ORDER BY server.id`, sql.Named("at", databaseTime(at)), sql.Named("ids", textArray(ids)), sql.Named("local", local))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var candidates []backupPolicyCandidate
	for rows.Next() {
		var c backupPolicyCandidate
		var policyRaw string
		var effective time.Time
		var anchor sql.NullTime
		var interval sql.NullInt64
		var guest, uuid, configID, digest, providerDigest sql.NullString
		var config []byte
		var vmid sql.NullInt64
		b := &c.binding
		if err := rows.Scan(&b.ServerID, &b.ProviderID, &b.HostID, &b.Generation, &b.IncarnationID,
			&guest, &vmid, &uuid, &c.installationID, &effective, &c.planRevisionID, &policyRaw,
			&c.scheduleRevision, &anchor, &interval, &c.repositoryID, &c.repositoryRevisionID,
			&configID, &digest, &providerDigest, &config, &c.incremental); err != nil {
			return nil, err
		}
		if guest.Valid {
			b.PVE = &domain.PVEBindingRef{GuestType: domain.PVEGuestType(guest.String), VMID: uint32(vmid.Int64)}
		} else {
			b.Native = &domain.NativeBindingRef{DomainUUID: uuid.String}
			if local {
				if !configID.Valid {
					continue
				}
				c.native = &nodeproto.NativeBackupConfiguration{RevisionID: domain.NativeConfigRevisionID(configID.String),
					Digest: digest.String, ProviderRevision: providerDigest.String}
				if err := json.Unmarshal(config, &c.native.Configuration); err != nil {
					return nil, fmt.Errorf("read scheduled Native configuration: %w", err)
				}
				if unknown := c.native.Configuration.Unknown; unknown != nil {
					c.native.ArtifactSetDigest = unknown.ArtifactSetDigest
				}
			}
		}
		if json.Unmarshal([]byte(policyRaw), &c.policy) != nil || c.policy.Validate() != nil {
			return nil, fmt.Errorf("stored Backup Plan revision is invalid")
		}
		if !c.policy.Enabled() {
			continue
		}
		if anchor.Valid {
			c.anchorAt, c.intervalHours = anchor.Time.UTC(), uint32(interval.Int64)
		} else {
			schedule := c.policy.Schedule
			c.intervalHours = schedule.DefaultIntervalHours
			c.anchorAt = nextBackupAnchor(effective, deterministicBackupMinute(b.ServerID,
				schedule.WindowStartMinuteUTC, schedule.WindowDurationMinutes))
		}
		if c.intervalHours != 0 {
			candidates = append(candidates, c)
		}
	}
	return candidates, rows.Err()
}
