//go:build !native_qemu

package node

import (
	"context"
	"flag"
	"fmt"
	"log/slog"
	"time"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/node/provider/native"
	"github.com/Ithildur/virtoka/internal/node/provider/pve"
	"github.com/Ithildur/virtoka/internal/node/rpc"
)

const buildProfile = "pve"

type profileDriverFlags struct {
	nodeName *string
}

func addDriverFlags(flags *flag.FlagSet) profileDriverFlags {
	return profileDriverFlags{nodeName: flags.String("pve-node", "", "fixed local PVE node name")}
}

func (flags profileDriverFlags) Validate() error {
	if flags.nodeName == nil || *flags.nodeName == "" {
		return fmt.Errorf("fixed local PVE node name is required")
	}
	return nil
}

func (flags profileDriverFlags) ProviderNode() string {
	return *flags.nodeName
}

func profileCapabilities() domain.CapabilitySet { return pve.SupportedCapabilities() }

type pveDriver struct {
	*pve.Driver
	native.EmergencyFirewall
}

func newProfileDriver(flags profileDriverFlags, stateRoot string) (rpc.Driver, error) {
	driver, err := pve.New(pve.NewOSRunner(slog.Default()), *flags.nodeName, 30*time.Second)
	if err != nil {
		return nil, err
	}
	if err := driver.ConfigureStateRoot(stateRoot); err != nil {
		return nil, err
	}
	return &pveDriver{Driver: driver}, nil
}

func initializeProfile(ctx context.Context) error {
	if !commandAvailable("pvesh") {
		return fmt.Errorf("pvesh is required by the PVE profile")
	}
	if commandAvailable("sudo") && commandAvailable("rclone") &&
		commandAvailable("rsync") && commandAvailable("ssh") && commandAvailable("ksmtuned") {
		return nil
	}
	if !commandAvailable("apt-get") {
		return fmt.Errorf("PVE Host requires apt-get")
	}
	environment := []string{"DEBIAN_FRONTEND=noninteractive"}
	if err := runHostCommand(ctx, environment, "apt-get", "update"); err != nil {
		return fmt.Errorf("update PVE dependency index: %w", err)
	}
	if err := runHostCommand(ctx, environment, "apt-get", "install", "-y", "--no-install-recommends",
		"sudo", "rclone", "rsync", "openssh-client", "ksmtuned"); err != nil {
		return fmt.Errorf("install PVE dependencies: %w", err)
	}
	return nil
}
