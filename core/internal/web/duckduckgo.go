package web

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"golang.org/x/net/html"
)

const duckBase = "https://html.duckduckgo.com"

// DuckDuckGo searches by reading DuckDuckGo's HTML results page: no key, but no API either, so it can be turned
// away or break when the page changes (decision 62).
type DuckDuckGo struct {
	base, userAgent string
	client          *http.Client
}

var _ Searcher = (*DuckDuckGo)(nil)

// NewDuckDuckGo builds a DuckDuckGo searcher; baseURL "" is DuckDuckGo itself.
func NewDuckDuckGo(baseURL string, client *http.Client, userAgent string) *DuckDuckGo {
	return &DuckDuckGo{base: baseOr(baseURL, duckBase), userAgent: userAgent, client: defaultClient(client)}
}

// Search posts the query to the results page and reads up to n results from it, ads left out.
func (d *DuckDuckGo) Search(ctx context.Context, query string, n int) ([]Result, error) {
	n = clampResults(n)
	header := http.Header{}
	header.Set("User-Agent", d.userAgent)
	header.Set("Accept", "text/html")
	header.Set("Content-Type", "application/x-www-form-urlencoded")
	form := url.Values{"q": {query}}.Encode()
	status, body, err := send(ctx, d.client, http.MethodPost, d.base+"/html/", header, strings.NewReader(form))
	if err != nil {
		return nil, err
	}
	switch status {
	case http.StatusOK:
	case http.StatusAccepted, http.StatusForbidden, http.StatusTooManyRequests: // its bot check answers 202
		return nil, ErrTurnedAway
	default:
		return nil, fmt.Errorf("%w: status %d", ErrUnavailable, status)
	}
	doc, err := html.Parse(bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("%w: page not HTML", ErrUnavailable)
	}
	raw, challenged := duckResults(doc)
	if len(raw) == 0 && challenged {
		return nil, ErrTurnedAway
	}
	return collect(raw, n), nil
}

// duckResults reads the result blocks in page order; challenged is true when the page holds the bot check.
func duckResults(doc *html.Node) (raw []Result, challenged bool) {
	for node := range doc.Descendants() {
		if node.Type != html.ElementNode {
			continue
		}
		classes := strings.Fields(attr(node, "class"))
		switch {
		case slices.Contains(classes, "anomaly-modal__modal") || attr(node, "id") == "challenge-form":
			challenged = true
		case slices.Contains(classes, "result") && !slices.Contains(classes, "result--ad"):
			if r, ok := duckResult(node); ok {
				raw = append(raw, r)
			}
		}
	}
	return raw, challenged
}

func duckResult(block *html.Node) (Result, bool) {
	var r Result
	for node := range block.Descendants() {
		if node.Type != html.ElementNode {
			continue
		}
		classes := strings.Fields(attr(node, "class"))
		switch {
		case slices.Contains(classes, "result__a") && r.URL == "":
			r.URL = duckTarget(attr(node, "href"))
			r.Title = textOf(node)
		case slices.Contains(classes, "result__snippet") && r.Snippet == "":
			r.Snippet = textOf(node)
		}
	}
	return r, r.URL != ""
}

// duckTarget is the page a result link names: DuckDuckGo sometimes wraps it as //duckduckgo.com/l/?uddg=<url>.
func duckTarget(href string) string {
	u, err := url.Parse(href)
	if err != nil {
		return ""
	}
	if strings.HasSuffix(u.Hostname(), "duckduckgo.com") && u.Path == "/l/" {
		return u.Query().Get("uddg")
	}
	return href
}

func attr(n *html.Node, key string) string {
	for _, a := range n.Attr {
		if a.Key == key {
			return a.Val
		}
	}
	return ""
}
