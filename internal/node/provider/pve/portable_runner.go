package pve

import (
	"context"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/node/hostexec"
	"github.com/Ithildur/virtoka/internal/node/transferfile"
	"golang.org/x/sys/unix"
)

const qemuImagePath = "/usr/bin/qemu-img"

var pveManagedVolumePattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,63}:[A-Za-z0-9][A-Za-z0-9_./-]{0,447}$`)

// PortableMigrationRunner is the narrow fixed-command boundary used to turn
// one stopped PVE-managed QEMU volume into a resumable raw migration spool.
type PortableMigrationRunner interface {
	ProbePortableMigration() error
	ExportPortableVolume(context.Context, string, string, domain.Bytes) (domain.ObjectManifest, error)
}

// ProbePortableMigration verifies the two root-owned executables required by
// the PVE side of direct cross-Provider cold migration.
func (OSRunner) ProbePortableMigration() error {
	if err := hostexec.Check(pvesmPath); err != nil {
		return err
	}
	return hostexec.Check(qemuImagePath)
}

// ExportPortableVolume resolves a PVE volume through pvesm, converts it to one
// sparse raw file, fsyncs it, and returns the byte manifest used by the direct
// Node-to-Node transfer. No caller-supplied source or destination path crosses
// the public protocol.
func (runner OSRunner) ExportPortableVolume(ctx context.Context, volumeID, destination string,
	expectedBytes domain.Bytes) (domain.ObjectManifest, error) {
	if !pveManagedVolumePattern.MatchString(volumeID) || strings.Contains(volumeID, "..") ||
		expectedBytes < 1<<20 || expectedBytes > 1<<50 || uint64(expectedBytes)%(1<<20) != 0 ||
		!validPVETransferSpoolPath(destination) {
		return domain.ObjectManifest{}, fmt.Errorf("PVE portable Volume request is invalid")
	}
	if err := runner.ProbePortableMigration(); err != nil {
		return domain.ObjectManifest{}, err
	}
	source, err := runner.resolvePVEVolumePath(ctx, volumeID)
	if err != nil {
		return domain.ObjectManifest{}, err
	}
	if _, err := os.Lstat(destination); err == nil {
		return inspectPortableSpool(ctx, destination, volumeID, expectedBytes)
	} else if !os.IsNotExist(err) {
		return domain.ObjectManifest{}, fmt.Errorf("inspect PVE migration spool")
	}
	if err := os.MkdirAll(filepath.Dir(destination), 0o700); err != nil {
		return domain.ObjectManifest{}, fmt.Errorf("prepare PVE migration spool directory")
	}
	placeholder, err := os.OpenFile(destination, os.O_CREATE|os.O_EXCL|os.O_WRONLY|unix.O_NOFOLLOW, 0o600)
	if err != nil {
		return domain.ObjectManifest{}, fmt.Errorf("reserve PVE migration spool")
	}
	if err := placeholder.Close(); err != nil {
		return domain.ObjectManifest{}, fmt.Errorf("close PVE migration spool")
	}
	accepted := false
	defer func() {
		if !accepted {
			_ = os.Remove(destination)
		}
	}()
	command := exec.CommandContext(ctx, qemuImagePath, "convert", "-O", "raw", source, destination)
	command.Env = []string{"PATH=/usr/sbin:/usr/bin:/sbin:/bin", "LANG=C.UTF-8", "LC_ALL=C.UTF-8"}
	stderr := &boundedBuffer{maximum: maximumDiagnostic}
	command.Stdout, command.Stderr = io.Discard, stderr
	command.WaitDelay = pveProcessWaitDelay
	command.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	command.Cancel = func() error {
		if command.Process == nil {
			return os.ErrProcessDone
		}
		return syscall.Kill(-command.Process.Pid, syscall.SIGKILL)
	}
	if err := command.Run(); err != nil {
		if ctx.Err() != nil {
			return domain.ObjectManifest{}, ctx.Err()
		}
		runner.logFailure("qemu-img", "portable-export", stderr, err)
		return domain.ObjectManifest{}, fmt.Errorf("qemu-img portable export failed")
	}
	manifest, err := inspectPortableSpool(ctx, destination, volumeID, expectedBytes)
	if err != nil {
		return domain.ObjectManifest{}, err
	}
	accepted = true
	return manifest, nil
}

func (runner OSRunner) resolvePVEVolumePath(ctx context.Context, volumeID string) (string, error) {
	command := exec.CommandContext(ctx, pvesmPath, "path", volumeID)
	command.Env = []string{"PATH=/usr/sbin:/usr/bin:/sbin:/bin", "LANG=C.UTF-8", "LC_ALL=C.UTF-8"}
	stdout, stderr := &boundedBuffer{maximum: 4096}, &boundedBuffer{maximum: maximumDiagnostic}
	command.Stdout, command.Stderr = stdout, stderr
	command.WaitDelay = pveProcessWaitDelay
	if err := command.Run(); err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		runner.logFailure("pvesm", "path", stderr, err)
		return "", fmt.Errorf("resolve PVE migration Volume")
	}
	path := strings.TrimSpace(stdout.String())
	if stdout.overflow || !filepath.IsAbs(path) || filepath.Clean(path) != path || path == "/" ||
		strings.ContainsAny(path, "\x00\r\n") {
		return "", fmt.Errorf("PVE migration Volume path is invalid")
	}
	return path, nil
}

func validPVETransferSpoolPath(path string) bool {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path || path == "/" {
		return false
	}
	name := filepath.Base(path)
	if !strings.HasPrefix(name, "cross-migration-") ||
		(!strings.HasSuffix(name, ".img") && !strings.HasSuffix(name, ".fd")) {
		return false
	}
	raw := strings.TrimSuffix(strings.TrimSuffix(strings.TrimPrefix(name, "cross-migration-"), ".img"), ".fd")
	if len(raw) != 64 {
		return false
	}
	_, err := hex.DecodeString(raw)
	return err == nil
}

func inspectPortableSpool(ctx context.Context, path, objectID string,
	expectedBytes domain.Bytes) (domain.ObjectManifest, error) {
	descriptor, err := unix.Open(path, unix.O_RDONLY|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0)
	if err != nil {
		return domain.ObjectManifest{}, fmt.Errorf("open PVE migration spool: %w", err)
	}
	file := os.NewFile(uintptr(descriptor), filepath.Base(path))
	if file == nil {
		_ = unix.Close(descriptor)
		return domain.ObjectManifest{}, fmt.Errorf("open PVE migration spool")
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() != int64(expectedBytes) {
		return domain.ObjectManifest{}, fmt.Errorf("PVE migration spool size differs from Volume")
	}
	digest, err := transferfile.Digest(ctx, file)
	if err != nil {
		if ctx.Err() != nil {
			return domain.ObjectManifest{}, ctx.Err()
		}
		return domain.ObjectManifest{}, fmt.Errorf("hash PVE migration spool")
	}
	return domain.ObjectManifest{ObjectID: objectID, SizeBytes: expectedBytes,
		Digest: digest, ChunkSize: 4 << 20}, nil
}
