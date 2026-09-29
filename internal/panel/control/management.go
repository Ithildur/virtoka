package control

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"time"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/outbound"
	"github.com/Ithildur/virtoka/internal/panel/reversedns"
	"github.com/Ithildur/virtoka/internal/panel/store"
)

// ManagementService owns mutable control-plane resources. It keeps HTTP out
// of domain transactions and applies role/scope checks before every write.
type ManagementService struct {
	store           *store.Platform
	now             func() time.Time
	reverseDNS      reversedns.Updater
	reverseDNSLocks *reversedns.AssignmentLocks
	imageSources    *outbound.Downloader
}

// Command identifies one idempotent non-secret mutation request.
type Command struct {
	Key       string
	RequestID string
}

// PublishDraft fixes one immutable revision.
type PublishDraft struct {
	ExpectedRevision uint64 `json:"expected_revision"`
}

// RetireRevision requires an auditable reason.
type RetireRevision struct {
	Reason string `json:"reason"`
}

// RevisionRetired is the factual result of preventing new revision use.
type RevisionRetired struct {
	ID        string    `json:"id"`
	RetiredAt time.Time `json:"retired_at"`
}

// NewManagementService constructs the administrative application service.
func NewManagementService(platform *store.Platform, reverseDNSLocks *reversedns.AssignmentLocks) (*ManagementService, error) {
	if platform == nil || reverseDNSLocks == nil {
		return nil, fmt.Errorf("management store and reverse DNS execution locks are required")
	}
	imageSources, err := outbound.NewDownloader(15 * time.Second)
	if err != nil {
		return nil, err
	}
	return &ManagementService{store: platform, now: time.Now,
		reverseDNS: reversedns.RFC2136{}, reverseDNSLocks: reverseDNSLocks, imageSources: imageSources}, nil
}

func requireManagement(actor domain.AuthPrincipal, scope string, roles ...domain.Role) error {
	if actor.ID == "" || !actor.HasScope(scope) || !slices.Contains(roles, actor.Role) {
		return ErrForbidden
	}
	return nil
}

func runCommand[T any](ctx context.Context, service *ManagementService, actor domain.AuthPrincipal, command Command,
	method, scope string, input any, status int, execute func(*store.PlatformTx) (T, error)) (T, bool, error) {
	var zero T
	if command.RequestID == "" || command.Key == "" || execute == nil {
		return zero, false, fmt.Errorf("%w: command identity is required", store.ErrInvalid)
	}
	raw, err := json.Marshal(input)
	if err != nil {
		return zero, false, fmt.Errorf("%w: command input is invalid", store.ErrInvalid)
	}
	var result T
	reused := false
	err = service.store.Write(ctx, func(tx *store.PlatformTx) error {
		receipt, err := tx.CommandReceipt(ctx, store.CommandRequest{
			PrincipalID: actor.ID, Method: method, Scope: scope, Key: command.Key,
			Input: raw, ExpiresAt: service.now().UTC().Add(7 * 24 * time.Hour),
		})
		if err != nil {
			return err
		}
		if receipt.Reused {
			reused = true
			return json.Unmarshal(receipt.Response, &result)
		}
		result, err = execute(tx)
		if err != nil {
			return err
		}
		response, err := json.Marshal(result)
		if err != nil {
			return err
		}
		return tx.CommitCommand(ctx, receipt, status, response)
	})
	return result, reused, err
}

func auditMutation(ctx context.Context, tx *store.PlatformTx, actor domain.AuthPrincipal, requestID, action string,
	resource domain.ResourceRef, before, after any) error {
	return auditMutationWithContext(ctx, tx, actor, requestID, action, resource, before, after, store.AuditCreate{})
}

func auditMutationWithContext(ctx context.Context, tx *store.PlatformTx, actor domain.AuthPrincipal,
	requestID, action string, resource domain.ResourceRef, before, after any, audit store.AuditCreate) error {
	beforeJSON, err := auditJSON(before)
	if err != nil {
		return err
	}
	afterJSON, err := auditJSON(after)
	if err != nil {
		return err
	}
	audit.RequestID = requestID
	audit.Actor = principalRef(actor)
	audit.Action = action
	audit.Resource = resource
	audit.Before = beforeJSON
	audit.After = afterJSON
	audit.Result = domain.AuditSucceeded
	_, err = tx.AppendAudit(ctx, audit)
	return err
}

func auditJSON(value any) (json.RawMessage, error) {
	if value == nil {
		return json.RawMessage(`{}`), nil
	}
	raw, err := json.Marshal(value)
	if err != nil {
		return nil, fmt.Errorf("encode redacted audit facts: %w", err)
	}
	return raw, nil
}
