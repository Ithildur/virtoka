package controltls

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"sync"
	"syscall"
	"time"
)

// NodeIdentityFiles are the local CA, atomic active identity bundle, and
// durable next private key used by certificate rotation.
type NodeIdentityFiles struct {
	CACertificate string
	Identity      string
	PendingKey    string
}

type PreparedHostIdentity struct {
	CurrentFingerprint      string
	CurrentExpiresAt        time.Time
	CandidateKeyFingerprint string
	CSR                     []byte
}

type InstalledHostIdentity struct {
	Fingerprint string
	ExpiresAt   time.Time
}

// InspectHostIdentity verifies and returns the exact installed certificate
// identity without exposing its private key.
func InspectHostIdentity(files NodeIdentityFiles, hostID int64) (InstalledHostIdentity, error) {
	ca, err := loadHostCA(files, hostID)
	if err != nil {
		return InstalledHostIdentity{}, err
	}
	certificate, _, err := loadHostIdentity(files.Identity, ca, hostID)
	if err != nil {
		return InstalledHostIdentity{}, err
	}
	return InstalledHostIdentity{Fingerprint: Fingerprint(certificate), ExpiresAt: certificate.NotAfter.UTC()}, nil
}

// PreparedInitialHostIdentity is a locally owned first-installation key and
// CSR. Repeating preparation reuses the same key until installation succeeds.
type PreparedInitialHostIdentity struct {
	KeyFingerprint string
	CSR            []byte
}

// PrepareHostIdentityRepair creates or reuses a replacement key without
// depending on the active certificate bundle. This is the explicit recovery
// path when that bundle is expired, absent, or unreadable.
func PrepareHostIdentityRepair(files NodeIdentityFiles, hostID int64) (PreparedInitialHostIdentity, error) {
	if _, err := loadHostCA(files, hostID); err != nil {
		return PreparedInitialHostIdentity{}, err
	}
	key, err := preparePendingHostKey(files.PendingKey)
	if err != nil {
		return PreparedInitialHostIdentity{}, err
	}
	return initialCSR(hostID, key)
}

// NodeIdentity owns the private half of one Host certificate transition.
// Panel receives only the signed CSR and never receives this key.
type NodeIdentity struct {
	files  NodeIdentityFiles
	hostID int64
	ca     *x509.Certificate
	mu     sync.Mutex
}

// PrepareInitialHostIdentity creates or reuses the first Node-owned control
// key. An already installed identity is reused only to recover a lost pairing
// response for the same Host.
func PrepareInitialHostIdentity(files NodeIdentityFiles, hostID int64) (PreparedInitialHostIdentity, error) {
	ca, err := loadHostCA(files, hostID)
	if err != nil {
		return PreparedInitialHostIdentity{}, err
	}
	var key ed25519.PrivateKey
	if _, err := os.Lstat(files.Identity); err == nil {
		if _, pendingErr := os.Lstat(files.PendingKey); pendingErr == nil {
			return PreparedInitialHostIdentity{}, fmt.Errorf("Node control identity transition is already active")
		} else if !os.IsNotExist(pendingErr) {
			return PreparedInitialHostIdentity{}, fmt.Errorf("inspect pending Node control key: %w", pendingErr)
		}
		_, key, err = loadHostIdentity(files.Identity, ca, hostID)
		if err != nil {
			return PreparedInitialHostIdentity{}, err
		}
	} else if os.IsNotExist(err) {
		key, err = preparePendingHostKey(files.PendingKey)
		if err != nil {
			return PreparedInitialHostIdentity{}, err
		}
	} else {
		return PreparedInitialHostIdentity{}, fmt.Errorf("inspect Node control identity: %w", err)
	}
	return initialCSR(hostID, key)
}

func preparePendingHostKey(path string) (ed25519.PrivateKey, error) {
	key, err := loadPendingKey(path)
	if err == nil {
		return key, nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	_, key, err = ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, fmt.Errorf("generate pending Node control key: %w", err)
	}
	encoded, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return nil, fmt.Errorf("encode pending Node control key: %w", err)
	}
	if err := writeExclusive(path,
		pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: encoded}), 0o600); err != nil {
		return nil, err
	}
	if err := syncDirectory(filepath.Dir(path)); err != nil {
		return nil, err
	}
	return key, nil
}

// InstallInitialHostIdentity verifies and atomically installs the exact
// certificate issued for PrepareInitialHostIdentity.
func InstallInitialHostIdentity(files NodeIdentityFiles, hostID int64, certificatePEM []byte,
	fingerprint, keyFingerprint string) (InstalledHostIdentity, error) {
	ca, certificate, certificateKey, err := pairedHostCertificate(files, hostID,
		certificatePEM, fingerprint, keyFingerprint)
	if err != nil {
		return InstalledHostIdentity{}, err
	}
	if _, err := os.Lstat(files.Identity); err == nil {
		current, key, loadErr := loadHostIdentity(files.Identity, ca, hostID)
		if loadErr != nil {
			return InstalledHostIdentity{}, loadErr
		}
		if !bytes.Equal(key.Public().(ed25519.PublicKey), certificateKey) {
			return InstalledHostIdentity{}, fmt.Errorf("active Node control identity differs from pairing")
		}
		if Fingerprint(current) == fingerprint {
			return InstalledHostIdentity{Fingerprint: fingerprint, ExpiresAt: certificate.NotAfter.UTC()}, nil
		}
		keyDER, encodeErr := x509.MarshalPKCS8PrivateKey(key)
		if encodeErr != nil {
			return InstalledHostIdentity{}, fmt.Errorf("encode paired Node control key: %w", encodeErr)
		}
		bundle := append(bytes.Clone(certificatePEM), pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER})...)
		if err := replaceAtomic(files.Identity, bundle, 0o600); err != nil {
			return InstalledHostIdentity{}, err
		}
		return InstalledHostIdentity{Fingerprint: fingerprint, ExpiresAt: certificate.NotAfter.UTC()}, nil
	} else if !os.IsNotExist(err) {
		return InstalledHostIdentity{}, fmt.Errorf("inspect Node control identity: %w", err)
	}
	return installPendingHostIdentity(files, certificatePEM, certificate, certificateKey)
}

// InstallHostIdentityRepair atomically replaces an active, missing, or damaged
// identity with the certificate issued for PrepareHostIdentityRepair.
func InstallHostIdentityRepair(files NodeIdentityFiles, hostID int64, certificatePEM []byte,
	fingerprint, keyFingerprint string) (InstalledHostIdentity, error) {
	ca, certificate, certificateKey, err := pairedHostCertificate(files, hostID,
		certificatePEM, fingerprint, keyFingerprint)
	if err != nil {
		return InstalledHostIdentity{}, err
	}
	if current, key, currentErr := loadHostIdentity(files.Identity, ca, hostID); currentErr == nil &&
		Fingerprint(current) == fingerprint && bytes.Equal(key.Public().(ed25519.PublicKey), certificateKey) {
		if err := removePendingHostKey(files.PendingKey); err != nil {
			return InstalledHostIdentity{}, err
		}
		return InstalledHostIdentity{Fingerprint: fingerprint, ExpiresAt: certificate.NotAfter.UTC()}, nil
	}
	return installPendingHostIdentity(files, certificatePEM, certificate, certificateKey)
}

func pairedHostCertificate(files NodeIdentityFiles, hostID int64, certificatePEM []byte,
	fingerprint, keyFingerprint string) (*x509.Certificate, *x509.Certificate, ed25519.PublicKey, error) {
	ca, err := loadHostCA(files, hostID)
	if err != nil {
		return nil, nil, nil, err
	}
	certificate, err := parseCertificate(certificatePEM)
	if err != nil || Fingerprint(certificate) != fingerprint {
		return nil, nil, nil, fmt.Errorf("paired Node control certificate is invalid")
	}
	if err := verifyHostCertificateAt(certificate, ca, hostID, time.Now().UTC()); err != nil {
		return nil, nil, nil, err
	}
	certificateKey, ok := certificate.PublicKey.(ed25519.PublicKey)
	if !ok {
		return nil, nil, nil, fmt.Errorf("paired Node control key is not Ed25519")
	}
	actualKeyFingerprint, err := publicKeyFingerprint(certificateKey)
	if err != nil || actualKeyFingerprint != keyFingerprint {
		return nil, nil, nil, fmt.Errorf("paired Node control key fingerprint differs")
	}
	return ca, certificate, certificateKey, nil
}

func installPendingHostIdentity(files NodeIdentityFiles, certificatePEM []byte,
	certificate *x509.Certificate, certificateKey ed25519.PublicKey) (InstalledHostIdentity, error) {
	pending, err := loadPendingKey(files.PendingKey)
	if err != nil || !bytes.Equal(pending.Public().(ed25519.PublicKey), certificateKey) {
		return InstalledHostIdentity{}, fmt.Errorf("paired Node control certificate does not match the pending key")
	}
	keyDER, err := x509.MarshalPKCS8PrivateKey(pending)
	if err != nil {
		return InstalledHostIdentity{}, fmt.Errorf("encode paired Node control key: %w", err)
	}
	bundle := append(bytes.Clone(certificatePEM), pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER})...)
	if err := replaceAtomic(files.Identity, bundle, 0o600); err != nil {
		return InstalledHostIdentity{}, err
	}
	if err := removePendingHostKey(files.PendingKey); err != nil {
		return InstalledHostIdentity{}, err
	}
	return InstalledHostIdentity{Fingerprint: Fingerprint(certificate), ExpiresAt: certificate.NotAfter.UTC()}, nil
}

func removePendingHostKey(path string) error {
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("remove paired Node control key: %w", err)
	}
	return syncDirectory(filepath.Dir(path))
}

func initialCSR(hostID int64, key ed25519.PrivateKey) (PreparedInitialHostIdentity, error) {
	publicKey := key.Public().(ed25519.PublicKey)
	fingerprint, err := publicKeyFingerprint(publicKey)
	if err != nil {
		return PreparedInitialHostIdentity{}, err
	}
	requestDER, err := x509.CreateCertificateRequest(rand.Reader, &x509.CertificateRequest{
		Subject: pkix.Name{CommonName: fmt.Sprintf("virtoka-host-%d", hostID)},
		URIs:    []*url.URL{hostIdentityURI(hostID)},
	}, key)
	if err != nil {
		return PreparedInitialHostIdentity{}, fmt.Errorf("create initial Node control CSR: %w", err)
	}
	return PreparedInitialHostIdentity{KeyFingerprint: fingerprint,
		CSR: pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE REQUEST", Bytes: requestDER})}, nil
}

func OpenNodeIdentity(files NodeIdentityFiles, hostID int64) (*NodeIdentity, error) {
	ca, err := loadHostCA(files, hostID)
	if err != nil {
		return nil, err
	}
	if _, _, err := loadHostIdentity(files.Identity, ca, hostID); err != nil {
		return nil, err
	}
	if _, err := os.Lstat(files.PendingKey); err == nil {
		if _, err := loadPendingKey(files.PendingKey); err != nil {
			return nil, err
		}
	} else if !os.IsNotExist(err) {
		return nil, fmt.Errorf("inspect pending Node control key: %w", err)
	}
	return &NodeIdentity{files: files, hostID: hostID, ca: ca}, nil
}

func (identity *NodeIdentity) Prepare() (PreparedHostIdentity, error) {
	identity.mu.Lock()
	defer identity.mu.Unlock()
	current, _, err := loadHostIdentity(identity.files.Identity, identity.ca, identity.hostID)
	if err != nil {
		return PreparedHostIdentity{}, err
	}
	pending, err := preparePendingHostKey(identity.files.PendingKey)
	if err != nil {
		return PreparedHostIdentity{}, err
	}
	publicKey := pending.Public().(ed25519.PublicKey)
	keyFingerprint, err := publicKeyFingerprint(publicKey)
	if err != nil {
		return PreparedHostIdentity{}, err
	}
	requestDER, err := x509.CreateCertificateRequest(rand.Reader, &x509.CertificateRequest{
		Subject: pkix.Name{CommonName: fmt.Sprintf("virtoka-host-%d", identity.hostID)},
		URIs:    []*url.URL{hostIdentityURI(identity.hostID)},
	}, pending)
	if err != nil {
		return PreparedHostIdentity{}, fmt.Errorf("create Node control CSR: %w", err)
	}
	return PreparedHostIdentity{
		CurrentFingerprint: Fingerprint(current), CurrentExpiresAt: current.NotAfter.UTC(),
		CandidateKeyFingerprint: keyFingerprint,
		CSR:                     pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE REQUEST", Bytes: requestDER}),
	}, nil
}

// Install verifies and atomically promotes one certificate whose private key
// was generated by Prepare. Repeating the exact install is safe.
func (identity *NodeIdentity) Install(certificatePEM []byte, fingerprint,
	keyFingerprint string) (InstalledHostIdentity, error) {
	identity.mu.Lock()
	defer identity.mu.Unlock()
	certificate, err := parseCertificate(certificatePEM)
	if err != nil || Fingerprint(certificate) != fingerprint {
		return InstalledHostIdentity{}, fmt.Errorf("renewed Node control certificate is invalid")
	}
	if err := verifyHostCertificateAt(certificate, identity.ca, identity.hostID, time.Now().UTC()); err != nil {
		return InstalledHostIdentity{}, err
	}
	certificateKey, ok := certificate.PublicKey.(ed25519.PublicKey)
	if !ok {
		return InstalledHostIdentity{}, fmt.Errorf("renewed Node control key is not Ed25519")
	}
	actualKeyFingerprint, err := publicKeyFingerprint(certificateKey)
	if err != nil || actualKeyFingerprint != keyFingerprint {
		return InstalledHostIdentity{}, fmt.Errorf("renewed Node control key differs from the prepared key")
	}
	current, currentKey, err := loadHostIdentity(identity.files.Identity, identity.ca, identity.hostID)
	if err != nil {
		return InstalledHostIdentity{}, err
	}
	if Fingerprint(current) == fingerprint {
		if bytes.Equal(currentKey.Public().(ed25519.PublicKey), certificateKey) {
			_ = os.Remove(identity.files.PendingKey)
			_ = syncDirectory(filepath.Dir(identity.files.PendingKey))
			return InstalledHostIdentity{Fingerprint: fingerprint, ExpiresAt: certificate.NotAfter.UTC()}, nil
		}
		return InstalledHostIdentity{}, fmt.Errorf("active Node control fingerprint has a different key")
	}
	pending, err := loadPendingKey(identity.files.PendingKey)
	if err != nil {
		return InstalledHostIdentity{}, err
	}
	if !bytes.Equal(pending.Public().(ed25519.PublicKey), certificateKey) {
		return InstalledHostIdentity{}, fmt.Errorf("renewed Node control certificate does not match the pending key")
	}
	keyDER, err := x509.MarshalPKCS8PrivateKey(pending)
	if err != nil {
		return InstalledHostIdentity{}, fmt.Errorf("encode renewed Node control key: %w", err)
	}
	bundle := append(bytes.Clone(certificatePEM), pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER})...)
	if err := replaceAtomic(identity.files.Identity, bundle, 0o600); err != nil {
		return InstalledHostIdentity{}, err
	}
	if err := os.Remove(identity.files.PendingKey); err != nil && !os.IsNotExist(err) {
		return InstalledHostIdentity{}, fmt.Errorf("remove promoted Node control key: %w", err)
	}
	if err := syncDirectory(filepath.Dir(identity.files.PendingKey)); err != nil {
		return InstalledHostIdentity{}, err
	}
	return InstalledHostIdentity{Fingerprint: fingerprint, ExpiresAt: certificate.NotAfter.UTC()}, nil
}

func loadHostCA(files NodeIdentityFiles, hostID int64) (*x509.Certificate, error) {
	if hostID <= 0 || !absoluteClean(files.CACertificate) || !absoluteClean(files.Identity) ||
		!absoluteClean(files.PendingKey) || filepath.Dir(files.Identity) != filepath.Dir(files.PendingKey) {
		return nil, fmt.Errorf("Node control identity paths are invalid")
	}
	if err := inspectIdentityDirectory(filepath.Dir(files.Identity)); err != nil {
		return nil, err
	}
	caPEM, err := readRegular(files.CACertificate, 1<<20)
	if err != nil {
		return nil, err
	}
	ca, err := parseCA(caPEM)
	if err != nil {
		return nil, fmt.Errorf("Node control CA certificate is invalid")
	}
	return ca, nil
}

func loadHostIdentity(path string, ca *x509.Certificate, hostID int64) (*x509.Certificate, ed25519.PrivateKey, error) {
	raw, err := readRegular(path, 1<<20)
	if err != nil {
		return nil, nil, err
	}
	pair, err := tls.X509KeyPair(raw, raw)
	if err != nil || len(pair.Certificate) != 1 {
		return nil, nil, fmt.Errorf("Node control identity bundle is invalid")
	}
	certificate, err := x509.ParseCertificate(pair.Certificate[0])
	if err != nil || verifyStoredHostCertificate(certificate, ca, hostID) != nil {
		return nil, nil, fmt.Errorf("Node control certificate is invalid")
	}
	privateKey, ok := pair.PrivateKey.(ed25519.PrivateKey)
	if !ok {
		return nil, nil, fmt.Errorf("Node control private key is not Ed25519")
	}
	return certificate, privateKey, nil
}

func loadPendingKey(path string) (ed25519.PrivateKey, error) {
	raw, err := readRegular(path, 1<<20)
	if err != nil {
		return nil, err
	}
	key, err := parseEd25519PrivateKey(raw)
	if err != nil {
		return nil, fmt.Errorf("pending Node control key is invalid")
	}
	return key, nil
}

func verifyStoredHostCertificate(certificate, ca *x509.Certificate, hostID int64) error {
	if certificate == nil || ca == nil {
		return fmt.Errorf("Node control certificate is invalid")
	}
	validAt := certificate.NotBefore
	if ca.NotBefore.After(validAt) {
		validAt = ca.NotBefore
	}
	validAt = validAt.Add(time.Second)
	if !validAt.Before(certificate.NotAfter) || !validAt.Before(ca.NotAfter) {
		return fmt.Errorf("Node control certificate validity does not overlap its CA")
	}
	return verifyHostCertificateAt(certificate, ca, hostID, validAt)
}

func verifyHostCertificateAt(certificate, ca *x509.Certificate, hostID int64, at time.Time) error {
	pool := x509.NewCertPool()
	pool.AddCert(ca)
	if _, err := certificate.Verify(x509.VerifyOptions{
		Roots: pool, KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}, CurrentTime: at,
	}); err != nil {
		return fmt.Errorf("verify Node control certificate: %w", err)
	}
	actualHostID, err := CertificateHostID(certificate)
	if err != nil || actualHostID != hostID {
		return fmt.Errorf("Node control certificate Host ID differs")
	}
	return nil
}

func absoluteClean(path string) bool {
	return filepath.IsAbs(path) && filepath.Clean(path) == path
}

func inspectIdentityDirectory(path string) error {
	info, err := os.Lstat(path)
	if err != nil {
		return fmt.Errorf("inspect Node control directory: %w", err)
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 || info.Mode().Perm() != 0o700 ||
		stat.Uid != uint32(os.Geteuid()) {
		return fmt.Errorf("Node control directory is unsafe")
	}
	return nil
}

func replaceAtomic(path string, raw []byte, mode os.FileMode) error {
	directory := filepath.Dir(path)
	file, err := os.CreateTemp(directory, ".identity-")
	if err != nil {
		return fmt.Errorf("create temporary Node control identity: %w", err)
	}
	temporary := file.Name()
	defer os.Remove(temporary)
	if err := file.Chmod(mode); err != nil {
		_ = file.Close()
		return err
	}
	if _, err := file.Write(raw); err != nil {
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
	if err := os.Rename(temporary, path); err != nil {
		return fmt.Errorf("replace Node control identity: %w", err)
	}
	return syncDirectory(directory)
}

func syncDirectory(path string) (returnErr error) {
	directory, err := os.Open(path)
	if err != nil {
		return err
	}
	defer func() { returnErr = errors.Join(returnErr, directory.Close()) }()
	return directory.Sync()
}
