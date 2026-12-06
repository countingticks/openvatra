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

// fakeProvider plays Brave and SearXNG: it answers status with a one-result JSON body and records each request.
type fakeProvider struct {
	*httptest.Server
	mu       sync.Mutex
	status   int
	body     string
	requests []*http.Request
}

func newFakeProvider(t *testing.T, body string) *fakeProvider {
	t.Helper()
	f := &fakeProvider{status: http.StatusOK, body: body}
	f.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		f.requests = append(f.requests, r.Clone(context.Background()))
		status, body := f.status, f.body
		f.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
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
	searxngBody = `{"results":[{"title":"SearXNG hit","url":"https://example.com/s","content":"from searxng"}]}`
)

// fixture is a Service on a temp folder whose live settings the test changes through set.
type fixture struct {
	svc      *search.Service
	brave    *fakeProvider
	searxng  *fakeProvider
	dir      string
	log      *bytes.Buffer
	mu       sync.Mutex
	settings search.SearchSettings
}

func newFixture(t *testing.T, provider string) *fixture {
	t.Helper()
	f := &fixture{
		brave:   newFakeProvider(t, braveBody),
		searxng: newFakeProvider(t, searxngBody),
		dir:     t.TempDir(),
		log:     &bytes.Buffer{},
	}
	f.set(provider)
	f.svc = search.New(search.Config{
		Dir:       f.dir,
		Settings:  f.current,
		BraveBase: f.brave.URL,
		Version:   "1.2.3",
		Logger:    slog.New(slog.NewTextHandler(f.log, nil)),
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

// setKey saves key, skipping on systems without DPAPI.
func setKey(t *testing.T, svc *search.Service, key string) {
	t.Helper()
	if err := svc.SetKey(key); errors.Is(err, errors.ErrUnsupported) {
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
		{"brave", search.SearchSettings{Provider: "brave"}, ""},
		{"searxng", search.SearchSettings{Provider: "searxng", SearxngURL: ptr("http://localhost:8888")}, ""},
		{"https with path", search.SearchSettings{Provider: "none", SearxngURL: ptr("https://searx.example.org/sx/")}, ""},
		{"unknown provider", search.SearchSettings{Provider: "google"}, "provider must be none, brave or searxng"},
		{"empty provider", search.SearchSettings{}, "provider must be none, brave or searxng"},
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
	if err := f.svc.DeleteKey(); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.Search(ctx, "q", 3); !errors.Is(err, web.ErrNoKey) {
		t.Errorf("after DeleteKey: %v, want ErrNoKey", err)
	}
	if f.svc.Status().KeySet {
		t.Error("KeySet true after DeleteKey")
	}
	if err := f.svc.DeleteKey(); err != nil {
		t.Errorf("DeleteKey with no key: %v, want nil", err)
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
			if err := f.svc.SetKey(key); !errors.Is(err, search.ErrBadKey) {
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
		{web.ErrNoKey, "No Brave Search key is saved."},
		{web.ErrKeyRefused, "Brave Search refused the key."},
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
