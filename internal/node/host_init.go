package node

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/Ithildur/virtoka/internal/node/meter"
	"github.com/Ithildur/virtoka/internal/nodeproto"
	"golang.org/x/sys/unix"
)

const hostInitializationLock = "/run/lock/virtoka-node-init.lock"

func runInit(arguments []string, output io.Writer) error {
	if len(arguments) != 0 {
		return fmt.Errorf("init does not accept arguments")
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	if err := initializeHost(ctx); err != nil {
		return err
	}
	return json.NewEncoder(output).Encode(nodeproto.HostInitializeResponse{Ready: true})
}

func initializeHost(ctx context.Context) error {
	lock, err := os.OpenFile(hostInitializationLock, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return fmt.Errorf("open Node initialization lock: %w", err)
	}
	defer lock.Close()
	for {
		err = unix.Flock(int(lock.Fd()), unix.LOCK_EX|unix.LOCK_NB)
		if err == nil {
			break
		}
		if !errors.Is(err, unix.EWOULDBLOCK) && !errors.Is(err, unix.EAGAIN) {
			return fmt.Errorf("lock Node initialization: %w", err)
		}
		timer := time.NewTimer(250 * time.Millisecond)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
	}
	defer unix.Flock(int(lock.Fd()), unix.LOCK_UN) //nolint:errcheck // process exit also releases the advisory lock

	if err := initializeProfile(ctx); err != nil {
		return err
	}
	if err := writeMaintenancePolicy(ctx); err != nil {
		return err
	}
	identity, err := os.ReadFile("/etc/virtoka-node/installation-id")
	if err != nil {
		return fmt.Errorf("read Node installation identity: %w", err)
	}
	return meter.Initialize("/var/lib/virtoka-node/meter", strings.TrimSpace(string(identity)))
}

func runHostCommand(ctx context.Context, environment []string, name string, arguments ...string) error {
	command := exec.CommandContext(ctx, name, arguments...)
	command.Env = append(os.Environ(), environment...)
	command.Stdout = os.Stdout
	command.Stderr = os.Stderr
	if err := command.Run(); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return fmt.Errorf("%s failed: %w", filepath.Base(name), err)
	}
	return nil
}

func commandAvailable(name string) bool {
	_, err := exec.LookPath(name)
	return err == nil
}

func writeMaintenancePolicy(ctx context.Context) error {
	const directory = "/etc/sudoers.d"
	info, err := os.Lstat(directory)
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("Node maintenance sudo policy directory is unavailable")
	}
	temporary, err := os.CreateTemp(directory, ".virtoka-node-maintenance-*")
	if err != nil {
		return fmt.Errorf("create Node maintenance sudo policy: %w", err)
	}
	temporaryPath := temporary.Name()
	defer os.Remove(temporaryPath)
	policy := "Defaults:virtoka-node env_keep += \"SSH_ORIGINAL_COMMAND SSH_TTY\"\n" +
		"virtoka-node ALL=(root) NOPASSWD: /opt/virtoka-node/current/virtoka-node-cli maintenance\n"
	if err := temporary.Chmod(0o440); err != nil {
		_ = temporary.Close()
		return fmt.Errorf("protect Node maintenance sudo policy: %w", err)
	}
	if _, err := io.WriteString(temporary, policy); err != nil {
		_ = temporary.Close()
		return fmt.Errorf("write Node maintenance sudo policy: %w", err)
	}
	if err := temporary.Sync(); err != nil {
		_ = temporary.Close()
		return fmt.Errorf("sync Node maintenance sudo policy: %w", err)
	}
	if err := temporary.Close(); err != nil {
		return fmt.Errorf("close Node maintenance sudo policy: %w", err)
	}
	visudo, err := exec.LookPath("visudo")
	if err != nil {
		return fmt.Errorf("visudo is required by Node maintenance")
	}
	if err := runHostCommand(ctx, nil, visudo, "-cf", temporaryPath); err != nil {
		return fmt.Errorf("validate Node maintenance sudo policy: %w", err)
	}
	if err := os.Rename(temporaryPath, filepath.Join(directory, "virtoka-node-maintenance")); err != nil {
		return fmt.Errorf("install Node maintenance sudo policy: %w", err)
	}
	directoryFile, err := os.Open(directory)
	if err != nil {
		return fmt.Errorf("open Node maintenance policy directory: %w", err)
	}
	defer directoryFile.Close()
	if err := directoryFile.Sync(); err != nil {
		return fmt.Errorf("sync Node maintenance policy directory: %w", err)
	}
	return nil
}

func initializeHostFromDaemon(ctx context.Context) error {
	command := exec.CommandContext(ctx, "/usr/bin/systemd-run", "--quiet", "--wait", "--collect", "--pipe",
		"--property=Type=exec", "/opt/virtoka-node/current/virtoka-node-cli", "init")
	command.Stdout = io.Discard
	diagnostic := initDiagnostic(make([]byte, 0, 4096))
	command.Stderr = &diagnostic
	if err := command.Run(); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if detail := strings.TrimSpace(string(diagnostic)); detail != "" {
			return fmt.Errorf("fixed Node initialization helper failed: %s", detail)
		}
		return fmt.Errorf("fixed Node initialization helper failed")
	}
	return nil
}

type initDiagnostic []byte

func (diagnostic *initDiagnostic) Write(raw []byte) (int, error) {
	written := len(raw)
	if remaining := 4096 - len(*diagnostic); remaining > 0 {
		*diagnostic = append(*diagnostic, raw[:min(remaining, written)]...)
	}
	return written, nil
}
