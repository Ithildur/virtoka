package rpc

import (
	"context"
	"encoding/json/v2"
	"fmt"

	"github.com/Ithildur/virtoka/internal/domain"
	nodestate "github.com/Ithildur/virtoka/internal/node/state"
	"github.com/Ithildur/virtoka/internal/nodeproto"
)

const (
	maximumConcurrentCalls = 32
	maximumConcurrentData  = 8
)

type workClass uint8

const (
	controlWork workClass = iota
	dataWork
	waitWork
)

func operationWorkClass(method nodeproto.Method) workClass {
	if method == nodeproto.MethodServerShutdown {
		return waitWork
	}
	if dataOperation(method) || method == nodeproto.MethodServerNormalize || migrationJournalMethod(method) {
		return dataWork
	}
	return controlWork
}

type operationWork struct {
	advance func(context.Context, nodestate.Operation)
	release func()
}

type dataClaim struct {
	backup   bool
	endpoint domain.ObjectEndpointRevisionID
}

func operationDataClaim(operation nodestate.Operation) (dataClaim, uint8, uint8, error) {
	var request struct {
		Repository nodeproto.BackupRepositoryTarget `json:"repository"`
		Execution  domain.BackupExecutionPolicy     `json:"execution"`
	}
	if err := json.Unmarshal(operation.Intent, &request); err != nil {
		return dataClaim{}, 0, 0, err
	}
	claim := dataClaim{backup: operation.Method == nodeproto.MethodBackupCreate}
	var endpointLimit uint8
	if request.Repository.Object != nil {
		claim.endpoint = request.Repository.Object.EndpointRevisionID
		endpointLimit = request.Repository.Object.Spec.Policy.MaxConcurrent
	}
	return claim, request.Execution.MaxConcurrentPerHost, endpointLimit, nil
}

// beginOperationCall gives one synchronous Provider call or reconciliation
// exclusive ownership of the current journal state until it returns.
func (server *Server) beginOperationCall(id domain.OperationID) (nodestate.Operation, func(), bool) {
	_, busy := server.operationCalls.LoadOrStore(id, struct{}{})
	operation, exists := server.state.Operation(id)
	if busy {
		return operation, nil, false
	}
	done := func() { server.operationCalls.Delete(id) }
	if !exists || operation.State.Terminal() {
		done()
		return operation, nil, false
	}
	return operation, done, true
}

func dataOperation(method nodeproto.Method) bool {
	switch method {
	case nodeproto.MethodServerDestroy, nodeproto.MethodImageImport, nodeproto.MethodImageDelete, nodeproto.MethodBackupCreate,
		nodeproto.MethodBackupDelete, nodeproto.MethodBackupRestore, nodeproto.MethodBackupVerify,
		nodeproto.MethodServerProvision, nodeproto.MethodServerReinstall, nodeproto.MethodServerVolumeGrow, nodeproto.MethodServerMigrate:
		return true
	}
	return false
}

func queuedProviderOperation(method nodeproto.Method) bool {
	switch method {
	case nodeproto.MethodServerProvision, nodeproto.MethodServerReinstall, nodeproto.MethodServerConfigure, nodeproto.MethodServerMigrate,
		nodeproto.MethodServerVolumeGrow, nodeproto.MethodServerVolumeChange, nodeproto.MethodServerNICChange,
		nodeproto.MethodServerMediaMount, nodeproto.MethodServerMediaEject:
		return true
	}
	return false
}

// queueProviderWork gives admitted writes the same daemon lifetime and replay
// boundary. Each operation keeps its typed Provider result handling.
func (server *Server) queueProviderWork(operation nodestate.Operation, execute func(context.Context, nodestate.Operation) (any, *nodeproto.Error)) (any, *nodeproto.Error) {
	server.startOperationWork(operation, func(ctx context.Context, current nodestate.Operation) {
		if current.State != domain.OperationStateQueued {
			server.pollOperation(ctx, current)
			return
		}
		current, done, claimed := server.beginOperationCall(current.ID)
		if !claimed {
			return
		}
		defer done()
		if dataOperation(current.Method) && !server.reserveDataWork(current) {
			return
		}
		if _, failure := execute(ctx, current); failure != nil {
			server.recordReconcileError(current, "provider_result_unavailable", fmt.Errorf("%s: %s", failure.Code, failure.Message))
		}
	}, nil)
	if current, exists := server.state.Operation(operation.ID); exists {
		operation = current
	}
	return server.operationStatus(operation), nil
}

// These entry points journal dispatch before writes and resume a queued replay.
func replayableQueuedOperation(method nodeproto.Method) bool {
	switch method {
	case nodeproto.MethodImageImport, nodeproto.MethodImageDelete, nodeproto.MethodBackupCreate,
		nodeproto.MethodBackupDelete, nodeproto.MethodBackupRestore, nodeproto.MethodBackupVerify:
		return true
	}
	return lifecycleMethod(method)
}

// startOperationWork transfers execution and transient inputs to the daemon.
// The journal owns acceptance; the work registry prevents concurrent execution
// of an accepted intent by RPC replay and reconciliation.
func (server *Server) startOperationWork(operation nodestate.Operation, work func(context.Context, nodestate.Operation), release func()) bool {
	server.workMu.Lock()
	if server.work == nil {
		server.work = make(map[domain.OperationID]operationWork)
	}
	if _, exists := server.work[operation.ID]; exists || server.workClosed || operation.State.Terminal() {
		resume := exists && !server.workClosed && !operation.State.Terminal()
		server.workMu.Unlock()
		if release != nil {
			release()
		}
		if resume {
			return server.advanceOperationWork(operation)
		}
		return false
	}
	server.work[operation.ID] = operationWork{advance: work, release: release}
	server.workMu.Unlock()
	return server.advanceOperationWork(operation)
}

// advanceOperationWork retains accepted work and its transient credentials
// between turns. Capacity limits delay execution; they never discard inputs.
func (server *Server) advanceOperationWork(operation nodestate.Operation) bool {
	runtime, done, started := server.beginWork(operation.ID, operationWorkClass(operation.Method))
	if !started {
		return false
	}
	server.workMu.Lock()
	work, exists := server.work[operation.ID]
	server.workMu.Unlock()
	if !exists {
		done()
		return false
	}
	go func() {
		defer done()
		defer func() {
			if current, exists := server.state.Operation(operation.ID); !exists || current.State.Terminal() {
				server.forgetOperationWork(operation.ID)
			}
		}()
		// Data size and configured bandwidth determine duration. The daemon
		// owns cancellation; protocol clients retain their I/O timeouts.
		ctx, cancel := context.WithCancel(runtime)
		defer cancel()
		current, exists := server.state.Operation(operation.ID)
		if !exists || current.State.Terminal() || ctx.Err() != nil {
			return
		}
		work.advance(ctx, current)
	}()
	return true
}

func (server *Server) forgetOperationWork(id domain.OperationID) {
	server.workMu.Lock()
	work := server.work[id]
	delete(server.work, id)
	server.workMu.Unlock()
	if work.release != nil {
		work.release()
	}
	server.forgetInitialCredential(id)
	if err := server.state.DiscardExecutionInput(id); err != nil && server.logger != nil {
		server.logger.Error("discard completed execution input", "operation_id", id, "error", err)
	}
}

// restoreOperationWork reconnects accepted work to the same execution entry
// points after a daemon restart. No controller lease is needed for this replay.
func (server *Server) restoreOperationWork(ctx context.Context, operation nodestate.Operation) bool {
	if !dataOperation(operation.Method) && !queuedProviderOperation(operation.Method) && !(operation.State == domain.OperationStateQueued && lifecycleMethod(operation.Method)) {
		return false
	}
	payload, stored, err := server.state.ExecutionInput(operation)
	if err != nil {
		server.recordReconcileError(operation, "execution_input_unavailable", err)
		return true
	}
	if !stored {
		if queuedProviderOperation(operation.Method) {
			return false
		}
		var input struct {
			Repository nodeproto.BackupRepositoryTarget `json:"repository"`
		}
		if json.Unmarshal(operation.Intent, &input) == nil && input.Repository.NeedsSecrets() {
			return true
		}
		if operation.State != domain.OperationStateQueued {
			return false
		}
		if operation.Method == nodeproto.MethodImageImport {
			return true
		}
		payload = append([]byte(nil), operation.Intent...)
	}
	defer clear(payload)
	frame := nodeproto.Frame{Header: nodeproto.Header{Protocol: nodeproto.ProtocolBusinessV1, Method: operation.Method, OperationID: string(operation.ID)}, Payload: payload}
	var failure *nodeproto.Error
	switch operation.Method {
	case nodeproto.MethodServerProvision:
		_, failure = server.provision(ctx, frame)
	case nodeproto.MethodServerReinstall:
		_, failure = server.reinstall(ctx, frame)
	case nodeproto.MethodServerConfigure:
		_, failure = server.configure(ctx, frame)
	case nodeproto.MethodServerMigrate:
		_, failure = server.migratePVE(ctx, frame)
	case nodeproto.MethodServerVolumeGrow:
		_, failure = server.growVolume(ctx, frame)
	case nodeproto.MethodServerVolumeChange:
		_, failure = server.changeVolume(ctx, frame)
	case nodeproto.MethodServerNICChange:
		_, failure = server.changeNIC(ctx, frame)
	case nodeproto.MethodServerMediaMount:
		_, failure = server.mountMedia(ctx, frame)
	case nodeproto.MethodServerMediaEject:
		_, failure = server.ejectMedia(ctx, frame)
	case nodeproto.MethodBackupCreate:
		_, failure = server.createBackup(ctx, frame)
	case nodeproto.MethodBackupRestore:
		_, failure = server.restoreBackup(ctx, frame)
	case nodeproto.MethodBackupDelete:
		_, failure = server.deleteBackup(ctx, frame)
	case nodeproto.MethodBackupVerify:
		_, failure = server.verifyBackup(ctx, frame)
	case nodeproto.MethodImageImport:
		_, failure = server.importImage(ctx, frame)
	case nodeproto.MethodImageDelete:
		_, failure = server.deleteImage(ctx, frame)
	default:
		if !lifecycleMethod(operation.Method) {
			return false
		}
		_, failure = server.lifecycle(ctx, frame)
	}
	if failure != nil && server.logger != nil {
		server.logger.Warn("resume accepted local task", "operation_id", operation.ID, "code", failure.Code)
	}
	return true
}

func (server *Server) releaseOperationWork() {
	server.workMu.Lock()
	work := server.work
	server.work = nil
	server.workMu.Unlock()
	for _, item := range work {
		if item.release != nil {
			item.release()
		}
	}
}

func (server *Server) releaseCompletedWork() {
	server.workMu.Lock()
	completed := make(map[domain.OperationID]operationWork)
	for id, work := range server.work {
		if _, running := server.operations[id]; running {
			continue
		}
		if !server.state.OperationActive(id) {
			completed[id] = work
			delete(server.work, id)
		}
	}
	server.workMu.Unlock()
	for id, work := range completed {
		if work.release != nil {
			work.release()
		}
		server.forgetInitialCredential(id)
		if err := server.state.DiscardExecutionInput(id); err != nil && server.logger != nil {
			server.logger.Error("discard completed execution input", "operation_id", id, "error", err)
		}
	}
}

func (server *Server) beginDataDispatch(operation nodestate.Operation) (nodestate.Operation, bool) {
	if operation.State != domain.OperationStateQueued || operation.Phase != "intent_durable" {
		return operation, false
	}
	if !server.reserveDataWork(operation) {
		return operation, false
	}
	current, err := server.state.BeginProviderDispatch(operation.ID, "intent_durable", "provider_dispatching", "provider_acceptance_unknown")
	return current, err == nil
}

func (server *Server) reserveDataWork(operation nodestate.Operation) bool {
	server.workMu.Lock()
	defer server.workMu.Unlock()
	if server.dataActive == nil {
		active := make(map[domain.OperationID]dataClaim)
		for _, other := range server.state.ActiveOperations() {
			if !dataOperation(other.Method) || other.State == domain.OperationStateQueued {
				continue
			}
			claim, _, _, err := operationDataClaim(other)
			if err != nil {
				return false
			}
			active[other.ID] = claim
		}
		server.dataActive = active
	}
	if _, owned := server.dataActive[operation.ID]; owned {
		return true
	}
	requested, backupLimit, endpointLimit, err := operationDataClaim(operation)
	if err != nil {
		return false
	}
	backups, transfers := 0, 0
	for id, claim := range server.dataActive {
		if !server.state.OperationActive(id) {
			delete(server.dataActive, id)
			continue
		}
		if claim.backup {
			backups++
		}
		if requested.endpoint != "" && claim.endpoint == requested.endpoint {
			transfers++
		}
	}
	if len(server.dataActive) >= maximumConcurrentData || backupLimit > 0 && backups >= int(backupLimit) ||
		endpointLimit > 0 && transfers >= int(endpointLimit) {
		return false
	}
	server.dataActive[operation.ID] = requested
	return true
}

func (server *Server) beginOperationWork(operationID domain.OperationID) (
	context.Context, func(), bool) {
	operation, _ := server.state.Operation(operationID)
	return server.beginWork(operationID, operationWorkClass(operation.Method))
}

func (server *Server) beginWork(operationID domain.OperationID, class workClass) (
	context.Context, func(), bool) {
	server.runtimeMu.RLock()
	runtime := server.runtime
	server.runtimeMu.RUnlock()
	if runtime == nil {
		return nil, nil, false
	}
	server.workMu.Lock()
	defer server.workMu.Unlock()
	if server.workClosed || class == controlWork && server.workSlots[class] >= maximumConcurrentCalls || class == dataWork && server.workSlots[class] >= maximumConcurrentData {
		return nil, nil, false
	}
	if _, exists := server.operations[operationID]; exists {
		return nil, nil, false
	}
	if server.operations == nil {
		server.operations = make(map[domain.OperationID]bool)
	}
	operation, _ := server.state.Operation(operationID)
	server.operations[operationID] = operation.State == domain.OperationStateQueued
	server.workSlots[class]++
	server.workWG.Add(1)
	done := func() {
		server.workMu.Lock()
		delete(server.operations, operationID)
		server.workSlots[class]--
		server.workMu.Unlock()
		server.workWG.Done()
	}
	return runtime, done, true
}

func (server *Server) operationRunning(operationID domain.OperationID) bool {
	server.workMu.Lock()
	defer server.workMu.Unlock()
	_, exists := server.operations[operationID]
	return exists
}

func (server *Server) operationDispatching(operationID domain.OperationID) bool {
	server.workMu.Lock()
	defer server.workMu.Unlock()
	return server.operations[operationID]
}

// operationStatus reports a live Provider dispatch as running. The journal keeps
// the conservative dispatch boundary so a crash still requires read-back.
func (server *Server) operationStatus(operation nodestate.Operation) nodeproto.OperationStatus {
	return server.liveOperationStatus(operationStatus(operation))
}

func (server *Server) liveOperationStatus(status nodeproto.OperationStatus) nodeproto.OperationStatus {
	if status.State == domain.OperationStateUncertain && server.operationDispatching(status.OperationID) {
		status.State = domain.OperationStateRunning
		status.ErrorCode = ""
	}
	return status
}
