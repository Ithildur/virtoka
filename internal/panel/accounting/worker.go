// Package accounting advances durable Usage Cycles without a generic cron or
// per-Server goroutine model.
package accounting

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/nodeproto"
	"github.com/Ithildur/virtoka/internal/panel/nodeclient"
	"github.com/Ithildur/virtoka/internal/panel/store"
)

// Node is the single typed boundary needed to schedule accounting samples.
type Node interface {
	PlanMeterBoundary(context.Context, domain.HostID, nodeproto.MeterBoundaryPlanRequest) error
}

const (
	interval       = 30 * time.Second
	planningWindow = 32 * 24 * time.Hour
	closeDelay     = 2 * time.Minute
	maximumHostAge = 2 * time.Minute
	batchSize      = 200
)

// Worker catches up cycles and plans Node-local counter boundaries.
type Worker struct {
	store  *store.Platform
	node   Node
	logger *slog.Logger
}

// New constructs the usage cycle worker.
func New(platform *store.Platform, node Node, logger *slog.Logger) *Worker {
	return &Worker{store: platform, node: node, logger: logger}
}

// Run advances cycles immediately and on each tick. At most one batch of
// Node plans is in flight, independently of cycle settlement.
func (worker *Worker) Run(ctx context.Context) error {
	var planning <-chan error
	defer func() {
		if planning != nil {
			<-planning
		}
	}()
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		planning = worker.runPass(ctx, planning)
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
}

func (worker *Worker) runPass(ctx context.Context, planning <-chan error) <-chan error {
	now := time.Now().UTC()
	var passErrors []error
	if _, err := worker.store.EnsureUsageCycles(ctx, now, batchSize); err != nil {
		passErrors = append(passErrors, fmt.Errorf("ensure Usage Cycles: %w", err))
	}
	select {
	case err := <-planning:
		if err != nil {
			passErrors = append(passErrors, err)
		}
		planning = nil
	default:
	}
	if planning == nil {
		// Claim while the current cycle still owns the quota. Node acknowledgement
		// can arrive after this pass closes the cycle.
		lease := 2 * interval
		plans, err := worker.store.ClaimMeterBoundaryPlans(ctx, now.Add(-closeDelay),
			now.Add(planningWindow), lease, batchSize*8)
		if err != nil {
			passErrors = append(passErrors, fmt.Errorf("claim Meter boundaries: %w", err))
		} else if len(plans) > 0 {
			done := make(chan error, 1)
			planning = done
			go func() {
				batch, cancel := context.WithTimeout(ctx, lease)
				defer cancel()
				done <- worker.dispatchBoundaryPlans(batch, plans)
			}()
		}
	}
	// A newly opened historical period can already be due, even in a partial batch.
	limit := batchSize
	for ctx.Err() == nil {
		closed, err := worker.store.CloseDueUsageCycles(ctx, now, limit)
		if err != nil {
			passErrors = append(passErrors, fmt.Errorf("close Usage Cycles: %w", err))
		}
		opened, err := worker.store.EnsureUsageCycles(ctx, now, limit)
		if err != nil {
			passErrors = append(passErrors, fmt.Errorf("ensure next Usage Cycles: %w", err))
		}
		ready, err := worker.store.ReconcileDueUsageCycles(ctx, now.Add(-closeDelay), limit)
		if err != nil {
			passErrors = append(passErrors, fmt.Errorf("reconcile Usage Cycles: %w", err))
		}
		finalized, err := worker.store.FinalizeReadyUsageCycles(ctx, now, maximumHostAge, limit)
		if err != nil {
			passErrors = append(passErrors, fmt.Errorf("finalize Usage Cycles: %w", err))
		}
		if opened == 0 && max(closed, ready, finalized) < limit || len(passErrors) != 0 {
			break
		}
	}
	if err := errors.Join(passErrors...); err != nil && ctx.Err() == nil {
		worker.logger.Error("advance Usage Cycles", "code", "usage_cycle_advance_failed", "error", err)
	}
	if err := worker.store.RecordSchedulerWatermark(ctx, "usage_cycle", now.Add(interval)); err != nil && ctx.Err() == nil {
		worker.logger.Error("record Usage Cycle watermark", "code", "scheduler_watermark_failed", "error", err)
	}
	return planning
}

func (worker *Worker) dispatchBoundaryPlans(ctx context.Context, plans []store.MeterBoundaryPlan) error {
	unavailable := make(map[domain.HostID]bool)
	var planErrors []error
	for _, plan := range plans {
		if ctx.Err() != nil {
			break
		}
		if unavailable[plan.HostID] {
			continue
		}
		planned, err := worker.planBoundary(ctx, plan)
		switch {
		case err != nil:
			planErrors = append(planErrors, fmt.Errorf("plan Meter boundary for cycle %s: %w", plan.CycleID, err))
		case !planned:
			unavailable[plan.HostID] = true
		default:
			if err := worker.store.MarkMeterBoundaryPlanned(ctx, plan); err != nil && ctx.Err() == nil {
				planErrors = append(planErrors, fmt.Errorf("commit Meter boundary plan for cycle %s: %w", plan.CycleID, err))
			}
		}
	}
	return errors.Join(planErrors...)
}

func (worker *Worker) planBoundary(ctx context.Context, plan store.MeterBoundaryPlan) (bool, error) {
	err := worker.node.PlanMeterBoundary(ctx, plan.HostID, nodeproto.MeterBoundaryPlanRequest{
		InstallationID: plan.InstallationID, SourceIDs: plan.SourceIDs, BoundaryAt: plan.BoundaryAt,
		Quota: plan.Quota,
	})
	if nodeclient.IsUnavailable(err) {
		worker.logger.Debug("Meter boundary plan deferred", "host_id", plan.HostID)
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, nil
}
