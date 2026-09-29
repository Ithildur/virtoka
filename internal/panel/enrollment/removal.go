package enrollment

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/nodeproto"
	"github.com/Ithildur/virtoka/internal/panel/nodeclient"
	"github.com/Ithildur/virtoka/internal/panel/store"
)

// SetHostMaintenance changes the reversible operator switch without changing
// enrollment or removal lifecycle.
func (service *Service) SetHostMaintenance(ctx context.Context, hostID domain.HostID,
	maintenance bool, audit AuditContext) (domain.Host, error) {
	if err := validateAudit(audit); err != nil {
		return domain.Host{}, err
	}
	lock := service.hostLock(hostID)
	lock.Lock()
	defer lock.Unlock()
	var host domain.Host
	err := service.store.Write(ctx, func(tx *store.PlatformTx) error {
		current, err := tx.GetHost(ctx, hostID)
		if err != nil {
			return err
		}
		if current.Lifecycle != domain.HostLifecycleEnrolled {
			return fmt.Errorf("%w: Host is not enrolled", store.ErrConflict)
		}
		if current.Maintenance == maintenance {
			host = current
			return nil
		}
		host, err = tx.SetHostMaintenance(ctx, hostID, maintenance)
		if err != nil {
			return err
		}
		return appendAudit(ctx, tx, audit, "host.maintenance.changed", host)
	})
	return host, err
}

// ErrHostOffline requires confirmation before removing an unreachable Node.
var ErrHostOffline = errors.New("Host is offline; confirm removal")

// RemoveHost revokes Host trust and removes an eligible Host. Unreachable Nodes
// require explicit confirmation to complete removal in the Panel.
func (service *Service) RemoveHost(ctx context.Context, hostID domain.HostID,
	idempotencyKey string, confirmOffline bool, audit AuditContext) (domain.Operation, error) {
	if err := validateAudit(audit); err != nil {
		return domain.Operation{}, err
	}
	if idempotencyKey == "" || len(idempotencyKey) > 256 {
		return domain.Operation{}, fmt.Errorf("bounded idempotency key is required")
	}
	lock := service.hostLock(hostID)
	lock.Lock()
	defer lock.Unlock()
	input, _ := json.Marshal(map[string]any{"host_id": hostID})
	idempotency := domain.OperationIdempotency{
		Method: "POST", ResourceScope: fmt.Sprintf("/api/v1/hosts/%d/remove", hostID),
		KeyHash:   sha256.Sum256(append([]byte("virtoka:operation-idempotency:v1\x00"), []byte(idempotencyKey)...)),
		ExpiresAt: time.Now().UTC().Add(7 * 24 * time.Hour),
	}
	actor := domain.AuthPrincipal{Kind: audit.Actor.Kind, ID: audit.Actor.ID, Role: audit.Actor.Role}
	if operation, found, err := service.store.FindOperation(ctx, actor, idempotency, input); err != nil {
		return domain.Operation{}, err
	} else if found {
		return service.resumeHostRemovalLocked(ctx, operation, confirmOffline, audit)
	}
	if operation, err := service.store.PendingHostRemoval(ctx, hostID); err == nil {
		return service.resumeHostRemovalLocked(ctx, operation, confirmOffline, audit)
	} else if !errors.Is(err, store.ErrNotFound) {
		return domain.Operation{}, err
	}
	host, err := service.store.GetHost(ctx, hostID)
	if err != nil {
		return domain.Operation{}, err
	}
	if host.Lifecycle == domain.HostLifecyclePending {
		if err := service.CancelPairing(ctx, hostID, audit); err != nil && !errors.Is(err, ErrPairingNotFound) {
			return domain.Operation{}, err
		}
		host, err = service.store.GetHost(ctx, hostID)
		if err != nil {
			return domain.Operation{}, err
		}
	}
	if host.Lifecycle != domain.HostLifecyclePending && host.Lifecycle != domain.HostLifecycleEnrolled {
		return domain.Operation{}, fmt.Errorf("%w: Host has been removed", store.ErrConflict)
	}
	var generation uint64
	if identity, err := service.store.ActiveHostIdentity(ctx, hostID); err == nil {
		generation = uint64(identity.Generation)
	} else if !errors.Is(err, store.ErrNotFound) {
		return domain.Operation{}, err
	}
	var operation domain.Operation
	err = service.store.Write(ctx, func(tx *store.PlatformTx) error {
		if err := tx.PrepareHostRemoval(ctx, hostID); err != nil {
			return err
		}
		var err error
		operation, _, err = tx.CreateOperation(ctx, domain.OperationCreate{
			Type: domain.OperationTypeHostRemove, Actor: audit.Actor, Input: input,
			Resources: []domain.ResourceRef{
				{Kind: domain.ResourceKindProvider, ID: string(host.ProviderID)},
				{Kind: domain.ResourceKindHost, ID: fmt.Sprint(hostID)},
			},
			Locks: []domain.OperationLock{{
				Resource:   domain.ResourceRef{Kind: domain.ResourceKindHost, ID: fmt.Sprint(hostID)},
				Generation: generation,
			}},
			RetryAllowed: true,
			Idempotency:  idempotency,
			RequestID:    audit.RequestID,
		})
		return err
	})
	if err != nil {
		return domain.Operation{}, err
	}
	return service.resumeHostRemovalLocked(ctx, operation, confirmOffline, audit)
}

// ResumeHostRemovals advances removals that crossed or may have crossed the
// one-way Node key boundary before a Panel restart.
func (service *Service) ResumeHostRemovals(ctx context.Context) error {
	ids, err := service.store.ListPendingHostRemovals(ctx, 500)
	if err != nil {
		return err
	}
	var result error
	for _, id := range ids {
		if ctx.Err() != nil {
			break
		}
		operation, err := service.store.GetOperation(ctx, id)
		if err != nil {
			result = errors.Join(result, err)
			continue
		}
		var input struct {
			HostID domain.HostID `json:"host_id"`
		}
		if err := json.Unmarshal(operation.Input, &input); err != nil || input.HostID <= 0 {
			result = errors.Join(result, fmt.Errorf("stored Host removal intent is invalid"))
			continue
		}
		lock := service.hostLock(input.HostID)
		lock.Lock()
		_, err = service.resumeHostRemovalLocked(ctx, operation, false, AuditContext{
			RequestID: "system:host-removal:" + string(id),
			Actor:     domain.PrincipalRef{Kind: domain.PrincipalKindSystem, ID: "host-removal-reconciler"},
		})
		lock.Unlock()
		if err != nil && ctx.Err() == nil && !errors.Is(err, ErrHostOffline) {
			result = errors.Join(result, err)
		}
	}
	return result
}

func (service *Service) resumeHostRemovalLocked(ctx context.Context, operation domain.Operation,
	confirmOffline bool, audit AuditContext) (domain.Operation, error) {
	if operation.Type != domain.OperationTypeHostRemove {
		return operation, fmt.Errorf("Operation is not a Host removal")
	}
	if operation.State.Terminal() {
		return operation, nil
	}
	var input struct {
		HostID domain.HostID `json:"host_id"`
	}
	if err := json.Unmarshal(operation.Input, &input); err != nil || input.HostID <= 0 {
		return operation, fmt.Errorf("stored Host removal intent is invalid")
	}
	host, err := service.store.GetHost(ctx, input.HostID)
	if err != nil {
		return operation, err
	}
	operation, err = service.beginHostRemoval(ctx, operation)
	if err != nil {
		return operation, err
	}
	if host.Lifecycle == domain.HostLifecyclePending {
		return service.completeHostRemoval(ctx, operation, host, audit)
	}
	request := nodeproto.HostRemovalRequest{InstallationID: host.InstallationID}
	active, err := service.store.ActiveHostIdentity(ctx, host.ID)
	if err == nil {
		request.PublicKey = active.PublicKey
	} else if !errors.Is(err, store.ErrNotFound) {
		return operation, err
	}
	var prepared nodeproto.HostRemovalResponse
	if err := service.node.Call(ctx, host.ID, nodeproto.ProtocolMaintenanceV1,
		nodeproto.MethodHostRemovalPrepare, operation.ID, request, &prepared); err != nil {
		if ctx.Err() != nil {
			return operation, ctx.Err()
		}
		if nodeclient.IsUnavailable(err) {
			if confirmOffline {
				return service.completeHostRemoval(ctx, operation, host, audit)
			}
			pending, pendingErr := service.leaveHostRemovalPending(ctx, operation, "host_offline_confirmation_required")
			return pending, errors.Join(ErrHostOffline, pendingErr)
		}
		return service.leaveHostRemovalPending(ctx, operation, "node_remove_prepare_failed")
	}
	if prepared.Validate() != nil || prepared.InstallationID != host.InstallationID ||
		prepared.OperationID != string(operation.ID) || prepared.Phase != "prepared" {
		return service.leaveHostRemovalPending(ctx, operation, "node_remove_prepare_invalid")
	}
	var removed nodeproto.HostRemovalResponse
	if err := service.node.Call(ctx, host.ID, nodeproto.ProtocolMaintenanceV1,
		nodeproto.MethodHostRemovalCommit, operation.ID, request, &removed); err != nil {
		if ctx.Err() != nil {
			return operation, ctx.Err()
		}
		if nodeclient.IsUnavailable(err) {
			if confirmOffline {
				return service.completeHostRemoval(ctx, operation, host, audit)
			}
			pending, pendingErr := service.leaveHostRemovalPending(ctx, operation, "host_offline_confirmation_required")
			return pending, errors.Join(ErrHostOffline, pendingErr)
		}
		return service.leaveHostRemovalPending(ctx, operation, "node_remove_commit_uncertain")
	}
	if removed.Validate() != nil || removed.InstallationID != host.InstallationID ||
		removed.OperationID != string(operation.ID) || removed.Phase != "removed" {
		return service.leaveHostRemovalPending(ctx, operation, "node_remove_commit_invalid")
	}
	return service.completeHostRemoval(ctx, operation, host, audit)
}

func (service *Service) beginHostRemoval(ctx context.Context, operation domain.Operation) (domain.Operation, error) {
	if operation.State != domain.OperationStateQueued {
		return operation, nil
	}
	err := service.store.Write(ctx, func(tx *store.PlatformTx) error {
		var err error
		operation, err = tx.StartOperation(ctx, operation.ID, "removal_preflight")
		if err != nil {
			return err
		}
		return tx.AppendOperationStep(ctx, operation.ID, "removal_preflight", "started", json.RawMessage(`{}`))
	})
	return operation, err
}

func (service *Service) leaveHostRemovalPending(ctx context.Context, operation domain.Operation,
	reason string) (domain.Operation, error) {
	err := service.store.Write(ctx, func(tx *store.PlatformTx) error {
		current, err := tx.GetOperation(ctx, operation.ID)
		if err != nil {
			return err
		}
		if current.State == domain.OperationStateUncertain && current.ErrorCode == reason {
			operation = current
			return nil
		}
		detail, _ := json.Marshal(map[string]string{"reason": reason})
		if err := tx.AppendOperationStep(ctx, operation.ID, "identity_revoke_pending", "uncertain", detail); err != nil {
			return err
		}
		operation, err = tx.FinishOperation(ctx, operation.ID, current.State, store.OperationFinish{
			State: domain.OperationStateUncertain, Phase: "identity_revoke_pending",
			ErrorCode: reason,
		})
		return err
	})
	return operation, err
}

func (service *Service) completeHostRemoval(ctx context.Context, operation domain.Operation,
	host domain.Host, audit AuditContext) (domain.Operation, error) {
	err := service.store.Write(ctx, func(tx *store.PlatformTx) error {
		if err := tx.RevokeHostIdentities(ctx, host.ID); err != nil {
			return err
		}
		if err := tx.RevokeHostControlIdentities(ctx, host.ID); err != nil {
			return err
		}
		if err := tx.AppendOperationStep(ctx, operation.ID, "identity_revoked", "succeeded", json.RawMessage(`{}`)); err != nil {
			return err
		}
		current, err := tx.GetOperation(ctx, operation.ID)
		if err != nil {
			return err
		}
		operation, err = tx.FinishOperation(ctx, operation.ID, current.State, store.OperationFinish{
			State: domain.OperationStateSucceeded, Phase: "host_removed",
		})
		if err != nil {
			return err
		}
		removed, err := tx.RemoveHost(ctx, host.ID)
		if err != nil {
			return err
		}
		source, err := tx.GetProvider(ctx, host.ProviderID)
		if err != nil {
			return err
		}
		if source.State != domain.ProviderStateDraining {
			if _, err := tx.BeginProviderDrain(ctx, source.ID); err != nil {
				return err
			}
		}
		if _, err := tx.RemoveProvider(ctx, source.ID); err != nil {
			return err
		}
		return appendAudit(ctx, tx, audit, "host.removed", removed)
	})
	if err != nil && host.Lifecycle == domain.HostLifecycleEnrolled {
		pending, pendingErr := service.leaveHostRemovalPending(ctx, operation, "manager_commit_failed")
		return pending, errors.Join(err, pendingErr)
	}
	if err == nil && host.Lifecycle == domain.HostLifecycleEnrolled {
		service.node.Disconnect(host.ID)
	}
	return operation, err
}
