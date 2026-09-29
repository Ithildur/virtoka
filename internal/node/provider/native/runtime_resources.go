package native

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"slices"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/node/provider"
	"github.com/Ithildur/virtoka/internal/nodeproto"
)

// ChangeVolume saves one persistent data Volume transition and returns
// only after the persistent domain and StorageLocation object have been read
// back.
func (driver *Driver) ChangeVolume(ctx context.Context,
	request nodeproto.ServerVolumeChangeRequest) (nodeproto.ServerVolumeChangeResult, error) {
	if request.Validate() != nil || request.Target.Native == nil {
		return nodeproto.ServerVolumeChangeResult{}, provider.ErrInvalidTarget
	}
	var result nodeproto.ServerVolumeChangeResult
	err := driver.backend.Do(ctx, func(session Session) (mutationErr error) {
		writeStarted := false
		defer func() {
			if writeStarted && mutationErr != nil {
				mutationErr = errors.Join(provider.ErrWriteUncertain, mutationErr)
			}
		}()
		ref, config, err := nativeRuntimeVolumeTarget(session, request)
		if err != nil {
			return err
		}
		power, err := session.DomainState(ref)
		if err != nil {
			return err
		}
		if power != domain.PowerStateStopped {
			return provider.ErrProviderBusy
		}
		providerDigest, err := configurationDigest(config)
		if err != nil || providerDigest != request.ExpectedProviderDigest {
			return provider.ErrConfigChanged
		}
		_, objectErr := driver.storage.Info(ctx, *request.NativeLocation, request.ObjectID)
		exists := objectErr == nil
		if objectErr != nil && !errors.Is(objectErr, os.ErrNotExist) {
			return objectErr
		}
		path := ""
		switch request.Change {
		case domain.VolumeCreateAttach:
			if exists {
				return provider.ErrOwnershipConflict
			}
			writeStarted = true
			created, err := driver.storage.Create(ctx, *request.NativeLocation,
				request.ObjectID, request.Format, request.SizeBytes)
			if err != nil {
				return fmt.Errorf("Native Volume creation outcome is uncertain")
			}
			path = created.Path
		case domain.VolumeAttach, domain.VolumeDetach, domain.VolumeDelete:
			if !exists {
				return provider.ErrInvalidTarget
			}
		}
		if request.Change != domain.VolumeDelete {
			path, err = driver.verifiedRuntimeVolume(ctx, request)
			if err != nil {
				return err
			}
		}
		if request.Change == domain.VolumeDelete {
			if !nativeVolumeIdentityAbsent(config, request.VolumeID, request.ObjectID) {
				return provider.ErrConfigChanged
			}
			if _, err := driver.verifiedRuntimeVolume(ctx, request); err != nil {
				return err
			}
			writeStarted = true
			if request.DeleteMode == domain.VolumeDeleteDiscard {
				if err := driver.storage.Discard(ctx, *request.NativeLocation,
					request.ObjectID, request.Format); err != nil {
					return fmt.Errorf("Native Volume discard outcome is uncertain")
				}
			}
			if err := driver.storage.Delete(*request.NativeLocation, request.ObjectID); err != nil {
				return fmt.Errorf("Native Volume deletion outcome is uncertain")
			}
			result, err = driver.nativeVolumeChangeResult(ctx, config, request, "", "", false, true)
			return err
		}
		attach := request.Change == domain.VolumeCreateAttach || request.Change == domain.VolumeAttach
		var device string
		if attach {
			device, err = renderRuntimeVolumeXML(request, path)
			if err == nil {
				writeStarted = true
				err = session.AttachDomainDisk(ref, device, false)
			}
		} else {
			device, err = existingRuntimeVolumeXML(config, request)
			if err == nil {
				writeStarted = true
				err = session.DetachDomainDisk(ref, device, false)
			}
		}
		if err != nil {
			return fmt.Errorf("Native Volume attachment outcome is uncertain")
		}
		updated, err := readDomain(session, ref, false)
		if err != nil || nativeVolumeAttached(updated, request, path) != attach {
			return fmt.Errorf("Native Volume attachment readback is uncertain")
		}
		result, err = driver.nativeVolumeChangeResult(ctx, updated, request, request.ObjectID, path, attach, false)
		return err
	})
	if err != nil {
		return nodeproto.ServerVolumeChangeResult{}, err
	}
	if result.Validate() != nil {
		return nodeproto.ServerVolumeChangeResult{}, fmt.Errorf("Native Volume change result is invalid")
	}
	return result, nil
}

// ReconcileVolumeChange observes both the persistent attachment and the pool
// object. It never replays a write after a Daemon crash.
func (driver *Driver) ReconcileVolumeChange(ctx context.Context,
	request nodeproto.ServerVolumeChangeRequest) (nodeproto.ServerVolumeChangeResult, domain.OperationState, error) {
	if request.Validate() != nil || request.Target.Native == nil {
		return nodeproto.ServerVolumeChangeResult{}, domain.OperationStateUncertain, provider.ErrInvalidTarget
	}
	var result nodeproto.ServerVolumeChangeResult
	state := domain.OperationStateUncertain
	err := driver.backend.Do(ctx, func(session Session) error {
		_, config, err := nativeRuntimeVolumeTarget(session, request)
		if err != nil {
			return err
		}
		providerDigest, err := configurationDigest(config)
		if err != nil {
			return err
		}
		_, objectErr := driver.storage.Info(ctx, *request.NativeLocation, request.ObjectID)
		exists := objectErr == nil
		if objectErr != nil && !errors.Is(objectErr, os.ErrNotExist) {
			return objectErr
		}
		path := ""
		validObject := false
		if exists {
			path, err = driver.verifiedRuntimeVolume(ctx, request)
			validObject = err == nil
			if err != nil && !errors.Is(err, provider.ErrOwnershipConflict) && !errors.Is(err, provider.ErrConfigChanged) {
				return err
			}
		}
		attached := nativeVolumeAttached(config, request, path)
		switch request.Change {
		case domain.VolumeCreateAttach, domain.VolumeAttach:
			if attached && validObject {
				state = domain.OperationStateSucceeded
				result, err = driver.nativeVolumeChangeResult(ctx, config, request, request.ObjectID, path, true, false)
			} else if request.Change == domain.VolumeAttach && !attached && validObject ||
				request.Change == domain.VolumeCreateAttach && !attached && !exists {
				state = domain.OperationStateFailed
			}
		case domain.VolumeDetach:
			if !attached && validObject && providerDigest != request.ExpectedProviderDigest {
				state = domain.OperationStateSucceeded
				result, err = driver.nativeVolumeChangeResult(ctx, config, request, request.ObjectID, path, false, false)
			} else if attached && validObject && providerDigest == request.ExpectedProviderDigest {
				state = domain.OperationStateFailed
			}
		case domain.VolumeDelete:
			if nativeVolumeIdentityAbsent(config, request.VolumeID, request.ObjectID) && !exists &&
				providerDigest == request.ExpectedProviderDigest {
				state = domain.OperationStateSucceeded
				result, err = driver.nativeVolumeChangeResult(ctx, config, request, "", "", false, true)
			} else if request.DeleteMode == domain.VolumeDeleteLogical &&
				nativeVolumeIdentityAbsent(config, request.VolumeID, request.ObjectID) && validObject &&
				providerDigest == request.ExpectedProviderDigest {
				state = domain.OperationStateFailed
			}
		}
		return err
	})
	return result, state, err
}

func nativeRuntimeVolumeTarget(session Session, request nodeproto.ServerVolumeChangeRequest) (
	DomainRef, domainConfig, error) {
	ref, config, err := managedDomain(session, request.Target, request.Operation.BindingGeneration)
	if err != nil {
		return DomainRef{}, domainConfig{}, err
	}
	return ref, config, nil
}

func (driver *Driver) verifiedRuntimeVolume(ctx context.Context,
	request nodeproto.ServerVolumeChangeRequest) (string, error) {
	info, err := driver.storage.Info(ctx, *request.NativeLocation, request.ObjectID)
	if err != nil {
		return "", err
	}
	if info.Capacity != request.SizeBytes || info.Format != request.Format {
		return "", provider.ErrConfigChanged
	}
	return info.Path, nil
}

func nativeVolumeAttached(config domainConfig, request nodeproto.ServerVolumeChangeRequest, path string) bool {
	_, exists := nativeRuntimeVolumeAttachment(config, request, path)
	return exists
}

func (driver *Driver) nativeVolumeChangeResult(ctx context.Context, config domainConfig,
	request nodeproto.ServerVolumeChangeRequest,
	objectID, path string, attached, deleted bool) (nodeproto.ServerVolumeChangeResult, error) {
	digest, err := configurationDigest(config)
	if err != nil {
		return nodeproto.ServerVolumeChangeResult{}, err
	}
	result := nodeproto.ServerVolumeChangeResult{VolumeID: request.VolumeID, Change: request.Change,
		ObjectID: objectID, DeviceIndex: request.DeviceIndex, SizeBytes: request.SizeBytes,
		Attached: attached, Deleted: deleted, ConfigurationDigest: digest}
	if attached {
		attachment, exists := nativeRuntimeVolumeAttachment(config, request, path)
		if !exists {
			return nodeproto.ServerVolumeChangeResult{}, provider.ErrConfigChanged
		}
		result.NativeAttachment = &attachment
	}
	if !deleted {
		fact, err := driver.readNativeVolumeFact(ctx, request.VolumeID, *request.NativeLocation, request.ObjectID)
		if err != nil {
			return nodeproto.ServerVolumeChangeResult{}, err
		}
		result.NativeObject = &fact
	}
	return result, nil
}

func nativeRuntimeVolumeAttachment(config domainConfig, request nodeproto.ServerVolumeChangeRequest,
	path string) (domain.NativeDiskAttachment, bool) {
	if request.NativeAttachment == nil || path == "" {
		return domain.NativeDiskAttachment{}, false
	}
	expected := *request.NativeAttachment
	for _, disk := range config.ObservedDisks {
		if disk.Device != "disk" || disk.Target != expected.Target || disk.Bus != expected.Bus ||
			disk.Path != path || disk.Serial != expected.Serial || disk.Format != expected.Format ||
			disk.Cache != expected.Cache || disk.IO != expected.IO || disk.Discard != expected.Discard || disk.SSD != expected.SSD ||
			disk.ReadOnly != expected.ReadOnly || disk.QoS != expected.QoS ||
			expected.Address != "" && disk.Address != expected.Address {
			continue
		}
		expected.Address = disk.Address
		return expected, true
	}
	return domain.NativeDiskAttachment{}, false
}

func nativeVolumeIdentityAbsent(config domainConfig, volumeID, objectID string) bool {
	for _, disk := range config.ObservedDisks {
		if disk.Device == "disk" && (disk.Serial == volumeID || disk.ObjectID == objectID) {
			return false
		}
	}
	return true
}

// ChangeNIC changes a stopped domain's persistent libvirt attachment.
// XML remains confined to the libvirt device boundary;
// nftables/tc policy is carried by the separate Host-wide typed snapshot.
func (driver *Driver) ChangeNIC(ctx context.Context,
	request nodeproto.ServerNICChangeRequest) (nodeproto.ServerNICChangeResult, error) {
	if request.Validate() != nil || request.Target.Native == nil {
		return nodeproto.ServerNICChangeResult{}, provider.ErrInvalidTarget
	}
	var result nodeproto.ServerNICChangeResult
	err := driver.backend.Do(ctx, func(session Session) error {
		ref, config, err := managedDomain(session, request.Target, request.Operation.BindingGeneration)
		if err != nil {
			return err
		}
		if request.Before != nil && (request.Change.UpdatesGuestNetwork() || request.Change.IsRemoval()) &&
			slices.ContainsFunc(config.Ownership.NICs, func(nic ownershipNICXML) bool {
				return nic.NICID == string(request.Before.NICID) && nic.VirtFusionPolicyDigest != ""
			}) {
			return domain.ErrVirtFusionNativeFilters
		}
		providerDigest, err := configurationDigest(config)
		if err != nil || providerDigest != request.ExpectedProviderDigest {
			return provider.ErrConfigChanged
		}
		power, err := session.DomainState(ref)
		if err != nil {
			return err
		}
		if power != domain.PowerStateStopped {
			return provider.ErrProviderBusy
		}
		var desiredSeed []byte
		if request.NativeSeed != nil {
			desiredSeed, err = driver.buildNICChangeSeed(request, true)
			if err != nil || len(desiredSeed) > int(domain.NativeCloudInitVolumeSize) {
				return fmt.Errorf("prepare Native network initialization: %w", err)
			}
			defer clear(desiredSeed)
		}
		if request.Change == domain.NICUpdate || request.Change == domain.NICReaddress ||
			request.Change == domain.NICAddressRelease || request.Change == domain.NICIPv4BlockRelease {
			if request.NativeBefore.Rate.Queues != request.NativeAfter.Rate.Queues {
				return provider.ErrCapabilityMissing
			}
			if !nativeNICPresent(config, *request.NativeBefore) {
				return provider.ErrConfigChanged
			}
			attachment, exists := nativeRuntimeNICAttachment(config, *request.NativeAfter)
			if !exists {
				return provider.ErrConfigChanged
			}
			if request.NativeSeed != nil {
				if err := driver.storage.Replace(request.NativeSeed.Volume.Location,
					request.NativeSeed.Volume.ObjectPath, bytes.NewReader(desiredSeed),
					uint64(len(desiredSeed))); err != nil {
					return fmt.Errorf("replace Native boot seed: %w", err)
				}
			}
			result = nodeproto.ServerNICChangeResult{NICID: request.Before.NICID,
				Change: request.Change, Present: true, NativeAttachment: &attachment,
				ConfigurationDigest: providerDigest}
			return nil
		}
		var device string
		switch request.Change {
		case domain.NICCreate:
			if !nativeNICIdentityAbsent(config, request.After.NICID, request.After.MAC) {
				return provider.ErrConfigChanged
			}
			device, err = renderRuntimeNICXML(*request.NativeAfter)
		case domain.NICDelete:
			if !nativeNICPresent(config, *request.NativeBefore) {
				return provider.ErrConfigChanged
			}
			device, err = existingRuntimeNICXML(config, *request.NativeBefore)
		default:
			return provider.ErrInvalidTarget
		}
		if err != nil {
			return err
		}
		if request.NativeSeed != nil {
			if err := driver.storage.Replace(request.NativeSeed.Volume.Location,
				request.NativeSeed.Volume.ObjectPath, bytes.NewReader(desiredSeed), uint64(len(desiredSeed))); err != nil {
				return fmt.Errorf("replace Native boot seed: %w", err)
			}
		}
		if request.Change == domain.NICCreate {
			err = session.AttachDomainInterface(ref, device, false)
		} else {
			err = session.DetachDomainInterface(ref, device, false)
		}
		if err != nil {
			return fmt.Errorf("Native NIC attachment outcome is uncertain: %w", err)
		}
		updated, err := readDomain(session, ref, false)
		if err != nil {
			return fmt.Errorf("Native NIC persistent readback is uncertain")
		}
		wanted := request.NativeAfter
		present := wanted != nil && nativeNICPresent(updated, *wanted)
		if wanted == nil {
			if !nativeNICIdentityAbsent(updated, request.Before.NICID, request.Before.MAC) {
				return fmt.Errorf("Native NIC removal readback is uncertain")
			}
		} else if !present {
			return fmt.Errorf("Native NIC attachment readback is uncertain")
		}
		digest, err := configurationDigest(updated)
		if err != nil {
			return err
		}
		identity := request.After
		if identity == nil {
			identity = request.Before
		}
		result = nodeproto.ServerNICChangeResult{NICID: identity.NICID, Change: request.Change,
			Present: wanted != nil, ConfigurationDigest: digest}
		if wanted != nil {
			attachment, exists := nativeRuntimeNICAttachment(updated, *wanted)
			if !exists {
				return provider.ErrConfigChanged
			}
			result.NativeAttachment = &attachment
		}
		return nil
	})
	if err != nil {
		return nodeproto.ServerNICChangeResult{}, err
	}
	return result, nil
}

// ReconcileNICChange observes persistent stopped-domain state. Additions
// reconcile their matching boot seed; removals never rewrite it.
func (driver *Driver) ReconcileNICChange(ctx context.Context,
	request nodeproto.ServerNICChangeRequest) (nodeproto.ServerNICChangeResult, domain.OperationState, error) {
	if request.Validate() != nil || request.Target.Native == nil {
		return nodeproto.ServerNICChangeResult{}, domain.OperationStateUncertain, provider.ErrInvalidTarget
	}
	var result nodeproto.ServerNICChangeResult
	state := domain.OperationStateUncertain
	err := driver.backend.Do(ctx, func(session Session) error {
		ref, config, err := managedDomain(session, request.Target, request.Operation.BindingGeneration)
		if err != nil {
			return err
		}
		power, err := session.DomainState(ref)
		if err != nil {
			return err
		}
		if power != domain.PowerStateStopped {
			return provider.ErrProviderBusy
		}
		before := request.NativeBefore != nil && nativeNICPresent(config, *request.NativeBefore)
		after := request.NativeAfter != nil && nativeNICPresent(config, *request.NativeAfter)
		identity := request.After
		if identity == nil {
			identity = request.Before
		}
		switch request.Change {
		case domain.NICCreate:
			if after {
				state = domain.OperationStateSucceeded
			} else if nativeNICIdentityAbsent(config, identity.NICID, identity.MAC) {
				state = domain.OperationStateFailed
			}
		case domain.NICUpdate, domain.NICReaddress, domain.NICAddressRelease,
			domain.NICIPv4BlockRelease:
			if after {
				state = domain.OperationStateSucceeded
			} else if before {
				state = domain.OperationStateFailed
			}
		case domain.NICDelete:
			if nativeNICIdentityAbsent(config, identity.NICID, identity.MAC) {
				state = domain.OperationStateSucceeded
			} else if before {
				state = domain.OperationStateFailed
			}
		}
		if state.Terminal() && request.NativeSeed != nil {
			seed, seedErr := driver.buildNICChangeSeed(request, state == domain.OperationStateSucceeded)
			if seedErr != nil || len(seed) > int(domain.NativeCloudInitVolumeSize) {
				return provider.ErrInvalidTarget
			}
			if err := driver.storage.Replace(request.NativeSeed.Volume.Location,
				request.NativeSeed.Volume.ObjectPath, bytes.NewReader(seed), uint64(len(seed))); err != nil {
				state = domain.OperationStateUncertain
				return fmt.Errorf("reconcile Native boot seed: %w", err)
			}
		}
		if state == domain.OperationStateSucceeded {
			digest, err := configurationDigest(config)
			if err != nil {
				return err
			}
			result = nodeproto.ServerNICChangeResult{NICID: identity.NICID, Change: request.Change,
				Present: request.Change != domain.NICDelete, ConfigurationDigest: digest}
			if request.NativeAfter != nil {
				attachment, exists := nativeRuntimeNICAttachment(config, *request.NativeAfter)
				if !exists {
					return provider.ErrConfigChanged
				}
				result.NativeAttachment = &attachment
			}
		}
		return nil
	})
	return result, state, err
}

func nativeNICIdentityAbsent(config domainConfig, id domain.NICID, mac string) bool {
	alias := "ua-" + string(id)
	for _, nic := range config.document.Devices.Interfaces {
		if nic.Alias.Name == alias || nic.MAC.Address == mac {
			return false
		}
	}
	return true
}

func nativeNICPresent(config domainConfig, wanted domain.NativeNICAttachment) bool {
	_, exists := nativeRuntimeNICAttachment(config, wanted)
	return exists
}

func nativeRuntimeNICAttachment(config domainConfig,
	wanted domain.NativeNICAttachment) (domain.NativeNICAttachment, bool) {
	for _, nic := range config.ObservedNICs {
		if nic.ID != wanted.NICID || nic.MAC != wanted.MAC || nic.Bridge != wanted.Bridge ||
			nic.Model != wanted.Model || nic.Target != wanted.Target ||
			nic.Rate.Queues != wanted.Rate.Queues || nic.FilterDigest != wanted.FilterDigest ||
			!sameOptionalVLAN(nic.VLANID, wanted.VLANID) ||
			wanted.Address != "" && nic.Address != wanted.Address {
			continue
		}
		wanted.Address = nic.Address
		return wanted, true
	}
	return domain.NativeNICAttachment{}, false
}

func sameOptionalVLAN(left, right *uint16) bool {
	return left == nil && right == nil || left != nil && right != nil && *left == *right
}
