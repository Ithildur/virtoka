package store

import (
	"context"
	"crypto/rand"
	"database/sql"
	"database/sql/driver"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
)

// GORM binds each []any as a parenthesized VALUES row. Even a 15-column
// cycle cursor batch stays below PostgreSQL's 65,535 parameter limit.
const telemetryBatchSize = 1_000

func rowPlaceholders(batch []any) string {
	return strings.Repeat("?,", len(batch)-1) + "?"
}

type scanner interface {
	Scan(dest ...any) error
}

// collectRows owns the result set and returns a non-nil slice for an empty page.
func collectRows[T any](rows *sql.Rows, capacity int, scan func(scanner) (T, error)) ([]T, error) {
	defer rows.Close()
	items := make([]T, 0, capacity)
	for rows.Next() {
		item, err := scan(rows)
		if err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return items, rows.Err()
}

type databaseMAC string

func dbMAC(raw string) driver.Valuer {
	return databaseMAC(raw)
}

func (value databaseMAC) Value() (driver.Value, error) {
	return canonicalMAC(string(value))
}

func (value *databaseMAC) Scan(raw any) error {
	if value == nil {
		return fmt.Errorf("MAC address destination is nil")
	}
	var text string
	switch raw := raw.(type) {
	case string:
		text = raw
	case []byte:
		text = string(raw)
	default:
		return fmt.Errorf("stored MAC address has PostgreSQL type %T", raw)
	}
	canonical, err := canonicalMAC(text)
	if err != nil {
		return err
	}
	*value = databaseMAC(canonical)
	return nil
}

func (value databaseMAC) String() string {
	return string(value)
}

func canonicalMAC(raw string) (string, error) {
	parsed, err := net.ParseMAC(raw)
	if err != nil || len(parsed) != 6 {
		return "", fmt.Errorf("stored MAC address is invalid")
	}
	return net.HardwareAddr(parsed).String(), nil
}

type execResult interface {
	RowsAffected() (int64, error)
}

type sqlExecer interface {
	ExecContext(context.Context, string, ...any) (execResult, error)
}

type sqlQueryer interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

type sqlRowsQueryer interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}

type sqlReader interface {
	sqlQueryer
	sqlRowsQueryer
}

type sqlReadWriter interface {
	sqlReader
	sqlExecer
}

func newID(prefix string) (string, error) {
	var b [12]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", fmt.Errorf("random id: %w", err)
	}
	return prefix + "_" + hex.EncodeToString(b[:]), nil
}

func validOpaqueID(value string) bool {
	if len(value) == 0 || len(value) > 160 {
		return false
	}
	for _, character := range value {
		if character != '_' && character != '-' && (character < '0' || character > '9') &&
			(character < 'A' || character > 'Z') && (character < 'a' || character > 'z') {
			return false
		}
	}
	return true
}

// PostgreSQL stores TIMESTAMPTZ with microsecond precision. Canonicalizing at
// the Store boundary keeps persisted timestamps, hashes, and encrypted AAD on
// one exact representation.
func databaseTime(t time.Time) time.Time {
	return t.UTC().Truncate(time.Microsecond)
}

// canonicalTime is reserved for protocol and cryptographic boundaries that
// deliberately include a timestamp as text. PostgreSQL queries use time.Time.
func canonicalTime(t time.Time) string {
	return databaseTime(t).Format(time.RFC3339Nano)
}

func dbTimePtr(t *time.Time) any {
	if t == nil {
		return nil
	}
	return databaseTime(*t)
}

func readTime(raw time.Time) (time.Time, error) {
	if raw.IsZero() {
		return time.Time{}, errors.New("stored timestamp is zero")
	}
	return databaseTime(raw), nil
}

func parseDBAddress(raw []byte) (netip.Addr, bool) {
	value := strings.TrimSpace(string(raw))
	if address, err := netip.ParseAddr(value); err == nil {
		return address.Unmap(), true
	}
	prefix, err := netip.ParsePrefix(value)
	if err != nil {
		return netip.Addr{}, false
	}
	return prefix.Addr().Unmap(), true
}

func timePtr(raw sql.NullTime) (*time.Time, error) {
	if !raw.Valid {
		return nil, nil
	}
	t, err := readTime(raw.Time)
	if err != nil {
		return nil, err
	}
	return &t, nil
}

func nullString(raw string) any {
	if raw == "" {
		return nil
	}
	return raw
}

// databaseError keeps PostgreSQL diagnostics available without including row
// values or SQL in the error text used by application logs.
type databaseError struct {
	cause *pgconn.PgError
	kind  error
}

func (err *databaseError) Error() string {
	return fmt.Sprintf("database failure: SQLSTATE=%s constraint=%q", err.cause.Code, err.cause.ConstraintName)
}

func (err *databaseError) Unwrap() error { return err.cause }

func (err *databaseError) Is(target error) bool {
	return err.kind != nil && errors.Is(err.kind, target)
}

func dbError(err error) error {
	postgresErr, ok := errors.AsType[*pgconn.PgError](err)
	if !ok {
		return err
	}
	classified := &databaseError{cause: postgresErr}
	switch postgresErr.Code {
	case "23505", "23P01":
		classified.kind = ErrConflict
		if postgresErr.ConstraintName == "idx_hosts_active_native_machine" || postgresErr.ConstraintName == "idx_hosts_active_pve_node" {
			classified.kind = ErrHostAlreadyManaged
		}
	case "23503":
		classified.kind = ErrInvalid
	case "53000":
		switch postgresErr.Message {
		case "Host managed NIC capacity exceeded", "bridge managed NIC capacity exceeded":
			classified.kind = ErrCapacity
		}
	}
	return classified
}

func rollback(tx interface{ Rollback() error }) {
	_ = tx.Rollback()
}

func errorsIsNoRows(err error) bool {
	return errors.Is(err, sql.ErrNoRows)
}
