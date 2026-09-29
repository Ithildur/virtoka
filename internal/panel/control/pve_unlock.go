package control

import (
	"context"
	"crypto/sha256"
	"encoding/json/v2"
	"fmt"
	"time"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/nodeproto"
	"github.com/Ithildur/virtoka/internal/panel/store"
)

// PVEGuestLock is the current configuration lock and its Binding boundary.
type PVEGuestLock struct {
	BindingGeneration uint64                         `json:"binding_generation"`
	Observation       nodeproto.LifecycleObservation `json:"observation"`
}

func (service *OperationService) pveUnlockAccess(ctx context.Context, actor domain.AuthPrincipal, id domain.ServerID) (domain.ServerAccessFacts, error) {
	if (actor.Role != domain.RoleAdministrator && actor.Role != domain.RoleOperator) || !actor.HasScope("servers:write") {
		return domain.ServerAccessFacts{}, ErrForbidden
	}
	facts, err := service.store.ServerAccessFacts(ctx, id, service.now().UTC(), actor)
	if err != nil {
		return facts, err
	}
	if err := AuthorizeServer(actor, facts, domain.ActionServerRead); err != nil {
		return facts, err
	}
	if facts.Binding == nil || facts.Binding.PVE == nil {
		return facts, ErrCapabilityMissing
	}
	return facts, nil
}

// InspectPVELock reads host-local task and lock evidence through the authenticated Node.
func (service *OperationService) InspectPVELock(ctx context.Context, actor domain.AuthPrincipal, id domain.ServerID) (PVEGuestLock, error) {
	var result PVEGuestLock
	facts, err := service.pveUnlockAccess(ctx, actor, id)
	if err != nil {
		return result, err
	}
	if !facts.Capabilities.Has(domain.CapabilityServerUnlock) {
		return result, ErrCapabilityMissing
	}
	result.BindingGeneration = facts.Binding.Generation
	err = service.node.Call(ctx, facts.Binding.HostID, nodeproto.ProtocolBusinessV1, nodeproto.MethodPVEGuestLockGet, "",
		nodeproto.PVEGuestLockRequest{Target: nodeproto.ServerTarget{ServerID: id, IncarnationID: facts.Binding.IncarnationID, PVE: facts.Binding.PVE},
			BindingGeneration: facts.Binding.Generation}, &result.Observation)
	if err != nil {
		return result, recoveryNodeError(err)
	}
	return result, err
}

// UnlockPVEGuest accepts one revision-bound repair without changing any business-operation lock.
func (service *OperationService) UnlockPVEGuest(ctx context.Context, actor domain.AuthPrincipal, id domain.ServerID,
	selected domain.UnlockServerIntent, key, requestID string) (domain.Operation, bool, error) {
	if requestID == "" || len(requestID) > 128 || key == "" || len(key) > maximumIdempotencyKeyBytes {
		return domain.Operation{}, false, fmt.Errorf("%w: bounded request identities are required", store.ErrInvalid)
	}
	facts, err := service.pveUnlockAccess(ctx, actor, id)
	if err != nil {
		return domain.Operation{}, false, err
	}
	input, err := json.Marshal(selected)
	if err != nil {
		return domain.Operation{}, false, err
	}
	idempotency := domain.OperationIdempotency{Method: "POST", ResourceScope: "/api/v1/servers/" + string(id) + "/unlock",
		KeyHash: sha256.Sum256([]byte("virtoka:pve-unlock:v1\x00" + key)), ExpiresAt: service.now().UTC().Add(30 * 24 * time.Hour)}
	if operation, found, err := service.store.FindOperation(ctx, actor, idempotency, input); found || err != nil {
		return operation, found, err
	}
	if !actor.HasActionAuthentication(service.now().UTC(), dangerousReauthWindow) {
		return domain.Operation{}, false, recentAuthenticationError(actor)
	}
	if !facts.Capabilities.Has(domain.CapabilityServerUnlock) {
		return domain.Operation{}, false, ErrCapabilityMissing
	}
	if !facts.ProviderActive || !facts.HostControlReady {
		return domain.Operation{}, false, ErrHostUnreachable
	}
	return service.store.CreatePVEUnlockIntent(ctx, id, domain.OperationCreate{Type: domain.OperationTypeServerUnlock,
		Actor: principalRef(actor), Input: input, Idempotency: idempotency, RequestID: requestID, CancellationAllowed: true})
}
