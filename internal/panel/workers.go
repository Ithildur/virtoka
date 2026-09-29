package panel

import (
	"context"
	"log/slog"
	"time"

	"github.com/Ithildur/virtoka/internal/panel/accounting"
	"github.com/Ithildur/virtoka/internal/panel/metersync"
	"github.com/Ithildur/virtoka/internal/panel/metricsync"
	"github.com/Ithildur/virtoka/internal/panel/nodeclient"
	"github.com/Ithildur/virtoka/internal/panel/notification"
	"github.com/Ithildur/virtoka/internal/panel/reversedns"
	"github.com/Ithildur/virtoka/internal/panel/schedules"
	"github.com/Ithildur/virtoka/internal/panel/store"
	"github.com/Ithildur/virtoka/internal/panel/transfercleanup"
	"github.com/Ithildur/virtoka/internal/panel/usagepull"
)

type runtimeWorker struct {
	name string
	run  func(context.Context) error
}

// These workers can run once restore takeover has finished. The HTTP API
// shares the usage poller and the reverse DNS assignment locks.
func newBackgroundWorkers(platform *store.Platform, nodes *nodeclient.Client, logger *slog.Logger,
	usagePoller *usagepull.Poller, reverseDNSLocks *reversedns.AssignmentLocks) ([]runtimeWorker, error) {
	notifications, err := notification.New(platform, logger)
	if err != nil {
		return nil, err
	}
	const retentionInterval = 5 * time.Minute
	retain := func(ctx context.Context) {
		next := time.Now().UTC().Add(retentionInterval)
		if err := platform.RunRetention(ctx); err != nil && ctx.Err() == nil {
			logger.Error("run platform retention", "code", "retention_pass_failed", "error", err)
		}
		if err := platform.RecordSchedulerWatermark(ctx, "retention", next); err != nil && ctx.Err() == nil {
			logger.Error("record retention watermark", "code", "retention_watermark_failed", "error", err)
		}
	}
	expireRescues := func(ctx context.Context) {
		if err := platform.AdvanceExpiredRescues(ctx, 50); err != nil && ctx.Err() == nil {
			logger.Error("advance rescue expiry", "code", "rescue_expiry_failed", "error", err)
		}
	}
	return []runtimeWorker{
		periodicWorker("Meter source sync", 15*time.Second, metersync.New(platform, nodes, logger).RunPass),
		periodicWorker("Metric sync", metricsync.Interval, metricsync.New(platform, nodes, logger).RunPass),
		periodicWorker("Usage pull", 15*time.Second, usagePoller.RunPass),
		{name: "Usage accounting", run: accounting.New(platform, nodes, logger).Run},
		{name: "Local schedules and backup maintenance", run: schedules.New(platform, nodes, logger).Run},
		periodicWorker("Rescue expiry", 15*time.Second, expireRescues),
		periodicWorker("Retention", retentionInterval, retain),
		periodicWorker("DataTransfer cleanup", time.Minute, transfercleanup.New(platform, nodes, logger).RunPass),
		{name: "Notification delivery", run: notifications.Run},
		periodicWorker("Reverse DNS cleanup", 5*time.Second, reversedns.New(platform, reverseDNSLocks, logger).RunPass),
	}, nil
}

// Start the cadence after the first pass. Slow passes never overlap.
func periodicWorker(name string, interval time.Duration, pass func(context.Context)) runtimeWorker {
	return runtimeWorker{name: name, run: func(ctx context.Context) error {
		var ticks <-chan time.Time
		for ctx.Err() == nil {
			pass(ctx)
			if ticks == nil {
				ticks = time.Tick(interval)
			}
			select {
			case <-ctx.Done():
			case <-ticks:
			}
		}
		return ctx.Err()
	}}
}
