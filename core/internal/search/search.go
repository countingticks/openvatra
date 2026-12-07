// Package search is web search as the app sets it up: it owns the "search" config section, keeps the Brave key
// (DPAPI-encrypted in data/secrets/) and picks the provider for each search. internal/web does the searching and
// fetching. Nothing here logs a query, URL or key.
package search

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/countingticks/openvatra/core/internal/web"
)

// ID is the config section this package owns.
const ID = "search"

const (
	maxURLChars = 2000
	testTimeout = 10 * time.Second
)

// SearchSettings is the "search" config section.
type SearchSettings struct {
	Provider   string  `json:"provider" enum:"none,brave,searxng"`
	SearxngURL *string `json:"searxngUrl" doc:"your SearXNG's address, e.g. http://localhost:8888; null = none"`
}

// DefaultSettings is web search off.
func DefaultSettings() SearchSettings { return SearchSettings{Provider: "none"} }

// Validate checks the provider and the SearXNG address.
func (s SearchSettings) Validate() error {
	switch s.Provider {
	case "none", "brave", "searxng":
	default:
		return errors.New("provider must be none, brave or searxng")
	}
	if s.SearxngURL != nil && !validURL(*s.SearxngURL) {
		return errors.New("searxngUrl must be an http or https address")
	}
	if s.Provider == "searxng" && s.SearxngURL == nil {
		return errors.New("searxngUrl is required for SearXNG")
	}
	return nil
}

func validURL(raw string) bool {
	if utf8.RuneCountInString(raw) > maxURLChars {
		return false
	}
	u, err := url.Parse(raw)
	return err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Hostname() != "" &&
		u.RawQuery == "" && !u.ForceQuery && u.Fragment == ""
}

// Config is what a Service needs.
type Config struct {
	Dir       string                // the data folder; the key is Dir/secrets/search.key
	Settings  func() SearchSettings // the live section
	BraveBase string                // "" = Brave's API; --search-base
	Version   string                // for the User-Agent "OpenVatra/<version>"
	Client    *http.Client          // for the searchers; nil = a client with a 10 s timeout
	Logger    *slog.Logger          // nil = discard
}

// Service searches with the provider the live settings name and fetches the pages found.
type Service struct {
	cfg       Config
	userAgent string
	log       *slog.Logger
	fetcher   *web.Fetcher

	mu     sync.Mutex
	loaded bool   // the key file was read (or the key set or deleted) since New
	key    string // "" = no usable key
}

// SearchStatus is the search setup as clients see it; the key itself is never in it.
type SearchStatus struct {
	Provider   string  `json:"provider" enum:"none,brave,searxng"`
	SearxngURL *string `json:"searxngUrl"`
	KeySet     bool    `json:"keySet" doc:"a Brave key is saved; the key itself is never returned"`
}

// SearchTestResult is the outcome of one test search.
type SearchTestResult struct {
	OK      bool   `json:"ok"`
	Message string `json:"message" doc:"one sentence for the user"`
}

var (
	ErrOff    = errors.New("web search is off")
	ErrBadKey = errors.New("bad search key")
)

// New builds a Service; the key file is read on first need.
func New(c Config) *Service {
	log := c.Logger
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	s := &Service{cfg: c, userAgent: "OpenVatra/" + c.Version, log: log}
	fc := web.FetchConfig{UserAgent: s.userAgent}
	if c.BraveBase != "" {
		// the local test server that plays Brave also serves the pages its results name
		if u, err := url.Parse(c.BraveBase); err == nil && u.Hostname() != "" {
			allowed := u.Hostname()
			fc.Allow = func(host string) bool { return host == allowed }
		}
	}
	s.fetcher = web.NewFetcher(fc)
	return s
}

// Status is the live settings and whether a usable key is saved.
func (s *Service) Status() SearchStatus {
	set := s.settings()
	return SearchStatus{Provider: set.Provider, SearxngURL: set.SearxngURL, KeySet: s.currentKey() != ""}
}

// settings is the live "search" section.
func (s *Service) settings() SearchSettings {
	if s.cfg.Settings == nil {
		return DefaultSettings()
	}
	return s.cfg.Settings()
}

// Search runs one query with the configured provider; web's errors pass through unchanged.
func (s *Service) Search(ctx context.Context, query string, n int) ([]web.Result, error) {
	set := s.settings()
	switch set.Provider {
	case "brave":
		b := web.NewBrave(web.BraveConfig{BaseURL: s.cfg.BraveBase, Key: s.currentKey(), Client: s.cfg.Client, UserAgent: s.userAgent})
		return b.Search(ctx, query, n)
	case "searxng":
		u := ""
		if set.SearxngURL != nil {
			u = *set.SearxngURL
		}
		sx, err := web.NewSearXNG(u, s.cfg.Client, s.userAgent)
		if err != nil {
			return nil, err
		}
		return sx.Search(ctx, query, n)
	default:
		return nil, ErrOff
	}
}

// Fetch reads one page through the public-only fetcher.
func (s *Service) Fetch(ctx context.Context, url string) (web.Page, error) {
	return s.fetcher.Fetch(ctx, url)
}

// Test runs one search for "test" within 10 s.
func (s *Service) Test(ctx context.Context) SearchTestResult {
	ctx, cancel := context.WithTimeout(ctx, testTimeout)
	defer cancel()
	if _, err := s.Search(ctx, "test", 1); err != nil {
		return SearchTestResult{OK: false, Message: Reason(err)}
	}
	return SearchTestResult{OK: true, Message: "Search works."}
}

// Reason is the sentence a failed search shows (decision 50).
func Reason(err error) string {
	switch {
	case errors.Is(err, ErrOff):
		return "Web search is off in Settings."
	case errors.Is(err, web.ErrNoKey):
		return "No Brave Search key is saved."
	case errors.Is(err, web.ErrKeyRefused):
		return "Brave Search refused the key."
	case errors.Is(err, web.ErrQuota):
		return "The search quota is used up for now."
	case errors.Is(err, web.ErrFormat):
		return "SearXNG didn't answer in JSON; turn on the json format in its settings."
	default:
		return "The search service didn't answer."
	}
}
