package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"time"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/nodeproto"
)

const maximumHostMeterDetails = 200

// HostMeterTarget is one current Server Binding with all active platform NICs.
// Allowance inclusion remains a central Network fact and never changes
// whether the Node preserves ingress and egress counters.
type HostMeterTarget struct {
	HostID           domain.HostID
	InstallationID   string
	StartBlocked     bool
	Power            domain.PowerState
	ProviderRevision string
	Map              nodeproto.MeterMapRequest
	Quota            *nodeproto.MeterQuotaPlan
}

// ListHostMeterTargets derives Meter intent from current Binding and NIC facts.
func (s *Platform) ListHostMeterTargets(ctx context.Context, hostID domain.HostID) ([]HostMeterTarget, error) {
	return s.hostMeterTargets(ctx, hostID, nil)
}

// GetServerMeterTarget reads only the binding being resumed after migration.
func (s *Platform) GetServerMeterTarget(ctx context.Context, hostID domain.HostID, serverID domain.ServerID) (HostMeterTarget, error) {
	targets, err := s.hostMeterTargets(ctx, hostID, &serverID)
	if err != nil {
		return HostMeterTarget{}, err
	}
	if len(targets) == 0 {
		return HostMeterTarget{}, ErrNotFound
	}
	return targets[0], nil
}

func (s *Platform) hostMeterTargets(ctx context.Context, hostID domain.HostID, filter *domain.ServerID) ([]HostMeterTarget, error) {
	if hostID <= 0 {
		return nil, fmt.Errorf("%w: Host ID must be positive", ErrInvalid)
	}
	rows, err := s.db.QueryContext(ctx, `SELECT
		host.installation_id, binding.server_id, binding.generation,
		COALESCE(observed.power_state, 'unknown'), COALESCE(observed.provider_revision, ''),
		binding.incarnation_id, binding.backend_kind, binding.pve_guest_type,
		binding.pve_vmid, binding.native_domain_uuid,
		nic.id, nic.device_index, nic.mac, nic.rate_policy_json,
		network.counts_toward_allowance,
		cycle.id, cycle.started_at, cycle.scheduled_end_at, cycle.direction,
		cycle.included_bytes, cycle.warning_thresholds_json, cycle.enforcement,
		cycle.enforcement_rate_kbps,
		CASE WHEN cycle.quota_carry_binding_generation = binding.generation
			THEN cycle.quota_carry_ingress_bytes ELSE cycle.ingress_bytes END,
		CASE WHEN cycle.quota_carry_binding_generation = binding.generation
			THEN cycle.quota_carry_egress_bytes ELSE cycle.egress_bytes END,
		EXISTS (
			SELECT 1 FROM operation_locks operation_lock
			JOIN operations operation ON operation.id = operation_lock.operation_id
			WHERE operation_lock.resource_kind = 'server'
			  AND operation_lock.resource_id = binding.server_id
			  AND `+activeOperationSQL+`
		) AS source_start_blocked
		FROM server_bindings binding
		JOIN hosts host ON host.id = binding.host_id
		JOIN servers server ON server.id = binding.server_id
		JOIN server_nics nic ON nic.server_id = server.id AND nic.lifecycle = 'active'
		JOIN networks network ON network.id = nic.network_id
		LEFT JOIN observed_servers observed ON observed.server_id = binding.server_id
			AND observed.binding_generation = binding.generation AND NOT observed.stale
			AND observed.inventory_observed_at BETWEEN now() - interval '1 minute' AND now() + interval '1 minute'
		LEFT JOIN usage_cycles cycle ON cycle.server_id = server.id AND cycle.state = 'open'
		WHERE binding.host_id = ? AND binding.unbound_at IS NULL
		  AND (?::text IS NULL OR binding.server_id = ?)
		  AND binding.backend_kind IN ('pve_qemu', 'pve_lxc', 'native_qemu')
		  AND server.lifecycle IN ('provisioning', 'active', 'destroying', 'error')
		  AND host.lifecycle = 'enrolled' AND host.installation_id <> ''
		ORDER BY binding.server_id, nic.device_index`, hostID, filter, filter)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var targets []HostMeterTarget
	var current *HostMeterTarget
	for rows.Next() {
		var installation, incarnation, revision string
		var power domain.PowerState
		var serverID domain.ServerID
		var generation uint64
		var backendKind domain.ServerKind
		var guestType, nativeUUID sql.NullString
		var vmid sql.NullInt64
		var nicID domain.NICID
		var deviceIndex uint8
		var rawMAC databaseMAC
		var rawRate string
		var countsTowardAllowance bool
		var cycleID, direction, warningThresholds, enforcement sql.NullString
		var cycleStarted, cycleEnds sql.NullTime
		var enforcementRate sql.NullInt64
		var includedRaw, carryIngressRaw, carryEgressRaw databaseBytes
		var startBlocked bool
		if err := rows.Scan(&installation, &serverID, &generation, &power, &revision, &incarnation, &backendKind,
			&guestType, &vmid, &nativeUUID, &nicID, &deviceIndex, &rawMAC, &rawRate,
			&countsTowardAllowance, &cycleID, &cycleStarted, &cycleEnds, &direction,
			&includedRaw, &warningThresholds, &enforcement, &enforcementRate,
			&carryIngressRaw, &carryEgressRaw, &startBlocked); err != nil {
			return nil, err
		}
		target := nodeproto.ServerTarget{ServerID: serverID, IncarnationID: incarnation}
		switch backendKind {
		case domain.ServerKindPVEQEMU, domain.ServerKindPVELXC:
			if !guestType.Valid || !vmid.Valid || vmid.Int64 < 0 || nativeUUID.Valid {
				return nil, fmt.Errorf("stored PVE Meter target is invalid")
			}
			target.PVE = &domain.PVEBindingRef{GuestType: domain.PVEGuestType(guestType.String), VMID: uint32(vmid.Int64)}
		case domain.ServerKindNativeQEMU:
			if guestType.Valid || vmid.Valid || !nativeUUID.Valid {
				return nil, fmt.Errorf("stored Native Meter target is invalid")
			}
			target.Native = &domain.NativeBindingRef{DomainUUID: nativeUUID.String}
		default:
			return nil, fmt.Errorf("stored Meter target backend kind is invalid")
		}
		if target.Validate() != nil {
			return nil, fmt.Errorf("stored Meter target identity is invalid")
		}
		if current == nil || current.Map.Target.ServerID != serverID {
			targets = append(targets, HostMeterTarget{
				HostID: hostID, InstallationID: installation, StartBlocked: startBlocked,
				Power: power, ProviderRevision: revision,
				Map: nodeproto.MeterMapRequest{
					Target:            target,
					BindingGeneration: generation,
				},
			})
			current = &targets[len(targets)-1]
			if cycleID.Valid {
				if !cycleStarted.Valid || !cycleEnds.Valid || !direction.Valid || !warningThresholds.Valid ||
					!enforcement.Valid || !enforcementRate.Valid {
					return nil, fmt.Errorf("stored Meter quota cycle is incomplete")
				}
				startedAt, err := readTime(cycleStarted.Time)
				if err != nil {
					return nil, err
				}
				endsAt, err := readTime(cycleEnds.Time)
				if err != nil {
					return nil, err
				}
				included, err := readDBBytes(includedRaw)
				if err != nil {
					return nil, err
				}
				carryIngress, err := readDBBytes(carryIngressRaw)
				if err != nil {
					return nil, err
				}
				carryEgress, err := readDBBytes(carryEgressRaw)
				if err != nil {
					return nil, err
				}
				policy := domain.TrafficPolicy{Direction: domain.TrafficDirection(direction.String),
					Enforcement:         domain.TrafficEnforcement(enforcement.String),
					EnforcementRateKbps: uint32(enforcementRate.Int64)}
				if enforcementRate.Int64 < 0 || enforcementRate.Int64 > 100_000_000 ||
					json.Unmarshal([]byte(warningThresholds.String), &policy.WarningThresholdsBasisPoints) != nil ||
					policy.Validate() != nil {
					return nil, fmt.Errorf("stored Meter quota policy is invalid")
				}
				current.Quota = &nodeproto.MeterQuotaPlan{
					CycleID: cycleID.String, Target: target, BindingGeneration: generation,
					StartedAt: startedAt, EndsAt: endsAt, IncludedBytes: included, Policy: policy,
					CarryIngressBytes: carryIngress, CarryEgressBytes: carryEgress,
				}
			}
		} else if current.InstallationID != installation || current.StartBlocked != startBlocked ||
			current.Map.BindingGeneration != generation ||
			!current.Map.Target.Equal(target) {
			return nil, fmt.Errorf("stored Meter target contains contradictory Binding facts")
		}
		current.Map.NICs = append(current.Map.NICs, nodeproto.MeterNIC{
			NICID: nicID, DeviceIndex: deviceIndex, MAC: rawMAC.String(),
		})
		if current.Quota != nil {
			if !cycleID.Valid || current.Quota.CycleID != cycleID.String {
				return nil, fmt.Errorf("stored Meter target contains contradictory quota cycles")
			}
			nic := nodeproto.MeterQuotaNIC{
				NICID: nicID, DeviceIndex: deviceIndex, MAC: rawMAC.String(),
				CountsTowardAllowance: countsTowardAllowance,
			}
			if target.PVE != nil {
				rate, err := decodeNICRatePolicy(rawRate)
				if err != nil {
					return nil, err
				}
				baseRate, symmetric := rate.SymmetricAverage()
				if !symmetric || uint64(baseRate)%1_000 != 0 {
					return nil, fmt.Errorf("stored PVE NIC rate is unsupported by quota enforcement")
				}
				nic.BaseRateLimitBPS = baseRate
			}
			current.Quota.NICs = append(current.Quota.NICs, nic)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for index := range targets {
		target := &targets[index]
		if target.Map.Validate() != nil {
			return nil, fmt.Errorf("stored Meter target is invalid")
		}
		if target.Quota != nil {
			if !slices.ContainsFunc(target.Quota.NICs, func(nic nodeproto.MeterQuotaNIC) bool { return nic.CountsTowardAllowance }) {
				target.Quota = nil
			} else if target.Quota.Validate() != nil {
				return nil, fmt.Errorf("stored Meter quota plan is invalid")
			}
		}
	}
	return targets, nil
}

// RegisterHostMeterSources checks the active Host snapshot in one read.
// New sources still enter through the per-Server registration transaction.
func (s *Platform) RegisterHostMeterSources(ctx context.Context, hostID domain.HostID, installationID string, active map[domain.ServerID][]nodeproto.MeterSourceState) error {
	var ids []domain.MeterSourceID
	for _, states := range active {
		for _, state := range states {
			ids = append(ids, state.SourceID)
		}
	}
	known, err := meterSourcesByID(ctx, s.db, ids)
	if err != nil {
		return err
	}
	// A conflicting epoch can be waiting for its predecessor to close.
	// Other Servers on the same Host must still make progress.
servers:
	for serverID, states := range active {
		missing := false
		for _, state := range states {
			if state.ServerID != serverID || state.Validate() != nil {
				return fmt.Errorf("%w: Node Meter source is invalid", ErrInvalid)
			}
			source, ok := known[state.SourceID]
			if !ok {
				missing = true
				continue
			}
			if err := checkMeterSourceIdentity(source, hostID, installationID, state); err != nil {
				if errors.Is(err, ErrConflict) {
					continue servers
				}
				return err
			}
		}
		if missing {
			if err := s.registerNodeMeterSources(ctx, hostID, installationID, serverID, states); err != nil && !errors.Is(err, ErrConflict) {
				return err
			}
		}
	}
	return nil
}

// RegisterNodeMeterSources registers one Server's baselines before evaluating its allowance NICs.
func (s *Platform) RegisterNodeMeterSources(ctx context.Context, hostID domain.HostID, installationID string, states ...nodeproto.MeterSourceState) error {
	if len(states) == 0 {
		return nil
	}
	serverID := states[0].ServerID
	for _, state := range states {
		if hostID <= 0 || installationID == "" || state.ServerID != serverID || state.Validate() != nil {
			return fmt.Errorf("%w: Node Meter source is invalid", ErrInvalid)
		}
	}
	for _, state := range states {
		known, err := knownNodeMeterSource(ctx, s.db, hostID, installationID, state)
		if err != nil {
			return err
		}
		if !known {
			return s.registerNodeMeterSources(ctx, hostID, installationID, serverID, states)
		}
	}
	return nil
}

func (s *Platform) registerNodeMeterSources(ctx context.Context, hostID domain.HostID, installationID string, serverID domain.ServerID, states []nodeproto.MeterSourceState) error {
	return s.Write(ctx, func(tx *PlatformTx) error {
		changed := false
		for _, state := range states {
			known, err := knownNodeMeterSource(ctx, tx.rw, hostID, installationID, state)
			if err != nil {
				return err
			}
			if known {
				continue
			}
			source, err := tx.CreateMeterSource(ctx, MeterSourceCreate{
				ID: state.SourceID, ServerID: serverID, NICID: state.NICID,
				BindingGeneration: state.BindingGeneration, HostBootID: state.HostBootID,
				NetworkNamespace: state.NetworkNS, InterfaceIndex: state.InterfaceIndex,
				InterfaceMAC: state.InterfaceMAC, CounterEpoch: state.CounterEpoch,
				CalibrationID: state.CalibrationID, DiagnosticName: state.DiagnosticName, StartedAt: state.StartedAt,
			})
			if err != nil {
				return err
			}
			if source.HostID != hostID || source.InstallationID != installationID || source.NICMAC != state.NICMAC {
				return fmt.Errorf("%w: Node Meter source differs from platform facts", ErrConflict)
			}
			changed = changed || state.EndedAt == nil && source.CountsTowardAllowance
		}
		if changed {
			return tx.evaluateUsageReadinessIfPresent(ctx, serverID)
		}
		return nil
	})
}

func knownNodeMeterSource(ctx context.Context, q sqlQueryer, hostID domain.HostID, installationID string, state nodeproto.MeterSourceState) (bool, error) {
	existing, found, err := meterSource(ctx, q, state.SourceID)
	if !found || err != nil {
		return false, err
	}
	return true, checkMeterSourceIdentity(existing, hostID, installationID, state)
}

// IngestNodeMeterBatch registers source facts, ingests the verified sequence
// prefix and closes ended sources. A replacement can wait for the predecessor
// in the same batch to ingest its terminal record and release the active slot.
func (s *Platform) IngestNodeMeterBatch(ctx context.Context, hostID domain.HostID,
	installationID string, batch nodeproto.MeterLedgerBatch) (UsageIngestResult, error) {
	ids := make([]domain.MeterSourceID, len(batch.Sources))
	for i, state := range batch.Sources {
		ids[i] = state.SourceID
	}
	known, err := meterSourcesByID(ctx, s.db, ids)
	if err != nil {
		return UsageIngestResult{}, err
	}
	var ended []nodeproto.MeterSourceState
	for _, state := range batch.Sources {
		if hostID <= 0 || installationID == "" || state.Validate() != nil {
			return UsageIngestResult{}, fmt.Errorf("%w: Node Meter source is invalid", ErrInvalid)
		}
		if source, found := known[state.SourceID]; found {
			err = checkMeterSourceIdentity(source, hostID, installationID, state)
		} else {
			err = s.registerNodeMeterSources(ctx, hostID, installationID, state.ServerID, []nodeproto.MeterSourceState{state})
		}
		if err != nil {
			if conflict, ok := errors.AsType[*databaseError](err); ok &&
				conflict.cause.ConstraintName == "idx_meter_sources_current_nic" {
				// IngestUsageBatch stops at the first unregistered source.
				continue
			}
			return UsageIngestResult{}, err
		}
		if state.EndedAt != nil {
			ended = append(ended, state)
		}
	}
	for index := range batch.Records {
		batch.Records[index].HostID = hostID
	}
	ingested, err := s.IngestUsageBatch(ctx, hostID, installationID, batch.Records)
	if err != nil {
		return UsageIngestResult{}, err
	}
	for _, state := range ended {
		if _, err := s.FinishNodeMeterSource(ctx, hostID, installationID, state); err != nil {
			return UsageIngestResult{}, err
		}
	}
	return ingested, nil
}

// SyncNodeQuotaStates projects Node-owned enforcement facts for display,
// notification, and audit. It never creates or dispatches an enforcement
// Operation; the Node has already made and applied the data-plane decision.
func (s *Platform) SyncNodeQuotaStates(ctx context.Context, hostID domain.HostID,
	installationID string, states []nodeproto.MeterQuotaState) (int, error) {
	if hostID <= 0 || installationID == "" || len(states) > 16_384 {
		return 0, fmt.Errorf("%w: Node quota projection is invalid", ErrInvalid)
	}
	if len(states) == 0 {
		return 0, requireQuotaInstallation(ctx, s.db, hostID, installationID)
	}
	for _, state := range states {
		if state.Validate() != nil {
			return 0, fmt.Errorf("%w: Node quota state is invalid", ErrInvalid)
		}
	}
	updated := 0
	err := s.WriteTelemetry(ctx, func(tx *PlatformTx) error {
		if err := requireQuotaInstallation(ctx, tx.rw, hostID, installationID); err != nil {
			return err
		}
		// A Node may report multiple Binding generations for the same cycle.
		// Keep their order and never join two updates to one target row.
		for len(states) > 0 {
			seen := make(map[string]bool)
			for _, state := range states[:min(len(states), telemetryBatchSize)] {
				if seen[state.CycleID] {
					break
				}
				seen[state.CycleID] = true
			}
			n, err := tx.syncQuotas(ctx, hostID, installationID, states[:len(seen)])
			if err != nil {
				return err
			}
			updated += n
			states = states[len(seen):]
		}
		return nil
	})
	return updated, err
}

func (tx *PlatformTx) syncQuotas(ctx context.Context, hostID domain.HostID, installationID string,
	states []nodeproto.MeterQuotaState) (int, error) {
	keys := make([]any, len(states))
	for i, state := range states {
		keys[i] = []any{strconv.Itoa(i), state.CycleID, strconv.FormatUint(state.BindingGeneration, 10)}
	}
	rows, err := tx.rw.QueryContext(ctx, `SELECT input.idx::int, cycle.server_id, cycle.state, cycle.direction,
		cycle.included_bytes, cycle.quota_binding_generation, cycle.quota_observed_at,
		EXISTS (SELECT 1 FROM meter_sources
			WHERE host_id = ? AND installation_id = ? AND server_id = cycle.server_id
			AND binding_generation = input.generation::bigint)
		FROM (VALUES `+rowPlaceholders(keys)+`) AS input(idx, cycle_id, generation)
		JOIN usage_cycles cycle ON cycle.id = input.cycle_id`, append([]any{hostID, installationID}, keys...)...)
	if err != nil {
		return 0, err
	}
	defer rows.Close()
	changes := make([]nodeproto.MeterQuotaState, 0, len(states))
	for rows.Next() {
		var index int
		var serverID domain.ServerID
		var cycleState domain.UsageCycleState
		var direction domain.TrafficDirection
		var included domain.Bytes
		var generation uint64
		var observed sql.NullTime
		var registered bool
		if err := rows.Scan(&index, &serverID, &cycleState, &direction, &included, &generation, &observed, &registered); err != nil {
			return 0, err
		}
		state := states[index]
		counted, err := domain.CountedTraffic(state.IngressBytes, state.EgressBytes, direction)
		if err != nil {
			return 0, err
		}
		if serverID != state.ServerID || counted != state.CountedBytes {
			return 0, fmt.Errorf("%w: Node quota state differs from its Usage Cycle", ErrConflict)
		}
		// The Node may still report the old allowance while installing a plan.
		if included != state.IncludedBytes || cycleState == domain.UsageCycleStateFinalized {
			continue
		}
		if !registered {
			return 0, fmt.Errorf("%w: Node quota state has no registered Meter source", ErrConflict)
		}
		state.ObservedAt = databaseTime(state.ObservedAt)
		if generation > state.BindingGeneration || generation == state.BindingGeneration &&
			observed.Valid && !observed.Time.Before(state.ObservedAt) {
			continue
		}
		if state.AppliedAt != nil {
			state.AppliedAt = new(databaseTime(*state.AppliedAt))
		}
		changes = append(changes, state)
	}
	if err := rows.Err(); err != nil || len(changes) == 0 {
		return 0, err
	}
	raw, err := json.Marshal(changes)
	if err != nil {
		return 0, err
	}
	n, err := execRows(ctx, tx.rw, `UPDATE usage_cycles SET
		quota_binding_generation = incoming.binding_generation, quota_counted_bytes = incoming.counted_bytes,
		quota_reached_thresholds_json = COALESCE(incoming.reached_threshold_basis_points, 'null'::jsonb),
		quota_active_sources = incoming.active_sources, quota_enforced = incoming.enforced,
		quota_observed_at = incoming.observed_at, quota_applied_at = incoming.applied_at,
		quota_error_code = COALESCE(incoming.error_code, '')
		FROM jsonb_to_recordset(?::jsonb) AS incoming(cycle_id text, binding_generation bigint,
			counted_bytes bigint, reached_threshold_basis_points jsonb, active_sources int,
			enforced boolean, observed_at timestamptz, applied_at timestamptz, error_code text)
		WHERE usage_cycles.id = incoming.cycle_id`, string(raw))
	return int(n), dbError(err)
}

func requireQuotaInstallation(ctx context.Context, q sqlQueryer, hostID domain.HostID, installationID string) error {
	var storedInstallation string
	if err := q.QueryRowContext(ctx, `SELECT installation_id FROM hosts WHERE id = ?`, hostID).Scan(&storedInstallation); err != nil {
		return err
	}
	if storedInstallation != installationID {
		return fmt.Errorf("%w: Node installation identity changed", ErrConflict)
	}
	return nil
}

// FinishNodeMeterSource waits for terminal evidence and closes rejected or lost counters as incomplete.
func (s *Platform) FinishNodeMeterSource(ctx context.Context, hostID domain.HostID, installationID string, state nodeproto.MeterSourceState) (bool, error) {
	if state.Validate() != nil || state.EndedAt == nil || !terminalCounterBoundary(state.EndBoundary) || hostID <= 0 || installationID == "" {
		return false, fmt.Errorf("%w: terminal Node Meter source is invalid", ErrInvalid)
	}
	if state.Incomplete {
		reason := state.IncompleteReason
		if err := s.AbandonMeterSource(ctx, hostID, installationID, state.SourceID,
			*state.EndedAt, state.EndBoundary, reason); err != nil {
			return false, err
		}
		return true, nil
	}
	endedAt := databaseTime(*state.EndedAt)
	var closed bool
	err := s.Write(ctx, func(tx *PlatformTx) error {
		existing, found, err := meterSource(ctx, tx.rw, state.SourceID)
		if err != nil || !found {
			return err
		}
		if err := checkMeterSourceIdentity(existing, hostID, installationID, state); err != nil {
			return err
		}
		if existing.EndedAt != nil {
			closed = existing.EndedAt.Equal(endedAt) && existing.EndBoundary == state.EndBoundary &&
				(existing.EndState == "complete" || existing.EndReason == meterTerminalRejected)
			return nil
		}
		closed, err = tx.closeMeterSource(ctx, existing, state.EndSequence, endedAt, state.EndBoundary)
		return err
	})
	return closed && err == nil, err
}

// ListCurrentServerMeterSources returns active counter series that must reach a
// durable terminal boundary before a destructive Server lifecycle action.
func (s *Platform) ListCurrentServerMeterSources(ctx context.Context, serverID domain.ServerID) ([]domain.MeterSource, error) {
	if serverID == "" {
		return nil, fmt.Errorf("%w: Server ID is required", ErrInvalid)
	}
	rows, err := s.db.QueryContext(ctx, meterSourceSelect+`
		WHERE server_id = ? AND ended_at IS NULL ORDER BY started_at, id`, serverID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var sources []domain.MeterSource
	for rows.Next() {
		source, err := scanMeterSource(rows)
		if err != nil {
			return nil, err
		}
		sources = append(sources, source)
	}
	return sources, rows.Err()
}

// GetMeterSource returns one durable counter-source identity for bounded
// operational evidence queries.
func (s *Platform) GetMeterSource(ctx context.Context, id domain.MeterSourceID) (domain.MeterSource, error) {
	if id == "" {
		return domain.MeterSource{}, fmt.Errorf("%w: Meter source ID is required", ErrInvalid)
	}
	source, found, err := meterSource(ctx, s.db, id)
	if err == nil && !found {
		return domain.MeterSource{}, ErrNotFound
	}
	return source, err
}

const meterSourceSelect = `SELECT
	id, server_id, nic_id, provider_id, host_id, binding_generation,
	installation_id, host_boot_id, network_namespace, interface_index,
	nic_mac, interface_mac, counter_epoch, counts_toward_allowance, calibration_id,
	diagnostic_name,
	started_at, ended_at, end_boundary, end_state, end_reason FROM meter_sources `

func meterSource(ctx context.Context, q sqlQueryer, id domain.MeterSourceID) (domain.MeterSource, bool, error) {
	source, err := scanMeterSource(q.QueryRowContext(ctx, meterSourceSelect+`WHERE id = ?`, id))
	if errorsIsNoRows(err) {
		return domain.MeterSource{}, false, nil
	}
	return source, err == nil, err
}

func meterSourcesByID(ctx context.Context, q sqlRowsQueryer, ids []domain.MeterSourceID) (map[domain.MeterSourceID]domain.MeterSource, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	rows, err := q.QueryContext(ctx, meterSourceSelect+`WHERE id IN ?`, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	sources := make(map[domain.MeterSourceID]domain.MeterSource, len(ids))
	for rows.Next() {
		source, err := scanMeterSource(rows)
		if err != nil {
			return nil, err
		}
		sources[source.ID] = source
	}
	return sources, rows.Err()
}

func scanMeterSource(row scanner) (domain.MeterSource, error) {
	var source domain.MeterSource
	var started time.Time
	var ended sql.NullTime
	var nicMAC, interfaceMAC databaseMAC
	if err := row.Scan(
		&source.ID, &source.ServerID, &source.NICID, &source.ProviderID, &source.HostID,
		&source.BindingGeneration, &source.InstallationID, &source.HostBootID,
		&source.NetworkNamespace, &source.InterfaceIndex, &nicMAC, &interfaceMAC,
		&source.CounterEpoch, &source.CountsTowardAllowance, &source.CalibrationID, &source.DiagnosticName,
		&started, &ended, &source.EndBoundary, &source.EndState, &source.EndReason,
	); err != nil {
		return domain.MeterSource{}, err
	}
	source.NICMAC, source.InterfaceMAC = nicMAC.String(), interfaceMAC.String()
	var err error
	source.StartedAt, err = readTime(started)
	if err != nil {
		return domain.MeterSource{}, err
	}
	source.EndedAt, err = timePtr(ended)
	return source, err
}

func checkMeterSourceIdentity(source domain.MeterSource, hostID domain.HostID, installationID string, state nodeproto.MeterSourceState) error {
	if source.ID != state.SourceID || source.ServerID != state.ServerID || source.NICID != state.NICID ||
		source.HostID != hostID || source.InstallationID != installationID ||
		source.BindingGeneration != state.BindingGeneration || source.HostBootID != state.HostBootID ||
		source.NetworkNamespace != state.NetworkNS || source.InterfaceIndex != state.InterfaceIndex ||
		source.NICMAC != state.NICMAC || source.InterfaceMAC != state.InterfaceMAC ||
		source.CounterEpoch != state.CounterEpoch || source.DiagnosticName != state.DiagnosticName ||
		source.CalibrationID != state.CalibrationID || !source.StartedAt.Equal(databaseTime(state.StartedAt)) {
		return fmt.Errorf("%w: MeterSource identity differs from its existing ledger row", ErrConflict)
	}
	return nil
}

// GetHostMeterStatus returns bounded unresolved accounting evidence and source
// health for the Host's current Node installation.
func (s *Platform) GetHostMeterStatus(ctx context.Context, hostID domain.HostID) (domain.HostMeterStatus, error) {
	if hostID <= 0 {
		return domain.HostMeterStatus{}, fmt.Errorf("%w: Host ID is invalid", ErrInvalid)
	}
	status := domain.HostMeterStatus{HostID: hostID}
	if err := s.db.QueryRowContext(ctx, `SELECT installation_id FROM hosts WHERE id = ?`, hostID).Scan(&status.InstallationID); err != nil {
		if errorsIsNoRows(err) {
			return domain.HostMeterStatus{}, ErrNotFound
		}
		return domain.HostMeterStatus{}, err
	}
	if status.InstallationID == "" {
		return status, nil
	}
	if err := s.db.QueryRowContext(ctx, `SELECT COALESCE(MAX(contiguous_sequence), 0)
		FROM usage_ack_watermarks WHERE host_id = ? AND installation_id = ?`,
		hostID, status.InstallationID).Scan(&status.AcknowledgedSequence); err != nil {
		return domain.HostMeterStatus{}, err
	}
	var err error
	if status.UnresolvedGaps, err = s.hostUsageGaps(ctx, hostID, status.InstallationID); err != nil {
		return domain.HostMeterStatus{}, err
	}
	if status.IntegrityEvents, err = s.hostMeterIntegrityEvents(ctx, hostID, status.InstallationID); err != nil {
		return domain.HostMeterStatus{}, err
	}
	if status.Series, err = s.hostMeterSeries(ctx, hostID, status.InstallationID); err != nil {
		return domain.HostMeterStatus{}, err
	}
	return status, nil
}

func (s *Platform) hostUsageGaps(ctx context.Context, hostID domain.HostID, installationID string) ([]domain.UsageGap, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, first_missing_sequence, last_missing_sequence,
		observed_after, observed_before, reason, detected_at
		FROM usage_gaps WHERE host_id = ? AND installation_id = ? AND resolved_at IS NULL
		ORDER BY detected_at, id LIMIT ?`, hostID, installationID, maximumHostMeterDetails)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	gaps := make([]domain.UsageGap, 0)
	for rows.Next() {
		gap := domain.UsageGap{HostID: hostID, InstallationID: installationID}
		var after, before sql.NullTime
		var detected time.Time
		if err := rows.Scan(&gap.ID, &gap.FirstMissingSequence, &gap.LastMissingSequence,
			&after, &before, &gap.Reason, &detected); err != nil {
			return nil, err
		}
		if gap.ObservedAfter, err = timePtr(after); err != nil {
			return nil, err
		}
		if gap.ObservedBefore, err = timePtr(before); err != nil {
			return nil, err
		}
		if gap.DetectedAt, err = readTime(detected); err != nil {
			return nil, err
		}
		gaps = append(gaps, gap)
	}
	return gaps, rows.Err()
}

func (s *Platform) hostMeterIntegrityEvents(ctx context.Context, hostID domain.HostID, installationID string) ([]domain.MeterIntegrityEvent, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, started_at, reason, detected_at
		FROM meter_integrity_events
		WHERE host_id = ? AND installation_id = ? AND resolved_at IS NULL
		ORDER BY detected_at, id LIMIT ?`, hostID, installationID, maximumHostMeterDetails)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	events := make([]domain.MeterIntegrityEvent, 0)
	for rows.Next() {
		event := domain.MeterIntegrityEvent{HostID: hostID, InstallationID: installationID}
		var started, detected time.Time
		if err := rows.Scan(&event.ID, &started, &event.Reason, &detected); err != nil {
			return nil, err
		}
		if event.StartedAt, err = readTime(started); err != nil {
			return nil, err
		}
		if event.DetectedAt, err = readTime(detected); err != nil {
			return nil, err
		}
		events = append(events, event)
	}
	return events, rows.Err()
}

func (s *Platform) hostMeterSeries(ctx context.Context, hostID domain.HostID, installationID string) ([]domain.MeterSeriesSummary, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT source.id, source.server_id, server.name, source.nic_id,
		source.counter_epoch, source.started_at, source.ended_at, source.end_state, source.end_reason,
		GREATEST(anchor.observed_at, (
			SELECT observed_at FROM usage_records WHERE source_id = source.id
			ORDER BY observed_at DESC LIMIT 1
		))
		FROM (
			SELECT * FROM meter_sources WHERE host_id = ? AND installation_id = ?
			ORDER BY started_at DESC, id DESC LIMIT ?
		) source
		JOIN servers server ON server.id = source.server_id
		LEFT JOIN usage_counter_anchors anchor ON anchor.source_id = source.id
		ORDER BY source.started_at DESC, source.id DESC`, hostID, installationID, maximumHostMeterDetails)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	series := make([]domain.MeterSeriesSummary, 0)
	staleBefore := time.Now().UTC().Add(-usageEvidenceMaxAge)
	for rows.Next() {
		var item domain.MeterSeriesSummary
		var started time.Time
		var ended, observed sql.NullTime
		var endState, endReason string
		if err := rows.Scan(&item.SourceID, &item.ServerID, &item.ServerName, &item.NICID, &item.CounterEpoch,
			&started, &ended, &endState, &endReason, &observed); err != nil {
			return nil, err
		}
		if item.StartedAt, err = readTime(started); err != nil {
			return nil, err
		}
		if item.EndedAt, err = timePtr(ended); err != nil {
			return nil, err
		}
		if item.LastObservedAt, err = timePtr(observed); err != nil {
			return nil, err
		}
		switch {
		case endState == "incomplete":
			item.State, item.Problem = "incomplete", endReason
		case item.EndedAt != nil:
			item.State = "ended"
		case item.LastObservedAt == nil:
			item.State, item.Problem = "missing", "source_start record is unavailable"
		case item.LastObservedAt.Before(staleBefore):
			item.State, item.Problem = "stale", "no recent counter record"
		default:
			item.State = "active"
		}
		series = append(series, item)
	}
	return series, rows.Err()
}
