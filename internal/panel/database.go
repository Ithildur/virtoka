package panel

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"

	platformdb "github.com/Ithildur/virtoka/db"
	"github.com/Ithildur/virtoka/internal/credential"
	"github.com/Ithildur/virtoka/internal/panel/config"
	"github.com/Ithildur/virtoka/internal/panel/database"
	"github.com/Ithildur/virtoka/internal/panel/store"
)

func migrateDatabase(ctx context.Context, options options, output io.Writer) (returnErr error) {
	cfg, err := config.Load(options.configPath)
	if err != nil {
		return err
	}
	lock, err := acquireStateLock(cfg.Database.CredentialKeyPath)
	if err != nil {
		return fmt.Errorf("database migration requires the Panel service to be stopped: %w", err)
	}
	defer func() { returnErr = errors.Join(returnErr, lock.Close()) }()
	databaseConfig, err := database.ResolveAdminConfig(cfg.Database, options.adminUser, options.adminPasswordFile)
	if err != nil {
		return err
	}
	pool, err := database.Open(ctx, databaseConfig, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		return err
	}
	defer func() { returnErr = errors.Join(returnErr, pool.Close()) }()
	result, err := database.MigrateForRuntime(ctx, pool.SQL(), cfg.Database.User)
	if err != nil {
		return err
	}
	current, err := database.CurrentVersion(ctx, pool.SQL())
	if err != nil {
		return err
	}
	return json.NewEncoder(output).Encode(map[string]any{
		"current_version": current, "latest_version": platformdb.CurrentVersion,
		"applied": result.Applied, "skipped": result.Skipped,
	})
}

func checkDatabase(ctx context.Context, options options, output io.Writer) (returnErr error) {
	cfg, err := config.Load(options.configPath)
	if err != nil {
		return err
	}
	databaseConfig, err := database.ResolveConfig(cfg.Database)
	if err != nil {
		return err
	}
	pool, err := database.Open(ctx, databaseConfig, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		return err
	}
	defer func() { returnErr = errors.Join(returnErr, pool.Close()) }()
	if err := database.RequireCurrent(ctx, pool.SQL()); err != nil {
		return err
	}
	current, err := database.CurrentVersion(ctx, pool.SQL())
	if err != nil {
		return err
	}
	postgresMajor, timescaleVersion, err := database.Versions(ctx, pool.SQL())
	if err != nil {
		return err
	}
	return json.NewEncoder(output).Encode(map[string]any{
		"current_version": current, "latest_version": platformdb.CurrentVersion,
		"postgresql_major": postgresMajor, "timescaledb_version": timescaleVersion,
	})
}

func openPlatformTool(ctx context.Context, cfg config.Config, keyring *credential.Keyring) (*database.Pool, *store.Platform, error) {
	databaseConfig, err := database.ResolveConfig(cfg.Database)
	if err != nil {
		return nil, nil, err
	}
	pool, err := database.Open(ctx, databaseConfig, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		return nil, nil, err
	}
	if err := database.RequireCurrent(ctx, pool.SQL()); err != nil {
		_ = pool.Close()
		return nil, nil, err
	}
	platform, err := store.OpenPlatformTool(ctx, pool.ORM(), keyring)
	if err != nil {
		_ = pool.Close()
		return nil, nil, err
	}
	return pool, platform, nil
}
