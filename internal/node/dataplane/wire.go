package dataplane

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/nodeproto"
)

const (
	transferProtocol = "virtoka-data-transfer-v1"
	maximumWireJSON  = 64 << 10
)

type transferHello struct {
	Protocol            string                         `json:"protocol"`
	Identity            nodeproto.DataTransferIdentity `json:"identity"`
	AuthorizationDigest string                         `json:"authorization_digest"`
}

type transferAccept struct {
	Protocol   string                `json:"protocol"`
	TransferID domain.DataTransferID `json:"transfer_id"`
	Offset     domain.Bytes          `json:"offset"`
}

type wireChunk struct {
	Sequence uint64
	Offset   domain.Bytes
	Payload  []byte
}

func writeJSONFrame(writer io.Writer, value any) error {
	payload, err := json.Marshal(value)
	if err != nil || len(payload) == 0 || len(payload) > maximumWireJSON {
		return fmt.Errorf("encode DataTransfer frame")
	}
	var length [4]byte
	binary.BigEndian.PutUint32(length[:], uint32(len(payload)))
	if _, err := writer.Write(length[:]); err != nil {
		return err
	}
	_, err = writer.Write(payload)
	return err
}

func readJSONFrame(reader io.Reader, target any) error {
	var length [4]byte
	if _, err := io.ReadFull(reader, length[:]); err != nil {
		return err
	}
	size := binary.BigEndian.Uint32(length[:])
	if size == 0 || size > maximumWireJSON {
		return fmt.Errorf("DataTransfer JSON frame is oversized")
	}
	payload := make([]byte, size)
	if _, err := io.ReadFull(reader, payload); err != nil {
		return err
	}
	return strictJSON(payload, target)
}

// Chunk header: sequence, offset, length, SHA-256. A zero length is the final
// marker and its digest bytes carry the manifest digest.
func writeChunk(writer io.Writer, sequence uint64, offset domain.Bytes, payload []byte) error {
	if len(payload) == 0 {
		return fmt.Errorf("empty DataTransfer chunk")
	}
	var header [8 + 8 + 4 + sha256.Size]byte
	binary.BigEndian.PutUint64(header[0:8], sequence)
	binary.BigEndian.PutUint64(header[8:16], uint64(offset))
	binary.BigEndian.PutUint32(header[16:20], uint32(len(payload)))
	digest := sha256.Sum256(payload)
	copy(header[20:], digest[:])
	if _, err := writer.Write(header[:]); err != nil {
		return err
	}
	_, err := writer.Write(payload)
	return err
}

func writeFinal(writer io.Writer, sequence uint64, offset domain.Bytes, digest string) error {
	raw, err := hex.DecodeString(digest[len("sha256:"):])
	if err != nil || len(raw) != sha256.Size {
		return fmt.Errorf("invalid final DataTransfer digest")
	}
	var header [8 + 8 + 4 + sha256.Size]byte
	binary.BigEndian.PutUint64(header[0:8], sequence)
	binary.BigEndian.PutUint64(header[8:16], uint64(offset))
	copy(header[20:], raw)
	_, err = writer.Write(header[:])
	return err
}

func readChunk(reader io.Reader, maximum uint32) (wireChunk, string, error) {
	var header [8 + 8 + 4 + sha256.Size]byte
	if _, err := io.ReadFull(reader, header[:]); err != nil {
		return wireChunk{}, "", err
	}
	chunk := wireChunk{Sequence: binary.BigEndian.Uint64(header[0:8]),
		Offset: domain.Bytes(binary.BigEndian.Uint64(header[8:16]))}
	length := binary.BigEndian.Uint32(header[16:20])
	if length == 0 {
		return chunk, "sha256:" + hex.EncodeToString(header[20:]), nil
	}
	if length > maximum {
		return wireChunk{}, "", fmt.Errorf("DataTransfer chunk exceeds manifest")
	}
	chunk.Payload = make([]byte, length)
	if _, err := io.ReadFull(reader, chunk.Payload); err != nil {
		return wireChunk{}, "", err
	}
	digest := sha256.Sum256(chunk.Payload)
	if subtle.ConstantTimeCompare(digest[:], header[20:]) != 1 {
		return wireChunk{}, "", fmt.Errorf("DataTransfer chunk digest differs")
	}
	return chunk, "", nil
}

func writeAck(writer io.Writer, offset domain.Bytes) error {
	var raw [8]byte
	binary.BigEndian.PutUint64(raw[:], uint64(offset))
	_, err := writer.Write(raw[:])
	return err
}

func readAck(reader io.Reader) (domain.Bytes, error) {
	var raw [8]byte
	_, err := io.ReadFull(reader, raw[:])
	return domain.Bytes(binary.BigEndian.Uint64(raw[:])), err
}
