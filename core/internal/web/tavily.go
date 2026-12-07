package web

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
)

const tavilyBase = "https://api.tavily.com"

// Tavily searches with the Tavily API, a search made for AI answers.
type Tavily struct {
	base, key, userAgent string
	client               *http.Client
}

var _ Searcher = (*Tavily)(nil)

// NewTavily builds a Tavily searcher; it holds the key in memory only.
func NewTavily(c KeyedConfig) *Tavily {
	return &Tavily{base: baseOr(c.BaseURL, tavilyBase), key: c.Key, userAgent: c.UserAgent, client: defaultClient(c.Client)}
}

// Search asks Tavily for up to n results.
func (t *Tavily) Search(ctx context.Context, query string, n int) ([]Result, error) {
	if t.key == "" {
		return nil, ErrNoKey
	}
	n = clampResults(n)
	header := http.Header{}
	header.Set("Authorization", "Bearer "+t.key)
	header.Set("User-Agent", t.userAgent)
	status, body, err := postJSON(ctx, t.client, t.base+"/search", header, map[string]any{"query": query, "max_results": n})
	if err != nil {
		return nil, err
	}
	// 432 and 433 are Tavily's plan and pay-as-you-go limits.
	if status == 432 || status == 433 {
		return nil, ErrQuota
	}
	if err := keyedStatus(status); err != nil {
		return nil, err
	}
	var answer struct {
		Results []struct {
			Title   string `json:"title"`
			URL     string `json:"url"`
			Content string `json:"content"`
		} `json:"results"`
	}
	if err := json.Unmarshal(body, &answer); err != nil {
		return nil, fmt.Errorf("%w: answer not JSON", ErrUnavailable)
	}
	raw := make([]Result, len(answer.Results))
	for i, r := range answer.Results {
		raw[i] = Result{Title: r.Title, URL: r.URL, Snippet: r.Content}
	}
	return collect(raw, n), nil
}
