package domain

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"time"
)

// NICID is the stable platform identity of one Server network interface.
type NICID string

// MeterSourceID identifies one measured NIC counter-series incarnation.
type MeterSourceID string

// UsageReadinessState separates a manageable Server from one whose traffic
// allowance can be tracked reliably.
type UsageReadinessState string

const (
	UsageReadinessReady   UsageReadinessState = "ready"
	UsageReadinessBlocked UsageReadinessState = "blocked"
)

// UsageReadinessReason is a stable machine-readable activation blocker.
type UsageReadinessReason string

const (
	UsageReasonActivationPending UsageReadinessReason = "activation_pending"
	UsageReasonBindingMissing    UsageReadinessReason = "binding_missing"
	UsageReasonMeterPending      UsageReadinessReason = "meter_source_pending"
)

// UsageNICReadiness is the verified current counter identity for one NIC that
// counts toward the Plan allowance. A nil source blocks usage activation.
type UsageNICReadiness struct {
	NICID         NICID          `json:"nic_id"`
	MeterSourceID *MeterSourceID `json:"meter_source_id,omitzero"`
}

// UsageReadiness is the current usage activation projection. It is not a
// second Server lifecycle: management remains available while blocked.
type UsageReadiness struct {
	ServerID    ServerID             `json:"server_id"`
	State       UsageReadinessState  `json:"state"`
	Reason      UsageReadinessReason `json:"reason,omitempty"`
	Generation  uint64               `json:"generation"`
	NICs        []UsageNICReadiness  `json:"nics"`
	RequestedAt time.Time            `json:"requested_at"`
	ActivatedAt *time.Time           `json:"activated_at,omitempty"`
	EvaluatedAt time.Time            `json:"evaluated_at"`
}

const (
	// MeterMaximumActiveSources is the first supported per-Host NIC count.
	MeterMaximumActiveSources = MaximumManagedNICsPerHost
	// MeterStoreMaximumBytes is the fixed Node-local unacknowledged outbox limit.
	MeterStoreMaximumBytes Bytes = 4 << 30
	// MeterStoreAlertBytes raises capacity health before writes are endangered.
	MeterStoreAlertBytes Bytes = MeterStoreMaximumBytes * 70 / 100
	// MeterStoreProvisionStopBytes prevents new NIC ownership at 90% backlog.
	MeterStoreProvisionStopBytes Bytes = MeterStoreMaximumBytes * 90 / 100
)

// MeterCalibrationID identifies one runtime-validated and traffic-tested
// host-link topology. Unknown topologies cannot create measured sources.
type MeterCalibrationID string

const (
	MeterCalibrationPVEQEMUTapBridge    MeterCalibrationID = "pve_qemu_tap_bridge_v1"
	MeterCalibrationPVELXCVethBridge    MeterCalibrationID = "pve_lxc_veth_bridge_v1"
	MeterCalibrationNativeQEMUTapBridge MeterCalibrationID = "native_qemu_tap_bridge_v1"
)

// Valid reports whether the calibration is part of this release's tested
// accounting contract.
func (id MeterCalibrationID) Valid() bool {
	switch id {
	case MeterCalibrationPVEQEMUTapBridge, MeterCalibrationPVELXCVethBridge,
		MeterCalibrationNativeQEMUTapBridge:
		return true
	default:
		return false
	}
}

// MeterSource binds a host counter identity to a Server NIC and Binding generation.
type MeterSource struct {
	ID                    MeterSourceID      `json:"id"`
	ServerID              ServerID           `json:"server_id"`
	NICID                 NICID              `json:"nic_id"`
	ProviderID            ProviderID         `json:"provider_id"`
	HostID                HostID             `json:"host_id"`
	BindingGeneration     uint64             `json:"binding_generation"`
	InstallationID        string             `json:"installation_id"`
	HostBootID            string             `json:"host_boot_id"`
	NetworkNamespace      string             `json:"network_namespace"`
	InterfaceIndex        uint32             `json:"interface_index"`
	NICMAC                string             `json:"nic_mac"`
	InterfaceMAC          string             `json:"interface_mac"`
	CounterEpoch          uint64             `json:"counter_epoch"`
	CalibrationID         MeterCalibrationID `json:"calibration_id"`
	CountsTowardAllowance bool               `json:"counts_toward_allowance"`
	DiagnosticName        string             `json:"diagnostic_name,omitempty"`
	StartedAt             time.Time          `json:"started_at"`
	EndedAt               *time.Time         `json:"ended_at,omitempty"`
	EndBoundary           CounterBoundary    `json:"end_boundary,omitempty"`
	EndState              string             `json:"end_state,omitempty"`
	EndReason             string             `json:"end_reason,omitempty"`
}

// CounterBoundary identifies why an epoch or accounting interval ended.
type CounterBoundary string

const (
	CounterBoundaryNone        CounterBoundary = ""
	CounterBoundarySourceStart CounterBoundary = "source_start"
	CounterBoundaryCycle       CounterBoundary = "cycle"
	CounterBoundaryInterface   CounterBoundary = "interface"
	CounterBoundaryServerStop  CounterBoundary = "server_stop"
	CounterBoundaryMigration   CounterBoundary = "migration"
	CounterBoundaryHostRestart CounterBoundary = "host_restart"
	CounterBoundaryNodeUpdate  CounterBoundary = "node_update"
)

// UsageRecord is an append-only cumulative byte observation from a Node outbox.
type UsageRecord struct {
	HostID         HostID          `json:"host_id"`
	InstallationID string          `json:"installation_id"`
	Sequence       uint64          `json:"sequence"`
	SourceID       MeterSourceID   `json:"source_id"`
	CounterEpoch   uint64          `json:"counter_epoch"`
	ObservedAt     time.Time       `json:"observed_at"`
	MonotonicNanos uint64          `json:"monotonic_nanos"`
	IngressBytes   Bytes           `json:"ingress_bytes"`
	EgressBytes    Bytes           `json:"egress_bytes"`
	Boundary       CounterBoundary `json:"boundary,omitempty"`
	BoundaryAt     *time.Time      `json:"boundary_at,omitempty"`
	RecordVersion  uint32          `json:"record_version"`
	Checksum       string          `json:"checksum"`
}

// ExpectedChecksum returns the deterministic digest used by the Node outbox and
// central ledger. Checksum itself is deliberately excluded from the input.
func (record UsageRecord) ExpectedChecksum() (string, error) {
	if record.RecordVersion != 1 {
		return "", fmt.Errorf("unsupported usage record version %d", record.RecordVersion)
	}
	payload := struct {
		InstallationID string          `json:"installation_id"`
		Sequence       uint64          `json:"sequence"`
		SourceID       MeterSourceID   `json:"source_id"`
		CounterEpoch   uint64          `json:"counter_epoch"`
		ObservedAt     time.Time       `json:"observed_at"`
		MonotonicNanos uint64          `json:"monotonic_nanos"`
		IngressBytes   Bytes           `json:"ingress_bytes"`
		EgressBytes    Bytes           `json:"egress_bytes"`
		Boundary       CounterBoundary `json:"boundary"`
		BoundaryAt     *time.Time      `json:"boundary_at,omitempty"`
		RecordVersion  uint32          `json:"record_version"`
	}{
		InstallationID: record.InstallationID, Sequence: record.Sequence, SourceID: record.SourceID,
		CounterEpoch: record.CounterEpoch, ObservedAt: record.ObservedAt.UTC(),
		MonotonicNanos: record.MonotonicNanos, IngressBytes: record.IngressBytes,
		EgressBytes: record.EgressBytes, Boundary: record.Boundary,
		BoundaryAt: record.BoundaryAt, RecordVersion: record.RecordVersion,
	}
	if payload.BoundaryAt != nil {
		boundary := payload.BoundaryAt.UTC()
		payload.BoundaryAt = &boundary
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return "", fmt.Errorf("encode usage checksum payload: %w", err)
	}
	digest := sha256.Sum256(raw)
	return "sha256:" + hex.EncodeToString(digest[:]), nil
}

// UsageRecordRef identifies one immutable Node outbox record.
type UsageRecordRef struct {
	HostID         HostID `json:"host_id"`
	InstallationID string `json:"installation_id"`
	Sequence       uint64 `json:"sequence"`
}

// UsageRollupEvidence is one immutable compressed source interval retained
// after detailed counter samples leave the raw reconciliation window.
type UsageRollupEvidence struct {
	SourceID      MeterSourceID     `json:"source_id"`
	NICID         NICID             `json:"nic_id"`
	NICIndex      uint8             `json:"nic_index"`
	HostID        HostID            `json:"host_id"`
	HostName      string            `json:"host_name"`
	Resolution    string            `json:"resolution"`
	BucketAt      time.Time         `json:"bucket_at"`
	IngressBytes  Bytes             `json:"ingress_bytes"`
	EgressBytes   Bytes             `json:"egress_bytes"`
	FirstSequence uint64            `json:"first_sequence"`
	LastSequence  uint64            `json:"last_sequence"`
	Completeness  UsageCompleteness `json:"completeness"`
	Checksum      string            `json:"checksum"`
}

// UsageIntervalEvidence is the exact per-source interval fixed when a cycle
// is reconciled. It remains available after raw boundary retention expires.
type UsageIntervalEvidence struct {
	NICIndex      uint8             `json:"nic_index"`
	HostName      string            `json:"host_name"`
	StartedAt     time.Time         `json:"started_at"`
	EndedAt       time.Time         `json:"ended_at"`
	IngressBytes  Bytes             `json:"ingress_bytes"`
	EgressBytes   Bytes             `json:"egress_bytes"`
	FirstSequence uint64            `json:"first_sequence"`
	LastSequence  uint64            `json:"last_sequence"`
	Completeness  UsageCompleteness `json:"completeness"`
}

// UsageRecordEvidence adds operator-facing resource ownership to one exact
// immutable counter record without changing its checksum payload.
type UsageRecordEvidence struct {
	UsageRecord
	NICIndex uint8  `json:"nic_index"`
	HostName string `json:"host_name"`
}

// UsageCycleEvidence is a bounded operator view. Raw contains cumulative
// counter facts; Rollups contain interval deltas; Boundaries remain exact.
type UsageCycleEvidence struct {
	CycleID    string                  `json:"cycle_id"`
	Resolution string                  `json:"resolution"`
	From       time.Time               `json:"from"`
	Through    time.Time               `json:"through"`
	Raw        []UsageRecordEvidence   `json:"raw"`
	Rollups    []UsageRollupEvidence   `json:"rollups"`
	Intervals  []UsageIntervalEvidence `json:"intervals"`
	Boundaries []UsageRecordEvidence   `json:"boundaries"`
}

// UsageGap is an unacknowledged Node outbox range whose traffic cannot be inferred.
type UsageGap struct {
	ID                   string     `json:"id"`
	HostID               HostID     `json:"host_id"`
	InstallationID       string     `json:"installation_id"`
	FirstMissingSequence uint64     `json:"first_missing_sequence"`
	LastMissingSequence  uint64     `json:"last_missing_sequence"`
	ObservedAfter        *time.Time `json:"observed_after,omitempty"`
	ObservedBefore       *time.Time `json:"observed_before,omitempty"`
	Reason               string     `json:"reason"`
	DetectedAt           time.Time  `json:"detected_at"`
	ResolvedAt           *time.Time `json:"resolved_at,omitempty"`
	Resolution           string     `json:"resolution,omitempty"`
}

// MeterIntegrityEvent is sticky Host-local loss evidence that cannot be
// represented as one missing global outbox sequence.
type MeterIntegrityEvent struct {
	ID             string     `json:"id"`
	HostID         HostID     `json:"host_id"`
	InstallationID string     `json:"installation_id"`
	StartedAt      time.Time  `json:"started_at"`
	Reason         string     `json:"reason"`
	DetectedAt     time.Time  `json:"detected_at"`
	ResolvedAt     *time.Time `json:"resolved_at,omitempty"`
	Resolution     string     `json:"resolution,omitempty"`
}

// MeterSeriesSummary exposes bounded accounting health without treating a
// backend interface name as business identity.
type MeterSeriesSummary struct {
	SourceID       MeterSourceID `json:"source_id"`
	ServerID       ServerID      `json:"server_id"`
	ServerName     string        `json:"server_name"`
	NICID          NICID         `json:"nic_id"`
	CounterEpoch   uint64        `json:"counter_epoch"`
	State          string        `json:"state"`
	Problem        string        `json:"problem,omitempty"`
	StartedAt      time.Time     `json:"started_at"`
	LastObservedAt *time.Time    `json:"last_observed_at,omitempty"`
	EndedAt        *time.Time    `json:"ended_at,omitempty"`
}

// HostMeterStatus is the bounded central ledger view for one Node
// installation. Backlog bytes remain part of HostHealth.
type HostMeterStatus struct {
	HostID               HostID                `json:"host_id"`
	InstallationID       string                `json:"installation_id"`
	AcknowledgedSequence uint64                `json:"acknowledged_sequence"`
	UnresolvedGaps       []UsageGap            `json:"unresolved_gaps"`
	IntegrityEvents      []MeterIntegrityEvent `json:"integrity_events"`
	Series               []MeterSeriesSummary  `json:"series"`
}

// UsageCompleteness describes whether accounting evidence is sufficient.
type UsageCompleteness string

const (
	UsageCompletenessComplete   UsageCompleteness = "complete"
	UsageCompletenessIncomplete UsageCompleteness = "incomplete"
)

// UsageCycleState is the settlement lifecycle of a Server usage period.
type UsageCycleState string

const (
	UsageCycleStateOpen      UsageCycleState = "open"
	UsageCycleStateClosing   UsageCycleState = "closing"
	UsageCycleStateReady     UsageCycleState = "ready"
	UsageCycleStateFinalized UsageCycleState = "finalized"
)

// UsageCycle is the immutable-input traffic aggregate for one Server period.
type UsageCycle struct {
	ID                           string             `json:"id"`
	ServerID                     ServerID           `json:"server_id"`
	ServerName                   string             `json:"server_name"`
	OwnerID                      UserID             `json:"owner_id"`
	OwnerName                    string             `json:"owner_name"`
	PlanRevisionID               PlanRevisionID     `json:"plan_revision_id"`
	PlanName                     string             `json:"plan_name"`
	PlanRevisionNumber           uint64             `json:"plan_revision_number"`
	EntitlementID                string             `json:"entitlement_id"`
	TrafficPolicyHostID          HostID             `json:"-"`
	TrafficPolicyHostName        string             `json:"traffic_policy_host_name"`
	TrafficPolicyRevision        uint64             `json:"traffic_policy_revision"`
	StartedAt                    time.Time          `json:"started_at"`
	ScheduledEndAt               time.Time          `json:"scheduled_end_at"`
	EndsAt                       time.Time          `json:"ends_at"`
	CycleMonths                  uint16             `json:"cycle_months"`
	Direction                    TrafficDirection   `json:"direction"`
	State                        UsageCycleState    `json:"state"`
	IngressBytes                 Bytes              `json:"ingress_bytes"`
	EgressBytes                  Bytes              `json:"egress_bytes"`
	CountedBytes                 Bytes              `json:"counted_bytes"`
	IncludedBytes                Bytes              `json:"included_bytes"`
	WarningThresholdsBasisPoints []uint16           `json:"warning_thresholds_basis_points"`
	Enforcement                  TrafficEnforcement `json:"enforcement"`
	EnforcementRateKbps          uint32             `json:"enforcement_rate_kbps"`
	OverageBytes                 Bytes              `json:"overage_bytes"`
	QuotaBindingGeneration       uint64             `json:"quota_binding_generation"`
	QuotaCountedBytes            Bytes              `json:"quota_counted_bytes"`
	QuotaReachedThresholds       []uint16           `json:"quota_reached_thresholds"`
	QuotaActiveSources           uint8              `json:"quota_active_sources"`
	QuotaEnforced                bool               `json:"quota_enforced"`
	QuotaObservedAt              *time.Time         `json:"quota_observed_at,omitempty"`
	QuotaAppliedAt               *time.Time         `json:"quota_applied_at,omitempty"`
	QuotaErrorCode               string             `json:"quota_error_code,omitempty"`
	FinalizedAt                  *time.Time         `json:"finalized_at,omitempty"`
}

// UsageLineItem is an immutable usage export row.
type UsageLineItem struct {
	ID           string      `json:"id"`
	CycleID      string      `json:"cycle_id"`
	Kind         string      `json:"kind"`
	Quantity     SignedBytes `json:"quantity"`
	AdjustmentID string      `json:"adjustment_id,omitempty"`
	CreatedAt    time.Time   `json:"created_at"`
}

// UsageAdjustment is an append-only correction; it never mutates raw records or a finalized line item.
type UsageAdjustment struct {
	ID                string          `json:"id"`
	CycleID           string          `json:"cycle_id"`
	ReferencedRecord  *UsageRecordRef `json:"referenced_record,omitzero"`
	IngressBytesDelta SignedBytes     `json:"ingress_bytes_delta"`
	EgressBytesDelta  SignedBytes     `json:"egress_bytes_delta"`
	Actor             PrincipalRef    `json:"actor"`
	Reason            string          `json:"reason"`
	CreatedAt         time.Time       `json:"created_at"`
}

// UsageCycleDetail is the complete bounded usage projection. Raw counter
// records are deliberately excluded because they use a separate dispute API
// and retention contract.
type UsageCycleDetail struct {
	Cycle       UsageCycle        `json:"cycle"`
	LineItems   []UsageLineItem   `json:"line_items"`
	Adjustments []UsageAdjustment `json:"adjustments"`
}

// SignedBytes represents a correction across the full uint64 byte domain.
type SignedBytes struct {
	Negative  bool  `json:"negative"`
	Magnitude Bytes `json:"magnitude"`
}
