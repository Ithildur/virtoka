package store

import (
	"context"
	"fmt"

	"github.com/Ithildur/virtoka/internal/domain"
)

// The same operation can need both review and migration cleanup.
const attentionOperationIDs = `SELECT id FROM operations
	WHERE history_expired_at IS NULL AND (state = 'uncertain' OR (state = 'failed' AND reviewed_at IS NULL))
	UNION
	SELECT cleanup.operation_id FROM migration_artifact_cleanups cleanup
	JOIN operations op ON op.id = cleanup.operation_id
	WHERE cleanup.completed_at IS NULL AND cleanup.last_error_code <> ''
	  AND op.history_expired_at IS NULL`

// Execution results and administrator review are separate facts. Cleanup stays
// attached to its migration and cannot be dismissed while files are unconfirmed.
const operationAttentionSQL = `CASE
	WHEN operation.state = 'uncertain' THEN 'operation_uncertain'
	WHEN operation.type = 'host.workspace.cleanup' AND operation.state = 'failed'
		AND operation.reviewed_at IS NULL
		AND EXISTS (SELECT 1 FROM operation_resources resource JOIN hosts host
			ON resource.resource_id = host.id::text
			WHERE resource.operation_id = operation.id AND resource.resource_kind = 'host'
			AND host.lifecycle = 'enrolled') THEN 'operation_workspace_cleanup_failed'
	WHEN EXISTS (SELECT 1 FROM migration_artifact_cleanups cleanup
		WHERE cleanup.operation_id = operation.id AND cleanup.completed_at IS NULL
		AND cleanup.last_error_code <> '') THEN 'migration_artifact_cleanup_failed'
	WHEN operation.state = 'failed' AND operation.reviewed_at IS NULL THEN 'operation_failed'
	ELSE '' END`

// ReviewOperation records administrative handling without rewriting the result
// or releasing any resources owned by the task.
func (tx *PlatformTx) ReviewOperation(ctx context.Context, id domain.OperationID) (domain.Operation, error) {
	result, err := tx.rw.ExecContext(ctx, `UPDATE operations operation SET reviewed_at = ?
		WHERE operation.id = ? AND (`+operationAttentionSQL+`) = 'operation_failed'`, databaseTime(tx.now), id)
	if err != nil {
		return domain.Operation{}, dbError(err)
	}
	if err := requireChanged(result); err != nil {
		return domain.Operation{}, fmt.Errorf("%w: task requires resolution or is already reviewed", ErrConflict)
	}
	return tx.GetOperation(ctx, id)
}
