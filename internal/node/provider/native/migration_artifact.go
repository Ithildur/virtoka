package native

import (
	"bytes"
	"context"
	"encoding/xml"
	"fmt"
	"io"
	"net"
	"slices"
	"strconv"
	"strings"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/node/provider"
	"github.com/Ithildur/virtoka/internal/nodeproto"
)

func (driver *Driver) renderArtifactMigrationDomain(ctx context.Context,
	request nodeproto.NativeMigrationDestinationRequest) (string, error) {
	return driver.renderArtifactMigrationDomainWithPaths(ctx, request, false)
}

func (driver *Driver) renderArtifactMigrationDomainWithPaths(ctx context.Context,
	request nodeproto.NativeMigrationDestinationRequest, planned bool) (string, error) {
	if request.ProviderArtifacts == nil || request.ProviderArtifacts.Validate() != nil ||
		request.ProviderArtifacts.Digest != request.Source.ProviderArtifactSetDigest {
		return "", provider.ErrInvalidTarget
	}
	var document []byte
	for _, artifact := range request.ProviderArtifacts.Artifacts {
		if artifact.Kind != "domain" {
			continue
		}
		if document != nil {
			return "", fmt.Errorf("Native migration domain artifact is duplicated")
		}
		document = artifact.Data
	}
	if document == nil {
		return "", fmt.Errorf("Native migration domain artifact is absent")
	}
	patches, err := driver.migrationDiskPatches(ctx, request, planned)
	if err != nil {
		return "", err
	}
	media, err := driver.migrationMediaPatches(ctx, request.Source.Media, planned)
	if err != nil {
		return "", err
	}
	rewrite := migrationDomainRewrite{Target: request.Source.ReplacementTarget,
		Generation: request.Operation.BindingGeneration, NICs: request.NICs}
	if request.Source.NVRAM != nil {
		rewrite.NVRAMPath = nativeNVRAMPath(request.Source.ReplacementTarget.Native.DomainUUID)
	}
	if request.Source.TPM != nil {
		object := request.Source.TPM.Destination
		path, err := nativeTPMStatePath(object.DomainUUID, object.Generation, object.SourceType)
		if err != nil {
			return "", err
		}
		rewrite.TPM = &nativeRestoreStatePath{SourceType: object.SourceType, Path: path}
	}
	return rewriteMigratedDomainArtifact(document, rewrite, patches, media)
}

// migrationDomainRewrite contains only the destination-local facts that may
// differ between two Native Hosts. It deliberately does not encode whether a
// migration also replaces the Server incarnation: cold migration changes the
// identity, live migration preserves it and only advances Binding generation.
type migrationDomainRewrite struct {
	Target     nodeproto.ServerTarget
	Generation uint64
	NICs       []nodeproto.NativeProvisionNIC
	NVRAMPath  string
	TPM        *nativeRestoreStatePath
}

func (driver *Driver) migrationDiskPatches(ctx context.Context,
	request nodeproto.NativeMigrationDestinationRequest, planned bool) (map[string]migrationDiskPatch, error) {
	patches := make(map[string]migrationDiskPatch, len(request.Source.Volumes))
	for _, volume := range request.Source.Volumes {
		index := slices.IndexFunc(request.Source.Configuration.Disks,
			func(disk domain.NativeDiskAttachment) bool {
				return disk.VolumeID == volume.SourceVolumeID && disk.Role == volume.Role &&
					disk.DeviceIndex == volume.DeviceIndex
			})
		if index < 0 {
			return nil, fmt.Errorf("Native migration disk attachment is absent")
		}
		attachment := request.Source.Configuration.Disks[index]
		path, err := plannedMigrationStoragePath(volume.DestinationVolume.Location,
			volume.DestinationVolume.ObjectPath)
		if !planned {
			object := nodeproto.NativeDataTransferObject{Kind: nodeproto.NativeDataTransferVolume,
				Location: &volume.DestinationVolume.Location, ObjectPath: volume.DestinationVolume.ObjectPath}
			if info, resolveErr := driver.resolveMigrationVolume(ctx, object); resolveErr == nil {
				path, err = info.Path, nil
			} else {
				err = resolveErr
			}
		}
		if err != nil || !validManagedPath(path) {
			return nil, provider.ErrOwnershipConflict
		}
		if _, duplicate := patches[attachment.Target]; duplicate {
			return nil, fmt.Errorf("Native migration disk target is duplicated")
		}
		patches[attachment.Target] = migrationDiskPatch{Attachment: attachment,
			Path: path, VolumeID: volume.DestinationVolume.VolumeID,
			LocationID: string(volume.DestinationVolume.Location.LocationID),
			ObjectPath: volume.DestinationVolume.ObjectPath}
	}
	return patches, nil
}

type migrationMediaPatch struct {
	Attachment domain.NativeMediaAttachment
	Path       string
}

func (driver *Driver) migrationMediaPatches(_ context.Context,
	items []nodeproto.NativeMigrationMedia, planned bool) (map[string]migrationMediaPatch, error) {
	patches := make(map[string]migrationMediaPatch, len(items))
	for _, media := range items {
		if media.Destination.Location == nil {
			return nil, provider.ErrInvalidTarget
		}
		path, err := plannedMigrationStoragePath(*media.Destination.Location, media.Destination.ObjectPath)
		if !planned {
			path, err = driver.storage.Path(*media.Destination.Location, media.Destination.ObjectPath)
		}
		if err != nil || !validManagedPath(path) {
			return nil, provider.ErrOwnershipConflict
		}
		device := media.SourceAttachment.Device
		if device == "" {
			return nil, fmt.Errorf("Native migration media target is absent")
		}
		if _, duplicate := patches[device]; duplicate {
			return nil, fmt.Errorf("Native migration media target is duplicated")
		}
		patches[device] = migrationMediaPatch{Attachment: media.SourceAttachment, Path: path}
	}
	return patches, nil
}

func rewriteMigratedDomainArtifact(document []byte, rewrite migrationDomainRewrite,
	patches map[string]migrationDiskPatch, mediaPatches map[string]migrationMediaPatch) (string, error) {
	if rewrite.Target.Validate() != nil || rewrite.Target.Native == nil || rewrite.Generation == 0 ||
		validateMigrationRewriteNICs(rewrite.NICs) != nil || rewrite.NVRAMPath != "" && !validManagedPath(rewrite.NVRAMPath) ||
		rewrite.TPM != nil && ((rewrite.TPM.SourceType != "file" && rewrite.TPM.SourceType != "dir") ||
			!pathWithin(rewrite.TPM.Path, swtpmStateDirectory)) {
		return "", provider.ErrInvalidTarget
	}
	decoder := xml.NewDecoder(bytes.NewReader(document))
	decoder.Strict = true
	var output bytes.Buffer
	encoder := xml.NewEncoder(&output)
	stack := make([]xml.Name, 0, 16)
	rewrittenDisks := make(map[string]struct{}, len(patches))
	rewrittenMedia := make(map[string]struct{}, len(mediaPatches))
	rewrittenNICs := make(map[string]struct{}, len(rewrite.NICs))
	uuidRewritten, ownershipRewritten := false, false
	nvramRequired := rewrite.NVRAMPath != ""
	nvramRewritten := false
	tpmRequired := rewrite.TPM != nil
	tpmRewritten := false
	for {
		token, err := decoder.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return "", fmt.Errorf("parse Native migration domain artifact: %w", err)
		}
		start, isStart := token.(xml.StartElement)
		if isStart && len(stack) == 1 && start.Name.Local == "uuid" {
			element, err := readXMLElementTokens(decoder, start)
			if err != nil || uuidRewritten || rewriteMigrationUUID(element,
				rewrite.Target.Native.DomainUUID) != nil {
				return "", fmt.Errorf("Native migration UUID artifact is invalid")
			}
			uuidRewritten = true
			if err := encodeXMLTokens(encoder, element); err != nil {
				return "", err
			}
			continue
		}
		if isStart && len(stack) != 0 && stack[len(stack)-1].Local == "os" &&
			start.Name.Local == "nvram" {
			element, err := readXMLElementTokens(decoder, start)
			if err != nil || !nvramRequired || nvramRewritten ||
				rewriteMigrationNVRAM(element, rewrite.NVRAMPath) != nil {
				return "", fmt.Errorf("Native migration NVRAM artifact is invalid")
			}
			nvramRewritten = true
			if err := encodeXMLTokens(encoder, element); err != nil {
				return "", err
			}
			continue
		}
		if isStart && len(stack) != 0 && stack[len(stack)-1].Local == "devices" {
			switch start.Name.Local {
			case "disk":
				element, err := readXMLElementTokens(decoder, start)
				if err != nil {
					return "", err
				}
				device, changed, err := rewriteMigrationDisk(element, patches)
				if err != nil {
					return "", err
				}
				if changed {
					if _, duplicate := rewrittenDisks[device]; duplicate {
						return "", fmt.Errorf("Native migration disk target is duplicated")
					}
					rewrittenDisks[device] = struct{}{}
				} else {
					device, changed, err = rewriteMigrationMedia(element, mediaPatches)
					if err != nil {
						return "", err
					}
					if changed {
						if _, duplicate := rewrittenMedia[device]; duplicate {
							return "", fmt.Errorf("Native migration media target is duplicated")
						}
						rewrittenMedia[device] = struct{}{}
					}
				}
				if err := encodeXMLTokens(encoder, element); err != nil {
					return "", err
				}
				continue
			case "interface":
				element, err := readXMLElementTokens(decoder, start)
				if err != nil {
					return "", err
				}
				element, mac, changed, err := rewriteMigrationInterface(element, rewrite.NICs)
				if err != nil {
					return "", err
				}
				if changed {
					if _, duplicate := rewrittenNICs[mac]; duplicate {
						return "", fmt.Errorf("Native migration NIC is duplicated")
					}
					rewrittenNICs[mac] = struct{}{}
				}
				if err := encodeXMLTokens(encoder, element); err != nil {
					return "", err
				}
				continue
			case "tpm":
				element, err := readXMLElementTokens(decoder, start)
				if err != nil || !tpmRequired || tpmRewritten {
					return "", fmt.Errorf("Native migration TPM artifact is invalid")
				}
				if rewriteMigrationTPMElement(element, *rewrite.TPM) != nil {
					return "", fmt.Errorf("Native migration TPM artifact is invalid")
				}
				tpmRewritten = true
				if err := encodeXMLTokens(encoder, element); err != nil {
					return "", err
				}
				continue
			}
		}
		if isStart && start.Name.Space == ownershipNamespace && start.Name.Local == "ownership" {
			element, err := readXMLElementTokens(decoder, start)
			if err != nil || ownershipRewritten ||
				rewriteMigrationOwnership(element, rewrite.Target, rewrite.Generation, patches) != nil {
				return "", fmt.Errorf("Native migration ownership artifact is invalid")
			}
			ownershipRewritten = true
			if err := encodeXMLTokens(encoder, element); err != nil {
				return "", err
			}
			continue
		}
		if err := encodeDomainToken(encoder, token); err != nil {
			return "", err
		}
		switch value := token.(type) {
		case xml.StartElement:
			stack = append(stack, value.Name)
		case xml.EndElement:
			if len(stack) == 0 || stack[len(stack)-1] != value.Name {
				return "", fmt.Errorf("Native migration XML nesting is invalid")
			}
			stack = stack[:len(stack)-1]
		}
	}
	if len(stack) != 0 || !uuidRewritten || !ownershipRewritten ||
		len(rewrittenDisks) != len(patches) || len(rewrittenMedia) != len(mediaPatches) ||
		len(rewrittenNICs) != len(rewrite.NICs) ||
		nvramRequired != nvramRewritten || tpmRequired != tpmRewritten {
		return "", fmt.Errorf("Native migration domain artifact is incomplete")
	}
	if err := encoder.Flush(); err != nil {
		return "", err
	}
	if output.Len() == 0 || output.Len() > maximumDomainArtifactBytes {
		return "", fmt.Errorf("Native migration domain artifact is oversized")
	}
	return output.String(), nil
}

func validateMigrationRewriteNICs(nics []nodeproto.NativeProvisionNIC) error {
	if len(nics) == 0 || len(nics) > 8 {
		return provider.ErrInvalidTarget
	}
	seenID := make(map[domain.NICID]struct{}, len(nics))
	seenMAC := make(map[string]struct{}, len(nics))
	for _, nic := range nics {
		mac, err := net.ParseMAC(nic.MAC)
		if err != nil || len(mac) != 6 || mac.String() != nic.MAC ||
			!bridgeNamePattern.MatchString(nic.Bridge) {
			return provider.ErrInvalidTarget
		}
		if _, duplicate := seenID[nic.NICID]; duplicate {
			return provider.ErrInvalidTarget
		}
		if _, duplicate := seenMAC[nic.MAC]; duplicate {
			return provider.ErrInvalidTarget
		}
		seenID[nic.NICID], seenMAC[nic.MAC] = struct{}{}, struct{}{}
	}
	return nil
}

func rewriteMigrationTPMElement(tokens []xml.Token, state nativeRestoreStatePath) error {
	if (state.SourceType != "file" && state.SourceType != "dir") ||
		!pathWithin(state.Path, swtpmStateDirectory) || len(tokens) < 2 {
		return fmt.Errorf("Native Backup TPM path is invalid")
	}
	depth := 0
	backend := false
	rewritten := false
	for index, token := range tokens {
		switch value := token.(type) {
		case xml.StartElement:
			if depth == 1 && value.Name.Local == "backend" {
				backend = true
			}
			if depth == 2 && backend && value.Name.Local == "source" {
				if rewritten || xmlAttribute(value.Attr, "type") != state.SourceType {
					return fmt.Errorf("Native Backup TPM source is unsupported")
				}
				found := false
				for attr := range value.Attr {
					if value.Attr[attr].Name.Local == "path" {
						value.Attr[attr].Value = state.Path
						found = true
					}
				}
				if !found {
					return fmt.Errorf("Native Backup TPM path is absent")
				}
				tokens[index] = value
				rewritten = true
			}
			depth++
		case xml.EndElement:
			depth--
			if depth == 1 && value.Name.Local == "backend" {
				backend = false
			}
		}
	}
	if !rewritten {
		return fmt.Errorf("Native Backup TPM source is absent")
	}
	return nil
}

func rewriteMigrationMedia(tokens []xml.Token,
	patches map[string]migrationMediaPatch) (string, bool, error) {
	if len(tokens) < 2 {
		return "", false, fmt.Errorf("Native migration media XML is invalid")
	}
	root, ok := tokens[0].(xml.StartElement)
	if !ok {
		return "", false, fmt.Errorf("Native migration media XML is invalid")
	}
	depth, sourceIndex := 0, -1
	device, bus, format := "", "", ""
	readOnly := false
	for index, token := range tokens {
		switch value := token.(type) {
		case xml.StartElement:
			if depth == 1 {
				switch value.Name.Local {
				case "driver":
					format = xmlAttribute(value.Attr, "type")
				case "source":
					sourceIndex = index
				case "target":
					device, bus = xmlAttribute(value.Attr, "dev"), xmlAttribute(value.Attr, "bus")
				case "readonly":
					readOnly = true
				}
			} else if sourceIndex >= 0 && depth >= 2 {
				return "", false, fmt.Errorf("Native migration nested media source is unsupported")
			}
			depth++
		case xml.EndElement:
			depth--
		}
	}
	patch, exists := patches[device]
	if !exists {
		return device, false, nil
	}
	if xmlAttribute(root.Attr, "type") != "file" || xmlAttribute(root.Attr, "device") != "cdrom" ||
		sourceIndex < 0 || bus != patch.Attachment.Bus || format != patch.Attachment.Format || !readOnly {
		return "", false, fmt.Errorf("Native migration media ABI changed")
	}
	source := tokens[sourceIndex].(xml.StartElement)
	attributes := source.Attr[:0]
	for _, attribute := range source.Attr {
		switch attribute.Name.Local {
		case "file", "dev", "name", "volume", "pool", "protocol":
		default:
			attributes = append(attributes, attribute)
		}
	}
	source.Attr = append(attributes, xml.Attr{Name: xml.Name{Local: "file"}, Value: patch.Path})
	tokens[sourceIndex] = source
	return device, true, nil
}

func rewriteMigrationOwnership(tokens []xml.Token, target nodeproto.ServerTarget,
	generation uint64, patches map[string]migrationDiskPatch) error {
	if len(tokens) < 2 {
		return fmt.Errorf("Native migration ownership XML is invalid")
	}
	root, ok := tokens[0].(xml.StartElement)
	if !ok {
		return fmt.Errorf("Native migration ownership XML is invalid")
	}
	setXMLAttribute(&root, "server-id", string(target.ServerID))
	setXMLAttribute(&root, "generation", strconv.FormatUint(generation, 10))
	setXMLAttribute(&root, "incarnation-id", target.IncarnationID)
	tokens[0] = root
	seen := make(map[string]struct{}, len(patches))
	depth := 0
	for index, token := range tokens {
		start, isStart := token.(xml.StartElement)
		if isStart {
			if depth == 1 && start.Name.Local == "volume" {
				device := xmlAttribute(start.Attr, "device")
				patch, exists := patches[device]
				if !exists {
					return fmt.Errorf("Native migration ownership contains an unknown Volume")
				}
				if _, duplicate := seen[device]; duplicate {
					return fmt.Errorf("Native migration ownership Volume is duplicated")
				}
				setXMLAttribute(&start, "id", patch.VolumeID)
				setXMLAttribute(&start, "location-id", patch.LocationID)
				setXMLAttribute(&start, "object-path", patch.ObjectPath)
				tokens[index], seen[device] = start, struct{}{}
			}
			depth++
			continue
		}
		if _, isEnd := token.(xml.EndElement); isEnd {
			depth--
		}
	}
	if len(seen) != len(patches) {
		return fmt.Errorf("Native migration ownership Volume set is incomplete")
	}
	return nil
}

func rewriteMigrationInterface(tokens []xml.Token,
	nics []nodeproto.NativeProvisionNIC) ([]xml.Token, string, bool, error) {
	depth, sourceIndex, vlanStart, vlanEnd := 0, -1, -1, -1
	mac := ""
	for index, token := range tokens {
		switch value := token.(type) {
		case xml.StartElement:
			if depth == 1 {
				switch value.Name.Local {
				case "mac":
					mac = xmlAttribute(value.Attr, "address")
				case "source":
					sourceIndex = index
				case "vlan":
					vlanStart = index
				}
			}
			depth++
		case xml.EndElement:
			depth--
			if depth == 1 && value.Name.Local == "vlan" {
				vlanEnd = index
			}
		}
	}
	index := slices.IndexFunc(nics, func(nic nodeproto.NativeProvisionNIC) bool { return nic.MAC == mac })
	if index < 0 {
		return tokens, mac, false, nil
	}
	if sourceIndex < 0 || vlanStart >= 0 && vlanEnd < vlanStart {
		return nil, "", false, fmt.Errorf("Native migration NIC topology is invalid")
	}
	nic := nics[index]
	source := tokens[sourceIndex].(xml.StartElement)
	setXMLAttribute(&source, "bridge", nic.Bridge)
	tokens[sourceIndex] = source
	if nic.VLANID == nil && vlanStart >= 0 {
		tokens = append(tokens[:vlanStart], tokens[vlanEnd+1:]...)
	} else if nic.VLANID != nil && vlanStart >= 0 {
		if err := rewriteMigrationVLAN(tokens[vlanStart:vlanEnd+1], *nic.VLANID); err != nil {
			return nil, "", false, err
		}
	} else if nic.VLANID != nil {
		insert := len(tokens) - 1
		vlan := []xml.Token{
			xml.StartElement{Name: xml.Name{Local: "vlan"}},
			xml.StartElement{Name: xml.Name{Local: "tag"}, Attr: []xml.Attr{{Name: xml.Name{Local: "id"}, Value: strconv.Itoa(int(*nic.VLANID))}}},
			xml.EndElement{Name: xml.Name{Local: "tag"}},
			xml.EndElement{Name: xml.Name{Local: "vlan"}},
		}
		tokens = append(tokens, nil, nil, nil, nil)
		copy(tokens[insert+len(vlan):], tokens[insert:len(tokens)-len(vlan)])
		copy(tokens[insert:], vlan)
	}
	return tokens, mac, true, nil
}

func rewriteMigrationVLAN(tokens []xml.Token, id uint16) error {
	depth, tags := 0, 0
	for index, token := range tokens {
		start, ok := token.(xml.StartElement)
		if ok {
			if depth == 1 && start.Name.Local == "tag" {
				tags++
				setXMLAttribute(&start, "id", strconv.Itoa(int(id)))
				tokens[index] = start
			}
			depth++
			continue
		}
		if _, ok := token.(xml.EndElement); ok {
			depth--
		}
	}
	if tags != 1 {
		return fmt.Errorf("Native migration VLAN topology is unsupported")
	}
	return nil
}

func rewriteMigrationNVRAM(tokens []xml.Token, path string) error {
	if !validManagedPath(path) || len(tokens) < 2 {
		return fmt.Errorf("Native migration NVRAM path is invalid")
	}
	depth, sourceIndex := 0, -1
	text := -1
	for index, token := range tokens {
		switch value := token.(type) {
		case xml.StartElement:
			if depth == 1 && value.Name.Local == "source" {
				sourceIndex = index
			}
			depth++
		case xml.CharData:
			if depth == 1 && strings.TrimSpace(string(value)) != "" {
				if text != -1 {
					return fmt.Errorf("Native migration NVRAM path is ambiguous")
				}
				text = index
			}
		case xml.EndElement:
			depth--
		}
	}
	if sourceIndex >= 0 == (text >= 0) {
		return fmt.Errorf("Native migration NVRAM source is unsupported")
	}
	if sourceIndex >= 0 {
		source := tokens[sourceIndex].(xml.StartElement)
		setXMLAttribute(&source, "file", path)
		tokens[sourceIndex] = source
	} else {
		tokens[text] = xml.CharData([]byte(path))
	}
	return nil
}

type migrationDiskPatch struct {
	Attachment domain.NativeDiskAttachment
	Path       string
	VolumeID   string
	LocationID string
	ObjectPath string
}

func rewriteMigrationUUID(tokens []xml.Token, uuid string) error {
	if len(tokens) < 3 {
		return fmt.Errorf("Native migration UUID is absent")
	}
	text := -1
	for index := 1; index < len(tokens)-1; index++ {
		if value, ok := tokens[index].(xml.CharData); ok && strings.TrimSpace(string(value)) != "" {
			if text != -1 {
				return fmt.Errorf("Native migration UUID is ambiguous")
			}
			text = index
		}
	}
	if text == -1 {
		return fmt.Errorf("Native migration UUID is absent")
	}
	tokens[text] = xml.CharData([]byte(uuid))
	return nil
}

func rewriteMigrationDisk(tokens []xml.Token,
	patches map[string]migrationDiskPatch) (string, bool, error) {
	if len(tokens) < 2 {
		return "", false, fmt.Errorf("Native migration disk XML is invalid")
	}
	root, ok := tokens[0].(xml.StartElement)
	if !ok {
		return "", false, fmt.Errorf("Native migration disk XML is invalid")
	}
	depth, sourceIndex := 0, -1
	device, bus, format, serial := "", "", "", ""
	serialDepth := -1
	for index, token := range tokens {
		switch value := token.(type) {
		case xml.StartElement:
			if depth == 1 {
				switch value.Name.Local {
				case "driver":
					format = xmlAttribute(value.Attr, "type")
				case "source":
					sourceIndex = index
				case "target":
					device, bus = xmlAttribute(value.Attr, "dev"), xmlAttribute(value.Attr, "bus")
				case "serial":
					serialDepth = depth + 1
				}
			} else if sourceIndex >= 0 && depth >= 2 {
				return "", false, fmt.Errorf("Native migration nested disk source is unsupported")
			}
			depth++
		case xml.CharData:
			if serialDepth == depth {
				serial += string(value)
			}
		case xml.EndElement:
			depth--
			if value.Name.Local == "serial" {
				serialDepth = -1
			}
		}
	}
	patch, exists := patches[device]
	if !exists {
		return device, false, nil
	}
	expectedKind := "disk"
	if patch.Attachment.Role == "cloud_init" {
		expectedKind = "cdrom"
	}
	if xmlAttribute(root.Attr, "device") != expectedKind || sourceIndex < 0 ||
		bus != patch.Attachment.Bus || format != patch.Attachment.Format ||
		strings.TrimSpace(serial) != patch.Attachment.Serial {
		return "", false, fmt.Errorf("Native migration disk ABI changed")
	}
	setXMLAttribute(&root, "type", "file")
	tokens[0] = root
	source := tokens[sourceIndex].(xml.StartElement)
	attributes := source.Attr[:0]
	for _, attribute := range source.Attr {
		switch attribute.Name.Local {
		case "file", "dev", "name", "volume", "pool", "protocol":
		default:
			attributes = append(attributes, attribute)
		}
	}
	source.Attr = append(attributes, xml.Attr{Name: xml.Name{Local: "file"}, Value: patch.Path})
	tokens[sourceIndex] = source
	return device, true, nil
}
