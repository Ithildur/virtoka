package imagecatalog

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/outbound"
	"github.com/Ithildur/virtoka/internal/panel/store"
	"golang.org/x/sync/singleflight"
)

const syncInterval = 6 * time.Hour

// Worker shares scheduled, manual and missing-image refreshes per subscription.
type Worker struct {
	store      *store.Platform
	downloader *outbound.Downloader
	logger     *slog.Logger
	checks     singleflight.Group
}

// New registers the deployment-managed subscription independently of imported sources.
func New(ctx context.Context, platform *store.Platform, logger *slog.Logger, config Config) (*Worker, error) {
	downloader, err := outbound.NewHTTPSDownloader(15 * time.Second)
	if err != nil {
		return nil, err
	}
	var baseURL string
	if config.R2BaseURL != nil {
		baseURL = config.R2BaseURL.String()
	}
	if err := platform.ConfigureOfficialImages(ctx, baseURL, config.PublicKey); err != nil {
		return nil, fmt.Errorf("configure official image subscription: %w", err)
	}
	return &Worker{store: platform, downloader: downloader, logger: logger}, nil
}

// Run synchronizes immediately and then at a low fixed cadence. A failed fetch
// leaves the last verified Catalog active and never prevents Panel startup.
func (worker *Worker) Run(ctx context.Context) error {
	worker.syncAll(ctx)
	ticker := time.NewTicker(syncInterval)
	defer ticker.Stop()
	cacheTicker := time.NewTicker(time.Minute)
	defer cacheTicker.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
			worker.syncAll(ctx)
		case <-cacheTicker.C:
			if err := worker.store.RefreshImageCaches(ctx); err != nil {
				worker.logger.Warn("Image cache refresh failed", "error", err)
			}
			if err := worker.store.PruneImageCaches(ctx); err != nil {
				worker.logger.Warn("Image cache cleanup failed", "error", err)
			}
		}
	}
}

// ImportRequest accepts the public bucket root or its signed catalog URL.
type ImportRequest struct {
	Name         string `json:"name"`
	BaseURL      string `json:"base_url"`
	PublicKeyPEM string `json:"catalog_public_key_pem"`
}

// Import verifies the initial snapshot before opening the registration transaction.
func (worker *Worker) Import(ctx context.Context, input ImportRequest, actor domain.PrincipalRef) error {
	origin, err := parseOrigin(strings.TrimSuffix(input.BaseURL, "/catalog.json"))
	if err != nil {
		return fmt.Errorf("%w: %v", store.ErrInvalid, err)
	}
	key, err := parseTrustKey([]byte(input.PublicKeyPEM))
	if err != nil {
		return fmt.Errorf("%w: %v", store.ErrInvalid, err)
	}
	return worker.apply(ctx, store.ImageSubscription{Name: input.Name, BaseURL: origin.String(), PublicKey: key}, actor)
}

// Sync checks just the requested source, including when a lazy download failed.
func (worker *Worker) Sync(ctx context.Context, id string) error {
	source, err := worker.store.ImageSubscription(ctx, id)
	if err != nil {
		return err
	}
	if !source.Enabled {
		return fmt.Errorf("%w: subscription is paused", store.ErrConflict)
	}
	return worker.sync(ctx, source)
}

func (worker *Worker) sync(ctx context.Context, source store.ImageSubscription) error {
	_, err, _ := worker.checks.Do(source.ID, func() (any, error) {
		err := worker.apply(ctx, source, domain.PrincipalRef{Kind: domain.PrincipalKindSystem, ID: "image-catalog"})
		if err != nil {
			if markErr := worker.store.MarkImageSyncFailed(ctx, source.ID); markErr != nil {
				worker.logger.Warn("Record image subscription failure", "subscription", source.ID, "error", markErr)
			}
		}
		return nil, err
	})
	return err
}

func (worker *Worker) apply(ctx context.Context, source store.ImageSubscription, actor domain.PrincipalRef) error {
	origin, err := parseOrigin(source.BaseURL)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	var raw bytes.Buffer
	if _, err := worker.downloader.Download(ctx, origin.JoinPath("catalog.json").String(), &raw, maxBytes); err != nil {
		return fmt.Errorf("%w: cannot download image catalog: %v", store.ErrInvalid, err)
	}
	verified, err := Verify(raw.Bytes(), source.PublicKey, origin)
	if err != nil {
		return fmt.Errorf("%w: %v", store.ErrInvalid, err)
	}
	return worker.store.ApplyImageCatalog(ctx, source, verified, actor)
}

func (worker *Worker) syncAll(ctx context.Context) {
	sources, err := worker.store.ImageSubscriptions(ctx)
	if err != nil {
		worker.logger.Warn("List image subscriptions", "error", err)
		return
	}
	for _, source := range sources {
		if source.Enabled {
			if err := worker.sync(ctx, source); err != nil {
				worker.logger.Warn("Image catalog synchronization failed", "subscription", source.ID, "error", err)
			}
		}
	}
}
