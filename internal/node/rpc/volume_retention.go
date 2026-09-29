package rpc

import (
	"context"

	"github.com/Ithildur/virtoka/internal/domain"
	nodestate "github.com/Ithildur/virtoka/internal/node/state"
	"github.com/Ithildur/virtoka/internal/nodeproto"
)

type volumeRetentionObserver interface {
	InspectVolumeRetention(context.Context, nodeproto.ServerVolumeChangeRequest) (nodeproto.VolumeRetention, error)
}

// inspectVolumeRetention is called while operationCalls excludes both the
// original writer and reconciliation. Resolution changes only the Node journal.
func (server *Server) inspectVolumeRetention(ctx context.Context, operation nodestate.Operation, request nodeproto.OperationInspectRequest, resolve bool) (any, *nodeproto.Error) {
	if operation.State.Terminal() && resolve {
		if operation.RetainedVolume != nil && operation.RetainedVolume.EvidenceDigest == request.EvidenceDigest {
			return operationStatus(operation), nil
		}
		return nil, &nodeproto.Error{Code: "config_changed", Message: "Volume resolution differs from the confirmation"}
	}
	if operation.State != domain.OperationStateUncertain {
		return nil, &nodeproto.Error{Code: "operation_conflict", Message: "Volume execution has not ended"}
	}
	intent, err := nodeproto.DecodePayload[nodeproto.ServerVolumeChangeRequest](operation.Intent, 1<<20)
	digest, digestErr := nodeproto.ServerVolumeChangeInputDigest(intent)
	driver, ok := server.driver.(volumeRetentionObserver)
	if !ok || err != nil || digestErr != nil || digest != operation.InputDigest || intent.Operation.OperationID != operation.ID || intent.Target.Native == nil {
		return nil, &nodeproto.Error{Code: "capability_missing", Message: "Native Volume retention is unavailable"}
	}
	review, err := driver.InspectVolumeRetention(ctx, intent)
	if err != nil || !review.Matches(intent) {
		return nil, &nodeproto.Error{Code: "provider_unavailable", Message: "A stopped VM and a verified unattached disk are required"}
	}
	if !resolve {
		return nodeproto.OperationInspection{Operation: operationStatus(operation), Volume: &review}, nil
	}
	if request.EvidenceDigest != review.EvidenceDigest {
		return nil, &nodeproto.Error{Code: "config_changed", Message: "Volume evidence changed; inspect again"}
	}
	finished, err := server.state.RetainVolume(operation.ID, review)
	if err != nil {
		return nil, internalFailure()
	}
	return operationStatus(finished), nil
}
