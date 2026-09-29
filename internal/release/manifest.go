// Package release defines the signed, deterministic software release contract.
package release

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/nodeproto"
	"github.com/Ithildur/virtoka/internal/version"
)

const (
	// Format is the only manifest encoding understood by this baseline.
	Format = "virtoka-panel-release-v1"
	// MaximumManifestSize bounds signature verification and database storage.
	MaximumManifestSize = 1 << 20
	// MaximumArtifactSize bounds one packaged artifact. Large VM data is not a release artifact.
	MaximumArtifactSize = 2 << 30
	// Database runtime baselines are embedded in every newly built signed release.
	DatabasePostgreSQLMajor   = "18"
	DatabasePostgreSQLVersion = "18.7"
	DatabaseTimescaleVersion  = "2.32.3"
	PostgreSQLKeyFingerprint  = "B97B0AFCAA1A47F044F244A07FCC7D46ACCC4CF8"
	TimescaleKeyFingerprint   = "1005FB68604CE9B8F6879CF759F18EDF47F24417"
)

var (
	versionPattern     = regexp.MustCompile(`^[0-9][0-9A-Za-z.+-]{0,63}$`)
	artifactPattern    = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,127}$`)
	databaseMajor      = regexp.MustCompile(`^[0-9]+$`)
	openPGPFingerprint = regexp.MustCompile(`^[0-9A-F]{40}$`)
)

// ArtifactKind identifies one fixed role in a self-contained Panel release.
type ArtifactKind string

const (
	ArtifactPanel          ArtifactKind = "panel"
	ArtifactWeb            ArtifactKind = "web"
	ArtifactPanelInstaller ArtifactKind = "panel_installer"
	ArtifactInstaller      ArtifactKind = "installer"
	ArtifactNode           ArtifactKind = "node"
	ArtifactSBOM           ArtifactKind = "sbom"
	ArtifactNotices        ArtifactKind = "third_party_notices"
)

// Artifact is one immutable file and its exact execution target.
type Artifact struct {
	ID                   string             `json:"id"`
	Kind                 ArtifactKind       `json:"kind"`
	File                 string             `json:"file"`
	OS                   string             `json:"os,omitempty"`
	Architecture         string             `json:"architecture,omitempty"`
	Profile              domain.NodeProfile `json:"profile,omitempty"`
	Size                 uint64             `json:"size"`
	SHA256               string             `json:"sha256"`
	BusinessProtocol     nodeproto.Protocol `json:"business_protocol,omitempty"`
	MaintenanceProtocol  nodeproto.Protocol `json:"maintenance_protocol,omitempty"`
	MinimumSystemProfile string             `json:"minimum_system_profile,omitempty"`
}

// Manifest is the canonical signed release description.
type Manifest struct {
	Format          string          `json:"format"`
	ProductVersion  string          `json:"product_version"`
	NodeVersion     string          `json:"node_version"`
	SchemaVersion   uint64          `json:"schema_version"`
	DatabaseRuntime DatabaseRuntime `json:"database_runtime"`
	Artifacts       []Artifact      `json:"artifacts"`
}

// DatabaseRuntime pins the upstream database versions and repository key
// identities used for a new Panel installation. A Panel release does not
// upgrade an existing database cluster.
type DatabaseRuntime struct {
	PostgreSQLMajor           string `json:"postgresql_major"`
	PostgreSQLVersion         string `json:"postgresql_version"`
	TimescaleDBVersion        string `json:"timescaledb_version"`
	PostgreSQLKeyFingerprint  string `json:"postgresql_key_fingerprint"`
	TimescaleDBKeyFingerprint string `json:"timescaledb_key_fingerprint"`
}

// BaselineDatabaseRuntime returns the database contract for a new installation.
func BaselineDatabaseRuntime() DatabaseRuntime {
	return DatabaseRuntime{
		PostgreSQLMajor: DatabasePostgreSQLMajor, PostgreSQLVersion: DatabasePostgreSQLVersion,
		TimescaleDBVersion:        DatabaseTimescaleVersion,
		PostgreSQLKeyFingerprint:  PostgreSQLKeyFingerprint,
		TimescaleDBKeyFingerprint: TimescaleKeyFingerprint,
	}
}

// SignedManifest is the verified import boundary. Manifest bytes remain exact
// because signatures cover their deterministic encoding.
type SignedManifest struct {
	Manifest           Manifest
	Canonical          []byte
	Digest             string
	Signature          []byte
	SigningKeySequence uint64
}

// Canonical returns the unique JSON representation accepted for signing.
func Canonical(manifest Manifest) ([]byte, error) {
	manifest.Artifacts = slices.Clone(manifest.Artifacts)
	slices.SortFunc(manifest.Artifacts, func(left, right Artifact) int {
		return strings.Compare(left.ID, right.ID)
	})
	if err := manifest.Validate(); err != nil {
		return nil, err
	}
	raw, err := json.Marshal(manifest)
	if err != nil || len(raw) > MaximumManifestSize {
		return nil, fmt.Errorf("release manifest cannot be encoded within the limit")
	}
	return raw, nil
}

// Parse accepts only the exact canonical encoding, with no unknown fields or
// alternate whitespace representation.
func Parse(raw []byte) (Manifest, error) {
	if len(raw) == 0 || len(raw) > MaximumManifestSize {
		return Manifest{}, fmt.Errorf("release manifest size is invalid")
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	var manifest Manifest
	if err := decoder.Decode(&manifest); err != nil {
		return Manifest{}, fmt.Errorf("decode release manifest: %w", err)
	}
	if err := decoder.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return Manifest{}, fmt.Errorf("release manifest contains trailing data")
	}
	canonical, err := Canonical(manifest)
	if err != nil {
		return Manifest{}, err
	}
	if !bytes.Equal(raw, canonical) {
		return Manifest{}, fmt.Errorf("release manifest is not canonical")
	}
	return manifest, nil
}

// Validate enforces one self-contained release identity and artifact set.
func (manifest Manifest) Validate() error {
	if manifest.Format != Format ||
		version.Validate(manifest.ProductVersion) != nil || version.Validate(manifest.NodeVersion) != nil ||
		manifest.SchemaVersion > math.MaxInt64 || len(manifest.Artifacts) < 6 ||
		len(manifest.Artifacts) > 64 {
		return fmt.Errorf("release manifest identity or bounds are invalid")
	}
	runtime := manifest.DatabaseRuntime
	if !databaseMajor.MatchString(runtime.PostgreSQLMajor) ||
		!versionPattern.MatchString(runtime.PostgreSQLVersion) ||
		!strings.HasPrefix(runtime.PostgreSQLVersion, runtime.PostgreSQLMajor+".") ||
		!versionPattern.MatchString(runtime.TimescaleDBVersion) ||
		!openPGPFingerprint.MatchString(runtime.PostgreSQLKeyFingerprint) ||
		!openPGPFingerprint.MatchString(runtime.TimescaleDBKeyFingerprint) {
		return fmt.Errorf("release database runtime is invalid")
	}
	type target struct {
		kind     ArtifactKind
		os, arch string
		profile  domain.NodeProfile
	}
	seenFile := make(map[string]struct{}, len(manifest.Artifacts))
	seenTarget := make(map[target]bool, len(manifest.Artifacts))
	counts := make(map[ArtifactKind]int)
	var panelArch string
	lastID := ""
	for _, artifact := range manifest.Artifacts {
		if err := artifact.Validate(); err != nil {
			return fmt.Errorf("artifact %q: %w", artifact.ID, err)
		}
		if lastID != "" && artifact.ID <= lastID {
			return fmt.Errorf("release artifacts are not uniquely sorted by id")
		}
		lastID = artifact.ID
		if _, exists := seenFile[artifact.File]; exists {
			return fmt.Errorf("duplicate release artifact file")
		}
		key := target{artifact.Kind, artifact.OS, artifact.Architecture, artifact.Profile}
		if seenTarget[key] {
			return fmt.Errorf("duplicate release artifact target")
		}
		seenFile[artifact.File] = struct{}{}
		seenTarget[key] = true
		counts[artifact.Kind]++
		if artifact.Kind == ArtifactPanel {
			panelArch = artifact.Architecture
		}
	}
	if counts[ArtifactPanel] != 1 || counts[ArtifactWeb] != 1 || counts[ArtifactPanelInstaller] != 1 || counts[ArtifactInstaller] != 1 ||
		counts[ArtifactSBOM] != 1 || counts[ArtifactNotices] != 1 {
		return fmt.Errorf("release must contain exactly one Panel, Web, Panel installer, Node installer, SBOM and third-party notices")
	}
	// AMD64 is the stable Node baseline. The installer also requires local targets.
	for _, arch := range slices.Compact([]string{"amd64", panelArch}) {
		for _, profile := range []domain.NodeProfile{domain.NodeProfilePVE, domain.NodeProfileNativeQEMU} {
			if !seenTarget[target{ArtifactNode, "linux", arch, profile}] {
				return fmt.Errorf("release requires a %s Node for linux/%s", profile, arch)
			}
		}
	}
	return nil
}

// Validate checks the target and digest without interpreting the artifact contents.
func (artifact Artifact) Validate() error {
	if !artifactPattern.MatchString(artifact.ID) || !artifactPattern.MatchString(artifact.File) ||
		filepath.Base(artifact.File) != artifact.File || artifact.Size == 0 ||
		artifact.Size > MaximumArtifactSize || !validSHA256(artifact.SHA256) ||
		len(artifact.MinimumSystemProfile) > 128 || strings.ContainsAny(artifact.MinimumSystemProfile, "\x00\r\n") {
		return fmt.Errorf("identity, path, size, digest, or system profile is invalid")
	}
	switch artifact.Kind {
	case ArtifactPanel, ArtifactPanelInstaller:
		if !validTarget(artifact.OS, artifact.Architecture) || artifact.Profile != "" ||
			artifact.BusinessProtocol != "" || artifact.MaintenanceProtocol != "" {
			return fmt.Errorf("Panel target is invalid")
		}
	case ArtifactInstaller:
		if artifact.OS != "linux" || artifact.Architecture != "" || artifact.Profile != "" ||
			artifact.BusinessProtocol != "" || artifact.MaintenanceProtocol != "" ||
			artifact.MinimumSystemProfile != "" {
			return fmt.Errorf("Node installer must be architecture-neutral Linux shell")
		}
	case ArtifactNode:
		if !validTarget(artifact.OS, artifact.Architecture) || artifact.Profile.ProviderKind() == "" ||
			artifact.BusinessProtocol != nodeproto.ProtocolBusinessV1 ||
			artifact.MaintenanceProtocol != nodeproto.ProtocolMaintenanceV1 {
			return fmt.Errorf("Node target or protocol is invalid")
		}
	case ArtifactWeb, ArtifactSBOM, ArtifactNotices:
		if artifact.OS != "" || artifact.Architecture != "" || artifact.Profile != "" ||
			artifact.BusinessProtocol != "" || artifact.MaintenanceProtocol != "" ||
			artifact.MinimumSystemProfile != "" {
			return fmt.Errorf("target-neutral artifact contains target fields")
		}
	default:
		return fmt.Errorf("artifact kind is invalid")
	}
	return nil
}

// ArtifactFor returns the exact Node artifact for a Host target.
func (manifest Manifest) ArtifactFor(osName, architecture string, profile domain.NodeProfile) (Artifact, error) {
	var matched Artifact
	for _, artifact := range manifest.Artifacts {
		if artifact.Kind != ArtifactNode || artifact.OS != osName || artifact.Architecture != architecture || artifact.Profile != profile {
			continue
		}
		if matched.ID != "" {
			return Artifact{}, fmt.Errorf("release contains duplicate Node targets")
		}
		matched = artifact
	}
	if matched.ID == "" {
		return Artifact{}, fmt.Errorf("release has no Node artifact for target")
	}
	return matched, nil
}

// InstallerFor returns the sole architecture-neutral Linux installer after
// validating that the requested Host target itself is supported.
func (manifest Manifest) InstallerFor(osName, architecture string) (Artifact, error) {
	if !validTarget(osName, architecture) {
		return Artifact{}, fmt.Errorf("release has no installer for target")
	}
	var matched Artifact
	for _, artifact := range manifest.Artifacts {
		if artifact.Kind != ArtifactInstaller || artifact.OS != osName || artifact.Architecture != "" {
			continue
		}
		if matched.ID != "" {
			return Artifact{}, fmt.Errorf("release contains duplicate installer targets")
		}
		matched = artifact
	}
	if matched.ID == "" {
		return Artifact{}, fmt.Errorf("release has no installer for target")
	}
	return matched, nil
}

// VerifySigned verifies canonical encoding and the offline release signature.
func VerifySigned(raw, signature, publicKey []byte, signingKeySequence uint64) (SignedManifest, error) {
	if len(publicKey) != ed25519.PublicKeySize || len(signature) != ed25519.SignatureSize || signingKeySequence == 0 {
		return SignedManifest{}, fmt.Errorf("release signing material is invalid")
	}
	manifest, err := Parse(raw)
	if err != nil {
		return SignedManifest{}, err
	}
	if !ed25519.Verify(ed25519.PublicKey(publicKey), raw, signature) {
		return SignedManifest{}, fmt.Errorf("release manifest signature is invalid")
	}
	return SignedManifest{
		Manifest: manifest, Canonical: bytes.Clone(raw), Digest: Digest(raw),
		Signature: bytes.Clone(signature), SigningKeySequence: signingKeySequence,
	}, nil
}

// Sign is intended for an offline release command, never for Panel runtime.
func Sign(privateKey ed25519.PrivateKey, manifest Manifest) ([]byte, []byte, error) {
	if len(privateKey) != ed25519.PrivateKeySize {
		return nil, nil, fmt.Errorf("release private key is invalid")
	}
	raw, err := Canonical(manifest)
	if err != nil {
		return nil, nil, err
	}
	return raw, ed25519.Sign(privateKey, raw), nil
}

// RotationMessage is the canonical payload signed by the current trust key.
func RotationMessage(sequence, signedBy uint64, newPublicKey []byte) ([]byte, error) {
	if sequence == 0 || signedBy == 0 || sequence != signedBy+1 || len(newPublicKey) != ed25519.PublicKeySize {
		return nil, fmt.Errorf("release trust rotation is invalid")
	}
	payload := struct {
		Format       string `json:"format"`
		Sequence     uint64 `json:"sequence"`
		SignedBy     uint64 `json:"signed_by"`
		NewPublicKey string `json:"new_public_key"`
	}{"virtoka-panel-release-trust-v1", sequence, signedBy, hex.EncodeToString(newPublicKey)}
	raw, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	return append([]byte("virtoka-panel:release-trust:v1\x00"), raw...), nil
}

// VerifyBundle checks exact regular files below the fixed artifacts directory.
func VerifyBundle(root string, manifest Manifest) error {
	if !filepath.IsAbs(root) {
		return fmt.Errorf("release bundle root must be absolute")
	}
	directory := filepath.Join(root, "artifacts")
	info, err := os.Lstat(directory)
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("release artifacts directory is invalid")
	}
	expected := make(map[string]struct{}, len(manifest.Artifacts))
	for _, artifact := range manifest.Artifacts {
		if artifact.Kind != ArtifactPanelInstaller {
			expected[artifact.File] = struct{}{}
		}
	}
	entries, err := os.ReadDir(directory)
	if err != nil {
		return fmt.Errorf("read release artifacts directory: %w", err)
	}
	for _, entry := range entries {
		if _, ok := expected[entry.Name()]; !ok {
			return fmt.Errorf("release artifacts directory contains undeclared file %q", entry.Name())
		}
	}
	for _, artifact := range manifest.Artifacts {
		path := ArtifactPath(root, artifact)
		info, err := os.Lstat(path)
		if err != nil || !info.Mode().IsRegular() || uint64(info.Size()) != artifact.Size {
			return fmt.Errorf("release artifact %q type or size does not match", artifact.ID)
		}
		file, err := os.Open(path)
		if err != nil {
			return fmt.Errorf("open release artifact %q: %w", artifact.ID, err)
		}
		digest := sha256.New()
		written, copyErr := io.Copy(digest, io.LimitReader(file, int64(artifact.Size)+1))
		closeErr := file.Close()
		if copyErr != nil || closeErr != nil || written != int64(artifact.Size) ||
			"sha256:"+hex.EncodeToString(digest.Sum(nil)) != artifact.SHA256 {
			return fmt.Errorf("release artifact %q digest does not match", artifact.ID)
		}
	}
	return nil
}

// ArtifactPath returns the one package location for a verified artifact. The
// sole root installer is executable before installation; all other immutable
// artifacts stay below the non-executable artifacts directory.
func ArtifactPath(root string, artifact Artifact) string {
	if artifact.Kind == ArtifactPanelInstaller {
		return filepath.Join(root, artifact.File)
	}
	return filepath.Join(root, "artifacts", artifact.File)
}

// Digest returns the stable manifest identity.
func Digest(raw []byte) string {
	digest := sha256.Sum256(raw)
	return "sha256:" + hex.EncodeToString(digest[:])
}

func validTarget(osName, architecture string) bool {
	return osName == "linux" && (architecture == "amd64" || architecture == "arm64")
}

func validSHA256(value string) bool {
	if len(value) != len("sha256:")+sha256.Size*2 || !strings.HasPrefix(value, "sha256:") {
		return false
	}
	_, err := hex.DecodeString(strings.TrimPrefix(value, "sha256:"))
	return err == nil
}
