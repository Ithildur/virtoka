// Package startup gates Panel readiness on durable reconciliation and current
// per-Host controller leases.
package startup

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"time"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/panel/dispatch"
	"github.com/Ithildur/virtoka/internal/panel/store"
)

// LeaseAcquirer proves that this exact Panel process controls a Host without
// exposing the lease bearer token.
type LeaseAcquirer interface {
	EnsureControllerLease(context.Context, domain.HostID) (time.Time, error)
}

// Reconciler owns the one-way starting -> reconciling -> ready transition.
type Reconciler struct {
	store      *store.Platform
	dispatcher *dispatch.Dispatcher
	monitor    *LeaseMonitor
	logger     *slog.Logger
}

// New validates the complete startup boundary.
func New(platform *store.Platform, dispatcher *dispatch.Dispatcher, monitor *LeaseMonitor,
	logger *slog.Logger) (*Reconciler, error) {
	if platform == nil || dispatcher == nil || monitor == nil || logger == nil {
		return nil, fmt.Errorf("startup reconciliation dependencies are required")
	}
	return &Reconciler{store: platform, dispatcher: dispatcher, monitor: monitor, logger: logger}, nil
}

// Run acquires every enrolled Host lease, reconciles every in-flight delivery,
// and opens writes only after the store rechecks all invariants.
func (reconciler *Reconciler) Run(ctx context.Context) error {
	if err := reconciler.store.BeginReconciliation(ctx); err != nil {
		return err
	}
	if err := reconciler.monitor.refresh(ctx); err != nil {
		return err
	}
	var after domain.OperationID
	for {
		operations, err := reconciler.store.ListReconciliationOperations(ctx, after, 200)
		if err != nil {
			return err
		}
		for _, operation := range operations {
			if err := reconciler.reconcileOperation(ctx, operation); err != nil {
				detail, _ := json.Marshal(map[string]string{"error_code": "startup_reconcile_incomplete"})
				if stepErr := reconciler.store.AppendOperationStep(ctx, operation.ID, "startup_reconcile", "uncertain", detail); stepErr != nil {
					return fmt.Errorf("record Operation reconciliation failure: %w", stepErr)
				}
				reconciler.logger.Warn("Operation remains locked after startup reconciliation",
					"operation_id", operation.ID, "error", err)
			}
			after = operation.ID
		}
		if len(operations) < 200 {
			break
		}
	}
	return reconciler.store.CompleteReconciliation(ctx)
}

func (reconciler *Reconciler) reconcileOperation(ctx context.Context, operation domain.Operation) error {
	for _, resource := range operation.Resources {
		if resource.Kind != domain.ResourceKindHost {
			continue
		}
		hostID, err := strconv.ParseInt(resource.ID, 10, 64)
		if err != nil || hostID <= 0 {
			return fmt.Errorf("Operation Host resource is invalid")
		}
		if err := reconciler.monitor.guard.CheckHost(domain.HostID(hostID)); err != nil {
			// A failed lease check already proved this Host unavailable. Preserve
			// its locks without spending another RPC deadline on every Operation.
			delivery, readErr := reconciler.store.GetOperationDispatch(ctx, operation.ID)
			if readErr != nil && !errors.Is(readErr, store.ErrNotFound) {
				return readErr
			}
			if readErr == nil && delivery.State == store.OperationDispatchSending {
				_, markErr := reconciler.store.MarkOperationDispatchUncertain(ctx, operation.ID,
					"node_reconcile_unreachable")
				return errors.Join(err, markErr)
			}
			return err
		}
	}
	_, err := reconciler.dispatcher.Run(ctx, operation.ID)
	return err
}
