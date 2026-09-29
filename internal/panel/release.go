package panel

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"time"

	platformdb "github.com/Ithildur/virtoka/db"
	"github.com/Ithildur/virtoka/internal/credential"
	"github.com/Ithildur/virtoka/internal/panel/config"
	"github.com/Ithildur/virtoka/internal/panel/store"
	panelupdate "github.com/Ithildur/virtoka/internal/panel/update"
	releasepkg "github.com/Ithildur/virtoka/internal/release"
	"github.com/Ithildur/virtoka/internal/version"
)

func executePanelUpdate(ctx context.Context, options options) error {
	configPath, err := config.ResolvePath(options.configPath)
	if err != nil {
		return err
	}
	configPath, err = filepath.Abs(configPath)
	if err != nil {
		return err
	}
	updater, err := panelupdate.New(panelupdate.ProductionConfig(configPath))
	if err != nil {
		return err
	}
	return updater.Execute(ctx)
}

func verifyRelease(ctx context.Context, options options, output io.Writer) (returnErr error) {
	if options.bundlePath == "" {
		return fmt.Errorf("verify-release requires --bundle")
	}
	configPath, err := config.ResolvePath(options.configPath)
	if err != nil {
		return err
	}
	cfg, err := config.Load(configPath)
	if err != nil {
		return err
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
	trust, err := platform.LatestReleaseTrust(ctx)
	if err != nil {
		return err
	}
	bundleRoot, err := filepath.Abs(options.bundlePath)
	if err != nil {
		return err
	}
	candidate, err := releasepkg.LoadBundle(bundleRoot, trust.PublicKey, trust.Sequence)
	if err != nil {
		return err
	}
	status, err := platform.PlatformStatus(ctx)
	if err != nil {
		return err
	}
	if !version.Newer(candidate.Manifest.ProductVersion, status.ReleaseVersion) {
		return fmt.Errorf("release candidate must be newer than the installed version")
	}
	installed, err := platform.GetRelease(ctx, status.ReleaseVersion)
	if err != nil {
		return err
	}
	return json.NewEncoder(output).Encode(map[string]any{
		"verified": true, "version": candidate.Manifest.ProductVersion, "digest": candidate.Digest,
		"schema": candidate.Manifest.SchemaVersion, "signing_key_sequence": candidate.SigningKeySequence,
		"previous_schema":  installed.Manifest.SchemaVersion,
		"previous_version": installed.Manifest.ProductVersion,
	})
}

func releaseUpdateStatus(ctx context.Context, options options, output io.Writer) (returnErr error) {
	cfg, err := config.Load(options.configPath)
	if err != nil {
		return err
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
	var update releasepkg.UpdateTransaction
	if options.updateID == "" {
		update, err = platform.GetActiveReleaseUpdate(ctx)
	} else {
		update, err = platform.GetReleaseUpdate(ctx, options.updateID)
	}
	if err != nil {
		return err
	}
	return json.NewEncoder(output).Encode(update)
}

func resumeReleaseUpdate(ctx context.Context, platform *store.Platform, bundleRoot string) error {
	update, err := platform.GetActiveReleaseUpdate(ctx)
	if errors.Is(err, store.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	candidate, err := platform.GetRelease(ctx, update.CandidateVersion)
	if err != nil {
		return err
	}
	if candidate.Digest != update.CandidateDigest {
		return fmt.Errorf("update candidate record is invalid")
	}
	bundleRoot, err = filepath.Abs(bundleRoot)
	if err != nil {
		return err
	}
	if !runningReleaseMatches(bundleRoot, candidate) {
		previous, err := platform.GetRelease(ctx, update.PreviousVersion)
		if err != nil {
			return err
		}
		if !runningReleaseMatches(bundleRoot, previous) || !previousPanelMayServe(update) {
			return fmt.Errorf("running Panel and installed bundle do not match update %s", update.ID)
		}
		return nil
	}
	if update.Phase == releasepkg.UpdateIncomplete {
		switch update.ResumePhase {
		case releasepkg.UpdatePanelStaging, releasepkg.UpdateSchemaMigration, releasepkg.UpdateCommitting:
		default:
			return fmt.Errorf("update %s cannot resume from phase %s", update.ID, update.ResumePhase)
		}
		if err := platform.Write(ctx, func(tx *store.PlatformTx) error {
			var resumeErr error
			update, resumeErr = tx.ResumeReleaseUpdate(ctx, update.ID)
			return resumeErr
		}); err != nil {
			return fmt.Errorf("resume Panel update %s: %w", update.ID, err)
		}
	}
	switch update.Phase {
	case releasepkg.UpdatePanelStaging:
		if err := platform.Write(ctx, func(tx *store.PlatformTx) error {
			var advanceErr error
			update, advanceErr = tx.AdvanceReleaseUpdate(ctx, update.ID,
				releasepkg.UpdatePanelStaging, releasepkg.UpdateSchemaMigration)
			return advanceErr
		}); err != nil {
			return err
		}
		fallthrough
	case releasepkg.UpdateSchemaMigration:
		if err := platform.Write(ctx, func(tx *store.PlatformTx) error {
			var advanceErr error
			update, advanceErr = tx.AdvanceReleaseUpdate(ctx, update.ID,
				releasepkg.UpdateSchemaMigration, releasepkg.UpdateCommitting)
			return advanceErr
		}); err != nil {
			return err
		}
		fallthrough
	case releasepkg.UpdateCommitting:
		if err := platform.Write(ctx, func(tx *store.PlatformTx) error {
			_, completeErr := tx.CompleteReleaseUpdate(ctx, update.ID)
			return completeErr
		}); err != nil {
			markContext, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
			defer cancel()
			markErr := platform.Write(markContext, func(tx *store.PlatformTx) error {
				_, markErr := tx.MarkReleaseUpdateIncomplete(markContext, update.ID)
				return markErr
			})
			return errors.Join(err, markErr)
		}
		return nil
	default:
		return fmt.Errorf("update %s has unsupported phase %s", update.ID, update.Phase)
	}
}

func runningReleaseMatches(bundleRoot string, imported releasepkg.Imported) bool {
	return imported.Manifest.ProductVersion == version.String() &&
		imported.Manifest.SchemaVersion == uint64(platformdb.CurrentVersion) &&
		releasepkg.VerifyBundle(bundleRoot, imported.Manifest) == nil
}

func previousPanelMayServe(update releasepkg.UpdateTransaction) bool {
	phase := update.Phase
	if phase == releasepkg.UpdateIncomplete {
		phase = update.ResumePhase
	}
	switch phase {
	case releasepkg.UpdatePreflight, releasepkg.UpdateDraining, releasepkg.UpdatePanelStaging:
		return true
	default:
		return false
	}
}
