package rpc

import (
	"errors"

	nodestate "github.com/Ithildur/virtoka/internal/node/state"
	"github.com/Ithildur/virtoka/internal/nodeproto"
)

func (server *Server) beginMigrationCleanup(frame nodeproto.Frame, meta nodeproto.OperationMeta,
	retryToken uint32, target nodeproto.ServerTarget, generation uint64, phase, code string) (nodestate.Operation, func(), *nodeproto.Error) {
	operation, exists := server.state.Operation(meta.OperationID)
	if !exists {
		var failure *nodeproto.Error
		operation, _, failure = server.beginNativeMigrationOperation(frame, meta, target, generation)
		if failure != nil {
			return nodestate.Operation{}, nil, failure
		}
	}
	if operation.Method != frame.Header.Method || operation.InputDigest != meta.InputDigest {
		return nodestate.Operation{}, nil, &nodeproto.Error{Code: "operation_conflict", Message: "Cleanup authorization conflicts with the existing Operation"}
	}
	operation, done, claimed := server.beginOperationCall(operation.ID)
	if !claimed {
		return operation, nil, nil
	}
	operation, started, err := server.state.BeginMigrationCleanup(operation.ID, frame.Header.Method,
		meta.InputDigest, retryToken, phase, code)
	if err != nil || !started {
		done()
		done = nil
	}
	if errors.Is(err, nodestate.ErrConflict) {
		return nodestate.Operation{}, nil, &nodeproto.Error{Code: "operation_conflict", Message: "Cleanup authorization conflicts with the existing Operation"}
	}
	if err != nil {
		return nodestate.Operation{}, nil, internalFailure()
	}
	return operation, done, nil
}
