// Package webtls owns the directly served browser certificate lifecycle.
package webtls

import (
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"sync"
	"time"

	"golang.org/x/sys/unix"
)

const maximumPEMSize = 1 << 20

// Manager atomically replaces a validated certificate while retaining a
// failed reload as an explicit readiness error. It never falls back to HTTP.
type Manager struct {
	certificatePath string
	keyPath         string
	hostname        string

	mu          sync.RWMutex
	certificate tls.Certificate
	healthErr   error
}

// New loads and validates the configured certificate and private key.
func New(certificatePath, keyPath, origin string) (*Manager, error) {
	parsed, err := url.Parse(origin)
	if err != nil || parsed.Scheme != "https" || parsed.Hostname() == "" {
		return nil, fmt.Errorf("TLS origin must be an HTTPS origin")
	}
	manager := &Manager{certificatePath: certificatePath, keyPath: keyPath, hostname: parsed.Hostname()}
	certificate, err := load(certificatePath, keyPath, manager.hostname, time.Now().UTC())
	if err != nil {
		return nil, err
	}
	manager.certificate = certificate
	return manager, nil
}

// Config returns a TLS 1.3-only server configuration backed by the current
// validated certificate.
func (manager *Manager) Config() *tls.Config {
	return &tls.Config{
		MinVersion: tls.VersionTLS13,
		GetCertificate: func(*tls.ClientHelloInfo) (*tls.Certificate, error) {
			manager.mu.RLock()
			defer manager.mu.RUnlock()
			certificate := manager.certificate
			return &certificate, nil
		},
	}
}

// Reload validates both files before atomically replacing the certificate.
// A failure leaves the last certificate serving but makes readiness fail.
func (manager *Manager) Reload() error {
	certificate, err := load(manager.certificatePath, manager.keyPath, manager.hostname, time.Now().UTC())
	manager.mu.Lock()
	defer manager.mu.Unlock()
	manager.healthErr = err
	if err == nil {
		manager.certificate = certificate
	}
	return err
}

// Health reports reload failures and validity changes after startup.
func (manager *Manager) Health(now time.Time) error {
	manager.mu.RLock()
	defer manager.mu.RUnlock()
	if manager.healthErr != nil {
		return fmt.Errorf("TLS certificate reload: %w", manager.healthErr)
	}
	leaf := manager.certificate.Leaf
	if leaf == nil || now.UTC().Before(leaf.NotBefore) || !now.UTC().Before(leaf.NotAfter) {
		return fmt.Errorf("TLS certificate is not currently valid")
	}
	return nil
}

func load(certificatePath, keyPath, hostname string, now time.Time) (tls.Certificate, error) {
	certificatePEM, err := readRegular(certificatePath, false)
	if err != nil {
		return tls.Certificate{}, fmt.Errorf("TLS certificate: %w", err)
	}
	keyPEM, err := readRegular(keyPath, true)
	if err != nil {
		return tls.Certificate{}, fmt.Errorf("TLS private key: %w", err)
	}
	pair, err := tls.X509KeyPair(certificatePEM, keyPEM)
	if err != nil {
		return tls.Certificate{}, fmt.Errorf("TLS certificate and private key do not form a valid pair")
	}
	if len(pair.Certificate) == 0 {
		return tls.Certificate{}, fmt.Errorf("TLS certificate chain is empty")
	}
	leaf, err := x509.ParseCertificate(pair.Certificate[0])
	if err != nil {
		return tls.Certificate{}, fmt.Errorf("parse TLS leaf certificate: %w", err)
	}
	if now.Before(leaf.NotBefore) {
		return tls.Certificate{}, fmt.Errorf("TLS certificate is not valid before %s", leaf.NotBefore.UTC().Format(time.RFC3339))
	}
	if !now.Before(leaf.NotAfter) {
		return tls.Certificate{}, fmt.Errorf("TLS certificate expired at %s", leaf.NotAfter.UTC().Format(time.RFC3339))
	}
	if err := leaf.VerifyHostname(hostname); err != nil {
		return tls.Certificate{}, fmt.Errorf("TLS certificate does not cover origin host %q", hostname)
	}
	pair.Leaf = leaf
	return pair, nil
}

func readRegular(path string, private bool) (_ []byte, returnErr error) {
	fd, err := unix.Open(path, unix.O_RDONLY|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0)
	if err != nil {
		return nil, fmt.Errorf("open %s: %w", filepath.Base(path), err)
	}
	file := os.NewFile(uintptr(fd), path)
	defer func() { returnErr = errors.Join(returnErr, file.Close()) }()
	info, err := file.Stat()
	if err != nil {
		return nil, fmt.Errorf("inspect %s: %w", filepath.Base(path), err)
	}
	if !info.Mode().IsRegular() || info.Size() < 1 || info.Size() > maximumPEMSize {
		return nil, fmt.Errorf("%s must be a non-empty bounded regular file", path)
	}
	if private && info.Mode().Perm()&0o027 != 0 {
		return nil, fmt.Errorf("%s permits group write or other-user access", path)
	}
	raw, err := io.ReadAll(io.LimitReader(file, maximumPEMSize+1))
	if err != nil || len(raw) > maximumPEMSize {
		return nil, fmt.Errorf("read %s", filepath.Base(path))
	}
	return raw, nil
}
