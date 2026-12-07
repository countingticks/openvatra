package web

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
)

func TestDuckDuckGoSearch(t *testing.T) {
	var form url.Values
	var last *http.Request
	srv, _ := serve(t, func(w http.ResponseWriter, r *http.Request) {
		last = r
		body, _ := io.ReadAll(r.Body)
		form, _ = url.ParseQuery(string(body))
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte(readTestdata(t, "duckduckgo.html")))
	})
	got, err := NewDuckDuckGo(srv.URL, nil, "OpenVatra/test").Search(context.Background(), testQuery, MaxResults)
	if err != nil {
		t.Fatal(err)
	}
	if last.Method != http.MethodPost || last.URL.Path != "/html/" || form.Get("q") != testQuery ||
		last.Header.Get("User-Agent") != "OpenVatra/test" {
		t.Errorf("request %s %s, form %v, headers %v", last.Method, last.URL, form, last.Header)
	}
	want := []Result{
		{
			Title:   "html package - golang.org/x/net/html",
			URL:     "https://pkg.go.dev/golang.org/x/net/html",
			Snippet: "Package html implements an HTML5-compliant tokenizer and parser.",
		},
		{Title: "Parsing HTML in Go", URL: "https://example.org/blog/parsing-html", Snippet: "Walk the tree & keep the text."},
		{Title: "net/html source", URL: "https://github.com/golang/net/tree/master/html"},
	}
	if len(got) != len(want) {
		t.Fatalf("got %d results (the ad and the javascript: link left out?): %+v", len(got), got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("result %d = %+v, want %+v", i, got[i], want[i])
		}
	}
}

func TestDuckDuckGoTurnedAway(t *testing.T) {
	challenge := `<html><body><div class="anomaly-modal__modal">Unfortunately, bots use DuckDuckGo too.</div>` +
		`<form id="challenge-form"></form></body></html>`
	for name, tc := range map[string]struct {
		status int
		body   string
		want   error
	}{
		"202":            {status: http.StatusAccepted, want: ErrTurnedAway},
		"bot check page": {status: http.StatusOK, body: challenge, want: ErrTurnedAway},
		"500":            {status: http.StatusInternalServerError, want: ErrUnavailable},
		"no results":     {status: http.StatusOK, body: `<html><body><div class="no-results">No results.</div></body></html>`},
	} {
		t.Run(name, func(t *testing.T) {
			srv, _ := answer(t, tc.status, "text/html", tc.body)
			got, err := NewDuckDuckGo(srv.URL, nil, "").Search(context.Background(), testQuery, 3)
			if !errors.Is(err, tc.want) || (tc.want == nil && len(got) != 0) {
				t.Errorf("got %+v, %v; want no results, %v", got, err, tc.want)
			}
		})
	}
}

func TestSerperSearch(t *testing.T) {
	var sent map[string]any
	var last *http.Request
	srv, _ := serve(t, func(w http.ResponseWriter, r *http.Request) {
		last = r
		_ = json.NewDecoder(r.Body).Decode(&sent)
		_, _ = w.Write([]byte(`{"organic":[{"title":"Go <b>html</b>","link":"https://pkg.go.dev/x","snippet":"A parser."},` +
			`{"title":"Bad","link":"ftp://x","snippet":"no"}]}`))
	})
	got, err := NewSerper(KeyedConfig{BaseURL: srv.URL, Key: testKey, UserAgent: "OpenVatra/test"}).
		Search(context.Background(), testQuery, 20)
	if err != nil {
		t.Fatal(err)
	}
	if last.Method != http.MethodPost || last.URL.Path != "/search" || last.Header.Get("X-API-KEY") != testKey ||
		sent["q"] != testQuery || sent["num"] != float64(MaxResults) {
		t.Errorf("request %s %s, headers %v, body %v", last.Method, last.URL, last.Header, sent)
	}
	if len(got) != 1 || got[0] != (Result{Title: "Go html", URL: "https://pkg.go.dev/x", Snippet: "A parser."}) {
		t.Errorf("results %+v", got)
	}
}

func TestTavilySearch(t *testing.T) {
	var sent map[string]any
	var last *http.Request
	srv, _ := serve(t, func(w http.ResponseWriter, r *http.Request) {
		last = r
		_ = json.NewDecoder(r.Body).Decode(&sent)
		_, _ = w.Write([]byte(`{"results":[{"title":"Go html","url":"https://pkg.go.dev/x","content":"A parser."}]}`))
	})
	got, err := NewTavily(KeyedConfig{BaseURL: srv.URL, Key: testKey}).Search(context.Background(), testQuery, 3)
	if err != nil {
		t.Fatal(err)
	}
	if last.URL.Path != "/search" || last.Header.Get("Authorization") != "Bearer "+testKey ||
		sent["query"] != testQuery || sent["max_results"] != float64(3) {
		t.Errorf("request %s, headers %v, body %v", last.URL, last.Header, sent)
	}
	if len(got) != 1 || got[0].Title != "Go html" {
		t.Errorf("results %+v", got)
	}
}

func TestKeyedProviderErrors(t *testing.T) {
	serper := func(base, key string) Searcher { return NewSerper(KeyedConfig{BaseURL: base, Key: key}) }
	tavily := func(base, key string) Searcher { return NewTavily(KeyedConfig{BaseURL: base, Key: key}) }
	for name, tc := range map[string]struct {
		searcher func(base, key string) Searcher
		key      string
		status   int
		body     string
		want     error
	}{
		"serper no key":   {searcher: serper, want: ErrNoKey},
		"serper 403":      {searcher: serper, key: testKey, status: 403, want: ErrKeyRefused},
		"serper 429":      {searcher: serper, key: testKey, status: 429, want: ErrQuota},
		"serper bad JSON": {searcher: serper, key: testKey, status: 200, body: "<html>", want: ErrUnavailable},
		"tavily no key":   {searcher: tavily, want: ErrNoKey},
		"tavily 401":      {searcher: tavily, key: testKey, status: 401, want: ErrKeyRefused},
		"tavily 432":      {searcher: tavily, key: testKey, status: 432, want: ErrQuota},
		"tavily 433":      {searcher: tavily, key: testKey, status: 433, want: ErrQuota},
		"tavily 500":      {searcher: tavily, key: testKey, status: 500, want: ErrUnavailable},
	} {
		t.Run(name, func(t *testing.T) {
			srv, last := answer(t, tc.status, "application/json", tc.body)
			_, err := tc.searcher(srv.URL, tc.key).Search(context.Background(), testQuery, 3)
			if !errors.Is(err, tc.want) {
				t.Fatalf("err = %v, want %v", err, tc.want)
			}
			if tc.key == "" && last.Load() != nil {
				t.Error("searched with no key")
			}
			for _, secret := range []string{testQuery, testKey} {
				if strings.Contains(err.Error(), secret) {
					t.Errorf("error %q contains %q", err, secret)
				}
			}
		})
	}
}
