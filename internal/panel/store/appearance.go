package store

import (
	"context"
	"crypto/sha256"
	"encoding/json/v2"
	"fmt"
)

// Appearance is an immutable public snapshot shared by HTML and API responses.
// Revision retains the existing accent-setting revision contract.
type Appearance struct {
	AccentRGB  [3]int `json:"accent_rgb"`
	Revision   uint64 `json:"revision"`
	SiteName   string `json:"site_name"`
	LogoURL    string `json:"logo_url"`
	FaviconURL string `json:"favicon_url"`
	Timezone   string `json:"timezone"`
	logo       AppearanceImage
	favicon    AppearanceImage
}

// AppearanceImage contains canonical image bytes. Callers must not modify Content.
type AppearanceImage struct {
	Content   []byte
	MediaType string
	Hash      string
}

// Image returns an uploaded image from the same snapshot as its public metadata.
func (a *Appearance) Image(asset string) (AppearanceImage, bool) {
	switch asset {
	case "logo":
		return a.logo, len(a.logo.Content) != 0
	case "favicon":
		return a.favicon, len(a.favicon.Content) != 0
	default:
		return AppearanceImage{}, false
	}
}

// Appearance returns a read-only snapshot. Cold reads share the write gate so a
// concurrent settings commit cannot be overwritten by an older database read.
func (s *Platform) Appearance(ctx context.Context) (*Appearance, error) {
	if snapshot := s.appearance.Load(); snapshot != nil {
		return snapshot, nil
	}
	if err := s.acquireWrite(ctx); err != nil {
		return nil, err
	}
	defer s.releaseWrite()
	if snapshot := s.appearance.Load(); snapshot != nil {
		return snapshot, nil
	}
	rows, err := s.db.QueryContext(ctx, `SELECT key, value_json, revision FROM system_settings
		WHERE key IN ('accent_rgb', 'site_name', 'site_logo', 'site_favicon', 'panel_timezone')`)
	if err != nil {
		return nil, fmt.Errorf("read appearance: %w", err)
	}
	defer rows.Close()
	snapshot := new(Appearance)
	count := 0
	for rows.Next() {
		var key, raw string
		var revision uint64
		if err := rows.Scan(&key, &raw, &revision); err != nil {
			return nil, err
		}
		count++
		if key == "accent_rgb" {
			snapshot.AccentRGB, err = parseAccentRGB([]byte(raw))
			snapshot.Revision = revision
		} else {
			var value string
			if err = json.Unmarshal([]byte(raw), &value); err != nil {
				return nil, err
			}
			switch key {
			case "panel_timezone":
				snapshot.Timezone = value
			case "site_name":
				snapshot.SiteName = value
			case "site_logo":
				snapshot.logo, err = appearanceImage(value)
				if len(snapshot.logo.Content) != 0 {
					snapshot.LogoURL = "/api/v1/system/appearance/logo?hash=" + snapshot.logo.Hash
				}
			case "site_favicon":
				snapshot.favicon, err = appearanceImage(value)
				if len(snapshot.favicon.Content) != 0 {
					snapshot.FaviconURL = "/api/v1/system/appearance/favicon"
				}
			}
		}
		if err != nil {
			return nil, fmt.Errorf("decode appearance setting %s: %w", key, err)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if count != 5 {
		return nil, fmt.Errorf("appearance settings are incomplete")
	}
	s.appearance.Store(snapshot)
	return snapshot, nil
}

func appearanceImage(value string) (AppearanceImage, error) {
	if value == "" {
		return AppearanceImage{}, nil
	}
	content, mediaType, err := decodeBrandingImage(value)
	if err != nil {
		return AppearanceImage{}, err
	}
	return AppearanceImage{Content: content, MediaType: mediaType, Hash: fmt.Sprintf("%x", sha256.Sum256(content))}, nil
}
