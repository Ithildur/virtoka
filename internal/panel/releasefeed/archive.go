package releasefeed

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/Ithildur/virtoka/internal/version"
)

const (
	maximumArchiveEntries = 512
	maximumExpandedBytes  = 8 << 30
)

// Download writes exactly the size declared by the discovery feed.
func (source Source) Download(ctx context.Context, asset Asset, destination string) (returnErr error) {
	if source.client == nil || asset.Size <= 0 || asset.Size > maximumAssetSize || !filepath.IsAbs(destination) {
		return errors.New("release download input is invalid")
	}
	endpoint, err := url.Parse(asset.URL)
	if err != nil || !strings.EqualFold(endpoint.Scheme, "https") || endpoint.Host == "" {
		return errors.New("release download URL is invalid")
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint.String(), nil)
	if err != nil {
		return err
	}
	request.Header.Set("User-Agent", "Virtoka-Updater")
	response, err := source.client.Do(request)
	if err != nil {
		return fmt.Errorf("download release %s: %w", asset.Version, err)
	}
	defer response.Body.Close()
	if response.StatusCode < http.StatusOK || response.StatusCode >= http.StatusMultipleChoices {
		_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, 4<<10))
		return fmt.Errorf("download release %s: HTTP %s", asset.Version, response.Status)
	}
	if response.ContentLength >= 0 && response.ContentLength != asset.Size {
		return fmt.Errorf("release archive size changed from %d to %d", asset.Size, response.ContentLength)
	}
	file, err := os.OpenFile(destination, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer func() {
		returnErr = errors.Join(returnErr, file.Close())
		if returnErr != nil {
			_ = os.Remove(destination)
		}
	}()
	written, err := io.Copy(file, io.LimitReader(response.Body, asset.Size+1))
	if err != nil {
		return fmt.Errorf("download release %s: %w", asset.Version, err)
	}
	if written != asset.Size {
		return fmt.Errorf("release archive size is %d, expected %d", written, asset.Size)
	}
	if err := file.Sync(); err != nil {
		return err
	}
	return nil
}

// Extract expands one archive into an empty private directory and returns the
// sole versioned package root. Links, devices, traversal and extra roots fail.
func Extract(archivePath, destination, productVersion string) (_ string, returnErr error) {
	if !filepath.IsAbs(archivePath) || !filepath.IsAbs(destination) || version.Validate(productVersion) != nil {
		return "", errors.New("release extraction input is invalid")
	}
	archive, err := os.Open(archivePath)
	if err != nil {
		return "", err
	}
	defer func() { returnErr = errors.Join(returnErr, archive.Close()) }()
	compressed, err := gzip.NewReader(archive)
	if err != nil {
		return "", fmt.Errorf("open release gzip stream: %w", err)
	}
	defer func() { returnErr = errors.Join(returnErr, compressed.Close()) }()
	rootName := "virtoka-" + productVersion + "-linux-" + runtime.GOARCH
	root := filepath.Join(destination, rootName)
	if err := os.Mkdir(destination, 0o700); err != nil {
		return "", err
	}
	reader := tar.NewReader(compressed)
	var entries int
	var expanded int64
	for {
		header, err := reader.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return "", fmt.Errorf("read release archive: %w", err)
		}
		entries++
		if entries > maximumArchiveEntries || header.Size < 0 || header.Size > maximumExpandedBytes-expanded {
			return "", errors.New("release archive exceeds extraction limits")
		}
		expanded += header.Size
		cleaned := path.Clean(strings.TrimPrefix(header.Name, "./"))
		if cleaned == "." || path.IsAbs(cleaned) || cleaned == ".." || strings.HasPrefix(cleaned, "../") ||
			(cleaned != rootName && !strings.HasPrefix(cleaned, rootName+"/")) {
			return "", fmt.Errorf("release archive contains unsafe path %q", header.Name)
		}
		target := filepath.Join(destination, filepath.FromSlash(cleaned))
		if !within(destination, target) {
			return "", fmt.Errorf("release archive path escapes destination: %q", header.Name)
		}
		switch header.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(target, 0o755); err != nil {
				return "", err
			}
		case tar.TypeReg, tar.TypeRegA:
			if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
				return "", err
			}
			mode := os.FileMode(0o644)
			if header.Mode&0o111 != 0 {
				mode = 0o755
			}
			file, err := os.OpenFile(target, os.O_CREATE|os.O_EXCL|os.O_WRONLY, mode)
			if err != nil {
				return "", err
			}
			written, copyErr := io.CopyN(file, reader, header.Size)
			closeErr := file.Close()
			if copyErr != nil || closeErr != nil || written != header.Size {
				return "", errors.Join(copyErr, closeErr, fmt.Errorf("extract %q", header.Name))
			}
		default:
			return "", fmt.Errorf("release archive contains unsupported entry %q", header.Name)
		}
	}
	if entries == 0 {
		return "", errors.New("release archive is empty")
	}
	info, err := os.Lstat(root)
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return "", errors.New("release archive has no package root")
	}
	return root, nil
}

func within(root, candidate string) bool {
	relative, err := filepath.Rel(root, candidate)
	return err == nil && relative != ".." && !strings.HasPrefix(relative, ".."+string(filepath.Separator))
}
