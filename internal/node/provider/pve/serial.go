package pve

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"time"

	"github.com/Ithildur/virtoka/internal/node/provider"
	"github.com/Ithildur/virtoka/internal/nodeproto"
)

const (
	serialDevice = "serial0"
	serialSocket = "socket"
)

func (driver *Driver) openSerialConsole(ctx context.Context, base string,
	request nodeproto.ConsoleOpenRequest) (net.Conn, nodeproto.ConsoleOpenResponse, error) {
	path := base + "/termproxy"
	if err := driver.requireSchema(ctx, "create", path); err != nil {
		return nil, nodeproto.ConsoleOpenResponse{}, provider.ErrCapabilityMissing
	}
	config, err := driver.readGuestConfig(ctx, base+"/config", "--current", "1")
	if err != nil {
		return nil, nodeproto.ConsoleOpenResponse{}, errors.Join(provider.ErrSerialConsoleUnavailable, err)
	}
	serial, _ := config.stringField(serialDevice)
	if serial != serialSocket {
		return nil, nodeproto.ConsoleOpenResponse{}, provider.ErrSerialConsoleUnavailable
	}
	raw, err := driver.run(ctx, []string{
		"create", path, "--serial", serialDevice, "--output-format", "json",
	}, nil)
	if err != nil {
		return nil, nodeproto.ConsoleOpenResponse{}, errors.Join(provider.ErrSerialConsoleUnavailable, err)
	}
	var proxy struct {
		Port   pveUint `json:"port"`
		User   string  `json:"user"`
		Ticket string  `json:"ticket"`
	}
	if err := decodeData(raw, &proxy); err != nil || proxy.Port < 5900 || proxy.Port > 5999 ||
		proxy.User == "" || len(proxy.User) > 128 || strings.ContainsAny(proxy.User, ":\x00\r\n") ||
		proxy.Ticket == "" || len(proxy.Ticket) > 1024 || strings.ContainsAny(proxy.Ticket, "\x00\r\n") {
		return nil, nodeproto.ConsoleOpenResponse{}, provider.ErrSerialConsoleUnavailable
	}

	opening, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	connection, err := driver.dial(opening, "tcp", net.JoinHostPort("localhost", strconv.Itoa(int(proxy.Port))))
	if err != nil {
		return nil, nodeproto.ConsoleOpenResponse{}, errors.Join(provider.ErrSerialConsoleUnavailable, err)
	}
	stop := context.AfterFunc(opening, func() { _ = connection.Close() })
	err = authenticateSerialProxy(connection, proxy.User, proxy.Ticket)
	if confirmed := stop(); err != nil || !confirmed {
		_ = connection.Close()
		return nil, nodeproto.ConsoleOpenResponse{}, errors.Join(provider.ErrSerialConsoleUnavailable, err, opening.Err())
	}
	return &serialProxyConn{Conn: connection}, nodeproto.ConsoleOpenResponse{
		Target: request.Target, BindingGeneration: request.BindingGeneration, Serial: true,
	}, nil
}

func authenticateSerialProxy(connection net.Conn, user, ticket string) error {
	if _, err := fmt.Fprintf(connection, "%s:%s\n", user, ticket); err != nil {
		return err
	}
	var reply [2]byte
	if _, err := io.ReadFull(connection, reply[:]); err != nil {
		return err
	}
	if string(reply[:]) != "OK" {
		return fmt.Errorf("PVE serial proxy refused authentication")
	}
	return nil
}

// serialProxyConn forwards raw terminal output and frames input for termproxy.
type serialProxyConn struct{ net.Conn }

func (connection *serialProxyConn) Write(input []byte) (int, error) {
	if len(input) == 0 {
		return 0, nil
	}
	header := strconv.AppendInt([]byte("0:"), int64(len(input)), 10)
	header = append(header, ':')
	buffers := net.Buffers{header, input}
	written, err := buffers.WriteTo(connection.Conn)
	return max(0, int(written)-len(header)), err
}
