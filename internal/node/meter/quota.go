package meter

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"time"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/nodeproto"
)

const (
	quotaSchemaVersion = 2
	quotaRetryCadence  = 30 * time.Second
	quotaRetention     = 90 * 24 * time.Hour
)

// ErrQuotaBaseUnavailable means quota execution has no committed NIC policy.
var ErrQuotaBaseUnavailable = errors.New("quota base policy is unavailable")

// QuotaEnforcer applies one locally derived quota fact to the Provider. The
// implementation must be idempotent because a crash may repeat a completed
// action before its local fact is persisted.
type QuotaEnforcer interface {
	ApplyUsageQuota(context.Context, nodeproto.MeterQuotaPlan, bool) error
}

type quotaCursor struct {
	SourceID         domain.MeterSourceID `json:"source_id"`
	NICID            domain.NICID         `json:"nic_id"`
	LastIngressBytes domain.Bytes         `json:"last_ingress_bytes"`
	LastEgressBytes  domain.Bytes         `json:"last_egress_bytes"`
	Active           bool                 `json:"active"`
}

type quotaRecord struct {
	SchemaVersion     uint32                   `json:"schema_version"`
	Plan              nodeproto.MeterQuotaPlan `json:"plan"`
	Endpoint          *quotaEndpoint           `json:"endpoint,omitempty"`
	Cursors           []quotaCursor            `json:"cursors"`
	IngressBytes      domain.Bytes             `json:"ingress_bytes"`
	EgressBytes       domain.Bytes             `json:"egress_bytes"`
	ReachedThresholds []uint16                 `json:"reached_thresholds,omitempty"`
	Enforced          bool                     `json:"enforced"`
	PendingEffect     *bool                    `json:"pending_effect,omitempty"`
	ObservedAt        time.Time                `json:"observed_at"`
	AppliedAt         *time.Time               `json:"applied_at,omitempty"`
	EvidenceError     string                   `json:"evidence_error,omitempty"`
	ActionError       string                   `json:"action_error,omitempty"`
	NextAttemptAt     time.Time                `json:"next_attempt_at,omitempty"`
	LastCheckpointAt  time.Time                `json:"last_checkpoint_at"`
	dirty             bool
}

// quotaEndpoint owns the mutable NIC execution configuration separately from
// the cycle's immutable allowance and accumulated counters.
type quotaEndpoint struct {
	NICs      []nodeproto.MeterQuotaNIC `json:"nics"`
	ChangedAt time.Time                 `json:"changed_at,omitzero"`
}

func (quota quotaRecord) executionPlan() nodeproto.MeterQuotaPlan {
	plan := quota.Plan
	if quota.Endpoint != nil {
		plan.NICs = quota.Endpoint.NICs
	}
	return plan
}

// QuotaExecutionPlan resolves the latest endpoint after the Provider policy
// lock is acquired, so an already queued action cannot restore stale NIC data.
func (collector *Collector) QuotaExecutionPlan(plan nodeproto.MeterQuotaPlan) nodeproto.MeterQuotaPlan {
	collector.mu.Lock()
	defer collector.mu.Unlock()
	for _, quota := range collector.quotas {
		if sameQuotaPlan(quota.Plan, plan) {
			current := quota.executionPlan()
			current.NICs = slices.Clone(current.NICs)
			return current
		}
	}
	return plan
}

// EnforcedQuotaPlans returns durable restrictions for policy composition even
// before the quota worker has replayed them after a daemon restart.
func (collector *Collector) EnforcedQuotaPlans() []nodeproto.MeterQuotaPlan {
	collector.mu.Lock()
	defer collector.mu.Unlock()
	var plans []nodeproto.MeterQuotaPlan
	for _, quota := range collector.quotas {
		if quota.Enforced || quota.PendingEffect != nil && *quota.PendingEffect {
			plan := quota.executionPlan()
			plan.NICs = slices.Clone(plan.NICs)
			plans = append(plans, plan)
		}
	}
	return plans
}

func setQuotaNICs(quota *quotaRecord, nics []nodeproto.MeterQuotaNIC) {
	var changedAt time.Time
	if quota.Endpoint != nil {
		changedAt = quota.Endpoint.ChangedAt
	}
	if !slices.Equal(quota.executionPlan().NICs, nics) {
		quota.dirty = true
	}
	quota.Endpoint = &quotaEndpoint{NICs: slices.Clone(nics), ChangedAt: changedAt}
	quota.Cursors = slices.DeleteFunc(quota.Cursors, func(cursor quotaCursor) bool {
		return !quotaNICCounts(quota.executionPlan(), cursor.NICID)
	})
}

// UpdateQuotaNIC commits a completed NIC mutation before an old quota action
// can restore a stale base rate. Meter source membership is reconciled separately.
func (collector *Collector) UpdateQuotaNIC(request nodeproto.ServerNICChangeRequest, at time.Time) error {
	collector.mu.Lock()
	defer collector.mu.Unlock()
	if at.IsZero() {
		return fmt.Errorf("Meter quota NIC mutation time is required")
	}
	updates := make([]quotaRecord, 0)
	indices := make([]int, 0)
	for index, current := range collector.quotas {
		if !current.Plan.Target.Equal(request.Target) || current.Plan.BindingGeneration != request.Operation.BindingGeneration {
			continue
		}
		if current.Endpoint != nil && !at.After(current.Endpoint.ChangedAt) {
			continue
		}
		quota := cloneQuota(current)
		nics := slices.Clone(quota.executionPlan().NICs)
		nic := request.After
		if nic == nil {
			nic = request.Before
		}
		if nic == nil {
			return fmt.Errorf("Meter quota NIC mutation has no identity")
		}
		position := slices.IndexFunc(nics, func(planned nodeproto.MeterQuotaNIC) bool { return planned.NICID == nic.NICID })
		if request.Change == domain.NICDelete {
			if position >= 0 {
				nics = slices.Delete(nics, position, position+1)
			}
		} else {
			planned := nodeproto.MeterQuotaNIC{NICID: nic.NICID, DeviceIndex: nic.DeviceIndex, MAC: nic.MAC}
			if request.Target.PVE != nil {
				rate, symmetric := nic.Rate.SymmetricAverage()
				if !symmetric {
					return fmt.Errorf("PVE quota base rate must be symmetric")
				}
				planned.BaseRateLimitBPS = rate
			}
			if position >= 0 {
				planned.CountsTowardAllowance = nics[position].CountsTowardAllowance
				nics[position] = planned
			} else {
				nics = append(nics, planned)
			}
		}
		slices.SortFunc(nics, func(left, right nodeproto.MeterQuotaNIC) int { return int(left.DeviceIndex) - int(right.DeviceIndex) })
		setQuotaNICs(&quota, nics)
		quota.Endpoint.ChangedAt = at.UTC()
		updates = append(updates, quota)
		indices = append(indices, index)
	}
	if err := collector.store.saveQuotas(updates); err != nil {
		return err
	}
	for offset, index := range indices {
		collector.quotas[index] = updates[offset]
	}
	collector.wakeQuota()
	return nil
}

func (quota quotaRecord) id() string {
	return fmt.Sprintf("%s/%d", quota.Plan.CycleID, quota.Plan.BindingGeneration)
}

func (collector *Collector) quotaIndexLocked(cycleID string, generation uint64) int {
	for i := range collector.quotas {
		plan := &collector.quotas[i].Plan
		if plan.CycleID == cycleID && plan.BindingGeneration == generation {
			return i
		}
	}
	return -1
}

// SetQuotaEnforcer binds the Provider data plane once before Run starts.
func (collector *Collector) SetQuotaEnforcer(enforcer QuotaEnforcer) error {
	if enforcer == nil {
		return fmt.Errorf("Meter quota enforcer is required")
	}
	collector.mu.Lock()
	defer collector.mu.Unlock()
	if collector.enforcer != nil {
		return fmt.Errorf("Meter quota enforcer is already configured")
	}
	collector.enforcer = enforcer
	return nil
}

// ListQuotas returns detached Node facts for Panel projection.
func (collector *Collector) ListQuotas() []nodeproto.MeterQuotaState {
	collector.mu.Lock()
	defer collector.mu.Unlock()
	states := make([]nodeproto.MeterQuotaState, 0, len(collector.quotas))
	for _, quota := range collector.quotas {
		states = append(states, quota.protocol())
	}
	slices.SortFunc(states, func(left, right nodeproto.MeterQuotaState) int {
		if left.CycleID < right.CycleID {
			return -1
		}
		if left.CycleID > right.CycleID {
			return 1
		}
		if left.BindingGeneration < right.BindingGeneration {
			return -1
		}
		if left.BindingGeneration > right.BindingGeneration {
			return 1
		}
		return 0
	})
	return states
}

// RetireQuota transfers ownership without calling the Provider enforcer. A
// migrated PVE guest carries its existing rate or link state to the target;
// only the source Node's control record is removed here.
func (collector *Collector) RetireQuota(cycleID string, serverID domain.ServerID,
	generation uint64) (bool, error) {
	collector.mu.Lock()
	defer collector.mu.Unlock()
	index := collector.quotaIndexLocked(cycleID, generation)
	if index < 0 || collector.quotas[index].Plan.Target.ServerID != serverID {
		return false, nil
	}
	if err := collector.store.deleteQuotas([]string{collector.quotas[index].id()}); err != nil {
		return false, err
	}
	collector.quotas = slices.Delete(collector.quotas, index, index+1)
	return true, nil
}

// RefreshQuotas reapplies active restrictions after another Provider action
// may have replaced the base NIC policy. It does not change quota decisions.
func (collector *Collector) RefreshQuotas() {
	collector.mu.Lock()
	for index := range collector.quotas {
		collector.quotas[index].dirty = true
	}
	collector.mu.Unlock()
	collector.wakeQuota()
}

func (collector *Collector) installQuotaLocked(sourceIndices []int,
	plan nodeproto.MeterQuotaPlan) error {
	if plan.Validate() != nil || len(sourceIndices) == 0 {
		return fmt.Errorf("Meter quota installation is invalid")
	}
	if err := collector.pruneQuotasLocked(time.Now().UTC()); err != nil {
		return err
	}
	index := collector.quotaIndexLocked(plan.CycleID, plan.BindingGeneration)
	var quota quotaRecord
	if index < 0 {
		quota = quotaRecord{
			SchemaVersion: quotaSchemaVersion, Plan: plan,
			IngressBytes: plan.CarryIngressBytes, EgressBytes: plan.CarryEgressBytes,
			ObservedAt: plan.StartedAt.UTC(), LastCheckpointAt: time.Now().UTC(),
		}
	} else {
		quota = cloneQuota(collector.quotas[index])
		if quota.Plan.IncludedBytes != plan.IncludedBytes {
			quota.Plan.IncludedBytes = plan.IncludedBytes
			quota.ReachedThresholds = nil
		}
		if !sameQuotaPlan(quota.Plan, plan) {
			return fmt.Errorf("Meter quota plan conflicts with its existing cycle")
		}
	}
	nics := plan.NICs
	if quota.Endpoint != nil && !quota.Endpoint.ChangedAt.IsZero() {
		// Provider-confirmed NIC mutations own execution settings. A delayed
		// Panel accounting plan may refresh allowance membership, not undo a
		// newer local rate change or resurrect a deleted endpoint.
		nics = slices.Clone(quota.Endpoint.NICs)
		for index := range nics {
			for _, planned := range plan.NICs {
				if planned.NICID == nics[index].NICID && planned.MAC == nics[index].MAC && planned.DeviceIndex == nics[index].DeviceIndex {
					nics[index].CountsTowardAllowance = planned.CountsTowardAllowance
				}
			}
		}
	}
	setQuotaNICs(&quota, nics)
	for _, sourceIndex := range sourceIndices {
		source := &collector.sources[sourceIndex]
		if source.Phase != sourceActive {
			return fmt.Errorf("Meter quota source is unavailable")
		}
		if source.ServerID != plan.Target.ServerID || source.BindingGeneration != plan.BindingGeneration ||
			!quotaNICCounts(plan, source.NICID) {
			return fmt.Errorf("Meter quota source does not match the cycle plan")
		}
		if err := attachQuotaSource(&quota, source); err != nil {
			return err
		}
	}
	collector.updateQuotaThresholds(&quota)
	if index >= 0 && reflect.DeepEqual(collector.quotas[index], quota) {
		return nil
	}
	if err := collector.store.saveQuotas([]quotaRecord{quota}); err != nil {
		return err
	}
	if index < 0 {
		collector.quotas = append(collector.quotas, quota)
	} else {
		collector.quotas[index] = quota
	}
	collector.wakeQuota()
	return nil
}

// pruneQuotasLocked bounds local history without ever forgetting an active
// restriction. A released cycle remains available long enough for Panel fact
// projection and operational diagnosis.
func (collector *Collector) pruneQuotasLocked(now time.Time) error {
	cutoff := now.Add(-quotaRetention)
	var ids []string
	for i := range collector.quotas {
		quota := &collector.quotas[i]
		if quota.expired(cutoff) {
			ids = append(ids, quota.id())
		}
	}
	if len(ids) == 0 {
		return nil
	}
	if err := collector.store.deleteQuotas(ids); err != nil {
		return err
	}
	collector.quotas = slices.DeleteFunc(collector.quotas, func(quota quotaRecord) bool {
		return quota.expired(cutoff)
	})
	return nil
}

func (quota *quotaRecord) expired(cutoff time.Time) bool {
	return !quota.Enforced && quota.PendingEffect == nil && !quota.Plan.EndsAt.After(cutoff)
}

func attachQuotaSource(quota *quotaRecord, source *sourceRecord) error {
	index := slices.IndexFunc(quota.Cursors, func(cursor quotaCursor) bool {
		return cursor.SourceID == source.SourceID
	})
	if index >= 0 {
		cursor := &quota.Cursors[index]
		if cursor.NICID != source.NICID {
			return fmt.Errorf("Meter quota source cursor conflicts with its counter")
		}
		if err := advanceQuotaCursor(quota, cursor, source); err != nil {
			return err
		}
		cursor.Active = true
		return nil
	}
	baselineIngress, baselineEgress := source.LastIngressBytes, source.LastEgressBytes
	if quota.Plan.CarryIngressBytes == 0 && quota.Plan.CarryEgressBytes == 0 {
		switch {
		case !source.StartedAt.Before(quota.Plan.StartedAt):
			baselineIngress, baselineEgress = source.StartIngressBytes, source.StartEgressBytes
		case source.LastCycleBoundaryAt != nil && source.LastCycleBoundaryAt.Equal(quota.Plan.StartedAt):
			baselineIngress, baselineEgress = source.LastCycleIngressBytes, source.LastCycleEgressBytes
		}
	}
	if source.LastIngressBytes < baselineIngress || source.LastEgressBytes < baselineEgress {
		return fmt.Errorf("Meter quota source baseline is invalid")
	}
	if err := addQuotaDelta(quota, source.LastIngressBytes-baselineIngress,
		source.LastEgressBytes-baselineEgress); err != nil {
		return err
	}
	cursor := quotaCursor{
		SourceID: source.SourceID, NICID: source.NICID,
		LastIngressBytes: source.LastIngressBytes, LastEgressBytes: source.LastEgressBytes, Active: true,
	}
	// Totals already own the old epoch's contribution. Keeping only the most
	// recent epoch per NIC bounds cursors without losing accounted bytes.
	if index := slices.IndexFunc(quota.Cursors, func(old quotaCursor) bool { return old.NICID == source.NICID }); index >= 0 {
		quota.Cursors[index] = cursor
	} else {
		quota.Cursors = append(quota.Cursors, cursor)
	}
	slices.SortFunc(quota.Cursors, func(left, right quotaCursor) int {
		if left.SourceID < right.SourceID {
			return -1
		}
		if left.SourceID > right.SourceID {
			return 1
		}
		return 0
	})
	quota.ObservedAt = laterTime(quota.ObservedAt, source.LastObservedAt)
	return nil
}

// advanceQuotaCursor never charges a sample from the other side of a cycle gap.
func advanceQuotaCursor(quota *quotaRecord, cursor *quotaCursor, source *sourceRecord) error {
	at, in, out := source.LastObservedAt, source.LastIngressBytes, source.LastEgressBytes
	if at.Before(quota.Plan.StartedAt) {
		return nil
	}
	if at.After(quota.Plan.EndsAt) {
		if source.LastCycleBoundaryAt == nil || !source.LastCycleBoundaryAt.Equal(quota.Plan.EndsAt) ||
			(source.LastMissedBoundaryAt != nil && source.LastMissedBoundaryAt.Equal(quota.Plan.EndsAt)) {
			return nil
		}
		at, in, out = quota.Plan.EndsAt, source.LastCycleIngressBytes, source.LastCycleEgressBytes
	}
	baseIn, baseOut := cursor.LastIngressBytes, cursor.LastEgressBytes
	if source.LastCycleBoundaryAt != nil && source.LastCycleBoundaryAt.Equal(quota.Plan.StartedAt) {
		baseIn, baseOut = max(baseIn, source.LastCycleIngressBytes), max(baseOut, source.LastCycleEgressBytes)
	}
	// A quota checkpoint can be newer than the source checkpoint after restart.
	if in < baseIn || out < baseOut {
		return nil
	}
	if err := addQuotaDelta(quota, in-baseIn, out-baseOut); err != nil {
		return err
	}
	cursor.LastIngressBytes, cursor.LastEgressBytes = in, out
	quota.ObservedAt = laterTime(quota.ObservedAt, at)
	return nil
}

func (collector *Collector) updateQuotasForSourcesLocked(sources map[domain.MeterSourceID]*sourceRecord, forceCheckpoint bool) error {
	if len(sources) == 0 {
		return nil
	}
	now := time.Now().UTC()
	updates := make([]quotaRecord, 0)
	indices := make([]int, 0)
	for index := range collector.quotas {
		current := &collector.quotas[index]
		if !slices.ContainsFunc(current.Cursors, func(cursor quotaCursor) bool {
			return sources[cursor.SourceID] != nil
		}) {
			continue
		}
		quota := cloneQuota(*current)
		for cursorIndex := range quota.Cursors {
			cursor := &quota.Cursors[cursorIndex]
			source := sources[cursor.SourceID]
			if source == nil {
				continue
			}
			if err := advanceQuotaCursor(&quota, cursor, source); err != nil {
				quota.EvidenceError = "meter_counter_overflow"
			}
			// An incomplete terminal observation does not prove that the data-plane
			// restriction can be released. A complete stop or cycle end does.
			cursor.Active = source.Phase == sourceActive || source.Incomplete
		}
		collector.updateQuotaThresholds(&quota)
		beforeDesired := collector.quotaDesired(*current, now)
		afterDesired := collector.quotaDesired(quota, now)
		checkpoint := forceCheckpoint || now.Sub(quota.LastCheckpointAt) >= checkpointCadence ||
			beforeDesired != afterDesired || len(quota.ReachedThresholds) != len(current.ReachedThresholds)
		if !checkpoint {
			*current = quota
			continue
		}
		quota.LastCheckpointAt = now
		updates = append(updates, quota)
		indices = append(indices, index)
	}
	if len(updates) != 0 {
		if err := collector.store.saveQuotas(updates); err != nil {
			return err
		}
		for offset, index := range indices {
			collector.quotas[index] = updates[offset]
		}
	}
	collector.wakeQuota()
	return nil
}

func (collector *Collector) finishQuotaSourceLocked(source *sourceRecord) error {
	return collector.updateQuotasForSourcesLocked(map[domain.MeterSourceID]*sourceRecord{source.SourceID: source}, true)
}

func (collector *Collector) updateQuotaThresholds(quota *quotaRecord) {
	if quota.Plan.IncludedBytes == 0 {
		return
	}
	counted, err := domain.CountedTraffic(quota.IngressBytes, quota.EgressBytes, quota.Plan.Policy.Direction)
	if err != nil {
		quota.EvidenceError = "meter_counter_overflow"
		return
	}
	for _, basisPoints := range quota.Plan.Policy.WarningThresholdsBasisPoints {
		if counted < quotaThreshold(quota.Plan.IncludedBytes, basisPoints) ||
			slices.Contains(quota.ReachedThresholds, basisPoints) {
			continue
		}
		quota.ReachedThresholds = append(quota.ReachedThresholds, basisPoints)
	}
}

func quotaThreshold(included domain.Bytes, basisPoints uint16) domain.Bytes {
	whole := uint64(included) / 10_000
	remainder := uint64(included) % 10_000
	return domain.Bytes(whole*uint64(basisPoints) + remainder*uint64(basisPoints)/10_000)
}

func (collector *Collector) quotaDesired(quota quotaRecord, now time.Time) bool {
	if !now.Before(quota.Plan.EndsAt) || quota.Plan.IncludedBytes == 0 ||
		quota.Plan.Policy.Enforcement == domain.TrafficEnforcementNone {
		return false
	}
	active := false
	for _, cursor := range quota.Cursors {
		active = active || cursor.Active
	}
	if !active {
		return false
	}
	if quota.EvidenceError != "" || collector.store.Status().IntegrityFailed {
		// Preserve a confirmed or pending restriction while counters are unreliable.
		return quota.Enforced || quota.PendingEffect != nil && *quota.PendingEffect
	}
	counted, err := domain.CountedTraffic(quota.IngressBytes, quota.EgressBytes, quota.Plan.Policy.Direction)
	return err == nil && counted >= quota.Plan.IncludedBytes
}

type quotaAction struct {
	plan    nodeproto.MeterQuotaPlan
	enforce bool
}

func (collector *Collector) runQuotas(ctx context.Context) {
	ticker := time.NewTicker(quotaRetryCadence)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-collector.quotaWake:
		case <-ticker.C:
		}
		for {
			action, enforcer, ok := collector.nextQuotaAction(time.Now().UTC())
			if !ok {
				break
			}
			var err error
			if enforcer == nil {
				err = fmt.Errorf("Meter quota enforcer is unavailable")
			} else {
				actionContext, cancel := context.WithTimeout(ctx, 30*time.Second)
				err = enforcer.ApplyUsageQuota(actionContext, action.plan, action.enforce)
				cancel()
			}
			collector.finishQuotaAction(action, err, time.Now().UTC())
		}
	}
}

func (collector *Collector) nextQuotaAction(now time.Time) (quotaAction, QuotaEnforcer, bool) {
	collector.mu.Lock()
	defer collector.mu.Unlock()
	for index := range collector.quotas {
		quota := &collector.quotas[index]
		desired := collector.quotaDesired(*quota, now)
		needsAction := quota.PendingEffect != nil || desired != quota.Enforced || desired && quota.dirty
		if !needsAction || quota.NextAttemptAt.After(now) {
			continue
		}
		if quota.PendingEffect == nil || *quota.PendingEffect != desired {
			pending := *quota
			pending.PendingEffect = new(desired)
			if err := collector.store.saveQuotas([]quotaRecord{pending}); err != nil {
				quota.ActionError = "meter_store_unavailable"
				quota.NextAttemptAt = now.Add(quotaRetryCadence)
				return quotaAction{}, collector.enforcer, false
			}
			*quota = pending
		}
		// Consume the refresh before releasing the lock so changes during apply survive completion.
		quota.dirty = false
		return quotaAction{plan: quota.executionPlan(), enforce: desired}, collector.enforcer, true
	}
	return quotaAction{}, collector.enforcer, false
}

func (collector *Collector) finishQuotaAction(action quotaAction, actionErr error, now time.Time) {
	collector.mu.Lock()
	defer collector.mu.Unlock()
	index := collector.quotaIndexLocked(action.plan.CycleID, action.plan.BindingGeneration)
	if index < 0 || !sameQuotaPlan(collector.quotas[index].Plan, action.plan) {
		return
	}
	original := collector.quotas[index]
	quota := original
	if actionErr != nil {
		quota.ActionError = "quota_enforcement_failed"
		if errors.Is(actionErr, ErrQuotaBaseUnavailable) {
			quota.ActionError = "quota_base_unavailable"
		}
		quota.NextAttemptAt = now.Add(quotaRetryCadence)
	} else {
		quota.Enforced = action.enforce
		quota.PendingEffect = nil
		quota.ActionError = ""
		quota.NextAttemptAt = time.Time{}
		if action.enforce {
			applied := now.UTC()
			quota.AppliedAt = &applied
		}
	}
	quota.ObservedAt = laterTime(quota.ObservedAt, now)
	quota.LastCheckpointAt = now
	if err := collector.store.saveQuotas([]quotaRecord{quota}); err != nil {
		// Provider success is not a durable fact until the local store commits.
		// Keep the previous state so the idempotent action is retried in either
		// direction instead of reporting an uncommitted transition.
		original.ActionError = "meter_store_unavailable"
		original.NextAttemptAt = now.Add(quotaRetryCadence)
		original.ObservedAt = laterTime(original.ObservedAt, now)
		collector.quotas[index] = original
		return
	}
	collector.quotas[index] = quota
}

func (quota quotaRecord) protocol() nodeproto.MeterQuotaState {
	counted, _ := domain.CountedTraffic(quota.IngressBytes, quota.EgressBytes, quota.Plan.Policy.Direction)
	active := 0
	for _, cursor := range quota.Cursors {
		if cursor.Active {
			active++
		}
	}
	errorCode := quota.EvidenceError
	if errorCode == "" {
		errorCode = quota.ActionError
	}
	if errorCode == "" && quota.PendingEffect != nil {
		errorCode = "quota_enforcement_pending"
	}
	return nodeproto.MeterQuotaState{
		CycleID: quota.Plan.CycleID, ServerID: quota.Plan.Target.ServerID,
		BindingGeneration: quota.Plan.BindingGeneration,
		IngressBytes:      quota.IngressBytes, EgressBytes: quota.EgressBytes, CountedBytes: counted,
		IncludedBytes: quota.Plan.IncludedBytes, ReachedThresholdBasisPoints: slices.Clone(quota.ReachedThresholds),
		ActiveSources: uint8(active), Enforced: quota.Enforced, ObservedAt: quota.ObservedAt,
		AppliedAt: quota.AppliedAt, ErrorCode: errorCode,
	}
}

func validateQuotaRecord(quota quotaRecord) error {
	if quota.SchemaVersion != quotaSchemaVersion || quota.Plan.Validate() != nil ||
		quota.ObservedAt.IsZero() || quota.LastCheckpointAt.IsZero() || len(quota.Cursors) > 8 ||
		quota.IngressBytes < quota.Plan.CarryIngressBytes || quota.EgressBytes < quota.Plan.CarryEgressBytes ||
		quota.EvidenceError != "" && !safeID(quota.EvidenceError) ||
		quota.ActionError != "" && !safeID(quota.ActionError) || quota.Enforced && quota.AppliedAt == nil {
		return fmt.Errorf("Meter quota record is invalid")
	}
	if quota.Endpoint != nil {
		plan := quota.executionPlan()
		if len(plan.NICs) > 8 {
			return fmt.Errorf("Meter quota endpoint is invalid")
		}
		// An endpoint may have no allowance NIC after a deletion. Validate the
		// execution shape without requiring it to start a new accounting cycle.
		if len(plan.NICs) != 0 {
			if plan.ValidateExecution() != nil {
				return fmt.Errorf("Meter quota endpoint is invalid")
			}
		}
	}
	seenSources := make(map[domain.MeterSourceID]struct{}, len(quota.Cursors))
	seenNICs := make(map[domain.NICID]bool, len(quota.Cursors))
	for _, cursor := range quota.Cursors {
		if !safeID(string(cursor.SourceID)) || !safeID(string(cursor.NICID)) ||
			!quotaNICCounts(quota.executionPlan(), cursor.NICID) {
			return fmt.Errorf("Meter quota cursor is invalid")
		}
		if _, exists := seenSources[cursor.SourceID]; exists {
			return fmt.Errorf("Meter quota cursor is duplicated")
		}
		seenSources[cursor.SourceID] = struct{}{}
		if seenNICs[cursor.NICID] {
			return fmt.Errorf("Meter quota NIC cursor is duplicated")
		}
		seenNICs[cursor.NICID] = true
	}
	if !slices.IsSorted(quota.ReachedThresholds) || len(quota.ReachedThresholds) > 8 {
		return fmt.Errorf("Meter quota threshold facts are invalid")
	}
	for _, reached := range quota.ReachedThresholds {
		if !slices.Contains(quota.Plan.Policy.WarningThresholdsBasisPoints, reached) {
			return fmt.Errorf("Meter quota threshold is absent from its policy")
		}
	}
	return nil
}

func addQuotaDelta(quota *quotaRecord, ingress, egress domain.Bytes) error {
	if ^domain.Bytes(0)-quota.IngressBytes < ingress || ^domain.Bytes(0)-quota.EgressBytes < egress {
		return fmt.Errorf("Meter quota byte counter overflow")
	}
	quota.IngressBytes += ingress
	quota.EgressBytes += egress
	return nil
}

func quotaNICCounts(plan nodeproto.MeterQuotaPlan, nicID domain.NICID) bool {
	for _, nic := range plan.NICs {
		if nic.NICID == nicID {
			return nic.CountsTowardAllowance
		}
	}
	return false
}

func sameQuotaPlan(left, right nodeproto.MeterQuotaPlan) bool {
	return left.CycleID == right.CycleID && left.Target.Equal(right.Target) &&
		left.BindingGeneration == right.BindingGeneration && left.StartedAt.Equal(right.StartedAt) &&
		left.EndsAt.Equal(right.EndsAt) && left.IncludedBytes == right.IncludedBytes &&
		left.Policy.Direction == right.Policy.Direction && left.Policy.Enforcement == right.Policy.Enforcement &&
		left.Policy.EnforcementRateKbps == right.Policy.EnforcementRateKbps &&
		slices.Equal(left.Policy.WarningThresholdsBasisPoints, right.Policy.WarningThresholdsBasisPoints)
}

// Only cursors and thresholds are edited in place. Plans are immutable and
// endpoint and pending effect changes replace the entire value.
func cloneQuota(quota quotaRecord) quotaRecord {
	quota.Cursors = slices.Clone(quota.Cursors)
	quota.ReachedThresholds = slices.Clone(quota.ReachedThresholds)
	return quota
}

func laterTime(left, right time.Time) time.Time {
	if right.After(left) {
		return right.UTC()
	}
	return left.UTC()
}

func (collector *Collector) wakeQuota() {
	select {
	case collector.quotaWake <- struct{}{}:
	default:
	}
}
