package dispatch

import (
	"cmp"
	"context"
	"fmt"
	"log/slog"
	"slices"
	"sync"
	"time"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/panel/store"
)

// SchedulerConfig is explicit bounded concurrency. Limits delay durable work;
// they never change an Operation to failed.
type SchedulerConfig struct {
	Global        int
	PerProvider   int
	PerHost       int
	PerMethod     map[domain.OperationType]int
	PerHostMethod map[domain.OperationType]int
	PollEvery     time.Duration
	ScanLimit     int
	Writable      func(context.Context) error
	HostWritable  func(domain.HostID) error
}

// DispatchQueue is the sole durable read required by the scheduler.
type DispatchQueue interface {
	ListDispatchWork(context.Context, []domain.OperationType, store.DispatchCursor, int) (store.DispatchPage, error)
	QuarantineDispatchInvariant(context.Context, store.DispatchInvariant) error
}

// OperationRunner advances one durable Operation without owning scheduling.
type OperationRunner interface {
	Run(context.Context, domain.OperationID) (domain.Operation, error)
	Types() []domain.OperationType
}

// Scheduler fairly advances durable work without per-Server goroutines.
type Scheduler struct {
	store      DispatchQueue
	dispatcher OperationRunner
	logger     *slog.Logger
	config     SchedulerConfig

	mu             sync.Mutex
	active         map[domain.OperationID]store.DispatchWork
	providerCursor int
	scanCursor     store.DispatchCursor
	workers        sync.WaitGroup
	turns          map[domain.OperationID]dispatchTurn
	sequence       uint64
	scan           uint64
}

type dispatchTurn struct {
	order uint64
	scan  uint64
}

// NewScheduler validates all limits up front.
func NewScheduler(platform DispatchQueue, dispatcher OperationRunner, logger *slog.Logger, config SchedulerConfig) (*Scheduler, error) {
	if platform == nil || dispatcher == nil || logger == nil || config.Global < 1 || config.Global > 256 ||
		config.PerProvider < 1 || config.PerProvider > config.Global || config.PerHost < 1 ||
		config.PerHost > config.PerProvider || config.PollEvery < 250*time.Millisecond ||
		config.PollEvery > time.Minute || config.ScanLimit < config.Global || config.ScanLimit > 4096 {
		return nil, fmt.Errorf("Operation scheduler configuration is invalid")
	}
	for _, limit := range config.PerMethod {
		if limit < 1 || limit > config.Global {
			return nil, fmt.Errorf("Operation method concurrency limit is invalid")
		}
	}
	for _, limit := range config.PerHostMethod {
		if limit < 1 || limit > config.PerHost {
			return nil, fmt.Errorf("Host Operation method concurrency limit is invalid")
		}
	}
	return &Scheduler{
		store: platform, dispatcher: dispatcher, logger: logger, config: config,
		active: make(map[domain.OperationID]store.DispatchWork),
		turns:  make(map[domain.OperationID]dispatchTurn), scan: 1,
	}, nil
}

// Run polls one bounded durable queue until shutdown.
func (scheduler *Scheduler) Run(ctx context.Context) error {
	ticker := time.NewTicker(scheduler.config.PollEvery)
	defer ticker.Stop()
	for {
		if err := scheduler.schedule(ctx); err != nil && ctx.Err() == nil {
			scheduler.logger.Error("scan durable Operation queue", "error", err)
		}
		select {
		case <-ctx.Done():
			scheduler.workers.Wait()
			return ctx.Err()
		case <-ticker.C:
		}
	}
}

func (scheduler *Scheduler) schedule(ctx context.Context) error {
	if scheduler.config.Writable != nil && scheduler.config.Writable(ctx) != nil {
		return nil
	}
	page, err := scheduler.store.ListDispatchWork(ctx, scheduler.dispatcher.Types(), scheduler.scanCursor, scheduler.config.ScanLimit)
	if err != nil {
		return err
	}
	for _, invariant := range page.Invariants {
		if err := scheduler.store.QuarantineDispatchInvariant(ctx, invariant); err != nil {
			return fmt.Errorf("quarantine Operation %s dispatch invariant: %w", invariant.OperationID, err)
		}
		scheduler.logger.Error("quarantined invalid durable Operation",
			"operation_id", invariant.OperationID,
			"operation_type", invariant.Type,
			"operation_state", invariant.State,
			"reason", invariant.Reason,
		)
	}
	scheduler.scanCursor = page.Next
	scheduler.observeScan(page)
	work := scheduler.fair(page.Work)
	scheduler.mu.Lock()
	defer scheduler.mu.Unlock()
	providerCount := make(map[domain.ProviderID]int)
	hostCount := make(map[domain.HostID]int)
	methodCount := make(map[domain.OperationType]int)
	hostMethodCount := make(map[hostMethod]int)
	account := func(item store.DispatchWork) {
		for _, providerID := range item.ProviderIDs {
			providerCount[providerID]++
		}
		for _, hostID := range item.HostIDs {
			hostCount[hostID]++
			hostMethodCount[hostMethod{hostID, item.Type, item.TenantNICPolicy}]++
		}
		methodCount[item.Type]++
	}
	available := func(item store.DispatchWork) bool {
		for _, providerID := range item.ProviderIDs {
			if providerCount[providerID] >= scheduler.config.PerProvider {
				return false
			}
		}
		for _, hostID := range item.HostIDs {
			if hostCount[hostID] >= scheduler.config.PerHost ||
				scheduler.config.HostWritable != nil && scheduler.config.HostWritable(hostID) != nil {
				return false
			}
			if limit := scheduler.config.PerHostMethod[item.Type]; limit > 0 &&
				hostMethodCount[hostMethod{hostID, item.Type, item.TenantNICPolicy}] >= limit {
				return false
			}
		}
		return true
	}
	for _, active := range scheduler.active {
		account(active)
	}
	for _, item := range work {
		if len(scheduler.active) >= scheduler.config.Global {
			break
		}
		if _, exists := scheduler.active[item.OperationID]; exists || !available(item) {
			continue
		}
		if limit := scheduler.config.PerMethod[item.Type]; limit > 0 && methodCount[item.Type] >= limit {
			continue
		}
		scheduler.active[item.OperationID] = item
		scheduler.sequence++
		turn := scheduler.turns[item.OperationID]
		turn.order = scheduler.sequence
		scheduler.turns[item.OperationID] = turn
		account(item)
		scheduler.workers.Go(func() { scheduler.runOne(ctx, item) })
	}
	return nil
}

// observeScan drops scheduling history only after a complete durable scan.
// Creation order alone would let old running tasks monopolize every pass.
func (scheduler *Scheduler) observeScan(page store.DispatchPage) {
	for _, item := range page.Work {
		turn := scheduler.turns[item.OperationID]
		turn.scan = scheduler.scan
		scheduler.turns[item.OperationID] = turn
	}
	if page.Next.OperationID != "" {
		return
	}
	for id, turn := range scheduler.turns {
		if turn.scan != scheduler.scan {
			delete(scheduler.turns, id)
		}
	}
	scheduler.scan++
}

type hostMethod struct {
	hostID          domain.HostID
	operation       domain.OperationType
	tenantNICPolicy bool
}

func (scheduler *Scheduler) runOne(ctx context.Context, item store.DispatchWork) {
	_, err := scheduler.dispatcher.Run(ctx, item.OperationID)
	if err != nil && ctx.Err() == nil {
		scheduler.logger.Warn("advance durable Operation", "operation_id", item.OperationID, "error", err)
	}
	scheduler.mu.Lock()
	delete(scheduler.active, item.OperationID)
	scheduler.mu.Unlock()
}

func (scheduler *Scheduler) fair(work []store.DispatchWork) []store.DispatchWork {
	if len(work) < 2 {
		return work
	}
	byProvider := make(map[domain.ProviderID][]store.DispatchWork)
	providers := make([]domain.ProviderID, 0)
	for _, item := range work {
		// Fair ordering uses one canonical queue; admission charges every
		// Provider and Host touched by the operation.
		providerID := item.ProviderIDs[0]
		if _, exists := byProvider[providerID]; !exists {
			providers = append(providers, providerID)
		}
		byProvider[providerID] = append(byProvider[providerID], item)
	}
	for _, queue := range byProvider {
		slices.SortStableFunc(queue, func(a, b store.DispatchWork) int {
			return cmp.Compare(scheduler.turns[a.OperationID].order, scheduler.turns[b.OperationID].order)
		})
	}
	slices.Sort(providers)
	scheduler.mu.Lock()
	start := scheduler.providerCursor % len(providers)
	scheduler.providerCursor = (scheduler.providerCursor + 1) % len(providers)
	scheduler.mu.Unlock()
	ordered := make([]store.DispatchWork, 0, len(work))
	for remaining := len(work); remaining > 0; {
		for offset := 0; offset < len(providers); offset++ {
			providerID := providers[(start+offset)%len(providers)]
			queue := byProvider[providerID]
			if len(queue) == 0 {
				continue
			}
			ordered = append(ordered, queue[0])
			byProvider[providerID] = queue[1:]
			remaining--
		}
	}
	return ordered
}
