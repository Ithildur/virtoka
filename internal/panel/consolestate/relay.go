package consolestate

import (
	"context"
	"errors"
	"fmt"
	"io"
	"sync/atomic"
	"time"

	"github.com/Ithildur/virtoka/internal/panel/control"
	"github.com/coder/websocket"
)

const (
	idleTimeout    = 5 * time.Minute
	policyInterval = 5 * time.Second
)

// Relay forwards binary WebSocket data without inspecting RFB authentication.
// Its lifetime includes both streams and periodic access-policy checks.
func Relay(parent context.Context, connection *websocket.Conn, service *control.ConsoleService, lease control.ConsoleLease) bool {
	connection.SetReadLimit(256 << 10)
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	lastActivity := atomic.Int64{}
	lastActivity.Store(time.Now().UnixNano())
	errorsFound := make(chan error, 2)
	go func() {
		for {
			kind, payload, err := connection.Read(ctx)
			if err != nil {
				errorsFound <- err
				return
			}
			if kind != websocket.MessageBinary {
				errorsFound <- fmt.Errorf("Console accepts binary WebSocket messages only")
				return
			}
			lastActivity.Store(time.Now().UnixNano())
			if err := lease.Relay.Send(payload); err != nil {
				errorsFound <- err
				return
			}
		}
	}()
	go func() {
		for {
			payload, err := lease.Relay.Receive()
			if err != nil {
				errorsFound <- err
				return
			}
			lastActivity.Store(time.Now().UnixNano())
			if err := connection.Write(ctx, websocket.MessageBinary, payload); err != nil {
				errorsFound <- err
				return
			}
		}
	}()
	ticker := time.NewTicker(policyInterval)
	defer ticker.Stop()
	for {
		select {
		case err := <-errorsFound:
			status := websocket.CloseStatus(err)
			// Both browser consoles can send a close frame without a status code.
			clean := errors.Is(err, io.EOF) || status == websocket.StatusNormalClosure ||
				status == websocket.StatusGoingAway || status == websocket.StatusNoStatusRcvd
			if clean {
				_ = lease.Relay.Close()
				_ = connection.Close(websocket.StatusNormalClosure, "Console closed")
			} else {
				_ = lease.Relay.Cancel()
				_ = connection.Close(websocket.StatusInternalError, "Console relay ended")
			}
			return clean
		case <-ticker.C:
			last := time.Unix(0, lastActivity.Load())
			checkContext, checkCancel := context.WithTimeout(ctx, 2*time.Second)
			authorized := service.StillAuthorized(checkContext, lease)
			checkCancel()
			if time.Since(last) >= idleTimeout || !authorized {
				_ = lease.Relay.Cancel()
				_ = connection.Close(websocket.StatusPolicyViolation, "Console authorization or idle limit ended")
				return false
			}
		case <-ctx.Done():
			_ = lease.Relay.Cancel()
			connection.CloseNow()
			return false
		}
	}
}
