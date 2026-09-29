package backup

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"filippo.io/age"
	platformdb "github.com/Ithildur/virtoka/db"
	"github.com/Ithildur/virtoka/internal/contextio"
	"github.com/Ithildur/virtoka/internal/controltls"
	"github.com/Ithildur/virtoka/internal/credential"
	"github.com/Ithildur/virtoka/internal/panel/config"
	"github.com/Ithildur/virtoka/internal/panel/database"
	"github.com/Ithildur/virtoka/internal/panel/imagecatalog"
	"github.com/Ithildur/virtoka/internal/panel/store"
	releasepkg "github.com/Ithildur/virtoka/internal/release"
	"golang.org/x/sys/unix"
)

const (
	restoreJournalName       = ".restore-install.json"
	restoreJournalFormat     = "virtoka-restore-install-v2"
	restorePhaseSwitching    = "switching"
	restorePhaseActivated    = "activated"
	productionCredentialPath = "/var/lib/virtoka/credential.keyring"
)

// Destinations is the explicit stopped-service restore target. Production
// callers use the fixed Virtoka layout; tests can use isolated paths.
type Destinations struct {
	ConfigPath           string
	DatabasePasswordPath string
	CredentialPath       string
	ReleaseRoot          string
	TLSCertPath          string
	TLSKeyPath           string
	ControlCACertPath    string
	ControlCAKeyPath     string
	ControlCertPath      string
	ControlKeyPath       string
	RootStagingPath      string
	JournalRootPath      string
	ReplaceExisting      bool
	// RequireInstalledRelease makes Restore prove that the stopped Panel is
	// already running the exact signed release in the backup. Production uses
	// this invariant and leaves the immutable release slot untouched.
	RequireInstalledRelease bool
}

// ProductionDestinations returns the only installed Panel layout.
func ProductionDestinations(replace bool) Destinations {
	return Destinations{
		ConfigPath: "/etc/virtoka/virtoka.toml", DatabasePasswordPath: "/etc/virtoka/database.password",
		CredentialPath: productionCredentialPath, ReleaseRoot: "/opt/virtoka/current/release",
		TLSCertPath: "/etc/virtoka/cert/cert.pem", TLSKeyPath: "/etc/virtoka/cert/cert.key",
		ControlCACertPath: "/etc/virtoka/control/ca.pem", ControlCAKeyPath: "/etc/virtoka/control/ca.key",
		ControlCertPath: "/etc/virtoka/control/server.pem", ControlKeyPath: "/etc/virtoka/control/server.key",
		RootStagingPath: "/var/lib/virtoka", JournalRootPath: "/etc/virtoka",
		ReplaceExisting: replace, RequireInstalledRelease: true,
	}
}

// RestoreOptions identifies one encrypted archive and external identity file.
type RestoreOptions struct {
	ArchivePath       string
	IdentityPath      string
	AdminUser         string
	AdminPasswordFile string
	Destinations      Destinations
}

// Restore validates every encrypted member and the complete database/keyring/
// release contract before replacing stopped-service paths.
func Restore(ctx context.Context, options RestoreOptions) (_ Manifest, returnErr error) {
	if !cleanAbsolute(options.ArchivePath) || !cleanAbsolute(options.IdentityPath) {
		return Manifest{}, fmt.Errorf("restore archive and identity paths must be absolute")
	}
	if err := validateDestinations(options.Destinations); err != nil {
		return Manifest{}, err
	}
	identityRaw, err := readBoundedRegular(options.IdentityPath, 64<<10)
	if err != nil {
		return Manifest{}, err
	}
	identity, err := age.ParseX25519Identity(strings.TrimSpace(string(identityRaw)))
	clear(identityRaw)
	if err != nil {
		return Manifest{}, fmt.Errorf("parse age X25519 identity: %w", err)
	}
	archive, archiveSize, err := openBoundedRegular(options.ArchivePath, maximumEncrypted)
	if err != nil {
		return Manifest{}, fmt.Errorf("open encrypted backup: %w", err)
	}
	defer func() { returnErr = errors.Join(returnErr, archive.Close()) }()
	expectedDigest, err := readChecksum(options.ArchivePath + ".sha256")
	if err != nil {
		return Manifest{}, err
	}
	actualDigest, err := digestReader(ctx, io.NewSectionReader(archive, 0, archiveSize))
	if err != nil {
		return Manifest{}, err
	}
	if actualDigest != expectedDigest {
		return Manifest{}, fmt.Errorf("encrypted backup checksum differs")
	}
	journal, err := readRestoreJournal(options.Destinations)
	if err != nil {
		return Manifest{}, err
	}
	if journal.Format != "" && journal.ArchiveDigest != actualDigest {
		return Manifest{}, fmt.Errorf("unfinished restore requires the original backup archive")
	}
	if _, err := archive.Seek(0, io.SeekStart); err != nil {
		return Manifest{}, fmt.Errorf("rewind encrypted backup: %w", err)
	}
	decrypted, err := age.Decrypt(archive, identity)
	if err != nil {
		return Manifest{}, fmt.Errorf("decrypt backup: %w", err)
	}
	staging, err := os.MkdirTemp(options.Destinations.RootStagingPath, ".restore-extract-")
	if err != nil {
		return Manifest{}, fmt.Errorf("create restore staging: %w", err)
	}
	if err := os.Chmod(staging, 0o700); err != nil {
		_ = os.RemoveAll(staging)
		return Manifest{}, err
	}
	defer func() { returnErr = errors.Join(returnErr, os.RemoveAll(staging)) }()

	manifest, err := extractArchive(ctx, decrypted, staging)
	if err != nil {
		return Manifest{}, err
	}
	databaseRestore, err := validateRestoredState(ctx, staging, manifest, options, actualDigest, journal)
	if err != nil {
		return Manifest{}, err
	}
	if journal.Format == "" {
		journal, err = prepareRestoredState(ctx, staging, manifest, options.Destinations, actualDigest)
		if err != nil {
			return Manifest{}, err
		}
	}
	if !databaseRestore.activated {
		if err := database.ActivateRestoreDatabase(ctx, databaseRestore.admin, databaseRestore.names); err != nil {
			return Manifest{}, err
		}
	}
	// The journal owns the database and file switch together. Once the
	// database is activated, retries finish the same archive only forward.
	journal, err = activateRestoredState(options.Destinations, journal)
	if err != nil {
		return Manifest{}, fmt.Errorf("complete activated restore with the original archive: %w", err)
	}
	if err := cleanupRestoreTargets(journal); err != nil {
		return Manifest{}, fmt.Errorf("clean up committed restore: %w", err)
	}
	if err := database.DropDatabase(ctx, databaseRestore.admin, databaseRestore.names.Previous); err != nil {
		return Manifest{}, fmt.Errorf("remove previous production database: %w", err)
	}
	if err := removeRestoreJournal(options.Destinations.JournalRootPath); err != nil {
		return Manifest{}, err
	}
	return manifest, nil
}

// CheckNoPendingInstall rejects Panel startup while a stopped-service restore
// is between durable filesystem phases. Only the explicit restore command may
// recover that transaction.
func CheckNoPendingInstall(root string) error {
	if !cleanAbsolute(root) {
		return fmt.Errorf("restore staging root must be a clean absolute path")
	}
	_, err := os.Lstat(filepath.Join(root, restoreJournalName))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("inspect restore install journal: %w", err)
	}
	return fmt.Errorf("an interrupted restore install requires the explicit restore command")
}

func readChecksum(path string) (string, error) {
	raw, err := readBoundedRegular(path, 256)
	if err != nil {
		return "", fmt.Errorf("read encrypted backup checksum: %w", err)
	}
	digest := strings.TrimSpace(string(raw))
	if !validDigest(digest) || string(raw) != digest+"\n" {
		return "", fmt.Errorf("encrypted backup checksum is invalid")
	}
	return digest, nil
}

func digestReader(ctx context.Context, reader io.Reader) (string, error) {
	hash := sha256.New()
	if _, err := contextio.Copy(ctx, hash, reader); err != nil {
		return "", err
	}
	return "sha256:" + hex.EncodeToString(hash.Sum(nil)), nil
}

func openBoundedRegular(path string, maximum int64) (_ *os.File, _ int64, returnErr error) {
	fd, err := unix.Open(path, unix.O_RDONLY|unix.O_CLOEXEC|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return nil, 0, err
	}
	file := os.NewFile(uintptr(fd), path)
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > maximum {
		return nil, 0, errors.Join(fmt.Errorf("encrypted backup is not a bounded regular file"), file.Close())
	}
	return file, info.Size(), nil
}

func extractArchive(ctx context.Context, source io.Reader, root string) (Manifest, error) {
	if err := ctx.Err(); err != nil {
		return Manifest{}, err
	}
	archive := tar.NewReader(source)
	header, err := archive.Next()
	if err != nil || header.Name != manifestName || header.Typeflag != tar.TypeReg ||
		header.Size <= 0 || header.Size > maximumManifest {
		return Manifest{}, fmt.Errorf("backup manifest entry is invalid")
	}
	manifestRaw, err := io.ReadAll(io.LimitReader(archive, maximumManifest+1))
	if err != nil || int64(len(manifestRaw)) != header.Size {
		return Manifest{}, fmt.Errorf("read backup manifest")
	}
	manifest, err := parseManifest(manifestRaw)
	if err != nil {
		return Manifest{}, err
	}
	for _, expected := range manifest.Files {
		if err := ctx.Err(); err != nil {
			return Manifest{}, err
		}
		header, err := archive.Next()
		if err != nil || header.Name != expected.Name || header.Typeflag != tar.TypeReg ||
			uint64(header.Size) != expected.Size || uint32(header.Mode) != expected.Mode {
			return Manifest{}, fmt.Errorf("backup member %s does not match its manifest", expected.Name)
		}
		path := filepath.Join(root, filepath.FromSlash(expected.Name))
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			return Manifest{}, err
		}
		output, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, os.FileMode(expected.Mode))
		if err != nil {
			return Manifest{}, err
		}
		hash := sha256.New()
		_, copyErr := contextio.CopyN(ctx, io.MultiWriter(output, hash), archive, int64(expected.Size))
		var syncErr error
		if copyErr == nil {
			syncErr = output.Sync()
		}
		closeErr := output.Close()
		actualDigest := "sha256:" + hex.EncodeToString(hash.Sum(nil))
		if copyErr != nil || syncErr != nil || closeErr != nil || actualDigest != expected.SHA256 {
			return Manifest{}, errors.Join(fmt.Errorf("backup member %s failed authentication", expected.Name), copyErr, syncErr, closeErr)
		}
	}
	if header, err := archive.Next(); err != io.EOF || header != nil {
		return Manifest{}, fmt.Errorf("backup archive contains undeclared trailing members")
	}
	return manifest, nil
}

type restoredDatabase struct {
	admin     database.Config
	names     database.RestoreDatabases
	activated bool
}

func validateRestoredState(ctx context.Context, root string, manifest Manifest, options RestoreOptions,
	archiveDigest string, journal restoreInstallJournal) (_ restoredDatabase, returnErr error) {
	destinations := options.Destinations
	if manifest.SchemaVersion != uint64(platformdb.CurrentVersion) {
		return restoredDatabase{}, fmt.Errorf("backup schema is not supported by this binary")
	}
	configPath := filepath.Join(root, "config", "virtoka.toml")
	cfg, err := config.Load(configPath)
	if err != nil {
		return restoredDatabase{}, fmt.Errorf("validate restored config: %w", err)
	}
	if _, err := imagecatalog.LoadConfig(imagecatalog.ConfigPath(configPath)); err != nil {
		return restoredDatabase{}, fmt.Errorf("validate restored OS image config: %w", err)
	}
	if cfg.Database.PasswordFile != destinations.DatabasePasswordPath || cfg.Database.CredentialKeyPath != destinations.CredentialPath ||
		cfg.Release.BundleRoot != destinations.ReleaseRoot || cfg.Control.CACertPath != destinations.ControlCACertPath ||
		cfg.Control.CAKeyPath != destinations.ControlCAKeyPath || cfg.Control.ServerCertPath != destinations.ControlCertPath ||
		cfg.Control.ServerKeyPath != destinations.ControlKeyPath {
		return restoredDatabase{}, fmt.Errorf("backup config does not match the explicit restore layout")
	}
	controlFiles := controltls.Files{
		CACertificate:     filepath.Join(root, "control", "ca.pem"),
		CAKey:             filepath.Join(root, "control", "ca.key"),
		ServerCertificate: filepath.Join(root, "control", "server.pem"),
		ServerKey:         filepath.Join(root, "control", "server.key"),
	}
	if _, err := controltls.LoadAuthority(controlFiles.CACertificate, controlFiles.CAKey); err != nil {
		return restoredDatabase{}, fmt.Errorf("backup Node control CA is invalid: %w", err)
	}
	if _, err := controltls.RenewServerCertificate(controlFiles, cfg.Control.ServerName, 30*24*time.Hour); err != nil {
		return restoredDatabase{}, fmt.Errorf("renew restored Node control server identity: %w", err)
	}
	if _, err := controltls.ServerConfig(controlFiles, cfg.Control.ServerName); err != nil {
		return restoredDatabase{}, fmt.Errorf("backup Node control server identity is invalid: %w", err)
	}
	hasTLS := memberExists(manifest, "tls/cert.pem")
	if hasTLS != (cfg.HTTP.TLSCertPath != "") || hasTLS &&
		(cfg.HTTP.TLSCertPath != destinations.TLSCertPath || cfg.HTTP.TLSKeyPath != destinations.TLSKeyPath ||
			!memberExists(manifest, "tls/cert.key")) {
		return restoredDatabase{}, fmt.Errorf("backup TLS files do not match its config")
	}
	credentialPath := filepath.Join(root, "secrets", "credential.keyring")
	keyring, err := credential.LoadKeyring(credentialPath)
	if err != nil {
		return restoredDatabase{}, fmt.Errorf("open restored credential keyring: %w", err)
	}
	if !cleanAbsolute(options.AdminPasswordFile) || options.AdminUser == "" {
		return restoredDatabase{}, fmt.Errorf("restore requires an explicit PostgreSQL administrative credential file")
	}
	adminPassword, err := database.ReadPassword(options.AdminPasswordFile)
	if err != nil {
		return restoredDatabase{}, err
	}
	runtimeConfig, err := database.ResolveConfig(cfg.Database)
	if err != nil {
		return restoredDatabase{}, err
	}
	adminConfig := runtimeConfig
	adminConfig.Name, adminConfig.User, adminConfig.Password = "postgres", options.AdminUser, adminPassword
	names := restoreDatabaseNames(cfg.Database.Name, archiveDigest)
	target, staged, previous, err := database.RestoreDatabaseState(ctx, adminConfig, names)
	if err != nil {
		return restoredDatabase{}, err
	}
	if previous && journal.Format == "" {
		return restoredDatabase{}, fmt.Errorf("activated restore database has no archive journal")
	}
	if !target {
		if err := database.RecoverRestoreDatabase(ctx, adminConfig, names); err != nil {
			return restoredDatabase{}, err
		}
		target, staged, previous, err = database.RestoreDatabaseState(ctx, adminConfig, names)
		if err != nil {
			return restoredDatabase{}, err
		}
	}
	if staged && !previous {
		if err := database.DropDatabase(ctx, adminConfig, names.Staged); err != nil {
			return restoredDatabase{}, err
		}
		staged = false
	}
	activated := target && !staged && (previous || journal.Phase == restorePhaseActivated)
	if activated && journal.Format == "" {
		return restoredDatabase{}, fmt.Errorf("activated restore database has no archive journal")
	}
	if !target || previous && !activated {
		return restoredDatabase{}, fmt.Errorf("restore database names are in an inconsistent state")
	}
	productionPool, err := database.Open(ctx, runtimeConfig, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		return restoredDatabase{}, err
	}
	postgresMajor, timescaleVersion, versionErr := database.Versions(ctx, productionPool.SQL())
	closeErr := productionPool.Close()
	if versionErr != nil || closeErr != nil {
		return restoredDatabase{}, errors.Join(versionErr, closeErr)
	}
	if postgresMajor != manifest.PostgreSQLMajor || timescaleVersion != manifest.TimescaleDBVersion {
		return restoredDatabase{}, fmt.Errorf("backup requires PostgreSQL %s and TimescaleDB %s; target has PostgreSQL %s and TimescaleDB %s",
			manifest.PostgreSQLMajor, manifest.TimescaleDBVersion, postgresMajor, timescaleVersion)
	}
	validationConfig := runtimeConfig
	createdStaging := false
	defer func() {
		if returnErr != nil && createdStaging {
			cleanupContext, cancelCleanup := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Minute)
			defer cancelCleanup()
			returnErr = errors.Join(returnErr, database.DropDatabase(cleanupContext, adminConfig, names.Staged))
		}
	}()
	if !activated {
		if err := database.CreateRestoreDatabase(ctx, adminConfig, runtimeConfig.User, names.Staged); err != nil {
			return restoredDatabase{}, err
		}
		createdStaging = true
		staged = true
		validationConfig.Name = names.Staged
		validationAdmin := adminConfig
		validationAdmin.Name = names.Staged
		if err := database.RestoreDump(ctx, validationConfig, validationAdmin, filepath.Join(root, "database", "platform.dump")); err != nil {
			return restoredDatabase{}, err
		}
	}
	validationPool, err := database.Open(ctx, validationConfig, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		return restoredDatabase{}, err
	}
	defer func() { returnErr = errors.Join(returnErr, validationPool.Close()) }()
	if err := database.RequireCurrent(ctx, validationPool.SQL()); err != nil {
		return restoredDatabase{}, err
	}
	platform, err := store.OpenPlatformTool(ctx, validationPool.ORM(), keyring)
	if err != nil {
		return restoredDatabase{}, fmt.Errorf("open restored platform database: %w", err)
	}
	status, err := platform.PlatformStatus(ctx)
	if err != nil {
		return restoredDatabase{}, fmt.Errorf("read restored platform status: %w", err)
	}
	if status.ReleaseVersion != manifest.ReleaseVersion || status.ReleaseDigest != manifest.ReleaseDigest ||
		status.CredentialKeyVersion != manifest.CredentialKeyVersion || !keyring.HasVersion(status.CredentialKeyVersion) {
		return restoredDatabase{}, fmt.Errorf("backup database, release and credential keyring do not match: release=%s/%s digest_match=%t key_version=%d/%d key_present=%t",
			status.ReleaseVersion, manifest.ReleaseVersion, status.ReleaseDigest == manifest.ReleaseDigest,
			status.CredentialKeyVersion, manifest.CredentialKeyVersion, keyring.HasVersion(status.CredentialKeyVersion))
	}
	if _, err := platform.GetActiveReleaseUpdate(ctx); err == nil {
		return restoredDatabase{}, fmt.Errorf("backup contains an active release updater")
	} else if !errors.Is(err, store.ErrNotFound) {
		return restoredDatabase{}, err
	}
	installed, err := platform.GetRelease(ctx, status.ReleaseVersion)
	if err != nil {
		return restoredDatabase{}, fmt.Errorf("read backup release record: %w", err)
	}
	if installed.Digest != status.ReleaseDigest || installed.Manifest.SchemaVersion != manifest.SchemaVersion {
		return restoredDatabase{}, fmt.Errorf("backup release record is invalid")
	}
	trustChain, err := platform.ListReleaseTrust(ctx)
	if err != nil {
		return restoredDatabase{}, err
	}
	var signingKey []byte
	for _, record := range trustChain {
		if record.Sequence == installed.SigningKeySequence {
			signingKey = record.PublicKey
			break
		}
	}
	verified, err := releasepkg.VerifySigned(installed.Canonical, installed.Signature,
		signingKey, installed.SigningKeySequence)
	if err != nil || verified.Digest != installed.Digest {
		return restoredDatabase{}, fmt.Errorf("backup release signature is invalid")
	}
	releaseRoot := filepath.Join(root, "release")
	if err := releasepkg.VerifyBundle(releaseRoot, installed.Manifest); err != nil {
		return restoredDatabase{}, fmt.Errorf("verify restored release bundle: %w", err)
	}
	trustRaw, err := readBoundedRegular(filepath.Join(releaseRoot, "release-trust.pem"), 16<<10)
	if err != nil {
		return restoredDatabase{}, err
	}
	trustKey, err := releasepkg.ParseTrustKeyPEM(trustRaw)
	if err != nil {
		return restoredDatabase{}, err
	}
	if !bytes.Equal(signingKey, trustKey) {
		return restoredDatabase{}, fmt.Errorf("backup release trust export does not match its release signing key")
	}
	if destinations.RequireInstalledRelease {
		currentManifest, err := readBoundedRegular(filepath.Join(destinations.ReleaseRoot, "manifest.json"), releasepkg.MaximumManifestSize)
		if err != nil || !bytes.Equal(currentManifest, installed.Canonical) || releasepkg.Digest(currentManifest) != manifest.ReleaseDigest {
			return restoredDatabase{}, fmt.Errorf("installed Panel release does not match the backup")
		}
		currentSignature, err := readBoundedRegular(filepath.Join(destinations.ReleaseRoot, "manifest.sig"), 1024)
		if err != nil || !bytes.Equal(currentSignature, installed.Signature) ||
			releasepkg.VerifyBundle(destinations.ReleaseRoot, installed.Manifest) != nil {
			return restoredDatabase{}, fmt.Errorf("installed Panel release is incomplete or differs from the backup")
		}
		currentTrust, err := readBoundedRegular(filepath.Join(destinations.ReleaseRoot, "release-trust.pem"), 16<<10)
		if err != nil || !bytes.Equal(currentTrust, trustRaw) {
			return restoredDatabase{}, fmt.Errorf("installed release trust differs from the backup")
		}
	}
	if !status.TakeoverRequired {
		if _, err := platform.BeginRestoreTakeover(ctx); err != nil {
			return restoredDatabase{}, err
		}
	} else if status.RestoreEpoch == 0 {
		return restoredDatabase{}, fmt.Errorf("restored database has an invalid takeover state")
	}
	return restoredDatabase{admin: adminConfig, names: names, activated: activated}, nil
}

func restoreDatabaseNames(target, digest string) database.RestoreDatabases {
	base := target[:min(len(target), 63-len("_restore_")-12)]
	suffix := strings.TrimPrefix(digest, "sha256:")[:12]
	return database.RestoreDatabases{Target: target, Staged: base + "_restore_" + suffix, Previous: base + "_before_" + suffix}
}

type restoreTarget struct {
	source string
	path   string
	mode   os.FileMode
	dir    bool
}

type restoreInstallItem struct {
	Target      string `json:"target"`
	Candidate   string `json:"candidate,omitempty"`
	Previous    string `json:"previous"`
	HadPrevious bool   `json:"had_previous"`
}

type restoreInstallJournal struct {
	Format        string               `json:"format"`
	TransactionID string               `json:"transaction_id"`
	ArchiveDigest string               `json:"archive_digest"`
	Phase         string               `json:"phase"`
	Items         []restoreInstallItem `json:"items"`
}

func prepareRestoredState(ctx context.Context, root string, manifest Manifest, destinations Destinations, archiveDigest string) (restoreInstallJournal, error) {
	targets := []restoreTarget{
		{filepath.Join(root, "config", "virtoka.toml"), destinations.ConfigPath, 0o640, false},
		{filepath.Join(root, "secrets", "credential.keyring"), destinations.CredentialPath, 0o640, false},
		{filepath.Join(root, "control", "ca.pem"), destinations.ControlCACertPath, 0o644, false},
		{filepath.Join(root, "control", "ca.key"), destinations.ControlCAKeyPath, 0o640, false},
		{filepath.Join(root, "control", "server.pem"), destinations.ControlCertPath, 0o644, false},
		{filepath.Join(root, "control", "server.key"), destinations.ControlKeyPath, 0o640, false},
	}
	if !destinations.RequireInstalledRelease {
		targets = append([]restoreTarget{{filepath.Join(root, "release"), destinations.ReleaseRoot, 0o755, true}}, targets...)
	}
	imageConfigSource := ""
	if memberExists(manifest, "config/os-images.toml") {
		imageConfigSource = filepath.Join(root, "config", "os-images.toml")
	}
	// Absence disables catalog synchronization and is part of the snapshot.
	targets = append(targets, restoreTarget{imageConfigSource,
		imagecatalog.ConfigPath(destinations.ConfigPath), 0o640, false})
	if memberExists(manifest, "tls/cert.pem") {
		targets = append(targets,
			restoreTarget{filepath.Join(root, "tls", "cert.pem"), destinations.TLSCertPath, 0o644, false},
			restoreTarget{filepath.Join(root, "tls", "cert.key"), destinations.TLSKeyPath, 0o640, false},
		)
	}
	if !validDigest(archiveDigest) {
		return restoreInstallJournal{}, fmt.Errorf("restore archive digest is invalid")
	}
	transactionID := strings.TrimPrefix(archiveDigest, "sha256:")[:16]
	journal := restoreInstallJournal{
		Format: restoreJournalFormat, TransactionID: transactionID, ArchiveDigest: archiveDigest,
		Phase: restorePhaseSwitching, Items: make([]restoreInstallItem, 0, len(targets)+2),
	}
	cleanupCandidates := func() {
		for _, item := range journal.Items {
			if item.Candidate != "" {
				_ = os.RemoveAll(item.Candidate)
			}
		}
	}
	for _, target := range targets {
		if err := os.MkdirAll(filepath.Dir(target.path), 0o750); err != nil {
			cleanupCandidates()
			return restoreInstallJournal{}, err
		}
		candidate := filepath.Join(filepath.Dir(target.path), "."+filepath.Base(target.path)+".restore-"+transactionID)
		previous := filepath.Join(filepath.Dir(target.path), "."+filepath.Base(target.path)+".previous-"+transactionID)
		// Without a published journal no target was switched. A candidate
		// left by an interrupted copy belongs to this exact archive.
		if err := os.RemoveAll(candidate); err != nil {
			cleanupCandidates()
			return restoreInstallJournal{}, err
		}
		if _, err := os.Lstat(previous); !errors.Is(err, os.ErrNotExist) {
			cleanupCandidates()
			return restoreInstallJournal{}, fmt.Errorf("restore rollback path is not empty")
		}
		if target.source == "" {
			candidate = ""
		} else if target.dir {
			if err := copyTree(ctx, target.source, candidate); err != nil {
				_ = os.RemoveAll(candidate)
				cleanupCandidates()
				return restoreInstallJournal{}, err
			}
		} else if err := copyRegular(ctx, target.source, candidate, target.mode, maximumArchiveFile); err != nil {
			_ = os.RemoveAll(candidate)
			cleanupCandidates()
			return restoreInstallJournal{}, err
		}
		journal.Items = append(journal.Items, restoreInstallItem{
			Target: target.path, Candidate: candidate, Previous: previous,
		})
		if candidate != "" {
			if err := inheritParentOwnership(candidate, target.dir); err != nil {
				cleanupCandidates()
				return restoreInstallJournal{}, err
			}
		}
		_, statErr := os.Lstat(target.path)
		hadPrevious := statErr == nil
		if statErr != nil && !errors.Is(statErr, os.ErrNotExist) {
			cleanupCandidates()
			return restoreInstallJournal{}, statErr
		}
		if hadPrevious && !destinations.ReplaceExisting {
			cleanupCandidates()
			return restoreInstallJournal{}, fmt.Errorf("restore target %s already exists", target.path)
		}
		journal.Items[len(journal.Items)-1].HadPrevious = hadPrevious
	}
	if err := syncRestoreDirectories(journal.Items); err != nil {
		cleanupCandidates()
		return restoreInstallJournal{}, err
	}
	if err := writeRestoreJournal(destinations.JournalRootPath, journal); err != nil {
		// A failed directory sync can leave a published journal. Its
		// candidates remain owned by recovery, even when publication failed.
		return restoreInstallJournal{}, err
	}
	return journal, nil
}

func activateRestoredState(destinations Destinations, journal restoreInstallJournal) (restoreInstallJournal, error) {
	if err := validateRestoreJournal(destinations, journal); err != nil {
		return journal, err
	}
	if journal.Phase == restorePhaseActivated {
		return journal, nil
	}
	for _, item := range journal.Items {
		if item.Candidate != "" {
			if _, err := os.Lstat(item.Candidate); errors.Is(err, os.ErrNotExist) {
				if _, err := os.Lstat(item.Target); err != nil {
					return journal, fmt.Errorf("restored target and candidate are unavailable: %w", err)
				}
				continue
			} else if err != nil {
				return journal, err
			}
		}
		if item.HadPrevious {
			if _, err := os.Lstat(item.Previous); errors.Is(err, os.ErrNotExist) {
				if err := os.Rename(item.Target, item.Previous); err != nil {
					return journal, fmt.Errorf("stage previous restore target: %w", err)
				}
			} else if err != nil {
				return journal, err
			} else if _, err := os.Lstat(item.Target); !errors.Is(err, os.ErrNotExist) {
				return journal, fmt.Errorf("restore target and previous both exist before activation")
			}
		}
		if item.Candidate == "" {
			if _, err := os.Lstat(item.Target); !errors.Is(err, os.ErrNotExist) {
				return journal, errors.Join(fmt.Errorf("absent restore target %s still exists or cannot be inspected", item.Target), err)
			}
		} else if err := os.Rename(item.Candidate, item.Target); err != nil {
			return journal, fmt.Errorf("activate restored target: %w", err)
		}
	}
	if err := syncRestoreDirectories(journal.Items); err != nil {
		return journal, err
	}
	journal.Phase = restorePhaseActivated
	if err := writeRestoreJournal(destinations.JournalRootPath, journal); err != nil {
		return journal, err
	}
	return journal, nil
}

func readRestoreJournal(destinations Destinations) (restoreInstallJournal, error) {
	if err := validateDestinations(destinations); err != nil {
		return restoreInstallJournal{}, err
	}
	path := filepath.Join(destinations.JournalRootPath, restoreJournalName)
	raw, err := readBoundedRegular(path, 64<<10)
	if errors.Is(err, os.ErrNotExist) {
		return restoreInstallJournal{}, nil
	}
	if err != nil {
		return restoreInstallJournal{}, fmt.Errorf("read restore install journal: %w", err)
	}
	decoder := json.NewDecoder(strings.NewReader(string(raw)))
	decoder.DisallowUnknownFields()
	var journal restoreInstallJournal
	if err := decoder.Decode(&journal); err != nil || decoder.Decode(&struct{}{}) != io.EOF {
		return restoreInstallJournal{}, fmt.Errorf("restore install journal is invalid")
	}
	if err := validateRestoreJournal(destinations, journal); err != nil {
		return restoreInstallJournal{}, err
	}
	return journal, nil
}

func cleanupRestoreTargets(journal restoreInstallJournal) error {
	for _, item := range journal.Items {
		_, err := os.Lstat(item.Target)
		if item.Candidate == "" {
			if !errors.Is(err, os.ErrNotExist) {
				return errors.Join(fmt.Errorf("absent restore target %s still exists or cannot be inspected", item.Target), err)
			}
		} else if err != nil {
			return fmt.Errorf("activated restore target %s is unavailable: %w", item.Target, err)
		}
		if item.Candidate != "" {
			if err := os.RemoveAll(item.Candidate); err != nil {
				return err
			}
		}
		if item.HadPrevious {
			if err := os.RemoveAll(item.Previous); err != nil {
				return fmt.Errorf("remove replaced restore target: %w", err)
			}
		}
	}
	return syncRestoreDirectories(journal.Items)
}

func removeRestoreJournal(root string) error {
	journalPath := filepath.Join(root, restoreJournalName)
	if err := os.Remove(journalPath); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return syncDirectory(root)
}

func validateRestoreJournal(destinations Destinations, journal restoreInstallJournal) error {
	if journal.Format != restoreJournalFormat ||
		(journal.Phase != restorePhaseSwitching && journal.Phase != restorePhaseActivated) {
		return fmt.Errorf("restore install journal contract is invalid")
	}
	if !validDigest(journal.ArchiveDigest) ||
		journal.TransactionID != strings.TrimPrefix(journal.ArchiveDigest, "sha256:")[:16] {
		return fmt.Errorf("restore install journal archive identity is invalid")
	}
	allowed := map[string]bool{
		destinations.ConfigPath:                          true,
		imagecatalog.ConfigPath(destinations.ConfigPath): true,
		destinations.CredentialPath:                      true,
		destinations.TLSCertPath:                         true, destinations.TLSKeyPath: true,
		destinations.ControlCACertPath: true, destinations.ControlCAKeyPath: true,
		destinations.ControlCertPath: true, destinations.ControlKeyPath: true,
	}
	if !destinations.RequireInstalledRelease {
		allowed[destinations.ReleaseRoot] = true
	}
	seen := make(map[string]struct{}, len(journal.Items))
	for _, item := range journal.Items {
		_, ok := allowed[item.Target]
		if !ok || !cleanAbsolute(item.Target) {
			return fmt.Errorf("restore install journal target is invalid")
		}
		if _, duplicate := seen[item.Target]; duplicate {
			return fmt.Errorf("restore install journal target is duplicated")
		}
		seen[item.Target] = struct{}{}
		expectedPrevious := filepath.Join(filepath.Dir(item.Target), "."+filepath.Base(item.Target)+".previous-"+journal.TransactionID)
		expectedCandidate := filepath.Join(filepath.Dir(item.Target), "."+filepath.Base(item.Target)+".restore-"+journal.TransactionID)
		if item.Target == imagecatalog.ConfigPath(destinations.ConfigPath) && item.Candidate == "" {
			expectedCandidate = ""
		}
		if item.Previous != expectedPrevious || item.Candidate != expectedCandidate {
			return fmt.Errorf("restore install journal paths are invalid")
		}
	}
	requiredTargets := []string{
		destinations.ConfigPath, imagecatalog.ConfigPath(destinations.ConfigPath), destinations.CredentialPath,
		destinations.ControlCACertPath, destinations.ControlCAKeyPath,
		destinations.ControlCertPath, destinations.ControlKeyPath,
	}
	if !destinations.RequireInstalledRelease {
		requiredTargets = append(requiredTargets, destinations.ReleaseRoot)
	}
	for _, required := range requiredTargets {
		if _, exists := seen[required]; !exists {
			return fmt.Errorf("restore install journal is incomplete")
		}
	}
	_, hasCert := seen[destinations.TLSCertPath]
	_, hasKey := seen[destinations.TLSKeyPath]
	if hasCert != hasKey {
		return fmt.Errorf("restore install journal TLS targets are incomplete")
	}
	return nil
}

func writeRestoreJournal(root string, journal restoreInstallJournal) (returnErr error) {
	if err := os.MkdirAll(root, 0o750); err != nil {
		return err
	}
	raw, err := json.Marshal(journal)
	if err != nil {
		return err
	}
	raw = append(raw, '\n')
	file, err := os.CreateTemp(root, ".restore-install-*.tmp")
	if err != nil {
		return fmt.Errorf("create restore install journal: %w", err)
	}
	temporary := file.Name()
	closed := false
	defer func() {
		if !closed {
			returnErr = errors.Join(returnErr, file.Close())
		}
		if returnErr != nil {
			_ = os.Remove(temporary)
		}
	}()
	if err := file.Chmod(0o600); err != nil {
		return err
	}
	if _, err := file.Write(raw); err != nil {
		return err
	}
	if err := file.Sync(); err != nil {
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	closed = true
	if err := os.Rename(temporary, filepath.Join(root, restoreJournalName)); err != nil {
		return err
	}
	return syncDirectory(root)
}

func syncRestoreDirectories(items []restoreInstallItem) error {
	seen := make(map[string]struct{}, len(items))
	for _, item := range items {
		directory := filepath.Dir(item.Target)
		if _, exists := seen[directory]; exists {
			continue
		}
		seen[directory] = struct{}{}
		if err := syncDirectory(directory); err != nil {
			return err
		}
	}
	return nil
}

// inheritParentOwnership applies the installed layout's ownership contract to
// a staged target. Empty-machine restore creates the service directories first;
// replacement restore therefore has one authoritative owner at the target's
// parent instead of trusting uid/gid values from an untrusted archive.
func inheritParentOwnership(path string, recursive bool) error {
	parent, err := os.Stat(filepath.Dir(path))
	if err != nil {
		return fmt.Errorf("inspect restore target parent: %w", err)
	}
	stat, ok := parent.Sys().(*syscall.Stat_t)
	if !ok {
		return fmt.Errorf("restore target parent ownership is unavailable")
	}
	apply := func(target string) error {
		if err := os.Chown(target, int(stat.Uid), int(stat.Gid)); err != nil {
			return fmt.Errorf("set restored target ownership: %w", err)
		}
		return nil
	}
	if !recursive {
		return apply(path)
	}
	return filepath.WalkDir(path, func(target string, _ os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		return apply(target)
	})
}

func copyTree(ctx context.Context, source, destination string) error {
	info, err := os.Lstat(source)
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("restore source tree is invalid")
	}
	if err := os.Mkdir(destination, 0o755); err != nil {
		return err
	}
	return filepath.WalkDir(source, func(path string, entry os.DirEntry, walkErr error) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if walkErr != nil {
			return walkErr
		}
		if path == source {
			return nil
		}
		relative, err := filepath.Rel(source, path)
		if err != nil || !filepath.IsLocal(relative) {
			return fmt.Errorf("restore tree path is invalid")
		}
		target := filepath.Join(destination, relative)
		info, err := entry.Info()
		if err != nil || info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("restore tree contains an unsupported entry")
		}
		if entry.IsDir() {
			return os.Mkdir(target, 0o755)
		}
		if !info.Mode().IsRegular() {
			return fmt.Errorf("restore tree contains a non-regular file")
		}
		return copyRegular(ctx, path, target, info.Mode().Perm()&^0o022, maximumArchiveFile)
	})
}

func validateDestinations(destination Destinations) error {
	paths := []string{destination.ConfigPath, destination.DatabasePasswordPath, destination.CredentialPath,
		imagecatalog.ConfigPath(destination.ConfigPath),
		destination.ReleaseRoot, destination.TLSCertPath, destination.TLSKeyPath,
		destination.ControlCACertPath, destination.ControlCAKeyPath,
		destination.ControlCertPath, destination.ControlKeyPath,
		destination.RootStagingPath, destination.JournalRootPath}
	seen := make(map[string]struct{}, len(paths))
	for _, path := range paths {
		if !cleanAbsolute(path) {
			return fmt.Errorf("restore destinations must be clean absolute paths")
		}
		if _, exists := seen[path]; exists {
			return fmt.Errorf("restore destinations must be distinct")
		}
		seen[path] = struct{}{}
	}
	return nil
}

func cleanAbsolute(path string) bool {
	return filepath.IsAbs(path) && filepath.Clean(path) == path && path != "/" &&
		!strings.ContainsAny(path, "\x00\r\n")
}

func memberExists(manifest Manifest, name string) bool {
	for _, file := range manifest.Files {
		if file.Name == name {
			return true
		}
	}
	return false
}

func readBoundedRegular(path string, maximum int64) (_ []byte, returnErr error) {
	fd, err := unix.Open(path, unix.O_RDONLY|unix.O_CLOEXEC|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	file := os.NewFile(uintptr(fd), path)
	defer func() { returnErr = errors.Join(returnErr, file.Close()) }()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > maximum {
		return nil, fmt.Errorf("%s is not a bounded regular file", filepath.Base(path))
	}
	raw, err := io.ReadAll(io.LimitReader(file, maximum+1))
	if err != nil || int64(len(raw)) != info.Size() {
		return nil, fmt.Errorf("read %s", filepath.Base(path))
	}
	return raw, nil
}

func syncDirectory(path string) error {
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	err = file.Sync()
	return errors.Join(err, file.Close())
}
