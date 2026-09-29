// Package webapp serves the trusted built SPA beside the same-origin API.
package webapp

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/Ithildur/virtoka/internal/panel/store"
)

// New validates the static root once and returns a bounded SPA fallback.
func New(staticDir string, api http.Handler, appearance func(context.Context) (*store.Appearance, error)) (http.Handler, error) {
	if api == nil || staticDir == "" || appearance == nil {
		return nil, fmt.Errorf("web application dependencies are required")
	}
	configuredRoot, err := filepath.Abs(staticDir)
	if err != nil {
		return nil, fmt.Errorf("resolve static directory: %w", err)
	}
	root, index, err := resolveRoot(configuredRoot)
	if err != nil {
		return nil, err
	}
	serveIndex, err := indexHandler(index, appearance)
	if err != nil {
		return nil, err
	}
	return http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		if strings.HasPrefix(request.URL.Path, "/api/") || strings.HasPrefix(request.URL.Path, "/health/") {
			api.ServeHTTP(w, request)
			return
		}
		if request.Method != http.MethodGet && request.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		clean := path.Clean("/" + request.URL.Path)
		if strings.Contains(clean, "\\") {
			http.NotFound(w, request)
			return
		}
		name := strings.TrimPrefix(clean, "/")
		candidate := filepath.Join(root, filepath.FromSlash(name))
		if name != "" && validateFile(root, candidate) == nil {
			if candidate == index {
				if strings.HasSuffix(request.URL.Path, "/index.html") {
					target := "./"
					if request.URL.RawQuery != "" {
						target += "?" + request.URL.RawQuery
					}
					http.Redirect(w, request, target, http.StatusMovedPermanently)
					return
				}
				serveIndex.ServeHTTP(w, request)
				return
			}
			w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
			http.ServeFile(w, request, candidate)
			return
		}
		if path.Ext(clean) != "" {
			http.NotFound(w, request)
			return
		}
		serveIndex.ServeHTTP(w, request)
	}), nil
}

func resolveRoot(configured string) (string, string, error) {
	root, err := filepath.EvalSymlinks(configured)
	if err != nil {
		return "", "", fmt.Errorf("resolve static directory: %w", err)
	}
	info, err := os.Stat(root)
	if err != nil || !info.IsDir() {
		return "", "", fmt.Errorf("static directory is unavailable")
	}
	index := filepath.Join(root, "index.html")
	if err := validateFile(root, index); err != nil {
		return "", "", fmt.Errorf("static index is unavailable: %w", err)
	}
	return root, index, nil
}

func validateFile(root, candidate string) error {
	resolved, err := filepath.EvalSymlinks(candidate)
	if err != nil {
		return err
	}
	relative, err := filepath.Rel(root, resolved)
	if err != nil || relative == ".." || strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
		return fmt.Errorf("path escapes static root")
	}
	info, err := os.Stat(resolved)
	if err != nil || !info.Mode().IsRegular() {
		return fmt.Errorf("path is not a regular file")
	}
	return nil
}
