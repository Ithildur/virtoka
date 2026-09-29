package control

import (
	"context"
	"fmt"
	"time"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/nodeproto"
)

// ConsoleRelay is the byte-oriented half of the typed Node Console method.
// The target, method, deadline, limits and digests remain owned by nodeclient.
type ConsoleRelay interface {
	Send([]byte) error
	Receive() ([]byte, error)
	Close() error
	Cancel() error
}

// ConsoleOpenFunc opens one authenticated Node stream for the current Binding.
type ConsoleOpenFunc func(context.Context, domain.HostID, nodeproto.ConsoleOpenRequest) (ConsoleRelay, nodeproto.ConsoleOpenResponse, error)

// ConsoleCredentialsFunc reads the Native service credential without opening a relay.
type ConsoleCredentialsFunc func(context.Context, domain.HostID, nodeproto.ConsoleOpenRequest) (nodeproto.ConsoleOpenResponse, error)

// ConsoleRepository is the current authorization and audit boundary.
type ConsoleRepository interface {
	ServerAccessFacts(context.Context, domain.ServerID, time.Time, domain.AuthPrincipal) (domain.ServerAccessFacts, error)
	PrincipalBySessionID(context.Context, string, domain.UserID, time.Time) (domain.AuthPrincipal, error)
	AppendConsoleAudit(context.Context, string, domain.AuthPrincipal, domain.ServerBinding, string, domain.AuditResult) error
	RemoteVNCPolicy(context.Context) (bool, uint64, error)
	ConsoleAssignment(context.Context, domain.ServerID) (string, error)
	RemoteConsoleFacts(context.Context, string) (domain.ServerAccessFacts, error)
}

// ConsoleLease owns one in-memory connection. Password is returned only to
// noVNC; external connections supply their own RFB credential.
type ConsoleLease struct {
	Relay             ConsoleRelay
	Password          string
	ServerID          domain.ServerID
	BindingGeneration uint64
	Principal         domain.AuthPrincipal
	SessionID         string
	Binding           domain.ServerBinding
	AssignmentID      string
	PolicyRevision    uint64
}

// ConsoleService performs the same Owner/policy/capability decision used by
// the rest of the API before opening any Host stream.
type ConsoleService struct {
	repository  ConsoleRepository
	open        ConsoleOpenFunc
	credentials ConsoleCredentialsFunc
	now         func() time.Time
}

// NewConsoleService constructs the narrow Console application service.
func NewConsoleService(repository ConsoleRepository, open ConsoleOpenFunc, credentials ConsoleCredentialsFunc) (*ConsoleService, error) {
	if repository == nil || open == nil || credentials == nil {
		return nil, fmt.Errorf("Console repository, opener and credential reader are required")
	}
	return &ConsoleService{repository: repository, open: open, credentials: credentials, now: time.Now}, nil
}

// Open authorizes fresh Server facts, opens the exact current generation and
// commits a secret-free audit fact before exposing the relay.
func (service *ConsoleService) Open(ctx context.Context, principal domain.AuthPrincipal, serverID domain.ServerID, requestID string) (ConsoleLease, error) {
	return service.openBrowser(ctx, principal, serverID, requestID, false)
}

// OpenSerial opens a QEMU guest's serial stream under the browser Console grant.
func (service *ConsoleService) OpenSerial(ctx context.Context, principal domain.AuthPrincipal, serverID domain.ServerID, requestID string) (ConsoleLease, error) {
	return service.openBrowser(ctx, principal, serverID, requestID, true)
}

func (service *ConsoleService) openBrowser(ctx context.Context, principal domain.AuthPrincipal, serverID domain.ServerID, requestID string, serial bool) (ConsoleLease, error) {
	if serverID == "" || requestID == "" || principal.SessionID == "" || principal.Kind == domain.PrincipalKindAPIToken {
		return ConsoleLease{}, ErrForbidden
	}
	facts, err := service.repository.ServerAccessFacts(ctx, serverID, service.now().UTC(), principal)
	if err != nil {
		return ConsoleLease{}, err
	}
	if err := AuthorizeServer(principal, facts, domain.ActionServerConsole); err != nil || facts.Binding == nil {
		return ConsoleLease{}, ErrForbidden
	}
	if serial && facts.Binding.PVE != nil && facts.Binding.PVE.GuestType != domain.PVEGuestTypeQEMU {
		return ConsoleLease{}, ErrCapabilityMissing
	}
	target := nodeproto.ServerTarget{
		ServerID: serverID, IncarnationID: facts.Binding.IncarnationID,
		PVE: facts.Binding.PVE, Native: facts.Binding.Native,
	}
	request := nodeproto.ConsoleOpenRequest{Target: target, BindingGeneration: facts.Binding.Generation, Serial: serial}
	relay, metadata, err := service.open(ctx, facts.Binding.HostID, request)
	if err != nil {
		return ConsoleLease{}, err
	}
	if relay == nil || metadata.Validate() != nil || !metadata.Target.Equal(target) || metadata.BindingGeneration != facts.Binding.Generation || metadata.Serial != serial {
		if relay != nil {
			_ = relay.Cancel()
		}
		return ConsoleLease{}, fmt.Errorf("Node returned invalid Console metadata")
	}
	if err := service.repository.AppendConsoleAudit(ctx, requestID, principal, *facts.Binding, "console.open", domain.AuditAccepted); err != nil {
		_ = relay.Cancel()
		return ConsoleLease{}, err
	}
	return ConsoleLease{
		Relay: relay, Password: metadata.Password, ServerID: serverID,
		BindingGeneration: facts.Binding.Generation, Principal: principal,
		SessionID: principal.SessionID, Binding: *facts.Binding,
	}, nil
}

// StillAuthorized re-reads session, ownership, administrative state,
// capability and Binding generation for an established WebSocket.
func (service *ConsoleService) StillAuthorized(ctx context.Context, lease ConsoleLease) bool {
	if lease.AssignmentID != "" {
		current, err := service.RemoteTarget(ctx, lease.AssignmentID)
		return err == nil && current.PolicyRevision == lease.PolicyRevision &&
			current.Binding.ID == lease.Binding.ID && current.BindingGeneration == lease.BindingGeneration
	}
	principal, err := service.repository.PrincipalBySessionID(ctx, lease.SessionID, lease.Principal.ImpersonatedUserID(), service.now().UTC())
	if err != nil || principal.Kind != lease.Principal.Kind || principal.ID != lease.Principal.ID {
		return false
	}
	// WebSocket requests have no portal header; keep the ticket's user boundary.
	if lease.Principal.Role == domain.RoleUser {
		principal.Role = domain.RoleUser
		principal.OwnerScopeID = domain.UserID(principal.ID)
	}
	facts, err := service.repository.ServerAccessFacts(ctx, lease.ServerID, service.now().UTC(), principal)
	return err == nil && facts.Binding != nil && facts.Binding.Generation == lease.BindingGeneration &&
		AuthorizeServer(principal, facts, domain.ActionServerConsole) == nil
}

// RecordClose writes a bounded outcome without Console bytes or secrets.
func (service *ConsoleService) RecordClose(ctx context.Context, lease ConsoleLease, requestID string, clean bool) error {
	result := domain.AuditFailed
	if clean {
		result = domain.AuditSucceeded
	}
	action := "console.close"
	if lease.AssignmentID != "" {
		action = "console.remote.close"
	}
	return service.repository.AppendConsoleAudit(ctx, requestID, lease.Principal, lease.Binding, action, result)
}
