package domain

import (
	"fmt"
)

// Capability identifies one typed Provider or Host ability.
type Capability string

const (
	CapabilityInventoryRead       Capability = "inventory.read"
	CapabilityLocalSchedules      Capability = "schedule.local"
	CapabilityServerImport        Capability = "server.import"
	CapabilityServerProvision     Capability = "server.provision"
	CapabilityServerSuspend       Capability = "server.suspend"
	CapabilityServerUnsuspend     Capability = "server.unsuspend"
	CapabilityServerStart         Capability = "server.start"
	CapabilityServerShutdown      Capability = "server.shutdown"
	CapabilityServerPowerOff      Capability = "server.power_off"
	CapabilityServerReboot        Capability = "server.reboot"
	CapabilityServerDestroy       Capability = "server.destroy"
	CapabilityServerUnlock        Capability = "server.unlock"
	CapabilityServerReinstall     Capability = "server.reinstall"
	CapabilityServerRescue        Capability = "server.rescue"
	CapabilityServerConfigure     Capability = "server.configure"
	CapabilityServerAddressRead   Capability = "server.addresses.read"
	CapabilityServerConsole       Capability = "server.console"
	CapabilityServerMigrate       Capability = "server.migrate"
	CapabilityServerPasswordReset Capability = "server.password_reset"
	CapabilityStorageWrite        Capability = "storage.write"
	CapabilityMediaRead           Capability = "media.read"
	CapabilityMediaWrite          Capability = "media.write"
	CapabilityImageImport         Capability = "image.import"
	CapabilityImageDelete         Capability = "image.delete"
	CapabilityBackupCreate        Capability = "backup.create"
	CapabilityBackupDelete        Capability = "backup.delete"
	CapabilityBackupRestore       Capability = "backup.restore"
	CapabilityNetworkRead         Capability = "network.read"
	CapabilityNetworkWrite        Capability = "network.write"
	CapabilityMetricsRead         Capability = "metrics.read"
	CapabilityMeterRead           Capability = "meter.read"
	CapabilityUsageEnforce        Capability = "usage.enforce"
	CapabilityDataTransferServe   Capability = "data_transfer.serve"
)

// CapabilitySet is a sorted, duplicate-free capability list.
type CapabilitySet []Capability

// Validate checks the canonical capability contract.
func (set CapabilitySet) Validate() error {
	for index, capability := range set {
		if !validCapability(capability) {
			return fmt.Errorf("unsupported capability %q", capability)
		}
		if index > 0 && set[index-1] >= capability {
			return fmt.Errorf("capabilities must be sorted and unique")
		}
	}
	return nil
}

// Has reports whether the set contains capability.
func (set CapabilitySet) Has(capability Capability) bool {
	for _, actual := range set {
		if actual == capability {
			return true
		}
	}
	return false
}

// ContainsAll reports whether every capability in subset is supported.
func (set CapabilitySet) ContainsAll(subset CapabilitySet) bool {
	if set.Validate() != nil || subset.Validate() != nil {
		return false
	}
	for _, capability := range subset {
		if !set.Has(capability) {
			return false
		}
	}
	return true
}

func validCapability(capability Capability) bool {
	switch capability {
	case CapabilityInventoryRead, CapabilityLocalSchedules,
		CapabilityServerImport,
		CapabilityServerProvision,
		CapabilityServerStart, CapabilityServerSuspend, CapabilityServerUnsuspend,
		CapabilityServerShutdown,
		CapabilityServerPowerOff,
		CapabilityServerReboot,
		CapabilityServerDestroy,
		CapabilityServerUnlock,
		CapabilityServerReinstall,
		CapabilityServerRescue,
		CapabilityServerConfigure,
		CapabilityServerAddressRead,
		CapabilityServerConsole,
		CapabilityServerMigrate,
		CapabilityServerPasswordReset,
		CapabilityStorageWrite,
		CapabilityMediaRead,
		CapabilityMediaWrite,
		CapabilityImageImport,
		CapabilityImageDelete,
		CapabilityBackupCreate,
		CapabilityBackupDelete,
		CapabilityBackupRestore,
		CapabilityNetworkRead,
		CapabilityNetworkWrite,
		CapabilityMetricsRead,
		CapabilityMeterRead,
		CapabilityUsageEnforce,
		CapabilityDataTransferServe:
		return true
	default:
		return false
	}
}
