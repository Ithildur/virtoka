package store

import (
	"context"
	"fmt"
	"time"

	"github.com/Ithildur/virtoka/internal/domain"
)

// CreateAvailabilityZone creates one flat placement and network boundary.
func (tx *PlatformTx) CreateAvailabilityZone(ctx context.Context, name string) (domain.AvailabilityZone, error) {
	if err := validateDisplayName(name, "Availability zone name"); err != nil {
		return domain.AvailabilityZone{}, err
	}
	id, err := newID("availability_zone")
	if err != nil {
		return domain.AvailabilityZone{}, err
	}
	now := databaseTime(tx.now)
	if _, err := tx.rw.ExecContext(ctx, `INSERT INTO availability_zones (
		id, name, default_zone, created_at, updated_at
	) VALUES (?, ?, FALSE, ?, ?)`, id, name, now, now); err != nil {
		return domain.AvailabilityZone{}, dbError(err)
	}
	return tx.GetAvailabilityZone(ctx, domain.AvailabilityZoneID(id))
}

// GetAvailabilityZone returns one zone with current resource counts.
func (s *Platform) GetAvailabilityZone(ctx context.Context, id domain.AvailabilityZoneID) (domain.AvailabilityZone, error) {
	return getAvailabilityZone(ctx, s.db, id)
}

// GetAvailabilityZone returns one zone inside a write transaction.
func (tx *PlatformTx) GetAvailabilityZone(ctx context.Context, id domain.AvailabilityZoneID) (domain.AvailabilityZone, error) {
	return getAvailabilityZone(ctx, tx.rw, id)
}

func getAvailabilityZone(ctx context.Context, queryer sqlQueryer, id domain.AvailabilityZoneID) (domain.AvailabilityZone, error) {
	if id == "" {
		return domain.AvailabilityZone{}, fmt.Errorf("%w: Availability zone ID is required", ErrInvalid)
	}
	zone, err := scanAvailabilityZone(queryer.QueryRowContext(ctx, availabilityZoneSelect+` WHERE availability_zone.id = ?`, id))
	if errorsIsNoRows(err) {
		return domain.AvailabilityZone{}, ErrNotFound
	}
	if err != nil {
		return domain.AvailabilityZone{}, fmt.Errorf("read Availability zone: %w", err)
	}
	return zone, nil
}

// ListAvailabilityZones returns a stable default-first, then ID-ordered page.
func (s *Platform) ListAvailabilityZones(ctx context.Context, after domain.AvailabilityZoneID, limit int, search ListSearch) ([]domain.AvailabilityZone, error) {
	if limit < 1 || limit > 200 {
		return nil, fmt.Errorf("%w: Availability zone page size must be between 1 and 200", ErrInvalid)
	}
	query := availabilityZoneSelect + ` WHERE (? = '' OR strpos(lower(concat_ws(' ', availability_zone.id, availability_zone.number, availability_zone.name)), ?) > 0
		OR (availability_zone.default_zone AND 'availability_zone_default' IN (SELECT jsonb_array_elements_text(CAST(? AS jsonb)))))`
	args := []any{search.query(), search.query(), search.valuesJSON()}
	if after == domain.DefaultAvailabilityZoneID {
		query += ` AND availability_zone.default_zone = FALSE`
	} else if after != "" {
		query += ` AND availability_zone.default_zone = FALSE AND availability_zone.id > ?`
		args = append(args, after)
	}
	query += ` ORDER BY availability_zone.default_zone DESC, availability_zone.id LIMIT ?`
	args = append(args, limit)
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("list Availability zones: %w", err)
	}
	defer rows.Close()
	zones := make([]domain.AvailabilityZone, 0, limit)
	for rows.Next() {
		zone, err := scanAvailabilityZone(rows)
		if err != nil {
			return nil, fmt.Errorf("scan Availability zone: %w", err)
		}
		zones = append(zones, zone)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list Availability zones: %w", err)
	}
	return zones, nil
}

// RenameAvailabilityZone changes only the display name of a non-default zone.
func (tx *PlatformTx) RenameAvailabilityZone(ctx context.Context, id domain.AvailabilityZoneID, name string) (domain.AvailabilityZone, error) {
	if err := validateDisplayName(name, "Availability zone name"); err != nil {
		return domain.AvailabilityZone{}, err
	}
	result, err := tx.rw.ExecContext(ctx, `UPDATE availability_zones SET name = ?, updated_at = ?
		WHERE id = ? AND default_zone = FALSE`, name, databaseTime(tx.now), id)
	if err != nil {
		return domain.AvailabilityZone{}, dbError(err)
	}
	if err := requireChanged(result); err != nil {
		return domain.AvailabilityZone{}, fmt.Errorf("%w: default Availability zone cannot be renamed", ErrConflict)
	}
	return tx.GetAvailabilityZone(ctx, id)
}

// SetAvailabilityZone moves a Host and the Servers currently placed or awaiting a
// Binding on it as one transaction, keeping zone ownership aligned with placement.
func (tx *PlatformTx) SetAvailabilityZone(ctx context.Context, hostID domain.HostID, zoneID domain.AvailabilityZoneID) (domain.Host, error) {
	current, err := tx.GetHost(ctx, hostID)
	if err != nil {
		return domain.Host{}, err
	}
	if current.Lifecycle == domain.HostLifecycleRemoved {
		return domain.Host{}, fmt.Errorf("%w: removed Host cannot change availability zone", ErrConflict)
	}
	if _, err := tx.GetAvailabilityZone(ctx, zoneID); err != nil {
		return domain.Host{}, err
	}
	if current.AvailabilityZoneID == zoneID {
		return current, nil
	}
	var conflicts bool
	if err := tx.rw.QueryRowContext(ctx, `WITH host_servers AS (
		SELECT server.id FROM servers server WHERE server.lifecycle <> 'deleted' AND (
			EXISTS(SELECT 1 FROM server_bindings binding WHERE binding.server_id = server.id
				AND binding.host_id = ? AND binding.unbound_at IS NULL)
			OR EXISTS(SELECT 1 FROM binding_intents intent WHERE intent.server_id = server.id
				AND intent.host_id = ? AND intent.state IN ('reserved', 'uncertain'))))
		SELECT EXISTS(SELECT 1 FROM host_servers server
			JOIN server_nics nic ON nic.server_id = server.id
			JOIN (
				SELECT nic_id, prefix_id FROM ip_assignments WHERE lifecycle <> 'released'
				UNION SELECT nic_id, prefix_id FROM prefix_delegations WHERE lifecycle <> 'released'
				UNION SELECT nic_id, prefix_id FROM ipv4_block_allocations WHERE lifecycle <> 'released'
			) allocation ON allocation.nic_id = nic.id
			JOIN network_prefixes prefix ON prefix.id = allocation.prefix_id
			WHERE prefix.availability_zone_id <> ?)
		OR EXISTS(SELECT 1 FROM native_hardware_changes change
			JOIN host_servers server ON server.id = change.server_id
			JOIN network_prefixes prefix ON prefix.id IN (
				change.target_json #>> '{nic,ipv4_prefix_id}', change.target_json #>> '{nic,ipv6_prefix_id}',
				change.target_json #>> '{nic,ipv6_delegation_prefix_id}')
			WHERE change.superseded_at IS NULL AND change.applied_at IS NULL
				AND prefix.availability_zone_id <> ?)
		OR EXISTS(SELECT 1 FROM binding_intents WHERE host_id = ? AND state IN ('reserved', 'uncertain'))
		OR EXISTS(SELECT 1 FROM server_preallocations WHERE host_id = ? AND operation_id IS NULL)`,
		hostID, hostID, zoneID, zoneID, hostID, hostID).Scan(&conflicts); err != nil {
		return domain.Host{}, err
	}
	if conflicts {
		return domain.Host{}, fmt.Errorf("%w: Host has IP resources outside the target availability zone or pending placements", ErrConflict)
	}
	now := databaseTime(tx.now)
	if _, err := tx.rw.ExecContext(ctx, `UPDATE hosts SET availability_zone_id = ?, updated_at = ? WHERE id = ?`,
		zoneID, now, hostID); err != nil {
		return domain.Host{}, dbError(err)
	}
	if _, err := tx.rw.ExecContext(ctx, `UPDATE servers SET availability_zone_id = ?, updated_at = ?
		WHERE lifecycle <> 'deleted' AND (
			EXISTS (SELECT 1 FROM server_bindings binding
				WHERE binding.server_id = servers.id AND binding.host_id = ? AND binding.unbound_at IS NULL)
			OR (NOT EXISTS (SELECT 1 FROM server_bindings binding
				WHERE binding.server_id = servers.id AND binding.unbound_at IS NULL)
				AND EXISTS (SELECT 1 FROM binding_intents intent
					WHERE intent.server_id = servers.id AND intent.host_id = ?
					  AND intent.state IN ('reserved', 'uncertain')))
		)`, zoneID, now, hostID, hostID); err != nil {
		return domain.Host{}, dbError(err)
	}
	return tx.GetHost(ctx, hostID)
}

// SetHostEnabled changes whether an enrolled Host accepts new placements.
func (tx *PlatformTx) SetHostEnabled(ctx context.Context, hostID domain.HostID, enabled bool) (domain.Host, error) {
	current, err := tx.GetHost(ctx, hostID)
	if err != nil {
		return domain.Host{}, err
	}
	if current.Lifecycle != domain.HostLifecycleEnrolled {
		return domain.Host{}, fmt.Errorf("%w: Host is not enrolled", ErrConflict)
	}
	if current.Enabled == enabled {
		return current, nil
	}
	if _, err := tx.rw.ExecContext(ctx, `UPDATE hosts SET enabled = ?, updated_at = ? WHERE id = ?`,
		enabled, databaseTime(tx.now), hostID); err != nil {
		return domain.Host{}, dbError(err)
	}
	return tx.GetHost(ctx, hostID)
}

const availabilityZoneSelect = `SELECT availability_zone.id, availability_zone.number, availability_zone.name, availability_zone.default_zone,
	(SELECT COUNT(*) FROM hosts host WHERE host.availability_zone_id = availability_zone.id AND host.lifecycle <> 'removed'),
	(SELECT COUNT(*) FROM servers server WHERE server.availability_zone_id = availability_zone.id AND server.lifecycle <> 'deleted'),
	ip_groups.ipv4_count, ip_groups.ipv6_count,
	availability_zone.created_at, availability_zone.updated_at
	FROM availability_zones availability_zone
	CROSS JOIN LATERAL (
		SELECT COUNT(DISTINCT prefix.id) FILTER (WHERE prefix.family = 4) AS ipv4_count,
			COUNT(DISTINCT prefix.id) FILTER (WHERE prefix.family = 6) AS ipv6_count
		FROM network_prefix_options prefix
		JOIN networks network ON network.id = prefix.network_id AND network.lifecycle = 'active'
		WHERE prefix.availability_zone_id = availability_zone.id AND prefix.deleted_at IS NULL
	) ip_groups`

func scanAvailabilityZone(scanner scanner) (domain.AvailabilityZone, error) {
	var zone domain.AvailabilityZone
	var createdAt, updatedAt time.Time
	if err := scanner.Scan(&zone.ID, &zone.Number, &zone.Name, &zone.Default, &zone.HostCount,
		&zone.ServerCount, &zone.IPv4GroupCount, &zone.IPv6GroupCount, &createdAt, &updatedAt); err != nil {
		return domain.AvailabilityZone{}, err
	}
	var err error
	zone.CreatedAt, err = readTime(createdAt)
	if err != nil {
		return domain.AvailabilityZone{}, err
	}
	zone.UpdatedAt, err = readTime(updatedAt)
	return zone, err
}
