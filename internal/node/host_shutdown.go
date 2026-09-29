package node

import (
	"context"
	"fmt"
	"os"
	"path/filepath"

	"github.com/Ithildur/virtoka/internal/node/provider"
)

type hostGuestShutdown interface {
	ShutdownHost(context.Context) error
}

func runHostShutdown(arguments []string) error {
	if len(arguments) == 1 && arguments[0] == "--disable" {
		return removeGuestShutdown(context.Background())
	}
	if buildProfile != "native_qemu" || len(arguments) != 0 {
		return fmt.Errorf("shutdown-guests is a Native Host shutdown command without arguments")
	}
	driver, err := newProfileDriver(profileDriverFlags{}, "/var/lib/virtoka-node/state")
	if err != nil {
		return err
	}
	shutdown, ok := driver.(hostGuestShutdown)
	if !ok {
		return provider.ErrCapabilityMissing
	}
	return shutdown.ShutdownHost(context.Background())
}

const guestShutdownUnit = `[Unit]
Description=Virtoka Host Guest shutdown
After=network.target libvirtd.service libvirtd.socket virtqemud.service virtqemud.socket virtproxyd.service virtproxyd.socket
Before=virtoka-node.service libvirt-guests.service
RefuseManualStop=yes

[Service]
Type=oneshot
RemainAfterExit=yes
ExecStart=/bin/true
ExecStop=/opt/virtoka-node/current/virtoka-node-cli shutdown-guests
TimeoutStopSec=infinity

[Install]
WantedBy=multi-user.target
`

func installGuestShutdown(ctx context.Context) error {
	const directory = "/etc/systemd/system"
	const dropin = directory + "/libvirt-guests.service.d"
	if err := os.MkdirAll(dropin, 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(directory, "virtoka-node-guests.service"), []byte(guestShutdownUnit), 0o644); err != nil {
		return err
	}
	if err := runHostCommand(ctx, nil, "systemctl", "daemon-reload"); err != nil {
		return err
	}
	// ExecStart only arms cleanup; it never changes Guest power state.
	if err := runHostCommand(ctx, nil, "systemctl", "enable", "--now", "virtoka-node-guests.service"); err != nil {
		return err
	}
	// Replace the vendor's suspend-on-stop only after our shutdown handler is
	// armed, so a failed installation never removes the existing protection.
	if err := os.WriteFile(filepath.Join(dropin, "virtoka-node.conf"), []byte("[Service]\nExecStop=\nExecStop=/bin/true\n"), 0o644); err != nil {
		return err
	}
	return runHostCommand(ctx, nil, "systemctl", "daemon-reload")
}

func removeGuestShutdown(ctx context.Context) error {
	const path = "/etc/systemd/system/virtoka-node-guests.service"
	if _, err := os.Stat(path); os.IsNotExist(err) {
		return nil
	} else if err != nil {
		return err
	}
	// Disarm ExecStop before stopping the unit during uninstall. Removing a
	// Node installation must not be interpreted as physical Host shutdown.
	const disarmed = "[Service]\nType=oneshot\nRemainAfterExit=yes\nExecStart=/bin/true\nExecStop=/bin/true\n[Install]\nWantedBy=multi-user.target\n"
	if err := os.WriteFile(path, []byte(disarmed), 0o644); err != nil {
		return err
	}
	if err := runHostCommand(ctx, nil, "systemctl", "daemon-reload"); err != nil {
		return err
	}
	if err := runHostCommand(ctx, nil, "systemctl", "disable", "--now", "virtoka-node-guests.service"); err != nil {
		return err
	}
	for _, file := range []string{path, "/etc/systemd/system/libvirt-guests.service.d/virtoka-node.conf"} {
		if err := os.Remove(file); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	return runHostCommand(ctx, nil, "systemctl", "daemon-reload")
}
