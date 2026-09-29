// Package update owns signed Node release slots and their local transition.
package update

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"hash"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/Ithildur/virtoka/internal/domain"
	nodestate "github.com/Ithildur/virtoka/internal/node/state"
	"github.com/Ithildur/virtoka/internal/nodeproto"
	releasepkg "github.com/Ithildur/virtoka/internal/release"
	"golang.org/x/sys/unix"
)

const (
	releaseDirectoryMode  os.FileMode = 0o755
	releaseExecutableMode os.FileMode = 0o755
	releaseMetadataMode   os.FileMode = 0o644
)

// Config fixes every release path and candidate probe argument.
type Config struct {
	Root             string
	TrustStatePath   string
	StatePath        string
	Profile          domain.NodeProfile
	ProviderNode     string
	CandidateTimeout time.Duration
}

// Manager controls exactly current, previous, and one active update transaction.
type Manager struct {
	config Config
	state  *nodestate.Store
}

// New validates fixed local roots without creating alternate paths.
func New(config Config, state *nodestate.Store) (*Manager, error) {
	if state == nil || !filepath.IsAbs(config.Root) || !filepath.IsAbs(config.TrustStatePath) ||
		!filepath.IsAbs(config.StatePath) ||
		config.Profile.ProviderKind() == "" || config.CandidateTimeout < 10*time.Second ||
		config.CandidateTimeout > 5*time.Minute || config.Profile == domain.NodeProfilePVE && config.ProviderNode == "" {
		return nil, fmt.Errorf("Node release configuration is invalid")
	}
	if state.Identity().Profile != config.Profile {
		return nil, fmt.Errorf("Node release profile differs from durable identity")
	}
	if err := secureDirectory(config.Root, releaseDirectoryMode); err != nil {
		return nil, err
	}
	if err := secureDirectory(filepath.Join(config.Root, "releases"), releaseDirectoryMode); err != nil {
		return nil, err
	}
	manager := &Manager{config: config, state: state}
	if err := manager.CheckCurrent(); err != nil {
		return nil, err
	}
	return manager, nil
}

// Stage receives one bounded Node artifact after its signed metadata is verified.
type Stage struct {
	manager  *Manager
	request  nodeproto.ReleaseStageRequest
	signed   releasepkg.SignedManifest
	artifact releasepkg.Artifact
	total    uint64
	written  uint64
	digest   hash.Hash
	file     *os.File
	tempPath string
	closed   bool
}

// StartStage records update intent before creating the candidate artifact file.
func (manager *Manager) StartStage(request nodeproto.ReleaseStageRequest, totalSize uint64) (*Stage, error) {
	if err := request.Validate(); err != nil {
		return nil, err
	}
	trust, err := manager.trust()
	if err != nil {
		return nil, err
	}
	advanced, err := advanceTrust(trust, request.TrustChain)
	if err != nil {
		return nil, err
	}
	trustKey, ok := advanced.key(request.SigningKeySequence)
	if !ok || request.SigningKeySequence != advanced.latest().Sequence {
		return nil, fmt.Errorf("release signing key is not current")
	}
	signed, err := releasepkg.VerifySigned(request.Manifest, request.Signature, trustKey, request.SigningKeySequence)
	if err != nil {
		return nil, err
	}
	identity := manager.state.Identity()
	artifact, err := signed.Manifest.ArtifactFor(runtime.GOOS, runtime.GOARCH, identity.Profile)
	if err != nil {
		return nil, err
	}
	if artifact.ID != request.ArtifactID || artifact.Size != totalSize {
		return nil, fmt.Errorf("release stream does not match its signed artifact")
	}
	update, _, err := manager.state.BeginReleaseUpdate(nodestate.ReleaseUpdate{
		ID:              request.UpdateID,
		CandidateDigest: signed.Digest, CandidateArtifactDigest: artifact.SHA256,
		CandidateVersion: signed.Manifest.NodeVersion,
	})
	if err != nil {
		return nil, err
	}
	if update.State != nodestate.ReleaseUpdateStaging && update.State != nodestate.ReleaseUpdateStaged {
		return nil, fmt.Errorf("release update has advanced beyond staging")
	}
	if len(advanced.Keys) != len(trust.Keys) {
		if err := manager.writeTrust(advanced); err != nil {
			return nil, err
		}
	}
	tempPath := filepath.Join(manager.config.Root, "releases", ".artifact-"+request.UpdateID)
	if err := removeStaleRegular(tempPath); err != nil {
		return nil, err
	}
	file, err := os.OpenFile(tempPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		return nil, fmt.Errorf("create candidate artifact: %w", err)
	}
	return &Stage{
		manager: manager, request: request, signed: signed, artifact: artifact,
		total: totalSize, digest: sha256.New(), file: file, tempPath: tempPath,
	}, nil
}

// Write accepts bytes in protocol order and never writes past the declared size.
func (stage *Stage) Write(raw []byte) (int, error) {
	if stage.closed || len(raw) == 0 || uint64(len(raw)) > stage.total-stage.written {
		return 0, fmt.Errorf("candidate artifact exceeds its declared stream")
	}
	written, err := stage.file.Write(raw)
	if written > 0 {
		_, _ = stage.digest.Write(raw[:written])
		stage.written += uint64(written)
	}
	if err != nil || written != len(raw) {
		return written, fmt.Errorf("write candidate artifact")
	}
	return written, nil
}

// Finish fsyncs and installs the exact immutable slot before marking it staged.
func (stage *Stage) Finish() (nodeproto.ReleaseStageResponse, error) {
	if stage.closed {
		return nodeproto.ReleaseStageResponse{}, fmt.Errorf("release stage is already closed")
	}
	stage.closed = true
	defer func() { _ = os.Remove(stage.tempPath) }()
	actualDigest := "sha256:" + hex.EncodeToString(stage.digest.Sum(nil))
	if stage.written != stage.total || actualDigest != stage.artifact.SHA256 {
		_ = stage.file.Close()
		return nodeproto.ReleaseStageResponse{}, fmt.Errorf("candidate artifact digest or size does not match")
	}
	if err := stage.file.Sync(); err != nil {
		_ = stage.file.Close()
		return nodeproto.ReleaseStageResponse{}, err
	}
	if err := stage.file.Chmod(releaseExecutableMode); err != nil {
		_ = stage.file.Close()
		return nodeproto.ReleaseStageResponse{}, err
	}
	if err := stage.file.Close(); err != nil {
		return nodeproto.ReleaseStageResponse{}, err
	}
	if err := stage.manager.installSlot(stage); err != nil {
		return nodeproto.ReleaseStageResponse{}, err
	}
	if _, err := stage.manager.state.MarkReleaseStaged(stage.request.UpdateID); err != nil {
		return nodeproto.ReleaseStageResponse{}, err
	}
	return nodeproto.ReleaseStageResponse{
		UpdateID:      stage.request.UpdateID,
		ReleaseDigest: stage.signed.Digest, ArtifactDigest: stage.artifact.SHA256, State: "staged",
	}, nil
}

// Abort removes only this transaction's incomplete regular artifact.
func (stage *Stage) Abort() {
	if stage.closed {
		return
	}
	stage.closed = true
	_ = stage.file.Close()
	_ = os.Remove(stage.tempPath)
}

// ProbeCandidate executes the signed candidate in read-only health mode.
func (manager *Manager) ProbeCandidate(ctx context.Context, request nodeproto.ReleaseActivateRequest) error {
	if err := request.Validate(); err != nil || request.Action != nodeproto.ReleaseActivateCandidate {
		return fmt.Errorf("candidate probe request is invalid")
	}
	update, exists := manager.state.ReleaseUpdate()
	if !exists || !matchesCandidate(update, request.UpdateID, request.ReleaseDigest) ||
		(update.State != nodestate.ReleaseUpdateStaged && update.State != nodestate.ReleaseUpdateCandidateHealthy &&
			update.State != nodestate.ReleaseUpdateActivationPending) {
		return fmt.Errorf("candidate is not staged by the active update")
	}
	if update.State == nodestate.ReleaseUpdateActivationPending {
		return nil
	}
	binary := manager.slotCLI(request.ReleaseDigest)
	probeState, err := manager.snapshotProbeState(request.UpdateID)
	if err != nil {
		return fmt.Errorf("snapshot candidate Node state: %w", err)
	}
	defer func() { _ = removeStaleDirectory(probeState) }()
	probeContext, cancel := context.WithTimeout(ctx, manager.config.CandidateTimeout)
	defer cancel()
	arguments := []string{
		"candidate", "--state", probeState, "--update-id", request.UpdateID,
		"--release-digest", request.ReleaseDigest,
	}
	if manager.config.Profile == domain.NodeProfilePVE {
		arguments = append(arguments, "--pve-node", manager.config.ProviderNode)
	}
	command := exec.CommandContext(probeContext, binary, arguments...)
	var output limitedBuffer
	output.maximum = 64 << 10
	command.Stdout = &output
	command.Stderr = io.Discard
	if err := command.Run(); err != nil || output.overflow {
		return fmt.Errorf("candidate Node health probe failed")
	}
	var health CandidateHealth
	decoder := json.NewDecoder(bytes.NewReader(output.raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&health); err != nil || decoder.Decode(&struct{}{}) != io.EOF ||
		health.UpdateID != request.UpdateID ||
		health.ReleaseDigest != request.ReleaseDigest || health.Profile != manager.config.Profile ||
		len(health.Capabilities) == 0 || health.Capabilities.Validate() != nil ||
		!health.DriverReady || !health.JournalReady {
		return fmt.Errorf("candidate Node health result is invalid")
	}
	_, err = manager.state.MarkReleaseCandidateHealthy(request.UpdateID, health.Capabilities)
	return err
}

// ActivateCandidate switches current only after the candidate probe is durable.
func (manager *Manager) ActivateCandidate(request nodeproto.ReleaseActivateRequest) (nodeproto.ReleaseActionResponse, error) {
	if err := request.Validate(); err != nil || request.Action != nodeproto.ReleaseActivateCandidate {
		return nodeproto.ReleaseActionResponse{}, fmt.Errorf("release candidate activation is invalid")
	}
	update, exists := manager.state.ReleaseUpdate()
	if !exists || !matchesCandidate(update, request.UpdateID, request.ReleaseDigest) {
		return nodeproto.ReleaseActionResponse{}, fmt.Errorf("release candidate does not match the active update")
	}
	if update.State == nodestate.ReleaseUpdateStaged {
		return nodeproto.ReleaseActionResponse{}, fmt.Errorf("release candidate health is not durable")
	}
	if update.State != nodestate.ReleaseUpdateCandidateHealthy && update.State != nodestate.ReleaseUpdateActivationPending {
		return nodeproto.ReleaseActionResponse{}, fmt.Errorf("release candidate cannot be activated from its current state")
	}
	if _, err := manager.state.BeginReleaseActivation(request.UpdateID); err != nil {
		return nodeproto.ReleaseActionResponse{}, err
	}
	if err := manager.writeHandoff(update); err != nil {
		return nodeproto.ReleaseActionResponse{}, fmt.Errorf("persist Node release handoff: %w", err)
	}
	if err := manager.switchToCandidate(update); err != nil {
		return nodeproto.ReleaseActionResponse{}, err
	}
	return nodeproto.ReleaseActionResponse{
		UpdateID:      request.UpdateID,
		ReleaseDigest: request.ReleaseDigest, State: "activation_pending", Restarting: true,
	}, nil
}

// Commit closes the rollback window after Manager verifies the restarted Node.
func (manager *Manager) Commit(request nodeproto.ReleaseActivateRequest) (nodeproto.ReleaseActionResponse, error) {
	if err := request.Validate(); err != nil || request.Action != nodeproto.ReleaseCommitCandidate {
		return nodeproto.ReleaseActionResponse{}, fmt.Errorf("release commit request is invalid")
	}
	update, exists := manager.state.ReleaseUpdate()
	if !exists || !matchesCandidate(update, request.UpdateID, request.ReleaseDigest) {
		return nodeproto.ReleaseActionResponse{}, fmt.Errorf("release commit does not match the active update")
	}
	if err := manager.installStableSupervisor(update); err != nil {
		return nodeproto.ReleaseActionResponse{}, fmt.Errorf("install stable Node supervisor: %w", err)
	}
	if _, err := manager.state.CommitReleaseUpdate(request.UpdateID); err != nil {
		return nodeproto.ReleaseActionResponse{}, err
	}
	if err := clearHandoff(manager.config.Root, request.UpdateID); err != nil {
		return nodeproto.ReleaseActionResponse{}, err
	}
	if err := manager.pruneReleaseSlots(); err != nil {
		return nodeproto.ReleaseActionResponse{}, err
	}
	return nodeproto.ReleaseActionResponse{
		UpdateID:      request.UpdateID,
		ReleaseDigest: request.ReleaseDigest, State: "committed",
	}, nil
}

func (manager *Manager) pruneReleaseSlots() error {
	current, err := readReleaseLink(manager.config.Root, "current")
	if err != nil {
		return err
	}
	previous, err := readReleaseLink(manager.config.Root, "previous")
	if err != nil {
		return err
	}
	keep := map[string]struct{}{
		filepath.Base(current):  {},
		filepath.Base(previous): {},
	}
	releases := filepath.Join(manager.config.Root, "releases")
	entries, err := os.ReadDir(releases)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if _, retained := keep[entry.Name()]; retained {
			continue
		}
		if !entry.IsDir() || len(entry.Name()) != sha256.Size*2 {
			if strings.HasPrefix(entry.Name(), ".") {
				continue
			}
			return fmt.Errorf("unexpected Node release slot entry")
		}
		if _, err := hex.DecodeString(entry.Name()); err != nil {
			return fmt.Errorf("unexpected Node release slot identity")
		}
		path := filepath.Join(releases, entry.Name())
		info, err := os.Lstat(path)
		if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("obsolete Node release slot is unsafe")
		}
		stat, ok := info.Sys().(*syscall.Stat_t)
		if !ok || stat.Uid != 0 {
			return fmt.Errorf("obsolete Node release slot ownership is unsafe")
		}
		if err := os.RemoveAll(path); err != nil {
			return err
		}
	}
	return syncDirectory(releases)
}

// Rollback switches only to the previous slot from the same active transaction.
func (manager *Manager) Rollback(request nodeproto.ReleaseRollbackRequest) (nodeproto.ReleaseActionResponse, error) {
	if err := request.Validate(); err != nil {
		return nodeproto.ReleaseActionResponse{}, err
	}
	update, exists := manager.state.ReleaseUpdate()
	if !exists || !matchesCandidate(update, request.UpdateID, request.ReleaseDigest) {
		return nodeproto.ReleaseActionResponse{}, fmt.Errorf("release rollback is not legal for the active transaction")
	}
	switch update.State {
	case nodestate.ReleaseUpdateStaging, nodestate.ReleaseUpdateStaged, nodestate.ReleaseUpdateCandidateHealthy:
		if err := manager.removeCandidate(update); err != nil {
			return nodeproto.ReleaseActionResponse{}, err
		}
		if _, err := manager.state.AbortReleaseUpdate(request.UpdateID); err != nil {
			return nodeproto.ReleaseActionResponse{}, err
		}
		return nodeproto.ReleaseActionResponse{
			UpdateID:      request.UpdateID,
			ReleaseDigest: request.ReleaseDigest, State: "aborted",
		}, nil
	case nodestate.ReleaseUpdateAborted:
		return nodeproto.ReleaseActionResponse{
			UpdateID:      request.UpdateID,
			ReleaseDigest: request.ReleaseDigest, State: "aborted",
		}, nil
	case nodestate.ReleaseUpdateRolledBack:
		return nodeproto.ReleaseActionResponse{
			UpdateID:      request.UpdateID,
			ReleaseDigest: request.ReleaseDigest, State: "rolled_back",
		}, nil
	case nodestate.ReleaseUpdateActivationPending, nodestate.ReleaseUpdateCandidateActive,
		nodestate.ReleaseUpdateRollbackPending:
	case nodestate.ReleaseUpdateCommitted:
		return nodeproto.ReleaseActionResponse{}, fmt.Errorf("committed release cannot be rolled back")
	default:
		return nodeproto.ReleaseActionResponse{}, fmt.Errorf("release rollback is not legal for the active transaction")
	}
	if _, err := manager.state.BeginReleaseRollback(request.UpdateID); err != nil {
		return nodeproto.ReleaseActionResponse{}, err
	}
	if err := manager.switchToPrevious(update); err != nil {
		return nodeproto.ReleaseActionResponse{}, err
	}
	return nodeproto.ReleaseActionResponse{
		UpdateID:      request.UpdateID,
		ReleaseDigest: request.ReleaseDigest, State: "rollback_pending", Restarting: true,
	}, nil
}

func (manager *Manager) removeCandidate(update nodestate.ReleaseUpdate) error {
	if err := removeStaleRegular(filepath.Join(manager.config.Root, "releases", ".artifact-"+update.ID)); err != nil {
		return err
	}
	for _, path := range []string{
		filepath.Join(manager.config.Root, "releases", ".slot-"+update.ID),
		filepath.Join(manager.config.Root, ".probe-"+update.ID),
	} {
		if err := removeStaleDirectory(path); err != nil {
			return err
		}
	}
	return manager.pruneReleaseSlots()
}

// CheckCurrent verifies the active symlink, signed manifest, and Node binary.
func (manager *Manager) CheckCurrent() error {
	identity := manager.state.Identity()
	target, err := readReleaseLink(manager.config.Root, "current")
	if err != nil || target != slotTarget(identity.ReleaseDigest) {
		return fmt.Errorf("current Node release link does not match durable identity")
	}
	trust, err := manager.trust()
	if err != nil {
		return err
	}
	slot := filepath.Join(manager.config.Root, target)
	raw, err := readRegular(filepath.Join(slot, "manifest.json"), 1<<20)
	if err != nil {
		return err
	}
	signature, err := readRegular(filepath.Join(slot, "manifest.sig"), ed25519.SignatureSize)
	if err != nil {
		return err
	}
	signingSequenceRaw, err := readRegular(filepath.Join(slot, "signing-key.sequence"), 32)
	if err != nil {
		return err
	}
	signingSequence, err := strconv.ParseUint(strings.TrimSpace(string(signingSequenceRaw)), 10, 64)
	trustKey, ok := trust.key(signingSequence)
	if err != nil || !ok {
		return fmt.Errorf("current Node release signing key is not trusted")
	}
	signed, err := releasepkg.VerifySigned(raw, signature, trustKey, signingSequence)
	if err != nil || signed.Digest != identity.ReleaseDigest ||
		signed.Manifest.NodeVersion != identity.Version {
		return fmt.Errorf("current Node release manifest does not match durable identity")
	}
	artifact, err := signed.Manifest.ArtifactFor(runtime.GOOS, runtime.GOARCH, identity.Profile)
	if err != nil {
		return err
	}
	return verifyNodeCommands(slot, artifact.Size, artifact.SHA256)
}

// FreeBytes reports space available on the filesystem that owns release slots.
func (manager *Manager) FreeBytes() (uint64, error) {
	var filesystem unix.Statfs_t
	if err := unix.Statfs(filepath.Join(manager.config.Root, "releases"), &filesystem); err != nil {
		return 0, err
	}
	return uint64(filesystem.Bavail) * uint64(filesystem.Bsize), nil
}

// CandidateHealth is the bounded output of the read-only candidate process.
type CandidateHealth struct {
	UpdateID      string               `json:"update_id"`
	ReleaseDigest string               `json:"release_digest"`
	Profile       domain.NodeProfile   `json:"profile"`
	Capabilities  domain.CapabilitySet `json:"capabilities"`
	DriverReady   bool                 `json:"driver_ready"`
	JournalReady  bool                 `json:"journal_ready"`
}

func (manager *Manager) installSlot(stage *Stage) error {
	releases := filepath.Join(manager.config.Root, "releases")
	final := filepath.Join(releases, strings.TrimPrefix(stage.signed.Digest, "sha256:"))
	if _, err := os.Lstat(final); err == nil {
		if err := manager.verifySlot(final, stage.signed, stage.artifact); err != nil {
			return fmt.Errorf("existing signed release slot conflicts: %w", err)
		}
		return nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	temporary := filepath.Join(releases, ".slot-"+stage.request.UpdateID)
	if err := removeStaleDirectory(temporary); err != nil {
		return err
	}
	if err := os.Mkdir(temporary, releaseDirectoryMode); err != nil {
		return err
	}
	committed := false
	defer func() {
		if !committed {
			_ = os.RemoveAll(temporary)
		}
	}()
	if err := os.Chmod(temporary, releaseDirectoryMode); err != nil {
		return err
	}
	if err := os.Rename(stage.tempPath, filepath.Join(temporary, "virtoka-node")); err != nil {
		return err
	}
	if err := os.Link(filepath.Join(temporary, "virtoka-node"), filepath.Join(temporary, "virtoka-node-cli")); err != nil {
		return err
	}
	if err := writeRegular(filepath.Join(temporary, "manifest.json"), stage.signed.Canonical, releaseMetadataMode); err != nil {
		return err
	}
	if err := writeRegular(filepath.Join(temporary, "manifest.sig"), stage.signed.Signature, releaseMetadataMode); err != nil {
		return err
	}
	if err := writeRegular(filepath.Join(temporary, "signing-key.sequence"),
		[]byte(strconv.FormatUint(stage.request.SigningKeySequence, 10)+"\n"), releaseMetadataMode); err != nil {
		return err
	}
	if err := syncDirectory(temporary); err != nil {
		return err
	}
	if err := os.Rename(temporary, final); err != nil {
		return err
	}
	if err := syncDirectory(releases); err != nil {
		return err
	}
	committed = true
	return nil
}

func (manager *Manager) verifySlot(path string, signed releasepkg.SignedManifest, artifact releasepkg.Artifact) error {
	raw, err := readRegular(filepath.Join(path, "manifest.json"), 1<<20)
	if err != nil || !bytes.Equal(raw, signed.Canonical) {
		return fmt.Errorf("slot manifest differs")
	}
	signature, err := readRegular(filepath.Join(path, "manifest.sig"), ed25519.SignatureSize)
	if err != nil || !bytes.Equal(signature, signed.Signature) {
		return fmt.Errorf("slot signature differs")
	}
	sequence, err := readRegular(filepath.Join(path, "signing-key.sequence"), 32)
	if err != nil || strings.TrimSpace(string(sequence)) != strconv.FormatUint(signed.SigningKeySequence, 10) {
		return fmt.Errorf("slot signing key sequence differs")
	}
	return verifyNodeCommands(path, artifact.Size, artifact.SHA256)
}

func (manager *Manager) switchToCandidate(update nodestate.ReleaseUpdate) error {
	current, err := readReleaseLink(manager.config.Root, "current")
	if err != nil {
		return err
	}
	previousTarget := slotTarget(update.PreviousDigest)
	candidateTarget := slotTarget(update.CandidateDigest)
	if current != previousTarget && current != candidateTarget {
		return fmt.Errorf("current release link is outside the active update")
	}
	if err := manager.setSlotLink("previous", previousTarget, update.ID); err != nil {
		return err
	}
	if err := manager.setSlotLink("current", candidateTarget, update.ID); err != nil {
		return err
	}
	return syncDirectory(manager.config.Root)
}

func (manager *Manager) snapshotProbeState(updateID string) (string, error) {
	target := filepath.Join(manager.config.Root, ".probe-"+updateID)
	if err := removeStaleDirectory(target); err != nil {
		return "", err
	}
	if err := os.Mkdir(target, 0o700); err != nil {
		return "", err
	}
	complete := false
	defer func() {
		if !complete {
			_ = removeStaleDirectory(target)
		}
	}()
	operations := filepath.Join(target, "operations")
	if err := os.Mkdir(operations, 0o700); err != nil {
		return "", err
	}
	for _, name := range []string{"identity.json", "release-update.json"} {
		if err := copyProbeFile(filepath.Join(manager.config.StatePath, name), filepath.Join(target, name)); err != nil {
			return "", err
		}
	}
	entries, err := os.ReadDir(filepath.Join(manager.config.StatePath, "operations"))
	if err != nil {
		return "", err
	}
	if len(entries) > 10_000 {
		return "", fmt.Errorf("Node operation journal exceeds the probe bound")
	}
	var journalBytes int64
	for _, entry := range entries {
		// Match Node startup: an envelope is committed only after rename.
		if !entry.IsDir() && strings.HasPrefix(entry.Name(), ".state-") {
			continue
		}
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") || filepath.Base(entry.Name()) != entry.Name() {
			return "", fmt.Errorf("Node operation journal contains an unsafe entry")
		}
		info, err := entry.Info()
		if err != nil || !info.Mode().IsRegular() || info.Size() < 1 || info.Size() > 4<<20 {
			return "", fmt.Errorf("Node operation journal contains an invalid entry")
		}
		journalBytes += info.Size()
		if journalBytes > 256<<20 {
			return "", fmt.Errorf("Node operation journal exceeds the probe size bound")
		}
		if err := copyProbeFile(filepath.Join(manager.config.StatePath, "operations", entry.Name()),
			filepath.Join(operations, entry.Name())); err != nil {
			return "", err
		}
	}
	if err := errors.Join(syncDirectory(operations), syncDirectory(target)); err != nil {
		return "", err
	}
	complete = true
	return target, nil
}

func copyProbeFile(source, target string) error {
	raw, err := readRegular(source, 4<<20)
	if err != nil {
		return err
	}
	return writeRegular(target, raw, 0o600)
}

func (manager *Manager) switchToPrevious(update nodestate.ReleaseUpdate) error {
	current, err := readReleaseLink(manager.config.Root, "current")
	if err != nil {
		return err
	}
	candidateTarget := slotTarget(update.CandidateDigest)
	previousTarget := slotTarget(update.PreviousDigest)
	if current != candidateTarget && current != previousTarget {
		return fmt.Errorf("current release link is outside the rollback transaction")
	}
	if err := manager.setSlotLink("current", previousTarget, update.ID); err != nil {
		return err
	}
	if err := manager.setSlotLink("previous", candidateTarget, update.ID); err != nil {
		return err
	}
	return syncDirectory(manager.config.Root)
}

func (manager *Manager) setSlotLink(name, target, updateID string) error {
	if name != "current" && name != "previous" {
		return fmt.Errorf("release link name is invalid")
	}
	if info, err := os.Lstat(filepath.Join(manager.config.Root, target)); err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("release slot target is invalid")
	}
	temporary := filepath.Join(manager.config.Root, "."+name+"-"+updateID)
	if err := removeStaleSymlink(temporary); err != nil {
		return err
	}
	if err := os.Symlink(target, temporary); err != nil {
		return err
	}
	return os.Rename(temporary, filepath.Join(manager.config.Root, name))
}

func (manager *Manager) slotCLI(digest string) string {
	return filepath.Join(manager.config.Root, slotTarget(digest), "virtoka-node-cli")
}

const trustStateFormat = "virtoka-node-release-trust-v1"

type trustKey struct {
	Sequence  uint64 `json:"sequence"`
	PublicKey []byte `json:"public_key"`
}

type trustState struct {
	Format string     `json:"format"`
	Keys   []trustKey `json:"keys"`
}

// InitializeTrust creates the sole atomic Node trust state from a key that was
// delivered inside an SSH-pinned, Panel-verified enrollment transaction.
func InitializeTrust(keyPath, statePath string, sequence uint64) error {
	if !filepath.IsAbs(keyPath) || !filepath.IsAbs(statePath) || sequence == 0 {
		return fmt.Errorf("Node release trust initialization is invalid")
	}
	raw, err := readRegular(keyPath, 16<<10)
	if err != nil {
		return err
	}
	block, trailing := pem.Decode(raw)
	if block == nil || block.Type != "PUBLIC KEY" || len(bytes.TrimSpace(trailing)) != 0 {
		return fmt.Errorf("Node release trust key is invalid")
	}
	parsed, err := x509.ParsePKIXPublicKey(block.Bytes)
	publicKey, ok := parsed.(ed25519.PublicKey)
	if err != nil || !ok || len(publicKey) != ed25519.PublicKeySize {
		return fmt.Errorf("Node release trust key is not Ed25519")
	}
	state := trustState{Format: trustStateFormat, Keys: []trustKey{{
		Sequence: sequence, PublicKey: bytes.Clone(publicKey),
	}}}
	if _, err := os.Lstat(statePath); err == nil {
		current, readErr := readTrust(statePath)
		if readErr != nil || current.latest().Sequence != sequence ||
			!bytes.Equal(current.latest().PublicKey, publicKey) {
			return fmt.Errorf("existing Node release trust state conflicts")
		}
		return nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return writeTrust(statePath, state)
}

func (manager *Manager) trust() (trustState, error) {
	return readTrust(manager.config.TrustStatePath)
}

func readTrust(path string) (trustState, error) {
	raw, err := readRegular(path, 64<<10)
	if err != nil {
		return trustState{}, err
	}
	var state trustState
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&state); err != nil || decoder.Decode(&struct{}{}) != io.EOF || !state.valid() {
		return trustState{}, fmt.Errorf("Node release trust state is invalid")
	}
	return state, nil
}

func (manager *Manager) writeTrust(state trustState) error {
	return writeTrust(manager.config.TrustStatePath, state)
}

func writeTrust(path string, state trustState) error {
	if !state.valid() {
		return fmt.Errorf("Node release trust state is invalid")
	}
	raw, err := json.Marshal(state)
	if err != nil {
		return err
	}
	temporary := path + ".new"
	if err := removeStaleRegular(temporary); err != nil {
		return err
	}
	if err := writeRegular(temporary, raw, 0o600); err != nil {
		return err
	}
	if err := os.Rename(temporary, path); err != nil {
		_ = os.Remove(temporary)
		return err
	}
	return syncDirectory(filepath.Dir(path))
}

func (state trustState) valid() bool {
	if state.Format != trustStateFormat || len(state.Keys) == 0 || len(state.Keys) > 64 {
		return false
	}
	for index, key := range state.Keys {
		if key.Sequence == 0 || len(key.PublicKey) != ed25519.PublicKeySize ||
			index > 0 && key.Sequence != state.Keys[index-1].Sequence+1 {
			return false
		}
	}
	return true
}

func (state trustState) latest() trustKey {
	return state.Keys[len(state.Keys)-1]
}

func (state trustState) key(sequence uint64) (ed25519.PublicKey, bool) {
	for _, key := range state.Keys {
		if key.Sequence == sequence {
			return bytes.Clone(key.PublicKey), true
		}
	}
	return nil, false
}

func advanceTrust(current trustState, chain []nodeproto.ReleaseTrustRecord) (trustState, error) {
	latest := current.latest()
	start := -1
	for index, record := range chain {
		if record.Sequence == latest.Sequence {
			if !bytes.Equal(record.PublicKey, latest.PublicKey) {
				return trustState{}, fmt.Errorf("release trust chain conflicts with the Node anchor")
			}
			start = index
			break
		}
	}
	if start < 0 {
		return trustState{}, fmt.Errorf("release trust chain omits the Node anchor")
	}
	advanced := trustState{Format: current.Format, Keys: append([]trustKey(nil), current.Keys...)}
	for _, record := range chain[start+1:] {
		if record.Validate() != nil || record.SignedBySequence != latest.Sequence {
			return trustState{}, fmt.Errorf("release trust chain is not contiguous")
		}
		message, err := releasepkg.RotationMessage(record.Sequence, record.SignedBySequence, record.PublicKey)
		if err != nil || !ed25519.Verify(latest.PublicKey, message, record.Signature) {
			return trustState{}, fmt.Errorf("release trust rotation signature is invalid")
		}
		latest = trustKey{Sequence: record.Sequence, PublicKey: bytes.Clone(record.PublicKey)}
		advanced.Keys = append(advanced.Keys, latest)
		if len(advanced.Keys) > 64 {
			return trustState{}, fmt.Errorf("release trust history exceeds the supported bound")
		}
	}
	return advanced, nil
}

func matchesCandidate(update nodestate.ReleaseUpdate, id, digest string) bool {
	return update.ID == id && update.CandidateDigest == digest
}

func slotTarget(digest string) string {
	return "releases/" + strings.TrimPrefix(digest, "sha256:")
}

func secureDirectory(path string, mode os.FileMode) error {
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 || stat.Uid != 0 || stat.Gid != 0 || info.Mode().Perm() != mode {
		return fmt.Errorf("Node release directory is unsafe")
	}
	return nil
}

func removeStaleRegular(path string) error {
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok || !info.Mode().IsRegular() || stat.Uid != 0 || stat.Gid != 0 {
		return fmt.Errorf("stale release artifact path is unsafe")
	}
	return os.Remove(path)
}

func removeStaleDirectory(path string) error {
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 || stat.Uid != 0 || stat.Gid != 0 {
		return fmt.Errorf("stale release slot path is unsafe")
	}
	return os.RemoveAll(path)
}

func removeStaleSymlink(path string) error {
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink == 0 {
		return fmt.Errorf("stale release link path is unsafe")
	}
	return os.Remove(path)
}

func verifyRegular(path string, size uint64, digest string) error {
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || uint64(info.Size()) != size {
		return fmt.Errorf("release artifact type or size is invalid")
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok || stat.Uid != 0 || stat.Gid != 0 || info.Mode().Perm() != releaseExecutableMode {
		return fmt.Errorf("release artifact ownership or mode is invalid")
	}
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	hash := sha256.New()
	written, copyErr := io.Copy(hash, io.LimitReader(file, int64(size)+1))
	closeErr := file.Close()
	if copyErr != nil || closeErr != nil || written != int64(size) ||
		"sha256:"+hex.EncodeToString(hash.Sum(nil)) != digest {
		return fmt.Errorf("release artifact digest is invalid")
	}
	return nil
}

func verifyNodeCommands(slot string, size uint64, digest string) error {
	daemonPath := filepath.Join(slot, "virtoka-node")
	if err := verifyRegular(daemonPath, size, digest); err != nil {
		return err
	}
	daemon, err := os.Lstat(daemonPath)
	if err != nil {
		return err
	}
	cli, err := os.Lstat(filepath.Join(slot, "virtoka-node-cli"))
	if err != nil || !cli.Mode().IsRegular() || cli.Mode().Perm() != releaseExecutableMode || !os.SameFile(daemon, cli) {
		return fmt.Errorf("Node command entry points do not share the signed artifact")
	}
	return nil
}

func readRegular(path string, maximum int64) ([]byte, error) {
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() < 1 || info.Size() > maximum {
		return nil, fmt.Errorf("release metadata file is invalid")
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok || stat.Uid != 0 || stat.Gid != 0 || info.Mode().Perm()&0o022 != 0 {
		return nil, fmt.Errorf("release metadata ownership or mode is invalid")
	}
	return os.ReadFile(path)
}

func writeRegular(path string, raw []byte, mode os.FileMode) error {
	file, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY|syscall.O_NOFOLLOW, mode)
	if err != nil {
		return err
	}
	written, writeErr := file.Write(raw)
	modeErr := file.Chmod(mode)
	syncErr := file.Sync()
	closeErr := file.Close()
	var lengthErr error
	if written != len(raw) {
		lengthErr = io.ErrShortWrite
	}
	if err := errors.Join(writeErr, lengthErr, modeErr, syncErr, closeErr); err != nil {
		return fmt.Errorf("write release metadata: %w", err)
	}
	return nil
}

func syncDirectory(path string) error {
	directory, err := os.Open(path)
	if err != nil {
		return err
	}
	err = directory.Sync()
	return errors.Join(err, directory.Close())
}

type limitedBuffer struct {
	raw      []byte
	maximum  int
	overflow bool
}

func (buffer *limitedBuffer) Write(raw []byte) (int, error) {
	remaining := buffer.maximum - len(buffer.raw)
	if remaining > 0 {
		buffer.raw = append(buffer.raw, raw[:min(remaining, len(raw))]...)
	}
	if len(raw) > remaining {
		buffer.overflow = true
	}
	return len(raw), nil
}
