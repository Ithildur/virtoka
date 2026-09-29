// Package releasefeed discovers published signed release archives.
package releasefeed

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/Ithildur/virtoka/internal/version"
)

const (
	defaultAPI       = "https://api.github.com/repos/Ithildur/virtoka/releases"
	pageSize         = 100
	maximumPages     = 10
	maximumPageBytes = 4 << 20
	maximumAssetSize = 1 << 30
)

// Asset is the bounded HTTPS archive selected from one published release.
type Asset struct {
	Version string `json:"version"`
	URL     string `json:"url"`
	Size    int64  `json:"size"`
}

// Source reads GitHub's release metadata. Archive authenticity is still
// decided by the embedded signed manifest, never by this discovery feed.
type Source struct {
	client *http.Client
	apiURL string
}

type githubRelease struct {
	TagName    string        `json:"tag_name"`
	Draft      bool          `json:"draft"`
	Prerelease bool          `json:"prerelease"`
	Assets     []githubAsset `json:"assets"`
}

type githubAsset struct {
	Name string `json:"name"`
	URL  string `json:"browser_download_url"`
	Size int64  `json:"size"`
}

// New constructs the fixed official release source.
func New() Source {
	return Source{
		client: &http.Client{
			CheckRedirect: func(request *http.Request, via []*http.Request) error {
				if len(via) >= 5 {
					return errors.New("too many release redirects")
				}
				if !strings.EqualFold(request.URL.Scheme, "https") {
					return errors.New("release redirect must use HTTPS")
				}
				return nil
			},
		},
		apiURL: defaultAPI,
	}
}

// Latest returns the highest published version accepted by the channel.
// The prerelease channel also sees stable releases so it never proposes a
// lower prerelease over a newer stable version.
func (source Source) Latest(ctx context.Context, channel version.Channel) (Asset, error) {
	items, err := source.list(ctx)
	if err != nil {
		return Asset{}, err
	}
	var latest Asset
	for _, item := range items {
		asset, ok := releaseAsset(item)
		if !ok || !inChannel(item, channel) {
			continue
		}
		if latest.Version == "" {
			latest = asset
			continue
		}
		comparison, compareErr := version.Compare(asset.Version, latest.Version)
		if compareErr == nil && comparison > 0 {
			latest = asset
		}
	}
	if latest.Version == "" {
		return Asset{}, fmt.Errorf("no published %s release for %s", channel, runtime.GOARCH)
	}
	return latest, nil
}

// Find returns one exact published release.
func (source Source) Find(ctx context.Context, target string) (Asset, error) {
	if err := version.Validate(target); err != nil {
		return Asset{}, err
	}
	items, err := source.list(ctx)
	if err != nil {
		return Asset{}, err
	}
	for _, item := range items {
		if item.Draft || strings.TrimSpace(item.TagName) != target {
			continue
		}
		channel, channelErr := version.ChannelFor(target)
		if channelErr != nil || item.Prerelease != (channel == version.ChannelPrerelease) {
			return Asset{}, fmt.Errorf("release %s metadata disagrees with its SemVer channel", target)
		}
		asset, ok := releaseAsset(item)
		if !ok {
			return Asset{}, fmt.Errorf("release %s lacks %s", target, assetName(target))
		}
		return asset, nil
	}
	return Asset{}, fmt.Errorf("published release %s was not found", target)
}

func (source Source) list(ctx context.Context) ([]githubRelease, error) {
	if source.client == nil || strings.TrimSpace(source.apiURL) == "" {
		return nil, errors.New("release source is not initialized")
	}
	var releases []githubRelease
	for page := 1; page <= maximumPages; page++ {
		items, err := source.page(ctx, page)
		if err != nil {
			return nil, err
		}
		releases = append(releases, items...)
		if len(items) < pageSize {
			return releases, nil
		}
	}
	return nil, fmt.Errorf("release list exceeds %d pages", maximumPages)
}

func (source Source) page(ctx context.Context, page int) ([]githubRelease, error) {
	requestContext, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	endpoint, err := url.Parse(source.apiURL)
	if err != nil || !strings.EqualFold(endpoint.Scheme, "https") || endpoint.Host == "" {
		return nil, errors.New("release API must be an absolute HTTPS URL")
	}
	query := endpoint.Query()
	query.Set("per_page", strconv.Itoa(pageSize))
	query.Set("page", strconv.Itoa(page))
	endpoint.RawQuery = query.Encode()
	request, err := http.NewRequestWithContext(requestContext, http.MethodGet, endpoint.String(), nil)
	if err != nil {
		return nil, err
	}
	request.Header.Set("Accept", "application/vnd.github+json")
	request.Header.Set("User-Agent", "Virtoka-Updater")
	response, err := source.client.Do(request)
	if err != nil {
		return nil, fmt.Errorf("fetch release page %d: %w", page, err)
	}
	defer response.Body.Close()
	if response.StatusCode < http.StatusOK || response.StatusCode >= http.StatusMultipleChoices {
		_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, 4<<10))
		return nil, fmt.Errorf("fetch release page %d: HTTP %s", page, response.Status)
	}
	raw, err := io.ReadAll(io.LimitReader(response.Body, maximumPageBytes+1))
	if err != nil {
		return nil, fmt.Errorf("read release page %d: %w", page, err)
	}
	if len(raw) > maximumPageBytes {
		return nil, fmt.Errorf("release page %d exceeds %d bytes", page, maximumPageBytes)
	}
	var items []githubRelease
	if err := json.Unmarshal(raw, &items); err != nil {
		return nil, fmt.Errorf("decode release page %d: %w", page, err)
	}
	return items, nil
}

func inChannel(item githubRelease, channel version.Channel) bool {
	if item.Draft {
		return false
	}
	itemChannel, err := version.ChannelFor(strings.TrimSpace(item.TagName))
	if err != nil || item.Prerelease != (itemChannel == version.ChannelPrerelease) {
		return false
	}
	return itemChannel == channel || channel == version.ChannelPrerelease && itemChannel == version.ChannelRelease
}

func releaseAsset(item githubRelease) (Asset, bool) {
	tag := strings.TrimSpace(item.TagName)
	if item.Draft || version.Validate(tag) != nil {
		return Asset{}, false
	}
	wanted := assetName(tag)
	for _, candidate := range item.Assets {
		if candidate.Name != wanted || candidate.Size <= 0 || candidate.Size > maximumAssetSize {
			continue
		}
		endpoint, err := url.Parse(candidate.URL)
		if err != nil || !strings.EqualFold(endpoint.Scheme, "https") || endpoint.Host == "" {
			continue
		}
		return Asset{Version: tag, URL: endpoint.String(), Size: candidate.Size}, true
	}
	return Asset{}, false
}

func assetName(productVersion string) string {
	return "virtoka-" + productVersion + "-linux-" + runtime.GOARCH + ".tar.gz"
}
