package web

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

const braveBase = "https://api.search.brave.com"

// BraveConfig configures a Brave searcher.
type BraveConfig struct {
	BaseURL   string       // "" = https://api.search.brave.com; --search-base in e2e
	Key       string       // "" = every Search returns ErrNoKey
	Client    *http.Client // nil = a client with a 10 s timeout
	UserAgent string
}

// Brave searches with the Brave Search API.
type Brave struct {
	base, key, userAgent string
	client               *http.Client
}

var _ Searcher = (*Brave)(nil)

// NewBrave builds a Brave searcher; it holds the key in memory only.
func NewBrave(c BraveConfig) *Brave {
	base := c.BaseURL
	if base == "" {
		base = braveBase
	}
	return &Brave{base: strings.TrimSuffix(base, "/"), key: c.Key, userAgent: c.UserAgent, client: defaultClient(c.Client)}
}

// Search asks Brave for up to n results.
func (b *Brave) Search(ctx context.Context, query string, n int) ([]Result, error) {
	if b.key == "" {
		return nil, ErrNoKey
	}
	n = clampResults(n)
	q := url.Values{"q": {query}, "count": {strconv.Itoa(n)}}
	header := http.Header{}
	header.Set("X-Subscription-Token", b.key)
	header.Set("User-Agent", b.userAgent)
	status, body, err := getJSON(ctx, b.client, b.base+"/res/v1/web/search?"+q.Encode(), header)
	if err != nil {
		return nil, err
	}
	switch status {
	case http.StatusOK:
	case http.StatusUnauthorized, http.StatusForbidden:
		return nil, ErrKeyRefused
	case http.StatusTooManyRequests:
		return nil, ErrQuota
	default:
		return nil, fmt.Errorf("%w: status %d", ErrUnavailable, status)
	}

	var answer struct {
		Web *struct {
			Results []struct {
				Title       string `json:"title"`
				URL         string `json:"url"`
				Description string `json:"description"`
			} `json:"results"`
		} `json:"web"`
	}
	if err := json.Unmarshal(body, &answer); err != nil {
		return nil, fmt.Errorf("%w: answer not JSON", ErrUnavailable)
	}
	if answer.Web == nil {
		return nil, nil
	}
	raw := make([]Result, len(answer.Web.Results))
	for i, r := range answer.Web.Results {
		raw[i] = Result{Title: r.Title, URL: r.URL, Snippet: r.Description}
	}
	return collect(raw, n), nil
}
