package nodeclient

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/nodecontrol"
	"github.com/Ithildur/virtoka/internal/nodeproto"
)

const releaseChunkSize = 1 << 20

// StageRelease uploads exactly one signed Node artifact through its dedicated
// maintenance stream. It cannot select another method or remote path.
func (client *Client) StageRelease(ctx context.Context, hostID domain.HostID, operationID domain.OperationID, request nodeproto.ReleaseStageRequest, totalSize uint64, source io.Reader) (nodeproto.ReleaseStageResponse, error) {
	if operationID == "" || source == nil || request.Validate() != nil {
		return nodeproto.ReleaseStageResponse{}, fmt.Errorf("release stream input is invalid")
	}
	spec, _ := nodeproto.LookupMethod(nodeproto.ProtocolMaintenanceV1, nodeproto.MethodReleaseStage)
	if totalSize == 0 || totalSize > spec.MaximumStream {
		return nodeproto.ReleaseStageResponse{}, fmt.Errorf("release stream size is invalid")
	}
	host, err := client.repository.GetHost(ctx, hostID)
	if err != nil {
		return nodeproto.ReleaseStageResponse{}, err
	}
	if err := usableHost(host, nodeproto.ProtocolMaintenanceV1, nodeproto.MethodReleaseStage); err != nil {
		return nodeproto.ReleaseStageResponse{}, err
	}
	if host.Lifecycle != domain.HostLifecycleEnrolled || host.InstallationID == "" {
		return nodeproto.ReleaseStageResponse{}, fmt.Errorf("Host is not managed for release staging")
	}
	leaseID, leaseToken, err := client.ensureLease(ctx, host)
	if err != nil {
		return nodeproto.ReleaseStageResponse{}, err
	}
	payload, err := json.Marshal(request)
	if err != nil || len(payload) > int(spec.MaximumPayload) {
		return nodeproto.ReleaseStageResponse{}, fmt.Errorf("encode bounded release metadata")
	}
	streamContext, cancel := callContext(ctx, client.config.StreamTimeout)
	defer cancel()
	deadline := deadlineOf(streamContext).UTC()
	requestID, err := randomRequestID()
	if err != nil {
		return nodeproto.ReleaseStageResponse{}, err
	}
	streamID, err := randomRequestID()
	if err != nil {
		return nodeproto.ReleaseStageResponse{}, err
	}
	transport, err := client.openRPC(streamContext, host, nodecontrol.LaneRelease)
	if err != nil {
		return nodeproto.ReleaseStageResponse{}, err
	}
	defer transport.Close()
	open := nodeproto.Frame{Header: nodeproto.Header{
		Protocol: nodeproto.ProtocolMaintenanceV1, Kind: nodeproto.FrameStreamOpen,
		RequestID: requestID, OperationID: string(operationID), Method: nodeproto.MethodReleaseStage,
		Deadline: deadline, LeaseID: leaseID, LeaseToken: leaseToken,
		StreamID: streamID, StreamRole: nodeproto.StreamRoleRequest, TotalSize: totalSize,
	}, Payload: payload}
	if err := nodeproto.WriteFrame(transport.connection, open); err != nil {
		return nodeproto.ReleaseStageResponse{}, fmt.Errorf("open release stream: %w", contextOr(streamContext, err))
	}

	fullDigest := sha256.New()
	buffer := make([]byte, releaseChunkSize)
	remaining := totalSize
	var sequence uint64
	for remaining > 0 {
		count := len(buffer)
		if uint64(count) > remaining {
			count = int(remaining)
		}
		read, readErr := io.ReadFull(source, buffer[:count])
		if readErr != nil {
			client.cancelStream(transport.connection, open.Header, sequence)
			return nodeproto.ReleaseStageResponse{}, fmt.Errorf("read release artifact: %w", readErr)
		}
		chunk := buffer[:read]
		digest := sha256.Sum256(chunk)
		frame := nodeproto.Frame{Header: nodeproto.Header{
			Protocol: open.Header.Protocol, Kind: nodeproto.FrameStreamChunk,
			RequestID: requestID, OperationID: string(operationID), Method: open.Header.Method,
			Deadline: deadline, StreamID: streamID, Sequence: sequence,
			StreamRole:  nodeproto.StreamRoleRequest,
			ChunkDigest: "sha256:" + hex.EncodeToString(digest[:]),
		}, Payload: chunk}
		if err := nodeproto.WriteFrame(transport.connection, frame); err != nil {
			return client.releaseResponseAfterWriteFailure(transport, open, streamContext, err)
		}
		_, _ = fullDigest.Write(chunk)
		remaining -= uint64(read)
		sequence++
	}
	finalDigest := "sha256:" + hex.EncodeToString(fullDigest.Sum(nil))
	closeFrame := nodeproto.Frame{Header: nodeproto.Header{
		Protocol: open.Header.Protocol, Kind: nodeproto.FrameStreamClose,
		RequestID: requestID, OperationID: string(operationID), Method: open.Header.Method,
		Deadline: deadline, StreamID: streamID, Sequence: sequence, FinalDigest: finalDigest,
		StreamRole: nodeproto.StreamRoleRequest,
	}}
	if err := nodeproto.WriteFrame(transport.connection, closeFrame); err != nil {
		return client.releaseResponseAfterWriteFailure(transport, open, streamContext, err)
	}
	return client.readReleaseResponse(transport, open, request, streamContext)
}

func (client *Client) cancelStream(writer io.Writer, open nodeproto.Header, sequence uint64) {
	_ = nodeproto.WriteFrame(writer, nodeproto.Frame{Header: nodeproto.Header{
		Protocol: open.Protocol, Kind: nodeproto.FrameCancel, RequestID: open.RequestID,
		OperationID: open.OperationID, Method: open.Method, Deadline: open.Deadline,
		StreamID: open.StreamID, StreamRole: open.StreamRole, Sequence: sequence,
	}})
}

func (client *Client) releaseResponseAfterWriteFailure(transport *rpcTransport, open nodeproto.Frame, ctx context.Context, writeErr error) (nodeproto.ReleaseStageResponse, error) {
	response, err := nodeproto.ReadFrame(transport.connection)
	if err == nil && response.Header.Error != nil && sameResponseIdentity(response, open) {
		return nodeproto.ReleaseStageResponse{}, newRemoteError(open.Header.Method, response.Header.Error)
	}
	return nodeproto.ReleaseStageResponse{}, fmt.Errorf("write release stream: %w", contextOr(ctx, writeErr))
}

func (client *Client) readReleaseResponse(transport *rpcTransport, open nodeproto.Frame, request nodeproto.ReleaseStageRequest, ctx context.Context) (nodeproto.ReleaseStageResponse, error) {
	response, err := nodeproto.ReadFrame(transport.connection)
	if err != nil {
		return nodeproto.ReleaseStageResponse{}, fmt.Errorf("read release stream result: %w", contextOr(ctx, err))
	}
	if !sameResponseIdentity(response, open) {
		return nodeproto.ReleaseStageResponse{}, fmt.Errorf("release stream response identity does not match")
	}
	if response.Header.Error != nil {
		return nodeproto.ReleaseStageResponse{}, newRemoteError(open.Header.Method, response.Header.Error)
	}
	var result nodeproto.ReleaseStageResponse
	if err := strictDecode(response.Payload, &result); err != nil {
		return nodeproto.ReleaseStageResponse{}, fmt.Errorf("decode release stage result: %w", err)
	}
	if result.UpdateID != request.UpdateID || result.State != "staged" ||
		result.ReleaseDigest == "" || result.ArtifactDigest == "" {
		return nodeproto.ReleaseStageResponse{}, fmt.Errorf("release stage result is invalid")
	}
	if err := transport.waitEOF(); err != nil {
		return nodeproto.ReleaseStageResponse{}, fmt.Errorf("finish release stream: %w", contextOr(ctx, err))
	}
	return result, nil
}
