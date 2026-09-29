package rpc

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/node/provider"
	"github.com/Ithildur/virtoka/internal/nodeproto"
)

const consoleChunkSize = 64 << 10

func (server *Server) consoleCredentials(ctx context.Context, payload []byte) (any, *nodeproto.Error) {
	request, err := nodeproto.DecodePayload[nodeproto.ConsoleOpenRequest](payload, 64<<10)
	if err != nil || request.Validate() != nil || request.Target.Native == nil || request.Serial {
		return nil, invalidPayload()
	}
	driver, ok := server.driver.(interface {
		ConsoleCredentials(context.Context, nodeproto.ConsoleOpenRequest) (nodeproto.ConsoleOpenResponse, error)
	})
	if !ok {
		return nil, &nodeproto.Error{Code: "capability_missing", Message: "Native Console credentials are unavailable"}
	}
	response, err := driver.ConsoleCredentials(ctx, request)
	if err != nil {
		return nil, &nodeproto.Error{Code: "provider_unavailable", Message: "Console credentials could not be read"}
	}
	return response, nil
}

func (server *Server) handleConsoleStream(ctx context.Context, connection net.Conn, open nodeproto.Frame) {
	spec, _ := nodeproto.LookupMethod(open.Header.Protocol, open.Header.Method)
	identity := server.state.Identity()
	if open.Header.StreamRole != nodeproto.StreamRoleRequest || open.Header.TotalSize != spec.MaximumStream ||
		!identity.Capabilities.Has(domain.CapabilityServerConsole) {
		_ = nodeproto.WriteFrame(connection, errorResponse(open, "capability_missing", "Console stream is unavailable", false))
		return
	}
	if err := server.state.VerifyLease(open.Header.LeaseID, open.Header.LeaseToken); err != nil {
		_ = nodeproto.WriteFrame(connection, errorResponse(open, "controller_lease_invalid", "current controller lease is required", false))
		return
	}
	request, err := nodeproto.DecodePayload[nodeproto.ConsoleOpenRequest](open.Payload, 64<<10)
	if err != nil || request.Validate() != nil ||
		identity.Profile == domain.NodeProfilePVE && request.Target.PVE == nil ||
		identity.Profile == domain.NodeProfileNativeQEMU && request.Target.Native == nil {
		_ = nodeproto.WriteFrame(connection, errorResponse(open, "invalid_request", "Console target is invalid", false))
		return
	}
	input, err := nodeproto.OpenStream(open)
	if err != nil {
		_ = nodeproto.WriteFrame(connection, errorResponse(open, "invalid_request", "Console stream metadata is invalid", false))
		return
	}
	driver, ok := server.driver.(consoleDriver)
	if !ok {
		_ = nodeproto.WriteFrame(connection, errorResponse(open, "capability_missing", "Console is unavailable", false))
		return
	}
	backend, metadata, err := driver.OpenConsole(ctx, request)
	if err != nil {
		code, retryable := "provider_unavailable", true
		switch {
		case errors.Is(err, provider.ErrSerialConsoleBusy):
			_ = nodeproto.WriteFrame(connection, errorResponse(open, "serial_console_busy", "Serial console is already in use", true))
			return
		case errors.Is(err, provider.ErrSerialConsoleUnavailable):
			_ = nodeproto.WriteFrame(connection, errorResponse(open, "serial_console_unavailable", "Serial console could not be opened", false))
			return
		case errors.Is(err, provider.ErrOwnershipConflict):
			code, retryable = "ownership_conflict", false
		case errors.Is(err, provider.ErrInvalidTarget):
			code, retryable = "invalid_request", false
		case errors.Is(err, provider.ErrCapabilityMissing):
			code, retryable = "capability_missing", false
		}
		_ = nodeproto.WriteFrame(connection, errorResponse(open, code, "Console could not be opened", retryable))
		return
	}
	defer backend.Close()
	// The protocol connection's deadline cannot interrupt a blocked VNC write.
	// Both halves of the relay belong to this RPC lifetime.
	stopBackend := context.AfterFunc(ctx, func() { _ = backend.Close() })
	defer stopBackend()
	metadataRaw, err := json.Marshal(metadata)
	if err != nil || len(metadataRaw) > int(spec.MaximumPayload) {
		_ = nodeproto.WriteFrame(connection, errorResponse(open, "internal_error", "Console metadata could not be encoded", false))
		return
	}
	responseOpen := nodeproto.Frame{Header: nodeproto.Header{
		Protocol: open.Header.Protocol, Kind: nodeproto.FrameStreamOpen,
		RequestID: open.Header.RequestID, OperationID: open.Header.OperationID,
		Method: open.Header.Method, Deadline: open.Header.Deadline,
		StreamID: open.Header.StreamID, StreamRole: nodeproto.StreamRoleResponse,
		TotalSize: spec.MaximumStream,
	}, Payload: metadataRaw}
	if err := nodeproto.WriteFrame(connection, responseOpen); err != nil {
		return
	}

	inputDone := make(chan error, 1)
	go func() {
		inputDone <- readConsoleInput(connection, backend, input)
		_ = backend.Close()
	}()

	digest := sha256.New()
	buffer := make([]byte, consoleChunkSize)
	var sequence, sent uint64
	for {
		count, readErr := backend.Read(buffer)
		if count > 0 {
			sent += uint64(count)
			if sent > spec.MaximumStream {
				_ = nodeproto.WriteFrame(connection, errorResponse(open, "stream_limit_exceeded", "Console output exceeded its lifetime limit", false))
				return
			}
			chunk := buffer[:count]
			chunkDigest := sha256.Sum256(chunk)
			frame := nodeproto.Frame{Header: nodeproto.Header{
				Protocol: responseOpen.Header.Protocol, Kind: nodeproto.FrameStreamChunk,
				RequestID: responseOpen.Header.RequestID, OperationID: responseOpen.Header.OperationID,
				Method: responseOpen.Header.Method, Deadline: responseOpen.Header.Deadline,
				StreamID: responseOpen.Header.StreamID, StreamRole: nodeproto.StreamRoleResponse,
				Sequence: sequence, ChunkDigest: "sha256:" + hex.EncodeToString(chunkDigest[:]),
			}, Payload: chunk}
			if err := nodeproto.WriteFrame(connection, frame); err != nil {
				return
			}
			_, _ = digest.Write(chunk)
			sequence++
		}
		if readErr != nil {
			inputErr := takeConsoleInputError(inputDone)
			if inputErr != nil && !errors.Is(inputErr, io.EOF) && !errors.Is(inputErr, context.Canceled) {
				_ = nodeproto.WriteFrame(connection, errorResponse(open, "invalid_request", "Console input stream is invalid", false))
				return
			}
			if request.Serial && ctx.Err() == nil && inputErr == nil && !errors.Is(readErr, io.EOF) {
				_ = nodeproto.WriteFrame(connection, errorResponse(open, "serial_console_unavailable", "Serial console was interrupted", true))
				return
			}
			_ = nodeproto.WriteFrame(connection, nodeproto.Frame{Header: nodeproto.Header{
				Protocol: responseOpen.Header.Protocol, Kind: nodeproto.FrameStreamClose,
				RequestID: responseOpen.Header.RequestID, OperationID: responseOpen.Header.OperationID,
				Method: responseOpen.Header.Method, Deadline: responseOpen.Header.Deadline,
				StreamID: responseOpen.Header.StreamID, StreamRole: nodeproto.StreamRoleResponse,
				Sequence: sequence, FinalDigest: "sha256:" + hex.EncodeToString(digest.Sum(nil)),
			}})
			return
		}
	}
}

func readConsoleInput(connection net.Conn, backend net.Conn, validator *nodeproto.StreamValidator) error {
	for {
		frame, err := nodeproto.ReadFrame(connection)
		if err != nil {
			return err
		}
		switch frame.Header.Kind {
		case nodeproto.FrameStreamChunk:
			if err := validator.Accept(frame); err != nil {
				return err
			}
			if err := writeAll(backend, frame.Payload); err != nil {
				return err
			}
		case nodeproto.FrameStreamClose:
			if err := validator.Close(frame); err != nil {
				return err
			}
			return io.EOF
		case nodeproto.FrameCancel:
			if err := validator.Cancel(frame); err != nil {
				return err
			}
			return context.Canceled
		default:
			return fmt.Errorf("unexpected Console stream frame")
		}
	}
}

func writeAll(writer io.Writer, payload []byte) error {
	for len(payload) > 0 {
		written, err := writer.Write(payload)
		if err != nil {
			return err
		}
		if written <= 0 || written > len(payload) {
			return io.ErrShortWrite
		}
		payload = payload[written:]
	}
	return nil
}

func takeConsoleInputError(done <-chan error) error {
	select {
	case err := <-done:
		return err
	default:
		return nil
	}
}
