package control

import (
	"context"
	"fmt"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/nodeproto"
)

// RemoteConsoleAccess is a reusable Native address and its existing VNC
// credential. Only an authenticated console-authorized caller may read it.
type RemoteConsoleAccess struct {
	Enabled  bool   `json:"enabled"`
	URL      string `json:"url,omitempty"`
	Password string `json:"password,omitempty"`
}

// RemoteAccess returns external connection details without creating a session
// or rotating the backend credential. PVE remains browser-console only.
func (service *ConsoleService) RemoteAccess(ctx context.Context, principal domain.AuthPrincipal,
	serverID domain.ServerID, requestID string) (RemoteConsoleAccess, error) {
	facts, err := service.repository.ServerAccessFacts(ctx, serverID, service.now().UTC(), principal)
	if err != nil {
		return RemoteConsoleAccess{}, err
	}
	if err := AuthorizeServer(principal, facts, domain.ActionServerConsole); err != nil {
		return RemoteConsoleAccess{}, err
	}
	if facts.Binding == nil || facts.Binding.Native == nil {
		return RemoteConsoleAccess{}, ErrCapabilityMissing
	}
	enabled, _, err := service.repository.RemoteVNCPolicy(ctx)
	if err != nil || !enabled {
		return RemoteConsoleAccess{}, err
	}
	assignment, err := service.repository.ConsoleAssignment(ctx, serverID)
	if err != nil {
		return RemoteConsoleAccess{}, err
	}
	if _, err := service.RemoteTarget(ctx, assignment); err != nil {
		return RemoteConsoleAccess{}, err
	}
	request := consoleRequest(*facts.Binding)
	metadata, err := service.credentials(ctx, facts.Binding.HostID, request)
	if err != nil {
		return RemoteConsoleAccess{}, err
	}
	if metadata.Validate() != nil || !metadata.Target.Equal(request.Target) || metadata.BindingGeneration != request.BindingGeneration {
		return RemoteConsoleAccess{}, fmt.Errorf("Node returned invalid Console credentials")
	}
	if metadata.Password == "" {
		return RemoteConsoleAccess{}, ErrCapabilityMissing
	}
	if err := service.repository.AppendConsoleAudit(ctx, requestID, principal, *facts.Binding, "console.remote.credentials", domain.AuditSucceeded); err != nil {
		return RemoteConsoleAccess{}, err
	}
	return RemoteConsoleAccess{Enabled: true, Password: metadata.Password,
		URL: "/api/v1/remote-console/" + assignment}, nil
}

// RemoteTarget resolves the current route before reserving connection capacity.
// The external client authenticates to VNC; it is not a logged-in Panel user.
func (service *ConsoleService) RemoteTarget(ctx context.Context, assignmentID string) (ConsoleLease, error) {
	enabled, revision, err := service.repository.RemoteVNCPolicy(ctx)
	if err != nil {
		return ConsoleLease{}, err
	}
	if !enabled || assignmentID == "" {
		return ConsoleLease{}, ErrForbidden
	}
	facts, err := service.repository.RemoteConsoleFacts(ctx, assignmentID)
	if err != nil {
		return ConsoleLease{}, err
	}
	owner := domain.AuthPrincipal{Kind: domain.PrincipalKindUser, ID: string(facts.OwnerID), Role: domain.RoleUser}
	if facts.Binding == nil || facts.Binding.Native == nil ||
		AuthorizeServer(owner, facts, domain.ActionServerConsole) != nil {
		return ConsoleLease{}, ErrForbidden
	}
	return ConsoleLease{ServerID: facts.Server.ID, Binding: *facts.Binding, BindingGeneration: facts.Binding.Generation,
		AssignmentID: assignmentID, PolicyRevision: revision,
		Principal: domain.AuthPrincipal{Kind: domain.PrincipalKindSystem, ID: "remote_vnc"}}, nil
}

// OpenRemote connects an already resolved Native target and records an anonymous
// external connection. It never supplies the password to the external client.
func (service *ConsoleService) OpenRemote(ctx context.Context, lease ConsoleLease, requestID string) (ConsoleLease, error) {
	if lease.AssignmentID == "" || !service.StillAuthorized(ctx, lease) {
		return ConsoleLease{}, ErrForbidden
	}
	request := consoleRequest(lease.Binding)
	relay, metadata, err := service.open(ctx, lease.Binding.HostID, request)
	if err != nil {
		return ConsoleLease{}, err
	}
	if relay == nil || metadata.Validate() != nil || !metadata.Target.Equal(request.Target) || metadata.BindingGeneration != request.BindingGeneration {
		if relay != nil {
			_ = relay.Cancel()
		}
		return ConsoleLease{}, fmt.Errorf("Node returned invalid Console metadata")
	}
	if metadata.Password == "" {
		_ = relay.Cancel()
		return ConsoleLease{}, ErrCapabilityMissing
	}
	if err := service.repository.AppendConsoleAudit(ctx, requestID, lease.Principal, lease.Binding, "console.remote.open", domain.AuditAccepted); err != nil {
		_ = relay.Cancel()
		return ConsoleLease{}, err
	}
	lease.Relay = relay
	return lease, nil
}

func consoleRequest(binding domain.ServerBinding) nodeproto.ConsoleOpenRequest {
	return nodeproto.ConsoleOpenRequest{Target: nodeproto.ServerTarget{ServerID: binding.ServerID,
		IncarnationID: binding.IncarnationID, PVE: binding.PVE, Native: binding.Native}, BindingGeneration: binding.Generation}
}
