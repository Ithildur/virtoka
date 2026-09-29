// Package metersync reconciles platform NIC intent with Node-owned
// counter source epochs.
package metersync

import (
	"context"
	"crypto/sha256"
	"encoding/json/v2"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"sync"
	"time"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/nodeproto"
	"github.com/Ithildur/virtoka/internal/panel/nodeclient"
	"github.com/Ithildur/virtoka/internal/panel/store"
)

// Node is the typed Meter source control surface.
type Node interface {
	EnsureMeterSources(context.Context, domain.HostID, nodeproto.MeterSourceEnsureRequest) (nodeproto.MeterSourceEnsureResponse, error)
	ListMeterSources(context.Context, domain.HostID, string) (nodeproto.MeterSourceListResponse, error)
	AcknowledgeMeterSources(context.Context, domain.HostID, nodeproto.MeterSourceAcknowledgeRequest) error
	StopMeterSource(context.Context, domain.HostID, nodeproto.MeterSourceStopRequest) (nodeproto.MeterSourceState, error)
}

const (
	hostTimeout    = 2 * time.Minute
	maxConcurrency = 16
)

// Poller owns one non-overlapping source reconciliation pass.
type Poller struct {
	store    *store.Platform
	node     Node
	logger   *slog.Logger
	verified map[domain.HostID]*verifiedTargets
}

type verifiedTargets struct {
	keys map[domain.ServerID][sha256.Size]byte
	next int
}

// New constructs a bounded source poller.
func New(platform *store.Platform, node Node, logger *slog.Logger) *Poller {
	return &Poller{store: platform, node: node, logger: logger}
}

// RunPass reconciles meter sources on enrolled hosts.
func (poller *Poller) RunPass(ctx context.Context) {
	if err := poller.syncAll(ctx); err != nil && ctx.Err() == nil {
		poller.logger.Error("Meter source sync pass failed", "code", "meter_source_sync_failed", "error", err)
	}
}

func (poller *Poller) syncAll(ctx context.Context) error {
	previous := poller.verified
	poller.verified = make(map[domain.HostID]*verifiedTargets)
	semaphore := make(chan struct{}, maxConcurrency)
	var workers sync.WaitGroup
	defer workers.Wait()
	for host, err := range poller.store.EnrolledNodes(ctx, domain.CapabilityMeterRead) {
		if err != nil {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case semaphore <- struct{}{}:
		}
		verified := &verifiedTargets{keys: make(map[domain.ServerID][sha256.Size]byte)}
		poller.verified[host.ID] = verified
		workers.Go(func() {
			defer func() { <-semaphore }()
			hostContext, cancel := context.WithTimeout(ctx, hostTimeout)
			defer cancel()
			if err := poller.syncHost(hostContext, host, previous[host.ID], verified); err != nil && ctx.Err() == nil {
				if nodeclient.IsUnavailable(err) {
					poller.logger.Debug("Meter source sync deferred", "host_id", host.ID)
					return
				}
				poller.logger.Warn("Meter source sync incomplete", "host_id", host.ID,
					"code", "meter_source_sync_failed", "error", err)
			}
		})
	}
	return ctx.Err()
}

// syncHost reconciles local source history, stale sources, stopped Servers,
// and live NIC mappings for one authenticated Node installation.
func (poller *Poller) syncHost(ctx context.Context, host store.NodeTarget, previous, verified *verifiedTargets) error {
	if previous == nil {
		previous = &verifiedTargets{}
	}
	verified.next = previous.next
	local, err := poller.node.ListMeterSources(ctx, host.ID, host.InstallationID)
	if err != nil {
		return err
	}
	acknowledged := make([]domain.MeterSourceID, 0)
	active := make(map[domain.ServerID][]nodeproto.MeterSourceState)
	for _, source := range local.Sources {
		if source.EndedAt == nil {
			active[source.ServerID] = append(active[source.ServerID], source)
			continue
		}
		ready, err := poller.finishSource(ctx, host, source)
		if err != nil && !errors.Is(err, store.ErrConflict) {
			return err
		}
		if ready {
			acknowledged = append(acknowledged, source.SourceID)
		}
	}
	if err := poller.store.RegisterHostMeterSources(ctx, host.ID, host.InstallationID, active); err != nil {
		return err
	}
	quotas := make(map[string]nodeproto.MeterQuotaState, len(local.Quotas))
	for _, quota := range local.Quotas {
		if quota.BindingGeneration >= quotas[quota.CycleID].BindingGeneration {
			quotas[quota.CycleID] = quota
		}
	}
	if err := poller.acknowledgeSources(ctx, host, acknowledged); err != nil {
		return err
	}
	if _, err := poller.store.SyncNodeQuotaStates(ctx, host.ID, host.InstallationID, local.Quotas); err != nil {
		return err
	}
	targets, err := poller.store.ListHostMeterTargets(ctx, host.ID)
	if err != nil {
		return err
	}
	owners := make(map[domain.NICID]domain.ServerID)
	for _, target := range targets {
		for _, nic := range target.Map.NICs {
			owners[nic.NICID] = target.Map.Target.ServerID
		}
	}
	var failures []error
	for serverID, sources := range active {
		kept := sources[:0]
		for _, source := range sources {
			if owners[source.NICID] == serverID {
				kept = append(kept, source)
				continue
			}
			if err := poller.stopSource(ctx, host, source, domain.CounterBoundaryInterface); err != nil {
				failures = append(failures, fmt.Errorf("stop Meter source %s: %w", source.SourceID, err))
				if ctx.Err() != nil || nodeclient.IsUnavailable(err) {
					return errors.Join(failures...)
				}
			}
		}
		active[serverID] = kept
	}
	// Resume after the last attempted Server if a slow Host consumed its deadline.
	for offset := range targets {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		index := (previous.next + offset) % len(targets)
		target := targets[index]
		// Existing Node sources keep sampling during mutations. A replacement
		// epoch must wait until the operation releases its Server lock and the
		// Provider has reached a stable post-operation state.
		if target.StartBlocked {
			continue
		}
		id := target.Map.Target.ServerID
		sources := active[id]
		key, stable := pveTargetKey(target, sources, quotas)
		if last, ok := previous.keys[id]; stable && ok && last == key {
			verified.keys[id] = key
			continue
		}
		verified.next = index + 1
		unchanged, err := poller.syncTarget(ctx, host, target, sources)
		if err != nil {
			failures = append(failures, fmt.Errorf("sync Server %s Meter sources: %w", target.Map.Target.ServerID, err))
			if ctx.Err() != nil || nodeclient.IsUnavailable(err) {
				return errors.Join(failures...)
			}
		} else if stable && unchanged {
			verified.keys[id] = key
		}
	}
	verified.next = 0
	return errors.Join(failures...)
}

// Only reuse a successful PVE check while fresh Host observations agree with
// the Node's active epochs. A changed configuration revision, Binding, plan
// or source goes through the Driver again. The Node still samples every link.
func pveTargetKey(target store.HostMeterTarget, sources []nodeproto.MeterSourceState, quotas map[string]nodeproto.MeterQuotaState) ([sha256.Size]byte, bool) {
	var zero [sha256.Size]byte
	if target.Map.Target.PVE == nil {
		return zero, false
	}
	switch target.Power {
	case domain.PowerStateStopped:
		if len(sources) != 0 {
			return zero, false
		}
	case domain.PowerStateRunning:
		if len(sources) != len(target.Map.NICs) {
			return zero, false
		}
		if plan := target.Quota; plan != nil {
			quota, ok := quotas[plan.CycleID]
			if !ok || quota.ServerID != target.Map.Target.ServerID || quota.BindingGeneration != target.Map.BindingGeneration ||
				quota.IncludedBytes != plan.IncludedBytes || quota.ErrorCode != "" {
				return zero, false
			}
			var counted uint8
			for _, nic := range plan.NICs {
				if nic.CountsTowardAllowance {
					counted++
				}
			}
			if quota.ActiveSources != counted {
				return zero, false
			}
		}
	default:
		return zero, false
	}
	if target.Quota != nil {
		// Carry is a seed for first installation, never a live plan revision.
		plan := *target.Quota
		plan.CarryIngressBytes, plan.CarryEgressBytes = 0, 0
		target.Quota = &plan
	}
	raw, err := json.Marshal(struct {
		Target  store.HostMeterTarget
		Sources []nodeproto.MeterSourceState
	}{target, sources})
	if err != nil {
		return zero, false
	}
	return sha256.Sum256(raw), true
}

func (poller *Poller) syncTarget(ctx context.Context, host store.NodeTarget, target store.HostMeterTarget,
	active []nodeproto.MeterSourceState) (bool, error) {
	target.Map.IncludePaused = true
	result, err := poller.node.EnsureMeterSources(ctx, host.ID, nodeproto.MeterSourceEnsureRequest{
		InstallationID: host.InstallationID, Map: target.Map, Quota: target.Quota,
	})
	if err != nil {
		return false, err
	}
	if !result.Running {
		for _, source := range active {
			if err := poller.stopSource(ctx, host, source, domain.CounterBoundaryServerStop); err != nil {
				return false, err
			}
		}
		return len(active) == 0, nil
	}
	for _, source := range result.Sources {
		if !slices.ContainsFunc(active, func(known nodeproto.MeterSourceState) bool { return known.SourceID == source.SourceID }) {
			return false, poller.store.RegisterNodeMeterSources(ctx, host.ID, host.InstallationID, result.Sources...)
		}
	}
	return true, nil
}

func (poller *Poller) finishSource(ctx context.Context, host store.NodeTarget, source nodeproto.MeterSourceState) (bool, error) {
	if err := poller.store.RegisterNodeMeterSources(ctx, host.ID, host.InstallationID, source); err != nil {
		return false, err
	}
	return poller.store.FinishNodeMeterSource(ctx, host.ID, host.InstallationID, source)
}

func (poller *Poller) stopSource(ctx context.Context, host store.NodeTarget, source nodeproto.MeterSourceState, boundary domain.CounterBoundary) error {
	ended, err := poller.node.StopMeterSource(ctx, host.ID, nodeproto.MeterSourceStopRequest{
		InstallationID: host.InstallationID, SourceID: source.SourceID, Boundary: boundary,
	})
	if err != nil {
		var remote *nodeclient.RemoteError
		if errors.As(err, &remote) && remote.Code == "meter_unavailable" {
			// The collector has already persisted incomplete state; its next
			// source-list reconciliation will record that evidence centrally.
			return nil
		}
		return err
	}
	ready, err := poller.finishSource(ctx, host, ended)
	if err != nil || !ready {
		return err
	}
	return poller.acknowledgeSources(ctx, host, []domain.MeterSourceID{ended.SourceID})
}

func (poller *Poller) acknowledgeSources(ctx context.Context, host store.NodeTarget, sourceIDs []domain.MeterSourceID) error {
	for len(sourceIDs) != 0 {
		count := min(len(sourceIDs), 256)
		request := nodeproto.MeterSourceAcknowledgeRequest{
			InstallationID: host.InstallationID,
			SourceIDs:      sourceIDs[:count],
		}
		if err := poller.node.AcknowledgeMeterSources(ctx, host.ID, request); err != nil {
			return err
		}
		sourceIDs = sourceIDs[count:]
	}
	return nil
}
