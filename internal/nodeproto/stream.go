package nodeproto

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"hash"
	"time"
)

// StreamValidator enforces sequence, declared size, and final digest for one stream.
type StreamValidator struct {
	requestID string
	streamID  string
	protocol  Protocol
	method    Method
	operation string
	role      StreamRole
	deadline  time.Time
	totalSize uint64
	exactSize bool
	next      uint64
	received  uint64
	digest    hash.Hash
	closed    bool
}

// OpenStream validates an opening frame and creates its bounded state machine.
func OpenStream(frame Frame) (*StreamValidator, error) {
	if frame.Header.Kind != FrameStreamOpen {
		return nil, fmt.Errorf("stream must start with stream_open")
	}
	if err := frame.Validate(); err != nil {
		return nil, err
	}
	if frame.Header.TotalSize == 0 {
		return nil, fmt.Errorf("data stream must declare a positive size")
	}
	spec, _ := LookupMethod(frame.Header.Protocol, frame.Header.Method)
	return &StreamValidator{
		requestID: frame.Header.RequestID, streamID: frame.Header.StreamID,
		protocol: frame.Header.Protocol, method: frame.Header.Method,
		operation: frame.Header.OperationID, role: frame.Header.StreamRole, deadline: frame.Header.Deadline,
		totalSize: frame.Header.TotalSize, exactSize: spec.Stream != StreamBidirectional, digest: sha256.New(),
	}, nil
}

// Accept advances exactly one ordered chunk.
func (stream *StreamValidator) Accept(frame Frame) error {
	if stream.closed || frame.Header.Kind != FrameStreamChunk || !stream.matches(frame.Header) {
		return fmt.Errorf("stream chunk identity or sequence is invalid")
	}
	if err := frame.Validate(); err != nil {
		return err
	}
	if uint64(len(frame.Payload)) > stream.totalSize-stream.received {
		return fmt.Errorf("stream exceeds its declared size")
	}
	_, _ = stream.digest.Write(frame.Payload)
	stream.received += uint64(len(frame.Payload))
	stream.next++
	return nil
}

// Close accepts the exact final size and full-stream digest once.
func (stream *StreamValidator) Close(frame Frame) error {
	if stream.closed || frame.Header.Kind != FrameStreamClose || !stream.matches(frame.Header) {
		return fmt.Errorf("stream close identity or sequence is invalid")
	}
	if err := frame.Validate(); err != nil {
		return err
	}
	if stream.exactSize && stream.received != stream.totalSize {
		return fmt.Errorf("stream ended at %d bytes, expected %d", stream.received, stream.totalSize)
	}
	expected := "sha256:" + hex.EncodeToString(stream.digest.Sum(nil))
	if frame.Header.FinalDigest != expected {
		return fmt.Errorf("stream final digest does not match")
	}
	stream.closed = true
	return nil
}

// Cancel accepts cancellation only at the next sequence of this exact stream.
func (stream *StreamValidator) Cancel(frame Frame) error {
	if stream.closed || frame.Header.Kind != FrameCancel || !stream.matches(frame.Header) {
		return fmt.Errorf("stream cancellation identity or sequence is invalid")
	}
	if err := frame.Validate(); err != nil {
		return err
	}
	stream.closed = true
	return nil
}

func (stream *StreamValidator) matches(header Header) bool {
	return header.RequestID == stream.requestID && header.StreamID == stream.streamID &&
		header.Protocol == stream.protocol && header.Method == stream.method &&
		header.StreamRole == stream.role && header.OperationID == stream.operation &&
		header.Deadline.Equal(stream.deadline) && header.Sequence == stream.next
}
