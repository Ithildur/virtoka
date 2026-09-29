// Package backupcrypto implements the encrypted object format used by an
// untrusted BackupRepository. It owns only cryptography and stream framing;
// repository paths and backup lifecycle remain Provider concerns.
package backupcrypto

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"

	"golang.org/x/crypto/chacha20poly1305"
)

const (
	KeySize       = chacha20poly1305.KeySize
	ChunkSize     = 4 << 20
	headerSize    = 40
	formatVersion = uint16(1)
)

var objectMagic = [8]byte{'V', 'I', 'R', 'T', 'O', 'K', 'A', '1'}

// Envelope contains one random backup data key wrapped by the repository key.
// It is safe to store in the plaintext, digest-bound backup manifest.
type Envelope struct {
	Algorithm  string `json:"algorithm"`
	Nonce      []byte `json:"nonce"`
	WrappedKey []byte `json:"wrapped_key"`
}

// Header is the authenticated framing metadata at the start of each object.
type Header struct {
	PlaintextSize uint64
	ChunkSize     uint32
	NoncePrefix   [16]byte
	raw           [headerSize]byte
}

// NewEnvelope generates one random data key and wraps it with the repository
// key. The caller must clear the returned data key after use.
func NewEnvelope(repositoryKey []byte, associatedData ...string) (Envelope, []byte, error) {
	if len(repositoryKey) != KeySize {
		return Envelope{}, nil, fmt.Errorf("backup repository key must be %d bytes", KeySize)
	}
	aead, err := chacha20poly1305.NewX(repositoryKey)
	if err != nil {
		return Envelope{}, nil, err
	}
	dataKey := make([]byte, KeySize)
	nonce := make([]byte, chacha20poly1305.NonceSizeX)
	if _, err := io.ReadFull(rand.Reader, dataKey); err != nil {
		return Envelope{}, nil, fmt.Errorf("generate backup data key: %w", err)
	}
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		clear(dataKey)
		return Envelope{}, nil, fmt.Errorf("generate backup key nonce: %w", err)
	}
	wrapped := aead.Seal(nil, nonce, dataKey, encodeAssociatedData(associatedData))
	return Envelope{Algorithm: "xchacha20poly1305-envelope-v1", Nonce: nonce, WrappedKey: wrapped}, dataKey, nil
}

// OpenEnvelope authenticates and unwraps one backup data key.
func OpenEnvelope(repositoryKey []byte, envelope Envelope, associatedData ...string) ([]byte, error) {
	if len(repositoryKey) != KeySize || envelope.Algorithm != "xchacha20poly1305-envelope-v1" ||
		len(envelope.Nonce) != chacha20poly1305.NonceSizeX ||
		len(envelope.WrappedKey) != KeySize+chacha20poly1305.Overhead {
		return nil, fmt.Errorf("backup key envelope is invalid")
	}
	aead, err := chacha20poly1305.NewX(repositoryKey)
	if err != nil {
		return nil, err
	}
	key, err := aead.Open(nil, envelope.Nonce, envelope.WrappedKey, encodeAssociatedData(associatedData))
	if err != nil {
		return nil, fmt.Errorf("authenticate backup key envelope: %w", err)
	}
	return key, nil
}

// CiphertextSize returns the exact repository object size for one plaintext.
func CiphertextSize(plaintextSize uint64) (uint64, error) {
	if plaintextSize == 0 {
		return 0, fmt.Errorf("backup plaintext is empty")
	}
	chunks := (plaintextSize + ChunkSize - 1) / ChunkSize
	if chunks > (math.MaxUint64-headerSize-plaintextSize)/chacha20poly1305.Overhead {
		return 0, fmt.Errorf("backup object size overflows")
	}
	return headerSize + plaintextSize + chunks*chacha20poly1305.Overhead, nil
}

// Encrypt writes one self-framed chunked AEAD object. Every chunk is bound to
// the immutable backup/object identity, header, index, and plaintext length.
func Encrypt(ctx context.Context, destination io.Writer, source io.Reader, plaintextSize uint64,
	dataKey []byte, associatedData ...string) error {
	if destination == nil || source == nil || len(dataKey) != KeySize {
		return fmt.Errorf("backup encryption input is invalid")
	}
	header, err := newHeader(plaintextSize)
	if err != nil {
		return err
	}
	if err := writeAll(destination, header.raw[:]); err != nil {
		return fmt.Errorf("write backup encryption header: %w", err)
	}
	aead, err := chacha20poly1305.NewX(dataKey)
	if err != nil {
		return err
	}
	buffer := make([]byte, ChunkSize)
	remaining := plaintextSize
	for index := uint64(0); remaining != 0; index++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		length := uint64(len(buffer))
		if remaining < length {
			length = remaining
		}
		chunk := buffer[:int(length)]
		if _, err := io.ReadFull(source, chunk); err != nil {
			return fmt.Errorf("read backup plaintext chunk: %w", err)
		}
		nonce := chunkNonce(header.NoncePrefix, index)
		sealed := aead.Seal(nil, nonce[:], chunk, chunkAssociatedData(header, index, length, associatedData))
		if err := writeAll(destination, sealed); err != nil {
			return fmt.Errorf("write encrypted backup chunk: %w", err)
		}
		remaining -= length
	}
	var extra [1]byte
	if count, err := source.Read(extra[:]); count != 0 || err != nil && !errors.Is(err, io.EOF) {
		return fmt.Errorf("backup plaintext size differs from framing")
	}
	return nil
}

// ReadHeader reads and validates the fixed object header. The source remains
// positioned at the first encrypted chunk.
func ReadHeader(source io.Reader) (Header, error) {
	var header Header
	if source == nil {
		return header, fmt.Errorf("backup ciphertext source is nil")
	}
	if _, err := io.ReadFull(source, header.raw[:]); err != nil {
		return header, fmt.Errorf("read backup encryption header: %w", err)
	}
	if string(header.raw[:8]) != string(objectMagic[:]) ||
		binary.BigEndian.Uint16(header.raw[8:10]) != formatVersion ||
		binary.BigEndian.Uint16(header.raw[10:12]) != 0 {
		return Header{}, fmt.Errorf("backup encryption header is invalid")
	}
	header.ChunkSize = binary.BigEndian.Uint32(header.raw[12:16])
	header.PlaintextSize = binary.BigEndian.Uint64(header.raw[16:24])
	copy(header.NoncePrefix[:], header.raw[24:40])
	if header.ChunkSize != ChunkSize || header.PlaintextSize == 0 {
		return Header{}, fmt.Errorf("backup encryption framing is unsupported")
	}
	return header, nil
}

// Decrypt authenticates the remainder of one object after ReadHeader and
// writes exactly Header.PlaintextSize bytes to destination.
func Decrypt(ctx context.Context, destination io.Writer, source io.Reader, header Header,
	dataKey []byte, associatedData ...string) error {
	if destination == nil || source == nil || len(dataKey) != KeySize ||
		header.ChunkSize != ChunkSize || header.PlaintextSize == 0 {
		return fmt.Errorf("backup decryption input is invalid")
	}
	aead, err := chacha20poly1305.NewX(dataKey)
	if err != nil {
		return err
	}
	buffer := make([]byte, ChunkSize+chacha20poly1305.Overhead)
	remaining := header.PlaintextSize
	for index := uint64(0); remaining != 0; index++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		length := uint64(ChunkSize)
		if remaining < length {
			length = remaining
		}
		sealed := buffer[:int(length)+chacha20poly1305.Overhead]
		if _, err := io.ReadFull(source, sealed); err != nil {
			return fmt.Errorf("read encrypted backup chunk: %w", err)
		}
		nonce := chunkNonce(header.NoncePrefix, index)
		plain, err := aead.Open(sealed[:0], nonce[:], sealed,
			chunkAssociatedData(header, index, length, associatedData))
		if err != nil {
			return fmt.Errorf("authenticate encrypted backup chunk %d: %w", index, err)
		}
		if err := writeAll(destination, plain); err != nil {
			return fmt.Errorf("write backup plaintext chunk: %w", err)
		}
		remaining -= length
	}
	var extra [1]byte
	if count, err := source.Read(extra[:]); count != 0 || err != nil && !errors.Is(err, io.EOF) {
		return fmt.Errorf("encrypted backup object has trailing data")
	}
	return nil
}

func newHeader(plaintextSize uint64) (Header, error) {
	if _, err := CiphertextSize(plaintextSize); err != nil {
		return Header{}, err
	}
	var header Header
	copy(header.raw[:8], objectMagic[:])
	binary.BigEndian.PutUint16(header.raw[8:10], formatVersion)
	binary.BigEndian.PutUint32(header.raw[12:16], ChunkSize)
	binary.BigEndian.PutUint64(header.raw[16:24], plaintextSize)
	if _, err := io.ReadFull(rand.Reader, header.raw[24:40]); err != nil {
		return Header{}, fmt.Errorf("generate backup object nonce: %w", err)
	}
	header.ChunkSize = ChunkSize
	header.PlaintextSize = plaintextSize
	copy(header.NoncePrefix[:], header.raw[24:40])
	return header, nil
}

func chunkNonce(prefix [16]byte, index uint64) [chacha20poly1305.NonceSizeX]byte {
	var nonce [chacha20poly1305.NonceSizeX]byte
	copy(nonce[:16], prefix[:])
	binary.BigEndian.PutUint64(nonce[16:], index)
	return nonce
}

func chunkAssociatedData(header Header, index, length uint64, values []string) []byte {
	encoded := encodeAssociatedData(values)
	result := make([]byte, 0, len(encoded)+len(header.raw)+16)
	result = append(result, encoded...)
	result = append(result, header.raw[:]...)
	var suffix [16]byte
	binary.BigEndian.PutUint64(suffix[:8], index)
	binary.BigEndian.PutUint64(suffix[8:], length)
	return append(result, suffix[:]...)
}

func encodeAssociatedData(values []string) []byte {
	length := 4
	for _, value := range values {
		length += 4 + len(value)
	}
	encoded := make([]byte, 4, length)
	binary.BigEndian.PutUint32(encoded, uint32(len(values)))
	for _, value := range values {
		var prefix [4]byte
		binary.BigEndian.PutUint32(prefix[:], uint32(len(value)))
		encoded = append(encoded, prefix[:]...)
		encoded = append(encoded, value...)
	}
	return encoded
}

func writeAll(destination io.Writer, value []byte) error {
	for len(value) != 0 {
		written, err := destination.Write(value)
		if written > 0 {
			value = value[written:]
		}
		if err != nil {
			return err
		}
		if written == 0 {
			return io.ErrShortWrite
		}
	}
	return nil
}
