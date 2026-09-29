package imagecatalog

import (
	"bytes"
	"crypto/ed25519"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"github.com/BurntSushi/toml"
	"github.com/Ithildur/virtoka/internal/outbound"
	"golang.org/x/sys/unix"
)

// Config contains the R2 Catalog source, verification key, and image download origin.
type Config struct {
	PublicKey ed25519.PublicKey
	R2BaseURL *url.URL
}

// ConfigPath locates the image configuration beside the main Panel configuration.
func ConfigPath(mainConfigPath string) string {
	return filepath.Join(filepath.Dir(mainConfigPath), "os-images.toml")
}

// LoadConfig reads the optional, startup-only image configuration. A missing
// file returns a zero Config, disabling only the official subscription.
func LoadConfig(path string) (_ Config, returnErr error) {
	fd, err := unix.Open(path, unix.O_RDONLY|unix.O_CLOEXEC|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if errors.Is(err, os.ErrNotExist) {
		return Config{}, nil
	}
	if err != nil {
		return Config{}, fmt.Errorf("read OS image config %s: %w", path, err)
	}
	input := os.NewFile(uintptr(fd), path)
	defer func() { returnErr = errors.Join(returnErr, input.Close()) }()
	info, err := input.Stat()
	if err != nil {
		return Config{}, fmt.Errorf("%s: inspect config: %w", path, err)
	}
	if !info.Mode().IsRegular() || info.Mode().Perm()&0o022 != 0 {
		return Config{}, fmt.Errorf("%s: config must be a regular file without group or other write permission", path)
	}
	var file struct {
		PublicKeyPEM string `toml:"catalog_public_key_pem"`
		R2BaseURL    string `toml:"r2_base_url"`
	}
	meta, err := toml.NewDecoder(input).Decode(&file)
	if err != nil {
		return Config{}, fmt.Errorf("%s: %w", path, err)
	}
	if unknown := meta.Undecoded(); len(unknown) != 0 {
		return Config{}, fmt.Errorf("%s: unknown config key %s", path, unknown[0])
	}
	key, err := parseTrustKey([]byte(file.PublicKeyPEM))
	if err != nil {
		return Config{}, fmt.Errorf("%s: catalog_public_key_pem: %w", path, err)
	}
	origin, err := parseOrigin(file.R2BaseURL)
	if err != nil {
		return Config{}, fmt.Errorf("%s: r2_base_url: %w", path, err)
	}
	return Config{PublicKey: key, R2BaseURL: origin}, nil
}

func parseOrigin(raw string) (*url.URL, error) {
	canonical, err := outbound.ValidatePublicHTTPSURL(raw)
	if err != nil {
		return nil, err
	}
	origin, err := url.Parse(canonical)
	if err != nil || (origin.Path != "" && origin.Path != "/") || origin.RawQuery != "" || origin.ForceQuery {
		return nil, fmt.Errorf("expected a public HTTPS origin without a path or query")
	}
	origin.Path, origin.RawPath = "", ""
	origin.Host = strings.TrimSuffix(strings.ToLower(origin.Host), ":443")
	return origin, nil
}

func parseTrustKey(raw []byte) (ed25519.PublicKey, error) {
	block, rest := pem.Decode(raw)
	if block == nil || block.Type != "PUBLIC KEY" || len(bytes.TrimSpace(rest)) != 0 {
		return nil, fmt.Errorf("image catalog trust key is invalid")
	}
	parsed, err := x509.ParsePKIXPublicKey(block.Bytes)
	if err != nil {
		return nil, fmt.Errorf("parse image catalog trust key: %w", err)
	}
	publicKey, ok := parsed.(ed25519.PublicKey)
	if !ok || len(publicKey) != ed25519.PublicKeySize {
		return nil, fmt.Errorf("image catalog trust key is not Ed25519")
	}
	return publicKey, nil
}
