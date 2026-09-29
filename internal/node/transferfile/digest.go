package transferfile

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"os"

	"github.com/Ithildur/virtoka/internal/contextio"
)

// Digest hashes from the current offset to EOF. The caller owns the open file.
func Digest(ctx context.Context, file *os.File) (string, error) {
	hash := sha256.New()
	if _, err := contextio.Copy(ctx, hash, file); err != nil {
		return "", err
	}
	return "sha256:" + hex.EncodeToString(hash.Sum(nil)), nil
}
