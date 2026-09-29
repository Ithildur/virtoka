package nodeproto

import (
	"fmt"
	"slices"

	"github.com/Ithildur/virtoka/internal/domain"
)

// NativeProvision derives the single target configuration used for activation and crash recovery.
func (request CrossMigrationDestinationRequest) NativeProvision() (NativeProvisionRequest, error) {
	if request.Native == nil {
		return NativeProvisionRequest{}, fmt.Errorf("invalid Native migration provision contract")
	}
	disks := slices.Clone(request.Source.Disks)
	slices.SortFunc(disks, func(left, right CrossMigrationDisk) int {
		return int(left.DeviceIndex) - int(right.DeviceIndex)
	})
	var system NativeProvisionVolume
	data := make([]NativeProvisionVolume, 0, len(disks)-1)
	for _, disk := range disks {
		if disk.NativeDestination == nil {
			return NativeProvisionRequest{}, fmt.Errorf("invalid Native migration provision contract")
		}
		if disk.Role == "system" {
			system = *disk.NativeDestination
		} else {
			data = append(data, *disk.NativeDestination)
		}
	}
	if system.VolumeID == "" {
		return NativeProvisionRequest{}, fmt.Errorf("invalid Native migration provision contract")
	}
	config := request.Source.Configuration
	provision := NativeProvisionRequest{
		Operation: request.Operation, Target: request.Source.ReplacementTarget,
		Source: NativeProvisionSource{Location: system.Location,
			ObjectPath: system.ObjectPath, Format: system.Format},
		SystemVolume: system, DataVolumes: data, CloudInitVolume: request.Native.CloudInitVolume,
		Name: config.Name, Description: config.Description, Tags: slices.Clone(config.Tags),
		Architecture: config.Architecture, Machine: request.Native.Machine,
		VCPUs: config.VCPUs, MemoryBytes: config.MemoryBytes, CPUType: config.CPUType,
		OS: config.OS, Hardware: config.Hardware,
		BootOrder: []domain.NativeBootDevice{domain.NativeBootSystemDisk}, OnBoot: config.OnBoot,
		GuestAgent: config.GuestAgent, NICs: slices.Clone(request.Native.NICs), Imported: true,
	}
	digest, err := NativeProvisionInputDigest(provision)
	if err != nil {
		return NativeProvisionRequest{}, err
	}
	provision.Operation.InputDigest = digest
	if provision.Validate() != nil {
		return NativeProvisionRequest{}, fmt.Errorf("invalid Native migration provision contract")
	}
	return provision, nil
}
