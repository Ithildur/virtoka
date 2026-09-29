package node

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"time"

	"github.com/Ithildur/virtoka/internal/node/state"
)

func runRemove(arguments []string) error {
	flags := flag.NewFlagSet("remove", flag.ContinueOnError)
	flags.SetOutput(os.Stderr)
	operationID := flags.String("operation-id", "", "durably committed removal Operation")
	installationID := flags.String("installation-id", "", "current Node installation")
	if err := flags.Parse(arguments); err != nil || flags.NArg() != 0 || *operationID == "" || *installationID == "" {
		return fmt.Errorf("invalid coordinated removal arguments")
	}
	const statePath = "/var/lib/virtoka-node/state"
	const meterPath = "/var/lib/virtoka-node/meter"
	const maintenancePath = "/var/lib/virtoka-node/maintenance"
	archiveRoot := filepath.Join("/var/lib/virtoka-node/removed", *installationID)
	removalStatePath, err := removalPath(statePath, filepath.Join(archiveRoot, "state"))
	if err != nil {
		return err
	}
	if err := state.InspectCommittedRemoval(removalStatePath, *operationID, *installationID); err != nil {
		return err
	}
	unitPath := "/etc/systemd/system/virtoka-node.service"
	if err := removeGuestShutdown(context.Background()); err != nil {
		return err
	}
	if _, err := os.Lstat(unitPath); err == nil {
		if err := runSystemctl("disable", "virtoka-node.service"); err != nil {
			return err
		}
	} else if !os.IsNotExist(err) {
		return fmt.Errorf("inspect Node service unit: %w", err)
	}
	if err := ensureRemovalDirectory(filepath.Dir(archiveRoot)); err != nil {
		return fmt.Errorf("create Node removal archive root: %w", err)
	}
	if err := ensureRemovalDirectory(archiveRoot); err != nil {
		return fmt.Errorf("create Node removal archive: %w", err)
	}
	for _, entry := range []struct{ source, name string }{
		{statePath, "state"}, {meterPath, "meter"}, {maintenancePath, "maintenance"},
	} {
		if err := archiveRemovalDirectory(entry.source, filepath.Join(archiveRoot, entry.name)); err != nil {
			return fmt.Errorf("archive Node %s: %w", entry.name, err)
		}
	}
	if err := os.Remove(filepath.Join(archiveRoot, "maintenance", ".ssh", "authorized_keys")); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("remove Manager forced-command key: %w", err)
	}
	if err := os.Remove("/etc/sudoers.d/virtoka-node-maintenance"); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("remove Node maintenance sudo policy: %w", err)
	}
	if err := os.RemoveAll("/etc/virtoka-node"); err != nil {
		return fmt.Errorf("remove active Node identity: %w", err)
	}
	if err := os.Remove(unitPath); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("remove Node service unit: %w", err)
	}
	if err := runSystemctl("daemon-reload"); err != nil {
		return err
	}
	if err := removeNodeCLI("/usr/local/sbin/virtoka-node-cli", "/opt/virtoka-node/current/virtoka-node-cli"); err != nil {
		return err
	}
	if err := os.RemoveAll("/opt/virtoka-node"); err != nil {
		return fmt.Errorf("remove Node releases: %w", err)
	}
	return nil
}

// removalPath accepts exactly one side of a crash-recoverable move. Both or
// neither means ownership is ambiguous and cleanup must stop.
func removalPath(active, archived string) (string, error) {
	activeExists, err := secureRemovalDirectory(active)
	if err != nil {
		return "", err
	}
	archivedExists, err := secureRemovalDirectory(archived)
	if err != nil {
		return "", err
	}
	if activeExists == archivedExists {
		return "", fmt.Errorf("Node removal directory has no unique location")
	}
	if activeExists {
		return active, nil
	}
	return archived, nil
}

func ensureRemovalDirectory(path string) error {
	if err := os.Mkdir(path, 0o700); err != nil && !os.IsExist(err) {
		return err
	}
	exists, err := secureRemovalDirectory(path)
	if err != nil {
		return err
	}
	if !exists {
		return fmt.Errorf("Node removal archive is absent")
	}
	return nil
}

func archiveRemovalDirectory(active, archived string) error {
	location, err := removalPath(active, archived)
	if err != nil {
		return err
	}
	if location == archived {
		return nil
	}
	return os.Rename(active, archived)
}

func secureRemovalDirectory(path string) (bool, error) {
	info, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return false, fmt.Errorf("Node removal path is unsafe")
	}
	return true, nil
}

func removeNodeCLI(path, target string) error {
	info, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("inspect virtoka-node-cli command: %w", err)
	}
	linked, readErr := os.Readlink(path)
	if info.Mode()&os.ModeSymlink == 0 || readErr != nil || linked != target {
		return fmt.Errorf("virtoka-node-cli command is not managed by this installation")
	}
	if err := os.Remove(path); err != nil {
		return fmt.Errorf("remove virtoka-node-cli command: %w", err)
	}
	return nil
}

func coordinatedRemove(ctx context.Context, operationID, installationID string, supervisorReady *os.File) error {
	command := exec.CommandContext(ctx, "/usr/bin/systemd-run", "--quiet", "--wait", "--collect",
		"--unit=virtoka-node-remove", "/opt/virtoka-node/current/virtoka-node-cli", "remove",
		"--operation-id", operationID, "--installation-id", installationID)
	command.Stdout = nil
	command.Stderr = nil
	if err := command.Run(); err != nil {
		return fmt.Errorf("fixed Node removal helper failed")
	}
	if supervisorReady != nil {
		if err := notifyNodeReady(supervisorReady, "removed"); err != nil {
			return err
		}
	}
	// The helper has removed the unit and active identities, but it must not
	// stop this process before the authenticated commit response is written.
	// SIGTERM then takes the normal Daemon shutdown path. The stable supervisor
	// treats the preceding removed marker as a clean terminal state, so the
	// cached Restart=on-failure policy cannot resurrect the removed Node.
	go func() {
		timer := time.NewTimer(250 * time.Millisecond)
		defer timer.Stop()
		<-timer.C
		_ = syscall.Kill(os.Getpid(), syscall.SIGTERM)
	}()
	return nil
}
