// Package database owns the Panel PostgreSQL connection and migration boundary.
package database

import (
	"context"
	"database/sql"
	"fmt"
	"log/slog"
	"net/url"
	"strconv"
	"time"

	kitgorm "github.com/Ithildur/EiluneKit/postgres/gorm"
	platformconfig "github.com/Ithildur/virtoka/internal/panel/config"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

const (
	defaultMaxOpenConns     = 16
	defaultMaxIdleConns     = 8
	defaultConnMaxLifetime  = 30 * time.Minute
	defaultConnectTimeout   = 10 * time.Second
	defaultStatementTimeout = 2 * time.Minute
	defaultLockTimeout      = 15 * time.Second
	defaultIdleTxTimeout    = 2 * time.Minute
	adminStatementTimeout   = 30 * time.Minute
	adminIdleTxTimeout      = 10 * time.Minute
)

// Config contains the startup-only PostgreSQL connection contract.
type Config struct {
	Host                   string
	Port                   int
	User                   string
	Password               string
	Name                   string
	SSLMode                string
	ConnectTimeout         time.Duration
	StatementTimeout       time.Duration
	LockTimeout            time.Duration
	IdleTransactionTimeout time.Duration
}

// ResolveConfig loads the private password file without placing the secret in
// ordinary application configuration.
func ResolveConfig(cfg platformconfig.DatabaseConfig) (Config, error) {
	password, err := ReadPassword(cfg.PasswordFile)
	if err != nil {
		return Config{}, err
	}
	return Config{
		Host: cfg.Host, Port: cfg.Port, User: cfg.User, Password: password,
		Name: cfg.Name, SSLMode: cfg.SSLMode,
		ConnectTimeout: defaultConnectTimeout, StatementTimeout: defaultStatementTimeout,
		LockTimeout: defaultLockTimeout, IdleTransactionTimeout: defaultIdleTxTimeout,
	}, nil
}

// ResolveAdminConfig builds the explicit root-only migration and restore
// connection without adding an administrative credential to ordinary config.
func ResolveAdminConfig(cfg platformconfig.DatabaseConfig, user, passwordFile string) (Config, error) {
	if !databaseIdentifier.MatchString(user) {
		return Config{}, fmt.Errorf("PostgreSQL administrative role is invalid")
	}
	password, err := ReadPassword(passwordFile)
	if err != nil {
		return Config{}, err
	}
	return Config{
		Host: cfg.Host, Port: cfg.Port, User: user, Password: password,
		Name: cfg.Name, SSLMode: cfg.SSLMode,
		ConnectTimeout: defaultConnectTimeout, StatementTimeout: adminStatementTimeout,
		LockTimeout: defaultLockTimeout, IdleTransactionTimeout: adminIdleTxTimeout,
	}, nil
}

// Pool owns one GORM PostgreSQL connection and its underlying database/sql pool.
// A Pool must be created by Open; its handles remain valid after Close and
// report closed-database errors when used for new queries.
type Pool struct {
	orm *gorm.DB
	sql *sql.DB
}

// Open connects to PostgreSQL and verifies the connection before returning.
func Open(ctx context.Context, cfg Config, logger *slog.Logger) (*Pool, error) {
	cfg = withTimeoutDefaults(cfg)
	dsn, err := connectionDSN(cfg)
	if err != nil {
		return nil, fmt.Errorf("build PostgreSQL connection: %w", err)
	}
	orm, err := gorm.Open(postgres.New(postgres.Config{
		DSN: dsn,
	}), &gorm.Config{
		DisableAutomaticPing: true,
		Logger: kitgorm.NewLogger(kitgorm.LogOptions{
			Logger: logger, Level: slog.LevelWarn, IgnoreRecordNotFound: true,
		}),
	})
	if err != nil {
		return nil, fmt.Errorf("open PostgreSQL driver: %w", err)
	}
	sqlDB, err := orm.DB()
	if err != nil {
		return nil, fmt.Errorf("extract PostgreSQL pool: %w", err)
	}
	sqlDB.SetMaxOpenConns(defaultMaxOpenConns)
	sqlDB.SetMaxIdleConns(defaultMaxIdleConns)
	sqlDB.SetConnMaxLifetime(defaultConnMaxLifetime)
	connectCtx := ctx
	if _, hasDeadline := ctx.Deadline(); !hasDeadline {
		var cancel context.CancelFunc
		connectCtx, cancel = context.WithTimeout(ctx, cfg.ConnectTimeout)
		defer cancel()
	}
	if err := sqlDB.PingContext(connectCtx); err != nil {
		_ = sqlDB.Close()
		return nil, fmt.Errorf("connect PostgreSQL: %w", err)
	}
	return &Pool{orm: orm, sql: sqlDB}, nil
}

func withTimeoutDefaults(cfg Config) Config {
	if cfg.ConnectTimeout <= 0 {
		cfg.ConnectTimeout = defaultConnectTimeout
	}
	if cfg.StatementTimeout <= 0 {
		cfg.StatementTimeout = defaultStatementTimeout
	}
	if cfg.LockTimeout <= 0 {
		cfg.LockTimeout = defaultLockTimeout
	}
	if cfg.IdleTransactionTimeout <= 0 {
		cfg.IdleTransactionTimeout = defaultIdleTxTimeout
	}
	return cfg
}

func connectionDSN(cfg Config) (string, error) {
	base, err := kitgorm.BuildDSN(kitgorm.Config{
		Host: cfg.Host, Port: cfg.Port, User: cfg.User, Password: cfg.Password,
		Database: cfg.Name, SSLMode: cfg.SSLMode,
	})
	if err != nil {
		return "", err
	}
	parsed, err := url.Parse(base)
	if err != nil {
		return "", err
	}
	query := parsed.Query()
	query.Set("connect_timeout", strconv.FormatInt(max(1, int64((cfg.ConnectTimeout+time.Second-1)/time.Second)), 10))
	query.Set("statement_timeout", strconv.FormatInt(cfg.StatementTimeout.Milliseconds(), 10))
	query.Set("lock_timeout", strconv.FormatInt(cfg.LockTimeout.Milliseconds(), 10))
	query.Set("idle_in_transaction_session_timeout", strconv.FormatInt(cfg.IdleTransactionTimeout.Milliseconds(), 10))
	query.Set("application_name", "virtoka")
	parsed.RawQuery = query.Encode()
	return parsed.String(), nil
}

// ORM returns the GORM boundary for parameterized PostgreSQL queries.
func (p *Pool) ORM() *gorm.DB {
	return p.orm
}

// SQL returns the database/sql pool required by migrations and explicit SQL transactions.
func (p *Pool) SQL() *sql.DB {
	return p.sql
}

// Close releases the underlying PostgreSQL pool.
func (p *Pool) Close() error {
	return p.sql.Close()
}
