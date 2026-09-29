package native

import (
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/node/provider"
	"github.com/Ithildur/virtoka/internal/nodeproto"
)

// PreflightNativeMigration proves that the destination can reproduce the
// exact source contract without creating resources or changing libvirt. The
// caller runs it before stopping the source and before closing its meter.
func (driver *Driver) PreflightNativeMigration(ctx context.Context,
	request nodeproto.NativeMigrationPreflightRequest) (nodeproto.NativeMigrationPreflightResult, error) {
	if request.Validate() != nil {
		return nodeproto.NativeMigrationPreflightResult{}, provider.ErrInvalidTarget
	}
	requestDigest, err := nodeproto.NativeMigrationPreflightDigest(request)
	if err != nil {
		return nodeproto.NativeMigrationPreflightResult{}, provider.ErrInvalidTarget
	}
	if err := ctx.Err(); err != nil {
		return nodeproto.NativeMigrationPreflightResult{}, err
	}
	sourceConfig, tpmSourceType, err := migrationPreflightArtifactConfig(request)
	if err != nil {
		return nodeproto.NativeMigrationPreflightResult{}, err
	}
	volumes := make([]nodeproto.NativeProvisionVolume, len(request.Source.Volumes))
	for i, volume := range request.Source.Volumes {
		volumes[i] = volume.DestinationVolume
	}
	if err := driver.preflightMigrationDestination(ctx, request.Source.ReplacementTarget, request.Source.Configuration,
		request.NICs, volumes, request.Source.Media, request.ProviderArtifacts, false); err != nil {
		return nodeproto.NativeMigrationPreflightResult{}, err
	}
	if err := driver.preflightMigrationState(request.Source, tpmSourceType); err != nil {
		return nodeproto.NativeMigrationPreflightResult{}, err
	}

	destination := migrationPreflightDestinationRequest(request, tpmSourceType)
	if err := validateMigrationHostDependencies(sourceConfig.raw); err != nil {
		return nodeproto.NativeMigrationPreflightResult{}, err
	}
	if _, err := driver.renderArtifactMigrationDomainWithPaths(ctx, destination, true); err != nil {
		return nodeproto.NativeMigrationPreflightResult{}, fmt.Errorf("%w: %w", provider.ErrCapabilityMissing, err)
	}
	result := nodeproto.NativeMigrationPreflightResult{
		ParentOperationID:         request.Source.ParentOperationID,
		DestinationTarget:         request.Source.ReplacementTarget,
		DestinationGeneration:     request.Source.CurrentGeneration + 1,
		RequestDigest:             requestDigest,
		ProviderArtifactSetDigest: request.ProviderArtifacts.Digest,
	}
	if result.Validate() != nil {
		return nodeproto.NativeMigrationPreflightResult{}, fmt.Errorf("Native migration preflight result is invalid")
	}
	return result, nil
}

func migrationPreflightArtifactConfig(request nodeproto.NativeMigrationPreflightRequest) (
	domainConfig, string, error) {
	var document string
	for _, artifact := range request.ProviderArtifacts.Artifacts {
		if artifact.Kind != "domain" {
			continue
		}
		if document != "" {
			return domainConfig{}, "", provider.ErrInvalidTarget
		}
		document = string(artifact.Data)
	}
	config, err := parseDomain(document)
	if err != nil || config.UUID != request.Source.CurrentTarget.Native.DomainUUID {
		return domainConfig{}, "", provider.ErrConfigChanged
	}
	revision, err := configurationDigest(config)
	if err != nil || revision != request.Source.ExpectedRevision {
		return domainConfig{}, "", provider.ErrConfigChanged
	}
	if err := validateMigrationTPMIntent(config, request.Source.TPM); err != nil {
		return domainConfig{}, "", err
	}
	if (config.NVRAM != "") != (request.Source.NVRAM != nil) {
		return domainConfig{}, "", provider.ErrConfigChanged
	}
	typeName := ""
	if request.Source.TPM {
		source, present, err := migrationTPMSource(config)
		if err != nil || !present {
			return domainConfig{}, "", provider.ErrCapabilityMissing
		}
		typeName = source.SourceType
	}
	return config, typeName, nil
}

func migrationPreflightDestinationRequest(request nodeproto.NativeMigrationPreflightRequest,
	tpmSourceType string) nodeproto.NativeMigrationDestinationRequest {
	source := request.Source
	result := nodeproto.NativeMigrationSourceResult{
		ParentOperationID: source.ParentOperationID, CurrentTarget: source.CurrentTarget,
		CurrentGeneration: source.CurrentGeneration, ReplacementTarget: source.ReplacementTarget,
		Configuration: source.Configuration, ConfigurationDigest: source.ExpectedRevision,
		ProviderArtifactSetDigest: source.ExpectedArtifactSetDigest, OnBoot: source.Configuration.OnBoot,
		Volumes: source.Volumes, Media: source.Media, NVRAM: source.NVRAM,
	}
	if source.TPM {
		result.TPM = &nodeproto.NativeMigrationTPM{
			Source: nodeproto.NativeDataTransferObject{Kind: nodeproto.NativeDataTransferTPM,
				ObjectPath: "tpm", DomainUUID: source.CurrentTarget.Native.DomainUUID,
				OperationID: source.ParentOperationID, Generation: source.CurrentGeneration,
				SourceType: tpmSourceType},
			Destination: nodeproto.NativeDataTransferObject{Kind: nodeproto.NativeDataTransferTPM,
				ObjectPath: "tpm", DomainUUID: source.ReplacementTarget.Native.DomainUUID,
				OperationID: source.ParentOperationID, Generation: source.CurrentGeneration + 1,
				SourceType: tpmSourceType},
		}
	}
	return nodeproto.NativeMigrationDestinationRequest{
		Operation: nodeproto.OperationMeta{BindingGeneration: source.CurrentGeneration + 1},
		Source:    result, NICs: request.NICs, ProviderArtifacts: &request.ProviderArtifacts,
	}
}

// PreflightLiveMigration checks the destination before the source enters libvirt's migration protocol.
func (driver *Driver) PreflightLiveMigration(ctx context.Context, request nodeproto.LiveMigrationArtifactStageRequest) error {
	plan := request.Plan
	if err := driver.preflightLiveMigrationState(plan, request.Artifacts); err != nil {
		return err
	}
	volumes := make([]nodeproto.NativeProvisionVolume, len(plan.Volumes))
	for i, volume := range plan.Volumes {
		volumes[i] = nodeproto.NativeProvisionVolume{Location: *volume.Destination.Location,
			ObjectPath: volume.Destination.ObjectPath, SizeBytes: volume.SizeBytes}
	}
	return driver.preflightMigrationDestination(ctx, plan.Target, plan.Configuration, plan.NICs, volumes, plan.Media, request.Artifacts, true)
}

func (driver *Driver) preflightMigrationDestination(ctx context.Context, target nodeproto.ServerTarget, config domain.NativeConfig,
	nics []nodeproto.NativeProvisionNIC, volumes []nodeproto.NativeProvisionVolume, media []nodeproto.NativeMigrationMedia,
	artifacts nodeproto.NativeProviderArtifactSet, live bool) error {
	if !migrationBridgesAvailable(nics) {
		return provider.ErrCapabilityMissing
	}
	if err := driver.preflightMigrationStorage(ctx, volumes); err != nil {
		return err
	}
	for _, attachment := range media {
		if err := driver.verifyMigrationMedia(ctx, domainConfig{}, attachment, false); err != nil {
			return err
		}
	}
	return driver.backend.Do(ctx, func(session Session) error {
		if _, ok := session.(DomainLiveMigrationSession); live && !ok {
			return provider.ErrCapabilityMissing
		}
		if err := validateMigrationDestinationCapability(session, config, live); err != nil {
			return err
		}
		domains, err := session.Domains()
		if err != nil {
			return err
		}
		if slices.ContainsFunc(domains, func(ref DomainRef) bool { return ref.UUID == target.Native.DomainUUID }) {
			return provider.ErrOwnershipConflict
		}
		compatibility, err := newNWFilterCompatibility(session, artifacts)
		if err != nil {
			return fmt.Errorf("%w: %w", provider.ErrCapabilityMissing, err)
		}
		return compatibility.preflight()
	})
}

func (driver *Driver) preflightMigrationStorage(ctx context.Context,
	volumes []nodeproto.NativeProvisionVolume) error {
	targets := make(map[domain.StorageLocationID]nodeproto.NativeStorageTarget)
	required := make(map[domain.StorageLocationID]domain.Bytes)
	for _, volume := range volumes {
		target := volume.Location
		if _, err := driver.storage.Info(ctx, target, volume.ObjectPath); err == nil {
			return provider.ErrOwnershipConflict
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
		previous, exists := targets[target.LocationID]
		if exists && previous != target {
			return provider.ErrOwnershipConflict
		}
		amount := required[target.LocationID]
		if ^uint64(0)-uint64(amount) < uint64(volume.SizeBytes) {
			return provider.ErrProviderUnavailable
		}
		targets[target.LocationID] = target
		required[target.LocationID] = amount + volume.SizeBytes
	}
	for id, target := range targets {
		info, err := driver.storage.Inspect(target)
		if err != nil {
			return err
		}
		if info.Available < required[id] {
			return fmt.Errorf("%w: insufficient migration storage", provider.ErrCapabilityMissing)
		}
	}
	return nil
}

func (driver *Driver) preflightMigrationState(source nodeproto.NativeMigrationSourceRequest,
	tpmSourceType string) error {
	if source.NVRAM != nil {
		if err := preflightMigrationStateTarget(nvramDirectory,
			nativeNVRAMPath(source.ReplacementTarget.Native.DomainUUID)); err != nil {
			return err
		}
	}
	if !source.TPM {
		return nil
	}
	path, err := nativeTPMStatePath(source.ReplacementTarget.Native.DomainUUID,
		source.CurrentGeneration+1, tpmSourceType)
	if err != nil {
		return err
	}
	if err := preflightMigrationStateTarget(swtpmStateDirectory, path); err != nil {
		return err
	}
	info, err := os.Stat(driver.transferRoot)
	if err != nil || !info.IsDir() {
		return provider.ErrProviderUnavailable
	}
	return nil
}

func preflightMigrationStateTarget(root, path string) error {
	info, err := os.Stat(root)
	if err != nil || !info.IsDir() || !pathWithin(path, root) {
		return provider.ErrProviderUnavailable
	}
	if _, err := os.Lstat(path); err == nil {
		return provider.ErrOwnershipConflict
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// validateMigrationHostDependencies rejects host-bound features for which the
// platform has no typed, comparable destination identity. Preserving their XML
// is not evidence that migration is safe.
func validateMigrationHostDependencies(document string) error {
	decoder := xml.NewDecoder(strings.NewReader(document))
	decoder.Strict = true
	stack := make([]string, 0, 12)
	for {
		token, err := decoder.Token()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return provider.ErrConfigChanged
		}
		switch value := token.(type) {
		case xml.StartElement:
			parent := ""
			if len(stack) != 0 {
				parent = stack[len(stack)-1]
			}
			if parent == "devices" && (value.Name.Local == "hostdev" || value.Name.Local == "filesystem") ||
				value.Name.Space == "http://libvirt.org/schemas/domain/qemu/1.0" &&
					(value.Name.Local == "commandline" || value.Name.Local == "override") {
				return fmt.Errorf("%w: Native migration has an unmodelled Host dependency", provider.ErrCapabilityMissing)
			}
			stack = append(stack, value.Name.Local)
		case xml.EndElement:
			if len(stack) == 0 || stack[len(stack)-1] != value.Name.Local {
				return provider.ErrConfigChanged
			}
			stack = stack[:len(stack)-1]
		}
	}
}

func plannedMigrationStoragePath(target nodeproto.NativeStorageTarget, object string) (string, error) {
	if target.Validate() != nil || !validNativeStorageObjectPath(object) {
		return "", provider.ErrInvalidTarget
	}
	path := filepath.Join(target.RootPath, filepath.FromSlash(object))
	if !pathWithin(path, target.RootPath) {
		return "", provider.ErrOwnershipConflict
	}
	return path, nil
}
