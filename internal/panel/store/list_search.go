package store

import (
	"encoding/json/v2"
	"slices"
	"strings"
	"unicode/utf8"
)

// ListSearch combines literal text with stable values matched by translated UI labels.
// Matches extend the text search with OR semantics; they are not separate filters.
type ListSearch struct {
	Query   string
	Matches []string
}

func (search ListSearch) query() string { return strings.ToLower(strings.TrimSpace(search.Query)) }

// A single literal can match one indexed field at a time. Translated labels
// and phrases spanning fields need the full list predicate.
func (search ListSearch) literalPattern(labels ...string) string {
	query := search.query()
	if len(search.Matches) != 0 || strings.Contains(query, " ") || utf8.RuneCountInString(query) < 3 || search.Match(labels...) {
		return ""
	}
	return "%" + escapeLike(query) + "%"
}

func (search ListSearch) valuesJSON() string {
	values := search.Matches
	if values == nil {
		values = []string{}
	}
	raw, _ := json.Marshal(values)
	return string(raw)
}

// Match compares visible text and stable values with the requested search.
func (search ListSearch) Match(fields ...string) bool {
	if query := search.query(); query == "" || strings.Contains(strings.ToLower(strings.Join(fields, " ")), query) {
		return true
	}
	for _, field := range fields {
		if slices.Contains(search.Matches, field) {
			return true
		}
	}
	return false
}
