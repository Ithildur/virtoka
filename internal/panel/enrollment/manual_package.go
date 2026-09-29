package enrollment

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/nodepair"
	"github.com/Ithildur/virtoka/internal/panel/store"
	releasepkg "github.com/Ithildur/virtoka/internal/release"
)

const manualPackageFormat = "virtoka-node-manual-v1"

// ManualPackage is a temporary, self-contained Host-specific archive. It has
// no pairing code or private key and removes its backing file on Close.
type ManualPackage struct {
	Name string
	Size int64
	file *os.File
	path string
}

func (pkg *ManualPackage) Read(raw []byte) (int, error) {
	return pkg.file.Read(raw)
}

func (pkg *ManualPackage) Seek(offset int64, whence int) (int64, error) {
	return pkg.file.Seek(offset, whence)
}

func (pkg *ManualPackage) Close() error {
	if pkg == nil {
		return nil
	}
	var closeErr error
	if pkg.file != nil {
		closeErr = pkg.file.Close()
		pkg.file = nil
	}
	removeErr := os.Remove(pkg.path)
	if os.IsNotExist(removeErr) {
		removeErr = nil
	}
	return errors.Join(closeErr, removeErr)
}

// BuildManualPackage creates one signed-release archive for a pending Host and
// selected architecture. The archive is non-secret; the pairing code remains
// a separate short-lived administrator action.
func (service *Service) BuildManualPackage(ctx context.Context, hostID domain.HostID,
	options PairingOptions, audit AuditContext) (*ManualPackage, error) {
	if err := validateAudit(audit); err != nil {
		return nil, err
	}
	host, err := service.store.GetHost(ctx, hostID)
	if err != nil {
		return nil, err
	}
	target, err := service.manualTarget(ctx, host, options)
	if err != nil {
		return nil, err
	}
	imported, node, installer := target.release, target.node, target.installer
	trust, err := service.store.GetReleaseTrust(ctx, imported.SigningKeySequence)
	if err != nil {
		return nil, err
	}
	trustPEM, err := releaseTrustPEM(trust.PublicKey)
	if err != nil {
		return nil, err
	}
	configuration := manualPackageEnvironment(host, imported, node, installer, target.tier,
		service.config.HTTPOrigin, service.config.ControlEndpoint, service.config.ControlServerName)
	name := fmt.Sprintf("virtoka-node-host-%d-%s.tar.gz", host.ID, node.Architecture)
	root := strings.TrimSuffix(name, ".tar.gz")
	file, err := os.CreateTemp("", "virtoka-node-manual-*.tar.gz")
	if err != nil {
		return nil, err
	}
	pkg := &ManualPackage{Name: name, file: file, path: file.Name()}
	complete := false
	defer func() {
		if !complete {
			_ = pkg.Close()
		}
	}()
	if err := writeManualArchive(file, root, []manualArchiveEntry{
		{name: "manifest.json", mode: 0o644, raw: imported.Canonical},
		{name: "manifest.sig", mode: 0o644, raw: imported.Signature},
		{name: "release-trust.pem", mode: 0o644, raw: trustPEM},
		{name: "control-ca.pem", mode: 0o644, raw: service.config.ControlCACertificate},
		{name: "node-package.env", mode: 0o644, raw: []byte(configuration)},
		{name: "README.txt", mode: 0o644, raw: []byte("Virtoka Node manual installation\n\nThe Node operating system must trust the Panel HTTPS certificate. Do not edit node-package.env; change the Panel public endpoints and download a new package instead.\n\nRun as root from this directory:\n./node-installer.sh manual-install . node-package.env\n\nWhen the installer asks for a pairing code, open pairing on this Host in Virtoka and enter the displayed code.\n")},
		{name: installer.File, mode: 0o755, path: service.artifactPath(installer), artifact: &installer},
		{name: node.File, mode: 0o755, path: service.artifactPath(node), artifact: &node},
	}); err != nil {
		return nil, err
	}
	info, err := file.Stat()
	if err != nil {
		return nil, err
	}
	pkg.Size = info.Size()
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return nil, err
	}
	if err := service.writePairingAudit(ctx, audit, host, "host.manual_package.generated", nodepair.PurposeEnroll,
		node.Architecture, imported.Manifest.NodeVersion, imported.Digest, time.Time{}); err != nil {
		return nil, err
	}
	complete = true
	return pkg, nil
}

type manualEnrollmentTarget struct {
	release         releasepkg.Imported
	node, installer releasepkg.Artifact
	tier            supportTier
}

func (service *Service) manualTarget(ctx context.Context, host domain.Host, options PairingOptions) (manualEnrollmentTarget, error) {
	if host.Lifecycle != domain.HostLifecyclePending || host.InstallationID != "" {
		return manualEnrollmentTarget{}, fmt.Errorf("%w: Host is not eligible for manual enrollment", store.ErrConflict)
	}
	tier, err := targetSupport(host.Profile, options.Architecture,
		EnrollOptions{AllowExperimentalARM64: options.AllowExperimentalARM64})
	if err != nil {
		return manualEnrollmentTarget{}, err
	}
	releaseVersion, digest, err := service.store.CurrentRelease(ctx)
	if err != nil {
		return manualEnrollmentTarget{}, err
	}
	if releaseVersion == "" {
		return manualEnrollmentTarget{}, fmt.Errorf("platform release is not initialized")
	}
	imported, err := service.store.GetRelease(ctx, releaseVersion)
	if err != nil {
		return manualEnrollmentTarget{}, err
	}
	if imported.Digest != digest {
		return manualEnrollmentTarget{}, fmt.Errorf("%w: platform release digest does not match the imported release", store.ErrConflict)
	}
	node, err := imported.Manifest.ArtifactFor("linux", options.Architecture, host.Profile)
	if err != nil {
		return manualEnrollmentTarget{}, err
	}
	installer, err := imported.Manifest.InstallerFor("linux", options.Architecture)
	if err != nil {
		return manualEnrollmentTarget{}, err
	}
	return manualEnrollmentTarget{release: imported, node: node, installer: installer, tier: tier}, nil
}

type manualArchiveEntry struct {
	name     string
	mode     int64
	raw      []byte
	path     string
	artifact *releasepkg.Artifact
}

func writeManualArchive(output io.Writer, root string, entries []manualArchiveEntry) (returnErr error) {
	compressed, err := gzip.NewWriterLevel(output, gzip.BestCompression)
	if err != nil {
		return err
	}
	compressed.Header.ModTime = time.Unix(0, 0).UTC()
	compressed.Header.OS = 3
	archive := tar.NewWriter(compressed)
	defer func() {
		returnErr = errors.Join(returnErr, archive.Close(), compressed.Close())
	}()
	for _, entry := range entries {
		if err := addManualArchiveEntry(archive, root, entry); err != nil {
			return err
		}
	}
	return nil
}

func addManualArchiveEntry(archive *tar.Writer, root string, entry manualArchiveEntry) (returnErr error) {
	header := &tar.Header{Name: root + "/" + entry.name, Mode: entry.mode,
		Typeflag: tar.TypeReg, ModTime: time.Unix(0, 0).UTC(), Uid: 0, Gid: 0}
	if entry.path == "" {
		header.Size = int64(len(entry.raw))
		if err := archive.WriteHeader(header); err != nil {
			return err
		}
		_, err := archive.Write(entry.raw)
		return err
	}
	info, err := os.Lstat(entry.path)
	if err != nil || !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 || entry.artifact == nil ||
		uint64(info.Size()) != entry.artifact.Size {
		return fmt.Errorf("release artifact %q is unsafe or changed", entry.name)
	}
	file, err := os.Open(entry.path)
	if err != nil {
		return err
	}
	defer func() { returnErr = errors.Join(returnErr, file.Close()) }()
	header.Size = info.Size()
	if err := archive.WriteHeader(header); err != nil {
		return err
	}
	hash := sha256.New()
	written, err := io.Copy(io.MultiWriter(archive, hash), file)
	if err != nil || written != info.Size() ||
		"sha256:"+hex.EncodeToString(hash.Sum(nil)) != entry.artifact.SHA256 {
		return fmt.Errorf("release artifact %q changed while packaging", entry.name)
	}
	return nil
}

func manualPackageEnvironment(host domain.Host, imported releasepkg.Imported, node,
	installer releasepkg.Artifact, tier supportTier, panelOrigin, controlEndpoint, controlServerName string) string {
	return fmt.Sprintf(`PACKAGE_FORMAT=%s
PANEL_ORIGIN=%s
HOST_ID=%d
PROFILE=%s
ARCHITECTURE=%s
SUPPORT_TIER=%s
RELEASE_DIGEST=%s
PRODUCT_VERSION=%s
NODE_FILE=%s
NODE_SIZE=%d
NODE_DIGEST=%s
INSTALLER_FILE=%s
INSTALLER_SIZE=%d
INSTALLER_DIGEST=%s
TRUST_SEQUENCE=%d
CONTROL_ENDPOINT=%s
CONTROL_SERVER_NAME=%s
`, manualPackageFormat, panelOrigin, host.ID, host.Profile, node.Architecture, tier,
		imported.Digest, imported.Manifest.NodeVersion,
		node.File, node.Size, node.SHA256, installer.File, installer.Size, installer.SHA256,
		imported.SigningKeySequence, controlEndpoint, controlServerName)
}
