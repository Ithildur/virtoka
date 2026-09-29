// Package config owns the small, startup-only TOML contract.
package config

import (
	"errors"
	"fmt"
	"net"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/BurntSushi/toml"
	"github.com/Ithildur/EiluneKit/logging"
	"golang.org/x/sys/unix"
)

const DefaultConfigPath = "configs/virtoka.toml"

// Config contains only values required before the platform database can be
// opened. Business policy belongs in the audited database settings model.
type Config struct {
	Database DatabaseConfig
	Log      LogConfig
	HTTP     HTTPConfig
	Metrics  MetricsConfig
	Control  ControlConfig
	Release  ReleaseConfig
}

type DatabaseConfig struct {
	Host              string
	Port              int
	Name              string
	User              string
	PasswordFile      string
	SSLMode           string
	CredentialKeyPath string
}

type LogConfig struct {
	Level  logging.Level
	Format logging.Format
}

type HTTPConfig struct {
	Listen            string
	Origin            string
	StaticDir         string
	TLSCertPath       string
	TLSKeyPath        string
	TrustedProxyCIDRs []string
}

// MetricsConfig is the optional loopback-only Prometheus listener. An empty
// listen address disables operational metrics.
type MetricsConfig struct {
	Listen string
}

// ControlConfig is the Node-initiated mTLS gRPC listener and the exact
// endpoint written into Node installations.
type ControlConfig struct {
	Listen         string
	Advertise      string
	ServerName     string
	CACertPath     string
	CAKeyPath      string
	ServerCertPath string
	ServerKeyPath  string
}

type ReleaseConfig struct {
	BundleRoot string
}

type fileConfig struct {
	Database fileDatabaseConfig `toml:"database"`
	Log      fileLogConfig      `toml:"log"`
	HTTP     fileHTTPConfig     `toml:"http"`
	Metrics  fileMetricsConfig  `toml:"metrics"`
	Control  fileControlConfig  `toml:"control"`
	Release  fileReleaseConfig  `toml:"release"`
}

type fileDatabaseConfig struct {
	Host              string `toml:"host"`
	Port              int    `toml:"port"`
	Name              string `toml:"name"`
	User              string `toml:"user"`
	PasswordFile      string `toml:"password_file"`
	SSLMode           string `toml:"ssl_mode"`
	CredentialKeyPath string `toml:"credential_key_path"`
}

type fileLogConfig struct {
	Level  string `toml:"level"`
	Format string `toml:"format"`
}

type fileHTTPConfig struct {
	Listen            string   `toml:"listen"`
	Origin            string   `toml:"origin"`
	StaticDir         string   `toml:"static_dir"`
	TLSCertPath       string   `toml:"tls_cert_path"`
	TLSKeyPath        string   `toml:"tls_key_path"`
	TrustedProxyCIDRs []string `toml:"trusted_proxy_cidrs"`
}

type fileMetricsConfig struct {
	Listen string `toml:"listen"`
}

type fileControlConfig struct {
	Listen         string `toml:"listen"`
	Advertise      string `toml:"advertise"`
	ServerName     string `toml:"server_name"`
	CACertPath     string `toml:"ca_cert_path"`
	CAKeyPath      string `toml:"ca_key_path"`
	ServerCertPath string `toml:"server_cert_path"`
	ServerKeyPath  string `toml:"server_key_path"`
}

type fileReleaseConfig struct {
	BundleRoot string `toml:"bundle_root"`
}

// Load reads one TOML source. There are deliberately no environment or CLI
// aliases for individual settings.
func Load(path string) (Config, error) {
	cfg := defaultConfig()
	resolved, explicit, err := configPath(path)
	if err != nil {
		return Config{}, err
	}
	if err := applyFile(&cfg, resolved, explicit); err != nil {
		return Config{}, err
	}
	if err := Validate(cfg); err != nil {
		return Config{}, err
	}
	return cfg, nil
}

func defaultConfig() Config {
	return Config{
		Database: DatabaseConfig{
			Host:              "127.0.0.1",
			Port:              5432,
			Name:              "virtoka",
			User:              "virtoka",
			PasswordFile:      "data/database.password",
			SSLMode:           "disable",
			CredentialKeyPath: "data/credential.keyring",
		},
		Log: LogConfig{Level: logging.LevelInfo, Format: logging.FormatText},
		HTTP: HTTPConfig{
			Listen: "127.0.0.1:18006", Origin: "https://127.0.0.1:18006",
			StaticDir: "web/dist",
		},
		Control: ControlConfig{
			Listen: "127.0.0.1:18007", Advertise: "127.0.0.1:18007", ServerName: "virtoka-control",
			CACertPath: "data/control/ca.pem", CAKeyPath: "data/control/ca.key",
			ServerCertPath: "data/control/server.pem", ServerKeyPath: "data/control/server.key",
		},
		Release: ReleaseConfig{BundleRoot: "."},
	}
}

func configPath(path string) (string, bool, error) {
	if path == "" {
		return DefaultConfigPath, false, nil
	}
	value, err := requiredText(path, "config path")
	return value, true, err
}

// ResolvePath returns the main configuration path selected by the command.
func ResolvePath(path string) (string, error) {
	value, _, err := configPath(path)
	return value, err
}

// Validate checks cross-field startup invariants.
func Validate(cfg Config) error {
	for label, value := range map[string]string{
		"database.password_file":       cfg.Database.PasswordFile,
		"database.credential_key_path": cfg.Database.CredentialKeyPath,
		"http.static_dir":              cfg.HTTP.StaticDir,
		"control.ca_cert_path":         cfg.Control.CACertPath,
		"control.ca_key_path":          cfg.Control.CAKeyPath,
		"control.server_cert_path":     cfg.Control.ServerCertPath,
		"control.server_key_path":      cfg.Control.ServerKeyPath,
		"release.bundle_root":          cfg.Release.BundleRoot,
	} {
		if err := safePath(value, label); err != nil {
			return err
		}
	}
	if !validDatabaseHost(cfg.Database.Host) {
		return fmt.Errorf("database.host must be a canonical IPv4 address or lowercase DNS name")
	}
	if cfg.Database.Port < 1 || cfg.Database.Port > 65535 {
		return fmt.Errorf("database.port must be between 1 and 65535")
	}
	if !validDatabaseIdentifier(cfg.Database.Name) {
		return fmt.Errorf("database.name must be a lowercase PostgreSQL identifier")
	}
	if !validDatabaseIdentifier(cfg.Database.User) {
		return fmt.Errorf("database.user must be a lowercase PostgreSQL identifier")
	}
	switch cfg.Database.SSLMode {
	case "disable", "require", "verify-ca", "verify-full":
	default:
		return fmt.Errorf("database.ssl_mode must be disable, require, verify-ca, or verify-full")
	}
	controlHost, controlPort, err := net.SplitHostPort(cfg.Control.Listen)
	if err != nil || net.ParseIP(controlHost) == nil || !validTCPPort(controlPort) {
		return fmt.Errorf("control.listen must be an explicit TCP IP address and port")
	}
	advertiseHost, advertisePort, err := net.SplitHostPort(cfg.Control.Advertise)
	if err != nil || !validControlHost(advertiseHost) || !validTCPPort(advertisePort) {
		return fmt.Errorf("control.advertise must be an exact host and TCP port")
	}
	if !validControlServerName(cfg.Control.ServerName) {
		return fmt.Errorf("control.server_name must be a lowercase DNS name")
	}
	host, httpPort, err := net.SplitHostPort(cfg.HTTP.Listen)
	if err != nil || net.ParseIP(host) == nil || !validTCPPort(httpPort) {
		return fmt.Errorf("http.listen must be an explicit IP address and port")
	}
	origin, err := url.Parse(cfg.HTTP.Origin)
	if err != nil || origin.Host == "" || origin.User != nil || origin.Path != "" ||
		origin.RawQuery != "" || origin.Fragment != "" ||
		(origin.Scheme != "http" && origin.Scheme != "https") {
		return fmt.Errorf("http.origin must be an exact http(s) origin without a path")
	}
	listenIP := net.ParseIP(host)
	loopback := listenIP.IsLoopback()
	if origin.Scheme != "https" {
		return fmt.Errorf("http.origin must use HTTPS")
	}
	if loopback {
		if cfg.HTTP.TLSCertPath != "" || cfg.HTTP.TLSKeyPath != "" {
			return fmt.Errorf("loopback proxy mode must terminate TLS at the trusted proxy")
		}
		if len(cfg.HTTP.TrustedProxyCIDRs) == 0 {
			return fmt.Errorf("loopback proxy mode requires http.trusted_proxy_cidrs")
		}
	} else {
		if cfg.HTTP.TLSCertPath == "" || cfg.HTTP.TLSKeyPath == "" {
			return fmt.Errorf("non-loopback listen requires HTTPS and both TLS files")
		}
		if err := safePath(cfg.HTTP.TLSCertPath, "http.tls_cert_path"); err != nil {
			return err
		}
		if err := safePath(cfg.HTTP.TLSKeyPath, "http.tls_key_path"); err != nil {
			return err
		}
		if len(cfg.HTTP.TrustedProxyCIDRs) != 0 {
			return fmt.Errorf("trusted proxies are only supported with a loopback listen")
		}
	}
	seen := make(map[netip.Prefix]struct{}, len(cfg.HTTP.TrustedProxyCIDRs))
	for _, raw := range cfg.HTTP.TrustedProxyCIDRs {
		prefix, err := trustedProxyPrefix(raw)
		if err != nil {
			return err
		}
		if _, exists := seen[prefix]; exists {
			return fmt.Errorf("http.trusted_proxy_cidrs contains duplicate %s", prefix)
		}
		seen[prefix] = struct{}{}
	}
	if cfg.Metrics.Listen != "" {
		host, port, err := net.SplitHostPort(cfg.Metrics.Listen)
		address := net.ParseIP(host)
		if err != nil || address == nil || !address.IsLoopback() || !validTCPPort(port) {
			return fmt.Errorf("metrics.listen must be empty or an explicit loopback IP address and port")
		}
	}
	return nil
}

// TrustedProxyPrefixes parses the already validated loopback proxy allowlist.
func (cfg HTTPConfig) TrustedProxyPrefixes() []netip.Prefix {
	prefixes := make([]netip.Prefix, 0, len(cfg.TrustedProxyCIDRs))
	for _, raw := range cfg.TrustedProxyCIDRs {
		prefix, err := netip.ParsePrefix(raw)
		if err == nil {
			prefixes = append(prefixes, prefix.Masked())
		}
	}
	return prefixes
}

func trustedProxyPrefix(raw string) (netip.Prefix, error) {
	if raw == "" || strings.TrimSpace(raw) != raw {
		return netip.Prefix{}, fmt.Errorf("http.trusted_proxy_cidrs entries must be non-empty and trimmed")
	}
	prefix, err := netip.ParsePrefix(raw)
	if err != nil || prefix.String() != raw {
		return netip.Prefix{}, fmt.Errorf("http.trusted_proxy_cidrs entry %q must be a canonical CIDR", raw)
	}
	prefix = prefix.Masked()
	address := prefix.Addr()
	allLoopback := address.Is4() && prefix.Bits() >= 8 && address.As4()[0] == 127 ||
		address.Is6() && prefix.Bits() == 128 && address.IsLoopback()
	if !allLoopback {
		return netip.Prefix{}, fmt.Errorf("http.trusted_proxy_cidrs entry %q is not entirely loopback", raw)
	}
	return prefix, nil
}

func applyFile(cfg *Config, path string, explicit bool) (err error) {
	fd, err := unix.Open(path, unix.O_RDONLY|unix.O_CLOEXEC|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) && !explicit {
			return nil
		}
		return fmt.Errorf("%s: %w", path, err)
	}
	file := os.NewFile(uintptr(fd), path)
	defer func() {
		if closeErr := file.Close(); closeErr != nil {
			err = errors.Join(err, fmt.Errorf("%s: close config: %w", path, closeErr))
		}
	}()
	info, err := file.Stat()
	if err != nil {
		return fmt.Errorf("%s: inspect config: %w", path, err)
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("%s: config must be a regular file", path)
	}
	if permissions := info.Mode().Perm(); permissions&0o037 != 0 {
		return fmt.Errorf("%s: config permissions %04o allow group write/execute or other-user access", path, permissions)
	}
	var raw fileConfig
	meta, err := toml.NewDecoder(file).Decode(&raw)
	if err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	if undecoded := meta.Undecoded(); len(undecoded) != 0 {
		return fmt.Errorf("%s: unknown config key %s", path, undecoded[0].String())
	}
	setText := func(key string, destination *string, value string) error {
		parts := strings.Split(key, ".")
		if !meta.IsDefined(parts...) {
			return nil
		}
		validated, err := requiredText(value, key)
		if err != nil {
			return err
		}
		*destination = validated
		return nil
	}
	if err := setText("database.host", &cfg.Database.Host, raw.Database.Host); err != nil {
		return err
	}
	if meta.IsDefined("database", "port") {
		cfg.Database.Port = raw.Database.Port
	}
	if err := setText("database.name", &cfg.Database.Name, raw.Database.Name); err != nil {
		return err
	}
	if err := setText("database.user", &cfg.Database.User, raw.Database.User); err != nil {
		return err
	}
	if err := setText("database.password_file", &cfg.Database.PasswordFile, raw.Database.PasswordFile); err != nil {
		return err
	}
	if err := setText("database.ssl_mode", &cfg.Database.SSLMode, raw.Database.SSLMode); err != nil {
		return err
	}
	if err := setText("database.credential_key_path", &cfg.Database.CredentialKeyPath, raw.Database.CredentialKeyPath); err != nil {
		return err
	}
	if meta.IsDefined("log", "level") {
		level, err := parseLogLevel(raw.Log.Level)
		if err != nil {
			return err
		}
		cfg.Log.Level = level
	}
	if meta.IsDefined("log", "format") {
		format, err := parseLogFormat(raw.Log.Format)
		if err != nil {
			return err
		}
		cfg.Log.Format = format
	}
	for _, field := range []struct {
		key   string
		dest  *string
		value string
	}{
		{"http.listen", &cfg.HTTP.Listen, raw.HTTP.Listen},
		{"http.origin", &cfg.HTTP.Origin, raw.HTTP.Origin},
		{"http.static_dir", &cfg.HTTP.StaticDir, raw.HTTP.StaticDir},
		{"control.listen", &cfg.Control.Listen, raw.Control.Listen},
		{"control.advertise", &cfg.Control.Advertise, raw.Control.Advertise},
		{"control.server_name", &cfg.Control.ServerName, raw.Control.ServerName},
		{"control.ca_cert_path", &cfg.Control.CACertPath, raw.Control.CACertPath},
		{"control.ca_key_path", &cfg.Control.CAKeyPath, raw.Control.CAKeyPath},
		{"control.server_cert_path", &cfg.Control.ServerCertPath, raw.Control.ServerCertPath},
		{"control.server_key_path", &cfg.Control.ServerKeyPath, raw.Control.ServerKeyPath},
		{"release.bundle_root", &cfg.Release.BundleRoot, raw.Release.BundleRoot},
	} {
		if err := setText(field.key, field.dest, field.value); err != nil {
			return err
		}
	}
	if meta.IsDefined("http", "tls_cert_path") {
		cfg.HTTP.TLSCertPath = strings.TrimSpace(raw.HTTP.TLSCertPath)
	}
	if meta.IsDefined("http", "tls_key_path") {
		cfg.HTTP.TLSKeyPath = strings.TrimSpace(raw.HTTP.TLSKeyPath)
	}
	if meta.IsDefined("http", "trusted_proxy_cidrs") {
		cfg.HTTP.TrustedProxyCIDRs = append([]string(nil), raw.HTTP.TrustedProxyCIDRs...)
	}
	if meta.IsDefined("metrics", "listen") {
		listen := raw.Metrics.Listen
		if strings.TrimSpace(listen) != listen || strings.ContainsAny(listen, "\x00\r\n") {
			return fmt.Errorf("metrics.listen must be empty or trimmed and single-line")
		}
		cfg.Metrics.Listen = listen
	}
	return nil
}

func validDatabaseHost(value string) bool {
	if address := net.ParseIP(value); address != nil {
		return address.To4() != nil && address.String() == value
	}
	return validControlServerName(value)
}

func validDatabaseIdentifier(value string) bool {
	if value == "" || len(value) > 63 || value[0] < 'a' || value[0] > 'z' {
		return false
	}
	for _, character := range value[1:] {
		if character != '_' && (character < 'a' || character > 'z') && (character < '0' || character > '9') {
			return false
		}
	}
	return true
}

func validControlServerName(value string) bool {
	if value == "" || strings.TrimSpace(value) != value || len(value) > 253 || strings.ContainsAny(value, "/:\x00\r\n") {
		return false
	}
	for _, label := range strings.Split(value, ".") {
		if label == "" || len(label) > 63 || strings.HasPrefix(label, "-") || strings.HasSuffix(label, "-") {
			return false
		}
		for _, character := range label {
			if character != '-' && (character < 'a' || character > 'z') && (character < '0' || character > '9') {
				return false
			}
		}
	}
	return true
}

func validControlHost(value string) bool {
	if address, err := netip.ParseAddr(value); err == nil {
		return address.Zone() == "" && address.String() == value
	}
	return validControlServerName(value)
}

func validTCPPort(value string) bool {
	port, err := strconv.ParseUint(value, 10, 16)
	return err == nil && port != 0 && strconv.FormatUint(port, 10) == value
}

func requiredText(value, label string) (string, error) {
	if value == "" || strings.TrimSpace(value) != value || strings.ContainsAny(value, "\x00\r\n") {
		return "", fmt.Errorf("%s must be non-empty, trimmed, and single-line", label)
	}
	return value, nil
}

func safePath(value, label string) error {
	if _, err := requiredText(value, label); err != nil {
		return err
	}
	if filepath.Clean(value) != value || value == "." && label != "release.bundle_root" ||
		strings.HasPrefix(value, ".."+string(filepath.Separator)) {
		return fmt.Errorf("%s must be a clean path without parent traversal", label)
	}
	return nil
}

func parseLogLevel(value string) (logging.Level, error) {
	switch value {
	case "debug":
		return logging.LevelDebug, nil
	case "info":
		return logging.LevelInfo, nil
	case "warn":
		return logging.LevelWarn, nil
	case "error":
		return logging.LevelError, nil
	default:
		return 0, fmt.Errorf("log.level must be debug, info, warn, or error")
	}
}

func parseLogFormat(value string) (logging.Format, error) {
	switch value {
	case "text":
		return logging.FormatText, nil
	case "json":
		return logging.FormatJSON, nil
	default:
		return "", fmt.Errorf("log.format must be text or json")
	}
}
