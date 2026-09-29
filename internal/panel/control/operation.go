package control

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"time"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/panel/store"
)

// OperationService owns user-visible task control without coupling dispatch
// internals to HTTP.
type OperationService struct {
	store   *store.Platform
	servers *ServerService
	node    OperationNode
	now     func() time.Time
}

// ResolveMigration creates a separate authenticated administrative
// decision. The uncertain parent remains locked until the dispatcher proves
// both exact endpoints and completes the selected path.
func (service *OperationService) ResolveMigration(ctx context.Context,
	actor domain.AuthPrincipal, id domain.OperationID,
	decision domain.NativeMigrationResolveDecision, key, requestID string) (domain.Operation, bool, error) {
	if id == "" || key == "" || len(key) > 256 || requestID == "" || len(requestID) > 128 ||
		(decision != domain.NativeMigrationKeepSource && decision != domain.NativeMigrationKeepDestination) {
		return domain.Operation{}, false, fmt.Errorf("%w: bounded resolution decision and request identities are required", store.ErrInvalid)
	}
	parent, serverID, err := service.operationAccess(ctx, actor, id, true)
	if err != nil {
		return domain.Operation{}, false, err
	}
	if (actor.Role != domain.RoleAdministrator && actor.Role != domain.RoleOperator) ||
		parent.Type != domain.OperationTypeServerMigrate || serverID == "" {
		return domain.Operation{}, false, ErrOperationUncertain
	}
	if !actor.HasActionAuthentication(service.now().UTC(), 10*time.Minute) {
		return domain.Operation{}, false, recentAuthenticationError(actor)
	}
	keyHash := sha256.Sum256(append([]byte("virtoka:migration-resolution:v1\x00"), []byte(key)...))
	input, err := json.Marshal(struct {
		Decision domain.NativeMigrationResolveDecision `json:"decision"`
	}{Decision: decision})
	if err != nil {
		return domain.Operation{}, false, err
	}
	create := domain.OperationCreate{Type: domain.OperationTypeServerMigrateResolve,
		Actor: domain.PrincipalRef{Kind: actor.Kind, ID: actor.ID, Role: actor.Role}, Input: input,
		Idempotency: domain.OperationIdempotency{Method: "POST",
			ResourceScope: "/api/v1/operations/" + string(id) + "/resolve-migration",
			KeyHash:       keyHash, ExpiresAt: service.now().UTC().Add(30 * 24 * time.Hour)},
		RequestID: requestID}
	if operation, found, err := service.store.FindOperation(ctx, actor, create.Idempotency, input); found || err != nil {
		return operation, found, err
	}
	if parent.State != domain.OperationStateUncertain {
		return domain.Operation{}, false, ErrOperationUncertain
	}
	return service.store.CreateNativeMigrationResolution(ctx, id, decision, create)
}

// Read returns one Operation only inside the current principal boundary.
func (service *OperationService) Read(ctx context.Context, actor domain.AuthPrincipal, id domain.OperationID) (domain.Operation, error) {
	operation, _, err := service.operationAccess(ctx, actor, id, false)
	return operation, err
}

// ClaimSecret consumes one successful Operation output after rechecking the
// current principal boundary. Plaintext exists only for the returned call.
func (service *OperationService) ClaimSecret(ctx context.Context, actor domain.AuthPrincipal,
	id domain.OperationID, purpose domain.OperationSecretPurpose, requestID string) ([]byte, error) {
	operation, serverID, err := service.operationAccess(ctx, actor, id, false)
	if err != nil {
		return nil, err
	}
	if requestID == "" || len(requestID) > 128 ||
		(actor.Role != domain.RoleAdministrator && actor.Role != domain.RoleOperator && actor.Role != domain.RoleUser) ||
		operation.State != domain.OperationStateSucceeded || serverID == "" {
		return nil, ErrForbidden
	}
	actorOwnsOperation := operation.Actor.Kind == actor.Kind && operation.Actor.ID == actor.ID
	switch purpose {
	case domain.OperationSecretInitialCredential:
		var input struct {
			InitialCredential *struct {
				Username string `json:"username"`
			} `json:"initial_credential"`
		}
		if (operation.Type != domain.OperationTypeServerProvision && operation.Type != domain.OperationTypeServerReinstall) ||
			json.Unmarshal(operation.Input, &input) != nil || input.InitialCredential == nil {
			return nil, ErrForbidden
		}
	case domain.OperationSecretRescueCredential:
		if operation.Type != domain.OperationTypeServerRescueEnter {
			return nil, ErrForbidden
		}
	default:
		return nil, ErrForbidden
	}
	if actor.Role != domain.RoleUser && !actorOwnsOperation {
		return nil, ErrForbidden
	}
	if len(operation.Resources) == 0 {
		return nil, fmt.Errorf("stored secret-bearing Operation has no audit resource")
	}
	now := service.now().UTC()
	if !actor.HasActionAuthentication(now, 10*time.Minute) {
		return nil, recentAuthenticationError(actor)
	}
	var expectedOwner domain.UserID
	if actor.Role == domain.RoleUser {
		facts, err := service.store.ServerAccessFacts(ctx, serverID, now, actor)
		if err != nil {
			return nil, err
		}
		if err := AuthorizeServer(actor, facts, domain.ActionServerRead); err != nil {
			return nil, err
		}
		expectedOwner = facts.OwnerID
		owner := principalOwnsServer(actor, expectedOwner)
		if expectedOwner == "" || (!actorOwnsOperation && !owner) {
			return nil, ErrForbidden
		}
		if purpose == domain.OperationSecretInitialCredential && owner && facts.Binding != nil {
			_, plaintext, err := service.store.RevealServerCredential(ctx, serverID,
				facts.Binding.Generation, expectedOwner, id, principalRef(actor), requestID)
			return plaintext, err
		}
	}
	var plaintext []byte
	err = service.store.Write(ctx, func(tx *store.PlatformTx) error {
		var claimErr error
		plaintext, claimErr = tx.ClaimOutputOperationSecret(ctx, id, purpose, expectedOwner)
		if claimErr != nil {
			return claimErr
		}
		after, _ := json.Marshal(map[string]any{"purpose": purpose, "state": domain.OperationSecretStateClaimed})
		_, claimErr = tx.AppendAudit(ctx, store.AuditCreate{
			RequestID: requestID, Actor: principalRef(actor), Action: "operation.secret.claimed",
			Resource: operation.Resources[0], OperationID: operation.ID,
			BindingGeneration: operation.BindingGeneration, After: after, Result: domain.AuditSucceeded,
		})
		return claimErr
	})
	if err != nil {
		clear(plaintext)
		return nil, err
	}
	return plaintext, nil
}

// NewOperationService constructs task control over the durable fact store.
func NewOperationService(platform *store.Platform, servers *ServerService, node OperationNode) (*OperationService, error) {
	if platform == nil || servers == nil || node == nil {
		return nil, fmt.Errorf("Operation service dependencies are required")
	}
	return &OperationService{store: platform, servers: servers, node: node, now: time.Now}, nil
}

// Cancel records cancellation intent after checking the current Owner boundary.
func (service *OperationService) Cancel(ctx context.Context, actor domain.AuthPrincipal, id domain.OperationID, key, requestID string) (domain.Operation, bool, error) {
	operation, serverID, err := service.operationAccess(ctx, actor, id, true)
	if err != nil {
		return domain.Operation{}, false, err
	}
	if operation.State == domain.OperationStateUncertain {
		return domain.Operation{}, false, ErrOperationUncertain
	}
	var updated domain.Operation
	var reused bool
	err = service.store.Write(ctx, func(tx *store.PlatformTx) error {
		receipt, err := tx.CommandReceipt(ctx, store.CommandRequest{
			PrincipalID: actor.ID, Method: "POST", Scope: "/api/v1/operations/" + string(id) + "/cancel",
			Key: key, Input: json.RawMessage(`{}`), ExpiresAt: service.now().UTC().Add(7 * 24 * time.Hour),
		})
		if err != nil {
			return err
		}
		if receipt.Reused {
			reused = true
			return json.Unmarshal(receipt.Response, &updated)
		}
		updated, err = tx.RequestOperationCancel(ctx, operation.ID)
		if err != nil {
			return err
		}
		_, err = tx.AppendAudit(ctx, store.AuditCreate{
			RequestID: requestID, Actor: principalRef(actor), Action: "operation.cancel",
			Resource:    domain.ResourceRef{Kind: domain.ResourceKindServer, ID: string(serverID)},
			OperationID: operation.ID, After: json.RawMessage(`{"cancel_requested":true}`),
			Result: domain.AuditAccepted,
		})
		if err != nil {
			return err
		}
		response, err := json.Marshal(updated)
		if err != nil {
			return err
		}
		return tx.CommitCommand(ctx, receipt, 202, response)
	})
	return updated, reused, err
}

// Retry creates a fresh Operation and preserves the immutable source record.
func (service *OperationService) Retry(ctx context.Context, actor domain.AuthPrincipal, id domain.OperationID, key, requestID string) (domain.Operation, bool, error) {
	operation, serverID, err := service.operationAccess(ctx, actor, id, true)
	if err != nil {
		return domain.Operation{}, false, err
	}
	if operation.State == domain.OperationStateUncertain {
		return domain.Operation{}, false, ErrOperationUncertain
	}
	return service.servers.RetryAction(ctx, actor, operation, ServerActionRequest{
		ServerID: serverID, Input: operation.Input, IdempotencyKey: key, RequestID: requestID,
	})
}

// ResolveNotExecuted consumes a positive Node absence proof. It does not let
// an administrator assert success or delete uncertain backend resources.
func (service *OperationService) ResolveNotExecuted(ctx context.Context, actor domain.AuthPrincipal, id domain.OperationID, key, requestID string) (domain.Operation, bool, error) {
	if id == "" || key == "" || len(key) > 256 || requestID == "" || len(requestID) > 128 {
		return domain.Operation{}, false, fmt.Errorf("%w: bounded Operation, idempotency, and request identities are required", store.ErrInvalid)
	}
	_, serverID, err := service.operationAccess(ctx, actor, id, true)
	if err != nil {
		return domain.Operation{}, false, err
	}
	if actor.Role != domain.RoleAdministrator && actor.Role != domain.RoleOperator {
		return domain.Operation{}, false, ErrOperationUncertain
	}
	if !actor.HasActionAuthentication(service.now().UTC(), 10*time.Minute) {
		return domain.Operation{}, false, recentAuthenticationError(actor)
	}
	var resolved domain.Operation
	reused := false
	err = service.store.Write(ctx, func(tx *store.PlatformTx) error {
		receipt, err := tx.CommandReceipt(ctx, store.CommandRequest{
			PrincipalID: actor.ID, Method: "POST", Scope: "/api/v1/operations/" + string(id) + "/resolve-not-executed",
			Key: key, Input: json.RawMessage(`{}`), ExpiresAt: service.now().UTC().Add(30 * 24 * time.Hour),
		})
		if err != nil {
			return err
		}
		if receipt.Reused {
			reused = true
			return json.Unmarshal(receipt.Response, &resolved)
		}
		resolved, err = tx.ConfirmOperationNotExecuted(ctx, id)
		if err != nil {
			return err
		}
		resource := domain.ResourceRef{Kind: domain.ResourceKindAuthentication, ID: string(id)}
		if serverID != "" {
			resource = domain.ResourceRef{Kind: domain.ResourceKindServer, ID: string(serverID)}
		}
		_, err = tx.AppendAudit(ctx, store.AuditCreate{
			RequestID: requestID, Actor: principalRef(actor), Action: "operation.resolve_not_executed",
			Resource: resource, OperationID: id, After: json.RawMessage(`{"outcome":"not_executed"}`),
			Result: domain.AuditSucceeded,
		})
		if err != nil {
			return err
		}
		response, err := json.Marshal(resolved)
		if err != nil {
			return err
		}
		return tx.CommitCommand(ctx, receipt, 200, response)
	})
	return resolved, reused, err
}

func (service *OperationService) operationAccess(ctx context.Context, actor domain.AuthPrincipal, id domain.OperationID, control bool) (domain.Operation, domain.ServerID, error) {
	operation, err := service.store.GetOperationHistory(ctx, id)
	if err != nil {
		return domain.Operation{}, "", err
	}
	if actor.Role == domain.RoleUser {
		if control && operation.Type == domain.OperationTypeHostNICPolicyApply {
			return domain.Operation{}, "", ErrForbidden
		}
		if _, internal, rolloutErr := service.store.NativeConfigRollout(ctx, id); rolloutErr != nil {
			return domain.Operation{}, "", rolloutErr
		} else if internal {
			return domain.Operation{}, "", ErrForbidden
		}
	}
	serverID, err := service.store.OperationServerID(ctx, operation)
	if err != nil {
		return domain.Operation{}, "", err
	}
	if serverID == "" || actor.Role != domain.RoleUser {
		if !operationRoleAllowed(actor.Role, control) || serverID != "" && !actor.HasScope("servers:read") {
			return domain.Operation{}, "", ErrForbidden
		}
		return operation, serverID, nil
	}
	if !actor.HasScope("servers:read") {
		return domain.Operation{}, "", ErrForbidden
	}
	userID := domain.UserID(actor.ID)
	if actor.Kind == domain.PrincipalKindAPIToken {
		userID = actor.OwnerScopeID
	}
	allowed, err := service.store.UserCanReadServer(ctx, serverID, userID, service.now().UTC())
	if err != nil {
		return domain.Operation{}, "", err
	}
	if !allowed || control && (operation.Actor.Kind != actor.Kind || operation.Actor.ID != actor.ID) {
		return domain.Operation{}, "", ErrForbidden
	}
	return operation, serverID, nil
}

func operationRoleAllowed(role domain.Role, control bool) bool {
	if role == domain.RoleAdministrator || role == domain.RoleOperator {
		return true
	}
	return !control && (role == domain.RoleSupport || role == domain.RoleViewer)
}

func principalRef(actor domain.AuthPrincipal) domain.PrincipalRef {
	return domain.PrincipalRef{Kind: actor.Kind, ID: actor.ID, Role: actor.Role}
}
