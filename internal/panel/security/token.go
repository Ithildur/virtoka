package security

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
)

const (
	tokenBytes        = 32
	recoveryCodeBytes = 16
	// APITokenMarker identifies a Virtoka bearer token.
	APITokenMarker    = "virtoka_"
	apiTokenPrefixLen = len(APITokenMarker) + 10
)

// NewAPIToken returns a one-time bearer value. Only APITokenHash is persisted.
func NewAPIToken() (string, error) {
	raw, err := randomToken(tokenBytes)
	if err != nil {
		return "", fmt.Errorf("generate API token: %w", err)
	}
	return APITokenMarker + raw, nil
}

// NewSessionToken returns a random opaque cookie value.
func NewSessionToken() (string, error) {
	return randomToken(tokenBytes)
}

// NewCSRFToken returns a session-bound random form token.
func NewCSRFToken() (string, error) {
	return randomToken(tokenBytes)
}

// NewMFAEnrollmentToken returns a short-lived setup bearer after password verification.
func NewMFAEnrollmentToken() (string, error) {
	return randomToken(tokenBytes)
}

// NewRecoveryCode returns a printable one-time MFA recovery code.
func NewRecoveryCode() (string, error) {
	raw := make([]byte, recoveryCodeBytes)
	if _, err := rand.Read(raw); err != nil {
		return "", fmt.Errorf("generate recovery code: %w", err)
	}
	return hex.EncodeToString(raw[:4]) + "-" + hex.EncodeToString(raw[4:8]) + "-" + hex.EncodeToString(raw[8:12]) + "-" + hex.EncodeToString(raw[12:]), nil
}

// APITokenHash is domain-separated from session, CSRF, and recovery-code hashes.
func APITokenHash(token string) [sha256.Size]byte {
	return hashOpaque("virtoka:api-token:v1", token)
}

// SessionTokenHash is safe to use as the session lookup key.
func SessionTokenHash(token string) [sha256.Size]byte {
	return hashOpaque("virtoka:web-session:v1", token)
}

// CSRFTokenHash binds a CSRF value without reusing the session-token domain.
func CSRFTokenHash(token string) [sha256.Size]byte {
	return hashOpaque("virtoka:csrf:v1", token)
}

// MFAEnrollmentTokenHash is isolated from session and recovery-code domains.
func MFAEnrollmentTokenHash(token string) [sha256.Size]byte {
	return hashOpaque("virtoka:mfa-enrollment:v1", token)
}

// RecoveryCodeHash is stored instead of the printable recovery code.
func RecoveryCodeHash(code string) [sha256.Size]byte {
	return hashOpaque("virtoka:mfa-recovery:v1", code)
}

// APITokenPrefix is a non-secret lookup/display prefix.
func APITokenPrefix(token string) string {
	if len(token) <= apiTokenPrefixLen {
		return token
	}
	return token[:apiTokenPrefixLen]
}

func randomToken(size int) (string, error) {
	raw := make([]byte, size)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(raw), nil
}

func hashOpaque(domain string, value string) [sha256.Size]byte {
	hash := sha256.New()
	hash.Write([]byte(domain))
	hash.Write([]byte{0})
	hash.Write([]byte(value))
	var result [sha256.Size]byte
	copy(result[:], hash.Sum(nil))
	return result
}
