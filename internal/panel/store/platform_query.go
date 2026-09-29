package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/Ithildur/virtoka/internal/domain"
)

const serverSummaryJoins = `
	JOIN availability_zones availability_zone ON availability_zone.id = server.availability_zone_id
	JOIN server_assignments assignment ON assignment.server_id = server.id
	  AND assignment.effective_from <= @now AND (assignment.effective_until IS NULL OR assignment.effective_until > @now)
	JOIN users owner ON owner.id = assignment.owner_id
	LEFT JOIN server_bindings binding ON binding.server_id = server.id AND binding.unbound_at IS NULL
	LEFT JOIN server_preallocations pending ON pending.server_id = server.id AND server.lifecycle = 'provisioning'
	LEFT JOIN hosts host ON host.id = COALESCE(binding.host_id, pending.host_id)
	LEFT JOIN observed_servers observed ON observed.server_id = server.id`

const serverPrimaryIP = `
	LEFT JOIN LATERAL (
		SELECT address.id, host(address.address) AS address FROM server_nics nic
		JOIN ip_assignments address ON address.nic_id = nic.id AND address.lifecycle = 'active'
		WHERE nic.lifecycle = 'active' AND nic.server_id = server.id
		ORDER BY nic.device_index, address.address LIMIT 1
	) primary_ip ON TRUE`

const serverSummarySelect = `SELECT
	server.id, server.number, server.name, server.kind, server.lifecycle, server.administrative_state, server.suspended, server.destructive_lock,
	server.availability_zone_id, availability_zone.name, server.created_at_source, server.created_at, server.updated_at, server.deleted_at, server.tombstone_reason,
	assignment.owner_id, owner.last_name, COALESCE(entitlement.plan_revision_id, pending.plan_revision_id, readiness.pending_plan_revision_id, ''),
	COALESCE(binding.provider_id, host.provider_id, ''), COALESCE(provider.name, ''), COALESCE(provider.profile, ''),
	COALESCE(binding.host_id, pending.host_id, 0), COALESCE(host.name, ''),
	COALESCE(observed.power_state, 'unknown'), COALESCE(observed.stale, TRUE),
	COALESCE(primary_ip.address, ''),
	pending.server_id IS NOT NULL AND pending.operation_id IS NULL,
	metric.id, metric.cpu_basis_points, metric.memory_used_bytes, metric.disk_used_bytes,
	metric.disk_read_bytes_per_second, metric.disk_write_bytes_per_second,
	metric.disk_read_operations_per_second, metric.disk_write_operations_per_second,
	metric.rx_bits_per_second, metric.tx_bits_per_second, metric.observed_at
	FROM servers server` + serverSummaryJoins + serverPrimaryIP + `
	LEFT JOIN server_entitlements entitlement ON entitlement.server_id = server.id
	  AND entitlement.effective_from <= @now AND (entitlement.effective_until IS NULL OR entitlement.effective_until > @now)
	LEFT JOIN usage_readiness readiness ON readiness.server_id = server.id AND readiness.activated_at IS NULL
	LEFT JOIN providers provider ON provider.id = COALESCE(binding.provider_id, host.provider_id)
	LEFT JOIN LATERAL (
		SELECT sample.* FROM metric_samples sample WHERE sample.server_id = server.id
		ORDER BY sample.observed_at DESC, sample.id DESC LIMIT 1
	) metric ON TRUE`

// GetServerSummary returns a backend-neutral detail projection. Provisioning
// Servers remain visible before entitlement, Binding, or observation exists.
func (s *Platform) GetServerSummary(ctx context.Context, id domain.ServerID) (domain.ServerSummary, error) {
	if id == "" {
		return domain.ServerSummary{}, fmt.Errorf("%w: Server ID is required", ErrInvalid)
	}
	now := databaseTime(time.Now().UTC())
	row := s.db.QueryRowContext(ctx, serverSummarySelect+` WHERE server.id = @id`, sql.Named("now", now), sql.Named("id", id))
	summary, err := scanServerSummary(row)
	if errorsIsNoRows(err) {
		return domain.ServerSummary{}, ErrNotFound
	}
	if err != nil {
		return domain.ServerSummary{}, fmt.Errorf("read Server summary: %w", err)
	}
	return summary, nil
}

// ListServerSummaries returns a stable ID-ordered page. userID limits the page
// to Servers currently owned by or delegated to that User; an empty value is
// the management view. Usage remains attributed to Owner in either case.
func (s *Platform) ListServerSummaries(ctx context.Context, userID domain.UserID, after domain.ServerID, limit int) ([]domain.ServerSummary, error) {
	return s.listServerSummaries(ctx, userID, ServerSummaryFilter{}, after, limit)
}

// ServerSummaryFilter narrows visible Servers by search and commercial placement.
type ServerSummaryFilter struct {
	ListSearch
	OwnerID            domain.UserID
	ProviderID         domain.ProviderID
	HostID             domain.HostID
	AvailabilityZoneID domain.AvailabilityZoneID
}

// ListServerSummariesFiltered returns the same projection with explicit
// management filters. accessUserID keeps product visibility enforcement intact.
func (s *Platform) ListServerSummariesFiltered(ctx context.Context, accessUserID domain.UserID,
	filter ServerSummaryFilter, after domain.ServerID, limit int) ([]domain.ServerSummary, error) {
	return s.listServerSummaries(ctx, accessUserID, filter, after, limit)
}

// ListOwnedServerSummaries returns the management projection for one current
// Owner without loading and filtering unrelated Servers in the browser.
func (s *Platform) ListOwnedServerSummaries(ctx context.Context, ownerID domain.UserID,
	after domain.ServerID, limit int) ([]domain.ServerSummary, error) {
	if ownerID == "" {
		return nil, fmt.Errorf("%w: Owner is required", ErrInvalid)
	}
	return s.listServerSummaries(ctx, "", ServerSummaryFilter{OwnerID: ownerID}, after, limit)
}

const serverPlacements = `SELECT server_id, host_id, provider_id FROM server_bindings WHERE unbound_at IS NULL
	UNION ALL
	SELECT p.server_id, p.host_id, h.provider_id
	FROM server_preallocations p JOIN hosts h ON h.id = p.host_id
	JOIN servers s ON s.id = p.server_id AND s.lifecycle = 'provisioning'
	WHERE NOT EXISTS (
		SELECT 1 FROM server_bindings b WHERE b.server_id = p.server_id AND b.unbound_at IS NULL
	)`

// Search each source before joining the page. Only the first active address
// is visible, even when another address on the same server matches.
const matchingServerIDs = `SELECT id FROM servers
	WHERE lower(name) LIKE @pattern OR lower(id) LIKE @pattern OR number::text LIKE @pattern
	UNION ALL
	SELECT nic.server_id FROM ip_assignments ip
	JOIN server_nics nic ON nic.id = ip.nic_id
	WHERE nic.lifecycle = 'active' AND ip.lifecycle = 'active' AND host(ip.address) LIKE @pattern
	  AND NOT EXISTS (
		SELECT 1 FROM server_nics other
		JOIN ip_assignments earlier ON earlier.nic_id = other.id
		WHERE other.server_id = nic.server_id AND other.lifecycle = 'active' AND earlier.lifecycle = 'active'
		  AND (other.device_index, earlier.address) < (nic.device_index, ip.address)
	  )
	UNION ALL
	SELECT a.server_id FROM users u JOIN server_assignments a ON a.owner_id = u.id
	WHERE lower(u.last_name) LIKE @pattern AND a.effective_from <= @now AND (a.effective_until IS NULL OR a.effective_until > @now)
	UNION ALL
	SELECT p.server_id FROM (` + serverPlacements + `) p
	WHERE p.host_id = ANY(ARRAY(SELECT id FROM hosts WHERE lower(name) LIKE @pattern))
	UNION ALL
	SELECT s.id FROM availability_zones z JOIN servers s ON s.availability_zone_id = z.id
	WHERE lower(z.name) LIKE @pattern AND s.lifecycle <> 'deleted'`

// Missing observations appear as both unknown and stale in the management view.
const matchingServerStates = `
	UNION ALL
	SELECT s.id FROM servers s LEFT JOIN observed_servers o ON o.server_id = s.id
	WHERE COALESCE(o.power_state, 'unknown') LIKE @pattern
	   OR (COALESCE(o.stale, TRUE) AND 'stale' LIKE @pattern)
	   OR jsonb_exists_any(CAST(@matches AS jsonb), ARRAY[
			COALESCE(o.power_state, 'unknown'),
			CASE WHEN COALESCE(o.stale, TRUE) THEN 'stale' ELSE '' END,
			CASE WHEN s.availability_zone_id = 'availability_zone_default' THEN s.availability_zone_id ELSE '' END
	   ])`

func serverSummaryPage(filter ServerSummaryFilter, viewer domain.UserID, indexed bool) string {
	search := !indexed && filter.query() != ""
	// Resolve visibility before pagination. Fetch entitlement, metrics and
	// allocation details only for the selected page.
	adminFields := ""
	candidates := "SELECT server.id FROM servers server"
	// Keep placement in the first join group so a Host filter narrows the search early.
	if filter.HostID != 0 || filter.ProviderID != "" {
		candidates += " JOIN (" + serverPlacements + ") placement ON placement.server_id = server.id"
	}
	switch {
	case viewer != "":
		candidates += " JOIN (" + visibleServersSQL + ") assignment ON assignment.server_id = server.id"
		if search {
			candidates += " LEFT JOIN observed_servers observed ON observed.server_id = server.id"
		}
	case search:
		candidates += serverSummaryJoins
		adminFields = "concat_ws(' ', owner.last_name, host.name, availability_zone.name),"
	default:
		candidates += ` JOIN server_assignments assignment ON assignment.server_id = server.id
		    AND assignment.effective_from <= @now AND (assignment.effective_until IS NULL OR assignment.effective_until > @now)`
	}
	if search {
		// Scoped searches need addresses only for the visible or filtered servers.
		if viewer != "" || filter.OwnerID != "" || filter.HostID != 0 {
			candidates += serverPrimaryIP
		} else {
			candidates += `
			LEFT JOIN (
				SELECT DISTINCT ON (nic.server_id) nic.server_id, host(address.address) AS address
				FROM server_nics nic JOIN ip_assignments address ON address.nic_id = nic.id
				WHERE nic.lifecycle = 'active' AND address.lifecycle = 'active' AND nic.server_id > @after
				ORDER BY nic.server_id, nic.device_index, address.address
			) primary_ip ON primary_ip.server_id = server.id`
		}
	}
	candidates += " WHERE server.id > @after AND server.lifecycle <> 'deleted'"
	if filter.OwnerID != "" {
		candidates += " AND assignment.owner_id = @owner"
	}
	if filter.HostID != 0 {
		candidates += " AND placement.host_id = @host"
	}
	if filter.ProviderID != "" {
		candidates += " AND placement.provider_id = @provider"
	}
	if filter.AvailabilityZoneID != "" {
		candidates += " AND server.availability_zone_id = @zone"
	}
	if indexed {
		matches := matchingServerIDs
		if len(filter.Matches) != 0 || filter.Match("running", "stopped", "paused", "unknown", "stale") {
			matches += matchingServerStates
		}
		candidates += " AND server.id IN (" + matches + ")"
	} else if search {
		candidates += `
		AND (strpos(lower(concat_ws(' ', server.id, server.number, server.name,
		  primary_ip.address, ` + adminFields + `
		  CASE WHEN @access_user <> '' AND COALESCE(observed.stale, TRUE) THEN 'stale' ELSE COALESCE(observed.power_state, 'unknown') END,
		  CASE WHEN COALESCE(observed.stale, TRUE) THEN 'stale' ELSE '' END)), @query) > 0
		  OR ARRAY[
		      CASE WHEN @access_user <> '' AND COALESCE(observed.stale, TRUE) THEN 'stale' ELSE COALESCE(observed.power_state, 'unknown') END,
		      CASE WHEN COALESCE(observed.stale, TRUE) THEN 'stale' ELSE '' END,
		      CASE WHEN @access_user = '' AND server.availability_zone_id = 'availability_zone_default' THEN server.availability_zone_id ELSE '' END
		  ] && ARRAY(SELECT jsonb_array_elements_text(CAST(@matches AS jsonb))))`
		// Materialize matches to avoid scanning the full ID index for rare terms.
		candidates = "WITH matches AS MATERIALIZED (" + candidates + ") SELECT id FROM matches"
	}
	page := candidates + " ORDER BY id LIMIT @limit"
	return "WITH page AS (" + page + ") SELECT details.* FROM page CROSS JOIN LATERAL (" + serverSummarySelect +
		" WHERE server.id = page.id LIMIT 1) details ORDER BY page.id"
}

func (s *Platform) listServerSummaries(ctx context.Context, accessUserID domain.UserID, filter ServerSummaryFilter,
	after domain.ServerID, limit int) ([]domain.ServerSummary, error) {
	if limit < 1 || limit > 200 {
		return nil, fmt.Errorf("%w: server page size must be between 1 and 200", ErrInvalid)
	}
	now := databaseTime(time.Now().UTC())
	var pattern string
	if query := filter.query(); accessUserID == "" && filter.OwnerID == "" && filter.HostID == 0 &&
		query != "" && !strings.Contains(query, " ") {
		pattern = "%" + escapeLike(query) + "%"
	}
	rows, err := s.db.QueryContext(ctx, serverSummaryPage(filter, accessUserID, pattern != ""),
		sql.Named("now", now), sql.Named("after", after), sql.Named("limit", limit),
		sql.Named("owner", filter.OwnerID), sql.Named("provider", filter.ProviderID),
		sql.Named("host", filter.HostID), sql.Named("zone", filter.AvailabilityZoneID),
		sql.Named("access_user", accessUserID), sql.Named("access_at", now), sql.Named("access_action", ""),
		sql.Named("query", filter.query()), sql.Named("pattern", pattern), sql.Named("matches", filter.valuesJSON()))
	if err != nil {
		return nil, fmt.Errorf("list Servers: %w", err)
	}
	result, err := collectRows(rows, limit, scanServerSummary)
	if err != nil {
		return nil, err
	}
	if accessUserID != "" {
		return s.attachServerSummaryAccess(ctx, accessUserID, now, result)
	}
	if err := s.attachServerAllocations(ctx, now, result); err != nil {
		return nil, err
	}
	return result, nil
}

func (s *Platform) attachServerSummaryAccess(ctx context.Context, userID domain.UserID,
	stamp time.Time, summaries []domain.ServerSummary) ([]domain.ServerSummary, error) {
	delegated := make(map[domain.ServerID][]domain.ServerSummaryAccess)
	ids := make([]domain.ServerID, 0, len(summaries))
	for _, summary := range summaries {
		if summary.OwnerID != userID {
			ids = append(ids, summary.Server.ID)
		}
	}
	if len(ids) != 0 {
		rows, err := s.db.QueryContext(ctx, `SELECT d.server_id, g.id, g.name, member.id, d.id, d.actions_json
			`+delegationAccessSQL+` AND d.server_id IN @ids
			ORDER BY d.server_id, d.id`, sql.Named("access_user", userID), sql.Named("access_at", stamp), sql.Named("ids", ids))
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var serverID domain.ServerID
			var source domain.ServerSummaryAccess
			var actionsJSON string
			if err := rows.Scan(&serverID, &source.GroupID, &source.GroupName,
				&source.MembershipID, &source.DelegationID, &actionsJSON); err != nil {
				_ = rows.Close()
				return nil, err
			}
			source.Kind = "delegated"
			if err := json.Unmarshal([]byte(actionsJSON), &source.Actions); err != nil {
				_ = rows.Close()
				return nil, fmt.Errorf("decode Server summary delegation actions: %w", err)
			}
			if _, err := domain.NormalizeDelegatedActions(source.Actions); err != nil {
				_ = rows.Close()
				return nil, fmt.Errorf("stored Server summary delegation is invalid: %w", err)
			}
			delegated[serverID] = append(delegated[serverID], source)
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return nil, err
		}
		if err := rows.Close(); err != nil {
			return nil, err
		}
	}
	visible := make([]domain.ServerSummary, 0, len(summaries))
	for _, summary := range summaries {
		if summary.OwnerID == userID {
			summary.Access = []domain.ServerSummaryAccess{{Kind: "owner"}}
			visible = append(visible, summary)
			continue
		}
		summary.Access = delegated[summary.Server.ID]
		if len(summary.Access) != 0 {
			visible = append(visible, summary)
		}
	}
	return visible, nil
}

func scanServerSummary(row scanner) (domain.ServerSummary, error) {
	var summary domain.ServerSummary
	var createdAt, updatedAt time.Time
	var deletedAt sql.NullTime
	var metricID sql.NullInt64
	var cpu sql.NullInt64
	var memory, disk, diskRead, diskWrite, diskReadOps, diskWriteOps, rx, tx databaseBytes
	var metricAt sql.NullTime
	if err := row.Scan(
		&summary.Server.ID, &summary.Server.Number, &summary.Server.Name, &summary.Server.Kind, &summary.Server.Lifecycle,
		&summary.Server.AdministrativeState, &summary.Server.Suspended, &summary.Server.DestructiveLock,
		&summary.Server.AvailabilityZoneID, &summary.AvailabilityZoneName, &summary.Server.CreatedAtSource,
		&createdAt, &updatedAt, &deletedAt,
		&summary.Server.TombstoneReason, &summary.OwnerID, &summary.OwnerName,
		&summary.PlanRevisionID, &summary.ProviderID, &summary.ProviderName, &summary.ProviderProfile,
		&summary.HostID, &summary.HostName,
		&summary.Power, &summary.Stale, &summary.PrimaryIP, &summary.InstallationPending, &metricID, &cpu, &memory, &disk,
		&diskRead, &diskWrite, &diskReadOps, &diskWriteOps, &rx, &tx, &metricAt,
	); err != nil {
		return domain.ServerSummary{}, err
	}
	if metricID.Valid {
		if !cpu.Valid || cpu.Int64 < 0 || cpu.Int64 > 10_000 {
			return domain.ServerSummary{}, fmt.Errorf("stored Server metric CPU is invalid")
		}
		memoryValue, err := readDBBytes(memory)
		if err != nil {
			return domain.ServerSummary{}, err
		}
		diskValue, err := readDBBytes(disk)
		if err != nil {
			return domain.ServerSummary{}, err
		}
		rates := make([]domain.Bytes, 0, 6)
		for _, raw := range []databaseBytes{diskRead, diskWrite, diskReadOps, diskWriteOps, rx, tx} {
			value, scanErr := readDBBytes(raw)
			if scanErr != nil {
				return domain.ServerSummary{}, scanErr
			}
			rates = append(rates, value)
		}
		metricsAt, err := readTime(metricAt.Time)
		if err != nil {
			return domain.ServerSummary{}, err
		}
		summary.Metrics = &domain.MetricValues{CPUBasisPoints: uint16(cpu.Int64), MemoryUsedBytes: memoryValue,
			DiskUsedBytes: diskValue, DiskReadBytesPerSecond: uint64(rates[0]),
			DiskWriteBytesPerSecond: uint64(rates[1]), DiskReadOperationsPerSecond: uint64(rates[2]),
			DiskWriteOperationsPerSecond: uint64(rates[3]), RXBitsPerSecond: uint64(rates[4]),
			TXBitsPerSecond: uint64(rates[5])}
		summary.MetricsAt = &metricsAt
	}
	var err error
	summary.Server.CreatedAt, err = readTime(createdAt)
	if err != nil {
		return domain.ServerSummary{}, err
	}
	summary.Server.UpdatedAt, err = readTime(updatedAt)
	if err != nil {
		return domain.ServerSummary{}, err
	}
	summary.Server.DeletedAt, err = timePtr(deletedAt)
	return summary, err
}

// OperationFilter bounds public Operation lists by current Server access and
// an optional Server resource. UserID includes current ownership or a valid
// Server delegation; an empty value is the management view.
type OperationFilter struct {
	UserID         domain.UserID
	ServerID       domain.ServerID
	NeedsAttention bool
	StateGroup     string
	Query          string
	Matches        []string
}

// Management reads don't need to enumerate any user's resources.
func operationAccessJoin(userID domain.UserID) string {
	if userID == "" {
		return ""
	}
	return ` JOIN (
		SELECT DISTINCT resource.operation_id
		FROM (` + visibleServersSQL + `) visible
		JOIN operation_resources resource ON resource.resource_kind = 'server'
		    AND resource.resource_id = visible.server_id
	) allowed ON allowed.operation_id = operation.id
	AND NOT EXISTS (SELECT 1 FROM native_config_rollouts r WHERE r.operation_id = operation.id)`
}

// A cycle remains visible only while its owner is current and the current
// plan allows usage reads, including for delegated access.
func usageAccessJoin(userID domain.UserID) string {
	if userID == "" {
		return ""
	}
	return ` JOIN (` + visibleServersSQL + `) visible
	    ON visible.server_id = cycle.server_id AND visible.owner_id = cycle.owner_id
	JOIN server_entitlements current_plan ON current_plan.server_id = cycle.server_id
	    AND current_plan.effective_from <= @access_at
	    AND (current_plan.effective_until IS NULL OR current_plan.effective_until > @access_at)
	JOIN plan_revisions current_revision ON current_revision.id = current_plan.plan_revision_id
	    AND (current_revision.spec_json #>> '{self_service,usage_visible}')::boolean`
}

// Keep the two predicates aligned with the dispatch and active partial indexes.
const activeOperationSQL = `(operation.state = 'queued' OR operation.state IN ('running', 'cancel_requested', 'uncertain'))`

// ListOperations returns full immutable Operation facts newest first.
func (s *Platform) ListOperations(ctx context.Context, filter OperationFilter, after ListCursor, limit int) ([]domain.Operation, error) {
	if limit < 1 || limit > 200 {
		return nil, fmt.Errorf("%w: Operation page size must be between 1 and 200", ErrInvalid)
	}
	if filter.StateGroup != "" && filter.StateGroup != "active" && filter.StateGroup != "completed" || len(filter.Query) > 256 {
		return nil, fmt.Errorf("%w: Operation filter is invalid", ErrInvalid)
	}
	afterAt, afterID, err := listCursorValues(after)
	if err != nil {
		return nil, err
	}
	now := databaseTime(time.Now().UTC())
	search := ListSearch{Query: filter.Query, Matches: filter.Matches}
	joins := operationAccessJoin(filter.UserID)
	if filter.NeedsAttention {
		joins += " JOIN (" + attentionOperationIDs + ") pending ON pending.id = operation.id"
	}
	if filter.ServerID != "" {
		joins += ` JOIN operation_resources target ON target.operation_id = operation.id
		    AND target.resource_kind = 'server' AND target.resource_id = @server_id`
	}
	pattern := search.literalPattern()
	predicate := `
		  AND (@search = '' OR strpos(lower(concat_ws(' ', operation.id, operation.type, operation.state,
		    operation.phase, operation.error_code, CASE WHEN @access_user = '' THEN operation.error_message ELSE '' END)), @search) > 0
		    OR jsonb_exists_any(CAST(@matches AS jsonb), ARRAY[operation.type, operation.state, operation.phase, operation.error_code])
		    OR (jsonb_exists(CAST(@matches AS jsonb), 'pending') AND operation.id IN (` + attentionOperationIDs + `))
		    OR @access_user = '' AND (
		      strpos(lower(operation.actor_kind), @search) > 0
		      OR jsonb_exists(CAST(@matches AS jsonb), operation.actor_kind)
		      OR EXISTS (SELECT 1 FROM operation_resources r
		        WHERE r.operation_id = operation.id AND (
		          strpos(lower(concat_ws(' ', r.resource_id, r.resource_kind)), @search) > 0
		          OR jsonb_exists(CAST(@matches AS jsonb), r.resource_kind)))))`
	// ID fragments are selective. Common type and state names are cheaper
	// to read in time order without collecting every matching ID.
	if filter.UserID == "" && filter.ServerID == "" && strings.ContainsAny(pattern, "0123456789") {
		predicate = ` AND operation.id IN (
			SELECT id FROM operations operation WHERE history_expired_at IS NULL
			  AND (finished_at IS NOT NULL OR ` + activeOperationSQL + `)
			  AND lower(id || ' ' || type || ' ' || state || ' ' || phase || ' ' ||
		      error_code || ' ' || error_message || ' ' || actor_kind) LIKE @pattern
			UNION ALL
			SELECT operation_id FROM operation_resources WHERE lower(resource_id || ' ' || resource_kind) LIKE @pattern
		)`
	}
	rows, err := s.db.QueryContext(ctx, operationWithResources+joins+`
		WHERE operation.history_expired_at IS NULL
		  AND (CAST(@after_at AS timestamptz) IS NULL OR (operation.created_at, operation.id) < (@after_at, @after_id))
		  AND (@state_group = ''
		    OR @state_group = 'active' AND `+activeOperationSQL+`
		    OR @state_group = 'completed' AND operation.state IN ('succeeded', 'failed', 'cancelled'))`+predicate+`
		ORDER BY operation.created_at DESC, operation.id DESC LIMIT @limit`,
		sql.Named("after_at", afterAt), sql.Named("after_id", afterID),
		sql.Named("access_user", filter.UserID), sql.Named("access_at", now), sql.Named("access_action", domain.ActionServerRead),
		sql.Named("server_id", filter.ServerID),
		sql.Named("state_group", filter.StateGroup), sql.Named("search", search.query()), sql.Named("pattern", pattern),
		sql.Named("matches", search.valuesJSON()), sql.Named("limit", limit))
	if err != nil {
		return nil, fmt.Errorf("list Operations: %w", err)
	}
	return collectRows(rows, limit, scanOperationWithResources)
}

// ListPlans returns stable commercial identities without expanding revisions.
func (s *Platform) ListPlans(ctx context.Context, after domain.PlanID, limit int, search ListSearch) ([]domain.Plan, error) {
	if limit < 1 || limit > 200 {
		return nil, fmt.Errorf("%w: Plan page size must be between 1 and 200", ErrInvalid)
	}
	rows, err := s.db.QueryContext(ctx, `SELECT id, name, lifecycle, created_at, updated_at
		FROM plans WHERE id > ? AND (strpos(lower(concat_ws(' ', name, lifecycle)), ?) > 0
		  OR lifecycle IN (SELECT jsonb_array_elements_text(?::jsonb)))
		ORDER BY id LIMIT ?`, after, search.query(), search.valuesJSON(), limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	plans := make([]domain.Plan, 0, limit)
	for rows.Next() {
		plan, err := scanPlan(rows)
		if err != nil {
			return nil, err
		}
		plans = append(plans, plan)
	}
	return plans, rows.Err()
}

// GetPlan returns one stable Plan identity.
func (s *Platform) GetPlan(ctx context.Context, id domain.PlanID) (domain.Plan, error) {
	return getPlan(ctx, s.db, id)
}

func getPlan(ctx context.Context, reader sqlQueryer, id domain.PlanID) (domain.Plan, error) {
	plan, err := scanPlan(reader.QueryRowContext(ctx, `SELECT id, name, lifecycle, created_at, updated_at FROM plans WHERE id = ?`, id))
	if errorsIsNoRows(err) {
		return domain.Plan{}, ErrNotFound
	}
	return plan, err
}

// ListPlanRevisions returns immutable revisions in ascending revision number.
func (s *Platform) ListPlanRevisions(ctx context.Context, planID domain.PlanID,
	after uint64, limit int) ([]domain.PlanRevision, error) {
	if limit < 1 || limit > 200 {
		return nil, fmt.Errorf("%w: Plan revision page size must be between 1 and 200", ErrInvalid)
	}
	rows, err := s.db.QueryContext(ctx, planRevisionSelect+`
		WHERE revision.plan_id = ? AND revision.revision_number > ?
		ORDER BY revision.revision_number LIMIT ?`, planID, after, limit)
	if err != nil {
		return nil, err
	}
	return collectRows(rows, limit, scanPlanRevision)
}

// ListProvisioningProfiles returns stable delivery profile identities.
func (s *Platform) ListProvisioningProfiles(ctx context.Context, after domain.ProvisioningProfileID, limit int, search ListSearch) ([]domain.ProvisioningProfile, error) {
	if limit < 1 || limit > 200 {
		return nil, fmt.Errorf("%w: Provisioning Profile page size must be between 1 and 200", ErrInvalid)
	}
	rows, err := s.db.QueryContext(ctx, `SELECT id, name, lifecycle, created_at, updated_at
		FROM provisioning_profiles WHERE id > ? AND (strpos(lower(concat_ws(' ', id, name, lifecycle)), ?) > 0
		  OR lifecycle IN (SELECT jsonb_array_elements_text(?::jsonb)))
		ORDER BY id LIMIT ?`, after, search.query(), search.valuesJSON(), limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	profiles := make([]domain.ProvisioningProfile, 0, limit)
	for rows.Next() {
		profile, err := scanProfile(rows)
		if err != nil {
			return nil, err
		}
		profiles = append(profiles, profile)
	}
	return profiles, rows.Err()
}

// GetProvisioningProfile returns one stable delivery identity.
func (s *Platform) GetProvisioningProfile(ctx context.Context, id domain.ProvisioningProfileID) (domain.ProvisioningProfile, error) {
	profile, err := scanProfile(s.db.QueryRowContext(ctx, `SELECT id, name, lifecycle, created_at, updated_at
		FROM provisioning_profiles WHERE id = ?`, id))
	if errorsIsNoRows(err) {
		return domain.ProvisioningProfile{}, ErrNotFound
	}
	return profile, err
}

// ListProvisioningProfileRevisions returns immutable revisions in numeric order.
func (s *Platform) ListProvisioningProfileRevisions(ctx context.Context,
	profileID domain.ProvisioningProfileID, after uint64, limit int) ([]domain.ProvisioningProfileRevision, error) {
	if limit < 1 || limit > 200 {
		return nil, fmt.Errorf("%w: Provisioning Profile revision page size must be between 1 and 200", ErrInvalid)
	}
	rows, err := s.db.QueryContext(ctx, profileRevisionSelect+`
		WHERE revision.profile_id = ? AND revision.revision_number > ?
		ORDER BY revision.revision_number LIMIT ?`, profileID, after, limit)
	if err != nil {
		return nil, err
	}
	return collectRows(rows, limit, scanProvisioningProfileRevision)
}

// UsageCycleFilter is the bounded public list projection. UserID applies
// current ownership, delegation, and Plan visibility; an empty value is the
// management view.
type UsageCycleFilter struct {
	ListSearch
	UserID   domain.UserID
	ServerID domain.ServerID
	State    domain.UsageCycleState
}

// ListUsageCycles applies current Server access and explicit filters before
// returning settlement facts newest first.
func (s *Platform) ListUsageCycles(ctx context.Context, filter UsageCycleFilter, after ListCursor, limit int) ([]domain.UsageCycle, error) {
	if limit < 1 || limit > 200 {
		return nil, fmt.Errorf("%w: Usage Cycle page size must be between 1 and 200", ErrInvalid)
	}
	if filter.State != "" && filter.State != domain.UsageCycleStateOpen &&
		filter.State != domain.UsageCycleStateClosing && filter.State != domain.UsageCycleStateReady &&
		filter.State != domain.UsageCycleStateFinalized {
		return nil, fmt.Errorf("%w: Usage Cycle state filter is invalid", ErrInvalid)
	}
	afterAt, afterID, err := listCursorValues(after)
	if err != nil {
		return nil, err
	}
	now := databaseTime(time.Now().UTC())
	pattern := filter.literalPattern("open", "closing", "ready", "finalized", "complete", "incomplete")
	complete, incomplete := filter.Match("complete"), filter.Match("incomplete")
	var search string
	switch {
	case pattern != "":
		search = " AND lower(server.name) LIKE @pattern"
	case complete && incomplete:
		// Every cycle matches, including a literal substring shared by both labels.
	default:
		search = ` AND (strpos(lower(concat_ws(' ', server.name, cycle.state)), @search) > 0
			OR jsonb_exists(CAST(@matches AS jsonb), cycle.state)`
		if complete || incomplete {
			search += " OR (" + usageCycleIncomplete + ") = @incomplete"
		}
		search += ")"
	}
	rows, err := s.db.QueryContext(ctx, usageCycleSelect+usageAccessJoin(filter.UserID)+usageCycleDetails+`
		WHERE (CAST(@after_at AS timestamptz) IS NULL OR (cycle.started_at, cycle.id) < (@after_at, @after_id))
		  AND (@server_id = '' OR cycle.server_id = @server_id)
		  AND (@state = '' OR cycle.state = @state)`+search+`
		ORDER BY cycle.started_at DESC, cycle.id DESC LIMIT @limit`,
		sql.Named("after_at", afterAt), sql.Named("after_id", afterID),
		sql.Named("server_id", filter.ServerID), sql.Named("state", filter.State),
		sql.Named("search", filter.query()), sql.Named("pattern", pattern), sql.Named("matches", filter.valuesJSON()),
		sql.Named("incomplete", incomplete), sql.Named("access_user", filter.UserID), sql.Named("access_at", now),
		sql.Named("access_action", domain.ActionServerUsageRead), sql.Named("limit", limit))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	cycles := make([]domain.UsageCycle, 0, limit)
	for rows.Next() {
		cycle, err := scanUsageCycle(rows)
		if err != nil {
			return nil, err
		}
		cycles = append(cycles, cycle)
	}
	return cycles, rows.Err()
}

// UsageCycleOwnedByCurrentAssignment prevents a new Owner (or their delegate)
// from reading the previous Owner's settlement facts through current access.
func (s *Platform) UsageCycleOwnedByCurrentAssignment(ctx context.Context,
	cycleID string, at time.Time) (bool, error) {
	if cycleID == "" || at.IsZero() {
		return false, fmt.Errorf("%w: Usage Cycle ownership query is invalid", ErrInvalid)
	}
	var visible bool
	err := s.db.QueryRowContext(ctx, `SELECT EXISTS(
		SELECT 1 FROM usage_cycles cycle
		JOIN server_assignments assignment ON assignment.server_id = cycle.server_id
		  AND assignment.owner_id = cycle.owner_id
		  AND assignment.effective_from <= ?
		  AND (assignment.effective_until IS NULL OR assignment.effective_until > ?)
		WHERE cycle.id = ?
	)`, databaseTime(at), databaseTime(at), cycleID).Scan(&visible)
	return visible, err
}

func scanPlan(scanner scanner) (domain.Plan, error) {
	var plan domain.Plan
	var createdAt, updatedAt time.Time
	if err := scanner.Scan(&plan.ID, &plan.Name, &plan.Lifecycle, &createdAt, &updatedAt); err != nil {
		return domain.Plan{}, err
	}
	var err error
	plan.CreatedAt, err = readTime(createdAt)
	if err != nil {
		return domain.Plan{}, err
	}
	plan.UpdatedAt, err = readTime(updatedAt)
	return plan, err
}

func scanProfile(scanner scanner) (domain.ProvisioningProfile, error) {
	var profile domain.ProvisioningProfile
	var createdAt, updatedAt time.Time
	if err := scanner.Scan(&profile.ID, &profile.Name, &profile.Lifecycle, &createdAt, &updatedAt); err != nil {
		return domain.ProvisioningProfile{}, err
	}
	var err error
	profile.CreatedAt, err = readTime(createdAt)
	if err != nil {
		return domain.ProvisioningProfile{}, err
	}
	profile.UpdatedAt, err = readTime(updatedAt)
	return profile, err
}
