package httpboundary

import (
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/Ithildur/virtoka/internal/panel/store"
)

// ListSearch reads text plus stable values matching translated display labels.
func ListSearch(request *http.Request) (store.ListSearch, error) {
	params := request.URL.Query()
	query, matches := strings.TrimSpace(params.Get("q")), params.Get("match")
	if len(query) > 256 || len(matches) > 8192 || !utf8.ValidString(query) || !utf8.ValidString(matches) {
		return store.ListSearch{}, Error{Code: HTTPErrorValidationFailed, Message: "search query is invalid", Status: http.StatusBadRequest}
	}
	search := store.ListSearch{Query: query}
	if matches != "" {
		search.Matches = strings.Split(matches, ",")
	}
	return search, nil
}
