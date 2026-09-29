package store

import (
	"context"
	"database/sql"
	"errors"

	"github.com/jackc/pgx/v5/pgtype"
	"gorm.io/gorm"
)

// Bind one PostgreSQL array parameter instead of letting GORM expand a slice.
func textArray[T ~string](values []T) pgtype.Array[T] {
	return pgtype.Array[T]{
		Elements: values,
		Dims:     []pgtype.ArrayDimension{{Length: int32(len(values)), LowerBound: 1}},
		Valid:    true,
	}
}

func scanTextArray[S ~[]T, T ~string](dst *S) sql.Scanner {
	types := pgtype.NewMap()
	types.RegisterDefaultPgType(dst, "_text")
	return types.SQLScanner(dst)
}

// postgresDB preserves the Store's explicit SQL boundary while delegating
// PostgreSQL placeholder binding and transaction ownership to GORM.
type postgresDB struct {
	orm *gorm.DB
}

func newPostgresDB(orm *gorm.DB) (*postgresDB, error) {
	if orm == nil {
		return nil, errors.New("PostgreSQL database is required")
	}
	return &postgresDB{orm: orm}, nil
}

func (db *postgresDB) ExecContext(ctx context.Context, query string, args ...any) (execResult, error) {
	result := db.orm.WithContext(ctx).Exec(query, args...)
	if result.Error != nil {
		return nil, result.Error
	}
	return affectedRows(result.RowsAffected), nil
}

func (db *postgresDB) QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	return db.orm.WithContext(ctx).Raw(query, args...).Rows()
}

func (db *postgresDB) QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row {
	return db.orm.WithContext(ctx).Raw(query, args...).Row()
}

func (db *postgresDB) begin(ctx context.Context, options ...*sql.TxOptions) (*postgresTx, error) {
	transaction := db.orm.WithContext(ctx).Begin(options...)
	if transaction.Error != nil {
		return nil, transaction.Error
	}
	return &postgresTx{postgresDB: postgresDB{orm: transaction}}, nil
}

type postgresTx struct {
	postgresDB
	closed bool
}

func (tx *postgresTx) Commit() error {
	if tx == nil || tx.closed {
		return sql.ErrTxDone
	}
	tx.closed = true
	return tx.orm.Commit().Error
}

func (tx *postgresTx) Rollback() error {
	if tx == nil || tx.closed {
		return sql.ErrTxDone
	}
	tx.closed = true
	return tx.orm.Rollback().Error
}

type affectedRows int64

func (result affectedRows) RowsAffected() (int64, error) {
	return int64(result), nil
}
