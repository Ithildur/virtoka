package rpc

import (
	"context"
	"errors"

	nodemeter "github.com/Ithildur/virtoka/internal/node/meter"
	"github.com/Ithildur/virtoka/internal/node/provider"
	"github.com/Ithildur/virtoka/internal/nodeproto"
)

func (server *Server) planMeterBoundary(payload []byte) (any, *nodeproto.Error) {
	request, err := nodeproto.DecodePayload[nodeproto.MeterBoundaryPlanRequest](payload, 64<<10)
	identity := server.state.Identity()
	if err != nil || request.Validate() != nil || request.InstallationID != identity.InstallationID {
		return nil, invalidPayload()
	}
	scheduled, err := server.collector.PlanCycleBoundary(request.SourceIDs, request.BoundaryAt, request.Quota)
	if err != nil {
		return nil, &nodeproto.Error{Code: "meter_unavailable", Message: "Meter cycle boundary could not be scheduled", Retryable: true}
	}
	return nodeproto.MeterBoundaryPlanResponse{
		InstallationID: identity.InstallationID,
		BoundaryAt:     request.BoundaryAt.UTC(),
		Scheduled:      scheduled,
	}, nil
}

func (server *Server) acknowledgeMeterSources(payload []byte) (any, *nodeproto.Error) {
	request, err := nodeproto.DecodePayload[nodeproto.MeterSourceAcknowledgeRequest](payload, 64<<10)
	identity := server.state.Identity()
	if err != nil || request.Validate() != nil || request.InstallationID != identity.InstallationID {
		return nil, invalidPayload()
	}
	acknowledged, err := server.collector.AcknowledgeEnded(request.SourceIDs)
	if err != nil {
		return nil, &nodeproto.Error{Code: "meter_source_conflict", Message: "Meter source checkpoint cannot be acknowledged"}
	}
	return nodeproto.MeterSourceAcknowledgeResponse{
		InstallationID: identity.InstallationID,
		Acknowledged:   acknowledged,
	}, nil
}

func (server *Server) acknowledgeMeter(payload []byte) (any, *nodeproto.Error) {
	request, err := nodeproto.DecodePayload[nodeproto.MeterAcknowledgeRequest](payload, 64<<10)
	identity := server.state.Identity()
	if err != nil || request.Validate() != nil || request.InstallationID != identity.InstallationID {
		return nil, invalidPayload()
	}
	sequence, err := server.meter.Acknowledge(request.Sequence)
	if err != nil {
		if errors.Is(err, nodemeter.ErrConflict) {
			return nil, &nodeproto.Error{Code: "meter_ack_conflict", Message: "Meter ACK exceeds the durable outbox sequence"}
		}
		return nil, &nodeproto.Error{Code: "meter_unavailable", Message: "Meter ACK could not be persisted", Retryable: true}
	}
	return nodeproto.MeterAcknowledgeResponse{InstallationID: identity.InstallationID, Sequence: sequence}, nil
}

func (server *Server) recoverMeterIntegrity(payload []byte) (any, *nodeproto.Error) {
	request, err := nodeproto.DecodePayload[nodeproto.MeterIntegrityRecoverRequest](payload, 64<<10)
	identity := server.state.Identity()
	if err != nil || request.Validate() != nil || request.InstallationID != identity.InstallationID {
		return nil, invalidPayload()
	}
	recoveredAt, ended, err := server.collector.RecoverIntegrity(request.ExpectedLatest,
		request.StartedAt, request.Reason)
	if err != nil {
		if errors.Is(err, nodemeter.ErrConflict) {
			return nil, &nodeproto.Error{Code: "meter_recovery_conflict", Message: "Meter integrity recovery state changed"}
		}
		return nil, &nodeproto.Error{Code: "meter_unavailable", Message: "Meter integrity recovery could not be persisted", Retryable: true}
	}
	return nodeproto.MeterIntegrityRecoverResponse{
		InstallationID: identity.InstallationID, StartedAt: request.StartedAt.UTC(),
		Reason: request.Reason, RecoveredAt: recoveredAt, EndedSources: ended,
	}, nil
}

func (server *Server) ensureMeterSources(ctx context.Context, payload []byte) (any, *nodeproto.Error) {
	request, err := nodeproto.DecodePayload[nodeproto.MeterSourceEnsureRequest](payload, 1<<20)
	if err != nil || request.Validate() != nil || request.InstallationID != server.state.Identity().InstallationID {
		return nil, invalidPayload()
	}
	driver, ok := server.driver.(meterMapper)
	if !ok {
		return nil, &nodeproto.Error{Code: "capability_missing", Message: "Meter mapping is unavailable"}
	}
	mapped, err := driver.MapMeter(ctx, request.Map)
	if err != nil {
		switch {
		case errors.Is(err, provider.ErrOwnershipConflict):
			return nil, &nodeproto.Error{Code: "ownership_conflict", Message: "Meter target ownership does not match"}
		case errors.Is(err, provider.ErrInvalidTarget):
			return nil, invalidPayload()
		default:
			return nil, &nodeproto.Error{Code: "provider_unavailable", Message: "Meter mapping could not be verified", Retryable: true}
		}
	}
	if !mapped.Matches(request.Map) {
		return nil, internalFailure()
	}
	response := nodeproto.MeterSourceEnsureResponse{Running: mapped.Running}
	if mapped.Running {
		response.Sources, err = server.collector.EnsureSources(request.Map.Target, request.Map.BindingGeneration, mapped.Links, request.Quota)
		if errors.Is(err, nodemeter.ErrSourceCapacity) {
			return nil, &nodeproto.Error{Code: "capacity_exceeded", Message: "Meter active NIC limit is reached"}
		}
		if err != nil {
			return nil, &nodeproto.Error{Code: "meter_unavailable", Message: "Meter sources could not be persisted", Retryable: true}
		}
	}
	if !response.Matches(request.Map) {
		return nil, internalFailure()
	}
	return response, nil
}

func (server *Server) listMeterSources(payload []byte) (any, *nodeproto.Error) {
	request, err := nodeproto.DecodePayload[nodeproto.MeterSourceListRequest](payload, 64<<10)
	identity := server.state.Identity()
	if err != nil || request.Validate() != nil || request.InstallationID != identity.InstallationID {
		return nil, invalidPayload()
	}
	response := nodeproto.MeterSourceListResponse{
		InstallationID: identity.InstallationID, HostBootID: server.state.HostBootID(),
		Sources: server.collector.List(), Quotas: server.collector.ListQuotas(),
	}
	if response.Validate() != nil {
		return nil, internalFailure()
	}
	return response, nil
}

func (server *Server) stopMeterSource(payload []byte) (any, *nodeproto.Error) {
	request, err := nodeproto.DecodePayload[nodeproto.MeterSourceStopRequest](payload, 64<<10)
	identity := server.state.Identity()
	if err != nil || request.Validate() != nil || request.InstallationID != identity.InstallationID {
		return nil, invalidPayload()
	}
	source, err := server.collector.Stop(request.SourceID, request.Boundary)
	if err != nil {
		return nil, &nodeproto.Error{Code: "meter_unavailable", Message: "Meter terminal boundary could not be completed", Retryable: true}
	}
	return source, nil
}

func (server *Server) listMeterHistory(payload []byte) (any, *nodeproto.Error) {
	request, err := nodeproto.DecodePayload[nodeproto.MeterHistoryListRequest](payload, 64<<10)
	identity := server.state.Identity()
	if err != nil || request.Validate() != nil || request.InstallationID != identity.InstallationID {
		return nil, invalidPayload()
	}
	response, err := server.collector.ListHistory(request)
	if err != nil {
		return nil, &nodeproto.Error{Code: "meter_history_unavailable", Message: "Meter history could not be read", Retryable: true}
	}
	return response, nil
}

func (server *Server) retireMeterQuota(payload []byte) (any, *nodeproto.Error) {
	request, err := nodeproto.DecodePayload[nodeproto.MeterQuotaRetireRequest](payload, 64<<10)
	identity := server.state.Identity()
	if err != nil || request.Validate() != nil || request.InstallationID != identity.InstallationID {
		return nil, invalidPayload()
	}
	retired, err := server.collector.RetireQuota(request.CycleID, request.ServerID,
		request.BindingGeneration)
	if err != nil {
		return nil, &nodeproto.Error{Code: "meter_quota_unavailable", Message: "Meter quota ownership could not be retired", Retryable: true}
	}
	return nodeproto.MeterQuotaRetireResponse{
		CycleID: request.CycleID, ServerID: request.ServerID,
		BindingGeneration: request.BindingGeneration, Retired: retired,
	}, nil
}
