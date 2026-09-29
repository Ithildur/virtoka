// Package metricsync collects graph observations independently of usage metering.
package metricsync

import (
	"context"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/nodeproto"
	"github.com/Ithildur/virtoka/internal/panel/store"
)

// Caller is the fixed Node RPC boundary used for graph observations.
type Caller interface {
	Call(context.Context, domain.HostID, nodeproto.Protocol, nodeproto.Method, domain.OperationID, any, any) error
}

const (
	// Interval is the cadence of graph snapshots.
	Interval       = time.Minute
	hostTimeout    = 2 * time.Minute
	maxConcurrency = 16
)

// Poller owns one durable, bounded metrics scheduler domain.
type Poller struct {
	store  *store.Platform
	nodes  Caller
	logger *slog.Logger
}

// New constructs the metric poller.
func New(platform *store.Platform, nodes Caller, logger *slog.Logger) *Poller {
	return &Poller{store: platform, nodes: nodes, logger: logger}
}

// RunPass collects graph snapshots for enrolled hosts.
func (poller *Poller) RunPass(ctx context.Context) {
	next := time.Now().UTC().Add(Interval)
	if err := poller.pollHosts(ctx); err != nil {
		if ctx.Err() == nil {
			poller.logger.Error("list metric Hosts", "code", "metric_host_list_failed", "error", err)
		}
		return
	}
	if err := poller.store.RecordSchedulerWatermark(ctx, "metrics", next); err != nil && ctx.Err() == nil {
		poller.logger.Warn("record metric watermark", "code", "scheduler_watermark_failed", "error", err)
	}
}

func (poller *Poller) pollHosts(ctx context.Context) error {
	semaphore := make(chan struct{}, maxConcurrency)
	var workers sync.WaitGroup
	defer workers.Wait()
	for host, err := range poller.store.EnrolledNodes(ctx, domain.CapabilityMetricsRead) {
		if err != nil {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case semaphore <- struct{}{}:
		}
		workers.Go(func() {
			defer func() { <-semaphore }()
			poller.pollHost(ctx, host)
		})
	}
	return nil
}

func (poller *Poller) pollHost(ctx context.Context, host store.NodeTarget) {
	hostCtx, cancel := context.WithTimeout(ctx, hostTimeout)
	defer cancel()

	if code, syncErr := poller.collect(hostCtx, host); syncErr != nil && ctx.Err() == nil {
		poller.logger.Warn("metric sync incomplete", "host_id", host.ID, "code", code, "error", syncErr)
	}
}

func (poller *Poller) collect(ctx context.Context, host store.NodeTarget) (string, error) {
	bindings, err := poller.store.HostBindings(ctx, host.ID)
	if err != nil {
		return "metric_bindings_unavailable", err
	}
	var snapshot nodeproto.MetricsResponse
	if err := poller.nodes.Call(ctx, host.ID, nodeproto.ProtocolBusinessV1,
		nodeproto.MethodMetricsGet, "", nodeproto.MetricsRequest{}, &snapshot); err != nil {
		return "metric_node_unavailable", err
	}
	if snapshot.Profile != host.Profile {
		return "metric_snapshot_invalid", fmt.Errorf("metric snapshot profile %q differs from Host profile %q", snapshot.Profile, host.Profile)
	}
	if err := poller.store.RecordMetricSnapshot(ctx, host.ProviderID, host.ID, host.InstallationID, bindings, snapshot); err != nil {
		return "metric_snapshot_rejected", err
	}
	return "", nil
}
