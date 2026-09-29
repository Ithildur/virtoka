package rpc

import (
	"context"
	"errors"
	"os"

	"github.com/Ithildur/virtoka/internal/node/dataplane"
	"github.com/Ithildur/virtoka/internal/nodeproto"
)

func (server *Server) prepareDataTransfer(ctx context.Context,
	frame nodeproto.Frame) (any, *nodeproto.Error) {
	request, err := nodeproto.DecodePayload[nodeproto.DataTransferPrepareRequest](frame.Payload, 1<<20)
	if err != nil || request.Validate() != nil || frame.Header.OperationID != string(request.Identity.OperationID) {
		return nil, invalidPayload()
	}
	if server.dataPlane == nil {
		return nil, dataTransferFailure(dataplane.ErrCapabilityMissing)
	}
	response, err := server.dataPlane.Prepare(ctx, request)
	if err != nil || response.Validate() != nil {
		return nil, dataTransferFailure(err)
	}
	return response, nil
}

func (server *Server) authorizeDataTransfer(frame nodeproto.Frame) (any, *nodeproto.Error) {
	request, err := nodeproto.DecodePayload[nodeproto.DataTransferAuthorizeRequest](frame.Payload, 1<<20)
	if err != nil || request.Validate() != nil || frame.Header.OperationID != string(request.Identity.OperationID) {
		return nil, invalidPayload()
	}
	if server.dataPlane == nil {
		return nil, dataTransferFailure(dataplane.ErrCapabilityMissing)
	}
	status, err := server.dataPlane.Authorize(request)
	if err != nil || status.Validate() != nil {
		return nil, dataTransferFailure(err)
	}
	return status, nil
}

func (server *Server) runDataTransfer(frame nodeproto.Frame) (any, *nodeproto.Error) {
	reference, failure := decodeDataTransferRef(frame)
	if failure != nil {
		return nil, failure
	}
	if server.dataPlane == nil {
		return nil, dataTransferFailure(dataplane.ErrCapabilityMissing)
	}
	status, err := server.dataPlane.Begin(reference)
	if err != nil || status.Validate() != nil {
		return nil, dataTransferFailure(err)
	}
	return status, nil
}

func (server *Server) dataTransferStatus(frame nodeproto.Frame) (any, *nodeproto.Error) {
	reference, failure := decodeDataTransferRef(frame)
	if failure != nil {
		return nil, failure
	}
	if server.dataPlane == nil {
		return nil, dataTransferFailure(dataplane.ErrCapabilityMissing)
	}
	status, err := server.dataPlane.Status(reference)
	if err != nil || status.Validate() != nil {
		return nil, dataTransferFailure(err)
	}
	return status, nil
}

func (server *Server) completeDataTransferSource(frame nodeproto.Frame) (any, *nodeproto.Error) {
	reference, failure := decodeDataTransferRef(frame)
	if failure != nil {
		return nil, failure
	}
	if server.dataPlane == nil {
		return nil, dataTransferFailure(dataplane.ErrCapabilityMissing)
	}
	status, err := server.dataPlane.CompleteSource(reference)
	if err != nil || status.Validate() != nil {
		return nil, dataTransferFailure(err)
	}
	return status, nil
}

func (server *Server) destroyDataTransfer(frame nodeproto.Frame) (any, *nodeproto.Error) {
	reference, failure := decodeDataTransferRef(frame)
	if failure != nil {
		return nil, failure
	}
	if server.dataPlane == nil {
		return nil, dataTransferFailure(dataplane.ErrCapabilityMissing)
	}
	if err := server.dataPlane.Destroy(reference); err != nil {
		return nil, dataTransferFailure(err)
	}
	return struct{}{}, nil
}

func decodeDataTransferRef(frame nodeproto.Frame) (nodeproto.DataTransferRef, *nodeproto.Error) {
	request, err := nodeproto.DecodePayload[nodeproto.DataTransferRef](frame.Payload, 64<<10)
	if err != nil || request.Validate() != nil || frame.Header.OperationID != string(request.OperationID) {
		return nodeproto.DataTransferRef{}, invalidPayload()
	}
	return request, nil
}

func dataTransferFailure(err error) *nodeproto.Error {
	switch {
	case errors.Is(err, dataplane.ErrCapabilityMissing):
		return &nodeproto.Error{Code: "capability_missing", Message: "direct Node data plane is unavailable"}
	case errors.Is(err, dataplane.ErrConflict):
		return &nodeproto.Error{Code: "operation_conflict", Message: "DataTransfer identity or state conflicts"}
	case errors.Is(err, os.ErrNotExist):
		return &nodeproto.Error{Code: "not_found", Message: "DataTransfer endpoint does not exist"}
	default:
		return &nodeproto.Error{Code: "data_transfer_unavailable", Message: "DataTransfer endpoint could not advance", Retryable: true}
	}
}
