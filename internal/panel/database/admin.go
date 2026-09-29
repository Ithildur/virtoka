package database

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"regexp"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
)

var databaseIdentifier = regexp.MustCompile(`^[a-zA-Z_][a-zA-Z0-9_]{0,62}$`)

// RestoreDatabases names the production, staged, and rollback databases used
// by one stopped-service restore transaction.
type RestoreDatabases struct {
	Target   string
	Staged   string
	Previous string
}

func (names RestoreDatabases) validate() error {
	if !databaseIdentifier.MatchString(names.Target) || !databaseIdentifier.MatchString(names.Staged) ||
		!databaseIdentifier.MatchString(names.Previous) || names.Target == names.Staged ||
		names.Target == names.Previous || names.Staged == names.Previous {
		return errors.New("restore database names are invalid")
	}
	return nil
}

func openSQL(ctx context.Context, cfg Config) (*sql.DB, error) {
	dsn, err := connectionDSN(withTimeoutDefaults(cfg))
	if err != nil {
		return nil, fmt.Errorf("build PostgreSQL connection: %w", err)
	}
	connection, err := pgx.ParseConfig(dsn)
	if err != nil {
		return nil, fmt.Errorf("build PostgreSQL connection: %w", err)
	}
	db := stdlib.OpenDB(*connection)
	if err := db.PingContext(ctx); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("connect PostgreSQL: %w", err)
	}
	return db, nil
}

// CreateRestoreDatabase creates one empty database owned by the explicit
// administrative role. The runtime role receives narrow privileges only after
// the archive is restored.
func CreateRestoreDatabase(ctx context.Context, admin Config, runtimeUser, name string) error {
	if !databaseIdentifier.MatchString(admin.User) || !databaseIdentifier.MatchString(runtimeUser) ||
		!databaseIdentifier.MatchString(name) || admin.User == runtimeUser {
		return errors.New("restore database identity is invalid")
	}
	db, err := openSQL(ctx, admin)
	if err != nil {
		return err
	}
	defer db.Close()
	var exists bool
	if err := db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM pg_database WHERE datname = $1)`, name).Scan(&exists); err != nil {
		return err
	}
	if exists {
		return fmt.Errorf("restore database %q already exists", name)
	}
	_, err = db.ExecContext(ctx, `CREATE DATABASE `+quoteIdentifier(name)+` WITH OWNER `+
		quoteIdentifier(admin.User)+` TEMPLATE template0 ENCODING 'UTF8'`)
	if err != nil {
		return fmt.Errorf("create restore database: %w", err)
	}
	return nil
}

// RestoreDatabaseState reports which deterministic restore names exist.
func RestoreDatabaseState(ctx context.Context, admin Config, names RestoreDatabases) (target, staged, previous bool, err error) {
	if err := names.validate(); err != nil {
		return false, false, false, err
	}
	db, err := openSQL(ctx, admin)
	if err != nil {
		return false, false, false, err
	}
	defer db.Close()
	err = db.QueryRowContext(ctx, `SELECT
		EXISTS(SELECT 1 FROM pg_database WHERE datname = $1),
		EXISTS(SELECT 1 FROM pg_database WHERE datname = $2),
		EXISTS(SELECT 1 FROM pg_database WHERE datname = $3)`,
		names.Target, names.Staged, names.Previous).Scan(&target, &staged, &previous)
	return
}

// ActivateRestoreDatabase atomically names the validated staged database as
// production as far as PostgreSQL permits. The previous database remains until
// the matching filesystem state is durably installed.
func ActivateRestoreDatabase(ctx context.Context, admin Config, names RestoreDatabases) error {
	if err := names.validate(); err != nil {
		return err
	}
	target, staged, previous, err := RestoreDatabaseState(ctx, admin, names)
	if err != nil {
		return err
	}
	if !target || !staged || previous {
		return errors.New("restore databases are not ready to activate")
	}
	db, err := openSQL(ctx, admin)
	if err != nil {
		return err
	}
	defer db.Close()
	if err := terminateDatabaseConnections(ctx, db, names.Target, names.Staged); err != nil {
		return err
	}
	if _, err := db.ExecContext(ctx, `ALTER DATABASE `+quoteIdentifier(names.Target)+` RENAME TO `+quoteIdentifier(names.Previous)); err != nil {
		return fmt.Errorf("stage previous production database: %w", err)
	}
	if _, err := db.ExecContext(ctx, `ALTER DATABASE `+quoteIdentifier(names.Staged)+` RENAME TO `+quoteIdentifier(names.Target)); err != nil {
		_, rollbackErr := db.ExecContext(ctx, `ALTER DATABASE `+quoteIdentifier(names.Previous)+` RENAME TO `+quoteIdentifier(names.Target))
		return errors.Join(fmt.Errorf("activate restored database: %w", err), rollbackErr)
	}
	return nil
}

// RecoverRestoreDatabase completes the only recoverable crash window between
// the two database renames. Other name combinations require an explicit retry
// or rollback and are rejected.
func RecoverRestoreDatabase(ctx context.Context, admin Config, names RestoreDatabases) error {
	if err := names.validate(); err != nil {
		return err
	}
	target, staged, previous, err := RestoreDatabaseState(ctx, admin, names)
	if err != nil {
		return err
	}
	if target {
		return nil
	}
	if !staged || !previous {
		return errors.New("interrupted restore database state is not recoverable")
	}
	db, err := openSQL(ctx, admin)
	if err != nil {
		return err
	}
	defer db.Close()
	if err := terminateDatabaseConnections(ctx, db, names.Staged); err != nil {
		return err
	}
	if _, err := db.ExecContext(ctx, `ALTER DATABASE `+quoteIdentifier(names.Staged)+` RENAME TO `+quoteIdentifier(names.Target)); err != nil {
		return fmt.Errorf("complete restored database activation: %w", err)
	}
	return nil
}

// DropDatabase removes one explicit staging or previous database.
func DropDatabase(ctx context.Context, admin Config, name string) error {
	if !databaseIdentifier.MatchString(name) || name == admin.Name {
		return errors.New("drop database identity is invalid")
	}
	db, err := openSQL(ctx, admin)
	if err != nil {
		return err
	}
	defer db.Close()
	if err := terminateDatabaseConnections(ctx, db, name); err != nil {
		return err
	}
	if _, err := db.ExecContext(ctx, `DROP DATABASE IF EXISTS `+quoteIdentifier(name)); err != nil {
		return fmt.Errorf("drop restore database: %w", err)
	}
	return nil
}

func terminateDatabaseConnections(ctx context.Context, db *sql.DB, names ...string) error {
	for _, name := range names {
		if !databaseIdentifier.MatchString(name) {
			return errors.New("database identity is invalid")
		}
		if _, err := db.ExecContext(ctx, `SELECT pg_terminate_backend(pid)
			FROM pg_stat_activity WHERE datname = $1 AND pid <> pg_backend_pid()`, name); err != nil {
			return fmt.Errorf("terminate database connections: %w", err)
		}
	}
	return nil
}

func quoteIdentifier(value string) string {
	return `"` + value + `"`
}
