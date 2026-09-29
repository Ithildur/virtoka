package credential

import (
	"bytes"
	"crypto/rand"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"sync"

	"golang.org/x/crypto/chacha20poly1305"
	"golang.org/x/sys/unix"
)

const (
	keyringFormatVersion = 1
	cipherVersionXChaCha = 1
)

// Envelope is one versioned XChaCha20-Poly1305 ciphertext.
type Envelope struct {
	CipherVersion uint32
	KeyVersion    uint32
	Ciphertext    []byte
}

// Keyring holds independently generated data-encryption keys by version.
// It never derives keys from passwords or other platform identities.
type Keyring struct {
	mu     sync.RWMutex
	active uint32
	keys   map[uint32][chacha20poly1305.KeySize]byte
}

type keyringFile struct {
	Format uint32         `json:"format"`
	Active uint32         `json:"active"`
	Keys   []keyringEntry `json:"keys"`
}

type keyringEntry struct {
	Version uint32 `json:"version"`
	Key     string `json:"key"`
}

// NewKeyring creates a one-key in-memory keyring using the operating-system CSPRNG.
func NewKeyring() (*Keyring, error) {
	key, err := randomKey()
	if err != nil {
		return nil, err
	}
	return &Keyring{active: 1, keys: map[uint32][chacha20poly1305.KeySize]byte{1: key}}, nil
}

// ActiveVersion returns the key version used for new ciphertexts.
func (k *Keyring) ActiveVersion() uint32 {
	if k == nil {
		return 0
	}
	k.mu.RLock()
	defer k.mu.RUnlock()
	return k.active
}

// HasVersion reports whether ciphertext for version can be opened.
func (k *Keyring) HasVersion(version uint32) bool {
	_, ok := k.key(version)
	return ok
}

// Seal encrypts bytes under the active key and authenticates a domain plus
// immutable record fields. Callers must not include mutable display values.
func (k *Keyring) Seal(domain string, immutableFields []string, plaintext []byte) (Envelope, error) {
	if k == nil {
		return Envelope{}, errors.New("credential keyring is required")
	}
	k.mu.RLock()
	version := k.active
	k.mu.RUnlock()
	return k.SealWithVersion(version, domain, immutableFields, plaintext)
}

// SealWithVersion encrypts with one already staged key. It exists for the
// maintenance-only re-encryption transaction; ordinary writes use Seal.
func (k *Keyring) SealWithVersion(version uint32, domain string, immutableFields []string, plaintext []byte) (Envelope, error) {
	if err := validateDomain(domain); err != nil {
		return Envelope{}, err
	}
	key, ok := k.key(version)
	if !ok {
		return Envelope{}, fmt.Errorf("credential key version %d is unavailable", version)
	}
	aead, err := chacha20poly1305.NewX(key[:])
	if err != nil {
		return Envelope{}, fmt.Errorf("create credential AEAD: %w", err)
	}
	nonce := make([]byte, chacha20poly1305.NonceSizeX)
	if _, err := rand.Read(nonce); err != nil {
		return Envelope{}, fmt.Errorf("generate credential nonce: %w", err)
	}
	aad := associatedData(domain, immutableFields)
	ciphertext := aead.Seal(nonce, nonce, plaintext, aad)
	return Envelope{
		CipherVersion: cipherVersionXChaCha,
		KeyVersion:    version,
		Ciphertext:    ciphertext,
	}, nil
}

// Open authenticates and decrypts one envelope with the exact same record fields.
func (k *Keyring) Open(envelope Envelope, domain string, immutableFields []string) ([]byte, error) {
	if err := validateDomain(domain); err != nil {
		return nil, err
	}
	if envelope.CipherVersion != cipherVersionXChaCha {
		return nil, ErrInvalidCiphertext
	}
	key, ok := k.key(envelope.KeyVersion)
	if !ok {
		return nil, fmt.Errorf("%w: credential key version %d is unavailable", ErrInvalidCiphertext, envelope.KeyVersion)
	}
	if len(envelope.Ciphertext) < chacha20poly1305.NonceSizeX+chacha20poly1305.Overhead {
		return nil, ErrInvalidCiphertext
	}
	aead, err := chacha20poly1305.NewX(key[:])
	if err != nil {
		return nil, fmt.Errorf("create credential AEAD: %w", err)
	}
	nonce := envelope.Ciphertext[:chacha20poly1305.NonceSizeX]
	plaintext, err := aead.Open(nil, nonce, envelope.Ciphertext[chacha20poly1305.NonceSizeX:], associatedData(domain, immutableFields))
	if err != nil {
		return nil, ErrInvalidCiphertext
	}
	return plaintext, nil
}

// Stage adds a freshly generated key without changing the active key. The
// staged key must be durably saved before ciphertext can reference it.
func (k *Keyring) Stage() (uint32, error) {
	if k == nil {
		return 0, errors.New("credential keyring is required")
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	if len(k.keys) == 0 || k.active == 0 {
		return 0, errors.New("credential keyring is not initialized")
	}
	var highest uint32
	for version := range k.keys {
		if version > highest {
			highest = version
		}
	}
	if highest == ^uint32(0) {
		return 0, errors.New("credential key version is exhausted")
	}
	key, err := randomKey()
	if err != nil {
		return 0, err
	}
	version := highest + 1
	k.keys[version] = key
	return version, nil
}

// Activate switches new encryption to an already staged version.
func (k *Keyring) Activate(version uint32) error {
	if k == nil || version == 0 {
		return errors.New("credential key version is required")
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	if _, ok := k.keys[version]; !ok {
		return fmt.Errorf("credential key version %d does not exist", version)
	}
	k.active = version
	return nil
}

// CreateKeyring atomically creates a new root-only keyring file.
func CreateKeyring(path string) (*Keyring, error) {
	if _, err := os.Lstat(path); err == nil {
		return nil, fmt.Errorf("credential keyring %s already exists", path)
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("inspect credential keyring %s: %w", path, err)
	}
	keyring, err := NewKeyring()
	if err != nil {
		return nil, err
	}
	if err := keyring.Save(path); err != nil {
		keyring.clear()
		return nil, err
	}
	return keyring, nil
}

// LoadKeyring reads a root/service-group protected regular file without following symlinks.
func LoadKeyring(path string) (_ *Keyring, err error) {
	file, err := openProtected(path)
	if err != nil {
		return nil, err
	}
	defer func() {
		err = errors.Join(err, file.Close())
	}()
	raw, err := io.ReadAll(io.LimitReader(file, 64*1024+1))
	if err != nil {
		return nil, fmt.Errorf("read credential keyring %s: %w", path, err)
	}
	if len(raw) > 64*1024 {
		return nil, fmt.Errorf("credential keyring %s is too large", path)
	}
	return decodeKeyring(raw)
}

// Save atomically replaces a keyring file and fsyncs both file and parent directory.
func (k *Keyring) Save(path string) error {
	if path == "" {
		return errors.New("credential keyring path is required")
	}
	raw, err := k.encode()
	if err != nil {
		return err
	}
	directory := filepath.Dir(path)
	if err := os.MkdirAll(directory, 0o750); err != nil {
		return fmt.Errorf("create credential keyring directory: %w", err)
	}
	temporary, err := os.CreateTemp(directory, ".credential-keyring-*")
	if err != nil {
		return fmt.Errorf("create credential keyring staging file: %w", err)
	}
	temporaryPath := temporary.Name()
	committed := false
	defer func() {
		_ = temporary.Close()
		if !committed {
			_ = os.Remove(temporaryPath)
		}
	}()
	if err := temporary.Chmod(0o640); err != nil {
		return fmt.Errorf("secure credential keyring staging file: %w", err)
	}
	if _, err := temporary.Write(raw); err != nil {
		return fmt.Errorf("write credential keyring staging file: %w", err)
	}
	if err := temporary.Sync(); err != nil {
		return fmt.Errorf("sync credential keyring staging file: %w", err)
	}
	if err := temporary.Close(); err != nil {
		return fmt.Errorf("close credential keyring staging file: %w", err)
	}
	if err := os.Rename(temporaryPath, path); err != nil {
		return fmt.Errorf("activate credential keyring: %w", err)
	}
	committed = true
	dir, err := os.Open(directory)
	if err != nil {
		return fmt.Errorf("open credential keyring directory: %w", err)
	}
	defer dir.Close()
	if err := dir.Sync(); err != nil {
		return fmt.Errorf("sync credential keyring directory: %w", err)
	}
	return nil
}

func (k *Keyring) encode() ([]byte, error) {
	if k == nil {
		return nil, errors.New("credential keyring is not initialized")
	}
	k.mu.RLock()
	defer k.mu.RUnlock()
	if k.active == 0 || len(k.keys) == 0 {
		return nil, errors.New("credential keyring is not initialized")
	}
	versions := make([]int, 0, len(k.keys))
	for version := range k.keys {
		versions = append(versions, int(version))
	}
	sort.Ints(versions)
	file := keyringFile{Format: keyringFormatVersion, Active: k.active, Keys: make([]keyringEntry, 0, len(versions))}
	for _, rawVersion := range versions {
		version := uint32(rawVersion)
		key := k.keys[version]
		file.Keys = append(file.Keys, keyringEntry{Version: version, Key: base64.RawStdEncoding.EncodeToString(key[:])})
	}
	return json.Marshal(file)
}

func decodeKeyring(raw []byte) (*Keyring, error) {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	var file keyringFile
	if err := decoder.Decode(&file); err != nil {
		return nil, fmt.Errorf("decode credential keyring: %w", err)
	}
	if decoder.Decode(&struct{}{}) != io.EOF {
		return nil, errors.New("decode credential keyring: trailing data")
	}
	if file.Format != keyringFormatVersion || file.Active == 0 || len(file.Keys) == 0 {
		return nil, errors.New("credential keyring format is invalid")
	}
	keyring := &Keyring{active: file.Active, keys: make(map[uint32][chacha20poly1305.KeySize]byte, len(file.Keys))}
	for _, entry := range file.Keys {
		if entry.Version == 0 {
			return nil, errors.New("credential key version must be positive")
		}
		if _, duplicate := keyring.keys[entry.Version]; duplicate {
			return nil, fmt.Errorf("credential key version %d is duplicated", entry.Version)
		}
		rawKey, err := base64.RawStdEncoding.DecodeString(entry.Key)
		if err != nil || len(rawKey) != chacha20poly1305.KeySize {
			return nil, fmt.Errorf("credential key version %d is invalid", entry.Version)
		}
		var key [chacha20poly1305.KeySize]byte
		copy(key[:], rawKey)
		clear(rawKey)
		keyring.keys[entry.Version] = key
	}
	if _, ok := keyring.keys[keyring.active]; !ok {
		return nil, errors.New("active credential key is unavailable")
	}
	return keyring, nil
}

func openProtected(path string) (*os.File, error) {
	if path == "" {
		return nil, errors.New("credential keyring path is required")
	}
	fd, err := unix.Open(path, unix.O_RDONLY|unix.O_CLOEXEC|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return nil, fmt.Errorf("open credential keyring %s: %w", path, err)
	}
	file := os.NewFile(uintptr(fd), path)
	if file == nil {
		_ = unix.Close(fd)
		return nil, fmt.Errorf("open credential keyring %s: invalid file descriptor", path)
	}
	info, err := file.Stat()
	if err != nil {
		_ = file.Close()
		return nil, fmt.Errorf("inspect credential keyring %s: %w", path, err)
	}
	if !info.Mode().IsRegular() {
		_ = file.Close()
		return nil, fmt.Errorf("credential keyring %s must be a regular file", path)
	}
	if permissions := info.Mode().Perm(); permissions&0o027 != 0 {
		_ = file.Close()
		return nil, fmt.Errorf("credential keyring %s permissions %04o allow group write or other-user access", path, permissions)
	}
	return file, nil
}

func associatedData(domain string, fields []string) []byte {
	var buffer bytes.Buffer
	writeAADPart(&buffer, "virtoka:credential:v1")
	writeAADPart(&buffer, domain)
	for _, field := range fields {
		writeAADPart(&buffer, field)
	}
	return buffer.Bytes()
}

func writeAADPart(buffer *bytes.Buffer, value string) {
	var length [4]byte
	binary.BigEndian.PutUint32(length[:], uint32(len(value)))
	buffer.Write(length[:])
	buffer.WriteString(value)
}

func validateDomain(domain string) error {
	if domain == "" || len(domain) > 128 {
		return errors.New("credential encryption domain is required and must be at most 128 bytes")
	}
	return nil
}

func (k *Keyring) key(version uint32) ([chacha20poly1305.KeySize]byte, bool) {
	if k == nil {
		return [chacha20poly1305.KeySize]byte{}, false
	}
	k.mu.RLock()
	defer k.mu.RUnlock()
	key, ok := k.keys[version]
	return key, ok
}

func randomKey() ([chacha20poly1305.KeySize]byte, error) {
	var key [chacha20poly1305.KeySize]byte
	if _, err := rand.Read(key[:]); err != nil {
		return key, fmt.Errorf("generate credential key: %w", err)
	}
	return key, nil
}

func (k *Keyring) clear() {
	if k == nil {
		return
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	for version, key := range k.keys {
		clear(key[:])
		delete(k.keys, version)
	}
	k.active = 0
}
