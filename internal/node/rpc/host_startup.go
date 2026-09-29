package rpc

import (
	"context"
	"fmt"
	"runtime"
	"slices"
	"sync"
	"time"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/node/provider"
)

func (server *Server) restoreHostState(ctx context.Context) error {
	emergency, err := server.state.EmergencyPolicy()
	if err != nil {
		return err
	}
	if emergency != nil {
		if err := server.applyEmergencyPolicy(ctx, *emergency.Emergency); err != nil {
			return fmt.Errorf("restore emergency firewall: %w", err)
		}
	}
	applied, exists := server.state.AppliedHostState()
	if !exists {
		return server.state.CompleteOnBoot()
	}
	if server.state.Identity().Profile == domain.NodeProfilePVE {
		return nil
	}
	policies, err := server.restoredNICPolicies(applied.Summary())
	if err != nil {
		return fmt.Errorf("restore committed NIC quota policy: %w", err)
	}
	applied.NICPolicies = policies
	restorer, ok := server.driver.(appliedHostStateRestorer)
	if !ok {
		return fmt.Errorf("Node release cannot restore its committed Host state")
	}
	restoreContext, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	if err := restorer.RestoreAppliedHostState(restoreContext, applied); err != nil {
		return fmt.Errorf("restore committed Host state: %w", err)
	}
	if !server.state.OnBootPending() {
		return nil
	}
	if _, planned := server.state.OnBootQueue(); planned {
		return nil
	}
	guests, err := restorer.OnBootGuests(restoreContext)
	if err != nil {
		return fmt.Errorf("discover onboot guests: %w", err)
	}
	return server.state.PlanOnBoot(guests)
}

// A startup slot covers early Guest boot, not just the short libvirt call.
// The limits are deliberately conservative; no Guest Agent is required.
const (
	onBootGap     = 5 * time.Second
	onBootWindow  = 30 * time.Second
	onBootTimeout = 2 * time.Minute
)

func (server *Server) runOnBoot(ctx context.Context) error {
	return server.runOnBootQueue(ctx, max(1, min(4, runtime.NumCPU()/8)), onBootGap, onBootWindow)
}

func (server *Server) runOnBootQueue(ctx context.Context, concurrency int, gap, window time.Duration) error {
	queue, planned := server.state.OnBootQueue()
	if !planned {
		return nil
	}
	driver, ok := server.driver.(appliedHostStateRestorer)
	if !ok {
		return provider.ErrCapabilityMissing
	}
	// A process restart must not reset the previous batch's boot window.
	var last time.Time
	for _, entry := range queue {
		if entry.StartedAt.After(last) {
			last = entry.StartedAt
		}
		if entry.FinishedAt.After(last) {
			last = entry.FinishedAt
		}
		if entry.Error != "" {
			server.logger.Warn("Host startup item retained", "sequence", entry.Sequence, "domain", entry.Guest.UUID, "state", entry.State, "error", entry.Error)
		}
	}
	if !server.state.OnBootPending() {
		return nil
	}
	if !last.IsZero() && !waitOnBoot(ctx, time.Until(last.Add(window))) {
		return nil
	}
	slots := make(chan struct{}, concurrency)
	var workers sync.WaitGroup
	defer workers.Wait()
	for _, entry := range queue {
		if entry.State != domain.OperationStateQueued {
			continue
		}
		select {
		case slots <- struct{}{}:
		case <-ctx.Done():
			return nil
		}
		if ctx.Err() != nil {
			<-slots
			return nil
		}
		if err := server.startOnBootGuest(ctx, driver, entry.Sequence); err != nil {
			<-slots
			return err
		}
		workers.Go(func() { defer func() { <-slots }(); waitOnBoot(ctx, window) })
		if !waitOnBoot(ctx, gap) {
			return nil
		}
	}
	return nil
}

func waitOnBoot(ctx context.Context, delay time.Duration) bool {
	if delay <= 0 {
		return ctx.Err() == nil
	}
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

func (server *Server) startOnBootGuest(ctx context.Context, driver appliedHostStateRestorer, sequence uint32) error {
	server.policyMu.Lock()
	defer server.policyMu.Unlock()
	if ctx.Err() != nil {
		return nil
	}
	entry, started, err := server.state.BeginOnBoot(sequence)
	if err != nil || !started {
		return err
	}
	outcome, message := domain.OperationStateSucceeded, ""
	excluded, err := server.state.OnBootExclusions()
	if err == nil && slices.Contains(excluded, entry.Guest.Marker) {
		outcome, message = domain.OperationStateCancelled, "migration has not granted local activation"
	} else if err == nil {
		applied, found := server.state.AppliedHostState()
		if !found {
			err = fmt.Errorf("committed Host policy is missing")
		} else {
			applied.NICPolicies, err = server.restoredNICPoliciesLocked(applied.Summary())
			if err == nil {
				startContext, cancel := context.WithTimeout(ctx, onBootTimeout)
				err = driver.StartOnBootGuest(startContext, entry.Guest, applied)
				cancel()
			}
		}
	}
	if err != nil {
		outcome, message = domain.OperationStateUncertain, err.Error()
		if providerMutationRejected(err) {
			outcome = domain.OperationStateFailed
		}
	}
	if persistErr := server.state.FinishOnBoot(sequence, outcome, message); persistErr != nil {
		return persistErr
	}
	server.logger.Info("Host startup item finished", "sequence", sequence, "domain", entry.Guest.UUID, "state", outcome, "error", message)
	return nil
}
