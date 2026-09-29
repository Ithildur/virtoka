package store

import (
	"bytes"
	"encoding/base64"
	"encoding/json/v2"
	"fmt"
	"image"
	"image/jpeg"
	"image/png"
	"strings"
	"unicode"
	"unicode/utf8"
)

const brandingImageLimit = 256 << 10

func canonicalBrandingValue(key string, raw []byte) ([]byte, error) {
	if len(raw) > base64.StdEncoding.EncodedLen(brandingImageLimit)+128 {
		return nil, fmt.Errorf("branding image exceeds 256 KiB")
	}
	var value *string
	if err := json.Unmarshal(raw, &value); err != nil || value == nil {
		return nil, fmt.Errorf("branding setting requires a string")
	}
	if key == "site_name" {
		name := strings.TrimSpace(*value)
		if name == "" || utf8.RuneCountInString(name) > 64 || strings.ContainsFunc(name, unicode.IsControl) {
			return nil, fmt.Errorf("site name requires 1 to 64 characters without control characters")
		}
		return json.Marshal(name)
	}
	if *value == "" {
		return json.Marshal("")
	}
	content, mediaType, err := decodeBrandingImage(*value)
	if err != nil {
		return nil, err
	}
	config, _, err := image.DecodeConfig(bytes.NewReader(content))
	limit := 1024
	if key == "site_favicon" {
		limit = 256
	}
	if err != nil || config.Width < 1 || config.Height < 1 || config.Width > limit || config.Height > limit {
		return nil, fmt.Errorf("branding image dimensions exceed %d pixels", limit)
	}
	decoded, _, err := image.Decode(bytes.NewReader(content))
	if err != nil {
		return nil, fmt.Errorf("invalid branding image: %w", err)
	}
	// Re-encode to retain only decoded pixels, never uploaded metadata or trailing content.
	var canonical bytes.Buffer
	if mediaType == "image/png" {
		err = png.Encode(&canonical, decoded)
	} else {
		err = jpeg.Encode(&canonical, decoded, &jpeg.Options{Quality: 90})
	}
	if err != nil {
		return nil, err
	}
	if canonical.Len() > brandingImageLimit {
		return nil, fmt.Errorf("decoded branding image exceeds 256 KiB")
	}
	return json.Marshal("data:" + mediaType + ";base64," + base64.StdEncoding.EncodeToString(canonical.Bytes()))
}

func decodeBrandingImage(value string) ([]byte, string, error) {
	header, encoded, ok := strings.Cut(value, ",")
	if !ok || (header != "data:image/png;base64" && header != "data:image/jpeg;base64") ||
		len(encoded) > base64.StdEncoding.EncodedLen(brandingImageLimit) {
		return nil, "", fmt.Errorf("branding image must be PNG or JPEG, up to 256 KiB")
	}
	content, err := base64.StdEncoding.Strict().DecodeString(encoded)
	if err != nil || len(content) == 0 || len(content) > brandingImageLimit {
		return nil, "", fmt.Errorf("invalid branding image encoding")
	}
	mediaType := strings.TrimSuffix(strings.TrimPrefix(header, "data:"), ";base64")
	_, format, err := image.DecodeConfig(bytes.NewReader(content))
	if err != nil || "image/"+format != mediaType {
		return nil, "", fmt.Errorf("branding image type does not match its content")
	}
	return content, mediaType, nil
}
