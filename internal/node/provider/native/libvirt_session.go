package native

import (
	"context"
	"fmt"
	"net"
	"sync"
	"time"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/node/provider"
	libvirt "github.com/digitalocean/go-libvirt"
	"github.com/digitalocean/go-libvirt/socket/dialers"
)

type migrationConnectionStep uint8

const (
	migrationConnectionBegin migrationConnectionStep = iota
	migrationConnectionContinue
	migrationConnectionFinish
)

// libvirt ties CHANGE_PROTECTION and the incoming QEMU to the client connection.
// This owner spans Begin/Perform/Confirm or Prepare/Finish, including idle gaps.
// The durable phase journal owns replay decisions; a lost connection is not reopened.
type libvirtMigration struct {
	ctx    context.Context
	cancel context.CancelFunc
	mu     sync.Mutex
	conn   net.Conn
	client *libvirt.Libvirt
}

func (backend *LibvirtBackend) migration(ctx context.Context, id domain.LiveMigrationSessionID,
	expires time.Time, step migrationConnectionStep, action func(Session) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	backend.migrationMu.Lock()
	if backend.closed {
		backend.migrationMu.Unlock()
		return provider.ErrProviderUnavailable
	}
	entry := backend.migrations[id]
	if step == migrationConnectionBegin {
		if entry != nil {
			backend.migrationMu.Unlock()
			return provider.ErrProviderBusy
		}
		lifetime, cancel := context.WithDeadline(context.Background(), expires)
		entry = &libvirtMigration{ctx: lifetime, cancel: cancel}
		if backend.migrations == nil {
			backend.migrations = make(map[domain.LiveMigrationSessionID]*libvirtMigration)
		}
		backend.migrations[id] = entry
		context.AfterFunc(lifetime, func() { backend.releaseMigration(id, entry) })
	}
	backend.migrationMu.Unlock()
	if entry == nil {
		return fmt.Errorf("%w: live migration control connection is absent", provider.ErrProviderUnavailable)
	}
	deadline, _ := entry.ctx.Deadline()
	if !deadline.Equal(expires) {
		return provider.ErrOwnershipConflict
	}
	err := entry.run(ctx, backend, step, action)
	if err != nil || step == migrationConnectionFinish {
		backend.releaseMigration(id, entry)
	}
	return err
}

func (entry *libvirtMigration) run(ctx context.Context, backend *LibvirtBackend,
	step migrationConnectionStep, action func(Session) error) error {
	entry.mu.Lock()
	defer entry.mu.Unlock()
	if err := entry.ctx.Err(); err != nil {
		return err
	}
	call, cancel := context.WithCancel(ctx)
	stopLifetime := context.AfterFunc(entry.ctx, cancel)
	defer stopLifetime()
	defer cancel()
	if err := call.Err(); err != nil {
		return err
	}
	if entry.conn == nil {
		if step != migrationConnectionBegin {
			return fmt.Errorf("%w: live migration control connection is not open", provider.ErrProviderUnavailable)
		}
		connection, err := backend.dial(call)
		if err != nil {
			return fmt.Errorf("%w: connect migration libvirt session: %w", provider.ErrProviderUnavailable, err)
		}
		entry.conn = connection
	}
	interrupted := make(chan struct{})
	stopCall := context.AfterFunc(call, func() {
		_ = entry.conn.Close()
		close(interrupted)
	})
	defer func() {
		if !stopCall() {
			<-interrupted
		}
	}()
	deadline, _ := entry.ctx.Deadline()
	if requested, ok := ctx.Deadline(); ok && requested.Before(deadline) {
		deadline = requested
	}
	if entry.client == nil {
		handshakeDeadline := time.Now().Add(backend.timeout)
		if deadline.Before(handshakeDeadline) {
			handshakeDeadline = deadline
		}
		if err := entry.conn.SetDeadline(handshakeDeadline); err != nil {
			return err
		}
		entry.client = libvirt.NewWithDialer(dialers.NewAlreadyConnected(entry.conn))
		if err := entry.client.ConnectToURI(libvirt.QEMUSystem); err != nil {
			return fmt.Errorf("%w: open migration qemu:///system: %w", provider.ErrProviderUnavailable, err)
		}
	}
	if err := entry.conn.SetDeadline(deadline); err != nil {
		return err
	}
	err := action(&libvirtSession{client: entry.client})
	if call.Err() != nil {
		return call.Err()
	}
	if entry.ctx.Err() != nil {
		return entry.ctx.Err()
	}
	if err != nil {
		return err
	}
	// A request deadline must not close the connection while the next phase is pending.
	lifetimeDeadline, _ := entry.ctx.Deadline()
	return entry.conn.SetDeadline(lifetimeDeadline)
}

func (backend *LibvirtBackend) closeMigration(id domain.LiveMigrationSessionID) {
	backend.migrationMu.Lock()
	entry := backend.migrations[id]
	backend.migrationMu.Unlock()
	if entry != nil {
		backend.releaseMigration(id, entry)
	}
}

func (backend *LibvirtBackend) releaseMigration(id domain.LiveMigrationSessionID, entry *libvirtMigration) {
	entry.close()
	backend.migrationMu.Lock()
	if backend.migrations[id] == entry {
		delete(backend.migrations, id)
	}
	backend.migrationMu.Unlock()
}

func (entry *libvirtMigration) close() {
	// Cancel before waiting: active libvirt RPCs must be interrupted, not drained
	// for the entire migration lifetime during shutdown or explicit resolution.
	entry.cancel()
	entry.mu.Lock()
	defer entry.mu.Unlock()
	if entry.conn != nil {
		_ = entry.conn.Close()
	}
	if entry.client != nil {
		<-entry.client.Disconnected()
	}
}

// Close releases live migration control connections owned by this Node process.
func (backend *LibvirtBackend) Close() error {
	backend.migrationMu.Lock()
	backend.closed = true
	entries := backend.migrations
	backend.migrations = nil
	backend.migrationMu.Unlock()
	for _, entry := range entries {
		entry.cancel()
	}
	for _, entry := range entries {
		entry.close()
	}
	return nil
}
