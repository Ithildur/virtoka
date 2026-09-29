package nodeclient

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"io"
	"sync"
	"time"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/nodecontrol"
	"github.com/Ithildur/virtoka/internal/nodeproto"
)

const consoleChunkSize = 64 << 10

// Console is one bounded bidirectional RFB stream. It owns its logical gRPC channel;
// callers must Close it when the browser disconnects or authorization changes.
type Console struct {
	transport *rpcTransport
	cancel    context.CancelFunc
	open      nodeproto.Frame
	output    *nodeproto.StreamValidator
	maximum   uint64

	sendMu    sync.Mutex
	receiveMu sync.Mutex
	closeOnce sync.Once
	sequence  uint64
	sent      uint64
	inputHash hash.Hash
}

// OpenConsole verifies current Host trust and opens only the registered typed
// Console stream. Opening follows the request cancellation; a returned Console
// lives independently of that request, bounded by Config.StreamTimeout.
func (client *Client) OpenConsole(ctx context.Context, hostID domain.HostID, request nodeproto.ConsoleOpenRequest) (*Console, nodeproto.ConsoleOpenResponse, error) {
	if request.Validate() != nil {
		return nil, nodeproto.ConsoleOpenResponse{}, fmt.Errorf("Console input is invalid")
	}
	host, err := client.repository.GetHost(ctx, hostID)
	if err != nil {
		return nil, nodeproto.ConsoleOpenResponse{}, err
	}
	if err := usableHost(host, nodeproto.ProtocolBusinessV1, nodeproto.MethodConsoleOpen); err != nil {
		return nil, nodeproto.ConsoleOpenResponse{}, err
	}
	leaseID, leaseToken, err := client.ensureLease(ctx, host)
	if err != nil {
		return nil, nodeproto.ConsoleOpenResponse{}, err
	}
	payload, err := json.Marshal(request)
	if err != nil {
		return nil, nodeproto.ConsoleOpenResponse{}, fmt.Errorf("encode Console metadata")
	}
	spec, _ := nodeproto.LookupMethod(nodeproto.ProtocolBusinessV1, nodeproto.MethodConsoleOpen)
	streamContext, cancel := context.WithTimeout(context.WithoutCancel(ctx), client.config.StreamTimeout)
	stopOpening := context.AfterFunc(ctx, cancel)
	defer stopOpening()
	requestID, err := randomRequestID()
	if err != nil {
		cancel()
		return nil, nodeproto.ConsoleOpenResponse{}, err
	}
	streamID, err := randomRequestID()
	if err != nil {
		cancel()
		return nil, nodeproto.ConsoleOpenResponse{}, err
	}
	open := nodeproto.Frame{Header: nodeproto.Header{
		Protocol: nodeproto.ProtocolBusinessV1, Kind: nodeproto.FrameStreamOpen,
		RequestID: requestID, Method: nodeproto.MethodConsoleOpen,
		Deadline: deadlineOf(streamContext).UTC(), StreamID: streamID,
		StreamRole: nodeproto.StreamRoleRequest, TotalSize: spec.MaximumStream,
		LeaseID: leaseID, LeaseToken: leaseToken,
	}, Payload: payload}
	transport, err := client.openRPC(streamContext, host, nodecontrol.LaneConsole)
	if err != nil {
		cancel()
		return nil, nodeproto.ConsoleOpenResponse{}, err
	}
	fail := func(err error) (*Console, nodeproto.ConsoleOpenResponse, error) {
		transport.Close()
		cancel()
		return nil, nodeproto.ConsoleOpenResponse{}, err
	}
	if err := nodeproto.WriteFrame(transport.connection, open); err != nil {
		return fail(&TransportError{Layer: FailureDaemon, err: contextOr(streamContext, err)})
	}
	responseOpen, err := nodeproto.ReadFrame(transport.connection)
	if err != nil {
		return fail(&TransportError{Layer: FailureDaemon, err: contextOr(streamContext, err)})
	}
	if responseOpen.Header.Kind == nodeproto.FrameUnaryResponse && sameResponseIdentity(responseOpen, open) && responseOpen.Header.Error != nil {
		return fail(newRemoteError(open.Header.Method, responseOpen.Header.Error))
	}
	if !sameStreamIdentity(responseOpen, open) || responseOpen.Header.Kind != nodeproto.FrameStreamOpen ||
		responseOpen.Header.StreamRole != nodeproto.StreamRoleResponse || responseOpen.Header.TotalSize != spec.MaximumStream {
		return fail(&TransportError{Layer: FailureProtocol, err: fmt.Errorf("Console response stream identity is invalid")})
	}
	var metadata nodeproto.ConsoleOpenResponse
	if err := strictDecode(responseOpen.Payload, &metadata); err != nil || metadata.Validate() != nil ||
		!metadata.Target.Equal(request.Target) || metadata.BindingGeneration != request.BindingGeneration {
		return fail(&TransportError{Layer: FailureProtocol, err: fmt.Errorf("Console response metadata is invalid")})
	}
	validator, err := nodeproto.OpenStream(responseOpen)
	if err != nil {
		return fail(&TransportError{Layer: FailureProtocol, err: err})
	}
	stopOpening()
	if err := ctx.Err(); err != nil {
		return fail(err)
	}
	return &Console{
		transport: transport, cancel: cancel, open: open, output: validator,
		maximum: spec.MaximumStream, inputHash: sha256.New(),
	}, metadata, nil
}

// Send forwards one browser binary message with independent ordered chunks.
func (console *Console) Send(payload []byte) error {
	console.sendMu.Lock()
	defer console.sendMu.Unlock()
	if len(payload) == 0 {
		return nil
	}
	if uint64(len(payload)) > console.maximum-console.sent {
		return fmt.Errorf("Console input exceeds its lifetime limit")
	}
	for len(payload) > 0 {
		size := min(len(payload), consoleChunkSize)
		chunk := payload[:size]
		digest := sha256.Sum256(chunk)
		frame := nodeproto.Frame{Header: nodeproto.Header{
			Protocol: console.open.Header.Protocol, Kind: nodeproto.FrameStreamChunk,
			RequestID: console.open.Header.RequestID, OperationID: console.open.Header.OperationID,
			Method: console.open.Header.Method, Deadline: console.open.Header.Deadline,
			StreamID: console.open.Header.StreamID, StreamRole: nodeproto.StreamRoleRequest,
			Sequence: console.sequence, ChunkDigest: "sha256:" + hex.EncodeToString(digest[:]),
		}, Payload: chunk}
		if err := nodeproto.WriteFrame(console.transport.connection, frame); err != nil {
			return &TransportError{Layer: FailureDaemon, err: err}
		}
		_, _ = console.inputHash.Write(chunk)
		console.sent += uint64(size)
		console.sequence++
		payload = payload[size:]
	}
	return nil
}

// Receive returns one Node output chunk, preserving stream backpressure.
func (console *Console) Receive() ([]byte, error) {
	console.receiveMu.Lock()
	defer console.receiveMu.Unlock()
	frame, err := nodeproto.ReadFrame(console.transport.connection)
	if err != nil {
		return nil, &TransportError{Layer: FailureDaemon, err: err}
	}
	switch frame.Header.Kind {
	case nodeproto.FrameStreamChunk:
		if err := console.output.Accept(frame); err != nil {
			return nil, &TransportError{Layer: FailureProtocol, err: err}
		}
		return frame.Payload, nil
	case nodeproto.FrameStreamClose:
		if err := console.output.Close(frame); err != nil {
			return nil, &TransportError{Layer: FailureProtocol, err: err}
		}
		return nil, io.EOF
	case nodeproto.FrameUnaryResponse:
		if sameResponseIdentity(frame, console.open) && frame.Header.Error != nil {
			return nil, newRemoteError(console.open.Header.Method, frame.Header.Error)
		}
	}
	return nil, &TransportError{Layer: FailureProtocol, err: errors.New("unexpected Console stream frame")}
}

// Close sends a final digest for the actual browser-to-Node prefix and tears
// down the transport. Interactive streams declare a ceiling, not an exact
// byte count, so a clean close need not consume the full declared maximum.
func (console *Console) Close() error {
	return console.end(nodeproto.FrameStreamClose)
}

// Cancel terminates both directions without claiming a complete input prefix.
func (console *Console) Cancel() error {
	return console.end(nodeproto.FrameCancel)
}

func (console *Console) end(kind nodeproto.FrameKind) error {
	var closeErr error
	console.closeOnce.Do(func() {
		// Bound shutdown before waiting for an in-flight Send. A blocked peer
		// must not defer authorization revocation until the stream lifetime ends.
		deadline := time.Now().Add(2 * time.Second)
		_ = console.transport.connection.SetWriteDeadline(deadline)
		defer console.cancel()
		defer console.transport.Close()
		console.sendMu.Lock()
		header := nodeproto.Header{
			Protocol: console.open.Header.Protocol, Kind: kind,
			RequestID: console.open.Header.RequestID, OperationID: console.open.Header.OperationID,
			Method: console.open.Header.Method, Deadline: console.open.Header.Deadline,
			StreamID: console.open.Header.StreamID, StreamRole: nodeproto.StreamRoleRequest,
			Sequence: console.sequence,
		}
		if kind == nodeproto.FrameStreamClose {
			header.FinalDigest = "sha256:" + hex.EncodeToString(console.inputHash.Sum(nil))
		}
		frame := nodeproto.Frame{Header: header}
		closeErr = nodeproto.WriteFrame(console.transport.connection, frame)
		console.sendMu.Unlock()
		waited := make(chan struct{})
		go func() {
			_ = console.transport.waitEOF()
			close(waited)
		}()
		select {
		case <-waited:
		case <-time.After(time.Until(deadline)):
		}
	})
	return closeErr
}
