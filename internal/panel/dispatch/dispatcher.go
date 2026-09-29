// Package dispatch advances durable Manager Operations through typed Node RPC.
package dispatch

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"slices"
	"strconv"
	"time"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/nodeproto"
	"github.com/Ithildur/virtoka/internal/panel/nodeclient"
	"github.com/Ithildur/virtoka/internal/panel/store"
)

// NodeCaller is the fixed unary transport required by Operation dispatch.
type NodeCaller interface {
	Call(context.Context, domain.HostID, nodeproto.Protocol, nodeproto.Method, domain.OperationID, any, any) error
	CallLiveMigration(context.Context, domain.HostID, nodeproto.Method, domain.OperationID, time.Time, any, any) error
	PullMeter(context.Context, domain.HostID, nodeproto.MeterPullRequest) (nodeproto.MeterLedgerBatch, nodeproto.MeterPullResponse, error)
	AcknowledgeMeter(context.Context, domain.HostID, string, uint64) error
	ListMeterSources(context.Context, domain.HostID, string) (nodeproto.MeterSourceListResponse, error)
	StopMeterSource(context.Context, domain.HostID, nodeproto.MeterSourceStopRequest) (nodeproto.MeterSourceState, error)
}

// Dispatcher owns one shared at-least-once delivery state machine. Business
// flows differ only in how they prepare a typed request and verify completion.
type Dispatcher struct {
	store       *store.Platform
	node        NodeCaller
	imageOrigin *url.URL
	flows       map[domain.OperationType]operationFlow
}

// New constructs the bounded durable Operation dispatcher.
func New(platform *store.Platform, node NodeCaller, imageOrigin *url.URL, refreshCatalog func(context.Context, string) error) (*Dispatcher, error) {
	if platform == nil || node == nil {
		return nil, fmt.Errorf("dispatch store and Node client are required")
	}
	dispatcher := &Dispatcher{store: platform, node: node, imageOrigin: imageOrigin}
	dispatcher.flows = dispatcher.operationFlows(refreshCatalog)
	return dispatcher, nil
}

// Types returns the Operations advanced by this dispatcher, including the
// multi-Host migration state machines.
func (dispatcher *Dispatcher) Types() []domain.OperationType {
	return append(slices.Sorted(maps.Keys(dispatcher.flows)),
		domain.OperationTypeServerMigrateFinish,
		domain.OperationTypeServerMigrateResolve)
}

// Run advances one Operation until it needs later Node progress, reaches a
// terminal Manager fact, or encounters an external error. It never infers
// failure merely from a lost control-channel response.
func (dispatcher *Dispatcher) Run(ctx context.Context, operationID domain.OperationID) (domain.Operation, error) {
	operation, err := dispatcher.store.GetOperation(ctx, operationID)
	if err != nil {
		return domain.Operation{}, err
	}
	if operation.State.Terminal() {
		return operation, nil
	}
	if operation.State == domain.OperationStateQueued && operation.Phase == domain.TerminationGracePhase {
		if !operation.TerminationDue(time.Now()) {
			return operation, nil
		}
		if operation.BindingGeneration == 0 {
			return dispatcher.store.FinishReservationTermination(ctx, operation)
		}
	}
	if application, err := dispatcher.store.HardwareApplication(ctx, operation.ID); err != nil || application {
		return operation, err
	}
	// Maintenance prevents new execution, not observation or completion of an
	// intent that the Node already owns.
	if operation.State == domain.OperationStateQueued {
		for _, resource := range operation.Resources {
			if resource.Kind != domain.ResourceKindHost {
				continue
			}
			id, err := strconv.ParseInt(resource.ID, 10, 64)
			if err != nil || id <= 0 {
				return operation, fmt.Errorf("stored Operation Host is invalid")
			}
			host, err := dispatcher.store.GetHost(ctx, domain.HostID(id))
			if err != nil {
				return operation, err
			}
			if host.Maintenance {
				return operation, nil
			}
		}
	}
	if operation.Type == domain.OperationTypeServerMigrateFinish {
		return dispatcher.runMigrationFinish(ctx, operation)
	}
	if operation.Type == domain.OperationTypeServerMigrateResolve {
		return dispatcher.runNativeMigrationResolution(ctx, operation)
	}
	if operation.Type == domain.OperationTypeServerMigrate {
		if record, liveErr := dispatcher.store.LiveMigrationSession(ctx, operation.ID); liveErr == nil {
			return dispatcher.runLiveMigration(ctx, operation, record)
		} else if !errors.Is(liveErr, store.ErrNotFound) {
			return operation, liveErr
		}
		if _, crossErr := dispatcher.store.CrossMigrationPlan(ctx, operation.ID); crossErr == nil {
			return dispatcher.runCrossMigration(ctx, operation)
		} else if !errors.Is(crossErr, store.ErrNotFound) {
			return operation, crossErr
		}
		if plan, nativeErr := dispatcher.store.NativeMigrationPlan(ctx, operation.ID); nativeErr == nil {
			return dispatcher.runNativeMigration(ctx, operation, plan)
		} else if !errors.Is(nativeErr, store.ErrNotFound) {
			return operation, nativeErr
		}
		dispatch, err := dispatcher.store.GetOperationDispatch(ctx, operation.ID)
		if err != nil {
			return operation, fmt.Errorf("stored migration plan is unavailable: %w", err)
		}
		if dispatch.Method != nodeproto.MethodServerMigrate {
			return operation, fmt.Errorf("stored migration method is invalid")
		}
	}
	flow, err := dispatcher.flow(operation.Type)
	if err != nil {
		return operation, err
	}
	hostID, err := dispatcher.operationHostID(ctx, operation)
	if err != nil {
		return operation, err
	}
	dispatch, err := dispatcher.store.GetOperationDispatch(ctx, operationID)
	if errors.Is(err, store.ErrNotFound) {
		operation, proceed, preflightErr := flow.Preflight(ctx, operation, hostID)
		if preflightErr != nil {
			return operation, preflightErr
		}
		if !proceed {
			return operation, nil
		}
		dispatch, err = flow.Prepare(ctx, operation, hostID)
		if errors.Is(err, store.ErrCapacity) {
			return operation, nil
		}
		if code := domain.VirtFusionImportErrorCode(err); code != "" {
			return dispatcher.store.RejectQueuedImport(ctx, operation.ID, code)
		}
	}
	if err != nil {
		return operation, err
	}
	if dispatch.HostID != hostID || dispatch.Protocol != nodeproto.ProtocolBusinessV1 || !flow.Accepts(dispatch.Method) {
		return operation, fmt.Errorf("stored Operation dispatch target is invalid")
	}
	if operation.State == domain.OperationStateCancelRequested {
		return dispatcher.cancel(ctx, operation, dispatch, flow)
	}

	var status nodeproto.OperationStatus
	switch dispatch.State {
	case store.OperationDispatchPrepared:
		dispatch, err = dispatcher.store.BeginOperationDispatch(ctx, operationID)
		if errors.Is(err, store.ErrCapacity) {
			return operation, nil
		}
		if err == nil {
			status, err = dispatcher.send(ctx, dispatch)
		}
	case store.OperationDispatchSending, store.OperationDispatchUncertain:
		status, err = dispatcher.reconcileOrResend(ctx, dispatch)
	case store.OperationDispatchAcknowledged:
		if dispatch.NodeState.Terminal() {
			return dispatcher.resolve(ctx, flow, dispatch)
		}
		if dispatch.Method == nodeproto.MethodBackupCreate || dispatch.Method == nodeproto.MethodBackupDelete ||
			dispatch.Method == nodeproto.MethodBackupRestore || dispatch.Method == nodeproto.MethodBackupVerify {
			status, err = dispatcher.queryCredentialOperation(ctx, dispatch)
		} else if dispatch.Method == nodeproto.MethodServerProvision ||
			dispatch.Method == nodeproto.MethodServerReinstall ||
			dispatch.Method == nodeproto.MethodServerRescue {
			status, err = dispatcher.queryCredentialOperation(ctx, dispatch)
		} else {
			status, err = dispatcher.queryNodeOperation(ctx, dispatch)
			if err == nil && status.State == domain.OperationStateQueued {
				status, err = dispatcher.send(ctx, dispatch)
			}
		}
	case store.OperationDispatchRejected:
		return dispatcher.store.GetOperation(ctx, operationID)
	case store.OperationDispatchAbsent:
		return operation, store.ErrOperationUncertain
	default:
		return operation, fmt.Errorf("stored Operation dispatch state is invalid")
	}
	if err != nil {
		current, readErr := dispatcher.store.GetOperation(ctx, operationID)
		return current, errors.Join(err, readErr)
	}
	dispatch, err = dispatcher.acknowledge(ctx, dispatch, status)
	if err != nil {
		return domain.Operation{}, err
	}
	if dispatch.NodeState.Terminal() {
		return dispatcher.resolve(ctx, flow, dispatch)
	}
	return dispatcher.store.GetOperation(ctx, operationID)
}

func (dispatcher *Dispatcher) resolve(ctx context.Context, flow operationFlow, dispatch store.OperationDispatch) (domain.Operation, error) {
	if dispatch.NodeState == domain.OperationStateSucceeded {
		return flow.Complete(ctx, dispatch)
	}
	return dispatcher.store.GetOperation(ctx, dispatch.OperationID)
}

func (dispatcher *Dispatcher) acknowledge(ctx context.Context, dispatch store.OperationDispatch, status nodeproto.OperationStatus) (store.OperationDispatch, error) {
	suspension := dispatch.Method == nodeproto.MethodServerSuspend || dispatch.Method == nodeproto.MethodServerUnsuspend
	if status.State != domain.OperationStateFailed || status.ErrorCode != "execution_result_unknown" && !suspension {
		return dispatcher.store.AcknowledgeOperationDispatch(ctx, dispatch.OperationID, status)
	}
	inventory, err := readInventory(ctx, dispatcher.store, dispatcher.node, dispatch.HostID, nodeproto.InventoryRequest{IncludePVEConfiguration: suspension})
	if err != nil {
		return dispatch, err
	}
	return dispatcher.store.AcknowledgeLifecycleFailure(ctx, dispatch.OperationID, status, inventory)
}

func (dispatcher *Dispatcher) cancel(ctx context.Context, operation domain.Operation, dispatch store.OperationDispatch, flow operationFlow) (domain.Operation, error) {
	status, err := dispatcher.queryNodeOperation(ctx, dispatch)
	if err != nil {
		current, readErr := dispatcher.store.GetOperation(ctx, operation.ID)
		return current, errors.Join(err, readErr)
	}
	dispatch, err = dispatcher.acknowledge(ctx, dispatch, status)
	if err != nil {
		return domain.Operation{}, err
	}
	if status.State.Terminal() {
		return dispatcher.resolve(ctx, flow, dispatch)
	}
	if status.State == domain.OperationStateCancelRequested || status.State == domain.OperationStateUncertain {
		return dispatcher.store.GetOperation(ctx, operation.ID)
	}
	if status.State != domain.OperationStateQueued &&
		(status.State != domain.OperationStateRunning || status.ProviderTaskRef == "") {
		return dispatcher.store.GetOperation(ctx, operation.ID)
	}
	detail, _ := json.Marshal(map[string]any{"provider_task_ref": status.ProviderTaskRef})
	if err := dispatcher.store.AppendOperationStep(ctx, operation.ID, "cancel_dispatch", "started", detail); err != nil {
		return domain.Operation{}, err
	}
	request := nodeproto.OperationCancelRequest{
		OperationID: operation.ID, InputDigest: dispatch.InputDigest, ProviderTaskRef: status.ProviderTaskRef,
	}
	var cancelled nodeproto.OperationStatus
	err = dispatcher.node.Call(ctx, dispatch.HostID, nodeproto.ProtocolBusinessV1,
		nodeproto.MethodOperationCancel, operation.ID, request, &cancelled)
	if err != nil {
		markErr := dispatcher.store.AppendOperationStep(ctx, operation.ID, "cancel_dispatch", "uncertain", json.RawMessage(`{"error_code":"node_transport_uncertain"}`))
		current, readErr := dispatcher.store.GetOperation(ctx, operation.ID)
		return current, errors.Join(err, markErr, readErr)
	}
	if err := dispatcher.store.AppendOperationStep(ctx, operation.ID, "cancel_dispatch", "succeeded", json.RawMessage(`{}`)); err != nil {
		return domain.Operation{}, err
	}
	dispatch, err = dispatcher.acknowledge(ctx, dispatch, cancelled)
	if err != nil {
		return domain.Operation{}, err
	}
	if cancelled.State.Terminal() {
		return dispatcher.resolve(ctx, flow, dispatch)
	}
	return dispatcher.store.GetOperation(ctx, operation.ID)
}

type operationFlow interface {
	Preflight(context.Context, domain.Operation, domain.HostID) (domain.Operation, bool, error)
	Prepare(context.Context, domain.Operation, domain.HostID) (store.OperationDispatch, error)
	Complete(context.Context, store.OperationDispatch) (domain.Operation, error)
	Accepts(nodeproto.Method) bool
}

func (dispatcher *Dispatcher) flow(operation domain.OperationType) (operationFlow, error) {
	flow, ok := dispatcher.flows[operation]
	if !ok {
		return nil, fmt.Errorf("capability_missing: Operation type has no dispatcher")
	}
	return flow, nil
}

func (dispatcher *Dispatcher) operationFlows(refreshCatalog func(context.Context, string) error) map[domain.OperationType]operationFlow {
	lifecycle := lifecycleFlow{store: dispatcher.store, node: dispatcher.node}
	rescue := rescueFlow{store: dispatcher.store, node: dispatcher.node}
	resource := resourceMutationFlow{store: dispatcher.store, node: dispatcher.node}
	return map[domain.OperationType]operationFlow{
		domain.OperationTypeServerProvision:     provisionFlow{store: dispatcher.store, node: dispatcher.node, refreshCatalog: refreshCatalog},
		domain.OperationTypeServerReinstall:     reinstallFlow{store: dispatcher.store, node: dispatcher.node, refreshCatalog: refreshCatalog},
		domain.OperationTypeServerRescueEnter:   rescue,
		domain.OperationTypeServerRescueExit:    rescue,
		domain.OperationTypeServerRebind:        rebindFlow{store: dispatcher.store, node: dispatcher.node},
		domain.OperationTypeServerMigrate:       pveMigrationFlow{store: dispatcher.store, node: dispatcher.node},
		domain.OperationTypeServerImport:        importFlow{store: dispatcher.store, node: dispatcher.node},
		domain.OperationTypeServerStart:         lifecycle,
		domain.OperationTypeServerSuspend:       lifecycle,
		domain.OperationTypeServerUnsuspend:     lifecycle,
		domain.OperationTypeServerShutdown:      lifecycle,
		domain.OperationTypeServerPowerOff:      lifecycle,
		domain.OperationTypeServerReboot:        lifecycle,
		domain.OperationTypeServerDestroy:       lifecycle,
		domain.OperationTypeServerUnlock:        pveUnlockFlow{store: dispatcher.store},
		domain.OperationTypeServerConfigure:     configureFlow{store: dispatcher.store, node: dispatcher.node},
		domain.OperationTypeServerNormalize:     normalizationFlow{store: dispatcher.store, node: dispatcher.node},
		domain.OperationTypeServerPasswordReset: passwordResetFlow{store: dispatcher.store},
		domain.OperationTypeServerVolumeGrow:    resource,
		domain.OperationTypeServerVolumeChange:  resource,
		domain.OperationTypeServerNICChange:     resource,
		domain.OperationTypeServerMediaMount:    resource,
		domain.OperationTypeServerMediaEject:    resource,
		domain.OperationTypeBackupCreate:        backupCreateFlow{store: dispatcher.store},
		domain.OperationTypeBackupVerify:        backupVerifyFlow{store: dispatcher.store, node: dispatcher.node},
		domain.OperationTypeBackupDelete:        backupDeleteFlow{store: dispatcher.store, node: dispatcher.node},
		domain.OperationTypeBackupRestore:       backupRestoreFlow{store: dispatcher.store, node: dispatcher.node},
		domain.OperationTypeImageImport:         imageImportFlow{store: dispatcher.store, node: dispatcher.node, origin: dispatcher.imageOrigin},
		domain.OperationTypeImageDelete:         imageDeleteFlow{store: dispatcher.store, node: dispatcher.node},
		domain.OperationTypeHostNetworkApply:    hostNetworkFlow{store: dispatcher.store, node: dispatcher.node},
		domain.OperationTypeHostNICPolicyApply:  hostNICPolicyFlow{store: dispatcher.store, node: dispatcher.node},
	}
}

type hostNetworkFlow struct {
	store *store.Platform
	node  NodeCaller
}

type hostNICPolicyFlow struct {
	store *store.Platform
	node  NodeCaller
}

func (flow hostNICPolicyFlow) Preflight(ctx context.Context, operation domain.Operation,
	hostID domain.HostID) (domain.Operation, bool, error) {
	if err := requireNodeWriteHealth(ctx, flow.node, hostID); err != nil {
		return operation, false, err
	}
	return operation, true, nil
}

func (flow hostNICPolicyFlow) Prepare(ctx context.Context, operation domain.Operation,
	_ domain.HostID) (store.OperationDispatch, error) {
	return flow.store.PrepareNICPolicyDispatch(ctx, operation.ID)
}

func (flow hostNICPolicyFlow) Complete(ctx context.Context,
	dispatch store.OperationDispatch) (domain.Operation, error) {
	return flow.store.CompleteNICPolicyApply(ctx, dispatch)
}

func (hostNICPolicyFlow) Accepts(method nodeproto.Method) bool {
	return method == nodeproto.MethodNICPolicyApply
}

func (flow hostNetworkFlow) Preflight(ctx context.Context, operation domain.Operation,
	hostID domain.HostID) (domain.Operation, bool, error) {
	if err := requireNodeWriteHealth(ctx, flow.node, hostID); err != nil {
		return operation, false, err
	}
	return operation, true, nil
}

func (flow hostNetworkFlow) Prepare(ctx context.Context, operation domain.Operation,
	_ domain.HostID) (store.OperationDispatch, error) {
	return flow.store.PrepareHostNetworkDispatch(ctx, operation.ID)
}

func (flow hostNetworkFlow) Complete(ctx context.Context,
	dispatch store.OperationDispatch) (domain.Operation, error) {
	return flow.store.CompleteHostNetworkApply(ctx, dispatch)
}

func (hostNetworkFlow) Accepts(method nodeproto.Method) bool {
	return method == nodeproto.MethodHostNetworkApply
}

type imageImportFlow struct {
	store  *store.Platform
	node   NodeCaller
	origin *url.URL
}

func (flow imageImportFlow) Preflight(ctx context.Context, operation domain.Operation,
	hostID domain.HostID) (domain.Operation, bool, error) {
	if err := requireNodeWriteHealth(ctx, flow.node, hostID); err != nil {
		return operation, false, err
	}
	var intent domain.ImportImageIntent
	if err := json.Unmarshal(operation.Input, &intent); err != nil || intent.RevisionID == "" ||
		intent.Storage.Validate() != nil || operation.BindingGeneration == 0 {
		return operation, false, fmt.Errorf("stored Image import intent is invalid")
	}
	if intent.Storage.PoolID != "" && intent.Format != "iso" {
		var ready bool
		var err error
		operation, ready, err = ensurePVEVMIDReservation(ctx, flow.store, flow.node,
			operation, hostID, nodeproto.PVEVMIDPurposeTemplate)
		if err != nil || !ready {
			return operation, false, err
		}
	}
	return operation, true, nil
}

func (flow imageImportFlow) Prepare(ctx context.Context, operation domain.Operation,
	_ domain.HostID) (store.OperationDispatch, error) {
	return flow.store.PrepareImageImportDispatch(ctx, operation.ID, flow.origin)
}

func (flow imageImportFlow) Complete(ctx context.Context,
	dispatch store.OperationDispatch) (domain.Operation, error) {
	return flow.store.CompleteImageImport(ctx, dispatch)
}

func (imageImportFlow) Accepts(method nodeproto.Method) bool {
	return method == nodeproto.MethodImageImport
}

type imageDeleteFlow struct {
	store *store.Platform
	node  NodeCaller
}

func (flow imageDeleteFlow) Preflight(ctx context.Context, operation domain.Operation,
	hostID domain.HostID) (domain.Operation, bool, error) {
	if err := requireNodeWriteHealth(ctx, flow.node, hostID); err != nil {
		return operation, false, err
	}
	return operation, true, nil
}

func (flow imageDeleteFlow) Prepare(ctx context.Context, operation domain.Operation,
	_ domain.HostID) (store.OperationDispatch, error) {
	return flow.store.PrepareImageDeleteDispatch(ctx, operation.ID)
}

func (flow imageDeleteFlow) Complete(ctx context.Context,
	dispatch store.OperationDispatch) (domain.Operation, error) {
	return flow.store.CompleteImageDelete(ctx, dispatch)
}

func (imageDeleteFlow) Accepts(method nodeproto.Method) bool {
	return method == nodeproto.MethodImageDelete
}

type backupRestoreFlow struct {
	store *store.Platform
	node  NodeCaller
}

func (flow backupRestoreFlow) Preflight(ctx context.Context, operation domain.Operation,
	hostID domain.HostID) (domain.Operation, bool, error) {
	if err := requireNodeWriteHealth(ctx, flow.node, hostID); err != nil {
		return operation, false, err
	}
	serverID, err := operationServerID(operation)
	if err != nil {
		return operation, false, err
	}
	var selected domain.RestoreBackupIntent
	if err := json.Unmarshal(operation.Input, &selected); err != nil ||
		selected.BackupID == "" || selected.OverwritePolicy != domain.BackupRestoreReplaceAll {
		return operation, false, fmt.Errorf("stored Backup restore intent is invalid")
	}
	binding, err := flow.store.CurrentBinding(ctx, serverID)
	if err != nil {
		return operation, false, err
	}
	if binding.HostID != hostID || binding.Generation == ^uint64(0) ||
		binding.Generation != operation.BindingGeneration {
		failed, err := flow.store.RejectQueuedBackupRestore(ctx, operation.ID)
		return failed, false, err
	}
	expected := domain.OwnershipMarker{ServerID: binding.ServerID, Generation: binding.Generation,
		IncarnationID: binding.IncarnationID}
	if binding.PVE != nil {
		var inspection nodeproto.PVEBackendInspection
		if err := flow.node.Call(ctx, hostID, nodeproto.ProtocolBusinessV1,
			nodeproto.MethodPVEBackendInspect, "", nodeproto.PVEBackendLocateRequest{
				GuestType: binding.PVE.GuestType, VMID: binding.PVE.VMID,
			}, &inspection); err != nil {
			return operation, false, err
		}
		if inspection.Validate() != nil || inspection.Request.GuestType != binding.PVE.GuestType ||
			inspection.Request.VMID != binding.PVE.VMID {
			return operation, false, fmt.Errorf("PVE restore inspection does not match its target")
		}
		if inspection.Power != domain.PowerStateStopped ||
			inspection.ConfigurationDigest != selected.ExpectedRevision {
			failed, err := flow.store.RejectQueuedBackupRestore(ctx, operation.ID)
			return failed, false, err
		}
	} else if binding.Native != nil {
		inventory, err := readInventory(ctx, flow.store, flow.node, hostID, nodeproto.InventoryRequest{})
		if err != nil {
			return operation, false, err
		}
		if inventory.Validate() != nil || inventory.Profile != domain.NodeProfileNativeQEMU || inventory.Native == nil {
			return operation, false, fmt.Errorf("Native restore inventory is invalid")
		}
		matched := false
		for _, observed := range inventory.Native.Domains {
			if observed.DomainUUID != binding.Native.DomainUUID {
				continue
			}
			matched = observed.MarkerState == domain.MarkerStateValid && observed.Marker != nil &&
				*observed.Marker == expected && observed.Power == domain.PowerStateStopped &&
				!observed.UnknownProviderConfig && observed.ConfigurationDigest == selected.ExpectedRevision
			break
		}
		if !matched {
			failed, err := flow.store.RejectQueuedBackupRestore(ctx, operation.ID)
			return failed, false, err
		}
	} else {
		return operation, false, fmt.Errorf("current restore target is invalid")
	}
	if err := (lifecycleFlow{store: flow.store, node: flow.node}).stopMeterSources(
		ctx, serverID, hostID, domain.CounterBoundaryServerStop, ""); err != nil {
		return operation, false, err
	}
	return operation, true, nil
}

func (flow backupRestoreFlow) Prepare(ctx context.Context, operation domain.Operation,
	_ domain.HostID) (store.OperationDispatch, error) {
	return flow.store.PrepareBackupRestoreDispatch(ctx, operation.ID)
}

func (flow backupRestoreFlow) Complete(ctx context.Context,
	dispatch store.OperationDispatch) (domain.Operation, error) {
	inventory, err := readInventory(ctx, flow.store, flow.node, dispatch.HostID, nodeproto.InventoryRequest{})
	if err != nil {
		operation, readErr := flow.store.GetOperation(ctx, dispatch.OperationID)
		return operation, errors.Join(err, readErr)
	}
	request, requestErr := nodeproto.DecodePayload[nodeproto.BackupRestoreRequest](dispatch.Payload, 3<<20)
	result, resultErr := nodeproto.DecodePayload[nodeproto.BackupRestoreResult](dispatch.NodeResult, 64<<10)
	if requestErr != nil || request.ValidateIntent() != nil || resultErr != nil || result.Validate() != nil {
		return domain.Operation{}, fmt.Errorf("stored Native Backup restore result is invalid")
	}
	var artifacts *nodeproto.NativeProviderArtifactSet
	if result.Target.Native != nil && request.RestoredNativeConfiguration != nil &&
		request.RestoredNativeConfiguration.Unknown != nil {
		artifacts = &nodeproto.NativeProviderArtifactSet{}
		if err := flow.node.Call(ctx, dispatch.HostID, nodeproto.ProtocolBusinessV1,
			nodeproto.MethodNativeProviderArtifactGet, "", nodeproto.NativeProviderArtifactRequest{
				Target: result.Target, BindingGeneration: request.Operation.BindingGeneration,
				ExpectedConfigurationDigest: result.ConfigurationDigest,
			}, artifacts); err != nil {
			return domain.Operation{}, err
		}
		defer clearNativeProviderArtifacts(artifacts)
		if artifacts.Validate() != nil {
			return domain.Operation{}, fmt.Errorf("restored Native Provider artifact is invalid")
		}
	}
	return flow.store.CompleteBackupRestore(ctx, dispatch, inventory, artifacts)
}

func (backupRestoreFlow) Accepts(method nodeproto.Method) bool {
	return method == nodeproto.MethodBackupRestore
}

type backupCreateFlow struct {
	store *store.Platform
}

type backupVerifyFlow struct {
	store *store.Platform
	node  NodeCaller
}

func (flow backupVerifyFlow) Preflight(ctx context.Context, operation domain.Operation,
	hostID domain.HostID) (domain.Operation, bool, error) {
	if err := requireNodeWriteHealth(ctx, flow.node, hostID); err != nil {
		return operation, false, err
	}
	return operation, true, nil
}

func (flow backupVerifyFlow) Prepare(ctx context.Context, operation domain.Operation,
	_ domain.HostID) (store.OperationDispatch, error) {
	return flow.store.PrepareBackupVerifyDispatch(ctx, operation.ID)
}

func (flow backupVerifyFlow) Complete(ctx context.Context,
	dispatch store.OperationDispatch) (domain.Operation, error) {
	return flow.store.CompleteBackupVerify(ctx, dispatch)
}

func (backupVerifyFlow) Accepts(method nodeproto.Method) bool {
	return method == nodeproto.MethodBackupVerify
}

type backupDeleteFlow struct {
	store *store.Platform
	node  NodeCaller
}

func (flow backupDeleteFlow) Preflight(ctx context.Context, operation domain.Operation,
	hostID domain.HostID) (domain.Operation, bool, error) {
	if err := requireNodeWriteHealth(ctx, flow.node, hostID); err != nil {
		return operation, false, err
	}
	return operation, true, nil
}

func (flow backupDeleteFlow) Prepare(ctx context.Context, operation domain.Operation,
	_ domain.HostID) (store.OperationDispatch, error) {
	return flow.store.PrepareBackupDeleteDispatch(ctx, operation.ID)
}

func (flow backupDeleteFlow) Complete(ctx context.Context,
	dispatch store.OperationDispatch) (domain.Operation, error) {
	return flow.store.CompleteBackupDelete(ctx, dispatch)
}

func (backupDeleteFlow) Accepts(method nodeproto.Method) bool {
	return method == nodeproto.MethodBackupDelete
}

func (flow backupCreateFlow) Preflight(ctx context.Context, operation domain.Operation,
	hostID domain.HostID) (domain.Operation, bool, error) {
	serverID, err := operationServerID(operation)
	if err != nil {
		return operation, false, err
	}
	binding, err := flow.store.CurrentBinding(ctx, serverID)
	if err != nil {
		return operation, false, err
	}
	if binding.HostID != hostID || binding.Generation != operation.BindingGeneration ||
		(binding.PVE == nil) == (binding.Native == nil) {
		return operation, false, fmt.Errorf("config_changed: Backup Binding changed")
	}
	return operation, true, nil
}

func (flow backupCreateFlow) Prepare(ctx context.Context, operation domain.Operation,
	_ domain.HostID) (store.OperationDispatch, error) {
	return flow.store.PrepareBackupCreateDispatch(ctx, operation.ID)
}

func (flow backupCreateFlow) Complete(ctx context.Context,
	dispatch store.OperationDispatch) (domain.Operation, error) {
	return flow.store.CompleteBackupCreate(ctx, dispatch)
}

func (backupCreateFlow) Accepts(method nodeproto.Method) bool {
	return method == nodeproto.MethodBackupCreate
}

type resourceMutationFlow struct {
	store *store.Platform
	node  NodeCaller
}

func (flow resourceMutationFlow) Preflight(ctx context.Context, operation domain.Operation,
	hostID domain.HostID) (domain.Operation, bool, error) {
	if operation.Type == domain.OperationTypeServerMediaMount {
		var ready bool
		var err error
		operation, ready, err = flow.store.ResolveImageCopyDependency(ctx, operation.ID, nil)
		if err != nil || !ready {
			return operation, false, err
		}
	}
	if err := requireNodeWriteHealth(ctx, flow.node, hostID); err != nil {
		return operation, false, err
	}
	serverID, err := operationServerID(operation)
	if err != nil {
		return operation, false, err
	}
	binding, err := flow.store.CurrentBinding(ctx, serverID)
	if err != nil {
		return operation, false, err
	}
	if binding.HostID != hostID || binding.Generation != operation.BindingGeneration ||
		(binding.PVE == nil) == (binding.Native == nil) {
		return operation, false, fmt.Errorf("config_changed: resource Binding changed")
	}
	// Node collection follows the actual interface lifetime. A queued or
	// uncertain NIC deletion is not evidence that traffic has stopped.
	return operation, true, nil
}

func (flow resourceMutationFlow) Prepare(ctx context.Context, operation domain.Operation,
	_ domain.HostID) (store.OperationDispatch, error) {
	return flow.store.PrepareResourceMutationDispatch(ctx, operation.ID)
}

func (flow resourceMutationFlow) Complete(ctx context.Context,
	dispatch store.OperationDispatch) (domain.Operation, error) {
	return flow.store.CompleteResourceMutation(ctx, dispatch)
}

func (resourceMutationFlow) Accepts(method nodeproto.Method) bool {
	switch method {
	case nodeproto.MethodServerVolumeGrow, nodeproto.MethodServerVolumeChange,
		nodeproto.MethodServerNICChange, nodeproto.MethodServerMediaMount,
		nodeproto.MethodServerMediaEject:
		return true
	default:
		return false
	}
}

type configureFlow struct {
	store *store.Platform
	node  NodeCaller
}

type normalizationFlow struct {
	store *store.Platform
	node  NodeCaller
}

func (flow normalizationFlow) Preflight(ctx context.Context, operation domain.Operation,
	hostID domain.HostID) (domain.Operation, bool, error) {
	if err := requireNodeWriteHealth(ctx, flow.node, hostID); err != nil {
		return operation, false, err
	}
	plan, binding, err := flow.store.NativeNormalizationPreflight(ctx, operation.ID)
	if err != nil {
		if errors.Is(err, store.ErrConflict) {
			failed, rejectErr := flow.store.RejectQueuedNativeNormalization(ctx, operation.ID, "config_changed")
			return failed, false, rejectErr
		}
		return operation, false, err
	}
	if binding.HostID != hostID || binding.Native == nil {
		failed, rejectErr := flow.store.RejectQueuedNativeNormalization(ctx, operation.ID, "config_changed")
		return failed, false, rejectErr
	}
	providerValue, err := flow.store.GetProvider(ctx, binding.ProviderID)
	if err != nil {
		return operation, false, err
	}
	var snapshot nodeproto.NativeConfigurationSnapshot
	err = flow.node.Call(ctx, hostID, nodeproto.ProtocolBusinessV1,
		nodeproto.MethodServerConfigGet, "", nodeproto.NativeConfigurationGetRequest{
			Target: nodeproto.ServerTarget{ServerID: plan.ServerID,
				IncarnationID: binding.IncarnationID, Native: binding.Native},
			BindingGeneration: plan.BindingGeneration, Expected: plan.Before,
			ExpectedProviderDigest: plan.BaseProviderDigest,
		}, &snapshot)
	if err != nil {
		return operation, false, err
	}
	if snapshot.Validate() != nil || snapshot.ConfigurationDigest != plan.BaseProviderDigest {
		failed, rejectErr := flow.store.RejectQueuedNativeNormalization(ctx, operation.ID, "config_changed")
		return failed, false, rejectErr
	}
	if plan.Mode == domain.NativeNormalizationTakeover &&
		providerValue.Profile == domain.ProviderProfileVirtFusion {
		artifacts := nodeproto.NativeProviderArtifactSet{}
		if err := flow.node.Call(ctx, hostID, nodeproto.ProtocolBusinessV1,
			nodeproto.MethodNativeProviderArtifactGet, "", nodeproto.NativeProviderArtifactRequest{
				Target: nodeproto.ServerTarget{ServerID: plan.ServerID,
					IncarnationID: binding.IncarnationID, Native: binding.Native},
				BindingGeneration:           plan.BindingGeneration,
				ExpectedConfigurationDigest: plan.BaseProviderDigest,
				RecoveryArchive:             true,
			}, &artifacts); err != nil {
			if remote, ok := errors.AsType[*nodeclient.RemoteError](err); ok && !remote.Retryable {
				failed, rejectErr := flow.store.RejectQueuedNativeNormalization(ctx, operation.ID, remote.Code)
				return failed, false, rejectErr
			}
			return operation, false, err
		}
		defer clearNativeProviderArtifacts(&artifacts)
		if artifacts.Validate() != nil {
			return operation, false, fmt.Errorf("Native Provider configuration package is invalid")
		}
		if err := flow.store.StoreNativeRecoveryBundle(ctx, operation.ID, plan, artifacts); err != nil {
			if errors.Is(err, domain.ErrVirtFusionNativeFilters) {
				failed, rejectErr := flow.store.RejectQueuedNativeNormalization(ctx, operation.ID, "virtfusion_native_filters")
				return failed, false, rejectErr
			}
			return operation, false, err
		}
	}
	if plan.MeterBoundary {
		meterFlow := lifecycleFlow{store: flow.store, node: flow.node}
		if err := meterFlow.stopMeterSources(ctx, plan.ServerID, hostID,
			domain.CounterBoundaryInterface, ""); err != nil {
			return operation, false, err
		}
	}
	return operation, true, nil
}

func (flow normalizationFlow) Prepare(ctx context.Context, operation domain.Operation,
	_ domain.HostID) (store.OperationDispatch, error) {
	return flow.store.PrepareNativeNormalizationDispatch(ctx, operation.ID)
}

func (flow normalizationFlow) Complete(ctx context.Context,
	dispatch store.OperationDispatch) (domain.Operation, error) {
	request, err := nodeproto.DecodePayload[nodeproto.NativeNormalizationRequest](dispatch.Payload,
		nodeproto.MaximumServerNormalizePayload)
	if err != nil || request.Validate() != nil {
		return domain.Operation{}, fmt.Errorf("stored Native normalization dispatch is invalid")
	}
	var result nodeproto.NativeNormalizationResult
	if json.Unmarshal(dispatch.NodeResult, &result) != nil || result.Validate() != nil ||
		result.PlanID != request.PlanID || result.PlanDigest != request.PlanDigest {
		return domain.Operation{}, fmt.Errorf("stored Native normalization result is invalid")
	}
	expected, err := result.ProviderExpected(request)
	if err != nil {
		return domain.Operation{}, fmt.Errorf("stored Native normalization Provider projection is invalid")
	}
	var snapshot nodeproto.NativeConfigurationSnapshot
	err = flow.node.Call(ctx, dispatch.HostID, nodeproto.ProtocolBusinessV1,
		nodeproto.MethodServerConfigGet, "", nodeproto.NativeConfigurationGetRequest{
			Target: request.Target, BindingGeneration: request.Operation.BindingGeneration,
			Expected: expected, ExpectedProviderDigest: result.ConfigurationDigest,
		}, &snapshot)
	if err != nil {
		operation, readErr := flow.store.GetOperation(ctx, dispatch.OperationID)
		return operation, errors.Join(err, readErr)
	}
	var artifacts *nodeproto.NativeProviderArtifactSet
	if expected.Unknown != nil && result.ProviderArtifactSetDigest != request.After.Unknown.ArtifactSetDigest {
		artifacts = &nodeproto.NativeProviderArtifactSet{}
		if err := flow.node.Call(ctx, dispatch.HostID, nodeproto.ProtocolBusinessV1,
			nodeproto.MethodNativeProviderArtifactGet, "", nodeproto.NativeProviderArtifactRequest{
				Target: request.Target, BindingGeneration: request.Operation.BindingGeneration,
				ExpectedConfigurationDigest: result.ConfigurationDigest,
			}, artifacts); err != nil {
			return domain.Operation{}, err
		}
		defer clearNativeProviderArtifacts(artifacts)
		if artifacts.Validate() != nil || artifacts.Digest != result.ProviderArtifactSetDigest {
			return domain.Operation{}, fmt.Errorf("Native Provider artifact does not match the normalized configuration")
		}
	}
	return flow.store.ReconcileAndCompleteNativeNormalization(ctx, dispatch.OperationID, snapshot, artifacts)
}

func (normalizationFlow) Accepts(method nodeproto.Method) bool {
	return method == nodeproto.MethodServerNormalize
}

func (flow configureFlow) Preflight(ctx context.Context, operation domain.Operation, hostID domain.HostID) (domain.Operation, bool, error) {
	serverID, err := operationServerID(operation)
	if err != nil {
		return operation, false, err
	}
	binding, err := flow.store.CurrentBinding(ctx, serverID)
	if err != nil {
		return operation, false, err
	}
	if binding.Native != nil {
		change, err := nodeproto.DecodePayload[domain.ServerConfigurationChange](operation.Input, 1<<20)
		if err != nil || change.Desired.Native == nil {
			failed, rejectErr := flow.store.RejectQueuedConfiguration(ctx, operation.ID, "stored_intent_invalid")
			return failed, false, rejectErr
		}
		state, err := flow.store.NativeConfigState(ctx, serverID)
		if err != nil {
			return operation, false, err
		}
		committed := state.Committed
		if committed.Digest != change.CurrentRevision || state.CommittedProviderRev != change.CurrentProviderRevision {
			failed, rejectErr := flow.store.RejectQueuedConfiguration(ctx, operation.ID, "stored_intent_invalid")
			return failed, false, rejectErr
		}
		if rollout, ok, rolloutErr := flow.store.NativeConfigRollout(ctx, operation.ID); rolloutErr != nil {
			return operation, false, rolloutErr
		} else if ok && (state.Pending == nil || state.Pending.ID != rollout.Pending ||
			state.Pending.HostDefault != rollout.HostDefault ||
			state.PendingBaseRevision != committed.ID ||
			state.PendingBaseProvider != state.CommittedProviderRev) {
			failed, rejectErr := flow.store.RejectQueuedConfiguration(ctx, operation.ID, "config_changed")
			return failed, false, rejectErr
		}
		var snapshot nodeproto.NativeConfigurationSnapshot
		if err := flow.node.Call(ctx, hostID, nodeproto.ProtocolBusinessV1,
			nodeproto.MethodServerConfigGet, "", nodeproto.NativeConfigurationGetRequest{
				Target:            nodeproto.ServerTarget{ServerID: serverID, IncarnationID: binding.IncarnationID, Native: binding.Native},
				BindingGeneration: binding.Generation, Expected: committed.Config,
				ExpectedProviderDigest: state.CommittedProviderRev,
			}, &snapshot); err != nil {
			return operation, false, err
		}
		if snapshot.Validate() != nil || snapshot.ConfigurationDigest != change.CurrentProviderRevision {
			failed, rejectErr := flow.store.RejectQueuedConfiguration(ctx, operation.ID, "config_changed")
			return failed, false, rejectErr
		}
		return operation, true, nil
	}
	var located nodeproto.PVEBackendLocateResponse
	if err := flow.node.Call(ctx, hostID, nodeproto.ProtocolBusinessV1,
		nodeproto.MethodPVEBackendLocate, "", nodeproto.PVEBackendLocateRequest{
			GuestType: binding.PVE.GuestType, VMID: binding.PVE.VMID,
		}, &located); err != nil {
		return operation, false, err
	}
	return flow.store.ReconcilePVEOperationPlacement(ctx, operation.ID, hostID, located)
}

func (flow configureFlow) Prepare(ctx context.Context, operation domain.Operation, _ domain.HostID) (store.OperationDispatch, error) {
	return flow.store.PrepareConfigureDispatch(ctx, operation.ID)
}

func (flow configureFlow) Complete(ctx context.Context, dispatch store.OperationDispatch) (domain.Operation, error) {
	var targetEnvelope struct {
		Operation nodeproto.OperationMeta `json:"operation"`
		Target    nodeproto.ServerTarget  `json:"target"`
	}
	if err := json.Unmarshal(dispatch.Payload, &targetEnvelope); err != nil ||
		targetEnvelope.Target.Validate() != nil || targetEnvelope.Operation.BindingGeneration == 0 {
		return domain.Operation{}, fmt.Errorf("stored configure dispatch is invalid")
	}
	if targetEnvelope.Target.Native != nil {
		request, decodeErr := nodeproto.DecodePayload[nodeproto.NativeConfigureRequest](dispatch.Payload, 3<<20)
		if decodeErr != nil || request.Validate() != nil {
			return domain.Operation{}, fmt.Errorf("stored Native configure dispatch is invalid")
		}
		var result nodeproto.NativeConfigureResult
		if err := json.Unmarshal(dispatch.NodeResult, &result); err != nil || result.Validate() != nil {
			return domain.Operation{}, fmt.Errorf("stored Native configure result is invalid")
		}
		var snapshot nodeproto.NativeConfigurationSnapshot
		err := flow.node.Call(ctx, dispatch.HostID, nodeproto.ProtocolBusinessV1,
			nodeproto.MethodServerConfigGet, "", nodeproto.NativeConfigurationGetRequest{
				Target: targetEnvelope.Target, BindingGeneration: targetEnvelope.Operation.BindingGeneration,
				Expected: request.Desired, ExpectedProviderDigest: result.ConfigurationDigest,
			}, &snapshot)
		if err == nil {
			return flow.store.ReconcileAndCompleteNativeConfiguration(ctx, dispatch.OperationID, snapshot)
		}
		operation, readErr := flow.store.GetOperation(ctx, dispatch.OperationID)
		return operation, errors.Join(err, readErr)
	}
	var snapshot nodeproto.PVEConfigurationSnapshot
	if err := flow.node.Call(ctx, dispatch.HostID, nodeproto.ProtocolBusinessV1,
		nodeproto.MethodServerConfigGet, "", nodeproto.PVEConfigurationGetRequest{
			Target: targetEnvelope.Target, BindingGeneration: targetEnvelope.Operation.BindingGeneration,
		}, &snapshot); err != nil {
		operation, readErr := flow.store.GetOperation(ctx, dispatch.OperationID)
		return operation, errors.Join(err, readErr)
	}
	return flow.store.ReconcileAndCompletePVEConfiguration(ctx, dispatch.OperationID, snapshot)
}

func (configureFlow) Accepts(method nodeproto.Method) bool {
	return method == nodeproto.MethodServerConfigure
}

type passwordResetFlow struct {
	store *store.Platform
}

func (flow passwordResetFlow) Preflight(ctx context.Context, operation domain.Operation,
	hostID domain.HostID) (domain.Operation, bool, error) {
	serverID, err := operationServerID(operation)
	if err != nil {
		return operation, false, err
	}
	binding, err := flow.store.CurrentBinding(ctx, serverID)
	if err != nil {
		return operation, false, err
	}
	if binding.HostID != hostID || binding.Generation != operation.BindingGeneration {
		return operation, false, fmt.Errorf("config_changed: password reset Binding changed")
	}
	return operation, true, nil
}

func (flow passwordResetFlow) Prepare(ctx context.Context, operation domain.Operation,
	_ domain.HostID) (store.OperationDispatch, error) {
	return flow.store.GetOperationDispatch(ctx, operation.ID)
}

func (flow passwordResetFlow) Complete(ctx context.Context,
	dispatch store.OperationDispatch) (domain.Operation, error) {
	return flow.store.GetOperation(ctx, dispatch.OperationID)
}

func (passwordResetFlow) Accepts(method nodeproto.Method) bool {
	return method == nodeproto.MethodServerPasswordReset
}

func (dispatcher *Dispatcher) send(ctx context.Context, dispatch store.OperationDispatch) (nodeproto.OperationStatus, error) {
	var status nodeproto.OperationStatus
	var err error
	if dispatch.Method == nodeproto.MethodServerPasswordReset {
		err = dispatcher.sendPasswordReset(ctx, dispatch, &status)
	} else if dispatch.Method == nodeproto.MethodServerProvision {
		err = dispatcher.sendProvision(ctx, dispatch, &status)
	} else if dispatch.Method == nodeproto.MethodServerReinstall {
		err = dispatcher.sendReinstall(ctx, dispatch, &status)
	} else if dispatch.Method == nodeproto.MethodServerRescue {
		err = dispatcher.sendRescue(ctx, dispatch, &status)
	} else if dispatch.Method == nodeproto.MethodImageImport {
		err = dispatcher.sendImageImport(ctx, dispatch, &status)
	} else if dispatch.Method == nodeproto.MethodBackupCreate {
		err = dispatcher.sendBackupCreate(ctx, dispatch, &status)
	} else if dispatch.Method == nodeproto.MethodBackupVerify {
		err = dispatcher.sendBackupVerify(ctx, dispatch, &status)
	} else if dispatch.Method == nodeproto.MethodBackupRestore {
		err = dispatcher.sendBackupRestore(ctx, dispatch, &status)
	} else if dispatch.Method == nodeproto.MethodBackupDelete {
		err = dispatcher.sendBackupDelete(ctx, dispatch, &status)
	} else if dispatch.Method == nodeproto.MethodServerNormalize {
		err = dispatcher.sendNativeNormalization(ctx, dispatch, &status)
	} else {
		err = dispatcher.node.Call(ctx, dispatch.HostID, dispatch.Protocol, dispatch.Method,
			dispatch.OperationID, dispatch.Payload, &status)
	}
	if err == nil {
		return status, nil
	}
	if current, readErr := dispatcher.store.GetOperation(ctx, dispatch.OperationID); readErr == nil && current.State.Terminal() {
		return nodeproto.OperationStatus{}, err
	}
	if dispatch.State == store.OperationDispatchAcknowledged {
		return nodeproto.OperationStatus{}, err
	}
	var remote *nodeclient.RemoteError
	if errors.As(err, &remote) && noNodeSideEffect(remote.Code) {
		_, rejectErr := dispatcher.store.RejectOperationDispatch(ctx, dispatch.OperationID, remote.Code)
		if rejectErr != nil {
			return nodeproto.OperationStatus{}, errors.Join(err, rejectErr)
		}
		return nodeproto.OperationStatus{}, err
	}
	_, uncertainErr := dispatcher.store.MarkOperationDispatchUncertain(ctx, dispatch.OperationID, "node_transport_uncertain")
	if uncertainErr != nil {
		return nodeproto.OperationStatus{}, errors.Join(err, uncertainErr)
	}
	return nodeproto.OperationStatus{}, err
}

func (dispatcher *Dispatcher) injectInitialCredential(ctx context.Context,
	operationID domain.OperationID, purpose domain.OperationSecretPurpose,
	credential *nodeproto.InitialCredential) error {
	if credential == nil {
		return nil
	}
	password, err := dispatcher.store.InputOperationSecret(ctx, operationID, purpose, time.Now().UTC())
	if err != nil {
		return err
	}
	credential.Password = password
	return nil
}

func (dispatcher *Dispatcher) rejectCredentialUnavailable(ctx context.Context,
	dispatch store.OperationDispatch, err error) error {
	// Once Node has acknowledged the journal entry, absence of a replay secret
	// cannot prove that Provider work did not start. Keep the Operation active
	// for Node reconciliation instead of attempting an invalid rejection.
	if dispatch.State == store.OperationDispatchAcknowledged {
		return err
	}
	code := "secret_unavailable"
	if errors.Is(err, store.ErrSecretExpired) {
		code = "secret_expired"
	}
	_, rejectErr := dispatcher.store.RejectOperationDispatch(ctx, dispatch.OperationID, code)
	return errors.Join(err, rejectErr)
}

func clearInitialCredential(credential *nodeproto.InitialCredential) {
	if credential == nil {
		return
	}
	clear(credential.Password)
	credential.Password = nil
}

func (dispatcher *Dispatcher) sendProvision(ctx context.Context, dispatch store.OperationDispatch,
	status *nodeproto.OperationStatus) error {
	host, err := dispatcher.store.GetHost(ctx, dispatch.HostID)
	if err != nil {
		return err
	}
	switch host.Profile {
	case domain.NodeProfilePVE:
		request, err := nodeproto.DecodePayload[nodeproto.PVEProvisionRequest](dispatch.Payload, 1<<20)
		if err != nil || request.ValidateIntent() != nil {
			return dispatcher.rejectStoredIntent(ctx, dispatch,
				fmt.Errorf("stored PVE provision intent is invalid"))
		}
		if err := dispatcher.injectInitialCredential(ctx, dispatch.OperationID,
			domain.OperationSecretInitialCredential, request.InitialCredential); err != nil {
			return dispatcher.rejectCredentialUnavailable(ctx, dispatch, err)
		}
		defer clearInitialCredential(request.InitialCredential)
		if request.Validate() != nil {
			return dispatcher.rejectStoredIntent(ctx, dispatch,
				fmt.Errorf("PVE provision credential is invalid"))
		}
		return dispatcher.node.Call(ctx, dispatch.HostID, dispatch.Protocol, dispatch.Method,
			dispatch.OperationID, request, status)
	case domain.NodeProfileNativeQEMU:
		request, err := nodeproto.DecodePayload[nodeproto.NativeProvisionRequest](dispatch.Payload, 1<<20)
		if err != nil || request.ValidateIntent() != nil {
			return dispatcher.rejectStoredIntent(ctx, dispatch,
				fmt.Errorf("stored Native provision intent is invalid"))
		}
		if err := dispatcher.injectInitialCredential(ctx, dispatch.OperationID,
			domain.OperationSecretInitialCredential, request.InitialCredential); err != nil {
			return dispatcher.rejectCredentialUnavailable(ctx, dispatch, err)
		}
		defer clearInitialCredential(request.InitialCredential)
		if request.Validate() != nil {
			return dispatcher.rejectStoredIntent(ctx, dispatch,
				fmt.Errorf("Native provision credential is invalid"))
		}
		return dispatcher.node.Call(ctx, dispatch.HostID, dispatch.Protocol, dispatch.Method,
			dispatch.OperationID, request, status)
	default:
		return dispatcher.rejectStoredIntent(ctx, dispatch,
			fmt.Errorf("provision dispatch has an unsupported Node profile"))
	}
}

func (dispatcher *Dispatcher) sendReinstall(ctx context.Context, dispatch store.OperationDispatch,
	status *nodeproto.OperationStatus) error {
	request, err := nodeproto.DecodePayload[nodeproto.ServerReinstallRequest](dispatch.Payload, 1<<20)
	if err != nil || request.ValidateIntent() != nil {
		return dispatcher.rejectStoredIntent(ctx, dispatch,
			fmt.Errorf("stored reinstall intent is invalid"))
	}
	var credential *nodeproto.InitialCredential
	if request.PVE != nil {
		credential = request.PVE.InitialCredential
	} else if request.Native != nil {
		credential = request.Native.InitialCredential
	}
	if err := dispatcher.injectInitialCredential(ctx, dispatch.OperationID,
		domain.OperationSecretInitialCredential, credential); err != nil {
		return dispatcher.rejectCredentialUnavailable(ctx, dispatch, err)
	}
	defer clearInitialCredential(credential)
	if request.Validate() != nil {
		return dispatcher.rejectStoredIntent(ctx, dispatch,
			fmt.Errorf("reinstall credential is invalid"))
	}
	return dispatcher.node.Call(ctx, dispatch.HostID, dispatch.Protocol, dispatch.Method,
		dispatch.OperationID, request, status)
}

func (dispatcher *Dispatcher) sendRescue(ctx context.Context, dispatch store.OperationDispatch,
	status *nodeproto.OperationStatus) error {
	request, err := nodeproto.DecodePayload[nodeproto.NativeRescueRequest](dispatch.Payload, 1<<20)
	if err != nil || request.ValidateIntent() != nil {
		return dispatcher.rejectStoredIntent(ctx, dispatch,
			fmt.Errorf("stored rescue intent is invalid"))
	}
	if err := dispatcher.injectInitialCredential(ctx, dispatch.OperationID,
		domain.OperationSecretRescueCredential, request.InitialCredential); err != nil {
		return dispatcher.rejectCredentialUnavailable(ctx, dispatch, err)
	}
	defer clearInitialCredential(request.InitialCredential)
	if request.Validate() != nil {
		return dispatcher.rejectStoredIntent(ctx, dispatch,
			fmt.Errorf("rescue credential is invalid"))
	}
	return dispatcher.node.Call(ctx, dispatch.HostID, dispatch.Protocol, dispatch.Method,
		dispatch.OperationID, request, status)
}

func (dispatcher *Dispatcher) sendNativeNormalization(ctx context.Context,
	dispatch store.OperationDispatch, status *nodeproto.OperationStatus) error {
	request, err := nodeproto.DecodePayload[nodeproto.NativeNormalizationRequest](dispatch.Payload,
		nodeproto.MaximumServerNormalizePayload)
	if err != nil || request.Validate() != nil {
		return dispatcher.rejectStoredIntent(ctx, dispatch,
			fmt.Errorf("stored Native normalization intent is invalid"))
	}
	return dispatcher.node.Call(ctx, dispatch.HostID, dispatch.Protocol, dispatch.Method,
		dispatch.OperationID, request, status)
}

func (dispatcher *Dispatcher) sendBackupVerify(ctx context.Context, dispatch store.OperationDispatch,
	status *nodeproto.OperationStatus) error {
	request, err := nodeproto.DecodePayload[nodeproto.BackupVerifyRequest](dispatch.Payload, 1<<20)
	if err == nil {
		err = request.ValidateIntent()
	}
	if err != nil {
		return dispatcher.rejectStoredIntent(ctx, dispatch, err)
	}
	request.Repository.Secrets, err = dispatcher.backupRepositorySecrets(ctx, dispatch,
		request.Repository)
	if err != nil {
		return err
	}
	defer request.Repository.Secrets.Clear()
	return dispatcher.node.Call(ctx, dispatch.HostID, dispatch.Protocol, dispatch.Method,
		dispatch.OperationID, request, status)
}

func (dispatcher *Dispatcher) sendBackupCreate(ctx context.Context, dispatch store.OperationDispatch,
	status *nodeproto.OperationStatus) error {
	request, err := nodeproto.DecodePayload[nodeproto.BackupCreateRequest](dispatch.Payload, 3<<20)
	if err == nil {
		err = request.ValidateIntent()
	}
	if err != nil {
		return dispatcher.rejectStoredIntent(ctx, dispatch, err)
	}
	request.Repository.Secrets, err = dispatcher.backupRepositorySecrets(ctx, dispatch,
		request.Repository)
	if err != nil {
		return err
	}
	defer request.Repository.Secrets.Clear()
	return dispatcher.node.Call(ctx, dispatch.HostID, dispatch.Protocol, dispatch.Method,
		dispatch.OperationID, request, status)
}

func (dispatcher *Dispatcher) sendBackupRestore(ctx context.Context, dispatch store.OperationDispatch,
	status *nodeproto.OperationStatus) error {
	request, err := nodeproto.DecodePayload[nodeproto.BackupRestoreRequest](dispatch.Payload, 3<<20)
	if err == nil {
		err = request.ValidateIntent()
	}
	if err != nil {
		return dispatcher.rejectStoredIntent(ctx, dispatch, err)
	}
	request.Repository.Secrets, err = dispatcher.backupRepositorySecrets(ctx, dispatch,
		request.Repository)
	if err != nil {
		return err
	}
	defer request.Repository.Secrets.Clear()
	return dispatcher.node.Call(ctx, dispatch.HostID, dispatch.Protocol, dispatch.Method,
		dispatch.OperationID, request, status)
}

func (dispatcher *Dispatcher) sendBackupDelete(ctx context.Context, dispatch store.OperationDispatch,
	status *nodeproto.OperationStatus) error {
	request, err := nodeproto.DecodePayload[nodeproto.BackupDeleteRequest](dispatch.Payload, 1<<20)
	if err == nil {
		err = request.ValidateIntent()
	}
	if err != nil {
		return dispatcher.rejectStoredIntent(ctx, dispatch, err)
	}
	request.Repository.Secrets, err = dispatcher.backupRepositorySecrets(ctx, dispatch,
		request.Repository)
	if err != nil {
		return err
	}
	defer request.Repository.Secrets.Clear()
	return dispatcher.node.Call(ctx, dispatch.HostID, dispatch.Protocol, dispatch.Method,
		dispatch.OperationID, request, status)
}

func (dispatcher *Dispatcher) sendImageImport(ctx context.Context, dispatch store.OperationDispatch,
	status *nodeproto.OperationStatus) error {
	request, err := nodeproto.DecodePayload[nodeproto.ImageImportRequest](dispatch.Payload, 1<<20)
	if err == nil {
		err = request.ValidateIntent()
	}
	if err != nil {
		return dispatcher.rejectStoredIntent(ctx, dispatch, err)
	}
	source, err := dispatcher.store.InputOperationSecret(ctx, dispatch.OperationID,
		domain.OperationSecretImageSource, time.Now().UTC())
	if err != nil {
		code := "secret_unavailable"
		if errors.Is(err, store.ErrSecretExpired) {
			code = "secret_expired"
		}
		_, rejectErr := dispatcher.store.RejectOperationDispatch(ctx, dispatch.OperationID, code)
		return errors.Join(err, rejectErr)
	}
	request.SourceURL = source
	defer func() {
		clear(request.SourceURL)
		request.SourceURL = nil
	}()
	return dispatcher.node.Call(ctx, dispatch.HostID, dispatch.Protocol, dispatch.Method,
		dispatch.OperationID, request, status)
}

func (dispatcher *Dispatcher) rejectStoredIntent(ctx context.Context, dispatch store.OperationDispatch,
	validationErr error) error {
	_, rejectErr := dispatcher.store.RejectOperationDispatch(ctx, dispatch.OperationID, "stored_intent_invalid")
	return errors.Join(validationErr, rejectErr)
}

func (dispatcher *Dispatcher) backupRepositorySecrets(ctx context.Context,
	dispatch store.OperationDispatch,
	repository nodeproto.BackupRepositoryTarget) (nodeproto.BackupRepositorySecrets, error) {
	if !repository.NeedsSecrets() {
		return nodeproto.BackupRepositorySecrets{}, nil
	}
	if dispatch.State == store.OperationDispatchAcknowledged {
		return dispatcher.store.BackupRepositoryReplaySecrets(ctx, dispatch.OperationID)
	}
	payload, err := dispatcher.store.InputOperationSecret(ctx, dispatch.OperationID,
		domain.OperationSecretBackupRepository, time.Now().UTC())
	if err == nil {
		defer clear(payload)
		secrets, decodeErr := nodeproto.DecodePayload[nodeproto.BackupRepositorySecrets](payload, 64<<10)
		if decodeErr == nil {
			return secrets, nil
		}
		err = decodeErr
	}
	return nodeproto.BackupRepositorySecrets{}, dispatcher.rejectCredentialUnavailable(ctx, dispatch, err)
}

func (dispatcher *Dispatcher) sendPasswordReset(ctx context.Context, dispatch store.OperationDispatch,
	status *nodeproto.OperationStatus) error {
	request, err := nodeproto.DecodePayload[nodeproto.PasswordResetRequest](dispatch.Payload, 64<<10)
	if err != nil {
		_, rejectErr := dispatcher.store.RejectOperationDispatch(ctx, dispatch.OperationID, "stored_intent_invalid")
		return errors.Join(err, rejectErr)
	}
	password, err := dispatcher.store.InputOperationSecret(ctx, dispatch.OperationID,
		domain.OperationSecretPasswordReset, time.Now().UTC())
	if err != nil {
		code := "secret_unavailable"
		if errors.Is(err, store.ErrSecretExpired) {
			code = "secret_expired"
		}
		_, rejectErr := dispatcher.store.RejectOperationDispatch(ctx, dispatch.OperationID, code)
		return errors.Join(err, rejectErr)
	}
	request.Password = password
	defer func() {
		clear(request.Password)
		request.Password = nil
	}()
	return dispatcher.node.Call(ctx, dispatch.HostID, dispatch.Protocol, dispatch.Method,
		dispatch.OperationID, request, status)
}

func (dispatcher *Dispatcher) reconcileOrResend(ctx context.Context, dispatch store.OperationDispatch) (nodeproto.OperationStatus, error) {
	status, err := dispatcher.queryNodeOperation(ctx, dispatch)
	if err == nil {
		return status, nil
	}
	var remote *nodeclient.RemoteError
	if !errors.As(err, &remote) || remote.Code != "operation_not_found" {
		if dispatch.State == store.OperationDispatchSending {
			if _, uncertainErr := dispatcher.store.MarkOperationDispatchUncertain(ctx, dispatch.OperationID, "node_reconcile_unreachable"); uncertainErr != nil {
				return nodeproto.OperationStatus{}, errors.Join(err, uncertainErr)
			}
		}
		return nodeproto.OperationStatus{}, err
	}
	// Backup verification is read-only and its payload is immutable. If the
	// exact Node journal entry is absent, replaying it cannot mutate Provider
	// state, so it must not enter the manual resolution path used by writes.
	if dispatch.Method == nodeproto.MethodBackupVerify {
		return dispatcher.send(ctx, dispatch)
	}
	if dispatch.State == store.OperationDispatchSending {
		if _, err := dispatcher.store.MarkOperationDispatchUncertain(ctx, dispatch.OperationID, "node_operation_absent"); err != nil {
			return nodeproto.OperationStatus{}, err
		}
	}
	if _, err := dispatcher.store.MarkOperationDispatchAbsent(ctx, dispatch.OperationID); err != nil {
		return nodeproto.OperationStatus{}, err
	}
	return nodeproto.OperationStatus{}, store.ErrOperationUncertain
}

func (dispatcher *Dispatcher) queryNodeOperation(ctx context.Context, dispatch store.OperationDispatch) (nodeproto.OperationStatus, error) {
	var status nodeproto.OperationStatus
	err := dispatcher.node.Call(ctx, dispatch.HostID, nodeproto.ProtocolBusinessV1,
		nodeproto.MethodOperationGet, dispatch.OperationID,
		nodeproto.OperationGetRequest{OperationID: dispatch.OperationID}, &status)
	return status, err
}

func (dispatcher *Dispatcher) queryCredentialOperation(ctx context.Context,
	dispatch store.OperationDispatch) (nodeproto.OperationStatus, error) {
	status, err := dispatcher.queryNodeOperation(ctx, dispatch)
	if err != nil || status.State.Terminal() {
		return status, err
	}
	// Persist the observation before attempting secret replay. A restarted Node
	// may still need the input, but expiry must not hide an available outcome.
	acknowledged, err := dispatcher.store.AcknowledgeOperationDispatch(ctx, dispatch.OperationID, status)
	if err != nil {
		return nodeproto.OperationStatus{}, err
	}
	return dispatcher.send(ctx, acknowledged)
}

type provisionFlow struct {
	store          *store.Platform
	node           NodeCaller
	refreshCatalog func(context.Context, string) error
}

// reinstallFlow keeps reinstall as one durable destructive state machine.
// The Manager never closes the old Binding until the Node has completed both
// Provider steps and a fresh inventory proves the replacement incarnation.
type reinstallFlow struct {
	store          *store.Platform
	node           NodeCaller
	refreshCatalog func(context.Context, string) error
}

// rescueFlow preserves the normal Binding and configuration while a temporary
// live boot is active.
type rescueFlow struct {
	store *store.Platform
	node  NodeCaller
}

func (flow rescueFlow) Preflight(ctx context.Context, operation domain.Operation,
	hostID domain.HostID) (domain.Operation, bool, error) {
	if operation.Type == domain.OperationTypeServerRescueEnter {
		var ready bool
		var err error
		operation, ready, err = flow.store.ResolveImageCopyDependency(ctx, operation.ID, nil)
		if err != nil || !ready {
			return operation, false, err
		}
	}
	if err := requireNodeWriteHealth(ctx, flow.node, hostID); err != nil {
		return operation, false, err
	}
	return operation, true, nil
}

func (flow rescueFlow) Prepare(ctx context.Context, operation domain.Operation,
	_ domain.HostID) (store.OperationDispatch, error) {
	dispatch, err := flow.store.PrepareRescueDispatch(ctx, operation.ID)
	if err == nil {
		return dispatch, nil
	}
	if errors.Is(err, store.ErrConflict) || errors.Is(err, store.ErrInvalid) ||
		errors.Is(err, store.ErrNotFound) {
		_, failErr := flow.store.FailRescueBeforeDispatch(ctx, operation.ID,
			"rescue_intent_invalidated")
		return store.OperationDispatch{}, errors.Join(err, failErr)
	}
	return store.OperationDispatch{}, err
}

func (flow rescueFlow) Complete(ctx context.Context,
	dispatch store.OperationDispatch) (domain.Operation, error) {
	inventory, err := readInventory(ctx, flow.store, flow.node, dispatch.HostID, nodeproto.InventoryRequest{})
	if err != nil {
		operation, readErr := flow.store.GetOperation(ctx, dispatch.OperationID)
		return operation, errors.Join(err, readErr)
	}
	return flow.store.ReconcileAndCompleteRescue(ctx, dispatch, inventory)
}

func (rescueFlow) Accepts(method nodeproto.Method) bool {
	return method == nodeproto.MethodServerRescue
}

// rebindFlow commits an administrator-accepted external placement on the
// target Node; it never contacts the stale source placement.
type rebindFlow struct {
	store *store.Platform
	node  NodeCaller
}

func (flow rebindFlow) Preflight(ctx context.Context, operation domain.Operation,
	targetHostID domain.HostID) (domain.Operation, bool, error) {
	plan, err := flow.store.PVERebindPlan(ctx, operation.ID)
	if err != nil {
		return operation, false, err
	}
	if targetHostID != plan.TargetHostID || !plan.Available {
		return operation, false, fmt.Errorf("config_changed: PVE rebind target is no longer available")
	}
	if err := requireNodeWriteHealth(ctx, flow.node, targetHostID); err != nil {
		return operation, false, err
	}
	return operation, true, nil
}

func (flow rebindFlow) Prepare(ctx context.Context, operation domain.Operation,
	_ domain.HostID) (store.OperationDispatch, error) {
	return flow.store.PreparePVERebindDispatch(ctx, operation.ID)
}

func (flow rebindFlow) Complete(ctx context.Context,
	dispatch store.OperationDispatch) (domain.Operation, error) {
	completed, err := flow.store.CompletePVERebind(ctx, dispatch.OperationID)
	if err != nil {
		return domain.Operation{}, err
	}
	return completed.Operation, nil
}

func (rebindFlow) Accepts(method nodeproto.Method) bool {
	return method == nodeproto.MethodServerRebind
}

func (flow reinstallFlow) Preflight(ctx context.Context, operation domain.Operation,
	hostID domain.HostID) (domain.Operation, bool, error) {
	var ready bool
	var err error
	operation, ready, err = flow.store.ResolveImageCopyDependency(ctx, operation.ID, flow.refreshCatalog)
	if err != nil || !ready {
		return operation, false, err
	}
	if err := requireNodeWriteHealth(ctx, flow.node, hostID); err != nil {
		return operation, false, err
	}
	serverID, err := operationServerID(operation)
	if err != nil {
		return operation, false, err
	}
	binding, err := flow.store.CurrentBinding(ctx, serverID)
	if err != nil {
		return operation, false, err
	}
	if binding.HostID != hostID || binding.Generation == ^uint64(0) ||
		binding.Generation+1 != operation.BindingGeneration {
		return operation, false, fmt.Errorf("config_changed: reinstall Binding changed after confirmation")
	}
	if binding.PVE != nil {
		var located nodeproto.PVEBackendLocateResponse
		if err := flow.node.Call(ctx, hostID, nodeproto.ProtocolBusinessV1,
			nodeproto.MethodPVEBackendLocate, "", nodeproto.PVEBackendLocateRequest{
				GuestType: binding.PVE.GuestType, VMID: binding.PVE.VMID,
			}, &located); err != nil {
			return operation, false, err
		}
		if err := flow.store.VerifyPVEReinstallCurrent(ctx, operation.ID, hostID, located); err != nil {
			return operation, false, err
		}
	}
	return operation, true, nil
}

func (flow reinstallFlow) Prepare(ctx context.Context, operation domain.Operation,
	_ domain.HostID) (store.OperationDispatch, error) {
	return flow.store.PrepareReinstallDispatch(ctx, operation.ID)
}

func (flow reinstallFlow) Complete(ctx context.Context,
	dispatch store.OperationDispatch) (domain.Operation, error) {
	request, err := nodeproto.DecodePayload[nodeproto.ServerReinstallRequest](dispatch.Payload, 1<<20)
	if err != nil || request.ValidateIntent() != nil {
		return domain.Operation{}, fmt.Errorf("stored reinstall dispatch is invalid")
	}
	result, err := nodeproto.DecodePayload[nodeproto.ServerReinstallResult](dispatch.NodeResult, 64<<10)
	if err != nil || result.Validate() != nil {
		return domain.Operation{}, fmt.Errorf("stored reinstall result is invalid")
	}
	inventory, err := readInventory(ctx, flow.store, flow.node, dispatch.HostID, nodeproto.InventoryRequest{})
	if err != nil {
		operation, readErr := flow.store.GetOperation(ctx, dispatch.OperationID)
		return operation, errors.Join(err, readErr)
	}
	completed, err := flow.store.ReconcileAndCompleteReinstall(ctx, dispatch.OperationID, inventory)
	if err != nil {
		return domain.Operation{}, err
	}
	return completed.Operation, nil
}

func (reinstallFlow) Accepts(method nodeproto.Method) bool {
	return method == nodeproto.MethodServerReinstall
}

func (flow provisionFlow) Preflight(ctx context.Context, operation domain.Operation, hostID domain.HostID) (domain.Operation, bool, error) {
	var ready bool
	var err error
	operation, ready, err = flow.store.ResolveImageCopyDependency(ctx, operation.ID, flow.refreshCatalog)
	if err != nil || !ready {
		return operation, false, err
	}
	if err := requireNodeWriteHealth(ctx, flow.node, hostID); err != nil {
		return operation, false, err
	}
	target, err := flow.store.ProvisioningTarget(ctx, operation.ID)
	if err != nil {
		return operation, false, err
	}
	if target.HostID != hostID {
		return operation, false, fmt.Errorf("stored provisioning Host changed")
	}
	if target.Kind == domain.ServerKindNativeQEMU {
		inventory, err := readInventory(ctx, flow.store, flow.node, hostID, nodeproto.InventoryRequest{})
		if err != nil {
			return operation, false, err
		}
		return flow.store.ReconcileNativeProvisionAllocation(ctx, operation.ID, hostID, inventory)
	}
	operation, ready, err = ensurePVEVMIDReservation(ctx, flow.store, flow.node,
		operation, hostID, nodeproto.PVEVMIDPurposeServer)
	if err != nil || !ready {
		return operation, false, err
	}
	reservation, err := flow.store.GetPVEProvisionReservation(ctx, operation.ID)
	if err != nil {
		return operation, false, err
	}
	var located nodeproto.PVEBackendLocateResponse
	if err := flow.node.Call(ctx, hostID, nodeproto.ProtocolBusinessV1,
		nodeproto.MethodPVEBackendLocate, "", nodeproto.PVEBackendLocateRequest{
			GuestType: reservation.GuestType, VMID: reservation.VMID,
		}, &located); err != nil {
		return operation, false, err
	}
	return flow.store.ReconcilePVEProvisionAllocation(ctx, operation.ID, hostID, located)
}

func releasePVEAllocator(ctx context.Context, platform *store.Platform,
	operationID domain.OperationID, cause error) error {
	// The allocator is local durable state. Its cleanup must still run when the
	// Node call failed because the request deadline or connection was canceled.
	if err := platform.ReleasePVEAllocator(context.WithoutCancel(ctx), operationID); err != nil {
		return errors.Join(cause, fmt.Errorf("release PVE VMID allocator: %w", err))
	}
	return cause
}

func ensurePVEVMIDReservation(ctx context.Context, platform *store.Platform, node NodeCaller,
	operation domain.Operation, hostID domain.HostID,
	purpose nodeproto.PVEVMIDPurpose) (domain.Operation, bool, error) {
	vmid, exists, err := platform.ReservedPVEVMID(ctx, operation.ID)
	if err != nil {
		return operation, false, err
	}
	if exists && (nodeproto.PVEVMIDNextResponse{VMID: vmid}).Validate(purpose) != nil {
		return operation, false, fmt.Errorf("stored PVE VMID does not match its allocation purpose")
	}
	if exists {
		return operation, true, nil
	}
	acquired, err := platform.AcquirePVEAllocator(ctx, operation.ID)
	if err != nil || !acquired {
		return operation, false, err
	}
	excluded, err := platform.PVEVMIDExclusions(ctx, operation.ID, purpose)
	if err != nil {
		return operation, false, releasePVEAllocator(ctx, platform, operation.ID, err)
	}
	request := nodeproto.PVEVMIDNextRequest{Purpose: purpose, ExcludedVMIDs: excluded}
	var next nodeproto.PVEVMIDNextResponse
	if err := node.Call(ctx, hostID, nodeproto.ProtocolBusinessV1,
		nodeproto.MethodPVEVMIDNext, "", request, &next); err != nil {
		var remote *nodeclient.RemoteError
		if errors.As(err, &remote) && remote.Code == "capacity_exceeded" && !remote.Retryable {
			rejected, rejectErr := platform.RejectPVEVMIDAllocation(
				context.WithoutCancel(ctx), operation.ID)
			if rejectErr != nil {
				return operation, false, errors.Join(err, rejectErr)
			}
			return rejected, false, nil
		}
		return operation, false, releasePVEAllocator(ctx, platform, operation.ID, err)
	}
	if err := next.Validate(purpose); err != nil {
		return operation, false, releasePVEAllocator(ctx, platform, operation.ID, err)
	}
	if _, err := platform.ReservePVEVMID(ctx, operation.ID, next.VMID); err != nil {
		return operation, false, releasePVEAllocator(ctx, platform, operation.ID, err)
	}
	return operation, true, nil
}

type importFlow struct {
	store *store.Platform
	node  NodeCaller
}

func (flow importFlow) Preflight(ctx context.Context, operation domain.Operation, hostID domain.HostID) (domain.Operation, bool, error) {
	if err := requireNodeWriteHealth(ctx, flow.node, hostID); err != nil {
		return operation, false, err
	}
	kind, err := flow.store.ImportBackendKind(ctx, operation.ID)
	if err != nil {
		return operation, false, err
	}
	if kind == domain.ServerKindNativeQEMU {
		// The Native Driver performs the final persistent-digest compare in the
		// same critical section as the metadata write. A separate read here
		// would add a race without strengthening the contract.
		return operation, true, nil
	}
	target, err := flow.store.GetPVEImportTarget(ctx, operation.ID)
	if err != nil {
		return operation, false, err
	}
	if target.HostID != hostID {
		return operation, false, fmt.Errorf("stored PVE import Host changed")
	}
	var inspection nodeproto.PVEBackendInspection
	if err := flow.node.Call(ctx, hostID, nodeproto.ProtocolBusinessV1,
		nodeproto.MethodPVEBackendInspect, "", nodeproto.PVEBackendLocateRequest{
			GuestType: target.GuestType, VMID: target.VMID,
		}, &inspection); err != nil {
		return operation, false, err
	}
	if inspection.Validate() != nil || inspection.Request.GuestType != target.GuestType || inspection.Request.VMID != target.VMID {
		return operation, false, fmt.Errorf("PVE import inspection does not match its target")
	}
	if inspection.ConfigurationDigest != target.ExpectedDigest {
		failed, err := flow.store.RejectQueuedImport(ctx, operation.ID, "config_changed")
		return failed, false, err
	}
	return operation, true, nil
}

func (flow importFlow) Prepare(ctx context.Context, operation domain.Operation, _ domain.HostID) (store.OperationDispatch, error) {
	kind, err := flow.store.ImportBackendKind(ctx, operation.ID)
	if err != nil {
		return store.OperationDispatch{}, err
	}
	if kind == domain.ServerKindNativeQEMU {
		return flow.store.PrepareNativeImportDispatch(ctx, operation.ID)
	}
	return flow.store.PreparePVEImportDispatch(ctx, operation.ID)
}

func (flow importFlow) Complete(ctx context.Context, dispatch store.OperationDispatch) (domain.Operation, error) {
	inventory, err := readInventory(ctx, flow.store, flow.node, dispatch.HostID, nodeproto.InventoryRequest{})
	if err != nil {
		operation, readErr := flow.store.GetOperation(ctx, dispatch.OperationID)
		return operation, errors.Join(err, readErr)
	}
	var completed store.ProvisioningCompletionResult
	if inventory.Profile == domain.NodeProfileNativeQEMU {
		var request nodeproto.NativeImportRequest
		var result nodeproto.NativeImportResult
		if json.Unmarshal(dispatch.Payload, &request) != nil || request.Validate() != nil ||
			json.Unmarshal(dispatch.NodeResult, &result) != nil || result.Validate() != nil {
			return domain.Operation{}, fmt.Errorf("stored Node Native import result is invalid")
		}
		var artifacts *nodeproto.NativeProviderArtifactSet
		if nativeProviderArtifactsRequired(result.Observation) {
			artifacts = &nodeproto.NativeProviderArtifactSet{}
			if err := flow.node.Call(ctx, dispatch.HostID, nodeproto.ProtocolBusinessV1,
				nodeproto.MethodNativeProviderArtifactGet, "", nodeproto.NativeProviderArtifactRequest{
					Target: request.Target, BindingGeneration: request.Operation.BindingGeneration,
					ExpectedConfigurationDigest: result.Observation.ConfigurationDigest,
				}, artifacts); err != nil {
				return domain.Operation{}, err
			}
			defer clearNativeProviderArtifacts(artifacts)
			if artifacts.Validate() != nil || artifacts.Digest != result.Observation.ArtifactSetDigest {
				return domain.Operation{}, fmt.Errorf("Native Provider artifact does not match the imported configuration")
			}
		}
		completed, err = flow.store.ReconcileAndCompleteNativeImport(
			ctx, dispatch.OperationID, inventory, artifacts)
	} else {
		completed, err = flow.store.ReconcileAndCompletePVEImport(ctx, dispatch.OperationID, inventory)
	}
	if err != nil {
		return domain.Operation{}, err
	}
	return completed.Operation, nil
}

func nativeProviderArtifactsRequired(observation domain.NativeBackendObservation) bool {
	return observation.Observed.Security.ArtifactOnly || observation.Observed.Security.NICPolicy == "libvirt_nwfilter"
}

func clearNativeProviderArtifacts(set *nodeproto.NativeProviderArtifactSet) {
	if set == nil {
		return
	}
	for index := range set.Artifacts {
		clear(set.Artifacts[index].Data)
	}
}

func (importFlow) Accepts(method nodeproto.Method) bool {
	return method == nodeproto.MethodServerImport
}

func requireNodeWriteHealth(ctx context.Context, node NodeCaller, hostID domain.HostID) error {
	var health nodeproto.HealthResponse
	if err := node.Call(ctx, hostID, nodeproto.ProtocolMaintenanceV1,
		nodeproto.MethodHealth, "", nodeproto.EmptyRequest{}, &health); err != nil {
		return err
	}
	const minimumOperationStateBytes = 256 << 20
	if health.Validate() != nil || !health.DaemonReady || !health.DriverReady ||
		!health.JournalReady || !health.ReleaseReady || !health.MeterReady || !health.ClockSynchronized ||
		health.FreeStateBytes < minimumOperationStateBytes {
		return fmt.Errorf("provider_unavailable: Host health does not permit a new write Operation")
	}
	var probe nodeproto.ProviderProbeResponse
	if err := node.Call(ctx, hostID, nodeproto.ProtocolBusinessV1,
		nodeproto.MethodProviderProbe, "", nodeproto.EmptyRequest{}, &probe); err != nil {
		return err
	}
	if probe.Validate() != nil {
		return fmt.Errorf("provider_unavailable: live Provider probe is invalid")
	}
	return nil
}

func (flow provisionFlow) Prepare(ctx context.Context, operation domain.Operation, _ domain.HostID) (store.OperationDispatch, error) {
	return flow.store.PrepareProvisionDispatch(ctx, operation.ID)
}

func (flow provisionFlow) Complete(ctx context.Context, dispatch store.OperationDispatch) (domain.Operation, error) {
	inventory, err := readInventory(ctx, flow.store, flow.node, dispatch.HostID, nodeproto.InventoryRequest{})
	if err != nil {
		operation, readErr := flow.store.GetOperation(ctx, dispatch.OperationID)
		return operation, errors.Join(err, readErr)
	}
	var completed store.ProvisioningCompletionResult
	if inventory.Profile == domain.NodeProfileNativeQEMU {
		completed, err = flow.store.ReconcileAndCompleteNativeProvision(ctx, dispatch.OperationID, inventory)
	} else {
		completed, err = flow.store.ReconcileAndCompletePVEProvision(ctx, dispatch.OperationID, inventory)
	}
	if err != nil {
		return domain.Operation{}, err
	}
	return completed.Operation, nil
}

func (provisionFlow) Accepts(method nodeproto.Method) bool {
	return method == nodeproto.MethodServerProvision
}

type lifecycleFlow struct {
	store *store.Platform
	node  NodeCaller
}

func (flow lifecycleFlow) Preflight(ctx context.Context, operation domain.Operation, hostID domain.HostID) (domain.Operation, bool, error) {
	serverID, err := operationServerID(operation)
	if err != nil {
		return operation, false, err
	}
	binding, err := flow.store.CurrentBinding(ctx, serverID)
	if err != nil {
		return operation, false, err
	}
	if binding.PVE == nil {
		if operation.Type == domain.OperationTypeServerShutdown {
			return flow.store.PrepareShutdownMedia(ctx, operation, binding)
		}
		return operation, true, nil
	}
	var located nodeproto.PVEBackendLocateResponse
	if err := flow.node.Call(ctx, hostID, nodeproto.ProtocolBusinessV1,
		nodeproto.MethodPVEBackendLocate, "", nodeproto.PVEBackendLocateRequest{
			GuestType: binding.PVE.GuestType, VMID: binding.PVE.VMID,
		}, &located); err != nil {
		return operation, false, err
	}
	// Node keeps collecting throughout the Provider operation, including a
	// failed or uncertain stop. Only observed stoppage can end that source.
	return flow.store.ReconcilePVEOperationPlacement(ctx, operation.ID, hostID, located)
}

func (flow lifecycleFlow) stopMeterSources(ctx context.Context, serverID domain.ServerID,
	hostID domain.HostID, boundary domain.CounterBoundary, nicID domain.NICID) error {
	sources, err := flow.store.ListCurrentServerMeterSources(ctx, serverID)
	if err != nil {
		return err
	}
	for _, source := range sources {
		if nicID != "" && source.NICID != nicID {
			continue
		}
		if source.HostID != hostID {
			return fmt.Errorf("operation_uncertain: current MeterSource belongs to another Host")
		}
		ended, err := flow.node.StopMeterSource(ctx, hostID, nodeproto.MeterSourceStopRequest{
			InstallationID: source.InstallationID, SourceID: source.ID, Boundary: boundary,
		})
		if err != nil {
			ended, err = flow.endedMeterState(ctx, source)
			if err != nil {
				return err
			}
		}
		if err := flow.store.RegisterNodeMeterSources(ctx, hostID, source.InstallationID, ended); err != nil {
			return err
		}
		if ended.Incomplete {
			if _, err := flow.store.FinishNodeMeterSource(ctx, hostID, source.InstallationID, ended); err != nil {
				return err
			}
			continue
		}
		if err := flow.ingestMeterThrough(ctx, source, ended.EndSequence); err != nil {
			return err
		}
		closed, err := flow.store.FinishNodeMeterSource(ctx, hostID, source.InstallationID, ended)
		if err != nil {
			return err
		}
		if !closed {
			return fmt.Errorf("operation_uncertain: terminal Meter boundary is not in the central ledger")
		}
	}
	return nil
}

func (flow lifecycleFlow) endedMeterState(ctx context.Context, source domain.MeterSource) (nodeproto.MeterSourceState, error) {
	local, err := flow.node.ListMeterSources(ctx, source.HostID, source.InstallationID)
	if err != nil {
		return nodeproto.MeterSourceState{}, err
	}
	for _, candidate := range local.Sources {
		if candidate.SourceID == source.ID && candidate.EndedAt != nil {
			return candidate, nil
		}
	}
	return nodeproto.MeterSourceState{}, fmt.Errorf("operation_uncertain: Node did not persist a terminal Meter state")
}

func (flow lifecycleFlow) ingestMeterThrough(ctx context.Context, source domain.MeterSource, terminal uint64) error {
	if terminal == 0 {
		return fmt.Errorf("operation_uncertain: terminal Meter sequence is absent")
	}
	stalled := 0
	for {
		ack, err := flow.store.UsageAcknowledgedSequence(ctx, source.HostID, source.InstallationID)
		if err != nil {
			return err
		}
		if ack >= terminal {
			return nil
		}
		batch, metadata, err := flow.node.PullMeter(ctx, source.HostID, nodeproto.MeterPullRequest{
			InstallationID: source.InstallationID, AfterSequence: ack,
			MaximumRecords: 5_000, MaximumBytes: 32 << 20,
		})
		if err != nil {
			return err
		}
		if metadata.IntegrityFailed {
			if err := flow.store.RecordMeterIntegrityFailure(ctx, source.HostID, source.InstallationID,
				*metadata.IncompleteSince, metadata.IncompleteReason); err != nil {
				return err
			}
		}
		if metadata.LocalAcknowledged > ack && (len(batch.Records) == 0 || batch.Records[0].Sequence != ack+1) {
			if err := flow.store.RecordMeterACKGap(ctx, source.HostID, source.InstallationID); err != nil {
				return err
			}
			return fmt.Errorf("operation_uncertain: Node Meter ACK is ahead of the central ledger")
		}
		ingested, err := flow.store.IngestNodeMeterBatch(ctx, source.HostID, source.InstallationID, batch)
		if err != nil {
			return err
		}
		if ingested.AcknowledgedSequence <= ack {
			stalled++
			if stalled >= 2 {
				return fmt.Errorf("operation_uncertain: Meter ledger made no progress toward terminal boundary")
			}
			// Pulls include their source facts. Only a blocked replacement may
			// require closing an earlier epoch outside this batch.
			if err := flow.reconcileLocalMeterHistory(ctx, source.HostID, source.InstallationID); err != nil {
				return err
			}
			continue
		}
		stalled = 0
		if ingested.AcknowledgedSequence > metadata.LocalAcknowledged {
			if err := flow.node.AcknowledgeMeter(ctx, source.HostID, source.InstallationID, ingested.AcknowledgedSequence); err != nil {
				return err
			}
		}
	}
}

func (flow lifecycleFlow) reconcileLocalMeterHistory(ctx context.Context, hostID domain.HostID, installationID string) error {
	local, err := flow.node.ListMeterSources(ctx, hostID, installationID)
	if err != nil {
		return err
	}
	for _, state := range local.Sources {
		if state.EndedAt == nil {
			continue
		}
		if err := flow.store.RegisterNodeMeterSources(ctx, hostID, installationID, state); err != nil {
			if errors.Is(err, store.ErrConflict) {
				continue
			}
			return err
		}
		if _, err := flow.store.FinishNodeMeterSource(ctx, hostID, installationID, state); err != nil {
			return err
		}
	}
	return nil
}

func (flow lifecycleFlow) Prepare(ctx context.Context, operation domain.Operation, _ domain.HostID) (store.OperationDispatch, error) {
	return flow.store.PrepareLifecycleDispatch(ctx, operation.ID)
}

func (flow lifecycleFlow) Complete(ctx context.Context, dispatch store.OperationDispatch) (domain.Operation, error) {
	request := nodeproto.InventoryRequest{IncludePVEConfiguration: dispatch.Method == nodeproto.MethodServerSuspend || dispatch.Method == nodeproto.MethodServerUnsuspend}
	inventory, err := readInventory(ctx, flow.store, flow.node, dispatch.HostID, request)
	if err != nil {
		operation, readErr := flow.store.GetOperation(ctx, dispatch.OperationID)
		return operation, errors.Join(err, readErr)
	}
	operation, err := flow.store.GetOperation(ctx, dispatch.OperationID)
	if err != nil {
		return domain.Operation{}, err
	}
	if operation.Type == domain.OperationTypeServerDestroy {
		return flow.store.ReconcileAndCompleteDestroy(ctx, dispatch.OperationID, inventory)
	}
	return flow.store.ReconcileAndCompleteLifecycle(ctx, dispatch.OperationID, inventory)
}

func (lifecycleFlow) Accepts(method nodeproto.Method) bool {
	switch method {
	case nodeproto.MethodServerStart, nodeproto.MethodServerSuspend, nodeproto.MethodServerUnsuspend, nodeproto.MethodServerShutdown,
		nodeproto.MethodServerPowerOff, nodeproto.MethodServerReboot,
		nodeproto.MethodServerDestroy:
		return true
	default:
		return false
	}
}

func operationHostID(operation domain.Operation) (domain.HostID, error) {
	var hostID domain.HostID
	for _, resource := range operation.Resources {
		if resource.Kind != domain.ResourceKindHost {
			continue
		}
		if hostID != 0 {
			return 0, fmt.Errorf("Operation contains multiple Host resources")
		}
		value, err := strconv.ParseInt(resource.ID, 10, 64)
		if err != nil || value <= 0 {
			return 0, fmt.Errorf("Operation Host resource is invalid")
		}
		hostID = domain.HostID(value)
	}
	if hostID == 0 {
		return 0, fmt.Errorf("Operation contains no Host resource")
	}
	return hostID, nil
}

func (dispatcher *Dispatcher) operationHostID(ctx context.Context,
	operation domain.Operation) (domain.HostID, error) {
	if operation.Type == domain.OperationTypeServerMigrate {
		dispatch, err := dispatcher.store.GetOperationDispatch(ctx, operation.ID)
		return dispatch.HostID, err
	}
	if operation.Type != domain.OperationTypeServerRebind {
		return operationHostID(operation)
	}
	plan, err := dispatcher.store.PVERebindPlan(ctx, operation.ID)
	if err != nil {
		return 0, err
	}
	for _, resource := range operation.Resources {
		if resource.Kind == domain.ResourceKindHost &&
			resource.ID == strconv.FormatInt(int64(plan.TargetHostID), 10) {
			return plan.TargetHostID, nil
		}
	}
	return 0, fmt.Errorf("PVE rebind target Host is absent from Operation resources")
}

func operationServerID(operation domain.Operation) (domain.ServerID, error) {
	var serverID domain.ServerID
	for _, resource := range operation.Resources {
		if resource.Kind != domain.ResourceKindServer {
			continue
		}
		if serverID != "" {
			return "", fmt.Errorf("Operation contains multiple Server resources")
		}
		serverID = domain.ServerID(resource.ID)
	}
	if serverID == "" {
		return "", fmt.Errorf("Operation contains no Server resource")
	}
	return serverID, nil
}

func noNodeSideEffect(code string) bool {
	switch code {
	case "capability_missing", "invalid_request", "input_digest_mismatch":
		return true
	default:
		return false
	}
}
