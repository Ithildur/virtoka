package transfercleanup

import (
	"context"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/nodeproto"
	"github.com/Ithildur/virtoka/internal/panel/store"
)

func (worker *Worker) runArtifactPass(ctx context.Context) {
	items, err := worker.store.ListMigrationArtifactCleanups(ctx, batchSize)
	if err != nil {
		if ctx.Err() == nil {
			worker.logger.Error("list migration artifact cleanup", "error", err)
		}
		return
	}
	cleanBatch(ctx, items, worker.cleanArtifacts)
}

func (worker *Worker) cleanArtifacts(ctx context.Context, item store.MigrationArtifactCleanup) {
	var failedHosts []domain.HostID
	for _, endpoint := range item.Endpoints {
		callCtx, cancel := context.WithTimeout(ctx, callTimeout)
		var response struct{}
		err := worker.node.Call(callCtx, endpoint.HostID, nodeproto.ProtocolBusinessV1,
			nodeproto.MethodCrossMigrationArtifactsRemove, item.OperationID, endpoint.Request, &response)
		cancel()
		if err != nil {
			failedHosts = append(failedHosts, endpoint.HostID)
			if ctx.Err() == nil {
				worker.logger.Warn("migration temporary files remain", "operation_id", item.OperationID,
					"host_id", endpoint.HostID, "code", "migration_artifact_cleanup_failed", "error", err)
			}
		}
	}
	if err := worker.store.RecordMigrationArtifactCleanup(ctx, item, failedHosts); err != nil && ctx.Err() == nil {
		worker.logger.Error("record migration artifact cleanup", "operation_id", item.OperationID, "error", err)
	}
}
