package store

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/nodeproto"
)

// OperationFinish is a terminal or uncertain provider fact.
type OperationFinish struct {
	State           domain.OperationState
	Reviewed        bool
	Phase           string
	ProviderTaskRef string
	ErrorCode       string
	ErrorMessage    string
}

const operationSelect = `
	operation.id, operation.type, operation.actor_kind, operation.actor_id, operation.actor_role,
	operation.input_json, operation.input_digest, operation.binding_generation,
	operation.state, operation.phase, operation.dispatch_count, operation.provider_task_ref,
	operation.retry_of_operation_id, operation.cancellation_allowed, operation.retry_allowed,
	operation.error_code, operation.error_message, operation.created_at,
	operation.started_at, operation.finished_at, ` + operationAttentionSQL

const operationWithResources = `SELECT ` + operationSelect + `,
	COALESCE((SELECT jsonb_agg(jsonb_build_object(
		'kind', resource.resource_kind, 'id', resource.resource_id
	) ORDER BY resource.resource_kind, resource.resource_id)
	FROM operation_resources resource WHERE resource.operation_id = operation.id), '[]'::jsonb)
	FROM operations operation`

// CreateOperation atomically writes intent, resources, locks, idempotency,
// accepted Audit, and an Outbox event. Repeated identical requests return the
// existing Operation; a changed input under the same key conflicts.
func (tx *PlatformTx) CreateOperation(ctx context.Context, input domain.OperationCreate) (domain.Operation, bool, error) {
	if !validOperationType(input.Type) {
		return domain.Operation{}, false, fmt.Errorf("%w: operation type is invalid", ErrInvalid)
	}
	if err := validateOperationActor(input.Actor); err != nil {
		return domain.Operation{}, false, err
	}
	canonicalInput, digest, err := canonicalOperationInput(input.Input)
	if err != nil {
		return domain.Operation{}, false, err
	}
	idempotencyDigest := digest
	if len(input.IdempotencyInput) != 0 {
		_, idempotencyDigest, err = canonicalOperationInput(input.IdempotencyInput)
		if err != nil {
			return domain.Operation{}, false, fmt.Errorf("%w: idempotency input is invalid", ErrInvalid)
		}
	}
	resources, err := canonicalResources(input.Resources)
	if err != nil {
		return domain.Operation{}, false, err
	}
	var locks []domain.OperationLock
	if input.Type == domain.OperationTypeHostWorkspaceCleanup {
		if input.Actor.Kind != domain.PrincipalKindSystem || len(input.Locks) != 0 {
			return domain.Operation{}, false, fmt.Errorf("%w: housekeeping reports cannot acquire execution locks", ErrInvalid)
		}
	} else if input.Type != domain.OperationTypeImageImport || len(input.Locks) != 0 {
		// The unique staging copy already reserves the revision on its destination storage.
		locks, err = canonicalLocks(input.Locks, resources)
		if err != nil {
			return domain.Operation{}, false, err
		}
	}
	if input.RequestID == "" || input.Idempotency.Method == "" || input.Idempotency.ResourceScope == "" || !input.Idempotency.ExpiresAt.After(tx.now) {
		return domain.Operation{}, false, fmt.Errorf("%w: request ID and unexpired idempotency contract are required", ErrInvalid)
	}
	if existing, existingDigest, found, err := tx.idempotentOperation(ctx, input.Actor.ID, input.Idempotency); err != nil {
		return domain.Operation{}, false, err
	} else if found {
		if existingDigest != idempotencyDigest {
			return domain.Operation{}, false, fmt.Errorf("%w: idempotency key was already used with different input", ErrConflict)
		}
		operation, err := getPlatformOperation(ctx, tx.rw, existing)
		return operation, true, err
	}
	if input.ExpectedOwner != "" {
		serverID, err := singleServerResource(resources)
		if err != nil {
			return domain.Operation{}, false, err
		}
		ownerID, err := tx.currentServerOwner(ctx, serverID)
		if err != nil {
			return domain.Operation{}, false, err
		}
		if ownerID != input.ExpectedOwner {
			return domain.Operation{}, false, fmt.Errorf("%w: Server Owner changed during authorization", ErrConflict)
		}
	}
	// Local housekeeping reports do not dispatch VM work and remain visible
	// while the Panel is in maintenance mode.
	if input.Type != domain.OperationTypeReleaseUpdate && input.Type != domain.OperationTypeHostWorkspaceCleanup {
		var mode string
		if err := tx.rw.QueryRowContext(ctx, `SELECT mode FROM platform_state WHERE singleton = 1`).Scan(&mode); err != nil {
			return domain.Operation{}, false, fmt.Errorf("read platform mode: %w", err)
		}
		if mode != "ready" {
			return domain.Operation{}, false, ErrMaintenance
		}
	}
	if input.RetryOf != "" {
		original, err := getPlatformOperation(ctx, tx.rw, input.RetryOf)
		if err != nil {
			return domain.Operation{}, false, fmt.Errorf("%w: retry source is unavailable", ErrInvalid)
		}
		if original.State != domain.OperationStateFailed && original.State != domain.OperationStateCancelled {
			return domain.Operation{}, false, fmt.Errorf("%w: only failed or cancelled Operations can be retried", ErrConflict)
		}
	}
	phase := ""
	if input.Type == domain.OperationTypeServerDestroy {
		serverID, err := singleServerResource(resources)
		if err != nil {
			return domain.Operation{}, false, err
		}
		if input.TerminationGrace {
			phase = domain.TerminationGracePhase
		}
		if input.TerminationGrace && input.BindingGeneration == 0 {
			var reserved domain.ServerID
			err := tx.rw.QueryRowContext(ctx, `SELECT server.id FROM servers server JOIN server_preallocations p ON p.server_id=server.id
				WHERE server.id=? AND server.lifecycle='provisioning' AND server.destructive_lock=FALSE
				AND server.administrative_state='enabled' AND p.operation_id IS NULL FOR UPDATE OF server,p`, serverID).Scan(&reserved)
			if errorsIsNoRows(err) {
				return domain.Operation{}, false, fmt.Errorf("%w: reservation cannot be terminated", ErrConflict)
			}
			if err != nil {
				return domain.Operation{}, false, dbError(err)
			}
		} else if _, err := tx.BeginServerDestroy(ctx, serverID); err != nil {
			return domain.Operation{}, false, err
		}
	}
	if input.Type == domain.OperationTypeServerMigrate {
		serverID, err := singleServerResource(resources)
		if err != nil {
			return domain.Operation{}, false, err
		}
		var pending bool
		if err := tx.rw.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM native_hardware_changes
			WHERE server_id = ? AND superseded_at IS NULL AND applied_at IS NULL)`, serverID).Scan(&pending); err != nil {
			return domain.Operation{}, false, err
		}
		if pending {
			return domain.Operation{}, false, fmt.Errorf("%w: apply or discard saved hardware before migration", ErrConflict)
		}
	}
	applyHardware, err := tx.hasSavedHardware(ctx, input.Type, resources)
	if err != nil {
		return domain.Operation{}, false, err
	}
	if applyHardware {
		// The coordinator has no Provider write. Its first child acquires the
		// execution lock in this same transaction; a conflict rolls both back.
		input.CancellationAllowed, input.RetryAllowed = false, false
		locks = nil
	}
	id, err := newID("operation")
	if err != nil {
		return domain.Operation{}, false, err
	}
	now := databaseTime(tx.now)
	_, err = tx.rw.ExecContext(ctx, `INSERT INTO operations (
		id, type, actor_kind, actor_id, actor_role, input_json, input_digest,
		binding_generation, state, retry_of_operation_id, cancellation_allowed,
		retry_allowed, created_at, phase
	) VALUES (?, ?, ?, ?, ?, ?, ?, ?, 'queued', ?, ?, ?, ?, ?)`,
		id, input.Type, input.Actor.Kind, input.Actor.ID, input.Actor.Role,
		string(canonicalInput), digest, input.BindingGeneration, nullOperationID(input.RetryOf),
		input.CancellationAllowed, input.RetryAllowed, now, phase)
	if err != nil {
		return domain.Operation{}, false, dbError(err)
	}
	for _, resource := range resources {
		if _, err := tx.rw.ExecContext(ctx, `INSERT INTO operation_resources (
			operation_id, resource_kind, resource_id
		) VALUES (?, ?, ?)`, id, resource.Kind, resource.ID); err != nil {
			return domain.Operation{}, false, dbError(err)
		}
	}
	for _, lock := range locks {
		if _, err := tx.rw.ExecContext(ctx, `INSERT INTO operation_locks (
			operation_id, resource_kind, resource_id, generation, acquired_at
		) VALUES (?, ?, ?, ?, ?)`, id, lock.Resource.Kind, lock.Resource.ID, lock.Generation, now); err != nil {
			return domain.Operation{}, false, dbError(err)
		}
	}
	_, err = tx.rw.ExecContext(ctx, `INSERT INTO idempotency_records (
		principal_id, method, resource_scope, key_hash, input_digest,
		operation_id, created_at, expires_at
	) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		input.Actor.ID, input.Idempotency.Method, input.Idempotency.ResourceScope,
		input.Idempotency.KeyHash[:], idempotencyDigest, id, now, databaseTime(input.Idempotency.ExpiresAt))
	if err != nil {
		return domain.Operation{}, false, dbError(err)
	}
	operation := domain.Operation{
		ID: domain.OperationID(id), Type: input.Type, Actor: input.Actor,
		Resources: resources, Input: canonicalInput, InputDigest: digest,
		BindingGeneration: input.BindingGeneration, State: domain.OperationStateQueued, Phase: phase,
		RetryOf: input.RetryOf, CancellationAllowed: input.CancellationAllowed,
		RetryAllowed: input.RetryAllowed, CreatedAt: tx.now,
	}
	statePayload, err := json.Marshal(map[string]any{"state": operation.State})
	if err != nil {
		return domain.Operation{}, false, fmt.Errorf("encode Operation state event: %w", err)
	}
	auditResource := resources[0]
	if len(locks) != 0 {
		auditResource = locks[0].Resource
	}
	if _, err := tx.appendAudit(ctx, AuditCreate{
		RequestID: input.RequestID, Actor: input.Actor, Action: string(input.Type),
		Resource: auditResource, OperationID: operation.ID,
		BindingGeneration: input.BindingGeneration, After: statePayload,
		Result: domain.AuditAccepted,
	}); err != nil {
		return domain.Operation{}, false, err
	}
	acceptedPayload, err := json.Marshal(map[string]any{
		"operation_id": id, "type": input.Type, "state": operation.State,
	})
	if err != nil {
		return domain.Operation{}, false, fmt.Errorf("encode Operation accepted event: %w", err)
	}
	if _, err := tx.appendOutbox(ctx, "operation.accepted", "operation", id, acceptedPayload); err != nil {
		return domain.Operation{}, false, err
	}
	if applyHardware {
		operation, err = tx.beginHardwareApplication(ctx, operation)
	}
	return operation, false, err
}

func canonicalOperationInput(input json.RawMessage) ([]byte, string, error) {
	canonical, err := canonicalJSON(input, 64*1024)
	if err != nil {
		return nil, "", fmt.Errorf("%w: operation input: %v", ErrInvalid, err)
	}
	digestRaw := sha256.Sum256(canonical)
	return canonical, "sha256:" + hex.EncodeToString(digestRaw[:]), nil
}

// CreateOperation commits a complete intent through the platform transaction boundary.
func (s *Platform) CreateOperation(ctx context.Context, input domain.OperationCreate) (domain.Operation, bool, error) {
	var operation domain.Operation
	var reused bool
	err := s.Write(ctx, func(tx *PlatformTx) error {
		var err error
		operation, reused, err = tx.CreateOperation(ctx, input)
		return err
	})
	return operation, reused, err
}

// GetOperation returns one Operation and its immutable resource list.
func (s *Platform) GetOperation(ctx context.Context, id domain.OperationID) (domain.Operation, error) {
	return getPlatformOperation(ctx, s.db, id)
}

// GetOperationHistory returns a task still retained in the public history.
// Internal resource owners continue using GetOperation for execution evidence.
func (s *Platform) GetOperationHistory(ctx context.Context, id domain.OperationID) (domain.Operation, error) {
	return scanOperationWithResources(s.db.QueryRowContext(ctx, operationWithResources+
		" WHERE operation.id = ? AND operation.history_expired_at IS NULL", id))
}

// OperationServerID returns the stable service governing Operation access.
func (s *Platform) OperationServerID(_ context.Context, operation domain.Operation) (domain.ServerID, error) {
	var serverID domain.ServerID
	for _, resource := range operation.Resources {
		if resource.Kind != domain.ResourceKindServer {
			continue
		}
		if serverID != "" {
			return "", fmt.Errorf("stored Operation has multiple Server access boundaries")
		}
		serverID = domain.ServerID(resource.ID)
	}
	return serverID, nil
}

// FindOperation reports a matching accepted command without executing it again.
// The caller must independently enforce current resource access and scopes.
func (s *Platform) FindOperation(ctx context.Context, actor domain.AuthPrincipal, key domain.OperationIdempotency, input json.RawMessage) (domain.Operation, bool, error) {
	_, digest, err := canonicalOperationInput(input)
	if err != nil {
		return domain.Operation{}, false, err
	}
	var id domain.OperationID
	var expected string
	var expires time.Time
	var state domain.OperationState
	err = s.db.QueryRowContext(ctx, `SELECT record.operation_id, record.input_digest, record.expires_at, operation.state
	FROM idempotency_records record JOIN operations operation ON operation.id=record.operation_id
	WHERE record.principal_id=? AND record.method=? AND record.resource_scope=? AND record.key_hash=? AND operation.actor_kind=?`,
		actor.ID, key.Method, key.ResourceScope, key.KeyHash[:], actor.Kind).Scan(&id, &expected, &expires, &state)
	if errorsIsNoRows(err) {
		return domain.Operation{}, false, nil
	}
	if err != nil {
		return domain.Operation{}, false, err
	}
	if state.Terminal() && !expires.After(time.Now().UTC()) {
		return domain.Operation{}, false, nil
	}
	if digest != expected {
		return domain.Operation{}, false, fmt.Errorf("%w: idempotency key was already used with different input", ErrConflict)
	}
	operation, err := s.GetOperation(ctx, id)
	return operation, err == nil, err
}

func (tx *PlatformTx) GetOperation(ctx context.Context, id domain.OperationID) (domain.Operation, error) {
	return getPlatformOperation(ctx, tx.rw, id)
}

func getPlatformOperation(ctx context.Context, queryer sqlQueryer, id domain.OperationID) (domain.Operation, error) {
	return scanOperationWithResources(queryer.QueryRowContext(ctx, operationWithResources+" WHERE operation.id = ?", id))
}

func scanOperationWithResources(row scanner) (domain.Operation, error) {
	var resources []byte
	operation, err := scanOperation(row, &resources)
	if errorsIsNoRows(err) {
		return domain.Operation{}, ErrNotFound
	}
	if err != nil {
		return domain.Operation{}, fmt.Errorf("read Operation: %w", err)
	}
	if err := json.Unmarshal(resources, &operation.Resources); err != nil {
		return domain.Operation{}, fmt.Errorf("stored Operation resources are invalid: %w", err)
	}
	return operation, nil
}

func scanOperation(source scanner, trailing ...any) (domain.Operation, error) {
	var operation domain.Operation
	var input string
	var retryOf sql.NullString
	var startedAt, finishedAt sql.NullTime
	var createdAt time.Time
	destinations := []any{
		&operation.ID, &operation.Type, &operation.Actor.Kind, &operation.Actor.ID,
		&operation.Actor.Role, &input, &operation.InputDigest, &operation.BindingGeneration,
		&operation.State, &operation.Phase, &operation.DispatchCount, &operation.ProviderTaskRef,
		&retryOf, &operation.CancellationAllowed, &operation.RetryAllowed,
		&operation.ErrorCode, &operation.ErrorMessage, &createdAt, &startedAt, &finishedAt,
		&operation.Attention,
	}
	destinations = append(destinations, trailing...)
	if err := source.Scan(destinations...); err != nil {
		return domain.Operation{}, err
	}
	var err error
	operation.CreatedAt, err = readTime(createdAt)
	if err != nil {
		return domain.Operation{}, err
	}
	operation.StartedAt, err = timePtr(startedAt)
	if err != nil {
		return domain.Operation{}, err
	}
	operation.FinishedAt, err = timePtr(finishedAt)
	if err != nil {
		return domain.Operation{}, err
	}
	operation.Input = json.RawMessage(input)
	if operation.Type == domain.OperationTypeServerDestroy && operation.State != domain.OperationStateQueued {
		operation.CancellationAllowed = false
	}
	if retryOf.Valid {
		operation.RetryOf = domain.OperationID(retryOf.String)
	}
	return operation, nil
}

// StartOperation conditionally moves queued work to running and records dispatch.
func (tx *PlatformTx) StartOperation(ctx context.Context, id domain.OperationID, phase string) (domain.Operation, error) {
	if len(phase) > 128 {
		return domain.Operation{}, fmt.Errorf("%w: operation phase is too long", ErrInvalid)
	}
	result, err := tx.rw.ExecContext(ctx, `UPDATE operations SET
		state = 'running', phase = ?, dispatch_count = dispatch_count + 1, started_at = ?
		WHERE id = ? AND state = 'queued' AND (phase <> 'termination_grace' OR created_at <= ?)`, phase, databaseTime(tx.now), id, tx.now.Add(-domain.TerminationGracePeriod))
	if err != nil {
		return domain.Operation{}, dbError(err)
	}
	if err := requireChanged(result); err != nil {
		return domain.Operation{}, fmt.Errorf("%w: Operation is no longer queued", ErrConflict)
	}
	return tx.GetOperation(ctx, id)
}

// startLocalOperation records work executed by the Panel without a Node dispatch.
func (tx *PlatformTx) startLocalOperation(ctx context.Context, id domain.OperationID, phase string) error {
	result, err := tx.rw.ExecContext(ctx, `UPDATE operations SET state = 'running', phase = ?, started_at = ?
		WHERE id = ? AND state = 'queued'`, phase, databaseTime(tx.now), id)
	if err != nil {
		return dbError(err)
	}
	return requireChanged(result)
}

// RecordOperationProgress stores only bounded platform-safe phase and provider reference.
func (tx *PlatformTx) RecordOperationProgress(ctx context.Context, id domain.OperationID, phase string, providerTaskRef string) error {
	if len(phase) > 128 || len(providerTaskRef) > 512 {
		return fmt.Errorf("%w: operation progress exceeds size limit", ErrInvalid)
	}
	result, err := tx.rw.ExecContext(ctx, `UPDATE operations SET phase = ?, provider_task_ref = ?
		WHERE id = ? AND state IN ('running', 'cancel_requested', 'uncertain')
		  AND (provider_task_ref = '' OR provider_task_ref = ? OR type = 'server.reinstall')`,
		phase, providerTaskRef, id, providerTaskRef)
	if err != nil {
		return dbError(err)
	}
	if err := requireChanged(result); err != nil {
		return fmt.Errorf("%w: Operation progress conflicts with current state", ErrConflict)
	}
	return nil
}

// RequestOperationCancel records intent; queued work is terminal only because it was never dispatched.
func (tx *PlatformTx) RequestOperationCancel(ctx context.Context, id domain.OperationID) (domain.Operation, error) {
	operation, err := tx.GetOperation(ctx, id)
	if err != nil {
		return domain.Operation{}, err
	}
	if !operation.CancellationAllowed {
		return domain.Operation{}, fmt.Errorf("%w: Operation is not cancellable", ErrConflict)
	}
	switch operation.State {
	case domain.OperationStateQueued:
		if operation.Type == domain.OperationTypeServerProvision {
			if err := tx.releaseProvisioningWithoutBackend(ctx, id, "provision_cancelled_before_dispatch"); err != nil {
				return domain.Operation{}, err
			}
		} else if operation.Type == domain.OperationTypeServerMigrate {
			if _, crossErr := loadCrossMigrationPlan(ctx, tx.rw, id); crossErr == nil {
				if err := tx.releaseCrossMigrationWithoutBackend(ctx, id,
					"migration_cancelled_before_dispatch"); err != nil {
					return domain.Operation{}, err
				}
			} else if !errors.Is(crossErr, ErrNotFound) {
				return domain.Operation{}, crossErr
			} else if dispatch, err := getOperationDispatch(ctx, tx.rw, id); err == nil && dispatch.Method == nodeproto.MethodServerMigrate {
				if err := tx.releaseRejectedBindingIntent(ctx, id); err != nil {
					return domain.Operation{}, err
				}
			} else if err != nil && !errors.Is(err, ErrNotFound) {
				return domain.Operation{}, err
			}
		} else if operation.Type == domain.OperationTypeServerDestroy && operation.BindingGeneration != 0 {
			serverID, err := singleServerResource(operation.Resources)
			if err != nil {
				return domain.Operation{}, err
			}
			if _, err := tx.AbortServerDestroy(ctx, serverID); err != nil {
				return domain.Operation{}, err
			}
		}
		result, err := tx.rw.ExecContext(ctx, `UPDATE operations SET state = 'cancelled', finished_at = ?
			WHERE id = ? AND state = 'queued'`, databaseTime(tx.now), id)
		if err != nil {
			return domain.Operation{}, dbError(err)
		}
		if err := requireChanged(result); err != nil {
			return domain.Operation{}, fmt.Errorf("%w: Operation state changed", ErrConflict)
		}
		if err := tx.releaseOperationLocks(ctx, id); err != nil {
			return domain.Operation{}, err
		}
		cancelledPayload, err := json.Marshal(map[string]any{
			"operation_id": id, "type": operation.Type, "state": domain.OperationStateCancelled,
		})
		if err != nil {
			return domain.Operation{}, fmt.Errorf("encode Operation cancelled event: %w", err)
		}
		if _, err := tx.appendOutbox(ctx, "operation.cancelled", "operation", string(id), cancelledPayload); err != nil {
			return domain.Operation{}, err
		}
	case domain.OperationStateRunning:
		result, err := tx.rw.ExecContext(ctx, `UPDATE operations SET state = 'cancel_requested'
			WHERE id = ? AND state = 'running'`, id)
		if err != nil {
			return domain.Operation{}, dbError(err)
		}
		if err := requireChanged(result); err != nil {
			return domain.Operation{}, fmt.Errorf("%w: Operation state changed", ErrConflict)
		}
	default:
		return domain.Operation{}, fmt.Errorf("%w: Operation cannot be cancelled in state %s", ErrConflict, operation.State)
	}
	return tx.GetOperation(ctx, id)
}

func singleServerResource(resources []domain.ResourceRef) (domain.ServerID, error) {
	var id domain.ServerID
	for _, resource := range resources {
		if resource.Kind != domain.ResourceKindServer {
			continue
		}
		if id != "" {
			return "", fmt.Errorf("%w: Operation has multiple Server resources", ErrInvalid)
		}
		id = domain.ServerID(resource.ID)
	}
	if id == "" {
		return "", fmt.Errorf("%w: Operation has no Server resource", ErrInvalid)
	}
	return id, nil
}

// FinishOperation applies a conditional provider fact and releases locks only for terminal states.
func (tx *PlatformTx) FinishOperation(ctx context.Context, id domain.OperationID, expected domain.OperationState, finish OperationFinish) (domain.Operation, error) {
	if expected != domain.OperationStateQueued && expected != domain.OperationStateRunning &&
		expected != domain.OperationStateCancelRequested && expected != domain.OperationStateUncertain {
		return domain.Operation{}, fmt.Errorf("%w: expected operation state is invalid", ErrInvalid)
	}
	if finish.State != domain.OperationStateSucceeded && finish.State != domain.OperationStateFailed &&
		finish.State != domain.OperationStateCancelled && finish.State != domain.OperationStateUncertain {
		return domain.Operation{}, fmt.Errorf("%w: finish state is invalid", ErrInvalid)
	}
	if len(finish.Phase) > 128 || len(finish.ProviderTaskRef) > 512 || len(finish.ErrorCode) > 128 || len(finish.ErrorMessage) > 2048 {
		return domain.Operation{}, fmt.Errorf("%w: Operation result exceeds size limit", ErrInvalid)
	}
	if finish.State == domain.OperationStateSucceeded && (finish.ErrorCode != "" || finish.ErrorMessage != "") ||
		(finish.State == domain.OperationStateFailed || finish.State == domain.OperationStateUncertain) && finish.ErrorCode == "" {
		return domain.Operation{}, fmt.Errorf("%w: Operation result/error shape is invalid", ErrInvalid)
	}
	if expected == domain.OperationStateQueued && finish.State != domain.OperationStateFailed && finish.State != domain.OperationStateCancelled {
		return domain.Operation{}, fmt.Errorf("%w: a queued Operation can only be rejected or cancelled", ErrInvalid)
	}
	finishedAt := any(nil)
	if finish.State.Terminal() {
		finishedAt = databaseTime(tx.now)
	}
	result, err := tx.rw.ExecContext(ctx, `UPDATE operations SET
		state = ?, phase = ?, provider_task_ref = ?, error_code = ?, error_message = ?, finished_at = ?,
		reviewed_at = CASE WHEN ? THEN ? ELSE reviewed_at END
		WHERE id = ? AND state = ?
		  AND (provider_task_ref = '' OR provider_task_ref = ? OR type = 'server.reinstall')`,
		finish.State, finish.Phase, finish.ProviderTaskRef, finish.ErrorCode,
		finish.ErrorMessage, finishedAt, finish.Reviewed, databaseTime(tx.now), id, expected, finish.ProviderTaskRef)
	if err != nil {
		return domain.Operation{}, dbError(err)
	}
	if err := requireChanged(result); err != nil {
		return domain.Operation{}, fmt.Errorf("%w: late Operation result was rejected", ErrConflict)
	}
	if finish.State.Terminal() {
		if err := tx.releaseOperationLocks(ctx, id); err != nil {
			return domain.Operation{}, err
		}
	}
	operation, err := tx.GetOperation(ctx, id)
	if err != nil {
		return domain.Operation{}, err
	}
	finishPayload, err := json.Marshal(map[string]any{
		"operation_id": id, "type": operation.Type, "state": finish.State, "error_code": finish.ErrorCode,
	})
	if err != nil {
		return domain.Operation{}, fmt.Errorf("encode Operation result event: %w", err)
	}
	if _, err := tx.appendOutbox(ctx, "operation."+string(finish.State), "operation", string(id), finishPayload); err != nil {
		return domain.Operation{}, err
	}
	if err := tx.advanceHardwareApplication(ctx, operation); err != nil {
		return domain.Operation{}, err
	}
	if operation.Type == domain.OperationTypeServerConfigure && operation.State.Terminal() {
		if err := tx.finishPlanConfiguration(ctx, operation); err != nil {
			return domain.Operation{}, err
		}
	}
	return operation, nil
}

// AppendOperationStep appends phase facts while the operation history is retained.
func (tx *PlatformTx) AppendOperationStep(ctx context.Context, id domain.OperationID, phase string, state string, detail json.RawMessage) error {
	if phase == "" || len(phase) > 128 {
		return fmt.Errorf("%w: operation step phase is invalid", ErrInvalid)
	}
	switch state {
	case "started", "succeeded", "failed", "uncertain", "resolved":
	default:
		return fmt.Errorf("%w: operation step state is invalid", ErrInvalid)
	}
	canonical, err := canonicalJSON(detail, 16*1024)
	if err != nil {
		return fmt.Errorf("%w: operation step detail is invalid", ErrInvalid)
	}
	// Cleanup retries can outlive public history. A missing operation still fails the foreign key.
	_, err = tx.rw.ExecContext(ctx, `INSERT INTO operation_steps (
		operation_id, sequence, phase, state, detail_json, created_at
	)
	SELECT ?, (SELECT COALESCE(MAX(sequence), 0) + 1 FROM operation_steps WHERE operation_id = ?),
		?, ?, ?, ?
	WHERE NOT EXISTS (SELECT 1 FROM operations WHERE id = ? AND history_expired_at IS NOT NULL)`,
		id, id, phase, state, string(canonical), tx.now, id)
	return dbError(err)
}

// AppendOperationStep commits one bounded append-only execution fact.
func (s *Platform) AppendOperationStep(ctx context.Context, id domain.OperationID, phase, state string, detail json.RawMessage) error {
	return s.Write(ctx, func(tx *PlatformTx) error {
		return tx.AppendOperationStep(ctx, id, phase, state, detail)
	})
}

func (tx *PlatformTx) idempotentOperation(ctx context.Context, principalID string,
	key domain.OperationIdempotency) (domain.OperationID, string, bool, error) {
	var operationID domain.OperationID
	var digest string
	var expiresAt time.Time
	var state domain.OperationState
	err := tx.rw.QueryRowContext(ctx, `SELECT record.operation_id, record.input_digest, record.expires_at, operation.state
		FROM idempotency_records record
		JOIN operations operation ON operation.id = record.operation_id
		WHERE record.principal_id = ? AND record.method = ? AND record.resource_scope = ? AND record.key_hash = ?`,
		principalID, key.Method, key.ResourceScope, key.KeyHash[:]).Scan(&operationID, &digest, &expiresAt, &state)
	if errorsIsNoRows(err) {
		return "", "", false, nil
	}
	if err != nil {
		return "", "", false, err
	}
	expiresAt, err = readTime(expiresAt)
	if err != nil {
		return "", "", false, err
	}
	// Expiry releases completed requests. Nonterminal records deliberately stay
	// pinned so a queued, running, or uncertain side effect cannot be duplicated.
	if !expiresAt.After(tx.now) && state.Terminal() {
		if _, err := tx.rw.ExecContext(ctx, `DELETE FROM idempotency_records
			WHERE principal_id = ? AND method = ? AND resource_scope = ? AND key_hash = ? AND operation_id = ?`,
			principalID, key.Method, key.ResourceScope, key.KeyHash[:], operationID); err != nil {
			return "", "", false, dbError(err)
		}
		return "", "", false, nil
	}
	return operationID, digest, true, nil
}

func (tx *PlatformTx) releaseOperationLocks(ctx context.Context, id domain.OperationID) error {
	if _, err := tx.rw.ExecContext(ctx, `DELETE FROM operation_locks WHERE operation_id = ?`, id); err != nil {
		return dbError(err)
	}
	return nil
}

func canonicalResources(resources []domain.ResourceRef) ([]domain.ResourceRef, error) {
	// Resource sets are assembled from domain-bounded devices and dependency
	// chains. A second fixed limit would reject valid restore chains.
	if len(resources) == 0 {
		return nil, fmt.Errorf("%w: Operation requires resources", ErrInvalid)
	}
	canonical := slices.Clone(resources)
	slices.SortFunc(canonical, compareResource)
	for index, resource := range canonical {
		if !resource.Kind.Valid() || resource.ID == "" || index > 0 && compareResource(canonical[index-1], resource) == 0 {
			return nil, fmt.Errorf("%w: Operation resource is invalid or duplicated", ErrInvalid)
		}
	}
	return canonical, nil
}

func canonicalLocks(locks []domain.OperationLock, resources []domain.ResourceRef) ([]domain.OperationLock, error) {
	if len(locks) == 0 || len(locks) > len(resources) {
		return nil, fmt.Errorf("%w: Operation requires bounded resource locks", ErrInvalid)
	}
	canonical := slices.Clone(locks)
	slices.SortFunc(canonical, func(left, right domain.OperationLock) int { return compareResource(left.Resource, right.Resource) })
	for index, lock := range canonical {
		_, belongs := slices.BinarySearchFunc(resources, lock.Resource, compareResource)
		if !belongs || index > 0 && compareResource(canonical[index-1].Resource, lock.Resource) == 0 {
			return nil, fmt.Errorf("%w: Operation lock is invalid, duplicated, or not a resource", ErrInvalid)
		}
	}
	return canonical, nil
}

func compareResource(left, right domain.ResourceRef) int {
	if compared := strings.Compare(string(left.Kind), string(right.Kind)); compared != 0 {
		return compared
	}
	return strings.Compare(left.ID, right.ID)
}

func canonicalJSON(raw json.RawMessage, maximum int) ([]byte, error) {
	if len(raw) == 0 || len(raw) > maximum {
		return nil, fmt.Errorf("JSON body is empty or exceeds %d bytes", maximum)
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil {
		return nil, err
	}
	if err := decoder.Decode(&struct{}{}); err != io.EOF {
		return nil, fmt.Errorf("JSON body contains trailing data")
	}
	if err := validateJSONShape(value, 0); err != nil {
		return nil, err
	}
	canonical, err := json.Marshal(value)
	if err != nil {
		return nil, err
	}
	if len(canonical) > maximum {
		return nil, fmt.Errorf("canonical JSON exceeds %d bytes", maximum)
	}
	return canonical, nil
}

func validateJSONShape(value any, depth int) error {
	if depth > 32 {
		return fmt.Errorf("JSON nesting exceeds 32 levels")
	}
	switch typed := value.(type) {
	case map[string]any:
		if len(typed) > 256 {
			return fmt.Errorf("JSON object exceeds 256 fields")
		}
		for key, child := range typed {
			if len(key) > 256 {
				return fmt.Errorf("JSON field name exceeds 256 bytes")
			}
			if err := validateJSONShape(child, depth+1); err != nil {
				return err
			}
		}
	case []any:
		if len(typed) > 1_024 {
			return fmt.Errorf("JSON array exceeds 1024 elements")
		}
		for _, child := range typed {
			if err := validateJSONShape(child, depth+1); err != nil {
				return err
			}
		}
	case string:
		if len(typed) > 16*1024 {
			return fmt.Errorf("JSON string exceeds 16384 bytes")
		}
	}
	return nil
}

func validateOperationActor(actor domain.PrincipalRef) error {
	if actor.ID == "" {
		return fmt.Errorf("%w: Operation actor is required", ErrInvalid)
	}
	switch actor.Kind {
	case domain.PrincipalKindUser, domain.PrincipalKindAPIToken:
		if !validRole(actor.Role) {
			return fmt.Errorf("%w: Operation actor role is invalid", ErrInvalid)
		}
	case domain.PrincipalKindSystem:
		if actor.Role != "" {
			return fmt.Errorf("%w: system actor must not have a user role", ErrInvalid)
		}
	default:
		return fmt.Errorf("%w: Operation actor kind is invalid", ErrInvalid)
	}
	return nil
}

func validOperationType(operationType domain.OperationType) bool {
	switch operationType {
	case domain.OperationTypeServerPreallocate, domain.OperationTypeServerProvision, domain.OperationTypeServerImport, domain.OperationTypeServerStart,
		domain.OperationTypeServerSuspend, domain.OperationTypeServerUnsuspend,
		domain.OperationTypeServerShutdown, domain.OperationTypeServerPowerOff,
		domain.OperationTypeServerReboot, domain.OperationTypeServerConfigure, domain.OperationTypeServerNormalize,
		domain.OperationTypeServerReinstall, domain.OperationTypeServerRescueEnter,
		domain.OperationTypeServerRescueExit, domain.OperationTypeServerDestroy, domain.OperationTypeServerUnlock,
		domain.OperationTypeServerMigrate, domain.OperationTypeServerMigrateFinish,
		domain.OperationTypeServerMigrateResolve, domain.OperationTypeServerRebind,
		domain.OperationTypeServerPasswordReset, domain.OperationTypeBackupCreate,
		domain.OperationTypeServerVolumeGrow, domain.OperationTypeServerVolumeChange,
		domain.OperationTypeServerNICChange, domain.OperationTypeServerMediaMount, domain.OperationTypeServerMediaEject,
		domain.OperationTypeBackupVerify, domain.OperationTypeBackupDelete, domain.OperationTypeBackupRestore,
		domain.OperationTypeImageImport, domain.OperationTypeImageDelete,
		domain.OperationTypeHostRemove, domain.OperationTypeHostIdentityRotate, domain.OperationTypeHostWorkspaceCleanup,
		domain.OperationTypeHostNetworkApply, domain.OperationTypeHostNICPolicyApply,
		domain.OperationTypeUsageFinalize,
		domain.OperationTypeReleaseUpdate:
		return true
	default:
		return false
	}
}

func nullOperationID(id domain.OperationID) any {
	if id == "" {
		return nil
	}
	return id
}
