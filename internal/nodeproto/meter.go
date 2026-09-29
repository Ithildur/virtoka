package nodeproto

import (
	"fmt"
	"net"
	"strings"
	"time"

	"github.com/Ithildur/virtoka/internal/domain"
)

// MeterNIC identifies one platform-owned NIC without accepting a Host
// interface name from the Manager.
type MeterNIC struct {
	NICID       domain.NICID `json:"nic_id"`
	DeviceIndex uint8        `json:"device_index"`
	MAC         string       `json:"mac"`
}

// MeterMapRequest asks the Provider Driver to resolve every active platform
// NIC to a local accounting point. Allowance inclusion remains a central Network policy.
type MeterMapRequest struct {
	Target            ServerTarget `json:"target"`
	BindingGeneration uint64       `json:"binding_generation"`
	NICs              []MeterNIC   `json:"nics"`
	// IncludePaused maps Native host interfaces that still exist while the
	// guest is paused, including the destination before live migration resumes.
	IncludePaused bool `json:"include_paused,omitempty"`
}

// Validate rejects arbitrary interface selection and duplicate NIC identity.
func (request MeterMapRequest) Validate() error {
	if request.Target.Validate() != nil || request.BindingGeneration == 0 || len(request.NICs) == 0 || len(request.NICs) > 8 {
		return fmt.Errorf("Meter map request is invalid")
	}
	seenIDs := make(map[domain.NICID]struct{}, len(request.NICs))
	var seenIndexes [8]bool
	for _, nic := range request.NICs {
		mac, err := net.ParseMAC(nic.MAC)
		if !nodeIdentifierPattern.MatchString(string(nic.NICID)) || nic.DeviceIndex >= 8 || err != nil ||
			len(mac) != 6 || net.HardwareAddr(mac).String() != nic.MAC {
			return fmt.Errorf("Meter NIC is invalid")
		}
		if _, exists := seenIDs[nic.NICID]; exists {
			return fmt.Errorf("Meter NIC identity is duplicated")
		}
		if seenIndexes[nic.DeviceIndex] {
			return fmt.Errorf("Meter NIC device index is duplicated")
		}
		seenIDs[nic.NICID] = struct{}{}
		seenIndexes[nic.DeviceIndex] = true
	}
	return nil
}

// MeterLink is one Driver-verified host-side accounting point. Counter values
// are already converted to the Server's ingress/egress direction.
type MeterLink struct {
	NICID          domain.NICID              `json:"nic_id"`
	DeviceIndex    uint8                     `json:"device_index"`
	NetworkNS      string                    `json:"network_namespace"`
	InterfaceIndex uint32                    `json:"interface_index"`
	NICMAC         string                    `json:"nic_mac"`
	InterfaceMAC   string                    `json:"interface_mac"`
	DiagnosticName string                    `json:"diagnostic_name"`
	CounterMap     string                    `json:"counter_map"`
	CalibrationID  domain.MeterCalibrationID `json:"calibration_id"`
	IngressBytes   domain.Bytes              `json:"ingress_bytes"`
	EgressBytes    domain.Bytes              `json:"egress_bytes"`
	ObservedAt     time.Time                 `json:"observed_at"`
	MonotonicNanos uint64                    `json:"monotonic_nanos"`
}

// MeterMapping contains the provider's live accounting points in request order.
type MeterMapping struct {
	Running bool
	Links   []MeterLink
}

// Matches checks the provider's kernel observations against the validated request.
func (mapping MeterMapping) Matches(request MeterMapRequest) bool {
	if !mapping.Running {
		return len(mapping.Links) == 0
	}
	if len(mapping.Links) != len(request.NICs) {
		return false
	}
	for i, link := range mapping.Links {
		nic := request.NICs[i]
		mac, err := net.ParseMAC(link.InterfaceMAC)
		if link.NICID != nic.NICID || link.DeviceIndex != nic.DeviceIndex || link.NICMAC != nic.MAC ||
			link.NetworkNS != "root" || link.InterfaceIndex == 0 || err != nil || len(mac) != 6 || mac.String() != link.InterfaceMAC ||
			!pveInterfacePattern.MatchString(link.DiagnosticName) || link.CounterMap != "host_rx_server_egress" ||
			!link.CalibrationID.Valid() || link.ObservedAt.IsZero() || link.MonotonicNanos == 0 {
			return false
		}
	}
	return true
}

// MeterSourceState is the Node-owned durable counter-series identity. The
// Manager persists this exact ID only after the source_start record is durable.
type MeterSourceState struct {
	SourceID          domain.MeterSourceID      `json:"source_id"`
	ServerID          domain.ServerID           `json:"server_id"`
	NICID             domain.NICID              `json:"nic_id"`
	BindingGeneration uint64                    `json:"binding_generation"`
	HostBootID        string                    `json:"host_boot_id"`
	NetworkNS         string                    `json:"network_namespace"`
	InterfaceIndex    uint32                    `json:"interface_index"`
	NICMAC            string                    `json:"nic_mac"`
	InterfaceMAC      string                    `json:"interface_mac"`
	DiagnosticName    string                    `json:"diagnostic_name"`
	CounterMap        string                    `json:"counter_map"`
	CalibrationID     domain.MeterCalibrationID `json:"calibration_id"`
	CounterEpoch      uint64                    `json:"counter_epoch"`
	StartSequence     uint64                    `json:"start_sequence"`
	EndSequence       uint64                    `json:"end_sequence,omitempty"`
	StartedAt         time.Time                 `json:"started_at"`
	EndedAt           *time.Time                `json:"ended_at,omitempty"`
	EndBoundary       domain.CounterBoundary    `json:"end_boundary,omitempty"`
	Incomplete        bool                      `json:"incomplete"`
	IncompleteReason  string                    `json:"incomplete_reason,omitempty"`
}

// Validate checks one local source history row without trusting its backend
// diagnostic name as identity.
func (source MeterSourceState) Validate() error {
	nicMAC, nicErr := net.ParseMAC(source.NICMAC)
	interfaceMAC, interfaceErr := net.ParseMAC(source.InterfaceMAC)
	if !nodeIdentifierPattern.MatchString(string(source.SourceID)) ||
		!nodeIdentifierPattern.MatchString(string(source.ServerID)) ||
		!nodeIdentifierPattern.MatchString(string(source.NICID)) || source.BindingGeneration == 0 ||
		!bootIDPattern.MatchString(source.HostBootID) || source.NetworkNS != "root" || source.InterfaceIndex == 0 ||
		nicErr != nil || len(nicMAC) != 6 || net.HardwareAddr(nicMAC).String() != source.NICMAC ||
		interfaceErr != nil || len(interfaceMAC) != 6 || net.HardwareAddr(interfaceMAC).String() != source.InterfaceMAC ||
		!pveInterfacePattern.MatchString(source.DiagnosticName) || source.CounterMap != "host_rx_server_egress" ||
		!source.CalibrationID.Valid() ||
		source.CounterEpoch == 0 || source.StartSequence == 0 || source.StartedAt.IsZero() {
		return fmt.Errorf("Meter source state is invalid")
	}
	if source.EndedAt == nil {
		if source.EndBoundary != domain.CounterBoundaryNone || source.Incomplete ||
			source.IncompleteReason != "" || source.EndSequence != 0 {
			return fmt.Errorf("active Meter source has terminal state")
		}
		return nil
	}
	if source.EndedAt.Before(source.StartedAt) || source.EndBoundary == domain.CounterBoundaryNone ||
		(!source.Incomplete && (source.EndSequence < source.StartSequence || source.IncompleteReason != "")) ||
		(source.Incomplete && (source.EndSequence != 0 || source.IncompleteReason == "" ||
			len(source.IncompleteReason) > 128 || strings.ContainsAny(source.IncompleteReason, "\x00\r\n"))) {
		return fmt.Errorf("ended Meter source is invalid")
	}
	return nil
}

// MeterSourceEnsureRequest reconciles every NIC of one Server from one live mapping.
type MeterSourceEnsureRequest struct {
	InstallationID string          `json:"installation_id"`
	Map            MeterMapRequest `json:"map"`
	Quota          *MeterQuotaPlan `json:"quota,omitempty"`
}

func (request MeterSourceEnsureRequest) Validate() error {
	if !nodeIdentifierPattern.MatchString(request.InstallationID) || request.Map.Validate() != nil {
		return fmt.Errorf("Meter source ensure request is invalid")
	}
	plan := request.Quota
	if plan == nil {
		return nil
	}
	if plan.Validate() != nil || !plan.Target.Equal(request.Map.Target) ||
		plan.BindingGeneration != request.Map.BindingGeneration || len(plan.NICs) != len(request.Map.NICs) {
		return fmt.Errorf("Meter quota does not match the Server mapping")
	}
	for i, nic := range request.Map.NICs {
		planned := plan.NICs[i]
		if planned.NICID != nic.NICID || planned.DeviceIndex != nic.DeviceIndex || planned.MAC != nic.MAC {
			return fmt.Errorf("Meter quota does not match the mapped NIC")
		}
	}
	return nil
}

// MeterSourceEnsureResponse returns active sources in the requested NIC order.
type MeterSourceEnsureResponse struct {
	Running bool               `json:"running"`
	Sources []MeterSourceState `json:"sources"`
}

func (response MeterSourceEnsureResponse) Matches(request MeterMapRequest) bool {
	if !response.Running {
		return len(response.Sources) == 0
	}
	if len(response.Sources) != len(request.NICs) {
		return false
	}
	for i, source := range response.Sources {
		if source.Validate() != nil || source.EndedAt != nil || source.ServerID != request.Target.ServerID ||
			source.BindingGeneration != request.BindingGeneration || source.NICID != request.NICs[i].NICID ||
			source.NICMAC != request.NICs[i].MAC {
			return false
		}
	}
	return true
}

// MeterSourceListRequest scopes local source history to one authenticated Node
// installation.
type MeterSourceListRequest struct {
	InstallationID string `json:"installation_id"`
}

func (request MeterSourceListRequest) Validate() error {
	if !nodeIdentifierPattern.MatchString(request.InstallationID) {
		return fmt.Errorf("Meter source list request is invalid")
	}
	return nil
}

// MeterSourceListResponse returns bounded local source history used for
// Manager crash reconciliation.
type MeterSourceListResponse struct {
	InstallationID string             `json:"installation_id"`
	HostBootID     string             `json:"host_boot_id"`
	Sources        []MeterSourceState `json:"sources"`
	Quotas         []MeterQuotaState  `json:"quotas"`
}

// MeterSourceAcknowledgeRequest confirms that terminal source state is durable
// centrally. It never acknowledges or deletes Usage records.
type MeterSourceAcknowledgeRequest struct {
	InstallationID string                 `json:"installation_id"`
	SourceIDs      []domain.MeterSourceID `json:"source_ids"`
}

func (request MeterSourceAcknowledgeRequest) Validate() error {
	if !nodeIdentifierPattern.MatchString(request.InstallationID) ||
		len(request.SourceIDs) == 0 || len(request.SourceIDs) > 256 {
		return fmt.Errorf("Meter source acknowledgement is invalid")
	}
	seen := make(map[domain.MeterSourceID]struct{}, len(request.SourceIDs))
	for _, sourceID := range request.SourceIDs {
		if !nodeIdentifierPattern.MatchString(string(sourceID)) {
			return fmt.Errorf("Meter source acknowledgement identity is invalid")
		}
		if _, exists := seen[sourceID]; exists {
			return fmt.Errorf("Meter source acknowledgement is duplicated")
		}
		seen[sourceID] = struct{}{}
	}
	return nil
}

// MeterSourceAcknowledgeResponse confirms checkpoint reclamation. Usage
// records remain protected by the independent global sequence ACK.
type MeterSourceAcknowledgeResponse struct {
	InstallationID string `json:"installation_id"`
	Acknowledged   uint32 `json:"acknowledged"`
}

// MeterBoundaryPlanRequest schedules one accounting boundary on already
// verified local MeterSource identities. It cannot select a host interface.
type MeterBoundaryPlanRequest struct {
	InstallationID string                 `json:"installation_id"`
	SourceIDs      []domain.MeterSourceID `json:"source_ids"`
	BoundaryAt     time.Time              `json:"boundary_at"`
	Quota          MeterQuotaPlan         `json:"quota"`
}

// Validate rejects unbounded, duplicated, or ambiguous source plans.
func (request MeterBoundaryPlanRequest) Validate() error {
	if !nodeIdentifierPattern.MatchString(request.InstallationID) || request.BoundaryAt.IsZero() ||
		len(request.SourceIDs) == 0 || len(request.SourceIDs) > 256 || request.Quota.Validate() != nil ||
		!request.BoundaryAt.Equal(request.Quota.EndsAt) {
		return fmt.Errorf("Meter boundary plan is invalid")
	}
	seen := make(map[domain.MeterSourceID]struct{}, len(request.SourceIDs))
	for _, sourceID := range request.SourceIDs {
		if !nodeIdentifierPattern.MatchString(string(sourceID)) {
			return fmt.Errorf("Meter boundary source identity is invalid")
		}
		if _, exists := seen[sourceID]; exists {
			return fmt.Errorf("Meter boundary plan contains a duplicate source")
		}
		seen[sourceID] = struct{}{}
	}
	return nil
}

// MeterQuotaNIC is one platform-owned NIC affected by a local quota action.
// Host interface names remain Node-owned and never cross this boundary.
type MeterQuotaNIC struct {
	NICID                 domain.NICID `json:"nic_id"`
	DeviceIndex           uint8        `json:"device_index"`
	MAC                   string       `json:"mac"`
	BaseRateLimitBPS      domain.Bytes `json:"base_rate_limit_bps"` // PVE only. Native restores the committed NIC policy.
	CountsTowardAllowance bool         `json:"counts_toward_allowance"`
}

// MeterQuotaPlan supplies immutable cycle policy to the Node that owns the
// fine-grained counters. Carry values are the already confirmed prefix from a
// previous Node or from recovery; they are consumed only when the local cycle
// accumulator is first created.
type MeterQuotaPlan struct {
	CycleID           string               `json:"cycle_id"`
	Target            ServerTarget         `json:"target"`
	BindingGeneration uint64               `json:"binding_generation"`
	StartedAt         time.Time            `json:"started_at"`
	EndsAt            time.Time            `json:"ends_at"`
	IncludedBytes     domain.Bytes         `json:"included_bytes"`
	Policy            domain.TrafficPolicy `json:"policy"`
	CarryIngressBytes domain.Bytes         `json:"carry_ingress_bytes"`
	CarryEgressBytes  domain.Bytes         `json:"carry_egress_bytes"`
	NICs              []MeterQuotaNIC      `json:"nics"`
}

// Validate rejects an ambiguous cycle, unsupported Provider NIC rate, or a
// plan without an allowance-counted accounting point.
func (plan MeterQuotaPlan) Validate() error {
	return plan.validate(true)
}

// ValidateExecution accepts a changed endpoint without requiring an allowance
// NIC; the immutable cycle still owns its original validated accounting policy.
func (plan MeterQuotaPlan) ValidateExecution() error {
	return plan.validate(false)
}

func (plan MeterQuotaPlan) validate(requireAllowance bool) error {
	if !nodeIdentifierPattern.MatchString(plan.CycleID) || plan.Target.Validate() != nil ||
		plan.BindingGeneration == 0 || plan.StartedAt.IsZero() || !plan.EndsAt.After(plan.StartedAt) ||
		plan.EndsAt.After(plan.StartedAt.AddDate(10, 0, 0)) || plan.Policy.Validate() != nil ||
		len(plan.NICs) == 0 || len(plan.NICs) > 8 {
		return fmt.Errorf("Meter quota plan is invalid")
	}
	if _, err := domain.CountedTraffic(plan.CarryIngressBytes, plan.CarryEgressBytes, plan.Policy.Direction); err != nil {
		return fmt.Errorf("Meter quota carry exceeds the supported byte range")
	}
	seenIDs := make(map[domain.NICID]struct{}, len(plan.NICs))
	var seenIndexes [8]bool
	allowanceNICs := 0
	for _, nic := range plan.NICs {
		mac, err := net.ParseMAC(nic.MAC)
		if !nodeIdentifierPattern.MatchString(string(nic.NICID)) || nic.DeviceIndex >= 8 ||
			err != nil || len(mac) != 6 || net.HardwareAddr(mac).String() != nic.MAC ||
			uint64(nic.BaseRateLimitBPS)%1_000 != 0 || nic.BaseRateLimitBPS > 100_000_000_000 {
			return fmt.Errorf("Meter quota NIC is invalid")
		}
		if _, exists := seenIDs[nic.NICID]; exists {
			return fmt.Errorf("Meter quota NIC identity is duplicated")
		}
		if seenIndexes[nic.DeviceIndex] {
			return fmt.Errorf("Meter quota NIC index is duplicated")
		}
		seenIDs[nic.NICID] = struct{}{}
		seenIndexes[nic.DeviceIndex] = true
		if nic.CountsTowardAllowance {
			allowanceNICs++
		}
	}
	if requireAllowance && allowanceNICs == 0 {
		return fmt.Errorf("Meter quota plan has no allowance-counted NIC")
	}
	return nil
}

// MeterQuotaState is the Node-owned quota fact projected by the Panel. It is
// not a command and cannot be used to make the Node apply an action.
type MeterQuotaState struct {
	CycleID                     string          `json:"cycle_id"`
	ServerID                    domain.ServerID `json:"server_id"`
	BindingGeneration           uint64          `json:"binding_generation"`
	IngressBytes                domain.Bytes    `json:"ingress_bytes"`
	EgressBytes                 domain.Bytes    `json:"egress_bytes"`
	CountedBytes                domain.Bytes    `json:"counted_bytes"`
	IncludedBytes               domain.Bytes    `json:"included_bytes"`
	ReachedThresholdBasisPoints []uint16        `json:"reached_threshold_basis_points"`
	ActiveSources               uint8           `json:"active_sources"`
	Enforced                    bool            `json:"enforced"`
	ObservedAt                  time.Time       `json:"observed_at"`
	AppliedAt                   *time.Time      `json:"applied_at,omitempty"`
	ErrorCode                   string          `json:"error_code,omitempty"`
}

// Validate checks the compact fact independently from the Panel's cycle row.
func (state MeterQuotaState) Validate() error {
	if !nodeIdentifierPattern.MatchString(state.CycleID) ||
		!nodeIdentifierPattern.MatchString(string(state.ServerID)) || state.BindingGeneration == 0 ||
		state.ObservedAt.IsZero() || state.ActiveSources > 8 || len(state.ReachedThresholdBasisPoints) > 8 ||
		state.ErrorCode != "" && !nodeIdentifierPattern.MatchString(state.ErrorCode) ||
		state.Enforced && state.AppliedAt == nil {
		return fmt.Errorf("Meter quota state is invalid")
	}
	counted, err := domain.CountedTraffic(state.IngressBytes, state.EgressBytes, domain.TrafficDirectionBoth)
	if err != nil || counted < state.CountedBytes {
		return fmt.Errorf("Meter quota state byte totals are invalid")
	}
	var previous uint16
	for _, threshold := range state.ReachedThresholdBasisPoints {
		if threshold == 0 || threshold > 10_000 || threshold <= previous {
			return fmt.Errorf("Meter quota thresholds are invalid")
		}
		previous = threshold
	}
	return nil
}

// MeterQuotaRetireRequest transfers quota ownership away from one exact
// source Binding without changing the Provider-side restriction.
type MeterQuotaRetireRequest struct {
	InstallationID    string          `json:"installation_id"`
	CycleID           string          `json:"cycle_id"`
	ServerID          domain.ServerID `json:"server_id"`
	BindingGeneration uint64          `json:"binding_generation"`
}

// Validate rejects an ambiguous quota ownership transfer.
func (request MeterQuotaRetireRequest) Validate() error {
	if !nodeIdentifierPattern.MatchString(request.InstallationID) ||
		!nodeIdentifierPattern.MatchString(request.CycleID) ||
		!nodeIdentifierPattern.MatchString(string(request.ServerID)) || request.BindingGeneration == 0 {
		return fmt.Errorf("Meter quota retirement request is invalid")
	}
	return nil
}

// MeterQuotaRetireResponse makes the idempotent ownership transfer observable.
type MeterQuotaRetireResponse struct {
	CycleID           string          `json:"cycle_id"`
	ServerID          domain.ServerID `json:"server_id"`
	BindingGeneration uint64          `json:"binding_generation"`
	Retired           bool            `json:"retired"`
}

// Matches verifies that a response belongs to the requested quota owner.
func (response MeterQuotaRetireResponse) Matches(request MeterQuotaRetireRequest) bool {
	return request.Validate() == nil && response.CycleID == request.CycleID &&
		response.ServerID == request.ServerID && response.BindingGeneration == request.BindingGeneration
}

// MeterBoundaryPlanResponse confirms durable local scheduling.
type MeterBoundaryPlanResponse struct {
	InstallationID string    `json:"installation_id"`
	BoundaryAt     time.Time `json:"boundary_at"`
	Scheduled      uint32    `json:"scheduled"`
}

func (response MeterSourceListResponse) Validate() error {
	if !nodeIdentifierPattern.MatchString(response.InstallationID) || !bootIDPattern.MatchString(response.HostBootID) ||
		len(response.Sources) > 16_384 || len(response.Quotas) > 16_384 {
		return fmt.Errorf("Meter source list response is invalid")
	}
	seen := make(map[domain.MeterSourceID]struct{}, len(response.Sources))
	for _, source := range response.Sources {
		if source.Validate() != nil {
			return fmt.Errorf("Meter source list contains invalid state")
		}
		if _, exists := seen[source.SourceID]; exists {
			return fmt.Errorf("Meter source list contains duplicate identity")
		}
		seen[source.SourceID] = struct{}{}
	}
	seenQuotas := make(map[string]struct{}, len(response.Quotas))
	for _, quota := range response.Quotas {
		if quota.Validate() != nil {
			return fmt.Errorf("Meter source list contains invalid quota state")
		}
		key := fmt.Sprintf("%s/%d", quota.CycleID, quota.BindingGeneration)
		if _, exists := seenQuotas[key]; exists {
			return fmt.Errorf("Meter source list contains duplicate quota state")
		}
		seenQuotas[key] = struct{}{}
	}
	return nil
}

// MeterHistoryListRequest selects a bounded slice of the Node-owned
// one-minute counter history. Cursor is the local immutable history row ID.
type MeterHistoryListRequest struct {
	InstallationID string               `json:"installation_id"`
	SourceID       domain.MeterSourceID `json:"source_id"`
	From           time.Time            `json:"from"`
	Through        time.Time            `json:"through"`
	AfterCursor    uint64               `json:"after_cursor"`
	Limit          uint16               `json:"limit"`
}

func (request MeterHistoryListRequest) Validate() error {
	if !nodeIdentifierPattern.MatchString(request.InstallationID) ||
		!nodeIdentifierPattern.MatchString(string(request.SourceID)) || request.From.IsZero() ||
		!request.Through.After(request.From) || request.Through.Sub(request.From) > 31*24*time.Hour ||
		request.Limit == 0 || request.Limit > 360 {
		return fmt.Errorf("Meter history list request is invalid")
	}
	return nil
}

// MeterHistorySample is one validated Node-local fine-grained counter point.
type MeterHistorySample struct {
	CounterEpoch   uint64       `json:"counter_epoch"`
	ObservedAt     time.Time    `json:"observed_at"`
	MonotonicNanos uint64       `json:"monotonic_nanos"`
	IngressBytes   domain.Bytes `json:"ingress_bytes"`
	EgressBytes    domain.Bytes `json:"egress_bytes"`
}

// MeterHistoryListResponse returns only samples for the requested source.
// NextCursor is zero when the selected range is exhausted.
type MeterHistoryListResponse struct {
	InstallationID string               `json:"installation_id"`
	SourceID       domain.MeterSourceID `json:"source_id"`
	Samples        []MeterHistorySample `json:"samples"`
	NextCursor     uint64               `json:"next_cursor"`
}

func (response MeterHistoryListResponse) Validate() error {
	if !nodeIdentifierPattern.MatchString(response.InstallationID) ||
		!nodeIdentifierPattern.MatchString(string(response.SourceID)) || len(response.Samples) > 360 {
		return fmt.Errorf("Meter history list response is invalid")
	}
	var previous MeterHistorySample
	for index, sample := range response.Samples {
		if sample.CounterEpoch == 0 || sample.ObservedAt.IsZero() || sample.MonotonicNanos == 0 ||
			index > 0 && (sample.CounterEpoch != previous.CounterEpoch ||
				!sample.ObservedAt.After(previous.ObservedAt) || sample.MonotonicNanos <= previous.MonotonicNanos ||
				sample.IngressBytes < previous.IngressBytes || sample.EgressBytes < previous.EgressBytes) {
			return fmt.Errorf("Meter history sample is invalid")
		}
		previous = sample
	}
	return nil
}

// MeterSourceStopRequest forces a terminal sample before a lifecycle boundary.
type MeterSourceStopRequest struct {
	InstallationID string                 `json:"installation_id"`
	SourceID       domain.MeterSourceID   `json:"source_id"`
	Boundary       domain.CounterBoundary `json:"boundary"`
}

func (request MeterSourceStopRequest) Validate() error {
	if !nodeIdentifierPattern.MatchString(request.InstallationID) || !nodeIdentifierPattern.MatchString(string(request.SourceID)) {
		return fmt.Errorf("Meter source stop identity is invalid")
	}
	switch request.Boundary {
	case domain.CounterBoundaryInterface, domain.CounterBoundaryServerStop,
		domain.CounterBoundaryMigration, domain.CounterBoundaryNodeUpdate:
		return nil
	default:
		return fmt.Errorf("Meter source stop boundary is invalid")
	}
}

// MeterPullRequest asks for a bounded global sequence range from the local
// transmission queue or retained Node history.
type MeterPullRequest struct {
	InstallationID string `json:"installation_id"`
	AfterSequence  uint64 `json:"after_sequence"`
	MaximumRecords uint32 `json:"maximum_records"`
	MaximumBytes   uint64 `json:"maximum_bytes"`
}

// Validate bounds one read-only Meter outbox stream request.
func (request MeterPullRequest) Validate() error {
	if !nodeIdentifierPattern.MatchString(request.InstallationID) || request.MaximumRecords == 0 ||
		request.MaximumRecords > 5_000 || request.MaximumBytes < 1024 || request.MaximumBytes > 64<<20 {
		return fmt.Errorf("Meter pull request is invalid")
	}
	return nil
}

// MeterLedgerBatch carries replayable source identities with their exact
// immutable records. The source list is bounded by the record batch and lets a
// restored Panel rebuild facts that were acknowledged after its backup.
type MeterLedgerBatch struct {
	Sources []MeterSourceState   `json:"sources"`
	Records []domain.UsageRecord `json:"records"`
}

// MeterPullResponse describes the exact ledger batch carried by the
// response-role stream. It also exposes durable loss evidence.
type MeterPullResponse struct {
	InstallationID    string     `json:"installation_id"`
	SourceCount       uint32     `json:"source_count"`
	RecordCount       uint32     `json:"record_count"`
	FirstSequence     uint64     `json:"first_sequence,omitempty"`
	LastSequence      uint64     `json:"last_sequence,omitempty"`
	LocalAcknowledged uint64     `json:"local_acknowledged_sequence"`
	LatestSequence    uint64     `json:"latest_sequence"`
	IntegrityFailed   bool       `json:"integrity_failed"`
	IncompleteSince   *time.Time `json:"incomplete_since,omitempty"`
	IncompleteReason  string     `json:"incomplete_reason,omitempty"`
	RecoveredSince    *time.Time `json:"recovered_since,omitempty"`
	RecoveredReason   string     `json:"recovered_reason,omitempty"`
	RecoveredAt       *time.Time `json:"recovered_at,omitempty"`
}

// Validate rejects ambiguous record ranges and unbounded diagnostics.
func (response MeterPullResponse) Validate() error {
	if !nodeIdentifierPattern.MatchString(response.InstallationID) || response.RecordCount > 5_000 ||
		response.SourceCount > response.RecordCount ||
		response.LocalAcknowledged > response.LatestSequence || len(response.IncompleteReason) > 128 ||
		strings.ContainsAny(response.IncompleteReason, "\x00\r\n") ||
		(response.IntegrityFailed != (response.IncompleteSince != nil)) ||
		(response.IntegrityFailed != (response.IncompleteReason != "")) ||
		(response.RecoveredSince == nil) != (response.RecoveredReason == "") ||
		(response.RecoveredSince == nil) != (response.RecoveredAt == nil) ||
		len(response.RecoveredReason) > 128 || strings.ContainsAny(response.RecoveredReason, "\x00\r\n") {
		return fmt.Errorf("Meter pull response is invalid")
	}
	if response.RecoveredSince != nil && (response.RecoveredSince.IsZero() ||
		response.RecoveredAt.Before(*response.RecoveredSince)) {
		return fmt.Errorf("Meter recovery marker is invalid")
	}
	if response.RecordCount == 0 {
		if response.FirstSequence != 0 || response.LastSequence != 0 {
			return fmt.Errorf("empty Meter response has a sequence range")
		}
	} else if response.FirstSequence == 0 || response.LastSequence < response.FirstSequence ||
		response.LastSequence-response.FirstSequence+1 != uint64(response.RecordCount) ||
		response.LastSequence > response.LatestSequence {
		return fmt.Errorf("Meter response sequence range is invalid")
	}
	return nil
}

// MeterAcknowledgeRequest removes only a centrally committed contiguous prefix
// from the transmission queue. Retained Node history is independent.
type MeterAcknowledgeRequest struct {
	InstallationID string `json:"installation_id"`
	Sequence       uint64 `json:"sequence"`
}

// Validate checks the authenticated Node installation and nonzero prefix.
func (request MeterAcknowledgeRequest) Validate() error {
	if !nodeIdentifierPattern.MatchString(request.InstallationID) || request.Sequence == 0 {
		return fmt.Errorf("Meter acknowledgement is invalid")
	}
	return nil
}

// MeterAcknowledgeResponse is the local durable deletion watermark.
type MeterAcknowledgeResponse struct {
	InstallationID string `json:"installation_id"`
	Sequence       uint64 `json:"sequence"`
}

// MeterIntegrityRecoverRequest rotates every active counter source after the
// complete durable prefix of one exact sticky failure has been acknowledged.
type MeterIntegrityRecoverRequest struct {
	InstallationID string    `json:"installation_id"`
	ExpectedLatest uint64    `json:"expected_latest_sequence"`
	StartedAt      time.Time `json:"started_at"`
	Reason         string    `json:"reason"`
}

func (request MeterIntegrityRecoverRequest) Validate() error {
	if !nodeIdentifierPattern.MatchString(request.InstallationID) ||
		request.StartedAt.IsZero() || request.Reason == "" || len(request.Reason) > 128 ||
		strings.ContainsAny(request.Reason, "\x00\r\n") {
		return fmt.Errorf("Meter integrity recovery request is invalid")
	}
	return nil
}

// MeterIntegrityRecoverResponse is the durable source-rotation marker exposed
// by subsequent pulls until a later recovery supersedes it.
type MeterIntegrityRecoverResponse struct {
	InstallationID string    `json:"installation_id"`
	StartedAt      time.Time `json:"started_at"`
	Reason         string    `json:"reason"`
	RecoveredAt    time.Time `json:"recovered_at"`
	EndedSources   uint32    `json:"ended_sources"`
}

func (response MeterIntegrityRecoverResponse) Validate() error {
	if !nodeIdentifierPattern.MatchString(response.InstallationID) ||
		response.StartedAt.IsZero() || response.RecoveredAt.Before(response.StartedAt) ||
		response.Reason == "" || len(response.Reason) > 128 ||
		strings.ContainsAny(response.Reason, "\x00\r\n") ||
		response.EndedSources > domain.MeterMaximumActiveSources {
		return fmt.Errorf("Meter integrity recovery response is invalid")
	}
	return nil
}
