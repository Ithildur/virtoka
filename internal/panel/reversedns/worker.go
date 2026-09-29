package reversedns

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/panel/store"
)

const (
	lease       = 45 * time.Second
	retryAfter  = time.Minute
	concurrency = 4
	batchSize   = 50
)

// Worker removes PTR records for released addresses before IPAM may reuse them.
type Worker struct {
	store  *store.Platform
	locks  *AssignmentLocks
	logger *slog.Logger
}

// New constructs the production RFC 2136 cleanup worker.
func New(platform *store.Platform, locks *AssignmentLocks, logger *slog.Logger) *Worker {
	return &Worker{store: platform, locks: locks, logger: logger}
}

// RunPass processes a bounded batch of pending PTR removals.
func (worker *Worker) RunPass(ctx context.Context) {
	remaining := batchSize
	for remaining > 0 && ctx.Err() == nil {
		batch := min(concurrency, remaining)
		items := make([]domain.ReverseDNSRevocation, 0, batch)
		for range batch {
			item, found, err := worker.store.ClaimReverseDNSRevocation(ctx, lease)
			if err != nil {
				if ctx.Err() == nil {
					worker.logger.Error("claim reverse DNS revocation",
						"code", "reverse_dns_revocation_claim_failed", "error", err)
				}
				return
			}
			if !found {
				break
			}
			items = append(items, item)
		}
		if len(items) == 0 {
			return
		}
		var wait sync.WaitGroup
		for _, item := range items {
			wait.Go(func() { worker.revoke(ctx, item) })
		}
		wait.Wait()
		remaining -= len(items)
	}
}

func (worker *Worker) revoke(ctx context.Context, item domain.ReverseDNSRevocation) {
	release, err := worker.locks.Acquire(ctx, item.AssignmentID)
	if err != nil {
		return
	}
	defer release()
	current, err := worker.store.GetReverseDNSRevocation(ctx, item.AssignmentID)
	if err != nil {
		if ctx.Err() == nil {
			worker.logger.Error("read reverse DNS revocation", "assignment_id", item.AssignmentID, "error", err)
		}
		return
	}
	if current.State != domain.ReverseDNSApplying || current.AttemptCount != item.AttemptCount {
		return
	}
	runtime, runtimeErr := worker.store.GetReverseDNSRuntime(ctx, item.ProviderID)
	errorCode := "credential_unavailable"
	updateErr := runtimeErr
	if runtimeErr == nil {
		updateErr = (RFC2136{}).DeletePTR(ctx, runtime, item.Address)
		clear(runtime.Secret)
		errorCode = "delete_failed"
	}
	finalizeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	_, err = worker.store.CompleteReverseDNSRevocation(finalizeCtx, item.AssignmentID,
		item.AttemptCount, updateErr == nil, errorCode, retryAfter)
	if err != nil {
		worker.logger.Error("complete reverse DNS revocation",
			"code", "reverse_dns_revocation_complete_failed",
			"assignment_id", item.AssignmentID, "attempt", item.AttemptCount, "error", err)
		return
	}
	if updateErr != nil && ctx.Err() == nil {
		worker.logger.Warn("reverse DNS revocation deferred",
			"code", errorCode, "assignment_id", item.AssignmentID,
			"attempt", item.AttemptCount, "error", updateErr)
	}
}
