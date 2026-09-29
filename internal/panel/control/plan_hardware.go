package control

import (
	"context"
	"fmt"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/nodeproto"
	"github.com/Ithildur/virtoka/internal/panel/store"
)

func (service *ManagementService) planHardware(ctx context.Context, actor domain.AuthPrincipal, id domain.ServerID, revision domain.PlanRevisionID, configs *ConfigurationService) (store.PlanHardware, error) {
	var target store.PlanHardware
	facts, err := service.store.ServerAccessFacts(ctx, id, service.now(), actor)
	if err != nil {
		return target, err
	}
	if facts.InstallationPending && !facts.ActiveOperationLock && !facts.Server.Suspended && facts.Server.AdministrativeState == domain.AdministrativeStateEnabled {
		target.Preallocation = true
		return target, nil
	}
	if facts.Binding == nil || facts.ActiveOperationLock || facts.Server.Suspended || facts.Server.AdministrativeState == domain.AdministrativeStateHeld {
		return target, fmt.Errorf("%w: server is locked or has no current binding", store.ErrConflict)
	}
	plan, err := service.store.GetPlanRevision(ctx, revision)
	if err != nil {
		return target, err
	}
	target.RetainsQoS = plan.Spec.QoS != facts.PlanRevision.Spec.QoS
	binding := *facts.Binding
	target.Generation = binding.Generation
	volumes, err := service.store.ListServerVolumes(ctx, id)
	if err != nil {
		return target, err
	}
	var system domain.ServerVolume
	var other domain.Bytes
	for _, volume := range volumes {
		switch volume.Role {
		case "system":
			system = volume
		case "data":
			other += volume.SizeBytes
		}
	}
	res := plan.Spec.Resources
	if system.ID == "" || res.StorageBytes < system.SizeBytes+other {
		return target, fmt.Errorf("%w: new storage allowance cannot contain existing disks", store.ErrConflict)
	}
	if size := res.StorageBytes - other; size > system.SizeBytes {
		if err := AuthorizeServer(actor, facts, domain.ActionServerVolumeGrow); err != nil {
			return target, err
		}
		target.Growth = domain.GrowVolumeIntent{VolumeID: system.ID, RequestedSize: size}
	}
	if facts.CurrentResources.VCPUs == res.VCPUs && facts.CurrentResources.MemoryBytes == res.MemoryBytes &&
		facts.PlanRevision.Spec.Resources.VCPUs == res.VCPUs && facts.PlanRevision.Spec.Resources.MemoryBytes == res.MemoryBytes {
		return target, nil
	}
	current, err := configs.Current(ctx, actor, id)
	if err != nil {
		return target, err
	}
	if current.ProviderLock != "" || len(current.PendingFields) != 0 || current.BindingGeneration != binding.Generation {
		return target, ErrConfigChanged
	}
	desired := current.Current
	switch current.Current.Kind() {
	case domain.ServerKindNativeQEMU:
		value := current.Current.Native.Clone()
		value.Resources.VCPUsMaximum = max(value.Resources.VCPUsMaximum, res.VCPUs)
		value.Resources.MemoryMaximumBytes = max(value.Resources.MemoryMaximumBytes, res.MemoryBytes)
		value.Resources.VCPUs, value.Resources.MemoryBytes = res.VCPUs, res.MemoryBytes
		desired.Native = &value
	case domain.ServerKindPVEQEMU:
		spec := *desired.PVE
		vm := *spec.PVEQEMU
		vm.QEMU.VCPUs, vm.QEMU.MemoryBytes = res.VCPUs, res.MemoryBytes
		spec.PVEQEMU = &vm
		desired.PVE = &spec
	case domain.ServerKindPVELXC:
		spec := *desired.PVE
		ct := *spec.PVELXC
		ct.Cores, ct.MemoryBytes = res.VCPUs, res.MemoryBytes
		spec.PVELXC = &ct
		desired.PVE = &spec
	}
	if len(configurationChanges(current.Current, desired, domain.PowerStateUnknown)) == 0 {
		return target, nil
	}
	if err := AuthorizeServer(actor, facts, domain.ActionServerConfigure); err != nil {
		return target, err
	}
	if err := desired.Validate(); err != nil {
		return target, fmt.Errorf("%w: %v", store.ErrInvalid, err)
	}
	digest, err := configurationPlanDigest(nodeproto.ServerTarget{ServerID: id, IncarnationID: binding.IncarnationID, PVE: binding.PVE, Native: binding.Native}, current.Revision, current.ProviderRevision, current.Current, desired)
	if err != nil {
		return target, err
	}
	target.Configuration = &domain.ServerConfigurationChange{CurrentRevision: current.Revision, CurrentProviderRevision: current.ProviderRevision, PlanDigest: digest, Desired: desired}
	target.Resources = configurationResources(desired, facts.CurrentResources)
	return target, nil
}
