package main

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Ithildur/virtoka/internal/release"
)

func TestSignARM64Bundle(t *testing.T) {
	public, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	pkcs8, err := x509.MarshalPKCS8PrivateKey(private)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKIXPublicKey(public)
	if err != nil {
		t.Fatal(err)
	}
	trust := pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der})
	root := t.TempDir()
	bundle := filepath.Join(root, "bundle")
	if err := os.MkdirAll(filepath.Join(bundle, "artifacts"), 0o700); err != nil {
		t.Fatal(err)
	}
	write := func(name string, content []byte) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(root, name), content, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("signing.pem", pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: pkcs8}))
	write("trust.pem", append(trust, '\n'))
	write("bundle/install.sh", []byte("installer"))
	for _, file := range []string{
		"virtoka-linux-arm64", "node-installer.sh", "web.tar", "sbom.spdx.json", "third-party-notices.tar",
		"virtoka-node-pve-linux-amd64", "virtoka-node-native_qemu-linux-amd64", "virtoka-node-pve-linux-arm64",
	} {
		write("bundle/artifacts/"+file, []byte(file))
	}
	args := []string{"--bundle", bundle, "--panel-arch", "arm64", "--schema", "0",
		"--version", "0.0.1-alpha.1", "--node-version", "0.0.1-alpha.1"}
	if err := run(append(args, "--manifest-only"), io.Discard); err == nil {
		t.Fatal("prepared an ARM64 bundle without the ARM64 Native Node")
	}
	write("bundle/artifacts/virtoka-node-native_qemu-linux-arm64", []byte("native"))
	if err := run(append(args, "--manifest-only"), io.Discard); err != nil {
		t.Fatal(err)
	}
	unsigned, err := os.ReadFile(filepath.Join(bundle, "manifest.json"))
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"manifest.sig", "release-trust.pem"} {
		if _, err := os.Stat(filepath.Join(bundle, name)); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("unexpected %s before signing: %v", name, err)
		}
	}
	args = append(args, "--signing-key", filepath.Join(root, "signing.pem"), "--trust-key", filepath.Join(root, "trust.pem"))
	if err := run(append(args, "--manifest-only"), io.Discard); err == nil {
		t.Fatal("manifest preparation accepted signing credentials")
	}
	var output strings.Builder
	if err := run(args, &output); err != nil {
		t.Fatal(err)
	}
	signed, err := release.LoadBundle(bundle, public, 1)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(signed.Canonical, unsigned) {
		t.Fatal("offline and detached signing disagree on the manifest")
	}
	if !strings.Contains(output.String(), fmt.Sprintf("trust_fingerprint=SHA256:%x\n", sha256.Sum256(der))) {
		t.Fatalf("missing PKIX fingerprint in %q", output.String())
	}
	got, err := os.ReadFile(filepath.Join(bundle, "release-trust.pem"))
	if err != nil || !bytes.Equal(got, trust) {
		t.Fatalf("expected a canonical public key, got %q (%v)", got, err)
	}
}
