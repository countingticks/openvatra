package web

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

// Result is one search hit; Snippet is plain text.
type Result struct{ Title, URL, Snippet string }

// Searcher finds pages for a query; n is how many results to ask for, 1..MaxResults.
type Searcher interface {
	Search(ctx context.Context, query string, n int) ([]Result, error)
}

// MaxResults is the most results a search returns.
const MaxResults = 8

var (
	ErrNoKey       = errors.New("no search key")
	ErrKeyRefused  = errors.New("search key refused")         // 401, 403 from Brave
	ErrQuota       = errors.New("search quota used up")       // 429
	ErrFormat      = errors.New("search answer not JSON")     // SearXNG 403 or a body that isn't its JSON
	ErrUnavailable = errors.New("search service unavailable") // network, timeout, other status, bad JSON from Brave
	ErrBadURL      = errors.New("bad search URL")
)

const (
	defaultSearchTimeout = 10 * time.Second
	maxSnippet           = 400 // characters
	maxAnswerBytes       = 2 << 20
)

func defaultClient(c *http.Client) *http.Client {
	if c != nil {
		return c
	}
	return &http.Client{Timeout: defaultSearchTimeout}
}

func clampResults(n int) int {
	return min(max(n, 1), MaxResults)
}

// getJSON sends a GET asking for JSON and returns the status and body. Its errors never carry the URL, which holds
// the query.
func getJSON(ctx context.Context, client *http.Client, u string, header http.Header) (int, []byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return 0, nil, ErrBadURL
	}
	for k, v := range header {
		req.Header[k] = v
	}
	req.Header.Set("Accept", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return 0, nil, unavailable(ctx, err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxAnswerBytes))
	if err != nil {
		return 0, nil, unavailable(ctx, err)
	}
	return resp.StatusCode, body, nil
}

func unavailable(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if ue, ok := errors.AsType[*url.Error](err); ok {
		err = ue.Err // url.Error's text names the URL, and with it the query
	}
	return fmt.Errorf("%w: %w", ErrUnavailable, err)
}

// collect cleans raw hits and keeps the first n usable ones: an http(s) URL and a title or a snippet.
func collect(raw []Result, n int) []Result {
	out := make([]Result, 0, n)
	for _, r := range raw {
		if len(out) == n {
			break
		}
		u, err := url.Parse(strings.TrimSpace(r.URL))
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			continue
		}
		title, snippet := plainText(r.Title), plainText(r.Snippet)
		if title == "" && snippet == "" {
			continue
		}
		out = append(out, Result{Title: title, URL: u.String(), Snippet: snippet})
	}
	return out
}

// plainText turns a provider's HTML fragment into plain text: tags dropped, entities decoded, whitespace
// collapsed, cut to maxSnippet characters.
func plainText(s string) string {
	nodes, err := html.ParseFragment(strings.NewReader(s), &html.Node{Type: html.ElementNode, Data: "body", DataAtom: atom.Body})
	if err != nil {
		return ""
	}
	var b strings.Builder
	for _, n := range nodes {
		b.WriteString(textOf(n))
	}
	text := collapse(b.String())
	if r := []rune(text); len(r) > maxSnippet {
		text = strings.TrimSpace(string(r[:maxSnippet]))
	}
	return text
}
