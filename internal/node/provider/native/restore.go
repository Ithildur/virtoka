package native

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/Ithildur/virtoka/internal/backupcrypto"
	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/node/provider"
	"github.com/Ithildur/virtoka/internal/nodeproto"
)

type nativeRestoreSourceState struct {
	Ref               DomainRef
	Current           domainConfig
	VolumeChains      map[string][]nativeRestoreVolumeLayer
	ProviderArtifacts nodeproto.NativeProviderArtifactSet
	StateArtifacts    []nativeBackupStateObject
	DataKeys          [][]byte
}

type nativeRestoreVolumeLayer struct {
	BackupID domain.BackupID
	Volume   domain.BackupVolume
	Object   nativeBackupObject
	DataKey  []byte
}

func (state *nativeRestoreSourceState) clear() {
	if state == nil {
		return
	}
	clearProviderArtifacts(state.ProviderArtifacts)
	clearNativeBackupStateObjects(state.StateArtifacts)
	for _, key := range state.DataKeys {
		clear(key)
	}
	state.ProviderArtifacts = nodeproto.NativeProviderArtifactSet{}
	state.StateArtifacts = nil
	state.VolumeChains = nil
	state.DataKeys = nil
}

// StartRestore verifies the backup chain, overwrites the stopped current disks,
// and records completion only after configuration and disk readback.
func (driver *Driver) StartRestore(ctx context.Context,
	request nodeproto.BackupRestoreRequest) (nodeproto.ProviderTask, error) {
	if request.Validate() != nil || request.CurrentTarget.Native == nil {
		return nodeproto.ProviderTask{}, provider.ErrCapabilityMissing
	}
	for _, source := range request.Dependencies {
		if err := driver.materializeNativeExternalBackup(ctx,
			nativeDeleteRequestFromRestoreSource(request.Operation, request.Repository, source)); err != nil {
			return nodeproto.ProviderTask{}, err
		}
	}
	if err := driver.materializeNativeExternalBackup(ctx,
		nativeDeleteRequestFromRestore(request)); err != nil {
		return nodeproto.ProviderTask{}, err
	}
	source, err := driver.nativeRestoreSource(ctx, request)
	if err != nil {
		return nodeproto.ProviderTask{}, err
	}
	defer source.clear()
	prepared := false
	err = func() error {
		if _, err := nativeRestoreStatePaths(source.Current, source.StateArtifacts); err != nil {
			return err
		}
		// Backup verification may take hours. Recheck the stopped target before
		// the first overwrite without keeping a libvirt connection open for I/O.
		if _, _, err := driver.nativeRestoreCurrent(ctx, request); err != nil {
			return err
		}
		if err := driver.recordNativeRestore(request, false); err != nil {
			return err
		}
		prepared = true
		for _, volume := range request.Volumes {
			if volume.Role == "cloud_init" {
				continue
			}
			chain, exists := source.VolumeChains[volume.SourceVolumeID]
			if !exists || len(chain) == 0 {
				return provider.ErrOwnershipConflict
			}
			// An interrupted overwrite is not replayed automatically.
			created, err := driver.restoreEncryptedNativeVolumeChain(ctx, chain, volume, request)
			if err != nil {
				return fmt.Errorf("Native restore Volume write outcome is uncertain: %w", err)
			}
			if created.Capacity != volume.SizeBytes {
				return fmt.Errorf("Native restore Volume capacity is uncertain")
			}
			if !validManagedPath(created.Path) {
				return fmt.Errorf("Native restore Volume path is uncertain")
			}
		}
		_, err = restoreNativeBackupState(source.Current, source.StateArtifacts)
		if err != nil {
			return fmt.Errorf("Native restore mutable-state write outcome is uncertain: %w", err)
		}
		var config domainConfig
		if err := driver.backend.Do(ctx, func(session Session) error {
			result, err := driver.nativeRestoreResultAtPower(ctx, session, request, domain.PowerStateStopped)
			if err != nil || result.Validate() != nil || result.Power != domain.PowerStateStopped {
				return fmt.Errorf("Native restore readback is uncertain")
			}
			config, err = readDomain(session, source.Ref, false)
			return err
		}); err != nil {
			return err
		}
		if err := verifyRestoredNativeBackupState(config, source.StateArtifacts); err != nil {
			return fmt.Errorf("Native restore mutable-state readback is uncertain")
		}
		return driver.recordNativeRestore(request, true)
	}()
	if err != nil {
		if prepared {
			// A write may be partial; reconciliation records failure without deleting current disks.
			err = errors.Join(provider.ErrWriteUncertain, err)
		}
		return nodeproto.ProviderTask{}, err
	}
	return nodeproto.ProviderTask{Reference: nativeTaskRef(nodeproto.MethodBackupRestore,
		request.CurrentTarget.Native.DomainUUID), Complete: true, Succeeded: true}, nil
}

// PrepareRestoreTarget verifies the restored current VM. Starting is
// a separate journaled dispatch so the Node can commit the Host NIC policy
// before libvirt creates the tap devices.
func (driver *Driver) PrepareRestoreTarget(ctx context.Context,
	request nodeproto.BackupRestoreRequest) (bool, error) {
	durable := request
	durable.Repository.ClearSecrets()
	if durable.ValidateIntent() != nil || request.CurrentTarget.Native == nil {
		return false, provider.ErrInvalidTarget
	}
	var result nodeproto.BackupRestoreResult
	var state domain.OperationState
	err := driver.backend.Do(ctx, func(session Session) error {
		var err error
		state, result, err = driver.nativeRestoreTargetState(ctx, session, request)
		if err != nil || state != domain.OperationStateSucceeded {
			return err
		}
		ref, lookupErr := session.DomainByUUID(request.CurrentTarget.Native.DomainUUID)
		if lookupErr != nil || session.SetDomainAutostart(ref, false) != nil {
			return provider.ErrConfigChanged
		}
		autostart, readErr := session.DomainAutostart(ref)
		if readErr != nil || autostart {
			return provider.ErrConfigChanged
		}
		return nil
	})
	if err != nil {
		return false, err
	}
	if state != domain.OperationStateSucceeded || result.Validate() != nil {
		return false, provider.ErrConfigChanged
	}
	if !request.StartAfterRestore {
		if result.Power != domain.PowerStateStopped {
			return false, provider.ErrProviderBusy
		}
		return false, nil
	}
	switch result.Power {
	case domain.PowerStateRunning:
		return false, nil
	case domain.PowerStateStopped:
		return true, nil
	default:
		return false, provider.ErrProviderBusy
	}
}

// StartRestoreTarget starts the restored VM under the same
// policy-before-tap boundary as an ordinary Native start.
func (driver *Driver) StartRestoreTarget(ctx context.Context,
	request nodeproto.BackupRestoreRequest) (nodeproto.ProviderTask, error) {
	durable := request
	durable.Repository.ClearSecrets()
	if durable.ValidateIntent() != nil || request.CurrentTarget.Native == nil ||
		!request.StartAfterRestore || request.NativePolicy == nil {
		return nodeproto.ProviderTask{}, provider.ErrInvalidTarget
	}
	policies, err := request.NativePolicy.Compile()
	if err != nil {
		return nodeproto.ProviderTask{}, provider.ErrInvalidTarget
	}
	return driver.StartLifecycleWithPolicy(ctx, nodeproto.MethodServerStart,
		request.CurrentTarget, request.Operation.BindingGeneration, policies)
}

// FinalizeRestore returns confirmed disk facts and actual power. The Panel
// commits disk ownership before deciding whether requested power was achieved.
func (driver *Driver) FinalizeRestore(ctx context.Context,
	request nodeproto.BackupRestoreRequest) (nodeproto.BackupRestoreResult, error) {
	durable := request
	durable.Repository.ClearSecrets()
	if durable.ValidateIntent() != nil || request.CurrentTarget.Native == nil {
		return nodeproto.BackupRestoreResult{}, provider.ErrInvalidTarget
	}
	result, state, err := driver.ReconcileRestore(ctx, request)
	if err != nil {
		return nodeproto.BackupRestoreResult{}, err
	}
	if state != domain.OperationStateSucceeded || result.Validate() != nil {
		return nodeproto.BackupRestoreResult{}, fmt.Errorf("Native restore result is invalid")
	}
	return result, nil
}

// ReconcileRestore uses the durable write receipt and current readback.
// An ended partial write fails without replaying or deleting the target disks.
func (driver *Driver) ReconcileRestore(ctx context.Context,
	request nodeproto.BackupRestoreRequest) (nodeproto.BackupRestoreResult, domain.OperationState, error) {
	durable := request
	durable.Repository.ClearSecrets()
	if durable.ValidateIntent() != nil || request.CurrentTarget.Native == nil {
		return nodeproto.BackupRestoreResult{}, domain.OperationStateUncertain, provider.ErrInvalidTarget
	}
	var result nodeproto.BackupRestoreResult
	state := domain.OperationStateUncertain
	err := driver.backend.Do(ctx, func(session Session) error {
		var err error
		state, result, err = driver.nativeRestoreTargetState(ctx, session, request)
		return err
	})
	return result, state, err
}

func (driver *Driver) nativeRestoreCurrent(ctx context.Context,
	request nodeproto.BackupRestoreRequest) (DomainRef, domainConfig, error) {
	var ref DomainRef
	var current domainConfig
	err := driver.backend.Do(ctx, func(session Session) error {
		var err error
		ref, current, err = managedDomain(session, request.CurrentTarget, request.CurrentGeneration)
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
		digest, err := configurationDigest(current)
		if err != nil || digest != request.ExpectedRevision {
			return provider.ErrConfigChanged
		}
		autostart, err := session.DomainAutostart(ref)
		if err != nil {
			return err
		}
		if autostart {
			return provider.ErrConfigChanged
		}
		return nil
	})
	if err != nil {
		return DomainRef{}, domainConfig{}, err
	}
	if err := driver.verifyRestoreVolumePaths(current, request); err != nil {
		return DomainRef{}, domainConfig{}, err
	}
	return ref, current, nil
}

func (driver *Driver) nativeRestoreSource(ctx context.Context,
	request nodeproto.BackupRestoreRequest) (nativeRestoreSourceState, error) {
	ref, current, err := driver.nativeRestoreCurrent(ctx, request)
	if err != nil {
		return nativeRestoreSourceState{}, err
	}
	expectation := nativeBackupExpectationFromRestore(request)
	target, _, err := driver.nativeRestoreBackupRepositoryState(request)
	if err != nil {
		return nativeRestoreSourceState{}, err
	}
	objects, err := driver.nativeBackupObjects(ctx, target)
	if err != nil {
		return nativeRestoreSourceState{}, err
	}
	verified, found, err := driver.verifiedNativeBackupManifest(ctx, request.Repository,
		expectation, target, objects)
	if err != nil || !found || verified.BackupID != request.BackupID ||
		verified.ObjectID != request.BackupObjectID || verified.Digest != request.BackupDigest ||
		verified.SizeBytes != request.BackupSizeBytes || verified.Consistency != request.Consistency {
		return nativeRestoreSourceState{}, provider.ErrOwnershipConflict
	}
	_, manifest, found, err := readNativeBackupManifestDocument(
		filepath.Join(target.Directory, target.ManifestName), expectation)
	if err != nil || !found {
		return nativeRestoreSourceState{}, provider.ErrOwnershipConflict
	}
	if manifest.Encryption == nil {
		return nativeRestoreSourceState{}, provider.ErrOwnershipConflict
	}
	dataKey, err := backupcrypto.OpenEnvelope(request.Repository.Secrets.DataKey,
		manifest.Encryption.Envelope, string(request.Repository.RepositoryID), string(request.BackupID))
	if err != nil {
		return nativeRestoreSourceState{}, err
	}
	artifacts, _, err := driver.readNativeBackupProviderArtifacts(ctx, target.Repository,
		manifest, dataKey, string(request.Repository.RepositoryID), string(request.BackupID))
	if err != nil {
		clear(dataKey)
		return nativeRestoreSourceState{}, err
	}
	stateArtifacts, _, err := driver.readNativeBackupStateArtifacts(ctx, target.Repository,
		manifest.StateArtifacts, request.Repository.Secrets.DataKey,
		string(request.Repository.RepositoryID), string(request.BackupID))
	if err != nil || validateNativeBackupStateSet(artifacts, manifest.StateArtifacts) != nil {
		clearNativeBackupStateObjects(stateArtifacts)
		clear(dataKey)
		clearProviderArtifacts(artifacts)
		return nativeRestoreSourceState{}, provider.ErrOwnershipConflict
	}
	chains := make(map[string][]nativeRestoreVolumeLayer, len(request.Volumes))
	manifestByID := make(map[string]domain.BackupVolume, len(verified.Volumes))
	for _, volume := range verified.Volumes {
		manifestByID[volume.VolumeID] = volume
	}
	for _, volume := range request.Volumes {
		stored, exists := manifestByID[volume.SourceVolumeID]
		object, objectExists := objects[volume.SourceObject]
		if !exists || !objectExists || stored.ObjectID != volume.SourceObject ||
			stored.Digest != volume.SourceDigest ||
			stored.Storage != volume.SourceStorage ||
			stored.Role != volume.Role || stored.Format != volume.Format ||
			stored.DeviceIndex != volume.DeviceIndex || stored.Size != volume.SizeBytes {
			clearNativeBackupStateObjects(stateArtifacts)
			clear(dataKey)
			clearProviderArtifacts(artifacts)
			return nativeRestoreSourceState{}, provider.ErrOwnershipConflict
		}
		chains[volume.SourceVolumeID] = []nativeRestoreVolumeLayer{{
			BackupID: request.BackupID, Volume: stored, Object: object, DataKey: dataKey,
		}}
	}
	state := nativeRestoreSourceState{Ref: ref, Current: current, VolumeChains: chains,
		ProviderArtifacts: artifacts, StateArtifacts: stateArtifacts, DataKeys: [][]byte{dataKey}}
	complete := false
	defer func() {
		if !complete {
			state.clear()
		}
	}()
	for index := len(request.Dependencies) - 1; index >= 0; index-- {
		source := request.Dependencies[index]
		volumeIDs := make([]string, len(source.Volumes))
		for volumeIndex, volume := range source.Volumes {
			volumeIDs[volumeIndex] = volume.VolumeID
		}
		dependencyTarget, _, targetErr := driver.nativeBackupTarget(request.Operation.OperationID,
			source.BackupID, request.Repository, volumeIDs)
		if targetErr != nil {
			return nativeRestoreSourceState{}, targetErr
		}
		dependencyObjects, objectErr := driver.nativeBackupObjects(ctx, dependencyTarget)
		if objectErr != nil {
			return nativeRestoreSourceState{}, objectErr
		}
		dependencyExpectation := nativeBackupExpectationFromSource(source, request.Repository)
		dependencyVerified, dependencyFound, verifyErr := driver.verifiedNativeBackupManifest(ctx,
			request.Repository, dependencyExpectation, dependencyTarget, dependencyObjects)
		if verifyErr != nil || !dependencyFound || dependencyVerified.ObjectID != source.ObjectID ||
			dependencyVerified.Digest != source.Digest || dependencyVerified.SizeBytes != source.SizeBytes ||
			dependencyVerified.Consistency != source.Consistency ||
			!sameBackupDeleteVolumes(dependencyVerified.Volumes, source.Volumes) {
			return nativeRestoreSourceState{}, provider.ErrOwnershipConflict
		}
		_, dependencyManifest, dependencyFound, readErr := readNativeBackupManifestDocument(
			filepath.Join(dependencyTarget.Directory, dependencyTarget.ManifestName), dependencyExpectation)
		if readErr != nil || !dependencyFound || dependencyManifest.Encryption == nil {
			return nativeRestoreSourceState{}, provider.ErrOwnershipConflict
		}
		dependencyKey, keyErr := backupcrypto.OpenEnvelope(request.Repository.Secrets.DataKey,
			dependencyManifest.Encryption.Envelope, string(request.Repository.RepositoryID),
			string(source.BackupID))
		if keyErr != nil {
			return nativeRestoreSourceState{}, keyErr
		}
		state.DataKeys = append(state.DataKeys, dependencyKey)
		for _, stored := range source.Volumes {
			object, exists := dependencyObjects[stored.ObjectID]
			if !exists {
				return nativeRestoreSourceState{}, provider.ErrOwnershipConflict
			}
			layer := nativeRestoreVolumeLayer{BackupID: source.BackupID,
				Volume: stored, Object: object, DataKey: dependencyKey}
			state.VolumeChains[stored.VolumeID] = append(
				[]nativeRestoreVolumeLayer{layer}, state.VolumeChains[stored.VolumeID]...)
		}
	}
	for _, chain := range state.VolumeChains {
		if len(chain) != len(request.Dependencies)+1 {
			return nativeRestoreSourceState{}, provider.ErrOwnershipConflict
		}
	}
	complete = true
	return state, nil
}

func (driver *Driver) restoreEncryptedNativeVolume(ctx context.Context,
	layer nativeRestoreVolumeLayer, volume nodeproto.BackupRestoreVolumeTarget,
	request nodeproto.BackupRestoreRequest) (nativeStorageObject, error) {
	if len(layer.DataKey) != backupcrypto.KeySize {
		return nativeStorageObject{}, provider.ErrInvalidTarget
	}
	if filepath.Dir(layer.Object.Path) == "" || filepath.Base(layer.Object.Path) != layer.Volume.ObjectID {
		return nativeStorageObject{}, provider.ErrOwnershipConflict
	}
	file, err := driver.storage.Open(layer.Object.Location, layer.Object.Name, false)
	if err != nil {
		return nativeStorageObject{}, err
	}
	header, err := backupcrypto.ReadHeader(file)
	if err != nil {
		_ = file.Close()
		return nativeStorageObject{}, err
	}
	// The encrypted plaintext is the exact stored image file. Allocate a raw
	// byte container of that exact length, which can exceed the virtual capacity
	// because of qcow2 metadata, then overwrite it; qemu-img readback
	// determines the restored image format and virtual capacity from its bytes.
	if err := driver.storage.Delete(*volume.NativeLocation, volume.ObjectID); err != nil && !errors.Is(err, os.ErrNotExist) {
		_ = file.Close()
		return nativeStorageObject{}, err
	}
	_, err = driver.storage.Create(ctx, *volume.NativeLocation, volume.ObjectID,
		"raw", domain.Bytes(header.PlaintextSize))
	if err != nil {
		_ = file.Close()
		return nativeStorageObject{}, err
	}
	reader, writer := io.Pipe()
	finished := make(chan error, 1)
	go func() {
		decryptErr := backupcrypto.Decrypt(ctx, writer, file, header, layer.DataKey,
			string(request.Repository.RepositoryID), string(layer.BackupID),
			layer.Volume.VolumeID, layer.Volume.ObjectID)
		_ = file.Close()
		_ = writer.CloseWithError(decryptErr)
		finished <- decryptErr
	}()
	uploadErr := driver.storage.Write(*volume.NativeLocation, volume.ObjectID, reader, header.PlaintextSize)
	_ = reader.CloseWithError(uploadErr)
	decryptErr := <-finished
	if uploadErr != nil || decryptErr != nil {
		return nativeStorageObject{}, errors.Join(uploadErr, decryptErr)
	}
	created, err := driver.storage.Info(ctx, *volume.NativeLocation, volume.ObjectID)
	if err != nil || created.Format != volume.Format || created.Capacity != volume.SizeBytes {
		return nativeStorageObject{}, provider.ErrConfigChanged
	}
	return created, nil
}

func (driver *Driver) restoreEncryptedNativeVolumeChain(ctx context.Context,
	chain []nativeRestoreVolumeLayer, volume nodeproto.BackupRestoreVolumeTarget,
	request nodeproto.BackupRestoreRequest) (nativeStorageObject, error) {
	last := chain[len(chain)-1]
	if last.BackupID != request.BackupID || last.Volume.VolumeID != volume.SourceVolumeID ||
		last.Volume.ObjectID != volume.SourceObject || last.Volume.Digest != volume.SourceDigest {
		return nativeStorageObject{}, provider.ErrOwnershipConflict
	}
	if len(chain) == 1 || volume.Role == "cloud_init" {
		return driver.restoreEncryptedNativeVolume(ctx, last, volume, request)
	}
	if request.Method != domain.BackupMethodIncremental || len(chain) != int(request.ChainDepth)+1 {
		return nativeStorageObject{}, provider.ErrInvalidTarget
	}
	stage, err := driver.nativeBackupStage(request.Operation.OperationID)
	if err != nil {
		return nativeStorageObject{}, err
	}
	sources := make([]nativeStorageChainSource, 0, len(chain))
	for _, layer := range chain {
		if layer.Volume.Format != "qcow2" || layer.Volume.Role != volume.Role ||
			layer.Volume.DeviceIndex != volume.DeviceIndex || layer.Volume.Size != volume.SizeBytes {
			return nativeStorageObject{}, provider.ErrConfigChanged
		}
		name := nativeRestoreChainObjectName(request.Operation.OperationID,
			layer.BackupID, layer.Volume.VolumeID)
		stored, err := driver.decryptNativeRestoreLayer(ctx, stage, name, layer,
			request.Repository.RepositoryID)
		if err != nil {
			return nativeStorageObject{}, err
		}
		if stored.Format != "qcow2" || stored.Capacity != volume.SizeBytes {
			return nativeStorageObject{}, provider.ErrConfigChanged
		}
		sources = append(sources, nativeStorageChainSource{Location: stage,
			Object: name, Format: stored.Format, Capacity: stored.Capacity})
	}
	if err := driver.storage.Delete(*volume.NativeLocation, volume.ObjectID); err != nil && !errors.Is(err, os.ErrNotExist) {
		return nativeStorageObject{}, err
	}
	return driver.storage.Reconstruct(ctx, sources, *volume.NativeLocation,
		volume.ObjectID, volume.Format, volume.SizeBytes)
}

func (driver *Driver) decryptNativeRestoreLayer(ctx context.Context,
	stage nodeproto.NativeStorageTarget, name string, layer nativeRestoreVolumeLayer,
	repositoryID domain.BackupRepositoryID) (nativeStorageObject, error) {
	if len(layer.DataKey) != backupcrypto.KeySize || layer.BackupID == "" ||
		layer.Volume.VolumeID == "" || layer.Volume.ObjectID == "" {
		return nativeStorageObject{}, provider.ErrInvalidTarget
	}
	if existing, err := driver.storage.Info(ctx, stage, name); err == nil {
		if existing.Protected {
			return nativeStorageObject{}, provider.ErrOwnershipConflict
		}
		if err := driver.storage.Delete(stage, name); err != nil {
			return nativeStorageObject{}, err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nativeStorageObject{}, err
	}
	file, err := driver.storage.Open(layer.Object.Location, layer.Object.Name, false)
	if err != nil {
		return nativeStorageObject{}, err
	}
	header, err := backupcrypto.ReadHeader(file)
	if err != nil {
		_ = file.Close()
		return nativeStorageObject{}, provider.ErrConfigChanged
	}
	if _, err := driver.storage.Create(ctx, stage, name, "raw", domain.Bytes(header.PlaintextSize)); err != nil {
		_ = file.Close()
		return nativeStorageObject{}, err
	}
	reader, writer := io.Pipe()
	finished := make(chan error, 1)
	go func() {
		decryptErr := backupcrypto.Decrypt(ctx, writer, file, header, layer.DataKey,
			string(repositoryID), string(layer.BackupID),
			layer.Volume.VolumeID, layer.Volume.ObjectID)
		_ = file.Close()
		_ = writer.CloseWithError(decryptErr)
		finished <- decryptErr
	}()
	writeErr := driver.storage.Write(stage, name, reader, header.PlaintextSize)
	_ = reader.CloseWithError(writeErr)
	decryptErr := <-finished
	if writeErr != nil || decryptErr != nil {
		return nativeStorageObject{}, errors.Join(writeErr, decryptErr)
	}
	return driver.storage.Info(ctx, stage, name)
}

func nativeRestoreChainObjectName(operationID domain.OperationID,
	backupID domain.BackupID, volumeID string) string {
	digest := sha256.Sum256([]byte("restore-chain\x00" + string(operationID) + "\x00" +
		string(backupID) + "\x00" + volumeID))
	return "restore_chain_" + hex.EncodeToString(digest[:]) + ".qcow2"
}

func (driver *Driver) nativeRestoreTargetState(ctx context.Context, session Session,
	request nodeproto.BackupRestoreRequest) (
	domain.OperationState, nodeproto.BackupRestoreResult, error,
) {
	complete, err := driver.nativeRestoreCompleted(request)
	if err != nil {
		return domain.OperationStateUncertain, nodeproto.BackupRestoreResult{}, err
	}
	if !complete {
		return domain.OperationStateFailed, nodeproto.BackupRestoreResult{}, nil
	}
	ref, config, err := managedDomain(session, request.CurrentTarget, request.CurrentGeneration)
	if err != nil {
		return domain.OperationStateUncertain, nodeproto.BackupRestoreResult{}, err
	}
	if err := driver.verifyNativeRestoreState(ctx, request, config); err != nil {
		return domain.OperationStateUncertain, nodeproto.BackupRestoreResult{}, err
	}
	power, err := session.DomainState(ref)
	if err != nil || power != domain.PowerStateStopped && power != domain.PowerStateRunning {
		return domain.OperationStateUncertain, nodeproto.BackupRestoreResult{}, err
	}
	result, err := driver.nativeRestoreResultAtPower(ctx, session, request, power)
	if err != nil {
		return domain.OperationStateUncertain, nodeproto.BackupRestoreResult{}, err
	}
	return domain.OperationStateSucceeded, result, nil
}

func (driver *Driver) nativeRestoreResultAtPower(ctx context.Context, session Session,
	request nodeproto.BackupRestoreRequest, expected domain.PowerState) (nodeproto.BackupRestoreResult, error) {
	ref, config, err := managedDomain(session, request.CurrentTarget,
		request.Operation.BindingGeneration)
	if err != nil {
		return nodeproto.BackupRestoreResult{}, err
	}
	power, err := session.DomainState(ref)
	if err != nil || power != expected {
		return nodeproto.BackupRestoreResult{}, provider.ErrProviderBusy
	}
	expectedConfiguration := *request.RestoredNativeConfiguration
	expectedConfiguration.Unknown = nil
	if !nativeConfigMatchesDomain(config, expectedConfiguration) {
		return nodeproto.BackupRestoreResult{}, provider.ErrConfigChanged
	}
	byDevice := make(map[string]domainDisk, len(config.Disks))
	for _, disk := range config.Disks {
		byDevice[disk.Device] = disk
	}
	if config.CloudInit != nil {
		byDevice[config.CloudInit.Device] = *config.CloudInit
	}
	volumes := make([]nodeproto.BackupRestoreVolumeResult, len(request.Volumes))
	for index, target := range request.Volumes {
		attachment, exists := nativeRestoreAttachment(request, target.VolumeID)
		if !exists {
			return nodeproto.BackupRestoreResult{}, provider.ErrConfigChanged
		}
		device := attachment.Target
		disk, exists := byDevice[device]
		if !exists || disk.ObjectID != target.ObjectID || disk.Format != target.Format {
			return nodeproto.BackupRestoreResult{}, provider.ErrOwnershipConflict
		}
		if target.NativeLocation == nil {
			return nodeproto.BackupRestoreResult{}, provider.ErrInvalidTarget
		}
		object, err := driver.storage.Info(ctx, *target.NativeLocation, target.ObjectID)
		if err != nil {
			return nodeproto.BackupRestoreResult{}, provider.ErrOwnershipConflict
		}
		if object.Path != disk.Path || object.Format != target.Format {
			return nodeproto.BackupRestoreResult{}, provider.ErrOwnershipConflict
		}
		if object.Capacity != target.SizeBytes {
			return nodeproto.BackupRestoreResult{}, provider.ErrConfigChanged
		}
		volumes[index] = nodeproto.BackupRestoreVolumeResult{VolumeID: target.VolumeID,
			ObjectID: target.ObjectID}
		delete(byDevice, device)
	}
	if len(byDevice) != 0 {
		return nodeproto.BackupRestoreResult{}, provider.ErrConfigChanged
	}
	digest, err := configurationDigest(config)
	if err != nil {
		return nodeproto.BackupRestoreResult{}, err
	}
	return nodeproto.BackupRestoreResult{BackupID: request.BackupID,
		Target: request.CurrentTarget, Volumes: volumes,
		ConfigurationDigest: digest, Power: power}, nil
}

func nativeRestoreAttachment(request nodeproto.BackupRestoreRequest,
	volumeID string) (domain.NativeDiskAttachment, bool) {
	if request.RestoredNativeConfiguration == nil {
		return domain.NativeDiskAttachment{}, false
	}
	for _, attachment := range request.RestoredNativeConfiguration.Disks {
		if attachment.VolumeID == volumeID &&
			(attachment.Role == "system" || attachment.Role == "data" || attachment.Role == "cloud_init") {
			return attachment, true
		}
	}
	return domain.NativeDiskAttachment{}, false
}
