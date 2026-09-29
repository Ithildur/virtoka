package nodecontrol

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"sync"
	"sync/atomic"
)

const (
	channelReadSize = 64 << 10
	sendQueue       = 128
)

type messageStream interface {
	SendMsg(any) error
	RecvMsg(any) error
	Context() context.Context
}

type logicalChannel struct {
	connection net.Conn
	done       chan struct{}
	closeOnce  sync.Once
}

func newLogicalChannel(connection net.Conn) *logicalChannel {
	channel := &logicalChannel{
		connection: connection,
		done:       make(chan struct{}),
	}
	return channel
}

// deliver is called only by the session's receive loop, preserving wire order.
func (channel *logicalChannel) deliver(ctx context.Context, payload []byte) error {
	select {
	case <-channel.done:
		return net.ErrClosed
	case <-ctx.Done():
		return ctx.Err()
	default:
	}
	_, err := channel.connection.Write(payload)
	return err
}

func (channel *logicalChannel) close() {
	channel.closeOnce.Do(func() {
		close(channel.done)
		_ = channel.connection.Close()
	})
}

type muxSession struct {
	stream messageStream

	ctx    context.Context
	cancel context.CancelFunc
	send   chan envelope
	done   chan struct{}

	next atomic.Uint64

	mu       sync.Mutex
	channels map[uint64]*logicalChannel
	closeErr error
	close    sync.Once
}

func newMuxSession(parent context.Context, stream messageStream) *muxSession {
	ctx, cancel := context.WithCancel(parent)
	session := &muxSession{
		stream: stream, ctx: ctx, cancel: cancel,
		send: make(chan envelope, sendQueue), done: make(chan struct{}),
		channels: make(map[uint64]*logicalChannel),
	}
	return session
}

func (session *muxSession) run(opened func(context.Context, net.Conn)) error {
	err := make(chan error, 2)
	go func() { err <- session.sendLoop() }()
	go func() { err <- session.receiveLoop(opened) }()
	result := <-err
	session.shutdown(result)
	// Returning from the gRPC handler cancels a receive blocked in the
	// transport's parent context. Waiting for both loops here would deadlock
	// when SendMsg fails while RecvMsg is still waiting for a peer frame.
	return result
}

func (session *muxSession) open(ctx context.Context) (net.Conn, error) {
	if err := session.err(); err != nil {
		return nil, err
	}
	id := session.next.Add(1)
	if id == 0 {
		return nil, fmt.Errorf("control channel identity exhausted")
	}
	client, transport := net.Pipe()
	channel := newLogicalChannel(transport)
	session.mu.Lock()
	if session.closeErr != nil {
		session.mu.Unlock()
		client.Close()
		channel.close()
		return nil, session.closeErr
	}
	session.channels[id] = channel
	session.mu.Unlock()
	session.readOutbound(id, channel)
	if err := session.enqueue(envelope{kind: messageOpen, channel: id}); err != nil {
		session.drop(id)
		client.Close()
		return nil, err
	}
	go func() {
		select {
		case <-ctx.Done():
			client.Close()
		case <-channel.done:
		case <-session.done:
		}
	}()
	return client, nil
}

func (session *muxSession) receiveLoop(opened func(context.Context, net.Conn)) error {
	for {
		value, err := receiveEnvelope(session.stream)
		if err != nil {
			return err
		}
		switch value.kind {
		case messageOpen:
			if opened == nil {
				return fmt.Errorf("Panel session received a Node-opened channel")
			}
			if err := session.accept(value.channel, opened); err != nil {
				return err
			}
		case messageData:
			channel := session.channel(value.channel)
			if channel == nil {
				return fmt.Errorf("control data addressed an unknown channel")
			}
			if err := channel.deliver(session.ctx, value.payload); err != nil {
				if errors.Is(err, io.ErrClosedPipe) || errors.Is(err, net.ErrClosed) {
					// A local close can race both lookup and delivery. Only this
					// RPC ended; its peer may still have response frames in flight.
					continue
				}
				return err
			}
		case messageClose:
			// Both pipe endpoints can observe the same logical close and emit a
			// close envelope. Treat the reciprocal envelope as idempotent; tearing
			// down the whole lane here makes every completed RPC race the next one.
			session.drop(value.channel)
		default:
			return fmt.Errorf("unexpected control session envelope")
		}
	}
}

func (session *muxSession) accept(id uint64, opened func(context.Context, net.Conn)) error {
	server, transport := net.Pipe()
	channel := newLogicalChannel(transport)
	session.mu.Lock()
	if session.closeErr != nil {
		session.mu.Unlock()
		server.Close()
		channel.close()
		return session.closeErr
	}
	if _, exists := session.channels[id]; exists {
		session.mu.Unlock()
		server.Close()
		channel.close()
		return fmt.Errorf("control channel identity is duplicated")
	}
	session.channels[id] = channel
	session.mu.Unlock()
	session.readOutbound(id, channel)
	go func() {
		opened(session.ctx, server)
		_ = server.Close()
	}()
	return nil
}

func (session *muxSession) readOutbound(id uint64, channel *logicalChannel) {
	go func() {
		buffer := make([]byte, channelReadSize)
		for {
			count, err := channel.connection.Read(buffer)
			if count > 0 {
				if enqueueErr := session.enqueue(envelope{
					kind: messageData, channel: id, payload: append([]byte(nil), buffer[:count]...),
				}); enqueueErr != nil {
					return
				}
			}
			if err != nil {
				if !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrClosedPipe) && !errors.Is(err, net.ErrClosed) {
					session.shutdown(err)
					return
				}
				// Keep the closed channel until the peer's close arrives. Its
				// earlier data frames may still be in flight; the peer's ordered
				// close is the boundary after which the ID can be forgotten.
				channel.close()
				_ = session.enqueue(envelope{kind: messageClose, channel: id})
				return
			}
		}
	}()
}

func (session *muxSession) sendLoop() error {
	for {
		select {
		case <-session.ctx.Done():
			return session.ctx.Err()
		case value := <-session.send:
			if err := sendEnvelope(session.stream, value); err != nil {
				return err
			}
		}
	}
}

func (session *muxSession) enqueue(value envelope) error {
	select {
	case session.send <- value:
		return nil
	case <-session.done:
		return session.err()
	case <-session.ctx.Done():
		return session.err()
	}
}

func (session *muxSession) channel(id uint64) *logicalChannel {
	session.mu.Lock()
	defer session.mu.Unlock()
	return session.channels[id]
}

func (session *muxSession) drop(id uint64) {
	session.mu.Lock()
	channel := session.channels[id]
	delete(session.channels, id)
	session.mu.Unlock()
	if channel != nil {
		channel.close()
	}
}

func (session *muxSession) shutdown(err error) {
	if err == nil {
		err = net.ErrClosed
	}
	session.close.Do(func() {
		session.mu.Lock()
		session.closeErr = err
		channels := session.channels
		session.channels = nil
		session.mu.Unlock()
		session.cancel()
		for _, channel := range channels {
			channel.close()
		}
		close(session.done)
	})
}

func (session *muxSession) err() error {
	session.mu.Lock()
	defer session.mu.Unlock()
	return session.closeErr
}
