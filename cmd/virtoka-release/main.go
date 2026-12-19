// Command virtoka-release is an offline release-manifest builder. It is never
// installed on Panel or Node hosts and never writes a signing key to output.
package main

import (
	"crypto/ed25519"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/nodeproto"
	releasepkg "github.com/Ithildur/virtoka/internal/release"
	"github.com/Ithildur/virtoka/internal/version"
)

var nodeName = regexp.MustCompile(`^virtoka-node-(pve|native_qemu)-linux-(amd64|arm64)$`)

func main() {
	if err := run(os.Args[1:], os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(arguments []string, output io.Writer) error {
	if len(arguments) > 0 && arguments[0] == "trust-rotation" {
		return buildTrustRotation(arguments[1:], output)
	}
	flags := flag.NewFlagSet("virtoka-release", flag.ContinueOnError)
	bundle := flags.String("bundle", "", "absolute clean release bundle directory")
	manifestOnly := flags.Bool("manifest-only", false, "prepare the verified canonical manifest for detached signing")
	privateKeyPath := flags.String("signing-key", "", "offline Ed25519 PKCS#8 private key")
	publicKeyPath := flags.String("trust-key", "", "independently distributed Ed25519 public key")
	productVersion := flags.String("version", "", "product version")
	nodeVersion := flags.String("node-version", "", "bundled Node version")
	schemaVersion := flags.Int64("schema", -1, "platform schema version")
	architecture := flags.String("panel-arch", "amd64", "Panel architecture")
	if err := flags.Parse(arguments); err != nil || flags.NArg() != 0 {
		return fmt.Errorf("invalid release builder arguments")
	}
	if !filepath.IsAbs(*bundle) || filepath.Clean(*bundle) != *bundle ||
		version.Validate(*productVersion) != nil || version.Validate(*nodeVersion) != nil ||
		*schemaVersion < 0 || (*architecture != "amd64" && *architecture != "arm64") {
		return fmt.Errorf("complete absolute release inputs are required")
	}
	if *manifestOnly && (*privateKeyPath != "" || *publicKeyPath != "") {
		return fmt.Errorf("manifest preparation does not accept signing credentials")
	}
	if !*manifestOnly && (!filepath.IsAbs(*privateKeyPath) || !filepath.IsAbs(*publicKeyPath)) {
		return fmt.Errorf("offline signing requires absolute signing and trust key paths")
	}
	artifacts, err := collectArtifacts(*bundle, *architecture)
	if err != nil {
		return err
	}
	manifest := releasepkg.Manifest{
		Format: releasepkg.Format, ProductVersion: *productVersion, NodeVersion: *nodeVersion,
		SchemaVersion:   uint64(*schemaVersion),
		DatabaseRuntime: releasepkg.BaselineDatabaseRuntime(), Artifacts: artifacts,
	}
	if err := releasepkg.VerifyBundle(*bundle, manifest); err != nil {
		return err
	}
	if *manifestOnly {
		canonical, err := releasepkg.Canonical(manifest)
		if err != nil {
			return err
		}
		return writeAtomic(filepath.Join(*bundle, "manifest.json"), canonical, 0o644)
	}
	return signBundle(*bundle, manifest, *privateKeyPath, *publicKeyPath, output)
}

func signBundle(bundle string, manifest releasepkg.Manifest, privateKeyPath, publicKeyPath string, output io.Writer) error {
	privateKey, err := loadPrivateKey(privateKeyPath)
	if err != nil {
		return err
	}
	defer clear(privateKey)
	trustRaw, err := os.ReadFile(publicKeyPath)
	if err != nil {
		return err
	}
	publicKey, err := releasepkg.ParseTrustKeyPEM(trustRaw)
	if err != nil {
		return err
	}
	if !publicKey.Equal(privateKey.Public()) {
		return fmt.Errorf("offline signing key does not match the public trust anchor")
	}
	trustBlock, err := releasepkg.TrustKeyBlock(publicKey)
	if err != nil {
		return err
	}
	canonical, signature, err := releasepkg.Sign(privateKey, manifest)
	if err != nil {
		return err
	}
	if err := writeAtomic(filepath.Join(bundle, "manifest.json"), canonical, 0o644); err != nil {
		return err
	}
	if err := writeAtomic(filepath.Join(bundle, "manifest.sig"), signature, 0o644); err != nil {
		return err
	}
	if err := writeAtomic(filepath.Join(bundle, "release-trust.pem"), pem.EncodeToMemory(trustBlock), 0o644); err != nil {
		return err
	}
	fingerprint := sha256.Sum256(trustBlock.Bytes)
	_, err = fmt.Fprintf(output, "version=%s\nmanifest=%s\ntrust_fingerprint=SHA256:%s\n",
		manifest.ProductVersion, releasepkg.Digest(canonical), hex.EncodeToString(fingerprint[:]))
	return err
}

func buildTrustRotation(arguments []string, output io.Writer) error {
	flags := flag.NewFlagSet("virtoka-release trust-rotation", flag.ContinueOnError)
	currentKeyPath := flags.String("current-signing-key", "", "current offline Ed25519 PKCS#8 private key")
	nextKeyPath := flags.String("next-trust-key", "", "next Ed25519 public key")
	currentSequence := flags.Uint64("current-sequence", 0, "currently active trust sequence")
	if err := flags.Parse(arguments); err != nil || flags.NArg() != 0 || *currentSequence == 0 ||
		!filepath.IsAbs(*currentKeyPath) || !filepath.IsAbs(*nextKeyPath) {
		return fmt.Errorf("complete absolute trust rotation inputs are required")
	}
	current, err := loadPrivateKey(*currentKeyPath)
	if err != nil {
		return err
	}
	defer clear(current)
	nextPEM, err := os.ReadFile(*nextKeyPath)
	if err != nil {
		return err
	}
	next, err := releasepkg.ParseTrustKeyPEM(nextPEM)
	if err != nil {
		return err
	}
	message, err := releasepkg.RotationMessage(*currentSequence+1, *currentSequence, next)
	if err != nil {
		return err
	}
	return json.NewEncoder(output).Encode(struct {
		PublicKeyPEM string `json:"public_key_pem"`
		Signature    []byte `json:"signature"`
	}{PublicKeyPEM: string(nextPEM), Signature: ed25519.Sign(current, message)})
}

func collectArtifacts(bundle, architecture string) ([]releasepkg.Artifact, error) {
	fixed := []releasepkg.Artifact{
		{ID: "node-installer-linux", Kind: releasepkg.ArtifactInstaller, File: "node-installer.sh", OS: "linux"},
		{ID: "panel-installer-linux-" + architecture, Kind: releasepkg.ArtifactPanelInstaller, File: "install.sh", OS: "linux", Architecture: architecture},
		{ID: "panel-linux-" + architecture, Kind: releasepkg.ArtifactPanel, File: "virtoka-linux-" + architecture, OS: "linux", Architecture: architecture},
		{ID: "sbom", Kind: releasepkg.ArtifactSBOM, File: "sbom.spdx.json"},
		{ID: "third-party-notices", Kind: releasepkg.ArtifactNotices, File: "third-party-notices.tar"},
		{ID: "web", Kind: releasepkg.ArtifactWeb, File: "web.tar"},
	}
	artifacts := make([]releasepkg.Artifact, 0, 8)
	for _, artifact := range fixed {
		path := releasepkg.ArtifactPath(bundle, artifact)
		if err := populateArtifact(&artifact, path); err != nil {
			return nil, err
		}
		artifacts = append(artifacts, artifact)
	}
	entries, err := os.ReadDir(filepath.Join(bundle, "artifacts"))
	if err != nil {
		return nil, err
	}
	for _, entry := range entries {
		match := nodeName.FindStringSubmatch(entry.Name())
		if len(match) == 0 {
			continue
		}
		profile := domain.NodeProfile(match[1])
		artifact := releasepkg.Artifact{
			ID: "node-" + match[1] + "-linux-" + match[2], Kind: releasepkg.ArtifactNode,
			File: entry.Name(), OS: "linux", Architecture: match[2], Profile: profile,
			BusinessProtocol: nodeproto.ProtocolBusinessV1, MaintenanceProtocol: nodeproto.ProtocolMaintenanceV1,
		}
		if profile == domain.NodeProfilePVE {
			artifact.MinimumSystemProfile = "pve-9-local-api"
		} else {
			artifact.MinimumSystemProfile = "native-kvm-libvirt-v1"
		}
		if err := populateArtifact(&artifact, filepath.Join(bundle, "artifacts", entry.Name())); err != nil {
			return nil, err
		}
		artifacts = append(artifacts, artifact)
	}
	slices.SortFunc(artifacts, func(left, right releasepkg.Artifact) int { return strings.Compare(left.ID, right.ID) })
	return artifacts, nil
}

func populateArtifact(artifact *releasepkg.Artifact, path string) (returnErr error) {
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() <= 0 {
		return fmt.Errorf("release artifact %s is missing or unsafe", artifact.ID)
	}
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	defer func() { returnErr = errors.Join(returnErr, file.Close()) }()
	hash := sha256.New()
	written, err := io.Copy(hash, file)
	if err != nil || written != info.Size() {
		return fmt.Errorf("hash release artifact %s", artifact.ID)
	}
	artifact.Size = uint64(info.Size())
	artifact.SHA256 = "sha256:" + hex.EncodeToString(hash.Sum(nil))
	return nil
}

func loadPrivateKey(path string) (ed25519.PrivateKey, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	defer clear(raw)
	block, trailing := pem.Decode(raw)
	if block == nil || block.Type != "PRIVATE KEY" || len(strings.TrimSpace(string(trailing))) != 0 {
		return nil, fmt.Errorf("release signing key must be one PKCS#8 PRIVATE KEY PEM block")
	}
	parsed, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	key, ok := parsed.(ed25519.PrivateKey)
	if err != nil || !ok || len(key) != ed25519.PrivateKeySize {
		return nil, fmt.Errorf("release signing key must be Ed25519")
	}
	return slices.Clone(key), nil
}

func writeAtomic(path string, content []byte, mode os.FileMode) (returnErr error) {
	temporary, err := os.CreateTemp(filepath.Dir(path), ".release-")
	if err != nil {
		return err
	}
	name := temporary.Name()
	closed := false
	defer func() {
		if !closed {
			returnErr = errors.Join(returnErr, temporary.Close())
		}
		if returnErr != nil {
			_ = os.Remove(name)
		}
	}()
	if err := temporary.Chmod(mode); err != nil {
		return err
	}
	if _, err := temporary.Write(content); err != nil {
		return err
	}
	if err := temporary.Sync(); err != nil {
		return err
	}
	if err := temporary.Close(); err != nil {
		return err
	}
	closed = true
	return os.Rename(name, path)
}
