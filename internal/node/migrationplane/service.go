// Package migrationplane implements the short-lived Node-to-Node byte tunnels
// used by libvirt live migration. It is intentionally independent from the
// resumable object DataTransfer protocol.
package migrationplane

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/Ithildur/virtoka/internal/credential"
	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/nodeproto"
	"golang.org/x/sys/unix"
)

const (
	journalDomain     = "node-live-migration-v1"
	journalFormat     = 1
	maximumJournal    = 256 << 10
	maximumHelloBytes = 16 << 10
)

var (
	ErrConflict          = errors.New("live migration tunnel conflicts")
	ErrCapabilityMissing = errors.New("live migration tunnel is unavailable")
)

type Config struct {
	Root        string
	ListenHost  string
	FirstPort   uint16
	LastPort    uint16
	DialTimeout time.Duration
}

type State string

const (
	StatePrepared     State = "prepared"
	StateAuthorized   State = "authorized"
	StateReady        State = "ready"
	StateTransferring State = "transferring"
	StateSucceeded    State = "succeeded"
	StateFailed       State = "failed"
	StateUncertain    State = "uncertain"
)

func (state State) terminal() bool {
	return state == StateSucceeded || state == StateFailed || state == StateUncertain
}

type endpointState struct {
	Format          uint32                                      `json:"format"`
	Endpoint        nodeproto.LiveMigrationTunnelEndpoint       `json:"endpoint"`
	Authorization   *nodeproto.LiveMigrationTunnelAuthorization `json:"authorization,omitempty"`
	PrivateKeyPEM   []byte                                      `json:"private_key_pem,omitempty"`
	MemoryTarget    string                                      `json:"memory_target,omitempty"`
	DiskTarget      string                                      `json:"disk_target,omitempty"`
	MemoryLocalPort uint16                                      `json:"memory_local_port,omitempty"`
	DiskLocalPort   uint16                                      `json:"disk_local_port,omitempty"`
	State           State                                       `json:"state"`
	ErrorCode       string                                      `json:"error_code,omitempty"`
	CreatedAt       time.Time                                   `json:"created_at"`
	UpdatedAt       time.Time                                   `json:"updated_at"`
}

type sealedState struct {
	Format        uint32                            `json:"format"`
	SessionID     domain.LiveMigrationSessionID     `json:"session_id"`
	Role          nodeproto.LiveMigrationTunnelRole `json:"role"`
	ExpiresAt     time.Time                         `json:"expires_at"`
	CipherVersion uint32                            `json:"cipher_version"`
	KeyVersion    uint32                            `json:"key_version"`
	Ciphertext    []byte                            `json:"ciphertext"`
}

type listenerSet struct {
	memory    net.Listener
	disk      net.Listener
	cloudInit []byte
}

// Service owns the public destination listeners and source loopback proxies.
// It persists private endpoint material encrypted and never resumes a tunnel
// that crossed the authenticated transfer boundary before the Daemon stopped.
type Service struct {
	config  Config
	keyring *credential.Keyring
	now     func() time.Time
	dial    func(context.Context, string) (net.Conn, error)

	mu              sync.Mutex
	states          map[domain.LiveMigrationSessionID]*endpointState
	listeners       map[domain.LiveMigrationSessionID]listenerSet
	expiry          map[domain.LiveMigrationSessionID]context.CancelFunc
	active          map[net.Conn]struct{}
	journalFailures chan error
	ctx             context.Context
	cancel          context.CancelFunc
	stopping        bool
	wg              sync.WaitGroup
}

func New(config Config) (*Service, error) {
	if !filepath.IsAbs(config.Root) ||
		(config.ListenHost != "0.0.0.0" && config.ListenHost != "::") ||
		config.FirstPort == 0 || config.LastPort < config.FirstPort ||
		config.LastPort-config.FirstPort > 255 ||
		config.DialTimeout < time.Second || config.DialTimeout > time.Minute {
		return nil, fmt.Errorf("live migration data-plane configuration is invalid")
	}
	if err := secureDirectory(config.Root); err != nil {
		return nil, err
	}
	keyPath := filepath.Join(config.Root, "journal.key")
	var keyring *credential.Keyring
	var err error
	if _, statErr := os.Lstat(keyPath); errors.Is(statErr, os.ErrNotExist) {
		keyring, err = credential.CreateKeyring(keyPath)
		if err == nil {
			err = os.Chmod(keyPath, 0o600)
		}
	} else if statErr != nil {
		err = statErr
	} else {
		keyring, err = credential.LoadKeyring(keyPath)
	}
	if err != nil {
		return nil, fmt.Errorf("open live migration journal key: %w", err)
	}
	dialer := net.Dialer{Timeout: config.DialTimeout, KeepAlive: 30 * time.Second}
	service := &Service{
		config:          config,
		keyring:         keyring,
		now:             time.Now,
		states:          make(map[domain.LiveMigrationSessionID]*endpointState),
		listeners:       make(map[domain.LiveMigrationSessionID]listenerSet),
		expiry:          make(map[domain.LiveMigrationSessionID]context.CancelFunc),
		active:          make(map[net.Conn]struct{}),
		journalFailures: make(chan error, 1),
	}
	service.dial = func(ctx context.Context, address string) (net.Conn, error) {
		return dialer.DialContext(ctx, "tcp", address)
	}
	if err := service.load(); err != nil {
		return nil, err
	}
	return service, nil
}

// Start restores only pre-transfer listeners. A journal that crossed the
// authenticated transfer boundary becomes uncertain because libvirt migration
// is not resumable.
func (service *Service) Start(ctx context.Context) error {
	if ctx == nil || ctx.Err() != nil {
		return fmt.Errorf("live migration data-plane context is unavailable")
	}
	service.mu.Lock()
	defer service.mu.Unlock()
	if service.ctx != nil || service.stopping {
		return fmt.Errorf("live migration data plane already started")
	}
	service.ctx, service.cancel = context.WithCancel(ctx)
	for id, state := range service.states {
		if state.State.terminal() {
			continue
		}
		if state.State == StateTransferring {
			if err := service.finishLocked(id, StateUncertain, "daemon_interrupted_transfer"); err != nil {
				return err
			}
			continue
		}
		if !state.Endpoint.Spec.ExpiresAt.After(service.now().UTC()) {
			if err := service.finishLocked(id, StateFailed, "authorization_expired"); err != nil {
				return err
			}
			continue
		}
		service.watchExpiryLocked(id, state.Endpoint.Spec.ExpiresAt)
		switch state.Endpoint.Role {
		case nodeproto.LiveMigrationTunnelDestination:
			listeners, err := service.listenDestinationPorts(state.Endpoint.MemoryPort,
				state.Endpoint.DiskPort)
			if err != nil {
				if finishErr := service.finishLocked(id, StateFailed, "listener_restore_failed"); finishErr != nil {
					return errors.Join(err, finishErr)
				}
				continue
			}
			service.listeners[id] = listeners
			if state.State == StateReady || state.State == StateAuthorized {
				service.launchDestinationLocked(id, listeners)
			}
		case nodeproto.LiveMigrationTunnelSource:
			if state.State != StateReady {
				continue
			}
			listeners, err := listenSourcePorts(state.MemoryLocalPort, state.DiskLocalPort)
			if err != nil {
				if finishErr := service.finishLocked(id, StateFailed, "listener_restore_failed"); finishErr != nil {
					return errors.Join(err, finishErr)
				}
				continue
			}
			service.listeners[id] = listeners
			service.launchSourceLocked(id, listeners)
		}
	}
	return nil
}

func (service *Service) Wait() {
	service.mu.Lock()
	if !service.stopping {
		service.stopping = true
		if service.cancel != nil {
			service.cancel()
		}
		for id := range service.listeners {
			service.closeListenersLocked(id)
		}
		for connection := range service.active {
			_ = connection.Close()
		}
	}
	service.mu.Unlock()
	service.wg.Wait()
}

// JournalFailures reports the first durable mutation failure. The Daemon owns
// recovery by exiting and reopening the journal from disk.
func (service *Service) JournalFailures() <-chan error { return service.journalFailures }

func (service *Service) Prepare(request nodeproto.LiveMigrationTunnelPrepareRequest) (
	nodeproto.LiveMigrationTunnelEndpoint, error) {
	if request.Validate() != nil {
		return nodeproto.LiveMigrationTunnelEndpoint{}, ErrConflict
	}
	service.mu.Lock()
	defer service.mu.Unlock()
	if service.ctx == nil || service.stopping || !request.Spec.ExpiresAt.After(service.now().UTC()) {
		return nodeproto.LiveMigrationTunnelEndpoint{}, ErrCapabilityMissing
	}
	if existing, found := service.states[request.Spec.SessionID]; found {
		if existing.Endpoint.Role != request.Role ||
			!existing.Endpoint.Spec.Equal(request.Spec) || existing.State.terminal() {
			return nodeproto.LiveMigrationTunnelEndpoint{}, ErrConflict
		}
		return cloneEndpoint(existing.Endpoint), nil
	}
	certificatePEM, privateKeyPEM, fingerprint, err := generateIdentity(request.Spec)
	if err != nil {
		return nodeproto.LiveMigrationTunnelEndpoint{}, err
	}
	endpoint := nodeproto.LiveMigrationTunnelEndpoint{Spec: request.Spec, Role: request.Role,
		CertificatePEM: certificatePEM, Fingerprint: fingerprint}
	if request.Role == nodeproto.LiveMigrationTunnelSource {
		endpoint.HostID = request.Spec.SourceHostID
	} else {
		endpoint.HostID = request.Spec.DestinationHostID
		listeners, err := service.listenDestinationPorts(0, ^uint16(0))
		if err != nil {
			clear(privateKeyPEM)
			return nodeproto.LiveMigrationTunnelEndpoint{}, err
		}
		endpoint.MemoryPort = listenerPort(listeners.memory)
		endpoint.DiskPort = listenerPort(listeners.disk)
		service.listeners[request.Spec.SessionID] = listeners
	}
	if validationErr := endpoint.Validate(); validationErr != nil {
		service.closeListenersLocked(request.Spec.SessionID)
		clear(privateKeyPEM)
		return nodeproto.LiveMigrationTunnelEndpoint{}, fmt.Errorf("generated live migration endpoint is invalid: %w", validationErr)
	}
	now := service.now().UTC()
	state := &endpointState{Format: journalFormat, Endpoint: endpoint,
		PrivateKeyPEM: privateKeyPEM, State: StatePrepared, CreatedAt: now, UpdatedAt: now}
	if err := service.saveLocked(state); err != nil {
		service.closeListenersLocked(request.Spec.SessionID)
		clear(privateKeyPEM)
		return nodeproto.LiveMigrationTunnelEndpoint{}, err
	}
	service.states[request.Spec.SessionID] = state
	service.watchExpiryLocked(request.Spec.SessionID, state.Endpoint.Spec.ExpiresAt)
	return cloneEndpoint(endpoint), nil
}

func (service *Service) watchExpiryLocked(id domain.LiveMigrationSessionID, expiresAt time.Time) {
	ctx, cancel := context.WithDeadline(service.ctx, expiresAt)
	service.expiry[id] = cancel
	service.launchLocked(func() {
		defer cancel()
		<-ctx.Done()
		service.mu.Lock()
		defer service.mu.Unlock()
		delete(service.expiry, id)
		if service.stopping || service.ctx.Err() != nil || !errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return
		}
		state := service.states[id]
		if state.State.terminal() {
			return
		}
		terminal := StateFailed
		if state.State == StateTransferring {
			terminal = StateUncertain
		}
		// Journal failure already notifies the Daemon and forces a restart.
		_ = service.finishLocked(id, terminal, "authorization_expired")
	})
}

func (service *Service) Authorize(request nodeproto.LiveMigrationTunnelAuthorizeRequest) error {
	if request.Validate() != nil {
		return ErrConflict
	}
	authorization := request.Authorization
	service.mu.Lock()
	defer service.mu.Unlock()
	state, exists := service.states[authorization.Spec.SessionID]
	if !exists || state.Endpoint.Role != request.Role || state.State.terminal() ||
		!state.Endpoint.Spec.Equal(authorization.Spec) {
		return ErrConflict
	}
	wanted := authorization.Source
	if request.Role == nodeproto.LiveMigrationTunnelDestination {
		wanted = authorization.Destination
	}
	if !sameEndpoint(state.Endpoint, wanted) {
		return ErrConflict
	}
	if state.Authorization != nil {
		if state.Authorization.Digest != authorization.Digest {
			return ErrConflict
		}
		return nil
	}
	updated := cloneState(*state)
	copyAuthorization := cloneAuthorization(authorization)
	updated.Authorization = &copyAuthorization
	updated.State = StateAuthorized
	updated.UpdatedAt = service.now().UTC()
	if err := service.replaceLocked(state, &updated); err != nil {
		return err
	}
	if request.Role == nodeproto.LiveMigrationTunnelDestination {
		service.launchDestinationLocked(authorization.Spec.SessionID, service.listeners[authorization.Spec.SessionID])
	}
	return nil
}

// ReserveDestinationDiskTarget selects the loopback port that libvirt will
// bind for a non-shared disk stream. libvirt's remote v3 API accepts an URI,
// not a pre-opened file descriptor, so the reservation cannot remain bound.
// The phase caller must invoke Prepare immediately; an intervening bind race is
// reported as a prepare failure and is never retried after transfer starts.
func (service *Service) ReserveDestinationDiskTarget(id domain.LiveMigrationSessionID) (string, error) {
	service.mu.Lock()
	defer service.mu.Unlock()
	state, exists := service.states[id]
	if !exists || state.Endpoint.Role != nodeproto.LiveMigrationTunnelDestination ||
		state.Endpoint.Spec.Mode != domain.MigrationHybrid || state.Authorization == nil ||
		state.State.terminal() || state.MemoryTarget != "" {
		return "", ErrConflict
	}
	if state.DiskLocalPort != 0 {
		return loopbackURI(state.DiskLocalPort), nil
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return "", err
	}
	port := listenerPort(listener)
	if err := listener.Close(); err != nil || port == 0 {
		return "", errors.Join(err, ErrCapabilityMissing)
	}
	updated := cloneState(*state)
	updated.DiskLocalPort = port
	updated.UpdatedAt = service.now().UTC()
	if err := service.replaceLocked(state, &updated); err != nil {
		return "", err
	}
	return loopbackURI(port), nil
}

// SetDestinationTargets installs only loopback TCP targets returned by the
// local libvirt prepare phase and enables proxying to those targets.
func (service *Service) SetDestinationTargets(id domain.LiveMigrationSessionID,
	memoryTarget, diskTarget string) error {
	if !loopbackTarget(memoryTarget) || diskTarget != "" && !loopbackTarget(diskTarget) {
		return ErrConflict
	}
	service.mu.Lock()
	defer service.mu.Unlock()
	state, exists := service.states[id]
	if !exists || state.Endpoint.Role != nodeproto.LiveMigrationTunnelDestination ||
		state.Authorization == nil || state.State.terminal() ||
		diskTarget != loopbackURI(state.DiskLocalPort) {
		return ErrConflict
	}
	if state.MemoryTarget != "" {
		if state.MemoryTarget != memoryTarget || state.DiskTarget != diskTarget {
			return ErrConflict
		}
		return nil
	}
	updated := cloneState(*state)
	updated.MemoryTarget, updated.DiskTarget = memoryTarget, diskTarget
	updated.State, updated.UpdatedAt = StateReady, service.now().UTC()
	return service.replaceLocked(state, &updated)
}

// SourceTargets creates the two loopback listeners supplied only to the local
// libvirt perform phase. Repeated calls return the exact same listener URIs.
func (service *Service) SourceTargets(id domain.LiveMigrationSessionID) (string, string, error) {
	service.mu.Lock()
	defer service.mu.Unlock()
	state, exists := service.states[id]
	if !exists || state.Endpoint.Role != nodeproto.LiveMigrationTunnelSource ||
		state.Authorization == nil || state.State.terminal() {
		return "", "", ErrConflict
	}
	if state.MemoryLocalPort != 0 {
		return loopbackURI(state.MemoryLocalPort), loopbackURI(state.DiskLocalPort), nil
	}
	memory, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return "", "", err
	}
	listeners := listenerSet{memory: memory}
	listeners.disk, err = net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		_ = memory.Close()
		return "", "", err
	}
	updated := cloneState(*state)
	updated.MemoryLocalPort, updated.DiskLocalPort = listenerPort(memory), listenerPort(listeners.disk)
	updated.State, updated.UpdatedAt = StateReady, service.now().UTC()
	if err := service.replaceLocked(state, &updated); err != nil {
		_ = memory.Close()
		if listeners.disk != nil {
			_ = listeners.disk.Close()
		}
		return "", "", err
	}
	service.listeners[id] = listeners
	service.launchSourceLocked(id, listeners)
	return loopbackURI(updated.MemoryLocalPort), loopbackURI(updated.DiskLocalPort), nil
}

func (service *Service) Finish(id domain.LiveMigrationSessionID, state State, errorCode string) error {
	if state != StateSucceeded && state != StateFailed && state != StateUncertain ||
		(state == StateSucceeded) != (errorCode == "") || len(errorCode) > 128 {
		return ErrConflict
	}
	service.mu.Lock()
	defer service.mu.Unlock()
	return service.finishLocked(id, state, errorCode)
}

// Status returns the local endpoint fact without exposing certificates,
// private keys, peer addresses, listener ports, or libvirt targets.
func (service *Service) Status(id domain.LiveMigrationSessionID) (State, string, error) {
	service.mu.Lock()
	defer service.mu.Unlock()
	state, exists := service.states[id]
	if !exists {
		return "", "", ErrConflict
	}
	return state.State, state.ErrorCode, nil
}

func (service *Service) finishLocked(id domain.LiveMigrationSessionID, terminal State,
	errorCode string) error {
	state, exists := service.states[id]
	if !exists {
		return ErrConflict
	}
	if state.State.terminal() {
		if state.State == terminal && state.ErrorCode == errorCode {
			return nil
		}
		return ErrConflict
	}
	updated := cloneState(*state)
	clear(updated.PrivateKeyPEM)
	updated.PrivateKeyPEM = nil
	updated.State, updated.ErrorCode, updated.UpdatedAt = terminal, errorCode, service.now().UTC()
	if err := service.replaceLocked(state, &updated); err != nil {
		return err
	}
	if cancel := service.expiry[id]; cancel != nil {
		cancel()
	}
	service.closeListenersLocked(id)
	return nil
}

func (service *Service) listenDestinationPorts(memoryPort, diskPort uint16) (listenerSet, error) {
	result := listenerSet{}
	listen := func(port uint16) (net.Listener, error) {
		if port != 0 && port != ^uint16(0) {
			return net.Listen("tcp", net.JoinHostPort(service.config.ListenHost, fmt.Sprint(port)))
		}
		for candidate := uint32(service.config.FirstPort); candidate <= uint32(service.config.LastPort); candidate++ {
			listener, err := net.Listen("tcp", net.JoinHostPort(service.config.ListenHost, fmt.Sprint(candidate)))
			if err == nil {
				return listener, nil
			}
			if !errors.Is(err, unix.EADDRINUSE) {
				return nil, fmt.Errorf("listen live migration port %d: %w", candidate, err)
			}
		}
		return nil, ErrCapabilityMissing
	}
	var err error
	result.memory, err = listen(memoryPort)
	if err != nil {
		return listenerSet{}, err
	}
	if diskPort != 0 {
		result.disk, err = listen(diskPort)
		if err != nil {
			_ = result.memory.Close()
			return listenerSet{}, err
		}
		if listenerPort(result.memory) == listenerPort(result.disk) {
			_ = result.memory.Close()
			_ = result.disk.Close()
			return listenerSet{}, ErrConflict
		}
	}
	return result, nil
}

func listenSourcePorts(memoryPort, diskPort uint16) (listenerSet, error) {
	if memoryPort == 0 || diskPort == 0 || memoryPort == diskPort {
		return listenerSet{}, ErrConflict
	}
	memory, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", fmt.Sprint(memoryPort)))
	if err != nil {
		return listenerSet{}, err
	}
	result := listenerSet{memory: memory}
	result.disk, err = net.Listen("tcp", net.JoinHostPort("127.0.0.1", fmt.Sprint(diskPort)))
	if err != nil {
		_ = memory.Close()
		return listenerSet{}, err
	}
	return result, nil
}

func (service *Service) launchSourceLocked(id domain.LiveMigrationSessionID, listeners listenerSet) {
	service.launchLocked(func() { service.acceptSource(id, "memory", listeners.memory) })
	if listeners.disk != nil {
		service.launchLocked(func() { service.acceptSource(id, "disk", listeners.disk) })
	}
}

func (service *Service) launchDestinationLocked(id domain.LiveMigrationSessionID, listeners listenerSet) {
	service.launchLocked(func() { service.acceptDestination(id, "memory", listeners.memory) })
	if listeners.disk != nil {
		service.launchLocked(func() { service.acceptDestination(id, "disk", listeners.disk) })
	}
}

func (service *Service) launchLocked(run func()) {
	service.wg.Add(1)
	go func() {
		defer service.wg.Done()
		run()
	}()
}

// SendCloudInit sends the fixed-size seed on the authorized disk port before
// libvirt opens NBD. Only the two Nodes see its contents.
func (service *Service) SendCloudInit(ctx context.Context, id domain.LiveMigrationSessionID, volumeID string, source io.Reader) error {
	service.mu.Lock()
	state, ok := service.states[id]
	if !ok || state.State != StateAuthorized || state.Endpoint.Role != nodeproto.LiveMigrationTunnelSource ||
		state.Endpoint.Spec.CloudInitVolumeID != volumeID || volumeID == "" {
		service.mu.Unlock()
		return ErrConflict
	}
	endpoint := cloneState(*state)
	service.mu.Unlock()
	defer clear(endpoint.PrivateKeyPEM)
	deadline := service.now().Add(service.config.DialTimeout)
	if endpoint.Endpoint.Spec.ExpiresAt.Before(deadline) {
		deadline = endpoint.Endpoint.Spec.ExpiresAt
	}
	ctx, cancel := context.WithDeadline(ctx, deadline)
	defer cancel()
	conn, err := service.connect(ctx, endpoint, "cloud_init", source)
	if err != nil {
		return err
	}
	_ = conn.Close()
	return nil
}

// TakeCloudInit transfers ownership of the seed to the destination phase.
func (service *Service) TakeCloudInit(id domain.LiveMigrationSessionID, volumeID string) ([]byte, error) {
	service.mu.Lock()
	defer service.mu.Unlock()
	state, ok := service.states[id]
	listeners := service.listeners[id]
	if !ok || state.State != StateAuthorized || state.Endpoint.Spec.CloudInitVolumeID != volumeID || listeners.cloudInit == nil {
		return nil, ErrConflict
	}
	seed := listeners.cloudInit
	listeners.cloudInit = nil
	service.listeners[id] = listeners
	return seed, nil
}

func (service *Service) connect(ctx context.Context, state endpointState, channel string, seed io.Reader) (*tls.Conn, error) {
	id := state.Endpoint.Spec.SessionID
	peer := state.Authorization.Destination
	port := peer.DiskPort
	if channel == "memory" {
		port = peer.MemoryPort
	}
	tlsConfig, err := clientTLS(state)
	if err != nil {
		return nil, err
	}
	address := net.JoinHostPort(state.Authorization.DestinationAddress, fmt.Sprint(port))
	remote, err := service.dial(ctx, address)
	if err != nil {
		return nil, err
	}
	deadline, _ := ctx.Deadline()
	if err := remote.SetDeadline(deadline); err != nil {
		_ = remote.Close()
		return nil, err
	}
	conn := tls.Client(remote, tlsConfig)
	if err := conn.HandshakeContext(ctx); err != nil {
		_ = remote.Close()
		return nil, err
	}
	if err := writeHello(conn, tunnelHello{SessionID: id, Channel: channel,
		AuthorizationDigest: state.Authorization.Digest}); err != nil {
		_ = conn.Close()
		return nil, err
	}
	if seed != nil {
		if _, err := io.CopyN(conn, seed, int64(domain.NativeCloudInitVolumeSize)); err != nil {
			_ = conn.Close()
			return nil, err
		}
	}
	var accepted tunnelAccept
	if err := readFrame(conn, &accepted); err != nil || accepted.SessionID != id || accepted.Channel != channel {
		_ = conn.Close()
		return nil, fmt.Errorf("live migration tunnel acceptance is invalid")
	}
	return conn, nil
}

func (service *Service) acceptSource(id domain.LiveMigrationSessionID, channel string,
	listener net.Listener) {
	service.acceptLoop(id, listener, func(ctx, setupContext context.Context, local net.Conn,
		state endpointState) error {
		tlsConnection, err := service.connect(setupContext, state, channel, nil)
		if err != nil {
			return err
		}
		if err := service.beginTransfer(id); err != nil {
			_ = tlsConnection.Close()
			return err
		}
		if err := listener.Close(); err != nil {
			_ = tlsConnection.Close()
			return err
		}
		if err := setDeadlines(state.Endpoint.Spec.ExpiresAt, local, tlsConnection); err != nil {
			_ = tlsConnection.Close()
			return err
		}
		return proxy(ctx, local, tlsConnection)
	})
}

func (service *Service) acceptDestination(id domain.LiveMigrationSessionID, channel string,
	listener net.Listener) {
	service.acceptLoop(id, listener, func(ctx, setupContext context.Context, raw net.Conn,
		state endpointState) error {
		tlsConfig, err := serverTLS(state)
		if err != nil {
			return err
		}
		tlsConnection := tls.Server(raw, tlsConfig)
		if err := tlsConnection.HandshakeContext(setupContext); err != nil {
			return err
		}
		var hello tunnelHello
		if err := readFrame(tlsConnection, &hello); err != nil || hello.SessionID != id ||
			hello.AuthorizationDigest != state.Authorization.Digest {
			return fmt.Errorf("live migration tunnel hello is invalid")
		}
		if hello.Channel == "cloud_init" && channel == "disk" && state.State == StateAuthorized && state.Endpoint.Spec.CloudInitVolumeID != "" {
			seed := make([]byte, domain.NativeCloudInitVolumeSize)
			if _, err := io.ReadFull(tlsConnection, seed); err != nil {
				clear(seed)
				return err
			}
			service.mu.Lock()
			listeners := service.listeners[id]
			if listeners.disk != listener || listeners.cloudInit != nil {
				service.mu.Unlock()
				clear(seed)
				return ErrConflict
			}
			listeners.cloudInit = seed
			service.listeners[id] = listeners
			service.mu.Unlock()
			return writeHello(tlsConnection, tunnelAccept{SessionID: id, Channel: hello.Channel})
		}
		if hello.Channel != channel || state.State == StateAuthorized {
			return ErrConflict
		}
		target := state.MemoryTarget
		if channel == "disk" {
			target = state.DiskTarget
		}
		address, err := targetAddress(target)
		if err != nil {
			return err
		}
		local, err := service.dial(setupContext, address)
		if err != nil {
			return err
		}
		if err := service.beginTransfer(id); err != nil {
			_ = local.Close()
			return err
		}
		if err := listener.Close(); err != nil {
			_ = local.Close()
			return err
		}
		if err := writeHello(tlsConnection, tunnelAccept{SessionID: id, Channel: channel}); err != nil {
			_ = local.Close()
			return err
		}
		if err := setDeadlines(state.Endpoint.Spec.ExpiresAt, tlsConnection, local); err != nil {
			_ = local.Close()
			return err
		}
		return proxy(ctx, tlsConnection, local)
	})
}

func (service *Service) acceptLoop(id domain.LiveMigrationSessionID, listener net.Listener,
	handle func(context.Context, context.Context, net.Conn, endpointState) error) {
	for {
		connection, err := listener.Accept()
		if err != nil {
			return
		}
		state, ctx, ok := service.connectionState(id, connection)
		if !ok {
			_ = connection.Close()
			return
		}
		func() {
			defer service.finishConnection(connection)
			defer connection.Close()
			setupDeadline := service.now().UTC().Add(service.config.DialTimeout)
			if state.Endpoint.Spec.ExpiresAt.Before(setupDeadline) {
				setupDeadline = state.Endpoint.Spec.ExpiresAt
			}
			if err := connection.SetDeadline(setupDeadline); err != nil {
				return
			}
			setupContext, cancel := context.WithDeadline(ctx, setupDeadline)
			defer cancel()
			_ = handle(ctx, setupContext, connection, state)
		}()
	}
}

func (service *Service) connectionState(id domain.LiveMigrationSessionID,
	connection net.Conn) (endpointState, context.Context, bool) {
	service.mu.Lock()
	defer service.mu.Unlock()
	state, ok := service.transferStateLocked(id)
	if !ok {
		return endpointState{}, nil, false
	}
	service.active[connection] = struct{}{}
	return cloneState(*state), service.ctx, true
}

func (service *Service) beginTransfer(id domain.LiveMigrationSessionID) error {
	service.mu.Lock()
	defer service.mu.Unlock()
	state, ok := service.transferStateLocked(id)
	if !ok {
		return ErrConflict
	}
	if state.State == StateTransferring {
		return nil
	}
	updated := cloneState(*state)
	updated.State, updated.UpdatedAt = StateTransferring, service.now().UTC()
	return service.replaceLocked(state, &updated)
}

func (service *Service) transferStateLocked(id domain.LiveMigrationSessionID) (*endpointState, bool) {
	state, exists := service.states[id]
	return state, exists && state.Authorization != nil &&
		(state.State == StateReady || state.State == StateTransferring || state.State == StateAuthorized && state.Endpoint.Role == nodeproto.LiveMigrationTunnelDestination) &&
		service.ctx != nil && !service.stopping &&
		state.Endpoint.Spec.ExpiresAt.After(service.now().UTC())
}

func (service *Service) finishConnection(connection net.Conn) {
	service.mu.Lock()
	delete(service.active, connection)
	service.mu.Unlock()
}

func setDeadlines(deadline time.Time, connections ...net.Conn) error {
	for _, connection := range connections {
		if err := connection.SetDeadline(deadline); err != nil {
			return err
		}
	}
	return nil
}

func clientTLS(state endpointState) (*tls.Config, error) {
	certificate, err := tls.X509KeyPair(state.Endpoint.CertificatePEM, state.PrivateKeyPEM)
	if err != nil {
		return nil, fmt.Errorf("parse live migration source identity: %w", err)
	}
	peer := state.Authorization.Destination
	verifyPeer, err := pinPeer(peer)
	if err != nil {
		return nil, err
	}
	return &tls.Config{MinVersion: tls.VersionTLS13, MaxVersion: tls.VersionTLS13,
		Certificates: []tls.Certificate{certificate}, InsecureSkipVerify: true,
		VerifyConnection: verifyPeer}, nil
}

func serverTLS(state endpointState) (*tls.Config, error) {
	certificate, err := tls.X509KeyPair(state.Endpoint.CertificatePEM, state.PrivateKeyPEM)
	if err != nil {
		return nil, fmt.Errorf("parse live migration destination identity: %w", err)
	}
	peer := state.Authorization.Source
	verifyPeer, err := pinPeer(peer)
	if err != nil {
		return nil, err
	}
	return &tls.Config{MinVersion: tls.VersionTLS13, MaxVersion: tls.VersionTLS13,
		Certificates: []tls.Certificate{certificate}, ClientAuth: tls.RequireAnyClientCert,
		VerifyConnection: verifyPeer}, nil
}

func pinPeer(peer nodeproto.LiveMigrationTunnelEndpoint) (func(tls.ConnectionState) error, error) {
	encoded, ok := strings.CutPrefix(peer.Fingerprint, "sha256:")
	if !ok {
		return nil, fmt.Errorf("live migration peer fingerprint is invalid")
	}
	wanted, err := hex.DecodeString(encoded)
	if err != nil || len(wanted) != sha256.Size {
		return nil, fmt.Errorf("live migration peer fingerprint is invalid")
	}
	return func(state tls.ConnectionState) error {
		if len(state.PeerCertificates) != 1 {
			return fmt.Errorf("live migration peer certificate count is invalid")
		}
		certificate := state.PeerCertificates[0]
		now := time.Now().UTC()
		if now.Before(certificate.NotBefore) || !now.Before(certificate.NotAfter) {
			return fmt.Errorf("live migration peer certificate is expired")
		}
		digest := sha256.Sum256(certificate.Raw)
		if len(wanted) != len(digest) || subtle.ConstantTimeCompare(wanted, digest[:]) != 1 {
			return fmt.Errorf("live migration peer certificate differs")
		}
		return nil
	}, nil
}

type tunnelHello struct {
	SessionID           domain.LiveMigrationSessionID `json:"session_id"`
	Channel             string                        `json:"channel"`
	AuthorizationDigest string                        `json:"authorization_digest"`
}

type tunnelAccept struct {
	SessionID domain.LiveMigrationSessionID `json:"session_id"`
	Channel   string                        `json:"channel"`
}

func writeHello(writer io.Writer, value any) error {
	raw, err := json.Marshal(value)
	if err != nil || len(raw) == 0 || len(raw) > maximumHelloBytes {
		return fmt.Errorf("encode live migration tunnel frame")
	}
	var size [4]byte
	binary.BigEndian.PutUint32(size[:], uint32(len(raw)))
	if _, err := writer.Write(size[:]); err != nil {
		return err
	}
	_, err = writer.Write(raw)
	return err
}

func readFrame(reader io.Reader, target any) error {
	var size [4]byte
	if _, err := io.ReadFull(reader, size[:]); err != nil {
		return err
	}
	length := binary.BigEndian.Uint32(size[:])
	if length == 0 || length > maximumHelloBytes {
		return fmt.Errorf("live migration tunnel frame is oversized")
	}
	raw := make([]byte, length)
	if _, err := io.ReadFull(reader, raw); err != nil {
		return err
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		return err
	}
	if err := decoder.Decode(&struct{}{}); err != io.EOF {
		return fmt.Errorf("live migration tunnel frame has trailing data")
	}
	return nil
}

func proxy(ctx context.Context, left, right net.Conn) error {
	defer left.Close()
	defer right.Close()
	stop := context.AfterFunc(ctx, func() {
		_ = left.Close()
		_ = right.Close()
	})
	defer stop()
	errorsChannel := make(chan error, 2)
	copyDirection := func(destination, source net.Conn) {
		_, err := io.Copy(destination, source)
		if closer, ok := destination.(interface{ CloseWrite() error }); ok {
			err = errors.Join(err, closer.CloseWrite())
		}
		errorsChannel <- err
	}
	go copyDirection(right, left)
	go copyDirection(left, right)
	return errors.Join(<-errorsChannel, <-errorsChannel)
}

func (service *Service) closeListenersLocked(id domain.LiveMigrationSessionID) {
	listeners, exists := service.listeners[id]
	if !exists {
		return
	}
	if listeners.memory != nil {
		_ = listeners.memory.Close()
	}
	if listeners.disk != nil {
		_ = listeners.disk.Close()
	}
	clear(listeners.cloudInit)
	delete(service.listeners, id)
}

func (service *Service) load() error {
	entries, err := os.ReadDir(service.config.Root)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		path := filepath.Join(service.config.Root, entry.Name())
		var sealed sealedState
		if err := readJSON(path, &sealed); err != nil {
			return err
		}
		if sealed.Format != journalFormat || sealed.SessionID == "" ||
			(sealed.Role != nodeproto.LiveMigrationTunnelSource &&
				sealed.Role != nodeproto.LiveMigrationTunnelDestination) ||
			filepath.Base(path) != string(sealed.SessionID)+".json" {
			return fmt.Errorf("live migration journal identity is invalid")
		}
		raw, err := service.keyring.Open(credential.Envelope{CipherVersion: sealed.CipherVersion,
			KeyVersion: sealed.KeyVersion, Ciphertext: sealed.Ciphertext}, journalDomain,
			[]string{string(sealed.SessionID), string(sealed.Role), sealed.ExpiresAt.UTC().Format(time.RFC3339Nano)})
		if err != nil {
			return err
		}
		var state endpointState
		err = strictJSON(raw, &state)
		clear(raw)
		if err != nil || state.Format != journalFormat || state.Endpoint.Spec.SessionID != sealed.SessionID ||
			state.Endpoint.Role != sealed.Role || !state.Endpoint.Spec.ExpiresAt.Equal(sealed.ExpiresAt) ||
			state.Endpoint.Validate() != nil || state.CreatedAt.IsZero() || state.UpdatedAt.Before(state.CreatedAt) {
			return fmt.Errorf("stored live migration tunnel state is invalid")
		}
		service.states[sealed.SessionID] = &state
	}
	return nil
}

func (service *Service) saveLocked(state *endpointState) error {
	path := filepath.Join(service.config.Root, string(state.Endpoint.Spec.SessionID)+".json")
	raw, err := json.Marshal(state)
	if err != nil || len(raw) == 0 || len(raw) > maximumJournal {
		return service.reportJournalFailure(path, fmt.Errorf("encode live migration tunnel journal"))
	}
	defer clear(raw)
	expires := state.Endpoint.Spec.ExpiresAt.UTC()
	envelope, err := service.keyring.Seal(journalDomain,
		[]string{string(state.Endpoint.Spec.SessionID), string(state.Endpoint.Role), expires.Format(time.RFC3339Nano)}, raw)
	if err != nil {
		return service.reportJournalFailure(path, err)
	}
	sealed := sealedState{Format: journalFormat, SessionID: state.Endpoint.Spec.SessionID,
		Role: state.Endpoint.Role, ExpiresAt: expires, CipherVersion: envelope.CipherVersion,
		KeyVersion: envelope.KeyVersion, Ciphertext: envelope.Ciphertext}
	return service.reportJournalFailure(path, writeJSON(path, sealed))
}

func (service *Service) reportJournalFailure(path string, err error) error {
	if err != nil {
		select {
		case service.journalFailures <- fmt.Errorf("persist %s: %w", filepath.Base(path), err):
		default:
		}
	}
	return err
}

// replaceLocked keeps the in-memory tunnel state equal to the last journal
// mutation that completed. Callers must build updates from cloneState so an I/O
// failure cannot make a retry observe a transition that was never durable.
func (service *Service) replaceLocked(current, updated *endpointState) error {
	id := current.Endpoint.Spec.SessionID
	if id == "" || updated.Endpoint.Spec.SessionID != id || service.states[id] != current {
		clear(updated.PrivateKeyPEM)
		return ErrConflict
	}
	if err := service.saveLocked(updated); err != nil {
		clear(updated.PrivateKeyPEM)
		return err
	}
	clear(current.PrivateKeyPEM)
	service.states[id] = updated
	return nil
}

func generateIdentity(spec nodeproto.LiveMigrationTunnelSpec) ([]byte, []byte, string, error) {
	publicKey, privateKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, nil, "", err
	}
	serialLimit := new(big.Int).Lsh(big.NewInt(1), 128)
	serial, err := rand.Int(rand.Reader, serialLimit)
	if err != nil {
		clear(privateKey)
		return nil, nil, "", err
	}
	now := time.Now().UTC()
	template := &x509.Certificate{SerialNumber: serial,
		Subject:   pkix.Name{CommonName: "virtoka-live-migration-" + string(spec.SessionID)},
		NotBefore: now.Add(-time.Minute),
		// X.509 validity has second precision. Round up so the certificate
		// never expires before the nanosecond-precise session.
		NotAfter:              spec.ExpiresAt.UTC().Add(time.Second).Truncate(time.Second),
		KeyUsage:              x509.KeyUsageDigitalSignature,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth, x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true}
	raw, err := x509.CreateCertificate(rand.Reader, template, template, publicKey, privateKey)
	if err != nil {
		clear(privateKey)
		return nil, nil, "", err
	}
	encodedKey, err := x509.MarshalPKCS8PrivateKey(privateKey)
	clear(privateKey)
	if err != nil {
		return nil, nil, "", err
	}
	certificatePEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: raw})
	privateKeyPEM := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: encodedKey})
	clear(encodedKey)
	digest := sha256.Sum256(raw)
	return certificatePEM, privateKeyPEM, "sha256:" + hex.EncodeToString(digest[:]), nil
}

func targetAddress(raw string) (string, error) {
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Scheme != "tcp" || parsed.Host == "" || parsed.Path != "" ||
		parsed.RawQuery != "" || parsed.Fragment != "" {
		return "", ErrConflict
	}
	host, port, err := net.SplitHostPort(parsed.Host)
	if err != nil || host != "127.0.0.1" || port == "0" || port == "" {
		return "", ErrConflict
	}
	return parsed.Host, nil
}

func loopbackTarget(raw string) bool {
	_, err := targetAddress(raw)
	return err == nil
}

func loopbackURI(port uint16) string {
	if port == 0 {
		return ""
	}
	return "tcp://127.0.0.1:" + fmt.Sprint(port)
}

func listenerPort(listener net.Listener) uint16 {
	if listener == nil {
		return 0
	}
	return uint16(listener.Addr().(*net.TCPAddr).Port)
}

func sameEndpoint(left, right nodeproto.LiveMigrationTunnelEndpoint) bool {
	return left.Spec.Equal(right.Spec) && left.HostID == right.HostID && left.Role == right.Role &&
		left.Fingerprint == right.Fingerprint && left.MemoryPort == right.MemoryPort &&
		left.DiskPort == right.DiskPort && bytes.Equal(left.CertificatePEM, right.CertificatePEM)
}

func cloneEndpoint(endpoint nodeproto.LiveMigrationTunnelEndpoint) nodeproto.LiveMigrationTunnelEndpoint {
	endpoint.CertificatePEM = bytes.Clone(endpoint.CertificatePEM)
	return endpoint
}

func cloneAuthorization(value nodeproto.LiveMigrationTunnelAuthorization) nodeproto.LiveMigrationTunnelAuthorization {
	value.Source = cloneEndpoint(value.Source)
	value.Destination = cloneEndpoint(value.Destination)
	return value
}

func cloneState(value endpointState) endpointState {
	value.Endpoint = cloneEndpoint(value.Endpoint)
	value.PrivateKeyPEM = bytes.Clone(value.PrivateKeyPEM)
	if value.Authorization != nil {
		copyValue := cloneAuthorization(*value.Authorization)
		value.Authorization = &copyValue
	}
	return value
}

func secureDirectory(path string) error {
	if err := os.MkdirAll(path, 0o700); err != nil {
		return err
	}
	info, err := os.Lstat(path)
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("live migration journal root is unsafe")
	}
	return os.Chmod(path, 0o700)
}

func writeJSON(path string, value any) error {
	raw, err := json.Marshal(value)
	if err != nil || len(raw) == 0 || len(raw) > maximumJournal {
		return fmt.Errorf("encode live migration journal envelope")
	}
	temporary := path + ".new"
	fd, err := unix.Open(temporary, unix.O_WRONLY|unix.O_CREAT|unix.O_EXCL|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0o600)
	if errors.Is(err, unix.EEXIST) {
		if removeErr := os.Remove(temporary); removeErr != nil {
			return removeErr
		}
		fd, err = unix.Open(temporary, unix.O_WRONLY|unix.O_CREAT|unix.O_EXCL|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0o600)
	}
	if err != nil {
		return err
	}
	file := os.NewFile(uintptr(fd), temporary)
	_, writeErr := file.Write(raw)
	if writeErr == nil {
		writeErr = file.Sync()
	}
	writeErr = errors.Join(writeErr, file.Close())
	if writeErr != nil {
		_ = os.Remove(temporary)
		return writeErr
	}
	if err := os.Rename(temporary, path); err != nil {
		_ = os.Remove(temporary)
		return err
	}
	directory, err := os.Open(filepath.Dir(path))
	if err != nil {
		return err
	}
	return errors.Join(directory.Sync(), directory.Close())
}

func readJSON(path string, target any) error {
	fd, err := unix.Open(path, unix.O_RDONLY|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0)
	if err != nil {
		return err
	}
	file := os.NewFile(uintptr(fd), path)
	raw, readErr := io.ReadAll(io.LimitReader(file, maximumJournal+1))
	readErr = errors.Join(readErr, file.Close())
	if readErr != nil || len(raw) > maximumJournal {
		return errors.Join(readErr, fmt.Errorf("live migration journal is oversized"))
	}
	return strictJSON(raw, target)
}

func strictJSON(raw []byte, target any) error {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		return err
	}
	if err := decoder.Decode(&struct{}{}); err != io.EOF {
		return fmt.Errorf("live migration journal has trailing data")
	}
	return nil
}
