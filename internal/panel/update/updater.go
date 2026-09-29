package update

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"syscall"
)

func (controller *Controller) rotateUpdater(candidateSlot, updateID string) error {
	if !controller.validSlot(candidateSlot) || !safeUpdaterID(updateID) {
		return errors.New("stable Panel updater identity is invalid")
	}
	source := filepath.Join(candidateSlot, "panel")
	if err := safeUpdaterExecutable(source); err != nil {
		return err
	}
	current := filepath.Join(controller.config.UpdaterRoot, "current")
	if err := safeUpdaterExecutable(current); err != nil {
		return err
	}
	same, err := sameUpdaterExecutable(source, current)
	if err != nil || same {
		return err
	}
	next := filepath.Join(controller.config.UpdaterRoot, ".current-"+updateID)
	if err := removeUpdaterTemporary(next); err != nil {
		return err
	}
	if err := copyUpdaterExecutable(source, next); err != nil {
		return err
	}
	previousNext := filepath.Join(controller.config.UpdaterRoot, ".previous-"+updateID)
	if err := removeUpdaterTemporary(previousNext); err != nil {
		return err
	}
	if err := copyUpdaterExecutable(current, previousNext); err != nil {
		return err
	}
	if err := os.Rename(previousNext, filepath.Join(controller.config.UpdaterRoot, "previous")); err != nil {
		return err
	}
	if err := syncDirectory(controller.config.UpdaterRoot); err != nil {
		return err
	}
	if err := os.Rename(next, current); err != nil {
		return err
	}
	return syncDirectory(controller.config.UpdaterRoot)
}

func safeUpdaterID(value string) bool {
	if len(value) == 0 || len(value) > 96 {
		return false
	}
	for _, character := range value {
		if character >= 'a' && character <= 'z' || character >= 'A' && character <= 'Z' ||
			character >= '0' && character <= '9' || character == '-' {
			continue
		}
		return false
	}
	return true
}

func safeUpdaterExecutable(path string) error {
	info, err := os.Lstat(path)
	stat, ok := infoSysStat(info)
	if err != nil || !ok || !info.Mode().IsRegular() ||
		info.Mode().Perm() != 0o755 || stat.Uid != 0 || stat.Gid != 0 {
		return fmt.Errorf("stable Panel updater executable is unsafe: %s", path)
	}
	return nil
}

func removeUpdaterTemporary(path string) error {
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	stat, ok := infoSysStat(info)
	if err != nil || !ok || !info.Mode().IsRegular() ||
		stat.Uid != 0 || stat.Gid != 0 {
		return errors.New("stable Panel updater temporary path is unsafe")
	}
	return os.Remove(path)
}

func sameUpdaterExecutable(left, right string) (bool, error) {
	leftDigest, err := updaterDigest(left)
	if err != nil {
		return false, err
	}
	rightDigest, err := updaterDigest(right)
	if err != nil {
		return false, err
	}
	return leftDigest == rightDigest, nil
}

func updaterDigest(path string) ([sha256.Size]byte, error) {
	file, err := os.Open(path)
	if err != nil {
		return [sha256.Size]byte{}, err
	}
	hash := sha256.New()
	_, copyErr := io.Copy(hash, file)
	closeErr := file.Close()
	var digest [sha256.Size]byte
	copy(digest[:], hash.Sum(nil))
	return digest, errors.Join(copyErr, closeErr)
}

func copyUpdaterExecutable(source, target string) error {
	input, err := os.Open(source)
	if err != nil {
		return err
	}
	output, err := os.OpenFile(target, os.O_CREATE|os.O_EXCL|os.O_WRONLY|syscall.O_NOFOLLOW, 0o755)
	if err != nil {
		_ = input.Close()
		return err
	}
	_, copyErr := io.Copy(output, input)
	modeErr := output.Chmod(0o755)
	syncErr := output.Sync()
	closeErr := output.Close()
	inputErr := input.Close()
	if err := errors.Join(copyErr, modeErr, syncErr, closeErr, inputErr); err != nil {
		_ = os.Remove(target)
		return err
	}
	return nil
}
