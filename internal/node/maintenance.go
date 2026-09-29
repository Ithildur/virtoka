package node

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
)

func runSystemctl(arguments ...string) error {
	ctx, cancel := context.WithTimeout(context.Background(), systemctlTimeout)
	defer cancel()
	command := exec.CommandContext(ctx, "/usr/bin/systemctl", arguments...)
	command.Stdout = nil
	command.Stderr = nil
	if err := command.Run(); err != nil {
		if ctx.Err() != nil {
			return fmt.Errorf("systemctl %s timed out: %w", arguments[0], ctx.Err())
		}
		return fmt.Errorf("systemctl %s failed", arguments[0])
	}
	return nil
}

func runMaintenance(arguments []string) error {
	if len(arguments) != 0 || os.Getenv("SSH_ORIGINAL_COMMAND") != "restart" || os.Getenv("SSH_TTY") != "" {
		return fmt.Errorf("SSH maintenance request is not the fixed non-interactive restart command")
	}
	if err := runSystemctl("restart", "virtoka-node.service"); err != nil {
		return err
	}
	return json.NewEncoder(os.Stdout).Encode(map[string]bool{"restarting": true})
}
