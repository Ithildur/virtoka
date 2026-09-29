// Package pve implements the Node-local PVE Driver through fixed pvesh API paths.
package pve

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/node/hostexec"
	"github.com/Ithildur/virtoka/internal/node/transferfile"
	"golang.org/x/sys/unix"
)

const (
	pveshPath           = "/usr/bin/pvesh"
	pvesmPath           = "/usr/sbin/pvesm"
	perlPath            = "/usr/bin/perl"
	maximumOutput       = 8 << 20
	maximumDiagnostic   = 8 << 10
	pveProcessWaitDelay = 5 * time.Second
)

// CommandRunner reads the local PVE API registry and executes API commands.
type CommandRunner interface {
	ProbeAPISchema(context.Context) ([]pveSchema, error)
	Run(context.Context, []string, io.Reader) ([]byte, error)
	Submit(context.Context, []string) ([]byte, error)
}

// BackupContentReader resolves and hashes only a PVE storage volume identity
// already discovered from the local API. No Manager path crosses this seam.
type BackupContentReader interface {
	BackupContentDigest(context.Context, string, string) (string, domain.Bytes, error)
}

// OSRunner invokes only fixed root-owned PVE executables without a shell or
// inherited environment. The unexported fields are a process-boundary test seam.
type OSRunner struct {
	logger          *slog.Logger
	schemaPath      string
	schemaArgs      []string
	schemaScript    string
	protectedPath   string
	protectedArgs   []string
	protectedScript string
}

// NewOSRunner attaches the Node-local diagnostic logger. Log records contain
// only allowlisted operation names and fixed diagnostic categories.
func NewOSRunner(logger *slog.Logger) OSRunner {
	return OSRunner{logger: logger}
}

// Run executes an already validated typed argv vector.
func (runner OSRunner) Run(ctx context.Context, arguments []string, stdin io.Reader) ([]byte, error) {
	if len(arguments) == 0 {
		return nil, fmt.Errorf("pvesh arguments are required")
	}
	if err := hostexec.Check(pveshPath); err != nil {
		return nil, err
	}
	command := exec.CommandContext(ctx, pveshPath, arguments...)
	command.Env = []string{"PATH=/usr/sbin:/usr/bin:/sbin:/bin", "LANG=C.UTF-8", "LC_ALL=C.UTF-8"}
	command.Stdin = stdin
	stdout := &boundedBuffer{maximum: maximumOutput}
	stderr := &boundedBuffer{maximum: maximumDiagnostic}
	command.Stdout = stdout
	command.Stderr = stderr
	command.WaitDelay = pveProcessWaitDelay
	if err := command.Run(); err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		runner.logFailure("pvesh", pveshOperation(arguments), stderr, err)
		// PVE diagnostics may contain paths or secret-bearing values. Neither the
		// caller nor Node logs receive the raw stderr.
		return nil, fmt.Errorf("pvesh request failed")
	}
	if stdout.overflow {
		return nil, fmt.Errorf("pvesh response exceeds %d bytes", maximumOutput)
	}
	return bytes.Clone(stdout.Bytes()), nil
}

// BackupContentDigest computes the byte-level SHA-256 of one exact local PVE
// backup object. Storage plugins without a local regular-file path are not
// advertised as supported by this implementation.
func (runner OSRunner) BackupContentDigest(ctx context.Context, storageID, volumeID string) (string, domain.Bytes, error) {
	if !validPVEName(storageID) || !strings.HasPrefix(volumeID, storageID+":backup/") ||
		len(volumeID) > 512 || strings.ContainsAny(volumeID, "\x00\r\n") {
		return "", 0, fmt.Errorf("PVE backup object identity is invalid")
	}
	if err := hostexec.Check(pvesmPath); err != nil {
		return "", 0, err
	}
	command := exec.CommandContext(ctx, pvesmPath, "path", volumeID)
	command.Env = []string{"PATH=/usr/sbin:/usr/bin:/sbin:/bin", "LANG=C.UTF-8", "LC_ALL=C.UTF-8"}
	stdout := &boundedBuffer{maximum: 4096}
	stderr := &boundedBuffer{maximum: maximumDiagnostic}
	command.Stdout, command.Stderr = stdout, stderr
	command.WaitDelay = pveProcessWaitDelay
	if err := command.Run(); err != nil {
		if ctx.Err() != nil {
			return "", 0, ctx.Err()
		}
		runner.logFailure("pvesm", "path", stderr, err)
		return "", 0, fmt.Errorf("resolve PVE backup content")
	}
	path := strings.TrimSpace(stdout.String())
	if stdout.overflow || !filepath.IsAbs(path) || filepath.Clean(path) != path || path == "/" {
		return "", 0, fmt.Errorf("PVE backup content path is invalid")
	}
	descriptor, err := unix.Open(path, unix.O_RDONLY|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0)
	if err != nil {
		return "", 0, fmt.Errorf("open PVE backup content")
	}
	file := os.NewFile(uintptr(descriptor), filepath.Base(path))
	if file == nil {
		_ = unix.Close(descriptor)
		return "", 0, fmt.Errorf("open PVE backup content")
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() <= 0 {
		return "", 0, fmt.Errorf("PVE backup content is not a non-empty regular file")
	}
	digest, err := transferfile.Digest(ctx, file)
	if err != nil {
		if ctx.Err() != nil {
			return "", 0, ctx.Err()
		}
		return "", 0, fmt.Errorf("hash PVE backup content")
	}
	return digest, domain.Bytes(info.Size()), nil
}

func (runner OSRunner) logFailure(tool, operation string, diagnostic *boundedBuffer, commandErr error) {
	if runner.logger == nil {
		return
	}
	exitCode := -1
	var exitErr *exec.ExitError
	if errors.As(commandErr, &exitErr) {
		exitCode = exitErr.ExitCode()
	}
	runner.logger.Warn("PVE command failed",
		"tool", tool,
		"operation", operation,
		"diagnostic", pveDiagnostic(diagnostic.Bytes()),
		"exit_code", exitCode,
		"diagnostic_truncated", diagnostic.overflow,
	)
}

func pveshOperation(arguments []string) string {
	index := 0
	if len(arguments) > 0 && arguments[0] == "--noproxy" {
		index++
	}
	if index >= len(arguments) {
		return "unknown"
	}
	switch arguments[index] {
	case "get", "create", "set", "delete":
		return arguments[index]
	default:
		return "unknown"
	}
}

func pveDiagnostic(raw []byte) string {
	value := strings.ToLower(string(raw))
	switch {
	case strings.Contains(value, "permission denied"), strings.Contains(value, "access denied"),
		strings.Contains(value, "unauthorized"):
		return "permission_denied"
	case strings.Contains(value, "not found"), strings.Contains(value, "does not exist"),
		strings.Contains(value, "no such"):
		return "not_found"
	case strings.Contains(value, "timed out"), strings.Contains(value, "timeout"):
		return "timeout"
	case strings.Contains(value, "quorum"):
		return "quorum_unavailable"
	case strings.Contains(value, "locked"), strings.Contains(value, "unable to acquire lock"):
		return "resource_locked"
	case strings.Contains(value, "no space left"), strings.Contains(value, "storage unavailable"):
		return "storage_unavailable"
	case strings.Contains(value, "parameter verification failed"), strings.Contains(value, "invalid parameter"):
		return "invalid_request"
	case strings.Contains(value, "unknown schema type"):
		return "schema_invalid"
	default:
		return "provider_rejected"
	}
}

type boundedBuffer struct {
	bytes.Buffer
	maximum  int
	overflow bool
}

func (buffer *boundedBuffer) Write(value []byte) (int, error) {
	original := len(value)
	remaining := buffer.maximum - buffer.Len()
	if remaining <= 0 {
		buffer.overflow = true
		return original, nil
	}
	if len(value) > remaining {
		value = value[:remaining]
		buffer.overflow = true
	}
	_, _ = buffer.Buffer.Write(value)
	return original, nil
}
