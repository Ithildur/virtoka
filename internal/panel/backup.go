package panel

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"path/filepath"
	"time"

	"github.com/Ithildur/virtoka/internal/credential"
	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/panel/backup"
	"github.com/Ithildur/virtoka/internal/panel/config"
	"github.com/Ithildur/virtoka/internal/panel/enrollment"
	"github.com/Ithildur/virtoka/internal/panel/nodeclient"
	"github.com/Ithildur/virtoka/internal/panel/store"
)

func backupControlPlane(ctx context.Context, options options, output io.Writer) (returnErr error) {
	if options.recipient == "" || (options.outputPath == "") == (options.backupRemote == "") {
		return fmt.Errorf("backup requires --recipient and exactly one of --output or --remote")
	}
	if options.backupRemote == "" && (options.rcloneConfig != "" || options.retryUpload) {
		return fmt.Errorf("--rclone-config and --retry-upload require --remote")
	}
	if options.backupRemote != "" && options.rcloneConfig == "" {
		return fmt.Errorf("--remote requires --rclone-config")
	}
	configPath, err := config.ResolvePath(options.configPath)
	if err != nil {
		return err
	}
	configPath, err = filepath.Abs(configPath)
	if err != nil {
		return err
	}
	cfg, err := config.Load(configPath)
	if err != nil {
		return err
	}
	lock, err := acquireStateLock(cfg.Database.CredentialKeyPath)
	if err != nil {
		return fmt.Errorf("backup requires the Panel service to be stopped: %w", err)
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
	createOptions := backup.CreateOptions{
		Platform: platform, Database: pool.SQL(), Config: cfg, ConfigPath: configPath,
		OutputPath: options.outputPath, Recipient: options.recipient,
	}
	archive := options.outputPath
	var manifest backup.Manifest
	if options.backupRemote == "" {
		manifest, err = backup.Create(ctx, createOptions)
	} else {
		manifest, archive, err = backup.CreateRemote(ctx, createOptions, backup.RemoteOptions{
			Destination: options.backupRemote, ConfigPath: options.rcloneConfig, Retry: options.retryUpload,
		})
	}
	if err != nil {
		return err
	}
	return json.NewEncoder(output).Encode(map[string]any{
		"created": true, "archive": archive, "release_version": manifest.ReleaseVersion,
		"release_digest": manifest.ReleaseDigest, "schema_version": manifest.SchemaVersion,
	})
}

func restoreControlPlane(ctx context.Context, options options, output io.Writer) (returnErr error) {
	if options.archive == "" || options.identity == "" {
		return fmt.Errorf("restore requires --archive and --identity")
	}
	destinations := backup.ProductionDestinations(options.replace)
	lock, err := acquireStateLock(destinations.CredentialPath)
	if err != nil {
		return fmt.Errorf("restore requires the old Panel to be stopped: %w", err)
	}
	defer func() { returnErr = errors.Join(returnErr, lock.Close()) }()
	manifest, err := backup.Restore(ctx, backup.RestoreOptions{
		ArchivePath: options.archive, IdentityPath: options.identity,
		AdminUser: options.adminUser, AdminPasswordFile: options.adminPasswordFile,
		Destinations: destinations,
	})
	if err != nil {
		return err
	}
	return json.NewEncoder(output).Encode(map[string]any{
		"restored": true, "takeover_required": true, "release_version": manifest.ReleaseVersion,
		"release_digest": manifest.ReleaseDigest, "schema_version": manifest.SchemaVersion,
	})
}

func resumeRestoreTakeover(ctx context.Context, platform *store.Platform, nodes *nodeclient.Client,
	hostEnrollment *enrollment.Service) error {
	restoreEpoch, hosts, err := platform.RestoreTakeoverHosts(ctx)
	if errors.Is(err, store.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	var failures []error
	for _, hostID := range hosts {
		hostContext, cancel := context.WithTimeout(ctx, 2*time.Minute)
		err := resumeRestoreHost(hostContext, platform, nodes, hostEnrollment, restoreEpoch, hostID)
		cancel()
		if err != nil {
			failures = append(failures, err)
		}
	}
	if len(failures) != 0 {
		return errors.Join(failures...)
	}
	return platform.CompleteRestoreTakeover(ctx, restoreEpoch)
}

func resumeRestoreHost(ctx context.Context, platform *store.Platform, nodes *nodeclient.Client,
	hostEnrollment *enrollment.Service, restoreEpoch uint64, hostID domain.HostID) error {
	if _, err := nodes.EnsureControllerLease(ctx, hostID); err != nil {
		return fmt.Errorf("acquire Host %d lease before identity takeover: %w", hostID, err)
	}
	requestID := fmt.Sprintf("restore:%d:host:%d", restoreEpoch, hostID)
	operation, err := hostEnrollment.RotateIdentity(ctx, hostID, requestID, enrollment.AuditContext{
		RequestID: requestID,
		Actor:     domain.PrincipalRef{Kind: domain.PrincipalKindSystem, ID: "restore-takeover"},
	})
	if err != nil {
		return fmt.Errorf("rotate Host %d identity during takeover: %w", hostID, err)
	}
	if operation.State != domain.OperationStateSucceeded {
		return fmt.Errorf("Host %d identity takeover is %s", hostID, operation.State)
	}
	if _, err := nodes.EnsureControllerLease(ctx, hostID); err != nil {
		return fmt.Errorf("confirm Host %d lease after identity takeover: %w", hostID, err)
	}
	return platform.ConfirmRestoreHost(ctx, restoreEpoch, hostID)
}

func awaitRestoreTakeover(ctx context.Context, platform *store.Platform, nodes *nodeclient.Client,
	hostEnrollment *enrollment.Service, logger *slog.Logger) error {
	for {
		err := resumeRestoreTakeover(ctx, platform, nodes, hostEnrollment)
		if err == nil {
			return nil
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		logger.Warn("restore takeover remains pending; business writes are disabled", "error", err)
		timer := time.NewTimer(15 * time.Second)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
	}
}
