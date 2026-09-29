package rpc

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/Ithildur/virtoka/internal/domain"
	nodestate "github.com/Ithildur/virtoka/internal/node/state"
	"github.com/Ithildur/virtoka/internal/nodeproto"
)

type operationWorkspaceRoot struct {
	name   string
	prefix bool
}

var operationWorkspaceRoots = []operationWorkspaceRoot{
	{name: "backup-staging"},
	{name: "object-transfers", prefix: true},
	{name: "pbs-transfers", prefix: true},
}

func (server *Server) sweepOperationWorkspaces() error {
	err := sweepOperationWorkspaces(server.config.StatePath, server.state.ActiveOperations)
	err = errors.Join(err, server.sweepImageImportSpools())
	status := &nodeproto.WorkspaceCleanupStatus{}
	if err != nil {
		message := strings.Map(func(r rune) rune {
			if r == 0 || r == '\r' || r == '\n' {
				return ' '
			}
			return r
		}, err.Error())
		characters := []rune(message)
		status.Error = string(characters[:min(len(characters), 512)])
	}
	server.workspaceMu.Lock()
	server.workspaceCleanup = status
	server.workspaceMu.Unlock()
	return err
}

func (server *Server) workspaceCleanupStatus() *nodeproto.WorkspaceCleanupStatus {
	server.workspaceMu.Lock()
	defer server.workspaceMu.Unlock()
	if server.workspaceCleanup == nil {
		return nil
	}
	return new(*server.workspaceCleanup)
}

// Source bytes remain evidence until the import outcome is in the journal.
// Other files in transfers can belong to ongoing migrations and are not swept.
func (server *Server) sweepImageImportSpools() (sweepErr error) {
	root := filepath.Join(server.config.StatePath, "transfers")
	entries, err := readProtectedWorkspaceRoot(root)
	if err != nil || len(entries) == 0 {
		return err
	}
	present := make(map[string]bool, len(entries))
	for _, entry := range entries {
		present[entry.Name()] = true
	}
	for _, operation := range server.state.TerminalOperations(nodeproto.MethodImageImport) {
		request, err := nodeproto.DecodePayload[nodeproto.ImageImportRequest](operation.Intent, 1<<20)
		if err != nil || request.ValidateIntent() != nil || request.Operation.OperationID != operation.ID {
			sweepErr = errors.Join(sweepErr, fmt.Errorf("image import cleanup intent %q is invalid", operation.ID))
			continue
		}
		name := string(operation.ID) + ".image.part"
		if request.PVEMedia != nil {
			name = request.PVEMedia.Filename
		} else if request.PVE == nil {
			continue
		}
		if !present[name] {
			continue
		}
		path := filepath.Join(root, name)
		info, err := os.Lstat(path)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0o077 != 0 || !ownedByCurrentProcess(info) {
			sweepErr = errors.Join(sweepErr, fmt.Errorf("image import spool %q is unsafe", path))
			continue
		}
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			sweepErr = errors.Join(sweepErr, fmt.Errorf("remove image import spool %q: %w", path, err))
		}
	}
	return sweepErr
}

func sweepOperationWorkspaces(stateRoot string, activeOperations func() []nodestate.Operation) (sweepErr error) {
	if !filepath.IsAbs(stateRoot) || filepath.Clean(stateRoot) != stateRoot || stateRoot == "/" {
		return fmt.Errorf("Node state root is invalid")
	}
	for _, specification := range operationWorkspaceRoots {
		root := filepath.Join(stateRoot, specification.name)
		entries, err := readProtectedWorkspaceRoot(root)
		if err != nil {
			sweepErr = errors.Join(sweepErr, fmt.Errorf("inspect workspace root %q: %w", root, err))
			continue
		}
		if entries == nil {
			continue
		}
		// Workspaces are created after journal acceptance. Read owners after
		// directory entries so a newly accepted task cannot look orphaned.
		active := activeOperations()
		activeIDs := make([]domain.OperationID, len(active))
		for index, operation := range active {
			if operation.ID == "" || operation.State.Terminal() {
				return fmt.Errorf("active Node workspace owner is invalid")
			}
			activeIDs[index] = operation.ID
		}
		changed := false
		for _, entry := range entries {
			path := filepath.Join(root, entry.Name())
			info, err := os.Lstat(path)
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 ||
				info.Mode().Perm()&0o077 != 0 || !ownedByCurrentProcess(info) {
				sweepErr = errors.Join(sweepErr, fmt.Errorf("Node operation workspace %q is unsafe", path))
				continue
			}
			if operationWorkspaceActive(entry.Name(), activeIDs, specification.prefix) {
				continue
			}
			if err := os.RemoveAll(path); err != nil {
				sweepErr = errors.Join(sweepErr, fmt.Errorf("remove Node operation workspace %q: %w", path, err))
				continue
			}
			changed = true
		}
		if changed {
			directory, err := os.Open(root)
			if err != nil {
				sweepErr = errors.Join(sweepErr, fmt.Errorf("open Node operation workspace root: %w", err))
				continue
			}
			syncErr := directory.Sync()
			closeErr := directory.Close()
			if syncErr != nil || closeErr != nil {
				sweepErr = errors.Join(sweepErr, fmt.Errorf("sync Node operation workspace root %q: %w", root, errors.Join(syncErr, closeErr)))
			}
		}
	}
	return sweepErr
}

func readProtectedWorkspaceRoot(root string) ([]os.DirEntry, error) {
	info, err := os.Lstat(root)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 ||
		info.Mode().Perm()&0o077 != 0 || !ownedByCurrentProcess(info) {
		return nil, fmt.Errorf("Node operation workspace root is unsafe")
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		return nil, fmt.Errorf("read Node operation workspace root: %w", err)
	}
	return entries, nil
}

func ownedByCurrentProcess(info os.FileInfo) bool {
	stat, ok := info.Sys().(*syscall.Stat_t)
	return ok && stat.Uid == uint32(os.Geteuid())
}

func operationWorkspaceActive(name string, active []domain.OperationID, prefix bool) bool {
	for _, operationID := range active {
		identity := string(operationID)
		if !prefix && name == identity || prefix && strings.HasPrefix(name, identity+"-") {
			return true
		}
	}
	return false
}
