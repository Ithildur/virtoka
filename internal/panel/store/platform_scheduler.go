package store

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/Ithildur/virtoka/internal/domain"
)

// DispatchWork is the bounded scheduling identity derived from immutable
// Operation resources. Payloads remain in their owning durable records.
type DispatchWork struct {
	OperationID     domain.OperationID
	Type            domain.OperationType
	ProviderIDs     []domain.ProviderID
	HostIDs         []domain.HostID
	CreatedAt       time.Time
	TenantNICPolicy bool
}

// DispatchInvariant is a durable Operation whose scheduler identity cannot be
// reconstructed. It must be quarantined instead of retried or ignored.
type DispatchInvariant struct {
	OperationID domain.OperationID
	Type        domain.OperationType
	State       domain.OperationState
	Reason      string
}

// DispatchCursor orders immutable creation facts across queue scans.
type DispatchCursor struct {
	CreatedAt   time.Time
	OperationID domain.OperationID
}

// DispatchPage contains one bounded page, including malformed work. Next is
// zero only when the scan reaches the end and may wrap to the oldest work.
type DispatchPage struct {
	Work       []DispatchWork
	Invariants []DispatchInvariant
	Next       DispatchCursor
}

// ListDispatchWork returns durable queued work, active Node work that needs
// reconciliation, and malformed identities that require quarantine. It never
// claims or starts an Operation.
func (s *Platform) ListDispatchWork(ctx context.Context, types []domain.OperationType, after DispatchCursor, limit int) (DispatchPage, error) {
	if limit < 1 || limit > 4096 || len(types) == 0 ||
		after.CreatedAt.IsZero() != (after.OperationID == "") {
		return DispatchPage{}, fmt.Errorf("%w: dispatch scan types, cursor, or limit is invalid", ErrInvalid)
	}
	args := make([]any, 0, len(types)+4)
	for _, operationType := range types {
		args = append(args, operationType)
	}
	args = append(args, time.Now().UTC().Add(-domain.TerminationGracePeriod))
	position := ""
	if after.OperationID != "" {
		position = " AND (operation.created_at, operation.id) > (?, ?)"
		args = append(args, databaseTime(after.CreatedAt), after.OperationID)
	}
	args = append(args, limit)
	rows, err := s.db.QueryContext(ctx, `WITH candidates AS (
		SELECT operation.id, operation.type, operation.state, operation.created_at,
		  operation.type = 'host.nic_policy.apply' AND
		    COALESCE(operation.input_json->>'tenant_nic_id', '') <> '' AS tenant_nic_policy
		FROM operations operation
		WHERE operation.type IN (`+strings.TrimSuffix(strings.Repeat("?,", len(types)), ",")+`)
		  AND NOT EXISTS (SELECT 1 FROM node_schedule_occurrences local WHERE local.operation_id = operation.id)
		  AND (operation.state = 'queued'
		      AND (operation.phase <> 'termination_grace' OR operation.created_at <= ?)
		      AND NOT EXISTS (
		          SELECT 1 FROM (`+unsealedImageImportsSQL+`) uploading
		          WHERE operation.type = 'image.import' AND operation.input_json #>> '{source_manifest,digest}' = ''
		            AND uploading.revision_id = operation.input_json->>'revision_id'
		            AND NOT EXISTS (SELECT 1 FROM operation_dispatches own WHERE own.operation_id = operation.id))
		   OR operation.state IN ('running', 'cancel_requested') AND (
		      operation.type IN ('server.migrate', 'server.migrate.finish', 'server.migrate.resolve')
		      OR EXISTS (SELECT 1 FROM operation_dispatches dispatch
		          WHERE dispatch.operation_id = operation.id AND dispatch.state <> 'absent'))
		   OR operation.state = 'uncertain'
		      AND EXISTS (SELECT 1 FROM operation_dispatches dispatch
		          WHERE dispatch.operation_id = operation.id AND dispatch.state <> 'absent'))
		  AND NOT (operation.state = 'uncertain' AND operation.phase = 'dispatch_invariant_violation')`+
		position+` ORDER BY operation.created_at, operation.id LIMIT ?
		) SELECT operation.id, operation.type, operation.state,
		COALESCE((SELECT json_agg(resource_id ORDER BY resource_id) FROM operation_resources
			WHERE operation_id = operation.id AND resource_kind = 'provider'), '[]'::json),
		COALESCE((SELECT json_agg(resource_id ORDER BY resource_id) FROM operation_resources
			WHERE operation_id = operation.id AND resource_kind = 'host'), '[]'::json), operation.created_at, operation.tenant_nic_policy
		FROM candidates operation
		ORDER BY operation.created_at, operation.id`, args...)
	if err != nil {
		return DispatchPage{}, err
	}
	defer rows.Close()
	page := DispatchPage{Work: make([]DispatchWork, 0, limit)}
	operations := 0
	for rows.Next() {
		var item DispatchWork
		var state domain.OperationState
		var providersJSON, hostsJSON []byte
		var hosts []string
		var createdAt time.Time
		if err := rows.Scan(&item.OperationID, &item.Type, &state, &providersJSON, &hostsJSON, &createdAt, &item.TenantNICPolicy); err != nil {
			return DispatchPage{}, err
		}
		if err := json.Unmarshal(providersJSON, &item.ProviderIDs); err != nil {
			return DispatchPage{}, err
		}
		if err := json.Unmarshal(hostsJSON, &hosts); err != nil {
			return DispatchPage{}, err
		}
		item.CreatedAt, err = readTime(createdAt)
		if err != nil {
			return DispatchPage{}, err
		}
		operations++
		page.Next = DispatchCursor{CreatedAt: item.CreatedAt, OperationID: item.OperationID}
		reason := ""
		if len(item.ProviderIDs) == 0 {
			reason = "provider_resource_missing"
		}
		for _, providerID := range item.ProviderIDs {
			if providerID == "" {
				reason = "provider_resource_missing"
			}
		}
		if reason == "" && len(hosts) == 0 {
			reason = "host_resource_invalid"
		}
		for _, host := range hosts {
			parsed, err := strconv.ParseInt(host, 10, 64)
			if err != nil || parsed <= 0 {
				if reason == "" {
					reason = "host_resource_invalid"
				}
				break
			}
			item.HostIDs = append(item.HostIDs, domain.HostID(parsed))
		}
		if reason != "" {
			page.Invariants = append(page.Invariants, DispatchInvariant{
				OperationID: item.OperationID, Type: item.Type, State: state, Reason: reason,
			})
			continue
		}
		page.Work = append(page.Work, item)
	}
	if operations < limit {
		page.Next = DispatchCursor{}
	}
	return page, rows.Err()
}

// QuarantineDispatchInvariant keeps locks and delivery facts intact while
// removing malformed work from every automatic dispatch/reconciliation path.
func (s *Platform) QuarantineDispatchInvariant(ctx context.Context, invariant DispatchInvariant) error {
	if invariant.OperationID == "" || invariant.Type == "" ||
		(invariant.Reason != "provider_resource_missing" && invariant.Reason != "host_resource_invalid") {
		return fmt.Errorf("%w: dispatch invariant is invalid", ErrInvalid)
	}
	return s.Write(ctx, func(tx *PlatformTx) error {
		operation, err := tx.GetOperation(ctx, invariant.OperationID)
		if err != nil {
			return err
		}
		if operation.State == domain.OperationStateUncertain && operation.Phase == "dispatch_invariant_violation" {
			return nil
		}
		if operation.Type != invariant.Type || operation.State != invariant.State ||
			(operation.State != domain.OperationStateQueued && operation.State != domain.OperationStateRunning &&
				operation.State != domain.OperationStateCancelRequested && operation.State != domain.OperationStateUncertain) {
			return fmt.Errorf("%w: dispatch invariant no longer matches the Operation", ErrConflict)
		}
		result, err := tx.rw.ExecContext(ctx, `UPDATE operations SET state = 'uncertain',
			phase = 'dispatch_invariant_violation', error_code = 'dispatch_resource_invalid',
			error_message = 'Operation resources violate scheduler invariants',
			started_at = COALESCE(started_at, ?)
			WHERE id = ? AND type = ? AND state = ?`, databaseTime(tx.now), operation.ID, operation.Type, operation.State)
		if err != nil {
			return dbError(err)
		}
		if err := requireChanged(result); err != nil {
			return fmt.Errorf("%w: dispatch invariant quarantine raced with an Operation transition", ErrConflict)
		}
		detail, err := json.Marshal(map[string]string{
			"error_code": "dispatch_resource_invalid",
			"reason":     invariant.Reason,
		})
		if err != nil {
			return err
		}
		if err := tx.AppendOperationStep(ctx, operation.ID, "dispatch_invariant_violation", "uncertain", detail); err != nil {
			return err
		}
		auditResource := domain.ResourceRef{Kind: domain.ResourceKindSystemSetting, ID: "operation-scheduler"}
		if len(operation.Resources) > 0 {
			auditResource = operation.Resources[0]
		}
		if _, err := tx.appendAudit(ctx, AuditCreate{
			RequestID:   "scheduler:dispatch-invariant:" + string(operation.ID),
			Actor:       domain.PrincipalRef{Kind: domain.PrincipalKindSystem, ID: "operation-scheduler"},
			Action:      "operation.dispatch_invariant",
			Resource:    auditResource,
			OperationID: operation.ID,
			After:       detail,
			Result:      domain.AuditFailed,
		}); err != nil {
			return err
		}
		operation, err = tx.GetOperation(ctx, operation.ID)
		if err != nil {
			return err
		}

		payload, err := json.Marshal(map[string]any{
			"operation_id": operation.ID,
			"type":         operation.Type,
			"state":        operation.State,
			"error_code":   operation.ErrorCode,
		})
		if err != nil {
			return err
		}
		_, err = tx.appendOutbox(ctx, "operation.uncertain", "operation", string(operation.ID), payload)
		return err
	})
}

// ListReconciliationOperations pages every nonterminal Operation that may
// already have crossed the Manager-to-Node boundary. Queued intents without a
// dispatch are intentionally left for the ready scheduler.
func (s *Platform) ListReconciliationOperations(ctx context.Context, after domain.OperationID, limit int) ([]domain.Operation, error) {
	if limit < 1 || limit > 500 {
		return nil, fmt.Errorf("%w: reconciliation page size must be between 1 and 500", ErrInvalid)
	}
	rows, err := s.db.QueryContext(ctx, operationWithResources+`
		WHERE operation.id > ?
		  AND (operation.state IN ('running', 'cancel_requested') AND (
		      operation.type IN ('server.migrate', 'server.migrate.finish', 'server.migrate.resolve')
		      OR EXISTS (SELECT 1 FROM operation_dispatches dispatch
		          WHERE dispatch.operation_id = operation.id AND dispatch.state <> 'absent'))
		   OR operation.state = 'uncertain'
		      AND EXISTS (SELECT 1 FROM operation_dispatches dispatch
		          WHERE dispatch.operation_id = operation.id AND dispatch.state <> 'absent'))
		  AND operation.phase <> 'dispatch_invariant_violation'
		ORDER BY operation.id LIMIT ?`, after, limit)
	if err != nil {
		return nil, err
	}
	return collectRows(rows, limit, scanOperationWithResources)
}

// BeginReconciliation prevents write intents while startup examines all
// durable delivery facts.
func (s *Platform) BeginReconciliation(ctx context.Context) error {
	return s.Write(ctx, func(tx *PlatformTx) error {
		result, err := tx.rw.ExecContext(ctx, `UPDATE platform_state SET mode = 'reconciling', updated_at = ?
			WHERE singleton = 1 AND mode IN ('starting', 'ready', 'reconciling')`, databaseTime(tx.now))
		if err != nil {
			return dbError(err)
		}
		if err := requireChanged(result); err != nil {
			return fmt.Errorf("%w: platform cannot enter reconciliation", ErrConflict)
		}
		_, err = tx.rw.ExecContext(ctx, `DELETE FROM controller_leases WHERE expires_at <= ?`, databaseTime(tx.now))
		if err != nil {
			return dbError(err)
		}
		_, err = tx.rw.ExecContext(ctx, `DELETE FROM pve_allocator_leases
			WHERE operation_id IN (SELECT id FROM operations WHERE state IN ('succeeded', 'failed', 'cancelled'))`)
		return dbError(err)
	})
}

// CompleteReconciliation opens local control-plane writes after all durable
// local invariants hold. Controller leases are per-Host dispatch gates: an
// offline Host must not keep the Panel itself in maintenance mode.
func (s *Platform) CompleteReconciliation(ctx context.Context) error {
	return s.Write(ctx, func(tx *PlatformTx) error {
		var mode string
		var releaseVersion string
		var keyVersion uint32
		var takeoverRequired bool
		if err := tx.rw.QueryRowContext(ctx, `SELECT mode, release_version, credential_key_version, takeover_required
			FROM platform_state WHERE singleton = 1`).Scan(&mode, &releaseVersion, &keyVersion, &takeoverRequired); err != nil {
			return err
		}
		if mode != "reconciling" || takeoverRequired || releaseVersion == "" || !s.keyring.HasVersion(keyVersion) {
			return fmt.Errorf("%w: platform release or credential state is not ready", ErrMaintenance)
		}
		checks := []struct {
			name  string
			query string
			args  []any
		}{
			{"active administrator", `SELECT CASE WHEN EXISTS (
				SELECT 1 FROM users account
				WHERE account.role = 'administrator' AND account.lifecycle = 'active'
			) THEN 0 ELSE 1 END`, nil},
			{"active release update", `SELECT COUNT(*) FROM update_transactions WHERE phase NOT IN ('complete')`, nil},
			{"in-flight send", `SELECT COUNT(*) FROM operation_dispatches WHERE state = 'sending'`, nil},
			{"terminal Operation lock", `SELECT COUNT(*) FROM operation_locks lock
				JOIN operations operation ON operation.id = lock.operation_id
				WHERE operation.state IN ('succeeded', 'failed', 'cancelled')`, nil},
		}
		for _, check := range checks {
			var count uint64
			if err := tx.rw.QueryRowContext(ctx, check.query, check.args...).Scan(&count); err != nil {
				return fmt.Errorf("check %s: %w", check.name, err)
			}
			if count != 0 {
				return fmt.Errorf("%w: %s is unresolved", ErrMaintenance, check.name)
			}
		}
		result, err := tx.rw.ExecContext(ctx, `UPDATE platform_state SET mode = 'ready', updated_at = ?
			WHERE singleton = 1 AND mode = 'reconciling'`, databaseTime(tx.now))
		if err != nil {
			return dbError(err)
		}
		return requireChanged(result)
	})
}
