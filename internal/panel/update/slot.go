package update

import (
	"archive/tar"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"

	"github.com/Ithildur/virtoka/internal/release"
)

var slotNamePattern = regexp.MustCompile(`^[0-9a-f]{64}(-repair-[1-9][0-9]*)?$`)

func (controller *Controller) prepareSlot(bundleRoot string, signed release.SignedManifest) (string, error) {
	name := strings.TrimPrefix(signed.Digest, "sha256:")
	if !slotNamePattern.MatchString(name) {
		return "", errors.New("candidate slot identity is invalid")
	}
	destination := filepath.Join(controller.config.SlotsRoot, name)
	if !within(controller.config.SlotsRoot, destination) {
		return "", errors.New("candidate slot escapes the release root")
	}
	if info, err := os.Lstat(destination); err == nil {
		if info.IsDir() && info.Mode()&os.ModeSymlink == 0 && controller.slotComplete(destination, signed) == nil {
			return destination, nil
		}
		return "", errors.New("candidate slot already exists with different content")
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	temporary := destination + ".preparing"
	if err := removePreparing(controller.config.SlotsRoot, temporary); err != nil {
		return "", err
	}
	if err := os.Mkdir(temporary, 0o755); err != nil {
		return "", err
	}
	if err := os.Chmod(temporary, 0o755); err != nil {
		return "", err
	}
	committed := false
	defer func() {
		if !committed {
			_ = os.RemoveAll(temporary)
		}
	}()
	if err := copyBundle(bundleRoot, filepath.Join(temporary, "release"), signed.Manifest); err != nil {
		return "", err
	}
	panel, web, err := panelArtifacts(signed.Manifest)
	if err != nil {
		return "", err
	}
	if err := copyFile(release.ArtifactPath(bundleRoot, panel), filepath.Join(temporary, "panel"), 0o755); err != nil {
		return "", err
	}
	if err := extractWeb(release.ArtifactPath(bundleRoot, web), filepath.Join(temporary, "web")); err != nil {
		return "", err
	}
	if err := syncTree(temporary); err != nil {
		return "", err
	}
	if err := os.Rename(temporary, destination); err != nil {
		return "", err
	}
	if err := syncDirectory(controller.config.SlotsRoot); err != nil {
		return "", err
	}
	committed = true
	if err := controller.slotComplete(destination, signed); err != nil {
		return "", err
	}
	return destination, nil
}

func panelArtifacts(manifest release.Manifest) (release.Artifact, release.Artifact, error) {
	var panel, web release.Artifact
	for _, artifact := range manifest.Artifacts {
		switch {
		case artifact.Kind == release.ArtifactPanel && artifact.OS == runtime.GOOS && artifact.Architecture == runtime.GOARCH:
			panel = artifact
		case artifact.Kind == release.ArtifactWeb:
			web = artifact
		}
	}
	if panel.ID == "" || web.ID == "" {
		return release.Artifact{}, release.Artifact{}, errors.New("release has no Panel or Web artifact for this host")
	}
	return panel, web, nil
}

func copyBundle(source, destination string, manifest release.Manifest) error {
	if err := os.Mkdir(destination, 0o755); err != nil {
		return err
	}
	if err := os.Chmod(destination, 0o755); err != nil {
		return err
	}
	if err := os.Mkdir(filepath.Join(destination, "artifacts"), 0o755); err != nil {
		return err
	}
	if err := os.Chmod(filepath.Join(destination, "artifacts"), 0o755); err != nil {
		return err
	}
	for _, name := range []string{"manifest.json", "manifest.sig", "release-trust.pem"} {
		if err := copyFile(filepath.Join(source, name), filepath.Join(destination, name), 0o644); err != nil {
			return err
		}
	}
	for _, artifact := range manifest.Artifacts {
		mode := os.FileMode(0o644)
		if artifact.Kind == release.ArtifactPanel || artifact.Kind == release.ArtifactNode ||
			artifact.Kind == release.ArtifactInstaller || artifact.Kind == release.ArtifactPanelInstaller {
			mode = 0o755
		}
		if err := copyFile(release.ArtifactPath(source, artifact), release.ArtifactPath(destination, artifact), mode); err != nil {
			return err
		}
	}
	return release.VerifyBundle(destination, manifest)
}

func copyFile(source, destination string, mode os.FileMode) (returnErr error) {
	input, err := os.Open(source)
	if err != nil {
		return err
	}
	defer func() { returnErr = errors.Join(returnErr, input.Close()) }()
	info, err := input.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return fmt.Errorf("source is not a regular file: %s", source)
	}
	output, err := os.OpenFile(destination, os.O_CREATE|os.O_EXCL|os.O_WRONLY, mode)
	if err != nil {
		return err
	}
	committed := false
	defer func() {
		returnErr = errors.Join(returnErr, output.Close())
		if !committed {
			_ = os.Remove(destination)
		}
	}()
	written, err := io.Copy(output, input)
	if err != nil || written != info.Size() {
		return errors.Join(err, fmt.Errorf("copy %s", source))
	}
	if err := output.Chmod(mode); err != nil {
		return err
	}
	if err := output.Sync(); err != nil {
		return err
	}
	committed = true
	return nil
}

func extractWeb(archivePath, destination string) (returnErr error) {
	archive, err := os.Open(archivePath)
	if err != nil {
		return err
	}
	defer func() { returnErr = errors.Join(returnErr, archive.Close()) }()
	if err := os.Mkdir(destination, 0o755); err != nil {
		return err
	}
	if err := os.Chmod(destination, 0o755); err != nil {
		return err
	}
	reader := tar.NewReader(archive)
	entries := 0
	for {
		header, err := reader.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return err
		}
		entries++
		if entries > 100_000 || header.Size < 0 || header.Size > 1<<30 {
			return errors.New("Web archive exceeds extraction limits")
		}
		cleaned := path.Clean(strings.TrimPrefix(header.Name, "./"))
		if cleaned == "." {
			continue
		}
		if path.IsAbs(cleaned) || cleaned == ".." || strings.HasPrefix(cleaned, "../") {
			return fmt.Errorf("Web archive contains unsafe path %q", header.Name)
		}
		target := filepath.Join(destination, filepath.FromSlash(cleaned))
		if !within(destination, target) {
			return fmt.Errorf("Web archive path escapes destination: %q", header.Name)
		}
		switch header.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(target, 0o755); err != nil {
				return err
			}
		case tar.TypeReg, tar.TypeRegA:
			if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
				return err
			}
			file, err := os.OpenFile(target, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
			if err != nil {
				return err
			}
			written, copyErr := io.CopyN(file, reader, header.Size)
			closeErr := file.Close()
			if copyErr != nil || closeErr != nil || written != header.Size {
				return errors.Join(copyErr, closeErr, fmt.Errorf("extract Web path %q", header.Name))
			}
		default:
			return fmt.Errorf("Web archive contains unsupported entry %q", header.Name)
		}
	}
	if err := filepath.WalkDir(destination, func(path string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.Type()&os.ModeSymlink != 0 {
			return errors.New("Web extraction produced a symbolic link")
		}
		mode := os.FileMode(0o644)
		if entry.IsDir() {
			mode = 0o755
		} else if !entry.Type().IsRegular() {
			return errors.New("Web extraction produced an unsupported filesystem object")
		}
		return os.Chmod(path, mode)
	}); err != nil {
		return err
	}
	info, err := os.Lstat(filepath.Join(destination, "index.html"))
	if err != nil || !info.Mode().IsRegular() {
		return errors.New("Web archive has no regular index.html")
	}
	return nil
}

func (controller *Controller) slotComplete(slot string, signed release.SignedManifest) error {
	if !controller.validSlot(slot) {
		return errors.New("release slot path is invalid")
	}
	for _, path := range []string{filepath.Join(slot, "panel"), filepath.Join(slot, "web", "index.html")} {
		info, err := os.Lstat(path)
		if err != nil || !info.Mode().IsRegular() {
			return errors.New("release slot is incomplete")
		}
	}
	raw, err := readRegular(filepath.Join(slot, "release", "manifest.json"), release.MaximumManifestSize)
	if err != nil || release.Digest(raw) != signed.Digest {
		return errors.New("release slot manifest differs from candidate")
	}
	return release.VerifyBundle(filepath.Join(slot, "release"), signed.Manifest)
}

func (controller *Controller) currentSlot(link string) (string, error) {
	info, err := os.Lstat(link)
	if err != nil || info.Mode()&os.ModeSymlink == 0 {
		return "", errors.New("release link is unavailable")
	}
	target, err := os.Readlink(link)
	if err != nil || filepath.IsAbs(target) {
		return "", errors.New("release link target is invalid")
	}
	slot := filepath.Clean(filepath.Join(filepath.Dir(link), target))
	if !controller.validSlot(slot) {
		return "", errors.New("release link target is outside the slot root")
	}
	info, err = os.Lstat(slot)
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return "", errors.New("release slot is unavailable")
	}
	return slot, nil
}

func (controller *Controller) switchLink(link, slot string) error {
	if !controller.validSlot(slot) {
		return errors.New("release slot path is invalid")
	}
	target, err := filepath.Rel(filepath.Dir(link), slot)
	if err != nil || filepath.IsAbs(target) || strings.HasPrefix(target, "..") {
		return errors.New("release link target is invalid")
	}
	temporary := link + ".new-" + strconv.Itoa(os.Getpid())
	_ = os.Remove(temporary)
	if err := os.Symlink(target, temporary); err != nil {
		return err
	}
	if err := os.Rename(temporary, link); err != nil {
		_ = os.Remove(temporary)
		return err
	}
	return syncDirectory(filepath.Dir(link))
}

func (controller *Controller) validSlot(slot string) bool {
	return filepath.IsAbs(slot) && filepath.Dir(slot) == controller.config.SlotsRoot &&
		slotNamePattern.MatchString(filepath.Base(slot))
}

func removePreparing(root, candidate string) error {
	if filepath.Dir(candidate) != root || !strings.HasSuffix(filepath.Base(candidate), ".preparing") {
		return errors.New("temporary release slot path is invalid")
	}
	info, err := os.Lstat(candidate)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return errors.New("temporary release slot is unsafe")
	}
	return os.RemoveAll(candidate)
}

func syncTree(root string) error {
	var directories []string
	err := filepath.WalkDir(root, func(path string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() {
			directories = append(directories, path)
			return nil
		}
		file, err := os.OpenFile(path, os.O_RDWR, 0)
		if err != nil {
			return err
		}
		return errors.Join(file.Sync(), file.Close())
	})
	if err != nil {
		return err
	}
	for index := len(directories) - 1; index >= 0; index-- {
		if err := syncDirectory(directories[index]); err != nil {
			return err
		}
	}
	return nil
}

func within(root, candidate string) bool {
	relative, err := filepath.Rel(root, candidate)
	return err == nil && relative != ".." && !strings.HasPrefix(relative, ".."+string(filepath.Separator))
}
