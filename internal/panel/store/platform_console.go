package store

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/Ithildur/virtoka/internal/domain"
)

// RemoteVNCPolicy reads the global external-access switch and its revision.
func (s *Platform) RemoteVNCPolicy(ctx context.Context) (bool, uint64, error) {
	var enabled bool
	var revision uint64
	err := s.db.QueryRowContext(ctx, `SELECT value_json::boolean, revision
		FROM system_settings WHERE key = 'remote_vnc_enabled'`).Scan(&enabled, &revision)
	return enabled, revision, err
}

// ConsoleAssignment identifies the current ownership interval used in the
// external address. It changes on transfer without storing another URL token.
func (s *Platform) ConsoleAssignment(ctx context.Context, serverID domain.ServerID) (string, error) {
	var id string
	err := s.db.QueryRowContext(ctx, `SELECT id FROM server_assignments
		WHERE server_id = ? AND effective_until IS NULL AND effective_from <= ?`,
		serverID, databaseTime(time.Now().UTC())).Scan(&id)
	if errorsIsNoRows(err) {
		return "", ErrNotFound
	}
	return id, err
}

// RemoteConsoleFacts resolves only a current assignment owned by an active
// account. The caller still applies the shared Server console policy.
func (s *Platform) RemoteConsoleFacts(ctx context.Context, assignmentID string) (domain.ServerAccessFacts, error) {
	var serverID domain.ServerID
	var ownerID domain.UserID
	now := time.Now().UTC()
	err := s.db.QueryRowContext(ctx, `SELECT assignment.server_id, assignment.owner_id
		FROM server_assignments assignment JOIN users owner ON owner.id = assignment.owner_id
		WHERE assignment.id = ? AND assignment.effective_until IS NULL
		AND assignment.effective_from <= ? AND owner.lifecycle = 'active'`,
		assignmentID, databaseTime(now)).Scan(&serverID, &ownerID)
	if errorsIsNoRows(err) {
		return domain.ServerAccessFacts{}, ErrNotFound
	}
	if err != nil {
		return domain.ServerAccessFacts{}, err
	}
	principal := domain.AuthPrincipal{Kind: domain.PrincipalKindUser, ID: string(ownerID), Role: domain.RoleUser}
	facts, err := s.ServerAccessFacts(ctx, serverID, now, principal)
	if err != nil {
		return domain.ServerAccessFacts{}, err
	}
	current, err := s.ConsoleAssignment(ctx, serverID)
	if err != nil {
		return domain.ServerAccessFacts{}, err
	}
	if current != assignmentID || facts.OwnerID != ownerID {
		return domain.ServerAccessFacts{}, fmt.Errorf("%w: Console ownership changed", ErrNotFound)
	}
	return facts, nil
}

// AppendConsoleAudit records only platform identities and the Binding
// generation. Console ticket, PVE password, port and byte contents never enter
// the durable audit trail.
func (s *Platform) AppendConsoleAudit(ctx context.Context, requestID string, actor domain.AuthPrincipal, binding domain.ServerBinding, action string, result domain.AuditResult) error {
	state, err := json.Marshal(map[string]any{
		"provider_id":        binding.ProviderID,
		"host_id":            binding.HostID,
		"binding_generation": binding.Generation,
	})
	if err != nil {
		return err
	}
	return s.Write(ctx, func(tx *PlatformTx) error {
		_, err := tx.AppendAudit(ctx, AuditCreate{
			RequestID: requestID,
			Actor:     domain.PrincipalRef{Kind: actor.Kind, ID: actor.ID, Role: actor.Role},
			Action:    action,
			Resource:  domain.ResourceRef{Kind: domain.ResourceKindServer, ID: string(binding.ServerID)},
			ServerID:  binding.ServerID, ProviderID: binding.ProviderID, HostID: binding.HostID,
			BindingGeneration: binding.Generation, After: state, Result: result,
		})
		return err
	})
}
