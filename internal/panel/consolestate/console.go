package consolestate

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"sync"
	"time"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/panel/control"
	"github.com/Ithildur/virtoka/internal/panel/httpboundary"
)

const (
	consoleTicketTTL        = 30 * time.Second
	consoleMaximumSessions  = 200
	consoleMaximumPerUser   = 4
	consoleMaximumPerServer = 2
)

// Registry owns pending Console tickets, their timers and concurrency reservations.
type Registry struct {
	mu        sync.Mutex
	sessions  map[string]*pendingConsole
	principal map[string]int
	server    map[domain.ServerID]int
	total     int
}

type consoleSlot struct {
	principalKey string
	serverID     domain.ServerID
	released     bool
	committed    bool
}

type pendingConsole struct {
	id         string
	ticketHash [sha256.Size]byte
	lease      control.ConsoleLease
	expiresAt  time.Time
	claimed    bool
	timer      *time.Timer
	slot       *consoleSlot
}

// NewRegistry creates an independent Console ticket registry.
func NewRegistry() *Registry {
	return &Registry{
		sessions:  make(map[string]*pendingConsole),
		principal: make(map[string]int), server: make(map[domain.ServerID]int),
	}
}

// Reserve reserves capacity for one principal and Server; the opaque slot belongs to this registry.
func (registry *Registry) Reserve(principal domain.AuthPrincipal, serverID domain.ServerID) (*consoleSlot, error) {
	key := string(principal.Kind) + ":" + principal.ID
	registry.mu.Lock()
	defer registry.mu.Unlock()
	if registry.total >= consoleMaximumSessions || registry.principal[key] >= consoleMaximumPerUser ||
		registry.server[serverID] >= consoleMaximumPerServer {
		return nil, fmt.Errorf("Console concurrency limit reached")
	}
	slot := &consoleSlot{principalKey: key, serverID: serverID}
	registry.total++
	registry.principal[key]++
	registry.server[serverID]++
	return slot, nil
}

// ReleaseSlot releases a reservation when opening its Console fails.
func (registry *Registry) ReleaseSlot(slot *consoleSlot) {
	if slot == nil {
		return
	}
	registry.mu.Lock()
	defer registry.mu.Unlock()
	registry.releaseSlotLocked(slot)
}

func (registry *Registry) releaseSlotLocked(slot *consoleSlot) {
	if slot.released {
		return
	}
	slot.released = true
	registry.total--
	registry.principal[slot.principalKey]--
	if registry.principal[slot.principalKey] == 0 {
		delete(registry.principal, slot.principalKey)
	}
	registry.server[slot.serverID]--
	if registry.server[slot.serverID] == 0 {
		delete(registry.server, slot.serverID)
	}
}

// Register binds an opened lease to its reservation and starts ticket expiry.
func (registry *Registry) Register(slot *consoleSlot, lease control.ConsoleLease, now time.Time) (string, string, time.Time, error) {
	idRaw := make([]byte, 16)
	ticketRaw := make([]byte, 32)
	if _, err := rand.Read(idRaw); err != nil {
		registry.ReleaseSlot(slot)
		return "", "", time.Time{}, err
	}
	if _, err := rand.Read(ticketRaw); err != nil {
		registry.ReleaseSlot(slot)
		return "", "", time.Time{}, err
	}
	id := "console_" + hex.EncodeToString(idRaw)
	ticket := base64.RawURLEncoding.EncodeToString(ticketRaw)
	hash := consoleTicketHash(ticket)
	expiresAt := now.UTC().Add(consoleTicketTTL)
	lease.Password = ""
	entry := &pendingConsole{id: id, ticketHash: hash, lease: lease, expiresAt: expiresAt, slot: slot}
	registry.mu.Lock()
	if slot == nil || slot.released || slot.committed {
		registry.mu.Unlock()
		return "", "", time.Time{}, fmt.Errorf("Console reservation is invalid")
	}
	slot.committed = true
	entry.timer = time.AfterFunc(consoleTicketTTL, func() { registry.expire(id) })
	registry.sessions[id] = entry
	registry.mu.Unlock()
	return id, ticket, expiresAt, nil
}

func (registry *Registry) expire(id string) {
	registry.mu.Lock()
	entry := registry.sessions[id]
	// A timer callback may already be waiting for the lock when Claim stops it.
	// Once claimed, only the connected session owns the lease lifetime.
	if entry == nil || entry.claimed {
		registry.mu.Unlock()
		return
	}
	registry.removeLocked(id)
	registry.mu.Unlock()
	_ = entry.lease.Relay.Cancel()
}

// Claim consumes the ticket only for the session and effective user that opened it.
func (registry *Registry) Claim(id, ticket string, identity httpboundary.Identity, now time.Time) (control.ConsoleLease, bool) {
	actual := consoleTicketHash(ticket)
	registry.mu.Lock()
	defer registry.mu.Unlock()
	entry := registry.sessions[id]
	if entry == nil || entry.claimed || !now.UTC().Before(entry.expiresAt) || !identity.CookieAuth ||
		identity.Session.ID != entry.lease.SessionID || identity.Principal.Kind != entry.lease.Principal.Kind ||
		identity.Principal.ID != entry.lease.Principal.ID ||
		identity.Principal.ImpersonatorID != entry.lease.Principal.ImpersonatorID ||
		subtle.ConstantTimeCompare(actual[:], entry.ticketHash[:]) != 1 {
		return control.ConsoleLease{}, false
	}
	entry.claimed = true
	clear(entry.ticketHash[:])
	if entry.timer != nil {
		entry.timer.Stop()
	}
	return entry.lease, true
}

// Remove removes a ticket and releases its reserved capacity.
func (registry *Registry) Remove(id string) *pendingConsole {
	registry.mu.Lock()
	defer registry.mu.Unlock()
	return registry.removeLocked(id)
}

func (registry *Registry) removeLocked(id string) *pendingConsole {
	entry := registry.sessions[id]
	if entry == nil {
		return nil
	}
	delete(registry.sessions, id)
	if entry.timer != nil {
		entry.timer.Stop()
	}
	registry.releaseSlotLocked(entry.slot)
	return entry
}

func consoleTicketHash(ticket string) [sha256.Size]byte {
	return sha256.Sum256(append([]byte("virtoka-panel:console-ticket:v1\x00"), []byte(ticket)...))
}
