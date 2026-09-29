package control

import (
	"context"
	"crypto/sha256"
	"fmt"
	"slices"
	"time"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/panel/store"
)

// PreallocateServer reserves an uninstalled Server's product and placement.
func (service *ManagementService) PreallocateServer(ctx context.Context, actor domain.AuthPrincipal, command Command, input domain.ProvisionServerIntent) (domain.Server, bool, error) {
	if err := requireManagement(actor, "servers:write", domain.RoleAdministrator, domain.RoleOperator); err != nil {
		return domain.Server{}, false, err
	}
	const scope = "/api/v1/servers/preallocations"
	now := service.now().UTC()
	idempotency := domain.OperationIdempotency{
		Method: "POST", ResourceScope: scope, ExpiresAt: now.Add(7 * 24 * time.Hour),
		KeyHash: sha256.Sum256(append([]byte("virtoka:operation-idempotency:v1\x00"), []byte(command.Key)...)),
	}
	return runCommand(ctx, service, actor, command, "POST", scope, input, 201, func(tx *store.PlatformTx) (domain.Server, error) {
		server, err := tx.CreatePreallocation(ctx, input, principalRef(actor), command.RequestID, idempotency, now.Add(-2*time.Minute))
		if err != nil {
			return domain.Server{}, err
		}
		if err := auditMutation(ctx, tx, actor, command.RequestID, "server.preallocate", domain.ResourceRef{Kind: domain.ResourceKindServer, ID: string(server.ID)}, nil, server); err != nil {
			return domain.Server{}, err
		}
		return server, nil
	})
}

// PreallocateVFServer binds the WHMCS service and reservation in one transaction.
func (service *ManagementService) PreallocateVFServer(ctx context.Context, actor domain.AuthPrincipal, requestID, ref string, numbers map[string]int64) (domain.ServerID, error) {
	if err := requireManagement(actor, "servers:write", domain.RoleAdministrator, domain.RoleOperator); err != nil {
		return "", err
	}
	now := service.now().UTC()
	create := store.ProvisioningIntentCreate{
		Actor: principalRef(actor), RequestID: requestID, CapacityFreshAfter: now.Add(-2 * time.Minute),
		Idempotency: domain.OperationIdempotency{
			Method: "POST", ResourceScope: "/api/vf/v1/servers", ExpiresAt: now.Add(7 * 24 * time.Hour),
			KeyHash: sha256.Sum256([]byte("whmcs:" + ref)),
		},
	}
	var id domain.ServerID
	err := service.store.Write(ctx, func(tx *store.PlatformTx) error {
		server, reused, err := tx.VFService(ctx, ref, numbers, create)
		if err != nil {
			return err
		}
		id = server.ID
		if reused {
			return nil
		}
		return auditMutation(ctx, tx, actor, requestID, "server.preallocate", domain.ResourceRef{Kind: domain.ResourceKindServer, ID: string(id)}, nil, server)
	})
	return id, err
}

// CancelPreallocation removes an unsubmitted installation target.
func (service *ManagementService) CancelPreallocation(ctx context.Context, actor domain.AuthPrincipal, command Command, serverID domain.ServerID) (domain.Server, bool, error) {
	if err := requireManagement(actor, "servers:write", domain.RoleAdministrator, domain.RoleOperator); err != nil {
		return domain.Server{}, false, err
	}
	return runCommand(ctx, service, actor, command, "DELETE", "/api/v1/servers/"+string(serverID)+"/preallocation", nil, 200, func(tx *store.PlatformTx) (domain.Server, error) {
		before, err := tx.GetServer(ctx, serverID)
		if err != nil {
			return domain.Server{}, err
		}
		after, err := tx.CancelPreallocation(ctx, serverID)
		if err != nil {
			return domain.Server{}, err
		}
		if err := auditMutation(ctx, tx, actor, command.RequestID, "server.preallocation.cancel", domain.ResourceRef{Kind: domain.ResourceKindServer, ID: string(serverID)}, before, after); err != nil {
			return domain.Server{}, err
		}
		return after, nil
	})
}

// SuspendPreallocation disables or restores first installation for an unbuilt server.
func (service *ManagementService) SuspendPreallocation(ctx context.Context, actor domain.AuthPrincipal, command Command, id domain.ServerID, suspended bool) error {
	if err := requireManagement(actor, "servers:write", domain.RoleAdministrator, domain.RoleOperator); err != nil {
		return err
	}
	return service.store.Write(ctx, func(tx *store.PlatformTx) error {
		if err := tx.SuspendPreallocation(ctx, id, suspended); err != nil {
			return err
		}
		return auditMutation(ctx, tx, actor, command.RequestID, "server.preallocation.suspend", domain.ResourceRef{Kind: domain.ResourceKindServer, ID: string(id)}, !suspended, suspended)
	})
}

// InstallPreallocation starts the Owner's first installation on the frozen target.
func (service *ManagementService) InstallPreallocation(ctx context.Context, actor domain.AuthPrincipal, command Command, serverID domain.ServerID, input domain.InstallServerIntent) (store.ProvisioningIntentResult, error) {
	if !actor.HasScope("servers:read") || !actor.HasScope("servers:write") || actor.Role != domain.RoleUser {
		return store.ProvisioningIntentResult{}, ErrForbidden
	}
	facts, err := service.store.ServerAccessFacts(ctx, serverID, service.now().UTC(), actor)
	if err != nil {
		return store.ProvisioningIntentResult{}, err
	}
	if !principalOwnsServer(actor, facts.OwnerID) {
		return store.ProvisioningIntentResult{}, ErrForbidden
	}
	if facts.InstallationPending && !slices.Contains(AllowedServerActions(actor, facts), domain.ActionServerInstall) {
		return store.ProvisioningIntentResult{}, ErrForbidden
	}
	if command.Key == "" || len(command.Key) > maximumIdempotencyKeyBytes || command.RequestID == "" {
		return store.ProvisioningIntentResult{}, fmt.Errorf("%w: request ID and idempotency key are required", store.ErrInvalid)
	}
	keyHash := sha256.Sum256(append([]byte("virtoka:operation-idempotency:v1\x00"), []byte(command.Key)...))
	return service.store.InstallPreallocation(ctx, serverID, facts.OwnerID, input, store.ProvisioningIntentCreate{
		Actor: principalRef(actor), RequestID: command.RequestID,
		Idempotency:        domain.OperationIdempotency{Method: "POST", ResourceScope: "/api/v1/servers/" + string(serverID) + "/actions/install", KeyHash: keyHash, ExpiresAt: service.now().UTC().Add(7 * 24 * time.Hour)},
		CapacityFreshAfter: service.now().UTC().Add(-2 * time.Minute),
	})
}
