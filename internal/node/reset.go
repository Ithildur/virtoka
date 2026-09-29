package node

import (
	"bufio"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

type nodeResetTarget struct {
	path      string
	directory bool
}

type nodeResetMove struct {
	active    string
	backup    string
	directory bool
	overwrite bool
}

var installedNodeResetTargets = []nodeResetTarget{
	{path: "/etc/virtoka-node", directory: true},
	{path: "/var/lib/virtoka-node/state", directory: true},
	{path: "/var/lib/virtoka-node/meter", directory: true},
	{path: "/var/lib/virtoka-node/maintenance/.ssh/authorized_keys"},
}

func runReset(arguments []string, input io.Reader, output io.Writer) error {
	flags := flag.NewFlagSet("reset", flag.ContinueOnError)
	flags.SetOutput(output)
	force := flags.Bool("force", false, "replace existing .bak backups")
	if err := flags.Parse(arguments); err != nil || flags.NArg() != 0 {
		return fmt.Errorf("invalid reset arguments")
	}
	return resetNode(input, output, installedNodeResetTargets, *force, func() error {
		return runSystemctl("disable", "--now", "virtoka-node.service")
	})
}

func resetNode(input io.Reader, output io.Writer, targets []nodeResetTarget, force bool, stop func() error) error {
	moves, err := planNodeReset(targets, force)
	if err != nil {
		return err
	}
	if len(moves) == 0 {
		_, err := fmt.Fprintln(output, "No Node configuration or state was found.")
		return err
	}
	if _, err := fmt.Fprintln(output, "This stops and disables virtoka-node.service, then creates these backups:"); err != nil {
		return err
	}
	for _, move := range moves {
		action := ""
		if move.overwrite {
			action = " (replaces existing backup)"
		}
		if _, err := fmt.Fprintf(output, "  %s -> %s%s\n", move.active, move.backup, action); err != nil {
			return err
		}
	}
	reader := bufio.NewReader(input)
	confirmed, err := confirmNodeReset(reader, output, "Type YES to continue: ", "YES")
	if err != nil {
		return err
	}
	if !confirmed {
		_, err := fmt.Fprintln(output, "Reset cancelled.")
		return err
	}
	confirmed, err = confirmNodeReset(reader, output, "Type RESET to confirm: ", "RESET")
	if err != nil {
		return err
	}
	if !confirmed {
		_, err := fmt.Fprintln(output, "Reset cancelled.")
		return err
	}
	if err := stop(); err != nil {
		return fmt.Errorf("stop Node service: %w", err)
	}
	moves, err = planNodeReset(targets, force)
	if err != nil {
		return err
	}
	if len(moves) == 0 {
		return fmt.Errorf("Node configuration or state changed while reset was being confirmed")
	}
	for _, move := range moves {
		if move.overwrite {
			if err := removeNodeResetBackup(move); err != nil {
				return err
			}
		}
		if err := os.Rename(move.active, move.backup); err != nil {
			return fmt.Errorf("back up %s: %w", move.active, err)
		}
	}
	_, err = fmt.Fprintln(output, "Node configuration and state were reset. Run enrollment again to configure this Node.")
	return err
}

func confirmNodeReset(input *bufio.Reader, output io.Writer, prompt, expected string) (bool, error) {
	if _, err := fmt.Fprint(output, prompt); err != nil {
		return false, err
	}
	line, err := input.ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return false, fmt.Errorf("read reset confirmation: %w", err)
	}
	if len(line) > 64 {
		return false, fmt.Errorf("reset confirmation is too long")
	}
	return strings.TrimSpace(line) == expected, nil
}

func planNodeReset(targets []nodeResetTarget, force bool) ([]nodeResetMove, error) {
	moves := make([]nodeResetMove, 0, len(targets))
	for _, target := range targets {
		if !filepath.IsAbs(target.path) || filepath.Clean(target.path) != target.path {
			return nil, fmt.Errorf("Node reset path is invalid")
		}
		info, err := os.Lstat(target.path)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("inspect %s: %w", target.path, err)
		}
		if info.Mode()&os.ModeSymlink != 0 || target.directory != info.IsDir() || !target.directory && !info.Mode().IsRegular() {
			return nil, fmt.Errorf("Node reset path %s is unsafe", target.path)
		}
		backup := target.path + ".bak"
		overwrite := false
		if backupInfo, err := os.Lstat(backup); err == nil {
			if !force {
				return nil, fmt.Errorf("backup %s already exists", backup)
			}
			if backupInfo.Mode()&os.ModeSymlink != 0 || target.directory != backupInfo.IsDir() ||
				!target.directory && !backupInfo.Mode().IsRegular() {
				return nil, fmt.Errorf("Node reset backup path %s is unsafe", backup)
			}
			overwrite = true
		} else if !os.IsNotExist(err) {
			return nil, fmt.Errorf("inspect %s: %w", backup, err)
		}
		moves = append(moves, nodeResetMove{
			active: target.path, backup: backup, directory: target.directory, overwrite: overwrite,
		})
	}
	return moves, nil
}

func removeNodeResetBackup(move nodeResetMove) error {
	info, err := os.Lstat(move.backup)
	if err != nil {
		return fmt.Errorf("inspect %s before replacement: %w", move.backup, err)
	}
	if info.Mode()&os.ModeSymlink != 0 || move.directory != info.IsDir() ||
		!move.directory && !info.Mode().IsRegular() {
		return fmt.Errorf("Node reset backup path %s changed before replacement", move.backup)
	}
	if move.directory {
		if err := os.RemoveAll(move.backup); err != nil {
			return fmt.Errorf("remove old backup %s: %w", move.backup, err)
		}
		return nil
	}
	if err := os.Remove(move.backup); err != nil {
		return fmt.Errorf("remove old backup %s: %w", move.backup, err)
	}
	return nil
}
