package web

import (
	"bytes"
	"context"
	"encoding/json"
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
	ErrKeyRefused  = errors.New("search key refused")         // 401, 403 from a keyed provider
	ErrQuota       = errors.New("search quota used up")       // 429, or a plan's limit
	ErrTurnedAway  = errors.New("search turned away")         // DuckDuckGo's bot check instead of results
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

// baseOr is base without a trailing slash, or def when base is "".
func baseOr(base, def string) string {
	if base == "" {
		return def
	}
	return strings.TrimSuffix(base, "/")
}

// keyedStatus maps a keyed API's error statuses; 200 is nil.
func keyedStatus(status int) error {
	switch status {
	case http.StatusOK:
		return nil
	case http.StatusUnauthorized, http.StatusForbidden:
		return ErrKeyRefused
	case http.StatusTooManyRequests:
		return ErrQuota
	default:
		return fmt.Errorf("%w: status %d", ErrUnavailable, status)
	}
}

func clampResults(n int) int {
	return min(max(n, 1), MaxResults)
}

// getJSON sends a GET asking for JSON and returns the status and body. Its errors never carry the URL, which holds
// the query.
func getJSON(ctx context.Context, client *http.Client, u string, header http.Header) (int, []byte, error) {
	header = header.Clone()
	header.Set("Accept", "application/json")
	return send(ctx, client, http.MethodGet, u, header, nil)
}

// postJSON sends body as JSON and asks for JSON back.
func postJSON(ctx context.Context, client *http.Client, u string, header http.Header, body any) (int, []byte, error) {
	data, err := json.Marshal(body)
	if err != nil {
		return 0, nil, err
	}
	header = header.Clone()
	header.Set("Accept", "application/json")
	header.Set("Content-Type", "application/json")
	return send(ctx, client, http.MethodPost, u, header, bytes.NewReader(data))
}

// send makes one request and reads at most maxAnswerBytes of the answer; its errors never carry the URL.
func send(ctx context.Context, client *http.Client, method, u string, header http.Header, payload io.Reader) (int, []byte, error) {
	req, err := http.NewRequestWithContext(ctx, method, u, payload)
	if err != nil {
		return 0, nil, ErrBadURL
	}
	for k, v := range header {
		req.Header[k] = v
	}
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
