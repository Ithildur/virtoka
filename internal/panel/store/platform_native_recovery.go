package store

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Ithildur/virtoka/internal/credential"
	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/nodeproto"
)

const (
	nativeRecoveryBundleEncryptionDomain = "native-recovery-bundle-v1"
	nativeRecoveryBundleFormatVersion    = 1
	maximumNativeRecoveryBundleBytes     = 12 << 20
)

type nativeRecoveryBundleRef struct {
	ID                string
	ConfigRevisionID  domain.NativeConfigRevisionID
	ConfigDigest      string
	ProviderDigest    string
	ArtifactSetDigest string
	ArchiveDigest     string
	CreatedAt         time.Time
	ServerID          domain.ServerID
	BindingGeneration uint64
	SourceOperationID domain.OperationID
	PlaintextSize     uint64
}

type nativeRecoveryData struct {
	FormatVersion     uint32                        `json:"format_version"`
	ServerID          domain.ServerID               `json:"server_id"`
	BindingGeneration uint64                        `json:"binding_generation"`
	SourceOperationID domain.OperationID            `json:"source_operation_id"`
	ConfigRevisionID  domain.NativeConfigRevisionID `json:"config_revision_id"`
	ConfigDigest      string                        `json:"config_digest"`
	ProviderDigest    string                        `json:"provider_digest"`
	Configuration     domain.NativeConfig           `json:"configuration"`
	Volumes           []nativeRecoveryVolume        `json:"volumes"`
}

type nativeRecoveryVolume struct {
	VolumeID       string                   `json:"volume_id"`
	LocationID     domain.StorageLocationID `json:"location_id"`
	ObjectPath     string                   `json:"object_path"`
	OwnershipToken string                   `json:"ownership_token"`
	Format         string                   `json:"format"`
	Role           string                   `json:"role"`
	DeviceIndex    uint8                    `json:"device_index"`
}

type nativeRecoveryFile struct {
	Path                string         `json:"path"`
	Kind                string         `json:"kind"`
	Name                string         `json:"name"`
	MediaType           string         `json:"media_type"`
	FormatVersion       uint32         `json:"format_version"`
	Digest              string         `json:"digest"`
	Dependencies        []string       `json:"dependencies,omitempty"`
	VirtFusionWhitelist []netip.Prefix `json:"virtfusion_whitelist,omitempty"`
}

type nativeRecoveryManifest struct {
	FormatVersion     uint32               `json:"format_version"`
	DataDigest        string               `json:"data_digest"`
	ArtifactSetDigest string               `json:"artifact_set_digest"`
	Files             []nativeRecoveryFile `json:"files"`
}

type nativeRecoveryBundle struct {
	Ref       nativeRecoveryBundleRef
	Data      nativeRecoveryData
	Artifacts nodeproto.NativeProviderArtifactSet
}

// StoreNativeRecoveryBundle saves one complete pre-takeover Provider package.
// Repeating the same Operation is idempotent; differing content is rejected.
func (s *Platform) StoreNativeRecoveryBundle(ctx context.Context, operationID domain.OperationID,
	plan domain.NativeNormalizationPlan, artifacts nodeproto.NativeProviderArtifactSet) error {
	return s.Write(ctx, func(tx *PlatformTx) error {
		return tx.storeNativeRecoveryBundle(ctx, operationID, plan, artifacts)
	})
}

func (tx *PlatformTx) storeNativeRecoveryBundle(ctx context.Context, operationID domain.OperationID,
	plan domain.NativeNormalizationPlan, artifacts nodeproto.NativeProviderArtifactSet) error {
	if operationID == "" || plan.Mode != domain.NativeNormalizationTakeover ||
		plan.ServerID == "" || plan.BindingGeneration == 0 || plan.BaseRevisionID == "" ||
		!validDigest(plan.BaseConfigDigest) || !validDigest(plan.BaseProviderDigest) ||
		artifacts.Validate() != nil {
		return fmt.Errorf("%w: Native recovery bundle identity is invalid", ErrInvalid)
	}
	if _, err := takeoverBridgePolicies(plan.Before, artifacts); err != nil {
		return err
	}
	binding, err := tx.CurrentBinding(ctx, plan.ServerID)
	if err != nil {
		return err
	}
	providerValue, err := tx.GetProvider(ctx, binding.ProviderID)
	if err != nil {
		return err
	}
	if binding.Generation != plan.BindingGeneration ||
		providerValue.Profile != domain.ProviderProfileVirtFusion {
		return fmt.Errorf("%w: Native recovery is unavailable for this Provider profile", ErrConflict)
	}
	if existing, err := tx.nativeRecoveryBundleForOperation(ctx, operationID); err == nil {
		defer clearNativeProviderArtifactSet(existing.Artifacts)
		if existing.Ref.ServerID != plan.ServerID || existing.Ref.BindingGeneration != plan.BindingGeneration ||
			existing.Ref.ConfigRevisionID != plan.BaseRevisionID ||
			existing.Ref.ConfigDigest != plan.BaseConfigDigest ||
			existing.Ref.ProviderDigest != plan.BaseProviderDigest ||
			existing.Ref.ArtifactSetDigest != artifacts.Digest {
			return fmt.Errorf("%w: Native recovery bundle differs", ErrConflict)
		}
		matches, err := tx.nativeRecoveryVolumesMatch(ctx, plan.ServerID, plan.BindingGeneration,
			plan.Before, existing.Data.Volumes)
		if err != nil {
			return err
		}
		if !matches {
			return fmt.Errorf("%w: Native recovery storage objects changed", ErrConflict)
		}
		return nil
	} else if !errorsIsNoRows(err) {
		return err
	}
	id, err := newID("native_recovery")
	if err != nil {
		return err
	}
	volumes, err := tx.nativeRecoveryVolumes(ctx, plan.ServerID, plan.BindingGeneration,
		plan.Before)
	if err != nil {
		return err
	}
	data := nativeRecoveryData{FormatVersion: nativeRecoveryBundleFormatVersion,
		ServerID: plan.ServerID, BindingGeneration: plan.BindingGeneration,
		SourceOperationID: operationID, ConfigRevisionID: plan.BaseRevisionID,
		ConfigDigest: plan.BaseConfigDigest, ProviderDigest: plan.BaseProviderDigest,
		Configuration: plan.Before, Volumes: volumes}
	archive, err := buildNativeRecoveryArchive(data, artifacts)
	if err != nil {
		return err
	}
	digest := sha256.Sum256(archive)
	ref := nativeRecoveryBundleRef{
		ID: id, ConfigRevisionID: plan.BaseRevisionID,
		ConfigDigest: plan.BaseConfigDigest, ProviderDigest: plan.BaseProviderDigest,
		ArtifactSetDigest: artifacts.Digest,
		ArchiveDigest:     "sha256:" + hex.EncodeToString(digest[:]), CreatedAt: tx.now,
		ServerID: plan.ServerID, BindingGeneration: plan.BindingGeneration,
		SourceOperationID: operationID, PlaintextSize: uint64(len(archive))}
	envelope, err := tx.keyring.Seal(nativeRecoveryBundleEncryptionDomain,
		nativeRecoveryBundleAAD(ref), archive)
	clear(archive)
	if err != nil {
		return err
	}
	if _, err := tx.rw.ExecContext(ctx, `INSERT INTO native_recovery_bundles (
		id, server_id, binding_generation, source_operation_id, source_config_revision_id,
		source_config_digest, source_provider_digest, artifact_set_digest, archive_digest,
		format_version, plaintext_size, ciphertext, cipher_version, key_version, created_at
	) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, ref.ID, ref.ServerID,
		ref.BindingGeneration, ref.SourceOperationID, ref.ConfigRevisionID, ref.ConfigDigest,
		ref.ProviderDigest, ref.ArtifactSetDigest, ref.ArchiveDigest,
		nativeRecoveryBundleFormatVersion, ref.PlaintextSize, envelope.Ciphertext,
		envelope.CipherVersion, envelope.KeyVersion, databaseTime(ref.CreatedAt)); err != nil {
		return dbError(err)
	}
	return nil
}

func (tx *PlatformTx) nativeRecoveryBundleForOperation(ctx context.Context,
	operationID domain.OperationID) (nativeRecoveryBundle, error) {
	keyring := tx.keyring
	if keyring == nil {
		return nativeRecoveryBundle{}, fmt.Errorf("Native recovery keyring is unavailable")
	}
	var bundle nativeRecoveryBundle
	var ciphertext []byte
	var cipherVersion, keyVersion uint32
	var formatVersion uint32
	var createdAt time.Time
	err := tx.rw.QueryRowContext(ctx, `SELECT id, server_id, binding_generation,
		source_operation_id, source_config_revision_id, source_config_digest,
		source_provider_digest, artifact_set_digest, archive_digest, format_version,
		plaintext_size, ciphertext, cipher_version, key_version, created_at
		FROM native_recovery_bundles WHERE source_operation_id = ?`, operationID).Scan(&bundle.Ref.ID,
		&bundle.Ref.ServerID, &bundle.Ref.BindingGeneration, &bundle.Ref.SourceOperationID,
		&bundle.Ref.ConfigRevisionID, &bundle.Ref.ConfigDigest, &bundle.Ref.ProviderDigest,
		&bundle.Ref.ArtifactSetDigest, &bundle.Ref.ArchiveDigest, &formatVersion,
		&bundle.Ref.PlaintextSize, &ciphertext, &cipherVersion, &keyVersion, &createdAt)
	if err != nil {
		return nativeRecoveryBundle{}, err
	}
	bundle.Ref.CreatedAt, err = readTime(createdAt)
	if err != nil || formatVersion != nativeRecoveryBundleFormatVersion ||
		bundle.Ref.PlaintextSize == 0 || bundle.Ref.PlaintextSize > maximumNativeRecoveryBundleBytes {
		return nativeRecoveryBundle{}, fmt.Errorf("stored Native recovery bundle is invalid")
	}
	archive, err := keyring.Open(credential.Envelope{CipherVersion: cipherVersion,
		KeyVersion: keyVersion, Ciphertext: ciphertext}, nativeRecoveryBundleEncryptionDomain,
		nativeRecoveryBundleAAD(bundle.Ref))
	if err != nil {
		return nativeRecoveryBundle{}, fmt.Errorf("open Native recovery bundle: %w", err)
	}
	defer clear(archive)
	if uint64(len(archive)) != bundle.Ref.PlaintextSize ||
		sha256Digest(archive) != bundle.Ref.ArchiveDigest {
		return nativeRecoveryBundle{}, fmt.Errorf("stored Native recovery bundle digest differs")
	}
	bundle.Data, bundle.Artifacts, err = parseNativeRecoveryArchive(archive)
	if err != nil || bundle.Data.ServerID != bundle.Ref.ServerID ||
		bundle.Data.BindingGeneration != bundle.Ref.BindingGeneration ||
		bundle.Data.SourceOperationID != bundle.Ref.SourceOperationID ||
		bundle.Data.ConfigRevisionID != bundle.Ref.ConfigRevisionID ||
		bundle.Data.ConfigDigest != bundle.Ref.ConfigDigest ||
		bundle.Data.ProviderDigest != bundle.Ref.ProviderDigest ||
		bundle.Artifacts.Digest != bundle.Ref.ArtifactSetDigest {
		return nativeRecoveryBundle{}, fmt.Errorf("stored Native recovery bundle content differs")
	}
	return bundle, nil
}

func nativeRecoveryBundleAAD(ref nativeRecoveryBundleRef) []string {
	return []string{ref.ID, string(ref.ServerID), strconv.FormatUint(ref.BindingGeneration, 10),
		string(ref.SourceOperationID), string(ref.ConfigRevisionID), ref.ConfigDigest,
		ref.ProviderDigest, ref.ArtifactSetDigest, ref.ArchiveDigest,
		strconv.Itoa(nativeRecoveryBundleFormatVersion), strconv.FormatUint(ref.PlaintextSize, 10)}
}

func (data nativeRecoveryData) validate() error {
	digest, err := data.Configuration.Digest()
	if data.FormatVersion != nativeRecoveryBundleFormatVersion || data.ServerID == "" ||
		data.BindingGeneration == 0 || data.SourceOperationID == "" || data.ConfigRevisionID == "" ||
		!validDigest(data.ConfigDigest) || !validDigest(data.ProviderDigest) ||
		data.Configuration.Validate() != nil || err != nil || digest != data.ConfigDigest {
		return fmt.Errorf("Native recovery data is invalid")
	}
	return validateNativeRecoveryVolumes(data.Configuration, data.Volumes)
}

func validateNativeRecoveryVolumes(config domain.NativeConfig, volumes []nativeRecoveryVolume) error {
	if len(volumes) != len(config.Disks) {
		return fmt.Errorf("Native recovery Volume data is invalid")
	}
	disks := make(map[string]domain.NativeDiskAttachment, len(config.Disks))
	for _, disk := range config.Disks {
		disks[disk.VolumeID] = disk
	}
	for index, volume := range volumes {
		disk, exists := disks[volume.VolumeID]
		if volume.validate() != nil || !exists || disk.Role != volume.Role ||
			disk.DeviceIndex != volume.DeviceIndex || disk.Format != volume.Format ||
			index > 0 && volumes[index-1].VolumeID >= volume.VolumeID {
			return fmt.Errorf("Native recovery Volume data is invalid")
		}
	}
	return nil
}

func (volume nativeRecoveryVolume) validate() error {
	facts := domain.Volume{Storage: domain.StorageRef{LocationID: volume.LocationID},
		SourceKind: domain.VolumeSourceFile, ObjectPath: volume.ObjectPath, Format: volume.Format,
		SizeBytes: 1, BackingState: domain.VolumeBackingNone}
	if volume.VolumeID == "" || len(volume.VolumeID) > 128 || volume.OwnershipToken == "" ||
		len(volume.OwnershipToken) > 256 || facts.ValidateObjectFacts() != nil {
		return fmt.Errorf("Native recovery Volume is invalid")
	}
	switch volume.Role {
	case "system":
		if volume.DeviceIndex != 0 {
			return fmt.Errorf("Native recovery system Volume is invalid")
		}
	case "data":
		if volume.DeviceIndex == 0 || volume.DeviceIndex > 31 {
			return fmt.Errorf("Native recovery data Volume is invalid")
		}
	case "cloud_init":
		if volume.DeviceIndex != 32 || volume.Format != "raw" {
			return fmt.Errorf("Native recovery cloud-init Volume is invalid")
		}
	default:
		return fmt.Errorf("Native recovery Volume role is invalid")
	}
	return nil
}

func (tx *PlatformTx) nativeRecoveryVolumes(ctx context.Context, serverID domain.ServerID,
	generation uint64, config domain.NativeConfig) ([]nativeRecoveryVolume, error) {
	rows, err := tx.rw.QueryContext(ctx, `SELECT id, storage_location_id, object_path,
		ownership_marker, format, role, device_index FROM volumes
		WHERE server_id = ? AND binding_generation = ? AND lifecycle = 'active'
		  AND source_kind = 'file' AND role <> 'nvram' ORDER BY id`, serverID, generation)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	volumes := make([]nativeRecoveryVolume, 0, len(config.Disks))
	for rows.Next() {
		var volume nativeRecoveryVolume
		if err := rows.Scan(&volume.VolumeID, &volume.LocationID, &volume.ObjectPath,
			&volume.OwnershipToken, &volume.Format, &volume.Role, &volume.DeviceIndex); err != nil {
			return nil, err
		}
		volumes = append(volumes, volume)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if validateNativeRecoveryVolumes(config, volumes) != nil {
		return nil, fmt.Errorf("%w: Native recovery Volume facts are incomplete", ErrConflict)
	}
	return volumes, nil
}

func (tx *PlatformTx) nativeRecoveryVolumesMatch(ctx context.Context, serverID domain.ServerID,
	generation uint64, config domain.NativeConfig, expected []nativeRecoveryVolume) (bool, error) {
	current, err := tx.nativeRecoveryVolumes(ctx, serverID, generation, config)
	if err != nil {
		return false, err
	}
	return slices.Equal(current, expected), nil
}

func buildNativeRecoveryArchive(data nativeRecoveryData,
	set nodeproto.NativeProviderArtifactSet) ([]byte, error) {
	if data.validate() != nil || set.Validate() != nil || !nativeRecoveryPoliciesMatch(data.Configuration, set) {
		return nil, fmt.Errorf("Native recovery bundle content is invalid")
	}
	dataJSON, err := formattedJSON(data)
	if err != nil {
		return nil, err
	}
	files := make([]nativeRecoveryFile, len(set.Artifacts))
	paths := make([]string, len(set.Artifacts))
	filterIndex := 0
	for index, artifact := range set.Artifacts {
		path := "files/domain.xml"
		if artifact.Kind == "nwfilter" {
			path = fmt.Sprintf("files/nwfilter/%03d.xml", filterIndex)
			filterIndex++
		} else if artifact.Kind == nodeproto.NativeArtifactVirtFusionPolicy {
			path = "files/virtfusion/" + artifact.Name + ".json"
		}
		paths[index] = path
		files[index] = nativeRecoveryFile{Path: path, Kind: artifact.Kind, Name: artifact.Name,
			MediaType: artifact.MediaType, FormatVersion: artifact.FormatVersion,
			Digest: artifact.Digest, Dependencies: slices.Clone(artifact.Dependencies), VirtFusionWhitelist: artifact.VirtFusionWhitelist}
	}
	manifest := nativeRecoveryManifest{FormatVersion: nativeRecoveryBundleFormatVersion,
		DataDigest: sha256Digest(dataJSON), ArtifactSetDigest: set.Digest, Files: files}
	manifestJSON, err := formattedJSON(manifest)
	if err != nil {
		return nil, err
	}
	var output bytes.Buffer
	writer := tar.NewWriter(&output)
	if err := writeNativeRecoveryFile(writer, "manifest.json", manifestJSON); err != nil {
		return nil, err
	}
	if err := writeNativeRecoveryFile(writer, "data.json", dataJSON); err != nil {
		return nil, err
	}
	for index, artifact := range set.Artifacts {
		if err := writeNativeRecoveryFile(writer, paths[index], artifact.Data); err != nil {
			return nil, err
		}
	}
	if err := writer.Close(); err != nil {
		return nil, fmt.Errorf("close Native recovery archive: %w", err)
	}
	if output.Len() == 0 || output.Len() > maximumNativeRecoveryBundleBytes {
		return nil, fmt.Errorf("Native recovery bundle is oversized")
	}
	return output.Bytes(), nil
}

func parseNativeRecoveryArchive(archive []byte) (nativeRecoveryData,
	nodeproto.NativeProviderArtifactSet, error) {
	if len(archive) == 0 || len(archive) > maximumNativeRecoveryBundleBytes {
		return nativeRecoveryData{}, nodeproto.NativeProviderArtifactSet{},
			fmt.Errorf("Native recovery bundle is oversized")
	}
	reader := tar.NewReader(bytes.NewReader(archive))
	files := make(map[string][]byte)
	for {
		header, err := reader.Next()
		if err == io.EOF {
			break
		}
		if err != nil || header == nil || header.Typeflag != tar.TypeReg || header.Size <= 0 ||
			header.Size > maximumNativeRecoveryBundleBytes || !validNativeRecoveryPath(header.Name) {
			return nativeRecoveryData{}, nodeproto.NativeProviderArtifactSet{},
				fmt.Errorf("Native recovery archive entry is invalid")
		}
		if _, duplicate := files[header.Name]; duplicate {
			return nativeRecoveryData{}, nodeproto.NativeProviderArtifactSet{},
				fmt.Errorf("Native recovery archive entry is duplicated")
		}
		content, err := io.ReadAll(io.LimitReader(reader, header.Size+1))
		if err != nil || int64(len(content)) != header.Size {
			return nativeRecoveryData{}, nodeproto.NativeProviderArtifactSet{},
				fmt.Errorf("Native recovery archive entry differs")
		}
		files[header.Name] = content
	}
	var manifest nativeRecoveryManifest
	var data nativeRecoveryData
	if json.Unmarshal(files["manifest.json"], &manifest) != nil ||
		json.Unmarshal(files["data.json"], &data) != nil ||
		manifest.FormatVersion != nativeRecoveryBundleFormatVersion ||
		data.FormatVersion != nativeRecoveryBundleFormatVersion ||
		manifest.DataDigest != sha256Digest(files["data.json"]) || len(manifest.Files) == 0 ||
		len(files) != len(manifest.Files)+2 {
		return nativeRecoveryData{}, nodeproto.NativeProviderArtifactSet{},
			fmt.Errorf("Native recovery archive manifest is invalid")
	}
	artifacts := make([]nodeproto.NativeProviderArtifact, len(manifest.Files))
	for index, entry := range manifest.Files {
		content, exists := files[entry.Path]
		if !exists {
			return nativeRecoveryData{}, nodeproto.NativeProviderArtifactSet{},
				fmt.Errorf("Native recovery archive file is absent")
		}
		artifacts[index] = nodeproto.NativeProviderArtifact{Kind: entry.Kind, Name: entry.Name,
			MediaType: entry.MediaType, FormatVersion: entry.FormatVersion, Digest: entry.Digest,
			Dependencies: slices.Clone(entry.Dependencies), VirtFusionWhitelist: entry.VirtFusionWhitelist, Data: slices.Clone(content)}
	}
	set := nodeproto.NativeProviderArtifactSet{FormatVersion: 1,
		Digest: manifest.ArtifactSetDigest, Artifacts: artifacts}
	if data.validate() != nil || set.Validate() != nil || !nativeRecoveryPoliciesMatch(data.Configuration, set) {
		clearNativeProviderArtifactSet(set)
		return nativeRecoveryData{}, nodeproto.NativeProviderArtifactSet{},
			fmt.Errorf("Native recovery archive content is invalid")
	}
	return data, set, nil
}

func nativeRecoveryPoliciesMatch(config domain.NativeConfig, set nodeproto.NativeProviderArtifactSet) bool {
	expected := make(map[string]string)
	for _, nic := range config.NICs {
		if nic.VirtFusionPolicyDigest != "" {
			expected[nic.Target] = nic.VirtFusionPolicyDigest
		}
	}
	for _, artifact := range set.Artifacts {
		if artifact.Kind != nodeproto.NativeArtifactVirtFusionPolicy {
			continue
		}
		if expected[artifact.Name] != artifact.Digest {
			return false
		}
		delete(expected, artifact.Name)
	}
	return len(expected) == 0
}

func writeNativeRecoveryFile(writer *tar.Writer, name string, content []byte) error {
	header := &tar.Header{Name: name, Mode: 0o600, Size: int64(len(content)),
		ModTime: time.Unix(0, 0).UTC(), Format: tar.FormatUSTAR}
	if err := writer.WriteHeader(header); err != nil {
		return fmt.Errorf("write Native recovery archive header: %w", err)
	}
	if _, err := writer.Write(content); err != nil {
		return fmt.Errorf("write Native recovery archive content: %w", err)
	}
	return nil
}

func formattedJSON(value any) ([]byte, error) {
	raw, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(raw, '\n'), nil
}

func validNativeRecoveryPath(path string) bool {
	if path == "manifest.json" || path == "data.json" || path == "files/domain.xml" {
		return true
	}
	if name, ok := strings.CutPrefix(path, "files/virtfusion/"); ok {
		tap, valid := strings.CutSuffix(name, ".json")
		return valid && domain.ValidNativeNICTarget(tap)
	}
	if len(path) != len("files/nwfilter/000.xml") || path[:len("files/nwfilter/")] != "files/nwfilter/" ||
		path[len(path)-4:] != ".xml" {
		return false
	}
	for _, value := range path[len("files/nwfilter/") : len(path)-4] {
		if value < '0' || value > '9' {
			return false
		}
	}
	return true
}

func sha256Digest(content []byte) string {
	digest := sha256.Sum256(content)
	return "sha256:" + hex.EncodeToString(digest[:])
}

func clearNativeProviderArtifactSet(set nodeproto.NativeProviderArtifactSet) {
	for index := range set.Artifacts {
		clear(set.Artifacts[index].Data)
	}
}
