package rpc

import (
	"context"
	"encoding/json/v2"
	"fmt"

	"github.com/Ithildur/virtoka/internal/domain"
	nodestate "github.com/Ithildur/virtoka/internal/node/state"
	"github.com/Ithildur/virtoka/internal/nodeproto"
)

type pveConfigureRecoveryDriver interface {
	ReconcileConfigure(context.Context, nodeproto.PVEConfigureRequest) (nodeproto.PVEConfigureResult, domain.OperationState, error)
}

func (server *Server) reconcilePVEConfigure(ctx context.Context, operation nodestate.Operation) {
	request, err := nodeproto.DecodePayload[nodeproto.PVEConfigureRequest](operation.Intent, 1<<20)
	driver, ok := server.driver.(pveConfigureRecoveryDriver)
	digest, digestErr := nodeproto.PVEConfigureInputDigest(request)
	if err != nil || digestErr != nil || request.Validate() != nil || !ok ||
		request.Operation.OperationID != operation.ID || digest != operation.InputDigest {
		server.recordReconcileError(operation, "provider_configuration_uncertain", fmt.Errorf("PVE configuration recovery intent is invalid"))
		return
	}
	result, state, err := driver.ReconcileConfigure(ctx, request)
	if err != nil {
		server.recordReconcileError(operation, "provider_configuration_uncertain", err)
		return
	}
	switch state {
	case domain.OperationStateSucceeded:
		if result.ConfigurationDigest == "" {
			server.recordReconcileError(operation, "provider_configuration_uncertain", fmt.Errorf("PVE configuration revision is missing"))
			return
		}
		raw, err := json.Marshal(result)
		if err == nil {
			server.persistReconciledResult(operation, state, "provider_verified", "", raw)
		}
	case domain.OperationStateFailed:
		server.persistOperationOutcome(operation, state, "provider_not_applied", "confirmed_not_executed")
	}
}
