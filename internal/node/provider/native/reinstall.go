package native

import (
	"context"
	"encoding/xml"
	"errors"
	"os"
	"slices"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/node/provider"
	"github.com/Ithildur/virtoka/internal/nodeproto"
)

// PrepareNativeReinstall verifies the replacement and current ownership
// before journaling a destructive dispatch. Recovery may find no domain.
func (driver *Driver) PrepareNativeReinstall(ctx context.Context, request nodeproto.ServerReinstallRequest) error {
	if request.Validate() != nil || request.Native == nil {
		return provider.ErrInvalidTarget
	}
	replacement := *request.Native
	fresh, err := provisionObjects(replacement, !request.FormatAllDisks)
	if err != nil {
		return err
	}
	// Only a replay after destroy can own a partial replacement.
	for _, volume := range fresh {
		if _, err := driver.storage.Info(ctx, volume.Location, volume.ObjectPath); err == nil {
			return provider.ErrOwnershipConflict
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	if !request.FormatAllDisks {
		for _, volume := range replacement.DataVolumes {
			if _, err := driver.nativeVolumeFact(ctx, volume); err != nil {
				return err
			}
		}
	}
	seed, err := buildCloudInitSeed(replacement)
	defer clear(seed)
	if err != nil || uint64(len(seed)) > uint64(replacement.CloudInitVolume.SizeBytes) {
		return provider.ErrInvalidTarget
	}
	source, err := driver.storage.Info(ctx, replacement.Source.Location, replacement.Source.ObjectPath)
	if err != nil || source.Format != replacement.Source.Format || source.Capacity > replacement.SystemVolume.SizeBytes {
		return provider.ErrInvalidTarget
	}
	return driver.backend.Do(ctx, func(session Session) error {
		if _, err := provisionSecurityModel(session, replacement); err != nil {
			return err
		}
		_, err := driver.reinstallSource(ctx, session, request)
		return err
	})
}

func (driver *Driver) reinstallSource(ctx context.Context, session Session, request nodeproto.ServerReinstallRequest) (DomainRef, error) {
	ref, config, err := managedDomain(session, request.CurrentTarget, request.CurrentGeneration)
	if err != nil {
		return ref, err
	}
	digest, err := configurationDigest(config)
	if err != nil || digest != request.CurrentNativeConfigurationDigest || !nativeCanonicalConfigMatchesDomain(config, *request.CurrentNativeConfiguration) {
		return ref, provider.ErrConfigChanged
	}
	return ref, driver.verifyManagedVolumeSet(ctx, config, request.CurrentNativeVolumes)
}

// StartReinstallDestroy removes the system and cloud-init objects plus only
// the explicitly selected data Volumes. UEFI NVRAM is reset with the system;
// TPM state and unselected data Volumes remain attached to the Server.
func (driver *Driver) StartReinstallDestroy(ctx context.Context,
	request nodeproto.ServerReinstallRequest) (nodeproto.ProviderTask, error) {
	if request.Validate() != nil || request.Native == nil {
		return nodeproto.ProviderTask{}, provider.ErrInvalidTarget
	}
	remove := slices.DeleteFunc(slices.Clone(request.CurrentNativeVolumes), func(volume nodeproto.NativeManagedVolumeTarget) bool {
		return volume.Role == "data" && !request.FormatAllDisks
	})
	err := driver.backend.Do(ctx, func(session Session) error {
		domains, err := session.Domains()
		if err != nil {
			return err
		}
		found := false
		for _, candidate := range domains {
			if candidate.UUID == request.CurrentTarget.Native.DomainUUID {
				found = true
				break
			}
		}
		if !found {
			return driver.deleteManagedVolumes(remove)
		}
		ref, err := driver.reinstallSource(ctx, session, request)
		if err != nil {
			return err
		}
		power, err := session.DomainState(ref)
		if err != nil {
			return err
		}
		if power != domain.PowerStateStopped {
			if err := session.PowerOffDomain(ref); err != nil {
				return err
			}
		}
		if err := session.UndefineDomainForReinstall(ref); err != nil {
			return err
		}
		return driver.deleteManagedVolumes(remove)
	})
	if err != nil {
		return nodeproto.ProviderTask{}, err
	}
	return nodeproto.ProviderTask{Reference: nativeTaskRef(nodeproto.MethodServerReinstall,
		request.CurrentTarget.Native.DomainUUID), Complete: true, Succeeded: true}, nil
}

// StartReinstallProvision reuses the normal Native definition and seed.
func (driver *Driver) StartReinstallProvision(ctx context.Context, request nodeproto.ServerReinstallRequest,
	artifacts nodeproto.NativeProviderArtifactSet) (nodeproto.ProviderTask, error) {
	if request.Validate() != nil || request.Native == nil {
		return nodeproto.ProviderTask{}, provider.ErrInvalidTarget
	}
	// The previous TPM state can belong to an older generation or an imported domain.
	var tpm *tpmXML
	if request.CurrentNativeConfiguration.Firmware.TPMModel != "" {
		raw, err := providerDomainDocument(artifacts)
		if err != nil {
			return nodeproto.ProviderTask{}, err
		}
		defer clear(raw)
		var prior domainXML
		if xml.Unmarshal(raw, &prior) != nil || prior.UUID != request.CurrentTarget.Native.DomainUUID || prior.Devices.TPM == nil {
			return nodeproto.ProviderTask{}, provider.ErrConfigChanged
		}
		tpm = prior.Devices.TPM
	}
	return driver.startProvision(ctx, *request.Native, &request, tpm)
}
