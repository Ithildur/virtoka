package store

import (
	"context"
	"encoding/json"
	"fmt"
	"math/bits"
	"time"

	platformdb "github.com/Ithildur/virtoka/db"
	"github.com/Ithildur/virtoka/internal/domain"
)

func (tx *PlatformTx) requireHostProvisionReady(ctx context.Context, hostID domain.HostID, freshAfter time.Time) error {
	var control, daemon, driver, meter, clock domain.HealthState
	var backlogRaw databaseBytes
	var checkedRaw time.Time
	if err := tx.rw.QueryRowContext(ctx, `SELECT
		health.control_state, health.daemon_state, health.driver_state,
		health.meter_state, health.clock_state, health.meter_backlog_bytes, health.checked_at
		FROM host_health health
		JOIN hosts host ON host.id = health.host_id AND host.installation_id = health.installation_id
		WHERE health.host_id = ?`, hostID).Scan(
		&control, &daemon, &driver, &meter, &clock, &backlogRaw, &checkedRaw,
	); err != nil {
		if errorsIsNoRows(err) {
			return fmt.Errorf("%w: Host health is unavailable", ErrConflict)
		}
		return err
	}
	checkedAt, err := readTime(checkedRaw)
	if err != nil {
		return err
	}
	if freshAfter.IsZero() || checkedAt.Before(freshAfter) || control != domain.HealthReady || daemon != domain.HealthReady ||
		driver != domain.HealthReady || clock != domain.HealthReady ||
		(meter != domain.HealthReady && meter != domain.HealthBacklogged) {
		return fmt.Errorf("%w: Host is not ready for provisioning", ErrConflict)
	}
	backlog, err := readDBBytes(backlogRaw)
	if err != nil {
		return err
	}
	if backlog >= domain.MeterStoreProvisionStopBytes {
		return fmt.Errorf("%w: Host Meter outbox reached the provisioning stop threshold", ErrCapacity)
	}
	return nil
}

// DatabaseStatus returns PostgreSQL and TimescaleDB health facts. Storage
// capacity belongs to deployment monitoring; the Panel does not impose an
// arbitrary database-size or object-count ceiling.
func (s *Platform) DatabaseStatus(ctx context.Context) (domain.DatabaseStatus, error) {
	return databaseStatus(ctx, s.db)
}

func databaseStatus(ctx context.Context, queryer sqlQueryer) (domain.DatabaseStatus, error) {
	status := domain.DatabaseStatus{Engine: "PostgreSQL", State: "ready"}
	var size int64
	err := queryer.QueryRowContext(ctx, `WITH policy_health AS (
		SELECT
			COUNT(*)::bigint AS jobs,
			COUNT(*) FILTER (WHERE stats.last_run_status = 'Failed')::bigint AS failed,
			COUNT(*) FILTER (
				WHERE isfinite(jobs.next_start)
				  AND jobs.next_start < clock_timestamp() - jobs.schedule_interval
			)::bigint AS overdue,
			COALESCE(MAX(CASE
				WHEN isfinite(jobs.next_start)
				 AND jobs.next_start < clock_timestamp() - jobs.schedule_interval
				THEN GREATEST(0, EXTRACT(EPOCH FROM clock_timestamp() - jobs.next_start)::bigint)
				ELSE 0
			END), 0)::bigint AS lag
		FROM timescaledb_information.jobs jobs
		LEFT JOIN timescaledb_information.job_stats stats USING (job_id)
		WHERE jobs.hypertable_schema = 'public'
	), retention_health AS (
		SELECT COALESCE(MAX(GREATEST(0,
			EXTRACT(EPOCH FROM clock_timestamp() - next_run_at)::bigint
		)), 0)::bigint AS lag
		FROM scheduler_watermarks WHERE domain = 'retention'
	), connection_health AS (
		SELECT
			COUNT(*) FILTER (WHERE datname = current_database())::bigint AS active,
			current_setting('max_connections')::bigint AS maximum
		FROM pg_stat_activity
	)
	SELECT
		current_setting('server_version'),
		(SELECT extversion FROM pg_extension WHERE extname = 'timescaledb'),
		(`+platformdb.VersionQuery+`),
		pg_database_size(current_database()),
		(SELECT COUNT(*) FROM timescaledb_information.hypertables WHERE hypertable_schema = 'public'),
		(SELECT COUNT(*) FROM timescaledb_information.continuous_aggregates WHERE view_schema = 'public'),
		policy_health.jobs, policy_health.failed, policy_health.overdue, policy_health.lag,
		retention_health.lag, connection_health.active, connection_health.maximum
		FROM policy_health, retention_health, connection_health`).Scan(
		&status.Version, &status.TimescaleVersion, &status.SchemaVersion, &size,
		&status.Hypertables, &status.ContinuousAggregates, &status.PolicyJobs,
		&status.FailedJobs, &status.OverdueJobs, &status.PolicyJobLagSeconds,
		&status.RetentionLagSeconds, &status.ActiveConnections, &status.MaxConnections,
	)
	if err != nil {
		return domain.DatabaseStatus{}, fmt.Errorf("read PostgreSQL status: %w", err)
	}
	if size < 0 {
		return domain.DatabaseStatus{}, fmt.Errorf("PostgreSQL reported a negative database size")
	}
	status.SizeBytes = domain.Bytes(size)
	if status.FailedJobs != 0 || status.OverdueJobs != 0 || status.RetentionLagSeconds > 5*60 {
		status.State = "degraded"
	}
	return status, nil
}

// RecordHostCapacity replaces the latest physical observation. Nodes do not
// choose Panel-owned placement limits.
func (tx *PlatformTx) RecordHostCapacity(ctx context.Context, input domain.HostCapacity) (domain.HostCapacity, error) {
	if input.HostID <= 0 || input.InstallationID == "" || len(input.InstallationID) > 256 ||
		input.BootID == "" || len(input.BootID) > 128 || input.PhysicalVCPUs == 0 ||
		input.PhysicalMemoryBytes == 0 || input.SourceRevision == "" || len(input.SourceRevision) > 256 ||
		input.ZFSARC != nil && input.ZFSARC.MaxBytes == 0 {
		return domain.HostCapacity{}, fmt.Errorf("%w: Host capacity observation is invalid", ErrInvalid)
	}
	if input.ObservedAt.IsZero() {
		input.ObservedAt = tx.now
	}
	input.ObservedAt = input.ObservedAt.UTC()
	if input.ObservedAt.After(tx.now.Add(2 * time.Minute)) {
		return domain.HostCapacity{}, fmt.Errorf("%w: Host capacity observation is from the future", ErrInvalid)
	}
	var lifecycle domain.HostLifecycle
	var installationID string
	if err := tx.rw.QueryRowContext(ctx, `SELECT installation_id, lifecycle
		FROM hosts WHERE id = ?`, input.HostID).Scan(&installationID, &lifecycle); err != nil {
		if errorsIsNoRows(err) {
			return domain.HostCapacity{}, ErrNotFound
		}
		return domain.HostCapacity{}, err
	}
	if installationID != input.InstallationID ||
		lifecycle != domain.HostLifecycleEnrolled {
		return domain.HostCapacity{}, fmt.Errorf("%w: Host installation is not enrolled", ErrConflict)
	}
	var zfsARCSize, zfsARCMax databaseBytes
	if input.ZFSARC != nil {
		zfsARCSize = databaseBytes{value: input.ZFSARC.SizeBytes, valid: true}
		zfsARCMax = databaseBytes{value: input.ZFSARC.MaxBytes, valid: true}
	}
	result, err := tx.rw.ExecContext(ctx, `INSERT INTO host_capacities (
		host_id, installation_id, boot_id, physical_vcpus, physical_memory_bytes,
		zfs_arc_size_bytes, zfs_arc_max_bytes, source_revision, observed_at
	) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
	ON CONFLICT(host_id) DO UPDATE SET
		installation_id = excluded.installation_id,
		boot_id = excluded.boot_id,
		physical_vcpus = excluded.physical_vcpus,
		physical_memory_bytes = excluded.physical_memory_bytes,
		zfs_arc_size_bytes = excluded.zfs_arc_size_bytes,
		zfs_arc_max_bytes = excluded.zfs_arc_max_bytes,
		source_revision = excluded.source_revision,
		observed_at = excluded.observed_at
	WHERE excluded.observed_at >= host_capacities.observed_at`,
		input.HostID, input.InstallationID, input.BootID, input.PhysicalVCPUs,
		dbBytes(input.PhysicalMemoryBytes), zfsARCSize, zfsARCMax,
		input.SourceRevision, databaseTime(input.ObservedAt))
	if err != nil {
		return domain.HostCapacity{}, dbError(err)
	}
	if changed, err := result.RowsAffected(); err != nil {
		return domain.HostCapacity{}, err
	} else if changed == 0 {
		return tx.getHostCapacity(ctx, input.HostID)
	}
	return input, nil
}

func (tx *PlatformTx) getHostCapacity(ctx context.Context, hostID domain.HostID) (domain.HostCapacity, error) {
	return getHostCapacity(ctx, tx.rw, hostID)
}

func getHostCapacity(ctx context.Context, queryer sqlQueryer, hostID domain.HostID) (domain.HostCapacity, error) {
	var capacity domain.HostCapacity
	var physicalMemory, zfsARCSize, zfsARCMax databaseBytes
	var observedAt time.Time
	err := queryer.QueryRowContext(ctx, `SELECT host_id, installation_id, boot_id,
		physical_vcpus, physical_memory_bytes, zfs_arc_size_bytes, zfs_arc_max_bytes,
		source_revision, observed_at
		FROM host_capacities WHERE host_id = ?`, hostID).Scan(
		&capacity.HostID, &capacity.InstallationID, &capacity.BootID,
		&capacity.PhysicalVCPUs, &physicalMemory, &zfsARCSize, &zfsARCMax,
		&capacity.SourceRevision, &observedAt)
	if errorsIsNoRows(err) {
		return domain.HostCapacity{}, ErrNotFound
	}
	if err != nil {
		return domain.HostCapacity{}, fmt.Errorf("read Host capacity: %w", err)
	}
	capacity.PhysicalMemoryBytes, err = readDBBytes(physicalMemory)
	if err != nil {
		return domain.HostCapacity{}, err
	}
	if zfsARCSize.valid != zfsARCMax.valid {
		return domain.HostCapacity{}, fmt.Errorf("stored ZFS ARC capacity is invalid")
	}
	if zfsARCSize.valid {
		capacity.ZFSARC = &domain.ZFSARC{SizeBytes: zfsARCSize.value, MaxBytes: zfsARCMax.value}
	}
	capacity.ObservedAt, err = readTime(observedAt)
	return capacity, err
}

// UpdateHostCapacityPolicy replaces the Host-owned scheduling limits.
func (s *Platform) UpdateHostCapacityPolicy(ctx context.Context, hostID domain.HostID,
	expectedRevision uint64, limits domain.HostCapacityLimits,
	actor domain.PrincipalRef, requestID string) (domain.Host, error) {
	var host domain.Host
	err := s.Write(ctx, func(tx *PlatformTx) error {
		if hostID <= 0 || expectedRevision == 0 || limits.Validate() != nil || requestID == "" ||
			actor.ID == "" || actor.Role != domain.RoleAdministrator && actor.Role != domain.RoleOperator {
			return fmt.Errorf("%w: Host capacity policy request is invalid", ErrInvalid)
		}
		before, err := tx.GetHost(ctx, hostID)
		if err != nil {
			return err
		}
		result, err := tx.rw.ExecContext(ctx, `UPDATE hosts SET
			vcpu_limit = ?, memory_limit_bytes = ?, storage_limit_bytes = ?,
			capacity_policy_revision = capacity_policy_revision + 1,
			updated_at = ?
			WHERE id = ? AND capacity_policy_revision = ? AND lifecycle = 'enrolled'`,
			limits.VCPUs,
			dbBytes(limits.MemoryBytes), dbBytes(limits.StorageBytes),
			databaseTime(tx.now), hostID, expectedRevision)
		if err != nil {
			return dbError(err)
		}
		if err := requireChanged(result); err != nil {
			return fmt.Errorf("%w: Host capacity policy changed", ErrConflict)
		}
		host, err = tx.GetHost(ctx, hostID)
		if err != nil {
			return err
		}
		beforeJSON, err := json.Marshal(map[string]any{
			"limits":   before.CapacityLimits,
			"revision": before.CapacityPolicyRevision,
		})
		if err != nil {
			return err
		}
		afterJSON, err := json.Marshal(map[string]any{
			"limits":   host.CapacityLimits,
			"revision": host.CapacityPolicyRevision,
		})
		if err != nil {
			return err
		}
		_, err = tx.AppendAudit(ctx, AuditCreate{
			RequestID: requestID, Actor: actor, Action: "host.capacity_policy.changed",
			Resource:   domain.ResourceRef{Kind: domain.ResourceKindHost, ID: fmt.Sprint(hostID)},
			ProviderID: host.ProviderID, HostID: hostID, Before: beforeJSON, After: afterJSON,
			Result: domain.AuditSucceeded,
		})
		return err
	})
	return host, err
}

func (tx *PlatformTx) reserveHostResources(ctx context.Context, operationID domain.OperationID,
	providerID domain.ProviderID, hostID domain.HostID, serverID domain.ServerID,
	resources domain.ResourceLimits, freshAfter time.Time) (domain.ResourceReservation, error) {
	return tx.reserveHostResourcesExcept(ctx, operationID, providerID, hostID, serverID,
		resources, freshAfter, "")
}

func (tx *PlatformTx) reserveHostResourcesExcept(ctx context.Context, operationID domain.OperationID,
	providerID domain.ProviderID, hostID domain.HostID, serverID domain.ServerID,
	resources domain.ResourceLimits, freshAfter time.Time, exceptServerID domain.ServerID) (domain.ResourceReservation, error) {
	if operationID == "" || providerID == "" || hostID <= 0 || serverID == "" ||
		resources.VCPUs == 0 || resources.MemoryBytes == 0 || resources.StorageBytes == 0 || resources.NICs == 0 ||
		freshAfter.IsZero() || freshAfter.After(tx.now) {
		return domain.ResourceReservation{}, fmt.Errorf("%w: compute reservation is invalid", ErrInvalid)
	}
	var available int
	if err := tx.rw.QueryRowContext(ctx, `SELECT COUNT(*) FROM hosts host
		JOIN providers provider ON provider.id = host.provider_id
		JOIN host_capacities capacity ON capacity.host_id = host.id
			AND capacity.installation_id = host.installation_id
		WHERE host.id = ? AND host.provider_id = ? AND provider.state = 'active'
			AND host.lifecycle = 'enrolled' AND host.maintenance = FALSE
			AND capacity.observed_at >= ?`, hostID, providerID, databaseTime(freshAfter)).Scan(&available); err != nil {
		return domain.ResourceReservation{}, err
	}
	if available != 1 {
		return domain.ResourceReservation{}, fmt.Errorf("%w: Host capacity is unavailable or stale", ErrConflict)
	}
	fits, err := tx.hostFitsResourcesExcept(ctx, hostID, resources, exceptServerID)
	if err != nil {
		return domain.ResourceReservation{}, err
	}
	if !fits {
		return domain.ResourceReservation{}, fmt.Errorf("%w: Host allocatable capacity is exhausted", ErrConflict)
	}
	id, err := newID("reservation")
	if err != nil {
		return domain.ResourceReservation{}, err
	}
	_, err = tx.rw.ExecContext(ctx, `INSERT INTO resource_reservations (
		id, operation_id, provider_id, host_id, server_id, vcpus, nics,
		memory_bytes, storage_bytes, state, created_at, updated_at
	) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, 'reserved', ?, ?)`, id, operationID,
		providerID, hostID, serverID, resources.VCPUs, resources.NICs,
		dbBytes(resources.MemoryBytes), dbBytes(resources.StorageBytes),
		databaseTime(tx.now), databaseTime(tx.now))
	if err != nil {
		return domain.ResourceReservation{}, dbError(err)
	}
	return domain.ResourceReservation{
		ID: id, OperationID: operationID, ProviderID: providerID, HostID: hostID,
		ServerID: serverID, Resources: resources, State: domain.ResourceReservationReserved,
		CreatedAt: tx.now, UpdatedAt: tx.now,
	}, nil
}

func (tx *PlatformTx) hostFitsResourcesExcept(ctx context.Context, hostID domain.HostID,
	wanted domain.ResourceLimits, exceptServerID domain.ServerID) (bool, error) {
	var limits domain.HostCapacityLimits
	var memoryLimit, storageLimit databaseBytes
	if err := tx.rw.QueryRowContext(ctx, `SELECT vcpu_limit, memory_limit_bytes, storage_limit_bytes
		FROM hosts WHERE id = ? AND lifecycle = 'enrolled'`, hostID).Scan(
		&limits.VCPUs, &memoryLimit, &storageLimit); err != nil {
		return false, err
	}
	var err error
	limits.MemoryBytes, err = readDBBytes(memoryLimit)
	if err != nil {
		return false, err
	}
	limits.StorageBytes, err = readDBBytes(storageLimit)
	if err != nil {
		return false, err
	}
	query := `SELECT vcpus, memory_bytes, storage_bytes FROM resource_reservations
		WHERE host_id = ? AND state <> 'released'`
	arguments := []any{hostID}
	if exceptServerID != "" {
		query += ` AND server_id <> ?`
		arguments = append(arguments, exceptServerID)
	}
	rows, err := tx.rw.QueryContext(ctx, query, arguments...)
	if err != nil {
		return false, err
	}
	defer rows.Close()
	var usedVCPUs, usedMemory, usedStorage uint64
	for rows.Next() {
		var vcpus uint64
		var memoryRaw, storageRaw databaseBytes
		if err := rows.Scan(&vcpus, &memoryRaw, &storageRaw); err != nil {
			return false, err
		}
		memory, err := readDBBytes(memoryRaw)
		if err != nil {
			return false, err
		}
		storage, err := readDBBytes(storageRaw)
		if err != nil {
			return false, err
		}
		var carry uint64
		usedVCPUs, carry = bits.Add64(usedVCPUs, vcpus, 0)
		if carry != 0 {
			return false, fmt.Errorf("stored vCPU allocation exceeds uint64")
		}
		usedMemory, carry = bits.Add64(usedMemory, uint64(memory), 0)
		if carry != 0 {
			return false, fmt.Errorf("stored memory allocation exceeds uint64")
		}
		usedStorage, carry = bits.Add64(usedStorage, uint64(storage), 0)
		if carry != 0 {
			return false, fmt.Errorf("stored storage allocation exceeds uint64")
		}
	}
	if err := rows.Err(); err != nil {
		return false, err
	}
	nextVCPUs, cpuCarry := bits.Add64(usedVCPUs, uint64(wanted.VCPUs), 0)
	nextMemory, memoryCarry := bits.Add64(usedMemory, uint64(wanted.MemoryBytes), 0)
	nextStorage, storageCarry := bits.Add64(usedStorage, uint64(wanted.StorageBytes), 0)
	return cpuCarry == 0 && memoryCarry == 0 && storageCarry == 0 &&
		withinCapacityLimit(nextVCPUs, uint64(limits.VCPUs)) &&
		withinCapacityLimit(nextMemory, uint64(limits.MemoryBytes)) &&
		withinCapacityLimit(nextStorage, uint64(limits.StorageBytes)), nil
}

func withinCapacityLimit(total, limit uint64) bool {
	return limit == 0 || total <= limit
}

func (tx *PlatformTx) allocateResourceReservation(ctx context.Context, operationID domain.OperationID,
	serverID domain.ServerID) error {
	result, err := tx.rw.ExecContext(ctx, `UPDATE resource_reservations SET state = 'allocated', updated_at = ?
		WHERE operation_id = ? AND server_id = ? AND state = 'reserved'`,
		databaseTime(tx.now), operationID, serverID)
	if err != nil {
		return dbError(err)
	}
	changed, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if changed != 1 {
		return fmt.Errorf("%w: compute reservation is unavailable", ErrConflict)
	}
	return nil
}
