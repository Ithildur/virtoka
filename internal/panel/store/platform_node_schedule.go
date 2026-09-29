package store

import (
	"context"
	"database/sql"
	"encoding/json/v2"
	"errors"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/nodeproto"
)

type nodeSchedule struct {
	plan           nodeproto.Schedule
	serverID       domain.ServerID
	hostID         domain.HostID
	installationID string
	sourceRevision uint64
	sourcePolicy   string
	enabled        bool
}

func readNodeSchedules(ctx context.Context, reader sqlReader, hostID domain.HostID, installationID string) ([]nodeproto.Schedule, error) {
	// Select the latest revision across hosts before filtering moved or withdrawn plans.
	rows, err := reader.QueryContext(ctx, `SELECT revision, schedule_id, method, anchor_at, interval_seconds, payload_json, full_after
		FROM (
			SELECT DISTINCT ON (schedule_id) * FROM node_schedule_revisions
			WHERE schedule_id IN (SELECT schedule_id FROM node_schedule_revisions WHERE host_id = ? AND installation_id = ?)
			ORDER BY schedule_id, revision DESC
		) latest
		WHERE enabled AND host_id = ? AND installation_id = ? ORDER BY schedule_id`, hostID, installationID, hostID, installationID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var schedules []nodeproto.Schedule
	for rows.Next() {
		var plan nodeproto.Schedule
		var fullAfter sql.NullTime
		if err := rows.Scan(&plan.Revision, &plan.ID, &plan.Method, &plan.AnchorAt, &plan.IntervalSeconds, &plan.Payload, &fullAfter); err != nil {
			return nil, err
		}
		plan.FullAfter = fullAfter.Time
		schedules = append(schedules, plan)
	}
	return schedules, rows.Err()
}

func (tx *PlatformTx) saveNodeSchedule(ctx context.Context, item nodeSchedule) error {
	_, err := tx.rw.ExecContext(ctx, `INSERT INTO node_schedule_revisions
 (schedule_id,server_id,host_id,installation_id,source_revision,source_policy,enabled,method,anchor_at,interval_seconds,payload_json,full_after,created_at)
 VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?)`, item.plan.ID, item.serverID, item.hostID, item.installationID, item.sourceRevision, item.sourcePolicy,
		item.enabled, item.plan.Method, databaseTime(item.plan.AnchorAt), item.plan.IntervalSeconds, string(item.plan.Payload), nullableScheduleTime(item.plan.FullAfter), databaseTime(tx.now))
	return dbError(err)
}

// RefreshBackupSchedules rechecks a bounded group under the write gate. The
// initial scan only picks IDs, never the facts that authorize execution.
func (s *Platform) RefreshBackupSchedules(ctx context.Context) error {
	rows, err := s.db.QueryContext(ctx, `SELECT server_id FROM server_backup_plan_assignments
		WHERE effective_from <= now() AND (effective_until IS NULL OR effective_until > now())
		UNION
		SELECT server_id FROM node_schedule_revisions WHERE enabled AND retired_at IS NULL
		ORDER BY server_id`)
	if err != nil {
		return err
	}
	defer rows.Close()
	var ids []domain.ServerID
	for rows.Next() {
		var id domain.ServerID
		if err := rows.Scan(&id); err != nil {
			return err
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for batch := range slices.Chunk(ids, 64) {
		if err := s.Write(ctx, func(tx *PlatformTx) error {
			return tx.refreshBackupSchedules(ctx, batch)
		}); err != nil {
			return err
		}
	}
	return nil
}

func (tx *PlatformTx) refreshBackupSchedules(ctx context.Context, ids []domain.ServerID) error {
	candidates, err := backupPolicyCandidates(ctx, tx.rw, tx.now, ids, true)
	if err != nil {
		return err
	}
	previous, err := readBackupSchedules(ctx, tx.rw, ids)
	if err != nil {
		return err
	}
	bindings := map[domain.NodeProfile]map[domain.ServerID]domain.ServerBinding{
		domain.NodeProfilePVE: {}, domain.NodeProfileNativeQEMU: {},
	}
	var servers []domain.ServerID
	var repositories []domain.BackupRepositoryRevisionID
	for _, c := range candidates {
		if c.incremental {
			servers = append(servers, c.binding.ServerID)
			repositories = append(repositories, c.repositoryRevisionID)
		}
		profile := domain.NodeProfilePVE
		if c.binding.Native != nil {
			profile = domain.NodeProfileNativeQEMU
		}
		bindings[profile][c.binding.ServerID] = c.binding
	}
	bases, err := tx.latestBackupBases(ctx, servers, repositories)
	if err != nil {
		return err
	}
	volumes := make(map[domain.ServerID][]nodeproto.BackupVolumeTarget)
	for profile, group := range bindings {
		set, err := tx.backupVolumeTargets(ctx, profile, group)
		if err != nil {
			return err
		}
		maps.Copy(volumes, set)
	}
	targets := make(map[domain.BackupRepositoryRevisionID]nodeproto.BackupRepositoryTarget)
	for _, c := range candidates {
		id := c.binding.ServerID
		target, ok := targets[c.repositoryRevisionID]
		if !ok {
			revision, err := tx.getBackupRepositoryRevision(ctx, c.repositoryRevisionID)
			if err != nil {
				return err
			}
			target, err = tx.backupRepositoryTarget(ctx, revision)
			if errors.Is(err, ErrConflict) {
				continue
			}
			if err != nil {
				return err
			}
			targets[c.repositoryRevisionID] = target
		}
		request, fullAfter, err := tx.scheduledBackup(ctx, c, target, volumes[id], bases[id])
		if errors.Is(err, ErrConflict) {
			continue
		}
		if err != nil {
			return err
		}
		old := previous[id]
		delete(previous, id)
		if old.enabled && old.hostID == c.binding.HostID && old.installationID == c.installationID &&
			old.sourceRevision == c.scheduleRevision && old.sourcePolicy == string(c.planRevisionID) &&
			old.plan.AnchorAt.Equal(c.anchorAt) && old.plan.FullAfter.Equal(fullAfter) &&
			old.plan.IntervalSeconds == c.intervalHours*3600 && old.digest == request.Operation.InputDigest {
			continue
		}
		payload, err := json.Marshal(request, json.Deterministic(true))
		if err != nil {
			return err
		}
		item := nodeSchedule{plan: nodeproto.Schedule{ID: "backup_" + string(id), AnchorAt: c.anchorAt,
			IntervalSeconds: c.intervalHours * 3600, Method: nodeproto.MethodBackupCreate, Payload: payload, FullAfter: fullAfter},
			serverID: id, hostID: c.binding.HostID, installationID: c.installationID,
			sourceRevision: c.scheduleRevision, sourcePolicy: string(c.planRevisionID), enabled: true}
		if err := tx.saveNodeSchedule(ctx, item); err != nil {
			return err
		}
	}
	// Keep history until Node acknowledges withdrawal and finishes accepted work.
	for _, old := range previous {
		if !old.enabled && old.sourceRevision == old.nextRevision && old.sourcePolicy == old.nextPolicy {
			continue
		}
		old.enabled = false
		old.plan.Payload = []byte("{}")
		old.sourceRevision, old.sourcePolicy = old.nextRevision, old.nextPolicy
		if err := tx.saveNodeSchedule(ctx, old.nodeSchedule); err != nil {
			return err
		}
	}
	return nil
}

type previousBackupSchedule struct {
	nodeSchedule
	digest       string
	nextRevision uint64
	nextPolicy   string
}

// held freezes Panel scheduling without withdrawing an existing authorization.
func readBackupSchedules(ctx context.Context, reader sqlReader, ids []domain.ServerID) (map[domain.ServerID]previousBackupSchedule, error) {
	rows, err := reader.QueryContext(ctx, `SELECT plan.schedule_id, plan.server_id, plan.host_id, plan.installation_id,
		plan.source_revision, plan.source_policy, plan.enabled, plan.anchor_at, plan.interval_seconds,
		plan.full_after, COALESCE(plan.payload_json #>> '{operation,input_digest}', ''),
		COALESCE(assignment.backup_plan_revision_id, plan.source_policy),
		CASE WHEN assignment.server_id IS NULL THEN plan.source_revision ELSE COALESCE((
			SELECT MAX(revision) FROM server_backup_schedule_revisions WHERE server_id = server.id
		), 0) END
	FROM servers server
	JOIN LATERAL (
		SELECT * FROM node_schedule_revisions WHERE schedule_id = 'backup_' || server.id ORDER BY revision DESC LIMIT 1
	) plan ON TRUE
	LEFT JOIN server_backup_plan_assignments assignment ON assignment.server_id = server.id
		AND assignment.effective_from <= now() AND (assignment.effective_until IS NULL OR assignment.effective_until > now())
	WHERE server.id = ANY(?) AND server.administrative_state <> 'held'`, textArray(ids))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	previous := make(map[domain.ServerID]previousBackupSchedule)
	for rows.Next() {
		var old previousBackupSchedule
		var fullAfter sql.NullTime
		if err := rows.Scan(&old.plan.ID, &old.serverID, &old.hostID, &old.installationID,
			&old.sourceRevision, &old.sourcePolicy, &old.enabled, &old.plan.AnchorAt, &old.plan.IntervalSeconds,
			&fullAfter, &old.digest, &old.nextPolicy, &old.nextRevision); err != nil {
			return nil, err
		}
		old.plan.FullAfter = fullAfter.Time
		old.plan.Method = nodeproto.MethodBackupCreate
		previous[old.serverID] = old
	}
	return previous, rows.Err()
}

func (tx *PlatformTx) scheduledBackup(ctx context.Context, c backupPolicyCandidate, target nodeproto.BackupRepositoryTarget,
	volumes []nodeproto.BackupVolumeTarget, base domain.Backup) (nodeproto.BackupCreateRequest, time.Time, error) {
	if len(volumes) == 0 || len(volumes) > domain.MaximumBackupVolumes || c.binding.PVE != nil && len(volumes) > 32 {
		return nodeproto.BackupCreateRequest{}, time.Time{}, ErrConflict
	}
	var manifest []domain.BackupVolume
	if base.ID != "" {
		manifest = backupVolumeManifest(volumes)
	}
	operationID := domain.OperationID("schedule_" + string(c.binding.ServerID))
	id := domain.BackupID("template_" + string(c.binding.ServerID))
	intent := domain.CreateBackupIntent{RepositoryID: c.repositoryID, DesiredConsistency: c.policy.Consistency,
		ConsistencyFailure: c.policy.ConsistencyFailure, Execution: c.policy.Execution,
		ForcedFullHours: c.policy.Schedule.ForcedFullIntervalHours}
	lineage, err := tx.selectBackupLineage(ctx, id, base, c.incremental, manifest, intent.ForcedFullHours)
	if err != nil {
		return nodeproto.BackupCreateRequest{}, time.Time{}, err
	}
	request, err := backupCreateRequest(operationID, c.binding, id, lineage, c.anchorAt, target, volumes, c.native, intent)
	return request, lineage.FullAfter, err
}

// NodeSchedules builds a complete installation-bound snapshot with protected
// repository inputs injected only into the authenticated control request.
func (s *Platform) NodeSchedules(ctx context.Context, hostID domain.HostID) (nodeproto.ScheduleSync, error) {
	var request nodeproto.ScheduleSync
	err := s.Write(ctx, func(tx *PlatformTx) error {
		host, err := tx.GetHost(ctx, hostID)
		if err != nil {
			return err
		}
		request.InstallationID = host.InstallationID
		if err := tx.rw.QueryRowContext(ctx, `SELECT COALESCE(MAX(revision),0) FROM node_schedule_revisions
 WHERE schedule_id IN (SELECT schedule_id FROM node_schedule_revisions WHERE host_id = ? AND installation_id = ?)`, hostID, host.InstallationID).Scan(&request.Generation); err != nil {
			return err
		}
		request.Schedules, err = readNodeSchedules(ctx, tx.rw, hostID, host.InstallationID)
		if err != nil {
			return err
		}
		credentials := make(map[domain.BackupRepositoryRevisionID]nodeproto.BackupRepositorySecrets)
		defer func() {
			for _, secrets := range credentials {
				secrets.Clear()
			}
		}()
		for i := range request.Schedules {
			plan := &request.Schedules[i]
			if plan.Method != nodeproto.MethodBackupCreate {
				continue
			}
			var backup nodeproto.BackupCreateRequest
			if err := json.Unmarshal(plan.Payload, &backup); err != nil {
				return err
			}
			id := backup.Repository.RepositoryRevisionID
			secrets, ok := credentials[id]
			if !ok {
				secrets, _, err = tx.backupRepositorySecrets(ctx, id)
				if err != nil {
					return err
				}
				credentials[id] = secrets
			}
			backup.Repository.Secrets = secrets
			plan.Payload, err = json.Marshal(backup, json.Deterministic(true))
			if err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		for _, plan := range request.Schedules {
			clear(plan.Payload)
		}
		return nodeproto.ScheduleSync{}, err
	}
	return request, nil
}

// NodeScheduleGeneration reads the desired snapshot without opening credentials.
func (s *Platform) NodeScheduleGeneration(ctx context.Context, hostID domain.HostID, installationID string) (uint64, error) {
	var generation uint64
	err := s.db.QueryRowContext(ctx, `SELECT COALESCE(MAX(revision),0) FROM node_schedule_revisions
 WHERE schedule_id IN (SELECT schedule_id FROM node_schedule_revisions WHERE host_id=? AND installation_id=?)`, hostID, installationID).Scan(&generation)
	return generation, err
}

const inactiveNodeScheduleRevisions = `host_id = @host_id AND installation_id = @installation_id
	AND revision <= @generation AND retired_at IS NULL
	AND revision NOT IN (SELECT value::bigint FROM jsonb_array_elements_text(CAST(@active AS jsonb)))`

// AcknowledgeNodeSchedules records installation-specific application evidence.
func (s *Platform) AcknowledgeNodeSchedules(ctx context.Context, hostID domain.HostID, request nodeproto.ScheduleSync, status nodeproto.ScheduleStatus) error {
	if status.Generation != request.Generation || status.Generation == 0 || status.ActiveRevisions == nil {
		return fmt.Errorf("%w: schedule acknowledgement differs", ErrConflict)
	}
	var previous uint64
	for _, revision := range status.ActiveRevisions {
		if revision <= previous || revision > status.Generation {
			return fmt.Errorf("%w: active schedule revisions are invalid", ErrConflict)
		}
		previous = revision
	}
	active, err := json.Marshal(status.ActiveRevisions)
	if err != nil {
		return err
	}
	args := []any{sql.Named("host_id", hostID), sql.Named("installation_id", request.InstallationID),
		sql.Named("generation", status.Generation), sql.Named("active", string(active))}
	var installationID string
	var needsWrite bool
	err = s.db.QueryRowContext(ctx, `SELECT host.installation_id,
		NOT EXISTS (SELECT 1 FROM node_schedule_hosts WHERE host_id = @host_id
			AND installation_id = @installation_id AND applied_generation >= @generation)
		OR EXISTS (SELECT 1 FROM node_schedule_revisions WHERE `+inactiveNodeScheduleRevisions+`)
		FROM hosts host WHERE host.id = @host_id`, args...).Scan(&installationID, &needsWrite)
	if errorsIsNoRows(err) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	if installationID != request.InstallationID {
		return ErrConflict
	}
	if !needsWrite {
		return nil
	}

	return s.Write(ctx, func(tx *PlatformTx) error {
		host, err := tx.GetHost(ctx, hostID)
		if err != nil {
			return err
		}
		if host.InstallationID != request.InstallationID {
			return ErrConflict
		}
		_, err = tx.rw.ExecContext(ctx, `INSERT INTO node_schedule_hosts(host_id,installation_id,applied_generation,applied_at)
 VALUES(?,?,?,?) ON CONFLICT(host_id) DO UPDATE SET installation_id=EXCLUDED.installation_id,
 applied_generation=EXCLUDED.applied_generation,applied_at=EXCLUDED.applied_at
 WHERE node_schedule_hosts.installation_id <> EXCLUDED.installation_id OR node_schedule_hosts.applied_generation < EXCLUDED.applied_generation`, hostID, request.InstallationID, status.Generation, databaseTime(tx.now))
		if err != nil {
			return dbError(err)
		}
		_, err = tx.rw.ExecContext(ctx, `UPDATE node_schedule_revisions SET retired_at = @retired_at WHERE `+inactiveNodeScheduleRevisions,
			append(args, sql.Named("retired_at", databaseTime(tx.now)))...)
		return dbError(err)
	})
}

func nullableScheduleTime(at time.Time) any {
	if at.IsZero() {
		return nil
	}
	return databaseTime(at)
}

func backupScheduleDelivery(ctx context.Context, reader sqlQueryer, schedule domain.ServerBackupSchedule) (string, error) {
	var delivery string
	err := reader.QueryRowContext(ctx, `SELECT CASE
		WHEN plan.revision IS NULL AND NOT ('schedule.local' = ANY(host.capabilities)) THEN 'panel'
		WHEN plan.revision IS NULL AND NOT @enabled THEN 'applied'
		WHEN plan.source_revision = @revision AND plan.source_policy = @policy AND plan.enabled = @enabled
		  AND plan.host_id = host.id AND plan.installation_id = host.installation_id
		  AND applied.installation_id = host.installation_id AND applied.applied_generation >= plan.revision
		  AND (NOT @enabled OR (
			@available AND plan.payload_json #>> '{repository,repository_id}' = @repository
			AND plan.payload_json #>> '{repository,repository_revision_id}' = (
				SELECT id FROM backup_repository_revisions WHERE repository_id = @repository
				ORDER BY revision_number DESC LIMIT 1)
			AND plan.payload_json #>> '{operation,binding_generation}' = binding.generation::text
			AND plan.interval_seconds = @interval AND plan.anchor_at = @anchor
		  )) THEN 'applied'
		ELSE 'pending' END
	FROM server_bindings binding JOIN hosts host ON host.id = binding.host_id
	LEFT JOIN LATERAL (
		SELECT * FROM node_schedule_revisions WHERE schedule_id = @schedule ORDER BY revision DESC LIMIT 1
	) plan ON TRUE
	LEFT JOIN node_schedule_hosts applied ON applied.host_id = host.id
	WHERE binding.server_id = @server AND binding.unbound_at IS NULL`,
		sql.Named("enabled", schedule.Enabled), sql.Named("revision", schedule.Revision),
		sql.Named("policy", schedule.BackupPlanRevisionID), sql.Named("available", schedule.BlockedReason == ""),
		sql.Named("repository", schedule.RepositoryID), sql.Named("interval", schedule.IntervalHours*3600),
		sql.Named("anchor", nullableScheduleTime(schedule.AnchorAt)),
		sql.Named("schedule", "backup_"+string(schedule.ServerID)), sql.Named("server", schedule.ServerID)).Scan(&delivery)
	return delivery, dbError(err)
}

// LocalScheduleTime checks that an occurrence belongs to its authorized cadence.
func localScheduleTime(plan nodeproto.Schedule, at time.Time) bool {
	if at.Before(plan.AnchorAt) {
		return false
	}
	if plan.IntervalSeconds == 0 {
		return at.Equal(plan.AnchorAt)
	}
	return at.Sub(plan.AnchorAt)%(time.Duration(plan.IntervalSeconds)*time.Second) == 0
}
