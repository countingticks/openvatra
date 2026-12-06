package web

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
)

const (
	testQuery = "secret-query words"
	testKey   = "secret-key-123"
)

// answer serves a fixed status and body and keeps the last request it saw.
func answer(t *testing.T, status int, contentType, body string) (*httptest.Server, *atomic.Pointer[http.Request]) {
	t.Helper()
	var last atomic.Pointer[http.Request]
	srv, _ := serve(t, func(w http.ResponseWriter, r *http.Request) {
		last.Store(r)
		w.Header().Set("Content-Type", contentType)
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	})
	return srv, &last
}

func closedServer(t *testing.T) string {
	t.Helper()
	srv := httptest.NewServer(http.NotFoundHandler())
	srv.Close()
	return srv.URL
}

func TestBraveSearch(t *testing.T) {
	srv, last := answer(t, http.StatusOK, "application/json", readTestdata(t, "brave.json"))
	got, err := NewBrave(BraveConfig{BaseURL: srv.URL, Key: testKey, UserAgent: "OpenVatra/test"}).
		Search(context.Background(), testQuery, MaxResults)
	if err != nil {
		t.Fatal(err)
	}
	r := last.Load()
	if r.URL.Path != "/res/v1/web/search" || r.URL.Query().Get("q") != testQuery || r.URL.Query().Get("count") != "8" {
		t.Errorf("request = %s", r.URL)
	}
	if r.Header.Get("X-Subscription-Token") != testKey || r.Header.Get("Accept") != "application/json" ||
		r.Header.Get("User-Agent") != "OpenVatra/test" {
		t.Errorf("headers = %v", r.Header)
	}
	want := []Result{
		{
			Title:   "html package - golang.org/x/net/html - Go Packages",
			URL:     "https://pkg.go.dev/golang.org/x/net/html",
			Snippet: "Package html implements an HTML5-compliant tokenizer and parser.",
		},
		{
			Title:   "Parsing HTML in Go",
			URL:     "https://example.org/blog/parsing-html",
			Snippet: "It's easier than it looks: walk the tree & keep the text.",
		},
		{
			Title:   "net/html source",
			URL:     "https://github.com/golang/net/tree/master/html",
			Snippet: "Go supplementary network libraries.",
		},
	}
	if len(got) != len(want) {
		t.Fatalf("got %d results: %+v", len(got), got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("result %d = %+v, want %+v", i, got[i], want[i])
		}
	}
}

func TestBraveNoKey(t *testing.T) {
	srv, last := answer(t, http.StatusOK, "application/json", "{}")
	_, err := NewBrave(BraveConfig{BaseURL: srv.URL}).Search(context.Background(), testQuery, 3)
	if !errors.Is(err, ErrNoKey) || last.Load() != nil {
		t.Errorf("err = %v, server called: %v", err, last.Load() != nil)
	}
}

func TestBraveCount(t *testing.T) {
	srv, last := answer(t, http.StatusOK, "application/json", readTestdata(t, "brave.json"))
	b := NewBrave(BraveConfig{BaseURL: srv.URL, Key: testKey})
	got, err := b.Search(context.Background(), testQuery, 2)
	if err != nil || len(got) != 2 {
		t.Errorf("n = 2: %d results, %v", len(got), err)
	}
	if _, err := b.Search(context.Background(), testQuery, 20); err != nil || last.Load().URL.Query().Get("count") != "8" {
		t.Errorf("n = 20: count = %s, %v", last.Load().URL.Query().Get("count"), err)
	}
}

func TestSearXNGSearch(t *testing.T) {
	srv, last := answer(t, http.StatusOK, "application/json", readTestdata(t, "searxng.json"))
	s, err := NewSearXNG(srv.URL+"/searx", nil, "OpenVatra/test")
	if err != nil {
		t.Fatal(err)
	}
	got, err := s.Search(context.Background(), testQuery, MaxResults)
	if err != nil {
		t.Fatal(err)
	}
	r := last.Load()
	if r.URL.Path != "/searx/search" || r.URL.Query().Get("format") != "json" || r.URL.Query().Get("q") != testQuery {
		t.Errorf("request = %s", r.URL)
	}
	if len(got) != 3 || got[1] != (Result{Title: "Parsing HTML in Go", URL: "https://example.org/blog/parsing-html", Snippet: "Walk the tree and keep the text."}) {
		t.Errorf("results = %+v", got)
	}
}

func TestSearchErrors(t *testing.T) {
	brave := func(base string) Searcher { return NewBrave(BraveConfig{BaseURL: base, Key: testKey}) }
	searxng := func(base string) Searcher {
		s, err := NewSearXNG(base, nil, "")
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	cases := map[string]struct {
		searcher    func(string) Searcher
		status      int
		contentType string
		body        string
		closed      bool
		want        error
	}{
		"brave 401":           {searcher: brave, status: 401, want: ErrKeyRefused},
		"brave 403":           {searcher: brave, status: 403, want: ErrKeyRefused},
		"brave 429":           {searcher: brave, status: 429, want: ErrQuota},
		"brave 500":           {searcher: brave, status: 500, want: ErrUnavailable},
		"brave bad JSON":      {searcher: brave, status: 200, body: "<html></html>", want: ErrUnavailable},
		"brave closed server": {searcher: brave, closed: true, want: ErrUnavailable},
		"searxng 403":         {searcher: searxng, status: 403, want: ErrFormat},
		"searxng HTML 200":    {searcher: searxng, status: 200, contentType: "text/html", body: "<html><body>results</body></html>", want: ErrFormat},
		"searxng no results":  {searcher: searxng, status: 200, body: `{"query":"x"}`, want: ErrFormat},
		"searxng 502":         {searcher: searxng, status: 502, want: ErrUnavailable},
		"searxng closed":      {searcher: searxng, closed: true, want: ErrUnavailable},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			base := closedServer(t)
			if !tc.closed {
				ct := tc.contentType
				if ct == "" {
					ct = "application/json"
				}
				srv, _ := answer(t, tc.status, ct, tc.body)
				base = srv.URL
			}
			_, err := tc.searcher(base).Search(context.Background(), testQuery, 3)
			if !errors.Is(err, tc.want) {
				t.Fatalf("err = %v, want %v", err, tc.want)
			}
			// the query goes out URL-encoded, so check both spellings
			for _, secret := range []string{testQuery, url.QueryEscape(testQuery), "secret", testKey} {
				if strings.Contains(err.Error(), secret) {
					t.Errorf("error %q contains %q", err, secret)
				}
			}
		})
	}
}

func TestSearchCancelled(t *testing.T) {
	srv, _ := answer(t, http.StatusOK, "application/json", readTestdata(t, "brave.json"))
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := NewBrave(BraveConfig{BaseURL: srv.URL, Key: testKey}).Search(ctx, testQuery, 3); !errors.Is(err, context.Canceled) {
		t.Errorf("err = %v, want context.Canceled", err)
	}
}

func TestNewSearXNGBadURL(t *testing.T) {
	for _, u := range []string{"ftp://x", "http://", "http://h/?q=1", "http://h/#top", ""} {
		t.Run(u, func(t *testing.T) {
			if _, err := NewSearXNG(u, nil, ""); !errors.Is(err, ErrBadURL) {
				t.Errorf("err = %v, want ErrBadURL", err)
			}
		})
	}
}
