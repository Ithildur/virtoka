package nodeclient

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/nodecontrol"
	"github.com/Ithildur/virtoka/internal/nodeproto"
)

// EnsureMeterSources resolves one Server's live NICs and persists their source identities.
func (client *Client) EnsureMeterSources(ctx context.Context, hostID domain.HostID, request nodeproto.MeterSourceEnsureRequest) (nodeproto.MeterSourceEnsureResponse, error) {
	var response nodeproto.MeterSourceEnsureResponse
	if err := request.Validate(); err != nil {
		return response, err
	}
	if err := client.Call(ctx, hostID, nodeproto.ProtocolBusinessV1, nodeproto.MethodMeterSourceEnsure, "", request, &response); err != nil {
		return response, err
	}
	if !response.Matches(request.Map) {
		return response, &TransportError{Layer: FailureProtocol, err: fmt.Errorf("Meter sources differ from the requested mapping")}
	}
	return response, nil
}

// ListMeterSources reads durable Node source history for crash reconciliation.
func (client *Client) ListMeterSources(ctx context.Context, hostID domain.HostID, installationID string) (nodeproto.MeterSourceListResponse, error) {
	request := nodeproto.MeterSourceListRequest{InstallationID: installationID}
	if request.Validate() != nil {
		return nodeproto.MeterSourceListResponse{}, fmt.Errorf("Meter source list input is invalid")
	}
	var response nodeproto.MeterSourceListResponse
	if err := client.Call(ctx, hostID, nodeproto.ProtocolBusinessV1, nodeproto.MethodMeterSourceList, "", request, &response); err != nil {
		return nodeproto.MeterSourceListResponse{}, err
	}
	if response.Validate() != nil || response.InstallationID != installationID {
		return nodeproto.MeterSourceListResponse{}, &TransportError{Layer: FailureProtocol, err: fmt.Errorf("Meter source list response is invalid")}
	}
	return response, nil
}

// AcknowledgeMeterSources releases only terminal Node checkpoints after their
// exact state is durable in the central ledger.
func (client *Client) AcknowledgeMeterSources(ctx context.Context, hostID domain.HostID, request nodeproto.MeterSourceAcknowledgeRequest) error {
	if request.Validate() != nil {
		return fmt.Errorf("Meter source acknowledgement input is invalid")
	}
	var response nodeproto.MeterSourceAcknowledgeResponse
	if err := client.Call(ctx, hostID, nodeproto.ProtocolBusinessV1, nodeproto.MethodMeterSourceAcknowledge, "", request, &response); err != nil {
		return err
	}
	if response.InstallationID != request.InstallationID || response.Acknowledged != uint32(len(request.SourceIDs)) {
		return &TransportError{Layer: FailureProtocol, err: fmt.Errorf("Meter source acknowledgement response is invalid")}
	}
	return nil
}

// PlanMeterBoundary durably schedules a cycle boundary on exact local sources.
func (client *Client) PlanMeterBoundary(ctx context.Context, hostID domain.HostID, request nodeproto.MeterBoundaryPlanRequest) error {
	if request.Validate() != nil {
		return fmt.Errorf("Meter boundary plan input is invalid")
	}
	var response nodeproto.MeterBoundaryPlanResponse
	if err := client.Call(ctx, hostID, nodeproto.ProtocolBusinessV1, nodeproto.MethodMeterBoundaryPlan, "", request, &response); err != nil {
		return err
	}
	if response.InstallationID != request.InstallationID || !response.BoundaryAt.Equal(request.BoundaryAt) ||
		response.Scheduled != uint32(len(request.SourceIDs)) {
		return &TransportError{Layer: FailureProtocol, err: fmt.Errorf("Meter boundary plan response is invalid")}
	}
	return nil
}

// StopMeterSource persists a terminal counter before the associated lifecycle
// action destroys or moves the accounting point.
func (client *Client) StopMeterSource(ctx context.Context, hostID domain.HostID, request nodeproto.MeterSourceStopRequest) (nodeproto.MeterSourceState, error) {
	if request.Validate() != nil {
		return nodeproto.MeterSourceState{}, fmt.Errorf("Meter source stop input is invalid")
	}
	var response nodeproto.MeterSourceState
	if err := client.Call(ctx, hostID, nodeproto.ProtocolBusinessV1, nodeproto.MethodMeterSourceStop, "", request, &response); err != nil {
		return nodeproto.MeterSourceState{}, err
	}
	if response.Validate() != nil || response.SourceID != request.SourceID || response.EndedAt == nil {
		return nodeproto.MeterSourceState{}, &TransportError{Layer: FailureProtocol, err: fmt.Errorf("Meter source stop response is invalid")}
	}
	return response, nil
}

// PullMeter reads one bounded immutable Node ledger batch through the dedicated
// response-role stream. It does not acknowledge or delete any record.
func (client *Client) PullMeter(ctx context.Context, hostID domain.HostID, request nodeproto.MeterPullRequest) (nodeproto.MeterLedgerBatch, nodeproto.MeterPullResponse, error) {
	if request.Validate() != nil {
		return nodeproto.MeterLedgerBatch{}, nodeproto.MeterPullResponse{}, fmt.Errorf("Meter pull input is invalid")
	}
	host, err := client.repository.GetHost(ctx, hostID)
	if err != nil {
		return nodeproto.MeterLedgerBatch{}, nodeproto.MeterPullResponse{}, err
	}
	if err := usableHost(host, nodeproto.ProtocolBusinessV1, nodeproto.MethodMeterPull); err != nil {
		return nodeproto.MeterLedgerBatch{}, nodeproto.MeterPullResponse{}, err
	}
	if request.InstallationID != host.InstallationID {
		return nodeproto.MeterLedgerBatch{}, nodeproto.MeterPullResponse{}, fmt.Errorf("Meter installation identity differs from Host")
	}
	payload, err := json.Marshal(request)
	if err != nil {
		return nodeproto.MeterLedgerBatch{}, nodeproto.MeterPullResponse{}, fmt.Errorf("encode Meter pull metadata")
	}
	streamContext, cancel := callContext(ctx, client.config.StreamTimeout)
	defer cancel()
	requestID, err := randomRequestID()
	if err != nil {
		return nodeproto.MeterLedgerBatch{}, nodeproto.MeterPullResponse{}, err
	}
	streamID, err := randomRequestID()
	if err != nil {
		return nodeproto.MeterLedgerBatch{}, nodeproto.MeterPullResponse{}, err
	}
	open := nodeproto.Frame{Header: nodeproto.Header{
		Protocol: nodeproto.ProtocolBusinessV1, Kind: nodeproto.FrameStreamOpen,
		RequestID: requestID, Method: nodeproto.MethodMeterPull,
		Deadline: deadlineOf(streamContext).UTC(), StreamID: streamID,
		StreamRole: nodeproto.StreamRoleRequest,
	}, Payload: payload}
	transport, err := client.openRPC(streamContext, host, nodecontrol.LaneMeter)
	if err != nil {
		return nodeproto.MeterLedgerBatch{}, nodeproto.MeterPullResponse{}, err
	}
	defer transport.Close()
	if err := nodeproto.WriteFrame(transport.connection, open); err != nil {
		return nodeproto.MeterLedgerBatch{}, nodeproto.MeterPullResponse{}, &TransportError{Layer: FailureDaemon, err: contextOr(streamContext, err)}
	}
	responseOpen, err := nodeproto.ReadFrame(transport.connection)
	if err != nil {
		return nodeproto.MeterLedgerBatch{}, nodeproto.MeterPullResponse{}, &TransportError{Layer: FailureDaemon, err: contextOr(streamContext, err)}
	}
	if responseOpen.Header.Kind == nodeproto.FrameUnaryResponse && sameResponseIdentity(responseOpen, open) && responseOpen.Header.Error != nil {
		return nodeproto.MeterLedgerBatch{}, nodeproto.MeterPullResponse{}, newRemoteError(open.Header.Method, responseOpen.Header.Error)
	}
	if !sameStreamIdentity(responseOpen, open) || responseOpen.Header.Kind != nodeproto.FrameStreamOpen ||
		responseOpen.Header.StreamRole != nodeproto.StreamRoleResponse || responseOpen.Header.TotalSize > request.MaximumBytes {
		return nodeproto.MeterLedgerBatch{}, nodeproto.MeterPullResponse{}, &TransportError{Layer: FailureProtocol, err: fmt.Errorf("Meter response stream identity is invalid")}
	}
	var metadata nodeproto.MeterPullResponse
	if err := strictDecode(responseOpen.Payload, &metadata); err != nil || metadata.Validate() != nil ||
		metadata.InstallationID != request.InstallationID {
		return nodeproto.MeterLedgerBatch{}, nodeproto.MeterPullResponse{}, &TransportError{Layer: FailureProtocol, err: fmt.Errorf("Meter response metadata is invalid")}
	}
	validator, err := nodeproto.OpenStream(responseOpen)
	if err != nil {
		return nodeproto.MeterLedgerBatch{}, nodeproto.MeterPullResponse{}, &TransportError{Layer: FailureProtocol, err: err}
	}
	var buffer *bytes.Buffer
	for {
		frame, err := nodeproto.ReadFrame(transport.connection)
		if err != nil {
			return nodeproto.MeterLedgerBatch{}, nodeproto.MeterPullResponse{}, &TransportError{Layer: FailureDaemon, err: contextOr(streamContext, err)}
		}
		switch frame.Header.Kind {
		case nodeproto.FrameStreamChunk:
			if err := validator.Accept(frame); err != nil {
				return nodeproto.MeterLedgerBatch{}, nodeproto.MeterPullResponse{}, &TransportError{Layer: FailureProtocol, err: err}
			}
			// ReadFrame owns its payload. Most batches fit in one chunk.
			if buffer == nil {
				buffer = bytes.NewBuffer(frame.Payload)
			} else {
				buffer.Write(frame.Payload)
			}
		case nodeproto.FrameStreamClose:
			if err := validator.Close(frame); err != nil {
				return nodeproto.MeterLedgerBatch{}, nodeproto.MeterPullResponse{}, &TransportError{Layer: FailureProtocol, err: err}
			}
			if err := transport.waitEOF(); err != nil {
				return nodeproto.MeterLedgerBatch{}, nodeproto.MeterPullResponse{}, &TransportError{Layer: FailureConnection, err: contextOr(streamContext, err)}
			}
			return decodeMeterBatch(buffer.Bytes(), request, metadata)
		default:
			return nodeproto.MeterLedgerBatch{}, nodeproto.MeterPullResponse{}, &TransportError{Layer: FailureProtocol, err: fmt.Errorf("unexpected Meter stream frame")}
		}
	}
}

// AcknowledgeMeter advances only the exact Host installation's durable outbox
// prefix and requires the current controller lease through the unary client.
func (client *Client) AcknowledgeMeter(ctx context.Context, hostID domain.HostID, installationID string, sequence uint64) error {
	request := nodeproto.MeterAcknowledgeRequest{InstallationID: installationID, Sequence: sequence}
	if request.Validate() != nil {
		return fmt.Errorf("Meter ACK input is invalid")
	}
	var response nodeproto.MeterAcknowledgeResponse
	if err := client.Call(ctx, hostID, nodeproto.ProtocolBusinessV1, nodeproto.MethodMeterAcknowledge, "", request, &response); err != nil {
		return err
	}
	if response.InstallationID != installationID || response.Sequence < sequence {
		return &TransportError{Layer: FailureProtocol, err: fmt.Errorf("Meter ACK response is invalid")}
	}
	return nil
}

// RecoverMeterIntegrity rotates active source epochs only after the complete
// durable Node prefix is acknowledged centrally and locally.
func (client *Client) RecoverMeterIntegrity(ctx context.Context, hostID domain.HostID,
	request nodeproto.MeterIntegrityRecoverRequest) (nodeproto.MeterIntegrityRecoverResponse, error) {
	if request.Validate() != nil {
		return nodeproto.MeterIntegrityRecoverResponse{}, fmt.Errorf("Meter integrity recovery input is invalid")
	}
	var response nodeproto.MeterIntegrityRecoverResponse
	if err := client.Call(ctx, hostID, nodeproto.ProtocolBusinessV1,
		nodeproto.MethodMeterIntegrityRecover, "", request, &response); err != nil {
		return nodeproto.MeterIntegrityRecoverResponse{}, err
	}
	if response.Validate() != nil || response.InstallationID != request.InstallationID ||
		!response.StartedAt.Equal(request.StartedAt) || response.Reason != request.Reason {
		return nodeproto.MeterIntegrityRecoverResponse{}, &TransportError{
			Layer: FailureProtocol, err: fmt.Errorf("Meter integrity recovery response is invalid")}
	}
	return response, nil
}

func decodeMeterBatch(raw []byte, request nodeproto.MeterPullRequest, metadata nodeproto.MeterPullResponse) (nodeproto.MeterLedgerBatch, nodeproto.MeterPullResponse, error) {
	batch := nodeproto.MeterLedgerBatch{
		Sources: make([]nodeproto.MeterSourceState, 0, metadata.SourceCount),
		Records: make([]domain.UsageRecord, 0, metadata.RecordCount),
	}
	if err := strictDecode(raw, &batch); err != nil ||
		len(batch.Records) != int(metadata.RecordCount) || len(batch.Sources) != int(metadata.SourceCount) ||
		len(batch.Records) > int(request.MaximumRecords) {
		return nodeproto.MeterLedgerBatch{}, nodeproto.MeterPullResponse{}, &TransportError{Layer: FailureProtocol, err: fmt.Errorf("Meter ledger batch is invalid")}
	}
	sources := make(map[domain.MeterSourceID]struct{}, len(batch.Sources))
	for _, source := range batch.Sources {
		if source.Validate() != nil {
			return nodeproto.MeterLedgerBatch{}, nodeproto.MeterPullResponse{}, &TransportError{Layer: FailureProtocol, err: fmt.Errorf("Meter source fact is invalid")}
		}
		if _, duplicate := sources[source.SourceID]; duplicate {
			return nodeproto.MeterLedgerBatch{}, nodeproto.MeterPullResponse{}, &TransportError{Layer: FailureProtocol, err: fmt.Errorf("Meter source fact is duplicated")}
		}
		sources[source.SourceID] = struct{}{}
	}
	for index := range batch.Records {
		record := batch.Records[index]
		if record.HostID != 0 || record.InstallationID != request.InstallationID ||
			record.Sequence <= request.AfterSequence || index > 0 && record.Sequence != batch.Records[index-1].Sequence+1 {
			return nodeproto.MeterLedgerBatch{}, nodeproto.MeterPullResponse{}, &TransportError{Layer: FailureProtocol, err: fmt.Errorf("Meter record sequence is invalid")}
		}
		expected, err := record.ExpectedChecksum()
		if err != nil || expected != record.Checksum {
			return nodeproto.MeterLedgerBatch{}, nodeproto.MeterPullResponse{}, &TransportError{Layer: FailureProtocol, err: fmt.Errorf("Meter record checksum is invalid")}
		}
		if _, exists := sources[record.SourceID]; !exists {
			return nodeproto.MeterLedgerBatch{}, nodeproto.MeterPullResponse{}, &TransportError{Layer: FailureProtocol, err: fmt.Errorf("Meter record source fact is absent")}
		}
	}
	if len(batch.Records) != 0 && (batch.Records[0].Sequence != metadata.FirstSequence ||
		batch.Records[len(batch.Records)-1].Sequence != metadata.LastSequence) {
		return nodeproto.MeterLedgerBatch{}, nodeproto.MeterPullResponse{}, &TransportError{Layer: FailureProtocol, err: fmt.Errorf("Meter metadata does not match records")}
	}
	return batch, metadata, nil
}
