// Package native implements the fixed-profile local libvirt/KVM Driver.
package native

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"math/bits"
	"net"
	"net/netip"
	"os"
	"os/user"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/nativefilter"
	"github.com/Ithildur/virtoka/internal/node/imagecontent"
	"github.com/Ithildur/virtoka/internal/node/linkstats"
	"github.com/Ithildur/virtoka/internal/node/objectstore"
	"github.com/Ithildur/virtoka/internal/node/pbsrepo"
	"github.com/Ithildur/virtoka/internal/node/provider"
	"github.com/Ithildur/virtoka/internal/nodeproto"
	"github.com/Ithildur/virtoka/internal/outbound"
	"golang.org/x/sys/unix"
)

const (
	nvramDirectory = "/var/lib/libvirt/qemu/nvram"
)

var (
	managedSystemVolumePattern = regexp.MustCompile(`^volume_[A-Za-z0-9_-]+\.volume-marker_[A-Za-z0-9_-]+\.(?:qcow2|raw)$`)
	migrationSeedSpoolPattern  = regexp.MustCompile(`^migration-[a-f0-9]{64}\.seed$`)
	managedSeedVolumePattern   = regexp.MustCompile(`^volume_[A-Za-z0-9_-]+\.volume-marker_[A-Za-z0-9_-]+\.iso$`)
	nativeMediaObjectPattern   = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,159}$`)
	machineIDPattern           = regexp.MustCompile(`^[a-f0-9]{32}$`)
	bridgeNamePattern          = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.:-]{0,31}$`)
)

// Driver owns one Native QEMU Host. Backend sessions are local and bounded.
type Driver struct {
	EmergencyFirewall
	backend         Backend
	shutdownSlots   chan struct{}
	storage         nativeStorage
	hostKernel      hostKernel
	now             func() time.Time
	system          func() (systemFacts, error)
	readCPU         func() (hostCPUTimes, error)
	digest          func(context.Context, string) (string, domain.Bytes, error)
	download        func(context.Context, string, io.Writer, int64) (int64, error)
	inspect         func(context.Context, string, string, domain.Bytes) (imagecontent.Facts, error)
	qualify         func(context.Context, nodeproto.NativeStorageTarget) (domain.StorageQualification, error)
	transferRoot    string
	backupRoot      string
	objectRoot      string
	openObject      nativeObjectRepositoryFactory
	pbsRoot         string
	openPBS         func(string, domain.OperationID, nodeproto.BackupRepositoryTarget) (provider.PBSRepository, error)
	rescueRoot      string
	dial            func(context.Context, string, string) (net.Conn, error)
	metricMu        sync.Mutex
	rescueMu        sync.Mutex
	nextRescueSweep time.Time
	metrics         map[string]nativeMetricCounter
	hostCPU         *hostCPUTimes
}

func New(backend Backend) (*Driver, error) {
	if backend == nil {
		return nil, fmt.Errorf("Native libvirt backend is required")
	}
	dialer := net.Dialer{Timeout: 10 * time.Second}
	downloader, err := outbound.NewDownloader(30 * time.Second)
	if err != nil {
		return nil, err
	}
	return &Driver{backend: backend, storage: localNativeStorage{}, hostKernel: &linuxHostKernel{}, now: time.Now, system: readSystemFacts,
		shutdownSlots: make(chan struct{}, 32),
		readCPU:       readHostCPUTimes, digest: digestBackupFile, download: downloader.Download,
		inspect: imagecontent.Inspect, qualify: qualifyLocalStorage,
		transferRoot: "/var/lib/virtoka-node/transfers",
		backupRoot:   "/var/lib/virtoka-node/state/backup-staging",
		objectRoot:   "/var/lib/virtoka-node/state/object-transfers",
		openObject:   openNativeObjectRepository,
		pbsRoot:      "/var/lib/virtoka-node/state/pbs-transfers",
		openPBS:      provider.OpenPBS,
		rescueRoot:   "/var/lib/virtoka-node/rescue",
		dial:         dialer.DialContext,
		metrics:      make(map[string]nativeMetricCounter)}, nil
}

// Close releases backend resources after the Node stops accepting work.
func (driver *Driver) Close() error {
	if closer, ok := driver.backend.(io.Closer); ok {
		return closer.Close()
	}
	return nil
}

// ConfigureStateRoot binds all repository workspaces to the Node state root.
// It must be called before the Driver is used.
func (driver *Driver) ConfigureStateRoot(root string) error {
	if !filepath.IsAbs(root) || filepath.Clean(root) != root || root == "/" {
		return fmt.Errorf("Node state root is invalid")
	}
	driver.backupRoot = filepath.Join(root, "backup-staging")
	driver.objectRoot = filepath.Join(root, "object-transfers")
	driver.pbsRoot = filepath.Join(root, "pbs-transfers")
	return nil
}

// OpenDataTransferSource resolves one generated StorageLocation object and
// returns a read-only descriptor without exposing its host path to Manager
// input.
func (driver *Driver) OpenDataTransferSource(ctx context.Context,
	object nodeproto.DataTransferObject) (*os.File, error) {
	native, err := nativeDataTransferObject(object)
	if err != nil {
		return nil, err
	}
	return driver.openDataTransferObject(ctx, native, false)
}

// OpenDataTransferDestination resolves an already-reserved target Volume. The
// migration state machine, not the data plane, owns creating that object.
func (driver *Driver) OpenDataTransferDestination(ctx context.Context,
	object nodeproto.DataTransferObject) (*os.File, error) {
	native, err := nativeDataTransferObject(object)
	if err != nil {
		return nil, err
	}
	return driver.openDataTransferObject(ctx, native, true)
}

func nativeDataTransferObject(object nodeproto.DataTransferObject) (nodeproto.NativeDataTransferObject, error) {
	if object.Validate() != nil || object.Native == nil {
		return nodeproto.NativeDataTransferObject{}, provider.ErrInvalidTarget
	}
	return *object.Native, nil
}

func (driver *Driver) openDataTransferObject(ctx context.Context,
	object nodeproto.NativeDataTransferObject, writable bool) (*os.File, error) {
	if object.Validate() != nil {
		return nil, provider.ErrInvalidTarget
	}
	if object.Kind == nodeproto.NativeDataTransferNVRAM {
		return driver.openDataTransferNVRAM(ctx, object, writable)
	}
	if object.Kind == nodeproto.NativeDataTransferTPM {
		path, err := driver.migrationTPMSpoolPath(object)
		if err != nil {
			return nil, err
		}
		return openMigrationTPMSpool(path, writable)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if !managedSystemVolumePattern.MatchString(object.ObjectPath) &&
		!managedSeedVolumePattern.MatchString(object.ObjectPath) &&
		!migrationSeedSpoolPattern.MatchString(object.ObjectPath) {
		return nil, provider.ErrInvalidTarget
	}
	return driver.storage.Open(*object.Location, object.ObjectPath, writable)
}

func (driver *Driver) openDataTransferNVRAM(ctx context.Context,
	object nodeproto.NativeDataTransferObject, writable bool) (*os.File, error) {
	path := nativeNVRAMPath(object.DomainUUID)
	if !writable {
		err := driver.backend.Do(ctx, func(session Session) error {
			ref, err := session.DomainByUUID(object.DomainUUID)
			if err != nil {
				return provider.ErrInvalidTarget
			}
			config, err := readDomain(session, ref, false)
			if err != nil || config.Spec.Firmware != "uefi" || config.NVRAM == "" {
				return provider.ErrInvalidTarget
			}
			path = filepath.Clean(config.NVRAM)
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	if !pathInside(path, nvramDirectory) {
		return nil, provider.ErrOwnershipConflict
	}
	flags := os.O_RDONLY | unix.O_NOFOLLOW
	if writable {
		flags = os.O_RDWR | unix.O_NOFOLLOW
	}
	file, err := os.OpenFile(path, flags, 0)
	if err != nil {
		return nil, err
	}
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		_ = file.Close()
		return nil, provider.ErrOwnershipConflict
	}
	return file, nil
}

func nativeNVRAMPath(domainUUID string) string {
	return filepath.Join(nvramDirectory, "virtoka-"+domainUUID+"_VARS.fd")
}

func pathInside(path, directory string) bool {
	cleanPath, cleanDirectory := filepath.Clean(path), filepath.Clean(directory)
	return filepath.IsAbs(cleanPath) && cleanPath != cleanDirectory &&
		filepath.Dir(cleanPath) == cleanDirectory
}

// FinalizeDataTransferDestination checks the prepared destination object after
// the byte stream was fsynced and verified. Its domain may not be defined yet.
func (driver *Driver) FinalizeDataTransferDestination(ctx context.Context,
	object nodeproto.DataTransferObject, manifest domain.ObjectManifest) error {
	native, err := nativeDataTransferObject(object)
	if err != nil {
		return err
	}
	if native.Kind == nodeproto.NativeDataTransferTPM {
		return driver.finalizeMigrationTPM(ctx, native, manifest)
	}
	file, err := driver.openDataTransferObject(ctx, native, true)
	if err != nil {
		return err
	}
	return file.Close()
}

// ReleaseDataTransferObject removes only operation-owned transfer spools.
// VM Volumes and final firmware state belong to their business operation.
func (driver *Driver) ReleaseDataTransferObject(object nodeproto.DataTransferObject) error {
	native, err := nativeDataTransferObject(object)
	if err != nil {
		return err
	}
	if native.Kind != nodeproto.NativeDataTransferTPM {
		return nil
	}
	return driver.removeMigrationTPMSpool(native)
}

var supportedCapabilities = func() domain.CapabilitySet {
	capabilities := domain.CapabilitySet{
		domain.CapabilityLocalSchedules,
		domain.CapabilityInventoryRead,
		domain.CapabilityServerImport,
		domain.CapabilityServerProvision,
		domain.CapabilityServerStart, domain.CapabilityServerSuspend, domain.CapabilityServerUnsuspend,
		domain.CapabilityServerShutdown,
		domain.CapabilityServerPowerOff,
		domain.CapabilityServerReboot,
		domain.CapabilityServerDestroy,
		domain.CapabilityServerReinstall,
		domain.CapabilityServerRescue,
		domain.CapabilityServerMigrate,
		domain.CapabilityServerConfigure,
		domain.CapabilityServerAddressRead,
		domain.CapabilityServerConsole,
		domain.CapabilityServerPasswordReset,
		domain.CapabilityStorageWrite,
		domain.CapabilityNetworkRead,
		domain.CapabilityNetworkWrite,
		domain.CapabilityMediaRead,
		domain.CapabilityMediaWrite,
		domain.CapabilityImageImport,
		domain.CapabilityImageDelete,
		domain.CapabilityBackupCreate,
		domain.CapabilityBackupDelete,
		domain.CapabilityBackupRestore,
		domain.CapabilityMetricsRead,
		domain.CapabilityMeterRead,
		domain.CapabilityUsageEnforce,
		domain.CapabilityDataTransferServe,
	}
	slices.Sort(capabilities)
	return capabilities
}()

// SupportedCapabilities is the release-level Native method ceiling. A live
// Provider probe verifies whether the whole supported profile is currently usable.
func SupportedCapabilities() domain.CapabilitySet {
	return slices.Clone(supportedCapabilities)
}

func (driver *Driver) ProviderProbe(ctx context.Context) (nodeproto.ProviderProbeResponse, error) {
	probe, err := driver.probe(ctx)
	if err != nil {
		return nodeproto.ProviderProbeResponse{}, err
	}
	capabilities := nativeMethodCapabilities(probe)
	repositorySupport := objectstore.Support()
	repositorySupport.PBS = pbsrepo.Available()
	return nodeproto.ProviderProbeResponse{
		Profile: domain.NodeProfileNativeQEMU, CapturedAt: driver.now().UTC(), Capabilities: capabilities,
		RepositorySupport: repositorySupport,
		Native: &nodeproto.NativeProviderProbe{
			HostIdentity: probe.system.HostIdentity, LibvirtVersion: versionString(probe.libvirtVersion),
			QEMUVersion: versionString(probe.qemuVersion), SecurityDriver: probe.securityDriver,
			OperatingSystem: probe.system.OperatingSystem, KVMAvailable: probe.system.KVMAvailable,
			CgroupV2: probe.system.CgroupV2, QEMUUser: probe.system.QEMUUser,
			QEMUUserVerified: probe.system.QEMUUserVerified, PrivilegedQEMU: probe.system.PrivilegedQEMU,
			TimeSynchronized: probe.system.TimeSynchronized, Migration: probe.migration,
			CPUModel: readHostCPUModel(), HostCPU: probe.hostCPU, Machines: slices.Clone(probe.machines),
		},
	}, nil
}

func nativeMethodCapabilities(probe nativeProbe) domain.CapabilitySet {
	capabilities := SupportedCapabilities()
	remove := func(targets ...domain.Capability) {
		capabilities = slices.DeleteFunc(capabilities, func(capability domain.Capability) bool {
			return slices.Contains(targets, capability)
		})
	}
	if !probe.system.OperatingSystem.Supported() || !probe.system.KVMAvailable ||
		!slices.ContainsFunc(probe.machines, func(machine domain.NativeMachineCapability) bool {
			return domain.ValidNativeMachine(machine.Architecture, machine.Machine)
		}) {
		remove(domain.CapabilityServerProvision, domain.CapabilityServerReinstall)
	}
	vnc, backup := false, false
	for _, machine := range probe.machines {
		vnc = vnc || machine.VNC
		backup = backup || machine.Backup
	}
	if !vnc {
		remove(domain.CapabilityServerConsole)
	}
	if !backup {
		remove(domain.CapabilityBackupCreate, domain.CapabilityBackupRestore)
	}
	return capabilities
}

// OpenConsole reuses the enabled VNC service's credential on the exact running
// incarnation. Opening a browser window does not modify shared graphics state.
func (driver *Driver) OpenConsole(ctx context.Context, request nodeproto.ConsoleOpenRequest) (net.Conn, nodeproto.ConsoleOpenResponse, error) {
	if request.Validate() != nil || request.Target.Native == nil {
		return nil, nodeproto.ConsoleOpenResponse{}, provider.ErrInvalidTarget
	}
	var password string
	var connection net.Conn
	err := driver.backend.Do(ctx, func(session Session) error {
		ref, config, err := managedDomain(session, request.Target, request.BindingGeneration)
		if err != nil {
			return err
		}
		power, err := session.DomainState(ref)
		if err != nil {
			return err
		}
		if power != domain.PowerStateRunning {
			return provider.ErrProviderBusy
		}
		if request.Serial {
			if len(config.document.Devices.Consoles) == 0 || config.document.Devices.Consoles[0].Target.Type != "serial" {
				return provider.ErrSerialConsoleUnavailable
			}
			serial, ok := driver.backend.(interface {
				openSerialConsole(context.Context, DomainRef) (net.Conn, error)
			})
			if !ok {
				return provider.ErrSerialConsoleUnavailable
			}
			connection, err = serial.openSerialConsole(ctx, ref)
			return err
		}
		endpoint, credential, err := session.VNCConnection(ref)
		if err != nil {
			return provider.ErrCapabilityMissing
		}
		password = credential
		connection, err = driver.dial(ctx, endpoint.Network(), endpoint.String())
		if err != nil {
			return fmt.Errorf("Native Console is unavailable")
		}
		return nil
	})
	if err != nil {
		if connection != nil {
			_ = connection.Close()
		}
		return nil, nodeproto.ConsoleOpenResponse{}, err
	}
	response := nodeproto.ConsoleOpenResponse{Target: request.Target,
		BindingGeneration: request.BindingGeneration, Password: password, Serial: request.Serial}
	if response.Validate() != nil {
		_ = connection.Close()
		return nil, nodeproto.ConsoleOpenResponse{}, fmt.Errorf("Native Console metadata is invalid")
	}
	return connection, response, nil
}

func (driver *Driver) Inventory(ctx context.Context, request nodeproto.InventoryRequest) (nodeproto.InventoryResponse, error) {
	response := nodeproto.InventoryResponse{Profile: domain.NodeProfileNativeQEMU, CapturedAt: driver.now().UTC()}
	if request.NativeStatusOnly {
		identity, err := readNativeMachineID()
		if err != nil {
			return nodeproto.InventoryResponse{}, err
		}
		err = driver.backend.Do(ctx, func(session Session) error {
			status, err := readNativeStatus(session, identity)
			response.NativeStatus = status
			return err
		})
		if err != nil {
			return nodeproto.InventoryResponse{}, fmt.Errorf("read Native status: %w", err)
		}
		return response, response.Validate()
	}
	facts, err := driver.system()
	if err != nil {
		return nodeproto.InventoryResponse{}, err
	}
	err = driver.backend.Do(ctx, func(session Session) error {
		document, err := session.Capabilities()
		if err != nil {
			return fmt.Errorf("read Native libvirt capabilities: %w", err)
		}
		securityDriver, _, _, _, err := parseConnectCapabilities(document)
		if err != nil {
			return err
		}
		memoryKiB, cpus, err := session.NodeInfo()
		if err != nil {
			return fmt.Errorf("read Native host capacity: %w", err)
		}
		if memoryKiB > ^uint64(0)/(1<<10) {
			return fmt.Errorf("Native Host capacity is unavailable")
		}
		memoryTotal := domain.Bytes(memoryKiB * (1 << 10))
		if facts.MemoryUsed > memoryTotal {
			return fmt.Errorf("Native Host capacity is unavailable")
		}
		inventory := &nodeproto.NativeInventory{Host: nodeproto.NativeHostObservation{
			BootID: facts.BootID, HostIdentity: facts.HostIdentity, VCPUs: cpus,
			MemoryTotalBytes: memoryTotal, MemoryUsedBytes: facts.MemoryUsed, ZFSARC: facts.ZFSARC,
			UptimeSeconds:  facts.UptimeSeconds,
			SecurityDriver: securityDriver, KVMAvailable: facts.KVMAvailable, CgroupV2: facts.CgroupV2,
			QEMUUser: facts.QEMUUser, QEMUUserVerified: facts.QEMUUserVerified,
			PrivilegedQEMU: facts.PrivilegedQEMU,
		}, NetworkIncluded: request.IncludeNetwork}
		seenLocations := make(map[domain.StorageLocationID]struct{}, len(request.NativeLocations))
		for _, location := range request.NativeLocations {
			if location.Validate() != nil {
				return provider.ErrInvalidTarget
			}
			if _, exists := seenLocations[location.LocationID]; exists {
				return provider.ErrInvalidTarget
			}
			seenLocations[location.LocationID] = struct{}{}
			observed := nodeproto.NativeStorageObservation{LocationID: location.LocationID,
				MountIdentity: location.MountIdentity}
			if info, storageErr := driver.storage.Inspect(location); storageErr == nil {
				observed.Active = true
				observed.CapacityBytes = info.Capacity
				observed.UsedBytes = info.Allocated
				observed.AvailableBytes = info.Available
			}
			inventory.Storages = append(inventory.Storages, observed)
		}
		slices.SortFunc(inventory.Storages, func(left, right nodeproto.NativeStorageObservation) int {
			return strings.Compare(string(left.LocationID), string(right.LocationID))
		})
		if request.IncludeNetwork {
			inventory.Networks, err = readLinuxInterfaces()
			if err != nil {
				return err
			}
		}
		domains, err := session.Domains()
		if err != nil {
			return err
		}
		confinementReady := (securityDriver == "apparmor" || securityDriver == "selinux") &&
			facts.CgroupV2 && facts.QEMUUserVerified && !facts.PrivilegedQEMU
		vfVersion := readVirtFusionVersion(virtFusionConfig)
		readVFTable := virtFusionNFTReader(ctx)
		readLinks := sync.OnceValues(linkstats.ReadByName)
		for _, ref := range domains {
			observed, err := driver.inventoryDomain(ctx, session, ref, confinementReady, request.NativeLocations, readLinks)
			if err != nil {
				return err
			}
			observed.VirtFusionVersion = vfVersion
			if observed.MarkerState == domain.MarkerStateAbsent && domain.CheckVirtFusionImportVersion(vfVersion) == nil {
				err := observeVirtFusionPolicies(&observed, readVFTable)
				observed.VirtFusionRulesReadable = err == nil
				observed.VirtFusionRulesUnsupported = errors.Is(err, domain.ErrVirtFusionNativeFilters)
			}
			observed.VirtFusionNativeFilters = slices.ContainsFunc(observed.NICs, func(nic domain.NativeNICObservation) bool {
				return nic.VirtFusionPolicyDigest != ""
			})
			inventory.Domains = append(inventory.Domains, observed)
		}
		slices.SortFunc(inventory.Domains, func(left, right domain.NativeBackendObservation) int {
			return strings.Compare(left.DomainUUID, right.DomainUUID)
		})
		response.Native = inventory
		return nil
	})
	if err != nil {
		return nodeproto.InventoryResponse{}, fmt.Errorf("read Native inventory: %w", err)
	}
	if err := response.Validate(); err != nil {
		return nodeproto.InventoryResponse{}, fmt.Errorf("Native inventory violates protocol: %w", err)
	}
	return response, nil
}

// ImportBackend claims metadata and startup ownership without redefining
// guest-visible devices, storage configuration or current power state.
func (driver *Driver) ImportBackend(ctx context.Context, request nodeproto.NativeImportRequest) (nodeproto.NativeImportResult, error) {
	if request.Validate() != nil || request.Target.Native == nil {
		return nodeproto.NativeImportResult{}, provider.ErrInvalidTarget
	}
	facts, err := driver.system()
	if err != nil {
		return nodeproto.NativeImportResult{}, err
	}
	var result nodeproto.NativeImportResult
	writeStarted := false
	err = driver.backend.Do(ctx, func(session Session) error {
		probe, err := probeSession(session, facts)
		if err != nil {
			return err
		}
		confinementReady := (probe.securityDriver == "apparmor" || probe.securityDriver == "selinux") &&
			facts.CgroupV2 && facts.QEMUUserVerified && !facts.PrivilegedQEMU
		ref, err := session.DomainByUUID(request.Target.Native.DomainUUID)
		if err != nil || ref.UUID != request.Target.Native.DomainUUID {
			return provider.ErrInvalidTarget
		}
		current, err := readDomain(session, ref, false)
		if err != nil {
			return err
		}
		digest, err := configurationDigest(current)
		if err != nil {
			return err
		}
		expected := domain.OwnershipMarker{ServerID: request.Target.ServerID,
			Generation: request.Operation.BindingGeneration, IncarnationID: request.Target.IncarnationID}
		switch current.MarkerState {
		case domain.MarkerStateAbsent:
			if digest != request.ExpectedDigest {
				return provider.ErrConfigChanged
			}
		case domain.MarkerStateValid:
			if current.Marker == nil || *current.Marker != expected || current.Ownership.Source != "adopt" ||
				!ownershipMatchesNativeImport(current.Ownership, request) {
				return provider.ErrOwnershipConflict
			}
		default:
			return provider.ErrOwnershipConflict
		}
		preWrite, err := driver.inventoryDomain(ctx, session, ref, confinementReady, request.Locations, sync.OnceValues(linkstats.ReadByName))
		if err != nil {
			return err
		}
		if current.MarkerState == domain.MarkerStateAbsent {
			_, vfServerErr := os.Stat(virtFusionServerPath(ref.UUID))
			if request.VirtFusion || vfServerErr == nil {
				if err := domain.CheckVirtFusionImportVersion(readVirtFusionVersion(virtFusionConfig)); err != nil {
					return err
				}
				if err := observeVirtFusionPolicies(&preWrite, virtFusionNFTReader(ctx)); err != nil {
					return err
				}
			}
		} else if err := verifyManagedVirtFusionPolicies(ctx, current); err != nil {
			return err
		}
		if current.MarkerState == domain.MarkerStateAbsent &&
			(preWrite.ConfigurationDigest != request.ExpectedDigest || preWrite.Autostart != request.OnBoot ||
				preWrite.ProviderDependencyDigest != request.ExpectedProviderDependencyDigest ||
				!nativeImportMappingsMatch(request, preWrite)) {
			return provider.ErrConfigChanged
		}
		ownership := nativeImportOwnership(request)
		ownership.Suspended = current.Ownership.Suspended || preWrite.Power == domain.PowerStatePaused
		active := preWrite.Power == domain.PowerStateRunning || preWrite.Power == domain.PowerStatePaused
		writeStarted = true
		if err := session.SetDomainOwnership(ref, ownership, active); err != nil {
			return err
		}
		if err := session.SetDomainAutostart(ref, false); err != nil {
			return err
		}
		observed, err := driver.inventoryDomain(ctx, session, ref, confinementReady, request.Locations, sync.OnceValues(linkstats.ReadByName))
		if err != nil {
			return err
		}
		if observed.Marker == nil || *observed.Marker != expected || observed.MarkerState != domain.MarkerStateValid ||
			observed.ProviderDependencyDigest != request.ExpectedProviderDependencyDigest ||
			!nativeImportMappingsMatch(request, observed) {
			return provider.ErrOwnershipConflict
		}
		result = nodeproto.NativeImportResult{PreviousConfigurationDigest: request.ExpectedDigest, Observation: observed}
		return nil
	})
	if err != nil {
		if writeStarted {
			err = errors.Join(provider.ErrWriteUncertain, err)
		}
		return nodeproto.NativeImportResult{}, err
	}
	if result.Validate() != nil {
		return nodeproto.NativeImportResult{}, fmt.Errorf("Native import result is invalid")
	}
	return result, nil
}

func nativeImportOwnership(request nodeproto.NativeImportRequest) ownershipXML {
	marker := ownershipXML{XMLName: xml.Name{Space: ownershipNamespace, Local: "ownership"},
		XMLNS: ownershipNamespace, ServerID: string(request.Target.ServerID),
		Generation: request.Operation.BindingGeneration, IncarnationID: request.Target.IncarnationID,
		Source: "adopt", OnBoot: formatXMLBool(request.OnBoot)}
	for _, volume := range request.Volumes {
		marker.Volumes = append(marker.Volumes, ownershipVolumeXML{VolumeID: volume.VolumeID,
			Device: volume.Device, LocationID: string(volume.Location), ObjectPath: volume.ObjectPath})
	}
	for _, nic := range request.NICs {
		marker.NICs = append(marker.NICs, ownershipNICXML{NICID: string(nic.NICID), MAC: nic.MAC,
			VirtFusionPolicyDigest: nic.VirtFusionPolicyDigest})
	}
	return marker
}

func ownershipMatchesNativeImport(ownership ownershipXML, request nodeproto.NativeImportRequest) bool {
	expected := nativeImportOwnership(request)
	return ownership.ServerID == expected.ServerID && ownership.Generation == expected.Generation &&
		ownership.IncarnationID == expected.IncarnationID && ownership.Source == expected.Source &&
		ownership.OnBoot == expected.OnBoot && slices.Equal(ownership.Volumes, expected.Volumes) &&
		slices.Equal(ownership.NICs, expected.NICs)
}

func nativeImportMappingsMatch(request nodeproto.NativeImportRequest, observed domain.NativeBackendObservation) bool {
	if len(request.Volumes) != len(observed.Disks) || len(request.NICs) != len(observed.NICs) {
		return false
	}
	disks := make(map[string]domain.NativeDiskObservation, len(observed.Disks))
	for _, disk := range observed.Disks {
		disks[disk.Device] = disk
	}
	for _, mapped := range request.Volumes {
		disk, exists := disks[mapped.Device]
		if !exists || disk.LocationID != mapped.Location || disk.ObjectPath != mapped.ObjectPath ||
			disk.VolumeID != "" && disk.VolumeID != mapped.VolumeID {
			return false
		}
	}
	interfaces := make(map[uint8]domain.NativeNICObservation, len(observed.NICs))
	for _, nic := range observed.NICs {
		interfaces[nic.DeviceIndex] = nic
	}
	for _, mapped := range request.NICs {
		nic, exists := interfaces[mapped.DeviceIndex]
		if !exists || nic.MAC != mapped.MAC || nic.VirtFusionPolicyDigest != mapped.VirtFusionPolicyDigest ||
			observed.MarkerState == domain.MarkerStateAbsent && request.VirtFusion && !slices.EqualFunc(nic.VirtFusionIPs, mapped.VirtFusionIPs, domain.VirtFusionIP.Equal) ||
			nic.NICID != "" && nic.NICID != mapped.NICID {
			return false
		}
	}
	return true
}

type nativeMetricCounter struct {
	ObservedAt     time.Time
	CPUTimeNanos   uint64
	DiskReadBytes  uint64
	DiskWriteBytes uint64
	DiskReadOps    uint64
	DiskWriteOps   uint64
	RXBytes        uint64
	TXBytes        uint64
	VCPUs          uint32
}

type nativeMetricRead struct {
	Backend nodeproto.MetricBackend
	Power   domain.PowerState
	Memory  domain.Bytes
	Disk    domain.Bytes
	Counter nativeMetricCounter
}

type hostCPUTimes struct {
	ObservedAt time.Time
	Total      uint64
	Idle       uint64
}

// Metrics derives rates from typed libvirt cumulative counters. The first
// running sample after a Daemon restart only warms the local cursor and is not
// emitted; a fabricated zero must not become an observed graph point.
func (driver *Driver) Metrics(ctx context.Context, _ nodeproto.MetricsRequest) (nodeproto.MetricsResponse, error) {
	memoryUsed, err := hostMemoryUsed()
	if err != nil {
		return nodeproto.MetricsResponse{}, err
	}
	hostCPU, err := driver.readCPU()
	if err != nil {
		return nodeproto.MetricsResponse{}, err
	}
	now := driver.now().UTC()
	hostCPU.ObservedAt = now
	var hostDisk domain.Bytes
	var reads []nativeMetricRead
	err = driver.backend.Do(ctx, func(session Session) error {
		domains, err := session.Domains()
		if err != nil {
			return err
		}
		type managedDomain struct {
			ref    DomainRef
			config domainConfig
		}
		managed := make([]managedDomain, 0, len(domains))
		refs := make([]DomainRef, 0, len(domains))
		for _, ref := range domains {
			config, err := readDomain(session, ref, false)
			if err != nil {
				return err
			}
			if config.MarkerState != domain.MarkerStateValid || config.Marker == nil {
				continue
			}
			managed = append(managed, managedDomain{ref: ref, config: config})
			refs = append(refs, ref)
		}
		runtime, err := session.DomainRuntimeStats(refs)
		if err != nil {
			return err
		}
		reads = make([]nativeMetricRead, 0, len(managed))
		for _, item := range managed {
			ref, config := item.ref, item.config
			stats, exists := runtime[ref.UUID]
			if !exists {
				continue
			}
			var disk domain.Bytes
			for _, volumeConfig := range config.Disks {
				allocated, err := nativeDiskAllocation(volumeConfig.Path)
				if err != nil {
					return provider.ErrOwnershipConflict
				}
				if ^uint64(0)-uint64(disk) < uint64(allocated) {
					return fmt.Errorf("read Native disk utilization")
				}
				disk += allocated
			}
			if ^uint64(0)-uint64(hostDisk) < uint64(disk) {
				return fmt.Errorf("read Native Host disk utilization")
			}
			hostDisk += disk
			read := nativeMetricRead{Backend: nodeproto.MetricBackend{
				Native: &domain.NativeBindingRef{DomainUUID: ref.UUID},
			}, Power: stats.Power, Disk: disk}
			if stats.Power == domain.PowerStateRunning || stats.Power == domain.PowerStatePaused {
				live, err := readDomain(session, ref, true)
				if err != nil || live.MarkerState != domain.MarkerStateValid || live.Marker == nil || *live.Marker != *config.Marker {
					return provider.ErrOwnershipConflict
				}
				if !stats.CPUAvailable || !stats.MemoryAvailable || live.VCPUsCurrent == 0 {
					return fmt.Errorf("required libvirt CPU or memory statistic is absent")
				}
				var diskReadBytes, diskWriteBytes, diskReadOps, diskWriteOps uint64
				for _, disk := range live.Disks {
					device, exists := stats.Disks[disk.Device]
					if disk.Device == "" || !exists ||
						^uint64(0)-diskReadBytes < device.ReadBytes || ^uint64(0)-diskWriteBytes < device.WriteBytes ||
						^uint64(0)-diskReadOps < device.ReadOps || ^uint64(0)-diskWriteOps < device.WriteOps {
						return fmt.Errorf("required libvirt block statistic is absent or invalid")
					}
					diskReadBytes += device.ReadBytes
					diskWriteBytes += device.WriteBytes
					diskReadOps += device.ReadOps
					diskWriteOps += device.WriteOps
				}
				var rxBytes, txBytes uint64
				for _, nic := range live.NICs {
					device, exists := stats.Interfaces[nic.Target]
					if nic.Target == "" || !exists || ^uint64(0)-rxBytes < device.RXBytes || ^uint64(0)-txBytes < device.TXBytes {
						return fmt.Errorf("required libvirt interface statistic is absent or invalid")
					}
					rxBytes += device.RXBytes
					txBytes += device.TXBytes
				}
				read.Memory = stats.MemoryUsedBytes
				read.Counter = nativeMetricCounter{ObservedAt: now, CPUTimeNanos: stats.CPUTimeNanos,
					DiskReadBytes: diskReadBytes, DiskWriteBytes: diskWriteBytes,
					DiskReadOps: diskReadOps, DiskWriteOps: diskWriteOps,
					RXBytes: rxBytes, TXBytes: txBytes, VCPUs: live.VCPUsCurrent}
			}
			reads = append(reads, read)
		}
		return nil
	})
	if err != nil {
		return nodeproto.MetricsResponse{}, fmt.Errorf("read Native metrics: %w", err)
	}

	response := nodeproto.MetricsResponse{Profile: domain.NodeProfileNativeQEMU, CapturedAt: now}
	driver.metricMu.Lock()
	defer driver.metricMu.Unlock()
	if len(reads) > 0 {
		response.Servers = make([]nodeproto.ServerMetricObservation, 0, len(reads))
	}
	seen := make(map[string]struct{}, len(reads))
	var hostRX, hostTX uint64
	for _, read := range reads {
		key := read.Backend.Native.DomainUUID
		seen[key] = struct{}{}
		values := driver.observeServerMetrics(key, read)
		if values != nil {
			hostRX = saturatingAdd(hostRX, values.RXBitsPerSecond)
			hostTX = saturatingAdd(hostTX, values.TXBitsPerSecond)
		}
		response.Servers = append(response.Servers, nodeproto.ServerMetricObservation{
			Backend: read.Backend, Power: read.Power, Values: values,
		})
	}
	for key := range driver.metrics {
		if _, exists := seen[key]; !exists {
			delete(driver.metrics, key)
		}
	}
	if previous := driver.hostCPU; previous != nil && hostCPU.Total >= previous.Total && hostCPU.Idle >= previous.Idle && hostCPU.Total > previous.Total {
		totalDelta := hostCPU.Total - previous.Total
		idleDelta := hostCPU.Idle - previous.Idle
		if idleDelta <= totalDelta {
			hostCPU := multiplyDivide(totalDelta-idleDelta, 10_000, totalDelta)
			if hostCPU > 10_000 {
				hostCPU = 10_000
			}
			host := domain.MetricValues{CPUBasisPoints: uint16(hostCPU),
				MemoryUsedBytes: memoryUsed, DiskUsedBytes: hostDisk,
				RXBitsPerSecond: hostRX, TXBitsPerSecond: hostTX}
			response.Host = &host
		}
	}
	driver.hostCPU = &hostCPU
	slices.SortFunc(response.Servers, func(left, right nodeproto.ServerMetricObservation) int {
		return strings.Compare(left.Backend.Native.DomainUUID, right.Backend.Native.DomainUUID)
	})
	if err := response.Validate(); err != nil {
		return nodeproto.MetricsResponse{}, fmt.Errorf("Native metrics violate protocol: %w", err)
	}
	return response, nil
}

// observeServerMetrics advances the counter baseline under metricMu. A first
// sample, counter reset or non-positive interval yields only a power state.
func (driver *Driver) observeServerMetrics(key string, read nativeMetricRead) *domain.MetricValues {
	values := domain.MetricValues{MemoryUsedBytes: read.Memory, DiskUsedBytes: read.Disk}
	if read.Power != domain.PowerStateRunning && read.Power != domain.PowerStatePaused {
		delete(driver.metrics, key)
		if read.Power == domain.PowerStateStopped {
			return &values
		}
		return nil
	}

	current := read.Counter
	previous, ready := driver.metrics[key]
	driver.metrics[key] = current
	elapsed := current.ObservedAt.Sub(previous.ObservedAt)
	if !ready || elapsed <= 0 || current.VCPUs == 0 ||
		current.CPUTimeNanos < previous.CPUTimeNanos || current.RXBytes < previous.RXBytes ||
		current.TXBytes < previous.TXBytes || current.DiskReadBytes < previous.DiskReadBytes ||
		current.DiskWriteBytes < previous.DiskWriteBytes || current.DiskReadOps < previous.DiskReadOps ||
		current.DiskWriteOps < previous.DiskWriteOps {
		return nil
	}
	values.CPUBasisPoints = cpuBasisPoints(current.CPUTimeNanos-previous.CPUTimeNanos, elapsed, current.VCPUs)
	values.DiskReadBytesPerSecond = counterRate(current.DiskReadBytes-previous.DiskReadBytes, elapsed, 1)
	values.DiskWriteBytesPerSecond = counterRate(current.DiskWriteBytes-previous.DiskWriteBytes, elapsed, 1)
	values.DiskReadOperationsPerSecond = counterRate(current.DiskReadOps-previous.DiskReadOps, elapsed, 1)
	values.DiskWriteOperationsPerSecond = counterRate(current.DiskWriteOps-previous.DiskWriteOps, elapsed, 1)
	values.RXBitsPerSecond = counterRate(current.RXBytes-previous.RXBytes, elapsed, 8)
	values.TXBitsPerSecond = counterRate(current.TXBytes-previous.TXBytes, elapsed, 8)
	return &values
}

func cpuBasisPoints(cpuNanos uint64, elapsed time.Duration, vcpus uint32) uint16 {
	denominator := uint64(elapsed)
	if denominator == 0 || vcpus == 0 {
		return 0
	}
	denominator = saturatingMultiply(denominator, uint64(vcpus))
	value := multiplyDivide(cpuNanos, 10_000, denominator)
	if value > 10_000 {
		value = 10_000
	}
	return uint16(value)
}

func counterRate(delta uint64, elapsed time.Duration, multiplier uint64) uint64 {
	if elapsed <= 0 {
		return 0
	}
	return multiplyDivide(delta, saturatingMultiply(multiplier, uint64(time.Second)), uint64(elapsed))
}

func multiplyDivide(value, multiplier, divisor uint64) uint64 {
	if divisor == 0 {
		return 0
	}
	high, low := bits.Mul64(value, multiplier)
	if high >= divisor {
		return ^uint64(0)
	}
	quotient, _ := bits.Div64(high, low, divisor)
	return quotient
}

func saturatingMultiply(left, right uint64) uint64 {
	if left != 0 && right > ^uint64(0)/left {
		return ^uint64(0)
	}
	return left * right
}

func saturatingAdd(left, right uint64) uint64 {
	if ^uint64(0)-left < right {
		return ^uint64(0)
	}
	return left + right
}

func (driver *Driver) StartProvision(ctx context.Context, request nodeproto.NativeProvisionRequest) (nodeproto.ProviderTask, error) {
	for _, volume := range request.DataVolumes {
		if volume.DeviceIndex != 0 {
			return nodeproto.ProviderTask{}, provider.ErrInvalidTarget
		}
	}
	return driver.startProvision(ctx, request, nil, nil)
}

func provisionSecurityModel(session Session, request nodeproto.NativeProvisionRequest) (string, error) {
	capability, err := readNativeMachineCapability(session, nativeMachineIdentity{
		Architecture: request.Architecture, Machine: request.Machine,
	})
	if err != nil || !capability.SupportsCPU(request.VCPUs, request.CPUType, request.OS.Firmware.Type) ||
		!capability.SupportsGuest(request.OS.Firmware, request.GuestAgent) ||
		!capability.SupportsQEMUDisk(request.Hardware.SystemDisk) || !capability.VNC {
		return "", provider.ErrCapabilityMissing
	}
	return nativeSecurityModel(session)
}

func provisionObjects(request nodeproto.NativeProvisionRequest, preserveData bool) ([]nodeproto.NativeProvisionVolume, error) {
	volumes := []nodeproto.NativeProvisionVolume{request.SystemVolume, request.CloudInitVolume}
	if !preserveData {
		volumes = append(volumes, request.DataVolumes...)
	}
	for _, volume := range volumes {
		extension, pattern := volume.Format, managedSystemVolumePattern
		if volume.VolumeID == request.CloudInitVolume.VolumeID {
			extension, pattern = "iso", managedSeedVolumePattern
		}
		if volume.ObjectPath != volume.VolumeID+"."+volume.OwnershipToken+"."+extension ||
			!pattern.MatchString(volume.ObjectPath) {
			return nil, provider.ErrInvalidTarget
		}
	}
	return volumes, nil
}

func (driver *Driver) startProvision(ctx context.Context, request nodeproto.NativeProvisionRequest,
	reinstall *nodeproto.ServerReinstallRequest, tpm *tpmXML) (_ nodeproto.ProviderTask, returnErr error) {
	method := nodeproto.MethodServerProvision
	if reinstall != nil {
		method = nodeproto.MethodServerReinstall
	}
	preserve := reinstall != nil && !reinstall.FormatAllDisks
	if request.Validate() != nil || request.Imported {
		return nodeproto.ProviderTask{}, provider.ErrInvalidTarget
	}
	reserved, err := provisionObjects(request, preserve)
	if err != nil {
		return nodeproto.ProviderTask{}, err
	}
	seed, err := buildCloudInitSeed(request)
	defer clear(seed)
	if err != nil || uint64(len(seed)) > uint64(request.CloudInitVolume.SizeBytes) {
		return nodeproto.ProviderTask{}, provider.ErrInvalidTarget
	}
	expected := domain.OwnershipMarker{ServerID: request.Target.ServerID,
		Generation: request.Operation.BindingGeneration, IncarnationID: request.Target.IncarnationID}
	var securityModel string
	present := false
	err = driver.backend.Do(ctx, func(session Session) error {
		securityModel, err = provisionSecurityModel(session, request)
		if err != nil {
			return err
		}
		domains, err := session.Domains()
		if err != nil {
			return err
		}
		for _, ref := range domains {
			if ref.UUID != request.Target.Native.DomainUUID {
				continue
			}
			config, err := readDomain(session, ref, false)
			if err != nil || config.MarkerState != domain.MarkerStateValid || config.Marker == nil || *config.Marker != expected {
				return provider.ErrOwnershipConflict
			}
			present = true
			return nil
		}
		return nil
	})
	if err != nil {
		return nodeproto.ProviderTask{}, err
	}
	if present {
		return nodeproto.ProviderTask{Reference: nativeTaskRef(method,
			request.Target.Native.DomainUUID), Complete: true, Succeeded: true}, nil
	}
	sourceInfo, err := driver.storage.Info(ctx, request.Source.Location, request.Source.ObjectPath)
	if err != nil || sourceInfo.Format != request.Source.Format || sourceInfo.Capacity > request.SystemVolume.SizeBytes {
		return nodeproto.ProviderTask{}, provider.ErrInvalidTarget
	}
	type stored struct {
		location nodeproto.NativeStorageTarget
		object   string
	}
	created := make([]stored, 0, 2+len(request.DataVolumes))
	cleanup := true
	defer func() {
		if !cleanup || returnErr == nil {
			return
		}
		var cleanupErr error
		for index := len(created) - 1; index >= 0; index-- {
			cleanupErr = errors.Join(cleanupErr, driver.storage.Delete(created[index].location, created[index].object))
		}
		if cleanupErr != nil {
			// Cleanup failure must not inherit a definite-rejection category:
			// the Operation still owns artifacts that require reconciliation.
			returnErr = fmt.Errorf("Native provision cleanup failed: %v; preparation: %v", cleanupErr, returnErr)
			return
		}
	}()
	for _, volume := range reserved {
		if _, infoErr := driver.storage.Info(ctx, volume.Location, volume.ObjectPath); infoErr == nil {
			if reinstall == nil {
				return nodeproto.ProviderTask{}, provider.ErrOwnershipConflict
			}
			// Replay may find a partial replacement before DefineDomain.
			if err := driver.storage.Delete(volume.Location, volume.ObjectPath); err != nil {
				return nodeproto.ProviderTask{}, err
			}
		} else if !errors.Is(infoErr, os.ErrNotExist) {
			return nodeproto.ProviderTask{}, infoErr
		}
	}
	system, err := driver.storage.Clone(ctx, request.Source.Location, request.Source.ObjectPath,
		request.Source.Format, request.SystemVolume.Location, request.SystemVolume.ObjectPath,
		request.SystemVolume.Format, request.SystemVolume.SizeBytes, 0)
	if err != nil {
		return nodeproto.ProviderTask{}, err
	}
	created = append(created, stored{request.SystemVolume.Location, request.SystemVolume.ObjectPath})
	dataPaths := make([]string, 0, len(request.DataVolumes))
	for _, volume := range request.DataVolumes {
		if preserve {
			object, err := driver.storage.Info(ctx, volume.Location, volume.ObjectPath)
			if err != nil || object.Format != volume.Format || object.Capacity != volume.SizeBytes {
				return nodeproto.ProviderTask{}, provider.ErrOwnershipConflict
			}
			dataPaths = append(dataPaths, object.Path)
			continue
		}
		object, err := driver.storage.Create(ctx, volume.Location, volume.ObjectPath, volume.Format, volume.SizeBytes)
		if err != nil {
			return nodeproto.ProviderTask{}, err
		}
		created = append(created, stored{volume.Location, volume.ObjectPath})
		dataPaths = append(dataPaths, object.Path)
	}
	seedObject, err := driver.storage.Create(ctx, request.CloudInitVolume.Location,
		request.CloudInitVolume.ObjectPath, request.CloudInitVolume.Format, request.CloudInitVolume.SizeBytes)
	if err != nil {
		return nodeproto.ProviderTask{}, err
	}
	created = append(created, stored{request.CloudInitVolume.Location, request.CloudInitVolume.ObjectPath})
	if err := driver.storage.Write(request.CloudInitVolume.Location, request.CloudInitVolume.ObjectPath,
		bytes.NewReader(seed), uint64(len(seed))); err != nil {
		return nodeproto.ProviderTask{}, err
	}
	document, err := renderProvisionDomain(request, system.Path, dataPaths, seedObject.Path, securityModel, tpm)
	if err != nil {
		return nodeproto.ProviderTask{}, provider.ErrInvalidTarget
	}
	err = driver.backend.Do(ctx, func(session Session) error {
		domains, err := session.Domains()
		if err != nil {
			return err
		}
		for _, ref := range domains {
			if ref.UUID == request.Target.Native.DomainUUID {
				return provider.ErrOwnershipConflict
			}
		}
		// Only DefineDomain can transfer ownership of these volumes to a
		// domain. Connection and inspection failures still own their cleanup.
		cleanup = false
		defined, err := session.DefineDomain(document)
		if err != nil {
			return err
		}
		if defined.UUID != request.Target.Native.DomainUUID {
			return fmt.Errorf("Native domain identity is uncertain")
		}
		// libvirt autostart runs before the Node can restore fail-closed network
		// policy. Platform onboot intent lives in ownership metadata and is
		// applied by the Node only after AppliedHostState recovery.
		if err := session.SetDomainAutostart(defined, false); err != nil {
			return err
		}
		verified, err := readDomain(session, defined, false)
		if err != nil || verified.MarkerState != domain.MarkerStateValid || verified.Marker == nil ||
			*verified.Marker != expected || !verified.Supported {
			return provider.ErrOwnershipConflict
		}
		return nil
	})
	if err != nil {
		if !cleanup {
			return nodeproto.ProviderTask{}, fmt.Errorf("Native domain definition outcome is uncertain: %v", err)
		}
		if !errors.Is(err, provider.ErrOwnershipConflict) {
			// All created volumes are tracked and no domain write occurred.
			// The deferred cleanup changes this to uncertain if removal fails.
			err = fmt.Errorf("%w: Native provision preparation: %v", provider.ErrProviderUnavailable, err)
		}
		return nodeproto.ProviderTask{}, err
	}
	return nodeproto.ProviderTask{Reference: nativeTaskRef(method,
		request.Target.Native.DomainUUID), Complete: true, Succeeded: true}, nil
}

// RecoverProvision verifies the owned domain and volumes without repeating creation.
func (driver *Driver) RecoverProvision(ctx context.Context, request nodeproto.NativeProvisionRequest) (nodeproto.ProviderTask, error) {
	if _, err := driver.FinalizeProvision(ctx, request); err != nil {
		return nodeproto.ProviderTask{}, err
	}
	return nodeproto.ProviderTask{Reference: nativeTaskRef(nodeproto.MethodServerProvision,
		request.Target.Native.DomainUUID), Complete: true, Succeeded: true}, nil
}

func (driver *Driver) FinalizeProvision(ctx context.Context, request nodeproto.NativeProvisionRequest) (nodeproto.NativeProvisionResult, error) {
	if request.ValidateIntent() != nil || request.Target.Native == nil {
		return nodeproto.NativeProvisionResult{}, provider.ErrInvalidTarget
	}
	var result nodeproto.NativeProvisionResult
	err := driver.backend.Do(ctx, func(session Session) error {
		ref, config, err := managedDomain(session, request.Target, request.Operation.BindingGeneration)
		if err != nil {
			return err
		}
		if len(config.Disks) != 1+len(request.DataVolumes) || config.Disks[0].ObjectID != request.SystemVolume.ObjectPath ||
			config.CloudInit == nil || config.CloudInit.ObjectID != request.CloudInitVolume.ObjectPath {
			return provider.ErrOwnershipConflict
		}
		dataFacts := make([]nodeproto.NativeVolumeFact, len(request.DataVolumes))
		for index, volume := range request.DataVolumes {
			if config.Disks[index+1].ObjectID != volume.ObjectPath {
				return provider.ErrOwnershipConflict
			}
			fact, err := driver.nativeVolumeFact(ctx, volume)
			if err != nil {
				return err
			}
			dataFacts[index] = fact
		}
		native := config.Spec
		if native.Name != request.Name || native.Description != request.Description ||
			!slices.Equal(native.Tags, request.Tags) || native.VCPUs != request.VCPUs ||
			native.MemoryBytes != request.MemoryBytes || native.GuestAgent != request.GuestAgent ||
			native.CPUType != request.CPUType || native.Firmware != request.OS.Firmware.Type ||
			!slices.Equal(native.BootOrder, request.BootOrder) || native.OnBoot != request.OnBoot ||
			len(config.NICs) != len(request.NICs) {
			return provider.ErrConfigChanged
		}
		for index, wanted := range request.NICs {
			current := config.NICs[index]
			if current.ID != wanted.NICID || current.MAC != wanted.MAC || current.Bridge != wanted.Bridge ||
				current.Model != "virtio" || current.Target != domain.NativeNICTarget(wanted.NICID) ||
				!sameVLAN(current.VLANID, wanted.VLANID) {
				return provider.ErrConfigChanged
			}
		}
		desired, err := request.CanonicalConfig()
		if err != nil {
			return provider.ErrInvalidTarget
		}
		if !nativeCanonicalConfigMatchesDomain(config, desired) {
			return provider.ErrConfigChanged
		}
		digest, err := configurationDigest(config)
		if err != nil {
			return err
		}
		systemFact, err := driver.nativeVolumeFact(ctx, request.SystemVolume)
		if err != nil {
			return err
		}
		cloudInitFact, err := driver.nativeVolumeFact(ctx, request.CloudInitVolume)
		if err != nil {
			return err
		}
		result = nodeproto.NativeProvisionResult{DomainUUID: ref.UUID,
			SystemVolume: systemFact, DataVolumes: dataFacts, CloudInitVolume: cloudInitFact,
			ConfigurationDigest: digest, Configuration: desired}
		return nil
	})
	if err != nil {
		return nodeproto.NativeProvisionResult{}, err
	}
	if result.Validate() != nil {
		return nodeproto.NativeProvisionResult{}, fmt.Errorf("Native provision result is invalid")
	}
	return result, nil
}

func (driver *Driver) nativeVolumeFact(ctx context.Context,
	volume nodeproto.NativeProvisionVolume) (nodeproto.NativeVolumeFact, error) {
	fact, err := driver.readNativeVolumeFact(ctx, volume.VolumeID, volume.Location, volume.ObjectPath)
	if err != nil {
		return nodeproto.NativeVolumeFact{}, err
	}
	if fact.Format != volume.Format || fact.VirtualBytes != volume.SizeBytes ||
		fact.BackingState != domain.VolumeBackingNone {
		return nodeproto.NativeVolumeFact{}, provider.ErrConfigChanged
	}
	return fact, nil
}

func (driver *Driver) readNativeVolumeFact(ctx context.Context, volumeID string,
	location nodeproto.NativeStorageTarget, objectPath string) (nodeproto.NativeVolumeFact, error) {
	stored, err := driver.storage.Info(ctx, location, objectPath)
	if err != nil {
		return nodeproto.NativeVolumeFact{}, err
	}
	return driver.volumeFactFromObject(ctx, volumeID, location, objectPath, stored)
}

func (driver *Driver) volumeFactFromObject(ctx context.Context, volumeID string,
	location nodeproto.NativeStorageTarget, objectPath string, stored nativeStorageObject) (nodeproto.NativeVolumeFact, error) {
	probe := diskProbe{storage: driver.storage}
	state, chain := probe.backingChain(ctx, location, objectPath,
		stored, []nodeproto.NativeStorageTarget{location})
	fact := nodeproto.NativeVolumeFact{VolumeID: volumeID, LocationID: location.LocationID,
		ObjectPath: objectPath, Format: stored.Format, VirtualBytes: stored.Capacity,
		AllocatedBytes: stored.Allocated, BackingState: state, BackingChain: chain,
		Bitmaps: slices.Clone(stored.Bitmaps)}
	if fact.Validate() != nil {
		return nodeproto.NativeVolumeFact{}, provider.ErrConfigChanged
	}
	return fact, nil
}

func sameVLAN(left, right *uint16) bool {
	return left == nil && right == nil || left != nil && right != nil && *left == *right
}

func (driver *Driver) Configuration(ctx context.Context, request nodeproto.NativeConfigurationGetRequest) (nodeproto.NativeConfigurationSnapshot, error) {
	if request.Validate() != nil {
		return nodeproto.NativeConfigurationSnapshot{}, provider.ErrInvalidTarget
	}
	var snapshot nodeproto.NativeConfigurationSnapshot
	err := driver.backend.Do(ctx, func(session Session) error {
		_, config, err := managedDomain(session, request.Target, request.BindingGeneration)
		if err != nil {
			return err
		}
		digest, err := configurationDigest(config)
		if err != nil || digest != request.ExpectedProviderDigest {
			if err == nil {
				return provider.ErrConfigChanged
			}
			return err
		}
		snapshot = nodeproto.NativeConfigurationSnapshot{Current: request.Expected,
			ConfigurationDigest: digest, CapturedAt: driver.now().UTC()}
		return nil
	})
	if err != nil {
		return nodeproto.NativeConfigurationSnapshot{}, err
	}
	if snapshot.Validate() != nil {
		return nodeproto.NativeConfigurationSnapshot{}, fmt.Errorf("Native configuration snapshot is invalid")
	}
	return snapshot, nil
}

// ServerAddresses reads one fixed Guest Agent command after proving the exact
// managed Native incarnation. It never accepts a caller-selected QGA command.
func (driver *Driver) ServerAddresses(ctx context.Context,
	request nodeproto.ServerAddressesRequest) (nodeproto.ServerAddressesResponse, error) {
	if request.Validate() != nil || request.Target.Native == nil {
		return nodeproto.ServerAddressesResponse{}, provider.ErrInvalidTarget
	}
	var interfaces []nodeproto.GuestNetworkInterface
	err := driver.backend.Do(ctx, func(session Session) error {
		ref, _, err := managedDomain(session, request.Target, request.BindingGeneration)
		if err != nil {
			return err
		}
		reader, ok := session.(GuestNetworkSession)
		if !ok {
			return provider.ErrCapabilityMissing
		}
		reported, err := reader.GuestNetworkInterfaces(ref)
		if err != nil {
			return err
		}
		interfaces, err = canonicalGuestNetworkInterfaces(reported)
		return err
	})
	if err != nil {
		return nodeproto.ServerAddressesResponse{}, err
	}
	response := nodeproto.ServerAddressesResponse{Target: request.Target,
		BindingGeneration: request.BindingGeneration, Source: "qemu_guest_agent",
		Interfaces: interfaces, CapturedAt: driver.now().UTC()}
	if err := response.Validate(); err != nil {
		return nodeproto.ServerAddressesResponse{}, fmt.Errorf("Native Guest Agent network response is invalid: %w", err)
	}
	return response, nil
}

func canonicalGuestNetworkInterfaces(reported []GuestNetworkInterface) ([]nodeproto.GuestNetworkInterface, error) {
	if len(reported) > 64 {
		return nil, fmt.Errorf("Native Guest Agent interface set is invalid")
	}
	interfaces := make([]nodeproto.GuestNetworkInterface, 0, len(reported))
	for _, item := range reported {
		mac := ""
		if item.MAC != "" {
			parsed, err := net.ParseMAC(item.MAC)
			if err != nil || len(parsed) != 6 {
				return nil, fmt.Errorf("Native Guest Agent MAC is invalid")
			}
			mac = net.HardwareAddr(parsed).String()
		}
		if len(item.Addresses) > 64 {
			return nil, fmt.Errorf("Native Guest Agent address set is invalid")
		}
		addresses := make([]string, 0, len(item.Addresses))
		seen := make(map[string]struct{}, len(item.Addresses))
		for _, value := range item.Addresses {
			address, err := netip.ParseAddr(value.Address)
			if err != nil || address.Zone() != "" || int(value.Prefix) > address.BitLen() ||
				(value.Family == "ipv4") != address.Is4() ||
				(value.Family != "ipv4" && value.Family != "ipv6") {
				return nil, fmt.Errorf("Native Guest Agent address is invalid")
			}
			if address.IsUnspecified() || address.IsLoopback() || address.IsMulticast() {
				continue
			}
			prefix := netip.PrefixFrom(address, int(value.Prefix)).String()
			if _, exists := seen[prefix]; exists {
				continue
			}
			seen[prefix] = struct{}{}
			addresses = append(addresses, prefix)
		}
		slices.Sort(addresses)
		interfaces = append(interfaces, nodeproto.GuestNetworkInterface{
			Name: item.Name, MAC: mac, Addresses: addresses,
		})
	}
	slices.SortFunc(interfaces, func(left, right nodeproto.GuestNetworkInterface) int {
		return strings.Compare(left.Name, right.Name)
	})
	return interfaces, nil
}

func (driver *Driver) Configure(ctx context.Context, request nodeproto.NativeConfigureRequest) (nodeproto.NativeConfigureResult, error) {
	if request.Validate() != nil {
		return nodeproto.NativeConfigureResult{}, provider.ErrInvalidTarget
	}
	wantedPlan, err := nodeproto.NativeConfigurationPlanDigest(request.Target,
		request.ExpectedConfigDigest, request.ExpectedProviderDigest, request.Current, request.Desired)
	if err != nil || wantedPlan != request.PlanDigest {
		return nodeproto.NativeConfigureResult{}, provider.ErrConfigChanged
	}
	var result nodeproto.NativeConfigureResult
	err = driver.backend.Do(ctx, func(session Session) (mutationErr error) {
		ref, config, err := managedDomain(session, request.Target, request.Operation.BindingGeneration)
		if err != nil {
			return err
		}
		power, err := session.DomainState(ref)
		if err != nil {
			return err
		}
		currentDigest, err := configurationDigest(config)
		if err != nil {
			return err
		}
		if currentDigest != request.ExpectedProviderDigest {
			return provider.ErrConfigChanged
		}
		bootChanged := !slices.Equal(request.Desired.Boot.Order, request.Current.Boot.Order)
		if bootChanged && !request.Current.CanReplaceDefinition() {
			return provider.ErrCapabilityMissing
		}
		resourcesChanged := request.Desired.Resources != request.Current.Resources
		guestAgentChanged := request.Desired.GuestAgent.Enabled != request.Current.GuestAgent.Enabled
		if (resourcesChanged && request.Current.Resources.Management.Level == domain.NativeManagementPreservedOnly) ||
			(guestAgentChanged && request.Current.GuestAgent.Management.Level == domain.NativeManagementPreservedOnly) {
			return provider.ErrCapabilityMissing
		}
		// Hardware writes target the persistent definition. Only libvirt's
		// rename API requires the existing domain to be stopped.
		if request.Desired.Name != request.Current.Name && power != domain.PowerStateStopped {
			return provider.ErrProviderBusy
		}
		var document string
		if bootChanged {
			document, err = rewriteDomainBoot(config.raw, request.Desired.Boot.Order)
			if err != nil {
				return provider.ErrInvalidTarget
			}
		}
		// After the first Provider write, only readback can establish the outcome.
		defer func() {
			if mutationErr != nil {
				mutationErr = errors.Join(provider.ErrWriteUncertain, mutationErr)
			}
		}()
		if bootChanged {
			ref, err = session.DefineDomain(document)
			if err != nil {
				return err
			}
			if ref.UUID != request.Target.Native.DomainUUID {
				return provider.ErrOwnershipConflict
			}
		}
		if resourcesChanged {
			if err := session.SetDomainResources(ref, request.Current.Resources, request.Desired.Resources); err != nil {
				return err
			}
		}
		if guestAgentChanged {
			if err := session.SetDomainGuestAgent(ref, request.Desired.GuestAgent.Enabled); err != nil {
				return err
			}
		}
		if request.Desired.Description != request.Current.Description {
			if err := session.SetDomainDescription(ref, request.Desired.Description); err != nil {
				return err
			}
		}
		if !slices.Equal(request.Desired.Tags, request.Current.Tags) ||
			request.Desired.OnBoot != request.Current.OnBoot {
			ownership := config.Ownership
			ownership.Tags = slices.Clone(request.Desired.Tags)
			ownership.OnBoot = formatXMLBool(request.Desired.OnBoot)
			if err := session.SetDomainOwnership(ref, ownership,
				power == domain.PowerStateRunning || power == domain.PowerStatePaused); err != nil {
				return err
			}
		}
		if request.Desired.Name != request.Current.Name {
			ref, err = session.RenameDomain(ref, request.Desired.Name)
			if err != nil {
				return err
			}
		}
		if err := session.SetDomainAutostart(ref, false); err != nil {
			return err
		}
		updated, err := readDomain(session, ref, false)
		if err != nil {
			return err
		}
		if !nativeCanonicalConfigMatchesDomain(updated, request.Desired) {
			return provider.ErrConfigChanged
		}
		result.ConfigurationDigest, err = configurationDigest(updated)
		return err
	})
	if err != nil {
		return nodeproto.NativeConfigureResult{}, err
	}
	if result.Validate() != nil {
		return nodeproto.NativeConfigureResult{}, fmt.Errorf("Native configuration result is invalid")
	}
	return result, nil
}

// ReconcileConfigure observes a crash-interrupted configuration write without
// replaying it. Only the exact requested Provider state is success; the exact
// pre-write revision proves that no write occurred. Every mixed or externally
// changed state remains uncertain for Manager-side review.
func (driver *Driver) ReconcileConfigure(ctx context.Context,
	request nodeproto.NativeConfigureRequest) (nodeproto.NativeConfigureResult, domain.OperationState, error) {
	if request.Validate() != nil {
		return nodeproto.NativeConfigureResult{}, domain.OperationStateUncertain, provider.ErrInvalidTarget
	}
	wantedPlan, err := nodeproto.NativeConfigurationPlanDigest(request.Target,
		request.ExpectedConfigDigest, request.ExpectedProviderDigest, request.Current, request.Desired)
	if err != nil || wantedPlan != request.PlanDigest {
		return nodeproto.NativeConfigureResult{}, domain.OperationStateUncertain, provider.ErrConfigChanged
	}
	state := domain.OperationStateUncertain
	var result nodeproto.NativeConfigureResult
	err = driver.backend.Do(ctx, func(session Session) error {
		_, config, err := managedDomain(session, request.Target, request.Operation.BindingGeneration)
		if err != nil {
			return err
		}
		digest, err := configurationDigest(config)
		if err != nil {
			return err
		}
		if nativeCanonicalConfigMatchesDomain(config, request.Desired) {
			result.ConfigurationDigest = digest
			state = domain.OperationStateSucceeded
			return nil
		}
		if digest == request.ExpectedProviderDigest {
			state = domain.OperationStateFailed
		}
		return nil
	})
	if err != nil {
		return nodeproto.NativeConfigureResult{}, domain.OperationStateUncertain, err
	}
	if state == domain.OperationStateSucceeded && result.Validate() != nil {
		return nodeproto.NativeConfigureResult{}, domain.OperationStateUncertain,
			fmt.Errorf("reconciled Native configuration result is invalid")
	}
	return result, state, nil
}

func validateNormalizationFilters(session Session, ref DomainRef, raw string, rewrites, evidence map[string]string) error {
	if len(rewrites) == 0 {
		return nil
	}
	artifacts, err := protectedProviderArtifacts(session, ref.UUID, raw)
	if err != nil {
		return err
	}
	recognized, err := nativefilter.Recognize(artifacts)
	clearProviderArtifacts(artifacts)
	if err != nil {
		return provider.ErrConfigChanged
	}
	for mac, digest := range rewrites {
		index := slices.IndexFunc(recognized, func(policy nativefilter.Recognition) bool { return policy.MAC == mac })
		if index < 0 || recognized[index].FilterRefDigest != digest || recognized[index].Policy.EvidenceDigest != evidence[mac] {
			return provider.ErrConfigChanged
		}
	}
	return nil
}

// Normalize executes only fixed, evidence-bound conversions. Provider-native
// XML remains local to this boundary. Provider-backed changes are one
// confirmed definition update at a clean-stop boundary; the exact prior
// definition is retained for immediate rollback.
func (driver *Driver) Normalize(ctx context.Context,
	request nodeproto.NativeNormalizationRequest) (_ nodeproto.NativeNormalizationResult, returnErr error) {
	if request.Validate() != nil || request.Target.Native == nil {
		return nodeproto.NativeNormalizationResult{}, provider.ErrInvalidTarget
	}
	var providerDigest string
	var providerArtifactSetDigest string
	var volumeFacts []nodeproto.NativeVolumeFact
	var ref DomainRef
	var current domainConfig
	var state domain.PowerState
	vf := request.Before.HasVirtFusionPolicies()
	var securityModel string
	nicRewrites := make(map[string]nicTargetRewrite)
	filterRewrites := make(map[string]string)
	filterEvidence := make(map[string]string)
	diskRewrites := make(map[string]diskPolicyRewrite)
	imageRewrites := make(map[string]diskImageRewrite)
	err := driver.backend.Do(ctx, func(session Session) error {
		var err error
		ref, current, err = managedDomain(session, request.Target, request.Operation.BindingGeneration)
		if err != nil {
			return err
		}
		providerDigest, err = configurationDigest(current)
		if err != nil {
			return err
		}
		if providerDigest != request.ExpectedProviderDigest {
			return provider.ErrConfigChanged
		}
		if err := verifyManagedVirtFusionPolicies(ctx, current); err != nil {
			return err
		}
		if vf {
			facts, err := driver.system()
			if err != nil {
				return err
			}
			if !facts.CgroupV2 || !facts.QEMUUserVerified || facts.PrivilegedQEMU {
				return provider.ErrCapabilityMissing
			}
			devices := current.document.Devices
			if current.HasUnknown || len(devices.Graphics) != 1 || devices.Graphics[0].Type != "vnc" ||
				len(devices.Video) != 1 || devices.Video[0].Model.Type != request.Before.Console.Video {
				return provider.ErrConfigChanged
			}
			if !current.Secure {
				if len(current.document.SecurityLabels) != 0 {
					return provider.ErrCapabilityMissing
				}
				securityModel, err = nativeSecurityModel(session)
				if err != nil {
					return err
				}
			}
		}
		volumeTargets := make(map[string]nodeproto.NativeNormalizationVolumeTarget, len(request.Volumes))
		for _, target := range request.Volumes {
			volumeTargets[target.Manifest.VolumeID] = target
		}
		for _, change := range request.Changes {
			switch change.Converter {
			case domain.NativeNormalizeConsoleProxy:
				if change.Subject != "console" || len(current.document.Devices.Graphics) != 1 ||
					current.document.Devices.Graphics[0].Type != "vnc" ||
					!graphicsLoopback(current.document.Devices.Graphics[0]) {
					return provider.ErrCapabilityMissing
				}
			case domain.NativeNormalizeStableNICTarget:
				beforeIndex := slices.IndexFunc(request.Before.NICs, func(nic domain.NativeNICAttachment) bool {
					return string(nic.NICID) == change.Subject
				})
				afterIndex := slices.IndexFunc(request.After.NICs, func(nic domain.NativeNICAttachment) bool {
					return string(nic.NICID) == change.Subject
				})
				if beforeIndex < 0 || afterIndex < 0 {
					return provider.ErrInvalidTarget
				}
				before, after := request.Before.NICs[beforeIndex], request.After.NICs[afterIndex]
				if !before.CanNormalizeStableTarget(request.Mode) || before.MAC != after.MAC ||
					after.Target != domain.NativeNICTarget(before.NICID) ||
					after.Management.Level != domain.NativeManagementCanonical {
					return provider.ErrInvalidTarget
				}
				if _, duplicate := nicRewrites[before.MAC]; duplicate {
					return provider.ErrInvalidTarget
				}
				nicRewrites[before.MAC] = nicTargetRewrite{Before: before.Target, After: after.Target}
			case domain.NativeNormalizeNICSecurity:
				beforeIndex := slices.IndexFunc(request.Before.NICs, func(nic domain.NativeNICAttachment) bool {
					return string(nic.NICID) == change.Subject
				})
				afterIndex := slices.IndexFunc(request.After.NICs, func(nic domain.NativeNICAttachment) bool {
					return string(nic.NICID) == change.Subject
				})
				evidenceIndex := slices.IndexFunc(change.Evidence, func(evidence domain.NativeNormalizationEvidence) bool {
					return evidence.Kind == domain.NativeEvidenceNICSecurity && evidence.Subject == change.Subject
				})
				if beforeIndex < 0 || afterIndex < 0 || evidenceIndex < 0 {
					return provider.ErrInvalidTarget
				}
				before, after := request.Before.NICs[beforeIndex], request.After.NICs[afterIndex]
				if before.FilterDigest == "" || after.FilterDigest != "" || before.MAC != after.MAC ||
					before.Target != after.Target || after.Management.Level != domain.NativeManagementCanonical {
					return provider.ErrInvalidTarget
				}
				if _, duplicate := filterRewrites[before.MAC]; duplicate {
					return provider.ErrInvalidTarget
				}
				filterRewrites[before.MAC] = before.FilterDigest
				filterEvidence[before.MAC] = change.Evidence[evidenceIndex].Digest
			case domain.NativeNormalizeDiskPolicy:
				beforeIndex := slices.IndexFunc(request.Before.Disks, func(disk domain.NativeDiskAttachment) bool {
					return disk.VolumeID == change.Subject
				})
				if beforeIndex < 0 || change.DiskPolicy == nil {
					return provider.ErrInvalidTarget
				}
				before := request.Before.Disks[beforeIndex]
				beforePolicy := domain.NativeDiskPolicy{Cache: before.Cache, IO: before.IO, Discard: before.Discard}
				afterPolicy := *change.DiskPolicy
				if before.Role != "system" && before.Role != "data" ||
					before.Management.Level == domain.NativeManagementPreservedOnly ||
					beforePolicy.ValidateExisting() != nil || afterPolicy.Validate() != nil || beforePolicy == afterPolicy {
					return provider.ErrInvalidTarget
				}
				if _, duplicate := diskRewrites[before.Target]; duplicate {
					return provider.ErrInvalidTarget
				}
				diskRewrites[before.Target] = diskPolicyRewrite{Before: beforePolicy, After: afterPolicy}
			case domain.NativeNormalizeImageFormat:
				beforeIndex := slices.IndexFunc(request.Before.Disks, func(disk domain.NativeDiskAttachment) bool {
					return disk.VolumeID == change.Subject
				})
				target, exists := volumeTargets[change.Subject]
				if beforeIndex < 0 || !exists || change.ImageFormat != target.Manifest.TargetFormat {
					return provider.ErrInvalidTarget
				}
				before := request.Before.Disks[beforeIndex]
				if before.Role != "system" && before.Role != "data" || before.Format != target.Manifest.SourceFormat ||
					before.Target == "" || target.Manifest.VolumeID != before.VolumeID {
					return provider.ErrInvalidTarget
				}
				if _, duplicate := imageRewrites[before.Target]; duplicate {
					return provider.ErrInvalidTarget
				}
				imageRewrites[before.Target] = diskImageRewrite{VolumeID: before.VolumeID,
					LocationID: string(target.Manifest.LocationID), BeforeObject: target.Manifest.SourceObjectPath,
					AfterObject: target.Manifest.TargetObjectPath, BeforeFormat: target.Manifest.SourceFormat,
					AfterFormat: target.Manifest.TargetFormat}
			case domain.NativeTakeoverConfiguration:
				if request.Mode != domain.NativeNormalizationTakeover || change.Subject != "server" {
					return provider.ErrInvalidTarget
				}
			default:
				return provider.ErrCapabilityMissing
			}
		}
		if err := validateNormalizationFilters(session, ref, current.raw, filterRewrites, filterEvidence); err != nil {
			return err
		}
		state, err = session.DomainState(ref)
		if err != nil {
			return err
		}
		requiresStop := request.Mode == domain.NativeNormalizationTakeover || len(nicRewrites) != 0 ||
			len(diskRewrites) != 0 || len(imageRewrites) != 0
		if requiresStop && (state != domain.PowerStateStopped ||
			request.RequiredDowntime != domain.NativeNormalizationCleanStop) ||
			!requiresStop && request.RequiredDowntime != domain.NativeNormalizationOnline ||
			len(nicRewrites) != 0 && !request.MeterBoundary {
			return provider.ErrProviderBusy
		}
		if len(nicRewrites) == 0 && len(filterRewrites) == 0 &&
			len(diskRewrites) == 0 && len(imageRewrites) == 0 {
			return nil
		}
		for _, rewrite := range nicRewrites {
			if _, err := net.InterfaceByName(rewrite.After); err == nil {
				return provider.ErrOwnershipConflict
			}
		}
		return nil
	})
	if err != nil {
		return nodeproto.NativeNormalizationResult{}, err
	}
	if len(nicRewrites)+len(filterRewrites)+len(diskRewrites)+len(imageRewrites) == 0 {
		return nodeproto.NativeNormalizationResult{PlanID: request.PlanID, PlanDigest: request.PlanDigest,
			ConfigurationDigest: providerDigest, ProviderArtifactSetDigest: providerArtifactSetDigest}, nil
	}
	// Conversion owns its staged objects until a definition may reference them.
	// It runs outside libvirt sessions so disk IO does not consume an RPC lease.
	created := make([]nodeproto.NativeNormalizationVolumeTarget, 0, len(request.Volumes))
	cleanupCreated := func() error {
		var cleanupErr error
		for index := len(created) - 1; index >= 0; index-- {
			manifest := created[index].Manifest
			if err := driver.storage.Delete(created[index].Location, manifest.TargetObjectPath); err != nil &&
				!errors.Is(err, os.ErrNotExist) {
				cleanupErr = errors.Join(cleanupErr, err)
			}
		}
		return cleanupErr
	}
	cleanupTargets := true
	defer func() {
		if returnErr == nil {
			return
		}
		if !cleanupTargets {
			returnErr = errors.Join(provider.ErrWriteUncertain, returnErr)
			return
		}
		if err := cleanupCreated(); err != nil {
			returnErr = errors.Join(provider.ErrWriteUncertain, returnErr, fmt.Errorf("clean up normalization volumes: %w", err))
		}
	}()
	for _, target := range request.Volumes {
		manifest := target.Manifest
		source, err := driver.storage.Info(ctx, target.Location, manifest.SourceObjectPath)
		if err != nil || source.Format != manifest.SourceFormat || source.Capacity != manifest.VirtualBytes ||
			source.BackingFilename != "" || len(source.Bitmaps) != 0 {
			return nodeproto.NativeNormalizationResult{}, provider.ErrConfigChanged
		}
		if _, err := driver.storage.Info(ctx, target.Location, manifest.TargetObjectPath); err == nil {
			return nodeproto.NativeNormalizationResult{}, provider.ErrOwnershipConflict
		} else if !errors.Is(err, os.ErrNotExist) {
			return nodeproto.NativeNormalizationResult{}, err
		}
		temporary := normalizationTemporaryObject(request.Operation.OperationID, manifest.VolumeID)
		if err := driver.storage.Delete(target.Location, temporary); err != nil &&
			!errors.Is(err, os.ErrNotExist) {
			return nodeproto.NativeNormalizationResult{}, err
		}
		if _, err := driver.storage.Convert(ctx, target.Location, manifest.SourceObjectPath,
			manifest.SourceFormat, temporary, manifest.TargetObjectPath, manifest.TargetFormat,
			manifest.VirtualBytes); err != nil {
			// Convert may have published its target before a final fsync or
			// read failed. Reconciliation owns that ambiguous target.
			return nodeproto.NativeNormalizationResult{}, errors.Join(provider.ErrWriteUncertain, err)
		}
		created = append(created, target)
		path, err := driver.storage.Path(target.Location, manifest.TargetObjectPath)
		if err != nil {
			return nodeproto.NativeNormalizationResult{}, err
		}
		beforePath, err := driver.storage.Path(target.Location, manifest.SourceObjectPath)
		if err != nil {
			return nodeproto.NativeNormalizationResult{}, err
		}
		for diskTarget, rewrite := range imageRewrites {
			if rewrite.VolumeID == manifest.VolumeID {
				rewrite.BeforePath, rewrite.AfterPath = beforePath, path
				imageRewrites[diskTarget] = rewrite
			}
		}
	}
	updated := current.raw
	liveInterfaces := make(map[string]nicInterfaceRewrite)
	if len(filterRewrites) != 0 {
		updated, liveInterfaces, err = rewriteDomainNICFilters(updated, filterRewrites)
		if err != nil {
			return nodeproto.NativeNormalizationResult{}, provider.ErrConfigChanged
		}
	}
	if len(nicRewrites) != 0 {
		localizeVNC := vf && !graphicsLoopback(current.document.Devices.Graphics[0])
		updated, err = rewriteDomainDevices(updated, nicRewrites, localizeVNC, securityModel)
		if err != nil {
			return nodeproto.NativeNormalizationResult{}, provider.ErrConfigChanged
		}
	}
	if len(diskRewrites) != 0 {
		updated, err = rewriteDomainDiskPolicies(updated, diskRewrites)
		if err != nil {
			return nodeproto.NativeNormalizationResult{}, provider.ErrConfigChanged
		}
	}
	if len(imageRewrites) != 0 {
		updated, err = rewriteDomainDiskImages(updated, imageRewrites)
		if err != nil {
			return nodeproto.NativeNormalizationResult{}, provider.ErrConfigChanged
		}
	}
	// Fresh readback owns any subsequent cleanup decision, including a failed
	// DefineDomain whose response may have been lost after applying the XML.
	cleanupTargets = len(created) == 0
	err = driver.backend.Do(ctx, func(session Session) error {
		confirmedRef, confirmed, err := managedDomain(session, request.Target, request.Operation.BindingGeneration)
		if err != nil {
			return err
		}
		digest, err := configurationDigest(confirmed)
		if err != nil || digest != request.ExpectedProviderDigest {
			return errors.Join(provider.ErrConfigChanged, err)
		}
		cleanupTargets = true
		power, err := session.DomainState(confirmedRef)
		if err != nil {
			return err
		}
		if power != state {
			return provider.ErrProviderBusy
		}
		if err := validateNormalizationFilters(session, confirmedRef, confirmed.raw, filterRewrites, filterEvidence); err != nil {
			return err
		}
		if err := verifyManagedVirtFusionPolicies(ctx, confirmed); err != nil {
			return err
		}
		cleanupTargets = false
		updatedRef, err := session.DefineDomain(updated)
		if err != nil {
			return err
		}
		liveApplied := make([]string, 0, len(liveInterfaces))
		rollback := func(cause error) error {
			var rollbackErr error
			if updater, ok := session.(DomainInterfaceUpdateSession); ok {
				for index := len(liveApplied) - 1; index >= 0; index-- {
					if err := updater.UpdateDomainInterfaceLive(updatedRef,
						liveInterfaces[liveApplied[index]].Before); err != nil {
						rollbackErr = errors.Join(rollbackErr, err)
					}
				}
			}
			if _, err := session.DefineDomain(current.raw); err != nil {
				rollbackErr = errors.Join(rollbackErr, err)
			}
			if rollbackErr != nil {
				return fmt.Errorf("normalize Native configuration: %v; restore prior state: %w", cause, rollbackErr)
			}
			restored, err := readDomain(session, ref, false)
			if err != nil {
				return errors.Join(cause, err)
			}
			digest, err := configurationDigest(restored)
			if err != nil || digest != request.ExpectedProviderDigest {
				return errors.Join(cause, provider.ErrConfigChanged, err)
			}
			cleanupTargets = true
			return cause
		}
		if updatedRef.UUID != ref.UUID {
			return rollback(provider.ErrOwnershipConflict)
		}
		var beforeRuntime DomainRuntimeStats
		live := state == domain.PowerStateRunning || state == domain.PowerStatePaused
		if len(liveInterfaces) != 0 && live {
			updater, ok := session.(DomainInterfaceUpdateSession)
			if !ok {
				return rollback(provider.ErrCapabilityMissing)
			}
			stats, err := session.DomainRuntimeStats([]DomainRef{ref})
			var exists bool
			beforeRuntime, exists = stats[ref.UUID]
			if err != nil || !exists {
				return rollback(provider.ErrCapabilityMissing)
			}
			macs := make([]string, 0, len(liveInterfaces))
			for mac := range liveInterfaces {
				macs = append(macs, mac)
			}
			slices.Sort(macs)
			for _, mac := range macs {
				if err := updater.UpdateDomainInterfaceLive(updatedRef, liveInterfaces[mac].After); err != nil {
					return rollback(err)
				}
				liveApplied = append(liveApplied, mac)
			}
		}
		observed, err := readDomain(session, updatedRef, false)
		if err != nil {
			return rollback(err)
		}
		if vf && !observed.nativeConsoleAndIsolation(request.After.Console.Video) {
			return rollback(provider.ErrConfigChanged)
		}
		for mac, rewrite := range nicRewrites {
			index := slices.IndexFunc(observed.ObservedNICs, func(nic observedDomainNIC) bool {
				return nic.MAC == mac
			})
			if index < 0 || observed.ObservedNICs[index].Target != rewrite.After || slices.ContainsFunc(observed.Ownership.NICs, func(nic ownershipNICXML) bool { return nic.MAC == mac && nic.VirtFusionPolicyDigest != "" }) {
				return rollback(provider.ErrConfigChanged)
			}
		}
		for mac := range filterRewrites {
			index := slices.IndexFunc(observed.ObservedNICs, func(nic observedDomainNIC) bool {
				return nic.MAC == mac
			})
			if index < 0 || observed.ObservedNICs[index].Filter {
				return rollback(provider.ErrConfigChanged)
			}
		}
		if len(liveInterfaces) != 0 && live {
			liveConfig, err := readDomain(session, updatedRef, true)
			if err != nil {
				return rollback(err)
			}
			stats, err := session.DomainRuntimeStats([]DomainRef{updatedRef})
			afterRuntime, exists := stats[updatedRef.UUID]
			if err != nil || !exists {
				return rollback(provider.ErrConfigChanged)
			}
			for mac := range filterRewrites {
				beforeIndex := slices.IndexFunc(current.ObservedNICs, func(nic observedDomainNIC) bool { return nic.MAC == mac })
				afterIndex := slices.IndexFunc(liveConfig.ObservedNICs, func(nic observedDomainNIC) bool { return nic.MAC == mac })
				if beforeIndex < 0 || afterIndex < 0 || liveConfig.ObservedNICs[afterIndex].Filter ||
					current.ObservedNICs[beforeIndex].Target != liveConfig.ObservedNICs[afterIndex].Target ||
					!runtimeInterfaceCountersContinuous(beforeRuntime, afterRuntime,
						current.ObservedNICs[beforeIndex].Target) {
					return rollback(provider.ErrConfigChanged)
				}
			}
		}
		for target, rewrite := range diskRewrites {
			index := slices.IndexFunc(observed.ObservedDisks, func(disk observedDomainDisk) bool {
				return disk.Device == "disk" && disk.Target == target
			})
			if index < 0 || observed.ObservedDisks[index].Cache != rewrite.After.Cache ||
				observed.ObservedDisks[index].IO != rewrite.After.IO ||
				observed.ObservedDisks[index].Discard != rewrite.After.Discard {
				return rollback(provider.ErrConfigChanged)
			}
		}
		for target, rewrite := range imageRewrites {
			index := slices.IndexFunc(observed.ObservedDisks, func(disk observedDomainDisk) bool {
				return disk.Device == "disk" && disk.Target == target
			})
			if index < 0 || observed.ObservedDisks[index].ObjectID != rewrite.AfterObject ||
				observed.ObservedDisks[index].Format != rewrite.AfterFormat ||
				observed.ObservedDisks[index].Path != rewrite.AfterPath {
				return rollback(provider.ErrConfigChanged)
			}
		}
		providerDigest, err = configurationDigest(observed)
		if err != nil || providerDigest == request.ExpectedProviderDigest {
			if err == nil {
				err = provider.ErrConfigChanged
			}
			return rollback(err)
		}
		providerArtifactSetDigest, err = normalizationProviderArtifactDigest(session,
			updatedRef, observed, request, providerDigest)
		if err != nil {
			return rollback(err)
		}
		return nil
	})
	if err != nil {
		return nodeproto.NativeNormalizationResult{}, err
	}
	volumeFacts = make([]nodeproto.NativeVolumeFact, 0, len(request.Volumes))
	for _, target := range request.Volumes {
		manifest := target.Manifest
		fact, err := driver.readNativeVolumeFact(ctx, manifest.VolumeID, target.Location,
			manifest.TargetObjectPath)
		if err != nil || fact.Format != manifest.TargetFormat || fact.VirtualBytes != manifest.VirtualBytes ||
			fact.BackingState != domain.VolumeBackingNone || len(fact.Bitmaps) != 0 {
			return nodeproto.NativeNormalizationResult{}, errors.Join(provider.ErrConfigChanged, err)
		}
		volumeFacts = append(volumeFacts, fact)
	}
	for _, target := range request.Volumes {
		if err := driver.storage.Delete(target.Location, target.Manifest.SourceObjectPath); err != nil &&
			!errors.Is(err, os.ErrNotExist) {
			return nodeproto.NativeNormalizationResult{}, err
		}
	}
	return nodeproto.NativeNormalizationResult{PlanID: request.PlanID,
		PlanDigest: request.PlanDigest, ConfigurationDigest: providerDigest,
		ProviderArtifactSetDigest: providerArtifactSetDigest, Volumes: volumeFacts}, nil
}

func normalizationProviderArtifactDigest(session Session, ref DomainRef, config domainConfig,
	request nodeproto.NativeNormalizationRequest, providerDigest string) (string, error) {
	if request.After.Unknown == nil {
		return "", nil
	}
	if providerDigest == request.ExpectedProviderDigest {
		return request.After.Unknown.ArtifactSetDigest, nil
	}
	artifacts, err := protectedProviderArtifacts(session, ref.UUID, config.raw)
	if err != nil {
		return "", err
	}
	defer clearProviderArtifacts(artifacts)
	return artifacts.Digest, nil
}

func runtimeInterfaceCountersContinuous(before, after DomainRuntimeStats, target string) bool {
	left, leftOK := before.Interfaces[target]
	right, rightOK := after.Interfaces[target]
	return target != "" && leftOK && rightOK && right.RXBytes >= left.RXBytes && right.TXBytes >= left.TXBytes
}

// ReconcileNormalize classifies the exact persistent definition without
// replaying a crash-interrupted rewrite. All planned targets at their new
// names is success; all at their old names proves no Provider write; a mixed
// definition remains uncertain for explicit drift handling.
func (driver *Driver) ReconcileNormalize(ctx context.Context,
	request nodeproto.NativeNormalizationRequest) (nodeproto.NativeNormalizationResult, domain.OperationState, error) {
	if request.Validate() != nil {
		return nodeproto.NativeNormalizationResult{}, domain.OperationStateUncertain, provider.ErrInvalidTarget
	}
	state := domain.OperationStateUncertain
	var result nodeproto.NativeNormalizationResult
	err := driver.backend.Do(ctx, func(session Session) error {
		ref, current, err := managedDomain(session, request.Target, request.Operation.BindingGeneration)
		if err != nil {
			return err
		}
		digest, err := configurationDigest(current)
		if err != nil {
			return err
		}
		plannedCount, beforeCount, afterCount := 0, 0, 0
		for _, change := range request.Changes {
			switch change.Converter {
			case domain.NativeNormalizeConsoleProxy:
				continue
			case domain.NativeTakeoverConfiguration:
				continue
			case domain.NativeNormalizeStableNICTarget:
				plannedCount++
				beforeIndex := slices.IndexFunc(request.Before.NICs, func(nic domain.NativeNICAttachment) bool {
					return string(nic.NICID) == change.Subject
				})
				if beforeIndex < 0 {
					return provider.ErrInvalidTarget
				}
				planned := request.Before.NICs[beforeIndex]
				index := slices.IndexFunc(current.ObservedNICs, func(nic observedDomainNIC) bool {
					return nic.MAC == planned.MAC
				})
				if index < 0 {
					return nil
				}
				switch current.ObservedNICs[index].Target {
				case planned.Target:
					beforeCount++
				case domain.NativeNICTarget(planned.NICID):
					afterCount++
				default:
					return nil
				}
			case domain.NativeNormalizeNICSecurity:
				plannedCount++
				beforeIndex := slices.IndexFunc(request.Before.NICs, func(nic domain.NativeNICAttachment) bool {
					return string(nic.NICID) == change.Subject
				})
				if beforeIndex < 0 || request.Before.NICs[beforeIndex].FilterDigest == "" {
					return provider.ErrInvalidTarget
				}
				planned := request.Before.NICs[beforeIndex]
				index := slices.IndexFunc(current.ObservedNICs, func(nic observedDomainNIC) bool {
					return nic.MAC == planned.MAC
				})
				if index < 0 {
					return nil
				}
				switch current.ObservedNICs[index].FilterDigest {
				case planned.FilterDigest:
					beforeCount++
				case "":
					power, err := session.DomainState(ref)
					if err != nil {
						return err
					}
					if power == domain.PowerStateRunning || power == domain.PowerStatePaused {
						live, err := readDomain(session, ref, true)
						if err != nil {
							return err
						}
						liveIndex := slices.IndexFunc(live.ObservedNICs, func(nic observedDomainNIC) bool {
							return nic.MAC == planned.MAC
						})
						if liveIndex < 0 || live.ObservedNICs[liveIndex].Filter {
							return nil
						}
					}
					afterCount++
				default:
					return nil
				}
			case domain.NativeNormalizeDiskPolicy:
				plannedCount++
				beforeIndex := slices.IndexFunc(request.Before.Disks, func(disk domain.NativeDiskAttachment) bool {
					return disk.VolumeID == change.Subject
				})
				if beforeIndex < 0 || change.DiskPolicy == nil {
					return provider.ErrInvalidTarget
				}
				before := request.Before.Disks[beforeIndex]
				index := slices.IndexFunc(current.ObservedDisks, func(disk observedDomainDisk) bool {
					return disk.Device == "disk" && disk.Target == before.Target
				})
				if index < 0 {
					return nil
				}
				observed := domain.NativeDiskPolicy{Cache: current.ObservedDisks[index].Cache,
					IO: current.ObservedDisks[index].IO, Discard: current.ObservedDisks[index].Discard}
				beforePolicy := domain.NativeDiskPolicy{Cache: before.Cache, IO: before.IO, Discard: before.Discard}
				afterPolicy := *change.DiskPolicy
				switch observed {
				case beforePolicy:
					beforeCount++
				case afterPolicy:
					afterCount++
				default:
					return nil
				}
			case domain.NativeNormalizeImageFormat:
				plannedCount++
				beforeIndex := slices.IndexFunc(request.Before.Disks, func(disk domain.NativeDiskAttachment) bool {
					return disk.VolumeID == change.Subject
				})
				volumeIndex := slices.IndexFunc(request.Volumes, func(target nodeproto.NativeNormalizationVolumeTarget) bool {
					return target.Manifest.VolumeID == change.Subject
				})
				if beforeIndex < 0 || volumeIndex < 0 {
					return provider.ErrInvalidTarget
				}
				before, target := request.Before.Disks[beforeIndex], request.Volumes[volumeIndex]
				index := slices.IndexFunc(current.ObservedDisks, func(disk observedDomainDisk) bool {
					return disk.Device == "disk" && disk.Target == before.Target
				})
				if index < 0 {
					return nil
				}
				observed := current.ObservedDisks[index]
				switch {
				case observed.ObjectID == target.Manifest.SourceObjectPath &&
					observed.Format == target.Manifest.SourceFormat:
					path, err := driver.storage.Path(target.Location, target.Manifest.SourceObjectPath)
					if err != nil || observed.Path != path {
						return nil
					}
					beforeCount++
				case observed.ObjectID == target.Manifest.TargetObjectPath &&
					observed.Format == target.Manifest.TargetFormat:
					path, err := driver.storage.Path(target.Location, target.Manifest.TargetObjectPath)
					if err != nil || observed.Path != path {
						return nil
					}
					afterCount++
				default:
					return nil
				}
			default:
				return provider.ErrInvalidTarget
			}
		}
		providerChanges := beforeCount + afterCount
		if providerChanges != plannedCount {
			return nil
		}
		switch {
		case providerChanges == 0 && digest == request.ExpectedProviderDigest:
			state = domain.OperationStateSucceeded
			result = nodeproto.NativeNormalizationResult{PlanID: request.PlanID,
				PlanDigest: request.PlanDigest, ConfigurationDigest: digest}
		case afterCount == providerChanges && beforeCount == 0 && digest != request.ExpectedProviderDigest:
			state = domain.OperationStateSucceeded
			result = nodeproto.NativeNormalizationResult{PlanID: request.PlanID,
				PlanDigest: request.PlanDigest, ConfigurationDigest: digest}
		case beforeCount == providerChanges && afterCount == 0 && digest == request.ExpectedProviderDigest:
			state = domain.OperationStateFailed
		}
		if state == domain.OperationStateSucceeded {
			if request.Before.HasVirtFusionPolicies() && !current.nativeConsoleAndIsolation(request.After.Console.Video) {
				state = domain.OperationStateUncertain
				return nil
			}
			result.ProviderArtifactSetDigest, err = normalizationProviderArtifactDigest(session,
				ref, current, request, digest)
			if err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return nodeproto.NativeNormalizationResult{}, domain.OperationStateUncertain, err
	}
	if state == domain.OperationStateSucceeded || state == domain.OperationStateFailed {
		result.Volumes, err = driver.reconcileNormalizationVolumes(ctx, request, state == domain.OperationStateSucceeded)
		if err != nil {
			return nodeproto.NativeNormalizationResult{}, domain.OperationStateUncertain, err
		}
	}
	return result, state, nil
}

func normalizationTemporaryObject(operationID domain.OperationID, volumeID string) string {
	digest := sha256.Sum256([]byte(string(operationID) + "\x00" + volumeID))
	return ".virtoka-normalize-" + hex.EncodeToString(digest[:])
}

func (driver *Driver) reconcileNormalizationVolumes(ctx context.Context,
	request nodeproto.NativeNormalizationRequest, applied bool) ([]nodeproto.NativeVolumeFact, error) {
	if len(request.Volumes) == 0 {
		return nil, nil
	}
	facts := make([]nodeproto.NativeVolumeFact, 0, len(request.Volumes))
	for _, target := range request.Volumes {
		manifest := target.Manifest
		temporary := normalizationTemporaryObject(request.Operation.OperationID, manifest.VolumeID)
		if err := driver.storage.Delete(target.Location, temporary); err != nil && !errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
		if !applied {
			source, err := driver.storage.Info(ctx, target.Location, manifest.SourceObjectPath)
			if err != nil || source.Format != manifest.SourceFormat || source.Capacity != manifest.VirtualBytes ||
				source.BackingFilename != "" || len(source.Bitmaps) != 0 {
				return nil, provider.ErrConfigChanged
			}
			converted, err := driver.storage.Info(ctx, target.Location, manifest.TargetObjectPath)
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			if err != nil || converted.Format != manifest.TargetFormat ||
				converted.Capacity != manifest.VirtualBytes || converted.BackingFilename != "" ||
				len(converted.Bitmaps) != 0 {
				return nil, provider.ErrConfigChanged
			}
			if err := driver.storage.Compare(ctx, target.Location, manifest.SourceObjectPath,
				manifest.SourceFormat, manifest.TargetObjectPath, manifest.TargetFormat); err != nil {
				return nil, err
			}
			if err := driver.storage.Delete(target.Location, manifest.TargetObjectPath); err != nil &&
				!errors.Is(err, os.ErrNotExist) {
				return nil, err
			}
			continue
		}
		converted, err := driver.storage.Info(ctx, target.Location, manifest.TargetObjectPath)
		if err != nil || converted.Format != manifest.TargetFormat || converted.Capacity != manifest.VirtualBytes ||
			converted.BackingFilename != "" || len(converted.Bitmaps) != 0 {
			return nil, provider.ErrConfigChanged
		}
		if source, err := driver.storage.Info(ctx, target.Location, manifest.SourceObjectPath); err == nil {
			if source.Format != manifest.SourceFormat || source.Capacity != manifest.VirtualBytes ||
				source.BackingFilename != "" || len(source.Bitmaps) != 0 {
				return nil, provider.ErrConfigChanged
			}
			if err := driver.storage.Compare(ctx, target.Location, manifest.SourceObjectPath,
				manifest.SourceFormat, manifest.TargetObjectPath, manifest.TargetFormat); err != nil {
				return nil, err
			}
			if err := driver.storage.Delete(target.Location, manifest.SourceObjectPath); err != nil &&
				!errors.Is(err, os.ErrNotExist) {
				return nil, err
			}
		} else if !errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
		fact, err := driver.readNativeVolumeFact(ctx, manifest.VolumeID, target.Location,
			manifest.TargetObjectPath)
		if err != nil || fact.Format != manifest.TargetFormat || fact.VirtualBytes != manifest.VirtualBytes ||
			fact.BackingState != domain.VolumeBackingNone || len(fact.Bitmaps) != 0 {
			return nil, provider.ErrConfigChanged
		}
		facts = append(facts, fact)
	}
	return facts, nil
}

// GrowVolume expands an attached disk and returns its verified size and attachment.
func (driver *Driver) GrowVolume(ctx context.Context, request nodeproto.ServerVolumeGrowRequest) (nodeproto.ServerVolumeGrowResult, error) {
	if request.Validate() != nil || request.Target.Native == nil {
		return nodeproto.ServerVolumeGrowResult{}, provider.ErrInvalidTarget
	}
	if err := driver.backend.Do(ctx, func(session Session) error {
		_, err := driver.nativeVolumeConfig(session, request)
		return err
	}); err != nil {
		return nodeproto.ServerVolumeGrowResult{}, err
	}
	info, err := driver.storage.Info(ctx, *request.NativeLocation, request.ObjectID)
	if err != nil || info.Capacity != request.CurrentSize && info.Capacity != request.RequestedSize {
		return nodeproto.ServerVolumeGrowResult{}, provider.ErrConfigChanged
	}
	if info.Capacity == request.CurrentSize {
		if err := driver.storage.Resize(ctx, *request.NativeLocation, request.ObjectID, info.Format, request.RequestedSize); err != nil {
			return nodeproto.ServerVolumeGrowResult{}, fmt.Errorf("%w: resize Native Volume: %w", provider.ErrWriteUncertain, err)
		}
	}
	result, state, err := driver.ReconcileVolumeGrow(ctx, request)
	if err != nil {
		return nodeproto.ServerVolumeGrowResult{}, fmt.Errorf("%w: read resized Native Volume: %w", provider.ErrWriteUncertain, err)
	}
	if state != domain.OperationStateSucceeded {
		return nodeproto.ServerVolumeGrowResult{}, fmt.Errorf("%w: resized Native Volume has unexpected capacity", provider.ErrWriteUncertain)
	}
	return result, nil
}

// ReconcileVolumeGrow only observes the exact object after a Daemon crash. It
// never replays the resize: requested means applied, current means not applied,
// and every other capacity is uncertain.
func (driver *Driver) ReconcileVolumeGrow(ctx context.Context,
	request nodeproto.ServerVolumeGrowRequest) (nodeproto.ServerVolumeGrowResult, domain.OperationState, error) {
	if request.Validate() != nil || request.Target.Native == nil {
		return nodeproto.ServerVolumeGrowResult{}, domain.OperationStateUncertain, provider.ErrInvalidTarget
	}
	var result nodeproto.ServerVolumeGrowResult
	state := domain.OperationStateUncertain
	err := driver.backend.Do(ctx, func(session Session) error {
		config, err := driver.nativeVolumeConfig(session, request)
		if err != nil {
			return err
		}
		stored, err := driver.storage.Info(ctx, *request.NativeLocation, request.ObjectID)
		if err != nil {
			return err
		}
		switch stored.Capacity {
		case request.RequestedSize:
			digest, err := configurationDigest(config)
			if err != nil {
				return err
			}
			fact, err := driver.volumeFactFromObject(ctx, request.VolumeID, *request.NativeLocation, request.ObjectID, stored)
			if err != nil {
				return err
			}
			result = nodeproto.ServerVolumeGrowResult{VolumeID: request.VolumeID, ObjectID: request.ObjectID,
				SizeBytes: fact.VirtualBytes, NativeObject: &fact, ConfigurationDigest: digest}
			state = domain.OperationStateSucceeded
		case request.CurrentSize:
			state = domain.OperationStateFailed
		default:
			state = domain.OperationStateUncertain
		}
		return nil
	})
	return result, state, err
}

func (driver *Driver) nativeVolumeConfig(session Session,
	request nodeproto.ServerVolumeGrowRequest) (domainConfig, error) {
	_, config, err := managedDomain(session, request.Target, request.Operation.BindingGeneration)
	if err != nil {
		return domainConfig{}, err
	}
	var disk *domainDisk
	for index := range config.Disks {
		if config.Disks[index].ObjectID == request.ObjectID {
			disk = &config.Disks[index]
			break
		}
	}
	if disk == nil {
		return domainConfig{}, provider.ErrOwnershipConflict
	}
	path, err := driver.storage.Path(*request.NativeLocation, request.ObjectID)
	if err != nil || path != disk.Path {
		return domainConfig{}, provider.ErrOwnershipConflict
	}
	return config, nil
}

// MountMedia attaches one immutable ISO copy to a stopped domain. Repeating
// the exact intent is idempotent after a lost response.
func (driver *Driver) MountMedia(ctx context.Context, request nodeproto.NativeMediaMountRequest) (nodeproto.NativeMediaResult, error) {
	if request.Validate() != nil {
		return nodeproto.NativeMediaResult{}, provider.ErrInvalidTarget
	}
	return driver.changeMedia(ctx, request.Target, request.Operation.BindingGeneration,
		request.Source.AssignmentID, request.Slot, request.Source.ObjectID, &request.Source,
		request.Attachment, request.ExpectedProviderDigest)
}

// EjectMedia removes only the exact object fixed in the Operation intent.
func (driver *Driver) EjectMedia(ctx context.Context, request nodeproto.NativeMediaEjectRequest) (nodeproto.NativeMediaResult, error) {
	if request.Validate() != nil {
		return nodeproto.NativeMediaResult{}, provider.ErrInvalidTarget
	}
	return driver.changeMedia(ctx, request.Target, request.Operation.BindingGeneration,
		request.AssignmentID, request.Slot, request.ObjectID, nil,
		request.Attachment, request.ExpectedProviderDigest)
}

// ReconcileMediaMount observes a crash-interrupted mount without replaying it.
func (driver *Driver) ReconcileMediaMount(ctx context.Context, request nodeproto.NativeMediaMountRequest) (nodeproto.NativeMediaResult, domain.OperationState, error) {
	if request.Validate() != nil {
		return nodeproto.NativeMediaResult{}, domain.OperationStateUncertain, provider.ErrInvalidTarget
	}
	return driver.reconcileMedia(ctx, request.Target, request.Operation.BindingGeneration,
		request.Source.AssignmentID, request.Slot, request.Source.ObjectID,
		request.Attachment, request.ExpectedProviderDigest, true)
}

// ReconcileMediaEject observes a crash-interrupted eject without replaying it.
func (driver *Driver) ReconcileMediaEject(ctx context.Context, request nodeproto.NativeMediaEjectRequest) (nodeproto.NativeMediaResult, domain.OperationState, error) {
	if request.Validate() != nil {
		return nodeproto.NativeMediaResult{}, domain.OperationStateUncertain, provider.ErrInvalidTarget
	}
	return driver.reconcileMedia(ctx, request.Target, request.Operation.BindingGeneration,
		request.AssignmentID, request.Slot, request.ObjectID,
		request.Attachment, request.ExpectedProviderDigest, false)
}

func (driver *Driver) reconcileMedia(ctx context.Context, target nodeproto.ServerTarget, generation uint64,
	assignmentID string, slot uint8, objectID string, attachment domain.NativeMediaAttachment,
	expectedProviderDigest string, wantedMounted bool) (nodeproto.NativeMediaResult, domain.OperationState, error) {
	var result nodeproto.NativeMediaResult
	state := domain.OperationStateUncertain
	err := driver.backend.Do(ctx, func(session Session) error {
		_, config, err := managedDomain(session, target, generation)
		if err != nil {
			return err
		}
		digest, err := configurationDigest(config)
		if err != nil {
			return err
		}
		current, present := nativeRuntimeMediaAttachment(config, attachment)
		switch {
		case wantedMounted && present && digest != expectedProviderDigest:
			state = domain.OperationStateSucceeded
		case wantedMounted && !present && digest == expectedProviderDigest:
			state = domain.OperationStateFailed
		case !wantedMounted && !present && digest != expectedProviderDigest:
			state = domain.OperationStateSucceeded
		case !wantedMounted && present && digest == expectedProviderDigest:
			state = domain.OperationStateFailed
		default:
			state = domain.OperationStateUncertain
		}
		if state == domain.OperationStateSucceeded {
			result = nodeproto.NativeMediaResult{AssignmentID: assignmentID, Slot: slot,
				Mounted: wantedMounted, ConfigurationDigest: digest}
			if wantedMounted {
				result.ObjectID = objectID
				result.NativeAttachment = &current
			}
		}
		return nil
	})
	return result, state, err
}

func (driver *Driver) changeMedia(ctx context.Context, target nodeproto.ServerTarget, generation uint64,
	assignmentID string, slot uint8, objectID string, source *nodeproto.NativeMediaSource,
	attachment domain.NativeMediaAttachment, expectedProviderDigest string) (nodeproto.NativeMediaResult, error) {
	var result nodeproto.NativeMediaResult
	mount := source != nil
	inspect := func(session Session) (DomainRef, domainConfig, error) {
		ref, config, err := managedDomain(session, target, generation)
		if err != nil {
			return ref, config, err
		}
		providerDigest, err := configurationDigest(config)
		if err != nil || providerDigest != expectedProviderDigest {
			return ref, config, provider.ErrConfigChanged
		}
		current, present := nativeRuntimeMediaAttachment(config, attachment)
		if mount && present || !mount && !present {
			result = nodeproto.NativeMediaResult{AssignmentID: assignmentID, Slot: slot,
				ObjectID: objectID, Mounted: mount, ConfigurationDigest: providerDigest}
			if mount {
				result.NativeAttachment = &current
			}
			if !mount {
				result.ObjectID = ""
			}
			return ref, config, nil
		}
		if mount && nativeMediaTargetOccupied(config, attachment.Device) {
			return ref, config, provider.ErrOwnershipConflict
		}
		power, err := session.DomainState(ref)
		if err != nil {
			return ref, config, err
		}
		if power != domain.PowerStateStopped {
			return ref, config, provider.ErrProviderBusy
		}
		return ref, config, nil
	}
	path := ""
	if mount {
		if err := driver.backend.Do(ctx, func(session Session) error {
			_, _, err := inspect(session)
			return err
		}); err != nil {
			return nodeproto.NativeMediaResult{}, err
		}
		// ISO validation can outlive a control session. Recheck the target in a
		// fresh session before attaching; an already mounted ISO needs no read.
		if result.AssignmentID == "" {
			var err error
			path, err = driver.storage.Path(source.Location, source.ObjectID)
			if err != nil {
				return nodeproto.NativeMediaResult{}, err
			}
			digest, size, err := driver.digest(ctx, path)
			if err != nil || digest != source.Digest || size != source.SizeBytes {
				return nodeproto.NativeMediaResult{}, provider.ErrOwnershipConflict
			}
			readOnly, err := regularFileReadOnly(path)
			if err != nil || !readOnly {
				return nodeproto.NativeMediaResult{}, provider.ErrOwnershipConflict
			}
		}
	}
	if result.AssignmentID != "" {
		return result, nil
	}
	err := driver.backend.Do(ctx, func(session Session) error {
		ref, config, err := inspect(session)
		if err != nil || result.AssignmentID != "" {
			return err
		}
		var deviceXML string
		if mount {
			deviceXML, err = renderRuntimeMediaXML(attachment, path)
			if err == nil {
				err = session.AttachDomainDisk(ref, deviceXML, false)
			}
		} else {
			deviceXML, err = existingRuntimeMediaXML(config, attachment)
			if err == nil {
				err = session.DetachDomainDisk(ref, deviceXML, false)
			}
		}
		if err != nil {
			return fmt.Errorf("Native media update outcome is uncertain")
		}
		updated, err := readDomain(session, ref, false)
		if err != nil {
			return fmt.Errorf("Native media update readback is uncertain")
		}
		observedAttachment, verified := nativeRuntimeMediaAttachment(updated, attachment)
		if verified != mount {
			return fmt.Errorf("Native media update state is uncertain")
		}
		digest, err := configurationDigest(updated)
		if err != nil {
			return err
		}
		result = nodeproto.NativeMediaResult{AssignmentID: assignmentID, Slot: slot,
			ObjectID: objectID, Mounted: mount, ConfigurationDigest: digest}
		if mount {
			result.NativeAttachment = &observedAttachment
		}
		if !mount {
			result.ObjectID = ""
		}
		return nil
	})
	if err != nil {
		return nodeproto.NativeMediaResult{}, err
	}
	if result.Validate() != nil {
		return nodeproto.NativeMediaResult{}, fmt.Errorf("Native media result is invalid")
	}
	return result, nil
}

func nativeRuntimeMediaAttachment(config domainConfig,
	wanted domain.NativeMediaAttachment) (domain.NativeMediaAttachment, bool) {
	for _, media := range config.ObservedDisks {
		if media.Device != "cdrom" || media.Target != wanted.Device || media.Bus != wanted.Bus ||
			media.SourceKind != wanted.SourceKind || media.ObjectID != wanted.ObjectPath ||
			media.Format != wanted.Format || !media.ReadOnly ||
			wanted.Address != "" && media.Address != wanted.Address {
			continue
		}
		wanted.Address = media.Address
		return wanted, true
	}
	return domain.NativeMediaAttachment{}, false
}

func nativeMediaTargetOccupied(config domainConfig, device string) bool {
	for _, disk := range config.ObservedDisks {
		if disk.Target == device {
			return true
		}
	}
	return false
}

// ResetPassword prepares the managed initialization image and applies the same
// password through the typed Guest Agent API when the guest is running.
func (driver *Driver) ResetPassword(ctx context.Context, request nodeproto.PasswordResetRequest) (nodeproto.PasswordResetResult, error) {
	var result nodeproto.PasswordResetResult
	if request.Validate() != nil || request.Target.Native == nil {
		return result, provider.ErrInvalidTarget
	}
	err := driver.backend.Do(ctx, func(session Session) error {
		ref, config, err := managedDomain(session, request.Target, request.Operation.BindingGeneration)
		if err != nil {
			return err
		}
		power, err := session.DomainState(ref)
		if err != nil {
			return err
		}
		if power != domain.PowerStateRunning && power != domain.PowerStateStopped {
			return provider.ErrConfigChanged
		}
		if request.NativeSeed != nil {
			if err := driver.preparePasswordSeed(config, request); err != nil {
				if !errors.Is(err, provider.ErrCapabilityMissing) {
					return err
				}
			} else {
				result.Application = "next_boot"
			}
		}
		if power == domain.PowerStateStopped {
			if result.Application == "next_boot" {
				return nil
			}
			return provider.ErrConfigChanged
		}
		if err := session.SetUserPassword(ref, request.Username, string(request.Password), request.Crypted); err != nil {
			if result.Application == "next_boot" {
				return nil
			}
			return err
		}
		result.Application = "online"
		return nil
	})
	return result, err
}

// StartLifecycle applies a managed power action and confirms shutdown before success.
func (driver *Driver) StartLifecycle(ctx context.Context, method nodeproto.Method, target nodeproto.ServerTarget, generation uint64) (nodeproto.ProviderTask, error) {
	task, err := driver.startLifecycle(ctx, method, target, generation, false)
	if err == nil && method == nodeproto.MethodServerShutdown {
		wait, cancel := context.WithTimeout(ctx, 2*time.Minute)
		err = driver.waitStopped(wait, target, generation)
		cancel()
	}
	if err != nil {
		return nodeproto.ProviderTask{}, err
	}
	return task, nil
}

// SuspendAndStop persists the billing suspension marker before turning off the VM.
func (driver *Driver) SuspendAndStop(ctx context.Context, target nodeproto.ServerTarget, generation uint64) (nodeproto.ProviderTask, error) {
	return driver.startLifecycle(ctx, nodeproto.MethodServerSuspend, target, generation, true)
}

func (driver *Driver) startLifecycle(ctx context.Context, method nodeproto.Method, target nodeproto.ServerTarget, generation uint64, stopOnSuspend bool) (nodeproto.ProviderTask, error) {
	if target.Validate() != nil || target.Native == nil || generation == 0 {
		return nodeproto.ProviderTask{}, provider.ErrInvalidTarget
	}
	do := driver.backend.Do
	if method == nodeproto.MethodServerShutdown || method == nodeproto.MethodServerPowerOff || stopOnSuspend {
		do = driver.shutdownCall
	}
	err := do(ctx, func(session Session) error {
		ref, config, err := managedDomain(session, target, generation)
		if err != nil {
			return err
		}
		power, err := session.DomainState(ref)
		if err != nil {
			return err
		}
		switch method {
		case nodeproto.MethodServerSuspend:
			if power != domain.PowerStateRunning && power != domain.PowerStatePaused && !(stopOnSuspend && power == domain.PowerStateStopped) {
				return provider.ErrConfigChanged
			}
			pause, ok := session.(DomainPauseSession)
			if !ok && !stopOnSuspend {
				return provider.ErrCapabilityMissing
			}
			config.Ownership.Suspended = true
			if err := session.SetDomainAutostart(ref, false); err != nil {
				return err
			}
			if err := session.SetDomainOwnership(ref, config.Ownership, power != domain.PowerStateStopped); err != nil {
				return err
			}
			if stopOnSuspend {
				if power == domain.PowerStateStopped {
					return nil
				}
				return session.PowerOffDomain(ref)
			}
			if power == domain.PowerStatePaused {
				return nil
			}
			return pause.SuspendDomain(ref)
		case nodeproto.MethodServerUnsuspend:
			if power != domain.PowerStateRunning && power != domain.PowerStateStopped && power != domain.PowerStatePaused {
				return provider.ErrConfigChanged
			}
			if power == domain.PowerStatePaused {
				if err := verifyManagedVirtFusionPolicies(ctx, config); err != nil {
					return err
				}
			}
			config.Ownership.Suspended = false
			if err := session.SetDomainOwnership(ref, config.Ownership, power != domain.PowerStateStopped); err != nil {
				return err
			}
			if power == domain.PowerStateRunning || power == domain.PowerStateStopped {
				return nil
			}
			pause, ok := session.(DomainPauseSession)
			if !ok {
				return provider.ErrCapabilityMissing
			}
			return pause.ResumeDomain(ref)
		case nodeproto.MethodServerStart:
			if err := verifyManagedVirtFusionPolicies(ctx, config); err != nil {
				return err
			}
			if power == domain.PowerStateRunning {
				return nil
			}
			if power == domain.PowerStatePaused {
				pause, ok := session.(DomainPauseSession)
				if !ok {
					return provider.ErrCapabilityMissing
				}
				return pause.ResumeDomain(ref)
			}
			if power != domain.PowerStateStopped {
				return provider.ErrProviderBusy
			}
			return session.StartDomain(ref)
		case nodeproto.MethodServerShutdown:
			if power == domain.PowerStateStopped {
				return nil
			}
			return session.ShutdownDomain(ref)
		case nodeproto.MethodServerPowerOff:
			if power == domain.PowerStateStopped {
				return nil
			}
			return session.PowerOffDomain(ref)
		case nodeproto.MethodServerReboot:
			if power != domain.PowerStateRunning {
				return provider.ErrProviderBusy
			}
			return session.ShutdownDomain(ref)
		case nodeproto.MethodServerDestroy:
			return provider.ErrCapabilityMissing
		default:
			return provider.ErrCapabilityMissing
		}
	})
	if err == nil && method == nodeproto.MethodServerReboot {
		err = driver.finishRestart(ctx, target, generation)
	}
	if err != nil {
		return nodeproto.ProviderTask{}, err
	}
	return nodeproto.ProviderTask{Reference: nativeTaskRef(method, target.Native.DomainUUID),
		Complete: true, Succeeded: true}, nil
}

// StartLifecycleWithPolicy starts or reboots one managed domain only after the
// complete Host policy has been committed. It then waits for this domain's
// stable tap targets and attaches traffic control; attachment failure powers
// the domain off instead of leaving a partially protected guest running.
func (driver *Driver) StartLifecycleWithPolicy(ctx context.Context, method nodeproto.Method,
	target nodeproto.ServerTarget, generation uint64,
	policies []domain.EffectiveNICPolicy) (nodeproto.ProviderTask, error) {
	if target.Validate() != nil || target.Native == nil || generation == 0 ||
		(method != nodeproto.MethodServerStart && method != nodeproto.MethodServerReboot) || len(policies) == 0 ||
		driver.hostKernel == nil {
		return nodeproto.ProviderTask{}, provider.ErrInvalidTarget
	}
	byTarget := make(map[string]domain.EffectiveNICPolicy, len(policies))
	for _, policy := range policies {
		if policy.NICID == "" || policy.Generation == 0 || !domain.ValidNativeNICTarget(policy.Target) ||
			policy.MAC == "" || policy.InputDigest == "" || policy.NFTablesDigest == "" || policy.TCDigest == "" {
			return nodeproto.ProviderTask{}, provider.ErrInvalidTarget
		}
		if _, duplicate := byTarget[policy.Target]; duplicate {
			return nodeproto.ProviderTask{}, provider.ErrInvalidTarget
		}
		byTarget[policy.Target] = policy
	}
	var attached []domain.EffectiveNICPolicy
	var started DomainRef
	err := driver.backend.Do(ctx, func(session Session) error {
		ref, config, err := managedDomain(session, target, generation)
		if err != nil {
			return err
		}
		started = ref
		attached = make([]domain.EffectiveNICPolicy, 0, len(config.NICs))
		for _, nic := range config.NICs {
			policy, exists := byTarget[nic.Target]
			if !exists || policy.NICID != nic.ID || policy.MAC != nic.MAC {
				return provider.ErrConfigChanged
			}
			attached = append(attached, policy)
		}
		if len(attached) == 0 {
			return provider.ErrConfigChanged
		}
		power, err := session.DomainState(ref)
		if err != nil {
			return err
		}
		switch method {
		case nodeproto.MethodServerStart:
			if err := verifyManagedVirtFusionPolicies(ctx, config); err != nil {
				return err
			}
			if power == domain.PowerStateRunning {
				return nil
			}
			if power == domain.PowerStatePaused {
				pause, ok := session.(DomainPauseSession)
				if !ok {
					return provider.ErrCapabilityMissing
				}
				return pause.ResumeDomain(ref)
			}
			if power != domain.PowerStateStopped {
				return provider.ErrProviderBusy
			}
			return session.StartDomain(ref)
		case nodeproto.MethodServerReboot:
			if power != domain.PowerStateRunning {
				return provider.ErrProviderBusy
			}
			return session.ShutdownDomain(ref)
		default:
			return provider.ErrCapabilityMissing
		}
	})
	if err == nil && method == nodeproto.MethodServerReboot {
		err = driver.finishRestart(ctx, target, generation)
	}
	if err != nil {
		return nodeproto.ProviderTask{}, err
	}
	attachContext, cancel := context.WithTimeout(ctx, 15*time.Second)
	err = driver.hostKernel.AttachNICPolicies(attachContext, attached)
	cancel()
	if err != nil {
		powerOffErr := driver.stopUnprotectedDomain(ctx, started,
			domain.OwnershipMarker{ServerID: target.ServerID, Generation: generation, IncarnationID: target.IncarnationID})
		if powerOffErr != nil {
			return nodeproto.ProviderTask{}, fmt.Errorf("attach Native NIC policy: %v; power off outcome: %w", err, powerOffErr)
		}
		return nodeproto.ProviderTask{}, fmt.Errorf("attach Native NIC policy: %w", err)
	}
	return nodeproto.ProviderTask{Reference: nativeTaskRef(method, target.Native.DomainUUID),
		Complete: true, Succeeded: true}, nil
}

// StartDestroy removes one exact Native incarnation and only the platform
// Volume objects supplied from the central Volume table. A libvirt disk path
// is evidence to compare, never the authority from which a deletion root is
// derived.
func (driver *Driver) StartDestroy(ctx context.Context, target nodeproto.ServerTarget, generation uint64,
	volumes []nodeproto.NativeManagedVolumeTarget) (nodeproto.ProviderTask, error) {
	if target.Validate() != nil || target.Native == nil || generation == 0 ||
		nodeproto.ValidateNativeManagedVolumes(volumes) != nil {
		return nodeproto.ProviderTask{}, provider.ErrInvalidTarget
	}
	started := false
	err := driver.backend.Do(ctx, func(session Session) error {
		ref, config, err := managedDomain(session, target, generation)
		if err != nil {
			return err
		}
		if err := driver.verifyManagedVolumeSet(ctx, config, volumes); err != nil {
			return err
		}
		power, err := session.DomainState(ref)
		if err != nil {
			return err
		}
		// Storage errors after undefine can carry the same code as a preflight rejection.
		started = true
		if power != domain.PowerStateStopped {
			if err := session.PowerOffDomain(ref); err != nil {
				return err
			}
		}
		if err := session.UndefineDomain(ref); err != nil {
			return err
		}
		return driver.deleteManagedVolumes(volumes)
	})
	if err != nil {
		if started {
			err = errors.Join(provider.ErrWriteUncertain, err)
		}
		return nodeproto.ProviderTask{}, err
	}
	return nodeproto.ProviderTask{Reference: nativeTaskRef(nodeproto.MethodServerDestroy,
		target.Native.DomainUUID), Complete: true, Succeeded: true}, nil
}

func (driver *Driver) verifyManagedVolumeSet(ctx context.Context, config domainConfig,
	volumes []nodeproto.NativeManagedVolumeTarget) error {
	attached := make(map[string]domainDisk, len(config.Disks)+1)
	for _, disk := range config.Disks {
		attached[disk.Path] = disk
	}
	if config.CloudInit != nil {
		attached[config.CloudInit.Path] = *config.CloudInit
	}
	for _, volume := range volumes {
		object, err := driver.storage.Info(ctx, volume.Location, volume.ObjectPath)
		if err != nil || object.Format != volume.Format {
			return provider.ErrOwnershipConflict
		}
		disk, isAttached := attached[object.Path]
		if !config.ownsVolume(volume, disk.Device) {
			return provider.ErrOwnershipConflict
		}
		if !isAttached {
			if volume.Role != "data" {
				return provider.ErrOwnershipConflict
			}
			continue
		}
		if disk.ObjectID != volume.ObjectPath || disk.Format != volume.Format {
			return provider.ErrOwnershipConflict
		}
		delete(attached, object.Path)
	}
	if len(attached) != 0 {
		return provider.ErrOwnershipConflict
	}
	return nil
}

// Imported files have no generated ownership token in their name. The
// domain metadata must bind their original path to this exact volume.
func (config domainConfig) ownsVolume(volume nodeproto.NativeManagedVolumeTarget, device string) bool {
	if volume.Validate() == nil {
		return true
	}
	return slices.ContainsFunc(config.Ownership.Volumes, func(mapped ownershipVolumeXML) bool {
		return mapped.VolumeID == volume.VolumeID && mapped.LocationID == string(volume.Location.LocationID) &&
			mapped.ObjectPath == volume.ObjectPath && (device == "" || mapped.Device == device)
	})
}

func (driver *Driver) deleteManagedVolumes(volumes []nodeproto.NativeManagedVolumeTarget) error {
	for _, volume := range volumes {
		if err := driver.storage.Delete(volume.Location, volume.ObjectPath); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("Native Volume deletion outcome is uncertain: %w", err)
		}
	}
	return nil
}

func (driver *Driver) TaskStatus(ctx context.Context, reference string) (nodeproto.ProviderTask, error) {
	if !strings.HasPrefix(reference, "native:") || len(reference) > 160 || strings.ContainsAny(reference, "\x00\r\n") {
		return nodeproto.ProviderTask{}, provider.ErrInvalidTarget
	}
	backupPrefix := "native:" + string(nodeproto.MethodBackupCreate) + ":"
	if strings.HasPrefix(reference, backupPrefix) {
		uuid := strings.TrimPrefix(reference, backupPrefix)
		if _, err := parseUUID(uuid); err != nil {
			return nodeproto.ProviderTask{}, provider.ErrInvalidTarget
		}
		var state BackupJobState
		err := driver.backend.Do(ctx, func(session Session) error {
			ref, err := session.DomainByUUID(uuid)
			if err != nil {
				return err
			}
			state, err = session.DomainBackupState(ref)
			return err
		})
		if err != nil {
			return nodeproto.ProviderTask{}, err
		}
		task := nodeproto.ProviderTask{Reference: reference}
		switch state {
		case BackupJobRunning:
			return task, nil
		case BackupJobSucceeded:
			task.Complete, task.Succeeded = true, true
			return task, nil
		case BackupJobFailed:
			task.Complete, task.ErrorCode = true, "provider_task_failed"
			return task, nil
		default:
			return nodeproto.ProviderTask{}, fmt.Errorf("Native Backup task is absent")
		}
	}
	return nodeproto.ProviderTask{Reference: reference, Complete: true, Succeeded: true}, nil
}

func (*Driver) CancelTask(context.Context, string) error {
	return provider.ErrCapabilityMissing
}

func (driver *Driver) MapMeter(ctx context.Context, request nodeproto.MeterMapRequest) (nodeproto.MeterMapping, error) {
	if request.Validate() != nil || request.Target.Native == nil {
		return nodeproto.MeterMapping{}, provider.ErrInvalidTarget
	}
	var response nodeproto.MeterMapping
	err := driver.backend.Do(ctx, func(session Session) error {
		ref, _, err := managedDomain(session, request.Target, request.BindingGeneration)
		if err != nil {
			return err
		}
		power, err := session.DomainState(ref)
		if err != nil {
			return err
		}
		response.Running = power == domain.PowerStateRunning || request.IncludePaused && power == domain.PowerStatePaused
		if !response.Running {
			return nil
		}
		liveXML, err := session.DomainLiveXML(ref)
		if err != nil {
			return err
		}
		live, err := parseDomain(liveXML)
		if err != nil {
			return err
		}
		for _, wanted := range request.NICs {
			var actual *domainNIC
			for index := range live.NICs {
				if live.NICs[index].MAC == wanted.MAC {
					actual = &live.NICs[index]
					break
				}
			}
			if actual == nil || actual.Target == "" {
				return provider.ErrOwnershipConflict
			}
			snapshot, err := linkstats.Read(actual.Target)
			if err != nil {
				return fmt.Errorf("read Native Meter interface %q: %w", actual.Target, err)
			}
			if !validNativeMeterSnapshot(snapshot) {
				return fmt.Errorf("Native Meter interface is not calibrated")
			}
			response.Links = append(response.Links, nodeproto.MeterLink{
				NICID: wanted.NICID, DeviceIndex: wanted.DeviceIndex, NetworkNS: "root",
				InterfaceIndex: snapshot.Index, NICMAC: wanted.MAC,
				InterfaceMAC: snapshot.LinkMAC, DiagnosticName: snapshot.Name,
				CounterMap: "host_rx_server_egress", CalibrationID: domain.MeterCalibrationNativeQEMUTapBridge,
				IngressBytes: domain.Bytes(snapshot.TXBytes),
				EgressBytes:  domain.Bytes(snapshot.RXBytes), ObservedAt: snapshot.ObservedAt,
				MonotonicNanos: snapshot.MonotonicNanos,
			})
		}
		return nil
	})
	if err != nil {
		return nodeproto.MeterMapping{}, err
	}
	return response, nil
}

func (driver *Driver) probe(ctx context.Context) (nativeProbe, error) {
	facts, err := driver.system()
	if err != nil {
		return nativeProbe{}, err
	}
	var probe nativeProbe
	err = driver.backend.Do(ctx, func(session Session) error {
		var err error
		probe, err = probeSession(session, facts)
		return err
	})
	return probe, err
}

type nativeProbe struct {
	system         systemFacts
	libvirtVersion uint64
	qemuVersion    uint64
	securityDriver string
	hostCPU        domain.NativeHostCPU
	machines       []domain.NativeMachineCapability
	migration      domain.NativeMigrationCapability
}

func nativeSecurityModel(session Session) (string, error) {
	capabilities, err := session.Capabilities()
	if err != nil {
		return "", err
	}
	model, _, _, _, err := parseConnectCapabilities(capabilities)
	if err != nil {
		return "", err
	}
	if model == "none" {
		return "", provider.ErrCapabilityMissing
	}
	return model, nil
}

func probeSession(session Session, facts systemFacts) (nativeProbe, error) {
	libVersion, qemuVersion, err := session.Versions()
	if err != nil || libVersion == 0 || qemuVersion == 0 {
		return nativeProbe{}, fmt.Errorf("Native libvirt versions are unavailable")
	}
	memoryKiB, _, err := session.NodeInfo()
	if err != nil || memoryKiB > ^uint64(0)/(1<<10) || domain.Bytes(memoryKiB*(1<<10)) < facts.MemoryUsed {
		return nativeProbe{}, fmt.Errorf("Native Host capacity is unavailable")
	}
	capabilities, err := session.Capabilities()
	if err != nil {
		return nativeProbe{}, fmt.Errorf("Native libvirt capabilities are unavailable")
	}
	capabilityFacts, err := readNativeHostCapabilities(session, capabilities)
	if err != nil {
		return nativeProbe{}, err
	}
	return nativeProbe{system: facts, libvirtVersion: libVersion, qemuVersion: qemuVersion,
		securityDriver: capabilityFacts.SecurityDriver, hostCPU: capabilityFacts.HostCPU,
		machines:  capabilityFacts.Machines,
		migration: capabilityFacts.Migration}, nil
}

func (driver *Driver) inventoryDomain(ctx context.Context, session Session, ref DomainRef, confinementReady bool,
	locations []nodeproto.NativeStorageTarget, readLinks func() (map[string]linkstats.Snapshot, error)) (domain.NativeBackendObservation, error) {
	config, err := readDomain(session, ref, false)
	if err != nil {
		return domain.NativeBackendObservation{}, err
	}
	power, err := session.DomainState(ref)
	if err != nil {
		return domain.NativeBackendObservation{}, err
	}
	autostart, err := session.DomainAutostart(ref)
	if err != nil {
		return domain.NativeBackendObservation{}, err
	}
	// Unclaimed domains keep reporting the libvirt fact. Managed domains use
	// the platform intent stored in ownership metadata; libvirt autostart must
	// remain disabled so policy recovery always precedes VM startup.
	onBoot := autostart
	if config.MarkerState == domain.MarkerStateValid {
		onBoot = config.Spec.OnBoot
		if autostart && config.Ownership.Source != "adopt" {
			config.Supported = false
		}
	}
	digest, err := configurationDigest(config)
	if err != nil {
		return domain.NativeBackendObservation{}, err
	}
	artifacts, err := protectedProviderArtifacts(session, ref.UUID, config.raw)
	if err != nil {
		return domain.NativeBackendObservation{}, err
	}
	defer clearProviderArtifacts(artifacts)
	dependencyDigest, err := nodeproto.NativeProviderDependencySetDigest(artifacts.Artifacts)
	if err != nil {
		return domain.NativeBackendObservation{}, err
	}
	observed := domain.NativeBackendObservation{DomainUUID: ref.UUID, Name: config.Spec.Name, Title: config.Title,
		Description: config.Spec.Description, Tags: slices.Clone(config.Spec.Tags), Power: power,
		Suspended: config.Ownership.Suspended,
		VCPUs:     config.Spec.VCPUs, MemoryBytes: config.Spec.MemoryBytes,
		Autostart: onBoot, ConsoleAvailable: config.Console, ConfigurationSupported: config.Supported,
		UnknownProviderConfig: config.HasUnknown,
		SourceExpression:      domain.NativeSourceExpressionObservation{State: domain.NativeSourceExpressionUnavailable},
		Marker:                config.Marker, MarkerState: config.MarkerState, ConfigurationDigest: digest,
		ArtifactSetDigest: artifacts.Digest, ProviderDependencyDigest: dependencyDigest}
	probe := diskProbe{storage: driver.storage, objects: make(map[diskObject]nativeStorageObject)}
	if power == domain.PowerStateRunning || power == domain.PowerStatePaused {
		live, err := readDomain(session, ref, true)
		if err != nil {
			return domain.NativeBackendObservation{}, err
		}
		observed.LiveConfigurationDigest, err = configurationDigest(live)
		if err != nil {
			return domain.NativeBackendObservation{}, err
		}
		liveDisks, liveMedia := probe.observe(ctx, live.ObservedDisks, locations,
			config.Ownership.Volumes)
		observed.Live = &domain.NativeLiveConfigObservation{
			Observed: observeNativeConfig(live, confinementReady),
			Disks:    liveDisks,
			Media:    liveMedia,
			NICs:     observeNativeNICs(live.ObservedNICs, config.Ownership.NICs),
		}
	}
	observed.Observed = observeNativeConfig(config, confinementReady)
	observed.Disks, observed.Media = probe.observe(ctx, config.ObservedDisks, locations, config.Ownership.Volumes)
	observed.NICs = observeNativeNICs(config.ObservedNICs, config.Ownership.NICs)
	observeNativeMeterPoints(power, observed.NICs, observed.Live, readLinks)
	if config.MarkerState == domain.MarkerStateValid && config.Ownership.Source == "adopt" &&
		!adoptedOwnershipMatches(config.Ownership, observed.Disks, observed.NICs) {
		observed.Marker = nil
		observed.MarkerState = domain.MarkerStateConflict
	}
	for _, disk := range observed.Disks {
		if disk.Management.Level == domain.NativeManagementPreservedOnly {
			observed.Observed.Security.ArtifactOnly = true
		}
	}
	for _, media := range observed.Media {
		if media.Management.Level == domain.NativeManagementPreservedOnly {
			observed.Observed.Security.ArtifactOnly = true
		}
	}
	for _, nic := range observed.NICs {
		if nic.Management.Level == domain.NativeManagementPreservedOnly {
			observed.Observed.Security.ArtifactOnly = true
		}
	}
	if observed.Observed.Security.ArtifactOnly {
		observed.Observed.Security.Management = domain.NativeManagement{
			Level: domain.NativeManagementPreservedOnly, Reason: "protected_provider_artifact"}
	}
	return observed, nil
}

func observeNativeMeterPoints(power domain.PowerState,
	nics []domain.NativeNICObservation, live *domain.NativeLiveConfigObservation, readLinks func() (map[string]linkstats.Snapshot, error)) {
	if power != domain.PowerStateRunning && power != domain.PowerStatePaused {
		return
	}
	for index := range nics {
		if nics[index].SourceKind != "bridge" {
			continue
		}
		liveIndex := -1
		if live != nil {
			liveIndex = slices.IndexFunc(live.NICs, func(candidate domain.NativeNICObservation) bool {
				return candidate.MAC == nics[index].MAC
			})
		}
		meter := domain.NativeMeterPointObservation{State: domain.NativeMeterPointBlocked,
			Reason: "meter_point_unavailable"}
		if liveIndex >= 0 && live.NICs[liveIndex].SourceKind == "bridge" && live.NICs[liveIndex].Target != "" {
			links, err := readLinks()
			snapshot := links[live.NICs[liveIndex].Target]
			if err == nil && validNativeMeterSnapshot(snapshot) {
				meter = domain.NativeMeterPointObservation{State: domain.NativeMeterPointReady,
					CalibrationID: domain.MeterCalibrationNativeQEMUTapBridge}
			}
			live.NICs[liveIndex].Meter = meter
		}
		nics[index].Meter = meter
	}
}

func validNativeMeterSnapshot(snapshot linkstats.Snapshot) bool {
	mac, err := net.ParseMAC(snapshot.LinkMAC)
	return err == nil && len(mac) == 6 &&
		linkstats.ValidateMeterPoint(snapshot,
			string(domain.MeterCalibrationNativeQEMUTapBridge)) == nil
}

func adoptedOwnershipMatches(ownership ownershipXML, disks []domain.NativeDiskObservation,
	nics []domain.NativeNICObservation) bool {
	// Adoption mappings prove the identities present at takeover. They are not
	// a mutable inventory: later platform-owned disks and NICs identify
	// themselves by serial/alias, and a deliberate detach may remove an
	// original mapping. Reject reuse or mutation of an original identity, but
	// do not require the takeover set to remain the complete device set.
	for _, mapped := range ownership.Volumes {
		for _, disk := range disks {
			if disk.VolumeID != mapped.VolumeID && disk.Device != mapped.Device {
				continue
			}
			if disk.VolumeID != mapped.VolumeID || disk.Device != mapped.Device ||
				string(disk.LocationID) != mapped.LocationID || disk.ObjectPath != mapped.ObjectPath {
				return false
			}
		}
	}
	for _, mapped := range ownership.NICs {
		for _, nic := range nics {
			if nic.NICID != domain.NICID(mapped.NICID) && nic.MAC != mapped.MAC {
				continue
			}
			if nic.NICID != domain.NICID(mapped.NICID) || nic.MAC != mapped.MAC {
				return false
			}
		}
	}
	return true
}

func managedDomain(session Session, target nodeproto.ServerTarget, generation uint64) (DomainRef, domainConfig, error) {
	if target.Validate() != nil || target.Native == nil {
		return DomainRef{}, domainConfig{}, provider.ErrInvalidTarget
	}
	ref, err := session.DomainByUUID(target.Native.DomainUUID)
	if err != nil {
		return DomainRef{}, domainConfig{}, err
	}
	if ref.UUID != target.Native.DomainUUID {
		return DomainRef{}, domainConfig{}, provider.ErrInvalidTarget
	}
	config, err := readDomain(session, ref, false)
	if err != nil {
		return DomainRef{}, domainConfig{}, err
	}
	expectedGeneration := generation
	if expectedGeneration == 0 && config.Marker != nil {
		expectedGeneration = config.Marker.Generation
	}
	expected := domain.OwnershipMarker{ServerID: target.ServerID, Generation: expectedGeneration,
		IncarnationID: target.IncarnationID}
	if config.MarkerState != domain.MarkerStateValid || config.Marker == nil || *config.Marker != expected {
		return DomainRef{}, domainConfig{}, provider.ErrOwnershipConflict
	}
	return ref, config, nil
}

func readDomain(session Session, ref DomainRef, live bool) (domainConfig, error) {
	var document string
	var err error
	if live {
		document, err = session.DomainLiveXML(ref)
	} else {
		document, err = session.DomainXML(ref)
	}
	if err != nil {
		return domainConfig{}, err
	}
	config, err := parseDomain(document)
	if err != nil || config.UUID != ref.UUID {
		return domainConfig{}, fmt.Errorf("Native domain configuration is invalid")
	}
	return config, nil
}

func nativeTaskRef(method nodeproto.Method, uuid string) string {
	return "native:" + string(method) + ":" + uuid
}

func versionString(value uint64) string {
	return strconv.FormatUint(value/1_000_000, 10) + "." +
		strconv.FormatUint(value/1_000%1_000, 10) + "." + strconv.FormatUint(value%1_000, 10)
}

type systemFacts struct {
	HostIdentity     string
	BootID           string
	MemoryUsed       domain.Bytes
	ZFSARC           *domain.ZFSARC
	UptimeSeconds    uint64
	OperatingSystem  domain.NativeHostOS
	KVMAvailable     bool
	CgroupV2         bool
	QEMUUser         string
	QEMUUserVerified bool
	PrivilegedQEMU   bool
	TimeSynchronized bool
}

func readNativeMachineID() (string, error) {
	machineID, err := readLine("/etc/machine-id", 128)
	if err != nil || !machineIDPattern.MatchString(machineID) {
		return "", fmt.Errorf("Native Host machine identity is invalid")
	}
	return machineID, nil
}

func readSystemFacts() (systemFacts, error) {
	machineID, err := readNativeMachineID()
	if err != nil {
		return systemFacts{}, err
	}
	bootID, err := readLine("/proc/sys/kernel/random/boot_id", 128)
	if err != nil {
		return systemFacts{}, fmt.Errorf("Native Host boot identity is unavailable")
	}
	memoryUsed, err := hostMemoryUsed()
	if err != nil {
		return systemFacts{}, err
	}
	uptime, err := readUptime()
	if err != nil {
		return systemFacts{}, err
	}
	qemuPolicy, err := readQEMURuntimePolicy("/etc/libvirt/qemu.conf", "/proc", lookupQEMUUser)
	if err != nil {
		return systemFacts{}, err
	}
	synchronized, err := clockSynchronized()
	if err != nil {
		return systemFacts{}, err
	}
	operatingSystem, err := nativeOperatingSystem()
	if err != nil {
		return systemFacts{}, fmt.Errorf("read Native Host operating system: %w", err)
	}
	return systemFacts{HostIdentity: machineID, BootID: bootID, MemoryUsed: memoryUsed,
		ZFSARC: provider.DetectZFSARC(), UptimeSeconds: uptime, OperatingSystem: operatingSystem,
		KVMAvailable: characterDevice("/dev/kvm"), CgroupV2: regularFile("/sys/fs/cgroup/cgroup.controllers"),
		QEMUUser: qemuPolicy.User, QEMUUserVerified: qemuPolicy.Verified,
		PrivilegedQEMU: qemuPolicy.Privileged, TimeSynchronized: synchronized}, nil
}

func clockSynchronized() (bool, error) {
	var state unix.Timex
	if _, err := unix.Adjtimex(&state); err != nil {
		return false, fmt.Errorf("read Host clock synchronization: %w", err)
	}
	return state.Status&unix.STA_UNSYNC == 0, nil
}

type qemuRuntimePolicy struct {
	User       string
	Verified   bool
	Privileged bool
}

func readQEMURuntimePolicy(configPath, procRoot string,
	lookup func(string) (uint32, error)) (qemuRuntimePolicy, error) {
	configuredUser, configured, err := qemuConfiguredUser(configPath)
	if err != nil {
		return qemuRuntimePolicy{}, err
	}
	uids, complete, err := runningQEMUUsers(procRoot)
	if err != nil {
		return qemuRuntimePolicy{}, err
	}
	policy := qemuRuntimePolicy{User: configuredUser}
	for _, uid := range uids {
		policy.Privileged = policy.Privileged || uid == 0
	}
	if configured {
		uid, lookupErr := lookup(configuredUser)
		if lookupErr != nil {
			policy.Privileged = policy.Privileged || configuredUser == "root" || configuredUser == "0"
			return policy, nil
		}
		policy.Privileged = policy.Privileged || uid == 0
		policy.Verified = complete
		for _, runningUID := range uids {
			policy.Verified = policy.Verified && runningUID == uid
		}
		return policy, nil
	}
	if !complete || len(uids) == 0 {
		return policy, nil
	}
	uid := uids[0]
	for _, runningUID := range uids[1:] {
		if runningUID != uid {
			return policy, nil
		}
	}
	policy.User = "uid:" + strconv.FormatUint(uint64(uid), 10)
	policy.Verified = true
	return policy, nil
}

func runningQEMUUsers(procRoot string) ([]uint32, bool, error) {
	entries, err := os.ReadDir(procRoot)
	if err != nil {
		return nil, false, fmt.Errorf("inspect Native QEMU processes: %w", err)
	}
	uids := make([]uint32, 0, 16)
	complete := true
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		if _, err := strconv.ParseUint(entry.Name(), 10, 32); err != nil {
			continue
		}
		comm, err := os.ReadFile(filepath.Join(procRoot, entry.Name(), "comm"))
		if err != nil {
			continue
		}
		name := strings.TrimSpace(string(comm))
		if name != "qemu-kvm" && !strings.HasPrefix(name, "qemu-system-") {
			continue
		}
		status, err := os.ReadFile(filepath.Join(procRoot, entry.Name(), "status"))
		if err != nil {
			complete = false
			continue
		}
		found := false
		for _, line := range strings.Split(string(status), "\n") {
			fields := strings.Fields(line)
			if len(fields) < 2 || fields[0] != "Uid:" {
				continue
			}
			value, parseErr := strconv.ParseUint(fields[1], 10, 32)
			if parseErr == nil {
				uids = append(uids, uint32(value))
				found = true
			}
			break
		}
		if !found {
			complete = false
		}
	}
	return uids, complete, nil
}

func qemuConfiguredUser(path string) (string, bool, error) {
	file, err := os.Open(path)
	if err != nil {
		if os.IsNotExist(err) {
			return "", false, nil
		}
		return "", false, fmt.Errorf("read Native libvirt QEMU policy: %w", err)
	}
	defer file.Close()
	configured := ""
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 4096), 1<<20)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		key, value, found := strings.Cut(line, "=")
		if !found || strings.TrimSpace(key) != "user" {
			continue
		}
		value = strings.Trim(strings.TrimSpace(value), `"'`)
		if value == "" || len(value) > 128 || strings.ContainsAny(value, "\r\n\x00") {
			configured = ""
			continue
		}
		configured = value
	}
	if err := scanner.Err(); err != nil {
		return "", false, fmt.Errorf("read Native libvirt QEMU policy: %w", err)
	}
	return configured, configured != "", nil
}

func lookupQEMUUser(value string) (uint32, error) {
	if uid, err := strconv.ParseUint(value, 10, 32); err == nil {
		return uint32(uid), nil
	}
	account, err := user.Lookup(value)
	if err != nil {
		return 0, err
	}
	uid, err := strconv.ParseUint(account.Uid, 10, 32)
	return uint32(uid), err
}

func nativeOperatingSystem() (domain.NativeHostOS, error) {
	values, err := readOSRelease()
	if err != nil {
		return domain.NativeHostOS{}, err
	}
	operatingSystem := domain.NativeHostOS{ID: values["ID"], VersionID: values["VERSION_ID"]}
	if err := operatingSystem.Validate(); err != nil {
		return domain.NativeHostOS{}, err
	}
	return operatingSystem, nil
}

func readOSRelease() (map[string]string, error) {
	file, err := os.Open("/etc/os-release")
	if err != nil {
		return nil, err
	}
	defer file.Close()
	values := make(map[string]string)
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 4096), 64<<10)
	for scanner.Scan() {
		key, value, found := strings.Cut(scanner.Text(), "=")
		if !found || key == "" {
			continue
		}
		values[key] = strings.Trim(value, `"'`)
	}
	return values, scanner.Err()
}

func hostMemoryUsed() (domain.Bytes, error) {
	file, err := os.Open("/proc/meminfo")
	if err != nil {
		return 0, err
	}
	defer file.Close()
	var total, available uint64
	scanner := bufio.NewScanner(file)
	for scanner.Scan() {
		fields := strings.Fields(scanner.Text())
		if len(fields) != 3 || fields[2] != "kB" {
			continue
		}
		value, err := strconv.ParseUint(fields[1], 10, 64)
		if err != nil {
			return 0, fmt.Errorf("Native memory facts are invalid")
		}
		switch strings.TrimSuffix(fields[0], ":") {
		case "MemTotal":
			total = value
		case "MemAvailable":
			available = value
		}
	}
	if err := scanner.Err(); err != nil || total == 0 || available > total || total > ^uint64(0)/(1<<10) {
		return 0, fmt.Errorf("Native memory facts are unavailable")
	}
	return domain.Bytes((total - available) * (1 << 10)), nil
}

func readHostCPUModel() string {
	raw, err := os.ReadFile("/proc/cpuinfo")
	if err != nil {
		return ""
	}
	for line := range strings.SplitSeq(string(raw), "\n") {
		key, value, found := strings.Cut(line, ":")
		if found && strings.TrimSpace(key) == "model name" {
			return strings.TrimSpace(value)
		}
	}
	return ""
}

func readHostCPUTimes() (hostCPUTimes, error) {
	file, err := os.Open("/proc/stat")
	if err != nil {
		return hostCPUTimes{}, err
	}
	defer file.Close()
	scanner := bufio.NewScanner(file)
	if !scanner.Scan() {
		return hostCPUTimes{}, fmt.Errorf("Native CPU facts are unavailable")
	}
	fields := strings.Fields(scanner.Text())
	if len(fields) < 9 || fields[0] != "cpu" {
		return hostCPUTimes{}, fmt.Errorf("Native CPU facts are invalid")
	}
	var values [8]uint64
	for index := range values {
		values[index], err = strconv.ParseUint(fields[index+1], 10, 64)
		if err != nil {
			return hostCPUTimes{}, fmt.Errorf("Native CPU facts are invalid")
		}
	}
	result := hostCPUTimes{Idle: saturatingAdd(values[3], values[4])}
	for _, value := range values {
		result.Total = saturatingAdd(result.Total, value)
	}
	if result.Total == ^uint64(0) || result.Idle > result.Total {
		return hostCPUTimes{}, fmt.Errorf("Native CPU facts overflow")
	}
	return result, nil
}

func readUptime() (uint64, error) {
	raw, err := readLine("/proc/uptime", 256)
	if err != nil {
		return 0, err
	}
	seconds, _, found := strings.Cut(raw, ".")
	if !found {
		seconds = strings.Fields(raw)[0]
	}
	value, err := strconv.ParseUint(seconds, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("Native uptime is invalid")
	}
	return value, nil
}

func readLine(path string, maximum int) (string, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	value := strings.TrimSpace(string(raw))
	if value == "" || len(value) > maximum || strings.ContainsAny(value, "\x00\r\n") {
		return "", fmt.Errorf("local fact is invalid")
	}
	return value, nil
}

func characterDevice(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode()&os.ModeCharDevice != 0
}

func regularFile(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular()
}
