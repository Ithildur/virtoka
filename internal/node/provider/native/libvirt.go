package native

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/node/provider"
	libvirt "github.com/digitalocean/go-libvirt"
	"github.com/digitalocean/go-libvirt/socket/dialers"
)

var libvirtSockets = []string{
	"/run/libvirt/libvirt-sock",
	"/run/libvirt/virtqemud-sock",
}

// LibvirtBackend connects only to the local privileged libvirt UNIX socket.
type LibvirtBackend struct {
	timeout time.Duration
	sockets []string

	migrationMu sync.Mutex
	migrations  map[domain.LiveMigrationSessionID]*libvirtMigration
	closed      bool
}

func NewLibvirtBackend(timeout time.Duration) (*LibvirtBackend, error) {
	if timeout < time.Second || timeout > 5*time.Minute {
		return nil, fmt.Errorf("Native libvirt timeout is invalid")
	}
	return &LibvirtBackend{timeout: timeout, sockets: append([]string(nil), libvirtSockets...)}, nil
}

func (backend *LibvirtBackend) Do(ctx context.Context, action func(Session) error) error {
	if action == nil {
		return fmt.Errorf("Native libvirt action is required")
	}
	deadline := time.Now().Add(backend.timeout)
	if requested, ok := ctx.Deadline(); ok && requested.Before(deadline) {
		deadline = requested
	}
	connection, err := backend.dial(ctx)
	if err != nil {
		return fmt.Errorf("%w: connect local libvirt", provider.ErrProviderUnavailable)
	}
	defer connection.Close()
	if err := connection.SetDeadline(deadline); err != nil {
		return fmt.Errorf("%w: bound local libvirt session", provider.ErrProviderUnavailable)
	}
	client := libvirt.NewWithDialer(dialers.NewAlreadyConnected(connection))
	cancelled := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
			_ = connection.SetDeadline(time.Now())
		case <-cancelled:
		}
	}()
	defer close(cancelled)
	if err := client.ConnectToURI(libvirt.QEMUSystem); err != nil {
		return fmt.Errorf("%w: open qemu:///system", provider.ErrProviderUnavailable)
	}
	defer client.Disconnect()
	if err := action(&libvirtSession{client: client}); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return err
	}
	return nil
}

func (backend *LibvirtBackend) dial(ctx context.Context) (net.Conn, error) {
	dialer := net.Dialer{Timeout: backend.timeout}
	var joined error
	for _, socket := range backend.sockets {
		connection, err := dialer.DialContext(ctx, "unix", socket)
		if err == nil {
			return connection, nil
		}
		joined = errors.Join(joined, err)
	}
	return nil, joined
}

type libvirtSession struct {
	client *libvirt.Libvirt
}

func (session *libvirtSession) Versions() (uint64, uint64, error) {
	libVersion, err := session.client.ConnectGetLibVersion()
	if err != nil {
		return 0, 0, err
	}
	qemuVersion, err := session.client.ConnectGetVersion()
	return libVersion, qemuVersion, err
}

func (session *libvirtSession) Capabilities() (string, error) {
	return session.client.ConnectGetCapabilities()
}

func (session *libvirtSession) DomainCapabilities(architecture, machine string) (string, error) {
	if !domain.ValidNativeMachineABI(architecture, machine) {
		return "", fmt.Errorf("Native machine capability target is invalid")
	}
	return session.client.ConnectGetDomainCapabilities(nil, libvirt.OptString{architecture},
		libvirt.OptString{machine}, libvirt.OptString{"kvm"}, 0)
}

func (session *libvirtSession) NodeInfo() (uint64, uint32, error) {
	_, memory, cpus, _, _, _, _, _, err := session.client.NodeGetInfo()
	if err != nil || cpus < 1 {
		return 0, 0, err
	}
	return memory, uint32(cpus), nil
}

func (session *libvirtSession) Domains() ([]DomainRef, error) {
	domains, _, err := session.client.ConnectListAllDomains(1,
		libvirt.ConnectListDomainsActive|libvirt.ConnectListDomainsInactive)
	if err != nil {
		return nil, err
	}
	result := make([]DomainRef, 0, len(domains))
	for _, item := range domains {
		result = append(result, domainRef(item))
	}
	return result, nil
}

func (session *libvirtSession) DomainByUUID(value string) (DomainRef, error) {
	uuid, err := parseUUID(value)
	if err != nil {
		return DomainRef{}, err
	}
	domainValue, err := session.client.DomainLookupByUUID(uuid)
	if libvirt.IsNotFound(err) {
		return DomainRef{}, provider.ErrInvalidTarget
	}
	if err != nil {
		return DomainRef{}, err
	}
	return domainRef(domainValue), nil
}

func (session *libvirtSession) DomainXML(ref DomainRef) (string, error) {
	domainValue, err := session.libvirtDomain(ref)
	if err != nil {
		return "", err
	}
	return session.client.DomainGetXMLDesc(domainValue, libvirt.DomainXMLInactive)
}

func (session *libvirtSession) DomainSecureXML(ref DomainRef) (string, error) {
	domainValue, err := session.libvirtDomain(ref)
	if err != nil {
		return "", err
	}
	return session.client.DomainGetXMLDesc(domainValue,
		libvirt.DomainXMLInactive|libvirt.DomainXMLSecure)
}

func (session *libvirtSession) DomainLiveXML(ref DomainRef) (string, error) {
	domainValue, err := session.libvirtDomain(ref)
	if err != nil {
		return "", err
	}
	return session.client.DomainGetXMLDesc(domainValue, 0)
}

func (session *libvirtSession) LookupNWFilter(name string) (string, bool, error) {
	filter, err := session.client.NwfilterLookupByName(name)
	if err != nil {
		var libvirtError libvirt.Error
		if errors.As(err, &libvirtError) && libvirtError.Code == uint32(libvirt.ErrNoNwfilter) {
			return "", false, nil
		}
		return "", false, err
	}
	document, err := session.client.NwfilterGetXMLDesc(filter, 0)
	if err != nil {
		return "", true, err
	}
	return document, true, nil
}

func (session *libvirtSession) DefineNWFilter(document string) error {
	if document == "" || len(document) > maximumNWFilterArtifactBytes {
		return fmt.Errorf("libvirt nwfilter XML is invalid")
	}
	_, err := session.client.NwfilterDefineXMLFlags(document, uint32(libvirt.NwfilterDefineValidate))
	return err
}

func (session *libvirtSession) UndefineNWFilter(name string) error {
	filter, err := session.client.NwfilterLookupByName(name)
	if err != nil {
		return err
	}
	return session.client.NwfilterUndefine(filter)
}

func (session *libvirtSession) DomainState(ref DomainRef) (domain.PowerState, error) {
	domainValue, err := session.libvirtDomain(ref)
	if err != nil {
		return domain.PowerStateUnknown, err
	}
	state, _, err := session.client.DomainGetState(domainValue, 0)
	if err != nil {
		return domain.PowerStateUnknown, err
	}
	return nativePowerState(libvirt.DomainState(state)), nil
}

func nativePowerState(state libvirt.DomainState) domain.PowerState {
	switch state {
	case libvirt.DomainRunning, libvirt.DomainBlocked:
		return domain.PowerStateRunning
	case libvirt.DomainPaused, libvirt.DomainPmsuspended:
		return domain.PowerStatePaused
	case libvirt.DomainShutoff:
		return domain.PowerStateStopped
	default:
		// SHUTDOWN and CRASHED can still own a live QEMU process and its devices.
		return domain.PowerStateUnknown
	}
}

func (session *libvirtSession) DomainPowerStates(refs []DomainRef) (map[string]domain.PowerState, error) {
	stats, err := session.domainStats(refs, uint32(libvirt.DomainStatsState))
	if err != nil {
		return nil, err
	}
	powers := make(map[string]domain.PowerState, len(stats))
	for id, sample := range stats {
		powers[id] = sample.Power
	}
	return powers, nil
}

func (session *libvirtSession) DomainRuntimeStats(refs []DomainRef) (map[string]DomainRuntimeStats, error) {
	groups := uint32(libvirt.DomainStatsState | libvirt.DomainStatsCPUTotal |
		libvirt.DomainStatsBalloon | libvirt.DomainStatsInterface | libvirt.DomainStatsBlock)
	return session.domainStats(refs, groups)
}

func (session *libvirtSession) domainStats(refs []DomainRef, groups uint32) (map[string]DomainRuntimeStats, error) {
	result := make(map[string]DomainRuntimeStats, len(refs))
	if len(refs) == 0 {
		return result, nil
	}
	domains := make([]libvirt.Domain, 0, len(refs))
	for _, ref := range refs {
		value, err := session.libvirtDomain(ref)
		if err != nil {
			return nil, err
		}
		domains = append(domains, value)
	}
	records, err := session.client.ConnectGetAllDomainStats(domains, groups, 0)
	if err != nil {
		return nil, fmt.Errorf("read bulk libvirt domain statistics: %w", err)
	}
	for _, record := range records {
		id := formatUUID(record.Dom.UUID)
		if _, exists := result[id]; exists {
			return nil, fmt.Errorf("bulk libvirt statistics contain a duplicate domain")
		}
		stats, err := decodeDomainRuntimeStats(record.Params)
		if err != nil {
			return nil, fmt.Errorf("decode libvirt statistics for %s: %w", id, err)
		}
		result[id] = stats
	}
	return result, nil
}

const maxDomainStatDevices = 4096

func decodeDomainRuntimeStats(params []libvirt.TypedParam) (DomainRuntimeStats, error) {
	byName := make(map[string]libvirt.TypedParam, len(params))
	for _, param := range params {
		if param.Field == "" {
			return DomainRuntimeStats{}, fmt.Errorf("statistic name is absent")
		}
		if _, exists := byName[param.Field]; exists {
			return DomainRuntimeStats{}, fmt.Errorf("statistic %q is duplicated", param.Field)
		}
		byName[param.Field] = param
	}
	state, ok := typedInt32(byName[libvirt.DomainStatsStateState])
	if !ok {
		return DomainRuntimeStats{}, fmt.Errorf("domain state is absent")
	}
	result := DomainRuntimeStats{Power: nativePowerState(libvirt.DomainState(state)),
		Disks: make(map[string]DomainBlockStats), Interfaces: make(map[string]DomainInterfaceStats)}
	if value, ok := typedUint64(byName[libvirt.DomainStatsCPUTime]); ok {
		result.CPUTimeNanos = value
		result.CPUAvailable = true
	}
	if value, ok := typedUint64(byName[libvirt.DomainStatsBalloonCurrent]); ok {
		if value > ^uint64(0)/(1<<10) {
			return DomainRuntimeStats{}, fmt.Errorf("domain memory overflows bytes")
		}
		result.MemoryUsedBytes = domain.Bytes(value * (1 << 10))
		result.MemoryAvailable = true
	}
	blockCount, err := typedCount(byName, libvirt.DomainStatsBlockCount)
	if err != nil {
		return DomainRuntimeStats{}, err
	}
	for index := uint32(0); index < blockCount; index++ {
		prefix := libvirt.DomainStatsBlockPrefix + fmt.Sprint(index)
		name, ok := typedString(byName[prefix+libvirt.DomainStatsBlockSuffixName])
		if !ok {
			continue
		}
		readOps, readOpsOK := typedUint64(byName[prefix+libvirt.DomainStatsBlockSuffixRdReqs])
		readBytes, readBytesOK := typedUint64(byName[prefix+libvirt.DomainStatsBlockSuffixRdBytes])
		writeOps, writeOpsOK := typedUint64(byName[prefix+libvirt.DomainStatsBlockSuffixWrReqs])
		writeBytes, writeBytesOK := typedUint64(byName[prefix+libvirt.DomainStatsBlockSuffixWrBytes])
		if !readOpsOK || !readBytesOK || !writeOpsOK || !writeBytesOK {
			continue
		}
		if name == "" {
			return DomainRuntimeStats{}, fmt.Errorf("block statistic target is absent")
		}
		if _, exists := result.Disks[name]; exists {
			return DomainRuntimeStats{}, fmt.Errorf("block statistic target %q is duplicated", name)
		}
		result.Disks[name] = DomainBlockStats{ReadBytes: readBytes, WriteBytes: writeBytes,
			ReadOps: readOps, WriteOps: writeOps}
	}
	networkCount, err := typedCount(byName, libvirt.DomainStatsNetCount)
	if err != nil {
		return DomainRuntimeStats{}, err
	}
	for index := uint32(0); index < networkCount; index++ {
		prefix := libvirt.DomainStatsNetPrefix + fmt.Sprint(index)
		name, ok := typedString(byName[prefix+libvirt.DomainStatsNetSuffixName])
		if !ok {
			continue
		}
		rxBytes, rxOK := typedUint64(byName[prefix+libvirt.DomainStatsNetSuffixRxBytes])
		txBytes, txOK := typedUint64(byName[prefix+libvirt.DomainStatsNetSuffixTxBytes])
		if !rxOK || !txOK {
			continue
		}
		if name == "" {
			return DomainRuntimeStats{}, fmt.Errorf("interface statistic target is absent")
		}
		if _, exists := result.Interfaces[name]; exists {
			return DomainRuntimeStats{}, fmt.Errorf("interface statistic target %q is duplicated", name)
		}
		result.Interfaces[name] = DomainInterfaceStats{RXBytes: rxBytes, TXBytes: txBytes}
	}
	return result, nil
}

func typedCount(params map[string]libvirt.TypedParam, name string) (uint32, error) {
	param, exists := params[name]
	if !exists {
		return 0, nil
	}
	value, ok := typedUint32(param)
	if !ok || value > maxDomainStatDevices {
		return 0, fmt.Errorf("statistic %q count is invalid", name)
	}
	return value, nil
}

func typedInt32(param libvirt.TypedParam) (int32, bool) {
	if param.Value.D != uint32(libvirt.TypedParamInt) {
		return 0, false
	}
	value, ok := param.Value.I.(int32)
	return value, ok
}

func typedUint32(param libvirt.TypedParam) (uint32, bool) {
	if param.Value.D != uint32(libvirt.TypedParamUint) {
		return 0, false
	}
	value, ok := param.Value.I.(uint32)
	return value, ok
}

func typedUint64(param libvirt.TypedParam) (uint64, bool) {
	if param.Value.D != uint32(libvirt.TypedParamUllong) {
		return 0, false
	}
	value, ok := param.Value.I.(uint64)
	return value, ok
}

func typedString(param libvirt.TypedParam) (string, bool) {
	if param.Value.D != uint32(libvirt.TypedParamString) {
		return "", false
	}
	value, ok := param.Value.I.(string)
	return value, ok
}

func (session *libvirtSession) DomainAutostart(ref DomainRef) (bool, error) {
	domainValue, err := session.libvirtDomain(ref)
	if err != nil {
		return false, err
	}
	value, err := session.client.DomainGetAutostart(domainValue)
	return value != 0, err
}

func (session *libvirtSession) VNCConnection(ref DomainRef) (net.Addr, string, error) {
	graphics, err := session.vncGraphics(ref)
	if err != nil {
		return nil, "", err
	}
	if vncUsesSocket(graphics) {
		socket := graphics.Listeners[0].Socket
		if !filepath.IsAbs(socket) || filepath.Clean(socket) != socket || filepath.Base(socket) != "vnc.sock" ||
			graphics.Socket != "" && graphics.Socket != socket {
			return nil, "", fmt.Errorf("libvirt VNC socket is invalid")
		}
		// Libvirt omits the generated socket in migratable XML and retains an
		// explicit path. Only open the per-domain socket managed by libvirt.
		domainValue, err := session.libvirtDomain(ref)
		if err != nil {
			return nil, "", err
		}
		document, err := session.client.DomainGetXMLDesc(domainValue, libvirt.DomainXMLMigratable)
		if err != nil {
			return nil, "", err
		}
		uuid, migratable, err := vncDefinition(document)
		if err != nil || uuid != ref.UUID || migratable == nil || !vncUsesSocket(migratable) ||
			migratable.Socket != "" || migratable.Listeners[0].Socket != "" {
			return nil, "", fmt.Errorf("libvirt VNC socket is not generated")
		}
		return &net.UnixAddr{Name: socket, Net: "unix"}, graphics.Password, nil
	}
	if graphics.Port < 5900 || graphics.Port > 65535 {
		return nil, "", fmt.Errorf("libvirt VNC endpoint is unavailable")
	}
	return &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: graphics.Port}, graphics.Password, nil
}

func (session *libvirtSession) VNCCredential(ref DomainRef) (string, error) {
	graphics, err := session.vncGraphics(ref)
	if err != nil {
		return "", err
	}
	return graphics.Password, nil
}

func (session *libvirtSession) vncGraphics(ref DomainRef) (*graphicsXML, error) {
	domainValue, err := session.libvirtDomain(ref)
	if err != nil {
		return nil, err
	}
	document, err := session.client.DomainGetXMLDesc(domainValue, libvirt.DomainXMLSecure)
	if err != nil {
		return nil, err
	}
	uuid, graphics, err := vncDefinition(document)
	if err != nil || uuid != ref.UUID || graphics == nil {
		return nil, fmt.Errorf("libvirt VNC graphics are invalid")
	}
	socket := vncUsesSocket(graphics)
	if !socket && (graphics.Socket != "" || graphics.Listen != "127.0.0.1" || len(graphics.Listeners) != 1 ||
		graphics.Listeners[0].Type != "address" || graphics.Listeners[0].Address != "127.0.0.1") {
		return nil, fmt.Errorf("libvirt VNC endpoint is not loopback-bound")
	}
	if (!socket && graphics.Password == "") || len(graphics.Password) > 128 {
		return nil, fmt.Errorf("libvirt VNC credential is unavailable")
	}
	for _, character := range []byte(graphics.Password) {
		if character < '!' || character > '~' {
			return nil, fmt.Errorf("libvirt VNC credential is invalid")
		}
	}
	if graphics.PasswordValidTo != "" {
		expires, err := time.Parse("2006-01-02T15:04:05", graphics.PasswordValidTo)
		if err != nil || !expires.After(time.Now().UTC()) {
			return nil, fmt.Errorf("libvirt VNC credential has expired")
		}
	}
	return graphics, nil
}

func (session *libvirtSession) SetDomainAutostart(ref DomainRef, enabled bool) error {
	domainValue, err := session.libvirtDomain(ref)
	if err != nil {
		return err
	}
	value := int32(0)
	if enabled {
		value = 1
	}
	return session.client.DomainSetAutostart(domainValue, value)
}

func (session *libvirtSession) RenameDomain(ref DomainRef, name string) (DomainRef, error) {
	if domain.ValidateServerName(name) != nil {
		return DomainRef{}, fmt.Errorf("libvirt domain name is invalid")
	}
	domainValue, err := session.libvirtDomain(ref)
	if err != nil {
		return DomainRef{}, err
	}
	if _, err := session.client.DomainRename(domainValue, libvirt.OptString{name}, 0); err != nil {
		return DomainRef{}, err
	}
	ref.Name = name
	return ref, nil
}

func (session *libvirtSession) SetDomainDescription(ref DomainRef, description string) error {
	if len(description) > 1024 || strings.ContainsAny(description, "\x00\r") {
		return fmt.Errorf("libvirt domain description is invalid")
	}
	domainValue, err := session.libvirtDomain(ref)
	if err != nil {
		return err
	}
	metadata := libvirt.OptString{}
	if description != "" {
		metadata = libvirt.OptString{description}
	}
	return session.client.DomainSetMetadata(domainValue, int32(libvirt.DomainMetadataDescription),
		metadata, nil, nil, libvirt.DomainAffectConfig)
}

func (session *libvirtSession) SetDomainResources(ref DomainRef, current,
	desired domain.NativeResourceEnvelope) error {
	if current.Management != desired.Management || current.VCPUs == 0 ||
		current.VCPUsMaximum < current.VCPUs || desired.VCPUs == 0 ||
		desired.VCPUsMaximum < desired.VCPUs || current.MemoryBytes < 16<<20 ||
		current.MemoryMaximumBytes < current.MemoryBytes || desired.MemoryBytes < 16<<20 ||
		desired.MemoryMaximumBytes < desired.MemoryBytes ||
		uint64(current.MemoryBytes)%(1<<10) != 0 || uint64(current.MemoryMaximumBytes)%(1<<10) != 0 ||
		uint64(desired.MemoryBytes)%(1<<10) != 0 || uint64(desired.MemoryMaximumBytes)%(1<<10) != 0 {
		return fmt.Errorf("libvirt domain resources are invalid")
	}
	domainValue, err := session.libvirtDomain(ref)
	if err != nil {
		return err
	}
	setVCPUs := func(value uint32, maximum bool) error {
		flags := uint32(libvirt.DomainVCPUConfig)
		if maximum {
			flags |= uint32(libvirt.DomainVCPUMaximum)
		}
		return session.client.DomainSetVcpusFlags(domainValue, value, flags)
	}
	setMemory := func(value domain.Bytes, maximum bool) error {
		flags := uint32(libvirt.DomainMemConfig)
		if maximum {
			flags |= uint32(libvirt.DomainMemMaximum)
		}
		return session.client.DomainSetMemoryFlags(domainValue, uint64(value)/(1<<10), flags)
	}
	if desired.VCPUsMaximum > current.VCPUsMaximum {
		if err := setVCPUs(desired.VCPUsMaximum, true); err != nil {
			return err
		}
	}
	if desired.VCPUs != current.VCPUs {
		if err := setVCPUs(desired.VCPUs, false); err != nil {
			return err
		}
	}
	if desired.VCPUsMaximum < current.VCPUsMaximum {
		if err := setVCPUs(desired.VCPUsMaximum, true); err != nil {
			return err
		}
	}
	if desired.MemoryMaximumBytes > current.MemoryMaximumBytes {
		if err := setMemory(desired.MemoryMaximumBytes, true); err != nil {
			return err
		}
	}
	if desired.MemoryBytes != current.MemoryBytes {
		if err := setMemory(desired.MemoryBytes, false); err != nil {
			return err
		}
	}
	if desired.MemoryMaximumBytes < current.MemoryMaximumBytes {
		if err := setMemory(desired.MemoryMaximumBytes, true); err != nil {
			return err
		}
	}
	return nil
}

func (session *libvirtSession) SetDomainGuestAgent(ref DomainRef, enabled bool) error {
	domainValue, err := session.libvirtDomain(ref)
	if err != nil {
		return err
	}
	document, err := xml.Marshal(channelXML{Type: "unix",
		Target: channelTargetXML{Type: "virtio", Name: "org.qemu.guest_agent.0"}})
	if err != nil {
		return err
	}
	if enabled {
		return session.client.DomainAttachDeviceFlags(domainValue, string(document),
			uint32(libvirt.DomainDeviceModifyConfig))
	}
	return session.client.DomainDetachDeviceFlags(domainValue, string(document),
		uint32(libvirt.DomainDeviceModifyConfig))
}

func (session *libvirtSession) SetDomainOwnership(ref DomainRef, ownership ownershipXML, active bool) error {
	if ownership.XMLName.Local == "" {
		ownership.XMLName = xml.Name{Space: ownershipNamespace, Local: "ownership"}
	}
	ownership.XMLNS = ownershipNamespace
	if _, state, _, _ := parseOwnership([]ownershipXML{ownership}); state != domain.MarkerStateValid {
		return fmt.Errorf("libvirt ownership metadata is invalid")
	}
	raw, err := xml.Marshal(ownership)
	if err != nil || len(raw) > 256<<10 {
		return fmt.Errorf("libvirt ownership metadata is invalid")
	}
	domainValue, err := session.libvirtDomain(ref)
	if err != nil {
		return err
	}
	metadata := libvirt.OptString{string(raw)}
	key := libvirt.OptString{"ownership"}
	uri := libvirt.OptString{ownershipNamespace}
	if err := session.client.DomainSetMetadata(domainValue, int32(libvirt.DomainMetadataElement),
		metadata, key, uri, libvirt.DomainAffectConfig); err != nil {
		return err
	}
	if active {
		if err := session.client.DomainSetMetadata(domainValue, int32(libvirt.DomainMetadataElement),
			metadata, key, uri, libvirt.DomainAffectLive); err != nil {
			return err
		}
	}
	return nil
}

func (session *libvirtSession) domainDisk(ref DomainRef, document string, active bool, attach bool) error {
	if document == "" || len(document) > 64<<10 {
		return fmt.Errorf("libvirt disk XML is invalid")
	}
	var parsed diskXML
	if err := xml.Unmarshal([]byte(document), &parsed); err != nil || parsed.Type != "file" ||
		(parsed.Device != "disk" && parsed.Device != "cdrom") || parsed.Driver.Name != "qemu" ||
		parsed.Source.File == "" || parsed.Target.Device == "" || parsed.Target.Bus == "" {
		return fmt.Errorf("libvirt disk XML is invalid")
	}
	domainValue, err := session.libvirtDomain(ref)
	if err != nil {
		return err
	}
	flags := libvirt.DomainDeviceModifyConfig
	if active {
		flags |= libvirt.DomainDeviceModifyLive
	}
	if attach {
		return session.client.DomainAttachDeviceFlags(domainValue, document, uint32(flags))
	}
	return session.client.DomainDetachDeviceFlags(domainValue, document, uint32(flags))
}

func (session *libvirtSession) AttachDomainDisk(ref DomainRef, document string, active bool) error {
	return session.domainDisk(ref, document, active, true)
}

func (session *libvirtSession) DetachDomainDisk(ref DomainRef, document string, active bool) error {
	return session.domainDisk(ref, document, active, false)
}

func (session *libvirtSession) domainInterface(ref DomainRef, document string,
	active bool, attach bool) error {
	if document == "" || len(document) > 64<<10 {
		return fmt.Errorf("libvirt interface XML is invalid")
	}
	var parsed interfaceXML
	if err := xml.Unmarshal([]byte(document), &parsed); err != nil || parsed.Type != "bridge" ||
		parsed.MAC.Address == "" || parsed.Alias.Name == "" {
		return fmt.Errorf("libvirt interface XML is invalid")
	}
	domainValue, err := session.libvirtDomain(ref)
	if err != nil {
		return err
	}
	flags := libvirt.DomainDeviceModifyConfig
	if active {
		flags |= libvirt.DomainDeviceModifyLive
	}
	if attach {
		return session.client.DomainAttachDeviceFlags(domainValue, document, uint32(flags))
	}
	return session.client.DomainDetachDeviceFlags(domainValue, document, uint32(flags))
}

func (session *libvirtSession) AttachDomainInterface(ref DomainRef, document string, active bool) error {
	return session.domainInterface(ref, document, active, true)
}

func (session *libvirtSession) DetachDomainInterface(ref DomainRef, document string, active bool) error {
	return session.domainInterface(ref, document, active, false)
}

func (session *libvirtSession) UpdateDomainInterfaceLive(ref DomainRef, document string) error {
	if document == "" || len(document) > 64<<10 {
		return fmt.Errorf("libvirt interface XML is invalid")
	}
	var parsed interfaceXML
	if err := xml.Unmarshal([]byte(document), &parsed); err != nil || parsed.Type != "bridge" ||
		parsed.MAC.Address == "" || parsed.Source.Bridge == "" || parsed.Target.Device == "" {
		return fmt.Errorf("libvirt interface XML is invalid")
	}
	mac, err := net.ParseMAC(parsed.MAC.Address)
	if err != nil || len(mac) != 6 || net.HardwareAddr(mac).String() != parsed.MAC.Address {
		return fmt.Errorf("libvirt interface XML MAC is invalid")
	}
	domainValue, err := session.libvirtDomain(ref)
	if err != nil {
		return err
	}
	return session.client.DomainUpdateDeviceFlags(domainValue, document, libvirt.DomainDeviceModifyLive)
}

func (session *libvirtSession) DefineDomain(document string) (DomainRef, error) {
	document, err := session.prepareVNCDefinition(document)
	if err != nil {
		return DomainRef{}, err
	}
	domainValue, err := session.client.DomainDefineXML(document)
	if err != nil {
		return DomainRef{}, err
	}
	return domainRef(domainValue), nil
}

func (session *libvirtSession) StartDomain(ref DomainRef) error {
	domainValue, err := session.libvirtDomain(ref)
	if err != nil {
		return err
	}
	return session.client.DomainCreate(domainValue)
}

func (session *libvirtSession) SuspendDomain(ref DomainRef) error {
	domainValue, err := session.libvirtDomain(ref)
	if err != nil {
		return err
	}
	return session.client.DomainSuspend(domainValue)
}

func (session *libvirtSession) ResumeDomain(ref DomainRef) error {
	domainValue, err := session.libvirtDomain(ref)
	if err != nil {
		return err
	}
	return session.client.DomainResume(domainValue)
}

func (session *libvirtSession) ShutdownDomain(ref DomainRef) error {
	domainValue, err := session.libvirtDomain(ref)
	if err != nil {
		return err
	}
	return session.client.DomainShutdown(domainValue)
}

func (session *libvirtSession) PowerOffDomain(ref DomainRef) error {
	domainValue, err := session.libvirtDomain(ref)
	if err != nil {
		return err
	}
	return session.client.DomainDestroy(domainValue)
}

func (session *libvirtSession) SetUserPassword(ref DomainRef, username, password string, encrypted bool) error {
	domainValue, err := session.libvirtDomain(ref)
	if err != nil {
		return err
	}
	flags := libvirt.DomainSetUserPasswordFlags(0)
	if encrypted {
		flags = libvirt.DomainPasswordEncrypted
	}
	return session.client.DomainSetUserPassword(domainValue, libvirt.OptString{username},
		libvirt.OptString{password}, flags)
}

func (session *libvirtSession) GuestNetworkInterfaces(ref DomainRef) ([]GuestNetworkInterface, error) {
	var raw []struct {
		Name      string `json:"name"`
		MAC       string `json:"hardware-address"`
		Addresses []struct {
			Address string `json:"ip-address"`
			Family  string `json:"ip-address-type"`
			Prefix  uint8  `json:"prefix"`
		} `json:"ip-addresses"`
	}
	if err := session.guestAgentCommand(ref, "guest-network-get-interfaces", &raw); err != nil {
		return nil, err
	}
	if len(raw) > 64 {
		return nil, fmt.Errorf("QEMU Guest Agent returned too many network interfaces")
	}
	result := make([]GuestNetworkInterface, 0, len(raw))
	for _, item := range raw {
		if len(item.Addresses) > 64 {
			return nil, fmt.Errorf("QEMU Guest Agent returned too many interface addresses")
		}
		network := GuestNetworkInterface{Name: item.Name, MAC: item.MAC,
			Addresses: make([]GuestNetworkAddress, 0, len(item.Addresses))}
		for _, address := range item.Addresses {
			network.Addresses = append(network.Addresses, GuestNetworkAddress{
				Address: address.Address, Family: address.Family, Prefix: address.Prefix,
			})
		}
		result = append(result, network)
	}
	return result, nil
}

func (session *libvirtSession) GuestFilesystemStatus(ref DomainRef) (string, error) {
	var status string
	if err := session.guestAgentCommand(ref, "guest-fsfreeze-status", &status); err != nil {
		return "", err
	}
	if status != "thawed" && status != "frozen" {
		return "", fmt.Errorf("QEMU Guest Agent returned an invalid filesystem state")
	}
	return status, nil
}

func (session *libvirtSession) FreezeGuestFilesystems(ref DomainRef) error {
	status, err := session.GuestFilesystemStatus(ref)
	if err != nil {
		return err
	}
	if status != "thawed" {
		return provider.ErrProviderBusy
	}
	var frozen int64
	if err := session.guestAgentCommand(ref, "guest-fsfreeze-freeze", &frozen); err != nil {
		return err
	}
	if frozen < 0 {
		return fmt.Errorf("QEMU Guest Agent returned an invalid frozen filesystem count")
	}
	status, err = session.GuestFilesystemStatus(ref)
	if err != nil || status != "frozen" {
		return fmt.Errorf("QEMU Guest Agent did not confirm filesystem freeze")
	}
	return nil
}

func (session *libvirtSession) ThawGuestFilesystems(ref DomainRef) error {
	status, err := session.GuestFilesystemStatus(ref)
	if err != nil {
		return err
	}
	if status == "thawed" {
		return nil
	}
	var thawed int64
	if err := session.guestAgentCommand(ref, "guest-fsfreeze-thaw", &thawed); err != nil {
		return err
	}
	if thawed < 0 {
		return fmt.Errorf("QEMU Guest Agent returned an invalid thawed filesystem count")
	}
	status, err = session.GuestFilesystemStatus(ref)
	if err != nil || status != "thawed" {
		return fmt.Errorf("QEMU Guest Agent did not confirm filesystem thaw")
	}
	return nil
}

func (session *libvirtSession) guestAgentCommand(ref DomainRef, execute string, output any) error {
	domainValue, err := session.libvirtDomain(ref)
	if err != nil {
		return err
	}
	command, err := json.Marshal(struct {
		Execute string `json:"execute"`
	}{Execute: execute})
	if err != nil {
		return err
	}
	raw, err := session.client.QEMUDomainAgentCommand(domainValue, string(command), 15, 0)
	if err != nil || len(raw) != 1 {
		return fmt.Errorf("QEMU Guest Agent %s failed", execute)
	}
	var response struct {
		Return json.RawMessage `json:"return"`
	}
	if err := json.Unmarshal([]byte(raw[0]), &response); err != nil || len(response.Return) == 0 ||
		json.Unmarshal(response.Return, output) != nil {
		return fmt.Errorf("QEMU Guest Agent %s returned an invalid response", execute)
	}
	return nil
}

func (session *libvirtSession) UndefineDomain(ref DomainRef) error {
	domainValue, err := session.libvirtDomain(ref)
	if err != nil {
		return err
	}
	return session.client.DomainUndefineFlags(domainValue,
		libvirt.DomainUndefineManagedSave|libvirt.DomainUndefineSnapshotsMetadata|
			libvirt.DomainUndefineNvram|libvirt.DomainUndefineTpm)
}

func (session *libvirtSession) UndefineDomainForReinstall(ref DomainRef) error {
	domainValue, err := session.libvirtDomain(ref)
	if err != nil {
		return err
	}
	return session.client.DomainUndefineFlags(domainValue,
		libvirt.DomainUndefineManagedSave|libvirt.DomainUndefineSnapshotsMetadata|
			libvirt.DomainUndefineNvram|libvirt.DomainUndefineKeepTpm)
}

func linuxMountIdentity(path string) (string, error) {
	facts, err := inspectLinuxMount(path)
	return facts.Identity, err
}

type linuxMountFacts struct {
	Identity   string
	Filesystem string
	Device     string
}

func inspectLinuxMount(path string) (linuxMountFacts, error) {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return linuxMountFacts{}, fmt.Errorf("storage path is not canonical")
	}
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		return linuxMountFacts{}, err
	}
	info, err := os.Stat(resolved)
	if err != nil || !info.IsDir() {
		return linuxMountFacts{}, fmt.Errorf("storage path is not a directory")
	}
	file, err := os.Open("/proc/self/mountinfo")
	if err != nil {
		return linuxMountFacts{}, err
	}
	defer file.Close()
	bestPoint := ""
	best := linuxMountFacts{}
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 4096), 1<<20)
	for scanner.Scan() {
		fields := strings.Fields(scanner.Text())
		separator := -1
		for index, field := range fields {
			if field == "-" {
				separator = index
				break
			}
		}
		if separator < 6 || len(fields) <= separator+2 {
			continue
		}
		root, okRoot := decodeMountField(fields[3])
		point, okPoint := decodeMountField(fields[4])
		source, okSource := decodeMountField(fields[separator+2])
		if !okRoot || !okPoint || !okSource || !filepath.IsAbs(point) ||
			resolved != point && !strings.HasPrefix(resolved, strings.TrimSuffix(point, "/")+"/") ||
			len(point) <= len(bestPoint) {
			continue
		}
		raw := fields[2] + "\x00" + root + "\x00" + fields[separator+1] + "\x00" + source
		digest := sha256.Sum256([]byte(raw))
		bestPoint = point
		best = linuxMountFacts{Identity: "sha256:" + hex.EncodeToString(digest[:]),
			Filesystem: fields[separator+1], Device: source}
	}
	if err := scanner.Err(); err != nil {
		return linuxMountFacts{}, err
	}
	if best.Identity == "" || best.Filesystem == "" || best.Device == "" {
		return linuxMountFacts{}, fmt.Errorf("storage mount is absent")
	}
	return best, nil
}

func decodeMountField(value string) (string, bool) {
	replacer := strings.NewReplacer(`\040`, " ", `\011`, "\t", `\012`, "\n", `\134`, `\`)
	decoded := replacer.Replace(value)
	return decoded, !strings.Contains(decoded, `\0`)
}

func (session *libvirtSession) DomainCheckpoint(ref DomainRef,
	name string) (DomainCheckpointState, bool, error) {
	domainValue, err := session.libvirtDomain(ref)
	if err != nil {
		return DomainCheckpointState{}, false, err
	}
	checkpoint, err := session.client.DomainCheckpointLookupByName(domainValue, name, 0)
	if err != nil {
		var libvirtErr libvirt.Error
		if errors.As(err, &libvirtErr) && libvirt.ErrorNumber(libvirtErr.Code) == libvirt.ErrNoDomainCheckpoint {
			return DomainCheckpointState{}, false, nil
		}
		return DomainCheckpointState{}, false, err
	}
	document, err := session.client.DomainCheckpointGetXMLDesc(checkpoint,
		uint32(libvirt.DomainCheckpointXMLNoDomain))
	if err != nil {
		return DomainCheckpointState{}, false, err
	}
	var parsed domainCheckpointXML
	if xml.Unmarshal([]byte(document), &parsed) != nil || parsed.Name != name {
		return DomainCheckpointState{}, false, fmt.Errorf("libvirt checkpoint metadata is invalid")
	}
	state := DomainCheckpointState{Name: parsed.Name, Bitmaps: make(map[string]string, len(parsed.Disks.Disks))}
	for _, disk := range parsed.Disks.Disks {
		if disk.Name == "" || disk.Checkpoint != "bitmap" || disk.Bitmap == "" {
			continue
		}
		if _, duplicate := state.Bitmaps[disk.Name]; duplicate {
			return DomainCheckpointState{}, false, fmt.Errorf("libvirt checkpoint disk is duplicated")
		}
		state.Bitmaps[disk.Name] = disk.Bitmap
	}
	return state, true, nil
}

func (session *libvirtSession) BeginDomainBackup(ref DomainRef, document, checkpointDocument string) error {
	domainValue, err := session.libvirtDomain(ref)
	if err != nil {
		return err
	}
	checkpoint := libvirt.OptString{}
	if checkpointDocument != "" {
		checkpoint = libvirt.OptString{checkpointDocument}
	}
	return session.client.DomainBackupBegin(domainValue, document, checkpoint,
		libvirt.DomainBackupBeginReuseExternal)
}

func (session *libvirtSession) SetDomainBackupSpeed(ref DomainRef, device string, bytesPerSecond uint64) error {
	domainValue, err := session.libvirtDomain(ref)
	if err != nil {
		return err
	}
	return session.client.DomainBlockJobSetSpeed(domainValue, device, bytesPerSecond,
		libvirt.DomainBlockJobSpeedBandwidthBytes)
}

func (session *libvirtSession) DomainBackupState(ref DomainRef) (BackupJobState, error) {
	domainValue, err := session.libvirtDomain(ref)
	if err != nil {
		return BackupJobAbsent, err
	}
	state, _, err := session.client.DomainGetJobStats(domainValue,
		libvirt.DomainJobStatsCompleted|libvirt.DomainJobStatsKeepCompleted)
	if err != nil {
		return BackupJobAbsent, err
	}
	switch libvirt.DomainJobType(state) {
	case libvirt.DomainJobNone:
		return BackupJobAbsent, nil
	case libvirt.DomainJobBounded, libvirt.DomainJobUnbounded:
		return BackupJobRunning, nil
	case libvirt.DomainJobCompleted:
		return BackupJobSucceeded, nil
	case libvirt.DomainJobFailed, libvirt.DomainJobCancelled:
		return BackupJobFailed, nil
	default:
		return BackupJobAbsent, fmt.Errorf("libvirt Backup job state is invalid")
	}
}

func (session *libvirtSession) libvirtDomain(ref DomainRef) (libvirt.Domain, error) {
	uuid, err := parseUUID(ref.UUID)
	if err != nil {
		return libvirt.Domain{}, err
	}
	return libvirt.Domain{Name: ref.Name, UUID: uuid, ID: -1}, nil
}

func domainRef(value libvirt.Domain) DomainRef {
	return DomainRef{Name: value.Name, UUID: formatUUID(value.UUID)}
}

func parseUUID(value string) (libvirt.UUID, error) {
	var result libvirt.UUID
	if len(value) != 36 || value[8] != '-' || value[13] != '-' || value[18] != '-' || value[23] != '-' {
		return result, errors.New("UUID is invalid")
	}
	raw := make([]byte, 32)
	position := 0
	for _, character := range value {
		if character == '-' {
			continue
		}
		if position >= len(raw) {
			return result, errors.New("UUID is invalid")
		}
		raw[position] = byte(character)
		position++
	}
	if position != len(raw) {
		return result, errors.New("UUID is invalid")
	}
	decoded, err := hex.DecodeString(string(raw))
	if err != nil || len(decoded) != len(result) {
		return result, errors.New("UUID is invalid")
	}
	copy(result[:], decoded)
	return result, nil
}

func formatUUID(value libvirt.UUID) string {
	raw := hex.EncodeToString(value[:])
	return raw[:8] + "-" + raw[8:12] + "-" + raw[12:16] + "-" + raw[16:20] + "-" + raw[20:]
}
