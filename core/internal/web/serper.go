package web

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
)

const serperBase = "https://google.serper.dev"

// Serper searches Google through the Serper API: Google's own JSON API takes no new customers.
type Serper struct {
	base, key, userAgent string
	client               *http.Client
}

var _ Searcher = (*Serper)(nil)

// NewSerper builds a Serper searcher; it holds the key in memory only.
func NewSerper(c KeyedConfig) *Serper {
	return &Serper{base: baseOr(c.BaseURL, serperBase), key: c.Key, userAgent: c.UserAgent, client: defaultClient(c.Client)}
}

// Search asks Serper for up to n Google results.
func (s *Serper) Search(ctx context.Context, query string, n int) ([]Result, error) {
	if s.key == "" {
		return nil, ErrNoKey
	}
	n = clampResults(n)
	header := http.Header{}
	header.Set("X-API-KEY", s.key)
	header.Set("User-Agent", s.userAgent)
	status, body, err := postJSON(ctx, s.client, s.base+"/search", header, map[string]any{"q": query, "num": n})
	if err != nil {
		return nil, err
	}
	if err := keyedStatus(status); err != nil {
		return nil, err
	}
	var answer struct {
		Organic []struct {
			Title   string `json:"title"`
			Link    string `json:"link"`
			Snippet string `json:"snippet"`
		} `json:"organic"`
	}
	if err := json.Unmarshal(body, &answer); err != nil {
		return nil, fmt.Errorf("%w: answer not JSON", ErrUnavailable)
	}
	raw := make([]Result, len(answer.Organic))
	for i, r := range answer.Organic {
		raw[i] = Result{Title: r.Title, URL: r.Link, Snippet: r.Snippet}
	}
	return collect(raw, n), nil
}
