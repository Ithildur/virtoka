// Package dataplane implements the purpose-bound Node-to-Node object stream.
// It deliberately has no generic proxy, URL fetch, or filesystem-path API.
package dataplane

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/nodeproto"
)

const (
	maximumStateBytes      = 256 << 10
	endpointRecoveryPeriod = 2 * time.Second
	sourceRetryMinimum     = time.Second
	sourceRetryMaximum     = 30 * time.Second
	peerIdleTimeout        = 2 * time.Minute
	acceptRetryMinimum     = 5 * time.Millisecond
	acceptRetryMaximum     = time.Second
	terminalCleanupPeriod  = time.Hour
)

var (
	// ErrCapabilityMissing means the configured Node data-plane service is not
	// available. Peer network failures remain recoverable endpoint state.
	ErrCapabilityMissing  = errors.New("direct Node data plane is unavailable")
	ErrConflict           = errors.New("DataTransfer state conflicts")
	errPeerAuthentication = errors.New("DataTransfer peer authentication failed")
	errPeerProtocol       = errors.New("DataTransfer peer protocol is invalid")
)

// Resolver opens one already-authorized local Provider object. Implementations
// must validate Provider identity, generated object name, and ownership before
// returning a descriptor opened without following symlinks.
type Resolver interface {
	OpenDataTransferSource(context.Context, nodeproto.DataTransferObject) (*os.File, error)
	OpenDataTransferDestination(context.Context, nodeproto.DataTransferObject) (*os.File, error)
	FinalizeDataTransferDestination(context.Context, nodeproto.DataTransferObject,
		domain.ObjectManifest) error
	ReleaseDataTransferObject(nodeproto.DataTransferObject) error
}

// Config fixes the root-owned journal and Node-selected listener range.
type Config struct {
	Root          string
	ListenHost    string
	FirstPort     uint16
	LastPort      uint16
	DialTimeout   time.Duration
	StreamTimeout time.Duration
}

// Service owns all ephemeral certificates and listeners on one Node.
type Service struct {
	config         Config
	resolver       Resolver
	now            func() time.Time
	dial           func(context.Context, string) (net.Conn, error)
	recoveryPeriod time.Duration
	retryMinimum   time.Duration
	retryMaximum   time.Duration
	peerTimeout    time.Duration

	mu              sync.Mutex
	states          map[domain.DataTransferID]*endpointState
	listeners       map[domain.DataTransferID]net.Listener
	reserved        map[domain.DataTransferID]net.Listener
	running         map[domain.DataTransferID]bool
	sourceStop      map[domain.DataTransferID]context.CancelFunc
	ctx             context.Context
	journalFailures map[domain.DataTransferID]struct{}

	workerMu sync.Mutex
	stopping bool
	workers  sync.WaitGroup
}

// New opens the root-only durable endpoint journal. Listeners are resumed by
// Start only after the Daemon has completed its own startup checks.
func New(config Config, resolver Resolver) (*Service, error) {
	if !filepath.IsAbs(config.Root) || resolver == nil ||
		config.ListenHost != "0.0.0.0" && config.ListenHost != "::" ||
		config.FirstPort == 0 || config.LastPort < config.FirstPort ||
		config.LastPort-config.FirstPort > 255 ||
		config.DialTimeout < time.Second || config.DialTimeout > time.Minute ||
		config.StreamTimeout < time.Minute || config.StreamTimeout > 24*time.Hour {
		return nil, fmt.Errorf("DataTransfer service configuration is invalid")
	}
	if err := prepareRoot(config.Root); err != nil {
		return nil, err
	}
	service := &Service{
		config: config, resolver: resolver, now: time.Now,
		states:          make(map[domain.DataTransferID]*endpointState),
		listeners:       make(map[domain.DataTransferID]net.Listener),
		reserved:        make(map[domain.DataTransferID]net.Listener),
		running:         make(map[domain.DataTransferID]bool),
		sourceStop:      make(map[domain.DataTransferID]context.CancelFunc),
		journalFailures: make(map[domain.DataTransferID]struct{}),
		recoveryPeriod:  endpointRecoveryPeriod,
		retryMinimum:    sourceRetryMinimum,
		retryMaximum:    sourceRetryMaximum,
		peerTimeout:     peerIdleTimeout,
	}
	dialer := net.Dialer{Timeout: config.DialTimeout, KeepAlive: 30 * time.Second}
	service.dial = func(ctx context.Context, address string) (net.Conn, error) {
		return dialer.DialContext(ctx, "tcp", address)
	}
	if err := service.load(); err != nil {
		return nil, err
	}
	return service, nil
}

// JournalReady reports whether every DataTransfer with a failed journal
// mutation has since persisted successfully. An unrelated successful transfer
// must not hide a background persistence failure.
func (service *Service) JournalReady() bool {
	service.mu.Lock()
	defer service.mu.Unlock()
	return len(service.journalFailures) == 0
}

// Start restores destination listeners and source workers from their durable
// states. Authorized sources are not started until Begin records that the
// Manager committed the transfer; transferring and uncertain sources already
// crossed that boundary and are therefore safe to resume locally.
func (service *Service) Start(ctx context.Context) error {
	if ctx == nil || ctx.Err() != nil {
		return fmt.Errorf("DataTransfer service context is unavailable")
	}
	service.mu.Lock()
	if service.ctx != nil {
		service.mu.Unlock()
		return fmt.Errorf("DataTransfer service already started")
	}
	service.ctx = ctx
	for id, state := range service.states {
		if state.Role != nodeproto.DataTransferDestination ||
			!destinationCanListen(state.State) && state.State != domain.DataTransferStatePending {
			continue
		}
		if !state.Identity.ExpiresAt.After(service.now().UTC()) {
			if err := service.expireLocked(state); err != nil {
				service.mu.Unlock()
				return fmt.Errorf("expire DataTransfer %s during recovery: %w", id, err)
			}
			continue
		}
		var err error
		if state.State == domain.DataTransferStatePending {
			err = service.reserveListenerLocked(id, state)
			if err == nil {
				err = service.saveLocked(state)
			}
		} else {
			err = service.listenLocked(id, state)
		}
		if err != nil {
			if persistErr := service.transitionLocked(state, domain.DataTransferStateUncertain, "listener_unavailable"); persistErr != nil {
				service.mu.Unlock()
				return errors.Join(fmt.Errorf("restore DataTransfer %s listener: %w", id, err), persistErr)
			}
		}
	}
	service.mu.Unlock()
	if !service.launch(func() { service.maintain(ctx) }) {
		return fmt.Errorf("DataTransfer service is stopping")
	}
	return nil
}

// Wait prevents new workers and blocks until every peer connection and source
// copy has observed Daemon cancellation and recorded its durable interruption.
func (service *Service) Wait() {
	service.workerMu.Lock()
	service.stopping = true
	service.workerMu.Unlock()
	service.workers.Wait()
}

func (service *Service) launch(run func()) bool {
	service.workerMu.Lock()
	defer service.workerMu.Unlock()
	if service.stopping {
		return false
	}
	service.workers.Add(1)
	go func() {
		defer service.workers.Done()
		run()
	}()
	return true
}

func (service *Service) maintain(ctx context.Context) {
	defer func() {
		service.mu.Lock()
		for id, listener := range service.listeners {
			_ = listener.Close()
			delete(service.listeners, id)
		}
		for id, listener := range service.reserved {
			_ = listener.Close()
			delete(service.reserved, id)
		}
		service.mu.Unlock()
	}()
	service.recoverEndpoints(ctx)
	service.cleanupTerminalJournals()
	recoveryTicker := time.NewTicker(service.recoveryPeriod)
	cleanupTicker := time.NewTicker(terminalCleanupPeriod)
	defer recoveryTicker.Stop()
	defer cleanupTicker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-recoveryTicker.C:
			service.recoverEndpoints(ctx)
		case <-cleanupTicker.C:
			service.cleanupTerminalJournals()
		}
	}
}

// cleanupTerminalJournals bounds keyless endpoint facts independently from
// Manager reachability. The grace period preserves enough time for a Panel
// that lost the final acknowledgement to reconcile the authoritative result.
func (service *Service) cleanupTerminalJournals() {
	service.mu.Lock()
	defer service.mu.Unlock()
	cutoff := service.now().UTC().Add(-domain.DataTransferJournalRetention)
	for id, state := range service.states {
		if !transferTerminal(state.State) || state.UpdatedAt.After(cutoff) || service.running[id] {
			continue
		}
		_ = service.destroyTerminalLocked(id)
	}
}

func (service *Service) recoverEndpoints(ctx context.Context) {
	if ctx.Err() != nil {
		return
	}
	service.mu.Lock()
	type sourceResume struct {
		id  domain.DataTransferID
		ctx context.Context
	}
	resume := make([]sourceResume, 0)
	for id, state := range service.states {
		if err := service.expireIfNeededLocked(state); err != nil {
			continue
		}
		switch state.Role {
		case nodeproto.DataTransferSource:
			if !service.running[id] &&
				(state.State == domain.DataTransferStateTransferring || state.State == domain.DataTransferStateUncertain) {
				workerContext, stop := context.WithCancel(ctx)
				service.running[id] = true
				service.sourceStop[id] = stop
				resume = append(resume, sourceResume{id: id, ctx: workerContext})
			}
		case nodeproto.DataTransferDestination:
			if service.listeners[id] != nil || !destinationCanListen(state.State) {
				continue
			}
			if err := service.listenLocked(id, state); err != nil {
				_ = service.transitionLocked(state, domain.DataTransferStateUncertain, "listener_unavailable")
			}
		}
	}
	service.mu.Unlock()
	for _, source := range resume {
		if service.launch(func() { service.runSourceWorker(source.ctx, source.id) }) {
			continue
		}
		service.mu.Lock()
		if stop := service.sourceStop[source.id]; stop != nil {
			stop()
		}
		delete(service.sourceStop, source.id)
		delete(service.running, source.id)
		service.mu.Unlock()
	}
}
