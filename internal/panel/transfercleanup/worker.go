// Package transfercleanup retries terminal transfer journal and migration spool
// removal without coupling business completion to Host reachability.
package transfercleanup

import (
	"cmp"
	"context"
	"errors"
	"log/slog"
	"strconv"
	"sync"
	"time"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/nodeproto"
	"github.com/Ithildur/virtoka/internal/panel/nodeclient"
	"github.com/Ithildur/virtoka/internal/panel/store"
)

type NodeCaller interface {
	Call(context.Context, domain.HostID, nodeproto.Protocol, nodeproto.Method, domain.OperationID, any, any) error
}

const (
	callTimeout = 10 * time.Second
	batchSize   = 32
	concurrency = 8
)

type Worker struct {
	store  *store.Platform
	node   NodeCaller
	logger *slog.Logger
}

func New(platform *store.Platform, node NodeCaller, logger *slog.Logger) *Worker {
	return &Worker{store: platform, node: node, logger: logger}
}

// RunPass retries migration artifact and transfer cleanup.
func (worker *Worker) RunPass(ctx context.Context) {
	worker.runArtifactPass(ctx)
	items, err := worker.store.ListDataTransferCleanups(ctx, batchSize)
	if err != nil {
		if ctx.Err() == nil {
			worker.logger.Error("list DataTransfer cleanup", "code", "cleanup_queue_unavailable", "error", err)
		}
		return
	}
	cleanBatch(ctx, items, worker.clean)
}

func cleanBatch[T any](ctx context.Context, items []T, clean func(context.Context, T)) {
	semaphore := make(chan struct{}, concurrency)
	var workers sync.WaitGroup
	defer workers.Wait()
	for _, item := range items {
		select {
		case <-ctx.Done():
			return
		case semaphore <- struct{}{}:
		}
		workers.Go(func() {
			defer func() { <-semaphore }()
			clean(ctx, item)
		})
	}
}

func (worker *Worker) clean(ctx context.Context, item store.DataTransferCleanup) {
	if !item.ExpiresAt.Add(domain.DataTransferJournalRetention).After(time.Now().UTC()) {
		if err := worker.store.ExpireDataTransferCleanup(ctx, item.TransferID); err != nil && ctx.Err() == nil {
			worker.logger.Error("expire DataTransfer cleanup", "transfer_id", item.TransferID,
				"code", "cleanup_expiry_failed", "error", err)
		}
		return
	}
	reference := nodeproto.DataTransferRef{TransferID: item.TransferID, OperationID: item.OperationID}
	source := worker.destroy(ctx, item.Source, item.SourceDone, reference)
	destination := worker.destroy(ctx, item.Destination, item.DestinationDone, reference)
	if err := worker.store.RecordDataTransferCleanup(ctx, item.TransferID, item.Attempts,
		source == "", destination == "", cmp.Or(source, destination)); err != nil && ctx.Err() == nil {
		worker.logger.Error("record DataTransfer cleanup", "transfer_id", item.TransferID,
			"code", "cleanup_record_failed", "error", err)
	}
}

func (worker *Worker) destroy(parent context.Context, endpoint domain.DataTransferEndpoint,
	done bool, reference nodeproto.DataTransferRef) string {
	if done || endpoint.Kind != domain.DataTransferEndpointHost {
		return ""
	}
	hostID, err := strconv.ParseInt(endpoint.ID, 10, 64)
	if err != nil || hostID <= 0 {
		return "invalid_transfer_endpoint"
	}
	ctx, cancel := context.WithTimeout(parent, callTimeout)
	defer cancel()
	var response struct{}
	err = worker.node.Call(ctx, domain.HostID(hostID), nodeproto.ProtocolBusinessV1,
		nodeproto.MethodDataTransferDestroy, reference.OperationID, reference, &response)
	if err == nil {
		return ""
	}
	code := "transfer_cleanup_failed"
	if remote, ok := errors.AsType[*nodeclient.RemoteError](err); ok {
		if remote.Code == "not_found" {
			return ""
		}
		code = remote.Code
	} else if nodeclient.IsUnavailable(err) {
		code = "node_unreachable"
	}
	if parent.Err() == nil {
		worker.logger.Warn("remove DataTransfer journal", "transfer_id", reference.TransferID, "host_id", hostID, "code", code, "error", err)
	}
	return code
}
