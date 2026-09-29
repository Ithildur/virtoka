package backup

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// RemoteOptions configures delivery independently of local archive retention.
type RemoteOptions struct {
	Destination string
	ConfigPath  string
	Retry       bool
}

// CreateRemote creates a temporary encrypted archive and uploads it with its
// checksum and receipt. The returned path names the remote archive. Temporary
// files are removed on success and failure; cleanup errors include their path.
func CreateRemote(ctx context.Context, options CreateOptions, remote RemoteOptions) (_ Manifest, _ string, returnErr error) {
	name, _, ok := strings.Cut(remote.Destination, ":")
	if !ok || name == "" || strings.HasPrefix(name, "-") || strings.ContainsAny(name, `/\`) ||
		strings.ContainsAny(remote.Destination, "\r\n\x00") {
		return Manifest{}, "", fmt.Errorf("remote backup requires a configured rclone remote:path destination")
	}
	if options.OutputPath != "" {
		return Manifest{}, "", fmt.Errorf("remote backup does not take a local output path")
	}
	if !filepath.IsAbs(remote.ConfigPath) || filepath.Clean(remote.ConfigPath) != remote.ConfigPath {
		return Manifest{}, "", fmt.Errorf("remote backup requires an absolute --rclone-config path")
	}
	info, err := os.Stat(remote.ConfigPath)
	if err != nil {
		return Manifest{}, "", fmt.Errorf("read rclone configuration: %w", err)
	}
	if !info.Mode().IsRegular() {
		return Manifest{}, "", fmt.Errorf("rclone configuration must be a regular file")
	}
	executable, err := exec.LookPath("rclone")
	if err != nil {
		return Manifest{}, "", fmt.Errorf("remote backup requires rclone: %w", err)
	}
	staging, err := os.MkdirTemp("", "virtoka-remote-backup-")
	if err != nil {
		return Manifest{}, "", fmt.Errorf("create temporary remote backup directory: %w", err)
	}
	defer func() {
		if err := os.RemoveAll(staging); err != nil {
			returnErr = errors.Join(returnErr, fmt.Errorf("remove temporary backup directory %s: %w", staging, err))
		}
	}()
	options.OutputPath = filepath.Join(staging, "control-plane.tar.age")
	manifest, err := Create(ctx, options)
	if err != nil {
		return Manifest{}, "", err
	}
	// Each run owns one remote directory, including any partial upload to clean.
	destination := strings.TrimRight(remote.Destination, "/") + "/" +
		time.Now().UTC().Format("20060102T150405.000000000Z") + "-" + filepath.Base(staging)
	if err := upload(ctx, executable, remote, staging, destination); err != nil {
		return Manifest{}, "", err
	}
	return manifest, destination + "/control-plane.tar.age", nil
}

func upload(ctx context.Context, executable string, remote RemoteOptions, staging, destination string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	attempts := 1
	if remote.Retry {
		attempts++
	}
	var uploadErr error
	for range attempts {
		uploadErr = runRclone(ctx, executable, remote.ConfigPath, "copy", staging, destination)
		if uploadErr == nil {
			return nil
		}
		if ctx.Err() != nil {
			break
		}
	}
	// A canceled upload still owns its partial remote files. Cleanup has a
	// separate bounded lifetime and cannot turn the failed backup into success.
	cleanupContext, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
	defer cancel()
	if err := runRclone(cleanupContext, executable, remote.ConfigPath, "purge", destination); err != nil {
		return errors.Join(fmt.Errorf("upload backup failed: %w", uploadErr),
			fmt.Errorf("remove incomplete remote backup %s: %w", destination, err))
	}
	return fmt.Errorf("upload backup failed: %w", uploadErr)
}

func runRclone(ctx context.Context, executable, configPath string, arguments ...string) error {
	// Retry policy belongs to this backup attempt, not nested rclone loops.
	args := []string{"--config", configPath, "--retries", "1", "--low-level-retries", "1", "--stats", "0", "--ask-password=false"}
	cmd := exec.CommandContext(ctx, executable, append(args, arguments...)...)
	// Ambient filters or dry-run settings must not report an incomplete backup
	// as successful. Only the selected configuration's unlock secret is shared.
	for _, variable := range os.Environ() {
		if !strings.HasPrefix(variable, "RCLONE_") || strings.HasPrefix(variable, "RCLONE_CONFIG_PASS=") {
			cmd.Env = append(cmd.Env, variable)
		}
	}
	_, err := cmd.Output()
	if exitError, ok := errors.AsType[*exec.ExitError](err); ok {
		return fmt.Errorf("rclone: %w: %s", err, strings.TrimSpace(string(exitError.Stderr)))
	}
	return err
}
