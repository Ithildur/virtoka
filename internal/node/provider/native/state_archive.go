package native

import (
	"archive/tar"
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/Ithildur/virtoka/internal/node/provider"
	"golang.org/x/sys/unix"
)

const (
	maximumNativeStateEntries = 256
	maximumNativeStateDepth   = 8
)

type boundedStateArchive struct {
	bytes.Buffer
	maximum int64
}

func (buffer *boundedStateArchive) Write(data []byte) (int, error) {
	if int64(buffer.Len()) > buffer.maximum-int64(len(data)) {
		return 0, fmt.Errorf("Native mutable-state archive is oversized")
	}
	return buffer.Buffer.Write(data)
}

func archiveNativeStateDirectory(path string, maximum int64) ([]byte, error) {
	if maximum <= 0 || !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return nil, provider.ErrInvalidTarget
	}
	descriptor, err := unix.Open(path,
		unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0)
	if err != nil {
		return nil, fmt.Errorf("open Native mutable-state directory: %w", err)
	}
	root := os.NewFile(uintptr(descriptor), filepath.Base(path))
	if root == nil {
		_ = unix.Close(descriptor)
		return nil, fmt.Errorf("open Native mutable-state directory")
	}
	defer root.Close()
	archive := &boundedStateArchive{maximum: maximum}
	writer := tar.NewWriter(archive)
	entries := 0
	if err := writeNativeStateDirectory(writer, root, "", 0, &entries); err != nil {
		_ = writer.Close()
		clear(archive.Bytes())
		return nil, err
	}
	if err := writer.Close(); err != nil || archive.Len() == 0 || int64(archive.Len()) > maximum {
		clear(archive.Bytes())
		return nil, fmt.Errorf("encode Native mutable-state directory")
	}
	return archive.Bytes(), nil
}

func writeNativeStateDirectory(writer *tar.Writer, directory *os.File, prefix string,
	depth int, entries *int) error {
	if depth > maximumNativeStateDepth {
		return fmt.Errorf("Native mutable-state directory is too deep")
	}
	names, err := directory.Readdirnames(-1)
	if err != nil {
		return fmt.Errorf("read Native mutable-state directory: %w", err)
	}
	slices.Sort(names)
	for _, name := range names {
		if name == "" || name == "." || name == ".." || filepath.Base(name) != name ||
			strings.ContainsAny(name, "\x00/\\") {
			return provider.ErrOwnershipConflict
		}
		*entries++
		if *entries > maximumNativeStateEntries {
			return fmt.Errorf("Native mutable-state directory has too many entries")
		}
		relative := filepath.ToSlash(filepath.Join(prefix, name))
		var stat unix.Stat_t
		if err := unix.Fstatat(int(directory.Fd()), name, &stat, unix.AT_SYMLINK_NOFOLLOW); err != nil {
			return fmt.Errorf("inspect Native mutable-state entry: %w", err)
		}
		switch stat.Mode & unix.S_IFMT {
		case unix.S_IFREG:
			if err := writeNativeStateFile(writer, int(directory.Fd()), name, relative, stat); err != nil {
				return err
			}
		case unix.S_IFDIR:
			if err := writer.WriteHeader(&tar.Header{Name: relative + "/", Mode: 0o700,
				Typeflag: tar.TypeDir, Format: tar.FormatUSTAR}); err != nil {
				return fmt.Errorf("encode Native mutable-state directory: %w", err)
			}
			descriptor, err := unix.Openat(int(directory.Fd()), name,
				unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0)
			if err != nil {
				return fmt.Errorf("open Native mutable-state child directory: %w", err)
			}
			child := os.NewFile(uintptr(descriptor), name)
			if child == nil {
				_ = unix.Close(descriptor)
				return fmt.Errorf("open Native mutable-state child directory")
			}
			err = writeNativeStateDirectory(writer, child, relative, depth+1, entries)
			closeErr := child.Close()
			if err != nil {
				return err
			}
			if closeErr != nil {
				return fmt.Errorf("close Native mutable-state child directory")
			}
		default:
			return fmt.Errorf("Native mutable-state directory contains an unsupported entry")
		}
	}
	return nil
}

func writeNativeStateFile(writer *tar.Writer, directoryFD int, name, relative string,
	stat unix.Stat_t) error {
	if stat.Size < 0 {
		return provider.ErrOwnershipConflict
	}
	descriptor, err := unix.Openat(directoryFD, name, unix.O_RDONLY|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0)
	if err != nil {
		return fmt.Errorf("open Native mutable-state entry: %w", err)
	}
	file := os.NewFile(uintptr(descriptor), name)
	if file == nil {
		_ = unix.Close(descriptor)
		return fmt.Errorf("open Native mutable-state entry")
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() != stat.Size {
		return provider.ErrOwnershipConflict
	}
	if err := writer.WriteHeader(&tar.Header{Name: relative, Mode: 0o600, Size: stat.Size,
		Typeflag: tar.TypeReg, Format: tar.FormatUSTAR}); err != nil {
		return fmt.Errorf("encode Native mutable-state file header: %w", err)
	}
	if written, err := io.CopyN(writer, file, stat.Size); err != nil || written != stat.Size {
		return fmt.Errorf("encode Native mutable-state file")
	}
	return nil
}

func installNativeStateDirectory(path string, artifact nativeBackupStateObject) error {
	if artifact.Index.SourceType != "dir" || !validNativeBackupStateIdentity(artifact.Index) ||
		uint64(len(artifact.Data)) != uint64(artifact.Index.PlaintextSize) {
		return provider.ErrInvalidTarget
	}
	if info, err := os.Lstat(path); err == nil {
		if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			return provider.ErrOwnershipConflict
		}
		return verifyNativeBackupStatePath(path, artifact)
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	directory := filepath.Dir(path)
	temporary := nativeStateStagingPath(path)
	if !pathWithin(temporary, directory) {
		return provider.ErrInvalidTarget
	}
	if err := removeNativeStateTree(temporary, directory); err != nil {
		return err
	}
	if err := os.Mkdir(temporary, 0o700); err != nil {
		return fmt.Errorf("create Native mutable-state staging directory: %w", err)
	}
	cleanup := true
	defer func() {
		if cleanup {
			_ = removeNativeStateTree(temporary, directory)
		}
	}()
	if err := extractNativeStateArchive(temporary, artifact.Data); err != nil {
		return err
	}
	if err := syncNativeStateTree(temporary); err != nil {
		return err
	}
	if err := unix.Renameat2(unix.AT_FDCWD, temporary, unix.AT_FDCWD, path, unix.RENAME_NOREPLACE); err != nil {
		if !errors.Is(err, unix.EEXIST) {
			return fmt.Errorf("publish Native mutable-state directory: %w", err)
		}
		return verifyNativeBackupStatePath(path, artifact)
	}
	cleanup = false
	if err := syncNativeStateDirectory(directory); err != nil {
		return err
	}
	return verifyNativeBackupStatePath(path, artifact)
}

func extractNativeStateArchive(root string, data []byte) error {
	reader := tar.NewReader(bytes.NewReader(data))
	entries := 0
	for {
		header, err := reader.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return fmt.Errorf("decode Native mutable-state archive: %w", err)
		}
		entries++
		if entries > maximumNativeStateEntries || !validNativeStateArchiveName(header.Name) {
			return provider.ErrOwnershipConflict
		}
		target := filepath.Join(root, filepath.FromSlash(header.Name))
		if !pathWithin(strings.TrimSuffix(target, string(filepath.Separator)), root) {
			return provider.ErrOwnershipConflict
		}
		switch header.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(target, 0o700); err != nil {
				return fmt.Errorf("create Native mutable-state directory: %w", err)
			}
		case tar.TypeReg:
			if header.Size < 0 {
				return provider.ErrOwnershipConflict
			}
			if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
				return fmt.Errorf("create Native mutable-state parent directory: %w", err)
			}
			file, err := os.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_EXCL|unix.O_NOFOLLOW, 0o600)
			if err != nil {
				return fmt.Errorf("create Native mutable-state file: %w", err)
			}
			written, copyErr := io.CopyN(file, reader, header.Size)
			syncErr := file.Sync()
			closeErr := file.Close()
			if copyErr != nil || written != header.Size || syncErr != nil || closeErr != nil {
				return fmt.Errorf("write Native mutable-state file")
			}
		default:
			return fmt.Errorf("Native mutable-state archive contains an unsupported entry")
		}
	}
	if entries == 0 {
		return fmt.Errorf("Native mutable-state archive is empty")
	}
	return nil
}

func validNativeStateArchiveName(name string) bool {
	trimmed := strings.TrimSuffix(name, "/")
	clean := filepath.ToSlash(filepath.Clean(filepath.FromSlash(trimmed)))
	return trimmed != "" && !filepath.IsAbs(trimmed) && clean == trimmed && clean != "." && clean != ".." &&
		!strings.HasPrefix(clean, "../") && len(clean) <= 512
}

func nativeStateStagingPath(path string) string {
	return filepath.Join(filepath.Dir(path), "."+filepath.Base(path)+".restore")
}

// Files are synced during extraction; directory entries must also reach disk
// before publishing the restored tree, including entries below its root.
func syncNativeStateTree(path string) error {
	entries, err := os.ReadDir(path)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if entry.IsDir() {
			if err := syncNativeStateTree(filepath.Join(path, entry.Name())); err != nil {
				return err
			}
		}
	}
	return syncNativeStateDirectory(path)
}

func syncNativeStateDirectory(path string) error {
	directory, err := os.Open(path)
	if err != nil {
		return fmt.Errorf("open Native mutable-state directory for sync: %w", err)
	}
	err = directory.Sync()
	closeErr := directory.Close()
	if err != nil || closeErr != nil {
		return fmt.Errorf("sync Native mutable-state directory")
	}
	return nil
}

// nativeStatePathsAbsent includes dangling links as remaining state; it never
// follows them or treats an inspection failure as proof of removal.
func nativeStatePathsAbsent(paths []string) (bool, error) {
	for _, path := range paths {
		if _, err := os.Lstat(path); err == nil {
			return false, nil
		} else if !errors.Is(err, os.ErrNotExist) {
			return false, err
		}
	}
	return true, nil
}

func removeNativeStateTree(path, root string) error {
	if !pathWithin(path, root) {
		return provider.ErrOwnershipConflict
	}
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil || info.Mode()&os.ModeSymlink != 0 {
		return provider.ErrOwnershipConflict
	}
	if !info.IsDir() {
		return os.Remove(path)
	}
	entries, err := os.ReadDir(path)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		child := filepath.Join(path, entry.Name())
		childInfo, err := os.Lstat(child)
		if err != nil || childInfo.Mode()&os.ModeSymlink != 0 {
			return provider.ErrOwnershipConflict
		}
		if childInfo.IsDir() {
			if err := removeNativeStateTree(child, root); err != nil {
				return err
			}
			continue
		}
		if !childInfo.Mode().IsRegular() {
			return provider.ErrOwnershipConflict
		}
		if err := os.Remove(child); err != nil {
			return err
		}
	}
	return os.Remove(path)
}
