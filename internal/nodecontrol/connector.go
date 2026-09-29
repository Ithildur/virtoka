package nodecontrol

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"net"
	"sync"
	"time"

	"github.com/Ithildur/virtoka/internal/domain"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/keepalive"
)

// ConnectionHandler owns one authenticated logical channel on the Node.
type ConnectionHandler interface {
	ServeControlConnection(context.Context, Lane, net.Conn)
}

type ConnectorConfig struct {
	Endpoint       string
	HostID         domain.HostID
	InstallationID string
	TLSConfig      *tls.Config
	Logger         *slog.Logger
}

// Connector keeps Node-created lanes alive. Network and Panel failures only
// change connectivity; they never terminate the Node daemon.
type Connector struct {
	config     ConnectorConfig
	connection *grpc.ClientConn
	ready      chan struct{}
	readyMu    sync.Mutex
	readyLanes map[Lane]struct{}
}

var controlLanes = [...]Lane{LaneControl, LaneMeter, LaneConsole, LaneRelease}

func NewConnector(config ConnectorConfig) (*Connector, error) {
	if _, _, err := net.SplitHostPort(config.Endpoint); err != nil || config.HostID <= 0 ||
		!installationPattern.MatchString(config.InstallationID) || config.TLSConfig == nil || config.Logger == nil {
		return nil, fmt.Errorf("Node control connector configuration is invalid")
	}
	connection, err := grpc.NewClient(config.Endpoint,
		grpc.WithTransportCredentials(credentials.NewTLS(config.TLSConfig)),
		grpc.WithDisableServiceConfig(),
		grpc.WithDefaultCallOptions(
			grpc.MaxCallRecvMsgSize(maximumWirePayload+64),
			grpc.MaxCallSendMsgSize(maximumWirePayload+64),
		),
		grpc.WithKeepaliveParams(keepalive.ClientParameters{
			Time: 30 * time.Second, Timeout: 10 * time.Second, PermitWithoutStream: false,
		}),
	)
	if err != nil {
		return nil, fmt.Errorf("create Node control connection: %w", err)
	}
	return &Connector{
		config: config, connection: connection, ready: make(chan struct{}),
		readyLanes: make(map[Lane]struct{}, len(controlLanes)),
	}, nil
}

// Ready closes after every authenticated control lane has completed its first
// Panel handshake. It proves the complete control surface, not just TCP reachability.
func (connector *Connector) Ready() <-chan struct{} { return connector.ready }

func (connector *Connector) Run(ctx context.Context, handler ConnectionHandler) error {
	if ctx == nil || handler == nil {
		return fmt.Errorf("Node control connector runtime is invalid")
	}
	var lanes sync.WaitGroup
	for _, lane := range controlLanes {
		lanes.Go(func() {
			connector.runLane(ctx, handler, lane)
		})
	}
	<-ctx.Done()
	_ = connector.connection.Close()
	lanes.Wait()
	return nil
}

func (connector *Connector) runLane(ctx context.Context, handler ConnectionHandler, lane Lane) {
	backoff := time.Second
	for ctx.Err() == nil {
		connectedAt := time.Now()
		err := connector.connectLane(ctx, handler, lane)
		if ctx.Err() != nil {
			return
		}
		// A lane that stayed healthy has recovered. A later disconnect starts a
		// fresh outage and must not inherit the previous outage's maximum delay.
		if time.Since(connectedAt) >= time.Minute {
			backoff = time.Second
		}
		connector.config.Logger.Warn("Panel control lane unavailable", "lane", lane,
			"error", redactedConnectionError(err), "retry_in", backoff)
		delay := backoff + time.Duration(rand.Int64N(int64(backoff/4)))
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
		backoff = min(backoff*2, time.Minute)
	}
}

func (connector *Connector) connectLane(ctx context.Context, handler ConnectionHandler, lane Lane) error {
	streamContext, cancel := context.WithCancel(ctx)
	defer cancel()
	handshakeExpired := time.AfterFunc(15*time.Second, cancel)
	defer handshakeExpired.Stop()
	stream, err := connector.connection.NewStream(streamContext, &connectStream, connectMethod)
	if err != nil {
		return err
	}
	opening, err := helloEnvelope(hello{
		Version: wireVersion, HostID: int64(connector.config.HostID),
		InstallationID: connector.config.InstallationID, Lane: lane,
	})
	if err != nil {
		return err
	}
	if err := sendEnvelope(stream, opening); err != nil {
		return err
	}
	accepted, err := receiveEnvelope(stream)
	if err != nil || accepted.kind != messageHelloAccepted || accepted.channel != 0 || len(accepted.payload) != 0 {
		return fmt.Errorf("Panel rejected Node control lane")
	}
	if !handshakeExpired.Stop() {
		return context.DeadlineExceeded
	}
	connector.markReady(lane)
	connector.config.Logger.Info("Panel control lane connected", "lane", lane)
	session := newMuxSession(stream.Context(), stream)
	err = session.run(func(channelContext context.Context, connection net.Conn) {
		handler.ServeControlConnection(channelContext, lane, connection)
	})
	if errors.Is(err, context.Canceled) || errors.Is(err, net.ErrClosed) {
		return nil
	}
	return err
}

func (connector *Connector) markReady(lane Lane) {
	connector.readyMu.Lock()
	defer connector.readyMu.Unlock()
	if _, exists := connector.readyLanes[lane]; exists {
		return
	}
	connector.readyLanes[lane] = struct{}{}
	if len(connector.readyLanes) == len(controlLanes) {
		close(connector.ready)
	}
}

func redactedConnectionError(err error) string {
	if err == nil {
		return "connection closed"
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return "connection deadline exceeded"
	}
	return "connection failed"
}
