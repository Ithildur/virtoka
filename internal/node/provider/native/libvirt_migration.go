package native

import (
	"encoding/xml"
	"fmt"
	"net"
	"net/url"
	"slices"
	"strings"

	libvirt "github.com/digitalocean/go-libvirt"
)

const maximumMigrationCookieBytes = 1 << 20

func (session *libvirtSession) BeginDomainMigration(ref DomainRef,
	options LiveMigrationOptions) ([]byte, string, error) {
	domainValue, err := session.libvirtDomain(ref)
	if err != nil {
		return nil, "", err
	}
	cookie, definition, err := session.client.DomainMigrateBegin3Params(domainValue,
		migrationDiskParams(options), uint32(migrationFlags(options)))
	if err != nil {
		return nil, "", err
	}
	if err := validateMigrationProtocolOutput(cookie, definition); err != nil {
		return nil, "", err
	}
	return cookie, definition, nil
}

func (session *libvirtSession) PrepareDomainMigration(options LiveMigrationOptions,
	cookie []byte, migrationDefinition, persistentDefinition, diskTarget string) (
	[]byte, string, error) {
	if err := validateMigrationProtocolInput(options, cookie, migrationDefinition,
		persistentDefinition, "", diskTarget); err != nil {
		return nil, "", err
	}
	if options.NonShared != (diskTarget != "") {
		return nil, "", fmt.Errorf("libvirt migration disk target is invalid")
	}
	migrationDefinition, persistentDefinition, err := session.prepareMigrationVNC(migrationDefinition, persistentDefinition)
	if err != nil {
		return nil, "", err
	}
	params, err := migrationDefinitionParams(options, migrationDefinition, persistentDefinition)
	if err != nil {
		return nil, "", err
	}
	// An explicit URI keeps libvirt's allocated return address on loopback.
	params = append(params,
		stringParam(libvirt.MigrateParamURI, "tcp://127.0.0.1"),
		stringParam(libvirt.MigrateParamListenAddress, "127.0.0.1"))
	if options.NonShared {
		params = append(params, stringParam(libvirt.MigrateParamDisksURI, diskTarget))
	}
	resultCookie, uri, err := session.client.DomainMigratePrepare3Params(params,
		cookie, uint32(migrationFlags(options)))
	if err != nil {
		return nil, "", err
	}
	if len(resultCookie) > maximumMigrationCookieBytes || len(uri) != 1 || !loopbackMigrationURI(uri[0]) {
		return nil, "", fmt.Errorf("libvirt migration prepare result is invalid")
	}
	return resultCookie, uri[0], nil
}

func (session *libvirtSession) PerformDomainMigration(ref DomainRef,
	options LiveMigrationOptions, cookie []byte, memorySource, diskSource string) ([]byte, error) {
	if err := validateMigrationProtocolInput(options, cookie, "", "", memorySource,
		diskSource); err != nil {
		return nil, err
	}
	if memorySource == "" || options.NonShared != (diskSource != "") {
		return nil, fmt.Errorf("libvirt migration transfer targets are invalid")
	}
	domainValue, err := session.libvirtDomain(ref)
	if err != nil {
		return nil, err
	}
	params := migrationDiskParams(options)
	params = append(params, stringParam(libvirt.MigrateParamURI, memorySource))
	if options.NonShared {
		params = append(params, stringParam(libvirt.MigrateParamDisksURI, diskSource))
	}
	// dconnuri belongs to peer-to-peer migration, not this coordinated protocol.
	result, err := session.client.DomainMigratePerform3Params(domainValue,
		nil, params, cookie, migrationFlags(options))
	if err != nil {
		return nil, err
	}
	if len(result) > maximumMigrationCookieBytes {
		return nil, fmt.Errorf("libvirt migration perform cookie is oversized")
	}
	return result, nil
}

func (session *libvirtSession) FinishDomainMigration(options LiveMigrationOptions,
	cookie []byte, migrationDefinition, persistentDefinition string) (DomainRef, []byte, error) {
	if err := validateMigrationProtocolInput(options, cookie, migrationDefinition,
		persistentDefinition, "", ""); err != nil {
		return DomainRef{}, nil, err
	}
	migrationDefinition, persistentDefinition, err := session.prepareMigrationVNC(migrationDefinition, persistentDefinition)
	if err != nil {
		return DomainRef{}, nil, err
	}
	params, err := migrationDefinitionParams(options, migrationDefinition, persistentDefinition)
	if err != nil {
		return DomainRef{}, nil, err
	}
	domainValue, result, err := session.client.DomainMigrateFinish3Params(params,
		cookie, uint32(migrationFlags(options)), 0)
	if err != nil {
		return DomainRef{}, nil, err
	}
	ref := domainRef(domainValue)
	if ref.UUID == "" || ref.Name == "" || len(result) > maximumMigrationCookieBytes {
		return DomainRef{}, nil, fmt.Errorf("libvirt migration finish result is invalid")
	}
	return ref, result, nil
}

func (session *libvirtSession) ConfirmDomainMigration(ref DomainRef,
	options LiveMigrationOptions, cookie []byte, cancelled bool) error {
	if err := validateLiveMigrationOptions(options); err != nil ||
		len(cookie) > maximumMigrationCookieBytes {
		return fmt.Errorf("libvirt migration confirmation is invalid")
	}
	domainValue, err := session.libvirtDomain(ref)
	if err != nil {
		return err
	}
	cancelledValue := int32(0)
	if cancelled {
		cancelledValue = 1
	}
	return session.client.DomainMigrateConfirm3Params(domainValue,
		migrationDiskParams(options), cookie, uint32(migrationFlags(options)), cancelledValue)
}

func migrationFlags(options LiveMigrationOptions) libvirt.DomainMigrateFlags {
	flags := libvirt.MigrateLive | libvirt.MigratePersistDest | libvirt.MigratePaused |
		libvirt.MigrateChangeProtection | libvirt.MigrateAbortOnError
	if options.NonShared {
		flags |= libvirt.MigrateNonSharedDisk | libvirt.MigrateNonSharedSynchronousWrites
	}
	return flags
}

func migrationDiskParams(options LiveMigrationOptions) []libvirt.TypedParam {
	if !options.NonShared {
		return nil
	}
	result := make([]libvirt.TypedParam, 0, len(options.DiskTargets))
	for _, target := range options.DiskTargets {
		result = append(result, stringParam(libvirt.MigrateParamMigrateDisks, target))
	}
	return result
}

func migrationDefinitionParams(options LiveMigrationOptions, migrationDefinition,
	persistentDefinition string) ([]libvirt.TypedParam, error) {
	var definition struct {
		XMLName xml.Name `xml:"domain"`
		Name    string   `xml:"name"`
	}
	if migrationDefinition == "" || persistentDefinition == "" ||
		xml.Unmarshal([]byte(migrationDefinition), &definition) != nil || definition.Name == "" {
		return nil, fmt.Errorf("libvirt migration destination name is unavailable")
	}
	params := migrationDiskParams(options)
	return append(params,
		stringParam(libvirt.MigrateParamDestName, definition.Name),
		stringParam(libvirt.MigrateParamDestXML, migrationDefinition),
		stringParam(libvirt.MigrateParamPersistXML, persistentDefinition)), nil
}

func stringParam(name, value string) libvirt.TypedParam {
	return libvirt.TypedParam{Field: name, Value: *libvirt.NewTypedParamValueString(value)}
}

func validateMigrationProtocolInput(options LiveMigrationOptions, cookie []byte,
	migrationDefinition, persistentDefinition, memoryURI, diskURI string) error {
	if err := validateLiveMigrationOptions(options); err != nil ||
		len(cookie) > maximumMigrationCookieBytes ||
		(migrationDefinition == "") != (persistentDefinition == "") ||
		len(migrationDefinition) > maximumDomainArtifactBytes ||
		len(persistentDefinition) > maximumDomainArtifactBytes ||
		memoryURI != "" && !loopbackMigrationURI(memoryURI) ||
		diskURI != "" && (!options.NonShared || !loopbackMigrationURI(diskURI)) {
		return fmt.Errorf("libvirt migration protocol input is invalid")
	}
	return nil
}

func validateMigrationProtocolOutput(cookie []byte, definition string) error {
	if len(cookie) > maximumMigrationCookieBytes || definition == "" ||
		len(definition) > maximumDomainArtifactBytes {
		return fmt.Errorf("libvirt migration begin result is invalid")
	}
	return nil
}

func validateLiveMigrationOptions(options LiveMigrationOptions) error {
	if options.NonShared != (len(options.DiskTargets) != 0) ||
		len(options.DiskTargets) > 32 || !slices.IsSorted(options.DiskTargets) {
		return fmt.Errorf("libvirt migration disk selection is invalid")
	}
	for index, target := range options.DiskTargets {
		if target == "" || len(target) > 32 || strings.ContainsAny(target, "\x00\r\n/,:") ||
			index > 0 && options.DiskTargets[index-1] == target {
			return fmt.Errorf("libvirt migration disk selection is invalid")
		}
	}
	return nil
}

func loopbackMigrationURI(raw string) bool {
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Scheme != "tcp" || parsed.Host == "" || parsed.Path != "" ||
		parsed.RawQuery != "" || parsed.Fragment != "" {
		return false
	}
	host, port, err := net.SplitHostPort(parsed.Host)
	return err == nil && host == "127.0.0.1" && port != "" && port != "0"
}
