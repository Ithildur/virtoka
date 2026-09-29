package native

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"

	"github.com/Ithildur/virtoka/internal/contextio"
	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/node/hostexec"
	"github.com/Ithildur/virtoka/internal/node/imagecontent"
	"github.com/Ithildur/virtoka/internal/node/provider"
	"github.com/Ithildur/virtoka/internal/nodeproto"
	"golang.org/x/sys/unix"
)

const qemuImageExecutable = "/usr/bin/qemu-img"

const (
	qemuIOExecutable         = "/usr/bin/qemu-io"
	qualificationImageSize   = 32 << 20
	qualificationDiscardSize = 4 << 20
)

// nativeStorage owns canonical Native file objects and their platform namespace;
// libvirt owns only the VM runtime boundary.
type nativeStorage interface {
	Inspect(nodeproto.NativeStorageTarget) (nativeStorageInfo, error)
	Path(nodeproto.NativeStorageTarget, string) (string, error)
	Open(nodeproto.NativeStorageTarget, string, bool) (*os.File, error)
	Info(context.Context, nodeproto.NativeStorageTarget, string) (nativeStorageObject, error)
	Install(context.Context, nodeproto.NativeStorageTarget, string, io.Reader, uint64, bool) (nativeStorageObject, error)
	Create(context.Context, nodeproto.NativeStorageTarget, string, string, domain.Bytes) (nativeStorageObject, error)
	Clone(context.Context, nodeproto.NativeStorageTarget, string, string,
		nodeproto.NativeStorageTarget, string, string, domain.Bytes, domain.Bytes) (nativeStorageObject, error)
	Reconstruct(context.Context, []nativeStorageChainSource, nodeproto.NativeStorageTarget,
		string, string, domain.Bytes) (nativeStorageObject, error)
	Convert(context.Context, nodeproto.NativeStorageTarget, string, string, string, string, string,
		domain.Bytes) (nativeStorageObject, error)
	Compare(context.Context, nodeproto.NativeStorageTarget, string, string, string, string) error
	Write(nodeproto.NativeStorageTarget, string, io.Reader, uint64) error
	Replace(nodeproto.NativeStorageTarget, string, io.Reader, uint64) error
	Resize(context.Context, nodeproto.NativeStorageTarget, string, string, domain.Bytes) error
	Discard(context.Context, nodeproto.NativeStorageTarget, string, string) error
	Delete(nodeproto.NativeStorageTarget, string) error
}

type nativeStorageChainSource struct {
	Location nodeproto.NativeStorageTarget
	Object   string
	Format   string
	Capacity domain.Bytes
}

type nativeStorageInfo struct {
	Capacity  domain.Bytes
	Allocated domain.Bytes
	Available domain.Bytes
}

type nativeStorageObject struct {
	Path            string
	Format          string
	Capacity        domain.Bytes
	Allocated       domain.Bytes
	StoredSize      domain.Bytes
	Protected       bool
	BackingFilename string
	Bitmaps         []domain.VolumeBitmap
}

type localNativeStorage struct{}

// ProbeStorageLocation resolves and inspects one administrator-selected root.
// The resulting facts are revalidated by every later object operation.
func (driver *Driver) ProbeStorageLocation(ctx context.Context,
	request nodeproto.NativeStorageProbeRequest) (nodeproto.NativeStorageProbeResponse, error) {
	if request.Validate() != nil {
		return nodeproto.NativeStorageProbeResponse{}, provider.ErrInvalidTarget
	}
	if err := ctx.Err(); err != nil {
		return nodeproto.NativeStorageProbeResponse{}, err
	}
	resolved, err := filepath.EvalSymlinks(request.RootPath)
	if err != nil || !filepath.IsAbs(resolved) || filepath.Clean(resolved) != resolved || resolved == "/" {
		return nodeproto.NativeStorageProbeResponse{}, provider.ErrProviderUnavailable
	}
	mount, err := inspectLinuxMount(resolved)
	if err != nil || !supportedNativeStorageFilesystem(mount.Filesystem) {
		return nodeproto.NativeStorageProbeResponse{}, provider.ErrProviderUnavailable
	}
	target := nodeproto.NativeStorageTarget{LocationID: "location_probe",
		RootPath: resolved, MountIdentity: mount.Identity}
	info, err := driver.storage.Inspect(target)
	if err != nil {
		return nodeproto.NativeStorageProbeResponse{}, err
	}
	response := nodeproto.NativeStorageProbeResponse{RootPath: resolved,
		MountIdentity: mount.Identity, Filesystem: mount.Filesystem, Device: mount.Device,
		CapacityBytes: info.Capacity, UsedBytes: info.Allocated, AvailableBytes: info.Available,
		ObservedAt: driver.now().UTC()}
	if response.Validate() != nil {
		return nodeproto.NativeStorageProbeResponse{}, provider.ErrProviderUnavailable
	}
	return response, nil
}

func supportedNativeStorageFilesystem(filesystem string) bool {
	switch filesystem {
	case "ext4", "xfs", "btrfs", "zfs":
		return true
	default:
		return false
	}
}

// QualifyStorageLocation performs the bounded write test required before an
// administrator can activate a StorageLocation. It creates only random files
// owned by this run and removes them before returning.
func (driver *Driver) QualifyStorageLocation(ctx context.Context,
	request nodeproto.NativeStorageQualificationRequest) (nodeproto.NativeStorageQualificationResponse, error) {
	if request.Validate() != nil {
		return nodeproto.NativeStorageQualificationResponse{}, provider.ErrInvalidTarget
	}
	probe, err := driver.ProbeStorageLocation(ctx, nodeproto.NativeStorageProbeRequest{RootPath: request.RootPath})
	if err != nil {
		return nodeproto.NativeStorageQualificationResponse{}, err
	}
	target := nodeproto.NativeStorageTarget{LocationID: "location_qualification",
		RootPath: probe.RootPath, MountIdentity: probe.MountIdentity}
	qualification, err := driver.qualify(ctx, target)
	if err != nil {
		return nodeproto.NativeStorageQualificationResponse{}, err
	}
	qualification.QualifiedAt = driver.now().UTC()
	response := nodeproto.NativeStorageQualificationResponse{Probe: probe, Qualification: qualification}
	if response.Validate() != nil {
		return nodeproto.NativeStorageQualificationResponse{}, provider.ErrProviderUnavailable
	}
	return response, nil
}

func qualifyLocalStorage(ctx context.Context,
	target nodeproto.NativeStorageTarget) (domain.StorageQualification, error) {
	if err := hostexec.Check(qemuIOExecutable); err != nil {
		return domain.StorageQualification{}, err
	}
	directory, file, name, err := createStorageTemporary(target)
	if err != nil {
		return domain.StorageQualification{}, err
	}
	defer cleanupStorageTemporary(directory, file, name)
	if err := file.Truncate(qualificationImageSize); err != nil {
		return domain.StorageQualification{}, fmt.Errorf("prepare Native storage qualification file")
	}

	qualification := domain.StorageQualification{IOEngines: []string{"threads"}}
	if err := runStorageQEMUIO(ctx, file, "-f", "raw", "-t", "writeback", "-i", "threads",
		"-c", "write -f -P 0x5a 0 4096", "-c", "flush", "/proc/self/fd/3"); err != nil {
		return domain.StorageQualification{}, fmt.Errorf("Native storage lacks flush/FUA baseline")
	}
	qualification.Flush, qualification.FUA = true, true

	if runStorageQEMUIO(ctx, file, "-f", "raw", "-t", "none", "-i", "threads",
		"-c", "write -f -P 0x6b 4096 4096", "-c", "flush", "/proc/self/fd/3") == nil {
		qualification.DirectIO = true
		for _, engine := range []string{"native", "io_uring"} {
			if runStorageQEMUIO(ctx, file, "-f", "raw", "-t", "none", "-i", engine,
				"-c", "write -f -P 0x7c 8192 4096", "-c", "flush", "/proc/self/fd/3") == nil {
				qualification.IOEngines = append(qualification.IOEngines, engine)
			}
		}
	}
	slices.Sort(qualification.IOEngines)

	if info, statErr := file.Stat(); statErr == nil {
		if stat, ok := info.Sys().(*syscall.Stat_t); ok && stat.Blocks >= 0 {
			qualification.Sparse = uint64(stat.Blocks)*512 < qualificationImageSize
		}
	}
	if !qualification.Sparse {
		return domain.StorageQualification{}, fmt.Errorf("Native storage lacks sparse file support")
	}

	qualification.Discard = qualifyStorageDiscard(ctx, file)
	qualification.Reflink = qualifyStorageReflink(target, file)
	if err := file.Truncate(0); err != nil {
		return domain.StorageQualification{}, fmt.Errorf("reset Native storage qualification file")
	}
	if _, err := runStorageQEMUImage(ctx, []*os.File{file}, "create", "-f", "qcow2",
		"/proc/self/fd/3", fmt.Sprintf("%d", qualificationImageSize)); err == nil {
		if _, err = runStorageQEMUImage(ctx, []*os.File{file}, "bitmap", "--add", "-f", "qcow2",
			"/proc/self/fd/3", "virtoka-qualification"); err == nil {
			_, err = runStorageQEMUImage(ctx, []*os.File{file}, "bitmap", "--remove", "-f", "qcow2",
				"/proc/self/fd/3", "virtoka-qualification")
			qualification.PersistentBitmap = err == nil
		}
	}
	return qualification, nil
}

func qualifyStorageDiscard(ctx context.Context, file *os.File) bool {
	if runStorageQEMUIO(ctx, file, "-f", "raw", "-t", "writeback", "-i", "threads",
		"-c", fmt.Sprintf("write -P 0x4d %d %d", 1<<20, qualificationDiscardSize),
		"-c", "flush", "/proc/self/fd/3") != nil {
		return false
	}
	before, err := file.Stat()
	if err != nil {
		return false
	}
	if runStorageQEMUIO(ctx, file, "-f", "raw", "-t", "writeback", "-i", "threads",
		"-c", fmt.Sprintf("discard %d %d", 1<<20, qualificationDiscardSize),
		"-c", "flush", "/proc/self/fd/3") != nil {
		return false
	}
	after, err := file.Stat()
	if err != nil {
		return false
	}
	beforeStat, beforeOK := before.Sys().(*syscall.Stat_t)
	afterStat, afterOK := after.Sys().(*syscall.Stat_t)
	return beforeOK && afterOK && beforeStat.Blocks > afterStat.Blocks
}

func qualifyStorageReflink(target nodeproto.NativeStorageTarget, source *os.File) bool {
	directory, destination, name, err := createStorageTemporary(target)
	if err != nil {
		return false
	}
	defer cleanupStorageTemporary(directory, destination, name)
	return unix.IoctlFileClone(int(destination.Fd()), int(source.Fd())) == nil
}

func cleanupStorageTemporary(directory, file *os.File, name string) {
	_ = file.Close()
	_ = unix.Unlinkat(int(directory.Fd()), name, 0)
	_ = directory.Close()
}

func runStorageQEMUIO(ctx context.Context, file *os.File, arguments ...string) error {
	command := exec.CommandContext(ctx, qemuIOExecutable, arguments...)
	command.Env = []string{"PATH=/usr/sbin:/usr/bin:/sbin:/bin", "LANG=C.UTF-8", "LC_ALL=C.UTF-8"}
	command.ExtraFiles = []*os.File{file}
	var stdout, stderr bytes.Buffer
	command.Stdout, command.Stderr = &stdout, &stderr
	if err := command.Run(); err != nil || stdout.Len() > 64<<10 || stderr.Len() > 4<<10 {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return fmt.Errorf("qemu-io rejected Native storage qualification")
	}
	return nil
}

func (localNativeStorage) Inspect(target nodeproto.NativeStorageTarget) (nativeStorageInfo, error) {
	directory, err := openStorageRoot(target)
	if err != nil {
		return nativeStorageInfo{}, err
	}
	defer directory.Close()
	var stat unix.Statfs_t
	if err := unix.Fstatfs(int(directory.Fd()), &stat); err != nil || stat.Bsize <= 0 {
		return nativeStorageInfo{}, fmt.Errorf("inspect Native StorageLocation")
	}
	capacity, ok := storageBytes(stat.Blocks, uint64(stat.Bsize))
	if !ok {
		return nativeStorageInfo{}, fmt.Errorf("Native StorageLocation capacity overflows")
	}
	available, ok := storageBytes(stat.Bavail, uint64(stat.Bsize))
	if !ok || available > capacity {
		return nativeStorageInfo{}, fmt.Errorf("Native StorageLocation availability is invalid")
	}
	return nativeStorageInfo{Capacity: capacity, Allocated: capacity - available, Available: available}, nil
}

func storageBytes(blocks, blockSize uint64) (domain.Bytes, bool) {
	if blockSize == 0 || blocks > ^uint64(0)/blockSize {
		return 0, false
	}
	return domain.Bytes(blocks * blockSize), true
}

func (localNativeStorage) Path(target nodeproto.NativeStorageTarget, object string) (string, error) {
	file, err := openStorageObject(target, object, unix.O_RDONLY)
	if err != nil {
		return "", err
	}
	defer file.Close()
	return filepath.Join(target.RootPath, object), nil
}

func (localNativeStorage) Open(target nodeproto.NativeStorageTarget, object string, writable bool) (*os.File, error) {
	flags := unix.O_RDONLY
	if writable {
		flags = unix.O_RDWR
	}
	return openStorageObject(target, object, flags)
}

func (localNativeStorage) Info(ctx context.Context, target nodeproto.NativeStorageTarget,
	object string) (nativeStorageObject, error) {
	file, err := openStorageObject(target, object, unix.O_RDONLY)
	if err != nil {
		return nativeStorageObject{}, err
	}
	defer file.Close()
	stored, err := storageObjectInfo(ctx, file)
	if err != nil {
		return nativeStorageObject{}, err
	}
	stored.Path = filepath.Join(target.RootPath, filepath.FromSlash(object))
	return stored, nil
}

func (localNativeStorage) Install(ctx context.Context, target nodeproto.NativeStorageTarget, object string,
	source io.Reader, length uint64, readOnly bool) (nativeStorageObject, error) {
	if source == nil || length == 0 {
		return nativeStorageObject{}, provider.ErrInvalidTarget
	}
	directory, file, temporary, err := createStorageTemporary(target)
	if err != nil {
		return nativeStorageObject{}, err
	}
	defer directory.Close()
	defer func() {
		_ = file.Close()
		_ = unix.Unlinkat(int(directory.Fd()), temporary, 0)
	}()
	if _, err := contextio.CopyN(ctx, file, source, int64(length)); err != nil {
		return nativeStorageObject{}, fmt.Errorf("write Native storage object: %w", err)
	}
	var extra [1]byte
	if read, readErr := source.Read(extra[:]); readErr != io.EOF || read != 0 {
		return nativeStorageObject{}, fmt.Errorf("Native storage object exceeds manifest")
	}
	mode := os.FileMode(0o600)
	if readOnly {
		mode = 0o444
	}
	if err := file.Chmod(mode); err != nil {
		return nativeStorageObject{}, fmt.Errorf("set Native storage object mode: %w", err)
	}
	if err := commitStorageTemporary(directory, file, temporary, object); err != nil {
		return nativeStorageObject{}, err
	}
	return nativeStorageObject{Path: filepath.Join(target.RootPath, object), StoredSize: domain.Bytes(length)}, nil
}

func (localNativeStorage) Create(ctx context.Context, target nodeproto.NativeStorageTarget,
	object, format string, size domain.Bytes) (nativeStorageObject, error) {
	if size == 0 || (format != "qcow2" && format != "raw" && format != "iso") {
		return nativeStorageObject{}, provider.ErrInvalidTarget
	}
	directory, file, temporary, err := createStorageTemporary(target)
	if err != nil {
		return nativeStorageObject{}, err
	}
	defer directory.Close()
	defer func() {
		_ = file.Close()
		_ = unix.Unlinkat(int(directory.Fd()), temporary, 0)
	}()
	if format == "qcow2" {
		if _, err := runStorageQEMUImage(ctx, []*os.File{file}, "create", "-f", "qcow2",
			"/proc/self/fd/3", fmt.Sprintf("%d", size)); err != nil {
			return nativeStorageObject{}, err
		}
	} else if err := file.Truncate(int64(size)); err != nil {
		return nativeStorageObject{}, fmt.Errorf("allocate Native raw object")
	}
	if err := commitStorageTemporary(directory, file, temporary, object); err != nil {
		return nativeStorageObject{}, err
	}
	return localNativeStorage{}.Info(ctx, target, object)
}

func (localNativeStorage) Clone(ctx context.Context, sourceTarget nodeproto.NativeStorageTarget,
	sourceObject, sourceFormat string, target nodeproto.NativeStorageTarget, object, format string,
	size, rateLimitBPS domain.Bytes) (nativeStorageObject, error) {
	if (sourceFormat != "qcow2" && sourceFormat != "raw") ||
		(format != "qcow2" && format != "raw") || size == 0 {
		return nativeStorageObject{}, provider.ErrInvalidTarget
	}
	source, err := openStorageObject(sourceTarget, sourceObject, unix.O_RDONLY)
	if err != nil {
		return nativeStorageObject{}, err
	}
	defer source.Close()
	directory, destination, temporary, err := createStorageTemporary(target)
	if err != nil {
		return nativeStorageObject{}, err
	}
	defer directory.Close()
	defer func() {
		_ = destination.Close()
		_ = unix.Unlinkat(int(directory.Fd()), temporary, 0)
	}()
	arguments := []string{"convert", "-f", sourceFormat, "-O", format}
	if rateLimitBPS != 0 {
		arguments = append(arguments, "-r", fmt.Sprintf("%d", rateLimitBPS))
	}
	arguments = append(arguments, "/proc/self/fd/3", "/proc/self/fd/4")
	if _, err := runStorageQEMUImage(ctx, []*os.File{source, destination}, arguments...); err != nil {
		return nativeStorageObject{}, err
	}
	info, err := storageObjectInfo(ctx, destination)
	if err != nil || info.Capacity > size {
		return nativeStorageObject{}, provider.ErrInvalidTarget
	}
	if info.Capacity < size {
		if _, err := runStorageQEMUImage(ctx, []*os.File{destination}, "resize", "-f", format,
			"/proc/self/fd/3", fmt.Sprintf("%d", size)); err != nil {
			return nativeStorageObject{}, err
		}
	}
	if err := commitStorageTemporary(directory, destination, temporary, object); err != nil {
		return nativeStorageObject{}, err
	}
	return localNativeStorage{}.Info(ctx, target, object)
}

// Reconstruct links verified incremental qcow2 members only inside the
// operation workspace, then converts the top image into one independent
// destination object. The persistent VM images and repository objects are
// never rebased or modified.
func (localNativeStorage) Reconstruct(ctx context.Context, sources []nativeStorageChainSource,
	target nodeproto.NativeStorageTarget, object, format string,
	size domain.Bytes) (nativeStorageObject, error) {
	if len(sources) < 2 || len(sources) > domain.MaximumBackupChainDepth+1 ||
		(format != "qcow2" && format != "raw") || size == 0 {
		return nativeStorageObject{}, provider.ErrInvalidTarget
	}
	files := make([]*os.File, 0, len(sources)+1)
	defer func() {
		for _, file := range files {
			_ = file.Close()
		}
	}()
	for _, source := range sources {
		if source.Format != "qcow2" || source.Capacity != size {
			return nativeStorageObject{}, provider.ErrInvalidTarget
		}
		file, err := openStorageObject(source.Location, source.Object, unix.O_RDWR)
		if err != nil {
			return nativeStorageObject{}, err
		}
		info, err := storageObjectInfo(ctx, file)
		if err != nil || info.Format != "qcow2" || info.Capacity != size || info.BackingFilename != "" {
			_ = file.Close()
			return nativeStorageObject{}, provider.ErrConfigChanged
		}
		files = append(files, file)
	}
	for index := 1; index < len(sources); index++ {
		backingFD := 3 + index - 1
		memberFD := 3 + index
		if _, err := runStorageQEMUImage(ctx, files, "rebase", "-u", "-f", "qcow2", "-F", "qcow2",
			"-b", fmt.Sprintf("/proc/self/fd/%d", backingFD),
			fmt.Sprintf("/proc/self/fd/%d", memberFD)); err != nil {
			return nativeStorageObject{}, err
		}
		if err := files[index].Sync(); err != nil {
			return nativeStorageObject{}, fmt.Errorf("sync Native Backup chain member")
		}
	}
	directory, destination, temporary, err := createStorageTemporary(target)
	if err != nil {
		return nativeStorageObject{}, err
	}
	defer directory.Close()
	committed := false
	defer func() {
		_ = destination.Close()
		if !committed {
			_ = unix.Unlinkat(int(directory.Fd()), temporary, 0)
		}
	}()
	files = append(files, destination)
	topFD := 3 + len(sources) - 1
	destinationFD := 3 + len(sources)
	if _, err := runStorageQEMUImage(ctx, files, "convert", "-f", "qcow2", "-O", format,
		fmt.Sprintf("/proc/self/fd/%d", topFD), fmt.Sprintf("/proc/self/fd/%d", destinationFD)); err != nil {
		return nativeStorageObject{}, err
	}
	info, err := storageObjectInfo(ctx, destination)
	if err != nil || info.Format != format || info.Capacity != size || info.BackingFilename != "" {
		return nativeStorageObject{}, provider.ErrConfigChanged
	}
	if err := commitStorageTemporary(directory, destination, temporary, object); err != nil {
		return nativeStorageObject{}, err
	}
	committed = true
	return localNativeStorage{}.Info(ctx, target, object)
}

// Convert creates one operation-named temporary object, proves logical byte
// equality, and only then publishes the target name. Source and target stay on
// the same pinned StorageLocation so the final rename is filesystem-atomic.
func (localNativeStorage) Convert(ctx context.Context, target nodeproto.NativeStorageTarget,
	sourceObject, sourceFormat, temporary, object, format string,
	size domain.Bytes) (nativeStorageObject, error) {
	if target.Validate() != nil || sourceObject == object || sourceObject == temporary || object == temporary ||
		!validNativeStorageObjectPath(sourceObject) || !nativeMediaObjectPattern.MatchString(object) ||
		!validNativeStorageObjectPath(temporary) || strings.Contains(temporary, "/") ||
		!strings.HasPrefix(temporary, ".virtoka-normalize-") ||
		(sourceFormat != "qcow2" && sourceFormat != "raw") ||
		(format != "qcow2" && format != "raw") || sourceFormat == format || size == 0 {
		return nativeStorageObject{}, provider.ErrInvalidTarget
	}
	source, err := openStorageObject(target, sourceObject, unix.O_RDONLY)
	if err != nil {
		return nativeStorageObject{}, err
	}
	defer source.Close()
	sourceInfo, err := storageObjectInfo(ctx, source)
	if err != nil || sourceInfo.Format != sourceFormat || sourceInfo.Capacity != size ||
		sourceInfo.BackingFilename != "" || len(sourceInfo.Bitmaps) != 0 {
		return nativeStorageObject{}, provider.ErrConfigChanged
	}
	directory, err := openStorageRoot(target)
	if err != nil {
		return nativeStorageObject{}, err
	}
	defer directory.Close()
	descriptor, err := unix.Openat(int(directory.Fd()), temporary,
		unix.O_RDWR|unix.O_CREAT|unix.O_EXCL|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0o600)
	if errors.Is(err, unix.EEXIST) {
		return nativeStorageObject{}, provider.ErrOwnershipConflict
	}
	if err != nil {
		return nativeStorageObject{}, err
	}
	destination := os.NewFile(uintptr(descriptor), temporary)
	if destination == nil {
		_ = unix.Close(descriptor)
		_ = unix.Unlinkat(int(directory.Fd()), temporary, 0)
		return nativeStorageObject{}, fmt.Errorf("create Native normalization target")
	}
	committed := false
	defer func() {
		_ = destination.Close()
		if !committed {
			_ = unix.Unlinkat(int(directory.Fd()), temporary, 0)
		}
	}()
	if _, err := runStorageQEMUImage(ctx, []*os.File{source, destination}, "convert",
		"-f", sourceFormat, "-O", format, "/proc/self/fd/3", "/proc/self/fd/4"); err != nil {
		return nativeStorageObject{}, err
	}
	converted, err := storageObjectInfo(ctx, destination)
	if err != nil || converted.Format != format || converted.Capacity != size ||
		converted.BackingFilename != "" || len(converted.Bitmaps) != 0 {
		return nativeStorageObject{}, provider.ErrConfigChanged
	}
	if err := compareStorageFiles(ctx, source, sourceFormat, destination, format); err != nil {
		return nativeStorageObject{}, err
	}
	if err := commitStorageTemporary(directory, destination, temporary, object); err != nil {
		return nativeStorageObject{}, err
	}
	committed = true
	return localNativeStorage{}.Info(ctx, target, object)
}

func (localNativeStorage) Compare(ctx context.Context, target nodeproto.NativeStorageTarget,
	sourceObject, sourceFormat, object, format string) error {
	if target.Validate() != nil || sourceObject == object ||
		(sourceFormat != "qcow2" && sourceFormat != "raw") ||
		(format != "qcow2" && format != "raw") {
		return provider.ErrInvalidTarget
	}
	source, err := openStorageObject(target, sourceObject, unix.O_RDONLY)
	if err != nil {
		return err
	}
	defer source.Close()
	destination, err := openStorageObject(target, object, unix.O_RDONLY)
	if err != nil {
		return err
	}
	defer destination.Close()
	return compareStorageFiles(ctx, source, sourceFormat, destination, format)
}

func compareStorageFiles(ctx context.Context, source *os.File, sourceFormat string,
	destination *os.File, format string) error {
	if _, err := runStorageQEMUImage(ctx, []*os.File{source, destination}, "compare", "-f", sourceFormat,
		"-F", format, "/proc/self/fd/3", "/proc/self/fd/4"); err != nil {
		return fmt.Errorf("converted Native storage content differs: %w", err)
	}
	return nil
}

func (localNativeStorage) Write(target nodeproto.NativeStorageTarget, object string,
	source io.Reader, length uint64) error {
	if source == nil || length == 0 {
		return provider.ErrInvalidTarget
	}
	file, err := openStorageObject(target, object, unix.O_RDWR)
	if err != nil {
		return err
	}
	defer file.Close()
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return err
	}
	written, err := io.CopyN(file, source, int64(length))
	if err != nil || written != int64(length) {
		return fmt.Errorf("write Native storage object")
	}
	return file.Sync()
}

// Replace publishes a complete new immutable object over one existing managed
// object with a same-filesystem rename. Readers see either complete revision;
// a short write or crash before rename leaves the old seed intact.
func (localNativeStorage) Replace(target nodeproto.NativeStorageTarget, object string,
	source io.Reader, length uint64) error {
	if source == nil || length == 0 || !nativeMediaObjectPattern.MatchString(object) || strings.Contains(object, "/") {
		return provider.ErrInvalidTarget
	}
	directory, temporaryFile, temporary, err := createStorageTemporary(target)
	if err != nil {
		return err
	}
	defer directory.Close()
	committed := false
	defer func() {
		_ = temporaryFile.Close()
		if !committed {
			_ = unix.Unlinkat(int(directory.Fd()), temporary, 0)
		}
	}()
	parent, name, err := openStorageObjectParentAt(directory, object)
	if err != nil {
		return err
	}
	defer parent.Close()
	current, err := openStorageObjectAt(parent, name, unix.O_RDONLY)
	if err != nil {
		return err
	}
	var opened unix.Stat_t
	if err := unix.Fstat(int(current.Fd()), &opened); err != nil {
		_ = current.Close()
		return err
	}
	info, err := current.Stat()
	closeErr := current.Close()
	if err != nil || closeErr != nil || !info.Mode().IsRegular() || info.Size() <= 0 || length > uint64(info.Size()) {
		return provider.ErrConfigChanged
	}
	if err := temporaryFile.Truncate(info.Size()); err != nil {
		return fmt.Errorf("allocate replacement Native storage object")
	}
	if _, err := temporaryFile.Seek(0, io.SeekStart); err != nil {
		return err
	}
	written, err := io.CopyN(temporaryFile, source, int64(length))
	if err != nil || written != int64(length) {
		return fmt.Errorf("write replacement Native storage object")
	}
	var extra [1]byte
	if read, readErr := source.Read(extra[:]); readErr != io.EOF || read != 0 {
		return fmt.Errorf("replacement Native storage object exceeds manifest")
	}
	if err := temporaryFile.Chmod(info.Mode().Perm()); err != nil || temporaryFile.Sync() != nil {
		return fmt.Errorf("sync replacement Native storage object")
	}
	var latest unix.Stat_t
	if err := unix.Fstatat(int(parent.Fd()), name, &latest, unix.AT_SYMLINK_NOFOLLOW); err != nil ||
		opened.Dev != latest.Dev || opened.Ino != latest.Ino || latest.Mode&unix.S_IFMT != unix.S_IFREG {
		return provider.ErrOwnershipConflict
	}
	if err := unix.Renameat2(int(directory.Fd()), temporary, int(parent.Fd()), name, 0); err != nil {
		return err
	}
	committed = true
	if err := parent.Sync(); err != nil {
		return err
	}
	return directory.Sync()
}

func (localNativeStorage) Resize(ctx context.Context, target nodeproto.NativeStorageTarget,
	object, format string, size domain.Bytes) error {
	if size == 0 || (format != "qcow2" && format != "raw") {
		return provider.ErrInvalidTarget
	}
	file, err := openStorageObject(target, object, unix.O_RDWR)
	if err != nil {
		return err
	}
	defer file.Close()
	current, err := storageObjectInfo(ctx, file)
	if err != nil || current.Format != format || current.Capacity > size {
		return provider.ErrConfigChanged
	}
	if current.Capacity == size {
		return nil
	}
	if _, err := runStorageQEMUImage(ctx, []*os.File{file}, "resize", "-f", format,
		"/proc/self/fd/3", fmt.Sprintf("%d", size)); err != nil {
		return err
	}
	return file.Sync()
}

func (localNativeStorage) Discard(ctx context.Context, target nodeproto.NativeStorageTarget,
	object, format string) error {
	if format != "qcow2" && format != "raw" {
		return provider.ErrInvalidTarget
	}
	file, err := openStorageObject(target, object, unix.O_RDWR)
	if err != nil {
		return err
	}
	defer file.Close()
	info, err := storageObjectInfo(ctx, file)
	if err != nil || info.Format != format || info.Capacity == 0 {
		return provider.ErrConfigChanged
	}
	if err := runStorageQEMUIO(ctx, file, "-f", format, "-t", "writeback", "-i", "threads",
		"-c", fmt.Sprintf("discard 0 %d", info.Capacity), "-c", "flush", "/proc/self/fd/3"); err != nil {
		return err
	}
	return file.Sync()
}

func (localNativeStorage) Delete(target nodeproto.NativeStorageTarget, object string) error {
	// Unlink is the only contract here. It releases the platform object but
	// does not claim physical overwrite or cryptographic erasure.
	directory, err := openStorageRoot(target)
	if err != nil {
		return err
	}
	defer directory.Close()
	file, err := openStorageObjectAt(directory, object, unix.O_RDONLY)
	if err != nil {
		return err
	}
	var opened unix.Stat_t
	if err := unix.Fstat(int(file.Fd()), &opened); err != nil {
		_ = file.Close()
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	parent, name, err := openStorageObjectParentAt(directory, object)
	if err != nil {
		return err
	}
	defer parent.Close()
	var current unix.Stat_t
	if err := unix.Fstatat(int(parent.Fd()), name, &current, unix.AT_SYMLINK_NOFOLLOW); err != nil {
		return err
	}
	if opened.Dev != current.Dev || opened.Ino != current.Ino || current.Mode&unix.S_IFMT != unix.S_IFREG {
		return provider.ErrOwnershipConflict
	}
	if err := unix.Unlinkat(int(parent.Fd()), name, 0); err != nil {
		return err
	}
	return parent.Sync()
}

func openStorageRoot(target nodeproto.NativeStorageTarget) (*os.File, error) {
	if target.Validate() != nil {
		return nil, provider.ErrInvalidTarget
	}
	resolved, err := filepath.EvalSymlinks(target.RootPath)
	if err != nil || resolved != target.RootPath {
		return nil, provider.ErrProviderUnavailable
	}
	identity, err := linuxMountIdentity(resolved)
	if err != nil || identity != target.MountIdentity {
		return nil, provider.ErrProviderUnavailable
	}
	descriptor, err := unix.Open(resolved, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0)
	if err != nil {
		return nil, provider.ErrProviderUnavailable
	}
	directory := os.NewFile(uintptr(descriptor), "native-storage-root")
	if directory == nil {
		_ = unix.Close(descriptor)
		return nil, provider.ErrProviderUnavailable
	}
	if !trustedStorageDirectory(directory) {
		_ = directory.Close()
		return nil, provider.ErrProviderUnavailable
	}
	return directory, nil
}

func trustedStorageDirectory(directory *os.File) bool {
	info, err := directory.Stat()
	stat, ok := infoSyscall(info)
	return err == nil && ok && info.IsDir() && stat.Uid == 0 && info.Mode().Perm()&0o022 == 0
}

func infoSyscall(info os.FileInfo) (*syscall.Stat_t, bool) {
	if info == nil {
		return nil, false
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	return stat, ok
}

func openStorageObject(target nodeproto.NativeStorageTarget, object string, flags int) (*os.File, error) {
	directory, err := openStorageRoot(target)
	if err != nil {
		return nil, err
	}
	defer directory.Close()
	return openStorageObjectAt(directory, object, flags)
}

func openStorageObjectAt(directory *os.File, object string, flags int) (*os.File, error) {
	parent, name, err := openStorageObjectParentAt(directory, object)
	if err != nil {
		return nil, err
	}
	defer parent.Close()
	descriptor, err := unix.Openat2(int(parent.Fd()), name, &unix.OpenHow{
		Flags: uint64(flags | unix.O_CLOEXEC | unix.O_NOFOLLOW),
		Resolve: unix.RESOLVE_BENEATH | unix.RESOLVE_NO_MAGICLINKS |
			unix.RESOLVE_NO_SYMLINKS | unix.RESOLVE_NO_XDEV,
	})
	if err != nil {
		return nil, err
	}
	file := os.NewFile(uintptr(descriptor), object)
	if file == nil {
		_ = unix.Close(descriptor)
		return nil, fmt.Errorf("open Native storage object")
	}
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		_ = file.Close()
		return nil, provider.ErrOwnershipConflict
	}
	return file, nil
}

// openStorageObjectParentAt walks each relative directory under the pinned
// StorageLocation. Each directory is root-owned and not group/world writable,
// so later object operations cannot be redirected by an untrusted rename.
func openStorageObjectParentAt(directory *os.File, object string) (*os.File, string, error) {
	if !validNativeStorageObjectPath(object) {
		return nil, "", provider.ErrInvalidTarget
	}
	parts := strings.Split(object, "/")
	currentDescriptor, err := unix.Dup(int(directory.Fd()))
	if err != nil {
		return nil, "", err
	}
	unix.CloseOnExec(currentDescriptor)
	current := os.NewFile(uintptr(currentDescriptor), "native-storage-object-parent")
	if current == nil {
		_ = unix.Close(currentDescriptor)
		return nil, "", fmt.Errorf("open Native storage object parent")
	}
	for _, part := range parts[:len(parts)-1] {
		descriptor, openErr := unix.Openat2(int(current.Fd()), part, &unix.OpenHow{
			Flags: uint64(unix.O_RDONLY | unix.O_DIRECTORY | unix.O_CLOEXEC | unix.O_NOFOLLOW),
			Resolve: unix.RESOLVE_BENEATH | unix.RESOLVE_NO_MAGICLINKS |
				unix.RESOLVE_NO_SYMLINKS | unix.RESOLVE_NO_XDEV,
		})
		if openErr != nil {
			_ = current.Close()
			return nil, "", openErr
		}
		next := os.NewFile(uintptr(descriptor), "native-storage-object-parent")
		if next == nil {
			_ = unix.Close(descriptor)
			_ = current.Close()
			return nil, "", fmt.Errorf("open Native storage object parent")
		}
		if !trustedStorageDirectory(next) {
			_ = next.Close()
			_ = current.Close()
			return nil, "", provider.ErrOwnershipConflict
		}
		_ = current.Close()
		current = next
	}
	return current, parts[len(parts)-1], nil
}

func createStorageTemporary(target nodeproto.NativeStorageTarget) (*os.File, *os.File, string, error) {
	directory, err := openStorageRoot(target)
	if err != nil {
		return nil, nil, "", err
	}
	name := ".virtoka-object-" + rand.Text()
	descriptor, err := unix.Openat(int(directory.Fd()), name,
		unix.O_RDWR|unix.O_CREAT|unix.O_EXCL|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0o600)
	if err != nil {
		_ = directory.Close()
		return nil, nil, "", err
	}
	return directory, os.NewFile(uintptr(descriptor), name), name, nil
}

func commitStorageTemporary(directory, file *os.File, temporary, object string) error {
	parent, name, err := openStorageObjectParentAt(directory, object)
	if err != nil {
		return err
	}
	defer parent.Close()
	if err := file.Sync(); err != nil {
		return err
	}
	if err := unix.Renameat2(int(directory.Fd()), temporary, int(parent.Fd()), name, unix.RENAME_NOREPLACE); err != nil {
		if errors.Is(err, unix.EEXIST) {
			return provider.ErrOwnershipConflict
		}
		return err
	}
	return parent.Sync()
}

func storageObjectInfo(ctx context.Context, file *os.File) (nativeStorageObject, error) {
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return nativeStorageObject{}, err
	}
	output, err := runStorageQEMUImage(ctx, []*os.File{file}, "info", "--output=json", "--force-share", "/proc/self/fd/3")
	if err != nil {
		return nativeStorageObject{}, err
	}
	var document struct {
		Format          string `json:"format"`
		VirtualSize     uint64 `json:"virtual-size"`
		BackingFilename string `json:"backing-filename"`
		FormatSpecific  struct {
			Data struct {
				Bitmaps []struct {
					Name        string   `json:"name"`
					Granularity uint64   `json:"granularity"`
					Flags       []string `json:"flags"`
				} `json:"bitmaps"`
			} `json:"data"`
		} `json:"format-specific"`
	}
	if json.Unmarshal(output, &document) != nil || document.VirtualSize == 0 ||
		(document.Format != "qcow2" && document.Format != "raw") ||
		len(document.BackingFilename) > 4096 || strings.ContainsAny(document.BackingFilename, "\x00\r\n") {
		return nativeStorageObject{}, provider.ErrOwnershipConflict
	}
	info, err := file.Stat()
	if err != nil {
		return nativeStorageObject{}, err
	}
	allocated := domain.Bytes(info.Size())
	if stat, ok := info.Sys().(*syscall.Stat_t); ok && stat.Blocks >= 0 && uint64(stat.Blocks) <= ^uint64(0)/512 {
		allocated = domain.Bytes(uint64(stat.Blocks) * 512)
	}
	bitmaps := make([]domain.VolumeBitmap, 0, len(document.FormatSpecific.Data.Bitmaps))
	for _, raw := range document.FormatSpecific.Data.Bitmaps {
		flags := slices.Clone(raw.Flags)
		slices.Sort(flags)
		bitmap := domain.VolumeBitmap{Name: raw.Name, Granularity: raw.Granularity, Flags: flags}
		bitmaps = append(bitmaps, bitmap)
	}
	slices.SortFunc(bitmaps, func(left, right domain.VolumeBitmap) int {
		return strings.Compare(left.Name, right.Name)
	})
	probe := domain.Volume{Storage: domain.StorageRef{LocationID: "storage_probe"},
		SourceKind: domain.VolumeSourceFile, ObjectPath: "storage-probe.qcow2", Format: document.Format,
		SizeBytes: domain.Bytes(document.VirtualSize), AllocatedBytes: allocated,
		BackingState: domain.VolumeBackingNone, Bitmaps: bitmaps}
	if probe.ValidateObjectFacts() != nil {
		return nativeStorageObject{}, provider.ErrOwnershipConflict
	}
	return nativeStorageObject{Format: document.Format, Capacity: domain.Bytes(document.VirtualSize),
		Allocated: allocated, StoredSize: domain.Bytes(info.Size()),
		Protected:       info.Mode().Perm()&0o022 == 0,
		BackingFilename: document.BackingFilename, Bitmaps: bitmaps}, nil
}

// nativeDiskAllocation reads the kernel allocation fact used by frequent
// metrics polling. Image format and virtual capacity belong to lower-frequency
// inventory; spawning qemu-img per disk on every sample is unnecessary load.
func nativeDiskAllocation(path string) (domain.Bytes, error) {
	if !validManagedPath(path) || filepath.Clean(path) != path {
		return 0, provider.ErrOwnershipConflict
	}
	file, err := os.OpenFile(path, os.O_RDONLY|unix.O_NOFOLLOW, 0)
	if err != nil {
		return 0, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return 0, provider.ErrOwnershipConflict
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok || stat.Blocks < 0 || uint64(stat.Blocks) > ^uint64(0)/512 {
		return 0, provider.ErrOwnershipConflict
	}
	return domain.Bytes(uint64(stat.Blocks) * 512), nil
}

func runStorageQEMUImage(ctx context.Context, files []*os.File, arguments ...string) ([]byte, error) {
	if err := imagecontent.ValidateExecutable(); err != nil {
		return nil, err
	}
	command := exec.CommandContext(ctx, qemuImageExecutable, arguments...)
	command.Env = []string{"PATH=/usr/sbin:/usr/bin:/sbin:/bin", "LANG=C.UTF-8", "LC_ALL=C.UTF-8"}
	command.ExtraFiles = files
	var stdout bytes.Buffer
	var stderr bytes.Buffer
	command.Stdout = &stdout
	command.Stderr = &stderr
	if err := command.Run(); err != nil || stdout.Len() > 64<<10 || stderr.Len() > 4<<10 {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, fmt.Errorf("qemu-img rejected Native storage operation")
	}
	return stdout.Bytes(), nil
}
