package native

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/node/provider"
	"github.com/Ithildur/virtoka/internal/nodeproto"
	"golang.org/x/sys/unix"
)

// EnterRescue starts a temporary live domain definition and immediately puts
// the unchanged normal definition back as the persistent definition.
func (driver *Driver) EnterRescue(ctx context.Context,
	request nodeproto.NativeRescueRequest) (nodeproto.NativeRescueResult, error) {
	if request.Validate() != nil || request.Action != nodeproto.RescueEnter ||
		!driver.now().UTC().Before(request.ExpiresAt) {
		return nodeproto.NativeRescueResult{}, provider.ErrInvalidTarget
	}
	driver.rescueMu.Lock()
	defer driver.rescueMu.Unlock()
	seed, err := buildRescueInitSeed(request)
	if err != nil || uint64(len(seed)) > uint64(domain.NativeCloudInitVolumeSize) {
		return nodeproto.NativeRescueResult{}, provider.ErrInvalidTarget
	}
	defer clear(seed)
	source, err := driver.storage.Info(ctx, request.Source.Location, request.Source.ObjectPath)
	if err != nil || source.Format != request.Source.Format || source.Capacity == 0 {
		return nodeproto.NativeRescueResult{}, provider.ErrInvalidTarget
	}
	for _, object := range []nodeproto.NativeRescueObject{request.RescueVolume, request.SeedVolume} {
		if _, infoErr := driver.storage.Info(ctx, object.Location, object.ObjectPath); infoErr == nil {
			return nodeproto.NativeRescueResult{}, provider.ErrOwnershipConflict
		} else if !errors.Is(infoErr, os.ErrNotExist) {
			return nodeproto.NativeRescueResult{}, infoErr
		}
	}
	rescueVolume, err := driver.storage.Clone(ctx, request.Source.Location, request.Source.ObjectPath,
		request.Source.Format, request.RescueVolume.Location, request.RescueVolume.ObjectPath,
		"qcow2", source.Capacity, 0)
	if err != nil {
		return nodeproto.NativeRescueResult{}, err
	}
	created := []nodeproto.NativeRescueObject{request.RescueVolume}
	cleanup := true
	defer func() {
		if !cleanup {
			return
		}
		for index := len(created) - 1; index >= 0; index-- {
			_ = driver.storage.Delete(created[index].Location, created[index].ObjectPath)
		}
		_ = driver.removeRescueOriginal(request.SessionID)
	}()
	seedVolume, err := driver.storage.Create(ctx, request.SeedVolume.Location,
		request.SeedVolume.ObjectPath, "raw", domain.NativeCloudInitVolumeSize)
	if err != nil {
		return nodeproto.NativeRescueResult{}, err
	}
	created = append(created, request.SeedVolume)
	if err := driver.storage.Write(request.SeedVolume.Location, request.SeedVolume.ObjectPath,
		bytes.NewReader(seed), uint64(len(seed))); err != nil {
		return nodeproto.NativeRescueResult{}, err
	}

	err = driver.backend.Do(ctx, func(session Session) error {
		ref, config, err := managedDomain(session, request.Target,
			request.Operation.BindingGeneration)
		if err != nil {
			return err
		}
		state, err := session.DomainState(ref)
		if err != nil || state != domain.PowerStateStopped ||
			!normalRescueConfiguration(config, request) {
			return provider.ErrConfigChanged
		}
		if err := driver.saveRescueOriginal(request.SessionID, config.raw,
			request.OriginalProviderDigest); err != nil {
			return err
		}
		document, err := renderRescueDomain(config, request, rescueVolume.Path, seedVolume.Path)
		if err != nil {
			return provider.ErrInvalidTarget
		}
		// From this point the temporary objects may be referenced even when
		// libvirt returns an ambiguous error. Reconciliation owns cleanup.
		cleanup = false
		defined, err := session.DefineDomain(document)
		if err != nil {
			return err
		}
		if defined.UUID != ref.UUID {
			return provider.ErrOwnershipConflict
		}
		persistent, marker, err := readRescueMarker(session, ref, false)
		if err != nil || !rescueMarkerMatches(marker, request) || persistent.UUID != ref.UUID {
			return provider.ErrOwnershipConflict
		}
		if err := session.StartDomain(ref); err != nil {
			// A lost start response may leave a live rescue domain. Reconciliation
			// owns the persistent definition and volume cleanup after this boundary.
			return err
		}
		if _, marker, err := readRescueMarker(session, ref, true); err != nil ||
			!rescueMarkerMatches(marker, request) {
			return provider.ErrOwnershipConflict
		}
		restored, err := session.DefineDomain(config.raw)
		if err != nil {
			return err
		}
		if restored.UUID != ref.UUID {
			return provider.ErrOwnershipConflict
		}
		if err := verifyNormalPersistent(session, ref, request); err != nil {
			return err
		}
		if err := driver.removeRescueOriginal(request.SessionID); err != nil {
			return err
		}
		return nil
	})
	if err != nil {
		return nodeproto.NativeRescueResult{}, err
	}
	return nodeproto.NativeRescueResult{SessionID: request.SessionID,
		Action: nodeproto.RescueEnter, LiveRescue: true,
		PersistentProviderDigest: request.OriginalProviderDigest}, nil
}

// ExitRescue stops only the matching live rescue session and deletes its two
// temporary objects after the normal persistent definition is verified.
func (driver *Driver) ExitRescue(ctx context.Context,
	request nodeproto.NativeRescueRequest) (nodeproto.NativeRescueResult, error) {
	if request.Validate() != nil || request.Action != nodeproto.RescueExit {
		return nodeproto.NativeRescueResult{}, provider.ErrInvalidTarget
	}
	driver.rescueMu.Lock()
	defer driver.rescueMu.Unlock()
	if err := driver.exitRescueLocked(ctx, request); err != nil {
		return nodeproto.NativeRescueResult{}, err
	}
	return nodeproto.NativeRescueResult{SessionID: request.SessionID,
		Action: nodeproto.RescueExit, LiveRescue: false,
		PersistentProviderDigest: request.OriginalProviderDigest}, nil
}

func (driver *Driver) exitRescueLocked(ctx context.Context,
	request nodeproto.NativeRescueRequest) error {
	err := driver.backend.Do(ctx, func(session Session) error {
		ref, err := session.DomainByUUID(request.Target.Native.DomainUUID)
		if err != nil {
			return provider.ErrOwnershipConflict
		}
		if err := verifyNormalPersistent(session, ref, request); err != nil {
			return err
		}
		state, err := session.DomainState(ref)
		if err != nil {
			return err
		}
		if state != domain.PowerStateStopped {
			_, marker, err := readRescueMarker(session, ref, true)
			if err != nil || !rescueMarkerMatches(marker, request) {
				return provider.ErrConfigChanged
			}
			if err := session.PowerOffDomain(ref); err != nil {
				return err
			}
			state, err = session.DomainState(ref)
			if err != nil || state != domain.PowerStateStopped {
				return fmt.Errorf("Native rescue stop is uncertain")
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	for _, object := range []nodeproto.NativeRescueObject{request.SeedVolume, request.RescueVolume} {
		if err := driver.deleteRescueObject(ctx, object); err != nil {
			return err
		}
	}
	return driver.removeRescueOriginal(request.SessionID)
}

// ReconcileRescue observes or finishes only the already journaled transition;
// it never starts a rescue environment after a crash.
func (driver *Driver) ReconcileRescue(ctx context.Context,
	request nodeproto.NativeRescueRequest) (nodeproto.NativeRescueResult, domain.OperationState, error) {
	if request.ValidateIntent() != nil {
		return nodeproto.NativeRescueResult{}, domain.OperationStateFailed, provider.ErrInvalidTarget
	}
	if request.Action == nodeproto.RescueExit {
		result, err := driver.ExitRescue(ctx, request)
		if err != nil {
			return nodeproto.NativeRescueResult{}, domain.OperationStateUncertain, err
		}
		return result, domain.OperationStateSucceeded, nil
	}
	driver.rescueMu.Lock()
	defer driver.rescueMu.Unlock()
	active := false
	confirmedAbsent := false
	err := driver.backend.Do(ctx, func(session Session) error {
		ref, err := session.DomainByUUID(request.Target.Native.DomainUUID)
		if err != nil {
			return provider.ErrOwnershipConflict
		}
		state, err := session.DomainState(ref)
		if err != nil {
			return err
		}
		persistent, persistentMarker, persistentMarkerErr := readRescueMarker(session, ref, false)
		persistentNormal := persistentMarkerErr != nil && verifyNormalPersistent(session, ref, request) == nil
		if persistentMarkerErr == nil && rescueMarkerMatches(persistentMarker, request) {
			original, err := driver.loadRescueOriginal(request.SessionID, request.OriginalProviderDigest)
			if err != nil {
				return err
			}
			if _, err := session.DefineDomain(original); err != nil {
				return err
			}
			persistentNormal = verifyNormalPersistent(session, ref, request) == nil
		} else if persistentMarkerErr == nil || persistent.UUID == "" {
			return provider.ErrOwnershipConflict
		}
		if !persistentNormal {
			return provider.ErrConfigChanged
		}
		if state == domain.PowerStateRunning || state == domain.PowerStatePaused {
			_, liveMarker, err := readRescueMarker(session, ref, true)
			if err != nil || !rescueMarkerMatches(liveMarker, request) {
				return provider.ErrConfigChanged
			}
			active = true
			return nil
		}
		if state != domain.PowerStateStopped {
			return provider.ErrConfigChanged
		}
		confirmedAbsent = true
		return nil
	})
	if err != nil {
		return nodeproto.NativeRescueResult{}, domain.OperationStateUncertain, err
	}
	if active {
		_ = driver.removeRescueOriginal(request.SessionID)
		result := nodeproto.NativeRescueResult{SessionID: request.SessionID,
			Action: nodeproto.RescueEnter, LiveRescue: true,
			PersistentProviderDigest: request.OriginalProviderDigest}
		return result, domain.OperationStateSucceeded, nil
	}
	if confirmedAbsent {
		for _, object := range []nodeproto.NativeRescueObject{request.SeedVolume, request.RescueVolume} {
			if err := driver.deleteRescueObject(ctx, object); err != nil {
				return nodeproto.NativeRescueResult{}, domain.OperationStateUncertain, err
			}
		}
		_ = driver.removeRescueOriginal(request.SessionID)
		return nodeproto.NativeRescueResult{}, domain.OperationStateFailed, nil
	}
	return nodeproto.NativeRescueResult{}, domain.OperationStateUncertain, nil
}

// ExpireRescues is Node-local and does not require Panel connectivity. It
// powers off expired live rescue domains, restores an interrupted persistent
// definition from the exact local artifact, and removes temporary objects.
func (driver *Driver) ExpireRescues(ctx context.Context, now time.Time) error {
	driver.rescueMu.Lock()
	defer driver.rescueMu.Unlock()
	now = now.UTC()
	if !driver.nextRescueSweep.IsZero() && now.Before(driver.nextRescueSweep) {
		return nil
	}
	driver.nextRescueSweep = now.Add(time.Minute)
	return driver.backend.Do(ctx, func(session Session) error {
		refs, err := session.Domains()
		if err != nil {
			return err
		}
		var failures []error
		for _, ref := range refs {
			if err := driver.expireRescue(ctx, session, ref, now); err != nil {
				failures = append(failures, fmt.Errorf("expire Native rescue %s: %w", ref.UUID, err))
			}
		}
		return errors.Join(failures...)
	})
}

func (driver *Driver) expireRescue(ctx context.Context, session Session, ref DomainRef, now time.Time) error {
	state, err := session.DomainState(ref)
	if err != nil {
		return err
	}
	var document domainXML
	var marker rescueXML
	err = errRescueMarkerAbsent
	if state != domain.PowerStateStopped {
		document, marker, err = readRescueMarker(session, ref, true)
		if err != nil && !errors.Is(err, errRescueMarkerAbsent) {
			return err
		}
	}
	if errors.Is(err, errRescueMarkerAbsent) {
		document, marker, err = readRescueMarker(session, ref, false)
		if errors.Is(err, errRescueMarkerAbsent) {
			return nil
		}
		if err != nil {
			return err
		}
	}
	if !validOwnedRescueDocument(document) {
		return nil
	}
	expiresAt, err := time.Parse(time.RFC3339Nano, marker.ExpiresAt)
	if err != nil || now.Before(expiresAt) {
		return nil
	}
	persistentDocument, persistentMarker, err := readRescueMarker(session, ref, false)
	if err == nil {
		if !validOwnedRescueDocument(persistentDocument) || persistentMarker.SessionID != marker.SessionID ||
			persistentMarker.OriginalDigest != marker.OriginalDigest {
			return provider.ErrOwnershipConflict
		}
		original, err := driver.loadRescueOriginal(marker.SessionID, marker.OriginalDigest)
		if err != nil {
			return err
		}
		restored, err := session.DefineDomain(original)
		if err != nil {
			return err
		}
		if restored.UUID != ref.UUID {
			return provider.ErrOwnershipConflict
		}
	} else if !errors.Is(err, errRescueMarkerAbsent) {
		return err
	}
	// A missing rescue marker is not proof that the normal definition was
	// restored. Verify it before stopping or deleting its disks.
	stored, err := session.DomainXML(ref)
	if err != nil {
		return err
	}
	if domainDigest(stored) != marker.OriginalDigest {
		return provider.ErrConfigChanged
	}
	if state != domain.PowerStateStopped {
		if err := session.PowerOffDomain(ref); err != nil {
			return err
		}
	}
	state, err = session.DomainState(ref)
	if err != nil {
		return err
	}
	if state != domain.PowerStateStopped {
		return fmt.Errorf("Native rescue stop is uncertain")
	}
	var cleanupErr error
	for _, object := range []rescueObjectXML{marker.Seed, marker.System} {
		if err := driver.deleteRescueObject(ctx, rescueObjectFromXML(object)); err != nil {
			cleanupErr = errors.Join(cleanupErr, err)
		}
	}
	return errors.Join(cleanupErr, driver.removeRescueOriginal(marker.SessionID))
}

func renderRescueDomain(config domainConfig, request nodeproto.NativeRescueRequest,
	rescuePath, seedPath string) (string, error) {
	if !normalRescueConfiguration(config, request) || !validManagedPath(rescuePath) ||
		!validManagedPath(seedPath) || rescuePath == seedPath {
		return "", fmt.Errorf("Native rescue domain input is invalid")
	}
	parsed, err := parseDomain(config.raw)
	if err != nil || len(parsed.document.Metadata.Rescue) != 0 {
		return "", fmt.Errorf("Native rescue domain is already active")
	}
	document := parsed.document
	used := make(map[string]struct{}, len(document.Devices.Disks))
	for index := range document.Devices.Disks {
		used[document.Devices.Disks[index].Target.Device] = struct{}{}
		document.Devices.Disks[index].Boot = nil
	}
	for index := range document.Devices.Interfaces {
		document.Devices.Interfaces[index].Boot = nil
	}
	document.OS.Boot = nil
	rescueTarget, ok := freeRescueTarget("virtio", 0, used)
	if !ok {
		return "", fmt.Errorf("Native rescue disk target is unavailable")
	}
	used[rescueTarget] = struct{}{}
	seedBus, seedDevice, seedStart := "sata", "cdrom", 1
	if request.Configuration.Machine.Architecture == "aarch64" {
		seedBus, seedDevice, seedStart = "", "disk", 0
		for _, disk := range request.Configuration.Disks {
			if disk.Role == "system" {
				seedBus = disk.Bus
				break
			}
		}
	}
	seedTarget, ok := freeRescueTarget(seedBus, seedStart, used)
	if !ok {
		return "", fmt.Errorf("Native rescue seed target is unavailable")
	}
	policy, err := request.Configuration.DiskPolicy()
	if err != nil {
		return "", err
	}
	marker := rescueXML{XMLName: xml.Name{Space: rescueNamespace, Local: "rescue"},
		XMLNS: rescueNamespace, SessionID: request.SessionID,
		ExpiresAt:      request.ExpiresAt.UTC().Format(time.RFC3339Nano),
		OriginalDigest: request.OriginalProviderDigest,
		System:         rescueObjectToXML(request.RescueVolume), Seed: rescueObjectToXML(request.SeedVolume)}
	document.Metadata.Rescue = []rescueXML{marker}
	document.Devices.Disks = append(document.Devices.Disks,
		diskXML{Type: "file", Device: "disk", Driver: provisionDiskDriver("qcow2", policy, false, false),
			Source: diskSourceXML{File: rescuePath}, Target: diskTargetXML{Device: rescueTarget, Bus: "virtio"},
			Serial: request.RescueVolume.VolumeID, Boot: &deviceBootXML{Order: 1}},
		diskXML{Type: "file", Device: seedDevice, Driver: provisionDiskDriver("raw", policy, true, false),
			Source: diskSourceXML{File: seedPath}, Target: diskTargetXML{Device: seedTarget, Bus: seedBus},
			Serial: request.SeedVolume.VolumeID, ReadOnly: &emptyXML{}})
	raw, err := xml.Marshal(document)
	if err != nil || len(raw) > maximumDomainXMLBytes {
		return "", fmt.Errorf("render Native rescue domain")
	}
	return string(raw), nil
}

func freeRescueTarget(bus string, start int, used map[string]struct{}) (string, bool) {
	for ordinal := start; ordinal < 32; ordinal++ {
		target, ok := domain.NativeDiskTarget(bus, uint8(ordinal))
		if !ok {
			return "", false
		}
		if _, exists := used[target]; !exists {
			return target, true
		}
	}
	return "", false
}

func normalRescueConfiguration(config domainConfig, request nodeproto.NativeRescueRequest) bool {
	if config.MarkerState != domain.MarkerStateValid || config.Marker == nil ||
		config.Marker.ServerID != request.Target.ServerID ||
		config.Marker.Generation != request.Operation.BindingGeneration ||
		config.Marker.IncarnationID != request.Target.IncarnationID ||
		!nativeCanonicalConfigMatchesDomain(config, request.Configuration) {
		return false
	}
	digest, err := configurationDigest(config)
	return err == nil && digest == request.OriginalProviderDigest && len(config.document.Metadata.Rescue) == 0
}

func verifyNormalPersistent(session Session, ref DomainRef,
	request nodeproto.NativeRescueRequest) error {
	config, err := readDomain(session, ref, false)
	if err != nil || !normalRescueConfiguration(config, request) {
		return provider.ErrConfigChanged
	}
	return nil
}

var errRescueMarkerAbsent = errors.New("Native rescue marker is absent")

func readRescueMarker(session Session, ref DomainRef, live bool) (domainXML, rescueXML, error) {
	var raw string
	var err error
	if live {
		raw, err = session.DomainLiveXML(ref)
	} else {
		raw, err = session.DomainXML(ref)
	}
	if err != nil {
		return domainXML{}, rescueXML{}, fmt.Errorf("read Native rescue domain: %w", err)
	}
	if raw == "" || len(raw) > maximumDomainXMLBytes {
		return domainXML{}, rescueXML{}, fmt.Errorf("read Native rescue domain")
	}
	var document domainXML
	decoder := xml.NewDecoder(bytes.NewBufferString(raw))
	decoder.Strict = true
	if err := decoder.Decode(&document); err != nil {
		return document, rescueXML{}, fmt.Errorf("decode Native rescue domain: %w", err)
	}
	if len(document.Metadata.Rescue) == 0 {
		return document, rescueXML{}, errRescueMarkerAbsent
	}
	if len(document.Metadata.Rescue) != 1 {
		return document, rescueXML{}, provider.ErrOwnershipConflict
	}
	return document, document.Metadata.Rescue[0], nil
}

func rescueMarkerMatches(marker rescueXML, request nodeproto.NativeRescueRequest) bool {
	if !validRescueMarker(marker) || marker.SessionID != request.SessionID ||
		marker.OriginalDigest != request.OriginalProviderDigest ||
		marker.ExpiresAt != request.ExpiresAt.UTC().Format(time.RFC3339Nano) {
		return false
	}
	return rescueObjectFromXML(marker.System) == request.RescueVolume &&
		rescueObjectFromXML(marker.Seed) == request.SeedVolume
}

func validRescueMarker(marker rescueXML) bool {
	if marker.XMLName.Space != rescueNamespace || marker.SessionID == "" ||
		len(marker.SessionID) > 160 || strings.ContainsAny(marker.SessionID, "\x00/\\\r\n") ||
		len(marker.OriginalDigest) != 71 || !strings.HasPrefix(marker.OriginalDigest, "sha256:") {
		return false
	}
	if _, err := time.Parse(time.RFC3339Nano, marker.ExpiresAt); err != nil {
		return false
	}
	return rescueObjectFromXML(marker.System).Validate() == nil &&
		rescueObjectFromXML(marker.Seed).Validate() == nil
}

func validOwnedRescueDocument(document domainXML) bool {
	_, state, _, _ := parseOwnership(document.Metadata.Ownership)
	return state == domain.MarkerStateValid && len(document.Metadata.Rescue) == 1 &&
		validRescueMarker(document.Metadata.Rescue[0])
}

func rescueObjectToXML(object nodeproto.NativeRescueObject) rescueObjectXML {
	return rescueObjectXML{VolumeID: object.VolumeID, OwnershipToken: object.OwnershipToken,
		LocationID: string(object.Location.LocationID), RootPath: object.Location.RootPath,
		MountIdentity: object.Location.MountIdentity, ObjectPath: object.ObjectPath}
}

func rescueObjectFromXML(object rescueObjectXML) nodeproto.NativeRescueObject {
	kind := "system"
	if filepath.Ext(object.ObjectPath) == ".iso" {
		kind = "seed"
	}
	return nodeproto.NativeRescueObject{VolumeID: object.VolumeID,
		OwnershipToken: object.OwnershipToken, ObjectPath: object.ObjectPath, Kind: kind,
		Location: nodeproto.NativeStorageTarget{LocationID: domain.StorageLocationID(object.LocationID),
			RootPath: object.RootPath, MountIdentity: object.MountIdentity}}
}

func (driver *Driver) deleteRescueObject(ctx context.Context, object nodeproto.NativeRescueObject) error {
	if object.Validate() != nil {
		return provider.ErrOwnershipConflict
	}
	if _, err := driver.storage.Info(ctx, object.Location, object.ObjectPath); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	return driver.storage.Delete(object.Location, object.ObjectPath)
}

func (driver *Driver) saveRescueOriginal(sessionID, document, digest string) error {
	if document == "" || len(document) > maximumDomainXMLBytes || domainDigest(document) != digest {
		return provider.ErrConfigChanged
	}
	if err := os.MkdirAll(driver.rescueRoot, 0o700); err != nil {
		return fmt.Errorf("create Native rescue state directory: %w", err)
	}
	directory, err := os.Open(driver.rescueRoot)
	if err != nil {
		return err
	}
	defer directory.Close()
	name := sessionID + ".original.xml"
	fd, err := unix.Openat(int(directory.Fd()), name,
		unix.O_WRONLY|unix.O_CREAT|unix.O_EXCL|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0o600)
	if errors.Is(err, unix.EEXIST) {
		stored, readErr := driver.loadRescueOriginal(sessionID, digest)
		if readErr != nil || stored != document {
			return provider.ErrOwnershipConflict
		}
		return nil
	}
	if err != nil {
		return err
	}
	file := os.NewFile(uintptr(fd), name)
	if _, err := file.WriteString(document); err != nil {
		_ = file.Close()
		_ = unix.Unlinkat(int(directory.Fd()), name, 0)
		return err
	}
	if err := file.Sync(); err != nil {
		_ = file.Close()
		_ = unix.Unlinkat(int(directory.Fd()), name, 0)
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	return directory.Sync()
}

func (driver *Driver) loadRescueOriginal(sessionID, digest string) (string, error) {
	if driver.rescueRoot == "" || sessionID == "" {
		return "", provider.ErrOwnershipConflict
	}
	directory, err := os.Open(driver.rescueRoot)
	if err != nil {
		return "", err
	}
	defer directory.Close()
	name := sessionID + ".original.xml"
	fd, err := unix.Openat(int(directory.Fd()), name, unix.O_RDONLY|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0)
	if err != nil {
		return "", err
	}
	file := os.NewFile(uintptr(fd), name)
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > maximumDomainXMLBytes {
		return "", provider.ErrOwnershipConflict
	}
	raw := make([]byte, info.Size())
	if _, err := io.ReadFull(file, raw); err != nil {
		return "", err
	}
	document := string(raw)
	if domainDigest(document) != digest {
		return "", provider.ErrOwnershipConflict
	}
	return document, nil
}

func (driver *Driver) removeRescueOriginal(sessionID string) error {
	if driver.rescueRoot == "" || sessionID == "" {
		return nil
	}
	directory, err := os.Open(driver.rescueRoot)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer directory.Close()
	err = unix.Unlinkat(int(directory.Fd()), sessionID+".original.xml", 0)
	if errors.Is(err, unix.ENOENT) {
		return nil
	}
	if err != nil {
		return err
	}
	return directory.Sync()
}

func domainDigest(document string) string {
	digest := sha256.Sum256([]byte(document))
	return "sha256:" + hex.EncodeToString(digest[:])
}
