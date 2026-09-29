package dataplane

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/Ithildur/virtoka/internal/domain"
	"golang.org/x/sys/unix"
)

func (service *Service) load() error {
	entries, err := os.ReadDir(service.config.Root)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		path := filepath.Join(service.config.Root, entry.Name())
		file, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
		if err != nil {
			return err
		}
		info, statErr := file.Stat()
		raw, readErr := io.ReadAll(io.LimitReader(file, maximumStateBytes+1))
		closeErr := file.Close()
		if statErr != nil || readErr != nil || closeErr != nil || info.Mode().Perm() != 0o600 ||
			!info.Mode().IsRegular() || len(raw) > maximumStateBytes {
			return fmt.Errorf("DataTransfer journal %s is invalid", entry.Name())
		}
		var state endpointState
		if err := strictJSON(raw, &state); err != nil || validateState(&state) != nil ||
			entry.Name() != string(state.Identity.TransferID)+".json" {
			return fmt.Errorf("DataTransfer journal %s is corrupt", entry.Name())
		}
		service.states[state.Identity.TransferID] = &state
	}
	return nil
}

func (service *Service) saveLocked(state *endpointState) (result error) {
	defer func() {
		if result != nil {
			service.journalFailures[state.Identity.TransferID] = struct{}{}
			return
		}
		delete(service.journalFailures, state.Identity.TransferID)
	}()
	if err := validateState(state); err != nil {
		return err
	}
	raw, err := json.Marshal(state)
	if err != nil || len(raw) > maximumStateBytes {
		return fmt.Errorf("encode DataTransfer journal")
	}
	temporary := service.path(state.Identity.TransferID) + ".new"
	file, err := os.OpenFile(temporary, os.O_WRONLY|os.O_CREATE|os.O_EXCL|syscall.O_NOFOLLOW, 0o600)
	if errors.Is(err, os.ErrExist) {
		if removeErr := os.Remove(temporary); removeErr != nil {
			return removeErr
		}
		file, err = os.OpenFile(temporary, os.O_WRONLY|os.O_CREATE|os.O_EXCL|syscall.O_NOFOLLOW, 0o600)
	}
	if err != nil {
		return err
	}
	if _, err = file.Write(raw); err == nil {
		err = file.Sync()
	}
	err = errors.Join(err, file.Close())
	if err != nil {
		_ = os.Remove(temporary)
		return err
	}
	if err := os.Rename(temporary, service.path(state.Identity.TransferID)); err != nil {
		_ = os.Remove(temporary)
		return err
	}
	return syncDirectory(service.config.Root)
}

func (service *Service) path(id domain.DataTransferID) string {
	return filepath.Join(service.config.Root, string(id)+".json")
}

func prepareRoot(path string) error {
	if err := os.MkdirAll(path, 0o700); err != nil {
		return err
	}
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 || stat.Uid != 0 {
		return fmt.Errorf("DataTransfer root must be a root-owned real directory")
	}
	return os.Chmod(path, 0o700)
}

func syncDirectory(path string) error {
	directory, err := os.Open(path)
	if err != nil {
		return err
	}
	err = unix.Fsync(int(directory.Fd()))
	return errors.Join(err, directory.Close())
}

func strictJSON(raw []byte, target any) error {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		return err
	}
	if decoder.Decode(&struct{}{}) != io.EOF {
		return fmt.Errorf("trailing JSON")
	}
	return nil
}
