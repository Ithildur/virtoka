package release

import (
	"crypto/ed25519"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"
)

// LoadBundle reads and verifies one candidate using an already trusted public
// key. A release bundle never gets to select its own trust anchor here.
func LoadBundle(root string, trust ed25519.PublicKey, signingKeySequence uint64) (SignedManifest, error) {
	if !filepath.IsAbs(root) || filepath.Clean(root) != root {
		return SignedManifest{}, fmt.Errorf("release bundle root must be an absolute clean path")
	}
	manifest, err := readBundleFile(filepath.Join(root, "manifest.json"), MaximumManifestSize)
	if err != nil {
		return SignedManifest{}, err
	}
	signature, err := readBundleFile(filepath.Join(root, "manifest.sig"), ed25519.SignatureSize)
	if err != nil || len(signature) != ed25519.SignatureSize {
		return SignedManifest{}, fmt.Errorf("release signature is invalid")
	}
	verified, err := VerifySigned(manifest, signature, trust, signingKeySequence)
	if err != nil {
		return SignedManifest{}, err
	}
	if err := VerifyBundle(root, verified.Manifest); err != nil {
		return SignedManifest{}, err
	}
	return verified, nil
}

func readBundleFile(path string, maximum int) (_ []byte, returnErr error) {
	fd, err := unix.Open(path, unix.O_RDONLY|unix.O_CLOEXEC|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return nil, fmt.Errorf("open release %s: %w", filepath.Base(path), err)
	}
	file := os.NewFile(uintptr(fd), path)
	defer func() { returnErr = errors.Join(returnErr, file.Close()) }()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > int64(maximum) {
		return nil, fmt.Errorf("release %s is not a bounded regular file", filepath.Base(path))
	}
	raw, err := io.ReadAll(io.LimitReader(file, int64(maximum)+1))
	if err != nil || len(raw) > maximum || int64(len(raw)) != info.Size() {
		return nil, fmt.Errorf("read release %s", filepath.Base(path))
	}
	return raw, nil
}
