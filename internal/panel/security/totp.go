package security

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha1" // TOTP interoperability uses the RFC 6238 SHA-1 profile.
	"encoding/base32"
	"encoding/binary"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"
)

const (
	totpSecretBytes = 20
	totpPeriod      = 30 * time.Second
	totpDigits      = 6
)

// NewTOTPSecret creates an RFC 6238 secret encoded without padding.
func NewTOTPSecret() (string, error) {
	raw := make([]byte, totpSecretBytes)
	if _, err := rand.Read(raw); err != nil {
		return "", fmt.Errorf("generate TOTP secret: %w", err)
	}
	return base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(raw), nil
}

// TOTPURI builds the value encoded in an authenticator QR code.
func TOTPURI(secret string, issuer string, account string) (string, error) {
	if _, err := decodeTOTPSecret(secret); err != nil {
		return "", err
	}
	if issuer == "" || account == "" || strings.ContainsAny(issuer, "\r\n") || strings.ContainsAny(account, "\r\n") {
		return "", fmt.Errorf("issuer and account are required")
	}
	path := url.PathEscape(issuer + ":" + account)
	values := url.Values{}
	values.Set("secret", secret)
	values.Set("issuer", issuer)
	values.Set("algorithm", "SHA1")
	values.Set("digits", strconv.Itoa(totpDigits))
	values.Set("period", strconv.Itoa(int(totpPeriod/time.Second)))
	return "otpauth://totp/" + path + "?" + values.Encode(), nil
}

// VerifyTOTP accepts the current step and one adjacent step for clock drift.
// A step at or below lastUsedStep is rejected to prevent replay.
func VerifyTOTP(secret string, code string, now time.Time, lastUsedStep uint64) (uint64, bool) {
	if len(code) != totpDigits {
		return 0, false
	}
	for _, character := range code {
		if character < '0' || character > '9' {
			return 0, false
		}
	}
	raw, err := decodeTOTPSecret(secret)
	if err != nil {
		return 0, false
	}
	current := uint64(now.UTC().Unix() / int64(totpPeriod/time.Second))
	previous := current
	if previous > 0 {
		previous--
	}
	steps := [3]uint64{current, previous, current + 1}
	for _, step := range steps {
		if step <= lastUsedStep {
			continue
		}
		if hmac.Equal([]byte(totpAt(raw, step)), []byte(code)) {
			return step, true
		}
	}
	return 0, false
}

func totpAt(secret []byte, step uint64) string {
	var counter [8]byte
	binary.BigEndian.PutUint64(counter[:], step)
	mac := hmac.New(sha1.New, secret)
	mac.Write(counter[:])
	digest := mac.Sum(nil)
	offset := digest[len(digest)-1] & 0x0f
	value := binary.BigEndian.Uint32(digest[offset:offset+4]) & 0x7fffffff
	return fmt.Sprintf("%06d", value%1_000_000)
}

func decodeTOTPSecret(secret string) ([]byte, error) {
	if secret == "" || strings.ToUpper(secret) != secret {
		return nil, fmt.Errorf("TOTP secret must use canonical uppercase base32")
	}
	encoding := base32.StdEncoding.WithPadding(base32.NoPadding)
	raw, err := encoding.DecodeString(secret)
	if err != nil || len(raw) < 16 || len(raw) > 64 {
		return nil, fmt.Errorf("TOTP secret is invalid")
	}
	if encoding.EncodeToString(raw) != secret {
		return nil, fmt.Errorf("TOTP secret is not canonical")
	}
	return raw, nil
}
