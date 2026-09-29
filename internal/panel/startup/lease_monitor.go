package startup

import (
	"context"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/panel/store"
)

// LeaseGuard is the process-local write gate for controller ownership. Node
// protocol enforcement remains authoritative; this gate stops new work as
// soon as ownership can no longer be proven.
type LeaseGuard struct {
	mu           sync.RWMutex
	global       error
	hostFailures map[domain.HostID]error
}

// NewLeaseGuard starts with no per-Host failures. Startup reconciliation
// records unreachable Hosts before the HTTP listener opens; the monitor later
// replaces that exact failure set after each complete pass.
func NewLeaseGuard() *LeaseGuard {
	return &LeaseGuard{hostFailures: make(map[domain.HostID]error)}
}

// FailHost closes only the exact Host write gate without retaining transport
// secrets. A later successful monitor pass reopens it.
func (guard *LeaseGuard) FailHost(hostID domain.HostID, err error) {
	if err == nil {
		return
	}
	guard.mu.Lock()
	guard.hostFailures[hostID] = fmt.Errorf("Host %d controller lease is unhealthy: %w", hostID, err)
	guard.mu.Unlock()
}

func (guard *LeaseGuard) fail(err error) {
	guard.mu.Lock()
	guard.global = err
	guard.mu.Unlock()
}

func (guard *LeaseGuard) replaceHostFailures(failures map[domain.HostID]error) {
	guard.mu.Lock()
	guard.global = nil
	guard.hostFailures = failures
	guard.mu.Unlock()
}

// Check reports only platform-wide lease-monitor failures. One unreachable
// Host does not make unrelated local or other-Host writes unavailable.
func (guard *LeaseGuard) Check() error {
	guard.mu.RLock()
	defer guard.mu.RUnlock()
	return guard.global
}

// CheckHost gates work that targets one exact Host.
func (guard *LeaseGuard) CheckHost(hostID domain.HostID) error {
	if hostID <= 0 {
		return fmt.Errorf("controller lease Host is invalid")
	}
	guard.mu.RLock()
	defer guard.mu.RUnlock()
	if guard.global != nil {
		return guard.global
	}
	return guard.hostFailures[hostID]
}

// LeaseMonitor renews enrolled Host leases with bounded per-Host isolation.
type LeaseMonitor struct {
	store  *store.Platform
	leases LeaseAcquirer
	guard  *LeaseGuard
	logger *slog.Logger
	config LeaseMonitorConfig
}

// LeaseMonitorConfig bounds one Host lease pass.
type LeaseMonitorConfig struct {
	Interval       time.Duration
	HostTimeout    time.Duration
	MaxConcurrency int
}

// NewLeaseMonitor constructs the ongoing controller-ownership check.
func NewLeaseMonitor(platform *store.Platform, leases LeaseAcquirer, guard *LeaseGuard,
	logger *slog.Logger, config LeaseMonitorConfig) (*LeaseMonitor, error) {
	if platform == nil || leases == nil || guard == nil || logger == nil ||
		config.Interval < 5*time.Second || config.Interval > time.Minute ||
		config.HostTimeout < time.Second || config.HostTimeout > time.Minute ||
		config.MaxConcurrency < 1 || config.MaxConcurrency > 64 {
		return nil, fmt.Errorf("controller lease monitor configuration is invalid")
	}
	return &LeaseMonitor{store: platform, leases: leases, guard: guard, logger: logger, config: config}, nil
}

// Run keeps platform-wide failures in the global gate and replaces per-Host
// failures after every complete pass.
func (monitor *LeaseMonitor) Run(ctx context.Context) error {
	monitor.runPass(ctx)
	ticker := time.NewTicker(monitor.config.Interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
			monitor.runPass(ctx)
		}
	}
}

func (monitor *LeaseMonitor) runPass(ctx context.Context) {
	if err := monitor.refresh(ctx); err != nil && ctx.Err() == nil {
		monitor.logger.Error("controller lease readiness failed", "error", err)
	}
}

func (monitor *LeaseMonitor) refresh(ctx context.Context) error {
	failures, err := monitor.checkAll(ctx)
	if err != nil {
		if ctx.Err() == nil {
			monitor.guard.fail(err)
		}
		return err
	}
	monitor.guard.replaceHostFailures(failures)
	for hostID, err := range failures {
		monitor.logger.Warn("Host controller lease unavailable", "host_id", hostID, "error", err)
	}
	return nil
}

func (monitor *LeaseMonitor) checkAll(ctx context.Context) (map[domain.HostID]error, error) {
	var hosts []domain.HostID
	for host, err := range monitor.store.EnrolledNodes(ctx, "") {
		if err != nil {
			return nil, fmt.Errorf("list Hosts for controller lease renewal: %w", err)
		}
		hosts = append(hosts, host.ID)
	}
	failures := make(map[domain.HostID]error)
	semaphore := make(chan struct{}, monitor.config.MaxConcurrency)
	var workers sync.WaitGroup
	var failureMu sync.Mutex
	for _, hostID := range hosts {
		select {
		case semaphore <- struct{}{}:
		case <-ctx.Done():
			workers.Wait()
			return nil, ctx.Err()
		}
		workers.Go(func() {
			defer func() { <-semaphore }()
			hostContext, cancel := context.WithTimeout(ctx, monitor.config.HostTimeout)
			defer cancel()
			expiresAt, err := monitor.leases.EnsureControllerLease(hostContext, hostID)
			if err == nil && !expiresAt.After(time.Now().UTC()) {
				err = fmt.Errorf("Node returned an expired lease")
			}
			if err != nil {
				failureMu.Lock()
				failures[hostID] = err
				failureMu.Unlock()
			}
		})
	}
	workers.Wait()
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	return failures, nil
}
