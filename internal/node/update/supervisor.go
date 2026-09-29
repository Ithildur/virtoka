package update

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/Ithildur/virtoka/internal/node/state"
	"github.com/Ithildur/virtoka/internal/systemdnotify"
)

const (
	handoffFormat = "virtoka-node-release-handoff-v1"
	handoffName   = "release-handoff.json"
)

type handoff struct {
	Format          string    `json:"format"`
	UpdateID        string    `json:"update_id"`
	CandidateDigest string    `json:"candidate_digest"`
	PreviousDigest  string    `json:"previous_digest"`
	CreatedAt       time.Time `json:"created_at"`
}

// SupervisorConfig fixes the stable launcher boundary. DaemonArguments contain
// only installation arguments; the signed release identity is read from current.
type SupervisorConfig struct {
	Root             string
	StatePath        string
	CandidateTimeout time.Duration
	StopTimeout      time.Duration
	DaemonArguments  []string
}

// Supervise owns the Daemon process while the systemd unit keeps this stable
// binary mapped. A failed uncommitted candidate is restored locally.
func Supervise(ctx context.Context, config SupervisorConfig) error {
	if ctx == nil || !filepath.IsAbs(config.Root) || !filepath.IsAbs(config.StatePath) ||
		config.CandidateTimeout < 10*time.Second || config.CandidateTimeout > 10*time.Minute ||
		config.StopTimeout < time.Second || config.StopTimeout > 2*time.Minute ||
		len(config.DaemonArguments) == 0 || hasReleaseArguments(config.DaemonArguments) {
		return fmt.Errorf("Node supervisor configuration is invalid")
	}
	for {
		plan, planned, err := readHandoff(config.Root)
		if err != nil {
			return err
		}
		current, err := readReleaseLink(config.Root, "current")
		if err != nil {
			return err
		}
		if planned {
			committed, err := handoffCommitted(config.StatePath, plan)
			if err != nil {
				return err
			}
			if committed {
				if current != slotTarget(plan.CandidateDigest) {
					return fmt.Errorf("committed Node release is not current")
				}
				if err := clearHandoff(config.Root, plan.UpdateID); err != nil {
					return err
				}
				planned = false
			}
		}
		if planned && current == slotTarget(plan.PreviousDigest) {
			if err := recoverHandoff(config, plan); err != nil {
				return err
			}
			continue
		}
		candidate := planned && current == slotTarget(plan.CandidateDigest)
		if planned && !candidate {
			return fmt.Errorf("Node release handoff link is outside its transaction")
		}
		outcome, err := runSupervisedDaemon(ctx, config, current, candidate)
		if outcome == daemonStopped {
			return nil
		}
		if !candidate {
			return err
		}
		latest, exists, readErr := readHandoff(config.Root)
		if readErr != nil {
			return errors.Join(err, readErr)
		}
		if !exists {
			return err
		}
		if latest.UpdateID != plan.UpdateID || latest.CandidateDigest != plan.CandidateDigest ||
			latest.PreviousDigest != plan.PreviousDigest {
			return errors.Join(err, fmt.Errorf("Node release handoff changed while candidate was running"))
		}
		if recoverErr := recoverHandoff(config, latest); recoverErr != nil {
			return errors.Join(err, recoverErr)
		}
	}
}

type daemonOutcome uint8

const (
	daemonFailed daemonOutcome = iota
	daemonStopped
)

func runSupervisedDaemon(ctx context.Context, config SupervisorConfig, target string,
	requireControl bool) (daemonOutcome, error) {
	digest := "sha256:" + strings.TrimPrefix(target, "releases/")
	binary := filepath.Join(config.Root, target, "virtoka-node")
	if err := safeSupervisorExecutable(binary); err != nil {
		return daemonFailed, err
	}
	reader, writer, err := os.Pipe()
	if err != nil {
		return daemonFailed, err
	}
	arguments := append([]string(nil), config.DaemonArguments...)
	arguments = append(arguments, "--release-digest", digest)
	command := exec.Command(binary, arguments...)
	command.Stdin = nil
	command.Stdout = os.Stdout
	command.Stderr = os.Stderr
	command.ExtraFiles = []*os.File{writer}
	command.Env = append(supervisorEnvironment(os.Environ()), "VIRTOKA_NODE_SUPERVISOR_READY_FD=3")
	if err := command.Start(); err != nil {
		_ = reader.Close()
		_ = writer.Close()
		return daemonFailed, err
	}
	_ = writer.Close()
	markerStream := make(chan string, 3)
	go readReadyMarkers(reader, markerStream)
	markers := (<-chan string)(markerStream)
	done := make(chan error, 1)
	go func() { done <- command.Wait() }()
	timer := time.NewTimer(config.CandidateTimeout)
	timerChannel := timer.C
	if !requireControl {
		if !timer.Stop() {
			<-timer.C
		}
		timerChannel = nil
	}
	defer timer.Stop()
	localReady := false
	waitingForCommit := false
	removed := false
	for {
		select {
		case <-ctx.Done():
			return daemonStopped, stopDaemon(command.Process, done, config.StopTimeout)
		case err := <-done:
			// Process exit closes the readiness pipe. Drain any marker the reader
			// accepted before EOF so a clean removal cannot race command.Wait.
			for marker := range markerStream {
				if marker == "removed" {
					removed = true
				}
			}
			if removed {
				return daemonStopped, nil
			}
			if err == nil {
				err = fmt.Errorf("Node Daemon exited unexpectedly")
			}
			return daemonFailed, err
		case marker, open := <-markers:
			if !open {
				markers = nil
				continue
			}
			switch marker {
			case "local":
				localReady = true
				if !requireControl {
					if err := systemdnotify.Ready("Node runtime ready"); err != nil {
						return daemonFailed, errors.Join(err, stopDaemon(command.Process, done, config.StopTimeout))
					}
				}
			case "control":
				if requireControl && localReady {
					if err := systemdnotify.Ready("Node candidate control handshake ready"); err != nil {
						return daemonFailed, errors.Join(err, stopDaemon(command.Process, done, config.StopTimeout))
					}
					requireControl = false
					waitingForCommit = true
					if !timer.Stop() {
						select {
						case <-timer.C:
						default:
						}
					}
					timer.Reset(config.CandidateTimeout)
				}
			case "removed":
				removed = true
			}
		case <-timerChannel:
			if waitingForCommit {
				plan, active, err := readHandoff(config.Root)
				if err != nil {
					return daemonFailed, errors.Join(err, stopDaemon(command.Process, done, config.StopTimeout))
				}
				if active {
					committed, err := handoffCommitted(config.StatePath, plan)
					if err != nil {
						return daemonFailed, errors.Join(err, stopDaemon(command.Process, done, config.StopTimeout))
					}
					active = !committed
				}
				if !active {
					waitingForCommit = false
					timerChannel = nil
					continue
				}
				return daemonFailed, errors.Join(fmt.Errorf("candidate Node was not committed"),
					stopDaemon(command.Process, done, config.StopTimeout))
			}
			return daemonFailed, errors.Join(fmt.Errorf("candidate Node did not complete the control handshake"),
				stopDaemon(command.Process, done, config.StopTimeout))
		}
	}
}

func readReadyMarkers(reader *os.File, markers chan<- string) {
	defer close(markers)
	defer reader.Close()
	scanner := bufio.NewScanner(io.LimitReader(reader, 1024))
	scanner.Buffer(make([]byte, 64), 64)
	for scanner.Scan() {
		marker := scanner.Text()
		if marker == "local" || marker == "control" || marker == "removed" {
			markers <- marker
		}
	}
}

func stopDaemon(process *os.Process, done <-chan error, timeout time.Duration) error {
	if process == nil {
		return nil
	}
	_ = process.Signal(syscall.SIGTERM)
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case err := <-done:
		return err
	case <-timer.C:
		if err := process.Kill(); err != nil && !errors.Is(err, os.ErrProcessDone) {
			return err
		}
		return <-done
	}
}

func supervisorEnvironment(environment []string) []string {
	filtered := make([]string, 0, len(environment))
	for _, value := range environment {
		if !strings.HasPrefix(value, "VIRTOKA_NODE_SUPERVISOR_READY_FD=") && !strings.HasPrefix(value, "NOTIFY_SOCKET=") {
			filtered = append(filtered, value)
		}
	}
	return filtered
}

func hasReleaseArguments(arguments []string) bool {
	for _, argument := range arguments {
		if argument == "--release-digest" ||
			strings.HasPrefix(argument, "--release-digest=") {
			return true
		}
	}
	return false
}

func (manager *Manager) writeHandoff(update state.ReleaseUpdate) error {
	plan := handoff{
		Format: handoffFormat, UpdateID: update.ID,
		CandidateDigest: update.CandidateDigest,
		PreviousDigest:  update.PreviousDigest,
		CreatedAt:       time.Now().UTC(),
	}
	if current, exists, err := readHandoff(manager.config.Root); err != nil {
		return err
	} else if exists {
		if current.UpdateID == plan.UpdateID && current.CandidateDigest == plan.CandidateDigest &&
			current.PreviousDigest == plan.PreviousDigest {
			return nil
		}
		return fmt.Errorf("another Node release handoff is active")
	}
	raw, err := json.Marshal(plan)
	if err != nil {
		return err
	}
	path := filepath.Join(manager.config.Root, handoffName)
	temporary := filepath.Join(manager.config.Root, ".handoff-"+update.ID)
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
	return syncDirectory(manager.config.Root)
}

func readHandoff(root string) (handoff, bool, error) {
	path := filepath.Join(root, handoffName)
	if _, err := os.Lstat(path); errors.Is(err, os.ErrNotExist) {
		return handoff{}, false, nil
	} else if err != nil {
		return handoff{}, false, err
	}
	raw, err := readRegular(path, 16<<10)
	if err != nil {
		return handoff{}, false, err
	}
	var plan handoff
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&plan); err != nil || decoder.Decode(&struct{}{}) != io.EOF || !validHandoff(plan) {
		return handoff{}, false, fmt.Errorf("Node release handoff is invalid")
	}
	return plan, true, nil
}

func validHandoff(plan handoff) bool {
	return plan.Format == handoffFormat && safeHandoffID(plan.UpdateID) && plan.CandidateDigest != plan.PreviousDigest &&
		validReleaseDigest(plan.CandidateDigest) && validReleaseDigest(plan.PreviousDigest) && !plan.CreatedAt.IsZero()
}

func handoffCommitted(statePath string, plan handoff) (bool, error) {
	update, err := state.InspectReleaseUpdate(statePath)
	if err != nil {
		return false, err
	}
	if update.ID != plan.UpdateID ||
		update.CandidateDigest != plan.CandidateDigest ||
		update.PreviousDigest != plan.PreviousDigest {
		return false, fmt.Errorf("Node release handoff differs from durable transaction")
	}
	return update.State == state.ReleaseUpdateCommitted, nil
}

func safeHandoffID(value string) bool {
	if len(value) == 0 || len(value) > 160 {
		return false
	}
	for _, character := range value {
		if character >= 'a' && character <= 'z' || character >= 'A' && character <= 'Z' ||
			character >= '0' && character <= '9' || character == '_' || character == '-' {
			continue
		}
		return false
	}
	return true
}

func validReleaseDigest(value string) bool {
	trimmed := strings.TrimPrefix(value, "sha256:")
	if len(trimmed) != 64 || value != "sha256:"+trimmed {
		return false
	}
	for _, character := range trimmed {
		if character < '0' || character > '9' {
			if character < 'a' || character > 'f' {
				return false
			}
		}
	}
	return true
}

func clearHandoff(root, updateID string) error {
	plan, exists, err := readHandoff(root)
	if err != nil || !exists {
		return err
	}
	if plan.UpdateID != updateID {
		return fmt.Errorf("Node release handoff belongs to another update")
	}
	if err := os.Remove(filepath.Join(root, handoffName)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return syncDirectory(root)
}

func recoverHandoff(config SupervisorConfig, plan handoff) error {
	recovered, err := state.RecoverReleaseActivation(config.StatePath, plan.UpdateID,
		plan.CandidateDigest, plan.PreviousDigest)
	if err != nil {
		return err
	}
	if !recovered {
		return clearHandoff(config.Root, plan.UpdateID)
	}
	if err := setReleaseLink(config.Root, "current", slotTarget(plan.PreviousDigest), plan.UpdateID); err != nil {
		return err
	}
	if err := setReleaseLink(config.Root, "previous", slotTarget(plan.CandidateDigest), plan.UpdateID); err != nil {
		return err
	}
	return clearHandoff(config.Root, plan.UpdateID)
}

func readReleaseLink(root, name string) (string, error) {
	if name != "current" && name != "previous" {
		return "", fmt.Errorf("Node release link name is invalid")
	}
	path := filepath.Join(root, name)
	info, err := os.Lstat(path)
	if err != nil || info.Mode()&os.ModeSymlink == 0 {
		return "", fmt.Errorf("Node release %s link is invalid", name)
	}
	target, err := os.Readlink(path)
	if err != nil || !strings.HasPrefix(target, "releases/") || !validReleaseDigest("sha256:"+strings.TrimPrefix(target, "releases/")) {
		return "", fmt.Errorf("Node release %s target is invalid", name)
	}
	return target, nil
}

func setReleaseLink(root, name, target, updateID string) error {
	if name != "current" && name != "previous" {
		return fmt.Errorf("Node release link name is invalid")
	}
	if info, err := os.Lstat(filepath.Join(root, target)); err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("Node release slot target is invalid")
	}
	temporary := filepath.Join(root, "."+name+"-"+updateID)
	if err := removeStaleSymlink(temporary); err != nil {
		return err
	}
	if err := os.Symlink(target, temporary); err != nil {
		return err
	}
	if err := os.Rename(temporary, filepath.Join(root, name)); err != nil {
		_ = os.Remove(temporary)
		return err
	}
	return syncDirectory(root)
}

func safeSupervisorExecutable(path string) error {
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm() != 0o755 {
		return fmt.Errorf("Node Daemon executable is unsafe")
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok || stat.Uid != 0 || stat.Gid != 0 {
		return fmt.Errorf("Node Daemon executable ownership is unsafe")
	}
	return nil
}

func (manager *Manager) installStableSupervisor(update state.ReleaseUpdate) error {
	directory := filepath.Join(manager.config.Root, "supervisor")
	if info, err := os.Lstat(directory); errors.Is(err, os.ErrNotExist) {
		if err := os.Mkdir(directory, 0o755); err != nil {
			return err
		}
		if err := os.Chmod(directory, 0o755); err != nil {
			return err
		}
		if err := syncDirectory(manager.config.Root); err != nil {
			return err
		}
	} else if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("Node supervisor directory is unsafe")
	} else if err := secureDirectory(directory, 0o755); err != nil {
		return err
	}
	source := filepath.Join(manager.config.Root, slotTarget(update.CandidateDigest), "virtoka-node")
	if err := safeSupervisorExecutable(source); err != nil {
		return err
	}
	current := filepath.Join(directory, "current")
	if err := removeStaleRegular(filepath.Join(directory, "previous")); err != nil {
		return err
	}
	if _, err := os.Lstat(current); err == nil {
		if err := safeSupervisorExecutable(current); err != nil {
			return err
		}
		same, err := sameExecutable(source, current)
		if err != nil {
			return err
		}
		if same {
			return syncDirectory(directory)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	next := filepath.Join(directory, ".current-"+update.ID)
	if err := removeStaleRegular(next); err != nil {
		return err
	}
	if err := copySupervisorExecutable(source, next); err != nil {
		return err
	}
	if err := os.Rename(next, current); err != nil {
		return err
	}
	return syncDirectory(directory)
}

func sameExecutable(left, right string) (bool, error) {
	leftDigest, err := executableDigest(left)
	if err != nil {
		return false, err
	}
	rightDigest, err := executableDigest(right)
	if err != nil {
		return false, err
	}
	return leftDigest == rightDigest, nil
}

func executableDigest(path string) ([sha256.Size]byte, error) {
	file, err := os.Open(path)
	if err != nil {
		return [sha256.Size]byte{}, err
	}
	hash := sha256.New()
	_, copyErr := io.Copy(hash, file)
	closeErr := file.Close()
	var digest [sha256.Size]byte
	copy(digest[:], hash.Sum(nil))
	return digest, errors.Join(copyErr, closeErr)
}

func copySupervisorExecutable(source, target string) error {
	input, err := os.Open(source)
	if err != nil {
		return err
	}
	output, err := os.OpenFile(target, os.O_CREATE|os.O_EXCL|os.O_WRONLY|syscall.O_NOFOLLOW, 0o755)
	if err != nil {
		_ = input.Close()
		return err
	}
	_, copyErr := io.Copy(output, input)
	modeErr := output.Chmod(0o755)
	syncErr := output.Sync()
	return errors.Join(copyErr, input.Close(), modeErr, syncErr, output.Close())
}
