// Package imagecatalog verifies and synchronizes signed image catalogs.
package imagecatalog

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"net/url"
	"strings"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/outbound"
	"github.com/Ithildur/virtoka/internal/panel/store"
)

const (
	format   = "virtoka-image-catalog/v2"
	maxBytes = 1 << 20
)

type envelope struct {
	Schema    string          `json:"schema"`
	Manifest  json.RawMessage `json:"manifest"`
	Signature string          `json:"signature"`
}

type manifest struct {
	Sequence uint64  `json:"sequence"`
	Images   []image `json:"images"`
}

type image struct {
	Key      string                  `json:"key"`
	Name     string                  `json:"name"`
	Kind     domain.CatalogImageKind `json:"kind"`
	Revision revision                `json:"revision"`
}

type revision struct {
	ObjectKey string               `json:"object_key"`
	SHA256    string               `json:"sha256"`
	SizeBytes uint64               `json:"size_bytes"`
	Format    string               `json:"format"`
	Contract  domain.ImageContract `json:"contract"`
}

// Verify authenticates Catalog v2 before resolving object keys against the configured origin.
func Verify(raw []byte, publicKey ed25519.PublicKey, origin *url.URL) (store.ImageCatalog, error) {
	if len(raw) == 0 || len(raw) > maxBytes || len(publicKey) != ed25519.PublicKeySize || origin == nil {
		return store.ImageCatalog{}, fmt.Errorf("image catalog input is invalid")
	}
	var signed envelope
	if err := decodeStrict(raw, &signed); err != nil {
		return store.ImageCatalog{}, fmt.Errorf("decode image catalog: %w", err)
	}
	if signed.Schema != format {
		return store.ImageCatalog{}, fmt.Errorf("image catalog identity is invalid")
	}
	var content manifest
	if err := decodeStrict(signed.Manifest, &content); err != nil {
		return store.ImageCatalog{}, fmt.Errorf("decode image catalog manifest: %w", err)
	}
	if err := content.validate(); err != nil {
		return store.ImageCatalog{}, err
	}
	canonical, err := canonicalJSON(signed.Manifest)
	if err != nil {
		return store.ImageCatalog{}, fmt.Errorf("canonicalize image catalog: %w", err)
	}
	signature, err := base64.StdEncoding.Strict().DecodeString(signed.Signature)
	if err != nil || len(signature) != ed25519.SignatureSize || !ed25519.Verify(publicKey, canonical, signature) {
		return store.ImageCatalog{}, fmt.Errorf("image catalog signature is invalid")
	}
	digest := sha256.Sum256(canonical)
	verified := store.ImageCatalog{
		Sequence: content.Sequence, ManifestDigest: "sha256:" + hex.EncodeToString(digest[:]),
		Images: make([]store.SubscriptionImage, 0, len(content.Images)),
	}
	for _, item := range content.Images {
		source, err := outbound.ValidatePublicHTTPSURL(origin.ResolveReference(&url.URL{Path: item.Revision.ObjectKey}).String())
		if err != nil {
			return store.ImageCatalog{}, fmt.Errorf("image catalog source: %w", err)
		}
		verified.Images = append(verified.Images, store.SubscriptionImage{
			Key: item.Key, Name: item.Name, Kind: item.Kind,
			Digest: item.Revision.SHA256, SizeBytes: domain.Bytes(item.Revision.SizeBytes),
			Format: item.Revision.Format, Contract: item.Revision.Contract,
			SourceURL: source,
		})
	}
	return verified, nil
}

func (content manifest) validate() error {
	if content.Sequence == 0 || content.Sequence > math.MaxInt64 || len(content.Images) == 0 {
		return fmt.Errorf("image catalog manifest is invalid")
	}
	keys := make(map[string]struct{}, len(content.Images))
	names := make(map[string]struct{}, len(content.Images))
	for _, item := range content.Images {
		if !validKey(item.Key) || item.Name == "" || strings.TrimSpace(item.Name) != item.Name ||
			len(item.Name) > 128 || item.Kind.Validate() != nil {
			return fmt.Errorf("image catalog identity is invalid")
		}
		if _, exists := keys[item.Key]; exists {
			return fmt.Errorf("image catalog key is duplicated")
		}
		if _, exists := names[item.Name]; exists {
			return fmt.Errorf("image catalog name is duplicated")
		}
		if err := item.Revision.validate(item.Kind); err != nil {
			return err
		}
		keys[item.Key] = struct{}{}
		names[item.Name] = struct{}{}
	}
	return nil
}

func (value revision) validate(kind domain.CatalogImageKind) error {
	if !validDigest(value.SHA256) || value.SizeBytes == 0 || value.SizeBytes > math.MaxInt64 ||
		(value.Format != "qcow2" && value.Format != "raw" && value.Format != "iso") {
		return fmt.Errorf("image catalog revision is invalid")
	}
	if value.ObjectKey == "." || !fs.ValidPath(value.ObjectKey) || strings.ContainsAny(value.ObjectKey, "\\?#") {
		return fmt.Errorf("image catalog object key is invalid")
	}
	if err := value.Contract.Validate(value.Format); err != nil {
		return fmt.Errorf("image catalog contract is invalid: %w", err)
	}
	if err := kind.Accepts(value.Contract, value.Format); err != nil {
		return fmt.Errorf("image catalog kind is invalid: %w", err)
	}
	return nil
}

func decodeStrict(raw []byte, destination any) error {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(destination); err != nil {
		return err
	}
	if err := decoder.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return fmt.Errorf("JSON contains trailing data")
	}
	return nil
}

func canonicalJSON(raw []byte) ([]byte, error) {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil {
		return nil, err
	}
	if err := decoder.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("JSON contains trailing data")
	}
	return json.Marshal(value)
}

func validKey(value string) bool {
	if len(value) == 0 || len(value) > 64 {
		return false
	}
	for index := range len(value) {
		character := value[index]
		if character >= 'a' && character <= 'z' || character >= '0' && character <= '9' ||
			index > 0 && character == '-' {
			continue
		}
		return false
	}
	return true
}

func validDigest(value string) bool {
	if len(value) != len("sha256:")+sha256.Size*2 || !strings.HasPrefix(value, "sha256:") {
		return false
	}
	_, err := hex.DecodeString(strings.TrimPrefix(value, "sha256:"))
	return err == nil
}
