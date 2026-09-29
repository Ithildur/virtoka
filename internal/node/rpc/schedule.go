package rpc

import (
	"context"
	"errors"
	"time"

	"github.com/Ithildur/virtoka/internal/domain"
	nodestate "github.com/Ithildur/virtoka/internal/node/state"
	"github.com/Ithildur/virtoka/internal/nodeproto"
)

func (server *Server) syncSchedules(payload []byte) (any, *nodeproto.Error) {
	defer clear(payload)
	request, err := nodeproto.DecodePayload[nodeproto.ScheduleSync](payload, 16<<20)
	if err != nil {
		return nil, invalidPayload()
	}
	defer func() {
		for _, plan := range request.Schedules {
			clear(plan.Payload)
		}
	}()
	identity := server.state.Identity()
	if request.InstallationID != identity.InstallationID || request.Generation == 0 || len(request.Schedules) > 10000 {
		return nil, invalidPayload()
	}
	for _, plan := range request.Schedules {
		if plan.Validate() != nil || plan.Revision > request.Generation {
			return nil, invalidPayload()
		}
		if capability, required := methodCapability(plan.Method); !required || !identity.Capabilities.Has(capability) {
			return nil, &nodeproto.Error{Code: "capability_missing", Message: "Scheduled action is unavailable"}
		}
	}
	status, err := server.state.ApplySchedules(request)
	if errors.Is(err, nodestate.ErrConflict) {
		return nil, &nodeproto.Error{Code: "schedule_conflict", Message: "Schedule generation differs"}
	}
	if err != nil {
		return nil, internalFailure()
	}
	return status, nil
}

func (server *Server) scheduleReceipts(payload []byte) (any, *nodeproto.Error) {
	request, err := nodeproto.DecodePayload[nodeproto.ScheduleReceipts](payload, 64<<10)
	if err != nil {
		return nil, invalidPayload()
	}
	page, err := server.state.ScheduleReceipts(request)
	if err != nil {
		return nil, internalFailure()
	}
	for i := range page.Runs {
		page.Runs[i].Operation = server.liveOperationStatus(page.Runs[i].Operation)
	}
	return page, nil
}

func (server *Server) runSchedules(ctx context.Context) {
	for {
		if server.state.BusinessAllowed(nodeproto.MethodScheduleSync) {
			if err := server.state.PrepareScheduledRuns(server.now().UTC()); err != nil {
				server.logger.Error("prepare local schedule occurrences", "error", err)
			}
		}
		if frames, err := server.state.ScheduledFrames(128); err != nil {
			server.logger.Error("read local schedule occurrences", "error", err)
		} else {
			for _, frame := range frames {
				if ctx.Err() != nil {
					clear(frame.Payload)
					continue
				}
				id := domain.OperationID(frame.Header.OperationID)
				if server.operationRunning(id) {
					clear(frame.Payload)
					continue
				}
				_, failure := server.createBackup(ctx, frame)
				clear(frame.Payload)
				if failure != nil && !failure.Retryable {
					if err := server.state.RejectScheduledRun(id, failure.Code); err != nil {
						server.logger.Error("persist local schedule rejection", "operation_id", id, "error", err)
					}
				}
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(time.Second):
		}
	}
}
