package panel

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"path/filepath"

	"github.com/Ithildur/virtoka/internal/credential"
	"github.com/Ithildur/virtoka/internal/domain"
	platformbackup "github.com/Ithildur/virtoka/internal/panel/backup"
	"github.com/Ithildur/virtoka/internal/panel/config"
	"github.com/Ithildur/virtoka/internal/panel/imagecatalog"
	"github.com/Ithildur/virtoka/internal/panel/webapp"
	"github.com/Ithildur/virtoka/internal/panel/webtls"
	releasepkg "github.com/Ithildur/virtoka/internal/release"
)

func uninstallCheck(ctx context.Context, options options, output io.Writer) (returnErr error) {
	configPath, err := config.ResolvePath(options.configPath)
	if err != nil {
		return err
	}
	cfg, err := config.Load(configPath)
	if err != nil {
		return err
	}
	lock, err := acquireStateLock(cfg.Database.CredentialKeyPath)
	if err != nil {
		return fmt.Errorf("uninstall preflight requires the Panel service to be stopped: %w", err)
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
	status, err := platform.PlatformStatus(ctx)
	if err != nil {
		return err
	}
	var enrolled uint64
	var after domain.HostID
	for {
		hosts, err := platform.ListHosts(ctx, "", after, 200)
		if err != nil {
			return err
		}
		for _, host := range hosts {
			if host.Lifecycle == domain.HostLifecycleEnrolled {
				enrolled++
			}
			after = host.ID
		}
		if len(hosts) < 200 {
			break
		}
	}
	backupVerified := false
	if options.backup != "" {
		if err := platformbackup.VerifyReceipt(ctx, options.backup, status); err != nil {
			return err
		}
		backupVerified = true
	}
	return json.NewEncoder(output).Encode(map[string]any{
		"enrolled_hosts": enrolled, "matching_backup": backupVerified,
	})
}

func check(ctx context.Context, options options, output io.Writer) (returnErr error) {
	configPath, err := config.ResolvePath(options.configPath)
	if err != nil {
		return err
	}
	if _, err := imagecatalog.LoadConfig(imagecatalog.ConfigPath(configPath)); err != nil {
		return err
	}
	cfg, err := config.Load(options.configPath)
	if err != nil {
		return err
	}
	if cfg.HTTP.TLSCertPath != "" {
		if _, err := webtls.New(cfg.HTTP.TLSCertPath, cfg.HTTP.TLSKeyPath, cfg.HTTP.Origin); err != nil {
			return err
		}
	}
	keyring, err := credential.LoadKeyring(cfg.Database.CredentialKeyPath)
	if err != nil {
		return err
	}
	pool, platform, err := openPlatformTool(ctx, cfg, keyring)
	if err != nil {
		return err
	}
	defer func() { returnErr = errors.Join(returnErr, pool.Close()) }()
	if _, err := platform.Appearance(ctx); err != nil {
		return fmt.Errorf("load site appearance: %w", err)
	}
	if _, err := webapp.New(cfg.HTTP.StaticDir, http.NotFoundHandler(), platform.Appearance); err != nil {
		return err
	}
	status, err := platform.PlatformStatus(ctx)
	if err != nil {
		return fmt.Errorf("read platform status: %w", err)
	}
	if status.ReleaseVersion == "" || status.ReleaseDigest == "" {
		return fmt.Errorf("platform release is not initialized")
	}
	ready, err := platform.AdministratorReady(ctx)
	if err != nil {
		return fmt.Errorf("read administrator readiness: %w", err)
	}
	if !ready {
		return fmt.Errorf("active administrator is not initialized")
	}
	installed, err := platform.GetRelease(ctx, status.ReleaseVersion)
	if err != nil {
		return fmt.Errorf("read current release: %w", err)
	}
	if installed.Digest != status.ReleaseDigest {
		return fmt.Errorf("current release record is invalid")
	}
	bundleRoot, err := filepath.Abs(cfg.Release.BundleRoot)
	if err != nil {
		return err
	}
	if err := releasepkg.VerifyBundle(bundleRoot, installed.Manifest); err != nil {
		return fmt.Errorf("verify installed release bundle: %w", err)
	}
	var proxyOrigin string
	if len(cfg.HTTP.TrustedProxyCIDRs) != 0 {
		proxyOrigin = cfg.HTTP.Origin
	}
	return json.NewEncoder(output).Encode(map[string]any{
		"ok": true, "product_version": installed.Manifest.ProductVersion,
		"proxy_origin":   proxyOrigin,
		"schema_version": installed.Manifest.SchemaVersion,
		"release_digest": status.ReleaseDigest,
		"mode":           status.Mode,
	})
}
