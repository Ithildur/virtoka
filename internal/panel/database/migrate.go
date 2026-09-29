package database

import (
	"context"
	"database/sql"
	"fmt"

	kitmigration "github.com/Ithildur/EiluneKit/postgres/migration"
	platformdb "github.com/Ithildur/virtoka/db"
	"github.com/pressly/goose/v3"
)

// The lock only serializes explicit schema migration commands. It is not a
// leader election mechanism and does not imply multi-Panel support.
const migrationLockID int64 = 0x564952544f4b41

func migrationConfig(database *sql.DB) kitmigration.Config {
	return kitmigration.Config{
		DB: database, LockID: migrationLockID,
		GoMigrations: []*goose.Migration{platformdb.Baseline()},
	}
}

// CurrentVersion reads the installed Panel schema version.
func CurrentVersion(ctx context.Context, database *sql.DB) (int64, error) {
	var version int64
	if err := database.QueryRowContext(ctx, platformdb.VersionQuery).Scan(&version); err != nil {
		return 0, fmt.Errorf("read database schema version: %w", err)
	}
	return version, nil
}

// Migrate applies all pending upward migrations.
func Migrate(ctx context.Context, database *sql.DB) (kitmigration.Result, error) {
	return kitmigration.Run(ctx, migrationConfig(database))
}

// MigrateForRuntime applies pending migrations as the database owner and then
// refreshes the serving role's narrow privileges. Repeating the call repairs a
// grant failure without reapplying an already committed migration.
func MigrateForRuntime(ctx context.Context, database *sql.DB, runtimeRole string) (kitmigration.Result, error) {
	result, err := Migrate(ctx, database)
	if err != nil {
		return result, err
	}
	if err := GrantRuntime(ctx, database, runtimeRole); err != nil {
		return result, err
	}
	return result, nil
}

// RequireCurrent rejects pending or newer schema versions without changing application tables.
func RequireCurrent(ctx context.Context, database *sql.DB) error {
	return kitmigration.RequireCurrent(ctx, migrationConfig(database))
}
