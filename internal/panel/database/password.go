package database

import (
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"golang.org/x/sys/unix"
)

const maxPasswordBytes = 4096

// ReadPassword reads the PostgreSQL role password from a private regular file.
func ReadPassword(path string) (_ string, returnErr error) {
	fd, err := unix.Open(path, unix.O_RDONLY|unix.O_CLOEXEC|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return "", fmt.Errorf("open database password file: %w", err)
	}
	file := os.NewFile(uintptr(fd), path)
	defer func() {
		returnErr = errors.Join(returnErr, file.Close())
	}()

	info, err := file.Stat()
	if err != nil {
		return "", fmt.Errorf("inspect database password file: %w", err)
	}
	if !info.Mode().IsRegular() {
		return "", errors.New("database password file must be regular")
	}
	if permissions := info.Mode().Perm(); permissions&0o077 != 0 {
		return "", fmt.Errorf("database password file permissions %04o allow group or other access", permissions)
	}

	raw, err := io.ReadAll(io.LimitReader(file, maxPasswordBytes+1))
	if err != nil {
		return "", fmt.Errorf("read database password file: %w", err)
	}
	if len(raw) == 0 || len(raw) > maxPasswordBytes {
		return "", errors.New("database password file is empty or too large")
	}
	password := strings.TrimSuffix(string(raw), "\n")
	password = strings.TrimSuffix(password, "\r")
	if password == "" || strings.ContainsAny(password, "\x00\r\n") {
		return "", errors.New("database password must be one non-empty line")
	}
	return password, nil
}
