package control

import (
	"context"
	"encoding/json/v2"
	"fmt"
	"strings"
	"time"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/nodeproto"
	"github.com/Ithildur/virtoka/internal/panel/store"
)

// RetainVolume confirms a read-only reconciliation. It never authorizes a
// second backend mutation or treats the original operation as successful.
func (service *OperationService) RetainVolume(ctx context.Context, actor domain.AuthPrincipal, id domain.OperationID,
	reason, evidenceDigest, key, requestID string) (domain.Operation, bool, error) {
	if strings.TrimSpace(reason) == "" || len(reason) > 1024 || requestID == "" || len(requestID) > 128 ||
		len(evidenceDigest) != 71 || !strings.HasPrefix(evidenceDigest, "sha256:") {
		return domain.Operation{}, false, fmt.Errorf("%w: reason and evidence digest are required", store.ErrInvalid)
	}
	if !actor.HasScope("operations:write") || (actor.Role != domain.RoleAdministrator && actor.Role != domain.RoleOperator) {
		return domain.Operation{}, false, ErrForbidden
	}
	operation, serverID, err := service.operationAccess(ctx, actor, id, true)
	if err != nil {
		return operation, false, err
	}
	if operation.Type != domain.OperationTypeServerVolumeChange {
		return operation, false, ErrForbidden
	}
	if !actor.HasActionAuthentication(service.now().UTC(), dangerousReauthWindow) {
		return operation, false, recentAuthenticationError(actor)
	}
	input, err := json.Marshal(struct {
		Reason         string `json:"reason"`
		EvidenceDigest string `json:"evidence_digest"`
	}{reason, evidenceDigest})
	if err != nil {
		return operation, false, err
	}
	command := store.CommandRequest{PrincipalID: actor.ID, Method: "POST", Scope: "/api/v1/operations/" + string(id) + "/retain-volume",
		Key: key, Input: input, ExpiresAt: service.now().UTC().Add(30 * 24 * time.Hour)}
	if operation.State.Terminal() {
		err := service.store.Write(ctx, func(tx *store.PlatformTx) error {
			receipt, err := tx.CommandReceipt(ctx, command)
			if err != nil {
				return err
			}
			if !receipt.Reused {
				return ErrOperationUncertain
			}
			return nil
		})
		return operation, err == nil, err
	}
	_, dispatch, err := service.recoveryAccess(ctx, actor, id)
	if err != nil {
		return operation, false, err
	}
	intent, err := nodeproto.DecodePayload[nodeproto.ServerVolumeChangeRequest](dispatch.Payload, 1<<20)
	if err != nil || intent.Validate() != nil || intent.Target.Native == nil ||
		intent.Change != domain.VolumeCreateAttach && intent.Change != domain.VolumeDelete {
		return operation, false, ErrOperationUncertain
	}
	reused := false
	err = service.store.Write(ctx, func(tx *store.PlatformTx) error {
		receipt, err := tx.CommandReceipt(ctx, command)
		if err != nil {
			return err
		}
		if receipt.Reused {
			reused = true
			return nil
		}
		current, err := tx.GetOperation(ctx, id)
		if err != nil {
			return err
		}
		if current.State != domain.OperationStateUncertain {
			return ErrOperationUncertain
		}
		_, err = tx.AppendAudit(ctx, store.AuditCreate{RequestID: requestID, Actor: principalRef(actor),
			Action: "operation.retain_volume", Resource: domain.ResourceRef{Kind: domain.ResourceKindServer, ID: string(serverID)},
			OperationID: id, BindingGeneration: current.BindingGeneration, After: input, Result: domain.AuditAccepted})
		if err != nil {
			return err
		}
		raw, err := json.Marshal(current)
		if err != nil {
			return err
		}
		return tx.CommitCommand(ctx, receipt, 202, raw)
	})
	if err != nil {
		return operation, reused, err
	}
	var status nodeproto.OperationStatus
	if err := service.node.Call(ctx, dispatch.HostID, nodeproto.ProtocolBusinessV1, nodeproto.MethodOperationResolve, id,
		nodeproto.OperationInspectRequest{OperationID: id, InputDigest: dispatch.InputDigest, EvidenceDigest: evidenceDigest}, &status); err != nil {
		return operation, reused, recoveryNodeError(err)
	}
	if status.ErrorCode != "volume_retained" || status.RetainedVolume == nil {
		return operation, reused, ErrConfigChanged
	}
	if _, err := service.store.AcknowledgeOperationDispatch(ctx, id, status); err != nil {
		return operation, reused, err
	}
	current, err := service.store.GetOperation(ctx, id)
	return current, reused, err
}
