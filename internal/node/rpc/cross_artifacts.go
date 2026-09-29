package rpc

import (
	"context"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/nodeproto"
)

type crossArtifactDriver interface {
	RemoveCrossMigrationArtifacts(context.Context, nodeproto.CrossMigrationArtifacts) error
}

// Cleanup is idempotent housekeeping owned by the Panel's durable retry record.
// It must not acquire a VM operation lock or create a second recovery journal.
func (server *Server) removeCrossMigrationArtifacts(ctx context.Context, frame nodeproto.Frame) (any, *nodeproto.Error) {
	request, err := nodeproto.DecodePayload[nodeproto.CrossMigrationArtifacts](frame.Payload, 64<<10)
	if err != nil || request.Validate() != nil || frame.Header.OperationID != string(request.OperationID) {
		return nil, invalidPayload()
	}
	driver, ok := server.driver.(crossArtifactDriver)
	profile := server.state.Identity().Profile
	if !ok || (len(request.PVE) != 0 && profile != domain.NodeProfilePVE) ||
		(request.Native != nil && profile != domain.NodeProfileNativeQEMU) {
		return nil, &nodeproto.Error{Code: "capability_missing", Message: "Migration artifact cleanup is unavailable"}
	}
	if err := driver.RemoveCrossMigrationArtifacts(ctx, request); err != nil {
		return nil, &nodeproto.Error{Code: "migration_artifact_cleanup_failed", Message: "Migration temporary files could not be removed", Retryable: true}
	}
	return struct{}{}, nil
}
