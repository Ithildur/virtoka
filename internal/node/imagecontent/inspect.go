// Package imagecontent validates untrusted image bytes through a fixed local
// qemu-img executable without exposing an arbitrary command or host path.
package imagecontent

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/node/hostexec"
	"golang.org/x/sys/unix"
)

const (
	qemuImagePath = "/usr/bin/qemu-img"
	maximumOutput = 64 << 10
)

// Facts are the bounded properties needed to accept a catalog object.
type Facts struct {
	Format           string
	SizeBytes        domain.Bytes
	VirtualSizeBytes domain.Bytes
}

// ValidateExecutable checks the fixed qemu-img executable.
func ValidateExecutable() error {
	return hostexec.Check(qemuImagePath)
}

// Inspect verifies actual format, rejects encrypted/backing-chain images, and
// runs qemu-img's structural check for qcow2. The input is opened with
// O_NOFOLLOW and inherited as a fixed descriptor rather than interpolated as
// a command-selected path.
func Inspect(ctx context.Context, path, expected string, maximumVirtual domain.Bytes) (Facts, error) {
	if expected != "qcow2" && expected != "raw" && expected != "iso" || maximumVirtual == 0 {
		return Facts{}, fmt.Errorf("image inspection contract is invalid")
	}
	if err := ValidateExecutable(); err != nil {
		return Facts{}, err
	}
	descriptor, err := unix.Open(path, unix.O_RDONLY|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0)
	if err != nil {
		return Facts{}, fmt.Errorf("open image content")
	}
	file := os.NewFile(uintptr(descriptor), "catalog-image")
	if file == nil {
		_ = unix.Close(descriptor)
		return Facts{}, fmt.Errorf("open image content")
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() <= 0 {
		return Facts{}, fmt.Errorf("image content is not a non-empty regular file")
	}
	output, err := runQEMUImage(ctx, file, "info", "--output=json", "/proc/self/fd/3")
	if err != nil {
		return Facts{}, err
	}
	var document struct {
		Format              string `json:"format"`
		VirtualSize         uint64 `json:"virtual-size"`
		Encrypted           bool   `json:"encrypted"`
		BackingFilename     string `json:"backing-filename"`
		FullBackingFilename string `json:"full-backing-filename"`
	}
	if err := json.Unmarshal(output, &document); err != nil || document.VirtualSize == 0 ||
		document.VirtualSize > uint64(maximumVirtual) || document.Encrypted ||
		document.BackingFilename != "" || document.FullBackingFilename != "" {
		return Facts{}, fmt.Errorf("image metadata is unsupported or unsafe")
	}
	actual := document.Format
	if expected == "iso" {
		magic := make([]byte, 5)
		if read, readErr := file.ReadAt(magic, 32*1024+1); readErr != nil || read != len(magic) || string(magic) != "CD001" || actual != "raw" {
			return Facts{}, fmt.Errorf("image is not an ISO 9660 object")
		}
		actual = "iso"
	} else if actual != expected {
		return Facts{}, fmt.Errorf("actual image format differs from manifest")
	}
	if actual == "qcow2" {
		check, checkErr := runQEMUImage(ctx, file, "check", "--output=json", "--force-share", "/proc/self/fd/3")
		if checkErr != nil {
			return Facts{}, checkErr
		}
		var result struct {
			CheckErrors uint64 `json:"check-errors"`
			Corruptions uint64 `json:"corruptions"`
			Leaks       uint64 `json:"leaks"`
		}
		if json.Unmarshal(check, &result) != nil || result.CheckErrors != 0 || result.Corruptions != 0 || result.Leaks != 0 {
			return Facts{}, fmt.Errorf("qcow2 structural validation failed")
		}
	}
	return Facts{Format: actual, SizeBytes: domain.Bytes(info.Size()), VirtualSizeBytes: domain.Bytes(document.VirtualSize)}, nil
}

func runQEMUImage(ctx context.Context, file *os.File, arguments ...string) ([]byte, error) {
	if _, err := file.Seek(0, 0); err != nil {
		return nil, fmt.Errorf("rewind image content")
	}
	command := exec.CommandContext(ctx, qemuImagePath, arguments...)
	command.Env = []string{"PATH=/usr/sbin:/usr/bin:/sbin:/bin", "LANG=C.UTF-8", "LC_ALL=C.UTF-8"}
	command.ExtraFiles = []*os.File{file}
	stdout := &boundedBuffer{maximum: maximumOutput}
	stderr := &boundedBuffer{maximum: 4096}
	command.Stdout, command.Stderr = stdout, stderr
	if err := command.Run(); err != nil || stdout.overflow {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, fmt.Errorf("qemu-img rejected image content")
	}
	return bytes.Clone(stdout.Bytes()), nil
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
