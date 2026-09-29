package control

import (
	"context"
	"encoding/json/v2"
	"time"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/panel/store"
)

// Review records a failed task as handled by an administrator. Uncertain
// execution and incomplete cleanup retain their existing resolution paths.
func (service *OperationService) Review(ctx context.Context, actor domain.AuthPrincipal, id domain.OperationID, key, requestID string) (domain.Operation, error) {
	if !actor.HasScope("operations:write") || (actor.Role != domain.RoleAdministrator && actor.Role != domain.RoleOperator) {
		return domain.Operation{}, ErrForbidden
	}
	if _, _, err := service.operationAccess(ctx, actor, id, true); err != nil {
		return domain.Operation{}, err
	}
	var operation domain.Operation
	err := service.store.Write(ctx, func(tx *store.PlatformTx) error {
		receipt, err := tx.CommandReceipt(ctx, store.CommandRequest{
			PrincipalID: actor.ID, Method: "POST", Scope: "/api/v1/operations/" + string(id) + "/review",
			Key: key, Input: []byte(`{}`), ExpiresAt: service.now().UTC().Add(7 * 24 * time.Hour),
		})
		if err != nil {
			return err
		}
		if receipt.Reused {
			return json.Unmarshal(receipt.Response, &operation)
		}
		operation, err = tx.ReviewOperation(ctx, id)
		if err != nil {
			return err
		}
		if _, err := tx.AppendAudit(ctx, store.AuditCreate{
			RequestID: requestID, Actor: principalRef(actor), Action: "operation.review",
			Resource: operation.Resources[0], OperationID: id,
			After: []byte(`{"reviewed":true}`), Result: domain.AuditSucceeded,
		}); err != nil {
			return err
		}
		response, err := json.Marshal(operation)
		if err != nil {
			return err
		}
		return tx.CommitCommand(ctx, receipt, 200, response)
	})
	return operation, err
}
