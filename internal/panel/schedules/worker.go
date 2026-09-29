// Package schedules publishes local authorizations, imports Node receipts and
// advances controller-owned maintenance policies.
package schedules

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/nodeproto"
	"github.com/Ithildur/virtoka/internal/panel/store"
)

const (
	policyInterval = 5 * time.Minute
	batchSize      = 200
)

// Worker synchronizes desired schedules and independently identified occurrences.
type Worker struct {
	store   *store.Platform
	logger  *slog.Logger
	nodes   Caller
	cursors sync.Map
}

// Caller carries typed requests to the current trusted Node installation.
type Caller interface {
	Call(context.Context, domain.HostID, nodeproto.Protocol, nodeproto.Method, domain.OperationID, any, any) error
}

// New constructs the backup scheduler.
func New(platform *store.Platform, nodes Caller, logger *slog.Logger) *Worker {
	return &Worker{store: platform, nodes: nodes, logger: logger}
}

// Run executes one pass immediately and then at the fixed cadence.
func (worker *Worker) Run(ctx context.Context) error {
	worker.runPass(ctx)
	worker.syncNodes(ctx)
	ticker := time.NewTicker(15 * time.Second)
	defer ticker.Stop()
	nextPolicy := time.Now().Add(policyInterval)
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
			if !time.Now().Before(nextPolicy) {
				worker.runPass(ctx)
				nextPolicy = time.Now().Add(policyInterval)
			}
			worker.syncNodes(ctx)
		}
	}
}

func (worker *Worker) runPass(ctx context.Context) {
	now := time.Now().UTC()
	if err := worker.store.RefreshBackupSchedules(ctx); err != nil && ctx.Err() == nil {
		worker.logger.Error("refresh local backup authorizations", "error", err)
	}
	if err := worker.store.ScheduleDueBackups(ctx, now, batchSize); err != nil && ctx.Err() == nil {
		worker.logger.Error("schedule Backup Policy", "code", "backup_policy_schedule_failed", "error", err)
	}
	if err := worker.store.ScheduleBackupHealthChecks(ctx, now, batchSize); err != nil && ctx.Err() == nil {
		worker.logger.Error("schedule Backup health checks", "code", "backup_health_schedule_failed", "error", err)
	}
	if err := worker.store.ScheduleBackupRetention(ctx, now, batchSize); err != nil && ctx.Err() == nil {
		worker.logger.Error("schedule Backup retention", "code", "backup_retention_schedule_failed", "error", err)
	}
	if err := worker.store.RecordSchedulerWatermark(ctx, "backup_policy", now.Add(policyInterval)); err != nil && ctx.Err() == nil {
		worker.logger.Error("record Backup Policy watermark", "code", "scheduler_watermark_failed", "error", err)
	}
}

func (worker *Worker) syncNodes(ctx context.Context) {
	slots := make(chan struct{}, 16)
	var work sync.WaitGroup
	defer work.Wait()
	for host, err := range worker.store.EnrolledNodes(ctx, domain.CapabilityLocalSchedules) {
		if err != nil {
			worker.logger.Error("list local schedule hosts", "error", err)
			return
		}
		select {
		case slots <- struct{}{}:
		case <-ctx.Done():
			return
		}
		work.Go(func() {
			defer func() { <-slots }()
			callCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
			defer cancel()
			if err := worker.syncHost(callCtx, host); err != nil && ctx.Err() == nil {
				worker.logger.Warn("synchronize local schedules", "host_id", host.ID, "error", err)
			}
		})
	}
}

func (worker *Worker) syncHost(ctx context.Context, host store.NodeTarget) error {
	cursor, _ := worker.cursors.Load(host.ID)
	after, _ := cursor.(domain.OperationID)
	var page nodeproto.ScheduleReceiptPage
	if err := worker.nodes.Call(ctx, host.ID, nodeproto.ProtocolBusinessV1, nodeproto.MethodScheduleReceipts, "", nodeproto.ScheduleReceipts{After: after, Limit: 128}, &page); err != nil {
		return err
	}
	ack := make([]domain.OperationID, 0, len(page.Runs))
	for _, run := range page.Runs {
		if err := worker.store.ImportScheduledRun(ctx, host.ID, host.InstallationID, run); err != nil {
			worker.logger.Error("import local schedule receipt", "host_id", host.ID, "operation_id", run.Operation.OperationID, "error", err)
		} else if run.Operation.State.Terminal() {
			ack = append(ack, run.Operation.OperationID)
		}
	}
	worker.cursors.Store(host.ID, page.Next)
	if len(ack) > 0 {
		var response nodeproto.ScheduleReceiptPage
		if err := worker.nodes.Call(ctx, host.ID, nodeproto.ProtocolBusinessV1, nodeproto.MethodScheduleReceipts, "", nodeproto.ScheduleReceipts{Acknowledge: ack, Limit: 1}, &response); err != nil {
			return err
		}
	}
	generation, err := worker.store.NodeScheduleGeneration(ctx, host.ID, host.InstallationID)
	if err != nil || generation == 0 {
		return err
	}
	if generation == page.Generation {
		return worker.store.AcknowledgeNodeSchedules(ctx, host.ID,
			nodeproto.ScheduleSync{InstallationID: host.InstallationID, Generation: generation},
			nodeproto.ScheduleStatus{Generation: generation, ActiveRevisions: page.ActiveRevisions})
	}
	request, err := worker.store.NodeSchedules(ctx, host.ID)
	if err != nil {
		return err
	}
	defer func() {
		for _, plan := range request.Schedules {
			clear(plan.Payload)
		}
	}()
	var status nodeproto.ScheduleStatus
	if err := worker.nodes.Call(ctx, host.ID, nodeproto.ProtocolBusinessV1, nodeproto.MethodScheduleSync, "", request, &status); err != nil {
		return err
	}
	return worker.store.AcknowledgeNodeSchedules(ctx, host.ID, request, status)
}
