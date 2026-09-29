package rpc

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/node/migrationplane"
	nodestate "github.com/Ithildur/virtoka/internal/node/state"
	"github.com/Ithildur/virtoka/internal/nodeproto"
)

func liveMigrationPhaseMethod(method nodeproto.Method) bool {
	switch method {
	case nodeproto.MethodLiveMigrationSourceBegin,
		nodeproto.MethodLiveMigrationDestinationPrepare,
		nodeproto.MethodLiveMigrationSourcePerform,
		nodeproto.MethodLiveMigrationDestinationFinish,
		nodeproto.MethodLiveMigrationSourceConfirm,
		nodeproto.MethodLiveMigrationDestinationResume:
		return true
	default:
		return false
	}
}

func (server *Server) stageLiveMigrationArtifacts(ctx context.Context, frame nodeproto.Frame) (any, *nodeproto.Error) {
	defer clear(frame.Payload)
	request, err := nodeproto.DecodePayload[nodeproto.LiveMigrationArtifactStageRequest](frame.Payload, 15<<20)
	if err != nil || request.Validate() != nil || server.state.Identity().Profile != domain.NodeProfileNativeQEMU ||
		server.migrationPlane == nil || server.hostID != request.Plan.DestinationHostID ||
		frame.Header.OperationID != string(request.Plan.Operations.ArtifactStage) {
		return nil, invalidPayload()
	}
	defer clearNodeProviderArtifacts(request.Artifacts)
	if !request.Plan.ExpiresAt.After(time.Now().UTC()) {
		return nil, &nodeproto.Error{Code: "authorization_expired",
			Message: "Live migration session has expired"}
	}
	driver, ok := server.driver.(nativeLiveMigrationDriver)
	if !ok {
		return nil, liveMigrationCapabilityFailure()
	}
	if err := driver.PreflightLiveMigration(ctx, request); err != nil {
		failure := nativeMigrationReadFailure(err)
		if !failure.Retryable {
			if err := server.migrationPlane.Finish(request.Plan.SessionID, migrationplane.StateFailed, failure.Code); err != nil {
				server.logger.Error("close rejected migration tunnel", "session_id", request.Plan.SessionID, "error", err)
			}
		}
		return nil, failure
	}
	if err := server.state.SaveProviderArtifacts(request.Plan.Operations.ArtifactStage,
		request.Artifacts); err != nil {
		if errors.Is(err, nodestate.ErrConflict) {
			return nil, &nodeproto.Error{Code: "operation_conflict",
				Message: "Live migration Provider artifact identity conflicts"}
		}
		return nil, internalFailure()
	}
	result := nodeproto.LiveMigrationArtifactStageResult{SessionID: request.Plan.SessionID,
		PhaseOperationID: request.Plan.Operations.ArtifactStage,
		ArtifactDigest:   request.Artifacts.Digest}
	if result.Validate(request.Plan) != nil {
		return nil, internalFailure()
	}
	return result, nil
}

func (server *Server) beginLiveMigrationSource(ctx context.Context,
	frame nodeproto.Frame) (any, *nodeproto.Error) {
	defer clear(frame.Payload)
	request, err := nodeproto.DecodePayload[nodeproto.LiveMigrationSourceBeginRequest](frame.Payload, 12<<20)
	if err != nil || request.Validate() != nil || !server.liveMigrationPhaseTarget(frame,
		request.Plan, nodeproto.MethodLiveMigrationSourceBegin, request.Plan.SourceHostID) {
		return nil, invalidPayload()
	}
	digest, err := nodeproto.LiveMigrationSourceBeginInputDigest(request)
	if err != nil {
		return nil, invalidPayload()
	}
	driver, ok := server.driver.(nativeLiveMigrationDriver)
	if !ok {
		return nil, liveMigrationCapabilityFailure()
	}
	return runLiveMigrationPhase(server, request.Plan, frame.Header.Method, digest, nil,
		func() (nodeproto.LiveMigrationSourceBeginResult, error) {
			return driver.BeginLiveMigrationSource(ctx, request, server.migrationPlane.SendCloudInit)
		}, func(result nodeproto.LiveMigrationSourceBeginResult) error {
			return result.Validate(request.Plan)
		}, clearLiveMigrationSourceBeginResult, nil)
}

func (server *Server) prepareLiveMigrationDestination(ctx context.Context,
	frame nodeproto.Frame) (any, *nodeproto.Error) {
	defer clear(frame.Payload)
	request, err := nodeproto.DecodePayload[nodeproto.LiveMigrationDestinationPrepareRequest](frame.Payload, 12<<20)
	if err != nil || request.Validate() != nil || !server.liveMigrationPhaseTarget(frame,
		request.Plan, nodeproto.MethodLiveMigrationDestinationPrepare, request.Plan.DestinationHostID) {
		return nil, invalidPayload()
	}
	defer clearLiveMigrationSourceBeginResult(&request.Source)
	digest, err := nodeproto.LiveMigrationDestinationPrepareInputDigest(request)
	if err != nil {
		return nil, invalidPayload()
	}
	driver, ok := server.driver.(nativeLiveMigrationDriver)
	if !ok {
		return nil, liveMigrationCapabilityFailure()
	}
	var artifacts nodeproto.NativeProviderArtifactSet
	var diskTarget string
	prepare := func() error {
		var err error
		artifacts, err = server.state.ProviderArtifacts(request.Plan.Operations.ArtifactStage)
		if err != nil || artifacts.Digest != request.Plan.ProviderArtifactSetDigest {
			return nodestate.ErrConflict
		}
		diskTarget, err = server.migrationPlane.ReserveDestinationDiskTarget(request.Plan.SessionID)
		return err
	}
	defer func() { clearNodeProviderArtifacts(artifacts) }()
	return runLiveMigrationPhase(server, request.Plan, frame.Header.Method, digest, prepare,
		func() (nodeproto.LiveMigrationDestinationPrepareResult, error) {
			var seed []byte
			if volume, ok := request.Plan.CloudInit(); ok {
				seed, err = server.migrationPlane.TakeCloudInit(request.Plan.SessionID, volume.VolumeID)
				if err != nil {
					return nodeproto.LiveMigrationDestinationPrepareResult{}, err
				}
				defer clear(seed)
			}
			return driver.PrepareLiveMigrationDestination(ctx, request, artifacts, diskTarget, seed)
		}, func(result nodeproto.LiveMigrationDestinationPrepareResult) error {
			return result.Validate(request.Plan, request.Source)
		}, clearLiveMigrationDestinationPrepareResult,
		func(result nodeproto.LiveMigrationDestinationPrepareResult) error {
			return server.migrationPlane.SetDestinationTargets(request.Plan.SessionID,
				result.MemoryTarget, result.DiskTarget)
		})
}

func (server *Server) performLiveMigrationSource(ctx context.Context,
	frame nodeproto.Frame) (any, *nodeproto.Error) {
	defer clear(frame.Payload)
	request, err := nodeproto.DecodePayload[nodeproto.LiveMigrationSourcePerformRequest](frame.Payload, 12<<20)
	if err != nil || request.Validate() != nil || !server.liveMigrationPhaseTarget(frame,
		request.Plan, nodeproto.MethodLiveMigrationSourcePerform, request.Plan.SourceHostID) {
		return nil, invalidPayload()
	}
	defer clearLiveMigrationPerformRequest(&request)
	digest, err := nodeproto.LiveMigrationSourcePerformInputDigest(request)
	if err != nil {
		return nil, invalidPayload()
	}
	driver, ok := server.driver.(nativeLiveMigrationDriver)
	if !ok {
		return nil, liveMigrationCapabilityFailure()
	}
	memorySource, diskSource := "", ""
	prepare := func() error {
		memorySource, diskSource, err = server.migrationPlane.SourceTargets(request.Plan.SessionID)
		return err
	}
	return runLiveMigrationPhase(server, request.Plan, frame.Header.Method, digest, prepare,
		func() (nodeproto.LiveMigrationSourcePerformResult, error) {
			return driver.PerformLiveMigrationSource(ctx, request, memorySource, diskSource)
		}, func(result nodeproto.LiveMigrationSourcePerformResult) error {
			return result.Validate(request.Plan, request.Destination)
		}, clearLiveMigrationSourcePerformResult,
		func(nodeproto.LiveMigrationSourcePerformResult) error {
			return server.migrationPlane.Finish(request.Plan.SessionID,
				migrationplane.StateSucceeded, "")
		})
}

func (server *Server) finishLiveMigrationDestination(ctx context.Context,
	frame nodeproto.Frame) (any, *nodeproto.Error) {
	defer clear(frame.Payload)
	request, err := nodeproto.DecodePayload[nodeproto.LiveMigrationDestinationFinishRequest](frame.Payload, 12<<20)
	if err != nil || request.Validate() != nil || !server.liveMigrationPhaseTarget(frame,
		request.Plan, nodeproto.MethodLiveMigrationDestinationFinish, request.Plan.DestinationHostID) {
		return nil, invalidPayload()
	}
	defer clearLiveMigrationFinishRequest(&request)
	digest, err := nodeproto.LiveMigrationDestinationFinishInputDigest(request)
	if err != nil {
		return nil, invalidPayload()
	}
	driver, ok := server.driver.(nativeLiveMigrationDriver)
	if !ok {
		return nil, liveMigrationCapabilityFailure()
	}
	var artifacts nodeproto.NativeProviderArtifactSet
	prepare := func() error {
		var err error
		artifacts, err = server.state.ProviderArtifacts(request.Plan.Operations.ArtifactStage)
		if err != nil || artifacts.Digest != request.Plan.ProviderArtifactSetDigest {
			return nodestate.ErrConflict
		}
		return nil
	}
	defer func() { clearNodeProviderArtifacts(artifacts) }()
	return runLiveMigrationPhase(server, request.Plan, frame.Header.Method, digest, prepare,
		func() (nodeproto.LiveMigrationDestinationFinishResult, error) {
			return driver.FinishLiveMigrationDestination(ctx, request, artifacts)
		}, func(result nodeproto.LiveMigrationDestinationFinishResult) error {
			return result.Validate(request.Plan, request.Perform)
		}, clearLiveMigrationDestinationFinishResult,
		func(nodeproto.LiveMigrationDestinationFinishResult) error {
			return server.migrationPlane.Finish(request.Plan.SessionID,
				migrationplane.StateSucceeded, "")
		})
}

func (server *Server) confirmLiveMigrationSource(ctx context.Context,
	frame nodeproto.Frame) (any, *nodeproto.Error) {
	defer clear(frame.Payload)
	request, err := nodeproto.DecodePayload[nodeproto.LiveMigrationSourceConfirmRequest](frame.Payload, 12<<20)
	if err != nil || request.Validate() != nil || !server.liveMigrationPhaseTarget(frame,
		request.Plan, nodeproto.MethodLiveMigrationSourceConfirm, request.Plan.SourceHostID) {
		return nil, invalidPayload()
	}
	defer clearLiveMigrationConfirmRequest(&request)
	digest, err := nodeproto.LiveMigrationSourceConfirmInputDigest(request)
	if err != nil {
		return nil, invalidPayload()
	}
	driver, ok := server.driver.(nativeLiveMigrationDriver)
	if !ok {
		return nil, liveMigrationCapabilityFailure()
	}
	return runLiveMigrationPhase(server, request.Plan, frame.Header.Method, digest, nil,
		func() (nodeproto.LiveMigrationSourceConfirmResult, error) {
			return driver.ConfirmLiveMigrationSource(ctx, request)
		}, func(result nodeproto.LiveMigrationSourceConfirmResult) error {
			return result.Validate(request.Plan, request.Finish)
		}, nil, nil)
}

func (server *Server) resumeLiveMigrationDestination(ctx context.Context,
	frame nodeproto.Frame) (any, *nodeproto.Error) {
	defer clear(frame.Payload)
	request, err := nodeproto.DecodePayload[nodeproto.LiveMigrationDestinationResumeRequest](frame.Payload, 12<<20)
	if err != nil || request.Validate() != nil || !server.liveMigrationPhaseTarget(frame,
		request.Plan, nodeproto.MethodLiveMigrationDestinationResume, request.Plan.DestinationHostID) {
		return nil, invalidPayload()
	}
	defer clearLiveMigrationResumeRequest(&request)
	digest, err := nodeproto.LiveMigrationDestinationResumeInputDigest(request)
	if err != nil {
		return nil, invalidPayload()
	}
	driver, ok := server.driver.(nativeLiveMigrationDriver)
	if !ok {
		return nil, liveMigrationCapabilityFailure()
	}
	return runLiveMigrationPhase(server, request.Plan, frame.Header.Method, digest, nil,
		func() (nodeproto.LiveMigrationDestinationResumeResult, error) {
			return driver.ResumeLiveMigrationDestination(ctx, request)
		}, func(result nodeproto.LiveMigrationDestinationResumeResult) error {
			return result.Validate(request.Plan, request.Finish)
		}, nil, nil)
}

func (server *Server) liveMigrationPhaseTarget(frame nodeproto.Frame,
	plan nodeproto.LiveMigrationPlan, method nodeproto.Method, hostID domain.HostID) bool {
	operationID, ok := plan.Operations.Operation(method)
	return ok && frame.Header.Method == method && frame.Header.OperationID == string(operationID) &&
		server.state.Identity().Profile == domain.NodeProfileNativeQEMU &&
		server.migrationPlane != nil && server.hostID == hostID
}

func runLiveMigrationPhase[T any](server *Server, plan nodeproto.LiveMigrationPlan,
	method nodeproto.Method, inputDigest string, prepare func() error,
	run func() (T, error), validate func(T) error, clearResult func(*T),
	commit func(T) error) (any, *nodeproto.Error) {
	operationID, ok := plan.Operations.Operation(method)
	if !ok {
		return nil, invalidPayload()
	}
	finishCall, failure := server.beginLiveMigrationCall(plan.SessionID)
	if failure != nil {
		return nil, failure
	}
	defer finishCall()
	generation := plan.SourceGeneration
	switch method {
	case nodeproto.MethodLiveMigrationDestinationPrepare, nodeproto.MethodLiveMigrationDestinationFinish,
		nodeproto.MethodLiveMigrationDestinationResume:
		generation = plan.DestinationGeneration
	}
	marker := domain.OwnershipMarker{ServerID: plan.Target.ServerID,
		IncarnationID: plan.Target.IncarnationID, Generation: generation}
	phase, reused, err := server.state.BeginLiveMigrationPhase(plan.SessionID,
		operationID, method, inputDigest, marker)
	if err != nil {
		return nil, liveMigrationPhaseStateFailure(err)
	}
	if reused {
		switch phase.State {
		case nodestate.LiveMigrationPhaseSucceeded:
			return json.RawMessage(bytes.Clone(phase.Result)), nil
		case nodestate.LiveMigrationPhaseRunning:
			if _, persistErr := server.state.MarkLiveMigrationPhaseUncertain(operationID,
				"daemon_or_response_interrupted"); persistErr != nil {
				server.logger.Error("mark Live migration phase uncertain",
					"operation_id", operationID, "error", persistErr)
			}
			server.markLiveMigrationUncertain(plan.SessionID)
			return nil, liveMigrationUncertainFailure()
		case nodestate.LiveMigrationPhaseUncertain:
			return nil, liveMigrationUncertainFailure()
		case nodestate.LiveMigrationPhaseIntent:
		default:
			return nil, internalFailure()
		}
	}
	if !plan.ExpiresAt.After(time.Now().UTC()) {
		return nil, &nodeproto.Error{Code: "authorization_expired",
			Message: "Live migration session has expired"}
	}
	if prepare != nil {
		if err := prepare(); err != nil {
			return nil, liveMigrationPhasePrepareFailure(err)
		}
	}
	if _, err := server.state.DispatchLiveMigrationPhase(operationID); err != nil {
		return nil, liveMigrationPhaseStateFailure(err)
	}
	result, err := run()
	if clearResult != nil {
		defer clearResult(&result)
	}
	if err != nil || validate(result) != nil {
		if _, persistErr := server.state.MarkLiveMigrationPhaseUncertain(operationID,
			"provider_phase_uncertain"); persistErr != nil {
			server.logger.Error("mark Live migration phase uncertain",
				"operation_id", operationID, "error", persistErr)
		}
		server.markLiveMigrationUncertain(plan.SessionID)
		return nil, liveMigrationUncertainFailure()
	}
	if commit != nil {
		if err := commit(result); err != nil {
			if _, persistErr := server.state.MarkLiveMigrationPhaseUncertain(operationID,
				"data_plane_commit_uncertain"); persistErr != nil {
				server.logger.Error("mark Live migration phase uncertain",
					"operation_id", operationID, "error", persistErr)
			}
			server.markLiveMigrationUncertain(plan.SessionID)
			return nil, liveMigrationUncertainFailure()
		}
	}
	raw, err := json.Marshal(result)
	if err != nil {
		if _, persistErr := server.state.MarkLiveMigrationPhaseUncertain(operationID,
			"result_encode_uncertain"); persistErr != nil {
			server.logger.Error("mark Live migration phase uncertain",
				"operation_id", operationID, "error", persistErr)
		}
		server.markLiveMigrationUncertain(plan.SessionID)
		return nil, internalFailure()
	}
	if _, err := server.state.SucceedLiveMigrationPhase(operationID, raw); err != nil {
		clear(raw)
		server.markLiveMigrationUncertain(plan.SessionID)
		return nil, internalFailure()
	}
	response := json.RawMessage(bytes.Clone(raw))
	clear(raw)
	return response, nil
}

type liveMigrationCall domain.LiveMigrationSessionID

// One session may execute a phase or explicit endpoint resolution at a time.
// The guard spans preparation and durable completion, not just the libvirt RPC.
func (server *Server) beginLiveMigrationCall(id domain.LiveMigrationSessionID) (func(), *nodeproto.Error) {
	key := liveMigrationCall(id)
	if _, busy := server.operationCalls.LoadOrStore(key, struct{}{}); busy {
		return nil, &nodeproto.Error{Code: "operation_conflict",
			Message: "Live migration endpoint execution is active", Retryable: true}
	}
	return func() { server.operationCalls.Delete(key) }, nil
}

func (server *Server) markLiveMigrationUncertain(id domain.LiveMigrationSessionID) {
	if driver, ok := server.driver.(interface {
		CloseLiveMigration(domain.LiveMigrationSessionID)
	}); ok {
		driver.CloseLiveMigration(id)
	}
	if server.migrationPlane != nil {
		if err := server.migrationPlane.Finish(id, migrationplane.StateUncertain,
			"provider_phase_uncertain"); err != nil {
			server.logger.Error("mark Live migration tunnel uncertain",
				"session_id", id, "error", err)
		}
	}
}

func liveMigrationPhaseStateFailure(err error) *nodeproto.Error {
	if errors.Is(err, nodestate.ErrConflict) {
		return &nodeproto.Error{Code: "operation_conflict",
			Message: "Live migration phase identity conflicts"}
	}
	return internalFailure()
}

func liveMigrationPhasePrepareFailure(err error) *nodeproto.Error {
	switch {
	case errors.Is(err, nodestate.ErrConflict), errors.Is(err, migrationplane.ErrConflict):
		return &nodeproto.Error{Code: "operation_conflict",
			Message: "Live migration endpoint state conflicts"}
	case errors.Is(err, migrationplane.ErrCapabilityMissing):
		return liveMigrationCapabilityFailure()
	default:
		return &nodeproto.Error{Code: "provider_unavailable",
			Message: "Live migration endpoint preparation failed", Retryable: true}
	}
}

func liveMigrationCapabilityFailure() *nodeproto.Error {
	return &nodeproto.Error{Code: "capability_missing",
		Message: "Native live migration is unavailable"}
}

func liveMigrationUncertainFailure() *nodeproto.Error {
	return &nodeproto.Error{Code: "live_migration_uncertain",
		Message: "Live migration phase outcome requires endpoint reconciliation"}
}

func clearLiveMigrationSourceBeginResult(result *nodeproto.LiveMigrationSourceBeginResult) {
	if result == nil {
		return
	}
	clear(result.Cookie)
	clear(result.MigrationDefinition)
}

func clearLiveMigrationDestinationPrepareResult(result *nodeproto.LiveMigrationDestinationPrepareResult) {
	if result != nil {
		clear(result.Cookie)
	}
}

func clearLiveMigrationSourcePerformResult(result *nodeproto.LiveMigrationSourcePerformResult) {
	if result != nil {
		clear(result.Cookie)
	}
}

func clearLiveMigrationDestinationFinishResult(result *nodeproto.LiveMigrationDestinationFinishResult) {
	if result != nil {
		clear(result.Cookie)
	}
}

func clearLiveMigrationPerformRequest(request *nodeproto.LiveMigrationSourcePerformRequest) {
	if request == nil {
		return
	}
	clearLiveMigrationSourceBeginResult(&request.Source)
	clearLiveMigrationDestinationPrepareResult(&request.Destination)
}

func clearLiveMigrationFinishRequest(request *nodeproto.LiveMigrationDestinationFinishRequest) {
	if request == nil {
		return
	}
	clearLiveMigrationSourceBeginResult(&request.Source)
	clearLiveMigrationDestinationPrepareResult(&request.Destination)
	clearLiveMigrationSourcePerformResult(&request.Perform)
}

func clearLiveMigrationConfirmRequest(request *nodeproto.LiveMigrationSourceConfirmRequest) {
	if request == nil {
		return
	}
	clearLiveMigrationSourceBeginResult(&request.Source)
	clearLiveMigrationDestinationPrepareResult(&request.Destination)
	clearLiveMigrationSourcePerformResult(&request.Perform)
	clearLiveMigrationDestinationFinishResult(&request.Finish)
}

func clearLiveMigrationResumeRequest(request *nodeproto.LiveMigrationDestinationResumeRequest) {
	if request == nil {
		return
	}
	clearLiveMigrationSourceBeginResult(&request.Source)
	clearLiveMigrationDestinationPrepareResult(&request.Destination)
	clearLiveMigrationSourcePerformResult(&request.Perform)
	clearLiveMigrationDestinationFinishResult(&request.Finish)
}
