package native

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/xml"
	"fmt"
	"io"
	"net"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/nodeproto"
)

const (
	ownershipNamespace    = "urn:virtoka:ownership:v1"
	rescueNamespace       = "urn:virtoka:rescue:v1"
	maximumDomainXMLBytes = 4 << 20
)

type nicTargetRewrite struct {
	Before string
	After  string
}

type nicInterfaceRewrite struct {
	Before string
	After  string
}

type diskPolicyRewrite struct {
	Before domain.NativeDiskPolicy
	After  domain.NativeDiskPolicy
}

type diskImageRewrite struct {
	VolumeID     string
	LocationID   string
	BeforeObject string
	AfterObject  string
	BeforePath   string
	AfterPath    string
	BeforeFormat string
	AfterFormat  string
}

// rewriteDomainDevices moves the TAP and removes its VF reference in the same
// persistent definition. The VF handoff also installs the Native console.
func rewriteDomainDevices(document string, rewrites map[string]nicTargetRewrite, localizeVNC bool, securityModel string) (string, error) {
	if len(rewrites) == 0 || document == "" || len(document) > maximumDomainXMLBytes {
		return "", fmt.Errorf("Native NIC target rewrite is invalid")
	}
	type interfaceCapture struct {
		depth       int
		mac         string
		target      string
		targetToken int
	}
	decoder := xml.NewDecoder(strings.NewReader(document))
	decoder.Strict = true
	tokens := make([]xml.Token, 0, 256)
	stack := make([]xml.Name, 0, 16)
	seen := make(map[string]struct{}, len(rewrites))
	var capture *interfaceCapture
	for {
		token, err := decoder.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return "", fmt.Errorf("parse Native domain for NIC target rewrite: %w", err)
		}
		token = xml.CopyToken(token)
		switch typed := token.(type) {
		case xml.StartElement:
			parent := ""
			if len(stack) != 0 {
				parent = stack[len(stack)-1].Local
			}
			if localizeVNC && typed.Name.Space == "" && parent == "devices" && typed.Name.Local == "graphics" {
				if err := decoder.Skip(); err != nil {
					return "", err
				}
				start := xml.StartElement{Name: typed.Name}
				setXMLAttribute(&start, "type", "vnc")
				setXMLAttribute(&start, "autoport", "yes")
				setXMLAttribute(&start, "listen", "127.0.0.1")
				tokens = append(tokens, start, start.End())
				continue
			}
			if typed.Name.Space == ownershipNamespace && typed.Name.Local == "nic" && parent == "ownership" {
				if _, moved := rewrites[xmlAttribute(typed.Attr, "mac")]; moved {
					typed.Attr = removeXMLAttributes(typed.Attr, "vf-policy")
					token = typed
				}
			}
			if capture == nil && typed.Name.Local == "interface" && parent == "devices" {
				capture = &interfaceCapture{depth: len(stack) + 1, targetToken: -1}
			} else if capture != nil && len(stack) == capture.depth {
				switch typed.Name.Local {
				case "mac":
					capture.mac = xmlAttribute(typed.Attr, "address")
				case "target":
					capture.target = xmlAttribute(typed.Attr, "dev")
					capture.targetToken = len(tokens)
				}
			}
			stack = append(stack, typed.Name)
		case xml.EndElement:
			if len(stack) == 0 || stack[len(stack)-1] != typed.Name {
				return "", fmt.Errorf("Native domain XML nesting is invalid")
			}
			if capture != nil && len(stack) == capture.depth && typed.Name.Local == "interface" {
				if rewrite, exists := rewrites[capture.mac]; exists {
					if capture.targetToken < 0 || capture.target != rewrite.Before || rewrite.After == "" {
						return "", fmt.Errorf("Native NIC target changed before normalization")
					}
					if _, duplicate := seen[capture.mac]; duplicate {
						return "", fmt.Errorf("Native NIC MAC is duplicated")
					}
					start, ok := tokens[capture.targetToken].(xml.StartElement)
					if !ok {
						return "", fmt.Errorf("Native NIC target token is invalid")
					}
					updated := false
					for index := range start.Attr {
						if start.Attr[index].Name.Local == "dev" {
							start.Attr[index].Value = rewrite.After
							updated = true
						}
					}
					if !updated {
						return "", fmt.Errorf("Native NIC target attribute is missing")
					}
					tokens[capture.targetToken] = start
					seen[capture.mac] = struct{}{}
				}
				capture = nil
			}
			if len(stack) == 1 && securityModel != "" {
				label := xml.StartElement{Name: xml.Name{Local: "seclabel"}}
				setXMLAttribute(&label, "type", "dynamic")
				setXMLAttribute(&label, "model", securityModel)
				setXMLAttribute(&label, "relabel", "yes")
				tokens = append(tokens, label, label.End())
			}
			stack = stack[:len(stack)-1]
		}
		tokens = append(tokens, token)
	}
	if len(stack) != 0 || len(seen) != len(rewrites) {
		return "", fmt.Errorf("Native NIC target rewrite did not match every interface")
	}
	return renderXMLTokens(tokens, maximumDomainXMLBytes)
}

// rewriteDomainNICFilters removes only the direct filterref from explicitly
// matched interfaces and returns exact old/new device documents for a live
// libvirt update. Unknown interface elements and attributes are token-kept.
func rewriteDomainNICFilters(document string, expected map[string]string) (
	string, map[string]nicInterfaceRewrite, error) {
	if len(expected) == 0 || document == "" || len(document) > maximumDomainXMLBytes {
		return "", nil, fmt.Errorf("Native NIC filter rewrite is invalid")
	}
	type interfaceCapture struct {
		depth                  int
		start                  int
		mac                    string
		filterStart, filterEnd int
		filterDepth            int
		filterCount            int
	}
	decoder := xml.NewDecoder(strings.NewReader(document))
	decoder.Strict = true
	tokens := make([]xml.Token, 0, 256)
	stack := make([]xml.Name, 0, 16)
	removals := make(map[int]int, len(expected))
	result := make(map[string]nicInterfaceRewrite, len(expected))
	var capture *interfaceCapture
	for {
		token, err := decoder.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return "", nil, fmt.Errorf("parse Native domain for NIC filter rewrite: %w", err)
		}
		token = xml.CopyToken(token)
		switch typed := token.(type) {
		case xml.StartElement:
			parent := ""
			if len(stack) != 0 {
				parent = stack[len(stack)-1].Local
			}
			if capture == nil && typed.Name.Local == "interface" && parent == "devices" {
				capture = &interfaceCapture{depth: len(stack) + 1, start: len(tokens),
					filterStart: -1, filterEnd: -1}
			} else if capture != nil && len(stack) == capture.depth {
				switch typed.Name.Local {
				case "mac":
					capture.mac = xmlAttribute(typed.Attr, "address")
				case "filterref":
					capture.filterCount++
					capture.filterStart = len(tokens)
					capture.filterDepth = len(stack) + 1
				}
			}
			stack = append(stack, typed.Name)
		case xml.EndElement:
			if len(stack) == 0 || stack[len(stack)-1] != typed.Name {
				return "", nil, fmt.Errorf("Native domain XML nesting is invalid")
			}
			if capture != nil && typed.Name.Local == "filterref" &&
				len(stack) == capture.filterDepth {
				capture.filterEnd = len(tokens)
			}
			if capture != nil && len(stack) == capture.depth && typed.Name.Local == "interface" {
				if digest, exists := expected[capture.mac]; exists {
					if capture.filterCount != 1 || capture.filterStart < capture.start ||
						capture.filterEnd < capture.filterStart {
						return "", nil, fmt.Errorf("Native NIC filter binding changed before normalization")
					}
					if _, duplicate := result[capture.mac]; duplicate {
						return "", nil, fmt.Errorf("Native NIC MAC is duplicated")
					}
					filterRaw, err := renderXMLTokens(tokens[capture.filterStart:capture.filterEnd+1], 64<<10)
					if err != nil {
						return "", nil, err
					}
					var filter filterRefXML
					if xml.Unmarshal([]byte(filterRaw), &filter) != nil || xmlElementDigest(filter) != digest {
						return "", nil, fmt.Errorf("Native NIC filter evidence differs")
					}
					interfaceTokens := append(slices.Clone(tokens[capture.start:]), token)
					before, err := renderXMLTokens(interfaceTokens, 64<<10)
					if err != nil {
						return "", nil, err
					}
					localStart := capture.filterStart - capture.start
					localEnd := capture.filterEnd - capture.start
					without := make([]xml.Token, 0, len(interfaceTokens)-(localEnd-localStart+1))
					without = append(without, interfaceTokens[:localStart]...)
					without = append(without, interfaceTokens[localEnd+1:]...)
					after, err := renderXMLTokens(without, 64<<10)
					if err != nil {
						return "", nil, err
					}
					result[capture.mac] = nicInterfaceRewrite{Before: before, After: after}
					removals[capture.filterStart] = capture.filterEnd
				}
				capture = nil
			}
			stack = stack[:len(stack)-1]
		}
		tokens = append(tokens, token)
	}
	if len(stack) != 0 || len(result) != len(expected) {
		return "", nil, fmt.Errorf("Native NIC filter rewrite did not match every interface")
	}
	updated := make([]xml.Token, 0, len(tokens))
	for index := 0; index < len(tokens); index++ {
		if end, remove := removals[index]; remove {
			index = end
			continue
		}
		updated = append(updated, tokens[index])
	}
	raw, err := renderXMLTokens(updated, maximumDomainXMLBytes)
	if err != nil {
		return "", nil, err
	}
	return raw, result, nil
}

func renderXMLTokens(tokens []xml.Token, maximum int) (string, error) {
	var output bytes.Buffer
	encoder := xml.NewEncoder(&output)
	if err := encodeXMLTokens(encoder, tokens); err != nil {
		return "", err
	}
	if err := encoder.Flush(); err != nil {
		return "", err
	}
	if output.Len() == 0 || output.Len() > maximum {
		return "", fmt.Errorf("rendered Native XML is invalid")
	}
	return output.String(), nil
}

// rewriteDomainDiskPolicies changes only cache, I/O and discard driver
// attributes on exact persistent disk targets. Unknown domain content remains
// token-preserved and no guest-visible device field is rewritten.
func rewriteDomainDiskPolicies(document string, rewrites map[string]diskPolicyRewrite) (string, error) {
	if len(rewrites) == 0 || document == "" || len(document) > maximumDomainXMLBytes {
		return "", fmt.Errorf("Native disk policy rewrite is invalid")
	}
	type diskCapture struct {
		depth       int
		device      string
		target      string
		driverToken int
	}
	decoder := xml.NewDecoder(strings.NewReader(document))
	decoder.Strict = true
	tokens := make([]xml.Token, 0, 256)
	stack := make([]xml.Name, 0, 16)
	seen := make(map[string]struct{}, len(rewrites))
	var capture *diskCapture
	for {
		token, err := decoder.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return "", fmt.Errorf("parse Native domain for disk policy rewrite: %w", err)
		}
		token = xml.CopyToken(token)
		switch typed := token.(type) {
		case xml.StartElement:
			parent := ""
			if len(stack) != 0 {
				parent = stack[len(stack)-1].Local
			}
			if capture == nil && typed.Name.Local == "disk" && parent == "devices" {
				capture = &diskCapture{depth: len(stack) + 1, device: xmlAttribute(typed.Attr, "device"), driverToken: -1}
			} else if capture != nil && len(stack) == capture.depth {
				switch typed.Name.Local {
				case "driver":
					capture.driverToken = len(tokens)
				case "target":
					capture.target = xmlAttribute(typed.Attr, "dev")
				}
			}
			stack = append(stack, typed.Name)
		case xml.EndElement:
			if len(stack) == 0 || stack[len(stack)-1] != typed.Name {
				return "", fmt.Errorf("Native domain XML nesting is invalid")
			}
			if capture != nil && len(stack) == capture.depth && typed.Name.Local == "disk" {
				if rewrite, exists := rewrites[capture.target]; exists {
					if capture.device != "disk" || capture.driverToken < 0 || rewrite.Before.ValidateExisting() != nil ||
						rewrite.After.Validate() != nil || rewrite.Before == rewrite.After {
						return "", fmt.Errorf("Native disk policy rewrite contract is invalid")
					}
					if _, duplicate := seen[capture.target]; duplicate {
						return "", fmt.Errorf("Native disk target is duplicated")
					}
					driver, ok := tokens[capture.driverToken].(xml.StartElement)
					if !ok {
						return "", fmt.Errorf("Native disk driver token is invalid")
					}
					current := domain.NativeDiskPolicy{Cache: xmlAttribute(driver.Attr, "cache"),
						IO: xmlAttribute(driver.Attr, "io")}
					discard := xmlAttribute(driver.Attr, "discard")
					current.Discard = discard != "" && discard != "ignore"
					if current != rewrite.Before {
						return "", fmt.Errorf("Native disk policy changed before normalization")
					}
					setXMLAttribute(&driver, "cache", rewrite.After.Cache)
					setXMLAttribute(&driver, "io", rewrite.After.IO)
					if rewrite.Before.Discard != rewrite.After.Discard {
						if rewrite.After.Discard {
							setXMLAttribute(&driver, "discard", "unmap")
							setXMLAttribute(&driver, "detect_zeroes", "unmap")
						} else {
							driver.Attr = removeXMLAttributes(driver.Attr, "discard", "detect_zeroes")
						}
					}
					tokens[capture.driverToken] = driver
					seen[capture.target] = struct{}{}
				}
				capture = nil
			}
			stack = stack[:len(stack)-1]
		}
		tokens = append(tokens, token)
	}
	if len(stack) != 0 || len(seen) != len(rewrites) {
		return "", fmt.Errorf("Native disk policy rewrite did not match every disk")
	}
	return renderXMLTokens(tokens, maximumDomainXMLBytes)
}

// rewriteDomainDiskImages switches only the file source, driver format, and
// platform ownership object mapping for exact disk targets. Guest-visible bus,
// target, serial, address, controllers, and unknown XML remain untouched.
func rewriteDomainDiskImages(document string, rewrites map[string]diskImageRewrite) (string, error) {
	if len(rewrites) == 0 || document == "" || len(document) > maximumDomainXMLBytes {
		return "", fmt.Errorf("Native disk image rewrite is invalid")
	}
	type diskCapture struct {
		depth       int
		device      string
		target      string
		driverToken int
		sourceToken int
	}
	byVolume := make(map[string]diskImageRewrite, len(rewrites))
	for _, rewrite := range rewrites {
		if rewrite.VolumeID == "" || rewrite.LocationID == "" || rewrite.BeforeObject == "" ||
			rewrite.AfterObject == "" || rewrite.BeforeObject == rewrite.AfterObject ||
			rewrite.BeforePath == "" || rewrite.AfterPath == "" || rewrite.BeforePath == rewrite.AfterPath ||
			(rewrite.BeforeFormat != "qcow2" && rewrite.BeforeFormat != "raw") ||
			(rewrite.AfterFormat != "qcow2" && rewrite.AfterFormat != "raw") ||
			rewrite.BeforeFormat == rewrite.AfterFormat {
			return "", fmt.Errorf("Native disk image rewrite contract is invalid")
		}
		if _, duplicate := byVolume[rewrite.VolumeID]; duplicate {
			return "", fmt.Errorf("Native disk image Volume is duplicated")
		}
		byVolume[rewrite.VolumeID] = rewrite
	}
	decoder := xml.NewDecoder(strings.NewReader(document))
	decoder.Strict = true
	tokens := make([]xml.Token, 0, 256)
	stack := make([]xml.Name, 0, 16)
	seenDisks := make(map[string]struct{}, len(rewrites))
	seenVolumes := make(map[string]struct{}, len(rewrites))
	var capture *diskCapture
	for {
		token, err := decoder.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return "", fmt.Errorf("parse Native domain for disk image rewrite: %w", err)
		}
		token = xml.CopyToken(token)
		switch typed := token.(type) {
		case xml.StartElement:
			parent := xml.Name{}
			if len(stack) != 0 {
				parent = stack[len(stack)-1]
			}
			if typed.Name.Space == ownershipNamespace && typed.Name.Local == "volume" &&
				parent.Space == ownershipNamespace && parent.Local == "ownership" {
				volumeID := xmlAttribute(typed.Attr, "id")
				if rewrite, exists := byVolume[volumeID]; exists {
					if _, duplicate := seenVolumes[volumeID]; duplicate ||
						xmlAttribute(typed.Attr, "location-id") != rewrite.LocationID ||
						xmlAttribute(typed.Attr, "object-path") != rewrite.BeforeObject {
						return "", fmt.Errorf("Native disk ownership changed before normalization")
					}
					setXMLAttribute(&typed, "object-path", rewrite.AfterObject)
					token = typed
					seenVolumes[volumeID] = struct{}{}
				}
			}
			if capture == nil && typed.Name.Local == "disk" && parent.Local == "devices" {
				capture = &diskCapture{depth: len(stack) + 1,
					device: xmlAttribute(typed.Attr, "device"), driverToken: -1, sourceToken: -1}
			} else if capture != nil && len(stack) == capture.depth {
				switch typed.Name.Local {
				case "driver":
					capture.driverToken = len(tokens)
				case "source":
					capture.sourceToken = len(tokens)
				case "target":
					capture.target = xmlAttribute(typed.Attr, "dev")
				}
			}
			stack = append(stack, typed.Name)
		case xml.EndElement:
			if len(stack) == 0 || stack[len(stack)-1] != typed.Name {
				return "", fmt.Errorf("Native domain XML nesting is invalid")
			}
			if capture != nil && len(stack) == capture.depth && typed.Name.Local == "disk" {
				if rewrite, exists := rewrites[capture.target]; exists {
					if capture.device != "disk" || capture.driverToken < 0 || capture.sourceToken < 0 {
						return "", fmt.Errorf("Native disk image rewrite target is incomplete")
					}
					if _, duplicate := seenDisks[capture.target]; duplicate {
						return "", fmt.Errorf("Native disk image target is duplicated")
					}
					driver, driverOK := tokens[capture.driverToken].(xml.StartElement)
					source, sourceOK := tokens[capture.sourceToken].(xml.StartElement)
					if !driverOK || !sourceOK || xmlAttribute(driver.Attr, "type") != rewrite.BeforeFormat ||
						xmlAttribute(source.Attr, "file") != rewrite.BeforePath {
						return "", fmt.Errorf("Native disk image changed before normalization")
					}
					setXMLAttribute(&driver, "type", rewrite.AfterFormat)
					setXMLAttribute(&source, "file", rewrite.AfterPath)
					tokens[capture.driverToken] = driver
					tokens[capture.sourceToken] = source
					seenDisks[capture.target] = struct{}{}
				}
				capture = nil
			}
			stack = stack[:len(stack)-1]
		}
		tokens = append(tokens, token)
	}
	if len(stack) != 0 || len(seenDisks) != len(rewrites) || len(seenVolumes) != len(rewrites) {
		return "", fmt.Errorf("Native disk image rewrite did not match every object")
	}
	return renderXMLTokens(tokens, maximumDomainXMLBytes)
}

func removeXMLAttributes(attributes []xml.Attr, names ...string) []xml.Attr {
	return slices.DeleteFunc(attributes, func(attribute xml.Attr) bool {
		return slices.Contains(names, attribute.Name.Local)
	})
}

type domainConfig struct {
	UUID          string
	Title         string
	Spec          nativeDomainSpec
	VCPUsCurrent  uint32
	VCPUsMaximum  uint32
	MemoryCurrent domain.Bytes
	MemoryMaximum domain.Bytes
	Marker        *domain.OwnershipMarker
	MarkerState   domain.MarkerState
	Ownership     ownershipXML
	Disks         []domainDisk
	CloudInit     *domainDisk
	Media         []domainDisk
	NICs          []domainNIC
	ObservedDisks []observedDomainDisk
	ObservedNICs  []observedDomainNIC
	Console       bool
	NVRAM         string
	Supported     bool
	Secure        bool
	HasUnknown    bool
	raw           string
	document      domainXML
}

type nativeDomainSpec struct {
	Name        string                    `json:"name"`
	Description string                    `json:"description,omitempty"`
	Tags        []string                  `json:"tags,omitempty"`
	OnBoot      bool                      `json:"on_boot"`
	VCPUs       uint32                    `json:"vcpus"`
	MemoryBytes domain.Bytes              `json:"memory_bytes"`
	CPUType     string                    `json:"cpu_type"`
	Firmware    string                    `json:"firmware"`
	BootOrder   []domain.NativeBootDevice `json:"boot_order"`
	GuestAgent  bool                      `json:"guest_agent"`
}

type domainDisk struct {
	Device   string
	Bus      string
	Path     string
	ObjectID string
	Serial   string
	Format   string
	QoS      domain.BlockIOPolicy
}

type observedDomainDisk struct {
	Type       string
	Device     string
	Bus        string
	Target     string
	Address    string
	SourceKind string
	Path       string
	ObjectID   string
	Serial     string
	Format     string
	Cache      string
	IO         string
	Discard    bool
	SSD        bool
	IOThread   bool
	ReadOnly   bool
	QoS        domain.BlockIOPolicy
}

type domainNIC struct {
	ID           domain.NICID
	MAC          string
	Bridge       string
	Target       string
	Model        string
	VLANID       *uint16
	Rate         domain.NICRatePolicy
	Firewall     bool
	IPv4         string
	IPv6         string
	Disconnected bool
}

type observedDomainNIC struct {
	ID           domain.NICID
	SourceKind   string
	MAC          string
	Bridge       string
	Target       string
	Model        string
	Address      string
	VLANID       *uint16
	Rate         domain.NICRatePolicy
	FilterDigest string
	Filter       bool
}

func renderProvisionDomain(request nodeproto.NativeProvisionRequest, diskPath string,
	dataPaths []string, cloudInitPath, securityModel string, tpm *tpmXML) (string, error) {
	if request.Validate() != nil || !validManagedPath(diskPath) || !validManagedPath(cloudInitPath) ||
		len(dataPaths) != len(request.DataVolumes) || diskPath == cloudInitPath {
		return "", fmt.Errorf("Native domain render input is invalid")
	}
	seenPaths := map[string]struct{}{diskPath: {}, cloudInitPath: {}}
	for _, path := range dataPaths {
		if !validManagedPath(path) {
			return "", fmt.Errorf("Native data Volume path is invalid")
		}
		if _, exists := seenPaths[path]; exists {
			return "", fmt.Errorf("Native Volume path is duplicated")
		}
		seenPaths[path] = struct{}{}
	}
	cloudInitBus, cloudInitTarget, ok := domain.NativeCloudInitDiskTarget(
		request.Architecture, request.Hardware.SystemDisk.Bus, len(request.DataVolumes))
	if !ok {
		return "", fmt.Errorf("Native cloud-init disk target is invalid")
	}
	cloudInitDevice := "cdrom"
	if request.Architecture == "aarch64" {
		cloudInitDevice = "disk"
	}
	marker := ownershipXML{
		XMLName:       xml.Name{Space: ownershipNamespace, Local: "ownership"},
		XMLNS:         ownershipNamespace,
		ServerID:      string(request.Target.ServerID),
		Generation:    request.Operation.BindingGeneration,
		IncarnationID: request.Target.IncarnationID,
		Source:        "provision",
		OnBoot:        formatXMLBool(request.OnBoot),
		Tags:          slices.Clone(request.Tags),
	}
	systemTarget, _ := provisionDiskTarget(request.Hardware.SystemDisk.Bus, 0)
	marker.Volumes = append(marker.Volumes, ownershipVolumeXML{VolumeID: request.SystemVolume.VolumeID,
		Device: systemTarget, LocationID: string(request.SystemVolume.Location.LocationID),
		ObjectPath: request.SystemVolume.ObjectPath})
	for index, volume := range request.DataVolumes {
		device, _ := provisionDiskTarget(request.Hardware.SystemDisk.Bus, volume.DataIndex(index))
		marker.Volumes = append(marker.Volumes, ownershipVolumeXML{VolumeID: volume.VolumeID,
			Device: device, LocationID: string(volume.Location.LocationID),
			ObjectPath: volume.ObjectPath})
	}
	marker.Volumes = append(marker.Volumes, ownershipVolumeXML{VolumeID: request.CloudInitVolume.VolumeID,
		Device: cloudInitTarget, LocationID: string(request.CloudInitVolume.Location.LocationID),
		ObjectPath: request.CloudInitVolume.ObjectPath})
	for _, nic := range request.NICs {
		marker.NICs = append(marker.NICs, ownershipNICXML{NICID: string(nic.NICID), MAC: nic.MAC})
	}
	cpu, err := renderProvisionCPU(request)
	if err != nil {
		return "", err
	}
	clockOffset := "utc"
	if request.OS.Family == domain.GuestOSWindows {
		clockOffset = "localtime"
	}
	features := featuresXML{ACPI: &emptyXML{}, APIC: &emptyXML{}}
	if len(request.OS.HyperVFeatures) != 0 {
		features.HyperV = &hyperVXML{Mode: "custom"}
		for _, name := range request.OS.HyperVFeatures {
			features.HyperV.Features = append(features.HyperV.Features, rawElementXML{
				XMLName: xml.Name{Local: name}, Attrs: []xml.Attr{{Name: xml.Name{Local: "state"}, Value: "on"}},
			})
		}
	}
	document := domainXML{
		Type:           "kvm",
		Name:           request.Name,
		UUID:           request.Target.Native.DomainUUID,
		Description:    request.Description,
		SecurityLabels: []securityLabelXML{{Type: "dynamic", Model: securityModel, Relabel: "yes"}},
		Metadata:       metadataXML{Ownership: []ownershipXML{marker}},
		Memory:         memoryXML{Unit: "bytes", Value: uint64(request.MemoryBytes)},
		Current:        memoryXML{Unit: "bytes", Value: uint64(request.MemoryBytes)},
		VCPU:           vcpuXML{Placement: "static", Value: request.VCPUs},
		OS:             osXML{Type: osTypeXML{Arch: request.Architecture, Machine: request.Machine, Value: "hvm"}},
		Features:       features,
		CPU:            cpu,
		Clock:          clockXML{Offset: clockOffset},
		OnPowerOff:     "destroy",
		OnReboot:       "restart",
		OnCrash:        "destroy",
		IOThreads:      boolUint32(request.Hardware.SystemDisk.IOThread),
		Devices: devicesXML{
			Disks: []diskXML{{
				Type: "file", Device: "disk",
				Driver: provisionDiskDriver(request.SystemVolume.Format, request.Hardware.SystemDisk.IOPolicy(), false,
					request.Hardware.SystemDisk.IOThread && request.Hardware.SystemDisk.Bus == "virtio"),
				Source: diskSourceXML{File: diskPath}, Target: diskTarget(systemTarget, request.Hardware.SystemDisk.Bus, request.Hardware.SystemDisk.SSD),
				Serial: request.SystemVolume.VolumeID, IOTune: renderBlockIOPolicy(request.SystemVolume.QoS),
			}},
			// The libvirt definition boundary installs the VNC service credential.
			Graphics: []graphicsXML{{Type: "vnc", AutoPort: "yes", Listen: "127.0.0.1",
				Listeners: []listenXML{{Type: "address", Address: "127.0.0.1"}}}},
			Video:    []videoXML{{Model: videoModelXML{Type: "virtio", Heads: 1, Primary: "yes"}}},
			Consoles: []consoleXML{{Type: "pty", Target: consoleTargetXML{Type: "serial", Port: 0}}},
		},
	}
	if request.Hardware.SystemDisk.Bus == "scsi" {
		controller := controllerXML{Type: "scsi", Index: 0, Model: "virtio-scsi"}
		if request.Hardware.SystemDisk.IOThread {
			controller.Driver = &controllerDriverXML{IOThread: 1}
		}
		document.Devices.Controllers = []controllerXML{controller}
	}
	if request.Hardware.Balloon {
		document.Devices.Balloon = &balloonXML{Model: "virtio"}
	}
	for _, device := range request.BootOrder {
		document.OS.Boot = append(document.OS.Boot, bootDevice(device))
	}
	for index, volume := range request.DataVolumes {
		device, _ := provisionDiskTarget(request.Hardware.SystemDisk.Bus, volume.DataIndex(index))
		document.Devices.Disks = append(document.Devices.Disks, diskXML{
			Type: "file", Device: "disk",
			Driver: provisionDiskDriver(volume.Format, request.Hardware.SystemDisk.IOPolicy(), false,
				request.Hardware.SystemDisk.IOThread && request.Hardware.SystemDisk.Bus == "virtio"),
			Source: diskSourceXML{File: dataPaths[index]},
			Target: diskTarget(device, request.Hardware.SystemDisk.Bus, request.Hardware.SystemDisk.SSD),
			Serial: volume.VolumeID, IOTune: renderBlockIOPolicy(volume.QoS),
		})
	}
	document.Devices.Disks = append(document.Devices.Disks, diskXML{
		Type: "file", Device: cloudInitDevice, Driver: provisionDiskDriver("raw", request.Hardware.SystemDisk.IOPolicy(), true, false),
		Source: diskSourceXML{File: cloudInitPath}, Target: diskTargetXML{Device: cloudInitTarget, Bus: cloudInitBus},
		Serial: request.CloudInitVolume.VolumeID, ReadOnly: &emptyXML{},
	})
	if request.OS.Firmware.Type == "uefi" {
		document.OS.Firmware = "efi"
		secureBoot := "no"
		enrolledKeys := "no"
		if request.OS.Firmware.SecureBoot {
			secureBoot, enrolledKeys = "yes", "yes"
		}
		document.OS.FirmwareFeatures = &firmwareXML{Features: []firmwareFeatureXML{
			{Enabled: secureBoot, Name: "secure-boot"}, {Enabled: enrolledKeys, Name: "enrolled-keys"},
		}}
	}
	if tpm != nil {
		document.Devices.TPM = tpm
	} else if request.OS.Firmware.TPMModel != "" {
		statePath, err := nativeTPMStatePath(request.Target.Native.DomainUUID,
			request.Operation.BindingGeneration, "file")
		if err != nil {
			return "", err
		}
		document.Devices.TPM = &tpmXML{Model: request.OS.Firmware.TPMModel,
			Backend: tpmBackendXML{Type: "emulator", Version: request.OS.Firmware.TPMVersion,
				PersistentState: "yes", Source: &tpmSourceXML{Type: "file", Path: statePath}}}
	}
	if request.GuestAgent {
		document.Devices.Channels = []channelXML{{
			Type: "unix", Target: channelTargetXML{Type: "virtio", Name: "org.qemu.guest_agent.0"},
		}}
	}
	for _, nic := range request.NICs {
		document.Devices.Interfaces = append(document.Devices.Interfaces, renderRuntimeNIC(nodeproto.PVEProvisionNIC(nic)))
	}
	raw, err := xml.Marshal(document)
	if err != nil {
		return "", fmt.Errorf("render Native domain XML: %w", err)
	}
	return string(raw), nil
}

func renderProvisionCPU(request nodeproto.NativeProvisionRequest) (cpuXML, error) {
	switch request.CPUType {
	case "host":
		return cpuXML{Mode: "host-passthrough", Check: "full"}, nil
	case "max":
		return cpuXML{Mode: "maximum", Check: "full"}, nil
	}
	model, ok := libvirtCPUModel(request.Architecture, request.CPUType)
	if !ok {
		return cpuXML{}, fmt.Errorf("Native CPU type is not mapped for the requested architecture")
	}
	cpu := cpuXML{Mode: "custom", Check: "full",
		Model: &cpuModelXML{Fallback: "forbid", Value: model}}
	if request.CPUType == domain.CPUTypePortableV2AES {
		for _, feature := range portableV2AESFeatures() {
			cpu.Features = append(cpu.Features, cpuFeatureXML{Name: feature.Name, Policy: feature.Policy})
		}
	}
	return cpu, nil
}

func validManagedPath(value string) bool {
	return value != "" && strings.HasPrefix(value, "/") && !strings.ContainsAny(value, "\x00\r\n")
}

// libvirt expands the inactive definition with standard devices. Preserve
// their complete XML when rebuilding the definition, including bus addresses.
func knownDomainDevices(devices []rawElementXML, arch string) bool {
	for _, device := range devices {
		if device.XMLName.Space != "" {
			return false
		}
		kind := xmlAttribute(device.Attrs, "type")
		switch device.XMLName.Local {
		case "emulator":
			if strings.TrimSpace(device.Inner) != "/usr/bin/qemu-system-"+arch {
				return false
			}
		case "input":
			if !slices.Contains([]string{"tablet", "mouse", "keyboard"}, kind) ||
				!slices.Contains([]string{"ps2", "usb", "virtio"}, xmlAttribute(device.Attrs, "bus")) {
				return false
			}
		case "audio":
			if kind != "none" {
				return false
			}
		case "serial":
			if kind != "pty" {
				return false
			}
		case "watchdog":
			if xmlAttribute(device.Attrs, "model") != "itco" || xmlAttribute(device.Attrs, "action") != "reset" {
				return false
			}
		default:
			return false
		}
	}
	return true
}

func parseDomain(document string) (domainConfig, error) {
	if document == "" || len(document) > maximumDomainXMLBytes {
		return domainConfig{}, fmt.Errorf("Native domain XML is empty or oversized")
	}
	var parsed domainXML
	decoder := xml.NewDecoder(strings.NewReader(document))
	decoder.Strict = true
	if err := decoder.Decode(&parsed); err != nil {
		return domainConfig{}, fmt.Errorf("parse Native domain XML: %w", err)
	}
	if parsed.Type != "kvm" || parsed.Name == "" || parsed.UUID == "" || parsed.VCPU.Value == 0 || parsed.Memory.Value == 0 {
		return domainConfig{}, fmt.Errorf("Native domain XML has unsupported core fields")
	}
	memory, err := memoryBytes(parsed.Memory)
	if err != nil {
		return domainConfig{}, err
	}
	currentMemory := memory
	if parsed.Current.Value != 0 {
		currentMemory, err = memoryBytes(parsed.Current)
		if err != nil || currentMemory > memory {
			return domainConfig{}, fmt.Errorf("Native current memory is invalid")
		}
	}
	currentVCPUs := parsed.VCPU.Current
	if currentVCPUs == 0 {
		currentVCPUs = parsed.VCPU.Value
	}
	if currentVCPUs > parsed.VCPU.Value {
		return domainConfig{}, fmt.Errorf("Native current vCPU count is invalid")
	}
	firmware := "bios"
	if parsed.OS.Firmware == "efi" {
		firmware = "uefi"
	} else if parsed.OS.Firmware != "" {
		firmware = parsed.OS.Firmware
	}
	guestAgent := false
	for _, channel := range parsed.Devices.Channels {
		if channel.Target.Name == "org.qemu.guest_agent.0" && channel.Target.Type == "virtio" {
			guestAgent = true
		}
	}
	config := domainConfig{
		UUID:         parsed.UUID,
		Title:        observedDomainTitle(parsed.Title),
		VCPUsCurrent: currentVCPUs, VCPUsMaximum: parsed.VCPU.Value,
		MemoryCurrent: currentMemory, MemoryMaximum: memory,
		Spec: nativeDomainSpec{Name: parsed.Name, Description: parsed.Description,
			VCPUs: currentVCPUs, MemoryBytes: memory, GuestAgent: guestAgent,
			CPUType: observedCPUType(parsed.OS.Type.Arch, parsed.CPU), Firmware: firmware},
		Console: len(parsed.Devices.Graphics) != 0, raw: document, document: parsed,
	}
	config.HasUnknown = len(parsed.Extra) != 0 || len(parsed.Metadata.Extra) != 0 ||
		len(parsed.OS.Extra) != 0 || len(parsed.Features.Extra) != 0 || len(parsed.CPU.Extra) != 0 ||
		!knownDomainDevices(parsed.Devices.Extra, parsed.OS.Type.Arch) ||
		parsed.CPUTune != nil && len(parsed.CPUTune.Extra) != 0 ||
		parsed.CPU.Cache != nil && parsed.CPU.Cache.Mode != "passthrough"
	if parsed.OS.NVRAM != nil {
		config.NVRAM = parsed.OS.NVRAM.path()
	}
	for _, boot := range parsed.OS.Boot {
		switch boot.Device {
		case "hd":
			config.Spec.BootOrder = append(config.Spec.BootOrder, domain.NativeBootSystemDisk)
		case "cdrom":
			config.Spec.BootOrder = append(config.Spec.BootOrder, domain.NativeBootMedia)
		default:
			config.Spec.BootOrder = append(config.Spec.BootOrder, domain.NativeBootDevice(boot.Device))
		}
	}
	secure := false
	for _, label := range parsed.SecurityLabels {
		if label.Type == "dynamic" && (label.Model == "apparmor" || label.Model == "selinux") &&
			(label.Relabel == "yes" || label.Relabel == "") {
			secure = true
			break
		}
	}
	marker, state, tags, onBoot := parseOwnership(parsed.Metadata.Ownership)
	config.Marker, config.MarkerState = marker, state
	if state == domain.MarkerStateValid {
		config.Ownership = parsed.Metadata.Ownership[0]
	}
	config.Spec.Tags = tags
	config.Spec.OnBoot = onBoot
	managedDiskCount := 0
	systemBus := ""
	for _, disk := range parsed.Devices.Disks {
		if disk.Device == "disk" && disk.ReadOnly == nil && (disk.Driver.Type == "qcow2" || disk.Driver.Type == "raw") {
			if systemBus == "" {
				systemBus = disk.Target.Bus
			}
			managedDiskCount++
		}
	}
	expectedCloudBus, expectedCloudTarget, expectedCloudOK := "", "", false
	if managedDiskCount != 0 {
		expectedCloudBus, expectedCloudTarget, expectedCloudOK = domain.NativeCloudInitDiskTarget(
			parsed.OS.Type.Arch, systemBus, managedDiskCount-1)
	}
	for _, disk := range parsed.Devices.Disks {
		objectID := disk.Serial
		// A later attach has no entry in the original ownership metadata.
		name := filepath.Base(disk.Source.File)
		if managedSystemVolumePattern.MatchString(name) && strings.HasPrefix(name, disk.Serial+".") {
			objectID = name
		} else {
			for _, mapped := range config.Ownership.Volumes {
				if mapped.Device == disk.Target.Device {
					objectID = mapped.ObjectPath
					break
				}
			}
		}
		observedDisk := observedDomainDisk{Type: disk.Type, Device: disk.Device,
			Bus: disk.Target.Bus, Target: disk.Target.Device, Address: formatDeviceAddress(disk.Address),
			SourceKind: diskSourceKind(disk), Path: disk.Source.File, ObjectID: objectID,
			Serial: disk.Serial,
			Format: disk.Driver.Type, Cache: disk.Driver.Cache, IO: disk.Driver.IO,
			Discard: disk.Driver.Discard != "" && disk.Driver.Discard != "ignore", SSD: disk.Target.RotationRate == 1,
			IOThread: diskUsesIOThread(disk, parsed.Devices.Controllers), ReadOnly: disk.ReadOnly != nil}
		if disk.IOTune != nil {
			observedDisk.QoS = domain.BlockIOPolicy{ReadBPS: domain.Bytes(disk.IOTune.ReadBytesSec),
				WriteBPS: domain.Bytes(disk.IOTune.WriteBytesSec), ReadIOPS: disk.IOTune.ReadIOPSSec,
				WriteIOPS: disk.IOTune.WriteIOPSSec}
		}
		if len(disk.Extra) != 0 {
			config.HasUnknown = true
		}
		// An empty tray is a device, not mounted media. Keep it in the XML.
		if disk.Device == "cdrom" && disk.Type == "file" && disk.ReadOnly != nil && disk.Source == (diskSourceXML{}) {
			continue
		}
		config.ObservedDisks = append(config.ObservedDisks, observedDisk)
		if disk.Type != "file" || !validManagedPath(disk.Source.File) || objectID == "" {
			continue
		}
		switch {
		case (disk.Device == "cdrom" || parsed.OS.Type.Arch == "aarch64" && disk.Device == "disk") &&
			disk.Driver.Type == "raw" && expectedCloudOK &&
			disk.Target.Device == expectedCloudTarget && disk.Target.Bus == expectedCloudBus &&
			disk.ReadOnly != nil && config.CloudInit == nil:
			config.CloudInit = &domainDisk{Device: disk.Target.Device, Bus: disk.Target.Bus, Path: disk.Source.File,
				ObjectID: objectID, Serial: disk.Serial, Format: disk.Driver.Type}
		case disk.Device == "disk" && (disk.Driver.Type == "qcow2" || disk.Driver.Type == "raw"):
			config.Disks = append(config.Disks, domainDisk{Device: disk.Target.Device, Bus: disk.Target.Bus, Path: disk.Source.File,
				ObjectID: objectID, Serial: disk.Serial, Format: disk.Driver.Type, QoS: observedDisk.QoS})
		case disk.Device == "cdrom" && disk.Driver.Type == "raw" &&
			disk.Target.Device >= "sdb" && disk.Target.Device <= "sde" &&
			disk.Target.Bus == "sata" && disk.ReadOnly != nil:
			config.Media = append(config.Media, domainDisk{Device: disk.Target.Device, Bus: disk.Target.Bus, Path: disk.Source.File,
				ObjectID: objectID, Serial: disk.Serial, Format: disk.Driver.Type})
		}
	}
	for _, nic := range parsed.Devices.Interfaces {
		id := domain.NICID("")
		if strings.HasPrefix(nic.Alias.Name, "ua-") {
			id = domain.NICID(strings.TrimPrefix(nic.Alias.Name, "ua-"))
		}
		macValue := ""
		if mac, err := net.ParseMAC(nic.MAC.Address); err == nil && len(mac) == 6 {
			macValue = net.HardwareAddr(mac).String()
		}
		var vlan *uint16
		if nic.VLAN != nil {
			if len(nic.VLAN.Tags) == 1 && nic.VLAN.Tags[0].ID != 0 && nic.VLAN.Tags[0].ID <= 4094 {
				value := nic.VLAN.Tags[0].ID
				vlan = &value
			}
		}
		rx, rxOK := nativeNICRate(nil)
		tx, txOK := nativeNICRate(nil)
		if nic.Bandwidth != nil {
			rx, rxOK = nativeNICRate(nic.Bandwidth.Inbound)
			tx, txOK = nativeNICRate(nic.Bandwidth.Outbound)
		}
		queues := uint16(0)
		if nic.Driver != nil {
			queues = nic.Driver.Queues
		}
		filterDigest := ""
		if nic.Filter != nil {
			filterDigest = xmlElementDigest(*nic.Filter)
		}
		config.ObservedNICs = append(config.ObservedNICs, observedDomainNIC{ID: id, SourceKind: nic.Type, MAC: macValue,
			Bridge: nic.Source.Bridge, Target: nic.Target.Device, Model: nic.Model.Type,
			Address: formatDeviceAddress(nic.Address), VLANID: vlan,
			Rate:         domain.NICRatePolicy{Ingress: rx, Egress: tx, Queues: queues},
			FilterDigest: filterDigest, Filter: nic.Filter != nil})
		if id == "" {
			for _, mapped := range config.Ownership.NICs {
				if mapped.MAC == macValue {
					id = domain.NICID(mapped.NICID)
					config.ObservedNICs[len(config.ObservedNICs)-1].ID = id
					break
				}
			}
		}
		if len(nic.Extra) != 0 || !rxOK || !txOK {
			config.HasUnknown = true
		}
		if nic.Type != "bridge" || !domain.ValidNativeNICModel(nic.Model.Type) || nic.Source.Bridge == "" ||
			macValue == "" || nic.VLAN != nil && vlan == nil {
			continue
		}
		firewall, ipv4, ipv6 := false, "", ""
		if nic.Filter != nil && nic.Filter.Filter == "clean-traffic" {
			firewall = true
			for _, parameter := range nic.Filter.Parameters {
				switch parameter.Name {
				case "IP":
					ipv4 = parameter.Value
				case "IPV6":
					ipv6 = parameter.Value
				}
			}
		}
		config.NICs = append(config.NICs, domainNIC{ID: id, MAC: macValue,
			Bridge: nic.Source.Bridge, Target: nic.Target.Device, Model: nic.Model.Type, VLANID: vlan,
			Rate:     domain.NICRatePolicy{Ingress: rx, Egress: tx, Queues: queues},
			Firewall: firewall, IPv4: ipv4, IPv6: ipv6,
			Disconnected: nic.Link != nil && nic.Link.State == "down"})
	}
	expectedSystemTarget, systemTargetOK := "", false
	if len(config.Disks) != 0 {
		expectedSystemTarget, systemTargetOK = provisionDiskTarget(config.Disks[0].Bus, 0)
	}
	config.Supported = secure && validNativeDomainSpec(config.Spec) && len(config.Disks) != 0 &&
		systemTargetOK && config.Disks[0].Device == expectedSystemTarget &&
		config.CloudInit != nil && len(config.NICs) != 0 &&
		(firmware != "uefi" || validManagedPath(config.NVRAM))
	config.Secure = secure
	return config, nil
}

func observedDomainTitle(value string) string {
	value = strings.TrimSpace(value)
	if len(value) > 256 || strings.ContainsAny(value, "\x00\r\n\t") {
		return ""
	}
	return value
}

func validNativeDomainSpec(spec nativeDomainSpec) bool {
	if spec.Name == "" || len(spec.Name) > 128 || strings.ContainsAny(spec.Name, "\x00\r\n") ||
		len(spec.Description) > 16<<10 || strings.ContainsRune(spec.Description, 0) ||
		spec.VCPUs == 0 || spec.VCPUs > 1024 || spec.MemoryBytes < 16<<20 ||
		spec.MemoryBytes > 1<<50 || uint64(spec.MemoryBytes)%(1<<20) != 0 ||
		!domain.ValidCPUType(spec.CPUType) ||
		(spec.Firmware != "bios" && spec.Firmware != "uefi") || len(spec.BootOrder) == 0 ||
		len(spec.BootOrder) > 2 || len(spec.Tags) > 32 {
		return false
	}
	seen := make(map[domain.NativeBootDevice]struct{}, len(spec.BootOrder))
	for _, device := range spec.BootOrder {
		if device != domain.NativeBootSystemDisk && device != domain.NativeBootMedia {
			return false
		}
		seen[device] = struct{}{}
	}
	return len(seen) == len(spec.BootOrder) && func() bool {
		_, exists := seen[domain.NativeBootSystemDisk]
		return exists
	}()
}

func parseOwnership(values []ownershipXML) (*domain.OwnershipMarker, domain.MarkerState, []string, bool) {
	if len(values) == 0 {
		return nil, domain.MarkerStateAbsent, nil, false
	}
	if len(values) != 1 || values[0].XMLName.Space != ownershipNamespace {
		return nil, domain.MarkerStateConflict, nil, false
	}
	value := values[0]
	marker := domain.OwnershipMarker{ServerID: domain.ServerID(value.ServerID), Generation: value.Generation,
		IncarnationID: value.IncarnationID}
	onBoot, validOnBoot := parseXMLBool(value.OnBoot)
	if marker.Validate() != nil || !validOnBoot || len(value.Tags) > 32 ||
		(value.Source != "provision" && value.Source != "adopt") || validateOwnershipMappings(value) != nil {
		return nil, domain.MarkerStateConflict, nil, false
	}
	tags := slices.Clone(value.Tags)
	slices.Sort(tags)
	for index, tag := range tags {
		if tag == "" || len(tag) > 64 || strings.ContainsAny(tag, "\x00\r\n") ||
			index > 0 && tag == tags[index-1] {
			return nil, domain.MarkerStateConflict, nil, false
		}
	}
	return &marker, domain.MarkerStateValid, tags, onBoot
}

func validateOwnershipMappings(value ownershipXML) error {
	if len(value.Volumes) == 0 || len(value.Volumes) > 33 ||
		len(value.NICs) == 0 || len(value.NICs) > 8 {
		return fmt.Errorf("Native ownership mappings are incomplete")
	}
	seenVolume, seenDevice := make(map[string]struct{}, len(value.Volumes)), make(map[string]struct{}, len(value.Volumes))
	for _, volume := range value.Volumes {
		if !boundedIdentifier(volume.VolumeID, 160) || !boundedXMLToken(volume.Device, 32) ||
			!boundedIdentifier(volume.LocationID, 160) || !validNativeStorageObjectPath(volume.ObjectPath) {
			return fmt.Errorf("Native ownership Volume mapping is invalid")
		}
		if _, exists := seenVolume[volume.VolumeID]; exists {
			return fmt.Errorf("Native ownership Volume is duplicated")
		}
		if _, exists := seenDevice[volume.Device]; exists {
			return fmt.Errorf("Native ownership disk is duplicated")
		}
		seenVolume[volume.VolumeID], seenDevice[volume.Device] = struct{}{}, struct{}{}
	}
	seenNIC, seenMAC := make(map[string]struct{}, len(value.NICs)), make(map[string]struct{}, len(value.NICs))
	for _, nic := range value.NICs {
		mac, err := net.ParseMAC(nic.MAC)
		if !boundedIdentifier(nic.NICID, 160) || err != nil || len(mac) != 6 ||
			net.HardwareAddr(mac).String() != nic.MAC {
			return fmt.Errorf("Native ownership NIC mapping is invalid")
		}
		if _, exists := seenNIC[nic.NICID]; exists {
			return fmt.Errorf("Native ownership NIC is duplicated")
		}
		if _, exists := seenMAC[nic.MAC]; exists {
			return fmt.Errorf("Native ownership NIC MAC is duplicated")
		}
		seenNIC[nic.NICID], seenMAC[nic.MAC] = struct{}{}, struct{}{}
	}
	return nil
}

func formatXMLBool(value bool) string {
	if value {
		return "yes"
	}
	return "no"
}

func parseXMLBool(value string) (bool, bool) {
	switch value {
	case "yes":
		return true, true
	case "no":
		return false, true
	default:
		return false, false
	}
}

func configurationDigest(config domainConfig) (string, error) {
	if config.raw == "" {
		return "", fmt.Errorf("Native domain provider revision is unavailable")
	}
	digest := sha256.Sum256([]byte(config.raw))
	return "sha256:" + hex.EncodeToString(digest[:]), nil
}

// Only replace OS boot entries. The observation structs intentionally omit
// libvirt attributes that must survive a boot-order edit.
func rewriteDomainBoot(document string, order []domain.NativeBootDevice) (string, error) {
	decoder := xml.NewDecoder(strings.NewReader(document))
	var output strings.Builder
	var offset int64
	depth := 0
	for {
		start := decoder.InputOffset()
		token, err := decoder.Token()
		if err != nil {
			return "", fmt.Errorf("read Native OS boot order: %w", err)
		}
		switch element := token.(type) {
		case xml.StartElement:
			if depth == 0 || depth == 1 && element.Name.Local == "os" {
				depth++
				continue
			}
			if err := decoder.Skip(); err != nil {
				return "", err
			}
			if depth == 2 && element.Name.Local == "boot" {
				output.WriteString(document[offset:start])
				offset = decoder.InputOffset()
			}
		case xml.EndElement:
			if depth != 2 || offset == 0 {
				return "", fmt.Errorf("Native OS boot order is absent")
			}
			output.WriteString(document[offset:start])
			encoder := xml.NewEncoder(&output)
			for _, device := range order {
				if err := encoder.EncodeElement(bootDevice(device), xml.StartElement{Name: xml.Name{Local: "boot"}}); err != nil {
					return "", err
				}
			}
			output.WriteString(document[start:])
			return output.String(), nil
		}
	}
}

func bootDevice(device domain.NativeBootDevice) bootXML {
	switch device {
	case domain.NativeBootMedia:
		return bootXML{Device: "cdrom"}
	case domain.NativeBootNetwork:
		return bootXML{Device: "network"}
	}
	return bootXML{Device: "hd"}
}

func nativeConfigMatchesDomain(config domainConfig, expected domain.NativeConfig) bool {
	if expected.Validate() != nil || expected.Unknown != nil {
		return false
	}
	observed := config.Spec
	tags := slices.Clone(observed.Tags)
	slices.Sort(tags)
	if observed.Name != expected.Name || observed.Description != expected.Description ||
		!slices.Equal(tags, expected.Tags) || observed.OnBoot != expected.OnBoot ||
		config.VCPUsCurrent != expected.Resources.VCPUs || config.VCPUsMaximum != expected.Resources.VCPUsMaximum ||
		config.MemoryCurrent != expected.Resources.MemoryBytes || config.MemoryMaximum != expected.Resources.MemoryMaximumBytes ||
		observed.CPUType != canonicalCPUType(expected.CPU) ||
		!nativeCPUMatches(config.document.OS.Type.Arch, config.document.CPU, expected.CPU) ||
		observed.Firmware != expected.Firmware.Type ||
		!slices.Equal(observed.BootOrder, expected.Boot.Order) || observed.GuestAgent != expected.GuestAgent.Enabled ||
		config.document.OS.Type.Arch != expected.Machine.Architecture ||
		config.document.OS.Type.Machine != expected.Machine.Machine || !config.Console {
		return false
	}
	balloonEnabled := config.document.Devices.Balloon != nil && config.document.Devices.Balloon.Model != "none"
	if balloonEnabled != expected.Balloon.Enabled {
		return false
	}
	firmware, _ := observeNativeFirmware(config)
	if firmware.NVRAM != expected.Firmware.NVRAM || firmware.SecureBoot != expected.Firmware.SecureBoot ||
		firmware.TPMModel != expected.Firmware.TPMModel || firmware.TPMVersion != expected.Firmware.TPMVersion {
		return false
	}
	hyperV, preserved := observeNativeHyperV(config.document.Features.HyperV)
	if preserved || hyperV.Enabled != expected.HyperV.Enabled ||
		!slices.Equal(domain.EnabledHyperVFeatures(hyperV.Features), expected.HyperV.Features) {
		return false
	}
	if expected.Security.Management.Level == domain.NativeManagementCanonical && !config.Secure {
		return false
	}
	if !nativeControllersMatch(config.document.Devices.Controllers, expected.Controllers) {
		return false
	}
	actualDisks := make(map[string]observedDomainDisk, len(config.ObservedDisks))
	for _, disk := range config.ObservedDisks {
		if disk.Device == "disk" || disk.Device == "cdrom" {
			actualDisks[disk.Target] = disk
		}
	}
	if len(actualDisks) != len(expected.Disks)+len(expected.Media) {
		return false
	}
	for _, disk := range expected.Disks {
		actual, exists := actualDisks[disk.Target]
		if !exists || actual.Bus != disk.Bus || actual.Format != disk.Format || actual.Serial != disk.Serial ||
			actual.Cache != disk.Cache || actual.IO != disk.IO || actual.Discard != disk.Discard || actual.SSD != disk.SSD ||
			actual.IOThread != disk.IOThread ||
			actual.ReadOnly != disk.ReadOnly || disk.Address != "" && actual.Address != disk.Address || actual.QoS != disk.QoS {
			return false
		}
	}
	for _, media := range expected.Media {
		actual, exists := actualDisks[media.Device]
		if !exists || actual.Device != "cdrom" || actual.Bus != media.Bus ||
			media.Address != "" && actual.Address != media.Address || actual.SourceKind != media.SourceKind ||
			actual.ObjectID != media.ObjectPath || actual.Format != media.Format || !actual.ReadOnly {
			return false
		}
	}
	actualNICs := make(map[domain.NICID]observedDomainNIC, len(config.ObservedNICs))
	for _, nic := range config.ObservedNICs {
		actualNICs[nic.ID] = nic
	}
	if len(actualNICs) != len(expected.NICs) {
		return false
	}
	vfPolicies := make(map[domain.NICID]string)
	for _, nic := range config.Ownership.NICs {
		if nic.VirtFusionPolicyDigest != "" {
			vfPolicies[domain.NICID(nic.NICID)] = nic.VirtFusionPolicyDigest
		}
	}
	for _, nic := range expected.NICs {
		actual, exists := actualNICs[nic.NICID]
		if !exists || actual.MAC != nic.MAC || actual.Bridge != nic.Bridge || actual.Target != nic.Target ||
			actual.Model != nic.Model || nic.Address != "" && actual.Address != nic.Address || actual.FilterDigest != nic.FilterDigest ||
			vfPolicies[nic.NICID] != nic.VirtFusionPolicyDigest ||
			actual.Rate.Queues != nic.Rate.Queues ||
			!sameVLAN(actual.VLANID, nic.VLANID) {
			return false
		}
	}
	return true
}

func (config domainConfig) nativeConsoleAndIsolation(video string) bool {
	devices := config.document.Devices
	return !config.HasUnknown && config.Secure && len(devices.Graphics) == 1 &&
		devices.Graphics[0].Type == "vnc" && graphicsLoopback(devices.Graphics[0]) &&
		len(devices.Video) == 1 && devices.Video[0].Model.Type == video
}

func nativeCanonicalConfigMatchesDomain(config domainConfig, expected domain.NativeConfig) bool {
	return !config.HasUnknown && nativeConfigMatchesDomain(config, expected)
}

func nativeCPUMatches(architecture string, actual cpuXML, expected domain.NativeCPUProfile) bool {
	if actual.Mode != expected.Mode {
		return false
	}
	model := ""
	if actual.Model != nil {
		model = strings.TrimSpace(actual.Model.Value)
	}
	if expected.Mode == "custom" {
		mapped, ok := observedNativeCPUType(architecture, model, actual.Features)
		if !ok {
			return false
		}
		model = mapped
	}
	if model != expected.Model || !nativeCPUFeaturesMatch(actual.Features, expected.Features) {
		return false
	}
	topology := domain.NativeCPUTopology{}
	if actual.Topology != nil {
		topology = domain.NativeCPUTopology{Sockets: actual.Topology.Sockets, Dies: actual.Topology.Dies,
			Clusters: actual.Topology.Clusters, Cores: actual.Topology.Cores, Threads: actual.Topology.Threads}
	}
	return topology == expected.Topology
}

func canonicalCPUType(cpu domain.NativeCPUProfile) string {
	cpuType, _ := cpu.CPUType()
	return cpuType
}

func observedCPUType(architecture string, cpu cpuXML) string {
	switch cpu.Mode {
	case "host-passthrough":
		return "host"
	case "maximum":
		return "max"
	case "custom":
		if cpu.Model == nil {
			return ""
		}
		cpuType, _ := observedNativeCPUType(architecture, cpu.Model.Value, cpu.Features)
		return cpuType
	default:
		return ""
	}
}

func observedNativeCPUType(architecture, model string, features []cpuFeatureXML) (string, bool) {
	model = strings.TrimSpace(model)
	if architecture == "x86_64" && model == "qemu64" && nativeCPUFeaturesMatch(features, portableV2AESFeatures()) {
		return domain.CPUTypePortableV2AES, true
	}
	return pveCPUType(architecture, model)
}

func nativeCPUFeaturesMatch(actual []cpuFeatureXML, expected []domain.NativeCPUFeature) bool {
	if len(actual) != len(expected) {
		return false
	}
	features := make([]domain.NativeCPUFeature, len(actual))
	for index, feature := range actual {
		features[index] = domain.NativeCPUFeature{Name: feature.Name, Policy: feature.Policy}
	}
	slices.SortFunc(features, domain.CompareNativeCPUFeatures)
	return slices.Equal(features, expected)
}

func provisionDiskDriver(format string, policy domain.NativeDiskPolicy, readOnly, ioThread bool) diskDriverXML {
	driver := diskDriverXML{Name: "qemu", Type: format, Cache: policy.Cache, IO: policy.IO}
	if ioThread && !readOnly {
		driver.IOThread = 1
	}
	if policy.Discard && !readOnly {
		driver.Discard, driver.DetectZeroes = "unmap", "unmap"
	}
	return driver
}

func diskUsesIOThread(disk diskXML, controllers []controllerXML) bool {
	if disk.Driver.IOThread != 0 {
		return true
	}
	if disk.Target.Bus != "scsi" {
		return false
	}
	index := uint64(0)
	if disk.Address != nil && disk.Address.Controller != "" {
		parsed, err := strconv.ParseUint(disk.Address.Controller, 0, 32)
		if err != nil {
			return false
		}
		index = parsed
	}
	for _, controller := range controllers {
		if controller.Type == "scsi" && uint64(controller.Index) == index &&
			controller.Driver != nil && controller.Driver.IOThread != 0 {
			return true
		}
	}
	return false
}

func nativeControllersMatch(actual []controllerXML, expected []domain.NativeController) bool {
	for _, wanted := range expected {
		matched := false
		for _, controller := range actual {
			if controller.Type != wanted.Type || controller.Index != wanted.Index || controller.Model != wanted.Model ||
				controllerIOThread(controller) != wanted.IOThread ||
				wanted.Address != "" && formatDeviceAddress(controller.Address) != wanted.Address {
				continue
			}
			matched = true
			break
		}
		if !matched {
			return false
		}
	}
	return true
}

func renderRuntimeVolumeXML(request nodeproto.ServerVolumeChangeRequest, path string) (string, error) {
	if request.Validate() != nil || request.Target.Native == nil || request.NativeAttachment == nil ||
		!validManagedPath(path) {
		return "", fmt.Errorf("Native Volume device render input is invalid")
	}
	attachment := *request.NativeAttachment
	address, err := parseDeviceAddress(attachment.Address)
	if err != nil {
		return "", fmt.Errorf("Native Volume device address is invalid")
	}
	raw, err := xml.Marshal(diskXML{Type: "file", Device: "disk",
		Driver: provisionDiskDriver(request.Format, domain.NativeDiskPolicy{Cache: attachment.Cache,
			IO: attachment.IO, Discard: attachment.Discard}, false,
			attachment.IOThread && attachment.Bus == "virtio"),
		Source: diskSourceXML{File: path}, Target: diskTarget(attachment.Target, attachment.Bus, attachment.SSD),
		Serial: attachment.Serial, Address: address, IOTune: renderBlockIOPolicy(attachment.QoS)})
	if err != nil {
		return "", fmt.Errorf("render Native Volume device XML: %w", err)
	}
	return string(raw), nil
}

func existingRuntimeVolumeXML(config domainConfig, request nodeproto.ServerVolumeChangeRequest) (string, error) {
	if request.NativeAttachment == nil {
		return "", fmt.Errorf("Native Volume attachment is absent")
	}
	attachment := *request.NativeAttachment
	var observed *observedDomainDisk
	for index := range config.ObservedDisks {
		disk := &config.ObservedDisks[index]
		if disk.Device == "disk" && disk.Target == attachment.Target && disk.Bus == attachment.Bus &&
			disk.Serial == attachment.Serial && disk.Format == attachment.Format {
			observed = disk
			break
		}
	}
	if observed == nil {
		return "", fmt.Errorf("Native Volume attachment is absent")
	}
	for _, disk := range config.document.Devices.Disks {
		if disk.Target.Device != attachment.Target {
			continue
		}
		if disk.Device != "disk" || disk.Driver.Type != attachment.Format ||
			disk.Target.Bus != attachment.Bus || disk.Source.File != observed.Path ||
			disk.Target.RotationRate != boolUint32(attachment.SSD) ||
			disk.Serial != attachment.Serial || formatDeviceAddress(disk.Address) != attachment.Address {
			return "", fmt.Errorf("Native Volume device conflicts with the requested attachment")
		}
		raw, err := xml.Marshal(disk)
		if err != nil {
			return "", fmt.Errorf("render existing Native Volume device XML: %w", err)
		}
		return string(raw), nil
	}
	return "", fmt.Errorf("Native Volume attachment is absent")
}

func renderRuntimeMediaXML(attachment domain.NativeMediaAttachment, path string) (string, error) {
	if attachment.Validate() != nil || attachment.SourceKind != "file" || attachment.Format != "raw" ||
		!nativeMediaObjectPattern.MatchString(attachment.ObjectPath) || !validManagedPath(path) {
		return "", fmt.Errorf("Native media device render input is invalid")
	}
	address, err := parseDeviceAddress(attachment.Address)
	if err != nil {
		return "", fmt.Errorf("Native media device address is invalid")
	}
	raw, err := xml.Marshal(diskXML{Type: "file", Device: "cdrom",
		Driver: diskDriverXML{Name: "qemu", Type: "raw"}, Source: diskSourceXML{File: path},
		Target: diskTargetXML{Device: attachment.Device, Bus: attachment.Bus},
		Serial: attachment.ObjectPath, ReadOnly: &emptyXML{}, Address: address})
	if err != nil {
		return "", fmt.Errorf("render Native media device XML: %w", err)
	}
	return string(raw), nil
}

func existingRuntimeMediaXML(config domainConfig, attachment domain.NativeMediaAttachment) (string, error) {
	for _, disk := range config.document.Devices.Disks {
		if disk.Device != "cdrom" || disk.Target.Device != attachment.Device {
			continue
		}
		if disk.Target.Bus != attachment.Bus || disk.Serial != attachment.ObjectPath || disk.ReadOnly == nil ||
			disk.Driver.Type != attachment.Format || formatDeviceAddress(disk.Address) != attachment.Address {
			return "", fmt.Errorf("Native media slot contains another attachment")
		}
		raw, err := xml.Marshal(disk)
		if err != nil {
			return "", fmt.Errorf("render existing Native media device XML: %w", err)
		}
		return string(raw), nil
	}
	return "", fmt.Errorf("Native media attachment is absent")
}

func renderBlockIOPolicy(policy domain.BlockIOPolicy) *ioTuneXML {
	if policy == (domain.BlockIOPolicy{}) {
		return nil
	}
	return &ioTuneXML{
		ReadBytesSec: uint64(policy.ReadBPS), WriteBytesSec: uint64(policy.WriteBPS),
		ReadIOPSSec: policy.ReadIOPS, WriteIOPSSec: policy.WriteIOPS,
	}
}

func renderRuntimeNIC(nic nodeproto.PVEProvisionNIC) interfaceXML {
	result := interfaceXML{Type: "bridge", MAC: macXML{Address: nic.MAC},
		Source: interfaceSourceXML{Bridge: nic.Bridge}, Model: modelXML{Type: "virtio"},
		Target: interfaceTargetXML{Device: domain.NativeNICTarget(nic.NICID)},
		Alias:  aliasXML{Name: "ua-" + string(nic.NICID)}}
	if nic.VLANID != nil {
		result.VLAN = &vlanXML{Tags: []vlanTagXML{{ID: *nic.VLANID}}}
	}
	if nic.Rate.Queues != 0 {
		result.Driver = &interfaceDriverXML{Name: "vhost", Queues: nic.Rate.Queues}
	}
	return result
}

func renderRuntimeNICXML(nic domain.NativeNICAttachment) (string, error) {
	if nic.Validate() != nil || nic.FilterDigest != "" {
		return "", fmt.Errorf("Native NIC attachment is invalid")
	}
	address, err := parseDeviceAddress(nic.Address)
	if err != nil {
		return "", fmt.Errorf("Native NIC device address is invalid")
	}
	document := interfaceXML{Type: "bridge", MAC: macXML{Address: nic.MAC},
		Source: interfaceSourceXML{Bridge: nic.Bridge}, Model: modelXML{Type: nic.Model},
		Target: interfaceTargetXML{Device: nic.Target}, Alias: aliasXML{Name: "ua-" + string(nic.NICID)},
		Address: address}
	if nic.VLANID != nil {
		document.VLAN = &vlanXML{Tags: []vlanTagXML{{ID: *nic.VLANID}}}
	}
	if nic.Rate.Queues != 0 {
		document.Driver = &interfaceDriverXML{Name: "vhost", Queues: nic.Rate.Queues}
	}
	raw, err := xml.Marshal(document)
	if err != nil {
		return "", fmt.Errorf("render Native NIC device XML: %w", err)
	}
	return string(raw), nil
}

func existingRuntimeNICXML(config domainConfig, nic domain.NativeNICAttachment) (string, error) {
	for _, current := range config.document.Devices.Interfaces {
		if current.Alias.Name != "ua-"+string(nic.NICID) && current.MAC.Address != nic.MAC {
			continue
		}
		owned := current.Alias.Name == "ua-"+string(nic.NICID)
		if !owned {
			for _, mapped := range config.Ownership.NICs {
				owned = owned || mapped.NICID == string(nic.NICID) && mapped.MAC == nic.MAC
			}
		}
		if !owned || current.MAC.Address != nic.MAC || !nativeNICPresent(config, nic) {
			return "", fmt.Errorf("Native NIC identity conflicts with the requested attachment")
		}
		raw, err := xml.Marshal(current)
		if err != nil {
			return "", fmt.Errorf("render existing Native NIC device XML: %w", err)
		}
		return string(raw), nil
	}
	return "", fmt.Errorf("Native NIC attachment is absent")
}

func diskSourceKind(disk diskXML) string {
	switch {
	case disk.Type == "file" && disk.Source.File != "":
		return "file"
	case disk.Type == "block" && disk.Source.Device != "":
		return "block"
	case disk.Type == "network" && disk.Source.Protocol != "" && disk.Source.Name != "":
		return "network"
	case disk.Type == "volume" && disk.Source.Pool != "" && disk.Source.Volume != "":
		return "volume"
	default:
		return "unknown"
	}
}

func formatDeviceAddress(address *addressXML) string {
	if address == nil || !boundedXMLToken(address.Type, 32) {
		return ""
	}
	values := []struct {
		name  string
		value string
	}{{"domain", address.Domain}, {"bus", address.Bus}, {"slot", address.Slot},
		{"function", address.Function}, {"controller", address.Controller}, {"target", address.Target},
		{"unit", address.Unit}, {"port", address.Port}}
	parts := []string{address.Type}
	for _, value := range values {
		if value.value == "" {
			continue
		}
		if !boundedXMLToken(value.value, 32) {
			return ""
		}
		parts = append(parts, value.name+"="+value.value)
	}
	return strings.Join(parts, ":")
}

func parseDeviceAddress(value string) (*addressXML, error) {
	if value == "" {
		return nil, nil
	}
	parts := strings.Split(value, ":")
	if len(parts) == 0 || len(parts) > 9 || !boundedXMLToken(parts[0], 32) {
		return nil, fmt.Errorf("device address is invalid")
	}
	result := &addressXML{Type: parts[0]}
	seen := make(map[string]struct{}, len(parts)-1)
	for _, part := range parts[1:] {
		name, field, ok := strings.Cut(part, "=")
		if !ok || !boundedXMLToken(field, 32) {
			return nil, fmt.Errorf("device address is invalid")
		}
		if _, duplicate := seen[name]; duplicate {
			return nil, fmt.Errorf("device address is invalid")
		}
		seen[name] = struct{}{}
		switch name {
		case "domain":
			result.Domain = field
		case "bus":
			result.Bus = field
		case "slot":
			result.Slot = field
		case "function":
			result.Function = field
		case "controller":
			result.Controller = field
		case "target":
			result.Target = field
		case "unit":
			result.Unit = field
		case "port":
			result.Port = field
		default:
			return nil, fmt.Errorf("device address is invalid")
		}
	}
	return result, nil
}

func boundedXMLToken(value string, maximum int) bool {
	if value == "" || len(value) > maximum {
		return false
	}
	for _, character := range value {
		if character >= 'a' && character <= 'z' || character >= 'A' && character <= 'Z' ||
			character >= '0' && character <= '9' || strings.ContainsRune("_.+-", character) {
			continue
		}
		return false
	}
	return true
}

func nativeNICRate(rate *bandwidthRateXML) (domain.NICRate, bool) {
	if rate == nil {
		return domain.NICRate{}, true
	}
	if rate.Average > ^uint64(0)/8192 || rate.Peak > ^uint64(0)/8192 ||
		rate.Burst > ^uint64(0)/1024 {
		return domain.NICRate{}, false
	}
	return domain.NICRate{AverageBPS: domain.Bytes(rate.Average * 8192),
		PeakBPS: domain.Bytes(rate.Peak * 8192), BurstBytes: domain.Bytes(rate.Burst * 1024)}, true
}

func xmlElementDigest(value any) string {
	raw, err := xml.Marshal(value)
	if err != nil {
		return ""
	}
	digest := sha256.Sum256(raw)
	return "sha256:" + hex.EncodeToString(digest[:])
}

func memoryBytes(value memoryXML) (domain.Bytes, error) {
	multiplier := uint64(1 << 10)
	switch value.Unit {
	case "", "KiB", "kibibytes":
		multiplier = 1 << 10
	case "b", "byte", "bytes":
		multiplier = 1
	case "KB", "kilobytes":
		multiplier = 1_000
	case "MB", "megabytes":
		multiplier = 1_000_000
	case "GB", "gigabytes":
		multiplier = 1_000_000_000
	case "TB", "terabytes":
		multiplier = 1_000_000_000_000
	case "MiB", "mebibytes":
		multiplier = 1 << 20
	case "GiB", "gibibytes":
		multiplier = 1 << 30
	case "TiB", "tebibytes":
		multiplier = 1 << 40
	default:
		return 0, fmt.Errorf("Native memory unit is unsupported")
	}
	if value.Value == 0 || value.Value > ^uint64(0)/multiplier {
		return 0, fmt.Errorf("Native memory value is invalid")
	}
	return domain.Bytes(value.Value * multiplier), nil
}

type domainXML struct {
	XMLName        xml.Name           `xml:"domain"`
	Type           string             `xml:"type,attr"`
	Name           string             `xml:"name"`
	UUID           string             `xml:"uuid"`
	Title          string             `xml:"title,omitempty"`
	Description    string             `xml:"description,omitempty"`
	Metadata       metadataXML        `xml:"metadata"`
	Memory         memoryXML          `xml:"memory"`
	Current        memoryXML          `xml:"currentMemory"`
	VCPU           vcpuXML            `xml:"vcpu"`
	IOThreads      uint32             `xml:"iothreads,omitempty"`
	OS             osXML              `xml:"os"`
	Features       featuresXML        `xml:"features"`
	CPU            cpuXML             `xml:"cpu"`
	CPUTune        *cpuTuneXML        `xml:"cputune,omitempty"`
	Clock          clockXML           `xml:"clock"`
	OnPowerOff     string             `xml:"on_poweroff"`
	OnReboot       string             `xml:"on_reboot"`
	OnCrash        string             `xml:"on_crash"`
	Devices        devicesXML         `xml:"devices"`
	SecurityLabels []securityLabelXML `xml:"seclabel"`
	Extra          []rawElementXML    `xml:",any"`
}

type securityLabelXML struct {
	Type    string `xml:"type,attr"`
	Model   string `xml:"model,attr"`
	Relabel string `xml:"relabel,attr"`
}

type metadataXML struct {
	Ownership []ownershipXML  `xml:"urn:virtoka:ownership:v1 ownership"`
	Rescue    []rescueXML     `xml:"urn:virtoka:rescue:v1 rescue"`
	Extra     []rawElementXML `xml:",any"`
}

type rescueXML struct {
	XMLName        xml.Name        `xml:"rescue"`
	XMLNS          string          `xml:"xmlns,attr,omitempty"`
	SessionID      string          `xml:"session-id,attr"`
	ExpiresAt      string          `xml:"expires-at,attr"`
	OriginalDigest string          `xml:"original-digest,attr"`
	System         rescueObjectXML `xml:"system"`
	Seed           rescueObjectXML `xml:"seed"`
}

type rescueObjectXML struct {
	VolumeID       string `xml:"volume-id,attr"`
	OwnershipToken string `xml:"ownership-token,attr"`
	LocationID     string `xml:"location-id,attr"`
	RootPath       string `xml:"root-path,attr"`
	MountIdentity  string `xml:"mount-identity,attr"`
	ObjectPath     string `xml:"object-path,attr"`
}

type ownershipXML struct {
	XMLName       xml.Name             `xml:"ownership"`
	XMLNS         string               `xml:"xmlns,attr,omitempty"`
	ServerID      string               `xml:"server-id,attr"`
	Generation    uint64               `xml:"generation,attr"`
	IncarnationID string               `xml:"incarnation-id,attr"`
	Source        string               `xml:"source,attr"`
	OnBoot        string               `xml:"on-boot,attr"`
	Suspended     bool                 `xml:"suspended,attr,omitempty"`
	Tags          []string             `xml:"tag,omitempty"`
	Volumes       []ownershipVolumeXML `xml:"volume,omitempty"`
	NICs          []ownershipNICXML    `xml:"nic,omitempty"`
}

type ownershipVolumeXML struct {
	VolumeID   string `xml:"id,attr"`
	Device     string `xml:"device,attr"`
	LocationID string `xml:"location-id,attr"`
	ObjectPath string `xml:"object-path,attr"`
}

type ownershipNICXML struct {
	NICID                  string `xml:"id,attr"`
	MAC                    string `xml:"mac,attr"`
	VirtFusionPolicyDigest string `xml:"vf-policy,attr,omitempty"`
}

type memoryXML struct {
	Unit  string `xml:"unit,attr"`
	Value uint64 `xml:",chardata"`
}

type vcpuXML struct {
	Placement string `xml:"placement,attr,omitempty"`
	Current   uint32 `xml:"current,attr,omitempty"`
	Value     uint32 `xml:",chardata"`
}

type osXML struct {
	Firmware         string          `xml:"firmware,attr,omitempty"`
	BootMenu         *rawElementXML  `xml:"bootmenu,omitempty"`
	FirmwareFeatures *firmwareXML    `xml:"firmware,omitempty"`
	Loader           *loaderXML      `xml:"loader,omitempty"`
	NVRAM            *nvramXML       `xml:"nvram,omitempty"`
	Type             osTypeXML       `xml:"type"`
	Boot             []bootXML       `xml:"boot"`
	Extra            []rawElementXML `xml:",any"`
}

type loaderXML struct {
	ReadOnly string `xml:"readonly,attr,omitempty"`
	Type     string `xml:"type,attr,omitempty"`
	Value    string `xml:",chardata"`
}

type nvramXML struct {
	Type     string         `xml:"type,attr,omitempty"`
	Format   string         `xml:"format,attr,omitempty"`
	Template string         `xml:"template,attr,omitempty"`
	Source   *diskSourceXML `xml:"source,omitempty"`
	Value    string         `xml:",chardata"`
}

func (nvram nvramXML) path() string {
	if nvram.Value != "" {
		return nvram.Value
	}
	if nvram.Source != nil {
		return nvram.Source.File
	}
	return ""
}

type firmwareXML struct {
	Features []firmwareFeatureXML `xml:"feature"`
}
type firmwareFeatureXML struct {
	Enabled string `xml:"enabled,attr"`
	Name    string `xml:"name,attr"`
}
type osTypeXML struct {
	Arch    string `xml:"arch,attr"`
	Machine string `xml:"machine,attr"`
	Value   string `xml:",chardata"`
}
type bootXML struct {
	Device string `xml:"dev,attr"`
}
type featuresXML struct {
	PAE    *emptyXML       `xml:"pae,omitempty"`
	GIC    *rawElementXML  `xml:"gic,omitempty"`
	ACPI   *emptyXML       `xml:"acpi,omitempty"`
	APIC   *emptyXML       `xml:"apic,omitempty"`
	HyperV *hyperVXML      `xml:"hyperv,omitempty"`
	Extra  []rawElementXML `xml:",any"`
}
type emptyXML struct{}
type cpuTuneXML struct {
	Shares      string          `xml:"shares,omitempty"`
	Quota       string          `xml:"quota,omitempty"`
	GlobalQuota string          `xml:"global_quota,omitempty"`
	Extra       []rawElementXML `xml:",any"`
}

type cpuCacheXML struct {
	Mode string `xml:"mode,attr"`
}

type cpuXML struct {
	Cache    *cpuCacheXML    `xml:"cache,omitempty"`
	Mode     string          `xml:"mode,attr"`
	Check    string          `xml:"check,attr,omitempty"`
	Model    *cpuModelXML    `xml:"model,omitempty"`
	Topology *cpuTopologyXML `xml:"topology,omitempty"`
	Features []cpuFeatureXML `xml:"feature"`
	Extra    []rawElementXML `xml:",any"`
}
type clockXML struct {
	Offset string          `xml:"offset,attr"`
	Timers []rawElementXML `xml:"timer"`
}

type devicesXML struct {
	Disks       []diskXML       `xml:"disk"`
	Interfaces  []interfaceXML  `xml:"interface"`
	Controllers []controllerXML `xml:"controller"`
	Channels    []channelXML    `xml:"channel"`
	Graphics    []graphicsXML   `xml:"graphics"`
	Video       []videoXML      `xml:"video"`
	Consoles    []consoleXML    `xml:"console"`
	Balloon     *balloonXML     `xml:"memballoon,omitempty"`
	TPM         *tpmXML         `xml:"tpm,omitempty"`
	Extra       []rawElementXML `xml:",any"`
}

type diskXML struct {
	XMLName  xml.Name        `xml:"disk"`
	Type     string          `xml:"type,attr"`
	Device   string          `xml:"device,attr"`
	Driver   diskDriverXML   `xml:"driver"`
	Source   diskSourceXML   `xml:"source"`
	Target   diskTargetXML   `xml:"target"`
	Serial   string          `xml:"serial,omitempty"`
	ReadOnly *emptyXML       `xml:"readonly,omitempty"`
	Address  *addressXML     `xml:"address,omitempty"`
	Boot     *deviceBootXML  `xml:"boot,omitempty"`
	IOTune   *ioTuneXML      `xml:"iotune,omitempty"`
	Extra    []rawElementXML `xml:",any"`
}
type diskDriverXML struct {
	Name         string `xml:"name,attr"`
	Type         string `xml:"type,attr"`
	Cache        string `xml:"cache,attr,omitempty"`
	IO           string `xml:"io,attr,omitempty"`
	Discard      string `xml:"discard,attr,omitempty"`
	DetectZeroes string `xml:"detect_zeroes,attr,omitempty"`
	IOThread     uint32 `xml:"iothread,attr,omitempty"`
}

func provisionDiskTarget(bus string, index uint8) (string, bool) {
	return domain.NativeDiskTarget(bus, index)
}

func boolUint32(value bool) uint32 {
	if value {
		return 1
	}
	return 0
}

type diskSourceXML struct {
	File     string `xml:"file,attr,omitempty"`
	Device   string `xml:"dev,attr,omitempty"`
	Name     string `xml:"name,attr,omitempty"`
	Protocol string `xml:"protocol,attr,omitempty"`
	Pool     string `xml:"pool,attr,omitempty"`
	Volume   string `xml:"volume,attr,omitempty"`
}
type diskTargetXML struct {
	Device       string `xml:"dev,attr"`
	Bus          string `xml:"bus,attr"`
	RotationRate uint32 `xml:"rotation_rate,attr,omitempty"`
}

func diskTarget(device, bus string, ssd bool) diskTargetXML {
	target := diskTargetXML{Device: device, Bus: bus}
	if ssd {
		target.RotationRate = 1
	}
	return target
}

type interfaceXML struct {
	XMLName   xml.Name            `xml:"interface"`
	Type      string              `xml:"type,attr"`
	MAC       macXML              `xml:"mac"`
	Source    interfaceSourceXML  `xml:"source"`
	Target    interfaceTargetXML  `xml:"target"`
	Model     modelXML            `xml:"model"`
	Alias     aliasXML            `xml:"alias"`
	VLAN      *vlanXML            `xml:"vlan,omitempty"`
	Bandwidth *bandwidthXML       `xml:"bandwidth,omitempty"`
	Filter    *filterRefXML       `xml:"filterref,omitempty"`
	Link      *interfaceLinkXML   `xml:"link,omitempty"`
	Driver    *interfaceDriverXML `xml:"driver,omitempty"`
	MTU       *rawElementXML      `xml:"mtu,omitempty"`
	Port      *rawElementXML      `xml:"port,omitempty"`
	Address   *addressXML         `xml:"address,omitempty"`
	Boot      *deviceBootXML      `xml:"boot,omitempty"`
	Extra     []rawElementXML     `xml:",any"`
}
type macXML struct {
	Address string `xml:"address,attr"`
}
type interfaceSourceXML struct {
	Bridge string `xml:"bridge,attr"`
}
type interfaceTargetXML struct {
	Device string `xml:"dev,attr,omitempty"`
}
type modelXML struct {
	Type string `xml:"type,attr"`
}
type aliasXML struct {
	Name string `xml:"name,attr,omitempty"`
}
type vlanXML struct {
	Tags []vlanTagXML `xml:"tag"`
}
type vlanTagXML struct {
	ID uint16 `xml:"id,attr"`
}
type bandwidthXML struct {
	Inbound  *bandwidthRateXML `xml:"inbound,omitempty"`
	Outbound *bandwidthRateXML `xml:"outbound,omitempty"`
}
type bandwidthRateXML struct {
	Average uint64 `xml:"average,attr"`
	Peak    uint64 `xml:"peak,attr"`
	Burst   uint64 `xml:"burst,attr"`
}
type interfaceLinkXML struct {
	State string `xml:"state,attr"`
}
type filterRefXML struct {
	Filter     string               `xml:"filter,attr"`
	Parameters []filterParameterXML `xml:"parameter,omitempty"`
}
type filterParameterXML struct {
	Name  string `xml:"name,attr"`
	Value string `xml:"value,attr"`
}
type channelXML struct {
	Type   string           `xml:"type,attr"`
	Target channelTargetXML `xml:"target"`
}
type channelTargetXML struct {
	Type string `xml:"type,attr"`
	Name string `xml:"name,attr"`
}
type graphicsXML struct {
	XMLName         xml.Name    `xml:"graphics"`
	Type            string      `xml:"type,attr"`
	AutoPort        string      `xml:"autoport,attr"`
	Port            int         `xml:"port,attr,omitempty"`
	Listen          string      `xml:"listen,attr"`
	Password        string      `xml:"passwd,attr,omitempty"`
	PasswordValidTo string      `xml:"passwdValidTo,attr,omitempty"`
	Socket          string      `xml:"socket,attr,omitempty"`
	Listeners       []listenXML `xml:"listen"`
}
type listenXML struct {
	Type    string `xml:"type,attr"`
	Address string `xml:"address,attr"`
	Socket  string `xml:"socket,attr,omitempty"`
}
type videoXML struct {
	Model videoModelXML `xml:"model"`
}
type videoModelXML struct {
	VRAM    uint64 `xml:"vram,attr,omitempty"`
	Type    string `xml:"type,attr"`
	Heads   uint8  `xml:"heads,attr"`
	Primary string `xml:"primary,attr"`
}
type consoleXML struct {
	Type   string           `xml:"type,attr"`
	Target consoleTargetXML `xml:"target"`
}
type consoleTargetXML struct {
	Type string `xml:"type,attr"`
	Port uint8  `xml:"port,attr"`
}

type rawElementXML struct {
	XMLName xml.Name
	Attrs   []xml.Attr `xml:",any,attr"`
	Inner   string     `xml:",innerxml"`
}

type cpuModelXML struct {
	Fallback string `xml:"fallback,attr,omitempty"`
	Value    string `xml:",chardata"`
}

type cpuTopologyXML struct {
	Sockets  uint32 `xml:"sockets,attr,omitempty"`
	Dies     uint32 `xml:"dies,attr,omitempty"`
	Clusters uint32 `xml:"clusters,attr,omitempty"`
	Cores    uint32 `xml:"cores,attr,omitempty"`
	Threads  uint32 `xml:"threads,attr,omitempty"`
}

type cpuFeatureXML struct {
	Policy string `xml:"policy,attr,omitempty"`
	Name   string `xml:"name,attr"`
}

type hyperVXML struct {
	Mode     string          `xml:"mode,attr,omitempty"`
	Features []rawElementXML `xml:",any"`
}

type addressXML struct {
	Type       string `xml:"type,attr"`
	Domain     string `xml:"domain,attr,omitempty"`
	Bus        string `xml:"bus,attr,omitempty"`
	Slot       string `xml:"slot,attr,omitempty"`
	Function   string `xml:"function,attr,omitempty"`
	Controller string `xml:"controller,attr,omitempty"`
	Target     string `xml:"target,attr,omitempty"`
	Unit       string `xml:"unit,attr,omitempty"`
	Port       string `xml:"port,attr,omitempty"`
}

type deviceBootXML struct {
	Order uint32 `xml:"order,attr"`
}

type ioTuneXML struct {
	ReadBytesSec  uint64 `xml:"read_bytes_sec"`
	WriteBytesSec uint64 `xml:"write_bytes_sec"`
	ReadIOPSSec   uint64 `xml:"read_iops_sec"`
	WriteIOPSSec  uint64 `xml:"write_iops_sec"`
}

type interfaceDriverXML struct {
	Name   string `xml:"name,attr,omitempty"`
	Queues uint16 `xml:"queues,attr,omitempty"`
}

type controllerXML struct {
	Type    string               `xml:"type,attr"`
	Index   uint32               `xml:"index,attr"`
	Model   string               `xml:"model,attr,omitempty"`
	Driver  *controllerDriverXML `xml:"driver,omitempty"`
	Address *addressXML          `xml:"address,omitempty"`
}

type controllerDriverXML struct {
	IOThread uint32 `xml:"iothread,attr,omitempty"`
}

type balloonXML struct {
	Model string `xml:"model,attr"`
}

type tpmXML struct {
	Model   string        `xml:"model,attr,omitempty"`
	Backend tpmBackendXML `xml:"backend"`
}

type tpmBackendXML struct {
	Type            string        `xml:"type,attr,omitempty"`
	Version         string        `xml:"version,attr,omitempty"`
	PersistentState string        `xml:"persistent_state,attr,omitempty"`
	Source          *tpmSourceXML `xml:"source,omitempty"`
}

type tpmSourceXML struct {
	Type string `xml:"type,attr,omitempty"`
	Path string `xml:"path,attr"`
}

func readXMLElementTokens(decoder *xml.Decoder, start xml.StartElement) ([]xml.Token, error) {
	tokens := []xml.Token{xml.CopyToken(start)}
	depth := 1
	for depth != 0 {
		token, err := decoder.Token()
		if err != nil {
			return nil, fmt.Errorf("read Native Backup XML element: %w", err)
		}
		tokens = append(tokens, xml.CopyToken(token))
		switch token.(type) {
		case xml.StartElement:
			depth++
		case xml.EndElement:
			depth--
		}
	}
	return tokens, nil
}

func encodeDomainToken(encoder *xml.Encoder, token xml.Token) error {
	// encoding/xml emits Name.Space as the default namespace on each element.
	if start, ok := token.(xml.StartElement); ok && start.Name.Space != "" {
		start.Attr = removeXMLAttributes(start.Attr, "xmlns")
		token = start
	}
	return encoder.EncodeToken(token)
}

func encodeXMLTokens(encoder *xml.Encoder, tokens []xml.Token) error {
	for _, token := range tokens {
		if err := encodeDomainToken(encoder, token); err != nil {
			return fmt.Errorf("encode Native domain XML: %w", err)
		}
	}
	return nil
}

func setXMLAttribute(element *xml.StartElement, name, value string) {
	for index := range element.Attr {
		if element.Attr[index].Name.Local == name {
			element.Attr[index].Value = value
			return
		}
	}
	element.Attr = append(element.Attr, xml.Attr{Name: xml.Name{Local: name}, Value: value})
}
