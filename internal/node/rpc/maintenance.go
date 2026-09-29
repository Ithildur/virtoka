package rpc

import (
	"context"
	"time"

	"github.com/Ithildur/virtoka/internal/nodeproto"
)

func (server *Server) applyHostKSM(ctx context.Context, payload []byte) (any, *nodeproto.Error) {
	request, err := nodeproto.DecodePayload[nodeproto.HostKSMApplyRequest](payload, 64<<10)
	identity := server.state.Identity()
	if err != nil || request.Validate() != nil || request.InstallationID != identity.InstallationID {
		return nil, invalidPayload()
	}
	if server.config.KSMPolicy == nil {
		return nil, &nodeproto.Error{Code: "capability_missing", Message: "Host KSM policy is unavailable"}
	}
	server.policyMu.Lock()
	defer server.policyMu.Unlock()
	status, err := server.config.KSMPolicy(ctx, new(request.Enabled))
	if err != nil {
		return nil, &nodeproto.Error{Code: "ksm_policy_unavailable", Message: "Host KSM policy could not be applied", Retryable: true}
	}
	response := nodeproto.HostKSMApplyResponse{InstallationID: identity.InstallationID, Status: status}
	if response.Validate() != nil || status.Enabled != request.Enabled || (!request.Enabled && status.Running) {
		return nil, internalFailure()
	}
	return response, nil
}

func (server *Server) initializeHost(ctx context.Context, payload []byte) (any, *nodeproto.Error) {
	if _, err := nodeproto.DecodePayload[nodeproto.EmptyRequest](payload, 64<<10); err != nil {
		return nil, invalidPayload()
	}
	server.initializeMu.Lock()
	defer server.initializeMu.Unlock()
	if err := server.config.HostInitialize(ctx); err != nil {
		server.logger.Error("Node Host initialization failed", "error", err)
		return nil, &nodeproto.Error{
			Code: "host_initialization_failed", Message: "Node Host initialization failed", Retryable: true,
			Details: diagnosticDetails(err),
		}
	}
	return nodeproto.HostInitializeResponse{Ready: true}, nil
}

func (server *Server) releaseActivate(ctx context.Context, payload []byte) (any, *nodeproto.Error) {
	request, err := nodeproto.DecodePayload[nodeproto.ReleaseActivateRequest](payload, 64<<10)
	if err != nil || request.Validate() != nil || server.releases == nil {
		return nil, invalidPayload()
	}
	var response nodeproto.ReleaseActionResponse
	switch request.Action {
	case nodeproto.ReleaseActivateCandidate:
		if err := server.releases.ProbeCandidate(ctx, request); err != nil {
			return nil, &nodeproto.Error{Code: "release_candidate_unhealthy", Message: "candidate release health check failed"}
		}
		response, err = server.releases.ActivateCandidate(request)
	case nodeproto.ReleaseCommitCandidate:
		response, err = server.releases.Commit(request)
	default:
		return nil, invalidPayload()
	}
	if err != nil {
		return nil, &nodeproto.Error{Code: "release_conflict", Message: "release activation conflicts with durable Node state"}
	}
	if response.Restarting {
		server.scheduleRestart()
	}
	return response, nil
}

func (server *Server) releaseRollback(payload []byte) (any, *nodeproto.Error) {
	request, err := nodeproto.DecodePayload[nodeproto.ReleaseRollbackRequest](payload, 64<<10)
	if err != nil || request.Validate() != nil || server.releases == nil {
		return nil, invalidPayload()
	}
	response, err := server.releases.Rollback(request)
	if err != nil {
		return nil, &nodeproto.Error{Code: "release_conflict", Message: "release rollback is not legal for this transaction"}
	}
	if response.Restarting {
		server.scheduleRestart()
	}
	return response, nil
}

func (server *Server) scheduleRestart() {
	if server.config.Restart == nil {
		return
	}
	time.AfterFunc(250*time.Millisecond, func() {
		if err := server.config.Restart(); err != nil {
			server.logger.Error("Node service restart failed", "error", err)
		}
	})
}
