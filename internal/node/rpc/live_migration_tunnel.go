package rpc

import (
	"errors"

	"github.com/Ithildur/virtoka/internal/node/migrationplane"
	"github.com/Ithildur/virtoka/internal/nodeproto"
)

func (server *Server) prepareLiveMigrationTunnel(frame nodeproto.Frame) (any, *nodeproto.Error) {
	request, err := nodeproto.DecodePayload[nodeproto.LiveMigrationTunnelPrepareRequest](frame.Payload, 64<<10)
	if err != nil || request.Validate() != nil ||
		frame.Header.OperationID != string(request.Spec.OperationID) || server.migrationPlane == nil {
		return nil, invalidPayload()
	}
	wantedHost := request.Spec.SourceHostID
	if request.Role == nodeproto.LiveMigrationTunnelDestination {
		wantedHost = request.Spec.DestinationHostID
	}
	if wantedHost != server.hostID {
		return nil, invalidPayload()
	}
	endpoint, err := server.migrationPlane.Prepare(request)
	if err != nil {
		return nil, liveMigrationTunnelFailure(err)
	}
	return endpoint, nil
}

func (server *Server) authorizeLiveMigrationTunnel(frame nodeproto.Frame) (any, *nodeproto.Error) {
	request, err := nodeproto.DecodePayload[nodeproto.LiveMigrationTunnelAuthorizeRequest](frame.Payload, 64<<10)
	if err != nil || request.Validate() != nil ||
		frame.Header.OperationID != string(request.Authorization.Spec.OperationID) ||
		server.migrationPlane == nil {
		return nil, invalidPayload()
	}
	wantedHost := request.Authorization.Spec.SourceHostID
	if request.Role == nodeproto.LiveMigrationTunnelDestination {
		wantedHost = request.Authorization.Spec.DestinationHostID
	}
	if wantedHost != server.hostID {
		return nil, invalidPayload()
	}
	if err := server.migrationPlane.Authorize(request); err != nil {
		return nil, liveMigrationTunnelFailure(err)
	}
	return nodeproto.LiveMigrationTunnelAuthorizeResult{
		AuthorizationDigest: request.Authorization.Digest,
	}, nil
}

func liveMigrationTunnelFailure(err error) *nodeproto.Error {
	switch {
	case errors.Is(err, migrationplane.ErrConflict):
		return &nodeproto.Error{Code: "operation_conflict",
			Message: "Live migration endpoint identity conflicts"}
	case errors.Is(err, migrationplane.ErrCapabilityMissing):
		return &nodeproto.Error{Code: "capability_missing",
			Message: "Live migration data plane is unavailable"}
	default:
		return &nodeproto.Error{Code: "provider_unavailable",
			Message: "Live migration endpoint could not be prepared", Retryable: true}
	}
}
