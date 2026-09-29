// Package hostexec checks executables used by privileged Node operations.
package hostexec

import (
	"fmt"
	"os"
	"syscall"

	"golang.org/x/sys/unix"
)

// Check requires an executable, root-owned regular file with protected permissions.
func Check(path string) error {
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	stat := info.Sys().(*syscall.Stat_t)
	if !info.Mode().IsRegular() || stat.Uid != 0 || info.Mode().Perm()&0o022 != 0 {
		return fmt.Errorf("%s must be a protected root-owned executable", path)
	}
	if err := unix.Access(path, unix.X_OK); err != nil {
		return &os.PathError{Op: "execute", Path: path, Err: err}
	}
	return nil
}
