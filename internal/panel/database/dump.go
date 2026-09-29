package database

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
)

const maximumCommandError = 32 << 10

// Versions returns the server major and installed TimescaleDB extension version.
func Versions(ctx context.Context, db *sql.DB) (postgresMajor, timescale string, err error) {
	var serverNumber int
	if db == nil {
		return "", "", errors.New("PostgreSQL database is required")
	}
	if err := db.QueryRowContext(ctx, `SELECT current_setting('server_version_num')::integer,
		(SELECT extversion FROM pg_extension WHERE extname = 'timescaledb')`).Scan(&serverNumber, &timescale); err != nil {
		return "", "", fmt.Errorf("read database versions: %w", err)
	}
	return strconv.Itoa(serverNumber / 10000), timescale, nil
}

// Dump writes one PostgreSQL custom-format snapshot to a new regular file.
func Dump(ctx context.Context, cfg Config, destination string) error {
	if !filepath.IsAbs(destination) || filepath.Clean(destination) != destination {
		return errors.New("database dump destination must be a clean absolute path")
	}
	if _, err := os.Lstat(destination); !errors.Is(err, os.ErrNotExist) {
		if err == nil {
			return errors.New("database dump destination already exists")
		}
		return fmt.Errorf("inspect database dump destination: %w", err)
	}
	err := withPasswordFile(cfg, filepath.Dir(destination), func(environment []string) error {
		command := exec.CommandContext(ctx, "pg_dump",
			"--host", cfg.Host, "--port", strconv.Itoa(cfg.Port), "--username", cfg.User,
			"--dbname", cfg.Name, "--format=custom", "--compress=6", "--no-privileges",
			"--file", destination,
		)
		return runPostgreSQLCommand(command, environment)
	})
	if err != nil {
		_ = os.Remove(destination)
		return fmt.Errorf("pg_dump: %w", err)
	}
	if err := os.Chmod(destination, 0o600); err != nil {
		_ = os.Remove(destination)
		return fmt.Errorf("secure database dump: %w", err)
	}
	return nil
}

// RestoreDump imports a custom archive into an empty PostgreSQL database using
// the TimescaleDB restore protocol. The explicit administrative credential
// owns schema objects; the runtime role receives only serving privileges after
// post-restore maintenance succeeds.
func RestoreDump(ctx context.Context, runtime, admin Config, path string) error {
	if err := CheckDump(ctx, path); err != nil {
		return err
	}
	if runtime.Name == "" || runtime.Name != admin.Name {
		return errors.New("restore runtime and administrative database must match")
	}
	db, err := openSQL(ctx, admin)
	if err != nil {
		return err
	}
	if _, err := db.ExecContext(ctx, `CREATE EXTENSION IF NOT EXISTS timescaledb`); err != nil {
		_ = db.Close()
		return fmt.Errorf("enable TimescaleDB in restore database: %w", err)
	}
	if err := db.Close(); err != nil {
		return err
	}
	db, err = openSQL(ctx, admin)
	if err != nil {
		return err
	}
	if _, err := db.ExecContext(ctx, `SELECT timescaledb_pre_restore()`); err != nil {
		_ = db.Close()
		return fmt.Errorf("prepare TimescaleDB restore: %w", err)
	}
	if err := db.Close(); err != nil {
		return err
	}
	err = withPasswordFile(admin, "", func(environment []string) error {
		command := exec.CommandContext(ctx, "pg_restore",
			"--host", runtime.Host, "--port", strconv.Itoa(runtime.Port), "--username", admin.User,
			"--dbname", runtime.Name, "--exit-on-error", "--single-transaction",
			"--no-privileges", "--no-comments", path,
		)
		return runPostgreSQLCommand(command, environment)
	})
	if err != nil {
		return fmt.Errorf("pg_restore: %w", err)
	}
	db, err = openSQL(ctx, admin)
	if err != nil {
		return err
	}
	defer db.Close()
	if _, err := db.ExecContext(ctx, `SELECT timescaledb_post_restore()`); err != nil {
		return fmt.Errorf("finish TimescaleDB restore: %w", err)
	}
	if err := GrantRuntime(ctx, db, runtime.User); err != nil {
		return fmt.Errorf("restore runtime database privileges: %w", err)
	}
	return nil
}

// CheckDump verifies that pg_restore can parse the complete custom archive.
func CheckDump(ctx context.Context, path string) error {
	command := exec.CommandContext(ctx, "pg_restore", "--list", path)
	var stderr bytes.Buffer
	command.Stdout = io.Discard
	command.Stderr = &limitedBuffer{buffer: &stderr, remaining: maximumCommandError}
	if err := command.Run(); err != nil {
		return fmt.Errorf("pg_restore archive check: %w: %s", err, strings.TrimSpace(stderr.String()))
	}
	return nil
}

func withPasswordFile(cfg Config, directory string, run func([]string) error) (returnErr error) {
	file, err := os.CreateTemp(directory, ".virtoka-pgpass-")
	if err != nil {
		return fmt.Errorf("create temporary PostgreSQL credential file: %w", err)
	}
	path := file.Name()
	defer func() { returnErr = errors.Join(returnErr, os.Remove(path)) }()
	if err := file.Chmod(0o600); err != nil {
		_ = file.Close()
		return err
	}
	escape := func(value string) string {
		value = strings.ReplaceAll(value, `\`, `\\`)
		return strings.ReplaceAll(value, ":", `\:`)
	}
	line := strings.Join([]string{escape(cfg.Host), strconv.Itoa(cfg.Port), escape(cfg.Name), escape(cfg.User), escape(cfg.Password)}, ":") + "\n"
	if _, err := file.WriteString(line); err != nil {
		_ = file.Close()
		return err
	}
	if err := file.Sync(); err != nil {
		_ = file.Close()
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	return run(databaseEnvironment(path, cfg.SSLMode))
}

func databaseEnvironment(passwordFile, sslMode string) []string {
	environment := make([]string, 0, len(os.Environ())+2)
	for _, value := range os.Environ() {
		key, _, _ := strings.Cut(value, "=")
		switch key {
		case "PGPASSWORD", "PGPASSFILE", "PGSSLMODE":
			continue
		}
		environment = append(environment, value)
	}
	environment = append(environment, "PGPASSFILE="+passwordFile, "PGSSLMODE="+sslMode)
	return environment
}

func runPostgreSQLCommand(command *exec.Cmd, environment []string) error {
	command.Env = environment
	var stderr bytes.Buffer
	command.Stderr = &limitedBuffer{buffer: &stderr, remaining: maximumCommandError}
	if err := command.Run(); err != nil {
		message := strings.TrimSpace(stderr.String())
		if message == "" {
			return err
		}
		return fmt.Errorf("%w: %s", err, message)
	}
	return nil
}

type limitedBuffer struct {
	buffer    *bytes.Buffer
	remaining int
}

func (writer *limitedBuffer) Write(value []byte) (int, error) {
	length := len(value)
	if writer.remaining > 0 {
		kept := min(length, writer.remaining)
		_, _ = writer.buffer.Write(value[:kept])
		writer.remaining -= kept
	}
	return length, nil
}
