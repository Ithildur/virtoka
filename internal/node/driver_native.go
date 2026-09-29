//go:build native_qemu

package node

import (
	"bufio"
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"time"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/node/provider/native"
	"github.com/Ithildur/virtoka/internal/node/rpc"
)

const buildProfile = "native_qemu"

type profileDriverFlags struct{}

func addDriverFlags(*flag.FlagSet) profileDriverFlags {
	return profileDriverFlags{}
}

func (profileDriverFlags) Validate() error      { return nil }
func (profileDriverFlags) ProviderNode() string { return "" }

func profileCapabilities() domain.CapabilitySet { return native.SupportedCapabilities() }

func newProfileDriver(_ profileDriverFlags, stateRoot string) (rpc.Driver, error) {
	backend, err := native.NewLibvirtBackend(30 * time.Second)
	if err != nil {
		return nil, err
	}
	driver, err := native.New(backend)
	if err != nil {
		return nil, err
	}
	if err := driver.ConfigureStateRoot(stateRoot); err != nil {
		return nil, err
	}
	return driver, nil
}

func initializeProfile(ctx context.Context) error {
	operatingSystem, err := initializationOperatingSystem()
	if err != nil {
		return err
	}
	if !operatingSystem.Supported() {
		return fmt.Errorf("unsupported Native profile operating system %s %s",
			operatingSystem.ID, operatingSystem.VersionID)
	}
	if runtime.GOARCH != "amd64" && runtime.GOARCH != "arm64" {
		return fmt.Errorf("unsupported Native architecture %s", runtime.GOARCH)
	}
	runtimeErr := validateNativeRuntime(ctx)
	if runtimeErr != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		// A pre-existing runtime may belong to VirtFusion or another libvirt
		// manager. Do not replace or package-manage it when its boundary is broken.
		present, err := nativeRuntimePresent(ctx)
		if err != nil {
			return fmt.Errorf("inspect existing Native runtime: %w", err)
		}
		if present {
			return fmt.Errorf("existing Native runtime is unavailable: %w", runtimeErr)
		}
		if err := installNativeDependencies(ctx, operatingSystem); err != nil {
			return err
		}
		if err := activateLibvirt(ctx); err != nil {
			return err
		}
		if err := validateNativeRuntime(ctx); err != nil {
			return err
		}
	}
	driver, err := newProfileDriver(profileDriverFlags{}, "/var/lib/virtoka-node/state")
	if err != nil {
		return err
	}
	if _, err := driver.ProviderProbe(ctx); err != nil {
		return fmt.Errorf("Native Provider probe failed: %w", err)
	}
	return installGuestShutdown(ctx)
}

func validateNativeRuntime(ctx context.Context) error {
	info, err := os.Stat("/dev/kvm")
	if err != nil || info.Mode()&os.ModeCharDevice == 0 {
		return fmt.Errorf("KVM device is unavailable")
	}
	if !socketAvailable("/run/libvirt/libvirt-sock") && !socketAvailable("/run/libvirt/virtqemud-sock") {
		return fmt.Errorf("local libvirt socket is unavailable")
	}
	if !fileExecutable("/usr/bin/qemu-img") {
		return fmt.Errorf("qemu-img is unavailable")
	}
	backend, err := native.NewLibvirtBackend(30 * time.Second)
	if err != nil {
		return err
	}
	if err := backend.Do(ctx, func(session native.Session) error {
		_, _, err := session.Versions()
		return err
	}); err != nil {
		return fmt.Errorf("qemu:///system is unavailable: %w", err)
	}
	return nil
}

func nativeRuntimePresent(ctx context.Context) (bool, error) {
	if socketAvailable("/run/libvirt/libvirt-sock") || socketAvailable("/run/libvirt/virtqemud-sock") ||
		commandAvailable("virsh") || commandAvailable("qemu-system-x86_64") ||
		commandAvailable("qemu-system-aarch64") || fileExecutable("/usr/libexec/qemu-kvm") {
		return true, nil
	}
	for _, unit := range []string{"libvirtd.service", "libvirtd.socket", "virtqemud.socket"} {
		present, err := systemdUnitExists(ctx, unit)
		if err != nil {
			return false, err
		}
		if present {
			return true, nil
		}
	}
	return false, nil
}

func initializationOperatingSystem() (domain.NativeHostOS, error) {
	info, err := os.Stat("/etc/os-release")
	if err != nil || !info.Mode().IsRegular() {
		return domain.NativeHostOS{}, fmt.Errorf("Native profile requires a regular /etc/os-release")
	}
	file, err := os.Open("/etc/os-release")
	if err != nil {
		return domain.NativeHostOS{}, fmt.Errorf("open Native operating system identity: %w", err)
	}
	defer file.Close()
	values := make(map[string]string)
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 4096), 64<<10)
	for scanner.Scan() {
		key, value, found := strings.Cut(scanner.Text(), "=")
		if found && (key == "ID" || key == "VERSION_ID") {
			values[key] = strings.Trim(value, `"'`)
		}
	}
	if err := scanner.Err(); err != nil {
		return domain.NativeHostOS{}, fmt.Errorf("read Native operating system identity: %w", err)
	}
	operatingSystem := domain.NativeHostOS{ID: values["ID"], VersionID: values["VERSION_ID"]}
	if err := operatingSystem.Validate(); err != nil {
		return domain.NativeHostOS{}, err
	}
	return operatingSystem, nil
}

func installNativeDependencies(ctx context.Context, operatingSystem domain.NativeHostOS) error {
	firmwarePackage := "ovmf"
	qemuPackage := "qemu-system-x86"
	if runtime.GOARCH == "arm64" {
		firmwarePackage = "qemu-efi-aarch64"
		qemuPackage = "qemu-system-arm"
	}
	switch operatingSystem.ID {
	case "debian", "ubuntu":
		if !commandAvailable("apt-get") {
			return fmt.Errorf("supported Debian/Ubuntu Host requires apt-get")
		}
		environment := []string{"DEBIAN_FRONTEND=noninteractive"}
		if err := runHostCommand(ctx, environment, "apt-get", "update"); err != nil {
			return fmt.Errorf("update Native dependency index: %w", err)
		}
		if err := runHostCommand(ctx, environment, "apt-get", "install", "-y", "--no-install-recommends",
			qemuPackage, "qemu-utils", "libvirt-daemon-system", "libvirt-clients", firmwarePackage,
			"xorriso", "sudo", "rclone", "rsync", "openssh-client", "ksmtuned"); err != nil {
			return fmt.Errorf("install Native dependencies: %w", err)
		}
	case "almalinux", "rocky":
		if !commandAvailable("dnf") {
			return fmt.Errorf("supported EL9 Host requires dnf")
		}
		firmwarePackage = "edk2-ovmf"
		if runtime.GOARCH == "arm64" {
			firmwarePackage = "edk2-aarch64"
		}
		if !commandAvailable("rclone") {
			if err := runHostCommand(ctx, nil, "dnf", "install", "-y", "epel-release"); err != nil {
				return fmt.Errorf("enable Native EPEL dependency repository: %w", err)
			}
		}
		if err := runHostCommand(ctx, nil, "dnf", "install", "-y", "qemu-kvm", "libvirt", "libvirt-client",
			"libvirt-daemon-kvm", firmwarePackage, "xorriso", "sudo", "rclone", "rsync", "openssh-clients", "ksmtuned"); err != nil {
			return fmt.Errorf("install Native dependencies: %w", err)
		}
	default:
		return fmt.Errorf("unsupported Native profile operating system %s %s",
			operatingSystem.ID, operatingSystem.VersionID)
	}
	return nil
}

func activateLibvirt(ctx context.Context) error {
	if systemctlSucceeds(ctx, "is-active", "--quiet", "libvirtd.service") ||
		systemctlSucceeds(ctx, "is-enabled", "--quiet", "libvirtd.service") ||
		systemctlSucceeds(ctx, "is-enabled", "--quiet", "libvirtd.socket") {
		unit := "libvirtd.socket"
		if systemctlSucceeds(ctx, "cat", "libvirtd.service") {
			unit = "libvirtd.service"
		}
		if err := runHostCommand(ctx, nil, "systemctl", "enable", "--now", unit); err != nil {
			return fmt.Errorf("enable %s: %w", unit, err)
		}
		return nil
	}
	if systemctlSucceeds(ctx, "cat", "virtqemud.socket") {
		units := make([]string, 0, 8)
		for _, driver := range []string{"qemu", "network", "nodedev", "nwfilter", "secret", "storage", "interface"} {
			unit := "virt" + driver + "d.socket"
			if systemctlSucceeds(ctx, "cat", unit) {
				units = append(units, unit)
			}
		}
		if systemctlSucceeds(ctx, "cat", "virtproxyd.socket") {
			units = append(units, "virtproxyd.socket")
		}
		if err := runHostCommand(ctx, nil, "systemctl", append([]string{"enable", "--now"}, units...)...); err != nil {
			return fmt.Errorf("enable modular libvirt sockets: %w", err)
		}
		return nil
	}
	if systemctlSucceeds(ctx, "cat", "libvirtd.service") {
		if err := runHostCommand(ctx, nil, "systemctl", "enable", "--now", "libvirtd.service"); err != nil {
			return fmt.Errorf("enable libvirtd.service: %w", err)
		}
		return nil
	}
	return fmt.Errorf("no supported libvirt daemon mode is installed")
}

func systemctlSucceeds(ctx context.Context, arguments ...string) bool {
	command := exec.CommandContext(ctx, "systemctl", arguments...)
	command.Stdout = io.Discard
	command.Stderr = io.Discard
	return command.Run() == nil
}

func fileExecutable(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular() && info.Mode().Perm()&0o111 != 0
}

func socketAvailable(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode()&os.ModeSocket != 0
}
