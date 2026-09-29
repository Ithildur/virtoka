// Package processlock owns the single-Panel local process invariant.
package processlock

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"

	"golang.org/x/sys/unix"
)

// ErrHeld means another process owns the state-directory lock.
var ErrHeld = errors.New("Panel process lock is held")

// Lock is one kernel-owned advisory lock. Closing it releases ownership.
type Lock struct {
	file *os.File
}

// Acquire opens a non-following regular lock file and takes an exclusive,
// non-blocking flock. Kernel process lifetime, not a stale PID file, owns the
// actual exclusion.
func Acquire(path string) (*Lock, error) {
	if !filepath.IsAbs(path) || filepath.Base(path) == "." || filepath.Base(path) == string(filepath.Separator) {
		return nil, fmt.Errorf("absolute process lock path is required")
	}
	fd, err := unix.Open(path, unix.O_RDWR|unix.O_CREAT|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0o600)
	if err != nil {
		return nil, fmt.Errorf("open Panel process lock: %w", err)
	}
	file := os.NewFile(uintptr(fd), path)
	closeOnError := func(failure error) (*Lock, error) {
		return nil, errors.Join(failure, file.Close())
	}
	var stat unix.Stat_t
	if err := unix.Fstat(fd, &stat); err != nil {
		return closeOnError(fmt.Errorf("inspect Panel process lock: %w", err))
	}
	if stat.Mode&unix.S_IFMT != unix.S_IFREG || stat.Mode&0o077 != 0 {
		return closeOnError(fmt.Errorf("Panel process lock must be a 0600 regular file"))
	}
	if err := unix.Flock(fd, unix.LOCK_EX|unix.LOCK_NB); err != nil {
		if errors.Is(err, unix.EWOULDBLOCK) {
			return closeOnError(ErrHeld)
		}
		return closeOnError(fmt.Errorf("acquire Panel process lock: %w", err))
	}
	identity := []byte(strconv.Itoa(os.Getpid()) + "\n")
	if err := unix.Ftruncate(fd, 0); err != nil {
		_ = unix.Flock(fd, unix.LOCK_UN)
		return closeOnError(fmt.Errorf("truncate Panel process lock: %w", err))
	}
	if _, err := unix.Pwrite(fd, identity, 0); err != nil {
		_ = unix.Flock(fd, unix.LOCK_UN)
		return closeOnError(fmt.Errorf("write Panel process identity: %w", err))
	}
	if err := unix.Fsync(fd); err != nil {
		_ = unix.Flock(fd, unix.LOCK_UN)
		return closeOnError(fmt.Errorf("sync Panel process lock: %w", err))
	}
	return &Lock{file: file}, nil
}

// Close releases the kernel lock and descriptor.
func (lock *Lock) Close() error {
	if lock == nil || lock.file == nil {
		return nil
	}
	file := lock.file
	lock.file = nil
	return errors.Join(unix.Flock(int(file.Fd()), unix.LOCK_UN), file.Close())
}
