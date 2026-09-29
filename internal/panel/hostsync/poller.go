// Package hostsync continuously reconciles trusted Node and Provider facts.
package hostsync

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/nodeproto"
	"github.com/Ithildur/virtoka/internal/panel/nodeclient"
	"github.com/Ithildur/virtoka/internal/panel/store"
)

// Caller is the fixed Node RPC boundary used for observation.
type Caller interface {
	Call(context.Context, domain.HostID, nodeproto.Protocol, nodeproto.Method, domain.OperationID, any, any) error
	WaitHostControl(context.Context, domain.HostID, string) error
}

// ReadMeterHistory proxies one bounded operational evidence query to the
// current trusted Node installation.
func (poller *Poller) ReadMeterHistory(ctx context.Context, hostID domain.HostID,
	request nodeproto.MeterHistoryListRequest) (nodeproto.MeterHistoryListResponse, error) {
	var response nodeproto.MeterHistoryListResponse
	if request.Validate() != nil {
		return response, fmt.Errorf("Meter history request is invalid")
	}
	if err := poller.nodes.Call(ctx, hostID, nodeproto.ProtocolBusinessV1,
		nodeproto.MethodMeterHistoryList, "", request, &response); err != nil {
		return nodeproto.MeterHistoryListResponse{}, err
	}
	if response.Validate() != nil || response.InstallationID != request.InstallationID ||
		response.SourceID != request.SourceID {
		return nodeproto.MeterHistoryListResponse{}, fmt.Errorf("Node returned invalid Meter history")
	}
	return response, nil
}

const (
	interval                 = 15 * time.Second
	pveProbeInterval         = time.Minute
	pveConfigurationInterval = 5 * time.Minute
	startupGrace             = 90 * time.Second
	hostTimeout              = 2 * time.Minute
	maxConcurrency           = 16
)

// Poller owns automatic Host health, topology, capacity, and inventory sync.
type Poller struct {
	store  *store.Platform
	nodes  Caller
	logger *slog.Logger
	mu     sync.Mutex
	hosts  map[domain.HostID]*hostSync
}

// The per-host lock serializes refreshes, storage probes and audit timestamps.
type hostSync struct {
	lock               chan struct{}
	installationID     string
	probedAt           time.Time
	pveConfigurationAt time.Time
}

func (h *hostSync) probeDue(installationID string, interval time.Duration) bool {
	return h.installationID != installationID || time.Since(h.probedAt) >= interval
}

func (h *hostSync) unlock() { <-h.lock }

// New constructs a bounded Host poller.
func New(platform *store.Platform, nodes Caller, logger *slog.Logger) *Poller {
	return &Poller{store: platform, nodes: nodes, logger: logger,
		hosts: make(map[domain.HostID]*hostSync)}
}

// Run schedules at most one poll per Host, including the initial wait for
// control. A slow or disconnected Host cannot delay the next tick for others.
func (poller *Poller) Run(ctx context.Context) error {
	var workers sync.WaitGroup
	defer workers.Wait()
	var pending sync.Map
	slots := make(chan struct{}, maxConcurrency)
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for pass := uint64(0); ; pass++ {
		for host, err := range poller.store.EnrolledNodes(ctx, "") {
			if err != nil {
				if ctx.Err() == nil {
					poller.logger.Error("Host sync pass failed", "error", err)
				}
				break
			}
			if _, busy := pending.LoadOrStore(host.ID, struct{}{}); busy {
				continue
			}
			workers.Go(func() {
				defer pending.Delete(host.ID)
				if pass == 0 {
					wait, cancel := context.WithTimeout(ctx, startupGrace)
					_ = poller.nodes.WaitHostControl(wait, host.ID, host.InstallationID)
					cancel()
				}
				select {
				case <-ctx.Done():
					return
				case slots <- struct{}{}:
				}
				defer func() { <-slots }()
				hostContext, cancel := context.WithTimeout(ctx, hostTimeout)
				defer cancel()
				if err := poller.refresh(hostContext, host.ID, false, pass); err != nil && hostContext.Err() == nil {
					poller.logger.Warn("Host sync incomplete", "host_id", host.ID, "error", safeSyncError(err))
				}
			})
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
}

// Refresh reconciles one Host. includeNetwork forces an immediate network
// snapshot; periodic calls refresh observations after one minute.
func (poller *Poller) Refresh(ctx context.Context, hostID domain.HostID, includeNetwork bool) error {
	return poller.refresh(ctx, hostID, includeNetwork, 0)
}

func (poller *Poller) refresh(ctx context.Context, hostID domain.HostID, includeNetwork bool, pass uint64) error {
	state, err := poller.lockHost(ctx, hostID)
	if err != nil {
		return err
	}
	defer state.unlock()
	host, err := poller.store.GetHost(ctx, hostID)
	if err != nil {
		return err
	}
	if host.Lifecycle != domain.HostLifecycleEnrolled {
		return fmt.Errorf("%w: Host is not enrolled", store.ErrConflict)
	}
	// Alternate hosts so a normal 15s pass pays for half the disk audits.
	// Startup and explicit refreshes always take a full snapshot.
	statusOnly := host.Profile == domain.NodeProfileNativeQEMU && pass != 0 &&
		pass%2 == uint64(host.ID)%2 &&
		!state.probeDue(host.InstallationID, 2*interval)
	includePVEConfiguration := host.Profile == domain.NodeProfilePVE &&
		(includeNetwork || time.Since(state.pveConfigurationAt) >= pveConfigurationInterval)
	var networkRevision uint64
	if !statusOnly {
		var networkDue bool
		networkRevision, networkDue, err = poller.store.HostNetworkSnapshot(ctx, host, time.Now().UTC().Add(-time.Minute))
		if err != nil {
			return err
		}
		includeNetwork = includeNetwork || networkDue
	}
	var hello nodeproto.HelloResponse
	err = poller.nodes.Call(ctx, host.ID, nodeproto.ProtocolMaintenanceV1, nodeproto.MethodHello, "",
		nodeproto.HelloRequest{
			ExpectedInstallationID: host.InstallationID,
			ExpectedProfile:        host.Profile,
			BusinessProtocol:       nodeproto.ProtocolBusinessV1,
		}, &hello)
	if err != nil {
		layer, code := transportFailure(err)
		return poller.recordFailure(ctx, state, host, layer, code)
	}
	if hello.Validate() != nil || hello.InstallationID != host.InstallationID || hello.Profile != host.Profile {
		return poller.recordFailure(ctx, state, host, nodeclient.FailureProtocol, "node_identity_mismatch")
	}

	var response nodeproto.HealthResponse
	if err := poller.nodes.Call(ctx, host.ID, nodeproto.ProtocolMaintenanceV1, nodeproto.MethodHealth, "",
		nodeproto.EmptyRequest{}, &response); err != nil {
		layer, code := transportFailure(err)
		return poller.recordFailure(ctx, state, host, layer, code)
	}
	if err := response.Validate(); err != nil {
		return poller.recordFailure(ctx, state, host, nodeclient.FailureProtocol, "node_health_invalid")
	}
	if err := poller.store.RecordHostWorkspaceCleanup(ctx, host.ID, host.InstallationID, response.WorkspaceCleanup); err != nil {
		return err
	}
	health := healthFromResponse(host, response)
	if health.Control != domain.HealthReady || health.Daemon != domain.HealthReady || health.Driver != domain.HealthReady {
		return poller.recordDegraded(ctx, state, health)
	}
	ksmDiffers := health.KSM.Enabled != host.KSM.Enabled || (!host.KSM.Enabled && health.KSM.Running)
	if health.KSM.Supported && (ksmDiffers || health.KSM.ProblemCode == "ksm_status_unavailable") {
		var applied nodeproto.HostKSMApplyResponse
		request := nodeproto.HostKSMApplyRequest{InstallationID: host.InstallationID, Enabled: host.KSM.Enabled}
		if err := poller.nodes.Call(ctx, host.ID, nodeproto.ProtocolMaintenanceV1,
			nodeproto.MethodHostKSMApply, "", request, &applied); err != nil ||
			applied.Validate() != nil || applied.InstallationID != host.InstallationID ||
			applied.Status.Enabled != host.KSM.Enabled || (!host.KSM.Enabled && applied.Status.Running) {
			health.KSM.ProblemCode = "ksm_policy_apply_failed"
		} else {
			health.KSM = applied.Status
		}
	}

	probeDue := !statusOnly && (host.Profile != domain.NodeProfilePVE || state.probeDue(host.InstallationID, pveProbeInterval))
	var probe nodeproto.ProviderProbeResponse
	if probeDue {
		if err := poller.nodes.Call(ctx, host.ID, nodeproto.ProtocolBusinessV1, nodeproto.MethodProviderProbe, "",
			nodeproto.EmptyRequest{}, &probe); err != nil {
			health.Driver = domain.HealthFailed
			health.ProblemCode = providerFailureCode(err, "provider_probe_failed")
			return poller.recordDegraded(ctx, state, health)
		}
		if probe.ValidateFor(hello.Profile, hello.Capabilities) != nil || hello.Profile != host.Profile {
			health.Driver = domain.HealthFailed
			health.ProblemCode = "provider_probe_invalid"
			return poller.recordDegraded(ctx, state, health)
		}
	}

	inventoryRequest := nodeproto.InventoryRequest{IncludeNetwork: includeNetwork,
		IncludePVEConfiguration: includePVEConfiguration, NativeStatusOnly: statusOnly}
	var inventory store.InventorySnapshot
	inventory.Bindings, err = poller.store.PrepareInventory(ctx, host, &inventoryRequest)
	if err != nil {
		return err
	}
	if err := poller.nodes.Call(ctx, host.ID, nodeproto.ProtocolBusinessV1, nodeproto.MethodInventoryGet, "",
		inventoryRequest, &inventory.InventoryResponse); err != nil {
		health.Driver = domain.HealthFailed
		health.ProblemCode = providerFailureCode(err, "provider_inventory_failed")
		return poller.recordDegraded(ctx, state, health)
	}
	if inventory.Validate() != nil || inventory.Profile != host.Profile || (inventory.NativeStatus != nil) != statusOnly ||
		inventory.PVE != nil && inventory.PVE.ConfigurationIncluded != includePVEConfiguration {
		health.Driver = domain.HealthFailed
		health.ProblemCode = "provider_inventory_invalid"
		return poller.recordDegraded(ctx, state, health)
	}

	err = poller.store.WriteTelemetry(ctx, func(tx *store.PlatformTx) error {
		if includeNetwork {
			current, err := tx.HostNetworkSnapshotCurrent(ctx, host.ID, networkRevision)
			if err != nil {
				return err
			}
			if !current {
				inventory.NetworkConfiguration = nil
				if inventory.PVE != nil {
					inventory.PVE.NetworkIncluded, inventory.PVE.Networks = false, nil
				} else {
					inventory.Native.NetworkIncluded, inventory.Native.Networks = false, nil
				}
			}
		}
		if err := tx.RecordHostHeartbeat(ctx, host.ID, hello.InstallationID,
			hello.OperatingSystem, hello.Architecture, hello.Version,
			hello.ReleaseDigest, hello.Capabilities); err != nil {
			return err
		}
		switch host.Profile {
		case domain.NodeProfilePVE:
			if inventory.PVE == nil {
				return fmt.Errorf("PVE inventory body is absent")
			}
			if probeDue {
				if err := tx.ReconcilePVEProbe(ctx, host.ID, hello.InstallationID, probe); err != nil {
					return err
				}
			}
			if err := tx.ReconcilePVEInventorySnapshot(ctx, host.ProviderID, host.ID,
				host.InstallationID, inventory.CapturedAt, *inventory.PVE, inventory.Bindings); err != nil {
				return err
			}
		case domain.NodeProfileNativeQEMU:
			if statusOnly {
				if err := tx.RecordNativeStatus(ctx, host, inventory.CapturedAt, *inventory.NativeStatus); err != nil {
					return err
				}
				break
			}
			if inventory.Native == nil {
				return fmt.Errorf("Native inventory body is absent")
			}
			if err := tx.ReconcileNativeProbe(ctx, host.ID, hello.InstallationID, probe); err != nil {
				return err
			}
			if err := tx.ReconcileNativeInventorySnapshot(ctx, host.ProviderID, host.ID,
				host.InstallationID, inventory.CapturedAt, *inventory.Native); err != nil {
				return err
			}
		default:
			return fmt.Errorf("Host profile is unsupported")
		}
		if inventory.NetworkConfiguration != nil {
			if err := tx.RecordNetworkConfiguration(ctx, host.ID, *inventory.NetworkConfiguration, inventory.CapturedAt); err != nil {
				return err
			}
		}
		return tx.RecordHostHealth(ctx, health)
	})
	if err != nil {
		health.Driver = domain.HealthFailed
		health.ProblemCode = "provider_reconciliation_conflict"
		return errors.Join(err, poller.recordDegraded(ctx, state, health))
	}
	if includePVEConfiguration {
		state.pveConfigurationAt = inventory.CapturedAt
	}
	if probeDue {
		state.installationID = host.InstallationID
		state.probedAt = time.Now()
	}
	return nil
}

// ProbeStorageLocation performs one read-only, typed Native Node probe. It
// does not persist the path; creation remains a separate confirmed command.
func (poller *Poller) ProbeStorageLocation(ctx context.Context, hostID domain.HostID,
	request nodeproto.NativeStorageProbeRequest) (nodeproto.NativeStorageProbeResponse, error) {
	if request.Validate() != nil {
		return nodeproto.NativeStorageProbeResponse{}, fmt.Errorf("Native StorageLocation probe request is invalid")
	}
	state, err := poller.lockHost(ctx, hostID)
	if err != nil {
		return nodeproto.NativeStorageProbeResponse{}, err
	}
	defer state.unlock()
	host, err := poller.store.GetHost(ctx, hostID)
	if err != nil {
		return nodeproto.NativeStorageProbeResponse{}, err
	}
	if host.Profile != domain.NodeProfileNativeQEMU || host.Lifecycle != domain.HostLifecycleEnrolled ||
		host.Maintenance || host.InstallationID == "" {
		return nodeproto.NativeStorageProbeResponse{}, fmt.Errorf("Native Host is unavailable")
	}
	var response nodeproto.NativeStorageProbeResponse
	if err := poller.nodes.Call(ctx, hostID, nodeproto.ProtocolBusinessV1,
		nodeproto.MethodNativeStorageProbe, "", request, &response); err != nil {
		return nodeproto.NativeStorageProbeResponse{}, err
	}
	if response.Validate() != nil {
		return nodeproto.NativeStorageProbeResponse{}, fmt.Errorf("Native StorageLocation probe response is invalid")
	}
	return response, nil
}

// QualifyStorageLocation runs the explicit bounded write qualification used by
// StorageLocation creation. Ordinary inventory and probe paths never call it.
func (poller *Poller) QualifyStorageLocation(ctx context.Context, hostID domain.HostID,
	request nodeproto.NativeStorageQualificationRequest) (nodeproto.NativeStorageQualificationResponse, error) {
	if request.Validate() != nil {
		return nodeproto.NativeStorageQualificationResponse{}, fmt.Errorf("Native StorageLocation qualification request is invalid")
	}
	state, err := poller.lockHost(ctx, hostID)
	if err != nil {
		return nodeproto.NativeStorageQualificationResponse{}, err
	}
	defer state.unlock()
	host, err := poller.store.GetHost(ctx, hostID)
	if err != nil {
		return nodeproto.NativeStorageQualificationResponse{}, err
	}
	if host.Profile != domain.NodeProfileNativeQEMU || host.Lifecycle != domain.HostLifecycleEnrolled ||
		host.Maintenance || host.InstallationID == "" {
		return nodeproto.NativeStorageQualificationResponse{}, fmt.Errorf("Native Host is unavailable")
	}
	var response nodeproto.NativeStorageQualificationResponse
	if err := poller.nodes.Call(ctx, hostID, nodeproto.ProtocolBusinessV1,
		nodeproto.MethodNativeStorageQualify, "", request, &response); err != nil {
		return nodeproto.NativeStorageQualificationResponse{}, err
	}
	if response.Validate() != nil {
		return nodeproto.NativeStorageQualificationResponse{}, fmt.Errorf("Native StorageLocation qualification response is invalid")
	}
	return response, nil
}

func (poller *Poller) lockHost(ctx context.Context, hostID domain.HostID) (*hostSync, error) {
	poller.mu.Lock()
	state := poller.hosts[hostID]
	if state == nil {
		state = &hostSync{lock: make(chan struct{}, 1)}
		poller.hosts[hostID] = state
	}
	poller.mu.Unlock()
	select {
	case state.lock <- struct{}{}:
		if err := ctx.Err(); err != nil {
			state.unlock()
			return nil, err
		}
		return state, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (poller *Poller) recordFailure(ctx context.Context, state *hostSync, host domain.Host, layer nodeclient.FailureLayer, code string) error {
	health := domain.HostHealth{
		HostID: host.ID, InstallationID: host.InstallationID,
		Control: domain.HealthUnknown,
		Daemon:  domain.HealthUnknown, Driver: domain.HealthUnknown, Meter: domain.HealthUnknown,
		Clock: domain.HealthUnknown, ProblemCode: code, CheckedAt: time.Now().UTC(),
	}
	switch layer {
	case nodeclient.FailureConnection:
		health.Control = domain.HealthUnreachable
	case nodeclient.FailureIdentity:
		health.Control = domain.HealthMismatch
	case nodeclient.FailureDaemon, nodeclient.FailureProtocol:
		health.Control = domain.HealthReady
		health.Daemon = domain.HealthFailed
	default:
		health.Control = domain.HealthUnreachable
	}
	return poller.recordDegraded(ctx, state, health)
}

func (poller *Poller) recordDegraded(ctx context.Context, state *hostSync, health domain.HostHealth) error {
	// Recovery must verify the provider before a power poll can report readiness.
	state.probedAt = time.Time{}
	return poller.store.Write(ctx, func(tx *store.PlatformTx) error {
		if err := tx.MarkHostObservationsStale(ctx, health.HostID); err != nil {
			return err
		}
		return tx.RecordHostHealth(ctx, health)
	})
}

func healthFromResponse(host domain.Host, response nodeproto.HealthResponse) domain.HostHealth {
	health := domain.HostHealth{
		HostID: host.ID, InstallationID: host.InstallationID,
		Control: domain.HealthReady, Daemon: boolHealth(response.DaemonReady),
		Driver: boolHealth(response.DriverReady), Meter: boolHealth(response.MeterReady),
		Clock: domain.HealthReady, ProblemCode: response.ProblemCode,
		ClockOffsetMillis: response.ClockOffsetMillis, FreeStateBytes: domain.Bytes(response.FreeStateBytes),
		MeterBacklogBytes: domain.Bytes(response.MeterBacklogBytes),
		LoadAverage:       response.LoadAverage,
		KSM:               response.KSM,
		AppliedHostState:  response.AppliedHostState, CheckedAt: response.CheckedAt,
	}
	if !response.JournalReady || !response.ReleaseReady || response.FreeStateBytes == 0 {
		health.Daemon = domain.HealthFailed
		if health.ProblemCode == "" {
			health.ProblemCode = "node_state_unhealthy"
		}
	}
	if response.MeterReady && response.MeterBacklogBytes > 0 {
		health.Meter = domain.HealthBacklogged
	}
	if !response.ClockSynchronized {
		health.Clock = domain.HealthUnsynchronized
		if health.ProblemCode == "" {
			health.ProblemCode = "clock_unsynchronized"
		}
	}
	return health
}

func boolHealth(ready bool) domain.HealthState {
	if ready {
		return domain.HealthReady
	}
	return domain.HealthFailed
}

func transportFailure(err error) (nodeclient.FailureLayer, string) {
	var transport *nodeclient.TransportError
	if errors.As(err, &transport) {
		return transport.Layer, "node_" + string(transport.Layer) + "_failed"
	}
	var remote *nodeclient.RemoteError
	if errors.As(err, &remote) {
		return nodeclient.FailureDaemon, providerFailureCode(err, "node_rpc_failed")
	}
	return nodeclient.FailureConnection, "node_transport_failed"
}

func providerFailureCode(err error, fallback string) string {
	var remote *nodeclient.RemoteError
	if errors.As(err, &remote) {
		switch remote.Code {
		case "provider_unavailable", "capability_missing", "identity_mismatch", "node_unhealthy":
			return remote.Code
		}
	}
	return fallback
}

func safeSyncError(err error) string {
	var transport *nodeclient.TransportError
	if errors.As(err, &transport) {
		return "transport:" + string(transport.Layer)
	}
	var remote *nodeclient.RemoteError
	if errors.As(err, &remote) {
		return "rpc:" + remote.Code
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return "deadline_exceeded"
	}
	return "reconciliation_failed"
}
