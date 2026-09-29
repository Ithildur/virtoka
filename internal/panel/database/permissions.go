package database

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

// GrantRuntime reduces the serving role to the database privileges required by
// the Store. The connected migration role must own the database so future
// migration objects receive the same default grants.
func GrantRuntime(ctx context.Context, db *sql.DB, runtimeRole string) error {
	if db == nil {
		return errors.New("PostgreSQL database is required")
	}
	if !databaseIdentifier.MatchString(runtimeRole) {
		return errors.New("runtime database role is invalid")
	}

	var currentRole, databaseName, ownerRole string
	if err := db.QueryRowContext(ctx, `SELECT current_user, current_database(), pg_get_userbyid(datdba)
		FROM pg_database WHERE datname = current_database()`).Scan(&currentRole, &databaseName, &ownerRole); err != nil {
		return fmt.Errorf("read PostgreSQL database ownership: %w", err)
	}
	if currentRole != ownerRole || currentRole == runtimeRole {
		return errors.New("database migration credential must be the non-runtime database owner")
	}
	var login, superuser, createDatabase, createRole, replication bool
	if err := db.QueryRowContext(ctx, `SELECT rolcanlogin, rolsuper, rolcreatedb, rolcreaterole, rolreplication
		FROM pg_roles WHERE rolname = $1`, runtimeRole).
		Scan(&login, &superuser, &createDatabase, &createRole, &replication); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return errors.New("runtime database role does not exist")
		}
		return fmt.Errorf("read runtime database role: %w", err)
	}
	if !login || superuser || createDatabase || createRole || replication {
		return errors.New("runtime database role has unsafe cluster privileges")
	}

	runtime := quoteIdentifier(runtimeRole)
	database := quoteIdentifier(databaseName)
	statements := []string{
		`REVOKE CONNECT, TEMPORARY ON DATABASE ` + database + ` FROM PUBLIC`,
		`REVOKE ALL PRIVILEGES ON DATABASE ` + database + ` FROM ` + runtime,
		`GRANT CONNECT ON DATABASE ` + database + ` TO ` + runtime,
		`REVOKE CREATE ON SCHEMA public FROM PUBLIC`,
		`REVOKE ALL PRIVILEGES ON SCHEMA public FROM ` + runtime,
		`GRANT USAGE ON SCHEMA public TO ` + runtime,
		`GRANT SELECT, INSERT, UPDATE, DELETE ON ALL TABLES IN SCHEMA public TO ` + runtime,
		`REVOKE INSERT, UPDATE, DELETE ON TABLE public.goose_db_version FROM ` + runtime,
		`GRANT USAGE, SELECT, UPDATE ON ALL SEQUENCES IN SCHEMA public TO ` + runtime,
		`ALTER DEFAULT PRIVILEGES IN SCHEMA public GRANT SELECT, INSERT, UPDATE, DELETE ON TABLES TO ` + runtime,
		`ALTER DEFAULT PRIVILEGES IN SCHEMA public GRANT USAGE, SELECT, UPDATE ON SEQUENCES TO ` + runtime,
		`GRANT EXECUTE ON FUNCTION public.drop_usage_chunks_before(TIMESTAMPTZ) TO ` + runtime,
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin runtime database grant: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	for _, statement := range statements {
		if _, err := tx.ExecContext(ctx, statement); err != nil {
			return fmt.Errorf("grant runtime database privileges: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit runtime database privileges: %w", err)
	}
	return nil
}
