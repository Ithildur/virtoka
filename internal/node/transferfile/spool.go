// Package transferfile owns the Node-local private spool boundary used by
// controlled large-object transfers.
package transferfile

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"golang.org/x/sys/unix"
)

// Create opens one new regular file for reading and writing below a root-owned private directory.
// It rejects paths, links, reuse, and group/world access.
func Create(root, name string) (*os.File, string, error) {
	if !filepath.IsAbs(root) || filepath.Clean(root) != root || root == "/" || name == "" ||
		filepath.Base(name) != name || len(name) > 255 || strings.ContainsAny(name, "\x00\r\n") {
		return nil, "", fmt.Errorf("transfer spool identity is invalid")
	}
	if err := os.MkdirAll(root, 0o700); err != nil {
		return nil, "", err
	}
	info, err := os.Lstat(root)
	if err != nil {
		return nil, "", err
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 || stat.Uid != 0 || info.Mode().Perm()&0o077 != 0 {
		return nil, "", fmt.Errorf("transfer root must be a root-owned private directory")
	}
	path := filepath.Join(root, name)
	descriptor, err := unix.Open(path, unix.O_RDWR|unix.O_CREAT|unix.O_EXCL|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0o600)
	if err != nil {
		return nil, "", fmt.Errorf("create transfer spool: %w", err)
	}
	file := os.NewFile(uintptr(descriptor), name)
	if file == nil {
		_ = unix.Close(descriptor)
		return nil, "", fmt.Errorf("create transfer spool")
	}
	return file, path, nil
}
