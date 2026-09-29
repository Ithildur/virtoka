package release

import (
	"bytes"
	"crypto/ed25519"
	"crypto/x509"
	"encoding/pem"
	"fmt"
)

// ParseTrustKeyPEM accepts one PKIX Ed25519 public key surrounded by whitespace.
func ParseTrustKeyPEM(raw []byte) (ed25519.PublicKey, error) {
	raw = bytes.TrimSpace(raw)
	block, trailing := pem.Decode(raw)
	if block == nil || block.Type != "PUBLIC KEY" || len(trailing) != 0 {
		return nil, fmt.Errorf("release trust file must contain exactly one PUBLIC KEY PEM block")
	}
	parsed, err := x509.ParsePKIXPublicKey(block.Bytes)
	key, ok := parsed.(ed25519.PublicKey)
	if err != nil || !ok || len(key) != ed25519.PublicKeySize {
		return nil, fmt.Errorf("release trust key must be Ed25519")
	}
	return key, nil
}

// TrustKeyBlock returns the PKIX public key used for both PEM export and fingerprinting.
func TrustKeyBlock(key ed25519.PublicKey) (*pem.Block, error) {
	if len(key) != ed25519.PublicKeySize {
		return nil, fmt.Errorf("release trust key must be Ed25519")
	}
	der, err := x509.MarshalPKIXPublicKey(key)
	if err != nil {
		return nil, fmt.Errorf("encode release trust key: %w", err)
	}
	return &pem.Block{Type: "PUBLIC KEY", Bytes: der}, nil
}
