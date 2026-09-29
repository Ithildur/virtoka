package nodeproto

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"regexp"
	"strings"
	"time"
)

const (
	maximumHeaderBytes = 64 << 10
	maximumChunkBytes  = 16 << 20
)

var frameTokenPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,160}$`)

// FrameKind distinguishes unary control from method-scoped streams.
type FrameKind string

const (
	FrameUnaryRequest  FrameKind = "unary_request"
	FrameUnaryResponse FrameKind = "unary_response"
	FrameStreamOpen    FrameKind = "stream_open"
	FrameStreamChunk   FrameKind = "stream_chunk"
	FrameStreamClose   FrameKind = "stream_close"
	FrameCancel        FrameKind = "cancel"
)

// StreamRole identifies which direction owns one stream state machine.
type StreamRole string

const (
	StreamRoleRequest  StreamRole = "request"
	StreamRoleResponse StreamRole = "response"
)

// Error is a bounded, structured Node failure without backend raw output.
type Error struct {
	Code      string            `json:"code"`
	Message   string            `json:"message"`
	Retryable bool              `json:"retryable"`
	Details   map[string]string `json:"details,omitempty"`
}

// Header is the authenticated framing metadata. Payload bytes follow separately.
type Header struct {
	Protocol    Protocol   `json:"protocol"`
	Kind        FrameKind  `json:"kind"`
	RequestID   string     `json:"request_id"`
	OperationID string     `json:"operation_id,omitempty"`
	Method      Method     `json:"method"`
	Deadline    time.Time  `json:"deadline"`
	LeaseID     string     `json:"lease_id,omitempty"`
	LeaseToken  string     `json:"lease_token,omitempty"`
	StreamID    string     `json:"stream_id,omitempty"`
	StreamRole  StreamRole `json:"stream_role,omitempty"`
	Sequence    uint64     `json:"sequence,omitempty"`
	TotalSize   uint64     `json:"total_size,omitempty"`
	ChunkDigest string     `json:"chunk_digest,omitempty"`
	FinalDigest string     `json:"final_digest,omitempty"`
	Error       *Error     `json:"error,omitempty"`
}

// Frame carries one bounded header and method-scoped payload.
type Frame struct {
	Header  Header
	Payload []byte
}

// ReadFrame decodes one length-prefixed frame without allocating from untrusted sizes first.
func ReadFrame(reader io.Reader) (Frame, error) {
	var lengths [8]byte
	if _, err := io.ReadFull(reader, lengths[:]); err != nil {
		return Frame{}, err
	}
	headerSize := binary.BigEndian.Uint32(lengths[:4])
	payloadSize := binary.BigEndian.Uint32(lengths[4:])
	if headerSize == 0 || headerSize > maximumHeaderBytes {
		return Frame{}, fmt.Errorf("frame size is outside protocol limits")
	}
	headerRaw := make([]byte, headerSize)
	if _, err := io.ReadFull(reader, headerRaw); err != nil {
		return Frame{}, err
	}
	decoder := json.NewDecoder(strings.NewReader(string(headerRaw)))
	decoder.DisallowUnknownFields()
	var header Header
	if err := decoder.Decode(&header); err != nil {
		return Frame{}, fmt.Errorf("decode frame header: %w", err)
	}
	if decoder.Decode(&struct{}{}) != io.EOF {
		return Frame{}, fmt.Errorf("frame header contains trailing data")
	}
	spec, exists := LookupMethod(header.Protocol, header.Method)
	if !exists {
		return Frame{}, fmt.Errorf("method %q is not registered in protocol %q", header.Method, header.Protocol)
	}
	maximumPayload := spec.MaximumPayload
	if header.Kind == FrameStreamChunk {
		maximumPayload = maximumChunkBytes
	}
	if payloadSize > maximumPayload {
		return Frame{}, fmt.Errorf("frame payload exceeds its limit")
	}
	payload := make([]byte, payloadSize)
	if _, err := io.ReadFull(reader, payload); err != nil {
		return Frame{}, err
	}
	frame := Frame{Header: header, Payload: payload}
	if err := frame.Validate(); err != nil {
		return Frame{}, err
	}
	return frame, nil
}

// WriteFrame validates and writes one frame with explicit lengths.
func WriteFrame(writer io.Writer, frame Frame) error {
	if err := frame.Validate(); err != nil {
		return err
	}
	headerRaw, err := json.Marshal(frame.Header)
	if err != nil {
		return fmt.Errorf("encode frame header: %w", err)
	}
	if len(headerRaw) > maximumHeaderBytes {
		return fmt.Errorf("encoded frame exceeds protocol limits")
	}
	var lengths [8]byte
	binary.BigEndian.PutUint32(lengths[:4], uint32(len(headerRaw)))
	binary.BigEndian.PutUint32(lengths[4:], uint32(len(frame.Payload)))
	for _, part := range [][]byte{lengths[:], headerRaw, frame.Payload} {
		for len(part) != 0 {
			written, err := writer.Write(part)
			if err != nil {
				return err
			}
			if written <= 0 || written > len(part) {
				return io.ErrShortWrite
			}
			part = part[written:]
		}
	}
	return nil
}

// Validate rejects generic methods, malformed stream metadata, oversized payloads, and missing deadlines.
func (frame Frame) Validate() error {
	header := frame.Header
	if !frameTokenPattern.MatchString(header.RequestID) || len(header.RequestID) > 128 ||
		header.OperationID != "" && !frameTokenPattern.MatchString(header.OperationID) ||
		header.Method == "" || header.Deadline.IsZero() {
		return fmt.Errorf("frame request identity, method, and deadline are required")
	}
	spec, exists := LookupMethod(header.Protocol, header.Method)
	if !exists {
		return fmt.Errorf("method %q is not registered in protocol %q", header.Method, header.Protocol)
	}
	if len(frame.Payload) > int(spec.MaximumPayload) && header.Kind != FrameStreamChunk {
		return fmt.Errorf("method payload exceeds its limit")
	}
	switch header.Kind {
	case FrameUnaryRequest, FrameUnaryResponse:
		if header.StreamID != "" || header.StreamRole != "" || header.Sequence != 0 || header.TotalSize != 0 || header.ChunkDigest != "" || header.FinalDigest != "" {
			return fmt.Errorf("unary frame contains stream metadata")
		}
		if header.Kind == FrameUnaryRequest && header.Error != nil {
			return fmt.Errorf("unary request contains an error")
		}
	case FrameStreamOpen:
		if spec.Stream == StreamNone || !frameTokenPattern.MatchString(header.StreamID) || header.Sequence != 0 ||
			header.ChunkDigest != "" || header.FinalDigest != "" ||
			(header.StreamRole != StreamRoleRequest && header.StreamRole != StreamRoleResponse) ||
			header.TotalSize > spec.MaximumStream ||
			!validStreamOpenSize(spec.Stream, header.StreamRole, header.TotalSize) {
			return fmt.Errorf("stream open metadata is invalid")
		}
	case FrameStreamChunk:
		if spec.Stream == StreamNone || !frameTokenPattern.MatchString(header.StreamID) ||
			(header.StreamRole != StreamRoleRequest && header.StreamRole != StreamRoleResponse) || len(frame.Payload) == 0 ||
			len(frame.Payload) > maximumChunkBytes || header.TotalSize != 0 || header.FinalDigest != "" ||
			!validSHA256(header.ChunkDigest) || header.Error != nil {
			return fmt.Errorf("stream chunk metadata is invalid")
		}
		digest := sha256.Sum256(frame.Payload)
		if header.ChunkDigest != "sha256:"+hex.EncodeToString(digest[:]) {
			return fmt.Errorf("stream chunk digest does not match payload")
		}
	case FrameStreamClose:
		if spec.Stream == StreamNone || !frameTokenPattern.MatchString(header.StreamID) ||
			(header.StreamRole != StreamRoleRequest && header.StreamRole != StreamRoleResponse) || header.TotalSize != 0 ||
			header.ChunkDigest != "" || !validSHA256(header.FinalDigest) || len(frame.Payload) != 0 || header.Error != nil {
			return fmt.Errorf("stream close metadata is invalid")
		}
	case FrameCancel:
		if spec.Stream == StreamNone || !frameTokenPattern.MatchString(header.StreamID) ||
			(header.StreamRole != StreamRoleRequest && header.StreamRole != StreamRoleResponse) || len(frame.Payload) != 0 ||
			header.TotalSize != 0 || header.ChunkDigest != "" || header.FinalDigest != "" || header.Error != nil {
			return fmt.Errorf("stream cancellation metadata is invalid")
		}
	default:
		return fmt.Errorf("frame kind is invalid")
	}
	if header.Error != nil {
		if header.Kind != FrameUnaryResponse || header.Error.Code == "" || len(header.Error.Code) > 64 ||
			len(header.Error.Message) > 512 || len(header.Error.Details) > 16 {
			return fmt.Errorf("structured error is invalid")
		}
		for key, value := range header.Error.Details {
			if !frameTokenPattern.MatchString(key) || len(key) > 64 || len(value) > 256 || strings.ContainsAny(value, "\x00\r\n") {
				return fmt.Errorf("structured error details are invalid")
			}
		}
	}
	requestStart := header.Kind == FrameUnaryRequest ||
		header.Kind == FrameStreamOpen && header.StreamRole == StreamRoleRequest
	if spec.Privileged && requestStart {
		if !frameTokenPattern.MatchString(header.LeaseID) || len(header.LeaseToken) < 32 || len(header.LeaseToken) > 256 {
			return fmt.Errorf("privileged request is missing its controller lease")
		}
	} else if header.LeaseID != "" || header.LeaseToken != "" {
		return fmt.Errorf("frame contains a controller lease outside the privileged request boundary")
	}
	return nil
}

func validStreamOpenSize(direction StreamDirection, role StreamRole, size uint64) bool {
	switch direction {
	case StreamManagerToNode:
		return role == StreamRoleRequest && size > 0
	case StreamNodeToManager:
		return role == StreamRoleRequest && size == 0 || role == StreamRoleResponse && size > 0
	case StreamBidirectional:
		// Interactive streams declare an independent lifetime byte ceiling in
		// each direction. The closing digest authenticates the actual prefix;
		// unlike finite artifact streams, the ceiling need not be exhausted.
		return size > 0
	default:
		return false
	}
}

func validSHA256(value string) bool {
	if !strings.HasPrefix(value, "sha256:") || len(value) != 71 {
		return false
	}
	_, err := hex.DecodeString(strings.TrimPrefix(value, "sha256:"))
	return err == nil
}
