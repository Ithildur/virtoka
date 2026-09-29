package store

import (
	"context"
	"encoding/json/v2"
	"time"

	"github.com/Ithildur/virtoka/internal/domain"
)

// Each cleanup attempt records its evidence on the task. Notifications are
// emitted only for the first failure and the subsequent recovery.
func (tx *PlatformTx) recordMigrationCleanupEvent(ctx context.Context, operationID domain.OperationID, failedHosts []domain.HostID, attempts uint32, nextAttempt time.Time, previousCode string) error {
	failed := len(failedHosts) != 0
	var serverID domain.ServerID
	if err := tx.rw.QueryRowContext(ctx, `SELECT resource_id FROM operation_resources
		WHERE operation_id = ? AND resource_kind = 'server'`, operationID).Scan(&serverID); err != nil {
		return err
	}
	details := map[string]any{"operation_id": operationID, "server_id": serverID,
		"failed_host_ids": failedHosts, "attempts": attempts}
	kind := "migration.artifact_cleanup_recovered"
	if failed {
		kind = "migration.artifact_cleanup_failed"
		details["next_attempt_at"] = nextAttempt
		details["error_code"] = "migration_artifact_cleanup_failed"
	} else {
		details["completed_at"] = tx.now
	}
	payload, err := json.Marshal(details)
	if err != nil {
		return err
	}
	state := "succeeded"
	if failed {
		state = "failed"
	}
	if err := tx.AppendOperationStep(ctx, operationID, "migration_artifact_cleanup", state, payload); err != nil {
		return err
	}
	if failed == (previousCode != "") {
		return nil
	}
	_, err = tx.appendOutbox(ctx, kind, "operation", string(operationID), payload)
	return err
}
