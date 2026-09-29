package rpc

import (
	"context"
	"runtime"

	"github.com/Ithildur/virtoka/internal/domain"
	nodemeter "github.com/Ithildur/virtoka/internal/node/meter"
	"github.com/Ithildur/virtoka/internal/nodeproto"
	"golang.org/x/sys/unix"
)

func (server *Server) hello(payload []byte) (any, *nodeproto.Error) {
	request, err := nodeproto.DecodePayload[nodeproto.HelloRequest](payload, 64<<10)
	if err != nil {
		return nil, invalidPayload()
	}
	identity := server.state.Identity()
	if request.ExpectedInstallationID != identity.InstallationID || request.ExpectedProfile != identity.Profile ||
		request.BusinessProtocol != identity.BusinessProtocol {
		return nil, &nodeproto.Error{Code: "identity_mismatch", Message: "Node installation, profile, or business protocol does not match"}
	}
	response := nodeproto.HelloResponse{
		InstallationID: identity.InstallationID, Profile: identity.Profile,
		OperatingSystem: runtime.GOOS, Architecture: runtime.GOARCH,
		Version:       identity.Version,
		ReleaseDigest: identity.ReleaseDigest, BusinessProtocol: identity.BusinessProtocol,
		HostBootID: server.state.HostBootID(), Capabilities: identity.Capabilities, UTC: server.now().UTC(),
	}
	if update, exists := server.state.ReleaseUpdate(); exists {
		response.ReleaseUpdate = &nodeproto.ReleaseUpdateFact{
			UpdateID:        update.ID,
			CandidateDigest: update.CandidateDigest, PreviousDigest: update.PreviousDigest,
			State: nodeproto.ReleaseUpdateState(update.State),
		}
	}
	return response, nil
}

func (server *Server) health(ctx context.Context, payload []byte) (any, *nodeproto.Error) {
	if _, err := nodeproto.DecodePayload[nodeproto.EmptyRequest](payload, 64<<10); err != nil {
		return nil, invalidPayload()
	}
	response := nodeproto.HealthResponse{
		DaemonReady: true, JournalReady: true, DriverReady: true,
		LoadAverage: systemLoadAverage(), CheckedAt: server.now().UTC(),
	}
	if server.config.KSMPolicy != nil {
		status, err := server.config.KSMPolicy(ctx, nil)
		if err != nil {
			status.ProblemCode = "ksm_status_unavailable"
		}
		response.KSM = status
	}
	if summary, exists := server.state.AppliedHostSummary(); exists && summary.NICPolicyGeneration != 0 {
		response.AppliedHostState = &summary
	}
	response.WorkspaceCleanup = server.workspaceCleanupStatus()
	if server.dataPlane != nil && !server.dataPlane.JournalReady() {
		response.JournalReady = false
		response.ProblemCode = "data_transfer_journal_unavailable"
	}
	if server.releases != nil && server.releases.CheckCurrent() == nil {
		response.ReleaseReady = true
	} else if response.ProblemCode == "" {
		response.ProblemCode = "release_slot_invalid"
	}
	response.ClockSynchronized, response.ClockOffsetMillis = clockHealth()
	var filesystem unix.Statfs_t
	if err := unix.Statfs(server.config.StatePath, &filesystem); err == nil {
		response.FreeStateBytes = uint64(filesystem.Bavail) * uint64(filesystem.Bsize)
	} else {
		response.ProblemCode = "state_filesystem_unavailable"
	}
	if server.releases != nil {
		if free, err := server.releases.FreeBytes(); err == nil {
			response.FreeReleaseBytes = free
		} else if response.ProblemCode == "" {
			response.ProblemCode = "release_filesystem_unavailable"
		}
	}
	if !response.ClockSynchronized && response.ProblemCode == "" {
		response.ProblemCode = "clock_unsynchronized"
	}
	meter := server.meter.Status()
	collector := server.collector.Status()
	applyMeterHealth(&response, meter, collector)
	return response, nil
}

func systemLoadAverage() *domain.LoadAverage {
	var info unix.Sysinfo_t
	if unix.Sysinfo(&info) != nil {
		return nil
	}
	scale := float64(uint64(1) << unix.SI_LOAD_SHIFT)
	return new(domain.LoadAverage{
		OneMinute:      float64(info.Loads[0]) / scale,
		FiveMinutes:    float64(info.Loads[1]) / scale,
		FifteenMinutes: float64(info.Loads[2]) / scale,
	})
}

func applyMeterHealth(response *nodeproto.HealthResponse, meter nodemeter.Status,
	collector nodemeter.CollectorStatus) {
	// MeterReady describes whether the collector can account for traffic now.
	// Sticky integrity evidence describes a past accounting gap; it remains
	// visible to Manager, but must not permanently disable repair operations.
	response.MeterReady = collector.Problem == ""
	response.MeterBacklogBytes = meter.Bytes
	if collector.Problem != "" && response.ProblemCode == "" {
		response.ProblemCode = collector.Problem
	} else if domain.Bytes(meter.Bytes) >= domain.MeterStoreAlertBytes && response.ProblemCode == "" {
		response.ProblemCode = "meter_backlog_high"
	} else if meter.IntegrityFailed && response.ProblemCode == "" {
		response.ProblemCode = meter.IncompleteReason
	}
}

func clockHealth() (bool, int64) {
	var status unix.Timex
	state, err := unix.Adjtimex(&status)
	if err != nil {
		return false, 0
	}
	offset := status.Offset / 1_000_000
	if status.Status&unix.STA_NANO == 0 {
		offset = status.Offset / 1_000
	}
	return state != unix.TIME_ERROR && status.Status&unix.STA_UNSYNC == 0, offset
}
