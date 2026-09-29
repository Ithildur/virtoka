package store

import (
	"context"
	"crypto/sha256"
	"encoding/json/v2"
	"fmt"
	"strconv"
	"time"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/nodeproto"
)

// RecordHostWorkspaceCleanup keeps one pending housekeeping Task per Host.
// It never changes the result of the VM operation that produced the files.
func (s *Platform) RecordHostWorkspaceCleanup(ctx context.Context, hostID domain.HostID,
	installationID string, status *nodeproto.WorkspaceCleanupStatus) error {
	if status == nil {
		return nil
	}
	if status.Validate() != nil {
		return fmt.Errorf("%w: invalid workspace cleanup status", ErrInvalid)
	}
	host := strconv.FormatInt(int64(hostID), 10)
	failed := status.Error != ""
	existing, err := pendingWorkspaceCleanup(ctx, s.db, host)
	if err != nil || failed == (existing != "") {
		return err
	}
	return s.Write(ctx, func(tx *PlatformTx) error {
		return tx.recordHostWorkspaceCleanup(ctx, hostID, host, installationID, status.Error)
	})
}

func pendingWorkspaceCleanup(ctx context.Context, q sqlQueryer, host string) (domain.OperationID, error) {
	var id domain.OperationID
	err := q.QueryRowContext(ctx, `SELECT operation.id FROM operations operation
		JOIN operation_resources resource ON resource.operation_id = operation.id
		WHERE operation.type = 'host.workspace.cleanup' AND operation.state = 'failed'
		AND operation.reviewed_at IS NULL AND resource.resource_kind = 'host' AND resource.resource_id = ?`, host).Scan(&id)
	if errorsIsNoRows(err) {
		return "", nil
	}
	return id, err
}

func (tx *PlatformTx) recordHostWorkspaceCleanup(ctx context.Context, hostID domain.HostID,
	host, installationID, problem string) error {
	var currentInstallation string
	if err := tx.rw.QueryRowContext(ctx, `SELECT installation_id FROM hosts WHERE id = ? AND lifecycle = 'enrolled'`, hostID).Scan(&currentInstallation); err != nil {
		return err
	}
	if currentInstallation != installationID {
		return fmt.Errorf("%w: Host installation changed", ErrConflict)
	}
	existing, err := pendingWorkspaceCleanup(ctx, tx.rw, host)
	if err != nil || (problem != "") == (existing != "") {
		return err
	}
	if existing != "" {
		if _, err := tx.rw.ExecContext(ctx, `UPDATE operations SET reviewed_at = ? WHERE id = ?`, databaseTime(tx.now), existing); err != nil {
			return err
		}
		return tx.AppendOperationStep(ctx, existing, "workspace_cleanup_recovered", "succeeded", []byte(`{}`))
	}
	requestID, err := newID("workspace")
	if err != nil {
		return err
	}
	input, err := json.Marshal(map[string]any{"host_id": hostID, "installation_id": installationID})
	if err != nil {
		return err
	}
	operation, _, err := tx.CreateOperation(ctx, domain.OperationCreate{
		Type:  domain.OperationTypeHostWorkspaceCleanup,
		Actor: domain.PrincipalRef{Kind: domain.PrincipalKindSystem, ID: "workspace-cleanup"},
		Input: input, Resources: []domain.ResourceRef{{Kind: domain.ResourceKindHost, ID: host}},
		RequestID: requestID,
		Idempotency: domain.OperationIdempotency{Method: "workspace.cleanup", ResourceScope: "host/" + host,
			KeyHash: sha256.Sum256([]byte(requestID)), ExpiresAt: tx.now.Add(24 * time.Hour)},
	})
	if err != nil {
		return err
	}
	_, err = tx.FinishOperation(ctx, operation.ID, domain.OperationStateQueued, OperationFinish{
		State: domain.OperationStateFailed, Phase: "workspace_cleanup_failed",
		ErrorCode: "operation_workspace_cleanup_failed", ErrorMessage: problem,
	})
	return err
}
