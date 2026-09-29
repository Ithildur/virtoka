package update

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/panel/releasefeed"
	"github.com/Ithildur/virtoka/internal/version"
	"golang.org/x/sys/unix"
)

const (
	requestFormat     = "virtoka-panel-update-request-v3"
	transactionFormat = "virtoka-panel-update-transaction-v3"
	requestUpdate     = "update"
	requestRecovery   = "recovery"
	maximumStateBytes = 1 << 20
)

// Config contains the fixed privileged installation and state paths. Browser
// requests never select any of these paths.
type Config struct {
	SubmissionRoot        string
	StateRoot             string
	StagingRoot           string
	SlotsRoot             string
	UpdaterRoot           string
	CurrentLink           string
	PreviousLink          string
	ConfigPath            string
	Service               string
	UpdateSocket          string
	DatabaseAdminUser     string
	DatabaseAdminPassword string
	ServiceUser           string
	ServiceGroup          string
}

// ProductionConfig returns the installed layout shared with the initial installer.
func ProductionConfig(configPath string) Config {
	return Config{
		SubmissionRoot: "/var/lib/virtoka", StateRoot: "/var/lib/virtoka-update/state",
		StagingRoot: "/var/lib/virtoka-update/staging",
		SlotsRoot:   "/opt/virtoka/releases",
		UpdaterRoot: "/opt/virtoka/updater",
		CurrentLink: "/opt/virtoka/current", PreviousLink: "/opt/virtoka/previous",
		ConfigPath: configPath, Service: "virtoka.service", UpdateSocket: "/run/virtoka/update.sock",
		DatabaseAdminUser: "virtoka_admin", DatabaseAdminPassword: "/etc/virtoka/database-admin.password",
		ServiceUser: "virtoka", ServiceGroup: "virtoka",
	}
}

// Controller owns release discovery and the single unprivileged submission slot.
type Controller struct {
	config Config
	source releasefeed.Source
	cache  struct {
		sync.Mutex
		entries map[version.Channel]releaseCache
	}
}

type releaseCache struct {
	asset     releasefeed.Asset
	err       error
	expiresAt time.Time
}

// New validates the immutable privilege boundary.
func New(config Config) (*Controller, error) {
	for _, path := range []string{config.SubmissionRoot, config.StateRoot, config.StagingRoot, config.SlotsRoot, config.UpdaterRoot,
		config.CurrentLink, config.PreviousLink, config.ConfigPath, config.UpdateSocket, config.DatabaseAdminPassword} {
		if !cleanAbsolute(path) {
			return nil, errors.New("Panel update path configuration is invalid")
		}
	}
	if config.SubmissionRoot == config.StateRoot || config.UpdaterRoot == config.SlotsRoot ||
		config.UpdaterRoot == filepath.Dir(config.CurrentLink) || strings.TrimSpace(config.Service) == "" || strings.TrimSpace(config.DatabaseAdminUser) == "" ||
		strings.TrimSpace(config.ServiceUser) == "" || strings.TrimSpace(config.ServiceGroup) == "" {
		return nil, errors.New("Panel update service configuration is invalid")
	}
	controller := &Controller{config: config, source: releasefeed.New()}
	controller.cache.entries = make(map[version.Channel]releaseCache)
	return controller, nil
}

// Check discovers the latest release for the selected channel.
func (controller *Controller) Check(ctx context.Context, channel version.Channel, currentVersion,
	bundledNodeVersion string) (Check, error) {
	if _, err := version.ParseChannel(string(channel)); err != nil || version.Validate(currentVersion) != nil ||
		version.Validate(bundledNodeVersion) != nil {
		return Check{}, errors.New("installed release identity is invalid")
	}
	asset, err := controller.latest(ctx, channel)
	if err != nil {
		return Check{}, err
	}
	comparison, err := version.Compare(asset.Version, currentVersion)
	if err != nil {
		return Check{}, err
	}
	currentChannel, err := version.ChannelFor(currentVersion)
	if err != nil {
		return Check{}, err
	}
	return Check{CurrentVersion: currentVersion, CurrentChannel: currentChannel, LatestVersion: asset.Version,
		TargetChannel: channel, BundledNodeVersion: bundledNodeVersion,
		UpdateAvailable: comparison > 0}, nil
}

func (controller *Controller) latest(ctx context.Context, channel version.Channel) (releasefeed.Asset, error) {
	now := time.Now()
	controller.cache.Lock()
	cached, found := controller.cache.entries[channel]
	controller.cache.Unlock()
	if found && now.Before(cached.expiresAt) {
		return cached.asset, cached.err
	}
	asset, err := controller.source.Latest(ctx, channel)
	if err != nil && ctx.Err() != nil {
		return asset, err
	}
	ttl := 5 * time.Minute
	if err != nil {
		ttl = 30 * time.Second
	}
	controller.cache.Lock()
	controller.cache.entries[channel] = releaseCache{asset: asset, err: err, expiresAt: now.Add(ttl)}
	controller.cache.Unlock()
	return asset, err
}

// Status reads the last trustworthy job state without replacing it during refresh.
func (controller *Controller) Status() (Status, error) {
	path := controller.statusPath()
	raw, err := readRegular(path, maximumStateBytes)
	if errors.Is(err, os.ErrNotExist) {
		return Status{State: StateIdle}, nil
	}
	if err != nil {
		return Status{}, err
	}
	var status Status
	if err := decodeExact(raw, &status); err != nil || !validStatus(status) {
		return Status{}, errors.New("Panel update status is invalid")
	}
	return status, nil
}

// Queue persists one exact checked target. A systemd path unit starts the root
// executor after request.json becomes visible.
func (controller *Controller) Queue(input QueueInput) (Status, error) {
	channel, err := version.ParseChannel(string(input.Channel))
	if err != nil || version.Validate(input.TargetVersion) != nil ||
		version.Validate(input.ExpectedCurrentVersion) != nil ||
		!validUpdateActor(input.Actor) || !validIdempotencyKey(input.IdempotencyKey) {
		return Status{}, errors.New("Panel update request is invalid")
	}
	if !channelAccepts(channel, input.TargetVersion) {
		return Status{}, errors.New("Panel update target does not belong to the selected channel")
	}
	if !version.Newer(input.TargetVersion, input.ExpectedCurrentVersion) {
		return Status{}, ErrAlreadyCurrent
	}
	if err := os.MkdirAll(controller.config.SubmissionRoot, 0o700); err != nil {
		return Status{}, fmt.Errorf("%w: %v", ErrUnavailable, err)
	}
	lock, err := acquireLock(filepath.Join(controller.config.SubmissionRoot, "panel-update-submit.lock"), uint32(os.Geteuid()))
	if err != nil {
		return Status{}, err
	}
	defer lock.Close()
	if _, err := os.Lstat(controller.requestPath()); err == nil {
		existing, status, readErr := controller.activeRequest()
		if readErr != nil {
			return Status{}, readErr
		}
		if existing.IdempotencyKey != input.IdempotencyKey {
			return Status{}, ErrRunning
		}
		if existing.Action != requestUpdate || existing.Channel != channel ||
			existing.TargetVersion != input.TargetVersion ||
			existing.ExpectedCurrentVersion != input.ExpectedCurrentVersion ||
			existing.Actor != input.Actor || existing.RequestedBy != input.Actor {
			return Status{}, ErrIdempotencyConflict
		}
		return status, nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return Status{}, err
	}
	if _, err := os.Lstat(controller.transactionPath()); err == nil {
		return Status{}, errors.New("an unfinished Panel update requires recovery")
	} else if !errors.Is(err, os.ErrNotExist) {
		return Status{}, err
	}
	current, err := controller.Status()
	if err != nil {
		return Status{}, err
	}
	now := time.Now().UTC()
	id, err := newJobID(now)
	if err != nil {
		return Status{}, err
	}
	request := request{Format: requestFormat, ID: id, Action: requestUpdate, IdempotencyKey: input.IdempotencyKey,
		Channel: channel, TargetVersion: input.TargetVersion,
		ExpectedCurrentVersion: input.ExpectedCurrentVersion,
		Actor:                  input.Actor, RequestedBy: input.Actor, RequestedAt: now}
	status := Status{ID: id, State: StateQueued, Phase: PhaseQueued, Channel: channel,
		TargetVersion: input.TargetVersion, ExpectedCurrentVersion: input.ExpectedCurrentVersion,
		StartedAt: now}
	if err := writeJSONAtomic(controller.statusPath(), status, 0o600); err != nil {
		return Status{}, err
	}
	published, err := writeJSONNew(controller.requestPath(), request, 0o600)
	if err != nil {
		// Once the watched path is visible, the root executor owns the request.
		// Reverting the matching status here would create a split-brain update.
		if published {
			return status, nil
		}
		if restoreErr := writeJSONAtomic(controller.statusPath(), current, 0o600); restoreErr != nil {
			return Status{}, errors.Join(err, fmt.Errorf("restore Panel update status: %w", restoreErr))
		}
		return Status{}, err
	}
	return status, nil
}

// Recover requeues only the exact durable transaction selected by the last
// failed executor. Browser input cannot replace its release identity or paths.
func (controller *Controller) Recover(idempotencyKey string, actor domain.PrincipalRef) (Status, error) {
	if !validIdempotencyKey(idempotencyKey) || !validUpdateActor(actor) {
		return Status{}, errors.New("Panel update recovery request is invalid")
	}
	if err := os.MkdirAll(controller.config.SubmissionRoot, 0o700); err != nil {
		return Status{}, fmt.Errorf("%w: %v", ErrUnavailable, err)
	}
	lock, err := acquireLock(filepath.Join(controller.config.SubmissionRoot, "panel-update-submit.lock"), uint32(os.Geteuid()))
	if err != nil {
		return Status{}, err
	}
	defer lock.Close()
	if _, err := os.Lstat(controller.requestPath()); err == nil {
		existing, status, readErr := controller.activeRequest()
		if readErr != nil {
			return Status{}, readErr
		}
		if existing.IdempotencyKey != idempotencyKey {
			return Status{}, ErrRunning
		}
		if existing.Action != requestRecovery || existing.RequestedBy != actor {
			return Status{}, ErrIdempotencyConflict
		}
		return status, nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return Status{}, err
	}
	status, err := controller.Status()
	if err != nil {
		return Status{}, err
	}
	if status.State != StateIncomplete || status.ID == "" ||
		version.Validate(status.TargetVersion) != nil || version.Validate(status.ExpectedCurrentVersion) != nil ||
		!channelAccepts(status.Channel, status.TargetVersion) {
		return Status{}, errors.New("Panel update has no recoverable transaction")
	}
	info, err := os.Lstat(controller.transactionPath())
	if err != nil || !info.Mode().IsRegular() {
		return Status{}, errors.New("Panel update recovery transaction is unavailable")
	}
	raw, err := readRegular(controller.transactionPath(), maximumStateBytes)
	if err != nil {
		return Status{}, err
	}
	var transaction transaction
	if err := decodeExact(raw, &transaction); err != nil || transaction.Format != transactionFormat ||
		transaction.JobID != status.ID || !validUpdateActor(transaction.Actor) {
		return Status{}, errors.New("Panel update recovery transaction is invalid")
	}
	now := time.Now().UTC()
	queued := status
	queued.State = StateQueued
	queued.Error = ""
	queued.LogTail = ""
	queued.FinishedAt = time.Time{}
	request := request{Format: requestFormat, ID: status.ID, Action: requestRecovery, IdempotencyKey: idempotencyKey,
		Channel:       status.Channel,
		TargetVersion: status.TargetVersion, ExpectedCurrentVersion: status.ExpectedCurrentVersion,
		Actor: transaction.Actor, RequestedBy: actor, RequestedAt: now}
	if err := writeJSONAtomic(controller.statusPath(), queued, 0o600); err != nil {
		return Status{}, err
	}
	published, err := writeJSONNew(controller.requestPath(), request, 0o600)
	if err != nil {
		// The recovery request has crossed the same ownership boundary as a new
		// update. Keep its queued status aligned with the visible request.
		if published {
			return queued, nil
		}
		if restoreErr := writeJSONAtomic(controller.statusPath(), status, 0o600); restoreErr != nil {
			return Status{}, errors.Join(err, fmt.Errorf("restore Panel update recovery status: %w", restoreErr))
		}
		return Status{}, err
	}
	return queued, nil
}

func (controller *Controller) activeRequest() (request, Status, error) {
	raw, err := readRegular(controller.requestPath(), maximumStateBytes)
	if err != nil {
		return request{}, Status{}, err
	}
	var active request
	if err := decodeExact(raw, &active); err != nil || !validRequest(active) {
		return request{}, Status{}, errors.New("Panel update request is invalid")
	}
	status, err := controller.Status()
	if err != nil {
		return request{}, Status{}, err
	}
	if status.ID != active.ID || status.Channel != active.Channel ||
		status.TargetVersion != active.TargetVersion ||
		status.ExpectedCurrentVersion != active.ExpectedCurrentVersion {
		return request{}, Status{}, errors.New("Panel update request and status differ")
	}
	return active, status, nil
}

func (controller *Controller) requestPath() string {
	return filepath.Join(controller.config.SubmissionRoot, "panel-update-request.json")
}
func (controller *Controller) statusPath() string {
	return filepath.Join(controller.config.SubmissionRoot, "panel-update-status.json")
}
func (controller *Controller) transactionPath() string {
	return filepath.Join(controller.config.StateRoot, "transaction.json")
}
func (controller *Controller) logPath() string {
	return filepath.Join(controller.config.StateRoot, "update.log")
}

func newJobID(now time.Time) (string, error) {
	var random [8]byte
	if _, err := rand.Read(random[:]); err != nil {
		return "", err
	}
	return now.Format("20060102T150405Z") + "-" + hex.EncodeToString(random[:]), nil
}

func validIdempotencyKey(value string) bool {
	return value != "" && len(value) <= 256 && value == strings.TrimSpace(value)
}

func acquireLock(path string, owner uint32) (*os.File, error) {
	fd, err := unix.Open(path, unix.O_RDWR|unix.O_CREAT|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0o600)
	if err != nil {
		return nil, err
	}
	file := os.NewFile(uintptr(fd), path)
	closeError := func(cause error) (*os.File, error) {
		_ = file.Close()
		return nil, cause
	}
	var stat unix.Stat_t
	if err := unix.Fstat(fd, &stat); err != nil || stat.Mode&unix.S_IFMT != unix.S_IFREG || stat.Uid != owner || stat.Mode&0o077 != 0 {
		return closeError(errors.New("Panel update lock ownership is invalid"))
	}
	if err := unix.Flock(fd, unix.LOCK_EX|unix.LOCK_NB); err != nil {
		if errors.Is(err, unix.EWOULDBLOCK) {
			return closeError(ErrRunning)
		}
		return closeError(err)
	}
	return file, nil
}

func readRegular(path string, maximum int64) (_ []byte, returnErr error) {
	fd, err := unix.Open(path, unix.O_RDONLY|unix.O_CLOEXEC|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	file := os.NewFile(uintptr(fd), path)
	defer func() { returnErr = errors.Join(returnErr, file.Close()) }()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() < 0 || info.Size() > maximum {
		return nil, errors.New("Panel update state file is unsafe")
	}
	raw, err := io.ReadAll(io.LimitReader(file, maximum+1))
	if err != nil || int64(len(raw)) != info.Size() {
		return nil, errors.New("read Panel update state")
	}
	return raw, nil
}

func decodeExact(raw []byte, target any) error {
	decoder := json.NewDecoder(strings.NewReader(string(raw)))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		return err
	}
	if err := decoder.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return errors.New("JSON contains trailing data")
	}
	return nil
}

func writeJSONNew(path string, value any, mode os.FileMode) (bool, error) {
	raw, err := json.Marshal(value)
	if err != nil || len(raw) > maximumStateBytes {
		return false, errors.New("encode Panel update state")
	}
	directory := filepath.Dir(path)
	file, err := os.CreateTemp(directory, ".panel-update-request-")
	if err != nil {
		return false, err
	}
	temporary := file.Name()
	defer os.Remove(temporary)
	if err := file.Chmod(mode); err != nil {
		_ = file.Close()
		return false, err
	}
	if _, err := file.Write(raw); err != nil {
		_ = file.Close()
		return false, err
	}
	if err := file.Sync(); err != nil {
		_ = file.Close()
		return false, err
	}
	if err := file.Close(); err != nil {
		return false, err
	}
	// The watched request path becomes visible only after the complete file is
	// durable. A hard link also preserves O_EXCL semantics without exposing a
	// partially written request to the systemd path unit.
	if err := os.Link(temporary, path); err != nil {
		return false, err
	}
	if err := os.Remove(temporary); err != nil {
		return true, err
	}
	return true, syncDirectory(directory)
}

func writeJSONAtomic(path string, value any, mode os.FileMode) error {
	raw, err := json.Marshal(value)
	if err != nil || len(raw) > maximumStateBytes {
		return errors.New("encode Panel update state")
	}
	temporary, err := os.CreateTemp(filepath.Dir(path), ".panel-update-")
	if err != nil {
		return err
	}
	name := temporary.Name()
	committed := false
	defer func() {
		if !committed {
			_ = temporary.Close()
			_ = os.Remove(name)
		}
	}()
	if err := temporary.Chmod(mode); err != nil {
		return err
	}
	info, statErr := os.Lstat(path)
	if statErr == nil {
		if !info.Mode().IsRegular() {
			return errors.New("Panel update state target is unsafe")
		}
	} else if errors.Is(statErr, os.ErrNotExist) {
		// New state inherits its owning directory: root owns the transaction,
		// while the service owns its submission and status files.
		info, statErr = os.Stat(filepath.Dir(path))
	}
	if statErr != nil {
		return statErr
	}
	if stat, ok := info.Sys().(*syscall.Stat_t); ok {
		if err := temporary.Chown(int(stat.Uid), int(stat.Gid)); err != nil {
			return err
		}
	}
	if _, err := temporary.Write(raw); err != nil {
		return err
	}
	if err := temporary.Sync(); err != nil {
		return err
	}
	if err := temporary.Close(); err != nil {
		return err
	}
	if err := os.Rename(name, path); err != nil {
		return err
	}
	committed = true
	return syncDirectory(filepath.Dir(path))
}

func validStatus(status Status) bool {
	if status.State == StateIdle {
		return status.ID == ""
	}
	return status.ID != "" && status.StartedAt.IsZero() == false &&
		(status.State == StateQueued || status.State == StateRunning || status.State == StateCompleted ||
			status.State == StateFailed || status.State == StateIncomplete)
}

func cleanAbsolute(path string) bool {
	return filepath.IsAbs(path) && filepath.Clean(path) == path && path != string(filepath.Separator) &&
		!strings.ContainsAny(path, "\x00\r\n")
}

func channelAccepts(channel version.Channel, target string) bool {
	targetChannel, err := version.ChannelFor(target)
	if err != nil {
		return false
	}
	return targetChannel == channel || channel == version.ChannelPrerelease && targetChannel == version.ChannelRelease
}

func syncDirectory(path string) error {
	directory, err := os.Open(path)
	if err != nil {
		return err
	}
	return errors.Join(directory.Sync(), directory.Close())
}
