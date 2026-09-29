package panel

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"path/filepath"
	"strings"

	platformdb "github.com/Ithildur/virtoka/db"
	"github.com/Ithildur/virtoka/internal/controltls"
	"github.com/Ithildur/virtoka/internal/credential"
	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/panel/config"
	"github.com/Ithildur/virtoka/internal/panel/database"
	"github.com/Ithildur/virtoka/internal/panel/security"
	"github.com/Ithildur/virtoka/internal/panel/store"
	releasepkg "github.com/Ithildur/virtoka/internal/release"
	"github.com/Ithildur/virtoka/internal/version"
)

func initialize(ctx context.Context, options options, output io.Writer) (returnErr error) {
	cfg, err := config.Load(options.configPath)
	if err != nil {
		return err
	}
	bundle, trust, err := loadInitialRelease(cfg.Release.BundleRoot)
	if err != nil {
		return err
	}
	lock, err := acquireStateLock(cfg.Database.CredentialKeyPath)
	if err != nil {
		return err
	}
	defer func() { returnErr = errors.Join(returnErr, lock.Close()) }()
	adminConfig, err := database.ResolveAdminConfig(cfg.Database, options.adminUser, options.adminPasswordFile)
	if err != nil {
		return err
	}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	migrationPool, err := database.Open(ctx, adminConfig, logger)
	if err != nil {
		return err
	}
	if _, err := database.MigrateForRuntime(ctx, migrationPool.SQL(), cfg.Database.User); err != nil {
		_ = migrationPool.Close()
		return err
	}
	if err := migrationPool.Close(); err != nil {
		return err
	}
	databaseConfig, err := database.ResolveConfig(cfg.Database)
	if err != nil {
		return err
	}
	pool, err := database.Open(ctx, databaseConfig, logger)
	if err != nil {
		return err
	}
	defer func() { returnErr = errors.Join(returnErr, pool.Close()) }()
	var initialized bool
	if err := pool.SQL().QueryRowContext(ctx,
		`SELECT EXISTS(SELECT 1 FROM platform_state)`).Scan(&initialized); err != nil {
		return fmt.Errorf("inspect platform initialization: %w", err)
	}
	var keyring *credential.Keyring
	if exists(cfg.Database.CredentialKeyPath) {
		keyring, err = credential.LoadKeyring(cfg.Database.CredentialKeyPath)
	} else if initialized {
		return fmt.Errorf("initialized platform credential keyring is missing")
	} else {
		keyring, err = credential.CreateKeyring(cfg.Database.CredentialKeyPath)
	}
	if err != nil {
		return err
	}
	if _, err := controltls.Initialize(controltls.Files{
		CACertificate: cfg.Control.CACertPath, CAKey: cfg.Control.CAKeyPath,
		ServerCertificate: cfg.Control.ServerCertPath, ServerKey: cfg.Control.ServerKeyPath,
	}, cfg.Control.ServerName); err != nil {
		return err
	}
	if !initialized {
		err = store.InitializePlatform(ctx, pool.ORM(), keyring)
	}
	if err != nil {
		return err
	}
	platform, err := store.OpenPlatformTool(ctx, pool.ORM(), keyring)
	if err != nil {
		return err
	}
	status, err := platform.PlatformStatus(ctx)
	if err != nil {
		return err
	}
	if status.ReleaseVersion == "" {
		err = platform.Write(ctx, func(tx *store.PlatformTx) error {
			if _, err := tx.BootstrapReleaseTrust(ctx, trust); err != nil {
				return err
			}
			imported, err := tx.ImportRelease(ctx, bundle.Canonical, bundle.Signature, bundle.SigningKeySequence)
			if err != nil {
				return err
			}
			return tx.InitializePlatformRelease(ctx, imported.Manifest.ProductVersion, imported.Digest)
		})
		if err != nil {
			return err
		}
	} else if status.ReleaseVersion != bundle.Manifest.ProductVersion || status.ReleaseDigest != bundle.Digest {
		return fmt.Errorf("platform is already initialized with a different release")
	}
	return json.NewEncoder(output).Encode(map[string]any{
		"initialized": true, "release_version": bundle.Manifest.ProductVersion,
		"release_digest": bundle.Digest,
	})
}

func initializeAdministrator(ctx context.Context, options options, passwordInput io.Reader, output io.Writer) (returnErr error) {
	cfg, err := config.Load(options.configPath)
	if err != nil {
		return err
	}
	password, err := readPassword(passwordInput)
	if err != nil {
		return err
	}
	passwordHash, err := security.HashPassword(password)
	if err != nil {
		return err
	}
	lock, err := acquireStateLock(cfg.Database.CredentialKeyPath)
	if err != nil {
		return err
	}
	defer func() { returnErr = errors.Join(returnErr, lock.Close()) }()
	keyring, err := credential.LoadKeyring(cfg.Database.CredentialKeyPath)
	if err != nil {
		return err
	}
	pool, platform, err := openPlatformTool(ctx, cfg, keyring)
	if err != nil {
		return err
	}
	defer func() { returnErr = errors.Join(returnErr, pool.Close()) }()
	err = platform.Write(ctx, func(tx *store.PlatformTx) error {
		user, err := tx.CreatePlatformUser(ctx, store.PlatformUserCreate{
			Email: options.email, LastName: options.lastName, FirstName: options.firstName,
			Role: domain.RoleAdministrator, PasswordHash: passwordHash,
		})
		if err != nil {
			return err
		}
		_, err = tx.AppendAudit(ctx, store.AuditCreate{
			RequestID: "administrator-install", Actor: domain.PrincipalRef{Kind: domain.PrincipalKindSystem, ID: "installer"},
			Action: "user.create", Resource: domain.ResourceRef{Kind: domain.ResourceKindUser, ID: string(user.ID)},
			After: json.RawMessage(`{"mfa_enabled":false}`), Result: domain.AuditSucceeded,
		})
		return err
	})
	if err != nil {
		return err
	}
	return json.NewEncoder(output).Encode(map[string]any{
		"email": options.email, "last_name": options.lastName, "first_name": options.firstName,
		"mfa_enabled": false,
	})
}

func loadInitialRelease(root string) (releasepkg.SignedManifest, ed25519.PublicKey, error) {
	absolute, err := filepath.Abs(root)
	if err != nil {
		return releasepkg.SignedManifest{}, nil, err
	}
	manifest, err := readRegular(filepath.Join(absolute, "manifest.json"), releasepkg.MaximumManifestSize)
	if err != nil {
		return releasepkg.SignedManifest{}, nil, err
	}
	signature, err := readRegular(filepath.Join(absolute, "manifest.sig"), ed25519.SignatureSize)
	if err != nil {
		return releasepkg.SignedManifest{}, nil, err
	}
	if len(signature) != ed25519.SignatureSize {
		return releasepkg.SignedManifest{}, nil, fmt.Errorf("release signature is invalid")
	}
	trustPEM, err := readRegular(filepath.Join(absolute, "release-trust.pem"), maximumSecretFile)
	if err != nil {
		return releasepkg.SignedManifest{}, nil, err
	}
	trust, err := releasepkg.ParseTrustKeyPEM(trustPEM)
	if err != nil {
		return releasepkg.SignedManifest{}, nil, err
	}
	verified, err := releasepkg.VerifySigned(manifest, signature, trust, 1)
	if err != nil {
		return releasepkg.SignedManifest{}, nil, err
	}
	if verified.Manifest.ProductVersion != version.String() ||
		verified.Manifest.NodeVersion != version.NodeString() ||
		verified.Manifest.SchemaVersion != uint64(platformdb.CurrentVersion) {
		return releasepkg.SignedManifest{}, nil, fmt.Errorf("initial release does not match this Panel or schema")
	}
	if err := releasepkg.VerifyBundle(absolute, verified.Manifest); err != nil {
		return releasepkg.SignedManifest{}, nil, err
	}
	return verified, trust, nil
}

func readPassword(reader io.Reader) (string, error) {
	raw, err := io.ReadAll(io.LimitReader(reader, security.MaxPasswordBytes+2))
	if err != nil {
		return "", fmt.Errorf("read password from stdin: %w", err)
	}
	if len(raw) > security.MaxPasswordBytes+1 {
		return "", fmt.Errorf("read password from stdin")
	}
	raw = []byte(strings.TrimSuffix(string(raw), "\n"))
	if strings.ContainsAny(string(raw), "\r\n") {
		return "", fmt.Errorf("password input must contain exactly one line")
	}
	password := string(raw)
	if err := security.ValidatePassword(password); err != nil {
		return "", err
	}
	return password, nil
}
