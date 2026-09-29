package dataplane

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/pem"
	"fmt"
	"math/big"
	"net"
	"time"

	"github.com/Ithildur/virtoka/internal/domain"
)

func (service *Service) refreshPeerDeadline(connection net.Conn, transferDeadline time.Time) error {
	deadline := service.now().Add(service.peerTimeout)
	if transferDeadline.Before(deadline) {
		deadline = transferDeadline
	}
	return connection.SetDeadline(deadline)
}

func ephemeralCertificate(id domain.DataTransferID, expiresAt, now time.Time) ([]byte, []byte, string, error) {
	publicKey, privateKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, nil, "", err
	}
	serialLimit := new(big.Int).Lsh(big.NewInt(1), 128)
	serial, err := rand.Int(rand.Reader, serialLimit)
	if err != nil {
		return nil, nil, "", err
	}
	template := &x509.Certificate{SerialNumber: serial, Subject: pkix.Name{CommonName: string(id)},
		NotBefore: now.Add(-time.Minute), NotAfter: expiresAt.UTC(),
		KeyUsage:    x509.KeyUsageDigitalSignature,
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth, x509.ExtKeyUsageServerAuth},
		DNSNames:    []string{string(id)}, BasicConstraintsValid: true}
	der, err := x509.CreateCertificate(rand.Reader, template, template, publicKey, privateKey)
	if err != nil {
		return nil, nil, "", err
	}
	keyDER, err := x509.MarshalPKCS8PrivateKey(privateKey)
	if err != nil {
		return nil, nil, "", err
	}
	spki, err := x509.MarshalPKIXPublicKey(publicKey)
	if err != nil {
		return nil, nil, "", err
	}
	digest := sha256.Sum256(spki)
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}),
		pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER}),
		"sha256:" + hex.EncodeToString(digest[:]), nil
}

func verifyPeerFingerprint(certificates []*x509.Certificate, expected string) error {
	if len(certificates) != 1 || expected == "" {
		return fmt.Errorf("%w: peer certificate is invalid", errPeerAuthentication)
	}
	digest := sha256.Sum256(certificates[0].RawSubjectPublicKeyInfo)
	if "sha256:"+hex.EncodeToString(digest[:]) != expected {
		return fmt.Errorf("%w: peer fingerprint differs", errPeerAuthentication)
	}
	return nil
}
