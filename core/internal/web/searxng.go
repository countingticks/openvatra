package web

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
)

// SearXNG searches with a SearXNG instance the user runs or picked; its JSON format must be turned on.
type SearXNG struct {
	base      *url.URL
	userAgent string
	client    *http.Client
}

var _ Searcher = (*SearXNG)(nil)

// NewSearXNG checks baseURL: http or https, a host, no query or fragment; else ErrBadURL.
func NewSearXNG(baseURL string, client *http.Client, userAgent string) (*SearXNG, error) {
	u, err := url.Parse(strings.TrimSpace(baseURL))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" ||
		u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
		return nil, ErrBadURL
	}
	return &SearXNG{base: u, userAgent: userAgent, client: defaultClient(client)}, nil
}

// Search asks the instance for its JSON results and keeps up to n.
func (s *SearXNG) Search(ctx context.Context, query string, n int) ([]Result, error) {
	n = clampResults(n)
	u := *s.base
	u.Path = strings.TrimSuffix(u.Path, "/") + "/search"
	u.RawPath = ""
	u.RawQuery = url.Values{"q": {query}, "format": {"json"}}.Encode()
	header := http.Header{}
	header.Set("User-Agent", s.userAgent)
	status, body, err := getJSON(ctx, s.client, u.String(), header)
	if err != nil {
		return nil, err
	}
	switch status {
	case http.StatusOK:
	case http.StatusForbidden: // SearXNG answers 403 when the json format is off
		return nil, ErrFormat
	case http.StatusTooManyRequests:
		return nil, ErrQuota
	default:
		return nil, fmt.Errorf("%w: status %d", ErrUnavailable, status)
	}

	var answer struct {
		Results *[]struct {
			Title   string `json:"title"`
			URL     string `json:"url"`
			Content string `json:"content"`
		} `json:"results"`
	}
	if err := json.Unmarshal(body, &answer); err != nil || answer.Results == nil {
		return nil, ErrFormat
	}
	raw := make([]Result, len(*answer.Results))
	for i, r := range *answer.Results {
		raw[i] = Result{Title: r.Title, URL: r.URL, Snippet: r.Content}
	}
	return collect(raw, n), nil
}
