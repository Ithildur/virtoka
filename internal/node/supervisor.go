package node

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"slices"
	"strconv"
	"syscall"
	"time"

	"github.com/Ithildur/virtoka/internal/node/update"
	"github.com/Ithildur/virtoka/internal/systemdnotify"
)

func runSupervisor(arguments []string) error {
	flags := flag.NewFlagSet("supervise", flag.ContinueOnError)
	flags.SetOutput(os.Stderr)
	root := flags.String("root", "/opt/virtoka-node", "fixed Node release root")
	statePath := flags.String("state", "/var/lib/virtoka-node/state", "fixed Node state directory")
	candidateTimeout := flags.Duration("candidate-timeout", 3*time.Minute, "candidate control handshake deadline")
	stopTimeout := flags.Duration("stop-timeout", time.Minute, "Daemon shutdown deadline")
	if err := flags.Parse(arguments); err != nil || flags.NArg() == 0 {
		return fmt.Errorf("invalid Node supervisor arguments")
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	return update.Supervise(ctx, update.SupervisorConfig{
		Root: *root, StatePath: *statePath, CandidateTimeout: *candidateTimeout,
		StopTimeout: *stopTimeout, DaemonArguments: slices.Clone(flags.Args()),
	})
}

func openSupervisorReady() (*os.File, error) {
	raw := os.Getenv("VIRTOKA_NODE_SUPERVISOR_READY_FD")
	if raw == "" {
		return nil, nil
	}
	fd, err := strconv.Atoi(raw)
	if err != nil || fd < 3 || fd > 64 {
		return nil, fmt.Errorf("Node supervisor readiness descriptor is invalid")
	}
	file := os.NewFile(uintptr(fd), "node-supervisor-ready")
	if file == nil {
		return nil, fmt.Errorf("Node supervisor readiness descriptor is unavailable")
	}
	info, err := file.Stat()
	if err != nil || info.Mode()&os.ModeNamedPipe == 0 {
		_ = file.Close()
		return nil, fmt.Errorf("Node supervisor readiness channel is invalid")
	}
	syscall.CloseOnExec(fd)
	_ = os.Unsetenv("VIRTOKA_NODE_SUPERVISOR_READY_FD")
	return file, nil
}

func notifyNodeReady(supervisor *os.File, marker string) error {
	if supervisor == nil {
		return systemdnotify.Ready("Node runtime ready")
	}
	if marker != "local" && marker != "control" && marker != "removed" {
		return fmt.Errorf("Node readiness marker is invalid")
	}
	if _, err := io.WriteString(supervisor, marker+"\n"); err != nil {
		return fmt.Errorf("notify Node supervisor readiness: %w", err)
	}
	return nil
}
