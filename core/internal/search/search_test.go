package search_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/countingticks/openvatra/core/internal/search"
	"github.com/countingticks/openvatra/core/internal/web"
)

// fakeProvider plays the hosted providers (by path and header) or a SearXNG: it answers status with a one-result
// body and records each request.
type fakeProvider struct {
	*httptest.Server
	mu       sync.Mutex
	status   int
	body     string // "" = the body of the hosted provider the request is for
	requests []*http.Request
}

func hostedBody(r *http.Request) string {
	switch {
	case r.URL.Path == "/res/v1/web/search":
		return braveBody
	case r.URL.Path == "/html/":
		return duckBody
	case r.Header.Get("X-API-KEY") != "":
		return serperBody
	default:
		return tavilyBody
	}
}

func newFakeProvider(t *testing.T, body string) *fakeProvider {
	t.Helper()
	f := &fakeProvider{status: http.StatusOK, body: body}
	f.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		f.requests = append(f.requests, r.Clone(context.Background()))
		status, body := f.status, f.body
		f.mu.Unlock()
		if body == "" {
			body = hostedBody(r)
		}
		w.WriteHeader(status)
		fmt.Fprint(w, body)
	}))
	t.Cleanup(f.Close)
	return f
}

func (f *fakeProvider) setStatus(status int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.status = status
}

func (f *fakeProvider) calls() []*http.Request {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]*http.Request(nil), f.requests...)
}

const (
	braveBody   = `{"web":{"results":[{"title":"Brave hit","url":"https://example.com/b","description":"from brave"}]}}`
	serperBody  = `{"organic":[{"title":"Google hit","link":"https://example.com/g","snippet":"from google"}]}`
	tavilyBody  = `{"results":[{"title":"Tavily hit","url":"https://example.com/t","content":"from tavily"}]}`
	duckBody    = `<div class="result"><a class="result__a" href="https://example.com/d">DuckDuckGo hit</a><a class="result__snippet">from ddg</a></div>`
	searxngBody = `{"results":[{"title":"SearXNG hit","url":"https://example.com/s","content":"from searxng"}]}`
)

// fixture is a Service on a temp folder whose live settings the test changes through set.
type fixture struct {
	svc      *search.Service
	brave    *fakeProvider // plays every hosted provider
	searxng  *fakeProvider
	dir      string
	log      *bytes.Buffer
	mu       sync.Mutex
	settings search.SearchSettings
}

func newFixture(t *testing.T, provider string) *fixture {
	t.Helper()
	f := &fixture{
		brave:   newFakeProvider(t, ""),
		searxng: newFakeProvider(t, searxngBody),
		dir:     t.TempDir(),
		log:     &bytes.Buffer{},
	}
	f.set(provider)
	f.svc = search.New(search.Config{
		Dir:        f.dir,
		Settings:   f.current,
		SearchBase: f.brave.URL,
		Version:    "1.2.3",
		Logger:     slog.New(slog.NewTextHandler(f.log, nil)),
	})
	return f
}

func (f *fixture) set(provider string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	u := f.searxng.URL
	f.settings = search.SearchSettings{Provider: provider, SearxngURL: &u}
}

func (f *fixture) current() search.SearchSettings {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.settings
}

// setKey saves Brave's key, skipping on systems without DPAPI.
func setKey(t *testing.T, svc *search.Service, key string) {
	t.Helper()
	setProviderKey(t, svc, "brave", key)
}

func setProviderKey(t *testing.T, svc *search.Service, provider, key string) {
	t.Helper()
	if err := svc.SetKey(provider, key); errors.Is(err, errors.ErrUnsupported) {
		t.Skip("no DPAPI on this system")
	} else if err != nil {
		t.Fatal(err)
	}
}

func ptr(s string) *string { return &s }

func TestValidate(t *testing.T) {
	cases := []struct {
		name string
		s    search.SearchSettings
		want string // "" = valid
	}{
		{"defaults", search.DefaultSettings(), ""},
		{"none", search.SearchSettings{Provider: "none"}, ""},
		{"brave", search.SearchSettings{Provider: "brave"}, ""},
		{"google", search.SearchSettings{Provider: "google"}, ""},
		{"tavily", search.SearchSettings{Provider: "tavily"}, ""},
		{"searxng", search.SearchSettings{Provider: "searxng", SearxngURL: ptr("http://localhost:8888")}, ""},
		{"https with path", search.SearchSettings{Provider: "none", SearxngURL: ptr("https://searx.example.org/sx/")}, ""},
		{"unknown provider", search.SearchSettings{Provider: "bing"}, "provider must be none, duckduckgo, brave, google, tavily or searxng"},
		{"empty provider", search.SearchSettings{}, "provider must be none, duckduckgo, brave, google, tavily or searxng"},
		{"not http", search.SearchSettings{Provider: "none", SearxngURL: ptr("ftp://localhost")}, "searxngUrl must be an http or https address"},
		{"relative", search.SearchSettings{Provider: "none", SearxngURL: ptr("localhost:8888")}, "searxngUrl must be an http or https address"},
		{"no host", search.SearchSettings{Provider: "none", SearxngURL: ptr("http:///search")}, "searxngUrl must be an http or https address"},
		{"query", search.SearchSettings{Provider: "none", SearxngURL: ptr("http://localhost:8888/?q=x")}, "searxngUrl must be an http or https address"},
		{"fragment", search.SearchSettings{Provider: "none", SearxngURL: ptr("http://localhost:8888/#top")}, "searxngUrl must be an http or https address"},
		{"too long", search.SearchSettings{Provider: "none", SearxngURL: ptr("http://localhost/" + strings.Repeat("a", 2000))}, "searxngUrl must be an http or https address"},
		{"searxng without url", search.SearchSettings{Provider: "searxng"}, "searxngUrl is required for SearXNG"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			err := c.s.Validate()
			got := ""
			if err != nil {
				got = err.Error()
			}
			if got != c.want {
				t.Errorf("Validate() = %q, want %q", got, c.want)
			}
		})
	}
}

func TestSearchOffCallsNothing(t *testing.T) {
	f := newFixture(t, "none")
	if _, err := f.svc.Search(context.Background(), "q", 3); !errors.Is(err, search.ErrOff) {
		t.Errorf("Search = %v, want ErrOff", err)
	}
	if n := len(f.brave.calls()) + len(f.searxng.calls()); n != 0 {
		t.Errorf("%d provider calls, want 0", n)
	}
	if f.svc.Status().Ready {
		t.Error("Ready with web search off")
	}
}

func TestBraveUsesTheSavedKey(t *testing.T) {
	f := newFixture(t, "brave")
	ctx := context.Background()
	if _, err := f.svc.Search(ctx, "q", 3); !errors.Is(err, web.ErrNoKey) {
		t.Fatalf("no key: %v, want ErrNoKey", err)
	}
	setKey(t, f.svc, "  brave-key-1  ")
	res, err := f.svc.Search(ctx, "q", 3)
	if err != nil {
		t.Fatal(err)
	}
	if len(res) != 1 || res[0].Title != "Brave hit" {
		t.Errorf("results %+v, want the Brave hit", res)
	}
	calls := f.brave.calls()
	if len(calls) != 1 || calls[0].Header.Get("X-Subscription-Token") != "brave-key-1" {
		t.Fatalf("Brave got %d calls, want one carrying the trimmed key", len(calls))
	}
	if ua := calls[0].Header.Get("User-Agent"); ua != "OpenVatra/1.2.3" {
		t.Errorf("User-Agent %q, want OpenVatra/1.2.3", ua)
	}
	if !f.svc.Status().KeySet {
		t.Error("KeySet false after SetKey")
	}
	if err := f.svc.DeleteKey("brave"); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.Search(ctx, "q", 3); !errors.Is(err, web.ErrNoKey) {
		t.Errorf("after DeleteKey: %v, want ErrNoKey", err)
	}
	if f.svc.Status().KeySet {
		t.Error("KeySet true after DeleteKey")
	}
	if err := f.svc.DeleteKey("brave"); err != nil {
		t.Errorf("DeleteKey with no key: %v, want nil", err)
	}
}

func TestDefaultIsDuckDuckGoWithNoKey(t *testing.T) {
	if p := search.DefaultSettings().Provider; p != "duckduckgo" {
		t.Fatalf("default provider %q, want duckduckgo", p)
	}
	f := newFixture(t, "duckduckgo")
	res, err := f.svc.Search(context.Background(), "q", 3)
	if err != nil {
		t.Fatal(err)
	}
	if len(res) != 1 || res[0].Title != "DuckDuckGo hit" || res[0].URL != "https://example.com/d" {
		t.Errorf("results %+v, want the DuckDuckGo hit", res)
	}
	if st := f.svc.Status(); st.KeySet || !st.Ready {
		t.Errorf("Status %+v, want ready with no key", st)
	}
	if err := f.svc.SetKey("duckduckgo", "k"); !errors.Is(err, search.ErrKeyProvider) {
		t.Errorf("SetKey(duckduckgo) = %v, want ErrKeyProvider", err)
	}
}

func TestEachKeyedProviderHasItsOwnKey(t *testing.T) {
	f := newFixture(t, "google")
	setProviderKey(t, f.svc, "google", "serper-key")
	setProviderKey(t, f.svc, "tavily", "tavily-key")
	res, err := f.svc.Search(context.Background(), "q", 3)
	if err != nil || len(res) != 1 || res[0].Title != "Google hit" {
		t.Fatalf("google: %+v, %v", res, err)
	}
	f.set("tavily")
	res, err = f.svc.Search(context.Background(), "q", 3)
	if err != nil || len(res) != 1 || res[0].Title != "Tavily hit" {
		t.Fatalf("tavily: %+v, %v", res, err)
	}
	calls := f.brave.calls()
	if calls[0].Header.Get("X-API-KEY") != "serper-key" || calls[1].Header.Get("Authorization") != "Bearer tavily-key" {
		t.Errorf("headers %v and %v, want each provider's own key", calls[0].Header, calls[1].Header)
	}
	if st := f.svc.Status(); !st.KeySet || !st.Ready {
		t.Errorf("tavily with its key: %+v, want KeySet and Ready", st)
	}
	f.set("brave")
	if st := f.svc.Status(); st.KeySet || st.Ready {
		t.Errorf("Brave with only Serper's and Tavily's keys saved: %+v, want neither KeySet nor Ready", st)
	}
	for _, name := range []string{"search-google.key", "search-tavily.key"} {
		if _, err := os.Stat(filepath.Join(f.dir, "secrets", name)); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	if err := f.svc.DeleteKey("google"); err != nil {
		t.Fatal(err)
	}
	f.set("google")
	if _, err := f.svc.Search(context.Background(), "q", 3); search.Reason(err) != "No Serper key is saved." {
		t.Errorf("after DeleteKey: %q", search.Reason(err))
	}
}

func TestSearchFollowsTheLiveSetting(t *testing.T) {
	f := newFixture(t, "brave")
	setKey(t, f.svc, "k")
	if _, err := f.svc.Search(context.Background(), "q", 3); err != nil {
		t.Fatal(err)
	}
	f.set("searxng")
	res, err := f.svc.Search(context.Background(), "q", 3)
	if err != nil {
		t.Fatal(err)
	}
	if len(res) != 1 || res[0].Title != "SearXNG hit" {
		t.Errorf("results %+v, want the SearXNG hit", res)
	}
	if b, s := len(f.brave.calls()), len(f.searxng.calls()); b != 1 || s != 1 {
		t.Errorf("Brave %d and SearXNG %d calls, want 1 and 1", b, s)
	}
	if st := f.svc.Status(); st.Provider != "searxng" || st.SearxngURL == nil || *st.SearxngURL != f.searxng.URL {
		t.Errorf("Status %+v, want the live searxng settings", st)
	}
}

func TestSetKeyRejectsBadKeys(t *testing.T) {
	for name, key := range map[string]string{
		"blank":        "  ",
		"201 chars":    strings.Repeat("k", 201),
		"inner space":  "abc def",
		"non-ascii":    "kéy",
		"control char": "ab\x01c",
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t, "brave")
			if err := f.svc.SetKey("brave", key); !errors.Is(err, search.ErrBadKey) {
				t.Errorf("SetKey = %v, want ErrBadKey", err)
			}
			if _, err := os.Stat(filepath.Join(f.dir, "secrets", "search.key")); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("key file written: %v", err)
			}
		})
	}
}

func TestTest(t *testing.T) {
	cases := []struct {
		name     string
		provider string
		key      string
		status   int // the provider's answer
		want     search.SearchTestResult
	}{
		{"brave works", "brave", "k", http.StatusOK, search.SearchTestResult{OK: true, Message: "Search works."}},
		{"searxng works", "searxng", "", http.StatusOK, search.SearchTestResult{OK: true, Message: "Search works."}},
		{"off", "none", "", http.StatusOK, search.SearchTestResult{Message: "Web search is off in Settings."}},
		{"no key", "brave", "", http.StatusOK, search.SearchTestResult{Message: "No Brave Search key is saved."}},
		{"key refused", "brave", "k", http.StatusUnauthorized, search.SearchTestResult{Message: "Brave Search refused the key."}},
		{"duckduckgo works", "duckduckgo", "", http.StatusOK, search.SearchTestResult{OK: true, Message: "Search works."}},
		{"duckduckgo turned away", "duckduckgo", "", http.StatusAccepted, search.SearchTestResult{Message: "DuckDuckGo turned the search away for now; try again later or choose another provider in Settings › Chat."}},
		{"quota", "brave", "k", http.StatusTooManyRequests, search.SearchTestResult{Message: "The search quota is used up for now."}},
		{"searxng json off", "searxng", "", http.StatusForbidden, search.SearchTestResult{Message: "SearXNG didn't answer in JSON; turn on the json format in its settings."}},
		{"server error", "searxng", "", http.StatusInternalServerError, search.SearchTestResult{Message: "The search service didn't answer."}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := newFixture(t, c.provider)
			if c.key != "" {
				setKey(t, f.svc, c.key)
			}
			f.brave.setStatus(c.status)
			f.searxng.setStatus(c.status)
			if got := f.svc.Test(context.Background()); got != c.want {
				t.Errorf("Test() = %+v, want %+v", got, c.want)
			}
		})
	}
}

func TestReason(t *testing.T) {
	cases := []struct {
		err  error
		want string
	}{
		{search.ErrOff, "Web search is off in Settings."},
		{web.ErrNoKey, "No key is saved."},
		{web.ErrKeyRefused, "The search provider refused the key."},
		{web.ErrTurnedAway, "The search provider turned the search away for now; try again later or choose another provider in Settings › Chat."},
		{fmt.Errorf("wrapped: %w", web.ErrQuota), "The search quota is used up for now."},
		{web.ErrFormat, "SearXNG didn't answer in JSON; turn on the json format in its settings."},
		{web.ErrUnavailable, "The search service didn't answer."},
	}
	for _, c := range cases {
		t.Run(c.err.Error(), func(t *testing.T) {
			if got := search.Reason(c.err); got != c.want {
				t.Errorf("Reason = %q, want %q", got, c.want)
			}
		})
	}
}

func TestNothingLogsTheKeyOrQuery(t *testing.T) {
	f := newFixture(t, "brave")
	const key, query = "secret-key-value", "private-query-words"
	setKey(t, f.svc, key)
	if _, err := f.svc.Search(context.Background(), query, 3); err != nil {
		t.Fatal(err)
	}
	f.brave.setStatus(http.StatusUnauthorized)
	f.svc.Test(context.Background())
	if _, err := f.svc.Search(context.Background(), query, 3); err == nil {
		t.Fatal("Search with a refused key succeeded")
	}
	for _, s := range []string{key, query} {
		if strings.Contains(f.log.String(), s) {
			t.Errorf("the log contains %q:\n%s", s, f.log)
		}
	}
}
