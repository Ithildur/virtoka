// Package db owns the application schema migration sources.
package db

import (
	"context"
	"database/sql"
	_ "embed"

	"github.com/pressly/goose/v3"
)

// CurrentVersion is the schema version recorded in release and backup manifests.
const CurrentVersion int64 = 0

// Goose reserves 0 for an empty database. Its first step installs schema 0.
const VersionQuery = `SELECT version_id - 1 FROM goose_db_version
	WHERE is_applied AND version_id > 0 ORDER BY version_id DESC LIMIT 1`

//go:embed migrations/0000.sql
var baselineSQL string

// Baseline installs the initial schema in one transaction.
func Baseline() *goose.Migration {
	return goose.NewGoMigration(1, &goose.GoFunc{RunTx: func(ctx context.Context, tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, baselineSQL)
		return err
	}}, nil)
}
