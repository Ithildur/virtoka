package update

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/Ithildur/virtoka/internal/panel/releasefeed"
	"github.com/Ithildur/virtoka/internal/panel/updatecontrol"
	"github.com/Ithildur/virtoka/internal/release"
	"github.com/Ithildur/virtoka/internal/version"
)

const (
	updateExecutionLimit = 90 * time.Minute
	commandLimit         = 45 * time.Minute
	versionCommandLimit  = 10 * time.Second
	commitPollInterval   = time.Second
	maximumLogTail       = 32 << 10
	maximumVersionOutput = 256
)

type executor struct {
	controller  *Controller
	request     request
	status      Status
	transaction transaction
	log         *os.File
}

type verifiedCandidate struct {
	signed release.SignedManifest
	root   string
}

type limitedOutput struct {
	raw      []byte
	maximum  int
	overflow bool
}

func (output *limitedOutput) Write(raw []byte) (int, error) {
	written := len(raw)
	remaining := output.maximum - len(output.raw)
	if remaining < len(raw) {
		output.overflow = true
		if remaining < 0 {
			remaining = 0
		}
		raw = raw[:remaining]
	}
	output.raw = append(output.raw, raw...)
	return written, nil
}

type verifyOutput struct {
	Verified           bool   `json:"verified"`
	Version            string `json:"version"`
	Digest             string `json:"digest"`
	Schema             uint64 `json:"schema"`
	SigningKeySequence uint64 `json:"signing_key_sequence"`
	PreviousSchema     uint64 `json:"previous_schema"`
	PreviousVersion    string `json:"previous_version"`
}

// Execute runs or resumes the one durable job. It runs as root from the
// dedicated systemd unit or the recovery CLI, never inside the HTTP service.
func (controller *Controller) Execute(ctx context.Context) error {
	if os.Geteuid() != 0 {
		return errors.New("Panel update execution requires root")
	}
	if err := controller.requireInstallLayout(); err != nil {
		return err
	}
	lock, err := acquireLock(filepath.Join(controller.config.StateRoot, "execute.lock"), 0)
	if err != nil {
		return err
	}
	defer lock.Close()
	var request request
	localRecovery := false
	raw, err := readRegular(controller.requestPath(), maximumStateBytes)
	if errors.Is(err, os.ErrNotExist) {
		request, err = controller.pendingRecovery()
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		localRecovery = true
	} else if err == nil {
		err = decodeExact(raw, &request)
	}
	if err != nil {
		return err
	}
	if !validRequest(request) {
		return errors.New("Panel update request is invalid")
	}
	status, err := controller.Status()
	if err != nil || status.ID != request.ID || status.TargetVersion != request.TargetVersion ||
		status.ExpectedCurrentVersion != request.ExpectedCurrentVersion {
		return errors.New("Panel update request and status differ")
	}
	logFlags := os.O_CREATE | os.O_APPEND | os.O_WRONLY
	if request.Action == requestUpdate && status.State == StateQueued && status.Phase == PhaseQueued {
		logFlags = os.O_CREATE | os.O_TRUNC | os.O_WRONLY
	}
	log, err := os.OpenFile(controller.logPath(), logFlags, 0o600)
	if err != nil {
		return err
	}
	execution := &executor{controller: controller, request: request, status: status, log: log}
	defer log.Close()
	if localRecovery {
		execution.printf("root resumed existing Panel update %s\n", request.ID)
	}
	if raw, err := readRegular(controller.transactionPath(), maximumStateBytes); err == nil {
		if decodeErr := decodeExact(raw, &execution.transaction); decodeErr != nil ||
			execution.transaction.Format != transactionFormat || execution.transaction.JobID != request.ID {
			return errors.New("Panel update transaction is invalid")
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if status.State == StateCompleted {
		if execution.transaction.JobID != "" && execution.transaction.Phase != PhaseDone {
			return errors.New("completed Panel update has an unfinished transaction")
		}
		return execution.finishCompleted()
	}
	if status.State == StateFailed {
		if execution.transaction.JobID != "" {
			return errors.New("failed Panel update still owns a transaction")
		}
		return controller.removeRequest()
	}
	jobContext, cancel := context.WithTimeout(ctx, updateExecutionLimit)
	defer cancel()
	updateErr := execution.run(jobContext)
	if updateErr == nil {
		return nil
	}
	if execution.transaction.Phase == PhaseDone {
		// A committed update only needs cleanup. Keep the request so systemd
		// retries the same transaction instead of requiring another update.
		return updateErr
	}
	if execution.transaction.Phase == PhaseSchemaMigrating && errors.Is(updateErr, context.Canceled) {
		// An interrupted migration has no command outcome. Keep its request for resumption.
		return updateErr
	}
	if err := execution.recordFailure(updateErr); err != nil {
		return errors.Join(updateErr, err)
	}
	if localRecovery {
		return updateErr
	}
	// The job outcome is durable. Returning nil prevents systemd from retrying
	// an explicit candidate failure as though the worker itself had crashed.
	return nil
}

// pendingRecovery resumes only an existing root-owned transaction when its
// submission is absent, including after an interrupted recovery attempt.
// It cannot discover a new release or change the candidate paths.
func (controller *Controller) pendingRecovery() (request, error) {
	raw, err := readRegular(controller.transactionPath(), maximumStateBytes)
	if err != nil {
		return request{}, err
	}
	var transaction transaction
	if err := decodeExact(raw, &transaction); err != nil || transaction.Format != transactionFormat ||
		transaction.JobID == "" || !validUpdateActor(transaction.Actor) {
		return request{}, errors.New("Panel update recovery transaction is invalid")
	}
	status, err := controller.Status()
	if err != nil {
		return request{}, err
	}
	recoverable := status.State == StateIncomplete || status.State == StateRunning || status.State == StateQueued ||
		status.State == StateCompleted && transaction.Phase == PhaseDone
	if !recoverable || status.ID != transaction.JobID ||
		status.CandidateDigest != transaction.CandidateDigest {
		return request{}, errors.New("Panel update recovery status differs from its transaction")
	}
	return request{Format: requestFormat, ID: transaction.JobID, Action: requestRecovery,
		IdempotencyKey: "root-recovery:" + transaction.JobID,
		Channel:        status.Channel, TargetVersion: status.TargetVersion,
		ExpectedCurrentVersion: status.ExpectedCurrentVersion,
		Actor:                  transaction.Actor, RequestedBy: transaction.Actor, RequestedAt: time.Now().UTC()}, nil
}

func (execution *executor) run(ctx context.Context) error {
	if execution.transaction.JobID != "" {
		return execution.resume(ctx)
	}
	if err := execution.phase(PhaseResolving); err != nil {
		return err
	}
	if !version.Newer(execution.request.TargetVersion, execution.request.ExpectedCurrentVersion) {
		return ErrAlreadyCurrent
	}
	asset, err := execution.controller.source.Find(ctx, execution.request.TargetVersion)
	if err != nil {
		return err
	}
	if err := execution.phase(PhaseDownloading); err != nil {
		return err
	}
	temporaryRoot, err := os.MkdirTemp(execution.controller.config.StagingRoot, ".download-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(temporaryRoot)
	archive := filepath.Join(temporaryRoot, "release.tar.gz")
	execution.printf("download %s\n", asset.URL)
	if err := execution.controller.source.Download(ctx, asset, archive); err != nil {
		return err
	}
	extractRoot := filepath.Join(temporaryRoot, "extract")
	packageRoot, err := releasefeed.Extract(archive, extractRoot, asset.Version)
	if err != nil {
		return err
	}
	if err := execution.phase(PhaseVerifying); err != nil {
		return err
	}
	candidate, err := execution.verifyCandidate(ctx, packageRoot)
	if err != nil {
		return err
	}
	identity := fmt.Sprintf("%s-%s", strings.TrimPrefix(candidate.signed.Digest, "sha256:"), execution.request.ID)
	staging := filepath.Join(execution.controller.config.StagingRoot, identity)
	if !within(execution.controller.config.StagingRoot, staging) || filepath.Dir(staging) != execution.controller.config.StagingRoot {
		return errors.New("candidate staging path is invalid")
	}
	if _, err := os.Lstat(staging); errors.Is(err, os.ErrNotExist) {
		if err := os.Rename(packageRoot, staging); err != nil {
			return err
		}
		if err := execution.controller.makeBundleReadable(staging); err != nil {
			return err
		}
		if err := syncDirectory(execution.controller.config.StagingRoot); err != nil {
			return err
		}
	} else if err != nil {
		return err
	} else if release.VerifyBundle(staging, candidate.signed.Manifest) != nil {
		return errors.New("existing candidate staging directory differs")
	}
	candidate.root = staging
	execution.transaction = transaction{Format: transactionFormat, JobID: execution.request.ID,
		Phase: PhasePlatformPreparing, BundleRoot: staging, Actor: execution.request.Actor,
		CandidateDigest: candidate.signed.Digest}
	execution.status.CandidateDigest = candidate.signed.Digest
	if err := execution.persistTransaction(); err != nil {
		execution.transaction = transaction{}
		return err
	}
	return execution.preparePlatformAndPanel(ctx, candidate.signed)
}

func (execution *executor) resume(ctx context.Context) error {
	if execution.transaction.Phase == PhaseDone {
		return execution.finishCompleted()
	}
	raw, err := readRegular(filepath.Join(execution.transaction.BundleRoot, "manifest.json"), release.MaximumManifestSize)
	if err != nil {
		return fmt.Errorf("candidate bundle is unavailable during recovery: %w", err)
	}
	manifest, err := release.Parse(raw)
	if err != nil || release.Digest(raw) != execution.transaction.CandidateDigest ||
		manifest.ProductVersion != execution.request.TargetVersion || execution.transaction.Actor != execution.request.Actor {
		return errors.New("candidate bundle identity changed during recovery")
	}
	signature, err := readRegular(filepath.Join(execution.transaction.BundleRoot, "manifest.sig"), 1<<10)
	if err != nil {
		return err
	}
	signed := release.SignedManifest{Manifest: manifest, Canonical: raw, Signature: signature,
		Digest: execution.transaction.CandidateDigest}
	switch execution.transaction.Phase {
	case PhasePlatformPreparing:
		return execution.preparePlatformAndPanel(ctx, signed)
	case PhasePanelPreparing:
		return execution.preparePanel(ctx, signed)
	case PhasePanelSwitching, PhaseSchemaMigrating:
		return execution.switchAndMigrate(ctx)
	case PhasePanelStarting, PhaseCommitting:
		return execution.startAndCommit(ctx)
	case PhaseCleaning:
		return execution.cleanup()
	default:
		return fmt.Errorf("unsupported recovery phase %s", execution.transaction.Phase)
	}
}

func (execution *executor) preparePlatformAndPanel(ctx context.Context, signed release.SignedManifest) error {
	if err := execution.phase(PhasePlatformPreparing); err != nil {
		return err
	}
	if err := execution.waitForUpdateControl(ctx); err != nil {
		return err
	}
	prepareContext, cancel := context.WithTimeout(ctx, 45*time.Minute)
	result, err := updatecontrol.RequestPrepare(prepareContext, execution.controller.config.UpdateSocket,
		execution.transaction.BundleRoot, execution.transaction.Actor)
	cancel()
	if err != nil {
		return err
	}
	if result.CandidateVersion != execution.request.TargetVersion || result.PreviousVersion != execution.request.ExpectedCurrentVersion ||
		result.CandidateDigest != execution.transaction.CandidateDigest || result.Phase != "panel_staging" {
		return errors.New("Panel returned different release update facts")
	}
	execution.transaction.UpdateID = result.UpdateID
	execution.status.UpdateID = result.UpdateID
	if err := execution.phase(PhasePanelPreparing); err != nil {
		return err
	}
	return execution.preparePanel(ctx, signed)
}

func (execution *executor) preparePanel(ctx context.Context, signed release.SignedManifest) error {
	previous, err := execution.controller.currentSlot(execution.controller.config.CurrentLink)
	if err != nil {
		return err
	}
	retired := ""
	if _, err := os.Lstat(execution.controller.config.PreviousLink); err == nil {
		retired, err = execution.controller.currentSlot(execution.controller.config.PreviousLink)
		if err != nil {
			return err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	candidate, err := execution.controller.prepareSlot(execution.transaction.BundleRoot, signed)
	if err != nil {
		return err
	}
	execution.transaction.PreviousSlot = previous
	execution.transaction.CandidateSlot = candidate
	execution.transaction.RetiredSlot = retired
	if err := execution.phase(PhasePanelSwitching); err != nil {
		return err
	}
	return execution.switchAndMigrate(ctx)
}

func (execution *executor) switchAndMigrate(ctx context.Context) error {
	if err := execution.systemctl(ctx, "stop", execution.controller.config.Service); err != nil {
		return err
	}
	current, err := execution.controller.currentSlot(execution.controller.config.CurrentLink)
	if err != nil {
		return err
	}
	if current != execution.transaction.PreviousSlot && current != execution.transaction.CandidateSlot {
		return errors.New("current Panel slot is outside the update transaction")
	}
	if err := execution.phase(PhaseSchemaMigrating); err != nil {
		return err
	}
	// Migration skips the versions already committed and reapplies grants.
	candidateBinary := filepath.Join(execution.transaction.CandidateSlot, "panel")
	if err := execution.command(ctx, candidateBinary, "database", "migrate", "--config", execution.controller.config.ConfigPath,
		"--database-admin-user", execution.controller.config.DatabaseAdminUser,
		"--database-admin-password-file", execution.controller.config.DatabaseAdminPassword); err != nil {
		return fmt.Errorf("candidate database migration failed: %w", err)
	}
	if err := execution.activateCandidateSlot(); err != nil {
		return fmt.Errorf("activate candidate Panel after database migration: %w", err)
	}
	if err := execution.phase(PhasePanelStarting); err != nil {
		return err
	}
	return execution.startAndCommit(ctx)
}

func (execution *executor) startAndCommit(ctx context.Context) error {
	current, err := execution.controller.currentSlot(execution.controller.config.CurrentLink)
	if err != nil || current != execution.transaction.CandidateSlot {
		return errors.New("candidate Panel slot is not active")
	}
	if err := execution.systemctl(ctx, "start", execution.controller.config.Service); err != nil {
		return fmt.Errorf("start candidate Panel after database migration: %w", err)
	}
	if err := execution.phase(PhaseCommitting); err != nil {
		return err
	}
	status, err := execution.waitForCommit(ctx)
	if err != nil {
		return fmt.Errorf("candidate crossed the database migration boundary: %w", err)
	}
	if status.ID != execution.transaction.UpdateID || status.CandidateVersion != execution.request.TargetVersion ||
		status.PreviousVersion != execution.request.ExpectedCurrentVersion ||
		status.CandidateDigest != execution.transaction.CandidateDigest || status.Phase != release.UpdateComplete ||
		status.Outcome != release.UpdateOutcomeCommitted {
		return errors.New("candidate returned inconsistent commit facts")
	}
	if err := execution.phase(PhaseCleaning); err != nil {
		return err
	}
	return execution.cleanup()
}

func (execution *executor) activateCandidateSlot() error {
	current, err := execution.controller.currentSlot(execution.controller.config.CurrentLink)
	if err != nil {
		return err
	}
	if current != execution.transaction.PreviousSlot && current != execution.transaction.CandidateSlot {
		return errors.New("current Panel slot is outside the update transaction")
	}
	if err := execution.controller.switchLink(execution.controller.config.PreviousLink,
		execution.transaction.PreviousSlot); err != nil {
		return err
	}
	if current == execution.transaction.PreviousSlot {
		return execution.controller.switchLink(execution.controller.config.CurrentLink,
			execution.transaction.CandidateSlot)
	}
	return nil
}

func (execution *executor) waitForCommit(ctx context.Context) (release.UpdateTransaction, error) {
	deadline := time.Now().Add(15 * time.Minute)
	var last release.UpdateTransaction
	for time.Now().Before(deadline) {
		status, err := execution.readUpdateStatus(ctx, filepath.Join(execution.transaction.CandidateSlot, "panel"))
		if err == nil {
			last = status
			if status.Phase == release.UpdateComplete && status.Outcome == release.UpdateOutcomeCommitted {
				return status, nil
			}
			if status.Phase == release.UpdateIncomplete {
				return status, errors.New("Panel update is incomplete")
			}
		}
		if stopped, checkErr := execution.serviceStopped(ctx); checkErr == nil && stopped {
			final, finalErr := execution.readUpdateStatus(ctx, filepath.Join(execution.transaction.CandidateSlot, "panel"))
			if finalErr != nil {
				return last, errors.Join(errors.New("candidate Panel service stopped"), finalErr)
			}
			return final, errors.New("candidate Panel service stopped")
		}
		timer := time.NewTimer(commitPollInterval)
		select {
		case <-ctx.Done():
			timer.Stop()
			return last, ctx.Err()
		case <-timer.C:
		}
	}
	return last, errors.New("timed out waiting for Panel commit")
}

func (execution *executor) cleanup() error {
	if execution.transaction.RetiredSlot != "" && execution.transaction.RetiredSlot != execution.transaction.PreviousSlot &&
		execution.transaction.RetiredSlot != execution.transaction.CandidateSlot {
		if !execution.controller.validSlot(execution.transaction.RetiredSlot) {
			return errors.New("retired Panel slot is invalid")
		}
		if err := os.RemoveAll(execution.transaction.RetiredSlot); err != nil {
			return err
		}
		if err := syncDirectory(execution.controller.config.SlotsRoot); err != nil {
			return err
		}
	}
	if err := execution.controller.rotateUpdater(execution.transaction.CandidateSlot, execution.transaction.UpdateID); err != nil {
		return err
	}
	execution.transaction.Phase = PhaseDone
	if err := execution.persistTransaction(); err != nil {
		return err
	}
	return execution.finishCompleted()
}

func (execution *executor) finishCompleted() error {
	if err := execution.removeBundleStaging(); err != nil {
		return err
	}
	execution.status.State = StateCompleted
	execution.status.Phase = PhaseDone
	execution.status.Error = ""
	execution.status.FinishedAt = time.Now().UTC()
	execution.captureLogTail()
	if err := writeJSONAtomic(execution.controller.statusPath(), execution.status, 0o600); err != nil {
		return err
	}
	if err := os.Remove(execution.controller.transactionPath()); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := syncDirectory(execution.controller.config.StateRoot); err != nil {
		return err
	}
	return execution.controller.removeRequest()
}

func (controller *Controller) removeRequest() error {
	if err := os.Remove(controller.requestPath()); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return syncDirectory(controller.config.SubmissionRoot)
}

func (execution *executor) recordFailure(cause error) error {
	execution.status.State = StateFailed
	if execution.transaction.JobID != "" {
		execution.status.State = StateIncomplete
	}
	execution.status.Error = cause.Error()
	execution.status.FinishedAt = time.Now().UTC()
	execution.captureLogTail()
	if err := writeJSONAtomic(execution.controller.statusPath(), execution.status, 0o600); err != nil {
		return errors.Join(cause, fmt.Errorf("persist failed Panel update: %w", err))
	}
	return execution.controller.removeRequest()
}

func (execution *executor) phase(phase Phase) error {
	execution.status.State = StateRunning
	execution.status.Phase = phase
	execution.status.Error = ""
	execution.transaction.Phase = phase
	if execution.transaction.JobID != "" {
		if err := execution.persistTransaction(); err != nil {
			return err
		}
	}
	execution.captureLogTail()
	return writeJSONAtomic(execution.controller.statusPath(), execution.status, 0o600)
}

func (execution *executor) persistTransaction() error {
	return writeJSONAtomic(execution.controller.transactionPath(), execution.transaction, 0o640)
}

func (execution *executor) verifyCandidate(ctx context.Context, root string) (verifiedCandidate, error) {
	current, err := execution.controller.currentSlot(execution.controller.config.CurrentLink)
	if err != nil {
		return verifiedCandidate{}, err
	}
	var verified verifyOutput
	if err := execution.commandJSON(ctx, filepath.Join(current, "panel"), &verified, "verify-release",
		"--config", execution.controller.config.ConfigPath, "--bundle", root); err != nil {
		return verifiedCandidate{}, err
	}
	raw, err := readRegular(filepath.Join(root, "manifest.json"), release.MaximumManifestSize)
	if err != nil {
		return verifiedCandidate{}, err
	}
	manifest, err := release.Parse(raw)
	if err != nil || !verified.Verified || verified.Version != manifest.ProductVersion || verified.Digest != release.Digest(raw) ||
		manifest.ProductVersion != execution.request.TargetVersion ||
		verified.PreviousVersion != execution.request.ExpectedCurrentVersion {
		return verifiedCandidate{}, errors.New("verified release does not match the selected target or installed version")
	}
	panel, _, err := panelArtifacts(manifest)
	if err != nil {
		return verifiedCandidate{}, err
	}
	candidateVersion, err := execution.candidateVersion(ctx, release.ArtifactPath(root, panel))
	if err != nil {
		return verifiedCandidate{}, fmt.Errorf("inspect candidate Panel version: %w", err)
	}
	if candidateVersion != manifest.ProductVersion {
		return verifiedCandidate{}, errors.New("candidate Panel binary version does not match the signed release")
	}
	signature, err := readRegular(filepath.Join(root, "manifest.sig"), 1<<10)
	if err != nil {
		return verifiedCandidate{}, err
	}
	return verifiedCandidate{root: root, signed: release.SignedManifest{Manifest: manifest, Canonical: raw,
		Digest: verified.Digest, Signature: signature, SigningKeySequence: verified.SigningKeySequence}}, nil
}

func (execution *executor) candidateVersion(ctx context.Context, binary string) (string, error) {
	commandContext, cancel := context.WithTimeout(ctx, versionCommandLimit)
	defer cancel()
	output := limitedOutput{maximum: maximumVersionOutput}
	command := exec.CommandContext(commandContext, binary, "--version")
	command.Stdout = &output
	command.Stderr = execution.log
	if err := command.Run(); err != nil {
		if commandContext.Err() != nil {
			return "", commandContext.Err()
		}
		return "", err
	}
	value := strings.TrimSpace(string(output.raw))
	if output.overflow || version.Validate(value) != nil {
		return "", errors.New("candidate Panel returned an invalid version")
	}
	return value, nil
}

func (execution *executor) readUpdateStatus(ctx context.Context, binary string) (release.UpdateTransaction, error) {
	var status release.UpdateTransaction
	err := execution.commandJSON(ctx, binary, &status, "update-status", "--config", execution.controller.config.ConfigPath,
		"--update-id", execution.transaction.UpdateID)
	return status, err
}

func (execution *executor) commandJSON(ctx context.Context, binary string, target any, arguments ...string) error {
	var output bytes.Buffer
	if err := execution.runCommand(ctx, &output, binary, arguments...); err != nil {
		return err
	}
	decoder := json.NewDecoder(&output)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil || decoder.Decode(&struct{}{}) != io.EOF {
		return errors.New("Panel update command returned invalid JSON")
	}
	return nil
}

func (execution *executor) command(ctx context.Context, binary string, arguments ...string) error {
	return execution.runCommand(ctx, execution.log, binary, arguments...)
}

func (execution *executor) runCommand(ctx context.Context, output io.Writer, binary string, arguments ...string) error {
	commandContext, cancel := context.WithTimeout(ctx, commandLimit)
	defer cancel()
	command := exec.CommandContext(commandContext, binary, arguments...)
	command.Stdout = output
	command.Stderr = execution.log
	if err := command.Run(); err != nil {
		if commandContext.Err() != nil {
			return commandContext.Err()
		}
		return fmt.Errorf("run %s %s: %w", filepath.Base(binary), strings.Join(arguments, " "), err)
	}
	return nil
}

func (execution *executor) systemctl(ctx context.Context, arguments ...string) error {
	execution.printf("systemctl %s\n", strings.Join(arguments, " "))
	return execution.command(ctx, "systemctl", arguments...)
}

func (execution *executor) serviceStopped(ctx context.Context) (bool, error) {
	commandContext, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	output, err := exec.CommandContext(commandContext, "systemctl", "show", "--property=ActiveState", "--value",
		execution.controller.config.Service).Output()
	if err != nil {
		return false, err
	}
	switch strings.TrimSpace(string(output)) {
	case "inactive", "failed":
		return true, nil
	case "active", "activating", "deactivating", "reloading":
		return false, nil
	default:
		return false, fmt.Errorf("unknown Panel service state %q", strings.TrimSpace(string(output)))
	}
}

func (execution *executor) printf(format string, values ...any) {
	_, _ = fmt.Fprintf(execution.log, format, values...)
}

func (execution *executor) captureLogTail() {
	if err := execution.log.Sync(); err != nil {
		return
	}
	info, err := execution.log.Stat()
	if err != nil {
		return
	}
	start := max(int64(0), info.Size()-maximumLogTail)
	file, err := os.Open(execution.controller.logPath())
	if err != nil {
		return
	}
	defer file.Close()
	if _, err := file.Seek(start, io.SeekStart); err != nil {
		return
	}
	raw, err := io.ReadAll(io.LimitReader(file, maximumLogTail))
	if err == nil {
		execution.status.LogTail = string(raw)
	}
}

func (execution *executor) removeBundleStaging() error {
	root := execution.transaction.BundleRoot
	if root == "" {
		return nil
	}
	if filepath.Dir(root) != execution.controller.config.StagingRoot ||
		!within(execution.controller.config.StagingRoot, root) {
		return errors.New("update cleanup path is invalid")
	}
	info, err := os.Lstat(root)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return errors.New("update cleanup target is unsafe")
	}
	return os.RemoveAll(root)
}

func (execution *executor) waitForUpdateControl(ctx context.Context) error {
	deadline := time.Now().Add(2 * time.Minute)
	for {
		info, err := os.Lstat(execution.controller.config.UpdateSocket)
		if err == nil && info.Mode()&os.ModeSocket != 0 {
			return nil
		}
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		if time.Now().After(deadline) {
			return errors.New("Panel update control socket did not become ready")
		}
		timer := time.NewTimer(time.Second)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
	}
}

func (controller *Controller) requireInstallLayout() error {
	serviceUser, err := user.Lookup(controller.config.ServiceUser)
	if err != nil {
		return fmt.Errorf("resolve Panel service user: %w", err)
	}
	serviceGroup, err := user.LookupGroup(controller.config.ServiceGroup)
	if err != nil {
		return fmt.Errorf("resolve Panel service group: %w", err)
	}
	uid, uidErr := strconv.Atoi(serviceUser.Uid)
	gid, gidErr := strconv.Atoi(serviceGroup.Gid)
	if uidErr != nil || gidErr != nil || uid < 0 || gid < 0 {
		return errors.New("Panel service identity is invalid")
	}
	for _, expected := range []struct {
		path string
		uid  uint32
		gid  uint32
		mode os.FileMode
	}{
		{controller.config.SubmissionRoot, uint32(uid), uint32(gid), 0o700},
		{controller.config.StateRoot, 0, uint32(gid), 0o750},
		{controller.config.StagingRoot, 0, uint32(gid), 0o750},
		{controller.config.SlotsRoot, 0, 0, 0o755},
		{controller.config.UpdaterRoot, 0, 0, 0o755},
	} {
		info, statErr := os.Lstat(expected.path)
		stat, ok := infoSysStat(info)
		if statErr != nil || !ok || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 ||
			info.Mode().Perm() != expected.mode || stat.Uid != expected.uid || stat.Gid != expected.gid {
			return fmt.Errorf("Panel update directory ownership is invalid: %s", expected.path)
		}
	}
	if err := safeUpdaterExecutable(filepath.Join(controller.config.UpdaterRoot, "current")); err != nil {
		return err
	}
	return nil
}

func infoSysStat(info os.FileInfo) (*syscall.Stat_t, bool) {
	if info == nil {
		return nil, false
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	return stat, ok
}

func (controller *Controller) makeBundleReadable(root string) error {
	group, err := user.LookupGroup(controller.config.ServiceGroup)
	if err != nil {
		return fmt.Errorf("resolve Panel service group: %w", err)
	}
	gid, err := strconv.Atoi(group.Gid)
	if err != nil || gid < 0 {
		return errors.New("Panel service group ID is invalid")
	}
	return filepath.WalkDir(root, func(path string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.Type()&os.ModeSymlink != 0 {
			return errors.New("candidate bundle contains a symbolic link")
		}
		mode := os.FileMode(0o640)
		if entry.IsDir() {
			mode = 0o750
		} else if !entry.Type().IsRegular() {
			return errors.New("candidate bundle contains an unsupported filesystem object")
		}
		if err := os.Chown(path, 0, gid); err != nil {
			return err
		}
		return os.Chmod(path, mode)
	})
}

func validRequest(request request) bool {
	return request.Format == requestFormat && request.ID != "" && request.RequestedAt.IsZero() == false &&
		(request.Action == requestUpdate || request.Action == requestRecovery) && validIdempotencyKey(request.IdempotencyKey) &&
		version.Validate(request.TargetVersion) == nil && version.Validate(request.ExpectedCurrentVersion) == nil &&
		validUpdateActor(request.Actor) && validUpdateActor(request.RequestedBy) &&
		channelAccepts(request.Channel, request.TargetVersion)
}
