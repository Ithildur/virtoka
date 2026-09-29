package panel

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"syscall"

	"github.com/Ithildur/virtoka/internal/panel/processlock"
	"golang.org/x/sys/unix"
)

func acquireStateLock(statePath string) (*processlock.Lock, error) {
	directory, err := filepath.Abs(filepath.Dir(statePath))
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(directory, 0o750); err != nil {
		return nil, fmt.Errorf("create state directory: %w", err)
	}
	lockPath := filepath.Join(directory, "panel.lock")
	lock, err := processlock.Acquire(lockPath)
	if err != nil {
		return nil, err
	}
	if os.Geteuid() != 0 {
		return lock, nil
	}
	info, err := os.Stat(directory)
	if err != nil {
		return nil, errors.Join(err, lock.Close())
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return nil, errors.Join(fmt.Errorf("state directory ownership is unavailable"), lock.Close())
	}
	if err := os.Chown(lockPath, int(stat.Uid), int(stat.Gid)); err != nil {
		return nil, errors.Join(fmt.Errorf("set Panel process lock ownership: %w", err), lock.Close())
	}
	return lock, nil
}

func exists(path string) bool {
	_, err := os.Lstat(path)
	return err == nil || !errors.Is(err, os.ErrNotExist)
}

func readRegular(path string, maximum int) (_ []byte, returnErr error) {
	fd, err := unix.Open(path, unix.O_RDONLY|unix.O_CLOEXEC|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return nil, fmt.Errorf("open %s: %w", filepath.Base(path), err)
	}
	file := os.NewFile(uintptr(fd), path)
	defer func() { returnErr = errors.Join(returnErr, file.Close()) }()
	info, err := file.Stat()
	if err != nil {
		return nil, fmt.Errorf("inspect %s: %w", filepath.Base(path), err)
	}
	if !info.Mode().IsRegular() || info.Size() < 1 || info.Size() > int64(maximum) {
		return nil, fmt.Errorf("%s is not a bounded regular file", filepath.Base(path))
	}
	raw, err := io.ReadAll(io.LimitReader(file, int64(maximum)+1))
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", filepath.Base(path), err)
	}
	if len(raw) > maximum {
		return nil, fmt.Errorf("read %s", filepath.Base(path))
	}
	return raw, nil
}
