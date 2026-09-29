// Package systemdnotify sends readiness facts to the service manager without
// making application startup depend on a systemd-specific library.
package systemdnotify

import (
	"fmt"
	"net"
	"os"
	"strings"
)

// Ready marks the current service ready. Outside systemd it is a no-op.
func Ready(status string) error {
	path := os.Getenv("NOTIFY_SOCKET")
	if path == "" {
		return nil
	}
	if strings.ContainsAny(status, "\r\n") {
		return fmt.Errorf("systemd readiness status is invalid")
	}
	if path[0] == '@' {
		path = "\x00" + path[1:]
	}
	connection, err := net.DialUnix("unixgram", nil, &net.UnixAddr{Name: path, Net: "unixgram"})
	if err != nil {
		return fmt.Errorf("connect systemd notification socket: %w", err)
	}
	defer connection.Close()
	if _, err := connection.Write([]byte("READY=1\nSTATUS=" + status)); err != nil {
		return fmt.Errorf("notify systemd readiness: %w", err)
	}
	return nil
}
