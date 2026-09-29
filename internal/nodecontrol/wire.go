// Package nodecontrol owns the authenticated, Node-initiated gRPC transport.
// Business payloads remain nodeproto frames; this package only multiplexes
// bounded logical RPC connections over a small number of long-lived lanes.
package nodecontrol

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"regexp"
)

const (
	wireVersion        = 1
	maximumWirePayload = 1 << 20
	maximumHelloBytes  = 4 << 10
)

// Lane isolates control work from streams whose flow control can legitimately
// block for longer periods.
type Lane string

const (
	LaneControl Lane = "control"
	LaneMeter   Lane = "meter"
	LaneConsole Lane = "console"
	LaneRelease Lane = "release"
)

var (
	installationPattern = regexp.MustCompile(`^installation_[0-9a-f]{32}$`)
	fingerprintPattern  = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)
)

func (lane Lane) valid() bool {
	switch lane {
	case LaneControl, LaneMeter, LaneConsole, LaneRelease:
		return true
	default:
		return false
	}
}

type messageKind byte

const (
	messageHello messageKind = iota + 1
	messageHelloAccepted
	messageOpen
	messageData
	messageClose
)

type hello struct {
	Version        uint8  `json:"version"`
	HostID         int64  `json:"host_id"`
	InstallationID string `json:"installation_id"`
	Lane           Lane   `json:"lane"`
}

func (value hello) validate() error {
	if value.Version != wireVersion || value.HostID <= 0 ||
		!installationPattern.MatchString(value.InstallationID) || !value.Lane.valid() {
		return fmt.Errorf("control session hello is invalid")
	}
	return nil
}

type envelope struct {
	kind    messageKind
	channel uint64
	payload []byte
}

func helloEnvelope(value hello) (envelope, error) {
	if err := value.validate(); err != nil {
		return envelope{}, err
	}
	payload, err := json.Marshal(value)
	if err != nil || len(payload) > maximumHelloBytes {
		return envelope{}, fmt.Errorf("encode control session hello")
	}
	return envelope{kind: messageHello, payload: payload}, nil
}

func parseHello(value envelope) (hello, error) {
	if value.kind != messageHello || value.channel != 0 || len(value.payload) == 0 || len(value.payload) > maximumHelloBytes {
		return hello{}, fmt.Errorf("control session must start with hello")
	}
	decoder := json.NewDecoder(bytes.NewReader(value.payload))
	decoder.DisallowUnknownFields()
	var result hello
	if err := decoder.Decode(&result); err != nil {
		return hello{}, fmt.Errorf("decode control session hello")
	}
	if err := decoder.Decode(&struct{}{}); err != io.EOF {
		return hello{}, fmt.Errorf("control session hello has trailing data")
	}
	if err := result.validate(); err != nil {
		return hello{}, err
	}
	return result, nil
}

func (value envelope) validate() error {
	if value.kind < messageHello || value.kind > messageClose || len(value.payload) > maximumWirePayload {
		return fmt.Errorf("control envelope is invalid")
	}
	if value.kind == messageHello || value.kind == messageHelloAccepted {
		if value.channel != 0 {
			return fmt.Errorf("session envelope cannot address a channel")
		}
	} else if value.channel == 0 {
		return fmt.Errorf("channel envelope is missing its identity")
	}
	if value.kind != messageData && value.kind != messageHello && len(value.payload) != 0 {
		return fmt.Errorf("control envelope kind cannot carry payload")
	}
	return nil
}

func marshalEnvelope(value envelope) ([]byte, error) {
	if err := value.validate(); err != nil {
		return nil, err
	}
	raw := make([]byte, 10+len(value.payload))
	raw[0] = wireVersion
	raw[1] = byte(value.kind)
	binary.BigEndian.PutUint64(raw[2:10], value.channel)
	copy(raw[10:], value.payload)
	return raw, nil
}

func unmarshalEnvelope(raw []byte) (envelope, error) {
	if len(raw) < 10 || len(raw)-10 > maximumWirePayload || raw[0] != wireVersion {
		return envelope{}, fmt.Errorf("control envelope size or version is invalid")
	}
	value := envelope{
		kind:    messageKind(raw[1]),
		channel: binary.BigEndian.Uint64(raw[2:10]),
		payload: bytes.Clone(raw[10:]),
	}
	if err := value.validate(); err != nil {
		return envelope{}, err
	}
	return value, nil
}
