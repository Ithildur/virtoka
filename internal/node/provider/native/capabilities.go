package native

import (
	"encoding/xml"
	"fmt"
	"slices"
	"strings"

	"github.com/Ithildur/virtoka/internal/domain"
)

const maximumLibvirtCapabilityDocument = 4 << 20

type nativeHostCapabilityFacts struct {
	SecurityDriver string
	HostCPU        domain.NativeHostCPU
	Machines       []domain.NativeMachineCapability
	Migration      domain.NativeMigrationCapability
}

type nativeMachineIdentity struct {
	Architecture string
	Machine      string
}

// readNativeHostCapabilities keeps libvirt XML at the Provider boundary and
// returns exact machine ABIs for provisioning and migration.
func readNativeHostCapabilities(session Session, document string) (nativeHostCapabilityFacts, error) {
	securityDriver, hostCPU, machines, migration, err := parseConnectCapabilities(document)
	if err != nil {
		return nativeHostCapabilityFacts{}, err
	}
	facts := nativeHostCapabilityFacts{SecurityDriver: securityDriver, HostCPU: hostCPU, Migration: migration}
	for _, machine := range machines {
		document, err := session.DomainCapabilities(machine.Architecture, machine.Machine)
		if err != nil {
			return nativeHostCapabilityFacts{}, fmt.Errorf("read Native domain capabilities for %s/%s: %w",
				machine.Architecture, machine.Machine, err)
		}
		capability, err := parseDomainCapabilities(document, machine, hostCPU)
		if err != nil {
			// Some historical machine ABIs lack a usable KVM CPU or firmware.
			continue
		}
		facts.Machines = append(facts.Machines, capability)
	}
	slices.SortFunc(facts.Machines, func(left, right domain.NativeMachineCapability) int {
		if compared := strings.Compare(left.Architecture, right.Architecture); compared != 0 {
			return compared
		}
		return strings.Compare(left.Machine, right.Machine)
	})
	return facts, nil
}

// readNativeMachineCapability repeats the live Host and machine evidence at a
// write boundary. The Host CPU fact is required to prove product CPU aliases;
// domainCapabilities alone cannot prove the underlying CPUID baseline.
func readNativeMachineCapability(session Session, expected nativeMachineIdentity) (domain.NativeMachineCapability, error) {
	document, err := session.Capabilities()
	if err != nil {
		return domain.NativeMachineCapability{}, err
	}
	_, hostCPU, machines, _, err := parseConnectCapabilities(document)
	if err != nil || !slices.Contains(machines, expected) {
		return domain.NativeMachineCapability{}, fmt.Errorf("Native machine capability is unavailable")
	}
	document, err = session.DomainCapabilities(expected.Architecture, expected.Machine)
	if err != nil {
		return domain.NativeMachineCapability{}, err
	}
	return parseDomainCapabilities(document, expected, hostCPU)
}

func parseConnectCapabilities(document string) (string, domain.NativeHostCPU, []nativeMachineIdentity,
	domain.NativeMigrationCapability, error) {
	if document == "" || len(document) > maximumLibvirtCapabilityDocument {
		return "", domain.NativeHostCPU{}, nil, domain.NativeMigrationCapability{}, fmt.Errorf("Native libvirt capabilities are invalid")
	}
	var parsed struct {
		XMLName xml.Name `xml:"capabilities"`
		Host    struct {
			CPU struct {
				Architecture string `xml:"arch"`
				Model        string `xml:"model"`
				Vendor       string `xml:"vendor"`
				Features     []struct {
					Name string `xml:"name,attr"`
				} `xml:"feature"`
			} `xml:"cpu"`
			Security []struct {
				Model string `xml:"model"`
			} `xml:"secmodel"`
			Migration struct {
				Live       *struct{} `xml:"live"`
				Transports []string  `xml:"uri_transports>uri_transport"`
			} `xml:"migration_features"`
		} `xml:"host"`
		Guests []struct {
			OSType string `xml:"os_type"`
			Arch   struct {
				Name     string `xml:"name,attr"`
				Machines []struct {
					Canonical string `xml:"canonical,attr"`
					Name      string `xml:",chardata"`
				} `xml:"machine"`
				Domains []struct {
					Type string `xml:"type,attr"`
				} `xml:"domain"`
			} `xml:"arch"`
		} `xml:"guest"`
	}
	if err := xml.Unmarshal([]byte(document), &parsed); err != nil || parsed.XMLName.Local != "capabilities" ||
		len(parsed.Host.CPU.Features) > 1024 || len(parsed.Host.Security) > 16 || len(parsed.Guests) > 32 {
		return "", domain.NativeHostCPU{}, nil, domain.NativeMigrationCapability{}, fmt.Errorf("Native libvirt capabilities are invalid")
	}
	hostCPU := domain.NativeHostCPU{Architecture: strings.TrimSpace(parsed.Host.CPU.Architecture),
		Model: strings.TrimSpace(parsed.Host.CPU.Model), Vendor: strings.TrimSpace(parsed.Host.CPU.Vendor),
		Features: make([]string, 0, len(parsed.Host.CPU.Features))}
	for _, feature := range parsed.Host.CPU.Features {
		hostCPU.Features = append(hostCPU.Features, strings.TrimSpace(feature.Name))
	}
	slices.Sort(hostCPU.Features)
	hostCPU.Features = slices.Compact(hostCPU.Features)
	if hostCPU.Validate() != nil {
		return "", domain.NativeHostCPU{}, nil, domain.NativeMigrationCapability{}, fmt.Errorf("Native Host CPU capability is invalid")
	}
	securityDriver := "none"
	for _, security := range parsed.Host.Security {
		if security.Model == "apparmor" || security.Model == "selinux" {
			securityDriver = security.Model
			break
		}
	}
	transports := make([]string, 0, len(parsed.Host.Migration.Transports))
	for _, transport := range parsed.Host.Migration.Transports {
		transport = strings.TrimSpace(transport)
		if transport != "" {
			transports = append(transports, transport)
		}
	}
	slices.Sort(transports)
	transports = slices.Compact(transports)
	migration := domain.NativeMigrationCapability{Live: parsed.Host.Migration.Live != nil,
		Transports: transports}
	if migration.Validate() != nil {
		return "", domain.NativeHostCPU{}, nil, domain.NativeMigrationCapability{},
			fmt.Errorf("Native migration capability is invalid")
	}
	seen := make(map[nativeMachineIdentity]struct{})
	machines := make([]nativeMachineIdentity, 0, 32)
	for _, guest := range parsed.Guests {
		if guest.OSType != "hvm" || len(guest.Arch.Machines) > 256 || len(guest.Arch.Domains) > 16 {
			continue
		}
		kvm := false
		for _, backend := range guest.Arch.Domains {
			if backend.Type == "kvm" {
				kvm = true
				break
			}
		}
		if !kvm {
			continue
		}
		for _, reported := range guest.Arch.Machines {
			machine := strings.TrimSpace(reported.Canonical)
			if machine == "" {
				machine = strings.TrimSpace(reported.Name)
			}
			identity := nativeMachineIdentity{Architecture: guest.Arch.Name, Machine: machine}
			if !domain.ValidNativeMachineABI(identity.Architecture, identity.Machine) {
				continue
			}
			if _, duplicate := seen[identity]; duplicate {
				continue
			}
			seen[identity] = struct{}{}
			machines = append(machines, identity)
			if len(machines) > domain.MaxNativeMachineCapabilities {
				return "", domain.NativeHostCPU{}, nil, domain.NativeMigrationCapability{}, fmt.Errorf("Native machine capability set exceeds the supported bound")
			}
		}
	}
	slices.SortFunc(machines, func(left, right nativeMachineIdentity) int {
		if compared := strings.Compare(left.Architecture, right.Architecture); compared != 0 {
			return compared
		}
		return strings.Compare(left.Machine, right.Machine)
	})
	return securityDriver, hostCPU, machines, migration, nil
}

type domainCapabilityEnumXML struct {
	Name   string   `xml:"name,attr"`
	Values []string `xml:"value"`
}

func parseDomainCapabilities(document string, expected nativeMachineIdentity,
	hostCPUs ...domain.NativeHostCPU) (domain.NativeMachineCapability, error) {
	if document == "" || len(document) > maximumLibvirtCapabilityDocument {
		return domain.NativeMachineCapability{}, fmt.Errorf("Native domain capabilities are invalid")
	}
	var parsed struct {
		XMLName xml.Name `xml:"domainCapabilities"`
		Domain  string   `xml:"domain"`
		Machine string   `xml:"machine"`
		Arch    string   `xml:"arch"`
		VCPU    struct {
			Maximum uint32 `xml:"max,attr"`
		} `xml:"vcpu"`
		OS struct {
			Supported string                    `xml:"supported,attr"`
			Enums     []domainCapabilityEnumXML `xml:"enum"`
			Loader    struct {
				Supported string                    `xml:"supported,attr"`
				Enums     []domainCapabilityEnumXML `xml:"enum"`
			} `xml:"loader"`
		} `xml:"os"`
		CPU struct {
			Modes []struct {
				Name      string                    `xml:"name,attr"`
				Supported string                    `xml:"supported,attr"`
				Enums     []domainCapabilityEnumXML `xml:"enum"`
				Models    []struct {
					Fallback string `xml:"fallback,attr"`
					Usable   string `xml:"usable,attr"`
					Value    string `xml:",chardata"`
				} `xml:"model"`
			} `xml:"mode"`
		} `xml:"cpu"`
		Devices struct {
			Disk struct {
				Supported string                    `xml:"supported,attr"`
				Enums     []domainCapabilityEnumXML `xml:"enum"`
			} `xml:"disk"`
			Interface struct {
				Supported string `xml:"supported,attr"`
			} `xml:"interface"`
			Graphics struct {
				Supported string                    `xml:"supported,attr"`
				Enums     []domainCapabilityEnumXML `xml:"enum"`
			} `xml:"graphics"`
			TPM struct {
				Supported string                    `xml:"supported,attr"`
				Enums     []domainCapabilityEnumXML `xml:"enum"`
			} `xml:"tpm"`
			Channel struct {
				Supported string                    `xml:"supported,attr"`
				Enums     []domainCapabilityEnumXML `xml:"enum"`
			} `xml:"channel"`
		} `xml:"devices"`
		IOThreads struct {
			Supported string `xml:"supported,attr"`
		} `xml:"iothreads"`
		Features struct {
			Backup struct {
				Supported string `xml:"supported,attr"`
			} `xml:"backup"`
		} `xml:"features"`
	}
	if err := xml.Unmarshal([]byte(document), &parsed); err != nil ||
		parsed.XMLName.Local != "domainCapabilities" || parsed.Domain != "kvm" ||
		parsed.Arch != expected.Architecture || parsed.Machine != expected.Machine ||
		len(parsed.OS.Enums) > 32 || len(parsed.OS.Loader.Enums) > 32 ||
		len(parsed.CPU.Modes) > 32 || len(parsed.Devices.Disk.Enums) > 32 ||
		len(parsed.Devices.Graphics.Enums) > 32 || len(parsed.Devices.TPM.Enums) > 32 ||
		len(parsed.Devices.Channel.Enums) > 32 {
		return domain.NativeMachineCapability{}, fmt.Errorf("Native domain capabilities for %s/%s are invalid",
			expected.Architecture, expected.Machine)
	}
	capability := domain.NativeMachineCapability{Architecture: parsed.Arch, Machine: parsed.Machine,
		MaximumVCPUs: parsed.VCPU.Maximum, Backup: parsed.Features.Backup.Supported == "yes"}
	hostModelType := ""
	for _, mode := range parsed.CPU.Modes {
		if mode.Supported != "yes" {
			continue
		}
		switch mode.Name {
		case "host-model":
			capability.HostModel = true
			if len(mode.Models) == 1 {
				hostModelType, _ = pveCPUType(parsed.Arch, mode.Models[0].Value)
			}
		case "custom":
			for _, model := range mode.Models {
				if model.Usable != "yes" {
					continue
				}
				if cpuType, ok := pveCPUType(parsed.Arch, model.Value); ok {
					capability.CPUTypes = append(capability.CPUTypes, cpuType)
				}
			}
		case "host-passthrough":
			capability.CPUTypes = append(capability.CPUTypes, "host")
			capability.HostPassthroughMigratable = slices.Contains(
				enumValues(mode.Enums, "hostPassthroughMigratable"), "on")
		case "maximum":
			capability.CPUTypes = append(capability.CPUTypes, "max")
			capability.MaximumMigratable = slices.Contains(
				enumValues(mode.Enums, "maximumMigratable"), "on")
		}
	}
	if parsed.Arch == "x86_64" && slices.Contains(capability.CPUTypes, "qemu64") &&
		len(hostCPUs) == 1 && hostSupportsPortableV2AES(hostCPUs[0]) {
		capability.CPUTypes = append(capability.CPUTypes, domain.CPUTypePortableV2AES)
	}
	if parsed.OS.Supported == "yes" && parsed.Devices.Disk.Supported == "yes" &&
		parsed.Devices.Interface.Supported == "yes" {
		for _, value := range enumValues(parsed.OS.Enums, "firmware") {
			switch value {
			case "bios":
				capability.Firmwares = append(capability.Firmwares, "bios")
			case "efi":
				capability.Firmwares = append(capability.Firmwares, "uefi")
			}
		}
	}
	capability.SecureBoot = parsed.OS.Loader.Supported == "yes" &&
		slices.Contains(enumValues(parsed.OS.Loader.Enums, "features"), "secure-boot")
	if parsed.Devices.Disk.Supported == "yes" {
		for _, bus := range enumValues(parsed.Devices.Disk.Enums, "bus") {
			if slices.Contains([]string{"fdc", "ide", "sata", "scsi", "sd", "usb", "virtio", "xen"}, bus) {
				capability.DiskBuses = append(capability.DiskBuses, bus)
			}
		}
	}
	capability.IOThreads = parsed.IOThreads.Supported == "yes"
	capability.GuestAgentChannel = parsed.Devices.Channel.Supported == "yes" &&
		slices.Contains(enumValues(parsed.Devices.Channel.Enums, "type"), "unix")
	if parsed.Devices.TPM.Supported == "yes" {
		for _, value := range enumValues(parsed.Devices.TPM.Enums, "model") {
			if value == "tpm-crb" || value == "tpm-tis" {
				capability.TPMModels = append(capability.TPMModels, value)
			}
		}
		for _, backend := range enumValues(parsed.Devices.TPM.Enums, "backendModel") {
			if backend == "emulator" || backend == "external" || backend == "passthrough" {
				capability.TPMBackends = append(capability.TPMBackends, backend)
			}
		}
		for _, version := range enumValues(parsed.Devices.TPM.Enums, "backendVersion") {
			if version == "1.2" || version == "2.0" {
				capability.TPMVersions = append(capability.TPMVersions, version)
			}
		}
	}
	capability.VNC = parsed.Devices.Graphics.Supported == "yes" &&
		slices.Contains(enumValues(parsed.Devices.Graphics.Enums, "type"), "vnc")
	slices.Sort(capability.CPUTypes)
	capability.CPUTypes = slices.Compact(capability.CPUTypes)
	if slices.Contains(capability.CPUTypes, domain.CPUTypePortableV2AES) {
		capability.DefaultCPUType = domain.CPUTypePortableV2AES
	} else if parsed.Arch == "aarch64" && slices.Contains(capability.CPUTypes, "host") {
		// QEMU's named ARM CPU models generally cannot be used with KVM. Keep the
		// public default aligned with PVE and use the probed host CPU instead.
		capability.DefaultCPUType = "host"
	} else if slices.Contains(capability.CPUTypes, hostModelType) {
		capability.DefaultCPUType = hostModelType
	} else if parsed.Arch == "x86_64" && slices.Contains(capability.CPUTypes, "kvm64") {
		capability.DefaultCPUType = "kvm64"
	} else if parsed.Arch == "aarch64" && slices.Contains(capability.CPUTypes, "cortex-a57") {
		capability.DefaultCPUType = "cortex-a57"
	} else if len(capability.CPUTypes) != 0 {
		capability.DefaultCPUType = capability.CPUTypes[0]
	}
	slices.Sort(capability.Firmwares)
	capability.Firmwares = slices.Compact(capability.Firmwares)
	slices.Sort(capability.DiskBuses)
	capability.DiskBuses = slices.Compact(capability.DiskBuses)
	slices.Sort(capability.TPMModels)
	capability.TPMModels = slices.Compact(capability.TPMModels)
	slices.Sort(capability.TPMBackends)
	capability.TPMBackends = slices.Compact(capability.TPMBackends)
	slices.Sort(capability.TPMVersions)
	capability.TPMVersions = slices.Compact(capability.TPMVersions)
	if err := capability.Validate(); err != nil {
		return domain.NativeMachineCapability{}, fmt.Errorf("Native domain capabilities for %s/%s are unsupported: %w",
			expected.Architecture, expected.Machine, err)
	}
	return capability, nil
}

func hostSupportsPortableV2AES(cpu domain.NativeHostCPU) bool {
	if cpu.Validate() != nil || cpu.Architecture != "x86_64" {
		return false
	}
	for _, feature := range domain.PortableV2AESCPUFeatures() {
		if !slices.Contains(cpu.Features, feature.Name) {
			return false
		}
	}
	return true
}

func portableV2AESFeatures() []domain.NativeCPUFeature {
	return domain.PortableV2AESCPUFeatures()
}

// pveCPUType maps only libvirt models which have a PVE/QEMU public name. PVE
// x86 model names are QEMU model names; PVE's ARM names differ in case and its
// supported set is intentionally narrower than libvirt's CPU map.
func pveCPUType(architecture, model string) (string, bool) {
	model = strings.TrimSpace(model)
	switch architecture {
	case "x86_64":
		return model, model != "host" && model != "max" && domain.ValidCPUType(model)
	case "aarch64":
		cpuType, exists := map[string]string{
			"a64fx":       "a64fx",
			"cortex-a35":  "cortex-a35",
			"cortex-a53":  "cortex-a53",
			"cortex-a55":  "cortex-a55",
			"cortex-a57":  "cortex-a57",
			"cortex-a710": "cortex-a710",
			"cortex-a72":  "cortex-a72",
			"cortex-a76":  "cortex-a76",
			"Neoverse-N1": "neoverse-n1",
			"Neoverse-N2": "neoverse-n2",
			"Neoverse-V1": "neoverse-v1",
		}[model]
		return cpuType, exists
	default:
		return "", false
	}
}

func libvirtCPUModel(architecture, cpuType string) (string, bool) {
	switch architecture {
	case "x86_64":
		if cpuType == domain.CPUTypePortableV2AES {
			return "qemu64", true
		}
		return cpuType, cpuType != "host" && cpuType != "max" && domain.ValidCPUType(cpuType)
	case "aarch64":
		model, exists := map[string]string{
			"a64fx":       "a64fx",
			"cortex-a35":  "cortex-a35",
			"cortex-a53":  "cortex-a53",
			"cortex-a55":  "cortex-a55",
			"cortex-a57":  "cortex-a57",
			"cortex-a710": "cortex-a710",
			"cortex-a72":  "cortex-a72",
			"cortex-a76":  "cortex-a76",
			"neoverse-n1": "Neoverse-N1",
			"neoverse-n2": "Neoverse-N2",
			"neoverse-v1": "Neoverse-V1",
		}[cpuType]
		return model, exists
	default:
		return "", false
	}
}

func enumValues(enums []domainCapabilityEnumXML, name string) []string {
	for _, item := range enums {
		if item.Name == name {
			values := slices.Clone(item.Values)
			for index := range values {
				values[index] = strings.TrimSpace(values[index])
			}
			slices.Sort(values)
			return slices.Compact(values)
		}
	}
	return nil
}
