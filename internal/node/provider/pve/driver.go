package pve

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"math"
	"math/bits"
	"net"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/node/imagecontent"
	"github.com/Ithildur/virtoka/internal/node/linkstats"
	"github.com/Ithildur/virtoka/internal/node/objectstore"
	"github.com/Ithildur/virtoka/internal/node/pbsrepo"
	"github.com/Ithildur/virtoka/internal/node/provider"
	"github.com/Ithildur/virtoka/internal/nodeproto"
	"github.com/Ithildur/virtoka/internal/outbound"
)

var supportedCapabilities = func() domain.CapabilitySet {
	capabilities := domain.CapabilitySet{
		domain.CapabilityLocalSchedules,
		domain.CapabilityInventoryRead,
		domain.CapabilityMediaRead,
		domain.CapabilityMediaWrite,
		domain.CapabilityNetworkRead,
		domain.CapabilityNetworkWrite,
		domain.CapabilityStorageWrite,
		domain.CapabilityMetricsRead,
		domain.CapabilityServerAddressRead,
		domain.CapabilityMeterRead,
		domain.CapabilityServerImport,
		domain.CapabilityServerStart, domain.CapabilityServerSuspend, domain.CapabilityServerUnsuspend,
		domain.CapabilityServerShutdown,
		domain.CapabilityServerPowerOff,
		domain.CapabilityServerReboot,
		domain.CapabilityServerConfigure,
		domain.CapabilityUsageEnforce,
		domain.CapabilityServerDestroy,
		domain.CapabilityServerUnlock,
		domain.CapabilityServerProvision,
		domain.CapabilityServerReinstall,
		domain.CapabilityImageImport,
		domain.CapabilityImageDelete,
		domain.CapabilityServerPasswordReset,
		domain.CapabilityServerMigrate,
		domain.CapabilityBackupCreate,
		domain.CapabilityBackupDelete,
		domain.CapabilityBackupRestore,
		domain.CapabilityServerConsole,
		domain.CapabilityDataTransferServe,
	}
	slices.Sort(capabilities)
	return capabilities
}()

// SupportedCapabilities is the release-level PVE method ceiling. A live
// Provider probe returns the currently usable subset.
func SupportedCapabilities() domain.CapabilitySet {
	return slices.Clone(supportedCapabilities)
}

// Driver uses the local PVE API and owns only one fixed PVE node identity.
type Driver struct {
	runner        CommandRunner
	protected     ProtectedRunner
	backup        BackupContentReader
	portable      PortableMigrationRunner
	nodeName      string
	timeout       time.Duration
	schemaMu      sync.Mutex
	schemas       map[pveSchema]struct{}
	schemaRoutes  []pveSchema
	schemaLoaded  bool
	versionMu     sync.Mutex
	version       string
	metricsMu     sync.Mutex
	guestNetwork  map[domain.PVEBindingRef]guestNetworkSample
	familyMu      sync.Mutex
	families      *pveFamilies
	readLinks     func() (map[string]linkstats.Snapshot, error)
	probeLink     func() error
	dial          func(context.Context, string, string) (net.Conn, error)
	download      func(context.Context, string, io.Writer, int64) (int64, error)
	inspect       func(context.Context, string, string, domain.Bytes) (imagecontent.Facts, error)
	probeImage    func() error
	transferRoot  string
	backupRoot    string
	objectRoot    string
	reinstallRoot string
	openObject    pveObjectRepositoryFactory
	pbsRoot       string
	openPBS       func(string, domain.OperationID, nodeproto.BackupRepositoryTarget) (provider.PBSRepository, error)
	readFile      func(string) ([]byte, error)
}

type pveSchema struct {
	command string
	path    string
}

type pveFamilies struct {
	qemu bool
	lxc  bool
}

// New constructs a Driver after validating the configured PVE node name.
func New(runner CommandRunner, nodeName string, timeout time.Duration) (*Driver, error) {
	if runner == nil || !validPVEName(nodeName) || timeout < time.Second || timeout > 5*time.Minute {
		return nil, fmt.Errorf("PVE runner, node name, or timeout is invalid")
	}
	protected, _ := runner.(ProtectedRunner)
	backup, _ := runner.(BackupContentReader)
	portable, _ := runner.(PortableMigrationRunner)
	downloader, err := outbound.NewDownloader(30 * time.Second)
	if err != nil {
		return nil, err
	}
	return &Driver{
		runner: runner, protected: protected, backup: backup, portable: portable, nodeName: nodeName, timeout: timeout,
		schemas:   make(map[pveSchema]struct{}),
		readLinks: linkstats.ReadByName, probeLink: linkstats.Probe,
		dial: (&net.Dialer{}).DialContext, download: downloader.Download,
		inspect: imagecontent.Inspect, probeImage: imagecontent.ValidateExecutable,
		transferRoot:  "/var/lib/virtoka-node/transfers",
		backupRoot:    "/var/lib/virtoka-node/state/backup-staging",
		objectRoot:    "/var/lib/virtoka-node/state/object-transfers",
		reinstallRoot: "/var/lib/virtoka-node/state/pve-reinstall",
		openObject:    openPVEObjectRepository,
		pbsRoot:       "/var/lib/virtoka-node/state/pbs-transfers",
		openPBS:       provider.OpenPBS,
		readFile:      os.ReadFile,
	}, nil
}

// ConfigureStateRoot binds all repository workspaces to the Node state root.
// It must be called before the Driver is used.
func (driver *Driver) ConfigureStateRoot(root string) error {
	if !filepath.IsAbs(root) || filepath.Clean(root) != root || root == "/" {
		return fmt.Errorf("Node state root is invalid")
	}
	driver.backupRoot = filepath.Join(root, "backup-staging")
	driver.objectRoot = filepath.Join(root, "object-transfers")
	driver.reinstallRoot = filepath.Join(root, "pve-reinstall")
	driver.pbsRoot = filepath.Join(root, "pbs-transfers")
	driver.transferRoot = filepath.Join(root, "transfers")
	return nil
}

// ProviderProbe converts the PVE-specific probe into the fixed Node protocol.
func (driver *Driver) ProviderProbe(ctx context.Context) (nodeproto.ProviderProbeResponse, error) {
	probe, err := driver.Probe(ctx)
	if err != nil {
		return nodeproto.ProviderProbeResponse{}, err
	}
	repositorySupport := objectstore.Support()
	repositorySupport.PBS = pbsrepo.Available()
	return nodeproto.ProviderProbeResponse{
		Profile: domain.NodeProfilePVE, CapturedAt: time.Now().UTC(), Capabilities: probe.Capabilities,
		RepositorySupport: repositorySupport,
		PVE: &nodeproto.PVEProviderProbe{
			Version: probe.Version, ClusterIdentity: probe.ClusterIdentity,
			ClusterName: probe.ClusterName, NodeName: probe.NodeName, Quorate: probe.Quorate,
			Nodes: slices.Clone(probe.Nodes), CPUTypes: slices.Clone(probe.CPUTypes),
		},
	}, nil
}

// Probe verifies PVE locally and derives capabilities from reachable API families.
func (driver *Driver) Probe(ctx context.Context) (Probe, error) {
	version, err := driver.readVersion(ctx)
	if err != nil {
		return Probe{}, err
	}
	if err := driver.requireSchema(ctx, "get", "/cluster/status"); err != nil {
		return Probe{}, fmt.Errorf("probe PVE topology schema: %w", err)
	}
	probe, err := driver.readTopology(ctx)
	if err != nil {
		return Probe{}, err
	}
	probe.Version = version
	// Read-only family probes prove the local API surface without mutating a
	// guest and without branching on a PVE version string. A non-quorate
	// cluster remains inventory-readable but advertises no write capability.
	families, err := driver.readFamilies(ctx)
	if err != nil {
		return Probe{}, err
	}
	qemuReady, lxcReady := families.qemu, families.lxc
	var protected ProtectedCapabilities
	if probe.Quorate && (qemuReady || lxcReady) && driver.protected != nil {
		available, protectedErr := driver.protected.ProbeProtected(ctx, driver.nodeName)
		if err := ctx.Err(); err != nil {
			return Probe{}, err
		}
		if protectedErr == nil {
			protected = available
		}
	}
	if qemuReady && driver.schemaAvailable(ctx, "get", "/nodes/"+driver.nodeName+"/capabilities/qemu/cpu") {
		// CPU models are provisioning metadata, not Provider identity. Keep
		// runtime and inventory operations available when this endpoint fails;
		// the next live probe retries it.
		probe.CPUTypes, _ = driver.readCPUTypes(ctx)
		if err := ctx.Err(); err != nil {
			return Probe{}, err
		}
	}
	if err := driver.requireSchema(ctx, "get", "/cluster/resources"); err != nil {
		return Probe{}, fmt.Errorf("probe PVE inventory schema: %w", err)
	}
	if err := driver.requireSchema(ctx, "get", "/nodes/"+driver.nodeName+"/status"); err != nil {
		return Probe{}, fmt.Errorf("probe PVE node schema: %w", err)
	}
	capabilities := []domain.Capability{domain.CapabilityInventoryRead, domain.CapabilityLocalSchedules}
	if runner, ok := driver.runner.(LifecycleRunner); ok && probe.Quorate {
		family := domain.PVEGuestTypeQEMU
		if !qemuReady {
			family = domain.PVEGuestTypeLXC
		}
		if qemuReady || lxcReady {
			if _, err := runner.Lifecycle(ctx, LifecycleRequest{Kind: "probe", Node: driver.nodeName, GuestType: family, VMID: 100}); err == nil {
				capabilities = append(capabilities, domain.CapabilityServerUnlock)
			}
		}
	}
	if driver.schemaAvailable(ctx, "get", "/nodes/"+driver.nodeName+"/storage") {
		capabilities = append(capabilities, domain.CapabilityMediaRead)
	}
	if driver.schemaAvailable(ctx, "get", "/nodes/"+driver.nodeName+"/network") {
		capabilities = append(capabilities, domain.CapabilityNetworkRead)
	}
	isolationReady := probe.Quorate && (qemuReady || lxcReady) &&
		(!qemuReady || driver.hasIsolationAPI(ctx, domain.PVEGuestTypeQEMU)) &&
		(!lxcReady || driver.hasIsolationAPI(ctx, domain.PVEGuestTypeLXC))
	if isolationReady {
		isolationReady, _ = driver.clusterFirewallEnabled(ctx)
		if err := ctx.Err(); err != nil {
			return Probe{}, err
		}
	}
	networkItemPath := "/nodes/" + driver.nodeName + "/network/{iface}"
	if isolationReady && driver.schemaAvailable(ctx, "create", "/nodes/"+driver.nodeName+"/network") &&
		driver.schemaAvailable(ctx, "set", "/nodes/"+driver.nodeName+"/network") &&
		driver.schemaAvailable(ctx, "get", networkItemPath) &&
		driver.schemaAvailable(ctx, "set", networkItemPath) &&
		driver.schemaAvailable(ctx, "delete", networkItemPath) {
		capabilities = append(capabilities, domain.CapabilityNetworkWrite)
	}
	if driver.schemaAvailable(ctx, "get", "/nodes/"+driver.nodeName+"/rrddata") {
		capabilities = append(capabilities, domain.CapabilityMetricsRead)
	}
	if qemuReady && driver.schemaAvailable(ctx, "get",
		"/nodes/"+driver.nodeName+"/qemu/100/agent/network-get-interfaces") {
		capabilities = append(capabilities, domain.CapabilityServerAddressRead)
	}
	if (qemuReady || lxcReady) && driver.probeLink() == nil {
		capabilities = append(capabilities, domain.CapabilityMeterRead)
	}
	if probe.Quorate && (qemuReady || lxcReady) {
		capabilities = append(capabilities,
			domain.CapabilityServerImport,
			domain.CapabilityServerStart, domain.CapabilityServerSuspend, domain.CapabilityServerUnsuspend,
			domain.CapabilityServerShutdown,
			domain.CapabilityServerPowerOff,
			domain.CapabilityServerReboot,
			domain.CapabilityServerConfigure,
			domain.CapabilityUsageEnforce,
			domain.CapabilityServerDestroy,
		)
		allocatorReady := driver.schemaAvailable(ctx, "get", "/cluster/nextid")
		initialCredentialReady := (!qemuReady || protected.Initialization) &&
			(!lxcReady || protected.LXCInitialCredential)
		if isolationReady && allocatorReady && initialCredentialReady {
			capabilities = append(capabilities, domain.CapabilityServerProvision)
		}
		reinstallReady := isolationReady && qemuReady && protected.Initialization &&
			driver.schemaAvailable(ctx, "create", "/nodes/"+driver.nodeName+"/qemu/100/config") &&
			driver.schemaAvailable(ctx, "set", "/nodes/"+driver.nodeName+"/qemu/100/resize") &&
			driver.schemaAvailable(ctx, "create", "/nodes/"+driver.nodeName+"/qemu/100/status/stop") &&
			driver.schemaAvailable(ctx, "get", "/nodes/"+driver.nodeName+"/qemu/100/status/current")
		if reinstallReady {
			capabilities = append(capabilities, domain.CapabilityServerReinstall)
		}
		qemuConfigWrite := qemuReady && driver.schemaAvailable(ctx, "set",
			"/nodes/"+driver.nodeName+"/qemu/100/config")
		lxcConfigWrite := lxcReady && driver.schemaAvailable(ctx, "set",
			"/nodes/"+driver.nodeName+"/lxc/100/config")
		qemuStorage := qemuConfigWrite && driver.schemaAvailable(ctx, "set",
			"/nodes/"+driver.nodeName+"/qemu/100/resize")
		lxcStorage := lxcConfigWrite && driver.schemaAvailable(ctx, "set",
			"/nodes/"+driver.nodeName+"/lxc/100/resize")
		if (qemuStorage || lxcStorage) && driver.schemaAvailable(ctx, "get",
			"/nodes/"+driver.nodeName+"/storage/local/content") && driver.schemaAvailable(ctx, "delete",
			"/nodes/"+driver.nodeName+"/storage/local/content/local%3Avm-100-disk-0") {
			capabilities = append(capabilities, domain.CapabilityStorageWrite)
		}
		// Do not probe a made-up guest config here. PVE 9 can fail while
		// serializing that endpoint's return schema before the guest exists;
		// the reachable QEMU family is the read-side capability boundary.
		if allocatorReady && qemuReady && driver.probeImage() == nil &&
			driver.schemaAvailable(ctx, "create", "/nodes/"+driver.nodeName+"/qemu") &&
			driver.schemaAvailable(ctx, "get", "/nodes/"+driver.nodeName+"/storage") &&
			driver.schemaAvailable(ctx, "create", "/nodes/"+driver.nodeName+"/storage/local/upload") {
			capabilities = append(capabilities, domain.CapabilityImageImport)
		}
		if qemuReady && qemuConfigWrite && driver.schemaAvailable(ctx, "get",
			"/nodes/"+driver.nodeName+"/storage/local/content") {
			capabilities = append(capabilities, domain.CapabilityMediaWrite)
		}
		if qemuReady && driver.schemaAvailable(ctx, "delete", "/nodes/"+driver.nodeName+"/qemu/100") &&
			driver.schemaAvailable(ctx, "delete", "/nodes/"+driver.nodeName+
				"/storage/local/content/local%3Aiso%2Fvirtoka-probe.iso") {
			capabilities = append(capabilities, domain.CapabilityImageDelete)
		}
		if qemuReady && protected.QEMUGuestPassword || lxcReady && protected.LXCGuestPassword {
			capabilities = append(capabilities, domain.CapabilityServerPasswordReset)
		}
		qemuMigrate := qemuReady && driver.schemaAvailable(ctx, "create",
			"/nodes/"+driver.nodeName+"/qemu/100/migrate")
		lxcMigrate := lxcReady && driver.schemaAvailable(ctx, "create",
			"/nodes/"+driver.nodeName+"/lxc/100/migrate")
		if qemuMigrate || lxcMigrate {
			capabilities = append(capabilities, domain.CapabilityServerMigrate)
		}
		// Direct cross-Provider cold migration needs both the generic data
		// plane and fixed pvesm/qemu-img adapters. A normal PVE deployment can
		// remain otherwise healthy when either executable is unavailable, so
		// this narrows the advertised surface instead of failing the whole
		// Provider probe.
		if qemuReady && driver.portable != nil && driver.portable.ProbePortableMigration() == nil {
			capabilities = append(capabilities, domain.CapabilityDataTransferServe)
		}
		if driver.backup != nil && driver.schemaAvailable(ctx, "create", "/nodes/"+driver.nodeName+"/vzdump") {
			capabilities = append(capabilities, domain.CapabilityBackupCreate)
			if driver.schemaAvailable(ctx, "delete", "/nodes/"+driver.nodeName+
				"/storage/local/content/vzdump-qemu-100.vma.zst") {
				capabilities = append(capabilities, domain.CapabilityBackupDelete)
			}
			if allocatorReady && (driver.schemaAvailable(ctx, "create", "/nodes/"+driver.nodeName+"/qemu") ||
				driver.schemaAvailable(ctx, "create", "/nodes/"+driver.nodeName+"/lxc")) {
				capabilities = append(capabilities, domain.CapabilityBackupRestore)
			}
		}
		qemuConsole := qemuReady && driver.schemaAvailable(ctx, "create", "/nodes/"+driver.nodeName+"/qemu/100/vncproxy")
		lxcConsole := lxcReady && driver.schemaAvailable(ctx, "create", "/nodes/"+driver.nodeName+"/lxc/100/vncproxy")
		if qemuConsole || lxcConsole {
			capabilities = append(capabilities, domain.CapabilityServerConsole)
		}
	}
	slices.Sort(capabilities)
	probe.Capabilities = domain.CapabilitySet(capabilities)
	return probe, nil
}

func (driver *Driver) readCPUTypes(ctx context.Context) ([]string, error) {
	raw, err := driver.get(ctx, "/nodes/"+driver.nodeName+"/capabilities/qemu/cpu")
	if err != nil {
		return nil, err
	}
	var models []struct {
		Name string `json:"name"`
	}
	if err := decodeData(raw, &models); err != nil || len(models) == 0 || len(models) > 512 {
		return nil, fmt.Errorf("PVE CPU type response is invalid")
	}
	types := make([]string, 0, len(models))
	for _, model := range models {
		if !domain.ValidCPUType(model.Name) {
			return nil, fmt.Errorf("PVE CPU type response is invalid")
		}
		types = append(types, publicPVECPUType(model.Name))
	}
	slices.Sort(types)
	return slices.Compact(types), nil
}

func (driver *Driver) readTopology(ctx context.Context) (Probe, error) {
	topologyRaw, err := driver.get(ctx, "/cluster/status")
	if err != nil {
		return Probe{}, fmt.Errorf("probe PVE topology: %w", err)
	}
	var topology []clusterStatus
	if err := decodeData(topologyRaw, &topology); err != nil {
		return Probe{}, fmt.Errorf("PVE topology response is invalid")
	}
	probe := Probe{NodeName: driver.nodeName}
	foundNode := false
	clustered := false
	for _, entry := range topology {
		switch entry.Type {
		case "cluster":
			clustered = true
			probe.ClusterName = entry.Name
			probe.Quorate = bool(entry.Quorate)
		case "node":
			name := entry.Name
			if name == "" {
				name = entry.Node
			}
			if !validPVEName(name) || uint64(entry.NodeID) > uint64(^uint32(0)) {
				return Probe{}, fmt.Errorf("PVE cluster contains an invalid node identity")
			}
			probe.Nodes = append(probe.Nodes, nodeproto.PVEClusterNode{
				Name: name, NodeID: uint32(entry.NodeID), Online: bool(entry.Online),
			})
			if name == driver.nodeName {
				foundNode = true
				if !bool(entry.Online) {
					return Probe{}, fmt.Errorf("configured PVE node is not online in local topology")
				}
			}
		}
	}
	slices.SortFunc(probe.Nodes, func(left, right nodeproto.PVEClusterNode) int {
		return strings.Compare(left.Name, right.Name)
	})
	if !foundNode {
		return Probe{}, fmt.Errorf("configured PVE node is absent from local topology")
	}
	probe.ClusterIdentity, err = driver.readClusterIdentity()
	if err != nil {
		return Probe{}, err
	}
	if !clustered {
		probe.ClusterIdentity = "standalone:" + probe.ClusterIdentity
		probe.Quorate = true
	}
	return probe, nil
}

func (driver *Driver) readClusterIdentity() (string, error) {
	raw, err := driver.readFile("/etc/pve/pve-root-ca.pem")
	if err != nil {
		return "", fmt.Errorf("read PVE cluster CA: %w", err)
	}
	block, rest := pem.Decode(raw)
	if block == nil || block.Type != "CERTIFICATE" || len(bytes.TrimSpace(rest)) != 0 {
		return "", fmt.Errorf("PVE cluster CA is invalid")
	}
	certificate, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		return "", fmt.Errorf("PVE cluster CA is invalid")
	}
	digest := sha256.Sum256(certificate.Raw)
	return "pve-ca-sha256:" + hex.EncodeToString(digest[:]), nil
}

func (driver *Driver) requireWriteReady(ctx context.Context) error {
	probe, err := driver.readTopology(ctx)
	if err != nil {
		// Topology is checked before every Provider mutation. Failure here proves
		// that no write was attempted, so callers may release the Operation lock
		// and retry after the local PVE control plane recovers.
		return fmt.Errorf("%w: PVE topology is unavailable", provider.ErrProviderUnavailable)
	}
	if !probe.Quorate {
		return provider.ErrProviderUnavailable
	}
	return nil
}

// NextVMID selects the first free value from the platform-owned purpose range.
// Exclusions are Manager reservations that do not exist in PVE yet. PVE then
// asserts that the exact candidate is still free before Manager persists it.
func (driver *Driver) NextVMID(ctx context.Context, purpose nodeproto.PVEVMIDPurpose,
	excluded []uint32) (uint32, error) {
	minimum, maximum, valid := purpose.Bounds()
	request := nodeproto.PVEVMIDNextRequest{Purpose: purpose, ExcludedVMIDs: excluded}
	if !valid || request.Validate() != nil {
		return 0, provider.ErrInvalidTarget
	}
	raw, err := driver.get(ctx, "/cluster/resources", "--type", "vm")
	if err != nil {
		return 0, err
	}
	var resources []guestResource
	if err := decodeData(raw, &resources); err != nil {
		return 0, fmt.Errorf("PVE guest inventory response is invalid")
	}
	vmid, exists := nextFreePVEVMID(resources, excluded, minimum, maximum)
	if !exists {
		return 0, fmt.Errorf("%w: PVE %s VMID range is exhausted", provider.ErrCapacity, purpose)
	}
	raw, err = driver.get(ctx, "/cluster/nextid", "--vmid", strconv.FormatUint(uint64(vmid), 10))
	if err != nil {
		return 0, err
	}
	var value pveUint
	if err := json.Unmarshal(unwrapData(raw), &value); err != nil || value != pveUint(vmid) {
		return 0, fmt.Errorf("PVE VMID assertion response is invalid")
	}
	return vmid, nil
}

func nextFreePVEVMID(resources []guestResource, excluded []uint32,
	minimum, maximum uint32) (uint32, bool) {
	occupied := make(map[uint32]struct{}, len(resources)+len(excluded))
	for _, resource := range resources {
		vmid := uint64(resource.VMID)
		if vmid >= uint64(minimum) && vmid <= uint64(maximum) {
			occupied[uint32(vmid)] = struct{}{}
		}
	}
	for _, vmid := range excluded {
		occupied[vmid] = struct{}{}
	}
	for candidate := minimum; candidate <= maximum; candidate++ {
		if _, exists := occupied[candidate]; !exists {
			return candidate, true
		}
	}
	return 0, false
}

// InspectBackend reads one existing local guest into a bounded typed import
// snapshot. Unsupported disk or NIC shapes fail explicitly instead of
// smuggling raw PVE configuration into the control plane.
func (driver *Driver) InspectBackend(ctx context.Context, request nodeproto.PVEBackendLocateRequest) (nodeproto.PVEBackendInspection, error) {
	if request.Validate() != nil {
		return nodeproto.PVEBackendInspection{}, provider.ErrInvalidTarget
	}
	located, err := driver.LocateBackend(ctx, request)
	if err != nil {
		return nodeproto.PVEBackendInspection{}, err
	}
	if !located.Exists || located.NodeName != driver.nodeName || located.Backend == nil {
		return nodeproto.PVEBackendInspection{}, provider.ErrInvalidTarget
	}
	return driver.inspectBackendAt(ctx, request, driver.nodeName, located.Backend.Power)
}

func (driver *Driver) inspectBackendAt(ctx context.Context, request nodeproto.PVEBackendLocateRequest,
	nodeName string, power domain.PowerState) (nodeproto.PVEBackendInspection, error) {
	if !validPVEName(nodeName) || request.Validate() != nil || !validPVEPowerState(power) {
		return nodeproto.PVEBackendInspection{}, provider.ErrInvalidTarget
	}
	base := "/nodes/" + nodeName + "/" + string(request.GuestType) + "/" +
		strconv.FormatUint(uint64(request.VMID), 10)
	config, err := driver.readGuestConfig(ctx, base+"/config")
	if err != nil {
		return nodeproto.PVEBackendInspection{}, err
	}
	return config.backendInspection(request, nodeName, power)
}

func (config guestConfigView) backendInspection(request nodeproto.PVEBackendLocateRequest,
	nodeName string, power domain.PowerState) (nodeproto.PVEBackendInspection, error) {
	spec, err := config.serverSpec(request.GuestType)
	if err != nil {
		return nodeproto.PVEBackendInspection{}, provider.ErrCapabilityMissing
	}
	disks, err := inspectPVEDisks(config, request.GuestType)
	if err != nil {
		return nodeproto.PVEBackendInspection{}, provider.ErrCapabilityMissing
	}
	nics, err := inspectPVENICs(config, request.GuestType)
	if err != nil {
		return nodeproto.PVEBackendInspection{}, provider.ErrCapabilityMissing
	}
	inspection := nodeproto.PVEBackendInspection{
		Request: request, NodeName: nodeName, Name: spec.Name, Power: power,
		ConfigurationDigest: config.Digest, Spec: spec, Disks: disks, NICs: nics,
		CapturedAt: time.Now().UTC(),
	}
	if inspection.Validate() != nil {
		return nodeproto.PVEBackendInspection{}, provider.ErrCapabilityMissing
	}
	return inspection, nil
}

func validPVEPowerState(state domain.PowerState) bool {
	return state == domain.PowerStateRunning || state == domain.PowerStateStopped ||
		state == domain.PowerStatePaused || state == domain.PowerStateUnknown
}

// StartMigrate submits one same-cluster PVE migration after revalidating the
// exact placement, digest, quorum, HA, config lock, topology, and power mode.
func (driver *Driver) StartMigrate(ctx context.Context, request nodeproto.PVEMigrateRequest) (nodeproto.ProviderTask, error) {
	if request.Validate() != nil || request.SourceNode != driver.nodeName {
		return nodeproto.ProviderTask{}, provider.ErrInvalidTarget
	}
	if err := driver.requireWriteReady(ctx); err != nil {
		return nodeproto.ProviderTask{}, err
	}
	topology, err := driver.readTopology(ctx)
	if err != nil {
		return nodeproto.ProviderTask{}, err
	}
	targetOnline := false
	for _, node := range topology.Nodes {
		if node.Name == request.TargetNode {
			targetOnline = node.Online
			break
		}
	}
	if !targetOnline {
		return nodeproto.ProviderTask{}, provider.ErrProviderUnavailable
	}
	target := request.CurrentTarget.PVE
	locator := nodeproto.PVEBackendLocateRequest{GuestType: target.GuestType, VMID: target.VMID}
	located, err := driver.LocateBackend(ctx, locator)
	if err != nil {
		return nodeproto.ProviderTask{}, err
	}
	if !located.Exists || located.NodeName != request.SourceNode || located.Backend == nil {
		return nodeproto.ProviderTask{}, provider.ErrConfigChanged
	}
	if request.Mode == domain.PVEMigrationOffline && located.Backend.Power != domain.PowerStateStopped ||
		request.Mode != domain.PVEMigrationOffline && located.Backend.Power != domain.PowerStateRunning {
		return nodeproto.ProviderTask{}, provider.ErrConfigChanged
	}
	base := "/nodes/" + request.SourceNode + "/" + string(target.GuestType) + "/" +
		strconv.FormatUint(uint64(target.VMID), 10)
	config, err := driver.readGuestConfig(ctx, base+"/config")
	if err != nil {
		return nodeproto.ProviderTask{}, err
	}
	if config.Digest != request.ExpectedDigest {
		return nodeproto.ProviderTask{}, provider.ErrConfigChanged
	}
	if request.ChangesAddresses && target.GuestType == domain.PVEGuestTypeQEMU {
		if err := driver.requireMigrationNetworkSeed(ctx, config, target.VMID); err != nil {
			return nodeproto.ProviderTask{}, err
		}
	}
	if lock, err := config.configLock(); err != nil {
		return nodeproto.ProviderTask{}, err
	} else if lock != "" {
		return nodeproto.ProviderTask{}, provider.ErrProviderBusy
	}
	if pending, err := driver.hasPendingConfiguration(ctx, base+"/pending"); err != nil {
		return nodeproto.ProviderTask{}, err
	} else if pending {
		return nodeproto.ProviderTask{}, provider.ErrProviderBusy
	}
	if state, transition, err := driver.haState(ctx, target.GuestType, target.VMID); err != nil {
		return nodeproto.ProviderTask{}, err
	} else if state != "" || transition {
		return nodeproto.ProviderTask{}, provider.ErrProviderBusy
	}
	path := base + "/migrate"
	if !driver.schemaAvailable(ctx, "create", path) {
		return nodeproto.ProviderTask{}, provider.ErrCapabilityMissing
	}
	arguments := []string{"create", path, "--target", request.TargetNode}
	if target.GuestType == domain.PVEGuestTypeQEMU {
		arguments = append(arguments, "--targetstorage", request.TargetStorage)
		if request.Mode == domain.PVEMigrationOnline {
			arguments = append(arguments, "--online", "1")
		}
	} else {
		arguments = append(arguments, "--target-storage", request.TargetStorage)
		if request.Mode == domain.PVEMigrationRestart {
			arguments = append(arguments, "--restart", "1")
		}
	}
	arguments = append(arguments, "--output-format", "json")
	raw, err := driver.submit(ctx, arguments)
	if err != nil {
		return nodeproto.ProviderTask{}, err
	}
	upid, err := decodeUPID(raw)
	if err != nil {
		return nodeproto.ProviderTask{}, err
	}
	return nodeproto.ProviderTask{Reference: upid}, nil
}

// FinalizeMigrate reads back the exact target placement after PVE reports the
// migration task successful. The Manager advances the database binding.
func (driver *Driver) FinalizeMigrate(ctx context.Context, request nodeproto.PVEMigrateRequest) (nodeproto.PVEMigrateResult, error) {
	if request.Validate() != nil || request.SourceNode != driver.nodeName {
		return nodeproto.PVEMigrateResult{}, provider.ErrInvalidTarget
	}
	target := request.CurrentTarget.PVE
	locator := nodeproto.PVEBackendLocateRequest{GuestType: target.GuestType, VMID: target.VMID}
	located, err := driver.LocateBackend(ctx, locator)
	if err != nil {
		return nodeproto.PVEMigrateResult{}, err
	}
	if !located.Exists || located.NodeName != request.TargetNode || located.Backend == nil {
		return nodeproto.PVEMigrateResult{}, provider.ErrConfigChanged
	}
	base := "/nodes/" + request.TargetNode + "/" + string(target.GuestType) + "/" +
		strconv.FormatUint(uint64(target.VMID), 10)
	config, err := driver.readGuestConfig(ctx, base+"/config")
	if err != nil {
		return nodeproto.PVEMigrateResult{}, err
	}
	if lock, err := config.configLock(); err != nil {
		return nodeproto.PVEMigrateResult{}, err
	} else if lock != "" {
		return nodeproto.PVEMigrateResult{}, provider.ErrProviderBusy
	}
	if pending, err := driver.hasPendingConfiguration(ctx, base+"/pending"); err != nil {
		return nodeproto.PVEMigrateResult{}, err
	} else if pending {
		return nodeproto.PVEMigrateResult{}, provider.ErrProviderBusy
	}
	inspection, err := driver.inspectBackendAt(ctx, locator, request.TargetNode, located.Backend.Power)
	if err != nil {
		return nodeproto.PVEMigrateResult{}, err
	}
	result := nodeproto.PVEMigrateResult{Inspection: inspection}
	if result.Validate() != nil {
		return nodeproto.PVEMigrateResult{}, provider.ErrConfigChanged
	}
	return result, nil
}

// Rebind verifies the exact PVE placement and configuration selected by an
// administrator. The Manager alone advances the database binding.
func (driver *Driver) Rebind(ctx context.Context, request nodeproto.PVERebindRequest) (nodeproto.PVERebindResult, error) {
	if request.Validate() != nil || request.Target.PVE == nil || request.ExpectedNode != driver.nodeName {
		return nodeproto.PVERebindResult{}, provider.ErrInvalidTarget
	}
	target := request.Target.PVE
	locator := nodeproto.PVEBackendLocateRequest{GuestType: target.GuestType, VMID: target.VMID}
	located, err := driver.LocateBackend(ctx, locator)
	if err != nil {
		return nodeproto.PVERebindResult{}, err
	}
	if !located.Exists || located.NodeName != request.ExpectedNode || located.Backend == nil {
		return nodeproto.PVERebindResult{}, provider.ErrConfigChanged
	}
	base := "/nodes/" + request.ExpectedNode + "/" + string(target.GuestType) + "/" +
		strconv.FormatUint(uint64(target.VMID), 10)
	config, err := driver.readGuestConfig(ctx, base+"/config")
	if err != nil {
		return nodeproto.PVERebindResult{}, err
	}
	if config.Digest != request.ExpectedDigest {
		return nodeproto.PVERebindResult{}, provider.ErrConfigChanged
	}
	if lock, err := config.configLock(); err != nil {
		return nodeproto.PVERebindResult{}, err
	} else if lock != "" {
		return nodeproto.PVERebindResult{}, provider.ErrProviderBusy
	}
	if pending, err := driver.hasPendingConfiguration(ctx, base+"/pending"); err != nil {
		return nodeproto.PVERebindResult{}, err
	} else if pending {
		return nodeproto.PVERebindResult{}, provider.ErrProviderBusy
	}
	inspection, err := driver.inspectBackendAt(ctx, locator, request.ExpectedNode, located.Backend.Power)
	result := nodeproto.PVERebindResult{Inspection: inspection}
	if err != nil || !result.Matches(request) {
		return nodeproto.PVERebindResult{}, provider.ErrConfigChanged
	}
	return result, nil
}

// ReconcileRebind repeats the read-only verification. There is no Provider
// mutation to recover or compensate.
func (driver *Driver) ReconcileRebind(ctx context.Context, request nodeproto.PVERebindRequest) (nodeproto.PVERebindResult, domain.OperationState, error) {
	if request.Validate() != nil || request.Target.PVE == nil || request.ExpectedNode != driver.nodeName {
		return nodeproto.PVERebindResult{}, domain.OperationStateUncertain, provider.ErrInvalidTarget
	}
	result, err := driver.Rebind(ctx, request)
	if err != nil {
		if errors.Is(err, provider.ErrConfigChanged) || errors.Is(err, provider.ErrInvalidTarget) {
			return nodeproto.PVERebindResult{}, domain.OperationStateFailed, nil
		}
		return nodeproto.PVERebindResult{}, domain.OperationStateUncertain, err
	}
	return result, domain.OperationStateSucceeded, nil
}

// ImportBackend re-reads the exact selected PVE guest. It does not mutate PVE;
// the Manager creates the authoritative database binding from this result.
func (driver *Driver) ImportBackend(ctx context.Context, request nodeproto.PVEImportRequest) (nodeproto.PVEImportResult, error) {
	if request.Validate() != nil || request.Target.PVE == nil {
		return nodeproto.PVEImportResult{}, provider.ErrInvalidTarget
	}
	locator := nodeproto.PVEBackendLocateRequest{GuestType: request.Target.PVE.GuestType, VMID: request.Target.PVE.VMID}
	inspection, err := driver.InspectBackend(ctx, locator)
	if err != nil {
		return nodeproto.PVEImportResult{}, err
	}
	if inspection.ConfigurationDigest != request.ExpectedDigest {
		return nodeproto.PVEImportResult{}, provider.ErrConfigChanged
	}
	result := nodeproto.PVEImportResult{Inspection: inspection}
	if result.Validate() != nil {
		return nodeproto.PVEImportResult{}, fmt.Errorf("PVE import result is invalid")
	}
	return result, nil
}

// StartProvision starts one full clone from a typed local template. Final
// configuration and readback happen only after the UPID succeeds.
func (driver *Driver) StartProvision(ctx context.Context, request nodeproto.PVEProvisionRequest) (nodeproto.ProviderTask, error) {
	if err := request.Validate(); err != nil || request.Target.PVE == nil {
		return nodeproto.ProviderTask{}, provider.ErrInvalidTarget
	}
	if err := driver.requireWriteReady(ctx); err != nil {
		return nodeproto.ProviderTask{}, err
	}
	target := request.Target.PVE
	if err := driver.requireIsolation(ctx, target.GuestType); err != nil {
		return nodeproto.ProviderTask{}, err
	}
	if target.GuestType == domain.PVEGuestTypeLXC {
		if request.Timezone != "" {
			if _, err := driver.lxcTimezone(request.Timezone); err != nil {
				return nodeproto.ProviderTask{}, err
			}
			path := "/nodes/" + driver.nodeName + "/lxc/" + strconv.FormatUint(uint64(target.VMID), 10) + "/config"
			if err := driver.requireSchema(ctx, "set", path); err != nil {
				return nodeproto.ProviderTask{}, fmt.Errorf("%w: check PVE container config: %v", provider.ErrCapabilityMissing, err)
			}
		}
		if request.InitialCredential != nil {
			if err := driver.requireLXCInitialCredential(ctx); err != nil {
				return nodeproto.ProviderTask{}, err
			}
		}
	}
	if err := driver.validateProvisionSource(ctx, request); err != nil {
		return nodeproto.ProviderTask{}, err
	}
	path := "/nodes/" + driver.nodeName + "/" + string(request.Source.GuestType) + "/" +
		strconv.FormatUint(uint64(request.Source.VMID), 10) + "/clone"
	arguments := []string{
		"create", path,
		"--newid", strconv.FormatUint(uint64(target.VMID), 10),
	}
	if target.GuestType == domain.PVEGuestTypeLXC {
		arguments = append(arguments, "--hostname", request.Name)
	} else {
		arguments = append(arguments, "--name", request.Name)
	}
	arguments = append(arguments,
		"--description", provisionReceipt(request),
		"--target", driver.nodeName,
		"--full", "1",
		"--storage", request.Source.Storage,
		"--output-format", "json",
	)
	raw, err := driver.submit(ctx, arguments)
	if err != nil {
		return nodeproto.ProviderTask{}, err
	}
	upid, err := decodeUPID(raw)
	if err != nil {
		return nodeproto.ProviderTask{}, err
	}
	return nodeproto.ProviderTask{Reference: upid}, nil
}

func provisionReceipt(request nodeproto.PVEProvisionRequest) string {
	return "virtoka provision " + string(request.Operation.OperationID) + " " + request.Operation.InputDigest
}

// RecoverProvision proves that this exact clone completed without replaying it.
// PVE keeps the clone lock until all copied volumes have been committed. The
// temporary description binds that unlocked result to the durable Node intent.
func (driver *Driver) RecoverProvision(ctx context.Context, request nodeproto.PVEProvisionRequest) (nodeproto.ProviderTask, error) {
	if request.ValidateIntent() != nil || request.Target.PVE == nil {
		return nodeproto.ProviderTask{}, provider.ErrInvalidTarget
	}
	base := "/nodes/" + driver.nodeName + "/" + string(request.Target.PVE.GuestType) + "/" +
		strconv.FormatUint(uint64(request.Target.PVE.VMID), 10)
	config, err := driver.readGuestConfig(ctx, base+"/config")
	if err != nil {
		return nodeproto.ProviderTask{}, err
	}
	description, valid := config.stringField("description")
	if !valid || description != provisionReceipt(request) {
		return nodeproto.ProviderTask{}, provider.ErrOwnershipConflict
	}
	lock, err := config.configLock()
	if err != nil || lock != "" {
		return nodeproto.ProviderTask{}, fmt.Errorf("PVE clone is not confirmed complete")
	}
	// This reference records a verified clone fact, just like the synchronous
	// reinstall-delete receipt; it is not an invented PVE UPID.
	return nodeproto.ProviderTask{Reference: "pve-provision:" + strings.TrimPrefix(request.Operation.InputDigest, "sha256:"),
		Complete: true, Succeeded: true}, nil
}

// FinalizeProvision is idempotent after clone success. It applies the desired
// configuration with PVE digest CAS and verifies independently stored firewall
// state before the Manager commits the database binding.
func (driver *Driver) FinalizeProvision(ctx context.Context, request nodeproto.PVEProvisionRequest) (nodeproto.PVEProvisionResult, error) {
	if err := request.Validate(); err != nil || request.Target.PVE == nil {
		return nodeproto.PVEProvisionResult{}, provider.ErrInvalidTarget
	}
	if err := driver.requireWriteReady(ctx); err != nil {
		return nodeproto.PVEProvisionResult{}, err
	}
	target := request.Target.PVE
	lxcTimezone := ""
	if target.GuestType == domain.PVEGuestTypeLXC {
		var err error
		lxcTimezone, err = driver.lxcTimezone(request.Timezone)
		if err != nil {
			return nodeproto.PVEProvisionResult{}, err
		}
	}
	base := "/nodes/" + driver.nodeName + "/" + string(target.GuestType) + "/" +
		strconv.FormatUint(uint64(target.VMID), 10)
	config, err := driver.readGuestConfig(ctx, base+"/config")
	if err != nil {
		return nodeproto.PVEProvisionResult{}, err
	}
	if target.GuestType == domain.PVEGuestTypeQEMU && !validPVEProvisionBoot(config, request) {
		return nodeproto.PVEProvisionResult{}, provider.ErrOwnershipConflict
	}
	currentSize, err := config.diskSize(request.Source.SystemDisk)
	if err != nil || currentSize > request.SystemDiskBytes {
		return nodeproto.PVEProvisionResult{}, provider.ErrOwnershipConflict
	}
	if currentSize < request.SystemDiskBytes {
		if _, err := driver.run(ctx, []string{
			"set", base + "/resize",
			"--disk", request.Source.SystemDisk,
			"--size", strconv.FormatUint(uint64(request.SystemDiskBytes), 10),
			"--output-format", "json",
		}, nil); err != nil {
			return nodeproto.PVEProvisionResult{}, err
		}
		config, err = driver.readGuestConfig(ctx, base+"/config")
		if err != nil {
			return nodeproto.PVEProvisionResult{}, err
		}
		resized, err := config.diskSize(request.Source.SystemDisk)
		if err != nil || resized != request.SystemDiskBytes {
			return nodeproto.PVEProvisionResult{}, provider.ErrOwnershipConflict
		}
	}
	tags := strings.Join(request.Tags, ";")
	diskValue := ""
	if target.GuestType == domain.PVEGuestTypeQEMU {
		diskValue, err = config.provisionDiskValue(request.Source.SystemDisk, request.Hardware.SystemDisk,
			request.SystemDiskQoS)
		if err != nil {
			return nodeproto.PVEProvisionResult{}, provider.ErrOwnershipConflict
		}
	}
	if err := driver.ensurePVEIsolation(ctx, base, request.NICs); err != nil {
		return nodeproto.PVEProvisionResult{}, err
	}
	arguments, err := provisionConfigArguments(base+"/config", config, tags, diskValue, lxcTimezone, request)
	if err != nil {
		return nodeproto.PVEProvisionResult{}, provider.ErrInvalidTarget
	}
	if _, err := driver.run(ctx, arguments, nil); err != nil {
		return nodeproto.PVEProvisionResult{}, err
	}
	verified, err := driver.readGuestConfig(ctx, base+"/config")
	if err != nil {
		return nodeproto.PVEProvisionResult{}, err
	}
	if target.GuestType == domain.PVEGuestTypeQEMU {
		serial, _ := verified.stringField(serialDevice)
		if serial != serialSocket {
			return nodeproto.PVEProvisionResult{}, fmt.Errorf("PVE QEMU serial socket differs from the installation request")
		}
		err = driver.initializeGuest(ctx, request.Operation, request.Target, verified, request.Name,
			request.NICs, request.OS.Initialization, request.Access, request.InitialCredential, request.Timezone)
	} else {
		if actual, valid := verified.stringField("timezone"); lxcTimezone != "" && (!valid || actual != lxcTimezone) {
			return nodeproto.PVEProvisionResult{}, fmt.Errorf("PVE container timezone differs from the installation request")
		}
		err = driver.applyLXCInitialCredential(ctx, *target, verified.Digest, request.InitialCredential)
	}
	if err != nil {
		return nodeproto.PVEProvisionResult{}, err
	}
	if request.InitialCredential != nil {
		verified, err = driver.readGuestConfig(ctx, base+"/config")
		if err != nil {
			return nodeproto.PVEProvisionResult{}, err
		}
	}
	isolation, err := driver.pveIsolationMatches(ctx, base, request.NICs)
	if err != nil {
		return nodeproto.PVEProvisionResult{}, err
	}
	if !isolation {
		return nodeproto.PVEProvisionResult{}, provider.ErrOwnershipConflict
	}
	return provisionResult(verified, request)
}

// Configure applies one complete typed PVE guest configuration. The current
// digest, pending state, config lock, HA state, and confirmed plan are checked
// immediately before the single optimistic write.
func (driver *Driver) Configure(ctx context.Context, request nodeproto.PVEConfigureRequest) (nodeproto.PVEConfigureResult, error) {
	if err := request.Validate(); err != nil || request.Target.PVE == nil {
		return nodeproto.PVEConfigureResult{}, provider.ErrInvalidTarget
	}
	planDigest, err := nodeproto.PVEConfigurationPlanDigest(request.Target, request.ExpectedDigest, request.Desired)
	if err != nil || planDigest != request.PlanDigest {
		return nodeproto.PVEConfigureResult{}, provider.ErrConfigChanged
	}
	if err := driver.requireWriteReady(ctx); err != nil {
		return nodeproto.PVEConfigureResult{}, err
	}
	target := request.Target.PVE
	base := "/nodes/" + driver.nodeName + "/" + string(target.GuestType) + "/" +
		strconv.FormatUint(uint64(target.VMID), 10)
	config, err := driver.readGuestConfig(ctx, base+"/config")
	if err != nil {
		return nodeproto.PVEConfigureResult{}, err
	}
	if config.Digest != request.ExpectedDigest {
		return nodeproto.PVEConfigureResult{}, provider.ErrConfigChanged
	}
	if lock, err := config.configLock(); err != nil {
		return nodeproto.PVEConfigureResult{}, err
	} else if lock != "" {
		return nodeproto.PVEConfigureResult{}, provider.ErrProviderBusy
	}
	if pending, err := driver.hasPendingConfiguration(ctx, base+"/pending"); err != nil {
		return nodeproto.PVEConfigureResult{}, err
	} else if pending {
		return nodeproto.PVEConfigureResult{}, provider.ErrProviderBusy
	}
	if transitioning, err := driver.inHATransition(ctx, target.GuestType, target.VMID); err != nil {
		return nodeproto.PVEConfigureResult{}, err
	} else if transitioning {
		return nodeproto.PVEConfigureResult{}, provider.ErrProviderBusy
	}
	tags, err := desiredPVETags(request.Desired)
	if err != nil {
		return nodeproto.PVEConfigureResult{}, provider.ErrInvalidTarget
	}
	arguments, err := configureArguments(base+"/config", config.Digest, tags, request.Desired)
	if err != nil {
		return nodeproto.PVEConfigureResult{}, provider.ErrInvalidTarget
	}
	if _, err := driver.run(ctx, arguments, nil); err != nil {
		return nodeproto.PVEConfigureResult{}, errors.Join(provider.ErrWriteUncertain, err)
	}
	verified, err := driver.readGuestConfig(ctx, base+"/config")
	if err != nil {
		return nodeproto.PVEConfigureResult{}, errors.Join(provider.ErrWriteUncertain, err)
	}
	if !verified.matches(request.Desired) {
		return nodeproto.PVEConfigureResult{}, errors.Join(provider.ErrWriteUncertain, provider.ErrConfigChanged)
	}
	result := nodeproto.PVEConfigureResult{ConfigurationDigest: verified.Digest}
	if !pveDigestPattern.MatchString(result.ConfigurationDigest) {
		return nodeproto.PVEConfigureResult{}, fmt.Errorf("%w: PVE configuration result is invalid", provider.ErrWriteUncertain)
	}
	return result, nil
}

// Configuration returns the current typed PVE source-of-truth without
// persisting a second desired config on the Manager.
func (driver *Driver) Configuration(ctx context.Context, request nodeproto.PVEConfigurationGetRequest) (nodeproto.PVEConfigurationSnapshot, error) {
	if request.Validate() != nil || request.Target.PVE == nil {
		return nodeproto.PVEConfigurationSnapshot{}, provider.ErrInvalidTarget
	}
	target := request.Target.PVE
	base := "/nodes/" + driver.nodeName + "/" + string(target.GuestType) + "/" +
		strconv.FormatUint(uint64(target.VMID), 10)
	config, err := driver.readGuestConfig(ctx, base+"/config")
	if err != nil {
		return nodeproto.PVEConfigurationSnapshot{}, err
	}
	current, err := config.serverSpec(target.GuestType)
	if err != nil {
		return nodeproto.PVEConfigurationSnapshot{}, err
	}
	pending, err := driver.pendingConfiguration(ctx, base+"/pending")
	if err != nil {
		return nodeproto.PVEConfigurationSnapshot{}, err
	}
	lock, err := config.configLock()
	if err != nil {
		return nodeproto.PVEConfigurationSnapshot{}, err
	}
	haState, _, err := driver.haState(ctx, target.GuestType, target.VMID)
	if err != nil {
		return nodeproto.PVEConfigurationSnapshot{}, err
	}
	snapshot := nodeproto.PVEConfigurationSnapshot{
		Current: current, ConfigurationDigest: config.Digest, PendingFields: pending,
		ConfigLock: lock, HAState: haState, CapturedAt: time.Now().UTC(),
	}
	if err := snapshot.Validate(); err != nil {
		return nodeproto.PVEConfigurationSnapshot{}, fmt.Errorf("PVE configuration snapshot is invalid: %w", err)
	}
	return snapshot, nil
}

// ServerAddresses reads only the fixed QEMU guest-agent network endpoint. It
// does not expose arbitrary guest-agent commands or perform N+1 inventory reads.
func (driver *Driver) ServerAddresses(ctx context.Context,
	request nodeproto.ServerAddressesRequest) (nodeproto.ServerAddressesResponse, error) {
	if request.Validate() != nil || request.Target.PVE == nil ||
		request.Target.PVE.GuestType != domain.PVEGuestTypeQEMU {
		return nodeproto.ServerAddressesResponse{}, provider.ErrInvalidTarget
	}
	target := request.Target.PVE
	base := "/nodes/" + driver.nodeName + "/qemu/" + strconv.FormatUint(uint64(target.VMID), 10)
	path := base + "/agent/network-get-interfaces"
	if err := driver.requireSchema(ctx, "get", path); err != nil {
		return nodeproto.ServerAddressesResponse{}, provider.ErrCapabilityMissing
	}
	raw, err := driver.get(ctx, path)
	if err != nil {
		return nodeproto.ServerAddressesResponse{}, err
	}
	var observed []guestAgentInterface
	if err := decodeData(raw, &observed); err != nil || len(observed) > 64 {
		return nodeproto.ServerAddressesResponse{}, fmt.Errorf("PVE Guest Agent network response is invalid")
	}
	interfaces := make([]nodeproto.GuestNetworkInterface, 0, len(observed))
	for _, item := range observed {
		if !pveGuestInterfacePattern.MatchString(item.Name) || len(item.IPAddresses) > 64 {
			return nodeproto.ServerAddressesResponse{}, fmt.Errorf("PVE Guest Agent interface is invalid")
		}
		mac := ""
		if item.HardwareAddress != "" {
			parsed, parseErr := net.ParseMAC(item.HardwareAddress)
			if parseErr != nil || len(parsed) != 6 {
				return nodeproto.ServerAddressesResponse{}, fmt.Errorf("PVE Guest Agent MAC is invalid")
			}
			mac = net.HardwareAddr(parsed).String()
		}
		addresses := make([]string, 0, len(item.IPAddresses))
		seen := make(map[string]struct{}, len(item.IPAddresses))
		for _, value := range item.IPAddresses {
			address, parseErr := netip.ParseAddr(value.Address)
			bits := address.BitLen()
			if parseErr != nil || address.Zone() != "" || uint64(value.Prefix) > uint64(bits) ||
				(value.Type == "ipv4") != address.Is4() ||
				(value.Type != "ipv4" && value.Type != "ipv6") {
				return nodeproto.ServerAddressesResponse{}, fmt.Errorf("PVE Guest Agent address is invalid")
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
	response := nodeproto.ServerAddressesResponse{
		Target: request.Target, BindingGeneration: request.BindingGeneration,
		Source: "qemu_guest_agent", Interfaces: interfaces, CapturedAt: time.Now().UTC(),
	}
	if err := response.Validate(); err != nil {
		return nodeproto.ServerAddressesResponse{}, fmt.Errorf("PVE Guest Agent network response is invalid: %w", err)
	}
	return response, nil
}

// OpenConsole opens a local PVE VNC or QEMU serial proxy for the target.
// Only VNC sends a short-lived RFB password to the Panel.
func (driver *Driver) OpenConsole(ctx context.Context, request nodeproto.ConsoleOpenRequest) (net.Conn, nodeproto.ConsoleOpenResponse, error) {
	if request.Validate() != nil || request.Target.PVE == nil {
		return nil, nodeproto.ConsoleOpenResponse{}, provider.ErrInvalidTarget
	}
	target := request.Target.PVE
	base := "/nodes/" + driver.nodeName + "/" + string(target.GuestType) + "/" +
		strconv.FormatUint(uint64(target.VMID), 10)
	if err := driver.requireWriteReady(ctx); err != nil {
		return nil, nodeproto.ConsoleOpenResponse{}, err
	}
	if request.Serial {
		return driver.openSerialConsole(ctx, base, request)
	}
	raw, err := driver.run(ctx, []string{
		"create", base + "/vncproxy", "--websocket", "1",
		"--output-format", "json",
	}, nil)
	if err != nil {
		return nil, nodeproto.ConsoleOpenResponse{}, err
	}
	var proxy struct {
		Port   pveUint `json:"port"`
		Ticket string  `json:"ticket"`
	}
	if err := decodeData(raw, &proxy); err != nil || proxy.Port < 5900 || proxy.Port > 5999 || proxy.Ticket == "" {
		return nil, nodeproto.ConsoleOpenResponse{}, fmt.Errorf("PVE Console proxy response is invalid")
	}
	response := nodeproto.ConsoleOpenResponse{
		Target: request.Target, BindingGeneration: request.BindingGeneration, Password: proxy.Ticket,
	}
	if response.Validate() != nil {
		return nil, nodeproto.ConsoleOpenResponse{}, fmt.Errorf("PVE Console proxy response is invalid")
	}
	connection, err := driver.dial(ctx, "tcp", net.JoinHostPort("localhost", strconv.Itoa(int(proxy.Port))))
	if err != nil {
		return nil, nodeproto.ConsoleOpenResponse{}, fmt.Errorf("PVE Console proxy is unavailable")
	}
	return connection, response, nil
}

// ResetPassword updates supported initialization configuration and attempts an
// online change. Secrets cross process boundaries only on inherited input.
func (driver *Driver) ResetPassword(ctx context.Context, request nodeproto.PasswordResetRequest) (nodeproto.PasswordResetResult, error) {
	var result nodeproto.PasswordResetResult
	if request.Validate() != nil {
		return result, provider.ErrInvalidTarget
	}
	target := request.Target.PVE
	if target == nil || driver.protected == nil {
		return result, provider.ErrCapabilityMissing
	}
	if err := driver.requireWriteReady(ctx); err != nil {
		return result, err
	}
	located, err := driver.LocateBackend(ctx, nodeproto.PVEBackendLocateRequest{
		GuestType: target.GuestType, VMID: target.VMID,
	})
	if err != nil {
		return result, err
	}
	if !located.Exists || located.NodeName != driver.nodeName || located.Backend == nil ||
		located.Backend.Power != domain.PowerStateRunning && located.Backend.Power != domain.PowerStateStopped {
		return result, provider.ErrConfigChanged
	}
	capabilities, err := driver.protected.ProbeProtected(ctx, driver.nodeName)
	if err != nil {
		return result, provider.ErrCapabilityMissing
	}
	if target.GuestType == domain.PVEGuestTypeQEMU && !request.Crypted {
		prepared, err := driver.preparePasswordInitialization(ctx, request)
		if err != nil {
			return result, err
		}
		if prepared {
			result.Application = "next_boot"
		}
	}
	kind := ProtectedQEMUGuestPassword
	available := capabilities.QEMUGuestPassword
	if target.GuestType == domain.PVEGuestTypeLXC {
		kind = ProtectedLXCGuestPassword
		available = capabilities.LXCGuestPassword
	}
	if !available || located.Backend.Power != domain.PowerStateRunning {
		if result.Application == "next_boot" {
			return result, nil
		}
		return result, provider.ErrCapabilityMissing
	}
	if err := driver.protected.ApplyProtected(ctx, ProtectedRequest{
		Kind: kind, Node: driver.nodeName, VMID: target.VMID,
		Username: request.Username, Crypted: request.Crypted,
	}, request.Password); err != nil {
		if result.Application == "next_boot" {
			return result, nil
		}
		return result, fmt.Errorf("protected PVE password reset failed")
	}
	result.Application = "online"
	return result, nil
}

// MapMeter resolves platform NIC identity to the fixed PVE host-side tap/veth
// convention and validates it against the database-bound guest configuration before
// reading rtnetlink stats64. The returned counters use Server direction:
// Server ingress is host-link TX and Server egress is host-link RX.
func (driver *Driver) MapMeter(ctx context.Context, request nodeproto.MeterMapRequest) (nodeproto.MeterMapping, error) {
	if request.Validate() != nil || request.Target.PVE == nil {
		return nodeproto.MeterMapping{}, provider.ErrInvalidTarget
	}
	target := request.Target.PVE
	base := "/nodes/" + driver.nodeName + "/" + string(target.GuestType) + "/" +
		strconv.FormatUint(uint64(target.VMID), 10)
	config, err := driver.readGuestConfig(ctx, base+"/config")
	if err != nil {
		return nodeproto.MeterMapping{}, err
	}
	for _, nic := range request.NICs {
		if _, err := meterNICFields(config, target.GuestType, nic.DeviceIndex, nic.MAC); err != nil {
			return nodeproto.MeterMapping{}, err
		}
	}
	statusRaw, err := driver.get(ctx, base+"/status/current")
	if err != nil {
		return nodeproto.MeterMapping{}, err
	}
	var status struct {
		Status string `json:"status"`
	}
	if err := decodeData(statusRaw, &status); err != nil || status.Status != "running" && status.Status != "stopped" {
		return nodeproto.MeterMapping{}, fmt.Errorf("PVE guest status response is invalid")
	}
	response := nodeproto.MeterMapping{Running: status.Status == "running"}
	if !response.Running {
		return response, nil
	}
	links, err := driver.readLinks()
	if err != nil {
		return nodeproto.MeterMapping{}, err
	}
	response.Links = make([]nodeproto.MeterLink, 0, len(request.NICs))
	for _, nic := range request.NICs {
		name := domain.PVENICTarget(target.GuestType, target.VMID, nic.DeviceIndex)
		snapshot, ok := links[name]
		if !ok {
			return nodeproto.MeterMapping{}, fmt.Errorf("PVE Meter interface %q is unavailable", name)
		}
		interfaceMAC, err := net.ParseMAC(snapshot.LinkMAC)
		if err != nil || len(interfaceMAC) != 6 {
			return nodeproto.MeterMapping{}, fmt.Errorf("PVE Meter interface MAC is unavailable")
		}
		calibrationID := domain.MeterCalibrationPVEQEMUTapBridge
		if target.GuestType == domain.PVEGuestTypeLXC {
			calibrationID = domain.MeterCalibrationPVELXCVethBridge
		}
		if err := linkstats.ValidateMeterPoint(snapshot, string(calibrationID)); err != nil {
			return nodeproto.MeterMapping{}, fmt.Errorf("PVE Meter interface is not calibrated: %w", err)
		}
		response.Links = append(response.Links, nodeproto.MeterLink{
			NICID: nic.NICID, DeviceIndex: nic.DeviceIndex, NetworkNS: "root",
			InterfaceIndex: snapshot.Index, NICMAC: nic.MAC,
			InterfaceMAC: net.HardwareAddr(interfaceMAC).String(), DiagnosticName: snapshot.Name,
			CounterMap: "host_rx_server_egress", CalibrationID: calibrationID,
			IngressBytes: domain.Bytes(snapshot.TXBytes), EgressBytes: domain.Bytes(snapshot.RXBytes),
			ObservedAt: snapshot.ObservedAt, MonotonicNanos: snapshot.MonotonicNanos,
		})
	}
	return response, nil
}

// ApplyUsageEnforcement updates only platform-owned NIC policy fields through
// the typed local PVE configuration endpoint and its digest CAS.
func (driver *Driver) ApplyUsageEnforcement(ctx context.Context, request nodeproto.UsageEnforcementRequest) (nodeproto.UsageEnforcementResult, error) {
	if request.Validate() != nil || request.Target.PVE == nil {
		return nodeproto.UsageEnforcementResult{}, provider.ErrInvalidTarget
	}
	target := request.Target.PVE
	base := "/nodes/" + driver.nodeName + "/" + string(target.GuestType) + "/" +
		strconv.FormatUint(uint64(target.VMID), 10)
	config, err := driver.readGuestConfig(ctx, base+"/config")
	if err != nil {
		return nodeproto.UsageEnforcementResult{}, err
	}
	if matches, err := pveUsagePolicyMatches(config, target.GuestType, request.NICs); err != nil {
		return nodeproto.UsageEnforcementResult{}, err
	} else if matches {
		return pveUsageEnforcementResult(request), nil
	}
	if err := driver.requireWriteReady(ctx); err != nil {
		return nodeproto.UsageEnforcementResult{}, err
	}
	arguments := []string{"set", base + "/config"}
	for _, nic := range request.NICs {
		raw, err := pveConfiguredNICValue(config, nic.DeviceIndex)
		if err != nil {
			return nodeproto.UsageEnforcementResult{}, provider.ErrOwnershipConflict
		}
		value := applyPVEUsageNICPolicy(raw, nic)
		arguments = append(arguments, "--net"+strconv.Itoa(int(nic.DeviceIndex)), value)
	}
	arguments = append(arguments, "--digest", config.Digest, "--output-format", "json")
	if _, err := driver.run(ctx, arguments, nil); err != nil {
		return nodeproto.UsageEnforcementResult{}, err
	}
	result, matches, err := driver.InspectUsageEnforcement(ctx, request)
	if err != nil {
		return nodeproto.UsageEnforcementResult{}, err
	}
	if !matches {
		return nodeproto.UsageEnforcementResult{}, provider.ErrConfigChanged
	}
	return result, nil
}

// InspectUsageEnforcement proves the persisted PVE NIC state without writing.
func (driver *Driver) InspectUsageEnforcement(ctx context.Context, request nodeproto.UsageEnforcementRequest) (nodeproto.UsageEnforcementResult, bool, error) {
	if request.Validate() != nil || request.Target.PVE == nil {
		return nodeproto.UsageEnforcementResult{}, false, provider.ErrInvalidTarget
	}
	target := request.Target.PVE
	base := "/nodes/" + driver.nodeName + "/" + string(target.GuestType) + "/" +
		strconv.FormatUint(uint64(target.VMID), 10)
	config, err := driver.readGuestConfig(ctx, base+"/config")
	if err != nil {
		return nodeproto.UsageEnforcementResult{}, false, err
	}
	matches, err := pveUsagePolicyMatches(config, target.GuestType, request.NICs)
	if err != nil {
		return nodeproto.UsageEnforcementResult{}, false, err
	}
	return pveUsageEnforcementResult(request), matches, nil
}

func pveUsageEnforcementResult(request nodeproto.UsageEnforcementRequest) nodeproto.UsageEnforcementResult {
	return nodeproto.UsageEnforcementResult{Target: request.Target,
		BindingGeneration: request.BindingGeneration, CycleID: request.CycleID,
		Effect: request.Effect, NICs: slices.Clone(request.NICs)}
}

func pveConfiguredNICValue(config guestConfigView, index uint8) (string, error) {
	raw, exists := config.Fields["net"+strconv.Itoa(int(index))]
	if !exists {
		return "", fmt.Errorf("PVE NIC configuration is absent")
	}
	var value string
	if json.Unmarshal(raw, &value) != nil || value == "" || strings.ContainsAny(value, "\x00\r\n") {
		return "", fmt.Errorf("PVE NIC configuration is invalid")
	}
	return value, nil
}

// The digest-checked configuration has already been verified by pveUsagePolicyMatches.
func applyPVEUsageNICPolicy(value string, desired nodeproto.UsageEnforcementNIC) string {
	var output []string
	for part := range strings.SplitSeq(value, ",") {
		key, _, _ := strings.Cut(strings.TrimSpace(part), "=")
		if key != "rate" && key != "link_down" {
			output = append(output, part)
		}
	}
	if desired.RateLimitBPS != 0 {
		output = append(output, "rate="+formatPVERate(desired.RateLimitBPS))
	}
	if desired.Disconnected {
		output = append(output, "link_down=1")
	}
	return strings.Join(output, ",")
}

func pveUsagePolicyMatches(config guestConfigView, guestType domain.PVEGuestType,
	desired []nodeproto.UsageEnforcementNIC) (bool, error) {
	matches := true
	for _, nic := range desired {
		fields, err := meterNICFields(config, guestType, nic.DeviceIndex, nic.MAC)
		if err != nil {
			return false, err
		}
		rate := domain.Bytes(0)
		if fields["rate"] != "" {
			value, err := parsePVERate(fields["rate"])
			if err != nil {
				return false, fmt.Errorf("PVE NIC rate is invalid")
			}
			rate = value
		}
		linkDown := fields["link_down"] == "1"
		if fields["link_down"] != "" && fields["link_down"] != "0" && fields["link_down"] != "1" {
			return false, fmt.Errorf("PVE NIC link state is invalid")
		}
		if rate != nic.RateLimitBPS || linkDown != nic.Disconnected {
			matches = false
		}
	}
	return matches, nil
}

func meterNICFields(config guestConfigView, kind domain.PVEGuestType, index uint8, expectedMAC string) (map[string]string, error) {
	value, err := pveConfiguredNICValue(config, index)
	if err != nil {
		return nil, provider.ErrOwnershipConflict
	}
	fields, err := pveOptionFields(value)
	if err != nil {
		return nil, provider.ErrOwnershipConflict
	}
	model, mac, err := pveNICIdentity(kind, fields)
	if err != nil || mac != expectedMAC {
		return nil, provider.ErrOwnershipConflict
	}
	if kind == domain.PVEGuestTypeQEMU && model != "virtio" && model != "e1000" {
		return nil, provider.ErrCapabilityMissing
	}
	return fields, nil
}

func provisionResult(config guestConfigView, request nodeproto.PVEProvisionRequest) (nodeproto.PVEProvisionResult, error) {
	if request.Target.PVE.GuestType == domain.PVEGuestTypeQEMU && !validPVEProvisionBoot(config, request) {
		return nodeproto.PVEProvisionResult{}, fmt.Errorf("PVE boot hardware differs from the image contract")
	}
	disk := provisionSystemDisk(request)
	if request.Target.PVE.GuestType == domain.PVEGuestTypeQEMU {
		qos, err := config.diskQoS(disk)
		if err != nil || qos != request.SystemDiskQoS {
			return nodeproto.PVEProvisionResult{}, fmt.Errorf("PVE system disk QoS differs from the delivery contract")
		}
	}
	if !pveProvisionAccessMatches(config, request) {
		return nodeproto.PVEProvisionResult{}, fmt.Errorf("PVE SSH access differs from the delivery contract")
	}
	backendID, err := config.diskBackendID(disk)
	if err != nil {
		return nodeproto.PVEProvisionResult{}, err
	}
	result := nodeproto.PVEProvisionResult{SystemVolumeBackendID: backendID}
	if err := result.Validate(); err != nil {
		return nodeproto.PVEProvisionResult{}, fmt.Errorf("PVE system disk backend identity is invalid")
	}
	return result, nil
}

func pveProvisionAccessMatches(config guestConfigView, request nodeproto.PVEProvisionRequest) bool {
	if request.Target.PVE.GuestType == domain.PVEGuestTypeQEMU {
		upgrades, valid := config.boolField("ciupgrade")
		if _, exists := config.Fields["ciupgrade"]; !exists || !valid || upgrades {
			return false
		}
	}
	if request.Access == nil && request.InitialCredential == nil {
		return true
	}
	if request.Target.PVE.GuestType != domain.PVEGuestTypeQEMU {
		return request.Access == nil && request.InitialCredential != nil
	}
	expectedUser := ""
	if request.Access != nil {
		expectedUser = request.Access.Username
	}
	if request.InitialCredential != nil {
		if expectedUser != "" && expectedUser != request.InitialCredential.Username {
			return false
		}
		expectedUser = request.InitialCredential.Username
	}
	var user string
	if raw, exists := config.Fields["ciuser"]; !exists || json.Unmarshal(raw, &user) != nil ||
		user != expectedUser {
		return false
	}
	if request.Access == nil {
		return true
	}
	var rawKeys string
	if raw, exists := config.Fields["sshkeys"]; !exists || json.Unmarshal(raw, &rawKeys) != nil {
		return false
	}
	actual, ok := canonicalPVECloudInitKeys(rawKeys)
	if !ok {
		decoded, err := url.QueryUnescape(rawKeys)
		if err != nil {
			return false
		}
		actual, ok = canonicalPVECloudInitKeys(decoded)
	}
	return ok && slices.Equal(actual, request.Access.PublicKeys)
}

func canonicalPVECloudInitKeys(raw string) ([]string, bool) {
	actual := make([]string, 0, 10)
	for line := range strings.SplitSeq(raw, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		canonical, _, err := domain.NormalizeSSHPublicKey(line)
		if err != nil {
			return nil, false
		}
		actual = append(actual, canonical)
	}
	return actual, len(actual) != 0
}

func validPVEProvisionBoot(config guestConfigView, request nodeproto.PVEProvisionRequest) bool {
	return validPVECloudInitDisk(config, request.Source.Storage, request.OS.Architecture) &&
		validPVEImageFirmware(config, nodeproto.PVEImageImportTarget{
			Storage: request.Source.Storage, Architecture: request.OS.Architecture,
			Firmware: request.OS.Firmware,
		})
}

func (driver *Driver) validateProvisionSource(ctx context.Context, request nodeproto.PVEProvisionRequest) error {
	raw, err := driver.get(ctx, "/cluster/resources", "--type", "vm")
	if err != nil {
		return err
	}
	var resources []guestResource
	if err := decodeData(raw, &resources); err != nil {
		return fmt.Errorf("PVE guest inventory response is invalid")
	}
	sourceFound := false
	for _, resource := range resources {
		if uint32(resource.VMID) == request.Target.PVE.VMID {
			return provider.ErrOwnershipConflict
		}
		if uint32(resource.VMID) == request.Source.VMID && resource.Type == string(request.Source.GuestType) &&
			resource.Node == driver.nodeName && bool(resource.Template) {
			sourceFound = true
		}
	}
	if !sourceFound {
		return provider.ErrInvalidTarget
	}
	return nil
}

type guestConfigView struct {
	Tags   string
	Digest string
	Fields map[string]json.RawMessage
}

func (driver *Driver) readGuestConfig(ctx context.Context, path string, extra ...string) (guestConfigView, error) {
	raw, err := driver.get(ctx, path, extra...)
	if err != nil {
		return guestConfigView{}, err
	}
	fields := make(map[string]json.RawMessage)
	if err := json.Unmarshal(unwrapData(raw), &fields); err != nil {
		return guestConfigView{}, fmt.Errorf("PVE guest config response is invalid")
	}
	var config guestConfigView
	config.Fields = fields
	if value, exists := fields["tags"]; exists && json.Unmarshal(value, &config.Tags) != nil {
		return guestConfigView{}, fmt.Errorf("PVE guest tags are invalid")
	}
	if value, exists := fields["digest"]; !exists || json.Unmarshal(value, &config.Digest) != nil ||
		!pveDigestPattern.MatchString(config.Digest) {
		return guestConfigView{}, fmt.Errorf("PVE guest config digest is invalid")
	}
	return config, nil
}

func (config guestConfigView) configLock() (string, error) {
	raw, exists := config.Fields["lock"]
	if !exists || string(raw) == "null" {
		return "", nil
	}
	var lock string
	if err := json.Unmarshal(raw, &lock); err != nil {
		return "", fmt.Errorf("PVE guest config lock is invalid")
	}
	if len(lock) > 128 || strings.ContainsAny(lock, "\x00\r\n") {
		return "", fmt.Errorf("PVE guest config lock is invalid")
	}
	return lock, nil
}

func (config guestConfigView) serverSpec(guestType domain.PVEGuestType) (domain.ServerSpec, error) {
	description, descriptionOK := config.stringField("description")
	cores, coresOK := config.uintField("cores")
	memory, memoryOK := config.uintField("memory")
	onBoot, onBootOK := config.boolField("onboot")
	if !descriptionOK || !coresOK || !memoryOK || !onBootOK || cores > uint64(^uint32(0)) || memory > 1<<30 {
		return domain.ServerSpec{}, fmt.Errorf("PVE guest configuration is invalid")
	}
	tags := ordinaryPVETagList(config.Tags)
	var spec domain.ServerSpec
	switch guestType {
	case domain.PVEGuestTypeQEMU:
		name, nameOK := config.stringField("name")
		agent, agentOK := config.agentEnabled()
		cpuType, cpuTypeOK := config.cpuType()
		if !nameOK || !agentOK || !cpuTypeOK {
			return domain.ServerSpec{}, fmt.Errorf("PVE QEMU configuration is invalid")
		}
		spec = domain.ServerSpec{Kind: domain.ServerKindPVEQEMU, Name: name, PVEQEMU: &domain.PVEQEMUSpec{QEMU: domain.QEMUSpec{
			Description: description, Tags: tags, VCPUs: uint32(cores),
			MemoryBytes: domain.Bytes(memory * (1 << 20)), CPUType: cpuType,
			OnBoot: onBoot, GuestAgent: agent,
		}}}
	case domain.PVEGuestTypeLXC:
		hostname, hostnameOK := config.stringField("hostname")
		swap, swapOK := config.uintField("swap")
		if !hostnameOK || !swapOK || swap > 1<<30 {
			return domain.ServerSpec{}, fmt.Errorf("PVE LXC configuration is invalid")
		}
		spec = domain.ServerSpec{Kind: domain.ServerKindPVELXC, Name: hostname, PVELXC: &domain.PVELXCSpec{
			Description: description, Tags: tags, Cores: uint32(cores),
			MemoryBytes: domain.Bytes(memory * (1 << 20)), SwapBytes: domain.Bytes(swap * (1 << 20)), OnBoot: onBoot,
		}}
	default:
		return domain.ServerSpec{}, provider.ErrInvalidTarget
	}
	if err := spec.Validate(); err != nil {
		return domain.ServerSpec{}, fmt.Errorf("PVE guest configuration is invalid: %w", err)
	}
	return spec, nil
}

func (config guestConfigView) matches(desired domain.ServerSpec) bool {
	switch desired.Kind {
	case domain.ServerKindPVEQEMU:
		qemu := desired.PVEQEMU.QEMU
		name, nameOK := config.stringField("name")
		description, descriptionOK := config.stringField("description")
		cores, coresOK := config.uintField("cores")
		memory, memoryOK := config.uintField("memory")
		onBoot, onBootOK := config.boolField("onboot")
		agent, agentOK := config.agentEnabled()
		cpuType, cpuTypeOK := config.cpuType()
		return nameOK && descriptionOK && coresOK && memoryOK && onBootOK && agentOK && cpuTypeOK &&
			name == desired.Name && description == qemu.Description && cores == uint64(qemu.VCPUs) &&
			memory == uint64(qemu.MemoryBytes)/(1<<20) && onBoot == qemu.OnBoot &&
			agent == qemu.GuestAgent && cpuType == publicPVECPUType(qemu.CPUType) &&
			samePVETags(config.Tags, qemu.Tags)
	case domain.ServerKindPVELXC:
		container := desired.PVELXC
		hostname, hostnameOK := config.stringField("hostname")
		description, descriptionOK := config.stringField("description")
		cores, coresOK := config.uintField("cores")
		memory, memoryOK := config.uintField("memory")
		swap, swapOK := config.uintField("swap")
		onBoot, onBootOK := config.boolField("onboot")
		return hostnameOK && descriptionOK && coresOK && memoryOK && swapOK && onBootOK &&
			hostname == desired.Name && description == container.Description &&
			cores == uint64(container.Cores) && memory == uint64(container.MemoryBytes)/(1<<20) &&
			swap == uint64(container.SwapBytes)/(1<<20) && onBoot == container.OnBoot &&
			samePVETags(config.Tags, container.Tags)
	default:
		return false
	}
}

func (config guestConfigView) cpuType() (string, bool) {
	raw, exists := config.Fields["cpu"]
	if !exists || string(raw) == "null" {
		return "kvm64", true
	}
	var value string
	if json.Unmarshal(raw, &value) != nil || value == "" || len(value) > 2048 ||
		strings.ContainsAny(value, "\x00\r\n") {
		return "", false
	}
	var cpuType string
	for index, field := range strings.Split(value, ",") {
		field = strings.TrimSpace(field)
		key, setting, explicit := strings.Cut(field, "=")
		if explicit {
			if key != "cputype" {
				continue
			}
			if cpuType != "" {
				return "", false
			}
			cpuType = setting
			continue
		}
		if index == 0 {
			cpuType = field
		}
	}
	cpuType = publicPVECPUType(cpuType)
	return cpuType, domain.ValidCPUType(cpuType)
}

// qemuArchitecture follows PVE's get_vm_arch: omission selects the local Host.
func (config guestConfigView) qemuArchitecture() (string, bool) {
	if _, exists := config.Fields["arch"]; exists {
		return config.stringField("arch")
	}
	switch runtime.GOARCH {
	case "amd64":
		return "x86_64", true
	case "arm64":
		return "aarch64", true
	default:
		return "", false
	}
}

func (config guestConfigView) stringField(name string) (string, bool) {
	raw, exists := config.Fields[name]
	if !exists || string(raw) == "null" {
		return "", true
	}
	var value string
	if json.Unmarshal(raw, &value) != nil {
		return "", false
	}
	return value, true
}

func (config guestConfigView) uintField(name string) (uint64, bool) {
	raw, exists := config.Fields[name]
	if !exists {
		return 0, true
	}
	var value pveUint
	if value.UnmarshalJSON(raw) != nil {
		return 0, false
	}
	return uint64(value), true
}

func (config guestConfigView) boolField(name string) (bool, bool) {
	raw, exists := config.Fields[name]
	if !exists {
		return false, true
	}
	var value pveBool
	if value.UnmarshalJSON(raw) != nil {
		return false, false
	}
	return bool(value), true
}

func (config guestConfigView) agentEnabled() (bool, bool) {
	value, valid := config.stringField("agent")
	if !valid {
		return false, false
	}
	if value == "" {
		return false, true
	}
	for _, part := range strings.Split(value, ",") {
		part = strings.TrimSpace(part)
		if part == "1" || part == "enabled=1" {
			return true, true
		}
		if part == "0" || part == "enabled=0" {
			return false, true
		}
	}
	return false, false
}

func samePVETags(raw string, desired []string) bool {
	ordinary := ordinaryPVETagList(raw)
	wanted := slices.Clone(desired)
	slices.Sort(wanted)
	return slices.Equal(ordinary, wanted)
}

func ordinaryPVETagList(raw string) []string {
	parts := strings.Split(raw, ";")
	parts = slices.DeleteFunc(parts, func(part string) bool {
		return part == "" || strings.HasPrefix(part, domain.PVEMigrationTagPrefix)
	})
	slices.Sort(parts)
	return slices.Compact(parts)
}

func ordinaryPVETags(spec domain.ServerSpec) string {
	if spec.Kind == domain.ServerKindPVEQEMU && spec.PVEQEMU != nil {
		return strings.Join(spec.PVEQEMU.QEMU.Tags, ";")
	}
	if spec.Kind == domain.ServerKindPVELXC && spec.PVELXC != nil {
		return strings.Join(spec.PVELXC.Tags, ";")
	}
	return ""
}

func inspectPVEDisks(config guestConfigView, guestType domain.PVEGuestType) ([]nodeproto.PVEImportDisk, error) {
	disks := make([]nodeproto.PVEImportDisk, 0, 4)
	for device, raw := range config.Fields {
		if !pveImportDiskDevice(guestType, device) {
			continue
		}
		var value string
		if json.Unmarshal(raw, &value) != nil || value == "" {
			return nil, fmt.Errorf("PVE disk configuration is invalid")
		}
		parts := strings.Split(value, ",")
		if len(parts) == 0 {
			return nil, fmt.Errorf("PVE disk configuration is invalid")
		}
		options := make(map[string]string, len(parts)-1)
		for _, part := range parts[1:] {
			key, option, found := strings.Cut(strings.TrimSpace(part), "=")
			if !found || key == "" {
				continue
			}
			if _, duplicate := options[key]; duplicate {
				return nil, fmt.Errorf("PVE disk option is duplicated")
			}
			options[key] = option
		}
		if options["media"] == "cdrom" || strings.Contains(parts[0], "cloudinit") || isInitializationDisk(value) {
			continue
		}
		backendID := strings.TrimSpace(parts[0])
		storage, _, found := strings.Cut(backendID, ":")
		if !found || !pveStorageIDPattern.MatchString(storage) || len(backendID) > 512 ||
			strings.ContainsAny(backendID, "\x00\r\n") || strings.Contains(backendID, "..") {
			return nil, fmt.Errorf("PVE disk backend identity is unsupported")
		}
		size, err := parsePVESize(options["size"])
		if err != nil || size == 0 {
			return nil, fmt.Errorf("PVE disk size is unavailable")
		}
		disks = append(disks, nodeproto.PVEImportDisk{
			Device: device, Storage: storage, BackendObjectID: backendID, Role: "data", SizeBytes: size,
		})
	}
	if len(disks) == 0 || len(disks) > 32 {
		return nil, fmt.Errorf("PVE guest has no supported disk set")
	}
	slices.SortFunc(disks, func(left, right nodeproto.PVEImportDisk) int {
		return strings.Compare(left.Device, right.Device)
	})
	system := 0
	if guestType == domain.PVEGuestTypeLXC {
		for index := range disks {
			if disks[index].Device == "rootfs" {
				system = index
				break
			}
		}
		if disks[system].Device != "rootfs" {
			return nil, fmt.Errorf("PVE LXC rootfs is unavailable")
		}
	} else {
		for _, preferred := range []string{"scsi0", "virtio0", "sata0", "ide0"} {
			for index := range disks {
				if disks[index].Device == preferred {
					system = index
					goto selected
				}
			}
		}
	}
selected:
	disks[system].Role = "system"
	return disks, nil
}

func inspectPVENICs(config guestConfigView, guestType domain.PVEGuestType) ([]nodeproto.PVEImportNIC, error) {
	nics := make([]nodeproto.PVEImportNIC, 0, 2)
	for index := range uint8(8) {
		nic, fields, err := pveDevice(config, guestType, index)
		if err != nil {
			return nil, err
		}
		if fields == nil {
			continue
		}
		nics = append(nics, nodeproto.PVEImportNIC{
			DeviceIndex: index, MAC: nic.MAC, Bridge: nic.Bridge, VLANID: nic.VLANID,
			Firewall: nic.Firewall, RateLimitBPS: nic.Rate.Ingress.AverageBPS, Queues: nic.Rate.Queues,
		})
	}
	if len(nics) == 0 {
		return nil, fmt.Errorf("PVE guest has no supported NIC")
	}
	return nics, nil
}

func pveImportDiskDevice(guestType domain.PVEGuestType, device string) bool {
	if guestType == domain.PVEGuestTypeLXC {
		return device == "rootfs" || pveLXCMountPattern.MatchString(device)
	}
	return pveQEMUDiskPattern.MatchString(device)
}

func desiredPVETags(desired domain.ServerSpec) (string, error) {
	var tags []string
	switch desired.Kind {
	case domain.ServerKindPVEQEMU:
		tags = desired.PVEQEMU.QEMU.Tags
	case domain.ServerKindPVELXC:
		tags = desired.PVELXC.Tags
	default:
		return "", fmt.Errorf("PVE Server kind is invalid")
	}
	return strings.Join(tags, ";"), nil
}

func (driver *Driver) hasPendingConfiguration(ctx context.Context, path string) (bool, error) {
	pending, err := driver.pendingConfiguration(ctx, path)
	return len(pending) != 0, err
}

func (driver *Driver) pendingConfiguration(ctx context.Context, path string) ([]string, error) {
	raw, err := driver.get(ctx, path)
	if err != nil {
		return nil, err
	}
	var entries []pendingConfigEntry
	if err := decodeData(raw, &entries); err != nil || len(entries) > 4096 {
		return nil, fmt.Errorf("PVE pending configuration response is invalid")
	}
	pending := make([]string, 0)
	for _, entry := range entries {
		if entry.Key == "" || len(entry.Key) > 128 || strings.ContainsAny(entry.Key, "\x00\r\n") {
			return nil, fmt.Errorf("PVE pending configuration response is invalid")
		}
		if rawValuePresent(entry.Pending) || rawTruthy(entry.Delete) {
			pending = append(pending, entry.Key)
		}
	}
	slices.Sort(pending)
	return slices.Compact(pending), nil
}

func rawValuePresent(raw json.RawMessage) bool {
	trimmed := strings.TrimSpace(string(raw))
	return trimmed != "" && trimmed != "null"
}

func rawTruthy(raw json.RawMessage) bool {
	trimmed := strings.TrimSpace(string(raw))
	return trimmed == "1" || trimmed == `"1"` || trimmed == "true"
}

func (driver *Driver) inHATransition(ctx context.Context, guestType domain.PVEGuestType, vmid uint32) (bool, error) {
	_, transition, err := driver.haState(ctx, guestType, vmid)
	return transition, err
}

func (driver *Driver) haState(ctx context.Context, guestType domain.PVEGuestType, vmid uint32) (string, bool, error) {
	path := "/cluster/ha/status/current"
	if !driver.schemaAvailable(ctx, "get", path) {
		return "", false, nil
	}
	raw, err := driver.get(ctx, path)
	if err != nil {
		return "", false, err
	}
	var services []haServiceStatus
	if err := decodeData(raw, &services); err != nil || len(services) > 100000 {
		return "", false, fmt.Errorf("PVE HA status response is invalid")
	}
	prefix := "vm:"
	if guestType == domain.PVEGuestTypeLXC {
		prefix = "ct:"
	}
	wanted := prefix + strconv.FormatUint(uint64(vmid), 10)
	for _, service := range services {
		if service.ServiceID != wanted {
			continue
		}
		stateValue := service.Status
		if stateValue == "" {
			stateValue = service.State
		}
		if len(stateValue) > 128 || strings.ContainsAny(stateValue, "\x00\r\n") {
			return "", false, fmt.Errorf("PVE HA status response is invalid")
		}
		for _, state := range []string{service.Status, service.State, service.Request} {
			state = strings.ToLower(state)
			if strings.Contains(state, "migrat") || strings.Contains(state, "relocat") ||
				strings.Contains(state, "fenc") || strings.Contains(state, "queue") ||
				strings.Contains(state, "error") || strings.Contains(state, "freeze") {
				return stateValue, true, nil
			}
		}
		return stateValue, false, nil
	}
	return "", false, nil
}

func (config guestConfigView) diskSize(disk string) (domain.Bytes, error) {
	raw, exists := config.Fields[disk]
	if !exists {
		return 0, fmt.Errorf("PVE system disk is absent")
	}
	var value string
	if err := json.Unmarshal(raw, &value); err != nil {
		return 0, fmt.Errorf("PVE system disk config is invalid")
	}
	for _, part := range strings.Split(value, ",") {
		part = strings.TrimSpace(part)
		if strings.HasPrefix(part, "size=") {
			return parsePVESize(strings.TrimPrefix(part, "size="))
		}
	}
	return 0, fmt.Errorf("PVE system disk size is absent")
}

func (config guestConfigView) diskBackendID(disk string) (string, error) {
	raw, exists := config.Fields[disk]
	if !exists {
		return "", fmt.Errorf("PVE system disk is absent")
	}
	var value string
	if err := json.Unmarshal(raw, &value); err != nil {
		return "", fmt.Errorf("PVE system disk config is invalid")
	}
	backendID := strings.TrimSpace(strings.SplitN(value, ",", 2)[0])
	if backendID == "" || len(backendID) > 512 || strings.ContainsAny(backendID, "\x00\r\n") {
		return "", fmt.Errorf("PVE system disk backend identity is invalid")
	}
	return backendID, nil
}

func parsePVESize(value string) (domain.Bytes, error) {
	if value == "" {
		return 0, fmt.Errorf("PVE size is empty")
	}
	multiplier := uint64(1)
	suffix := value[len(value)-1]
	if suffix < '0' || suffix > '9' {
		value = value[:len(value)-1]
		switch suffix {
		case 'K':
			multiplier = 1 << 10
		case 'M':
			multiplier = 1 << 20
		case 'G':
			multiplier = 1 << 30
		case 'T':
			multiplier = 1 << 40
		case 'P':
			multiplier = 1 << 50
		default:
			return 0, fmt.Errorf("PVE size unit is unsupported")
		}
	}
	if value == "" || len(value) > 20 || len(value) > 1 && value[0] == '0' {
		return 0, fmt.Errorf("PVE size is invalid")
	}
	for _, character := range value {
		if character < '0' || character > '9' {
			return 0, fmt.Errorf("PVE size is invalid")
		}
	}
	number, err := strconv.ParseUint(value, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("PVE size is invalid")
	}
	upper, lower := bits.Mul64(number, multiplier)
	if upper != 0 {
		return 0, fmt.Errorf("PVE size overflows")
	}
	return domain.Bytes(lower), nil
}

func provisionConfigArguments(path string, config guestConfigView, tags, diskValue, lxcTimezone string, request nodeproto.PVEProvisionRequest) ([]string, error) {
	if !pveDigestPattern.MatchString(config.Digest) {
		return nil, fmt.Errorf("PVE digest is invalid")
	}
	var deletes []string
	arguments := []string{
		"set", path,
		"--cores", strconv.FormatUint(uint64(request.VCPUs), 10),
		"--memory", strconv.FormatUint(uint64(request.MemoryBytes)/(1<<20), 10),
		"--onboot", strconv.Itoa(boolNumber(request.OnBoot)),
		"--description", request.Description,
		"--tags", tags,
	}
	if request.Target.PVE.GuestType == domain.PVEGuestTypeQEMU {
		if request.Hardware == nil || diskValue == "" {
			return nil, fmt.Errorf("PVE QEMU hardware policy is absent")
		}
		machine := request.Hardware.MachineFamily
		if machine == "i440fx" {
			machine = "pc"
		}
		cpuModel, ok := pveCPUModel(request.CPUType)
		if !ok {
			return nil, fmt.Errorf("PVE CPU type is unsupported")
		}
		arguments = append(arguments,
			"--sockets", "1",
			"--cpu", cpuModel,
			"--agent", "enabled="+strconv.Itoa(boolNumber(request.GuestAgent)),
			"--arch", request.OS.Architecture,
			"--bios", map[string]string{"bios": "seabios", "uefi": "ovmf"}[request.OS.Firmware.Type],
			"--machine", machine,
			"--balloon", strconv.FormatUint(uint64(provisionBalloonBytes(request))/(1<<20), 10),
			"--ciupgrade", "0",
			"--"+serialDevice, serialSocket,
		)
		if request.Hardware.SystemDisk.Bus == "scsi" {
			controller := "virtio-scsi-pci"
			if request.Hardware.SystemDisk.IOThread {
				controller = "virtio-scsi-single"
			}
			arguments = append(arguments, "--scsihw", controller)
		}
		disk := provisionSystemDisk(request)
		if disk != request.Source.SystemDisk {
			deletes = append(deletes, request.Source.SystemDisk)
		}
		arguments = append(arguments, "--"+disk, diskValue)
	} else {
		arguments = append(arguments, "--swap", strconv.FormatUint(uint64(request.SwapBytes)/(1<<20), 10))
		if lxcTimezone != "" {
			arguments = append(arguments, "--timezone", lxcTimezone)
		}
	}
	cloudInitUser := ""
	if request.Access != nil {
		if request.Target.PVE.GuestType != domain.PVEGuestTypeQEMU {
			return nil, fmt.Errorf("PVE LXC clone provisioning cannot apply SSH keys")
		}
		cloudInitUser = request.Access.Username
		keys := strings.ReplaceAll(url.QueryEscape(strings.Join(request.Access.PublicKeys, "\n")), "+", "%20")
		arguments = append(arguments, "--sshkeys", keys)
	}
	if request.InitialCredential != nil {
		if cloudInitUser != "" && cloudInitUser != request.InitialCredential.Username {
			return nil, fmt.Errorf("PVE cloud-init users differ")
		}
		cloudInitUser = request.InitialCredential.Username
	}
	if cloudInitUser != "" && request.Target.PVE.GuestType == domain.PVEGuestTypeQEMU {
		arguments = append(arguments, "--ciuser", cloudInitUser)
	}
	arguments = appendProvisionNICs(arguments, request.Target.PVE.GuestType, request.NICs, config, deletes)
	arguments = append(arguments, "--digest", config.Digest, "--output-format", "json")
	return arguments, nil
}

func (driver *Driver) applyLXCInitialCredential(ctx context.Context, target domain.PVEBindingRef,
	digest string, credential *nodeproto.InitialCredential) error {
	if credential == nil {
		return nil
	}
	if target.GuestType != domain.PVEGuestTypeLXC || !pveDigestPattern.MatchString(digest) {
		return provider.ErrCapabilityMissing
	}
	if err := driver.requireLXCInitialCredential(ctx); err != nil {
		return err
	}
	if err := driver.protected.ApplyProtected(ctx, ProtectedRequest{
		Kind: ProtectedLXCInitialCredential, Node: driver.nodeName, VMID: target.VMID,
		Username: credential.Username, Digest: digest,
	}, credential.Password); err != nil {
		return fmt.Errorf("protected PVE initial credential failed")
	}
	return nil
}

func (driver *Driver) requireLXCInitialCredential(ctx context.Context) error {
	if driver.protected == nil {
		return provider.ErrCapabilityMissing
	}
	capabilities, err := driver.protected.ProbeProtected(ctx, driver.nodeName)
	if err != nil || !capabilities.LXCInitialCredential {
		return provider.ErrCapabilityMissing
	}
	return nil
}

func provisionBalloonBytes(request nodeproto.PVEProvisionRequest) domain.Bytes {
	if request.Hardware != nil && request.Hardware.Balloon {
		return request.MemoryBytes
	}
	return 0
}

func provisionSystemDisk(request nodeproto.PVEProvisionRequest) string {
	if request.Target.PVE != nil && request.Target.PVE.GuestType == domain.PVEGuestTypeQEMU && request.Hardware != nil {
		return request.Hardware.SystemDisk.Bus + "0"
	}
	return request.Source.SystemDisk
}

func (config guestConfigView) provisionDiskValue(source string, policy domain.QEMUDiskPolicy,
	qos domain.BlockIOPolicy) (string, error) {
	if !pveQEMUDiskPattern.MatchString(source) || policy.Validate() != nil || qos.Validate() != nil ||
		uint64(qos.ReadBPS)%(128<<10) != 0 || uint64(qos.WriteBPS)%(128<<10) != 0 {
		return "", fmt.Errorf("PVE system disk policy is invalid")
	}
	raw, exists := config.Fields[source]
	if !exists {
		return "", fmt.Errorf("PVE system disk is absent")
	}
	var current string
	if json.Unmarshal(raw, &current) != nil || current == "" || len(current) > 4096 ||
		strings.ContainsAny(current, "\x00\r\n") {
		return "", fmt.Errorf("PVE system disk config is invalid")
	}
	parts := strings.Split(current, ",")
	backend := strings.TrimSpace(parts[0])
	if backend == "" {
		return "", fmt.Errorf("PVE system disk backend identity is invalid")
	}
	result := []string{backend}
	for _, part := range parts[1:] {
		part = strings.TrimSpace(part)
		key, _, found := strings.Cut(part, "=")
		if part == "" || !found || key == "" {
			return "", fmt.Errorf("PVE system disk option is invalid")
		}
		switch {
		case key == "cache" || key == "aio" || key == "discard" || key == "ssd" || key == "iothread":
			continue
		case pveDiskThrottleOption(key):
			continue
		default:
			result = append(result, part)
		}
	}
	result = append(result, "cache="+policy.Cache, "aio="+policy.IO)
	if policy.Discard {
		result = append(result, "discard=on")
	}
	if policy.SSD {
		result = append(result, "ssd=1")
	}
	if policy.IOThread {
		result = append(result, "iothread=1")
	}
	if qos.ReadBPS != 0 {
		result = append(result, "bps_rd="+strconv.FormatUint(uint64(qos.ReadBPS), 10))
	}
	if qos.WriteBPS != 0 {
		result = append(result, "bps_wr="+strconv.FormatUint(uint64(qos.WriteBPS), 10))
	}
	if qos.ReadIOPS != 0 {
		result = append(result, "iops_rd="+strconv.FormatUint(qos.ReadIOPS, 10))
	}
	if qos.WriteIOPS != 0 {
		result = append(result, "iops_wr="+strconv.FormatUint(qos.WriteIOPS, 10))
	}
	return strings.Join(result, ","), nil
}

func pveDiskThrottleOption(key string) bool {
	return strings.HasPrefix(key, "bps") || strings.HasPrefix(key, "mbps") ||
		strings.HasPrefix(key, "iops") || strings.HasPrefix(key, "miops")
}

func (config guestConfigView) diskQoS(disk string) (domain.BlockIOPolicy, error) {
	if !pveQEMUDiskPattern.MatchString(disk) {
		return domain.BlockIOPolicy{}, fmt.Errorf("PVE system disk is invalid")
	}
	raw, exists := config.Fields[disk]
	if !exists {
		return domain.BlockIOPolicy{}, fmt.Errorf("PVE system disk is absent")
	}
	var value string
	if json.Unmarshal(raw, &value) != nil || value == "" || len(value) > 4096 ||
		strings.ContainsAny(value, "\x00\r\n") {
		return domain.BlockIOPolicy{}, fmt.Errorf("PVE system disk config is invalid")
	}
	options := make(map[string]string)
	for _, part := range strings.Split(value, ",")[1:] {
		key, setting, found := strings.Cut(strings.TrimSpace(part), "=")
		if !found || key == "" || setting == "" {
			return domain.BlockIOPolicy{}, fmt.Errorf("PVE system disk option is invalid")
		}
		if !pveDiskThrottleOption(key) {
			continue
		}
		if _, duplicated := options[key]; duplicated {
			return domain.BlockIOPolicy{}, fmt.Errorf("PVE system disk throttle is duplicated")
		}
		options[key] = setting
	}
	for key := range options {
		switch key {
		case "bps_rd", "bps_wr", "mbps_rd", "mbps_wr", "iops_rd", "iops_wr":
		default:
			return domain.BlockIOPolicy{}, fmt.Errorf("PVE system disk has unsupported throttle semantics")
		}
	}
	readBPS, err := pveDiskRate(options, "bps_rd", "mbps_rd")
	if err != nil {
		return domain.BlockIOPolicy{}, err
	}
	writeBPS, err := pveDiskRate(options, "bps_wr", "mbps_wr")
	if err != nil {
		return domain.BlockIOPolicy{}, err
	}
	readIOPS, err := parsePVEThrottleInteger(options["iops_rd"])
	if err != nil {
		return domain.BlockIOPolicy{}, err
	}
	writeIOPS, err := parsePVEThrottleInteger(options["iops_wr"])
	if err != nil {
		return domain.BlockIOPolicy{}, err
	}
	qos := domain.BlockIOPolicy{ReadBPS: domain.Bytes(readBPS), WriteBPS: domain.Bytes(writeBPS),
		ReadIOPS: readIOPS, WriteIOPS: writeIOPS}
	if qos.Validate() != nil {
		return domain.BlockIOPolicy{}, fmt.Errorf("PVE system disk QoS is invalid")
	}
	return qos, nil
}

func pveDiskRate(options map[string]string, bytesKey, mebibytesKey string) (uint64, error) {
	bytesValue, hasBytes := options[bytesKey]
	mebibytesValue, hasMebibytes := options[mebibytesKey]
	if hasBytes && hasMebibytes {
		return 0, fmt.Errorf("PVE system disk bandwidth is duplicated")
	}
	if hasBytes {
		return parsePVEThrottleInteger(bytesValue)
	}
	if !hasMebibytes {
		return 0, nil
	}
	wholeText, fractionText, decimal := strings.Cut(mebibytesValue, ".")
	if wholeText == "" || decimal && (fractionText == "" || len(fractionText) > 3) {
		return 0, fmt.Errorf("PVE system disk bandwidth is invalid")
	}
	whole, err := parsePVEThrottleInteger(wholeText)
	if err != nil {
		return 0, err
	}
	fraction := uint64(0)
	if decimal {
		for _, character := range fractionText {
			if character < '0' || character > '9' {
				return 0, fmt.Errorf("PVE system disk bandwidth is invalid")
			}
		}
		fraction, err = strconv.ParseUint(fractionText, 10, 64)
		if err != nil {
			return 0, fmt.Errorf("PVE system disk bandwidth is invalid")
		}
		for width := len(fractionText); width < 3; width++ {
			fraction *= 10
		}
	}
	if whole > ^uint64(0)/(1<<20) {
		return 0, fmt.Errorf("PVE system disk bandwidth overflows")
	}
	scaledFraction := fraction * (1 << 20)
	if scaledFraction%1000 != 0 {
		return 0, fmt.Errorf("PVE system disk bandwidth loses precision")
	}
	return whole*(1<<20) + scaledFraction/1000, nil
}

func parsePVEThrottleInteger(value string) (uint64, error) {
	if value == "" {
		return 0, nil
	}
	if len(value) > 20 || len(value) > 1 && value[0] == '0' {
		return 0, fmt.Errorf("PVE system disk throttle is invalid")
	}
	for _, character := range value {
		if character < '0' || character > '9' {
			return 0, fmt.Errorf("PVE system disk throttle is invalid")
		}
	}
	parsed, err := strconv.ParseUint(value, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("PVE system disk throttle is invalid")
	}
	return parsed, nil
}

func configureArguments(path, digest, tags string, desired domain.ServerSpec) ([]string, error) {
	if !pveDigestPattern.MatchString(digest) || desired.Validate() != nil {
		return nil, fmt.Errorf("PVE configuration input is invalid")
	}
	arguments := []string{"set", path}
	switch desired.Kind {
	case domain.ServerKindPVEQEMU:
		qemu := desired.PVEQEMU.QEMU
		cpuModel, ok := pveCPUModel(qemu.CPUType)
		if !ok {
			return nil, fmt.Errorf("PVE CPU type is unsupported")
		}
		arguments = append(arguments,
			"--name", desired.Name,
			"--description", qemu.Description,
			"--tags", tags,
			"--sockets", "1",
			"--cores", strconv.FormatUint(uint64(qemu.VCPUs), 10),
			"--cpu", cpuModel,
			"--memory", strconv.FormatUint(uint64(qemu.MemoryBytes)/(1<<20), 10),
			"--onboot", strconv.Itoa(boolNumber(qemu.OnBoot)),
			"--agent", "enabled="+strconv.Itoa(boolNumber(qemu.GuestAgent)),
		)
	case domain.ServerKindPVELXC:
		container := desired.PVELXC
		arguments = append(arguments,
			"--hostname", desired.Name,
			"--description", container.Description,
			"--tags", tags,
			"--cores", strconv.FormatUint(uint64(container.Cores), 10),
			"--memory", strconv.FormatUint(uint64(container.MemoryBytes)/(1<<20), 10),
			"--swap", strconv.FormatUint(uint64(container.SwapBytes)/(1<<20), 10),
			"--onboot", strconv.Itoa(boolNumber(container.OnBoot)),
		)
	default:
		return nil, fmt.Errorf("PVE Server kind is invalid")
	}
	arguments = append(arguments, "--digest", digest, "--output-format", "json")
	return arguments, nil
}

func publicPVECPUType(model string) string {
	if model == "x86-64-v2-AES" {
		return domain.CPUTypePortableV2AES
	}
	return model
}

func pveCPUModel(cpuType string) (string, bool) {
	if cpuType == domain.CPUTypePortableV2AES {
		return "x86-64-v2-AES", true
	}
	return cpuType, cpuType != "" && domain.ValidCPUType(cpuType)
}

// Reused QEMU slots may still have an ipconfigN from a template or a deleted NIC.
func appendProvisionNICs(args []string, kind domain.PVEGuestType, nics []nodeproto.PVEProvisionNIC, config guestConfigView, deletes []string) []string {
	for _, nic := range nics {
		index := int(nic.DeviceIndex)
		netValue, ipValue := provisionNICValues(kind, index, nic)
		args = append(args, "--net"+strconv.Itoa(index), netValue)
		key := "ipconfig" + strconv.Itoa(index)
		if ipValue != "" {
			args = append(args, "--"+key, ipValue)
		} else if _, exists := config.Fields[key]; exists && kind == domain.PVEGuestTypeQEMU {
			deletes = append(deletes, key)
		}
	}
	if len(deletes) != 0 {
		args = append(args, "--delete", strings.Join(deletes, ","))
	}
	return args
}

func provisionNICValues(guestType domain.PVEGuestType, index int, nic nodeproto.PVEProvisionNIC) (string, string) {
	parts := []string{}
	if guestType == domain.PVEGuestTypeQEMU {
		parts = append(parts, "virtio="+nic.MAC)
		if nic.Rate.Queues != 0 {
			parts = append(parts, "queues="+strconv.FormatUint(uint64(nic.Rate.Queues), 10))
		}
	} else {
		parts = append(parts, "name=eth"+strconv.Itoa(index), "hwaddr="+nic.MAC)
	}
	parts = append(parts, "bridge="+nic.Bridge)
	if nic.Firewall {
		parts = append(parts, "firewall=1")
	}
	if nic.VLANID != nil {
		parts = append(parts, "tag="+strconv.FormatUint(uint64(*nic.VLANID), 10))
	}
	if rate, _ := nic.Rate.SymmetricAverage(); rate != 0 {
		parts = append(parts, "rate="+formatPVERate(rate))
	}
	ipParts := pveIPParts(nic)
	if guestType == domain.PVEGuestTypeLXC {
		parts = append(parts, ipParts...)
		return strings.Join(parts, ","), ""
	}
	return strings.Join(parts, ","), strings.Join(ipParts, ",")
}

const (
	pveRatePrecision = 1_000_000
	pveBytesPerMiB   = 1 << 20
)

// PVE applies NIC rate in MiB/s despite the MB/s label. Truncate the decimal
// representation so the configured limit never exceeds the requested rate.
func formatPVERate(rate domain.Bytes) string {
	scaled := uint64(rate) / 8 * pveRatePrecision / pveBytesPerMiB
	whole := scaled / pveRatePrecision
	fraction := scaled % pveRatePrecision
	if fraction == 0 {
		return strconv.FormatUint(whole, 10)
	}
	return strconv.FormatUint(whole, 10) + "." +
		strings.TrimRight(fmt.Sprintf("%06d", fraction), "0")
}

func parsePVERate(value string) (domain.Bytes, error) {
	wholeText, fractionText, hasFraction := strings.Cut(value, ".")
	if wholeText == "" || len(wholeText) > 5 || hasFraction && (fractionText == "" || len(fractionText) > 6) {
		return 0, fmt.Errorf("PVE NIC rate is invalid")
	}
	for _, part := range []string{wholeText, fractionText} {
		for _, character := range part {
			if character < '0' || character > '9' {
				return 0, fmt.Errorf("PVE NIC rate is invalid")
			}
		}
	}
	whole, err := strconv.ParseUint(wholeText, 10, 64)
	if err != nil || whole > 12_500 {
		return 0, fmt.Errorf("PVE NIC rate is invalid")
	}
	fraction := uint64(0)
	if hasFraction {
		fraction, err = strconv.ParseUint(fractionText+strings.Repeat("0", 6-len(fractionText)), 10, 64)
		if err != nil {
			return 0, fmt.Errorf("PVE NIC rate is invalid")
		}
	}
	scaled := whole*pveRatePrecision + fraction
	if scaled > 12_500*pveRatePrecision {
		return 0, fmt.Errorf("PVE NIC rate is invalid")
	}
	rate := pveConfiguredRate(scaled)
	if scaled != 0 && rate == 0 {
		return 0, fmt.Errorf("PVE NIC rate is below the minimum supported rate")
	}
	return rate, nil
}

func pveConfiguredRate(scaled uint64) domain.Bytes {
	bytesPerSecond := scaled * pveBytesPerMiB / pveRatePrecision
	// Round the observed rate to the platform's whole-kbps boundary.
	return domain.Bytes((bytesPerSecond*8 + 500) / 1_000 * 1_000)
}

func pveIPParts(nic nodeproto.PVEProvisionNIC) []string {
	parts := []string{}
	if nic.IPv4 != nil {
		parts = append(parts, "ip="+nic.IPv4.Address+"/"+strconv.Itoa(int(nic.IPv4.PrefixLength)))
		if nic.IPv4.Gateway != "" {
			parts = append(parts, "gw="+nic.IPv4.Gateway)
		}
	}
	if nic.IPv6 != nil {
		parts = append(parts, "ip6="+nic.IPv6.Address+"/"+strconv.Itoa(int(nic.IPv6.PrefixLength)))
		if nic.IPv6.Gateway != "" {
			parts = append(parts, "gw6="+nic.IPv6.Gateway)
		}
	}
	return parts
}

func boolNumber(value bool) int {
	if value {
		return 1
	}
	return 0
}

// Inventory returns a typed local-node projection; templates remain media, not Servers.
func (driver *Driver) Inventory(ctx context.Context, request nodeproto.InventoryRequest) (nodeproto.InventoryResponse, error) {
	inventory := nodeproto.PVEInventory{NodeName: driver.nodeName}
	for _, kind := range []domain.PVEGuestType{domain.PVEGuestTypeQEMU, domain.PVEGuestTypeLXC} {
		path := "/nodes/" + driver.nodeName + "/" + string(kind)
		var raw []byte
		var err error
		if kind == domain.PVEGuestTypeQEMU {
			raw, err = driver.get(ctx, path, "--full", "1")
		} else {
			raw, err = driver.get(ctx, path)
		}
		if err != nil {
			return nodeproto.InventoryResponse{}, err
		}
		var local []guestResource
		if err := decodeData(raw, &local); err != nil {
			return nodeproto.InventoryResponse{}, fmt.Errorf("PVE local guest inventory is invalid")
		}
		for _, resource := range local {
			if resource.VMID < 100 || resource.VMID > 999999999 || uint64(resource.CPUs) > uint64(^uint32(0)) {
				continue
			}
			if resource.QMPStatus == "paused" {
				resource.Status = "paused"
			}
			guest := Guest{
				VMID: uint32(resource.VMID), Type: kind, Name: resource.Name,
				Power: powerState(resource.Status), Template: bool(resource.Template),
				Suspended: slices.Contains(strings.Split(resource.Tags, ";"), suspendedTag),
				CPUs:      uint32(resource.CPUs), MemoryBytes: domain.Bytes(resource.MaxMem), DiskBytes: domain.Bytes(resource.MaxDisk),
			}
			if guest.Template {
				inventory.Templates = append(inventory.Templates, guest)
			} else {
				inventory.Guests = append(inventory.Guests, guest)
			}
		}
	}
	slices.SortFunc(inventory.Guests, compareGuest)
	slices.SortFunc(inventory.Templates, compareGuest)
	if request.IncludePVEConfiguration {
		if err := driver.readInventoryConfigurationDigests(ctx, inventory.Guests); err != nil {
			return nodeproto.InventoryResponse{}, err
		}
		inventory.ConfigurationIncluded = true
	}
	statusRaw, err := driver.get(ctx, "/nodes/"+driver.nodeName+"/status")
	if err != nil {
		return nodeproto.InventoryResponse{}, err
	}
	var status nodeStatus
	if err := decodeData(statusRaw, &status); err != nil || status.CPUInfo.CPUs == 0 ||
		uint64(status.CPUInfo.CPUs) > uint64(^uint32(0)) || status.Memory.Used > status.Memory.Total ||
		status.RootFS.Used > status.RootFS.Total {
		return nodeproto.InventoryResponse{}, fmt.Errorf("PVE node status response is invalid")
	}
	status.CPUInfo.Model = strings.TrimSpace(status.CPUInfo.Model)
	inventory.Host = nodeproto.PVEHostObservation{
		BootID: currentBootID(), CPUModel: status.CPUInfo.Model, VCPUs: uint32(status.CPUInfo.CPUs),
		MemoryTotalBytes: domain.Bytes(status.Memory.Total),
		MemoryUsedBytes:  domain.Bytes(status.Memory.Used), ZFSARC: provider.DetectZFSARC(),
		RootFSTotalBytes: domain.Bytes(status.RootFS.Total),
		RootFSUsedBytes:  domain.Bytes(status.RootFS.Used), UptimeSeconds: uint64(status.Uptime),
	}
	storageRaw, err := driver.get(ctx, "/nodes/"+driver.nodeName+"/storage")
	if err != nil {
		return nodeproto.InventoryResponse{}, err
	}
	var storages []storageStatus
	if err := decodeData(storageRaw, &storages); err != nil {
		return nodeproto.InventoryResponse{}, fmt.Errorf("PVE storage inventory response is invalid")
	}
	for _, storage := range storages {
		content := splitPVEList(storage.Content)
		inventory.Storages = append(inventory.Storages, nodeproto.PVEStorageObservation{
			ID: storage.Storage, Kind: storage.Type, Content: content,
			Active: bool(storage.Active), Enabled: bool(storage.Enabled), Shared: bool(storage.Shared),
			TotalBytes: domain.Bytes(storage.Total), UsedBytes: domain.Bytes(storage.Used),
			AvailableBytes: domain.Bytes(storage.Avail),
		})
	}
	slices.SortFunc(inventory.Storages, func(left, right nodeproto.PVEStorageObservation) int {
		return strings.Compare(left.ID, right.ID)
	})
	if request.IncludeNetwork {
		networkRaw, err := driver.get(ctx, "/nodes/"+driver.nodeName+"/network")
		if err != nil {
			return nodeproto.InventoryResponse{}, err
		}
		var networks []networkStatus
		if err := decodeData(networkRaw, &networks); err != nil {
			return nodeproto.InventoryResponse{}, fmt.Errorf("PVE network inventory response is invalid")
		}
		for _, network := range networks {
			kind := network.Type
			if kind == "" {
				kind = "unknown"
			}
			inventory.Networks = append(inventory.Networks, nodeproto.PVENetworkObservation{
				Name: network.Interface, Kind: kind, Active: bool(network.Active),
				VLANAware:   bool(network.BridgeVLANAware),
				BridgePorts: splitPVEList(network.BridgePorts), BondSlaves: splitPVEList(network.BondSlaves),
				VLANParent: network.VLANParent,
				IPv4CIDR:   network.CIDR, IPv6CIDR: network.CIDR6,
			})
		}
		slices.SortFunc(inventory.Networks, func(left, right nodeproto.PVENetworkObservation) int {
			return strings.Compare(left.Name, right.Name)
		})
		inventory.NetworkIncluded = true
	}
	response := nodeproto.InventoryResponse{
		Profile: domain.NodeProfilePVE, CapturedAt: time.Now().UTC(), PVE: &inventory,
	}
	if err := response.Validate(); err != nil {
		return nodeproto.InventoryResponse{}, fmt.Errorf("PVE inventory response is invalid: %w", err)
	}
	return response, nil
}

const pveInventoryConfigurationWorkers = 8

// readInventoryConfigurationDigests performs the expensive per-guest audit
// only when Manager explicitly requests it. Fast 15-second inventory passes
// continue to use the cluster projection alone.
func (driver *Driver) readInventoryConfigurationDigests(ctx context.Context, guests []Guest) error {
	auditContext, cancel := context.WithCancel(ctx)
	defer cancel()
	jobs := make(chan int)
	var workers sync.WaitGroup
	var firstErr error
	var fail sync.Once
	workerCount := min(pveInventoryConfigurationWorkers, len(guests))
	for range workerCount {
		workers.Add(1)
		go func() {
			defer workers.Done()
			for index := range jobs {
				guest := &guests[index]
				path := "/nodes/" + driver.nodeName + "/" + string(guest.Type) + "/" +
					strconv.FormatUint(uint64(guest.VMID), 10) + "/config"
				raw, err := driver.get(auditContext, path)
				var config guestConfig
				if err == nil {
					err = decodeData(raw, &config)
				}
				if err == nil && !pveDigestPattern.MatchString(config.Digest) {
					err = fmt.Errorf("PVE guest configuration digest is invalid")
				}
				if err != nil {
					fail.Do(func() {
						firstErr = fmt.Errorf("PVE guest configuration audit failed for %s/%d: %w",
							guest.Type, guest.VMID, err)
						cancel()
					})
					continue
				}
				guest.ConfigurationDigest = config.Digest
			}
		}()
	}
sendAuditJobs:
	for index := range guests {
		select {
		case jobs <- index:
		case <-auditContext.Done():
			break sendAuditJobs
		}
		if auditContext.Err() != nil {
			break sendAuditJobs
		}
	}
	close(jobs)
	workers.Wait()
	return firstErr
}

type guestNetworkSample struct {
	at              time.Time
	in, out, uptime pveUint
}

// Metrics derives guest rates from cumulative counters. Host RRD already reports rates.
func (driver *Driver) Metrics(ctx context.Context, _ nodeproto.MetricsRequest) (nodeproto.MetricsResponse, error) {
	driver.metricsMu.Lock()
	defer driver.metricsMu.Unlock()
	raw, err := driver.get(ctx, "/cluster/resources", "--type", "vm")
	if err != nil {
		return nodeproto.MetricsResponse{}, err
	}
	at := time.Now()
	var resources []guestResource
	if err := decodeData(raw, &resources); err != nil {
		return nodeproto.MetricsResponse{}, fmt.Errorf("PVE metric resources response is invalid")
	}
	statusRaw, err := driver.get(ctx, "/nodes/"+driver.nodeName+"/status")
	if err != nil {
		return nodeproto.MetricsResponse{}, err
	}
	var status nodeStatus
	if err := decodeData(statusRaw, &status); err != nil || status.Memory.Used > status.Memory.Total ||
		status.RootFS.Used > status.RootFS.Total {
		return nodeproto.MetricsResponse{}, fmt.Errorf("PVE metric node status is invalid")
	}
	host, err := driver.hostMetrics(ctx, status, at)
	if err != nil {
		return nodeproto.MetricsResponse{}, err
	}
	// Preserve the wire order by backend key without formatting VMIDs on every comparison.
	type guestMetric struct {
		key   string
		point nodeproto.ServerMetricObservation
	}
	var guests []guestMetric
	next := make(map[domain.PVEBindingRef]guestNetworkSample)
	for _, resource := range resources {
		if resource.Node != driver.nodeName || bool(resource.Template) || resource.VMID < 100 || resource.VMID > 999999999 {
			continue
		}
		guestType := domain.PVEGuestType(resource.Type)
		if guestType != domain.PVEGuestTypeQEMU && guestType != domain.PVEGuestTypeLXC {
			continue
		}
		ref := domain.PVEBindingRef{GuestType: guestType, VMID: uint32(resource.VMID)}
		point := nodeproto.ServerMetricObservation{Backend: nodeproto.MetricBackend{PVE: &ref}, Power: powerState(resource.Status)}
		values := domain.MetricValues{CPUBasisPoints: uint16(resource.CPU), MemoryUsedBytes: domain.Bytes(resource.Mem), DiskUsedBytes: domain.Bytes(resource.Disk)}
		if point.Power == domain.PowerStateStopped {
			point.Values = &values
		} else if resource.NetIn != nil && resource.NetOut != nil {
			current := guestNetworkSample{at: at, in: *resource.NetIn, out: *resource.NetOut, uptime: resource.Uptime}
			next[ref] = current
			if prior, ok := driver.guestNetwork[ref]; ok && current.uptime >= prior.uptime && current.in >= prior.in && current.out >= prior.out && at.After(prior.at) {
				elapsed := at.Sub(prior.at).Seconds()
				rx := pveBytesPerSecond(float64(current.in-prior.in) / elapsed)
				tx := pveBytesPerSecond(float64(current.out-prior.out) / elapsed)
				values.RXBitsPerSecond, values.TXBitsPerSecond, err = pveRates(rx, tx)
				if err != nil {
					return nodeproto.MetricsResponse{}, err
				}
				point.Values = &values
			}
		}
		guests = append(guests, guestMetric{key: point.Backend.Key(), point: point})
	}
	slices.SortFunc(guests, func(left, right guestMetric) int {
		return strings.Compare(left.key, right.key)
	})
	response := nodeproto.MetricsResponse{
		Profile: domain.NodeProfilePVE, CapturedAt: at.UTC(), Host: host,
		Servers: make([]nodeproto.ServerMetricObservation, len(guests)),
	}
	for i, guest := range guests {
		response.Servers[i] = guest.point
	}
	if err := response.Validate(); err != nil {
		return nodeproto.MetricsResponse{}, fmt.Errorf("PVE metrics violate protocol: %w", err)
	}
	driver.guestNetwork = next
	return response, nil
}

func (driver *Driver) hostMetrics(ctx context.Context, status nodeStatus, at time.Time) (*domain.MetricValues, error) {
	raw, err := driver.get(ctx, "/nodes/"+driver.nodeName+"/rrddata", "--timeframe", "hour", "--cf", "AVERAGE")
	if err != nil {
		return nil, err
	}
	var points []nodeRRDPoint
	if err := decodeData(raw, &points); err != nil || points == nil {
		return nil, fmt.Errorf("PVE node RRD response is invalid")
	}
	// The hour series labels each one-minute average with its ending boundary.
	end := pveUint(at.Truncate(time.Minute).Unix())
	for _, point := range slices.Backward(points) {
		if point.Time != end {
			continue
		}
		if !point.NetIn.Valid || !point.NetOut.Valid {
			break
		}
		rx, tx, err := pveRates(point.NetIn.Value, point.NetOut.Value)
		if err != nil {
			return nil, err
		}
		if point.CPU.Valid {
			status.CPU = point.CPU.Value
		}
		return &domain.MetricValues{
			CPUBasisPoints: uint16(status.CPU), MemoryUsedBytes: domain.Bytes(status.Memory.Used),
			DiskUsedBytes: domain.Bytes(status.RootFS.Used), RXBitsPerSecond: rx, TXBitsPerSecond: tx,
		}, nil
	}
	return nil, nil
}

func pveRates(rxBytesPerSecond, txBytesPerSecond pveBytesPerSecond) (uint64, uint64, error) {
	rx := math.Round(float64(rxBytesPerSecond) * 8)
	tx := math.Round(float64(txBytesPerSecond) * 8)
	if rx < 0 || tx < 0 || rx > 1<<63 || tx > 1<<63 {
		return 0, 0, fmt.Errorf("PVE network rate overflows normalized unit")
	}
	return uint64(rx), uint64(tx), nil
}

// LocateBackend resolves one VMID/type across the PVE cluster. Unlike Host
// inventory it deliberately does not filter to the local node.
func (driver *Driver) LocateBackend(ctx context.Context, request nodeproto.PVEBackendLocateRequest) (nodeproto.PVEBackendLocateResponse, error) {
	if request.Validate() != nil {
		return nodeproto.PVEBackendLocateResponse{}, provider.ErrInvalidTarget
	}
	raw, err := driver.get(ctx, "/cluster/resources", "--type", "vm")
	if err != nil {
		return nodeproto.PVEBackendLocateResponse{}, err
	}
	var resources []guestResource
	if err := decodeData(raw, &resources); err != nil {
		return nodeproto.PVEBackendLocateResponse{}, fmt.Errorf("PVE guest location response is invalid")
	}
	response := nodeproto.PVEBackendLocateResponse{Request: request, CapturedAt: time.Now().UTC()}
	for _, resource := range resources {
		if uint64(resource.VMID) != uint64(request.VMID) || domain.PVEGuestType(resource.Type) != request.GuestType {
			continue
		}
		if response.Exists || !validPVEName(resource.Node) || bool(resource.Template) || uint64(resource.MaxCPU) > uint64(^uint32(0)) {
			return nodeproto.PVEBackendLocateResponse{}, fmt.Errorf("PVE backend location is ambiguous or invalid")
		}
		backend := domain.PVEBackendObservation{
			VMID: request.VMID, Type: request.GuestType, Name: resource.Name,
			Power: powerState(resource.Status), CPUs: uint32(resource.MaxCPU),
			MemoryBytes: domain.Bytes(resource.MaxMem), DiskBytes: domain.Bytes(resource.MaxDisk),
		}
		response.Exists = true
		response.NodeName = resource.Node
		response.Backend = &backend
	}
	if response.Validate() != nil {
		return nodeproto.PVEBackendLocateResponse{}, fmt.Errorf("PVE backend location response is invalid")
	}
	return response, nil
}

// StartLifecycle invokes only an allowlisted endpoint assembled from typed target fields.
func (driver *Driver) StartLifecycle(ctx context.Context, method nodeproto.Method, target nodeproto.ServerTarget, generation uint64) (nodeproto.ProviderTask, error) {
	return driver.startLifecycle(ctx, method, target, generation, false)
}

// SuspendAndStop disables automatic starts and powers off the billed VM.
func (driver *Driver) SuspendAndStop(ctx context.Context, target nodeproto.ServerTarget, generation uint64) (nodeproto.ProviderTask, error) {
	return driver.startLifecycle(ctx, nodeproto.MethodServerSuspend, target, generation, true)
}

// ShutdownAndStop requests PVE's graceful shutdown with an explicit force fallback.
func (driver *Driver) ShutdownAndStop(ctx context.Context, target nodeproto.ServerTarget, generation uint64) (nodeproto.ProviderTask, error) {
	return driver.startLifecycle(ctx, nodeproto.MethodServerShutdown, target, generation, true)
}

func (driver *Driver) startLifecycle(ctx context.Context, method nodeproto.Method, target nodeproto.ServerTarget, generation uint64, forceStop bool) (nodeproto.ProviderTask, error) {
	if err := target.Validate(); err != nil || target.PVE == nil || generation == 0 {
		return nodeproto.ProviderTask{}, provider.ErrInvalidTarget
	}
	base := "/nodes/" + driver.nodeName + "/" + string(target.PVE.GuestType) + "/" + strconv.FormatUint(uint64(target.PVE.VMID), 10)
	verb := "create"
	path := ""
	switch method {
	case nodeproto.MethodServerStart:
		path = base + "/status/start"
	case nodeproto.MethodServerShutdown:
		path = base + "/status/shutdown"
	case nodeproto.MethodServerPowerOff:
		path = base + "/status/stop"
	case nodeproto.MethodServerReboot:
		path = base + "/status/reboot"
	case nodeproto.MethodServerSuspend, nodeproto.MethodServerUnsuspend:
		if target.PVE.GuestType != domain.PVEGuestTypeQEMU {
			return nodeproto.ProviderTask{}, provider.ErrCapabilityMissing
		}
		path = base + "/status/suspend"
		if method == nodeproto.MethodServerSuspend && forceStop {
			path = base + "/status/stop"
		}
		if method == nodeproto.MethodServerUnsuspend {
			path = base + "/status/resume"
		}
	case nodeproto.MethodServerDestroy:
		verb = "delete"
		path = base
	default:
		return nodeproto.ProviderTask{}, provider.ErrCapabilityMissing
	}
	if err := driver.requireWriteReady(ctx); err != nil {
		return nodeproto.ProviderTask{}, err
	}
	if method == nodeproto.MethodServerShutdown && !forceStop {
		// PVE HA converts shutdown into a timed forced stop regardless of
		// forceStop=0. Do not silently escalate a graceful-only request.
		raw, err := driver.get(ctx, base+"/status/current")
		if err != nil {
			return nodeproto.ProviderTask{}, err
		}
		var status struct {
			HA struct {
				Managed json.RawMessage `json:"managed"`
			} `json:"ha"`
		}
		if err := decodeData(raw, &status); err != nil {
			return nodeproto.ProviderTask{}, provider.ErrProviderUnavailable
		}
		if managed := strings.TrimSpace(string(status.HA.Managed)); managed != "0" && managed != "false" {
			return nodeproto.ProviderTask{}, fmt.Errorf("%w: graceful-only shutdown requires a confirmed non-HA Guest", provider.ErrCapabilityMissing)
		}
	}
	if method == nodeproto.MethodServerSuspend || method == nodeproto.MethodServerUnsuspend {
		if !driver.schemaAvailable(ctx, "create", path) {
			return nodeproto.ProviderTask{}, provider.ErrCapabilityMissing
		}
		raw, err := driver.get(ctx, base+"/status/current")
		if err != nil {
			return nodeproto.ProviderTask{}, err
		}
		var status guestResource
		if err := decodeData(raw, &status); err != nil {
			return nodeproto.ProviderTask{}, provider.ErrProviderUnavailable
		}
		if method == nodeproto.MethodServerSuspend && status.QMPStatus != "paused" && status.QMPStatus != "running" && !(forceStop && status.Status == "stopped") ||
			method == nodeproto.MethodServerUnsuspend && status.Status != "stopped" && status.QMPStatus != "paused" && status.QMPStatus != "running" {
			return nodeproto.ProviderTask{}, provider.ErrConfigChanged
		}
		if err := driver.setSuspended(ctx, base, method == nodeproto.MethodServerSuspend); err != nil {
			return nodeproto.ProviderTask{}, err
		}
		if method == nodeproto.MethodServerSuspend && ((!forceStop && status.QMPStatus == "paused") || (forceStop && status.Status == "stopped")) ||
			method == nodeproto.MethodServerUnsuspend && (status.Status == "stopped" || status.QMPStatus == "running") {
			return nodeproto.ProviderTask{Complete: true, Succeeded: true}, nil
		}
	}
	arguments := []string{verb, path, "--output-format", "json"}
	if forceStop && method == nodeproto.MethodServerShutdown {
		arguments = append(arguments, "--forceStop", "1", "--timeout", strconv.Itoa(int(provider.ShutdownGrace.Seconds())))
	}
	raw, err := driver.submit(ctx, arguments)
	if err != nil {
		return nodeproto.ProviderTask{}, err
	}
	upid, err := decodeUPID(raw)
	if err != nil {
		return nodeproto.ProviderTask{}, err
	}
	return nodeproto.ProviderTask{Reference: upid}, nil
}

// TaskStatus reads one accepted UPID without using human-readable task output.
func (driver *Driver) TaskStatus(ctx context.Context, upid string) (nodeproto.ProviderTask, error) {
	if pveReinstallDeleteTaskPattern.MatchString(upid) || pveProvisionReceiptPattern.MatchString(upid) {
		return nodeproto.ProviderTask{Reference: upid, Complete: true, Succeeded: true}, nil
	}
	if !upidPattern.MatchString(upid) {
		return nodeproto.ProviderTask{}, fmt.Errorf("PVE task reference is invalid")
	}
	raw, err := driver.get(ctx, "/nodes/"+driver.nodeName+"/tasks/"+upid+"/status")
	if err != nil {
		return nodeproto.ProviderTask{}, err
	}
	var status struct {
		Status     string `json:"status"`
		ExitStatus string `json:"exitstatus"`
	}
	if err := decodeData(raw, &status); err != nil {
		return nodeproto.ProviderTask{}, fmt.Errorf("PVE task status response is invalid")
	}
	task := nodeproto.ProviderTask{Reference: upid}
	if status.Status != "stopped" {
		return task, nil
	}
	task.Complete = true
	task.Succeeded = status.ExitStatus == "OK"
	if !task.Succeeded {
		task.ErrorCode = "provider_task_failed"
	}
	return task, nil
}

// CancelTask aborts only the exact fixed UPID already returned by PVE. It
// never accepts a node name, API path, or command from the Manager payload.
func (driver *Driver) CancelTask(ctx context.Context, upid string) error {
	if !upidPattern.MatchString(upid) {
		return provider.ErrInvalidTarget
	}
	_, err := driver.run(ctx, []string{
		"delete", "/nodes/" + driver.nodeName + "/tasks/" + upid,
		"--output-format", "json",
	}, nil)
	return err
}

func (driver *Driver) readVersion(ctx context.Context) (string, error) {
	driver.versionMu.Lock()
	defer driver.versionMu.Unlock()
	if driver.version != "" {
		return driver.version, nil
	}
	if err := driver.requireSchema(ctx, "get", "/version"); err != nil {
		return "", fmt.Errorf("probe PVE API schema: %w", err)
	}
	raw, err := driver.get(ctx, "/version")
	if err != nil {
		return "", fmt.Errorf("probe PVE version: %w", err)
	}
	var version struct {
		Version string `json:"version"`
	}
	if err := decodeData(raw, &version); err != nil || version.Version == "" {
		return "", fmt.Errorf("PVE version response is invalid")
	}
	driver.version = version.Version
	return driver.version, nil
}

func (driver *Driver) readFamilies(ctx context.Context) (pveFamilies, error) {
	driver.familyMu.Lock()
	defer driver.familyMu.Unlock()
	if driver.families != nil {
		return *driver.families, nil
	}
	qemuReady, err := driver.familyAvailable(ctx, domain.PVEGuestTypeQEMU)
	if err != nil {
		return pveFamilies{}, fmt.Errorf("probe PVE QEMU family: %w", err)
	}
	families := pveFamilies{qemu: qemuReady}
	families.lxc, err = driver.familyAvailable(ctx, domain.PVEGuestTypeLXC)
	if err != nil {
		return pveFamilies{}, fmt.Errorf("probe PVE LXC family: %w", err)
	}
	driver.families = &families
	return families, nil
}

func (driver *Driver) familyAvailable(ctx context.Context, guestType domain.PVEGuestType) (bool, error) {
	path := "/nodes/" + driver.nodeName + "/" + string(guestType)
	if err := driver.requireSchema(ctx, "get", path); err != nil {
		return false, nil
	}
	_, err := driver.get(ctx, path)
	if err != nil {
		return false, err
	}
	return true, nil
}

// requireSchema resolves one method against the local PVE API registry.
func (driver *Driver) requireSchema(ctx context.Context, command, path string) error {
	if command != "get" && command != "create" && command != "set" && command != "delete" {
		return fmt.Errorf("PVE API schema command is invalid")
	}
	fact := pveSchema{command: command, path: path}
	// PVE API schemas change only when the local package set changes. Node is
	// restarted by the supported upgrade flow, so positive and negative facts
	// are stable for this Driver lifetime. Runtime topology and Provider state
	// are never cached here. Holding the lock also serializes initial loading.
	driver.schemaMu.Lock()
	defer driver.schemaMu.Unlock()
	if _, exists := driver.schemas[fact]; exists {
		return nil
	}
	if !driver.schemaLoaded {
		routes, err := driver.runner.ProbeAPISchema(ctx)
		if err != nil {
			return err
		}
		for _, route := range routes {
			if strings.Contains(route.path, "{") {
				driver.schemaRoutes = append(driver.schemaRoutes, route)
				continue
			}
			driver.schemas[route] = struct{}{}
		}
		driver.schemaLoaded = true
		if _, exists := driver.schemas[fact]; exists {
			return nil
		}
	}
	for _, route := range driver.schemaRoutes {
		if route.command == command && pveSchemaPathMatches(route.path, path) {
			return nil
		}
	}
	return fmt.Errorf("PVE API schema is unavailable")
}

func (driver *Driver) schemaAvailable(ctx context.Context, command, path string) bool {
	return driver.requireSchema(ctx, command, path) == nil
}

func splitPVEList(value string) []string {
	parts := strings.FieldsFunc(value, func(character rune) bool {
		return character == ',' || character == ';' || character == ' ' || character == '\t'
	})
	parts = slices.DeleteFunc(parts, func(part string) bool { return part == "" })
	slices.Sort(parts)
	return slices.Compact(parts)
}

func currentBootID() string {
	raw, err := os.ReadFile("/proc/sys/kernel/random/boot_id")
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(raw))
}

func (driver *Driver) get(ctx context.Context, path string, extra ...string) ([]byte, error) {
	arguments := []string{"get", path}
	arguments = append(arguments, extra...)
	arguments = append(arguments, "--output-format", "json")
	return driver.run(ctx, arguments, nil)
}

func (driver *Driver) run(ctx context.Context, arguments []string, stdin io.Reader) ([]byte, error) {
	requestContext, cancel := context.WithTimeout(ctx, driver.timeout)
	defer cancel()
	local := make([]string, 1, len(arguments)+1)
	local[0] = "--noproxy"
	local = append(local, arguments...)
	return driver.runner.Run(requestContext, local, stdin)
}

func decodeData(raw []byte, output any) error {
	return json.Unmarshal(unwrapData(raw), output)
}

func unwrapData(raw []byte) []byte {
	// Only objects can wrap a data field. Avoid decoding entire resource lists twice.
	if trimmed := bytes.TrimSpace(raw); len(trimmed) == 0 || trimmed[0] != '{' {
		return raw
	}
	var envelope struct {
		Data json.RawMessage `json:"data"`
	}
	if json.Unmarshal(raw, &envelope) == nil && len(envelope.Data) > 0 {
		return envelope.Data
	}
	return raw
}

func decodeUPID(raw []byte) (string, error) {
	// pvesh task endpoints write worker progress before the final JSON result.
	// Only the final non-empty line is the API result; task output is not data.
	raw = bytes.TrimSpace(raw)
	if index := bytes.LastIndexByte(raw, '\n'); index >= 0 {
		raw = bytes.TrimSpace(raw[index+1:])
	}
	raw = unwrapData(raw)
	var upid string
	if err := json.Unmarshal(raw, &upid); err != nil || !upidPattern.MatchString(upid) {
		return "", fmt.Errorf("PVE task response does not contain a valid UPID")
	}
	return upid, nil
}

func validPVEName(value string) bool {
	return pveNamePattern.MatchString(value)
}

func powerState(value string) domain.PowerState {
	switch value {
	case "running":
		return domain.PowerStateRunning
	case "stopped":
		return domain.PowerStateStopped
	case "paused":
		return domain.PowerStatePaused
	default:
		return domain.PowerStateUnknown
	}
}

func compareGuest(left, right Guest) int {
	if left.Type != right.Type {
		return strings.Compare(string(left.Type), string(right.Type))
	}
	return cmp.Compare(left.VMID, right.VMID)
}

var (
	pveNamePattern             = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9.-]{0,62}$`)
	pveStorageIDPattern        = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,63}$`)
	pveBridgePattern           = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.:-]{0,31}$`)
	pveGuestInterfacePattern   = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.:@-]{0,63}$`)
	pveQEMUDiskPattern         = regexp.MustCompile(`^(scsi|sata|virtio|ide)[0-9]{1,2}$`)
	pveLXCMountPattern         = regexp.MustCompile(`^mp[0-9]{1,2}$`)
	pveDigestPattern           = regexp.MustCompile(`^[a-f0-9]{40,64}$`)
	upidPattern                = regexp.MustCompile(`^UPID:[^\s/:]+:[A-Fa-f0-9]+:[A-Fa-f0-9]+:[A-Fa-f0-9]+:[^\s:]+:[^\s:]*:[^\s:]+:$`)
	pveProvisionReceiptPattern = regexp.MustCompile(`^pve-provision:[a-f0-9]{64}$`)
)
