package meter

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"net"
	"slices"
	"sync"
	"time"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/node/linkstats"
	"github.com/Ithildur/virtoka/internal/nodeproto"
)

const (
	collectorSchemaVersion = 4
	maximumSourceHistory   = 16_384
	maximumCycleBoundaries = 24
	sampleCadence          = 20 * time.Second
	checkpointCadence      = time.Minute
	recordCadence          = 5 * time.Minute
	boundaryTolerance      = 2 * time.Second
	boundaryRetryCadence   = 500 * time.Millisecond
)

type sourcePhase string

const (
	sourceActive sourcePhase = "active"
	sourceEnded  sourcePhase = "ended"
)

// CollectorStatus is a detached sampling-health snapshot. Usage integrity
// failures remain sticky in the Store and are not hidden here.
type CollectorStatus struct {
	Sources      int
	Active       int
	LastSampleAt *time.Time
	Problem      string
}

type sourceRecord struct {
	SchemaVersion           uint32                    `json:"schema_version"`
	Phase                   sourcePhase               `json:"phase"`
	SourceID                domain.MeterSourceID      `json:"source_id"`
	ServerID                domain.ServerID           `json:"server_id"`
	NICID                   domain.NICID              `json:"nic_id"`
	BindingGeneration       uint64                    `json:"binding_generation"`
	HostBootID              string                    `json:"host_boot_id"`
	NetworkNS               string                    `json:"network_namespace"`
	InterfaceIndex          uint32                    `json:"interface_index"`
	NICMAC                  string                    `json:"nic_mac"`
	InterfaceMAC            string                    `json:"interface_mac"`
	DiagnosticName          string                    `json:"diagnostic_name"`
	CounterMap              string                    `json:"counter_map"`
	CalibrationID           domain.MeterCalibrationID `json:"calibration_id"`
	CounterEpoch            uint64                    `json:"counter_epoch"`
	StartSequence           uint64                    `json:"start_sequence"`
	EndSequence             uint64                    `json:"end_sequence,omitempty"`
	StartedAt               time.Time                 `json:"started_at"`
	StartIngressBytes       domain.Bytes              `json:"start_ingress_bytes"`
	StartEgressBytes        domain.Bytes              `json:"start_egress_bytes"`
	EndedAt                 *time.Time                `json:"ended_at,omitempty"`
	EndBoundary             domain.CounterBoundary    `json:"end_boundary,omitempty"`
	Incomplete              bool                      `json:"incomplete"`
	IncompleteReason        string                    `json:"incomplete_reason,omitempty"`
	LastIngressBytes        domain.Bytes              `json:"last_ingress_bytes"`
	LastEgressBytes         domain.Bytes              `json:"last_egress_bytes"`
	LastObservedAt          time.Time                 `json:"last_observed_at"`
	LastMonotonic           uint64                    `json:"last_monotonic_nanos"`
	LastCheckpointAt        time.Time                 `json:"last_checkpoint_at"`
	LastCheckpointMonotonic uint64                    `json:"last_checkpoint_monotonic_nanos"`
	LastRecordAt            time.Time                 `json:"last_record_at"`
	LastRecordMonotonic     uint64                    `json:"last_record_monotonic_nanos"`
	CycleBoundaries         []time.Time               `json:"cycle_boundaries,omitempty"`
	LastMissedBoundaryAt    *time.Time                `json:"last_missed_boundary_at,omitempty"`
	LastCycleBoundaryAt     *time.Time                `json:"last_cycle_boundary_at,omitempty"`
	LastCycleIngressBytes   domain.Bytes              `json:"last_cycle_ingress_bytes,omitempty"`
	LastCycleEgressBytes    domain.Bytes              `json:"last_cycle_egress_bytes,omitempty"`
}

// Collector owns source epochs and samples active host links into the durable
// Store. Provider Drivers, not Manager input, supply link mappings.
type Collector struct {
	mu         sync.Mutex
	hostBootID string
	readLinks  func() (map[uint32]linkstats.Snapshot, error)
	store      *Store
	sources    []sourceRecord
	last       *time.Time
	problem    string
	wake       chan struct{}
	quotas     []quotaRecord
	enforcer   QuotaEnforcer
	quotaWake  chan struct{}
}

// OpenCollector validates or creates one checksum-protected source registry.
func OpenCollector(store *Store, hostBootID string) (*Collector, error) {
	if !validBootID(hostBootID) {
		return nil, fmt.Errorf("Meter collector host boot ID is invalid")
	}
	collector := &Collector{store: store, hostBootID: hostBootID, readLinks: linkstats.ReadAll,
		wake: make(chan struct{}, 1), quotaWake: make(chan struct{}, 1)}
	if err := collector.load(); err != nil {
		return nil, err
	}
	if err := collector.endPreviousBoot(); err != nil {
		return nil, err
	}
	collector.wakeQuota()
	return collector, nil
}

// Run samples local counters independently of Manager reachability. Planned
// usage boundaries have their own timer and do not wait for the sample tick.
func (collector *Collector) Run(ctx context.Context) error {
	quotaContext, cancelQuotas := context.WithCancel(ctx)
	var quotaWorker sync.WaitGroup
	quotaWorker.Add(1)
	go func() {
		defer quotaWorker.Done()
		collector.runQuotas(quotaContext)
	}()
	defer func() {
		cancelQuotas()
		quotaWorker.Wait()
	}()
	ticker := time.NewTicker(sampleCadence)
	defer ticker.Stop()
	for {
		boundary := collector.nextBoundary()
		var timer *time.Timer
		var boundaryReady <-chan time.Time
		if boundary != nil {
			delay := time.Until(*boundary)
			if delay < 0 {
				delay = 0
			}
			timer = time.NewTimer(delay)
			boundaryReady = timer.C
		}
		select {
		case <-ctx.Done():
			stopTimer(timer)
			return ctx.Err()
		case <-ticker.C:
			stopTimer(timer)
			collector.sampleAll()
		case <-boundaryReady:
			collector.sampleAll()
		case <-collector.wake:
			stopTimer(timer)
		}
	}
}

func (collector *Collector) nextBoundary() *time.Time {
	collector.mu.Lock()
	defer collector.mu.Unlock()
	var next *time.Time
	now := time.Now().UTC()
	for index := range collector.sources {
		source := &collector.sources[index]
		if source.Phase != sourceActive {
			continue
		}
		for _, candidate := range source.CycleBoundaries {
			// Process expired cuts on the regular tick. Later cuts still get a timer.
			if now.Sub(candidate) > boundaryTolerance {
				continue
			}
			if next == nil || candidate.Before(*next) {
				next = new(candidate)
			}
			break
		}
	}
	if next != nil {
		if !next.After(now) {
			retry := now.Add(boundaryRetryCadence)
			next = &retry
		}
	}
	return next
}

func stopTimer(timer *time.Timer) {
	if timer == nil || timer.Stop() {
		return
	}
	select {
	case <-timer.C:
	default:
	}
}

// EnsureSources starts or reuses the mapped epochs and installs their common cycle once.
func (collector *Collector) EnsureSources(target nodeproto.ServerTarget, generation uint64, links []nodeproto.MeterLink,
	quota *nodeproto.MeterQuotaPlan) ([]nodeproto.MeterSourceState, error) {
	collector.mu.Lock()
	defer collector.mu.Unlock()
	states := make([]nodeproto.MeterSourceState, 0, len(links))
	var counted []int
	for _, link := range links {
		index, err := collector.ensureSourceLocked(target, generation, link)
		if err != nil {
			return nil, err
		}
		source := &collector.sources[index]
		states = append(states, source.protocol())
		if quota != nil && quotaNICCounts(*quota, source.NICID) {
			counted = append(counted, index)
		}
	}
	if quota != nil {
		if err := collector.installQuotaLocked(counted, *quota); err != nil {
			return nil, err
		}
	}
	return states, nil
}

func (collector *Collector) ensureSourceLocked(target nodeproto.ServerTarget, generation uint64, link nodeproto.MeterLink) (int, error) {
	if target.Validate() != nil || generation == 0 || link.NICID == "" || link.NetworkNS != "root" ||
		link.InterfaceIndex == 0 || link.CounterMap != "host_rx_server_egress" || !link.CalibrationID.Valid() ||
		link.ObservedAt.IsZero() || link.MonotonicNanos == 0 {
		return -1, fmt.Errorf("Meter source mapping is invalid")
	}
	activeSources := 0
	for index := range collector.sources {
		source := &collector.sources[index]
		if source.Phase != sourceActive {
			continue
		}
		if source.ServerID != target.ServerID || source.NICID != link.NICID {
			activeSources++
			continue
		}
		if source.matches(generation, collector.hostBootID, link) {
			return index, nil
		}
		if err := collector.stopLocked(source, domain.CounterBoundaryInterface); err != nil {
			return -1, err
		}
	}
	if activeSources >= domain.MeterMaximumActiveSources {
		return -1, ErrSourceCapacity
	}
	if len(collector.sources) >= maximumSourceHistory {
		return -1, fmt.Errorf("Meter source history limit is reached")
	}
	sourceID, err := randomSourceID()
	if err != nil {
		return -1, err
	}
	epoch, err := collector.store.allocateCounterEpoch(target.ServerID, link.NICID)
	if err != nil {
		return -1, err
	}
	startedAt := meterTime(link.ObservedAt)
	source := sourceRecord{
		SchemaVersion: collectorSchemaVersion, Phase: sourceActive,
		SourceID: sourceID, ServerID: target.ServerID, NICID: link.NICID,
		BindingGeneration: generation, HostBootID: collector.hostBootID,
		NetworkNS: link.NetworkNS, InterfaceIndex: link.InterfaceIndex,
		NICMAC: link.NICMAC, InterfaceMAC: link.InterfaceMAC,
		DiagnosticName: link.DiagnosticName, CounterMap: link.CounterMap,
		CalibrationID: link.CalibrationID,
		CounterEpoch:  epoch, StartedAt: startedAt,
	}
	_, source, err = collector.store.appendSource(domain.UsageRecord{
		SourceID: sourceID, CounterEpoch: epoch, ObservedAt: startedAt,
		MonotonicNanos: link.MonotonicNanos, IngressBytes: link.IngressBytes, EgressBytes: link.EgressBytes,
		Boundary: domain.CounterBoundarySourceStart, BoundaryAt: &startedAt,
	}, func(record domain.UsageRecord) sourceRecord {
		collector.activateFromRecord(&source, record)
		return source
	})
	if err != nil {
		return -1, err
	}
	collector.sources = append(collector.sources, source)
	return len(collector.sources) - 1, nil
}

// Stop durably samples one terminal boundary. Failure to obtain the final
// counter is persisted as incomplete evidence rather than synthesized bytes.
func (collector *Collector) Stop(sourceID domain.MeterSourceID, boundary domain.CounterBoundary) (nodeproto.MeterSourceState, error) {
	collector.mu.Lock()
	defer collector.mu.Unlock()
	if !safeID(string(sourceID)) || !terminalBoundary(boundary) {
		return nodeproto.MeterSourceState{}, fmt.Errorf("Meter source stop input is invalid")
	}
	for index := range collector.sources {
		if collector.sources[index].SourceID != sourceID {
			continue
		}
		if collector.sources[index].Phase == sourceEnded {
			if err := collector.finishQuotaSourceLocked(&collector.sources[index]); err != nil {
				return nodeproto.MeterSourceState{}, err
			}
			return collector.sources[index].protocol(), nil
		}
		if collector.sources[index].Phase != sourceActive {
			return nodeproto.MeterSourceState{}, ErrConflict
		}
		if err := collector.stopLocked(&collector.sources[index], boundary); err != nil {
			return nodeproto.MeterSourceState{}, err
		}
		return collector.sources[index].protocol(), nil
	}
	return nodeproto.MeterSourceState{}, fmt.Errorf("Meter source is unavailable")
}

// List returns deterministic source history for Manager crash recovery.
func (collector *Collector) List() []nodeproto.MeterSourceState {
	collector.mu.Lock()
	defer collector.mu.Unlock()
	sources := make([]nodeproto.MeterSourceState, 0, len(collector.sources))
	for _, source := range collector.sources {
		if source.Phase == sourceActive || source.Phase == sourceEnded {
			sources = append(sources, source.protocol())
		}
	}
	slices.SortFunc(sources, func(left, right nodeproto.MeterSourceState) int {
		if left.StartedAt.Before(right.StartedAt) {
			return -1
		}
		if left.StartedAt.After(right.StartedAt) {
			return 1
		}
		if left.SourceID < right.SourceID {
			return -1
		}
		if left.SourceID > right.SourceID {
			return 1
		}
		return 0
	})
	return sources
}

// ListHistory exposes a bounded, validated view of the independent local
// fine-grained ledger. It does not participate in Panel ACK or quota decisions.
func (collector *Collector) ListHistory(request nodeproto.MeterHistoryListRequest) (nodeproto.MeterHistoryListResponse, error) {
	return collector.store.ListHistory(request)
}

// Checkpoint refreshes local counters before a Provider transition without
// creating a new lifecycle state or forcing a five-minute transmission row.
func (collector *Collector) Checkpoint() {
	collector.sampleAll()
}

// QuotaHandoff returns the current Node-owned accumulator for one binding.
func (collector *Collector) QuotaHandoff(serverID domain.ServerID,
	generation uint64, at time.Time) (*nodeproto.MeterQuotaState, bool) {
	collector.mu.Lock()
	defer collector.mu.Unlock()
	for _, quota := range collector.quotas {
		if quota.Plan.Target.ServerID == serverID && quota.Plan.BindingGeneration == generation &&
			!at.Before(quota.Plan.StartedAt) && at.Before(quota.Plan.EndsAt) {
			state := quota.protocol()
			return &state, true
		}
	}
	return nil, false
}

// AcknowledgeEnded releases terminal source checkpoints after the Manager has
// durably recorded their terminal state. Missing IDs are already reclaimed;
// active identities are never accepted.
func (collector *Collector) AcknowledgeEnded(sourceIDs []domain.MeterSourceID) (uint32, error) {
	collector.mu.Lock()
	defer collector.mu.Unlock()
	if len(sourceIDs) == 0 || len(sourceIDs) > 256 {
		return 0, fmt.Errorf("Meter source acknowledgement is invalid")
	}
	seen := make(map[domain.MeterSourceID]struct{}, len(sourceIDs))
	remove := make(map[domain.MeterSourceID]struct{}, len(sourceIDs))
	for _, sourceID := range sourceIDs {
		if _, duplicate := seen[sourceID]; duplicate {
			return 0, fmt.Errorf("Meter source acknowledgement is duplicated")
		}
		seen[sourceID] = struct{}{}
		index := slices.IndexFunc(collector.sources, func(source sourceRecord) bool {
			return source.SourceID == sourceID
		})
		if index < 0 {
			continue
		}
		if collector.sources[index].Phase != sourceEnded {
			return 0, fmt.Errorf("active Meter source cannot be acknowledged")
		}
		remove[sourceID] = struct{}{}
	}
	if len(remove) != 0 {
		ids := make([]domain.MeterSourceID, 0, len(remove))
		for sourceID := range remove {
			ids = append(ids, sourceID)
		}
		slices.Sort(ids)
		if err := collector.store.deleteSources(ids); err != nil {
			return 0, err
		}
		collector.sources = slices.DeleteFunc(collector.sources, func(source sourceRecord) bool {
			_, exists := remove[source.SourceID]
			return exists
		})
	}
	return uint32(len(sourceIDs)), nil
}

// RecoverIntegrity closes every active source as incomplete and clears one
// exact sticky failure only after the Manager has acknowledged the complete
// durable outbox prefix. Retrying the same recovery is idempotent.
func (collector *Collector) RecoverIntegrity(expectedLatest uint64, startedAt time.Time,
	reason string) (time.Time, uint32, error) {
	collector.mu.Lock()
	defer collector.mu.Unlock()
	status := collector.store.Status()
	if startedAt.IsZero() || reason == "" || status.Acknowledged != expectedLatest ||
		status.LatestSequence != expectedLatest {
		return time.Time{}, 0, ErrConflict
	}
	if !status.IntegrityFailed {
		if status.RecoveredSince != nil && status.RecoveredAt != nil &&
			status.RecoveredSince.Equal(startedAt) && status.RecoveredReason == reason {
			return *status.RecoveredAt, 0, nil
		}
		return time.Time{}, 0, ErrConflict
	}
	if status.IncompleteSince == nil || !status.IncompleteSince.Equal(startedAt) ||
		status.IncompleteReason != reason {
		return time.Time{}, 0, ErrConflict
	}
	var ended uint32
	for index := range collector.sources {
		source := &collector.sources[index]
		if source.Phase != sourceActive {
			continue
		}
		if err := collector.endIncompleteLocked(source, "meter_integrity_recovery"); err != nil {
			return time.Time{}, ended, err
		}
		ended++
	}
	recoveredAt := meterTime(time.Now())
	if err := collector.store.resolveIncomplete(expectedLatest, startedAt, reason,
		recoveredAt); err != nil {
		return time.Time{}, ended, err
	}
	collector.problem = ""
	return recoveredAt, ended, nil
}

// PlanCycleBoundary durably schedules an exact accounting boundary for a
// bounded set of active source identities. Repeating the same plan is safe.
func (collector *Collector) PlanCycleBoundary(sourceIDs []domain.MeterSourceID, boundaryAt time.Time,
	quota nodeproto.MeterQuotaPlan) (uint32, error) {
	collector.mu.Lock()
	defer collector.mu.Unlock()
	boundaryAt = boundaryAt.UTC()
	now := time.Now().UTC()
	if len(sourceIDs) == 0 || len(sourceIDs) > 256 || boundaryAt.Before(now.Add(-boundaryTolerance)) ||
		boundaryAt.After(now.AddDate(2, 0, 0)) || quota.Validate() != nil || !boundaryAt.Equal(quota.EndsAt) {
		return 0, fmt.Errorf("Meter cycle boundary plan is invalid")
	}
	indices := make([]int, 0, len(sourceIDs))
	seen := make(map[domain.MeterSourceID]struct{}, len(sourceIDs))
	for _, sourceID := range sourceIDs {
		if _, duplicate := seen[sourceID]; duplicate {
			return 0, fmt.Errorf("Meter cycle boundary source is duplicated")
		}
		seen[sourceID] = struct{}{}
		index := slices.IndexFunc(collector.sources, func(source sourceRecord) bool {
			return source.SourceID == sourceID && source.Phase == sourceActive
		})
		if index < 0 {
			return 0, fmt.Errorf("Meter cycle boundary source is unavailable")
		}
		if !slices.Contains(collector.sources[index].CycleBoundaries, boundaryAt) &&
			len(collector.sources[index].CycleBoundaries) >= maximumCycleBoundaries {
			return 0, fmt.Errorf("Meter cycle boundary limit is reached")
		}
		indices = append(indices, index)
	}
	updates := make(map[int]sourceRecord, len(indices))
	persisted := make([]sourceRecord, 0, len(indices))
	for _, index := range indices {
		source := collector.sources[index]
		if slices.Contains(source.CycleBoundaries, boundaryAt) {
			continue
		}
		source = cloneSource(source)
		source.CycleBoundaries = append(source.CycleBoundaries, boundaryAt)
		slices.SortFunc(source.CycleBoundaries, func(left, right time.Time) int {
			return left.Compare(right)
		})
		updates[index] = source
		persisted = append(persisted, source)
	}
	if len(persisted) != 0 {
		if err := collector.store.saveSources(persisted); err != nil {
			return 0, err
		}
		for index, source := range updates {
			collector.sources[index] = source
		}
	}
	if err := collector.installQuotaLocked(indices, quota); err != nil {
		return 0, err
	}
	select {
	case collector.wake <- struct{}{}:
	default:
	}
	return uint32(len(indices)), nil
}

// Status returns sampling state without exposing link or Server identity.
func (collector *Collector) Status() CollectorStatus {
	collector.mu.Lock()
	defer collector.mu.Unlock()
	status := CollectorStatus{Sources: len(collector.sources), Problem: collector.problem}
	for _, source := range collector.sources {
		if source.Phase == sourceActive {
			status.Active++
		}
	}
	if collector.last != nil {
		last := *collector.last
		status.LastSampleAt = &last
	}
	return status
}

func (collector *Collector) sampleAll() {
	collector.mu.Lock()
	defer collector.mu.Unlock()
	collector.problem = ""
	active := false
	for index := range collector.sources {
		if collector.sources[index].Phase == sourceActive {
			active = true
			break
		}
	}
	if !active {
		return
	}
	now := time.Now().UTC()
	snapshots, err := collector.readLinks()
	if err != nil {
		collector.problem = "meter_sample_unavailable"
		return
	}
	var records []domain.UsageRecord
	var checkpoints []sourceRecord
	var indices []int
	var sampled map[domain.MeterSourceID]*sourceRecord
	if len(collector.quotas) != 0 {
		sampled = make(map[domain.MeterSourceID]*sourceRecord, min(len(snapshots), len(collector.sources)))
	}
	for index := range collector.sources {
		current := &collector.sources[index]
		if current.Phase != sourceActive {
			continue
		}

		source := *current
		changed, reason := source.applySnapshot(snapshots)
		if reason != "" {
			collector.problem = reason
			if err := collector.endIncompleteLocked(current, reason); err != nil {
				collector.problem = "meter_store_unavailable"
			}
			continue
		}
		if !changed {
			continue
		}
		if sampled != nil {
			sampled[source.SourceID] = current
		}
		// A late read brackets a gap. Persist the last real point before the
		// boundary and the first one after it, without changing the source.
		var cut time.Time
		for len(source.CycleBoundaries) != 0 && !source.CycleBoundaries[0].After(source.LastObservedAt) {
			cut = source.CycleBoundaries[0]
			source.CycleBoundaries = source.CycleBoundaries[1:]
		}
		boundary := domain.CounterBoundaryNone
		var exact *time.Time
		if !cut.IsZero() {
			source.LastCycleBoundaryAt = new(cut)
			source.LastCycleIngressBytes = source.LastIngressBytes
			source.LastCycleEgressBytes = source.LastEgressBytes
			if source.LastObservedAt.Sub(cut) <= boundaryTolerance {
				boundary, exact = domain.CounterBoundaryCycle, new(cut)
			} else {
				source.LastMissedBoundaryAt = new(cut)
				collector.problem = "meter_cycle_boundary_missed"
				if current.LastObservedAt.Before(cut) && current.LastMonotonic > current.LastRecordMonotonic {
					records = append(records, current.record(domain.CounterBoundaryNone, nil))
				}
			}
		}
		checkpointDue := source.LastCheckpointMonotonic == 0 ||
			source.LastMonotonic-source.LastCheckpointMonotonic >= uint64(checkpointCadence)
		recordDue := !cut.IsZero() || source.LastRecordMonotonic == 0 ||
			source.LastMonotonic-source.LastRecordMonotonic >= uint64(recordCadence)
		if !checkpointDue && !recordDue {
			*current = source
			continue
		}
		source.LastCheckpointAt = source.LastObservedAt
		source.LastCheckpointMonotonic = source.LastMonotonic
		if recordDue {
			source.LastRecordAt = source.LastObservedAt
			source.LastRecordMonotonic = source.LastMonotonic
			records = append(records, source.record(boundary, exact))
		}
		indices = append(indices, index)
		checkpoints = append(checkpoints, source)
	}
	collector.last = &now
	// Publish checkpoints to the collector and quota cursors only after commit.
	if len(checkpoints) != 0 {
		if _, err := collector.store.appendBatch(records, checkpoints); err != nil {
			collector.problem = "meter_store_unavailable"
			return
		}
		for offset, index := range indices {
			collector.sources[index] = checkpoints[offset]
		}
	}
	if err := collector.updateQuotasForSourcesLocked(sampled, len(checkpoints) != 0); err != nil {
		collector.problem = "meter_store_unavailable"
	}
}

func (source *sourceRecord) applySnapshot(snapshots map[uint32]linkstats.Snapshot) (bool, string) {
	snapshot, exists := snapshots[source.InterfaceIndex]
	if !exists {
		return false, "meter_interface_unavailable"
	}
	if snapshot.Name != source.DiagnosticName || !sameMAC(snapshot.LinkMAC, source.InterfaceMAC) {
		return false, "meter_interface_identity_changed"
	}
	ingress := domain.Bytes(snapshot.TXBytes)
	egress := domain.Bytes(snapshot.RXBytes)
	if ingress < source.LastIngressBytes || egress < source.LastEgressBytes || snapshot.MonotonicNanos < source.LastMonotonic {
		return false, "meter_counter_decreased"
	}
	if snapshot.MonotonicNanos == source.LastMonotonic {
		return false, ""
	}
	source.LastIngressBytes = ingress
	source.LastEgressBytes = egress
	source.LastObservedAt = meterTime(snapshot.ObservedAt)
	source.LastMonotonic = snapshot.MonotonicNanos
	return true, ""
}

func (source *sourceRecord) record(boundary domain.CounterBoundary, boundaryAt *time.Time) domain.UsageRecord {
	return domain.UsageRecord{
		SourceID: source.SourceID, CounterEpoch: source.CounterEpoch,
		ObservedAt: source.LastObservedAt.UTC(), MonotonicNanos: source.LastMonotonic,
		IngressBytes: source.LastIngressBytes, EgressBytes: source.LastEgressBytes,
		Boundary: boundary, BoundaryAt: boundaryAt,
	}
}

func (collector *Collector) stopLocked(source *sourceRecord, boundary domain.CounterBoundary) error {
	if !terminalBoundary(boundary) {
		return fmt.Errorf("Meter terminal boundary is invalid")
	}
	snapshots, err := collector.readLinks()
	snapshot, exists := snapshots[source.InterfaceIndex]
	if err != nil || !exists || snapshot.Name != source.DiagnosticName || !sameMAC(snapshot.LinkMAC, source.InterfaceMAC) {
		return collector.stopIncompleteLocked(source, "meter_terminal_counter_unavailable")
	}
	ingress := domain.Bytes(snapshot.TXBytes)
	egress := domain.Bytes(snapshot.RXBytes)
	if ingress < source.LastIngressBytes || egress < source.LastEgressBytes || snapshot.MonotonicNanos < source.LastMonotonic {
		return collector.stopIncompleteLocked(source, "meter_terminal_counter_decreased")
	}
	boundaryAt := meterTime(snapshot.ObservedAt)
	_, ended, err := collector.store.appendSource(domain.UsageRecord{
		SourceID: source.SourceID, CounterEpoch: source.CounterEpoch,
		ObservedAt: boundaryAt, MonotonicNanos: snapshot.MonotonicNanos,
		IngressBytes: ingress, EgressBytes: egress, Boundary: boundary, BoundaryAt: &boundaryAt,
	}, func(record domain.UsageRecord) sourceRecord {
		ended := cloneSource(*source)
		collector.updateLast(&ended, record)
		ended.Phase = sourceEnded
		ended.EndedAt = &boundaryAt
		ended.EndBoundary = boundary
		ended.EndSequence = record.Sequence
		return ended
	})
	if err != nil {
		return err
	}
	*source = ended
	return collector.finishQuotaSourceLocked(source)
}

func (collector *Collector) stopIncompleteLocked(source *sourceRecord, reason string) error {
	if err := collector.endIncompleteLocked(source, reason); err != nil {
		return err
	}
	return fmt.Errorf("%s", reason)
}

func (collector *Collector) endIncompleteLocked(source *sourceRecord, reason string) error {
	original := cloneSource(*source)
	ended := meterTime(time.Now())
	source.Phase = sourceEnded
	source.EndedAt = &ended
	source.EndBoundary = domain.CounterBoundaryInterface
	source.Incomplete = true
	source.IncompleteReason = reason
	source.EndSequence = 0
	return collector.persistIncompleteSourceLocked(source, original, reason)
}

func (collector *Collector) persistIncompleteSourceLocked(source *sourceRecord, original sourceRecord, reason string) error {
	if !safeReason(reason) {
		*source = original
		return fmt.Errorf("Meter source integrity reason is invalid")
	}
	if err := collector.store.saveSources([]sourceRecord{*source}); err != nil {
		*source = original
		return err
	}
	for index := range collector.quotas {
		if slices.ContainsFunc(collector.quotas[index].Cursors, func(cursor quotaCursor) bool {
			return cursor.SourceID == source.SourceID
		}) {
			collector.quotas[index].EvidenceError = reason
		}
	}
	return collector.finishQuotaSourceLocked(source)
}

func (collector *Collector) load() error {
	sources, err := collector.store.loadSources()
	if err != nil {
		return err
	}
	collector.sources = sources
	quotas, err := collector.store.loadQuotas()
	if err != nil {
		return err
	}
	collector.quotas = quotas
	if err := collector.pruneQuotasLocked(time.Now().UTC()); err != nil {
		return err
	}
	for index := range collector.quotas {
		if collector.quotas[index].Enforced {
			collector.quotas[index].dirty = true
		}
	}
	return nil
}

func (collector *Collector) endPreviousBoot() error {
	indices := make([]int, 0)
	updates := make([]sourceRecord, 0)
	ended := meterTime(time.Now())
	for index := range collector.sources {
		source := collector.sources[index]
		if source.Phase != sourceActive || source.HostBootID == collector.hostBootID {
			continue
		}
		source = cloneSource(source)
		source.Phase = sourceEnded
		source.EndedAt = &ended
		source.EndBoundary = domain.CounterBoundaryHostRestart
		source.Incomplete = true
		source.EndSequence = 0
		indices = append(indices, index)
		updates = append(updates, source)
	}
	if len(updates) == 0 {
		return nil
	}
	for index := range updates {
		updates[index].IncompleteReason = "meter_host_restart_without_boundary"
	}
	if err := collector.store.saveSources(updates); err != nil {
		return err
	}
	for offset, index := range indices {
		collector.sources[index] = updates[offset]
	}
	return nil
}

func (source *sourceRecord) matches(generation uint64, bootID string, link nodeproto.MeterLink) bool {
	return source.BindingGeneration == generation && source.HostBootID == bootID &&
		source.NetworkNS == link.NetworkNS && source.InterfaceIndex == link.InterfaceIndex &&
		source.NICMAC == link.NICMAC && source.InterfaceMAC == link.InterfaceMAC &&
		source.DiagnosticName == link.DiagnosticName && source.CounterMap == link.CounterMap &&
		source.CalibrationID == link.CalibrationID
}

func (source *sourceRecord) protocol() nodeproto.MeterSourceState {
	return nodeproto.MeterSourceState{
		SourceID: source.SourceID, ServerID: source.ServerID, NICID: source.NICID,
		BindingGeneration: source.BindingGeneration, HostBootID: source.HostBootID,
		NetworkNS: source.NetworkNS, InterfaceIndex: source.InterfaceIndex,
		NICMAC: source.NICMAC, InterfaceMAC: source.InterfaceMAC,
		DiagnosticName: source.DiagnosticName, CounterMap: source.CounterMap,
		CalibrationID: source.CalibrationID,
		CounterEpoch:  source.CounterEpoch, StartedAt: source.StartedAt,
		StartSequence: source.StartSequence, EndSequence: source.EndSequence,
		EndedAt: source.EndedAt, EndBoundary: source.EndBoundary, Incomplete: source.Incomplete,
		IncompleteReason: source.IncompleteReason,
	}
}

func (collector *Collector) activateFromRecord(source *sourceRecord, record domain.UsageRecord) {
	source.Phase = sourceActive
	source.StartSequence = record.Sequence
	source.StartIngressBytes = record.IngressBytes
	source.StartEgressBytes = record.EgressBytes
	collector.updateLast(source, record)
}

func (collector *Collector) updateLast(source *sourceRecord, record domain.UsageRecord) {
	source.LastIngressBytes = record.IngressBytes
	source.LastEgressBytes = record.EgressBytes
	source.LastObservedAt = record.ObservedAt.UTC()
	source.LastMonotonic = record.MonotonicNanos
	source.LastCheckpointAt = record.ObservedAt.UTC()
	source.LastCheckpointMonotonic = record.MonotonicNanos
	source.LastRecordAt = record.ObservedAt.UTC()
	source.LastRecordMonotonic = record.MonotonicNanos
}

func validateSourceRecord(source sourceRecord) error {
	if source.SchemaVersion != collectorSchemaVersion ||
		(source.Phase != sourceActive && source.Phase != sourceEnded) {
		return fmt.Errorf("Meter source registry contains invalid phase")
	}
	state := source.protocol()
	if state.Validate() != nil {
		return fmt.Errorf("Meter source registry contains invalid source")
	}
	if source.Phase == sourceActive && (source.LastObservedAt.IsZero() || source.LastMonotonic == 0 ||
		source.LastCheckpointAt.IsZero() || source.LastCheckpointMonotonic == 0 ||
		source.LastRecordAt.IsZero() || source.LastRecordMonotonic == 0) ||
		source.Phase == sourceEnded && source.EndedAt == nil {
		return fmt.Errorf("Meter source registry contains incomplete state")
	}
	if source.LastIngressBytes < source.StartIngressBytes || source.LastEgressBytes < source.StartEgressBytes ||
		source.LastCycleBoundaryAt == nil && (source.LastCycleIngressBytes != 0 || source.LastCycleEgressBytes != 0) {
		return fmt.Errorf("Meter source registry contains invalid counter baselines")
	}
	if source.LastCycleBoundaryAt != nil && (source.LastCycleBoundaryAt.Before(source.StartedAt) ||
		source.LastCycleIngressBytes < source.StartIngressBytes || source.LastCycleEgressBytes < source.StartEgressBytes ||
		source.LastCycleIngressBytes > source.LastIngressBytes || source.LastCycleEgressBytes > source.LastEgressBytes) {
		return fmt.Errorf("Meter source registry contains invalid cycle baseline")
	}
	if len(source.CycleBoundaries) > maximumCycleBoundaries {
		return fmt.Errorf("Meter source registry contains too many cycle boundaries")
	}
	for index, boundary := range source.CycleBoundaries {
		if boundary.IsZero() || index > 0 && !boundary.After(source.CycleBoundaries[index-1]) {
			return fmt.Errorf("Meter source registry contains invalid cycle boundaries")
		}
	}
	return nil
}

func cloneSource(source sourceRecord) sourceRecord {
	source.CycleBoundaries = slices.Clone(source.CycleBoundaries)
	return source
}

func terminalBoundary(boundary domain.CounterBoundary) bool {
	switch boundary {
	case domain.CounterBoundaryInterface, domain.CounterBoundaryServerStop,
		domain.CounterBoundaryMigration, domain.CounterBoundaryHostRestart,
		domain.CounterBoundaryNodeUpdate:
		return true
	default:
		return false
	}
}

func sameMAC(left, right string) bool {
	leftMAC, leftErr := net.ParseMAC(left)
	rightMAC, rightErr := net.ParseMAC(right)
	return leftErr == nil && rightErr == nil && bytes.Equal(leftMAC, rightMAC)
}

func randomSourceID() (domain.MeterSourceID, error) {
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", err
	}
	return domain.MeterSourceID("meter_" + hex.EncodeToString(raw[:])), nil
}

// Use the ledger's wall-clock precision before checksumming. Monotonic counters stay in nanoseconds.
func meterTime(value time.Time) time.Time {
	return value.UTC().Truncate(time.Microsecond)
}

func validBootID(value string) bool {
	if len(value) != 36 {
		return false
	}
	for index, character := range value {
		if index == 8 || index == 13 || index == 18 || index == 23 {
			if character != '-' {
				return false
			}
			continue
		}
		if character < '0' || character > '9' {
			if character < 'a' || character > 'f' {
				return false
			}
		}
	}
	return true
}
