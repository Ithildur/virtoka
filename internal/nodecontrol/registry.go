package nodecontrol

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"sync"
	"time"

	"github.com/Ithildur/virtoka/internal/controltls"
	"github.com/Ithildur/virtoka/internal/domain"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/keepalive"
	"google.golang.org/grpc/peer"
	"google.golang.org/grpc/status"
)

var ErrUnavailable = errors.New("Node control connection is unavailable")

// Authorizer checks the exact active or enrollment-pending certificate against
// durable Panel state. TLS chain validation alone is intentionally insufficient
// because removed and rotated Host certificates remain signed by the CA.
type Authorizer interface {
	AuthorizeNodeControl(context.Context, domain.HostID, string, string) error
}

type registeredSession struct {
	installationID string
	fingerprint    string
	session        *muxSession
}

type helloResult struct {
	value envelope
	err   error
}

// Registry owns the currently connected Node lanes and opens logical RPC
// channels without exposing gRPC details to business callers.
type Registry struct {
	authorizer Authorizer
	logger     *slog.Logger

	mu       sync.Mutex
	sessions map[domain.HostID]map[Lane]*registeredSession
	changed  chan struct{}
	closed   bool
}

func NewRegistry(authorizer Authorizer, logger *slog.Logger) (*Registry, error) {
	if authorizer == nil || logger == nil {
		return nil, fmt.Errorf("Node control registry configuration is invalid")
	}
	return &Registry{
		authorizer: authorizer, logger: logger,
		sessions: make(map[domain.HostID]map[Lane]*registeredSession), changed: make(chan struct{}),
	}, nil
}

// NewGRPCServer constructs the only public Node control listener.
func NewGRPCServer(tlsConfig *tls.Config, registry *Registry) (*grpc.Server, error) {
	if tlsConfig == nil || registry == nil || tlsConfig.ClientAuth != tls.RequireAndVerifyClientCert {
		return nil, fmt.Errorf("Node control gRPC TLS configuration is invalid")
	}
	server := grpc.NewServer(
		grpc.Creds(credentials.NewTLS(tlsConfig)),
		grpc.MaxRecvMsgSize(maximumWirePayload+64),
		grpc.MaxSendMsgSize(maximumWirePayload+64),
		grpc.MaxConcurrentStreams(64),
		grpc.KeepaliveEnforcementPolicy(keepalive.EnforcementPolicy{MinTime: 20 * time.Second, PermitWithoutStream: false}),
		grpc.KeepaliveParams(keepalive.ServerParameters{
			MaxConnectionIdle: 10 * time.Minute, MaxConnectionAge: 24 * time.Hour,
			MaxConnectionAgeGrace: time.Minute, Time: 30 * time.Second, Timeout: 10 * time.Second,
		}),
	)
	registerGRPCServer(server, registry)
	return server, nil
}

// Connect authenticates one Node-created lane before registering it.
func (registry *Registry) Connect(stream grpc.ServerStream) error {
	certificate, err := peerCertificate(stream.Context())
	if err != nil {
		return status.Error(codes.Unauthenticated, "Node client certificate is required")
	}
	certificateHostID, err := controltls.CertificateHostID(certificate)
	if err != nil {
		return status.Error(codes.Unauthenticated, "Node client certificate identity is invalid")
	}
	helloReceived := make(chan helloResult, 1)
	go func() {
		value, receiveErr := receiveEnvelope(stream)
		helloReceived <- helloResult{value: value, err: receiveErr}
	}()
	timer := time.NewTimer(15 * time.Second)
	defer timer.Stop()
	var first envelope
	select {
	case result := <-helloReceived:
		if result.err != nil {
			return status.Error(codes.InvalidArgument, "Node control hello is required")
		}
		first = result.value
	case <-stream.Context().Done():
		return stream.Context().Err()
	case <-timer.C:
		return status.Error(codes.DeadlineExceeded, "Node control hello timed out")
	}
	identity, err := parseHello(first)
	if err != nil || identity.HostID != certificateHostID {
		return status.Error(codes.PermissionDenied, "Node control identity does not match its certificate")
	}
	hostID := domain.HostID(identity.HostID)
	fingerprint := controltls.Fingerprint(certificate)
	if err := registry.authorizer.AuthorizeNodeControl(stream.Context(), hostID,
		identity.InstallationID, fingerprint); err != nil {
		registry.logger.Warn("Node control certificate rejected", "host_id", hostID, "lane", identity.Lane)
		return status.Error(codes.PermissionDenied, "Node control identity is not active")
	}
	if err := sendEnvelope(stream, envelope{kind: messageHelloAccepted}); err != nil {
		return err
	}
	session := newMuxSession(stream.Context(), stream)
	if err := registry.install(hostID, identity.InstallationID, fingerprint, identity.Lane, session); err != nil {
		session.shutdown(err)
		return status.Error(codes.Unavailable, "Panel is shutting down")
	}
	registry.logger.Info("Node control lane connected", "host_id", hostID, "lane", identity.Lane)
	defer func() {
		registry.uninstall(hostID, identity.Lane, session)
		registry.logger.Debug("Node control lane closed", "host_id", hostID, "lane", identity.Lane, "error", err)
		registry.logger.Info("Node control lane disconnected", "host_id", hostID, "lane", identity.Lane)
	}()
	err = session.run(nil)
	if errors.Is(err, context.Canceled) || errors.Is(err, net.ErrClosed) {
		return nil
	}
	return err
}

// Open creates one bounded in-memory connection on the requested Host lane.
func (registry *Registry) Open(ctx context.Context, hostID domain.HostID, lane Lane) (net.Conn, error) {
	if ctx == nil || hostID <= 0 || !lane.valid() {
		return nil, fmt.Errorf("Node control channel request is invalid")
	}
	registry.mu.Lock()
	var registered *registeredSession
	if lanes := registry.sessions[hostID]; lanes != nil {
		registered = lanes[lane]
	}
	registry.mu.Unlock()
	if registered == nil {
		return nil, ErrUnavailable
	}
	// A handshake authorized before revocation can register after Disconnect.
	// New RPCs must use the current durable identity even on an existing lane.
	if err := registry.authorizer.AuthorizeNodeControl(ctx, hostID,
		registered.installationID, registered.fingerprint); err != nil {
		return nil, fmt.Errorf("%w: authorize Node control identity: %w", ErrUnavailable, err)
	}
	connection, err := registered.session.open(ctx)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrUnavailable, err)
	}
	return connection, nil
}

// Wait blocks until the exact installed Node has an authenticated control lane.
func (registry *Registry) Wait(ctx context.Context, hostID domain.HostID, installationID string) error {
	return registry.waitIdentity(ctx, hostID, installationID, "")
}

// WaitIdentity blocks until the exact certificate has established the
// control lane. It is the commit proof for certificate rotation.
func (registry *Registry) WaitIdentity(ctx context.Context, hostID domain.HostID,
	installationID, fingerprint string) error {
	if !fingerprintPattern.MatchString(fingerprint) {
		return fmt.Errorf("Node control fingerprint is invalid")
	}
	return registry.waitIdentity(ctx, hostID, installationID, fingerprint)
}

func (registry *Registry) HasIdentity(hostID domain.HostID, installationID, fingerprint string) bool {
	if hostID <= 0 || !installationPattern.MatchString(installationID) ||
		!fingerprintPattern.MatchString(fingerprint) {
		return false
	}
	registry.mu.Lock()
	defer registry.mu.Unlock()
	registered := registry.sessions[hostID][LaneControl]
	return registered != nil && registered.installationID == installationID &&
		registered.fingerprint == fingerprint
}

// Connected reports whether the exact installed Node currently owns the
// authenticated control lane.
func (registry *Registry) Connected(hostID domain.HostID, installationID string) bool {
	if hostID <= 0 || !installationPattern.MatchString(installationID) {
		return false
	}
	registry.mu.Lock()
	defer registry.mu.Unlock()
	registered := registry.sessions[hostID][LaneControl]
	return registered != nil && registered.installationID == installationID
}

func (registry *Registry) waitIdentity(ctx context.Context, hostID domain.HostID,
	installationID, fingerprint string) error {
	if ctx == nil || hostID <= 0 || !installationPattern.MatchString(installationID) {
		return fmt.Errorf("Node control wait identity is invalid")
	}
	for {
		registry.mu.Lock()
		if registry.closed {
			registry.mu.Unlock()
			return ErrUnavailable
		}
		registered := registry.sessions[hostID][LaneControl]
		if registered != nil && registered.installationID == installationID &&
			(fingerprint == "" || registered.fingerprint == fingerprint) {
			registry.mu.Unlock()
			return nil
		}
		changed := registry.changed
		registry.mu.Unlock()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-changed:
		}
	}
}

// Disconnect invalidates all current transport lanes for one Host. Durable
// Node operations continue locally and may be observed after reconnection.
func (registry *Registry) Disconnect(hostID domain.HostID) {
	registry.mu.Lock()
	lanes := registry.sessions[hostID]
	delete(registry.sessions, hostID)
	registry.signalLocked()
	registry.mu.Unlock()
	for _, registered := range lanes {
		registered.session.shutdown(net.ErrClosed)
	}
}

func (registry *Registry) Close() {
	registry.mu.Lock()
	if registry.closed {
		registry.mu.Unlock()
		return
	}
	registry.closed = true
	all := registry.sessions
	registry.sessions = nil
	registry.signalLocked()
	registry.mu.Unlock()
	for _, lanes := range all {
		for _, registered := range lanes {
			registered.session.shutdown(net.ErrClosed)
		}
	}
}

func (registry *Registry) install(hostID domain.HostID, installationID, fingerprint string,
	lane Lane, session *muxSession) error {
	registry.mu.Lock()
	defer registry.mu.Unlock()
	if registry.closed {
		return ErrUnavailable
	}
	lanes := registry.sessions[hostID]
	if lanes == nil {
		lanes = make(map[Lane]*registeredSession)
		registry.sessions[hostID] = lanes
	}
	previous := lanes[lane]
	lanes[lane] = &registeredSession{installationID: installationID, fingerprint: fingerprint, session: session}
	registry.signalLocked()
	if previous != nil {
		go previous.session.shutdown(net.ErrClosed)
	}
	return nil
}

func (registry *Registry) uninstall(hostID domain.HostID, lane Lane, session *muxSession) {
	registry.mu.Lock()
	lanes := registry.sessions[hostID]
	if lanes != nil && lanes[lane] != nil && lanes[lane].session == session {
		delete(lanes, lane)
		if len(lanes) == 0 {
			delete(registry.sessions, hostID)
		}
		registry.signalLocked()
	}
	registry.mu.Unlock()
}

func (registry *Registry) signalLocked() {
	close(registry.changed)
	registry.changed = make(chan struct{})
}

func peerCertificate(ctx context.Context) (*x509.Certificate, error) {
	remote, ok := peer.FromContext(ctx)
	if !ok {
		return nil, fmt.Errorf("gRPC peer is unavailable")
	}
	info, ok := remote.AuthInfo.(credentials.TLSInfo)
	if !ok || len(info.State.VerifiedChains) != 1 || len(info.State.VerifiedChains[0]) == 0 {
		return nil, fmt.Errorf("gRPC peer TLS identity is unavailable")
	}
	return info.State.VerifiedChains[0][0], nil
}
