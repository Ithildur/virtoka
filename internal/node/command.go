// Package node assembles the host daemon, supervisor, and local management commands.
package node

import (
	"fmt"
	"io"
	"os"
	"time"
)

const (
	systemctlTimeout    = 30 * time.Second
	nodeShutdownTimeout = 30 * time.Second
)

// Run starts the Node daemon or supervisor with the installed build version.
func Run(arguments []string, version string) error {
	if len(arguments) > 0 && arguments[0] == "supervise" {
		return runSupervisor(arguments[1:])
	}
	return runDaemon(arguments, version)
}

// RunCLI executes a privileged local management command for the installed build.
func RunCLI(arguments []string, version string, input io.Reader, output io.Writer) error {
	if os.Geteuid() != 0 {
		return fmt.Errorf("root is required")
	}
	if len(arguments) == 0 {
		return fmt.Errorf("exactly one subcommand is required")
	}
	switch arguments[0] {
	case "init":
		return runInit(arguments[1:], output)
	case "shutdown-guests":
		return runHostShutdown(arguments[1:])
	case "ksm":
		return runKSM(arguments[1:], output)
	case "maintenance":
		return runMaintenance(arguments[1:])
	case "candidate":
		return runCandidate(arguments[1:], version)
	case "trust-init":
		return runTrustInit(arguments[1:])
	case "remove":
		return runRemove(arguments[1:])
	case "pairing":
		return runPairing(arguments[1:], input, output)
	case "reset":
		return runReset(arguments[1:], input, output)
	default:
		return fmt.Errorf("unknown subcommand")
	}
}
