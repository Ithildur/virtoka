package security

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"unicode/utf8"

	"golang.org/x/crypto/argon2"
)

const (
	passwordAlgorithm = "argon2id"
	passwordVersion   = argon2.Version
	passwordMemoryKiB = 19 * 1024
	passwordTime      = 2
	passwordThreads   = 1
	passwordSaltBytes = 16
	passwordHashBytes = 32
	minPasswordChars  = 15

	// MaxPasswordBytes bounds authentication work without silently truncating.
	MaxPasswordBytes = 1024
)

type passwordParameters struct {
	memory  uint32
	time    uint32
	threads uint8
}

// HashPassword returns a self-describing Argon2id PHC string.
func HashPassword(password string) (string, error) {
	if err := ValidatePassword(password); err != nil {
		return "", err
	}
	salt := make([]byte, passwordSaltBytes)
	if _, err := rand.Read(salt); err != nil {
		return "", fmt.Errorf("generate password salt: %w", err)
	}
	hash := argon2.IDKey([]byte(password), salt, passwordTime, passwordMemoryKiB, passwordThreads, passwordHashBytes)
	return fmt.Sprintf("$%s$v=%d$m=%d,t=%d,p=%d$%s$%s",
		passwordAlgorithm,
		passwordVersion,
		passwordMemoryKiB,
		passwordTime,
		passwordThreads,
		base64.RawStdEncoding.EncodeToString(salt),
		base64.RawStdEncoding.EncodeToString(hash),
	), nil
}

// CheckPassword verifies a PHC string and reports whether successful login
// should replace it with the current Argon2id parameters.
func CheckPassword(password string, encoded string) (valid bool, needsUpgrade bool) {
	if !utf8.ValidString(password) || len(password) > MaxPasswordBytes {
		return false, false
	}
	parameters, salt, expected, ok := parsePasswordHash(encoded)
	if !ok {
		// Keep failure work non-trivial without accepting another algorithm.
		salt = make([]byte, passwordSaltBytes)
		expected = make([]byte, passwordHashBytes)
		parameters = passwordParameters{memory: passwordMemoryKiB, time: passwordTime, threads: passwordThreads}
	}
	actual := argon2.IDKey([]byte(password), salt, parameters.time, parameters.memory, parameters.threads, uint32(len(expected)))
	matched := subtle.ConstantTimeCompare(actual, expected) == 1 && ok
	if !matched {
		return false, false
	}
	return true, parameters.memory != passwordMemoryKiB || parameters.time != passwordTime || parameters.threads != passwordThreads || len(salt) != passwordSaltBytes || len(expected) != passwordHashBytes
}

// ValidatePassword enforces length only; it permits Unicode and whitespace
// within the password and never applies composition rules.
func ValidatePassword(password string) error {
	if !utf8.ValidString(password) {
		return errors.New("password must be valid UTF-8")
	}
	if utf8.RuneCountInString(password) < minPasswordChars {
		return fmt.Errorf("password must be at least %d characters", minPasswordChars)
	}
	if len(password) > MaxPasswordBytes {
		return fmt.Errorf("password must be at most %d bytes", MaxPasswordBytes)
	}
	return nil
}

func parsePasswordHash(encoded string) (passwordParameters, []byte, []byte, bool) {
	parts := strings.Split(encoded, "$")
	if len(parts) != 6 || parts[0] != "" || parts[1] != passwordAlgorithm || parts[2] != "v="+strconv.Itoa(passwordVersion) {
		return passwordParameters{}, nil, nil, false
	}
	parameters, ok := parsePasswordParameters(parts[3])
	if !ok {
		return passwordParameters{}, nil, nil, false
	}
	salt, err := base64.RawStdEncoding.Strict().DecodeString(parts[4])
	if err != nil || len(salt) < 16 || len(salt) > 64 {
		return passwordParameters{}, nil, nil, false
	}
	hash, err := base64.RawStdEncoding.Strict().DecodeString(parts[5])
	if err != nil || len(hash) < 16 || len(hash) > 64 {
		return passwordParameters{}, nil, nil, false
	}
	return parameters, salt, hash, true
}

func parsePasswordParameters(raw string) (passwordParameters, bool) {
	parts := strings.Split(raw, ",")
	if len(parts) != 3 {
		return passwordParameters{}, false
	}
	memory, ok := parsePHCParameter(parts[0], "m", 7*1024, 256*1024)
	if !ok {
		return passwordParameters{}, false
	}
	timeCost, ok := parsePHCParameter(parts[1], "t", 1, 10)
	if !ok {
		return passwordParameters{}, false
	}
	threads, ok := parsePHCParameter(parts[2], "p", 1, 16)
	if !ok {
		return passwordParameters{}, false
	}
	return passwordParameters{memory: memory, time: timeCost, threads: uint8(threads)}, true
}

func parsePHCParameter(raw string, name string, minimum uint32, maximum uint32) (uint32, bool) {
	prefix := name + "="
	if !strings.HasPrefix(raw, prefix) {
		return 0, false
	}
	value, err := strconv.ParseUint(strings.TrimPrefix(raw, prefix), 10, 32)
	if err != nil || uint32(value) < minimum || uint32(value) > maximum {
		return 0, false
	}
	return uint32(value), true
}
