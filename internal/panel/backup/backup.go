// Package backup creates and validates encrypted, whole-control-plane
// backups. Node journals and Meter outboxes remain authoritative until ACKed and
// are intentionally not misrepresented as Panel backup contents.
package backup

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"filippo.io/age"
	platformdb "github.com/Ithildur/virtoka/db"
	"github.com/Ithildur/virtoka/internal/contextio"
	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/panel/config"
	"github.com/Ithildur/virtoka/internal/panel/database"
	"github.com/Ithildur/virtoka/internal/panel/imagecatalog"
	"github.com/Ithildur/virtoka/internal/panel/store"
	releasepkg "github.com/Ithildur/virtoka/internal/release"
	"github.com/Ithildur/virtoka/internal/version"
	"golang.org/x/sys/unix"
)

const (
	Format              = "virtoka-control-backup-v2"
	ReceiptFormat       = "virtoka-control-backup-receipt-v2"
	manifestName        = "backup-manifest.json"
	maximumManifest     = 1 << 20
	maximumArchiveFile  = 2 << 30
	maximumDatabaseDump = 16 << 40
	maximumArchiveSize  = maximumDatabaseDump + 16<<30
	maximumEncrypted    = maximumArchiveSize + 16<<20
)

// Receipt is an unencrypted, non-secret operator proof tying an encrypted
// archive to the exact control-plane release and keyring generation. The root
// administrator is trusted; the receipt prevents accidental use of an
// unrelated or stale file, not malicious root tampering.
type Receipt struct {
	Format               string    `json:"format"`
	CreatedAt            time.Time `json:"created_at"`
	ArchiveSHA256        string    `json:"archive_sha256"`
	SchemaVersion        *uint64   `json:"schema_version"`
	ReleaseVersion       string    `json:"release_version"`
	ReleaseDigest        string    `json:"release_digest"`
	CredentialKeyVersion uint32    `json:"credential_key_version"`
}

// File is one authenticated logical backup member.
type File struct {
	Name   string `json:"name"`
	Size   uint64 `json:"size"`
	SHA256 string `json:"sha256"`
	Mode   uint32 `json:"mode"`
}

// Manifest binds the database to its exact keyring, release and startup files.
type Manifest struct {
	Format               string    `json:"format"`
	CreatedAt            time.Time `json:"created_at"`
	SchemaVersion        uint64    `json:"schema_version"`
	ReleaseVersion       string    `json:"release_version"`
	ReleaseDigest        string    `json:"release_digest"`
	CredentialKeyVersion uint32    `json:"credential_key_version"`
	PostgreSQLMajor      string    `json:"postgresql_major"`
	TimescaleDBVersion   string    `json:"timescaledb_version"`
	Files                []File    `json:"files"`
}

// CreateOptions names the running store and its main startup configuration.
type CreateOptions struct {
	Platform   *store.Platform
	Database   *sql.DB
	Config     config.Config
	ConfigPath string
	OutputPath string
	Recipient  string
}

type stagedFile struct {
	File
	path string
}

// Create writes an age-encrypted tar archive to a new output path.
func Create(ctx context.Context, options CreateOptions) (_ Manifest, returnErr error) {
	if options.Platform == nil || options.Database == nil || !filepath.IsAbs(options.ConfigPath) || !filepath.IsAbs(options.OutputPath) ||
		filepath.Clean(options.ConfigPath) != options.ConfigPath || filepath.Clean(options.OutputPath) != options.OutputPath {
		return Manifest{}, fmt.Errorf("backup paths must be explicit absolute paths")
	}
	recipient, err := age.ParseX25519Recipient(strings.TrimSpace(options.Recipient))
	if err != nil {
		return Manifest{}, fmt.Errorf("parse age X25519 recipient: %w", err)
	}
	status, err := options.Platform.PlatformStatus(ctx)
	if err != nil {
		return Manifest{}, fmt.Errorf("read platform backup state: %w", err)
	}
	if status.ReleaseVersion == "" || status.ReleaseDigest == "" || status.TakeoverRequired {
		return Manifest{}, fmt.Errorf("platform is not in a backup-safe state")
	}
	if _, err := options.Platform.GetActiveReleaseUpdate(ctx); err == nil {
		return Manifest{}, fmt.Errorf("an active release update blocks external backup")
	} else if !errors.Is(err, store.ErrNotFound) {
		return Manifest{}, fmt.Errorf("read release update state: %w", err)
	}
	installed, err := options.Platform.GetRelease(ctx, status.ReleaseVersion)
	if err != nil {
		return Manifest{}, fmt.Errorf("read installed release: %w", err)
	}
	if installed.Digest != status.ReleaseDigest || installed.Manifest.SchemaVersion != uint64(platformdb.CurrentVersion) {
		return Manifest{}, fmt.Errorf("installed release does not match platform state")
	}
	bundleRoot, err := filepath.Abs(options.Config.Release.BundleRoot)
	if err != nil {
		return Manifest{}, err
	}
	if err := releasepkg.VerifyBundle(bundleRoot, installed.Manifest); err != nil {
		return Manifest{}, fmt.Errorf("verify installed release bundle: %w", err)
	}

	staging, err := os.MkdirTemp(filepath.Dir(options.OutputPath), ".virtoka-backup-")
	if err != nil {
		return Manifest{}, fmt.Errorf("create root-only backup staging: %w", err)
	}
	if err := os.Chmod(staging, 0o700); err != nil {
		_ = os.RemoveAll(staging)
		return Manifest{}, err
	}
	defer func() { returnErr = errors.Join(returnErr, os.RemoveAll(staging)) }()

	databaseConfig, err := database.ResolveConfig(options.Config.Database)
	if err != nil {
		return Manifest{}, err
	}
	databasePath := filepath.Join(staging, "platform.dump")
	if err := database.Dump(ctx, databaseConfig, databasePath); err != nil {
		return Manifest{}, err
	}
	if err := database.CheckDump(ctx, databasePath); err != nil {
		return Manifest{}, err
	}
	files := []stagedFile{{File: File{Name: "database/platform.dump", Mode: 0o600}, path: databasePath}}
	addCopy := func(name, source string, mode uint32) error {
		destination := filepath.Join(staging, strings.ReplaceAll(name, "/", "_"))
		if err := copyRegular(ctx, source, destination, os.FileMode(mode), maximumArchiveFile); err != nil {
			return err
		}
		files = append(files, stagedFile{File: File{Name: name, Mode: mode}, path: destination})
		return nil
	}
	if err := addCopy("config/virtoka.toml", options.ConfigPath, 0o640); err != nil {
		return Manifest{}, err
	}
	if err := addCopy("config/os-images.toml", imagecatalog.ConfigPath(options.ConfigPath), 0o640); err != nil && !errors.Is(err, os.ErrNotExist) {
		return Manifest{}, err
	}
	if err := addCopy("secrets/credential.keyring", options.Config.Database.CredentialKeyPath, 0o640); err != nil {
		return Manifest{}, err
	}
	for _, control := range []struct {
		name string
		path string
		mode uint32
	}{
		{"control/ca.pem", options.Config.Control.CACertPath, 0o644},
		{"control/ca.key", options.Config.Control.CAKeyPath, 0o640},
		{"control/server.pem", options.Config.Control.ServerCertPath, 0o644},
		{"control/server.key", options.Config.Control.ServerKeyPath, 0o640},
	} {
		if err := addCopy(control.name, control.path, control.mode); err != nil {
			return Manifest{}, err
		}
	}
	if options.Config.HTTP.TLSCertPath != "" {
		if err := addCopy("tls/cert.pem", options.Config.HTTP.TLSCertPath, 0o644); err != nil {
			return Manifest{}, err
		}
		if err := addCopy("tls/cert.key", options.Config.HTTP.TLSKeyPath, 0o640); err != nil {
			return Manifest{}, err
		}
	}
	for _, name := range []string{"manifest.json", "manifest.sig"} {
		if err := addCopy("release/"+name, filepath.Join(bundleRoot, name), 0o644); err != nil {
			return Manifest{}, err
		}
	}
	trust, err := options.Platform.GetReleaseTrust(ctx, installed.SigningKeySequence)
	if err != nil {
		return Manifest{}, err
	}
	trustBlock, err := releasepkg.TrustKeyBlock(trust.PublicKey)
	if err != nil {
		return Manifest{}, err
	}
	trustPath := filepath.Join(staging, "release-trust.pem")
	if err := os.WriteFile(trustPath, pem.EncodeToMemory(trustBlock), 0o600); err != nil {
		return Manifest{}, err
	}
	files = append(files, stagedFile{File: File{Name: "release/release-trust.pem", Mode: 0o644}, path: trustPath})
	for _, artifact := range installed.Manifest.Artifacts {
		logical := "release/artifacts/" + artifact.File
		mode := uint32(0o644)
		if artifact.Kind == releasepkg.ArtifactPanelInstaller {
			logical = "release/" + artifact.File
			mode = 0o755
		}
		if err := addCopy(logical, releasepkg.ArtifactPath(bundleRoot, artifact), mode); err != nil {
			return Manifest{}, err
		}
	}
	for index := range files {
		info, err := os.Stat(files[index].path)
		if err != nil || !info.Mode().IsRegular() || info.Size() <= 0 {
			return Manifest{}, fmt.Errorf("backup member %s is invalid", files[index].Name)
		}
		files[index].Size = uint64(info.Size())
		files[index].SHA256, err = fileDigest(ctx, files[index].path, files[index].Size)
		if err != nil {
			return Manifest{}, err
		}
	}
	slices.SortFunc(files, func(left, right stagedFile) int { return strings.Compare(left.Name, right.Name) })
	postgresMajor, timescaleVersion, err := database.Versions(ctx, options.Database)
	if err != nil {
		return Manifest{}, err
	}
	manifest := Manifest{
		Format: Format, CreatedAt: time.Now().UTC(), SchemaVersion: uint64(platformdb.CurrentVersion),
		ReleaseVersion: status.ReleaseVersion, ReleaseDigest: status.ReleaseDigest,
		CredentialKeyVersion: status.CredentialKeyVersion, PostgreSQLMajor: postgresMajor,
		TimescaleDBVersion: timescaleVersion, Files: make([]File, len(files)),
	}
	for index := range files {
		manifest.Files[index] = files[index].File
	}
	manifestRaw, err := canonicalManifest(manifest)
	if err != nil {
		return Manifest{}, err
	}
	if err := writeEncryptedArchive(ctx, options.OutputPath, recipient, manifestRaw, files); err != nil {
		return Manifest{}, err
	}
	archiveDigest, err := fileDigest(ctx, options.OutputPath, fileSize(options.OutputPath))
	if err != nil {
		_ = os.Remove(options.OutputPath)
		return Manifest{}, err
	}
	if err := writeChecksum(options.OutputPath+".sha256", archiveDigest); err != nil {
		_ = os.Remove(options.OutputPath)
		return Manifest{}, err
	}
	receipt := Receipt{
		Format: ReceiptFormat, CreatedAt: manifest.CreatedAt, ArchiveSHA256: archiveDigest,
		SchemaVersion: &manifest.SchemaVersion, ReleaseVersion: manifest.ReleaseVersion,
		ReleaseDigest: manifest.ReleaseDigest, CredentialKeyVersion: manifest.CredentialKeyVersion,
	}
	if err := writeReceipt(options.OutputPath+".receipt.json", receipt); err != nil {
		_ = os.Remove(options.OutputPath)
		_ = os.Remove(options.OutputPath + ".sha256")
		return Manifest{}, err
	}
	return manifest, nil
}

// VerifyReceipt validates the archive checksum and bounded receipt before a
// destructive operator workflow accepts it as the matching recovery point.
func VerifyReceipt(ctx context.Context, archivePath string, status domain.PlatformStatus) error {
	if !filepath.IsAbs(archivePath) || filepath.Clean(archivePath) != archivePath {
		return fmt.Errorf("backup archive path must be explicit and absolute")
	}
	expected, err := readChecksum(archivePath + ".sha256")
	if err != nil {
		return err
	}
	actual, err := fileDigest(ctx, archivePath, fileSize(archivePath))
	if err != nil {
		return err
	}
	if actual != expected {
		return fmt.Errorf("encrypted backup checksum differs")
	}
	raw, err := os.ReadFile(archivePath + ".receipt.json")
	if err != nil || len(raw) == 0 || len(raw) > 16<<10 {
		return fmt.Errorf("backup receipt is unavailable")
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	var receipt Receipt
	if err := decoder.Decode(&receipt); err != nil || decoder.Decode(&struct{}{}) != io.EOF {
		return fmt.Errorf("backup receipt is invalid")
	}
	if receipt.Format != ReceiptFormat || receipt.CreatedAt.IsZero() || receipt.ArchiveSHA256 != actual ||
		receipt.SchemaVersion == nil || *receipt.SchemaVersion != uint64(platformdb.CurrentVersion) ||
		receipt.ReleaseVersion != status.ReleaseVersion || receipt.ReleaseDigest != status.ReleaseDigest ||
		receipt.CredentialKeyVersion != status.CredentialKeyVersion {
		return fmt.Errorf("backup receipt does not match the current control plane")
	}
	return nil
}

func writeReceipt(path string, receipt Receipt) (returnErr error) {
	raw, err := json.Marshal(receipt)
	if err != nil {
		return err
	}
	raw = append(raw, '\n')
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return fmt.Errorf("create backup receipt: %w", err)
	}
	committed := false
	defer func() {
		returnErr = errors.Join(returnErr, file.Close())
		if !committed {
			returnErr = errors.Join(returnErr, os.Remove(path))
		}
	}()
	if _, err := file.Write(raw); err != nil {
		return err
	}
	if err := file.Sync(); err != nil {
		return err
	}
	committed = true
	return nil
}

func fileSize(path string) uint64 {
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > maximumEncrypted {
		return 0
	}
	return uint64(info.Size())
}

func writeChecksum(path, digest string) (returnErr error) {
	if !validDigest(digest) {
		return fmt.Errorf("encrypted backup digest is invalid")
	}
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return fmt.Errorf("create backup checksum: %w", err)
	}
	committed := false
	defer func() {
		returnErr = errors.Join(returnErr, file.Close())
		if !committed {
			returnErr = errors.Join(returnErr, os.Remove(path))
		}
	}()
	if _, err := io.WriteString(file, digest+"\n"); err != nil {
		return err
	}
	if err := file.Sync(); err != nil {
		return err
	}
	committed = true
	return nil
}

func writeEncryptedArchive(ctx context.Context, path string, recipient age.Recipient, manifest []byte, files []stagedFile) (returnErr error) {
	if err := ctx.Err(); err != nil {
		return err
	}
	output, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return fmt.Errorf("create encrypted backup: %w", err)
	}
	committed := false
	defer func() {
		returnErr = errors.Join(returnErr, output.Close())
		if !committed {
			returnErr = errors.Join(returnErr, os.Remove(path))
		}
	}()
	encrypted, err := age.Encrypt(output, recipient)
	if err != nil {
		return err
	}
	archive := tar.NewWriter(encrypted)
	if err := archive.WriteHeader(&tar.Header{Name: manifestName, Mode: 0o600, Size: int64(len(manifest)), Typeflag: tar.TypeReg}); err != nil {
		return errors.Join(err, archive.Close(), encrypted.Close())
	}
	if _, err := archive.Write(manifest); err != nil {
		return errors.Join(err, archive.Close(), encrypted.Close())
	}
	for _, member := range files {
		if err := archive.WriteHeader(&tar.Header{Name: member.Name, Mode: int64(member.Mode), Size: int64(member.Size), Typeflag: tar.TypeReg}); err != nil {
			return errors.Join(err, archive.Close(), encrypted.Close())
		}
		file, err := os.Open(member.path)
		if err != nil {
			return errors.Join(err, archive.Close(), encrypted.Close())
		}
		_, copyErr := contextio.CopyN(ctx, archive, file, int64(member.Size))
		closeErr := file.Close()
		if copyErr != nil || closeErr != nil {
			return errors.Join(copyErr, closeErr, archive.Close(), encrypted.Close())
		}
	}
	if err := archive.Close(); err != nil {
		return errors.Join(err, encrypted.Close())
	}
	if err := encrypted.Close(); err != nil {
		return err
	}
	if err := output.Sync(); err != nil {
		return err
	}
	committed = true
	return nil
}

func canonicalManifest(manifest Manifest) ([]byte, error) {
	if manifest.Format != Format || manifest.CreatedAt.IsZero() ||
		version.Validate(manifest.ReleaseVersion) != nil || !validDigest(manifest.ReleaseDigest) || manifest.CredentialKeyVersion == 0 ||
		manifest.PostgreSQLMajor == "" || manifest.TimescaleDBVersion == "" ||
		len(manifest.Files) < 6 || len(manifest.Files) > 80 {
		return nil, fmt.Errorf("backup manifest identity is invalid")
	}
	if !slices.ContainsFunc(manifest.Files, func(file File) bool { return file.Name == "database/platform.dump" }) {
		return nil, fmt.Errorf("backup manifest has no PostgreSQL dump")
	}
	last := ""
	var total uint64
	for _, file := range manifest.Files {
		if !validMemberName(file.Name) || file.Name <= last || file.Size == 0 || file.Size > maximumMemberSize(file.Name) ||
			!validDigest(file.SHA256) || file.Mode&^0o777 != 0 || file.Mode&0o022 != 0 {
			return nil, fmt.Errorf("backup manifest member is invalid")
		}
		last = file.Name
		if total > maximumArchiveSize-file.Size {
			return nil, fmt.Errorf("backup archive exceeds its size limit")
		}
		total += file.Size
	}
	raw, err := json.Marshal(manifest)
	if err != nil || len(raw) > maximumManifest {
		return nil, fmt.Errorf("backup manifest cannot be encoded")
	}
	return raw, nil
}

func maximumMemberSize(name string) uint64 {
	if name == "database/platform.dump" {
		return maximumDatabaseDump
	}
	return maximumArchiveFile
}

func parseManifest(raw []byte) (Manifest, error) {
	if len(raw) == 0 || len(raw) > maximumManifest {
		return Manifest{}, fmt.Errorf("backup manifest size is invalid")
	}
	decoder := json.NewDecoder(strings.NewReader(string(raw)))
	decoder.DisallowUnknownFields()
	var manifest Manifest
	if err := decoder.Decode(&manifest); err != nil {
		return Manifest{}, fmt.Errorf("decode backup manifest: %w", err)
	}
	canonical, err := canonicalManifest(manifest)
	if err != nil {
		return Manifest{}, err
	}
	if string(canonical) != string(raw) {
		return Manifest{}, fmt.Errorf("backup manifest is not canonical")
	}
	return manifest, nil
}

func copyRegular(ctx context.Context, source, destination string, mode os.FileMode, maximum int64) (returnErr error) {
	fd, err := unix.Open(source, unix.O_RDONLY|unix.O_CLOEXEC|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return fmt.Errorf("open backup source %s: %w", filepath.Base(source), err)
	}
	input := os.NewFile(uintptr(fd), source)
	defer func() { returnErr = errors.Join(returnErr, input.Close()) }()
	info, err := input.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > maximum {
		return fmt.Errorf("backup source %s is not a bounded regular file", filepath.Base(source))
	}
	output, err := os.OpenFile(destination, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
	if err != nil {
		return err
	}
	defer func() { returnErr = errors.Join(returnErr, output.Close()) }()
	written, err := contextio.Copy(ctx, output, io.LimitReader(input, maximum+1))
	if err != nil {
		return fmt.Errorf("copy backup source %s: %w", filepath.Base(source), err)
	}
	if written != info.Size() {
		return fmt.Errorf("copy backup source %s", filepath.Base(source))
	}
	return output.Sync()
}

func fileDigest(ctx context.Context, path string, size uint64) (_ string, returnErr error) {
	file, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer func() { returnErr = errors.Join(returnErr, file.Close()) }()
	hash := sha256.New()
	written, err := contextio.Copy(ctx, hash, io.LimitReader(file, int64(size)+1))
	if err != nil {
		return "", fmt.Errorf("hash backup member: %w", err)
	}
	if uint64(written) != size {
		return "", fmt.Errorf("hash backup member")
	}
	return "sha256:" + hex.EncodeToString(hash.Sum(nil)), nil
}

func validMemberName(name string) bool {
	return name != "" && len(name) <= 255 && filepath.IsLocal(name) && filepath.Clean(name) == name &&
		!strings.ContainsAny(name, "\\\x00\r\n")
}

func validDigest(value string) bool {
	if !strings.HasPrefix(value, "sha256:") || len(value) != len("sha256:")+sha256.Size*2 {
		return false
	}
	_, err := hex.DecodeString(strings.TrimPrefix(value, "sha256:"))
	return err == nil
}
