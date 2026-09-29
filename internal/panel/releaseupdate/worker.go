// Package releaseupdate delivers the Panel's committed release to enrolled Nodes.
package releaseupdate

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"sync"
	"time"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/nodeproto"
	"github.com/Ithildur/virtoka/internal/panel/store"
	releasepkg "github.com/Ithildur/virtoka/internal/release"
	"github.com/Ithildur/virtoka/internal/version"
)

// Node is the maintenance surface used for one synchronous artifact delivery.
type Node interface {
	Call(context.Context, domain.HostID, nodeproto.Protocol, nodeproto.Method, domain.OperationID, any, any) error
	StageRelease(context.Context, domain.HostID, domain.OperationID, nodeproto.ReleaseStageRequest, uint64, io.Reader) (nodeproto.ReleaseStageResponse, error)
	ActivateRelease(context.Context, domain.HostID, domain.OperationID, nodeproto.ReleaseActivateRequest,
		time.Duration) (nodeproto.ReleaseActionResponse, error)
	RollbackRelease(context.Context, domain.HostID, domain.OperationID, nodeproto.ReleaseRollbackRequest,
		time.Duration) (nodeproto.ReleaseActionResponse, error)
}

const (
	interval         = 5 * time.Second
	attemptTimeout   = 15 * time.Minute
	releaseTimeout   = 3 * time.Minute
	reconnectTimeout = 5 * time.Minute
	retryDelay       = 30 * time.Second
	concurrency      = 4
)

// Worker transfers each artifact completely before activating that Node.
type Worker struct {
	store      *store.Platform
	node       Node
	logger     *slog.Logger
	bundleRoot string

	verifyMu       sync.Mutex
	verifiedDigest string
}

// New constructs the post-commit Node delivery worker.
func New(platform *store.Platform, node Node, logger *slog.Logger, bundleRoot string) *Worker {
	return &Worker{store: platform, node: node, logger: logger, bundleRoot: bundleRoot}
}

// Run resumes interrupted claims, then keeps independent Node deliveries bounded.
func (worker *Worker) Run(ctx context.Context) error {
	if err := worker.store.Write(ctx, func(tx *store.PlatformTx) error {
		return tx.ResetRunningReleaseUpdateHosts(ctx)
	}); err != nil {
		worker.logger.Error("reset interrupted Node release deliveries", "error", err)
	}
	var active sync.WaitGroup
	slots := make(chan struct{}, concurrency)
	worker.runPass(ctx, slots, &active)
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			active.Wait()
			return ctx.Err()
		case <-ticker.C:
			worker.runPass(ctx, slots, &active)
		}
	}
}

func (worker *Worker) runPass(ctx context.Context, slots chan struct{}, active *sync.WaitGroup) {
	cutoff := time.Now().UTC().Add(-attemptTimeout - 30*time.Second)
	due, err := worker.store.HasDueReleaseUpdateHosts(ctx, cutoff)
	if err != nil {
		if ctx.Err() == nil {
			worker.logger.Error("check due Node release deliveries", "error", err)
		}
		return
	}
	if !due {
		return
	}
	if err := worker.store.Write(ctx, func(tx *store.PlatformTx) error {
		return tx.RequeueExpiredReleaseUpdateHosts(ctx, cutoff)
	}); err != nil {
		if ctx.Err() == nil {
			worker.logger.Error("requeue expired Node release deliveries", "error", err)
		}
		return
	}
	for {
		select {
		case slots <- struct{}{}:
		case <-ctx.Done():
			return
		default:
			return
		}
		var update releasepkg.UpdateTransaction
		var job releasepkg.UpdateHost
		err := worker.store.Write(ctx, func(tx *store.PlatformTx) error {
			var err error
			update, job, err = tx.ClaimReleaseUpdateHost(ctx)
			return err
		})
		if errors.Is(err, store.ErrNotFound) {
			<-slots
			return
		}
		if err != nil {
			<-slots
			if ctx.Err() == nil {
				worker.logger.Error("claim Node release delivery", "error", err)
			}
			return
		}
		active.Go(func() {
			defer func() { <-slots }()
			worker.deliver(ctx, update, job)
		})
	}
}

func (worker *Worker) deliver(parent context.Context, update releasepkg.UpdateTransaction,
	job releasepkg.UpdateHost) {
	ctx, cancel := context.WithTimeout(parent, attemptTimeout)
	defer cancel()
	skipped, deliveryErr := worker.deliverHost(ctx, update, job)
	if deliveryErr != nil && job.AttemptCount >= 3 {
		cleanupCtx, cleanupCancel := context.WithTimeout(context.WithoutCancel(parent), 30*time.Second)
		if err := worker.closeHostUpdate(cleanupCtx, job); err != nil {
			worker.logger.Warn("close failed Node release delivery", "update_id", update.ID,
				"host_id", job.HostID, "error", err)
		}
		cleanupCancel()
	}
	finishCtx, finishCancel := context.WithTimeout(context.WithoutCancel(parent), 10*time.Second)
	defer finishCancel()
	if deliveryErr == nil {
		err := worker.store.Write(finishCtx, func(tx *store.PlatformTx) error {
			_, err := tx.CompleteReleaseUpdateHost(finishCtx, update.ID, job.HostID, job.AttemptCount, skipped)
			return err
		})
		if err != nil {
			worker.logger.Error("complete Node release delivery", "update_id", update.ID,
				"host_id", job.HostID, "attempt", job.AttemptCount, "error", err)
		}
		return
	}
	terminal := false
	err := worker.store.Write(finishCtx, func(tx *store.PlatformTx) error {
		var err error
		_, terminal, err = tx.FailReleaseUpdateHost(finishCtx, update.ID, job.HostID,
			job.AttemptCount, deliveryErr, time.Now().UTC().Add(retryDelay))
		return err
	})
	if err != nil {
		worker.logger.Error("record Node release delivery failure", "update_id", update.ID,
			"host_id", job.HostID, "attempt", job.AttemptCount, "error", err)
		return
	}
	level := slog.LevelWarn
	message := "Node release delivery deferred"
	if terminal {
		level = slog.LevelError
		message = "Node release delivery failed"
	}
	worker.logger.Log(parent, level, message, "update_id", update.ID,
		"host_id", job.HostID, "attempt", job.AttemptCount, "error", deliveryErr)
}

func (worker *Worker) deliverHost(ctx context.Context, update releasepkg.UpdateTransaction,
	job releasepkg.UpdateHost) (bool, error) {
	host, err := worker.store.GetHost(ctx, domain.HostID(job.HostID))
	if errors.Is(err, store.ErrNotFound) {
		return true, nil
	}
	if err != nil {
		return false, err
	}
	if host.Lifecycle == domain.HostLifecycleRemoved {
		return true, nil
	}
	if host.Lifecycle != domain.HostLifecycleEnrolled || host.InstallationID == "" {
		return false, fmt.Errorf("Host %d is not enrolled", host.ID)
	}
	candidate, err := worker.store.GetRelease(ctx, update.CandidateVersion)
	if err != nil || candidate.Digest != update.CandidateDigest {
		return false, errors.Join(err, fmt.Errorf("release candidate record is invalid"))
	}
	if err := worker.verifyBundle(candidate); err != nil {
		return false, fmt.Errorf("verify installed release bundle: %w", err)
	}
	updateID := fmt.Sprintf("%s-host-%d", update.ID, host.ID)
	hello, err := worker.readHello(ctx, host)
	if err != nil {
		return false, err
	}
	hello, err = worker.reconcileLocalUpdate(ctx, host, hello, updateID)
	if err != nil {
		return false, err
	}
	fact, matched, err := releaseFact(hello.ReleaseUpdate, updateID, candidate, job.OldDigest)
	if err != nil {
		return false, fmt.Errorf("Host %d returned an invalid Node release transition: %w", host.ID, err)
	}
	if isCandidate(hello, candidate) {
		if matched {
			switch fact.State {
			case nodeproto.ReleaseUpdateCandidateActive, nodeproto.ReleaseUpdateCommitted:
				if err := worker.commit(ctx, updateID, host, candidate); err != nil {
					return false, err
				}
			default:
				return false, fmt.Errorf("Host %d reports the candidate from an incomplete local phase", host.ID)
			}
		}
	} else {
		if !version.Newer(candidate.Manifest.NodeVersion, hello.Version) {
			return false, fmt.Errorf("Host %d cannot upgrade Node from %s to %s", host.ID, hello.Version, candidate.Manifest.NodeVersion)
		}
		if hello.ReleaseDigest != job.OldDigest {
			return false, fmt.Errorf("Host %d source release changed after the Node update was queued", host.ID)
		}
		stageRequired := true
		if matched {
			switch fact.State {
			case nodeproto.ReleaseUpdateStaged, nodeproto.ReleaseUpdateCandidateHealthy,
				nodeproto.ReleaseUpdateActivationPending:
				stageRequired = false
			case nodeproto.ReleaseUpdateRollbackPending:
				hello, err = worker.waitForRelease(ctx, host, fact.PreviousDigest)
				if err != nil {
					return false, err
				}
				if hello.ReleaseDigest != job.OldDigest {
					return false, fmt.Errorf("Host %d rolled back to a different Node release", host.ID)
				}
			case nodeproto.ReleaseUpdateCandidateActive, nodeproto.ReleaseUpdateCommitted:
				return false, fmt.Errorf("Host %d Node release identity differs from its local update phase", host.ID)
			}
		}
		artifact, err := candidate.Manifest.ArtifactFor(host.OperatingSystem, host.Architecture, host.Profile)
		if err != nil {
			return false, fmt.Errorf("select Node artifact for Host %d: %w", host.ID, err)
		}
		if stageRequired {
			if err := worker.checkReleaseSpace(ctx, host, artifact.Size); err != nil {
				return false, err
			}
			if err := worker.stage(ctx, updateID, host, candidate, artifact); err != nil {
				return false, err
			}
		}
		hello, err = worker.activate(ctx, updateID, host, candidate)
		if err != nil {
			return false, err
		}
		if err := worker.commit(ctx, updateID, host, candidate); err != nil {
			return false, err
		}
	}
	return false, worker.store.Write(ctx, func(tx *store.PlatformTx) error {
		return tx.RecordHostHeartbeat(ctx, host.ID, hello.InstallationID,
			hello.OperatingSystem, hello.Architecture, hello.Version,
			hello.ReleaseDigest, hello.Capabilities)
	})
}

func (worker *Worker) verifyBundle(candidate releasepkg.Imported) error {
	worker.verifyMu.Lock()
	defer worker.verifyMu.Unlock()
	if worker.verifiedDigest == candidate.Digest {
		return nil
	}
	if err := releasepkg.VerifyBundle(worker.bundleRoot, candidate.Manifest); err != nil {
		return err
	}
	worker.verifiedDigest = candidate.Digest
	return nil
}

func (worker *Worker) checkReleaseSpace(ctx context.Context, host domain.Host, artifactSize uint64) error {
	var health nodeproto.HealthResponse
	if err := worker.node.Call(ctx, host.ID, nodeproto.ProtocolMaintenanceV1, nodeproto.MethodHealth, "",
		nodeproto.EmptyRequest{}, &health); err != nil {
		return fmt.Errorf("read Node release storage on Host %d: %w", host.ID, err)
	}
	if err := health.Validate(); err != nil {
		return fmt.Errorf("Host %d returned invalid health for the Node update: %w", host.ID, err)
	}
	if !health.ReleaseReady {
		return fmt.Errorf("Host %d current Node release is not healthy", host.ID)
	}
	// Staging and the stable supervisor each hold one candidate binary while
	// the read-only probe may copy the bounded local operation journal.
	required := artifactSize*2 + 256<<20 + 4<<20
	if health.FreeReleaseBytes < required {
		return fmt.Errorf("Host %d has insufficient space for the Node release", host.ID)
	}
	return nil
}

func (worker *Worker) readHello(ctx context.Context, host domain.Host) (nodeproto.HelloResponse, error) {
	var hello nodeproto.HelloResponse
	err := worker.node.Call(ctx, host.ID, nodeproto.ProtocolMaintenanceV1, nodeproto.MethodHello, "",
		nodeproto.HelloRequest{ExpectedInstallationID: host.InstallationID, ExpectedProfile: host.Profile,
			BusinessProtocol: nodeproto.ProtocolBusinessV1}, &hello)
	if err != nil {
		return nodeproto.HelloResponse{}, err
	}
	if err := validateHello(host, hello); err != nil {
		return nodeproto.HelloResponse{}, err
	}
	return hello, nil
}

func isCandidate(hello nodeproto.HelloResponse, candidate releasepkg.Imported) bool {
	return hello.ReleaseDigest == candidate.Digest &&
		hello.Version == candidate.Manifest.NodeVersion
}

func releaseFact(fact *nodeproto.ReleaseUpdateFact, updateID string,
	candidate releasepkg.Imported, previousDigest string) (nodeproto.ReleaseUpdateFact, bool, error) {
	if fact == nil || fact.UpdateID != updateID {
		return nodeproto.ReleaseUpdateFact{}, false, nil
	}
	if fact.CandidateDigest != candidate.Digest ||
		fact.PreviousDigest != previousDigest {
		return nodeproto.ReleaseUpdateFact{}, false, fmt.Errorf("local update identity differs")
	}
	return *fact, true, nil
}

func terminalReleaseState(state nodeproto.ReleaseUpdateState) bool {
	return state == nodeproto.ReleaseUpdateCommitted || state == nodeproto.ReleaseUpdateRolledBack ||
		state == nodeproto.ReleaseUpdateAborted
}

func (worker *Worker) reconcileLocalUpdate(ctx context.Context, host domain.Host,
	hello nodeproto.HelloResponse, updateID string) (nodeproto.HelloResponse, error) {
	fact := hello.ReleaseUpdate
	if fact == nil || fact.UpdateID == updateID || terminalReleaseState(fact.State) {
		return hello, nil
	}
	response, err := worker.rollback(ctx, host, *fact)
	if err != nil {
		return nodeproto.HelloResponse{}, fmt.Errorf("close previous Node update on Host %d: %w", host.ID, err)
	}
	if response.Restarting {
		return worker.waitForRelease(ctx, host, fact.PreviousDigest)
	}
	refreshed, err := worker.readHello(ctx, host)
	return refreshed, err
}

func (worker *Worker) stage(ctx context.Context, updateID string, host domain.Host,
	candidate releasepkg.Imported, artifact releasepkg.Artifact) error {
	trust, err := worker.store.ListReleaseTrust(ctx)
	if err != nil {
		return err
	}
	chain := make([]nodeproto.ReleaseTrustRecord, 0, len(trust))
	for _, record := range trust {
		chain = append(chain, nodeproto.ReleaseTrustRecord{
			Sequence: record.Sequence, PublicKey: record.PublicKey,
			SignedBySequence: record.SignedBySequence, Signature: record.Signature,
		})
	}
	file, err := os.Open(releasepkg.ArtifactPath(worker.bundleRoot, artifact))
	if err != nil {
		return fmt.Errorf("open Node artifact for Host %d: %w", host.ID, err)
	}
	response, stageErr := worker.node.StageRelease(ctx, host.ID, domain.OperationID(updateID),
		nodeproto.ReleaseStageRequest{
			UpdateID: updateID, Manifest: candidate.Canonical, Signature: candidate.Signature,
			SigningKeySequence: candidate.SigningKeySequence, TrustChain: chain, ArtifactID: artifact.ID,
		}, artifact.Size, file)
	closeErr := file.Close()
	if err := errors.Join(stageErr, closeErr); err != nil {
		return fmt.Errorf("stage Node release on Host %d: %w", host.ID, err)
	}
	if response.UpdateID != updateID ||
		response.ReleaseDigest != candidate.Digest || response.ArtifactDigest != artifact.SHA256 ||
		response.State != "staged" {
		return fmt.Errorf("Host %d returned an invalid Node staging fact", host.ID)
	}
	return nil
}

func (worker *Worker) activate(ctx context.Context, updateID string, host domain.Host,
	candidate releasepkg.Imported) (nodeproto.HelloResponse, error) {
	request := nodeproto.ReleaseActivateRequest{UpdateID: updateID,
		ReleaseDigest: candidate.Digest,
		Action:        nodeproto.ReleaseActivateCandidate}
	response, callErr := worker.node.ActivateRelease(ctx, host.ID, domain.OperationID(updateID),
		request, releaseTimeout)
	if callErr == nil && (response.UpdateID != updateID ||
		response.ReleaseDigest != candidate.Digest ||
		response.State != "activation_pending" || !response.Restarting) {
		return nodeproto.HelloResponse{}, fmt.Errorf("Host %d returned an invalid Node activation fact", host.ID)
	}
	hello, err := worker.waitForHello(ctx, host, func(hello nodeproto.HelloResponse) bool {
		return isCandidate(hello, candidate)
	})
	if err != nil {
		return hello, fmt.Errorf("activate Node release on Host %d: %w", host.ID, errors.Join(callErr, err))
	}
	return hello, nil
}

func (worker *Worker) waitForRelease(ctx context.Context, host domain.Host, digest string) (nodeproto.HelloResponse, error) {
	return worker.waitForHello(ctx, host, func(hello nodeproto.HelloResponse) bool {
		return hello.ReleaseDigest == digest
	})
}

func (worker *Worker) waitForHello(parent context.Context, host domain.Host,
	matches func(nodeproto.HelloResponse) bool) (nodeproto.HelloResponse, error) {
	ctx, cancel := context.WithTimeout(parent, reconnectTimeout)
	defer cancel()
	var lastErr error
	for {
		hello, err := worker.readHello(ctx, host)
		if err == nil {
			if matches(hello) {
				return hello, nil
			}
			lastErr = fmt.Errorf("Host %d still reports Node release %s (digest %s)",
				host.ID, hello.Version, hello.ReleaseDigest)
		} else if ctx.Err() == nil {
			lastErr = err
		}
		select {
		case <-ctx.Done():
			return nodeproto.HelloResponse{}, errors.Join(ctx.Err(), lastErr)
		case <-time.After(time.Second):
		}
	}
}

func (worker *Worker) commit(ctx context.Context, updateID string, host domain.Host,
	candidate releasepkg.Imported) error {
	request := nodeproto.ReleaseActivateRequest{UpdateID: updateID,
		ReleaseDigest: candidate.Digest,
		Action:        nodeproto.ReleaseCommitCandidate}
	response, err := worker.node.ActivateRelease(ctx, host.ID, domain.OperationID(updateID),
		request, releaseTimeout)
	if err != nil {
		return fmt.Errorf("commit Node release on Host %d: %w", host.ID, err)
	}
	if response.UpdateID != updateID ||
		response.ReleaseDigest != candidate.Digest || response.State != "committed" || response.Restarting {
		return fmt.Errorf("Host %d returned an invalid Node commit fact", host.ID)
	}
	return nil
}

func (worker *Worker) rollback(ctx context.Context, host domain.Host,
	fact nodeproto.ReleaseUpdateFact) (nodeproto.ReleaseActionResponse, error) {
	request := nodeproto.ReleaseRollbackRequest{
		UpdateID:      fact.UpdateID,
		ReleaseDigest: fact.CandidateDigest,
	}
	response, err := worker.node.RollbackRelease(ctx, host.ID, domain.OperationID(fact.UpdateID),
		request, releaseTimeout)
	if err != nil {
		return nodeproto.ReleaseActionResponse{}, err
	}
	if response.UpdateID != fact.UpdateID ||
		response.ReleaseDigest != fact.CandidateDigest {
		return nodeproto.ReleaseActionResponse{}, fmt.Errorf("Host %d returned an invalid Node rollback fact", host.ID)
	}
	switch response.State {
	case string(nodeproto.ReleaseUpdateRollbackPending):
		if !response.Restarting {
			return nodeproto.ReleaseActionResponse{}, fmt.Errorf("Host %d returned an invalid Node rollback fact", host.ID)
		}
	case string(nodeproto.ReleaseUpdateRolledBack), string(nodeproto.ReleaseUpdateAborted):
		if response.Restarting {
			return nodeproto.ReleaseActionResponse{}, fmt.Errorf("Host %d returned an invalid Node rollback fact", host.ID)
		}
	default:
		return nodeproto.ReleaseActionResponse{}, fmt.Errorf("Host %d returned an invalid Node rollback fact", host.ID)
	}
	return response, nil
}

func (worker *Worker) closeHostUpdate(ctx context.Context, job releasepkg.UpdateHost) error {
	host, err := worker.store.GetHost(ctx, domain.HostID(job.HostID))
	if errors.Is(err, store.ErrNotFound) || err == nil && host.Lifecycle == domain.HostLifecycleRemoved {
		return nil
	}
	if err != nil {
		return err
	}
	hello, err := worker.readHello(ctx, host)
	if err != nil {
		return err
	}
	if hello.ReleaseUpdate == nil || terminalReleaseState(hello.ReleaseUpdate.State) {
		return nil
	}
	_, err = worker.rollback(ctx, host, *hello.ReleaseUpdate)
	return err
}

func validateHello(host domain.Host, hello nodeproto.HelloResponse) error {
	if err := hello.Validate(); err != nil {
		return fmt.Errorf("invalid Node hello: %w", err)
	}
	if hello.InstallationID != host.InstallationID || hello.OperatingSystem != host.OperatingSystem ||
		hello.Architecture != host.Architecture || hello.Profile != host.Profile ||
		hello.BusinessProtocol != nodeproto.ProtocolBusinessV1 || hello.HostBootID == "" ||
		hello.UTC.IsZero() || hello.Capabilities.Validate() != nil {
		return fmt.Errorf("Node hello does not match Host %d", host.ID)
	}
	return nil
}
