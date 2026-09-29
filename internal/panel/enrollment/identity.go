package enrollment

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/nodeproto"
	"github.com/Ithildur/virtoka/internal/panel/store"
	"golang.org/x/crypto/ssh"
)

// RotateIdentity stages, proves, commits, and retires a Manager-to-Host key.
// A lost response leaves the Operation nonterminal with both keys retained.
func (service *Service) RotateIdentity(ctx context.Context, hostID domain.HostID,
	idempotencyKey string, audit AuditContext) (domain.Operation, error) {
	if err := validateAudit(audit); err != nil {
		return domain.Operation{}, err
	}
	if idempotencyKey == "" || len(idempotencyKey) > 256 {
		return domain.Operation{}, fmt.Errorf("bounded idempotency key is required")
	}
	lock := service.hostLock(hostID)
	lock.Lock()
	defer lock.Unlock()
	if service.pairingOpenFor(hostID) {
		return domain.Operation{}, fmt.Errorf("%w: manual pairing is active for this Host", store.ErrConflict)
	}
	publicKey, privateKey, err := generateHostIdentity()
	if err != nil {
		return domain.Operation{}, err
	}
	defer clear(privateKey)
	keyHash := sha256.Sum256(append([]byte("virtoka:operation-idempotency:v1\x00"), []byte(idempotencyKey)...))
	created, err := service.store.CreateHostIdentityRotation(ctx, store.HostIdentityRotationCreate{
		HostID: hostID, PublicKey: publicKey, PrivateKey: privateKey,
		Actor: audit.Actor, RequestID: audit.RequestID,
		Idempotency: domain.OperationIdempotency{
			Method: "POST", ResourceScope: fmt.Sprintf("/api/v1/hosts/%d/identity-rotations", hostID),
			KeyHash: keyHash, ExpiresAt: time.Now().UTC().Add(7 * 24 * time.Hour),
		},
	})
	if err != nil {
		return domain.Operation{}, err
	}
	return service.resumeIdentityRotationLocked(ctx, created.Operation, audit)
}

// ResumeIdentityRotations advances every bounded pending rotation after a
// Panel restart. Node-side transitions are exact and idempotent.
func (service *Service) ResumeIdentityRotations(ctx context.Context) error {
	ids, err := service.store.ListPendingHostIdentityRotations(ctx, 500)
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
		intent, err := rotationIntent(operation)
		if err != nil {
			result = errors.Join(result, err)
			continue
		}
		lock := service.hostLock(intent.HostID)
		lock.Lock()
		_, err = service.resumeIdentityRotationLocked(ctx, operation, AuditContext{
			RequestID: "system:identity-rotation:" + string(id),
			Actor:     domain.PrincipalRef{Kind: domain.PrincipalKindSystem, ID: "identity-reconciler"},
		})
		lock.Unlock()
		if err != nil && ctx.Err() == nil {
			result = errors.Join(result, err)
		}
	}
	return result
}

func (service *Service) resumeIdentityRotationLocked(ctx context.Context, operation domain.Operation,
	audit AuditContext) (domain.Operation, error) {
	if operation.Type != domain.OperationTypeHostIdentityRotate {
		return operation, fmt.Errorf("Operation is not a Host identity rotation")
	}
	if operation.State.Terminal() {
		return operation, nil
	}
	intent, err := rotationIntent(operation)
	if err != nil {
		return operation, err
	}
	host, err := service.store.GetHost(ctx, intent.HostID)
	if err != nil {
		return operation, err
	}
	previous, err := service.store.GetHostIdentity(ctx, intent.HostID, intent.PreviousIdentityID)
	if err != nil {
		return operation, err
	}
	candidate, privateKey, err := service.store.HostIdentityPrivateKey(ctx, intent.HostID, intent.CandidateIdentityID)
	if err != nil {
		return operation, err
	}
	defer clear(privateKey)
	if candidate.PublicKey != intent.CandidatePublicKey || previous.PublicKey != intent.PreviousPublicKey ||
		host.InstallationID == "" {
		return operation, fmt.Errorf("Host identity rotation facts conflict")
	}
	operation, err = service.beginIdentityRotation(ctx, operation)
	if err != nil {
		return operation, err
	}
	change := nodeproto.HostIdentityChange{
		InstallationID: host.InstallationID, PreviousPublicKey: previous.PublicKey,
		CandidatePublicKey: candidate.PublicKey,
	}
	if candidate.State == domain.HostIdentityPending && previous.State == domain.HostIdentityActive {
		var keys nodeproto.HostIdentityKeys
		if err := service.node.Call(ctx, host.ID, nodeproto.ProtocolMaintenanceV1,
			nodeproto.MethodHostIdentityStage, operation.ID, change, &keys); err != nil {
			return service.leaveIdentityRotationPending(ctx, operation, "stage_uncertain")
		}
		if keys.Validate() != nil || keys.InstallationID != host.InstallationID ||
			!samePublicKeys(keys.PublicKeys, []string{previous.PublicKey, candidate.PublicKey}) {
			return service.leaveIdentityRotationPending(ctx, operation, "stage_result_invalid")
		}
		if err := service.recordIdentityPhase(ctx, operation.ID, "candidate_verification_pending", "succeeded"); err != nil {
			return operation, err
		}
		if err := verifyMaintenanceIdentity(ctx, host, privateKey); err != nil {
			return service.leaveIdentityRotationPending(ctx, operation, "candidate_verification_failed")
		}
		if err := service.activateCandidateIdentity(ctx, operation.ID, host, previous, candidate, audit); err != nil {
			return operation, err
		}
		candidate.State = domain.HostIdentityActive
		previous.State = domain.HostIdentityRetiring
	} else if candidate.State == domain.HostIdentityActive && previous.State == domain.HostIdentityRetiring {
		if err := verifyMaintenanceIdentity(ctx, host, privateKey); err != nil {
			return service.leaveIdentityRotationPending(ctx, operation, "candidate_verification_failed")
		}
	} else {
		return service.leaveIdentityRotationPending(ctx, operation, "identity_state_conflict")
	}
	var committed nodeproto.HostIdentityKeys
	if err := service.node.Call(ctx, host.ID, nodeproto.ProtocolMaintenanceV1,
		nodeproto.MethodHostIdentityCommit, operation.ID, change, &committed); err != nil {
		return service.leaveIdentityRotationPending(ctx, operation, "commit_uncertain")
	}
	if committed.Validate() != nil || committed.InstallationID != host.InstallationID ||
		!samePublicKeys(committed.PublicKeys, []string{candidate.PublicKey}) {
		return service.leaveIdentityRotationPending(ctx, operation, "commit_result_invalid")
	}
	return service.completeIdentityRotation(ctx, operation, host, previous, candidate, audit)
}

func (service *Service) beginIdentityRotation(ctx context.Context, operation domain.Operation) (domain.Operation, error) {
	if operation.State != domain.OperationStateQueued {
		return operation, nil
	}
	err := service.store.Write(ctx, func(tx *store.PlatformTx) error {
		var err error
		operation, err = tx.StartOperation(ctx, operation.ID, "rotation_pending")
		if err != nil {
			return err
		}
		return tx.AppendOperationStep(ctx, operation.ID, "identity_stage", "started", json.RawMessage(`{}`))
	})
	return operation, err
}

func (service *Service) recordIdentityPhase(ctx context.Context, operationID domain.OperationID,
	phase, stepState string) error {
	return service.store.Write(ctx, func(tx *store.PlatformTx) error {
		if err := tx.RecordOperationProgress(ctx, operationID, phase, ""); err != nil {
			return err
		}
		return tx.AppendOperationStep(ctx, operationID, phase, stepState, json.RawMessage(`{}`))
	})
}

func (service *Service) activateCandidateIdentity(ctx context.Context, operationID domain.OperationID,
	host domain.Host, previous, candidate domain.HostIdentity, audit AuditContext) error {
	return service.store.Write(ctx, func(tx *store.PlatformTx) error {
		if err := tx.ActivateHostIdentity(ctx, host.ID, candidate.ID); err != nil {
			return err
		}
		if err := tx.RecordOperationProgress(ctx, operationID, "node_commit_pending", ""); err != nil {
			return err
		}
		if err := tx.AppendOperationStep(ctx, operationID, "database_active_switch", "succeeded", json.RawMessage(`{}`)); err != nil {
			return err
		}
		before, _ := json.Marshal(map[string]any{"identity_id": previous.ID, "generation": previous.Generation})
		after, _ := json.Marshal(map[string]any{"identity_id": candidate.ID, "generation": candidate.Generation})
		_, err := tx.AppendAudit(ctx, store.AuditCreate{
			RequestID: audit.RequestID, Actor: audit.Actor, Action: "host.identity.active_switched",
			Resource:    domain.ResourceRef{Kind: domain.ResourceKindHost, ID: fmt.Sprint(host.ID)},
			OperationID: operationID, ProviderID: host.ProviderID, HostID: host.ID,
			Before: before, After: after, Result: domain.AuditSucceeded,
		})
		return err
	})
}

func (service *Service) completeIdentityRotation(ctx context.Context, operation domain.Operation,
	host domain.Host, previous, candidate domain.HostIdentity, audit AuditContext) (domain.Operation, error) {
	err := service.store.Write(ctx, func(tx *store.PlatformTx) error {
		if err := tx.RevokeHostIdentity(ctx, host.ID, previous.ID); err != nil {
			return err
		}
		if err := tx.AppendOperationStep(ctx, operation.ID, "node_key_commit", "succeeded", json.RawMessage(`{}`)); err != nil {
			return err
		}
		current, err := tx.GetOperation(ctx, operation.ID)
		if err != nil {
			return err
		}
		operation, err = tx.FinishOperation(ctx, operation.ID, current.State, store.OperationFinish{
			State: domain.OperationStateSucceeded, Phase: "identity_rotated",
		})
		if err != nil {
			return err
		}
		after, _ := json.Marshal(map[string]any{
			"active_identity_id": candidate.ID, "generation": candidate.Generation,
			"revoked_identity_id": previous.ID,
		})
		_, err = tx.AppendAudit(ctx, store.AuditCreate{
			RequestID: audit.RequestID, Actor: audit.Actor, Action: "host.identity.rotation.completed",
			Resource:    domain.ResourceRef{Kind: domain.ResourceKindHost, ID: fmt.Sprint(host.ID)},
			OperationID: operation.ID, ProviderID: host.ProviderID, HostID: host.ID,
			After: after, Result: domain.AuditSucceeded,
		})
		return err
	})
	return operation, err
}

func (service *Service) leaveIdentityRotationPending(ctx context.Context, operation domain.Operation,
	phase string) (domain.Operation, error) {
	err := service.store.Write(ctx, func(tx *store.PlatformTx) error {
		current, err := tx.GetOperation(ctx, operation.ID)
		if err != nil {
			return err
		}
		detail, _ := json.Marshal(map[string]string{"reason": phase})
		if err := tx.AppendOperationStep(ctx, operation.ID, "rotation_pending", "uncertain", detail); err != nil {
			return err
		}
		if current.State == domain.OperationStateUncertain {
			if err := tx.RecordOperationProgress(ctx, operation.ID, "rotation_pending", ""); err != nil {
				return err
			}
			operation, err = tx.GetOperation(ctx, operation.ID)
			return err
		}
		operation, err = tx.FinishOperation(ctx, operation.ID, current.State, store.OperationFinish{
			State: domain.OperationStateUncertain, Phase: "rotation_pending",
			ErrorCode:    "identity_rotation_pending",
			ErrorMessage: "Host key state requires exact staged-key reconciliation",
		})
		return err
	})
	return operation, err
}

func rotationIntent(operation domain.Operation) (domain.HostIdentityRotationIntent, error) {
	var intent domain.HostIdentityRotationIntent
	if err := json.Unmarshal(operation.Input, &intent); err != nil || intent.HostID <= 0 ||
		intent.PreviousIdentityID == "" || intent.CandidateIdentityID == "" ||
		intent.PreviousPublicKey == "" || intent.CandidatePublicKey == "" ||
		intent.PreviousIdentityID == intent.CandidateIdentityID ||
		intent.PreviousPublicKey == intent.CandidatePublicKey {
		return domain.HostIdentityRotationIntent{}, fmt.Errorf("stored Host identity rotation intent is invalid")
	}
	return intent, nil
}

func generateHostIdentity() (string, []byte, error) {
	public, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return "", nil, err
	}
	sshPublic, err := ssh.NewPublicKey(public)
	if err != nil {
		return "", nil, err
	}
	block, err := ssh.MarshalPrivateKey(private, "Virtoka Host identity")
	if err != nil {
		return "", nil, err
	}
	privatePEM := pem.EncodeToMemory(block)
	return strings.TrimSpace(string(ssh.MarshalAuthorizedKey(sshPublic))), privatePEM, nil
}

func samePublicKeys(left, right []string) bool {
	if len(left) != len(right) {
		return false
	}
	for index := range left {
		if left[index] != right[index] {
			return false
		}
	}
	return true
}
