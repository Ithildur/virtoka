// Package controltls owns the private PKI used only by Panel-to-Node gRPC.
package controltls

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

const identityScheme = "spiffe"
const identityAuthority = "virtoka"

// Files are the complete on-disk Panel control identity. The CA key is an
// online signing key because Panel root is already inside the product trust
// boundary; filesystem permissions remain mandatory.
type Files struct {
	CACertificate     string
	CAKey             string
	ServerCertificate string
	ServerKey         string
}

// HostCertificate is transferred once through the pinned bootstrap SSH
// session. Panel never persists PrivateKey.
type HostCertificate struct {
	Certificate    []byte
	PrivateKey     []byte
	Fingerprint    string
	KeyFingerprint string
	Serial         string
	ExpiresAt      time.Time
}

// Authority signs exact per-Host client certificates.
type Authority struct {
	certificate *x509.Certificate
	privateKey  ed25519.PrivateKey
}

// Initialize creates a new Ed25519 CA and logical-name server certificate. It
// accepts an already complete, valid identity but never repairs a partial set.
func Initialize(files Files, serverName string) (bool, error) {
	if err := validateFiles(files); err != nil {
		return false, err
	}
	if !validServerName(serverName) {
		return false, fmt.Errorf("control TLS server name is invalid")
	}
	existing := 0
	for _, path := range []string{files.CACertificate, files.CAKey, files.ServerCertificate, files.ServerKey} {
		if _, err := os.Lstat(path); err == nil {
			existing++
		} else if !os.IsNotExist(err) {
			return false, fmt.Errorf("inspect control TLS file %s: %w", path, err)
		}
	}
	if existing != 0 {
		if existing != 4 {
			return false, fmt.Errorf("control TLS identity is incomplete")
		}
		if _, err := LoadAuthority(files.CACertificate, files.CAKey); err != nil {
			return false, err
		}
		if _, err := ServerConfig(files, serverName); err != nil {
			return false, err
		}
		return false, nil
	}
	for _, path := range []string{files.CACertificate, files.CAKey, files.ServerCertificate, files.ServerKey} {
		if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
			return false, fmt.Errorf("create control TLS directory: %w", err)
		}
	}
	now := time.Now().UTC()
	caPublic, caPrivate, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return false, fmt.Errorf("generate control CA key: %w", err)
	}
	caSerial, err := randomSerial()
	if err != nil {
		return false, err
	}
	caTemplate := &x509.Certificate{
		SerialNumber:          caSerial,
		Subject:               pkix.Name{CommonName: "Virtoka Node Control CA"},
		NotBefore:             now.Add(-5 * time.Minute),
		NotAfter:              now.AddDate(10, 0, 0),
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign | x509.KeyUsageDigitalSignature,
		BasicConstraintsValid: true,
		IsCA:                  true,
		MaxPathLen:            0,
	}
	caDER, err := x509.CreateCertificate(rand.Reader, caTemplate, caTemplate, caPublic, caPrivate)
	if err != nil {
		return false, fmt.Errorf("create control CA certificate: %w", err)
	}
	serverPublic, serverPrivate, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return false, fmt.Errorf("generate control server key: %w", err)
	}
	serverSerial, err := randomSerial()
	if err != nil {
		return false, err
	}
	serverTemplate := &x509.Certificate{
		SerialNumber: serverSerial, Subject: pkix.Name{CommonName: serverName},
		DNSNames: []string{serverName}, NotBefore: now.Add(-5 * time.Minute),
		NotAfter: now.AddDate(2, 0, 0),
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	serverDER, err := x509.CreateCertificate(rand.Reader, serverTemplate, caTemplate, serverPublic, caPrivate)
	if err != nil {
		return false, fmt.Errorf("create control server certificate: %w", err)
	}
	caKey, err := x509.MarshalPKCS8PrivateKey(caPrivate)
	if err != nil {
		return false, fmt.Errorf("encode control CA key: %w", err)
	}
	serverKey, err := x509.MarshalPKCS8PrivateKey(serverPrivate)
	if err != nil {
		return false, fmt.Errorf("encode control server key: %w", err)
	}
	outputs := []struct {
		path string
		mode os.FileMode
		raw  []byte
	}{
		{files.CACertificate, 0o644, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: caDER})},
		{files.CAKey, 0o640, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: caKey})},
		{files.ServerCertificate, 0o644, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: serverDER})},
		{files.ServerKey, 0o640, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: serverKey})},
	}
	written := make([]string, 0, len(outputs))
	for _, output := range outputs {
		if err := writeExclusive(output.path, output.raw, output.mode); err != nil {
			for _, path := range written {
				_ = os.Remove(path)
			}
			return false, err
		}
		written = append(written, output.path)
	}
	return true, nil
}

// LoadAuthority verifies that the CA certificate and Ed25519 key are an exact
// pair before allowing certificate issuance.
func LoadAuthority(certificatePath, keyPath string) (*Authority, error) {
	certificatePEM, err := readRegular(certificatePath, 1<<20)
	if err != nil {
		return nil, err
	}
	keyPEM, err := readRegular(keyPath, 1<<20)
	if err != nil {
		return nil, err
	}
	certificate, err := parseCA(certificatePEM)
	if err != nil {
		return nil, fmt.Errorf("control CA certificate is invalid")
	}
	privateKey, err := parseEd25519PrivateKey(keyPEM)
	if err != nil {
		return nil, fmt.Errorf("control CA private key is invalid")
	}
	publicKey, ok := certificate.PublicKey.(ed25519.PublicKey)
	if !ok || !bytes.Equal(publicKey, privateKey.Public().(ed25519.PublicKey)) {
		return nil, fmt.Errorf("control CA certificate and key differ")
	}
	return &Authority{certificate: certificate, privateKey: privateKey}, nil
}

// IssueHost creates one bounded client identity for an exact platform Host.
func (authority *Authority) IssueHost(hostID int64) (HostCertificate, error) {
	if authority == nil || authority.certificate == nil || len(authority.privateKey) == 0 || hostID <= 0 {
		return HostCertificate{}, fmt.Errorf("control Host certificate request is invalid")
	}
	publicKey, privateKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return HostCertificate{}, fmt.Errorf("generate Host control key: %w", err)
	}
	certificate, err := authority.issueHost(hostID, publicKey)
	if err != nil {
		return HostCertificate{}, err
	}
	privateDER, err := x509.MarshalPKCS8PrivateKey(privateKey)
	if err != nil {
		return HostCertificate{}, fmt.Errorf("encode Host control key: %w", err)
	}
	certificate.PrivateKey = pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: privateDER})
	return certificate, nil
}

// IssueHostCSR signs a Node-generated Ed25519 key without accepting any CSR
// names or extensions as authority input.
func (authority *Authority) IssueHostCSR(hostID int64, csrPEM []byte) (HostCertificate, error) {
	if authority == nil || authority.certificate == nil || len(authority.privateKey) == 0 || hostID <= 0 {
		return HostCertificate{}, fmt.Errorf("control Host certificate request is invalid")
	}
	publicKey, err := hostCSRPublicKey(hostID, csrPEM)
	if err != nil {
		return HostCertificate{}, err
	}
	return authority.issueHost(hostID, publicKey)
}

// HostCSRKeyFingerprint validates the complete Host CSR contract and returns
// the exact public-key identity used to make pairing retries idempotent.
func HostCSRKeyFingerprint(hostID int64, csrPEM []byte) (string, error) {
	publicKey, err := hostCSRPublicKey(hostID, csrPEM)
	if err != nil {
		return "", err
	}
	return publicKeyFingerprint(publicKey)
}

func hostCSRPublicKey(hostID int64, csrPEM []byte) (ed25519.PublicKey, error) {
	if hostID <= 0 {
		return nil, fmt.Errorf("control Host certificate request is invalid")
	}
	block, rest := pem.Decode(csrPEM)
	if block == nil || block.Type != "CERTIFICATE REQUEST" || len(bytes.TrimSpace(rest)) != 0 {
		return nil, fmt.Errorf("Host control CSR is invalid")
	}
	request, err := x509.ParseCertificateRequest(block.Bytes)
	if err != nil || request.CheckSignature() != nil {
		return nil, fmt.Errorf("Host control CSR signature is invalid")
	}
	publicKey, ok := request.PublicKey.(ed25519.PublicKey)
	if !ok || len(request.DNSNames) != 0 || len(request.EmailAddresses) != 0 ||
		len(request.IPAddresses) != 0 || len(request.URIs) != 1 ||
		request.URIs[0].String() != hostIdentityURI(hostID).String() ||
		request.Subject.CommonName != fmt.Sprintf("virtoka-host-%d", hostID) ||
		len(request.Extensions) != 1 || request.Extensions[0].Id.String() != "2.5.29.17" {
		return nil, fmt.Errorf("Host control CSR identity is invalid")
	}
	return publicKey, nil
}

func (authority *Authority) issueHost(hostID int64, publicKey ed25519.PublicKey) (HostCertificate, error) {
	identity := hostIdentityURI(hostID)
	now := time.Now().UTC().Truncate(time.Second)
	expires := now.AddDate(1, 0, 0)
	if limit := authority.certificate.NotAfter.Add(-time.Hour); expires.After(limit) {
		expires = limit
	}
	serial, err := randomSerial()
	if err != nil {
		return HostCertificate{}, err
	}
	template := &x509.Certificate{
		SerialNumber: serial,
		Subject:      pkix.Name{CommonName: fmt.Sprintf("virtoka-host-%d", hostID)},
		URIs:         []*url.URL{identity},
		NotBefore:    now.Add(-5 * time.Minute),
		NotAfter:     expires,
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
	}
	certificateDER, err := x509.CreateCertificate(rand.Reader, template, authority.certificate, publicKey, authority.privateKey)
	if err != nil {
		return HostCertificate{}, fmt.Errorf("create Host control certificate: %w", err)
	}
	keyFingerprint, err := publicKeyFingerprint(publicKey)
	if err != nil {
		return HostCertificate{}, err
	}
	digest := sha256.Sum256(certificateDER)
	return HostCertificate{
		Certificate:    pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: certificateDER}),
		Fingerprint:    "sha256:" + hex.EncodeToString(digest[:]),
		KeyFingerprint: keyFingerprint,
		Serial:         serial.Text(16),
		ExpiresAt:      expires,
	}, nil
}

// ServerConfig loads the Panel identity and requires a valid per-Host client
// certificate from the private CA.
func ServerConfig(files Files, serverName string) (*tls.Config, error) {
	if err := validateFiles(files); err != nil {
		return nil, err
	}
	if !validServerName(serverName) {
		return nil, fmt.Errorf("control TLS server name is invalid")
	}
	caPEM, err := readRegular(files.CACertificate, 1<<20)
	if err != nil {
		return nil, err
	}
	ca, err := parseCA(caPEM)
	if err != nil {
		return nil, fmt.Errorf("control client CA certificate is invalid")
	}
	pool := x509.NewCertPool()
	pool.AddCert(ca)
	if _, err := loadServerCertificate(files, serverName, pool); err != nil {
		return nil, err
	}
	return &tls.Config{
		MinVersion: tls.VersionTLS13,
		GetCertificate: func(*tls.ClientHelloInfo) (*tls.Certificate, error) {
			certificate, err := loadServerCertificate(files, serverName, pool)
			return &certificate, err
		},
		ClientAuth: tls.RequireAndVerifyClientCert, ClientCAs: pool,
		NextProtos: []string{"h2"},
	}, nil
}

func loadServerCertificate(files Files, serverName string, roots *x509.CertPool) (tls.Certificate, error) {
	certificatePEM, err := readRegular(files.ServerCertificate, 1<<20)
	if err != nil {
		return tls.Certificate{}, err
	}
	keyPEM, err := readRegular(files.ServerKey, 1<<20)
	if err != nil {
		return tls.Certificate{}, err
	}
	certificate, err := tls.X509KeyPair(certificatePEM, keyPEM)
	if err != nil {
		return tls.Certificate{}, fmt.Errorf("load control server certificate: %w", err)
	}
	if len(certificate.Certificate) != 1 {
		return tls.Certificate{}, fmt.Errorf("control server identity must contain exactly one certificate")
	}
	leaf, err := x509.ParseCertificate(certificate.Certificate[0])
	if err != nil {
		return tls.Certificate{}, fmt.Errorf("control server certificate is invalid")
	}
	if _, ok := leaf.PublicKey.(ed25519.PublicKey); !ok {
		return tls.Certificate{}, fmt.Errorf("control server certificate key is not Ed25519")
	}
	if _, err := leaf.Verify(x509.VerifyOptions{
		Roots: roots, DNSName: serverName,
		KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}); err != nil {
		return tls.Certificate{}, fmt.Errorf("verify control server certificate: %w", err)
	}
	certificate.Leaf = leaf
	return certificate, nil
}

// RenewServerCertificate replaces only the public server certificate while
// retaining its local Ed25519 key. The one-file rename is crash atomic.
func RenewServerCertificate(files Files, serverName string, renewBefore time.Duration) (bool, error) {
	if err := validateFiles(files); err != nil {
		return false, err
	}
	if !validServerName(serverName) || renewBefore < 7*24*time.Hour || renewBefore > 180*24*time.Hour {
		return false, fmt.Errorf("control server renewal policy is invalid")
	}
	certificatePEM, err := readRegular(files.ServerCertificate, 1<<20)
	if err != nil {
		return false, err
	}
	keyPEM, err := readRegular(files.ServerKey, 1<<20)
	if err != nil {
		return false, err
	}
	pair, err := tls.X509KeyPair(certificatePEM, keyPEM)
	if err != nil {
		return false, fmt.Errorf("load control server certificate: %w", err)
	}
	leaf, err := parseCertificate(certificatePEM)
	if err != nil || len(pair.Certificate) != 1 {
		return false, fmt.Errorf("control server certificate is invalid")
	}
	caPEM, err := readRegular(files.CACertificate, 1<<20)
	if err != nil {
		return false, err
	}
	ca, err := parseCA(caPEM)
	if err != nil || leaf.CheckSignatureFrom(ca) != nil || leaf.VerifyHostname(serverName) != nil ||
		leaf.KeyUsage&x509.KeyUsageDigitalSignature == 0 ||
		!slices.Contains(leaf.ExtKeyUsage, x509.ExtKeyUsageServerAuth) {
		return false, fmt.Errorf("control server certificate authority or name is invalid")
	}
	authority, err := LoadAuthority(files.CACertificate, files.CAKey)
	if err != nil {
		return false, err
	}
	privateKey, err := parseEd25519PrivateKey(keyPEM)
	if err != nil {
		return false, fmt.Errorf("control server private key is invalid")
	}
	publicKey, ok := leaf.PublicKey.(ed25519.PublicKey)
	if !ok || !bytes.Equal(publicKey, privateKey.Public().(ed25519.PublicKey)) {
		return false, fmt.Errorf("control server certificate and key differ")
	}
	now := time.Now().UTC()
	if leaf.NotAfter.After(now.Add(renewBefore)) {
		return false, nil
	}
	expires := now.AddDate(2, 0, 0)
	if limit := ca.NotAfter.Add(-time.Hour); expires.After(limit) {
		expires = limit
	}
	if !expires.After(now.Add(renewBefore)) {
		return false, fmt.Errorf("control CA expires too soon to renew the server certificate")
	}
	serial, err := randomSerial()
	if err != nil {
		return false, err
	}
	template := &x509.Certificate{
		SerialNumber: serial, Subject: pkix.Name{CommonName: serverName},
		DNSNames: []string{serverName}, NotBefore: now.Add(-5 * time.Minute), NotAfter: expires,
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	certificateDER, err := x509.CreateCertificate(rand.Reader, template, authority.certificate, publicKey, authority.privateKey)
	if err != nil {
		return false, fmt.Errorf("renew control server certificate: %w", err)
	}
	if err := replaceAtomic(files.ServerCertificate,
		pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: certificateDER}), 0o644); err != nil {
		return false, err
	}
	return true, nil
}

// ClientConfig loads the Node identity and pins the Panel's logical server
// name to the private CA, independent of the endpoint IP address.
func ClientConfig(caPath, identityPath, serverName string) (*tls.Config, error) {
	if !validServerName(serverName) {
		return nil, fmt.Errorf("control TLS server name is invalid")
	}
	identityPEM, err := readRegular(identityPath, 1<<20)
	if err != nil {
		return nil, err
	}
	certificate, err := tls.X509KeyPair(identityPEM, identityPEM)
	if err != nil {
		return nil, fmt.Errorf("load Node control certificate: %w", err)
	}
	if len(certificate.Certificate) != 1 {
		return nil, fmt.Errorf("Node control identity must contain exactly one certificate")
	}
	caPEM, err := readRegular(caPath, 1<<20)
	if err != nil {
		return nil, err
	}
	ca, err := parseCA(caPEM)
	if err != nil {
		return nil, fmt.Errorf("Node control CA certificate is invalid")
	}
	pool := x509.NewCertPool()
	pool.AddCert(ca)
	leaf, err := x509.ParseCertificate(certificate.Certificate[0])
	if err != nil {
		return nil, fmt.Errorf("Node control certificate is invalid")
	}
	if _, ok := leaf.PublicKey.(ed25519.PublicKey); !ok {
		return nil, fmt.Errorf("Node control certificate key is not Ed25519")
	}
	hostID, err := CertificateHostID(leaf)
	if err != nil {
		return nil, err
	}
	if err := verifyStoredHostCertificate(leaf, ca, hostID); err != nil {
		return nil, fmt.Errorf("verify Node control certificate: %w", err)
	}
	certificate.Leaf = leaf
	return &tls.Config{
		MinVersion: tls.VersionTLS13, Certificates: []tls.Certificate{certificate},
		RootCAs: pool, ServerName: serverName, NextProtos: []string{"h2"},
	}, nil
}

func hostIdentityURI(hostID int64) *url.URL {
	return &url.URL{Scheme: identityScheme, Host: identityAuthority, Path: "/host/" + strconv.FormatInt(hostID, 10)}
}

func publicKeyFingerprint(publicKey ed25519.PublicKey) (string, error) {
	encoded, err := x509.MarshalPKIXPublicKey(publicKey)
	if err != nil {
		return "", fmt.Errorf("encode Host control public key: %w", err)
	}
	digest := sha256.Sum256(encoded)
	return "sha256:" + hex.EncodeToString(digest[:]), nil
}

// CertificateHostID extracts the sole exact Host identity from a verified
// client certificate.
func CertificateHostID(certificate *x509.Certificate) (int64, error) {
	if certificate == nil || len(certificate.URIs) != 1 {
		return 0, fmt.Errorf("Node control certificate identity is invalid")
	}
	identity := certificate.URIs[0]
	parts := strings.Split(strings.TrimPrefix(identity.Path, "/"), "/")
	if identity.Scheme != identityScheme || identity.Host != identityAuthority || len(parts) != 2 || parts[0] != "host" {
		return 0, fmt.Errorf("Node control certificate identity is invalid")
	}
	hostID, err := strconv.ParseInt(parts[1], 10, 64)
	if err != nil || hostID <= 0 {
		return 0, fmt.Errorf("Node control certificate Host ID is invalid")
	}
	return hostID, nil
}

// Fingerprint returns the exact DER certificate digest stored by Panel.
func Fingerprint(certificate *x509.Certificate) string {
	if certificate == nil {
		return ""
	}
	digest := sha256.Sum256(certificate.Raw)
	return "sha256:" + hex.EncodeToString(digest[:])
}

func validateFiles(files Files) error {
	for label, path := range map[string]string{
		"CA certificate": files.CACertificate, "CA key": files.CAKey,
		"server certificate": files.ServerCertificate, "server key": files.ServerKey,
	} {
		if path == "" || filepath.Clean(path) != path || path == "." || strings.HasPrefix(path, ".."+string(filepath.Separator)) {
			return fmt.Errorf("control TLS %s path must be clean", label)
		}
	}
	return nil
}

func validServerName(value string) bool {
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

func randomSerial() (*big.Int, error) {
	limit := new(big.Int).Lsh(big.NewInt(1), 128)
	for {
		serial, err := rand.Int(rand.Reader, limit)
		if err != nil {
			return nil, fmt.Errorf("generate certificate serial: %w", err)
		}
		if serial.Sign() != 0 {
			return serial, nil
		}
	}
}

func writeExclusive(path string, raw []byte, mode os.FileMode) (returnErr error) {
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
	if err != nil {
		return fmt.Errorf("create control TLS file %s: %w", path, err)
	}
	defer func() {
		if err := file.Close(); err != nil {
			returnErr = errors.Join(returnErr, fmt.Errorf("close control TLS file %s: %w", path, err))
		}
	}()
	if _, err := file.Write(raw); err != nil {
		return fmt.Errorf("write control TLS file %s: %w", path, err)
	}
	if err := file.Sync(); err != nil {
		return fmt.Errorf("sync control TLS file %s: %w", path, err)
	}
	return nil
}

func readRegular(path string, maximum int64) (_ []byte, returnErr error) {
	fd, err := unix.Open(path, unix.O_RDONLY|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0)
	if err != nil {
		return nil, fmt.Errorf("open control TLS file %s: %w", path, err)
	}
	file := os.NewFile(uintptr(fd), path)
	defer func() { returnErr = errors.Join(returnErr, file.Close()) }()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > maximum {
		return nil, fmt.Errorf("control TLS file %s is invalid", path)
	}
	raw, err := io.ReadAll(io.LimitReader(file, maximum+1))
	if err != nil || int64(len(raw)) > maximum {
		return nil, fmt.Errorf("read control TLS file %s", path)
	}
	return raw, nil
}

func parseCertificate(raw []byte) (*x509.Certificate, error) {
	block, rest := pem.Decode(raw)
	if block == nil || block.Type != "CERTIFICATE" || len(bytes.TrimSpace(rest)) != 0 {
		return nil, fmt.Errorf("certificate PEM is invalid")
	}
	return x509.ParseCertificate(block.Bytes)
}

func parseCA(raw []byte) (*x509.Certificate, error) {
	certificate, err := parseCertificate(raw)
	if err != nil || !certificate.IsCA || !certificate.BasicConstraintsValid {
		return nil, fmt.Errorf("CA certificate is invalid")
	}
	if _, ok := certificate.PublicKey.(ed25519.PublicKey); !ok {
		return nil, fmt.Errorf("CA certificate key is not Ed25519")
	}
	if err := certificate.CheckSignatureFrom(certificate); err != nil {
		return nil, fmt.Errorf("CA certificate is not self-signed")
	}
	return certificate, nil
}

func parseEd25519PrivateKey(raw []byte) (ed25519.PrivateKey, error) {
	block, rest := pem.Decode(raw)
	if block == nil || block.Type != "PRIVATE KEY" || len(bytes.TrimSpace(rest)) != 0 {
		return nil, fmt.Errorf("private key PEM is invalid")
	}
	key, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return nil, err
	}
	privateKey, ok := key.(ed25519.PrivateKey)
	if !ok {
		return nil, fmt.Errorf("private key is not Ed25519")
	}
	return privateKey, nil
}
