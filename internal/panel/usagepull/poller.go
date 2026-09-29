// Package usagepull transfers immutable Node Meter records into the central ledger.
package usagepull

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/nodeproto"
	"github.com/Ithildur/virtoka/internal/panel/nodeclient"
	"github.com/Ithildur/virtoka/internal/panel/store"
)

const meterAuditRecords uint64 = 32

// Node is the dedicated Meter stream and ACK boundary.
type Node interface {
	PullMeter(context.Context, domain.HostID, nodeproto.MeterPullRequest) (nodeproto.MeterLedgerBatch, nodeproto.MeterPullResponse, error)
	AcknowledgeMeter(context.Context, domain.HostID, string, uint64) error
	RecoverMeterIntegrity(context.Context, domain.HostID, nodeproto.MeterIntegrityRecoverRequest) (nodeproto.MeterIntegrityRecoverResponse, error)
}

const (
	hostTimeout    = 2 * time.Minute
	maxConcurrency = 16
	maximumRecords = 5_000
	maximumBytes   = 32 << 20
)

// Poller owns one non-overlapping ingestion pass at a time.
type Poller struct {
	store  *store.Platform
	node   Node
	logger *slog.Logger
}

// New constructs a bounded Meter poller.
func New(platform *store.Platform, node Node, logger *slog.Logger) *Poller {
	return &Poller{store: platform, node: node, logger: logger}
}

// RunPass pulls unacknowledged usage from enrolled hosts.
func (poller *Poller) RunPass(ctx context.Context) {
	semaphore := make(chan struct{}, maxConcurrency)
	var workers sync.WaitGroup
	defer workers.Wait()
	for host, err := range poller.store.EnrolledNodes(ctx, domain.CapabilityMeterRead) {
		if err != nil {
			if ctx.Err() == nil {
				poller.logger.Error("Meter pull pass failed", "error", err)
			}
			return
		}
		select {
		case <-ctx.Done():
			return
		case semaphore <- struct{}{}:
		}
		workers.Go(func() {
			defer func() { <-semaphore }()
			hostContext, cancel := context.WithTimeout(ctx, hostTimeout)
			defer cancel()
			if err := poller.pullHost(hostContext, host); err != nil && hostContext.Err() == nil {
				if nodeclient.IsUnavailable(err) {
					// Host availability belongs to Host health. The Node keeps
					// collecting locally and this poller resumes from the ACK.
					poller.logger.Debug("Meter pull deferred", "host_id", host.ID)
					return
				}
				poller.logger.Warn("Meter pull failed", "host_id", host.ID,
					"code", "meter_sync_failed", "error", err)
			}
		})
	}
}

func (poller *Poller) pullHost(ctx context.Context, host store.NodeTarget) error {
	ack, err := poller.store.UsageAcknowledgedSequence(ctx, host.ID, host.InstallationID)
	if err != nil {
		return err
	}
	pullStartedAt := time.Now()
	batch, metadata, err := poller.node.PullMeter(ctx, host.ID, nodeproto.MeterPullRequest{
		InstallationID: host.InstallationID, AfterSequence: ack,
		MaximumRecords: maximumRecords, MaximumBytes: maximumBytes,
	})
	if err != nil {
		if failure, ok := errors.AsType[*nodeclient.TransportError](err); ok && failure.Layer == nodeclient.FailureProtocol {
			return errors.Join(err, poller.auditIfAvailable(ctx, host, ack))
		}
		return err
	}
	if metadata.LatestSequence < ack {
		return errors.Join(store.ErrMeterLedgerMismatch, poller.store.RecordMeterAuditFailure(ctx, host.ID, host.InstallationID, time.Now().UTC()))
	}
	if metadata.RecoveredSince != nil {
		if err := poller.store.ResolveMeterIntegrityFailure(ctx, host.ID,
			host.InstallationID, *metadata.RecoveredSince, metadata.RecoveredReason,
			*metadata.RecoveredAt); err != nil {
			return err
		}
	}
	if metadata.IntegrityFailed {
		if err := poller.store.RecordMeterIntegrityFailure(ctx, host.ID, host.InstallationID,
			*metadata.IncompleteSince, metadata.IncompleteReason); err != nil {
			return err
		}
	}
	if metadata.LocalAcknowledged > ack && (len(batch.Records) == 0 || batch.Records[0].Sequence != ack+1) {
		if err := poller.store.RecordMeterACKGap(ctx, host.ID, host.InstallationID); err != nil {
			return err
		}
	}
	var auditErr error
	if metadata.LocalAcknowledged != ack || metadata.IntegrityFailed || len(batch.Records) > 0 && batch.Records[0].Sequence != ack+1 {
		auditErr = poller.auditIfAvailable(ctx, host, ack)
		// Keep the divergent cursor for the next attempt until the common
		// prefix has been checked. Node integrity recovery can still proceed.
		if auditErr != nil && (!metadata.IntegrityFailed || errors.Is(auditErr, store.ErrMeterLedgerMismatch)) {
			return auditErr
		}
	}
	ingested, err := poller.store.IngestNodeMeterBatch(ctx, host.ID, host.InstallationID, batch)
	if err != nil {
		if errors.Is(err, store.ErrInvalid) || errors.Is(err, store.ErrConflict) {
			return errors.Join(err, poller.auditIfAvailable(ctx, host, ack))
		}
		return err
	}
	if ingested.AcknowledgedSequence > metadata.LocalAcknowledged {
		if err := poller.node.AcknowledgeMeter(ctx, host.ID, host.InstallationID,
			ingested.AcknowledgedSequence); err != nil {
			return err
		}
	}
	if ingested.AcknowledgedSequence == metadata.LatestSequence {
		if err := poller.store.CompleteMeterReplay(ctx, host.ID, host.InstallationID, pullStartedAt); err != nil {
			return err
		}
	}
	if !metadata.IntegrityFailed || ingested.AcknowledgedSequence != metadata.LatestSequence {
		return auditErr
	}
	recovered, err := poller.node.RecoverMeterIntegrity(ctx, host.ID,
		nodeproto.MeterIntegrityRecoverRequest{
			InstallationID: host.InstallationID, ExpectedLatest: metadata.LatestSequence,
			StartedAt: *metadata.IncompleteSince, Reason: metadata.IncompleteReason,
		})
	if err != nil {
		return errors.Join(auditErr, err)
	}
	return errors.Join(auditErr, poller.store.ResolveMeterIntegrityFailure(ctx, host.ID, host.InstallationID,
		recovered.StartedAt, recovered.Reason, recovered.RecoveredAt))
}

// AuditMeter compares the retained Node and Panel prefix for an explicit Host check.
func (poller *Poller) AuditMeter(ctx context.Context, hostID domain.HostID) error {
	ctx, cancel := context.WithTimeout(ctx, hostTimeout)
	defer cancel()
	host, err := poller.store.GetHost(ctx, hostID)
	if err != nil {
		return err
	}
	ack, err := poller.store.UsageAcknowledgedSequence(ctx, host.ID, host.InstallationID)
	if err != nil {
		return err
	}
	if ack == 0 {
		return fmt.Errorf("%w: no acknowledged Meter records", store.ErrNotFound)
	}
	return poller.auditUsageTail(ctx, store.NodeTarget{ID: host.ID, InstallationID: host.InstallationID}, ack)
}

func (poller *Poller) auditIfAvailable(ctx context.Context, host store.NodeTarget, ack uint64) error {
	err := poller.auditUsageTail(ctx, host, ack)
	if errors.Is(err, store.ErrNotFound) {
		return nil
	}
	return err
}

func (poller *Poller) auditUsageTail(ctx context.Context, host store.NodeTarget, acknowledged uint64) error {
	if acknowledged == 0 {
		return nil
	}
	count := min(meterAuditRecords, acknowledged)
	after := acknowledged - count
	batch, _, err := poller.node.PullMeter(ctx, host.ID, nodeproto.MeterPullRequest{
		InstallationID: host.InstallationID, AfterSequence: after,
		MaximumRecords: uint32(count), MaximumBytes: maximumBytes,
	})
	if err != nil {
		return err
	}
	if len(batch.Records) != int(count) || batch.Records[0].Sequence != after+1 ||
		batch.Records[len(batch.Records)-1].Sequence != acknowledged {
		// A fully idle Host may have legitimately aged this tail out of the
		// bounded Node journal. Absence is not evidence of disagreement.
		return fmt.Errorf("%w: Meter audit tail unavailable", store.ErrNotFound)
	}
	for index := range batch.Records {
		batch.Records[index].HostID = host.ID
	}
	err = poller.store.CompareUsageRecords(ctx, host.ID, host.InstallationID, batch.Records)
	if errors.Is(err, store.ErrMeterLedgerMismatch) {
		return errors.Join(err, poller.store.RecordMeterAuditFailure(ctx, host.ID, host.InstallationID, time.Now().UTC()))
	}
	return err
}
