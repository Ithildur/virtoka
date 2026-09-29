package native

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/Ithildur/virtoka/internal/node/provider"
	libvirt "github.com/digitalocean/go-libvirt"
	"github.com/digitalocean/go-libvirt/socket"
)

// The libvirt streaming wrapper returns only after the stream ends. A console
// consumes the initial RPC reply separately so it can acknowledge an idle guest.
const (
	serialProgram        = 0x20008086
	serialVersion        = 1
	serialConnectOpen    = 1
	serialAuthList       = 66
	serialAuthPolkit     = 70
	serialDomainOpen     = 201
	serialAuthNoneType   = 0
	serialAuthPolkitType = 2
	serialHeaderSize     = 28
	serialMaxFrameSize   = 32<<20 + 4
	serialMaxWriteChunk  = 64 << 10
)

func (backend *LibvirtBackend) openSerialConsole(ctx context.Context, ref DomainRef) (net.Conn, error) {
	uuid, err := parseUUID(ref.UUID)
	if err != nil {
		return nil, provider.ErrInvalidTarget
	}
	opening, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	connection, err := backend.dial(opening)
	if err != nil {
		return nil, errors.Join(provider.ErrSerialConsoleUnavailable, err)
	}
	stop := context.AfterFunc(opening, func() { _ = connection.Close() })
	console := &serialConsole{Conn: connection}
	err = console.open(ref.Name, uuid)
	confirmed := stop()
	if err != nil || !confirmed {
		_ = connection.Close()
		if remote, ok := errors.AsType[libvirt.Error](err); ok &&
			remote.Code == uint32(libvirt.ErrOperationFailed) && strings.Contains(remote.Message, "Active console session exists") {
			return nil, provider.ErrSerialConsoleBusy
		}
		return nil, errors.Join(provider.ErrSerialConsoleUnavailable, err, opening.Err())
	}
	return console, nil
}

type serialFrameHeader struct {
	length, program, version, procedure, kind, serial, status uint32
}

type serialConsole struct {
	net.Conn
	serial uint32
	readMu sync.Mutex
	data   []byte
}

func (console *serialConsole) open(name string, uuid libvirt.UUID) error {
	if err := console.authenticate(); err != nil {
		return err
	}
	args := appendSerialString(binary.BigEndian.AppendUint32(nil, 1), string(libvirt.QEMUSystem))
	if _, err := console.call(serialConnectOpen, binary.BigEndian.AppendUint32(args, 0)); err != nil {
		return err
	}
	args = appendSerialString(nil, name)
	args = append(args, uuid[:]...)
	args = binary.BigEndian.AppendUint32(args, ^uint32(0)) // Domain ID is resolved by UUID.
	args = binary.BigEndian.AppendUint32(args, 0)          // Use the default console.
	_, err := console.call(serialDomainOpen, binary.BigEndian.AppendUint32(args, uint32(libvirt.DomainConsoleSafe)))
	return err
}

func (console *serialConsole) authenticate() error {
	methods, err := console.call(serialAuthList, nil)
	if err != nil {
		return err
	}
	if len(methods) < 4 || len(methods)%4 != 0 || binary.BigEndian.Uint32(methods) != uint32(len(methods)/4-1) {
		return fmt.Errorf("invalid libvirt authentication reply")
	}
	for method := range slices.Chunk(methods[4:], 4) {
		switch binary.BigEndian.Uint32(method) {
		case serialAuthNoneType:
			return nil
		case serialAuthPolkitType:
			_, err := console.call(serialAuthPolkit, nil)
			return err
		}
	}
	return fmt.Errorf("no supported local libvirt console authentication")
}

func appendSerialString(buffer []byte, value string) []byte {
	buffer = binary.BigEndian.AppendUint32(buffer, uint32(len(value)))
	buffer = append(buffer, value...)
	return append(buffer, make([]byte, -len(value)&3)...)
}

func (console *serialConsole) call(procedure uint32, args []byte) ([]byte, error) {
	console.serial++
	if err := console.send(procedure, socket.Call, socket.StatusOK, args); err != nil {
		return nil, err
	}
	status, payload, err := console.receive(procedure, socket.Reply)
	if err == nil && status != socket.StatusOK {
		err = fmt.Errorf("unexpected libvirt console reply status %d", status)
	}
	return payload, err
}

func (console *serialConsole) send(procedure, kind, status uint32, payload []byte) error {
	length := serialHeaderSize + len(payload)
	frame := make([]byte, 0, length)
	for _, field := range []uint32{uint32(length), serialProgram, serialVersion, procedure, kind, console.serial, status} {
		frame = binary.BigEndian.AppendUint32(frame, field)
	}
	frame = append(frame, payload...)
	n, err := console.Conn.Write(frame)
	if err == nil && n != length {
		err = io.ErrShortWrite
	}
	return err
}

func (console *serialConsole) receive(procedure, kind uint32) (uint32, []byte, error) {
	var raw [serialHeaderSize]byte
	if _, err := io.ReadFull(console.Conn, raw[:]); err != nil {
		if errors.Is(err, io.EOF) {
			err = io.ErrUnexpectedEOF
		}
		return 0, nil, err
	}
	read := binary.BigEndian.Uint32
	header := serialFrameHeader{read(raw[:4]), read(raw[4:8]), read(raw[8:12]), read(raw[12:16]),
		read(raw[16:20]), read(raw[20:24]), read(raw[24:28])}
	if header.program != serialProgram || header.version != serialVersion || header.procedure != procedure ||
		header.kind != kind || header.serial != console.serial || header.length < serialHeaderSize || header.length > serialMaxFrameSize {
		return 0, nil, fmt.Errorf("invalid libvirt console packet")
	}
	payload := make([]byte, header.length-serialHeaderSize)
	if _, err := io.ReadFull(console.Conn, payload); err != nil {
		if errors.Is(err, io.EOF) {
			err = io.ErrUnexpectedEOF
		}
		return 0, nil, err
	}
	if header.status == socket.StatusError {
		return 0, nil, serialReplyError(payload)
	}
	return header.status, payload, nil
}

func serialReplyError(payload []byte) error {
	// remote_error starts with the code, subsystem and an optional XDR string.
	if len(payload) < 12 {
		return fmt.Errorf("invalid libvirt console error")
	}
	result := libvirt.Error{Code: binary.BigEndian.Uint32(payload), Message: "libvirt console operation failed"}
	if binary.BigEndian.Uint32(payload[8:]) == 1 && len(payload) >= 16 {
		size := binary.BigEndian.Uint32(payload[12:])
		if size <= uint32(len(payload)-16) {
			result.Message = string(payload[16 : 16+size])
		}
	}
	return result
}

func (console *serialConsole) Read(buffer []byte) (int, error) {
	console.readMu.Lock()
	defer console.readMu.Unlock()
	if len(buffer) == 0 {
		return 0, nil
	}
	if len(console.data) == 0 {
		status, data, err := console.receive(serialDomainOpen, socket.Stream)
		if err != nil {
			return 0, err
		}
		if status == socket.StatusOK || status == socket.StatusContinue && len(data) == 0 {
			return 0, io.EOF
		}
		if status != socket.StatusContinue {
			return 0, fmt.Errorf("unexpected libvirt console stream status %d", status)
		}
		console.data = data
	}
	count := copy(buffer, console.data)
	console.data = console.data[count:]
	return count, nil
}

func (console *serialConsole) Write(buffer []byte) (int, error) {
	written := 0
	for chunk := range slices.Chunk(buffer, serialMaxWriteChunk) {
		if err := console.send(serialDomainOpen, socket.Stream, socket.StatusContinue, chunk); err != nil {
			return written, err
		}
		written += len(chunk)
	}
	return written, nil
}
