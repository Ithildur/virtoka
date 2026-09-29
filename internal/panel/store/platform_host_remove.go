package store

import (
	"context"
	"fmt"
	"strconv"

	"github.com/Ithildur/virtoka/internal/domain"
)

// HostRemovalBlocker is one bounded preview category. ResourceIDs contains at
// most the first 20 stable identifiers; Count remains authoritative.
type HostRemovalBlocker struct {
	Kind        string                 `json:"kind"`
	Count       uint64                 `json:"count"`
	ResourceIDs []string               `json:"resource_ids"`
	Operations  []HostRemovalOperation `json:"operations,omitempty"`
}

// HostRemovalOperation identifies one Node operation preventing removal.
type HostRemovalOperation struct {
	ID    domain.OperationID    `json:"id"`
	Type  domain.OperationType  `json:"type"`
	State domain.OperationState `json:"state"`
}

// PendingHostRemoval returns the removal that currently holds the Host lock.
func (s *Platform) PendingHostRemoval(ctx context.Context, hostID domain.HostID) (domain.Operation, error) {
	var id domain.OperationID
	err := s.db.QueryRowContext(ctx, `SELECT operation.id FROM operations operation
		JOIN operation_locks lock ON lock.operation_id = operation.id
		WHERE lock.resource_kind = 'host' AND lock.resource_id = ?
		AND operation.type = 'host.remove'`, strconv.FormatInt(int64(hostID), 10)).Scan(&id)
	if errorsIsNoRows(err) {
		return domain.Operation{}, ErrNotFound
	}
	if err != nil {
		return domain.Operation{}, dbError(err)
	}
	return s.GetOperation(ctx, id)
}

// ListPendingHostRemovals returns bounded local-control work excluded from the Provider dispatcher.
func (s *Platform) ListPendingHostRemovals(ctx context.Context, limit int) ([]domain.OperationID, error) {
	if limit < 1 || limit > 500 {
		return nil, fmt.Errorf("%w: Host removal page size must be between 1 and 500", ErrInvalid)
	}
	return s.pendingHostOperations(ctx, domain.OperationTypeHostRemove, limit)
}

// HostRemovalBlockers reports instance occupancy before Node removal.
func (s *Platform) HostRemovalBlockers(ctx context.Context, hostID domain.HostID,
	removalOperation domain.OperationID) ([]string, error) {
	details, err := s.HostRemovalBlockerDetails(ctx, hostID, removalOperation)
	if err != nil {
		return nil, err
	}
	blockers := make([]string, 0, len(details))
	for _, blocker := range details {
		blockers = append(blockers, blocker.Kind)
	}
	return blockers, nil
}

// HostRemovalBlockerDetails lists instances still occupying the Host, including
// provisioning targets and migration sources awaiting cleanup.
func (s *Platform) HostRemovalBlockerDetails(ctx context.Context, hostID domain.HostID,
	_ domain.OperationID) ([]HostRemovalBlocker, error) {
	if hostID <= 0 {
		return nil, fmt.Errorf("%w: Host ID is invalid", ErrInvalid)
	}
	rows, err := s.db.QueryContext(ctx, `SELECT usage.server_id, COUNT(*) OVER ()
		FROM host_server_usage usage LEFT JOIN server_preallocations pending
			ON pending.server_id = usage.server_id AND pending.operation_id IS NULL
		WHERE usage.host_id = ? AND pending.server_id IS NULL ORDER BY usage.server_id LIMIT 20`, hostID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	blocker := HostRemovalBlocker{Kind: "server_bindings"}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id, &blocker.Count); err != nil {
			return nil, err
		}
		blocker.ResourceIDs = append(blocker.ResourceIDs, id)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	blockers := []HostRemovalBlocker{}
	if blocker.Count > 0 {
		blockers = append(blockers, blocker)
	}
	rows, err = s.db.QueryContext(ctx, `SELECT server_id, COUNT(*) OVER () FROM server_preallocations WHERE host_id = ? AND operation_id IS NULL ORDER BY server_id LIMIT 20`, hostID)
	if err != nil {
		return nil, err
	}
	pending := HostRemovalBlocker{Kind: "pending_installations"}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id, &pending.Count); err != nil {
			rows.Close()
			return nil, err
		}
		pending.ResourceIDs = append(pending.ResourceIDs, id)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	if pending.Count > 0 {
		blockers = append(blockers, pending)
	}
	tasks, err := hostRemovalDispatchBlockers(ctx, s.db, hostID)
	if err != nil {
		return nil, err
	}
	if tasks.Count > 0 {
		blockers = append(blockers, tasks)
	}
	return blockers, nil
}

func hostRemovalDispatchBlockers(ctx context.Context, queryer sqlReadWriter, hostID domain.HostID) (HostRemovalBlocker, error) {
	blocker := HostRemovalBlocker{Kind: "operations"}
	rows, err := queryer.QueryContext(ctx, `SELECT operation.id, operation.type, operation.state, COUNT(*) OVER ()
		FROM operation_dispatches dispatch JOIN operations operation ON operation.id = dispatch.operation_id
		WHERE dispatch.host_id = ? AND dispatch.state IN ('sending', 'acknowledged', 'uncertain')
		AND operation.state IN ('running', 'cancel_requested', 'uncertain') AND operation.type <> 'host.remove'
		ORDER BY operation.created_at, operation.id LIMIT 20`, hostID)
	if err != nil {
		return blocker, err
	}
	defer rows.Close()
	for rows.Next() {
		var operation HostRemovalOperation
		if err := rows.Scan(&operation.ID, &operation.Type, &operation.State, &blocker.Count); err != nil {
			return blocker, err
		}
		blocker.ResourceIDs = append(blocker.ResourceIDs, string(operation.ID))
		blocker.Operations = append(blocker.Operations, operation)
	}
	return blocker, rows.Err()
}

// PrepareHostRemoval freezes placement atomically with the instance check.
func (tx *PlatformTx) PrepareHostRemoval(ctx context.Context, hostID domain.HostID) error {
	var locked int64
	if err := tx.rw.QueryRowContext(ctx, `SELECT id FROM hosts WHERE id = ? FOR UPDATE`, hostID).Scan(&locked); err != nil {
		return dbError(err)
	}
	tasks, err := hostRemovalDispatchBlockers(ctx, tx.rw, hostID)
	if err != nil {
		return err
	}
	if tasks.Count > 0 {
		return fmt.Errorf("%w: Host has in-flight Node operations", ErrConflict)
	}
	var occupied bool
	if err := tx.rw.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM server_preallocations WHERE host_id = ? AND operation_id IS NULL)`, hostID).Scan(&occupied); err != nil {
		return err
	}
	if occupied {
		return fmt.Errorf("%w: Host has pending installations", ErrConflict)
	}
	if err := tx.rw.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM host_server_usage WHERE host_id = ?)`, hostID).Scan(&occupied); err != nil {
		return err
	}
	if occupied {
		return fmt.Errorf("%w: Host still has instances", ErrConflict)
	}
	_, err = tx.rw.ExecContext(ctx, `UPDATE hosts SET maintenance = TRUE, updated_at = ?
		WHERE id = ? AND lifecycle = 'enrolled' AND maintenance = FALSE`, databaseTime(tx.now), hostID)
	if err != nil {
		return dbError(err)
	}
	rows, err := tx.rw.QueryContext(ctx, `SELECT operation.id, operation.state, operation.provider_task_ref
		FROM operations operation JOIN operation_resources resource ON resource.operation_id = operation.id
		WHERE resource.resource_kind = 'host' AND resource.resource_id = ?
		AND operation.type <> 'host.remove' AND operation.state NOT IN ('succeeded', 'failed', 'cancelled')`, strconv.FormatInt(int64(hostID), 10))
	if err != nil {
		return err
	}
	var operations []domain.Operation
	for rows.Next() {
		var operation domain.Operation
		if err := rows.Scan(&operation.ID, &operation.State, &operation.ProviderTaskRef); err != nil {
			_ = rows.Close()
			return err
		}
		operations = append(operations, operation)
	}
	err = rows.Err()
	_ = rows.Close()
	if err != nil {
		return err
	}
	for _, operation := range operations {
		if _, err := tx.rw.ExecContext(ctx, `UPDATE data_transfers SET state = 'failed', finished_at = ?
			WHERE operation_id = ? AND state NOT IN ('succeeded', 'failed', 'expired')`,
			databaseTime(tx.now), operation.ID); err != nil {
			return dbError(err)
		}
		if _, err := tx.FinishOperation(ctx, operation.ID, operation.State, OperationFinish{
			State: domain.OperationStateFailed, Phase: "host_removal_requested", ErrorCode: "host_removal_requested",
			ProviderTaskRef: operation.ProviderTaskRef, Reviewed: true,
		}); err != nil {
			return err
		}
	}
	return nil
}

// releaseHostAddresses releases only NICs whose instance has no placement on any Host.
// A migrated instance keeps its addresses through its destination binding.
func (tx *PlatformTx) releaseHostAddresses(ctx context.Context, hostID domain.HostID) error {
	_, err := tx.rw.ExecContext(ctx, `WITH nics AS MATERIALIZED (
		SELECT nic.id FROM server_nics nic JOIN networks network ON network.id = nic.network_id
		WHERE (network.provider_id = (SELECT provider_id FROM hosts WHERE id = ?)
			OR EXISTS (SELECT 1 FROM nic_placements placement WHERE placement.nic_id = nic.id AND placement.host_id = ?))
		AND NOT EXISTS (SELECT 1 FROM host_server_usage usage WHERE usage.server_id = nic.server_id)
	), addresses AS (
		UPDATE ip_assignments SET lifecycle = 'released', released_at = ?
		WHERE nic_id IN (SELECT id FROM nics) AND lifecycle <> 'released'
	), units AS (
		UPDATE ipv4_block_allocation_units SET released_at = ? WHERE released_at IS NULL
		AND allocation_id IN (SELECT id FROM ipv4_block_allocations WHERE nic_id IN (SELECT id FROM nics))
	), blocks AS (
		UPDATE ipv4_block_allocations SET lifecycle = 'released', released_at = ?
		WHERE nic_id IN (SELECT id FROM nics) AND lifecycle <> 'released'
	), delegations AS (
		UPDATE prefix_delegations SET lifecycle = 'released', released_at = ?
		WHERE nic_id IN (SELECT id FROM nics) AND lifecycle <> 'released'
	), placements AS (
		UPDATE nic_placements SET state = 'released', released_at = ?
		WHERE nic_id IN (SELECT id FROM nics) AND state <> 'released'
	)
	UPDATE server_nics SET lifecycle = 'released', released_at = ?
	WHERE id IN (SELECT id FROM nics) AND lifecycle <> 'released'`, hostID, hostID,
		databaseTime(tx.now), databaseTime(tx.now), databaseTime(tx.now), databaseTime(tx.now), databaseTime(tx.now), databaseTime(tx.now))
	return dbError(err)
}

func (tx *PlatformTx) closeHostMeterSources(ctx context.Context, hostID domain.HostID) error {
	rows, err := tx.rw.QueryContext(ctx, `SELECT id, installation_id FROM meter_sources WHERE host_id = ? AND ended_at IS NULL`, hostID)
	if err != nil {
		return err
	}
	var sources []domain.MeterSource
	for rows.Next() {
		var source domain.MeterSource
		if err := rows.Scan(&source.ID, &source.InstallationID); err != nil {
			_ = rows.Close()
			return err
		}
		sources = append(sources, source)
	}
	err = rows.Err()
	_ = rows.Close()
	if err != nil {
		return err
	}
	for _, source := range sources {
		if err := tx.abandonMeterSource(ctx, hostID, source.InstallationID, source.ID, tx.now, domain.CounterBoundaryInterface, "host_removed"); err != nil {
			return err
		}
	}
	return nil
}
