// Package updatecontrol exposes the root-only handoff from the built-in updater
// to the running Panel before the service switch.
package updatecontrol

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/panel/config"
	"github.com/Ithildur/virtoka/internal/panel/store"
	"github.com/Ithildur/virtoka/internal/release"
	"golang.org/x/sys/unix"
)

const maximumRequest = 16 << 10

// Config fixes all local privileged paths; requests can only select children.
type Config struct {
	SocketPath      string
	StagingRoot     string
	PanelBinaryPath string
	Runtime         config.Config
}

// Server owns one root-only Unix socket and the durable update transition.
type Server struct {
	platform *store.Platform
	logger   *slog.Logger
	config   Config
	ready    chan struct{}
}

type request struct {
	Action     string              `json:"action"`
	BundleRoot string              `json:"bundle_root"`
	Actor      domain.PrincipalRef `json:"actor"`
}

type response struct {
	OK               bool    `json:"ok"`
	UpdateID         string  `json:"update_id,omitempty"`
	CandidateVersion string  `json:"candidate_version,omitempty"`
	CandidateDigest  string  `json:"candidate_digest,omitempty"`
	CandidateSchema  *uint64 `json:"candidate_schema,omitempty"`
	PreviousVersion  string  `json:"previous_version,omitempty"`
	PreviousSchema   *uint64 `json:"previous_schema,omitempty"`
	Phase            string  `json:"phase,omitempty"`
	Error            string  `json:"error,omitempty"`
}

// New validates the root/service ownership boundary.
func New(platform *store.Platform, logger *slog.Logger, cfg Config) (*Server, error) {
	if platform == nil || logger == nil || !cleanAbsolute(cfg.SocketPath) ||
		!cleanAbsolute(cfg.StagingRoot) ||
		!cleanAbsolute(cfg.PanelBinaryPath) ||
		filepath.Dir(cfg.SocketPath) != "/run/virtoka" {
		return nil, fmt.Errorf("update control configuration is invalid")
	}
	return &Server{platform: platform, logger: logger, config: cfg, ready: make(chan struct{})}, nil
}

// Ready closes after the socket has its required permissions.
func (server *Server) Ready() <-chan struct{} { return server.ready }

// Run serves bounded one-shot requests until the Panel context ends.
func (server *Server) Run(ctx context.Context) (returnErr error) {
	if err := os.MkdirAll(filepath.Dir(server.config.SocketPath), 0o750); err != nil {
		return err
	}
	if info, err := os.Lstat(server.config.SocketPath); err == nil {
		if info.Mode()&os.ModeSocket == 0 {
			return fmt.Errorf("update socket path is occupied by a non-socket")
		}
		if err := os.Remove(server.config.SocketPath); err != nil {
			return err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: server.config.SocketPath, Net: "unix"})
	if err != nil {
		return err
	}
	defer func() {
		returnErr = errors.Join(returnErr, listener.Close())
	}()
	if err := os.Chmod(server.config.SocketPath, 0o600); err != nil {
		return err
	}
	close(server.ready)
	stopCancellation := context.AfterFunc(ctx, func() {
		_ = listener.SetDeadline(time.Now())
	})
	defer stopCancellation()
	for {
		connection, err := listener.AcceptUnix()
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return err
		}
		server.handle(ctx, connection)
	}
}

func (server *Server) handle(parent context.Context, connection *net.UnixConn) {
	defer connection.Close()
	_ = connection.SetDeadline(time.Now().Add(45 * time.Minute))
	stopCancellation := interruptConnectionOnCancel(parent, connection)
	defer stopCancellation()
	if err := requireRootPeer(connection); err != nil {
		_ = json.NewEncoder(connection).Encode(response{Error: "root peer credentials are required"})
		return
	}
	decoder := json.NewDecoder(io.LimitReader(connection, maximumRequest+1))
	decoder.DisallowUnknownFields()
	var input request
	if err := decoder.Decode(&input); err != nil || decoder.Decode(&struct{}{}) != io.EOF {
		_ = json.NewEncoder(connection).Encode(response{Error: "invalid bounded update request"})
		return
	}
	ctx, cancel := context.WithTimeout(parent, 40*time.Minute)
	defer cancel()
	result, err := server.prepare(ctx, input)
	if err != nil {
		server.logger.Error("release update preparation failed", "error", err)
		result = response{Error: err.Error()}
	}
	_ = json.NewEncoder(connection).Encode(result)
}

func interruptConnectionOnCancel(parent context.Context, connection *net.UnixConn) func() bool {
	return context.AfterFunc(parent, func() {
		_ = connection.SetDeadline(time.Now())
	})
}

func (server *Server) prepare(ctx context.Context, input request) (response, error) {
	if input.Action != "prepare" || !pathWithin(input.BundleRoot, server.config.StagingRoot) ||
		(input.Actor.Kind != domain.PrincipalKindUser && input.Actor.Kind != domain.PrincipalKindAPIToken) ||
		input.Actor.ID == "" || input.Actor.Role != domain.RoleAdministrator {
		return response{}, fmt.Errorf("update request identity or staging path is invalid")
	}
	trust, err := server.platform.LatestReleaseTrust(ctx)
	if err != nil {
		return response{}, err
	}
	candidate, err := release.LoadBundle(input.BundleRoot, trust.PublicKey, trust.Sequence)
	if err != nil {
		return response{}, fmt.Errorf("verify candidate with installed trust: %w", err)
	}
	if resumed, found, err := server.resumePreparation(ctx, input, candidate); found || err != nil {
		return resumed, err
	}
	if err := server.preflightStorage(ctx, input, candidate.Manifest); err != nil {
		return response{}, err
	}
	var imported release.Imported
	err = server.platform.Write(ctx, func(tx *store.PlatformTx) error {
		var err error
		imported, err = tx.ImportRelease(ctx, candidate.Canonical, candidate.Signature, trust.Sequence)
		return err
	})
	if err != nil {
		return response{}, err
	}
	var update release.UpdateTransaction
	err = server.platform.Write(ctx, func(tx *store.PlatformTx) error {
		var err error
		update, err = tx.BeginReleaseUpdate(ctx, imported.Manifest.ProductVersion, input.Actor)
		if err != nil {
			return err
		}
		after, _ := json.Marshal(map[string]any{"version": imported.Manifest.ProductVersion, "digest": imported.Digest})
		_, err = tx.AppendAudit(ctx, store.AuditCreate{
			RequestID: "release-update:" + update.ID,
			Actor:     input.Actor,
			Action:    "release.update.started", Resource: domain.ResourceRef{Kind: domain.ResourceKindRelease, ID: imported.Manifest.ProductVersion},
			After: after, Result: domain.AuditSucceeded,
		})
		return err
	})
	if err != nil {
		return response{}, err
	}
	fail := func(cause error) (response, error) {
		cleanupContext, cancelCleanup := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Minute)
		defer cancelCleanup()
		abortErr := server.platform.Write(cleanupContext, func(tx *store.PlatformTx) error {
			_, err := tx.AbortReleaseUpdateBeforePanelSwitch(cleanupContext, update.ID,
				update.CandidateVersion, update.CandidateDigest)
			return err
		})
		if abortErr != nil {
			markErr := server.platform.Write(cleanupContext, func(tx *store.PlatformTx) error {
				_, err := tx.MarkReleaseUpdateIncomplete(cleanupContext, update.ID)
				return err
			})
			cause = errors.Join(cause, abortErr, markErr)
		}
		return response{}, cause
	}
	prepared, err := server.preparePanel(ctx, update)
	if err != nil {
		return fail(err)
	}
	if prepared.Phase != release.UpdatePanelStaging {
		return fail(fmt.Errorf("release update did not reach Panel staging"))
	}
	result, err := server.preparedResponse(ctx, prepared, imported)
	if err != nil {
		return fail(err)
	}
	return result, nil
}

func (server *Server) resumePreparation(ctx context.Context, input request,
	candidate release.SignedManifest) (response, bool, error) {
	update, err := server.platform.GetActiveReleaseUpdate(ctx)
	if errors.Is(err, store.ErrNotFound) {
		return response{}, false, nil
	}
	if err != nil {
		return response{}, true, err
	}
	if update.CandidateVersion != candidate.Manifest.ProductVersion || update.CandidateDigest != candidate.Digest ||
		update.Actor != input.Actor {
		return response{}, true, fmt.Errorf("another durable release update is already active")
	}
	if update.Phase == release.UpdateIncomplete {
		switch update.ResumePhase {
		case release.UpdatePreflight, release.UpdateDraining, release.UpdatePanelStaging:
			err = server.platform.Write(ctx, func(tx *store.PlatformTx) error {
				var resumeErr error
				update, resumeErr = tx.ResumeReleaseUpdate(ctx, update.ID)
				return resumeErr
			})
			if err != nil {
				return response{}, true, err
			}
		default:
			return response{}, true, fmt.Errorf("release update %s cannot resume Panel preparation from %s",
				update.ID, update.ResumePhase)
		}
	}
	prepared, err := server.preparePanel(ctx, update)
	if err != nil {
		return response{}, true, err
	}
	result, err := server.preparedResponse(ctx, prepared, release.Imported{SignedManifest: candidate})
	return result, true, err
}

func (server *Server) preparedResponse(ctx context.Context, update release.UpdateTransaction,
	candidate release.Imported) (response, error) {
	if update.Phase != release.UpdatePanelStaging || update.CandidateVersion != candidate.Manifest.ProductVersion ||
		update.CandidateDigest != candidate.Digest {
		return response{}, fmt.Errorf("release update did not reach Panel staging")
	}
	previous, err := server.platform.GetRelease(ctx, update.PreviousVersion)
	if err != nil {
		return response{}, err
	}
	return response{OK: true, UpdateID: update.ID, CandidateVersion: candidate.Manifest.ProductVersion,
		CandidateDigest: candidate.Digest, CandidateSchema: &candidate.Manifest.SchemaVersion,
		PreviousVersion: update.PreviousVersion, PreviousSchema: &previous.Manifest.SchemaVersion,
		Phase: string(update.Phase)}, nil
}

func (server *Server) preparePanel(ctx context.Context,
	update release.UpdateTransaction) (release.UpdateTransaction, error) {
	for {
		switch update.Phase {
		case release.UpdatePreflight:
			var advanced release.UpdateTransaction
			err := server.platform.Write(ctx, func(tx *store.PlatformTx) error {
				var err error
				advanced, err = tx.AdvanceReleaseUpdate(ctx, update.ID,
					release.UpdatePreflight, release.UpdateDraining)
				return err
			})
			if errors.Is(err, store.ErrConflict) {
				timer := time.NewTimer(time.Second)
				select {
				case <-ctx.Done():
					timer.Stop()
					return release.UpdateTransaction{}, ctx.Err()
				case <-timer.C:
					continue
				}
			}
			if err != nil {
				return release.UpdateTransaction{}, err
			}
			update = advanced
		case release.UpdateDraining:
			err := server.platform.Write(ctx, func(tx *store.PlatformTx) error {
				var err error
				update, err = tx.AdvanceReleaseUpdate(ctx, update.ID,
					release.UpdateDraining, release.UpdatePanelStaging)
				return err
			})
			if err != nil {
				return release.UpdateTransaction{}, err
			}
		case release.UpdatePanelStaging:
			return update, nil
		default:
			return release.UpdateTransaction{}, fmt.Errorf("release update cannot prepare Panel from %s", update.Phase)
		}
	}
}

const (
	updateMetadataAllowance uint64 = 1 << 20
	minimumUpdateReserve    uint64 = 128 << 20
)

type storageNeed struct {
	path  string
	bytes uint64
}

type filesystemSpace struct {
	device uint64
	free   uint64
}

func (server *Server) preflightStorage(ctx context.Context, input request, candidate release.Manifest) error {
	candidateBytes, err := releaseBytes(input.BundleRoot, candidate)
	if err != nil {
		return fmt.Errorf("measure candidate release: %w", err)
	}
	web, panel, err := panelArtifacts(candidate)
	if err != nil {
		return err
	}
	activationBytes, err := checkedAdd(candidateBytes, web.Size, panel.Size, updateMetadataAllowance)
	if err != nil {
		return err
	}
	return requireFreeStorage([]storageNeed{
		{path: filepath.Dir(server.config.Runtime.Release.BundleRoot), bytes: activationBytes - panel.Size},
		{path: filepath.Dir(server.config.PanelBinaryPath), bytes: panel.Size},
	}, probeFilesystem)
}

func releaseBytes(root string, manifest release.Manifest) (uint64, error) {
	var total uint64
	for _, name := range []string{"manifest.json", "manifest.sig", "release-trust.pem"} {
		size, err := regularSize(filepath.Join(root, name))
		if err != nil {
			return 0, err
		}
		total, err = checkedAdd(total, size)
		if err != nil {
			return 0, err
		}
	}
	for _, artifact := range manifest.Artifacts {
		var err error
		total, err = checkedAdd(total, artifact.Size)
		if err != nil {
			return 0, err
		}
	}
	return total, nil
}

func panelArtifacts(manifest release.Manifest) (release.Artifact, release.Artifact, error) {
	var web, panel release.Artifact
	for _, artifact := range manifest.Artifacts {
		switch artifact.Kind {
		case release.ArtifactWeb:
			web = artifact
		case release.ArtifactPanel:
			panel = artifact
		}
	}
	if web.ID == "" || panel.ID == "" {
		return release.Artifact{}, release.Artifact{}, fmt.Errorf("candidate lacks Panel or Web artifact")
	}
	return web, panel, nil
}

func regularSize(path string) (uint64, error) {
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() < 0 {
		return 0, fmt.Errorf("unsafe or unavailable regular file: %s", path)
	}
	return uint64(info.Size()), nil
}

func checkedAdd(values ...uint64) (uint64, error) {
	var total uint64
	for _, value := range values {
		if value > math.MaxUint64-total {
			return 0, fmt.Errorf("update storage size overflows")
		}
		total += value
	}
	return total, nil
}

func requireFreeStorage(needs []storageNeed, probe func(string) (filesystemSpace, error)) error {
	requiredByDevice := make(map[uint64]uint64)
	freeByDevice := make(map[uint64]uint64)
	for _, need := range needs {
		space, err := probe(need.path)
		if err != nil {
			return fmt.Errorf("inspect free storage for %s: %w", need.path, err)
		}
		required, err := checkedAdd(requiredByDevice[space.device], need.bytes)
		if err != nil {
			return err
		}
		requiredByDevice[space.device] = required
		if current, exists := freeByDevice[space.device]; !exists || space.free < current {
			freeByDevice[space.device] = space.free
		}
	}
	for device, required := range requiredByDevice {
		reserve := required / 10
		if reserve < minimumUpdateReserve {
			reserve = minimumUpdateReserve
		}
		total, err := checkedAdd(required, reserve)
		if err != nil || freeByDevice[device] < total {
			return fmt.Errorf("insufficient free storage for update: need %d bytes plus %d bytes reserve, have %d bytes",
				required, reserve, freeByDevice[device])
		}
	}
	return nil
}

func probeFilesystem(path string) (filesystemSpace, error) {
	var stat unix.Stat_t
	if err := unix.Stat(path, &stat); err != nil {
		return filesystemSpace{}, err
	}
	var filesystem unix.Statfs_t
	if err := unix.Statfs(path, &filesystem); err != nil || filesystem.Bsize <= 0 {
		return filesystemSpace{}, errors.Join(err, fmt.Errorf("invalid filesystem geometry"))
	}
	blockSize := uint64(filesystem.Bsize)
	available := uint64(filesystem.Bavail)
	if available > math.MaxUint64/blockSize {
		return filesystemSpace{}, fmt.Errorf("filesystem free-byte count overflows")
	}
	return filesystemSpace{device: uint64(stat.Dev), free: available * blockSize}, nil
}

func requireRootPeer(connection *net.UnixConn) error {
	raw, err := connection.SyscallConn()
	if err != nil {
		return err
	}
	var credential *unix.Ucred
	var controlErr error
	if err := raw.Control(func(fd uintptr) {
		credential, controlErr = unix.GetsockoptUcred(int(fd), unix.SOL_SOCKET, unix.SO_PEERCRED)
	}); err != nil {
		return err
	}
	if controlErr != nil || credential == nil || credential.Uid != 0 {
		return fmt.Errorf("update peer is not root")
	}
	return nil
}

func pathWithin(path, root string) bool {
	if !cleanAbsolute(path) || !cleanAbsolute(root) || path == root {
		return false
	}
	relative, err := filepath.Rel(root, path)
	return err == nil && filepath.IsLocal(relative) && relative != "."
}

func cleanAbsolute(path string) bool {
	return filepath.IsAbs(path) && filepath.Clean(path) == path && path != "/" && !strings.ContainsAny(path, "\x00\r\n")
}
