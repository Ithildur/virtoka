package native

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"

	"github.com/Ithildur/virtoka/internal/backupcrypto"
	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/node/objectstore"
	"github.com/Ithildur/virtoka/internal/node/pbsrepo"
	"github.com/Ithildur/virtoka/internal/node/provider"
	"github.com/Ithildur/virtoka/internal/node/transferfile"
	"github.com/Ithildur/virtoka/internal/nodeproto"
	"golang.org/x/sys/unix"
)

const (
	maximumNativeBackupManifestBytes = 2 << 20
	nativeBackupManifestVersion      = 8
	nativeBackupAttemptVersion       = 5
)

var errEmptyBackupFile = errors.New("Backup object is empty")

type domainBackupXML struct {
	XMLName     xml.Name       `xml:"domainbackup"`
	Mode        string         `xml:"mode,attr"`
	Incremental string         `xml:"incremental,omitempty"`
	Disks       backupDisksXML `xml:"disks"`
}

type backupDisksXML struct {
	Disks []backupDiskXML `xml:"disk"`
}

type backupDiskXML struct {
	Name   string          `xml:"name,attr"`
	Backup string          `xml:"backup,attr"`
	Type   string          `xml:"type,attr"`
	Driver backupDriverXML `xml:"driver"`
	Target backupTargetXML `xml:"target"`
}

type backupDriverXML struct {
	Type string `xml:"type,attr"`
}

type backupTargetXML struct {
	File string `xml:"file,attr"`
}

type domainCheckpointXML struct {
	XMLName xml.Name           `xml:"domaincheckpoint"`
	Name    string             `xml:"name"`
	Disks   checkpointDisksXML `xml:"disks"`
}

type checkpointDisksXML struct {
	Disks []checkpointDiskXML `xml:"disk"`
}

type checkpointDiskXML struct {
	Name       string `xml:"name,attr"`
	Checkpoint string `xml:"checkpoint,attr"`
	Bitmap     string `xml:"bitmap,attr,omitempty"`
}

type nativeBackupManifest struct {
	Version           uint32                               `json:"version"`
	BackupID          domain.BackupID                      `json:"backup_id"`
	Method            domain.BackupMethod                  `json:"method"`
	BaseBackupID      domain.BackupID                      `json:"base_backup_id,omitempty"`
	ChainRootID       domain.BackupID                      `json:"chain_root_id"`
	ChainDepth        uint32                               `json:"chain_depth"`
	Checkpoint        string                               `json:"checkpoint,omitempty"`
	Consistency       domain.BackupConsistency             `json:"consistency"`
	GuestThawFailed   bool                                 `json:"guest_thaw_failed"`
	SizeBytes         domain.Bytes                         `json:"size_bytes"`
	Volumes           []domain.BackupVolume                `json:"volumes"`
	ProviderArtifacts []nativeBackupProviderArtifact       `json:"provider_artifacts"`
	StateArtifacts    []nativeBackupStateArtifact          `json:"state_artifacts,omitempty"`
	Configuration     *nodeproto.NativeBackupConfiguration `json:"native_configuration,omitempty"`
	Encryption        *nativeBackupEncryption              `json:"encryption,omitempty"`
}

// nativeBackupProviderArtifact is the typed index for one independently
// stored upstream-native document. XML bytes stay in the object named here;
// the JSON manifest never wraps or translates them.
type nativeBackupProviderArtifact struct {
	Kind          string       `json:"kind"`
	Name          string       `json:"name"`
	MediaType     string       `json:"media_type"`
	FormatVersion uint32       `json:"format_version"`
	Digest        string       `json:"digest"`
	Dependencies  []string     `json:"dependencies,omitempty"`
	PlaintextSize domain.Bytes `json:"plaintext_size"`
	ObjectID      string       `json:"object_id"`
	ObjectDigest  string       `json:"object_digest"`
	ObjectSize    domain.Bytes `json:"object_size"`
}

type nativeBackupAttempt struct {
	Version         uint32                      `json:"version"`
	BackupID        domain.BackupID             `json:"backup_id"`
	Consistency     domain.BackupConsistency    `json:"consistency"`
	Offline         bool                        `json:"offline"`
	GuestThawFailed bool                        `json:"guest_thaw_failed"`
	ResumePending   bool                        `json:"resume_pending"`
	StateArtifacts  []nativeBackupStateArtifact `json:"state_artifacts,omitempty"`
}

type nativeBackupEncryption struct {
	Envelope backupcrypto.Envelope `json:"envelope"`
}

type nativeBackupTarget struct {
	BackupID          domain.BackupID
	Repository        nodeproto.NativeStorageTarget
	Directory         string
	ManifestName      string
	AttemptName       string
	VolumeNames       map[string]string
	DiskDevices       map[string]string
	StagingLocations  map[string]nodeproto.NativeStorageTarget
	StagingNames      map[string]string
	ArtifactSetDigest string
	ProviderArtifacts nodeproto.NativeProviderArtifactSet
	StateSources      []nativeBackupStateSource
	PBS               bool
}

type nativeBackupObject struct {
	Location nodeproto.NativeStorageTarget
	Name     string
	nativeStorageObject
}

// nativeBackupExpectation is the immutable manifest contract shared by
// creation and restore. It deliberately contains no live Provider location:
// a manifest records the source storage identity, while restore may choose a
// different destination StorageLocation.
type nativeBackupExpectation struct {
	BackupID             domain.BackupID
	Method               domain.BackupMethod
	BaseBackupID         domain.BackupID
	ChainRootID          domain.BackupID
	ChainDepth           uint32
	Checkpoint           string
	Consistency          domain.BackupConsistency
	AllowCrashConsistent bool
	Volumes              []nativeBackupExpectedVolume
	Configuration        *nodeproto.NativeBackupConfiguration
	ConfigurationRef     *domain.BackupNativeConfiguration
	ObjectID             string
	PBS                  bool
}

func nativeBackupExpectationFromSource(source nodeproto.BackupRestoreSource,
	repository nodeproto.BackupRepositoryTarget) nativeBackupExpectation {
	volumes := make([]nativeBackupExpectedVolume, len(source.Volumes))
	for index, volume := range source.Volumes {
		volumes[index] = nativeBackupExpectedVolume{VolumeID: volume.VolumeID,
			Storage: volume.Storage, Role: volume.Role, Format: volume.Format,
			DeviceIndex: volume.DeviceIndex, Size: volume.Size}
	}
	return nativeBackupExpectation{BackupID: source.BackupID, Method: source.Method,
		BaseBackupID: source.BaseBackupID, ChainRootID: source.ChainRootID,
		ChainDepth: source.ChainDepth, Checkpoint: source.Checkpoint,
		Consistency: source.Consistency, Volumes: volumes,
		ConfigurationRef: source.NativeConfiguration, ObjectID: source.ObjectID,
		PBS: repository.Driver == domain.BackupRepositoryPBS}
}

type nativeBackupExpectedVolume struct {
	VolumeID    string
	Storage     domain.StorageRef
	Role        string
	Format      string
	DeviceIndex uint8
	Size        domain.Bytes
}

func nativeBackupExpectationFromCreate(request nodeproto.BackupCreateRequest) nativeBackupExpectation {
	volumes := make([]nativeBackupExpectedVolume, len(request.Volumes))
	for index, volume := range request.Volumes {
		volumes[index] = nativeBackupExpectedVolume{VolumeID: volume.VolumeID,
			Storage: volume.Storage, Role: volume.Role, Format: volume.Format,
			DeviceIndex: volume.DeviceIndex, Size: volume.SizeBytes}
	}
	expectation := nativeBackupExpectation{BackupID: request.BackupID,
		Method: request.Method, BaseBackupID: request.BaseBackupID,
		ChainRootID: request.ChainRootID, ChainDepth: request.ChainDepth,
		Checkpoint:  request.Checkpoint,
		Consistency: request.DesiredConsistency,
		AllowCrashConsistent: request.DesiredConsistency == domain.BackupGuestFrozen &&
			request.ConsistencyFailure == domain.BackupConsistencyAllowCrashConsistent,
		Volumes: volumes, Configuration: request.NativeConfiguration,
		PBS: request.Repository.Driver == domain.BackupRepositoryPBS}
	if expectation.PBS {
		expectation.ObjectID, _ = pbsrepo.Snapshot(request.Target.ServerID, request.BackupTimeUnix)
	}
	return expectation
}

func nativeBackupExpectationFromRestore(request nodeproto.BackupRestoreRequest) nativeBackupExpectation {
	volumes := make([]nativeBackupExpectedVolume, len(request.Volumes))
	for index, volume := range request.Volumes {
		volumes[index] = nativeBackupExpectedVolume{VolumeID: volume.SourceVolumeID,
			Storage: volume.SourceStorage, Role: volume.Role, Format: volume.Format,
			DeviceIndex: volume.DeviceIndex, Size: volume.SizeBytes}
	}
	return nativeBackupExpectation{BackupID: request.BackupID,
		Method: request.Method, BaseBackupID: request.BaseBackupID,
		ChainRootID: request.ChainRootID, ChainDepth: request.ChainDepth,
		Checkpoint:  request.Checkpoint,
		Consistency: request.Consistency,
		Volumes:     volumes, Configuration: request.BackupNativeConfiguration,
		ObjectID: request.BackupObjectID, PBS: request.Repository.Driver == domain.BackupRepositoryPBS}
}

func (expectation nativeBackupExpectation) acceptsConsistency(actual domain.BackupConsistency) bool {
	return actual == expectation.Consistency || expectation.AllowCrashConsistent &&
		expectation.Consistency == domain.BackupGuestFrozen && actual == domain.BackupCrashConsistent
}

func checkpointCoversNativeBackup(checkpoint DomainCheckpointState, target nativeBackupTarget) bool {
	if checkpoint.Name == "" || len(target.DiskDevices) == 0 ||
		len(checkpoint.Bitmaps) < len(target.DiskDevices) {
		return false
	}
	for _, device := range target.DiskDevices {
		if checkpoint.Bitmaps[device] != checkpoint.Name {
			return false
		}
	}
	return true
}

func nativeBackupVolumeBitmap(request nodeproto.BackupCreateRequest,
	volume nodeproto.BackupVolumeTarget) string {
	if volume.Role == "cloud_init" {
		return ""
	}
	return request.Checkpoint
}

func prepareNativeBackupConsistency(session Session, ref DomainRef,
	request nodeproto.BackupCreateRequest) (nativeBackupAttempt, bool, error) {
	attempt := nativeBackupAttempt{Version: nativeBackupAttemptVersion, BackupID: request.BackupID,
		Consistency: domain.BackupCrashConsistent}
	if request.DesiredConsistency == domain.BackupCrashConsistent {
		return attempt, false, nil
	}
	guest, ok := session.(GuestFilesystemSession)
	if !ok {
		if request.AcceptsConsistency(domain.BackupCrashConsistent) {
			return attempt, false, nil
		}
		return nativeBackupAttempt{}, false, provider.ErrCapabilityMissing
	}
	status, err := guest.GuestFilesystemStatus(ref)
	if err != nil {
		if request.AcceptsConsistency(domain.BackupCrashConsistent) {
			return attempt, false, nil
		}
		return nativeBackupAttempt{}, false, provider.ErrCapabilityMissing
	}
	if status != "thawed" {
		return nativeBackupAttempt{}, false, provider.ErrProviderBusy
	}
	if err := guest.FreezeGuestFilesystems(ref); err != nil {
		// A failed Agent response can race a successful freeze. Never start a
		// crash-consistent backup until a second observation proves the guest is
		// thawed again.
		current, statusErr := guest.GuestFilesystemStatus(ref)
		if statusErr != nil {
			return nativeBackupAttempt{}, false, fmt.Errorf("verify failed guest freeze cleanup: %w", statusErr)
		}
		if current == "frozen" {
			if thawErr := guest.ThawGuestFilesystems(ref); thawErr != nil {
				return nativeBackupAttempt{}, false, fmt.Errorf("recover failed guest freeze: %w", thawErr)
			}
		}
		if request.AcceptsConsistency(domain.BackupCrashConsistent) {
			return attempt, false, nil
		}
		return nativeBackupAttempt{}, false, provider.ErrCapabilityMissing
	}
	attempt.Consistency = domain.BackupGuestFrozen
	return attempt, true, nil
}

// StartBackup creates operation-owned repository objects and starts one
// libvirt push backup for writable disks. The immutable cloud-init seed is
// copied separately because libvirt's domain backup API does not include
// read-only media.
func (driver *Driver) StartBackup(ctx context.Context,
	request nodeproto.BackupCreateRequest) (nodeproto.ProviderTask, error) {
	if request.Validate() != nil || request.Target.Native == nil {
		return nodeproto.ProviderTask{}, provider.ErrCapabilityMissing
	}
	var task nodeproto.ProviderTask
	err := driver.backend.Do(ctx, func(session Session) (actionErr error) {
		ref, target, err := driver.nativeBackupState(ctx, session, request)
		if err != nil {
			return err
		}
		defer clearNativeBackupTarget(&target)
		if err := driver.requireNativeBackupCapacity(request, target); err != nil {
			return err
		}
		power, err := session.DomainState(ref)
		if err != nil || power != domain.PowerStateRunning && power != domain.PowerStatePaused &&
			power != domain.PowerStateStopped {
			return provider.ErrProviderBusy
		}
		offline := power == domain.PowerStateStopped
		if offline && request.Checkpoint != "" {
			return provider.ErrConfigChanged
		}
		if request.Method == domain.BackupMethodIncremental {
			checkpoint, found, checkpointErr := session.DomainCheckpoint(ref, request.BaseCheckpoint)
			if checkpointErr != nil {
				return checkpointErr
			}
			if !found || checkpoint.Name != request.BaseCheckpoint ||
				!checkpointCoversNativeBackup(checkpoint, target) {
				return provider.ErrConfigChanged
			}
		}
		if !offline && nativeBackupHasTPM(target.StateSources) {
			return fmt.Errorf("%w: Native TPM Backup requires a stopped guest", provider.ErrCapabilityMissing)
		}
		existing, err := driver.nativeBackupObjects(ctx, target)
		if err != nil {
			return err
		}
		if len(existing) != 0 {
			return provider.ErrOwnershipConflict
		}
		staging, err := driver.nativeBackupStagingObjects(ctx, target)
		if err != nil {
			return err
		}
		if len(staging) != 0 {
			return provider.ErrOwnershipConflict
		}
		attempt := nativeBackupAttempt{Version: nativeBackupAttemptVersion, BackupID: request.BackupID}
		attemptWritten := false
		if offline {
			attempt.Consistency = domain.BackupCrashConsistent
			attempt.Offline = true
			if !request.AcceptsConsistency(attempt.Consistency) {
				return fmt.Errorf("%w: stopped Native guest does not satisfy the requested Backup consistency",
					provider.ErrCapabilityMissing)
			}
			if err := writeNativeBackupAttempt(target, request.Operation.OperationID, attempt); err != nil {
				return err
			}
			attemptWritten = true
		}
		type createdObject struct {
			location nodeproto.NativeStorageTarget
			name     string
		}
		created := make([]createdObject, 0, len(request.Volumes))
		started := false
		defer func() {
			if started {
				return
			}
			for index := len(created) - 1; index >= 0; index-- {
				if cleanupErr := driver.storage.Delete(created[index].location, created[index].name); cleanupErr != nil {
					actionErr = fmt.Errorf("Native Backup target cleanup is uncertain")
				}
			}
		}()
		document := domainBackupXML{Mode: "push", Incremental: request.BaseCheckpoint}
		for _, volume := range request.Volumes {
			location := target.StagingLocations[volume.VolumeID]
			name := target.StagingNames[volume.VolumeID]
			var createdVolume nativeStorageObject
			if offline || volume.Role == "cloud_init" {
				destinationFormat := "qcow2"
				if volume.Role == "cloud_init" {
					destinationFormat = "raw"
				}
				createdVolume, err = driver.storage.Clone(ctx, *volume.NativeLocation, volume.ObjectID,
					volume.Format, location, name, destinationFormat, volume.SizeBytes,
					request.Execution.RateLimitBPS())
			} else {
				createdVolume, err = driver.storage.Create(ctx, location, name, "qcow2", volume.SizeBytes)
			}
			if err != nil {
				return err
			}
			created = append(created, createdObject{location: location, name: name})
			if !validManagedPath(createdVolume.Path) {
				return fmt.Errorf("Native Backup target path is invalid")
			}
			if volume.Role != "cloud_init" {
				document.Disks.Disks = append(document.Disks.Disks, backupDiskXML{
					Name: target.DiskDevices[volume.VolumeID], Backup: "yes", Type: "file",
					Driver: backupDriverXML{Type: "qcow2"}, Target: backupTargetXML{File: createdVolume.Path},
				})
			}
		}
		if !offline && len(document.Disks.Disks) == 0 {
			return provider.ErrConfigChanged
		}
		raw, err := xml.Marshal(document)
		if err != nil {
			return err
		}
		checkpointDocument := ""
		if request.Checkpoint != "" {
			checkpoint := domainCheckpointXML{Name: request.Checkpoint}
			for _, disk := range document.Disks.Disks {
				checkpoint.Disks.Disks = append(checkpoint.Disks.Disks, checkpointDiskXML{
					Name: disk.Name, Checkpoint: "bitmap", Bitmap: request.Checkpoint,
				})
			}
			encoded, marshalErr := xml.Marshal(checkpoint)
			if marshalErr != nil {
				return marshalErr
			}
			checkpointDocument = string(encoded)
		}
		frozen := false
		if !offline {
			attempt, frozen, err = prepareNativeBackupConsistency(session, ref, request)
			if err != nil {
				return err
			}
		}
		guestFrozen := frozen
		pausedByBackup := false
		var pause DomainPauseSession
		releaseBarrier := func() error {
			var releaseErr error
			if pausedByBackup {
				if err := pause.ResumeDomain(ref); err != nil {
					return fmt.Errorf("resume Native guest after Backup point: %w", err)
				}
				pausedByBackup = false
				attempt.ResumePending = false
				if observed, err := session.DomainState(ref); err != nil || observed != domain.PowerStateRunning {
					releaseErr = fmt.Errorf("verify Native guest Backup resume")
				}
			}
			if guestFrozen {
				guest := session.(GuestFilesystemSession)
				if err := guest.ThawGuestFilesystems(ref); err != nil {
					attempt.GuestThawFailed = true
					releaseErr = errors.Join(releaseErr, fmt.Errorf("thaw Native Backup guest: %w", err))
				} else {
					guestFrozen = false
				}
			}
			if attemptWritten {
				releaseErr = errors.Join(releaseErr,
					writeNativeBackupAttempt(target, request.Operation.OperationID, attempt))
			}
			return releaseErr
		}
		defer func() { actionErr = errors.Join(actionErr, releaseBarrier()) }()
		var needsPause bool
		pause, needsPause = session.(DomainPauseSession)
		if len(target.StateSources) != 0 && power == domain.PowerStateRunning {
			if !needsPause {
				return provider.ErrCapabilityMissing
			}
			attempt.ResumePending = true
		}
		if !attemptWritten {
			if err := writeNativeBackupAttempt(target, request.Operation.OperationID, attempt); err != nil {
				return err
			}
			attemptWritten = true
		}
		if attempt.ResumePending {
			if err := pause.SuspendDomain(ref); err != nil {
				return fmt.Errorf("pause Native guest for mutable-state Backup: %w", err)
			}
			pausedByBackup = true
			observed, stateErr := session.DomainState(ref)
			if stateErr != nil || observed != domain.PowerStatePaused {
				return fmt.Errorf("verify Native guest Backup pause")
			}
		}
		stateObjects, err := captureNativeBackupState(target.StateSources)
		if err != nil {
			return err
		}
		stateIndexes, storedState, err := driver.publishNativeBackupStateArtifacts(ctx, target,
			stateObjects, string(request.Repository.RepositoryID), request.Repository.Secrets.DataKey)
		clearNativeBackupStateObjects(stateObjects)
		if err != nil {
			return err
		}
		for _, object := range storedState {
			created = append(created, createdObject{location: object.Location, name: object.Name})
		}
		attempt.StateArtifacts = stateIndexes
		if err := writeNativeBackupAttempt(target, request.Operation.OperationID, attempt); err != nil {
			return err
		}
		if offline {
			started = true
			task = nodeproto.ProviderTask{Reference: nativeTaskRef(nodeproto.MethodBackupCreate, ref.UUID),
				Complete: true, Succeeded: true}
			return nil
		}
		// Crossing this call boundary may have started a libvirt job even when the
		// client receives an error. From here on deterministic objects belong to
		// reconciliation; deleting them would race a possibly running backup.
		started = true
		beginErr := session.BeginDomainBackup(ref, string(raw), checkpointDocument)
		if beginErr == nil {
			if limit := request.Execution.RateLimitBPS(); limit != 0 {
				for _, disk := range document.Disks.Disks {
					if err := session.SetDomainBackupSpeed(ref, disk.Name, uint64(limit)); err != nil {
						beginErr = fmt.Errorf("set Native Backup speed: %w", err)
						break
					}
				}
			}
		}
		if releaseErr := releaseBarrier(); releaseErr != nil {
			return errors.Join(beginErr, releaseErr)
		}
		if beginErr != nil {
			return fmt.Errorf("start Native libvirt Backup: %w", beginErr)
		}
		state, err := session.DomainBackupState(ref)
		if err != nil {
			return fmt.Errorf("read Native Backup acceptance")
		}
		task = nodeproto.ProviderTask{Reference: nativeTaskRef(nodeproto.MethodBackupCreate, ref.UUID)}
		switch state {
		case BackupJobRunning:
		case BackupJobSucceeded:
			task.Complete, task.Succeeded = true, true
		case BackupJobFailed:
			task.Complete = true
		default:
			return fmt.Errorf("Native Backup acceptance is uncertain")
		}
		return nil
	})
	return task, err
}

// FinalizeBackup hashes every completed external object and atomically writes
// a small manifest into the Node-resolved repository directory.
func (driver *Driver) FinalizeBackup(ctx context.Context,
	request nodeproto.BackupCreateRequest) (nodeproto.BackupCreateResult, error) {
	if request.Validate() != nil || request.Target.Native == nil || driver.digest == nil {
		return nodeproto.BackupCreateResult{}, provider.ErrInvalidTarget
	}
	var result nodeproto.BackupCreateResult
	err := driver.backend.Do(ctx, func(session Session) error {
		ref, target, err := driver.nativeBackupState(ctx, session, request)
		if err != nil {
			return err
		}
		defer clearNativeBackupTarget(&target)
		objects, err := driver.nativeBackupObjects(ctx, target)
		if err != nil {
			return err
		}
		if existing, found, err := driver.verifiedNativeBackupManifest(
			ctx, request.Repository, nativeBackupExpectationFromCreate(request), target, objects); err != nil {
			return err
		} else if found {
			if err := driver.removeNativeBackupStaging(ctx, target); err != nil {
				return err
			}
			if err := removeNativeBackupAttempt(target); err != nil {
				return err
			}
			result = existing
			return driver.publishNativeExternalBackup(ctx, request, result, target)
		}
		attempt, err := recoverNativeBackupGuest(session, ref, target, request)
		if err != nil {
			return err
		}
		result, err = driver.finalizeBackupSession(ctx, session, request, ref, target, objects, attempt)
		if err != nil {
			return err
		}
		return driver.publishNativeExternalBackup(ctx, request, result, target)
	})
	if err != nil {
		return nodeproto.BackupCreateResult{}, err
	}
	if result.Validate() != nil {
		return nodeproto.BackupCreateResult{}, fmt.Errorf("Native Backup result is invalid")
	}
	return result, nil
}

// ReconcileBackup observes or removes only deterministic objects owned by the
// interrupted Operation. It never starts another libvirt backup.
func (driver *Driver) ReconcileBackup(ctx context.Context,
	request nodeproto.BackupCreateRequest) (provider.BackupCreateReconcile, error) {
	durable := request
	durable.Repository.ClearSecrets()
	if durable.ValidateIntent() != nil || request.Target.Native == nil {
		return provider.BackupCreateReconcile{State: domain.OperationStateUncertain}, provider.ErrInvalidTarget
	}
	var result nodeproto.BackupCreateResult
	state := domain.OperationStateUncertain
	guestThawRecovered := false
	err := driver.backend.Do(ctx, func(session Session) error {
		target, _, err := driver.nativeBackupRepositoryState(request)
		if err != nil {
			return err
		}
		objects, err := driver.nativeBackupObjects(ctx, target)
		if err != nil {
			return err
		}
		if len(request.Repository.Secrets.DataKey) == backupcrypto.KeySize {
			if existing, found, err := driver.verifiedNativeBackupManifest(
				ctx, request.Repository, nativeBackupExpectationFromCreate(request), target, objects); err != nil {
				return err
			} else if found {
				_, fullTarget, stateErr := driver.nativeBackupState(ctx, session, request)
				if stateErr != nil {
					return stateErr
				}
				defer clearNativeBackupTarget(&fullTarget)
				if err := driver.removeNativeBackupStaging(ctx, fullTarget); err != nil {
					return err
				}
				if err := removeNativeBackupAttempt(target); err != nil {
					return err
				}
				if err := driver.publishNativeExternalBackup(ctx, request, existing, target); err != nil {
					return err
				}
				result, state = existing, domain.OperationStateSucceeded
				guestThawRecovered = existing.GuestThawFailed
				return nil
			}
		}
		ref, target, err := driver.nativeBackupState(ctx, session, request)
		if err != nil {
			return err
		}
		defer clearNativeBackupTarget(&target)
		staging, err := driver.nativeBackupStagingObjects(ctx, target)
		if err != nil {
			return err
		}
		attempt, err := recoverNativeBackupGuest(session, ref, target, request)
		if err != nil {
			return err
		}
		guestThawRecovered = attempt.GuestThawFailed
		stateObjects, err := driver.nativeBackupStateArtifactObjects(ctx, target)
		if err != nil {
			return err
		}
		if attempt.Offline {
			complete := len(staging) == len(request.Volumes) && len(attempt.StateArtifacts) == len(target.StateSources)
			if complete && len(stateObjects) == len(attempt.StateArtifacts) {
				if len(request.Repository.Secrets.DataKey) != backupcrypto.KeySize {
					return nil
				}
				result, err = driver.finalizeBackupSession(ctx, session, request, ref, target, objects, attempt)
				if err == nil {
					err = driver.publishNativeExternalBackup(ctx, request, result, target)
				}
				if err == nil {
					state = domain.OperationStateSucceeded
				}
				return err
			}
			if err := driver.removeNativeBackupObjects(objects); err != nil {
				return err
			}
			if err := driver.removeNativeBackupObjects(staging); err != nil {
				return err
			}
			if err := driver.removeNativeBackupObjects(stateObjects); err != nil {
				return err
			}
			if err := removeNativeBackupAttempt(target); err != nil {
				return err
			}
			state = domain.OperationStateFailed
			return nil
		}
		job, err := session.DomainBackupState(ref)
		if err != nil {
			return fmt.Errorf("read Native Backup job state: %w", err)
		}
		switch job {
		case BackupJobSucceeded:
			if len(request.Repository.Secrets.DataKey) != backupcrypto.KeySize {
				return nil
			}
			var finalizeErr error
			result, finalizeErr = driver.finalizeBackupSession(ctx, session, request, ref, target, objects, attempt)
			if finalizeErr == nil {
				finalizeErr = driver.publishNativeExternalBackup(ctx, request, result, target)
			}
			if finalizeErr == nil {
				state = domain.OperationStateSucceeded
			}
			return finalizeErr
		case BackupJobFailed:
			if err := driver.removeNativeBackupObjects(objects); err != nil {
				return err
			}
			if err := driver.removeNativeBackupObjects(staging); err != nil {
				return err
			}
			if err := driver.removeNativeBackupObjects(stateObjects); err != nil {
				return err
			}
			if err := removeNativeBackupAttempt(target); err != nil {
				return err
			}
			state = domain.OperationStateFailed
		case BackupJobAbsent:
			manifestPresent, inspectErr := nativeBackupManifestExists(target)
			if inspectErr != nil {
				return inspectErr
			}
			if len(objects) == 0 && len(staging) == 0 && len(stateObjects) == 0 && !manifestPresent {
				if err := removeNativeBackupAttempt(target); err != nil {
					return err
				}
				state = domain.OperationStateFailed
			}
		}
		return nil
	})
	return provider.BackupCreateReconcile{Result: result, State: state,
		GuestThawRecovered: guestThawRecovered}, err
}

func recoverNativeBackupGuest(session Session, ref DomainRef, target nativeBackupTarget,
	request nodeproto.BackupCreateRequest) (nativeBackupAttempt, error) {
	attempt, err := readNativeBackupAttempt(target, request)
	if err != nil {
		return nativeBackupAttempt{}, err
	}
	if attempt.ResumePending {
		power, stateErr := session.DomainState(ref)
		if stateErr != nil {
			return nativeBackupAttempt{}, fmt.Errorf("inspect paused Native Backup guest: %w", stateErr)
		}
		if power == domain.PowerStatePaused {
			pause, ok := session.(DomainPauseSession)
			if !ok {
				return nativeBackupAttempt{}, fmt.Errorf("recover paused Native Backup guest: %w", provider.ErrCapabilityMissing)
			}
			if err := pause.ResumeDomain(ref); err != nil {
				return nativeBackupAttempt{}, fmt.Errorf("recover paused Native Backup guest: %w", err)
			}
			power, stateErr = session.DomainState(ref)
			if stateErr != nil || power != domain.PowerStateRunning {
				return nativeBackupAttempt{}, fmt.Errorf("verify recovered Native Backup guest")
			}
		} else if power != domain.PowerStateRunning {
			return nativeBackupAttempt{}, fmt.Errorf("paused Native Backup guest has an invalid power state")
		}
		attempt.ResumePending = false
		if err := writeNativeBackupAttempt(target, request.Operation.OperationID, attempt); err != nil {
			return nativeBackupAttempt{}, err
		}
	}
	if attempt.Consistency != domain.BackupGuestFrozen {
		return attempt, nil
	}
	guest, ok := session.(GuestFilesystemSession)
	if !ok {
		return nativeBackupAttempt{}, fmt.Errorf("recover guest-frozen Backup: %w", provider.ErrCapabilityMissing)
	}
	status, err := guest.GuestFilesystemStatus(ref)
	if err != nil {
		return nativeBackupAttempt{}, fmt.Errorf("inspect guest-frozen Backup cleanup: %w", err)
	}
	if status == "thawed" {
		return attempt, nil
	}
	if status != "frozen" {
		return nativeBackupAttempt{}, fmt.Errorf("guest-frozen Backup has an invalid filesystem state")
	}
	if !attempt.GuestThawFailed {
		attempt.GuestThawFailed = true
		if err := writeNativeBackupAttempt(target, request.Operation.OperationID, attempt); err != nil {
			return nativeBackupAttempt{}, err
		}
	}
	if err := guest.ThawGuestFilesystems(ref); err != nil {
		return nativeBackupAttempt{}, fmt.Errorf("recover guest-frozen Backup thaw: %w", err)
	}
	return attempt, nil
}

func (driver *Driver) finalizeBackupSession(ctx context.Context, session Session,
	request nodeproto.BackupCreateRequest, ref DomainRef, target nativeBackupTarget,
	objects map[string]nativeBackupObject, attempt nativeBackupAttempt) (nodeproto.BackupCreateResult, error) {
	if !request.Repository.EncryptionRequired {
		return nodeproto.BackupCreateResult{}, provider.ErrInvalidTarget
	}
	return driver.finalizeEncryptedBackupSession(ctx, session, request, ref, target, objects, attempt)
}

func (driver *Driver) finalizeEncryptedBackupSession(ctx context.Context, session Session,
	request nodeproto.BackupCreateRequest, ref DomainRef, target nativeBackupTarget,
	objects map[string]nativeBackupObject, attempt nativeBackupAttempt) (nodeproto.BackupCreateResult, error) {
	if len(request.Repository.Secrets.DataKey) != backupcrypto.KeySize {
		return nodeproto.BackupCreateResult{}, fmt.Errorf("Native Backup repository key is unavailable")
	}
	if !attempt.Offline {
		state, err := session.DomainBackupState(ref)
		if err != nil || state != BackupJobSucceeded {
			return nodeproto.BackupCreateResult{}, fmt.Errorf("Native Backup job is not verified complete")
		}
	}
	staging, err := driver.nativeBackupStagingObjects(ctx, target)
	if err != nil {
		return nodeproto.BackupCreateResult{}, err
	}
	if len(staging) != len(request.Volumes) {
		return nodeproto.BackupCreateResult{}, fmt.Errorf("Native Backup plaintext staging set is incomplete")
	}
	if len(objects) != 0 {
		if err := driver.removeNativeBackupObjects(objects); err != nil {
			return nodeproto.BackupCreateResult{}, err
		}
	}
	artifactObjects, err := driver.nativeBackupProviderArtifactObjects(ctx, target)
	if err != nil {
		return nodeproto.BackupCreateResult{}, err
	}
	if err := driver.removeNativeBackupObjects(artifactObjects); err != nil {
		return nodeproto.BackupCreateResult{}, err
	}
	envelope, dataKey, err := backupcrypto.NewEnvelope(request.Repository.Secrets.DataKey,
		string(request.Repository.RepositoryID), string(request.BackupID))
	if err != nil {
		return nodeproto.BackupCreateResult{}, err
	}
	defer clear(dataKey)
	created := make(map[string]nativeBackupObject, len(request.Volumes))
	createdArtifacts := make(map[string]nativeBackupObject)
	published := false
	defer func() {
		if published {
			return
		}
		_ = driver.removeNativeBackupObjects(created)
		_ = driver.removeNativeBackupObjects(createdArtifacts)
	}()
	volumes := make([]domain.BackupVolume, 0, len(request.Volumes))
	var total domain.Bytes
	for _, volume := range request.Volumes {
		stage, exists := staging[target.StagingNames[volume.VolumeID]]
		if !exists {
			return nodeproto.BackupCreateResult{}, fmt.Errorf("Native Backup plaintext staging object is absent")
		}
		sourcePath := stage.Path
		if !validManagedPath(sourcePath) {
			return nodeproto.BackupCreateResult{}, provider.ErrOwnershipConflict
		}
		plaintextSize, err := regularBackupFileSize(sourcePath)
		if err != nil {
			return nodeproto.BackupCreateResult{}, err
		}
		ciphertextSize, err := backupcrypto.CiphertextSize(plaintextSize)
		if err != nil || ciphertextSize > uint64(^domain.Bytes(0)) {
			return nodeproto.BackupCreateResult{}, fmt.Errorf("Native encrypted Backup object size is invalid")
		}
		name := target.VolumeNames[volume.VolumeID]
		stored, err := driver.storage.Create(ctx, target.Repository, name, "raw", domain.Bytes(ciphertextSize))
		if err != nil {
			return nodeproto.BackupCreateResult{}, err
		}
		object := nativeBackupObject{Location: target.Repository, Name: name, nativeStorageObject: stored}
		created[name] = object
		destinationPath := object.Path
		if filepath.Dir(destinationPath) != target.Directory || filepath.Base(destinationPath) != name {
			return nodeproto.BackupCreateResult{}, provider.ErrOwnershipConflict
		}
		if err := encryptNativeBackupFile(ctx, sourcePath, destinationPath, plaintextSize, dataKey,
			string(request.Repository.RepositoryID), string(request.BackupID), volume.VolumeID, name); err != nil {
			return nodeproto.BackupCreateResult{}, err
		}
		digest, storedSize, err := driver.digest(ctx, destinationPath)
		if err != nil || uint64(storedSize) != ciphertextSize || ^uint64(0)-uint64(total) < ciphertextSize {
			return nodeproto.BackupCreateResult{}, fmt.Errorf("verify encrypted Native Backup object")
		}
		total += storedSize
		volumes = append(volumes, domain.BackupVolume{VolumeID: volume.VolumeID,
			Storage: volume.Storage, Role: volume.Role, Format: volume.Format,
			DeviceIndex: volume.DeviceIndex, Size: volume.SizeBytes, Digest: digest, ObjectID: name,
			Bitmap: nativeBackupVolumeBitmap(request, volume)})
	}
	providerArtifacts, artifactObjects, err := driver.publishNativeBackupProviderArtifacts(ctx, target, dataKey,
		string(request.Repository.RepositoryID), string(request.BackupID))
	if err != nil {
		return nodeproto.BackupCreateResult{}, err
	}
	createdArtifacts = artifactObjects
	for _, artifact := range providerArtifacts {
		if ^uint64(0)-uint64(total) < uint64(artifact.ObjectSize) {
			return nodeproto.BackupCreateResult{}, fmt.Errorf("Native encrypted Backup object size overflows")
		}
		total += artifact.ObjectSize
	}
	stateArtifacts, stateSize, err := driver.readNativeBackupStateArtifacts(ctx, target.Repository,
		attempt.StateArtifacts, request.Repository.Secrets.DataKey,
		string(request.Repository.RepositoryID), string(request.BackupID))
	if err != nil || validateNativeBackupStateSet(target.ProviderArtifacts, attempt.StateArtifacts) != nil ||
		^uint64(0)-uint64(total) < uint64(stateSize) {
		clearNativeBackupStateObjects(stateArtifacts)
		return nodeproto.BackupCreateResult{}, fmt.Errorf("verify encrypted Native Backup mutable state")
	}
	clearNativeBackupStateObjects(stateArtifacts)
	total += stateSize
	configuration := *request.NativeConfiguration
	configuration.ArtifactSetDigest = target.ArtifactSetDigest
	manifest := nativeBackupManifest{Version: nativeBackupManifestVersion, BackupID: request.BackupID,
		Method: request.Method, BaseBackupID: request.BaseBackupID,
		ChainRootID: request.ChainRootID, ChainDepth: request.ChainDepth,
		Checkpoint:  request.Checkpoint,
		Consistency: attempt.Consistency, GuestThawFailed: attempt.GuestThawFailed,
		SizeBytes: total, Volumes: volumes, ProviderArtifacts: providerArtifacts,
		StateArtifacts: attempt.StateArtifacts,
		Configuration:  &configuration,
		Encryption:     &nativeBackupEncryption{Envelope: envelope}}
	payload, err := json.Marshal(manifest)
	if err != nil || len(payload) > maximumNativeBackupManifestBytes {
		return nodeproto.BackupCreateResult{}, fmt.Errorf("encode encrypted Native Backup manifest")
	}
	if err := writeBackupManifest(target.Directory, target.ManifestName,
		string(request.Operation.OperationID), payload); err != nil {
		return nodeproto.BackupCreateResult{}, err
	}
	published = true
	expectation := nativeBackupExpectationFromCreate(request)
	verified, found, err := driver.verifiedNativeBackupManifest(ctx, request.Repository,
		expectation, target, created)
	expectedObjectID := target.ManifestName
	if expectation.ObjectID != "" {
		expectedObjectID = expectation.ObjectID
	}
	if err != nil || !found || !sameNativeBackupResult(verified, nodeproto.BackupCreateResult{
		BackupID: request.BackupID, Method: request.Method, BaseBackupID: request.BaseBackupID,
		ChainRootID: request.ChainRootID, ChainDepth: request.ChainDepth,
		Checkpoint: request.Checkpoint, ObjectID: expectedObjectID, Digest: verified.Digest,
		SizeBytes: total, Consistency: attempt.Consistency,
		GuestThawFailed: attempt.GuestThawFailed, Volumes: volumes,
		NativeConfiguration: nativeBackupConfigurationRef(configuration),
	}) {
		return nodeproto.BackupCreateResult{}, fmt.Errorf("verify encrypted Native Backup manifest")
	}
	if err := driver.removeNativeBackupObjects(staging); err != nil {
		return nodeproto.BackupCreateResult{}, err
	}
	if err := removeNativeBackupAttempt(target); err != nil {
		return nodeproto.BackupCreateResult{}, err
	}
	return verified, nil
}

func (driver *Driver) verifiedNativeBackupManifest(ctx context.Context,
	repository nodeproto.BackupRepositoryTarget, expectation nativeBackupExpectation,
	target nativeBackupTarget,
	objects map[string]nativeBackupObject) (nodeproto.BackupCreateResult, bool, error) {
	result, manifest, found, err := readNativeBackupManifestDocument(
		filepath.Join(target.Directory, target.ManifestName), expectation)
	if err != nil || !found {
		return nodeproto.BackupCreateResult{}, found, err
	}
	if len(objects) != len(expectation.Volumes) {
		return nodeproto.BackupCreateResult{}, false, fmt.Errorf("Native Backup manifest references an incomplete object set")
	}
	byID := make(map[string]domain.BackupVolume, len(result.Volumes))
	for _, volume := range result.Volumes {
		byID[volume.VolumeID] = volume
	}
	if manifest.Encryption == nil ||
		len(repository.Secrets.DataKey) != backupcrypto.KeySize {
		return nodeproto.BackupCreateResult{}, false, fmt.Errorf("Native Backup repository key is unavailable")
	}
	dataKey, err := backupcrypto.OpenEnvelope(repository.Secrets.DataKey,
		manifest.Encryption.Envelope, string(repository.RepositoryID), string(expectation.BackupID))
	if err != nil {
		return nodeproto.BackupCreateResult{}, false, err
	}
	defer clear(dataKey)
	providerArtifacts, artifactSize, err := driver.readNativeBackupProviderArtifacts(ctx,
		target.Repository, manifest, dataKey, string(repository.RepositoryID), string(expectation.BackupID))
	if err != nil {
		return nodeproto.BackupCreateResult{}, false, err
	}
	stateArtifacts, stateSize, stateErr := driver.readNativeBackupStateArtifacts(ctx, target.Repository,
		manifest.StateArtifacts, repository.Secrets.DataKey,
		string(repository.RepositoryID), string(expectation.BackupID))
	if stateErr != nil || validateNativeBackupStateSet(providerArtifacts,
		manifest.StateArtifacts) != nil ||
		^uint64(0)-uint64(artifactSize) < uint64(stateSize) {
		clearNativeBackupStateObjects(stateArtifacts)
		clearProviderArtifacts(providerArtifacts)
		return nodeproto.BackupCreateResult{}, false, provider.ErrOwnershipConflict
	}
	clearNativeBackupStateObjects(stateArtifacts)
	clearProviderArtifacts(providerArtifacts)
	total := artifactSize + stateSize
	for _, expected := range expectation.Volumes {
		name := target.VolumeNames[expected.VolumeID]
		stored, exists := byID[expected.VolumeID]
		object, objectExists := objects[name]
		if !exists || !objectExists || stored.ObjectID != name {
			return nodeproto.BackupCreateResult{}, false, fmt.Errorf("Native Backup manifest object identity is invalid")
		}
		path := object.Path
		if filepath.Dir(path) != target.Directory || filepath.Base(path) != name {
			return nodeproto.BackupCreateResult{}, false, provider.ErrOwnershipConflict
		}
		digest, size, err := driver.digest(ctx, path)
		if err != nil || digest != stored.Digest || size == 0 || ^uint64(0)-uint64(total) < uint64(size) {
			return nodeproto.BackupCreateResult{}, false, fmt.Errorf("Native Backup object does not match its manifest")
		}
		total += size
		if err := verifyEncryptedNativeBackupFile(ctx, path, uint64(size), dataKey,
			string(repository.RepositoryID), string(expectation.BackupID), expected.VolumeID, name); err != nil {
			return nodeproto.BackupCreateResult{}, false, err
		}
	}
	if total != result.SizeBytes {
		return nodeproto.BackupCreateResult{}, false, fmt.Errorf("Native Backup size does not match its manifest")
	}
	return result, true, nil
}

func (driver *Driver) nativeBackupState(ctx context.Context, session Session, request nodeproto.BackupCreateRequest) (DomainRef, nativeBackupTarget, error) {
	ref, config, err := managedDomain(session, request.Target, request.Operation.BindingGeneration)
	if err != nil {
		return DomainRef{}, nativeBackupTarget{}, err
	}
	providerRevision, err := configurationDigest(config)
	if err != nil || request.NativeConfiguration == nil ||
		providerRevision != request.NativeConfiguration.ProviderRevision {
		return DomainRef{}, nativeBackupTarget{}, provider.ErrConfigChanged
	}
	if request.NativeConfiguration.Configuration.Unknown == nil &&
		!nativeConfigMatchesDomain(config, request.NativeConfiguration.Configuration) {
		return DomainRef{}, nativeBackupTarget{}, provider.ErrConfigChanged
	}
	artifacts, err := protectedProviderArtifacts(session, ref.UUID, config.raw)
	if err != nil {
		return DomainRef{}, nativeBackupTarget{}, err
	}
	keepArtifacts := false
	defer func() {
		if !keepArtifacts {
			clearProviderArtifacts(artifacts)
		}
	}()
	artifactSetDigest := artifacts.Digest
	if request.NativeConfiguration.ArtifactSetDigest != "" &&
		request.NativeConfiguration.ArtifactSetDigest != artifactSetDigest {
		return DomainRef{}, nativeBackupTarget{}, provider.ErrConfigChanged
	}
	stateSources, err := nativeBackupStateSources(config)
	if err != nil {
		return DomainRef{}, nativeBackupTarget{}, err
	}
	target, _, err := driver.nativeBackupRepositoryState(request)
	if err != nil {
		return DomainRef{}, nativeBackupTarget{}, err
	}
	target.ArtifactSetDigest = artifactSetDigest
	target.ProviderArtifacts = artifacts
	target.StateSources = stateSources
	disks := make(map[string]domainDisk, len(config.Disks)+1)
	for _, disk := range config.Disks {
		disks[disk.ObjectID] = disk
	}
	if config.CloudInit != nil {
		disks[config.CloudInit.ObjectID] = *config.CloudInit
	}
	for _, volume := range request.Volumes {
		disk, exists := disks[volume.ObjectID]
		if !exists {
			return DomainRef{}, nativeBackupTarget{}, provider.ErrConfigChanged
		}
		if volume.NativeLocation == nil {
			return DomainRef{}, nativeBackupTarget{}, provider.ErrProviderUnavailable
		}
		info, err := driver.storage.Info(ctx, *volume.NativeLocation, volume.ObjectID)
		if err != nil || info.Path != disk.Path {
			return DomainRef{}, nativeBackupTarget{}, provider.ErrOwnershipConflict
		}
		if info.Capacity != volume.SizeBytes || info.Format != volume.Format {
			return DomainRef{}, nativeBackupTarget{}, provider.ErrConfigChanged
		}
		if volume.Role != "cloud_init" {
			target.DiskDevices[volume.VolumeID] = disk.Device
		}
		target.StagingLocations[volume.VolumeID] = *volume.NativeLocation
		delete(disks, volume.ObjectID)
	}
	if len(disks) != 0 {
		return DomainRef{}, nativeBackupTarget{}, provider.ErrConfigChanged
	}
	keepArtifacts = true
	return ref, target, nil
}

// Creation reserves space for working copies and the final archive. Completion
// and reconciliation validate existing objects without reserving another copy.
func (driver *Driver) requireNativeBackupCapacity(request nodeproto.BackupCreateRequest, target nativeBackupTarget) error {
	repositoryInfo, err := driver.storage.Inspect(target.Repository)
	if err != nil {
		return fmt.Errorf("%w: inspect backup space: %v", provider.ErrProviderUnavailable, err)
	}
	var archiveBytes domain.Bytes
	required := make(map[string]domain.Bytes)
	available := map[string]domain.Bytes{target.Repository.MountIdentity: repositoryInfo.Available}
	for _, volume := range request.Volumes {
		mount := volume.NativeLocation.MountIdentity
		if ^uint64(0)-uint64(archiveBytes) < uint64(volume.SizeBytes) ||
			^uint64(0)-uint64(required[mount]) < uint64(volume.SizeBytes) {
			return provider.ErrProviderUnavailable
		}
		archiveBytes += volume.SizeBytes
		required[mount] += volume.SizeBytes
		info, err := driver.storage.Inspect(*volume.NativeLocation)
		if err != nil {
			return fmt.Errorf("%w: inspect backup staging storage: %v", provider.ErrProviderUnavailable, err)
		}
		if current, exists := available[mount]; !exists || info.Available < current {
			available[mount] = info.Available
		}
	}
	mount := target.Repository.MountIdentity
	if ^uint64(0)-uint64(required[mount]) < uint64(archiveBytes) {
		return provider.ErrProviderUnavailable
	}
	required[mount] += archiveBytes
	for mount, size := range required {
		if available[mount] < size {
			return provider.ErrProviderUnavailable
		}
	}
	return nil
}

func (driver *Driver) nativeBackupRepositoryState(
	request nodeproto.BackupCreateRequest) (nativeBackupTarget, nativeStorageInfo, error) {
	volumeIDs := make([]string, len(request.Volumes))
	for index, volume := range request.Volumes {
		volumeIDs[index] = volume.VolumeID
	}
	return driver.nativeBackupTarget(request.Operation.OperationID, request.BackupID,
		request.Repository, volumeIDs)
}

func (driver *Driver) nativeRestoreBackupRepositoryState(
	request nodeproto.BackupRestoreRequest) (nativeBackupTarget, nativeStorageInfo, error) {
	volumeIDs := make([]string, len(request.Volumes))
	for index, volume := range request.Volumes {
		volumeIDs[index] = volume.SourceVolumeID
	}
	return driver.nativeBackupTarget(request.Operation.OperationID, request.BackupID,
		request.Repository, volumeIDs)
}

func (driver *Driver) nativeBackupTarget(operationID domain.OperationID, backupID domain.BackupID,
	repositoryTarget nodeproto.BackupRepositoryTarget,
	volumeIDs []string) (nativeBackupTarget, nativeStorageInfo, error) {
	if !repositoryTarget.EncryptionRequired {
		return nativeBackupTarget{}, nativeStorageInfo{}, provider.ErrInvalidTarget
	}
	repository, err := driver.nativeBackupRepositoryLocation(operationID, repositoryTarget)
	if err != nil {
		return nativeBackupTarget{}, nativeStorageInfo{}, err
	}
	info, err := driver.storage.Inspect(repository)
	if err != nil || !validBackupPoolPath(repository.RootPath) {
		return nativeBackupTarget{}, nativeStorageInfo{}, provider.ErrProviderUnavailable
	}
	pbs := repositoryTarget.Driver == domain.BackupRepositoryPBS
	target := nativeBackupTarget{BackupID: backupID,
		Repository: repository, Directory: repository.RootPath,
		ManifestName:     nativeBackupManifestName(backupID),
		AttemptName:      nativeBackupAttemptName(backupID),
		VolumeNames:      make(map[string]string, len(volumeIDs)),
		DiskDevices:      make(map[string]string, len(volumeIDs)),
		StagingLocations: make(map[string]nodeproto.NativeStorageTarget, len(volumeIDs)),
		StagingNames:     make(map[string]string, len(volumeIDs)),
		PBS:              pbs}
	for _, volumeID := range volumeIDs {
		if volumeID == "" {
			return nativeBackupTarget{}, nativeStorageInfo{}, provider.ErrInvalidTarget
		}
		target.VolumeNames[volumeID] = nativeBackupVolumeObjectName(backupID, volumeID, pbs)
		target.StagingNames[volumeID] = nativeBackupStagingName(backupID, volumeID)
	}
	return target, info, nil
}

func (driver *Driver) nativeBackupObjects(ctx context.Context,
	target nativeBackupTarget) (map[string]nativeBackupObject, error) {
	objects := make(map[string]nativeBackupObject, len(target.VolumeNames))
	for _, name := range target.VolumeNames {
		object, found, err := driver.nativeBackupObject(ctx, target.Repository, name)
		if err != nil {
			return nil, err
		}
		if found {
			objects[name] = object
		}
	}
	return objects, nil
}

func (driver *Driver) nativeBackupStagingObjects(ctx context.Context,
	target nativeBackupTarget) (map[string]nativeBackupObject, error) {
	objects := make(map[string]nativeBackupObject, len(target.StagingNames))
	for volumeID, location := range target.StagingLocations {
		name := target.StagingNames[volumeID]
		if location.Validate() != nil || name == "" {
			return nil, provider.ErrInvalidTarget
		}
		object, found, err := driver.nativeBackupObject(ctx, location, name)
		if err != nil {
			return nil, err
		}
		if found {
			objects[name] = object
		}
	}
	return objects, nil
}

func (driver *Driver) nativeBackupObject(_ context.Context, location nodeproto.NativeStorageTarget,
	name string) (nativeBackupObject, bool, error) {
	path, err := driver.storage.Path(location, name)
	if errors.Is(err, os.ErrNotExist) {
		return nativeBackupObject{}, false, nil
	}
	if err != nil {
		return nativeBackupObject{}, false, err
	}
	file, err := driver.storage.Open(location, name, false)
	if err != nil {
		return nativeBackupObject{}, false, err
	}
	info, err := file.Stat()
	closeErr := file.Close()
	if err != nil || closeErr != nil || info.Size() <= 0 {
		return nativeBackupObject{}, false, provider.ErrOwnershipConflict
	}
	return nativeBackupObject{Location: location, Name: name,
		nativeStorageObject: nativeStorageObject{Path: path, StoredSize: domain.Bytes(info.Size())}}, true, nil
}

func (driver *Driver) removeNativeBackupObjects(objects map[string]nativeBackupObject) error {
	for _, object := range objects {
		if err := driver.storage.Delete(object.Location, object.Name); err != nil {
			return fmt.Errorf("remove failed Native Backup object")
		}
	}
	return nil
}

func clearNativeBackupTarget(target *nativeBackupTarget) {
	if target == nil {
		return
	}
	clearProviderArtifacts(target.ProviderArtifacts)
	target.ProviderArtifacts = nodeproto.NativeProviderArtifactSet{}
}

func (driver *Driver) removeNativeBackupStaging(ctx context.Context, target nativeBackupTarget) error {
	objects, err := driver.nativeBackupStagingObjects(ctx, target)
	if err != nil {
		return err
	}
	return driver.removeNativeBackupObjects(objects)
}

func nativeBackupManifestExists(target nativeBackupTarget) (bool, error) {
	_, err := os.Lstat(filepath.Join(target.Directory, target.ManifestName))
	if err == nil {
		return true, nil
	}
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	return false, fmt.Errorf("inspect Native Backup manifest")
}

func nativeBackupVolumeObjectName(backupID domain.BackupID, volumeID string, pbs bool) string {
	digest := sha256.Sum256([]byte(string(backupID) + "\x00" + volumeID))
	if pbs {
		return "volume_" + hex.EncodeToString(digest[:]) + ".img"
	}
	return "backup_" + hex.EncodeToString(digest[:]) + ".virtokabak"
}

func nativeBackupStagingName(backupID domain.BackupID, volumeID string) string {
	digest := sha256.Sum256([]byte("staging\x00" + string(backupID) + "\x00" + volumeID))
	return "backup_stage_" + hex.EncodeToString(digest[:]) + ".stage"
}

func nativeBackupProviderArtifactObjectName(backupID domain.BackupID,
	artifact nodeproto.NativeProviderArtifact, pbs bool) string {
	digest := sha256.Sum256([]byte("provider-artifact\x00" + string(backupID) + "\x00" +
		artifact.Kind + "\x00" + artifact.Name + "\x00" + artifact.Digest))
	if pbs {
		return "provider_" + hex.EncodeToString(digest[:]) + ".conf"
	}
	return "backup_artifact_" + hex.EncodeToString(digest[:]) + ".virtokabak"
}

func nativeBackupProviderArtifactAAD(repositoryID, backupID string,
	artifact nodeproto.NativeProviderArtifact, objectID string) []string {
	return []string{repositoryID, backupID, "provider_artifact", artifact.Kind,
		artifact.Name, artifact.Digest, objectID}
}

func (driver *Driver) nativeBackupProviderArtifactObjects(ctx context.Context,
	target nativeBackupTarget) (map[string]nativeBackupObject, error) {
	if target.ProviderArtifacts.Validate() != nil {
		return nil, provider.ErrInvalidTarget
	}
	objects := make(map[string]nativeBackupObject, len(target.ProviderArtifacts.Artifacts))
	for _, artifact := range target.ProviderArtifacts.Artifacts {
		name := nativeBackupProviderArtifactObjectName(target.BackupID, artifact, target.PBS)
		object, found, err := driver.nativeBackupObject(ctx, target.Repository, name)
		if err != nil {
			return nil, err
		}
		if found {
			objects[name] = object
		}
	}
	return objects, nil
}

func (driver *Driver) publishNativeBackupProviderArtifacts(ctx context.Context,
	target nativeBackupTarget, dataKey []byte, repositoryID, backupID string) (
	indexes []nativeBackupProviderArtifact, objects map[string]nativeBackupObject, resultErr error,
) {
	if target.ProviderArtifacts.Validate() != nil || target.ProviderArtifacts.Digest != target.ArtifactSetDigest ||
		len(dataKey) != backupcrypto.KeySize || target.BackupID == "" {
		return nil, nil, provider.ErrInvalidTarget
	}
	objects = make(map[string]nativeBackupObject, len(target.ProviderArtifacts.Artifacts))
	created := make(map[string]nativeBackupObject, len(target.ProviderArtifacts.Artifacts))
	defer func() {
		if resultErr != nil {
			resultErr = errors.Join(resultErr, driver.removeNativeBackupObjects(created))
		}
	}()
	indexes = make([]nativeBackupProviderArtifact, 0, len(target.ProviderArtifacts.Artifacts))
	for _, artifact := range target.ProviderArtifacts.Artifacts {
		name := nativeBackupProviderArtifactObjectName(target.BackupID, artifact, target.PBS)
		object, found, err := driver.nativeBackupObject(ctx, target.Repository, name)
		if err != nil {
			return nil, nil, err
		}
		if found {
			return nil, nil, provider.ErrOwnershipConflict
		}
		ciphertextSize, sizeErr := backupcrypto.CiphertextSize(uint64(len(artifact.Data)))
		if sizeErr != nil || ciphertextSize > uint64(^domain.Bytes(0)) {
			return nil, nil, fmt.Errorf("Native Backup artifact size is invalid")
		}
		createdObject, createErr := driver.storage.Create(ctx, target.Repository, name,
			"raw", domain.Bytes(ciphertextSize))
		if createErr != nil {
			return nil, nil, createErr
		}
		created[name] = nativeBackupObject{Location: target.Repository, Name: name, nativeStorageObject: createdObject}
		writer, openErr := driver.storage.Open(target.Repository, name, true)
		if openErr != nil {
			return nil, nil, openErr
		}
		writeErr := backupcrypto.Encrypt(ctx, writer, bytes.NewReader(artifact.Data),
			uint64(len(artifact.Data)), dataKey,
			nativeBackupProviderArtifactAAD(repositoryID, backupID, artifact, name)...)
		if writeErr == nil {
			writeErr = writer.Sync()
		}
		closeErr := writer.Close()
		if writeErr != nil || closeErr != nil || !validManagedPath(createdObject.Path) {
			return nil, nil, fmt.Errorf("write encrypted Native Backup Provider artifact")
		}
		object, found, err = driver.nativeBackupObject(ctx, target.Repository, name)
		if err != nil || !found {
			return nil, nil, fmt.Errorf("read back Native Backup Provider artifact")
		}
		objectDigest, objectSize, err := driver.digest(ctx, object.Path)
		if err != nil || objectSize == 0 {
			return nil, nil, fmt.Errorf("verify Native Backup Provider artifact")
		}
		index := nativeBackupProviderArtifact{Kind: artifact.Kind, Name: artifact.Name,
			MediaType: artifact.MediaType, FormatVersion: artifact.FormatVersion,
			Digest: artifact.Digest, Dependencies: slices.Clone(artifact.Dependencies),
			PlaintextSize: domain.Bytes(len(artifact.Data)), ObjectID: name,
			ObjectDigest: objectDigest, ObjectSize: objectSize}
		opened, err := driver.readNativeBackupProviderArtifact(ctx, target.Repository,
			index, dataKey, repositoryID, backupID)
		if err != nil || !sameNativeProviderArtifact(opened, artifact) {
			clear(opened.Data)
			return nil, nil, fmt.Errorf("verify Native Backup Provider artifact content")
		}
		clear(opened.Data)
		indexes = append(indexes, index)
		objects[name] = object
	}
	return indexes, objects, nil
}

func sameNativeProviderArtifact(left, right nodeproto.NativeProviderArtifact) bool {
	return left.Kind == right.Kind && left.Name == right.Name && left.MediaType == right.MediaType &&
		left.FormatVersion == right.FormatVersion && left.Digest == right.Digest &&
		slices.Equal(left.Dependencies, right.Dependencies) && bytes.Equal(left.Data, right.Data)
}

func (driver *Driver) readNativeBackupProviderArtifact(ctx context.Context,
	repository nodeproto.NativeStorageTarget, index nativeBackupProviderArtifact,
	dataKey []byte, repositoryID, backupID string) (nodeproto.NativeProviderArtifact, error) {
	if !validNativeBackupProviderArtifact(index) || len(dataKey) != backupcrypto.KeySize {
		return nodeproto.NativeProviderArtifact{}, provider.ErrInvalidTarget
	}
	object, found, err := driver.nativeBackupObject(ctx, repository, index.ObjectID)
	if err != nil {
		return nodeproto.NativeProviderArtifact{}, err
	}
	if !found {
		return nodeproto.NativeProviderArtifact{}, provider.ErrOwnershipConflict
	}
	digest, size, err := driver.digest(ctx, object.Path)
	if err != nil {
		return nodeproto.NativeProviderArtifact{}, err
	}
	if digest != index.ObjectDigest || size != index.ObjectSize {
		return nodeproto.NativeProviderArtifact{}, provider.ErrOwnershipConflict
	}
	file, err := driver.storage.Open(repository, index.ObjectID, false)
	if err != nil {
		return nodeproto.NativeProviderArtifact{}, err
	}
	defer file.Close()
	var plaintext bytes.Buffer
	plaintext.Grow(int(index.PlaintextSize))
	header, headerErr := backupcrypto.ReadHeader(file)
	if headerErr != nil || header.PlaintextSize != uint64(index.PlaintextSize) {
		return nodeproto.NativeProviderArtifact{}, provider.ErrOwnershipConflict
	}
	expectedSize, sizeErr := backupcrypto.CiphertextSize(header.PlaintextSize)
	if sizeErr != nil || expectedSize != uint64(index.ObjectSize) {
		return nodeproto.NativeProviderArtifact{}, provider.ErrOwnershipConflict
	}
	identity := nodeproto.NativeProviderArtifact{Kind: index.Kind, Name: index.Name,
		MediaType: index.MediaType, FormatVersion: index.FormatVersion,
		Digest: index.Digest, Dependencies: slices.Clone(index.Dependencies)}
	if decryptErr := backupcrypto.Decrypt(ctx, &plaintext, file, header, dataKey,
		nativeBackupProviderArtifactAAD(repositoryID, backupID, identity, index.ObjectID)...); decryptErr != nil {
		clear(plaintext.Bytes())
		return nodeproto.NativeProviderArtifact{}, decryptErr
	}
	artifact := nodeproto.NativeProviderArtifact{Kind: index.Kind, Name: index.Name,
		MediaType: index.MediaType, FormatVersion: index.FormatVersion, Digest: index.Digest,
		Dependencies: slices.Clone(index.Dependencies), Data: plaintext.Bytes()}
	if artifact.Validate() != nil {
		clear(artifact.Data)
		return nodeproto.NativeProviderArtifact{}, provider.ErrOwnershipConflict
	}
	return artifact, nil
}

func (driver *Driver) readNativeBackupProviderArtifacts(ctx context.Context,
	repository nodeproto.NativeStorageTarget, manifest nativeBackupManifest,
	dataKey []byte, repositoryID, backupID string) (nodeproto.NativeProviderArtifactSet, domain.Bytes, error) {
	if manifest.Configuration == nil || !validNativeBackupProviderArtifacts(manifest.ProviderArtifacts) {
		return nodeproto.NativeProviderArtifactSet{}, 0, provider.ErrOwnershipConflict
	}
	set := nodeproto.NativeProviderArtifactSet{FormatVersion: 1,
		Artifacts: make([]nodeproto.NativeProviderArtifact, 0, len(manifest.ProviderArtifacts))}
	var total domain.Bytes
	for _, index := range manifest.ProviderArtifacts {
		artifact, err := driver.readNativeBackupProviderArtifact(ctx, repository, index,
			dataKey, repositoryID, backupID)
		if err != nil {
			clearProviderArtifacts(set)
			return nodeproto.NativeProviderArtifactSet{}, 0, err
		}
		if ^uint64(0)-uint64(total) < uint64(index.ObjectSize) {
			clear(artifact.Data)
			clearProviderArtifacts(set)
			return nodeproto.NativeProviderArtifactSet{}, 0, fmt.Errorf("Native Backup Provider artifact size overflows")
		}
		total += index.ObjectSize
		set.Artifacts = append(set.Artifacts, artifact)
	}
	digest, err := nodeproto.NativeProviderArtifactSetDigest(set.Artifacts)
	if err != nil || digest != manifest.Configuration.ArtifactSetDigest {
		clearProviderArtifacts(set)
		return nodeproto.NativeProviderArtifactSet{}, 0, provider.ErrOwnershipConflict
	}
	set.Digest = digest
	if set.Validate() != nil {
		clearProviderArtifacts(set)
		return nodeproto.NativeProviderArtifactSet{}, 0, provider.ErrOwnershipConflict
	}
	return set, total, nil
}

func validNativeBackupProviderArtifact(artifact nativeBackupProviderArtifact) bool {
	maximum := domain.Bytes(maximumNWFilterArtifactBytes)
	mediaType := "application/vnd.libvirt.nwfilter+xml"
	if artifact.Kind == "domain" {
		maximum = maximumDomainArtifactBytes
		mediaType = "application/vnd.libvirt.domain+xml"
	} else if artifact.Kind != "nwfilter" {
		return false
	}
	if !validProviderArtifactName(artifact.Name) || artifact.MediaType != mediaType ||
		artifact.FormatVersion != 1 || !validNativeBackupDigest(artifact.Digest) ||
		artifact.PlaintextSize == 0 || artifact.PlaintextSize > maximum ||
		!nativeMediaObjectPattern.MatchString(artifact.ObjectID) ||
		!validNativeBackupDigest(artifact.ObjectDigest) || artifact.ObjectSize == 0 ||
		!slices.IsSorted(artifact.Dependencies) {
		return false
	}
	expectedSize, err := backupcrypto.CiphertextSize(uint64(artifact.PlaintextSize))
	if err != nil || expectedSize != uint64(artifact.ObjectSize) {
		return false
	}
	previous := ""
	for _, dependency := range artifact.Dependencies {
		if !validProviderArtifactName(dependency) || dependency <= previous {
			return false
		}
		previous = dependency
	}
	return true
}

func validNativeBackupProviderArtifacts(artifacts []nativeBackupProviderArtifact) bool {
	if len(artifacts) == 0 || len(artifacts) > maximumProviderFilters+1 {
		return false
	}
	filterNames := make(map[string]struct{}, len(artifacts))
	objectIDs := make(map[string]struct{}, len(artifacts))
	previous := ""
	domains := 0
	for _, artifact := range artifacts {
		key := artifact.Kind + "\x00" + artifact.Name
		if !validNativeBackupProviderArtifact(artifact) || key <= previous {
			return false
		}
		previous = key
		if _, duplicate := objectIDs[artifact.ObjectID]; duplicate {
			return false
		}
		objectIDs[artifact.ObjectID] = struct{}{}
		if artifact.Kind == "domain" {
			domains++
		} else {
			filterNames[artifact.Name] = struct{}{}
		}
	}
	if domains != 1 {
		return false
	}
	for _, artifact := range artifacts {
		for _, dependency := range artifact.Dependencies {
			if _, exists := filterNames[dependency]; !exists {
				return false
			}
		}
	}
	return true
}

func validNativeBackupDigest(value string) bool {
	if len(value) != 71 || value[:7] != "sha256:" {
		return false
	}
	decoded, err := hex.DecodeString(value[7:])
	return err == nil && len(decoded) == sha256.Size
}

func nativeBackupManifestName(backupID domain.BackupID) string {
	digest := sha256.Sum256([]byte("manifest\x00" + string(backupID)))
	return "backup_" + hex.EncodeToString(digest[:]) + ".manifest.json"
}

func nativeBackupAttemptName(backupID domain.BackupID) string {
	digest := sha256.Sum256([]byte("attempt\x00" + string(backupID)))
	return "backup_" + hex.EncodeToString(digest[:]) + ".attempt.json"
}

func digestBackupFile(ctx context.Context, path string) (string, domain.Bytes, error) {
	if err := ctx.Err(); err != nil {
		return "", 0, err
	}
	if !filepath.IsAbs(path) || filepath.Clean(path) != path || path == "/" {
		return "", 0, fmt.Errorf("Backup object path is invalid")
	}
	descriptor, err := unix.Open(path, unix.O_RDONLY|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0)
	if err != nil {
		return "", 0, fmt.Errorf("open Backup object: %w", err)
	}
	file := os.NewFile(uintptr(descriptor), filepath.Base(path))
	if file == nil {
		_ = unix.Close(descriptor)
		return "", 0, fmt.Errorf("open Backup object")
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return "", 0, fmt.Errorf("stat Backup object: %w", err)
	}
	if !info.Mode().IsRegular() {
		return "", 0, fmt.Errorf("Backup object is not a regular file")
	}
	if info.Size() == 0 {
		return "", 0, errEmptyBackupFile
	}
	digest, err := transferfile.Digest(ctx, file)
	if err != nil {
		return "", 0, fmt.Errorf("hash Backup object: %w", err)
	}
	return digest, domain.Bytes(info.Size()), nil
}

func regularBackupFileSize(path string) (uint64, error) {
	file, err := openNativeBackupFile(path, unix.O_RDONLY)
	if err != nil {
		return 0, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() <= 0 {
		return 0, fmt.Errorf("Native Backup staging object is invalid")
	}
	return uint64(info.Size()), nil
}

func encryptNativeBackupFile(ctx context.Context, sourcePath, destinationPath string,
	plaintextSize uint64, dataKey []byte, associatedData ...string) error {
	if sourcePath == destinationPath {
		return provider.ErrOwnershipConflict
	}
	source, err := openNativeBackupFile(sourcePath, unix.O_RDONLY)
	if err != nil {
		return err
	}
	defer source.Close()
	destination, err := openNativeBackupFile(destinationPath, unix.O_WRONLY|unix.O_TRUNC)
	if err != nil {
		return err
	}
	writeErr := backupcrypto.Encrypt(ctx, destination, source, plaintextSize, dataKey, associatedData...)
	if writeErr == nil {
		writeErr = destination.Sync()
	}
	closeErr := destination.Close()
	if writeErr != nil {
		return fmt.Errorf("encrypt Native Backup object: %w", writeErr)
	}
	if closeErr != nil {
		return fmt.Errorf("close encrypted Native Backup object")
	}
	return nil
}

func verifyEncryptedNativeBackupFile(ctx context.Context, path string, ciphertextSize uint64,
	dataKey []byte, associatedData ...string) error {
	file, err := openNativeBackupFile(path, unix.O_RDONLY)
	if err != nil {
		return err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() <= 0 || uint64(info.Size()) != ciphertextSize {
		return fmt.Errorf("encrypted Native Backup object size is invalid")
	}
	header, err := backupcrypto.ReadHeader(file)
	if err != nil {
		return err
	}
	expected, err := backupcrypto.CiphertextSize(header.PlaintextSize)
	if err != nil || expected != ciphertextSize {
		return fmt.Errorf("encrypted Native Backup framing size is invalid")
	}
	if err := backupcrypto.Decrypt(ctx, io.Discard, file, header, dataKey, associatedData...); err != nil {
		return fmt.Errorf("verify encrypted Native Backup object: %w", err)
	}
	return nil
}

func openNativeBackupFile(path string, flags int) (*os.File, error) {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path || path == "/" {
		return nil, fmt.Errorf("Native Backup object path is invalid")
	}
	descriptor, err := unix.Open(path, flags|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0)
	if err != nil {
		return nil, fmt.Errorf("open Native Backup object")
	}
	file := os.NewFile(uintptr(descriptor), filepath.Base(path))
	if file == nil {
		_ = unix.Close(descriptor)
		return nil, fmt.Errorf("open Native Backup object")
	}
	return file, nil
}

func writeNativeBackupAttempt(target nativeBackupTarget, operationID domain.OperationID,
	attempt nativeBackupAttempt) error {
	if attempt.Version != nativeBackupAttemptVersion || attempt.BackupID == "" ||
		(attempt.Consistency != domain.BackupCrashConsistent && attempt.Consistency != domain.BackupGuestFrozen) ||
		attempt.Offline && (attempt.Consistency != domain.BackupCrashConsistent || attempt.ResumePending ||
			attempt.GuestThawFailed) ||
		attempt.GuestThawFailed && attempt.Consistency != domain.BackupGuestFrozen ||
		!validNativeBackupStateArtifacts(attempt.StateArtifacts) {
		return fmt.Errorf("Native Backup attempt is invalid")
	}
	payload, err := json.Marshal(attempt)
	if err != nil {
		return fmt.Errorf("encode Native Backup attempt")
	}
	return writeBackupDocument(target.Directory, target.AttemptName, string(operationID), payload, true)
}

func readNativeBackupAttempt(target nativeBackupTarget,
	request nodeproto.BackupCreateRequest) (nativeBackupAttempt, error) {
	path := filepath.Join(target.Directory, target.AttemptName)
	descriptor, err := unix.Open(path, unix.O_RDONLY|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0)
	if err != nil {
		return nativeBackupAttempt{}, fmt.Errorf("open Native Backup attempt")
	}
	file := os.NewFile(uintptr(descriptor), target.AttemptName)
	if file == nil {
		_ = unix.Close(descriptor)
		return nativeBackupAttempt{}, fmt.Errorf("open Native Backup attempt")
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > 4<<10 {
		return nativeBackupAttempt{}, fmt.Errorf("Native Backup attempt is invalid")
	}
	decoder := json.NewDecoder(io.LimitReader(file, 4<<10+1))
	decoder.DisallowUnknownFields()
	var attempt nativeBackupAttempt
	if decoder.Decode(&attempt) != nil || decoder.Decode(&struct{}{}) != io.EOF ||
		attempt.Version != nativeBackupAttemptVersion || attempt.BackupID != request.BackupID ||
		!request.AcceptsConsistency(attempt.Consistency) ||
		attempt.GuestThawFailed && attempt.Consistency != domain.BackupGuestFrozen ||
		attempt.Offline && (attempt.Consistency != domain.BackupCrashConsistent || attempt.ResumePending ||
			attempt.GuestThawFailed) ||
		!validNativeBackupStateArtifacts(attempt.StateArtifacts) {
		return nativeBackupAttempt{}, fmt.Errorf("Native Backup attempt differs from intent")
	}
	return attempt, nil
}

func removeNativeBackupAttempt(target nativeBackupTarget) error {
	directoryFD, err := unix.Open(target.Directory,
		unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0)
	if err != nil {
		return fmt.Errorf("open Native Backup repository")
	}
	defer unix.Close(directoryFD)
	if err := unix.Unlinkat(directoryFD, target.AttemptName, 0); err != nil && !errors.Is(err, unix.ENOENT) {
		return fmt.Errorf("remove Native Backup attempt")
	}
	if err := unix.Fsync(directoryFD); err != nil {
		return fmt.Errorf("sync Native Backup repository")
	}
	return nil
}

func writeBackupManifest(directory, name, operationID string, payload []byte) error {
	return writeBackupDocument(directory, name, operationID, payload, false)
}

func writeBackupDocument(directory, name, operationID string, payload []byte, replace bool) error {
	if !filepath.IsAbs(directory) || filepath.Clean(directory) != directory ||
		!nativeMediaObjectPattern.MatchString(name) || len(payload) == 0 || len(payload) > maximumNativeBackupManifestBytes {
		return fmt.Errorf("Native Backup manifest target is invalid")
	}
	directoryFD, err := unix.Open(directory, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0)
	if err != nil {
		return fmt.Errorf("open Native Backup repository")
	}
	defer unix.Close(directoryFD)
	temporary := name + ".tmp_" + operationID
	if !nativeMediaObjectPattern.MatchString(temporary) {
		return fmt.Errorf("Native Backup manifest temporary identity is invalid")
	}
	_ = unix.Unlinkat(directoryFD, temporary, 0)
	descriptor, err := unix.Openat(directoryFD, temporary,
		unix.O_WRONLY|unix.O_CREAT|unix.O_EXCL|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0o600)
	if err != nil {
		return fmt.Errorf("create Native Backup manifest")
	}
	file := os.NewFile(uintptr(descriptor), temporary)
	if file == nil {
		_ = unix.Close(descriptor)
		return fmt.Errorf("create Native Backup manifest")
	}
	writeErr := func() error {
		if _, err := file.Write(payload); err != nil {
			return err
		}
		return file.Sync()
	}()
	closeErr := file.Close()
	if writeErr != nil || closeErr != nil {
		_ = unix.Unlinkat(directoryFD, temporary, 0)
		return fmt.Errorf("write Native Backup manifest")
	}
	flags := uint(0)
	if !replace {
		flags = unix.RENAME_NOREPLACE
	}
	err = unix.Renameat2(directoryFD, temporary, directoryFD, name, flags)
	if errors.Is(err, unix.EEXIST) {
		_ = unix.Unlinkat(directoryFD, temporary, 0)
		return nil
	}
	if err != nil {
		_ = unix.Unlinkat(directoryFD, temporary, 0)
		return fmt.Errorf("publish Native Backup manifest")
	}
	if err := unix.Fsync(directoryFD); err != nil {
		return fmt.Errorf("sync Native Backup repository")
	}
	return nil
}

func readNativeBackupManifestDocument(path string,
	expectation nativeBackupExpectation) (nodeproto.BackupCreateResult, nativeBackupManifest, bool, error) {
	descriptor, err := unix.Open(path, unix.O_RDONLY|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0)
	if errors.Is(err, unix.ENOENT) {
		return nodeproto.BackupCreateResult{}, nativeBackupManifest{}, false, nil
	}
	if err != nil {
		return nodeproto.BackupCreateResult{}, nativeBackupManifest{}, false, fmt.Errorf("open Native Backup manifest")
	}
	file := os.NewFile(uintptr(descriptor), filepath.Base(path))
	if file == nil {
		_ = unix.Close(descriptor)
		return nodeproto.BackupCreateResult{}, nativeBackupManifest{}, false, fmt.Errorf("open Native Backup manifest")
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > maximumNativeBackupManifestBytes {
		return nodeproto.BackupCreateResult{}, nativeBackupManifest{}, false, fmt.Errorf("Native Backup manifest is invalid")
	}
	payload, err := io.ReadAll(io.LimitReader(file, maximumNativeBackupManifestBytes+1))
	if err != nil || int64(len(payload)) != info.Size() {
		return nodeproto.BackupCreateResult{}, nativeBackupManifest{}, false, fmt.Errorf("read Native Backup manifest")
	}
	decoder := json.NewDecoder(bytes.NewReader(payload))
	decoder.DisallowUnknownFields()
	var manifest nativeBackupManifest
	if decoder.Decode(&manifest) != nil || decoder.Decode(&struct{}{}) != io.EOF ||
		manifest.Version != nativeBackupManifestVersion || manifest.BackupID != expectation.BackupID ||
		manifest.Method != expectation.Method || manifest.BaseBackupID != expectation.BaseBackupID ||
		manifest.ChainRootID != expectation.ChainRootID || manifest.ChainDepth != expectation.ChainDepth ||
		manifest.Checkpoint != expectation.Checkpoint ||
		!expectation.acceptsConsistency(manifest.Consistency) ||
		manifest.GuestThawFailed && manifest.Consistency != domain.BackupGuestFrozen ||
		manifest.Encryption == nil ||
		!sameNativeBackupVolumes(expectation, manifest.Volumes) ||
		!validNativeBackupProviderArtifacts(manifest.ProviderArtifacts) ||
		!validNativeBackupStateArtifacts(manifest.StateArtifacts) ||
		!sameNativeBackupManifestConfiguration(expectation.Configuration,
			expectation.ConfigurationRef, manifest.Configuration) {
		return nodeproto.BackupCreateResult{}, nativeBackupManifest{}, false, fmt.Errorf("Native Backup manifest differs from intent")
	}
	digest := sha256.Sum256(payload)
	objectID := filepath.Base(path)
	if expectation.ObjectID != "" {
		objectID = expectation.ObjectID
	}
	result := nodeproto.BackupCreateResult{BackupID: manifest.BackupID,
		Method: manifest.Method, BaseBackupID: manifest.BaseBackupID,
		ChainRootID: manifest.ChainRootID, ChainDepth: manifest.ChainDepth,
		Checkpoint: manifest.Checkpoint,
		ObjectID:   objectID, Digest: "sha256:" + hex.EncodeToString(digest[:]),
		SizeBytes: manifest.SizeBytes, Consistency: manifest.Consistency,
		GuestThawFailed:     manifest.GuestThawFailed,
		Volumes:             slices.Clone(manifest.Volumes),
		NativeConfiguration: nativeBackupConfigurationRef(*manifest.Configuration)}
	if result.Validate() != nil {
		return nodeproto.BackupCreateResult{}, nativeBackupManifest{}, false, fmt.Errorf("Native Backup manifest result is invalid")
	}
	return result, manifest, true, nil
}

func sameNativeBackupManifestConfiguration(expected *nodeproto.NativeBackupConfiguration,
	expectedRef *domain.BackupNativeConfiguration, actual *nodeproto.NativeBackupConfiguration) bool {
	if actual == nil || actual.Validate() != nil || expected == nil && expectedRef == nil ||
		expected != nil && expectedRef != nil {
		return false
	}
	if expected != nil {
		return expected.RevisionID == actual.RevisionID && expected.Digest == actual.Digest &&
			expected.ProviderRevision == actual.ProviderRevision &&
			(expected.ArtifactSetDigest == "" || expected.ArtifactSetDigest == actual.ArtifactSetDigest)
	}
	return expectedRef.RevisionID == actual.RevisionID && expectedRef.Digest == actual.Digest &&
		expectedRef.ProviderRevision == actual.ProviderRevision &&
		expectedRef.ArtifactSetDigest == actual.ArtifactSetDigest
}

func nativeBackupConfigurationRef(configuration nodeproto.NativeBackupConfiguration) *domain.BackupNativeConfiguration {
	return &domain.BackupNativeConfiguration{RevisionID: configuration.RevisionID,
		Digest: configuration.Digest, ProviderRevision: configuration.ProviderRevision,
		ArtifactSetDigest: configuration.ArtifactSetDigest}
}

func sameNativeBackupVolumes(expectation nativeBackupExpectation, actual []domain.BackupVolume) bool {
	if len(expectation.Volumes) != len(actual) {
		return false
	}
	byID := make(map[string]domain.BackupVolume, len(actual))
	for _, volume := range actual {
		if _, exists := byID[volume.VolumeID]; exists {
			return false
		}
		byID[volume.VolumeID] = volume
	}
	for _, volume := range expectation.Volumes {
		stored, exists := byID[volume.VolumeID]
		if !exists || stored.Storage != volume.Storage || stored.Role != volume.Role ||
			stored.Format != volume.Format || stored.DeviceIndex != volume.DeviceIndex ||
			stored.Size != volume.Size ||
			stored.ObjectID != nativeBackupVolumeObjectName(expectation.BackupID, volume.VolumeID, expectation.PBS) {
			return false
		}
	}
	return true
}

func sameNativeBackupResult(left, right nodeproto.BackupCreateResult) bool {
	if left.BackupID != right.BackupID || left.ObjectID != right.ObjectID || left.Digest != right.Digest ||
		left.Method != right.Method || left.BaseBackupID != right.BaseBackupID ||
		left.ChainRootID != right.ChainRootID || left.ChainDepth != right.ChainDepth ||
		left.Checkpoint != right.Checkpoint ||
		left.SizeBytes != right.SizeBytes || left.Consistency != right.Consistency ||
		left.GuestThawFailed != right.GuestThawFailed || len(left.Volumes) != len(right.Volumes) ||
		!sameNativeBackupResultConfiguration(left.NativeConfiguration, right.NativeConfiguration) {
		return false
	}
	byID := make(map[string]domain.BackupVolume, len(left.Volumes))
	for _, volume := range left.Volumes {
		byID[volume.VolumeID] = volume
	}
	for _, volume := range right.Volumes {
		if stored, exists := byID[volume.VolumeID]; !exists || stored != volume {
			return false
		}
	}
	return true
}

func sameNativeBackupResultConfiguration(left, right *domain.BackupNativeConfiguration) bool {
	return left != nil && right != nil && *left == *right
}

// VerifyBackup reuses the exact manifest verifier used before deletion but
// performs no unlink. Missing and checksum-mismatched objects are facts;
// storage access failures remain retryable errors.
func (driver *Driver) VerifyBackup(ctx context.Context,
	request nodeproto.BackupVerifyRequest) (nodeproto.BackupVerifyResult, error) {
	if request.Validate() != nil || request.Profile != domain.NodeProfileNativeQEMU {
		return nodeproto.BackupVerifyResult{}, provider.ErrInvalidTarget
	}
	deleteRequest := nodeproto.BackupDeleteRequest{Operation: request.Operation,
		Profile: request.Profile, BackupID: request.BackupID, Method: request.Method,
		BaseBackupID: request.BaseBackupID, ChainRootID: request.ChainRootID,
		ChainDepth: request.ChainDepth, Checkpoint: request.Checkpoint,
		Repository: request.Repository, ObjectID: request.ObjectID, Digest: request.Digest,
		SizeBytes: request.SizeBytes, Consistency: request.Consistency, Volumes: request.Volumes}
	if err := driver.materializeNativeExternalBackup(ctx, deleteRequest); err != nil {
		if errors.Is(err, objectstore.ErrNotFound) {
			return nodeproto.BackupVerifyResult{BackupID: request.BackupID,
				Health: domain.BackupHealthMissing}, nil
		}
		if errors.Is(err, objectstore.ErrCorrupt) {
			return nodeproto.BackupVerifyResult{BackupID: request.BackupID,
				Health: domain.BackupHealthCorrupt}, nil
		}
		return nodeproto.BackupVerifyResult{}, err
	}
	_, _, _, err := driver.nativeBackupDeleteState(ctx, deleteRequest, true)
	if err == nil {
		return nodeproto.BackupVerifyResult{BackupID: request.BackupID,
			Health: domain.BackupHealthHealthy}, nil
	}
	if !errors.Is(err, provider.ErrConfigChanged) && !errors.Is(err, provider.ErrOwnershipConflict) {
		return nodeproto.BackupVerifyResult{}, err
	}
	repository, locationErr := driver.nativeBackupRepositoryLocation(request.Operation.OperationID,
		request.Repository)
	if locationErr != nil {
		return nodeproto.BackupVerifyResult{}, locationErr
	}
	manifestPath := filepath.Join(repository.RootPath,
		nativeLocalBackupManifestName(request.Repository, request.BackupID, request.ObjectID))
	_, statErr := os.Lstat(manifestPath)
	if errors.Is(statErr, os.ErrNotExist) {
		return nodeproto.BackupVerifyResult{BackupID: request.BackupID,
			Health: domain.BackupHealthMissing}, nil
	}
	if statErr != nil {
		return nodeproto.BackupVerifyResult{}, fmt.Errorf("inspect Native Backup manifest")
	}
	return nodeproto.BackupVerifyResult{BackupID: request.BackupID,
		Health: domain.BackupHealthCorrupt}, nil
}

// StartBackupDelete removes only the exact manifest and volume objects stored
// in the durable Manager request. The repository path remains Node-resolved.
func (driver *Driver) StartBackupDelete(ctx context.Context,
	request nodeproto.BackupDeleteRequest) (nodeproto.ProviderTask, error) {
	if request.Validate() != nil || request.Profile != domain.NodeProfileNativeQEMU {
		return nodeproto.ProviderTask{}, provider.ErrInvalidTarget
	}
	if request.Repository.NeedsStaging() {
		if err := driver.deleteNativeExternalBackup(ctx, request); err != nil {
			return nodeproto.ProviderTask{}, err
		}
		return nodeproto.ProviderTask{Reference: "native-backup-delete:" + string(request.BackupID),
			Complete: true, Succeeded: true}, nil
	}
	target, objects, manifestPath, err := driver.nativeBackupDeleteState(ctx, request, true)
	if err != nil {
		return nodeproto.ProviderTask{}, err
	}
	if err := driver.removeNativeBackupObjects(objects); err != nil {
		return nodeproto.ProviderTask{}, err
	}
	if err := unlinkBackupManifest(target.Directory, filepath.Base(manifestPath)); err != nil {
		return nodeproto.ProviderTask{}, err
	}
	return nodeproto.ProviderTask{Reference: "native-backup-delete:" + string(request.BackupID),
		Complete: true, Succeeded: true}, nil
}

// FinalizeBackupDelete succeeds only after both manifest and all exact volume
// objects are absent.
func (driver *Driver) FinalizeBackupDelete(ctx context.Context,
	request nodeproto.BackupDeleteRequest) (nodeproto.BackupDeleteResult, error) {
	result, state, err := driver.ReconcileBackupDelete(ctx, request)
	if err != nil {
		return nodeproto.BackupDeleteResult{}, err
	}
	if state != domain.OperationStateSucceeded {
		return nodeproto.BackupDeleteResult{}, provider.ErrOwnershipConflict
	}
	return result, nil
}

// ReconcileBackupDelete completes deletion only while the digest-bound
// manifest still names every remaining object. Objects are always removed
// before the manifest, so a missing manifest is an affirmative terminal fact.
func (driver *Driver) ReconcileBackupDelete(ctx context.Context,
	request nodeproto.BackupDeleteRequest) (nodeproto.BackupDeleteResult, domain.OperationState, error) {
	if request.Validate() != nil || request.Profile != domain.NodeProfileNativeQEMU {
		return nodeproto.BackupDeleteResult{}, domain.OperationStateFailed, provider.ErrInvalidTarget
	}
	if request.Repository.NeedsStaging() {
		if err := driver.deleteNativeExternalBackup(ctx, request); err != nil {
			return nodeproto.BackupDeleteResult{}, domain.OperationStateUncertain, err
		}
		return nodeproto.BackupDeleteResult{BackupID: request.BackupID, Deleted: true},
			domain.OperationStateSucceeded, nil
	}
	target, objects, manifestPath, err := driver.nativeBackupDeleteState(ctx, request, false)
	if err != nil {
		return nodeproto.BackupDeleteResult{}, domain.OperationStateUncertain, err
	}
	if _, err := os.Lstat(manifestPath); err == nil {
		if err := driver.removeNativeBackupObjects(objects); err != nil {
			return nodeproto.BackupDeleteResult{}, domain.OperationStateUncertain, err
		}
		if err := unlinkBackupManifest(target.Directory, filepath.Base(manifestPath)); err != nil {
			return nodeproto.BackupDeleteResult{}, domain.OperationStateUncertain, err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nodeproto.BackupDeleteResult{}, domain.OperationStateUncertain,
			fmt.Errorf("inspect Native Backup manifest")
	}
	return nodeproto.BackupDeleteResult{BackupID: request.BackupID, Deleted: true},
		domain.OperationStateSucceeded, nil
}

func (driver *Driver) nativeBackupDeleteState(ctx context.Context,
	request nodeproto.BackupDeleteRequest, requireComplete bool) (
	nativeBackupTarget, map[string]nativeBackupObject, string, error,
) {
	repository, locationErr := driver.nativeBackupRepositoryLocation(request.Operation.OperationID,
		request.Repository)
	if locationErr != nil {
		return nativeBackupTarget{}, nil, "", locationErr
	}
	if _, err := driver.storage.Inspect(repository); err != nil || !validBackupPoolPath(repository.RootPath) {
		return nativeBackupTarget{}, nil, "", provider.ErrProviderUnavailable
	}
	target := nativeBackupTarget{BackupID: request.BackupID,
		Repository: repository, Directory: repository.RootPath,
		PBS: request.Repository.IsPBS()}
	wanted := make(map[string]domain.BackupVolume, len(request.Volumes))
	for _, volume := range request.Volumes {
		wanted[volume.ObjectID] = volume
	}
	objects := make(map[string]nativeBackupObject, len(wanted))
	var total domain.Bytes
	for name, volume := range wanted {
		object, found, err := driver.nativeBackupObject(ctx, repository, name)
		if err != nil {
			return nativeBackupTarget{}, nil, "", err
		}
		if !found {
			continue
		}
		digest, size, err := driver.digest(ctx, object.Path)
		if err != nil {
			return nativeBackupTarget{}, nil, "", err
		}
		if digest != volume.Digest || size == 0 || ^uint64(0)-uint64(total) < uint64(size) {
			return nativeBackupTarget{}, nil, "", provider.ErrConfigChanged
		}
		total += size
		objects[name] = object
	}
	manifestPath := filepath.Join(repository.RootPath,
		nativeLocalBackupManifestName(request.Repository, request.BackupID, request.ObjectID))
	_, statErr := os.Lstat(manifestPath)
	manifestPresent := statErr == nil
	if statErr != nil && !errors.Is(statErr, os.ErrNotExist) {
		return nativeBackupTarget{}, nil, "", fmt.Errorf("inspect Native Backup manifest")
	}
	if requireComplete && !manifestPresent {
		return nativeBackupTarget{}, nil, "", provider.ErrConfigChanged
	}
	if manifestPresent {
		manifest, err := verifyNativeBackupDeleteManifest(manifestPath, request)
		if err != nil {
			return nativeBackupTarget{}, nil, "", err
		}
		if len(request.Repository.Secrets.DataKey) != backupcrypto.KeySize || manifest.Encryption == nil {
			return nativeBackupTarget{}, nil, "", provider.ErrInvalidTarget
		}
		dataKey, err := backupcrypto.OpenEnvelope(request.Repository.Secrets.DataKey,
			manifest.Encryption.Envelope, string(request.Repository.RepositoryID), string(request.BackupID))
		if err != nil {
			return nativeBackupTarget{}, nil, "", err
		}
		defer clear(dataKey)
		for _, artifact := range manifest.ProviderArtifacts {
			if _, duplicate := wanted[artifact.ObjectID]; duplicate {
				return nativeBackupTarget{}, nil, "", provider.ErrOwnershipConflict
			}
			object, found, err := driver.nativeBackupObject(ctx, repository, artifact.ObjectID)
			if err != nil {
				return nativeBackupTarget{}, nil, "", err
			}
			if !found {
				continue
			}
			opened, err := driver.readNativeBackupProviderArtifact(ctx, repository,
				artifact, dataKey, string(request.Repository.RepositoryID), string(request.BackupID))
			if err != nil {
				return nativeBackupTarget{}, nil, "", err
			}
			clear(opened.Data)
			if ^uint64(0)-uint64(total) < uint64(artifact.ObjectSize) {
				return nativeBackupTarget{}, nil, "", provider.ErrConfigChanged
			}
			total += artifact.ObjectSize
			objects[artifact.ObjectID] = object
		}
		for _, artifact := range manifest.StateArtifacts {
			if _, duplicate := wanted[artifact.ObjectID]; duplicate {
				return nativeBackupTarget{}, nil, "", provider.ErrOwnershipConflict
			}
			if _, duplicate := objects[artifact.ObjectID]; duplicate {
				return nativeBackupTarget{}, nil, "", provider.ErrOwnershipConflict
			}
			object, found, err := driver.nativeBackupObject(ctx, repository, artifact.ObjectID)
			if err != nil {
				return nativeBackupTarget{}, nil, "", err
			}
			if !found {
				continue
			}
			opened, err := driver.readNativeBackupStateArtifact(ctx, repository, artifact,
				request.Repository.Secrets.DataKey,
				string(request.Repository.RepositoryID), string(request.BackupID))
			if err != nil {
				return nativeBackupTarget{}, nil, "", err
			}
			clear(opened.Data)
			if ^uint64(0)-uint64(total) < uint64(artifact.ObjectSize) {
				return nativeBackupTarget{}, nil, "", provider.ErrConfigChanged
			}
			total += artifact.ObjectSize
			objects[artifact.ObjectID] = object
		}
		if requireComplete && (len(objects) != len(request.Volumes)+len(manifest.ProviderArtifacts)+
			len(manifest.StateArtifacts) ||
			total != request.SizeBytes) {
			return nativeBackupTarget{}, nil, "", provider.ErrConfigChanged
		}
	} else if requireComplete || len(objects) != 0 {
		return nativeBackupTarget{}, nil, "", provider.ErrConfigChanged
	}
	return target, objects, manifestPath, nil
}

func validBackupPoolPath(path string) bool {
	return filepath.IsAbs(path) && filepath.Clean(path) == path && path != "/"
}

func nativeLocalBackupManifestName(repository nodeproto.BackupRepositoryTarget,
	backupID domain.BackupID, objectID string) string {
	if repository.IsPBS() {
		return nativeBackupManifestName(backupID)
	}
	return objectID
}

func verifyNativeBackupDeleteManifest(path string,
	request nodeproto.BackupDeleteRequest) (nativeBackupManifest, error) {
	descriptor, err := unix.Open(path, unix.O_RDONLY|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0)
	if err != nil {
		return nativeBackupManifest{}, fmt.Errorf("open Native Backup manifest")
	}
	file := os.NewFile(uintptr(descriptor), filepath.Base(path))
	if file == nil {
		_ = unix.Close(descriptor)
		return nativeBackupManifest{}, fmt.Errorf("open Native Backup manifest")
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > maximumNativeBackupManifestBytes {
		return nativeBackupManifest{}, fmt.Errorf("Native Backup manifest is invalid")
	}
	payload, err := io.ReadAll(io.LimitReader(file, maximumNativeBackupManifestBytes+1))
	if err != nil || int64(len(payload)) != info.Size() {
		return nativeBackupManifest{}, fmt.Errorf("read Native Backup manifest")
	}
	digest := sha256.Sum256(payload)
	if "sha256:"+hex.EncodeToString(digest[:]) != request.Digest {
		return nativeBackupManifest{}, provider.ErrConfigChanged
	}
	decoder := json.NewDecoder(bytes.NewReader(payload))
	decoder.DisallowUnknownFields()
	var manifest nativeBackupManifest
	if decoder.Decode(&manifest) != nil || decoder.Decode(&struct{}{}) != io.EOF ||
		manifest.Version != nativeBackupManifestVersion || manifest.BackupID != request.BackupID ||
		manifest.Method != request.Method || manifest.BaseBackupID != request.BaseBackupID ||
		manifest.ChainRootID != request.ChainRootID || manifest.ChainDepth != request.ChainDepth ||
		manifest.Checkpoint != request.Checkpoint ||
		manifest.Consistency != request.Consistency || manifest.SizeBytes != request.SizeBytes ||
		manifest.Encryption == nil ||
		manifest.Configuration == nil || manifest.Configuration.Validate() != nil ||
		!validNativeBackupProviderArtifacts(manifest.ProviderArtifacts) ||
		!validNativeBackupStateArtifacts(manifest.StateArtifacts) ||
		!sameBackupDeleteVolumes(manifest.Volumes, request.Volumes) {
		return nativeBackupManifest{}, provider.ErrOwnershipConflict
	}
	return manifest, nil
}

func sameBackupDeleteVolumes(left, right []domain.BackupVolume) bool {
	if len(left) != len(right) {
		return false
	}
	byID := make(map[string]domain.BackupVolume, len(left))
	for _, volume := range left {
		if _, exists := byID[volume.VolumeID]; exists {
			return false
		}
		byID[volume.VolumeID] = volume
	}
	for _, volume := range right {
		if stored, exists := byID[volume.VolumeID]; !exists || stored != volume {
			return false
		}
	}
	return true
}

func unlinkBackupManifest(directory, name string) error {
	if !validBackupPoolPath(directory) || !nativeMediaObjectPattern.MatchString(name) {
		return provider.ErrInvalidTarget
	}
	directoryFD, err := unix.Open(directory, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0)
	if err != nil {
		return fmt.Errorf("open Native Backup repository")
	}
	defer unix.Close(directoryFD)
	if err := unix.Unlinkat(directoryFD, name, 0); err != nil {
		return fmt.Errorf("delete Native Backup manifest")
	}
	if err := unix.Fsync(directoryFD); err != nil {
		return fmt.Errorf("sync Native Backup repository")
	}
	return nil
}
