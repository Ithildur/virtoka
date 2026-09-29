package domain

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"
)

var (
	nativeI440FXMachinePattern = regexp.MustCompile(`^pc-i440fx-[0-9]+(?:\.[0-9]+)+$`)
	nativeQ35MachinePattern    = regexp.MustCompile(`^pc-q35-[0-9]+(?:\.[0-9]+)+$`)
	nativeVirtMachinePattern   = regexp.MustCompile(`^virt-[0-9]+(?:\.[0-9]+)+$`)
	nativeHostCPUToken         = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.:+-]{0,127}$`)
	nativeHostOSIDPattern      = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,31}$`)
	nativeHostOSVersion        = regexp.MustCompile(`^[0-9][0-9.]{0,31}$`)
)

// NativeHostOS is the exact distro identity read from /etc/os-release. An
// unsupported but syntactically valid OS remains discoverable; it cannot
// receive canonical placement.
type NativeHostOS struct {
	ID        string `json:"id"`
	VersionID string `json:"version_id"`
}

func (operatingSystem NativeHostOS) Validate() error {
	if !nativeHostOSIDPattern.MatchString(operatingSystem.ID) ||
		!nativeHostOSVersion.MatchString(operatingSystem.VersionID) {
		return fmt.Errorf("Native Host operating system identity is invalid")
	}
	return nil
}

// Supported reports the same explicit installation contract enforced by the
// Node installer; it never infers support from a kernel or package version.
func (operatingSystem NativeHostOS) Supported() bool {
	if operatingSystem.Validate() != nil {
		return false
	}
	major := strings.SplitN(operatingSystem.VersionID, ".", 2)[0]
	switch operatingSystem.ID {
	case "debian":
		return major == "12" || major == "13"
	case "ubuntu":
		return operatingSystem.VersionID == "24.04" || operatingSystem.VersionID == "26.04"
	case "almalinux", "rocky":
		return major == "9"
	default:
		return false
	}
}

// NativeMigrationCapability is the bounded migration fact libvirt reports
// for one Host. A planner still has to prove VM ABI and destination equality.
type NativeMigrationCapability struct {
	Live       bool     `json:"live"`
	Transports []string `json:"transports"`
}

func (capability NativeMigrationCapability) Validate() error {
	if len(capability.Transports) > 16 || !slices.IsSorted(capability.Transports) ||
		hasDuplicate(capability.Transports) {
		return fmt.Errorf("Native migration capability is invalid")
	}
	for _, transport := range capability.Transports {
		if !nativeHostCPUToken.MatchString(transport) {
			return fmt.Errorf("Native migration transport is invalid")
		}
	}
	return nil
}

// NativeHostCPU is the typed libvirt Host CPU fact used as explicit evidence
// for host/max CPU migration. It is not a user-selectable CPU model list.
type NativeHostCPU struct {
	Architecture string   `json:"architecture"`
	Model        string   `json:"model"`
	Vendor       string   `json:"vendor,omitempty"`
	Features     []string `json:"features"`
}

func (cpu NativeHostCPU) Validate() error {
	if (cpu.Architecture != "x86_64" && cpu.Architecture != "aarch64") ||
		!nativeHostCPUToken.MatchString(cpu.Model) ||
		cpu.Vendor != "" && !nativeHostCPUToken.MatchString(cpu.Vendor) ||
		len(cpu.Features) > 1024 || !slices.IsSorted(cpu.Features) || hasDuplicate(cpu.Features) {
		return fmt.Errorf("Native Host CPU capability is invalid")
	}
	for _, feature := range cpu.Features {
		if !nativeHostCPUToken.MatchString(feature) {
			return fmt.Errorf("Native Host CPU feature is invalid")
		}
	}
	return nil
}

// Digest is the conservative migration-equivalence identity of a Host CPU.
func (cpu NativeHostCPU) Digest() (string, error) {
	if err := cpu.Validate(); err != nil {
		return "", err
	}
	raw, err := json.Marshal(cpu)
	if err != nil {
		return "", err
	}
	digest := sha256.Sum256(raw)
	return "sha256:" + hex.EncodeToString(digest[:]), nil
}

// NativeMachineCapability is one exact guest ABI that libvirt reported for a
// Host. It contains only platform-supported choices; emulator paths and raw
// domain-capabilities XML remain inside the Native Provider boundary.
type NativeMachineCapability struct {
	Architecture              string   `json:"architecture"`
	Machine                   string   `json:"machine"`
	MaximumVCPUs              uint32   `json:"maximum_vcpus"`
	CPUTypes                  []string `json:"cpu_types"`
	DefaultCPUType            string   `json:"default_cpu_type"`
	HostModel                 bool     `json:"host_model,omitzero"`
	HostPassthroughMigratable bool     `json:"host_passthrough_migratable"`
	MaximumMigratable         bool     `json:"maximum_migratable"`
	Firmwares                 []string `json:"firmwares"`
	SecureBoot                bool     `json:"secure_boot"`
	DiskBuses                 []string `json:"disk_buses"`
	IOThreads                 bool     `json:"io_threads"`
	GuestAgentChannel         bool     `json:"guest_agent_channel"`
	TPMModels                 []string `json:"tpm_models"`
	TPMBackends               []string `json:"tpm_backends"`
	TPMVersions               []string `json:"tpm_versions"`
	VNC                       bool     `json:"vnc"`
	Backup                    bool     `json:"backup"`
}

// Validate checks the bounded canonical Host capability fact.
func (capability NativeMachineCapability) Validate() error {
	if !ValidNativeMachineABI(capability.Architecture, capability.Machine) ||
		capability.MaximumVCPUs == 0 || capability.MaximumVCPUs > 4096 ||
		len(capability.CPUTypes) == 0 || len(capability.CPUTypes) > 512 ||
		len(capability.Firmwares) == 0 || len(capability.Firmwares) > 4 ||
		len(capability.DiskBuses) > 16 || len(capability.TPMModels) > 8 ||
		len(capability.TPMBackends) > 8 || len(capability.TPMVersions) > 8 ||
		!slices.IsSorted(capability.CPUTypes) || !slices.IsSorted(capability.Firmwares) ||
		!slices.IsSorted(capability.DiskBuses) || !slices.IsSorted(capability.TPMModels) ||
		!slices.IsSorted(capability.TPMBackends) || !slices.IsSorted(capability.TPMVersions) ||
		hasDuplicate(capability.CPUTypes) || hasDuplicate(capability.Firmwares) ||
		hasDuplicate(capability.DiskBuses) || hasDuplicate(capability.TPMModels) ||
		hasDuplicate(capability.TPMBackends) || hasDuplicate(capability.TPMVersions) {
		return fmt.Errorf("Native machine capability is invalid")
	}
	for _, cpuType := range capability.CPUTypes {
		if !ValidCPUType(cpuType) {
			return fmt.Errorf("Native CPU type capability is invalid")
		}
	}
	if !slices.Contains(capability.CPUTypes, capability.DefaultCPUType) {
		return fmt.Errorf("Native default CPU type capability is invalid")
	}
	for _, firmware := range capability.Firmwares {
		if firmware != "bios" && firmware != "uefi" {
			return fmt.Errorf("Native firmware capability is invalid")
		}
	}
	for _, bus := range capability.DiskBuses {
		if !slices.Contains([]string{"fdc", "ide", "sata", "scsi", "sd", "usb", "virtio", "xen"}, bus) {
			return fmt.Errorf("Native disk bus capability is invalid")
		}
	}
	for _, model := range capability.TPMModels {
		if model != "tpm-crb" && model != "tpm-tis" {
			return fmt.Errorf("Native TPM capability is invalid")
		}
	}
	for _, backend := range capability.TPMBackends {
		if backend != "emulator" && backend != "external" && backend != "passthrough" {
			return fmt.Errorf("Native TPM backend capability is invalid")
		}
	}
	for _, version := range capability.TPMVersions {
		if version != "1.2" && version != "2.0" {
			return fmt.Errorf("Native TPM version capability is invalid")
		}
	}
	if capability.SecureBoot && !slices.Contains(capability.Firmwares, "uefi") {
		return fmt.Errorf("Native Secure Boot capability lacks UEFI")
	}
	if capability.HostPassthroughMigratable && !slices.Contains(capability.CPUTypes, "host") ||
		capability.MaximumMigratable && !slices.Contains(capability.CPUTypes, "max") {
		return fmt.Errorf("Native CPU migration capability lacks its CPU type")
	}
	return nil
}

// SupportsCPU reports whether this exact machine can materialize the requested
// canonical CPU ABI, firmware, and vCPU contract.
func (capability NativeMachineCapability) SupportsCPU(vcpus uint32, cpuType, firmware string) bool {
	return capability.supportsMachine(vcpus, firmware) && slices.Contains(capability.CPUTypes, cpuType)
}

func (capability NativeMachineCapability) supportsMachine(vcpus uint32, firmware string) bool {
	return capability.Validate() == nil && vcpus > 0 && vcpus <= capability.MaximumVCPUs && slices.Contains(capability.Firmwares, firmware)
}

// SupportsMigration checks the existing machine definition. Only live moves
// have to transfer CPU state between hypervisors.
func (capability NativeMachineCapability) SupportsMigration(config NativeConfig, live bool) bool {
	if capability.Architecture != config.Machine.Architecture || capability.Machine != config.Machine.Machine {
		return false
	}
	firmware := config.Firmware
	if !capability.supportsMachine(config.Resources.VCPUsMaximum, firmware.Type) {
		return false
	}
	if config.CPU.Mode == "host-model" {
		// Libvirt selects an unpinned host model on the destination.
		if !capability.HostModel || config.CPU.Model != "" && !slices.Contains(capability.CPUTypes, config.CPU.Model) {
			return false
		}
	} else if cpu, ok := config.CPU.CPUType(); !ok || !slices.Contains(capability.CPUTypes, cpu) {
		return false
	}
	if live && (config.CPU.Mode == "host-passthrough" && !capability.HostPassthroughMigratable ||
		config.CPU.Mode == "maximum" && !capability.MaximumMigratable) {
		return false
	}
	return firmware.TPMModel == "" || firmware.TPMVersion != "" && slices.Contains(capability.TPMModels, firmware.TPMModel) &&
		slices.Contains(capability.TPMBackends, "emulator") && slices.Contains(capability.TPMVersions, firmware.TPMVersion)
}

// SupportsGuest reports whether this machine can materialize the image's
// fixed firmware/security ABI and the selected Guest Agent channel.
func (capability NativeMachineCapability) SupportsGuest(firmware GuestFirmwareContract, guestAgent bool) bool {
	if capability.Validate() != nil || firmware.Validate() != nil ||
		!slices.Contains(capability.Firmwares, firmware.Type) ||
		guestAgent && !capability.GuestAgentChannel ||
		firmware.SecureBoot && !capability.SecureBoot {
		return false
	}
	return firmware.TPMModel == "" ||
		slices.Contains(capability.TPMModels, firmware.TPMModel) &&
			slices.Contains(capability.TPMBackends, "emulator") &&
			slices.Contains(capability.TPMVersions, firmware.TPMVersion)
}

// SupportsQEMUDisk reports whether this machine can materialize both the
// selected system-disk topology and the architecture-specific seed device.
func (capability NativeMachineCapability) SupportsQEMUDisk(policy QEMUDiskPolicy) bool {
	seedBus, _, seedOK := NativeCloudInitDiskTarget(capability.Architecture, policy.Bus, 0)
	return capability.Validate() == nil && policy.Validate() == nil && seedOK &&
		slices.Contains(capability.DiskBuses, policy.Bus) &&
		slices.Contains(capability.DiskBuses, seedBus) &&
		(!policy.IOThread || capability.IOThreads)
}

// MaxNativeMachineCapabilities bounds the combined inventory of current and legacy ABIs.
const MaxNativeMachineCapabilities = 128

// ValidNativeMachineABI includes existing i440fx guests without offering that family for new VMs.
func ValidNativeMachineABI(architecture, machine string) bool {
	return ValidNativeMachine(architecture, machine) || architecture == "x86_64" && nativeI440FXMachinePattern.MatchString(machine)
}

// ValidNativeMachine accepts only versioned canonical machine ABIs used for
// new Native VMs. Broader existing libvirt machine names remain observable as
// compatible or preserved-only configuration during adoption.
func ValidNativeMachine(architecture, machine string) bool {
	switch architecture {
	case "x86_64":
		return nativeQ35MachinePattern.MatchString(machine)
	case "aarch64":
		return nativeVirtMachinePattern.MatchString(machine)
	default:
		return false
	}
}

func hasDuplicate(values []string) bool {
	for index := 1; index < len(values); index++ {
		if values[index-1] == values[index] {
			return true
		}
	}
	return false
}
