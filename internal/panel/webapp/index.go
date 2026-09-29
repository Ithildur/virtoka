package webapp

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json/v2"
	"fmt"
	"html"
	"net/http"
	"os"
	"strings"
	"sync/atomic"
	"time"

	"github.com/Ithildur/virtoka/internal/panel/store"
)

type indexResponse struct {
	appearance *store.Appearance
	body       []byte
	etag       string
}

func indexHandler(path string, load func(context.Context) (*store.Appearance, error)) (http.Handler, error) {
	source, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read static index: %w", err)
	}
	before, rest, start := strings.Cut(string(source), "<!--virtoka-appearance:start-->")
	_, after, end := strings.Cut(rest, "<!--virtoka-appearance:end-->")
	if !start || !end {
		return nil, fmt.Errorf("static index lacks appearance markers; rebuild the frontend")
	}
	var cached atomic.Pointer[indexResponse]
	return http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		snapshot, err := load(request.Context())
		if err != nil {
			w.Header().Set("Cache-Control", "no-store")
			http.Error(w, "site configuration unavailable", http.StatusServiceUnavailable)
			return
		}
		response := cached.Load()
		if response == nil || response.appearance != snapshot {
			payload, err := json.Marshal(snapshot)
			if err != nil {
				http.Error(w, "site configuration invalid", http.StatusInternalServerError)
				return
			}
			icon := snapshot.FaviconURL
			if icon == "" {
				icon = "/virtoka.svg"
			}
			head := fmt.Sprintf(`<meta name="virtoka-appearance" content="%s"><title>%s</title><link rel="icon" href="%s"><style>html:root{--accent:rgb(%d,%d,%d)}</style>`,
				html.EscapeString(string(payload)), html.EscapeString(snapshot.SiteName), html.EscapeString(icon),
				snapshot.AccentRGB[0], snapshot.AccentRGB[1], snapshot.AccentRGB[2])
			body := []byte(before + head + after)
			response = &indexResponse{appearance: snapshot, body: body, etag: fmt.Sprintf(`"%x"`, sha256.Sum256(body))}
			cached.Store(response)
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-cache")
		w.Header().Set("ETag", response.etag)
		http.ServeContent(w, request, "", time.Time{}, bytes.NewReader(response.body))
	}), nil
}
